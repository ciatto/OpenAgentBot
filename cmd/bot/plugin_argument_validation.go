package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Validate the structural JSON Schema keywords used by MCP catalogs locally,
// before requesting credentials or sending a tool invocation. The MCP server
// remains responsible for provider-specific semantics and unsupported keywords.
func validatePluginArguments(schema, args json.RawMessage) error {
	if err := rejectDuplicateJSONKeys(args); err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(args, &value); err != nil {
		return errInvalid
	}
	if _, ok := value.(map[string]any); !ok {
		return errors.New("plugin arguments must be an object")
	}
	if len(schema) == 0 {
		return nil
	}
	var root any
	if len(schema) > maxMCPToolSchemaBytes || json.Unmarshal(schema, &root) != nil {
		return errors.New("invalid plugin argument schema")
	}
	var validate func(any, any, string, int) error
	validate = func(def, v any, path string, depth int) error {
		bad := func(why string) error { return fmt.Errorf("invalid plugin arguments at %s: %s", path, why) }
		if depth > 32 {
			return bad("schema recursion limit")
		}
		if allowed, ok := def.(bool); ok {
			if allowed {
				return nil
			}
			return bad("schema disallows value")
		}
		s, ok := def.(map[string]any)
		if !ok {
			return bad("invalid schema")
		}
		if ref, ok := s["$ref"].(string); ok {
			if !strings.HasPrefix(ref, "#/") {
				return bad("external schema references unsupported")
			}
			resolved := root
			for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
				obj, ok := resolved.(map[string]any)
				if !ok {
					return bad("unresolved schema reference")
				}
				resolved = obj[strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")]
			}
			if err := validate(resolved, v, path, depth+1); err != nil {
				return err
			}
		}
		if enum, ok := s["enum"].([]any); ok {
			found := false
			for _, item := range enum {
				if reflect.DeepEqual(item, v) {
					found = true
					break
				}
			}
			if !found {
				return bad("value is outside enum")
			}
		}
		if constant, ok := s["const"]; ok && !reflect.DeepEqual(constant, v) {
			return bad("value differs from const")
		}
		matchesType := func(name string) bool {
			switch name {
			case "object":
				_, ok := v.(map[string]any)
				return ok
			case "array":
				_, ok := v.([]any)
				return ok
			case "string":
				_, ok := v.(string)
				return ok
			case "boolean":
				_, ok := v.(bool)
				return ok
			case "number":
				_, ok := v.(float64)
				return ok
			case "integer":
				n, ok := v.(float64)
				return ok && math.Trunc(n) == n
			case "null":
				return v == nil
			}
			return false
		}
		if typ, ok := s["type"].(string); ok && !matchesType(typ) {
			return bad("wrong value type")
		}
		if types, ok := s["type"].([]any); ok {
			matched := false
			for _, typ := range types {
				name, ok := typ.(string)
				if ok && matchesType(name) {
					matched = true
				}
			}
			if !matched {
				return bad("wrong value type")
			}
		}
		for _, keyword := range []string{"allOf", "anyOf", "oneOf"} {
			if branches, ok := s[keyword].([]any); ok {
				matched := 0
				for _, branch := range branches {
					if validate(branch, v, path, depth+1) == nil {
						matched++
					}
				}
				if keyword == "allOf" && matched != len(branches) || keyword == "anyOf" && matched == 0 || keyword == "oneOf" && matched != 1 {
					return bad("schema alternatives not satisfied")
				}
			}
		}
		if not, ok := s["not"]; ok && validate(not, v, path, depth+1) == nil {
			return bad("forbidden schema matched")
		}
		switch value := v.(type) {
		case map[string]any:
			props, _ := s["properties"].(map[string]any)
			if required, ok := s["required"].([]any); ok {
				for _, key := range required {
					name, ok := key.(string)
					if !ok {
						return bad("invalid required schema")
					}
					if _, exists := value[name]; !exists {
						return bad("missing required field " + name)
					}
				}
			}
			for key, child := range value {
				if childDef, ok := props[key]; ok {
					if err := validate(childDef, child, path+"."+key, depth+1); err != nil {
						return err
					}
					continue
				}
				if additional, ok := s["additionalProperties"]; ok {
					if err := validate(additional, child, path+"."+key, depth+1); err != nil {
						return err
					}
				}
			}
		case []any:
			if n, ok := s["minItems"].(float64); ok && len(value) < int(n) {
				return bad("too few items")
			}
			if n, ok := s["maxItems"].(float64); ok && len(value) > int(n) {
				return bad("too many items")
			}
			if itemDef, ok := s["items"]; ok {
				for i, child := range value {
					if err := validate(itemDef, child, fmt.Sprintf("%s[%d]", path, i), depth+1); err != nil {
						return err
					}
				}
			}
		case string:
			length := utf8.RuneCountInString(value)
			if n, ok := s["minLength"].(float64); ok && length < int(n) {
				return bad("string too short")
			}
			if n, ok := s["maxLength"].(float64); ok && length > int(n) {
				return bad("string too long")
			}
			if pattern, ok := s["pattern"].(string); ok {
				re, err := regexp.Compile(pattern)
				if err != nil || !re.MatchString(value) {
					return bad("pattern mismatch")
				}
			}
		case float64:
			if n, ok := s["minimum"].(float64); ok && value < n {
				return bad("below minimum")
			}
			if n, ok := s["maximum"].(float64); ok && value > n {
				return bad("above maximum")
			}
		}
		return nil
	}
	// Avoid accepting a second JSON value in the catalog definition.
	if bytes.Equal(bytes.TrimSpace(schema), []byte("null")) {
		return errors.New("invalid plugin argument schema")
	}
	return validate(root, value, "$", 0)
}

// Duplicate keys have parser-dependent semantics. Reject them before a method
// or target can be classified as safe and before forwarding to another parser.
func rejectDuplicateJSONKeys(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var read func(int) error
	read = func(depth int) error {
		if depth > 64 {
			return errors.New("JSON nesting limit")
		}
		token, err := decoder.Token()
		if err != nil {
			return errInvalid
		}
		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for decoder.More() {
					key, err := decoder.Token()
					if err != nil {
						return errInvalid
					}
					name, ok := key.(string)
					if !ok || seen[name] {
						return errors.New("duplicate or invalid JSON field")
					}
					seen[name] = true
					if err := read(depth + 1); err != nil {
						return err
					}
				}
			case '[':
				for decoder.More() {
					if err := read(depth + 1); err != nil {
						return err
					}
				}
			default:
				return errInvalid
			}
			if _, err := decoder.Token(); err != nil {
				return errInvalid
			}
		}
		return nil
	}
	if err := read(0); err != nil {
		return err
	}
	if decoder.More() {
		return errInvalid
	}
	return nil
}
