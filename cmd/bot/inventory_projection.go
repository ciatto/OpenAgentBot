package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Selection is a local presentation control, never a provider argument or a
// source of authority. Only this known inventory can use the larger transport
// envelope; arbitrary plugin results retain their existing one MiB limit.
func inventoryResultSelection(endpoint, tool string, args json.RawMessage, queries []string) (string, bool, error) {
	query := ""
	if len(queries) > 1 {
		return "", false, errInvalid
	}
	if len(queries) == 1 {
		query = strings.TrimSpace(queries[0])
	}
	if len(query) > 160 || !utf8.ValidString(query) || strings.ContainsFunc(query, unicode.IsControl) {
		return "", false, errInvalid
	}
	inner := tool
	if tool == "ops.invoke_read" && rejectDuplicateJSONKeys(args) == nil {
		var routed struct {
			Tool string `json:"tool"`
		}
		if json.Unmarshal(args, &routed) == nil {
			inner = routed.Tool
		}
	}
	inventory := canonicalCiattoOpsEndpoint(endpoint) && inner == "coolify.list_applications" && (tool == inner || tool == "ops.invoke_read")
	if query != "" && !inventory {
		return "", false, errors.New("result_query is supported only for canonical Coolify application inventory")
	}
	return query, inventory, nil
}

func projectApplicationInventory(raw json.RawMessage, query string) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > maxMCPResponseBytes || !json.Valid(raw) {
		return nil, errInvalid
	}
	var envelope struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, errInvalid
	}
	// Tool errors must retain their original semantics, never become an empty
	// successful inventory. A changed provider shape fails explicitly as well.
	if envelope.IsError {
		if len(raw) > maxPluginCallResultBytes {
			return nil, errors.New("plugin error result too large")
		}
		return raw, nil
	}
	body := envelope.Structured
	if len(body) == 0 || string(body) == "null" {
		if len(envelope.Content) != 1 || envelope.Content[0].Type != "text" {
			return nil, errors.New("unsupported Coolify inventory result shape")
		}
		body = json.RawMessage(envelope.Content[0].Text)
	}
	var inventory struct {
		Count *int                         `json:"count"`
		Items []map[string]json.RawMessage `json:"items"`
	}
	if rejectDuplicateJSONKeys(body) != nil || json.Unmarshal(body, &inventory) != nil || inventory.Items == nil {
		return nil, errors.New("unsupported Coolify inventory result shape")
	}
	fields := []string{"uuid", "name", "fqdn", "git_repository", "git_branch", "git_commit_sha", "status", "base_directory", "dockerfile_location"}
	items := []map[string]string{}
	matched, used := 0, 0
	fieldsTruncated := false
	query = strings.ToLower(query)
	for _, source := range inventory.Items {
		if source == nil {
			return nil, errors.New("unsupported Coolify inventory item")
		}
		row := map[string]string{}
		match := query == ""
		for _, field := range fields {
			value := ""
			if v, exists := source[field]; exists && string(v) != "null" {
				if json.Unmarshal(v, &value) != nil {
					return nil, errors.New("unsupported Coolify inventory field")
				}
			}
			if field == "fqdn" || field == "git_repository" {
				value = inventoryLocation(value)
			}
			if field == "uuid" || field == "name" || field == "fqdn" || field == "git_repository" {
				match = match || strings.Contains(strings.ToLower(value), query)
			}
			if len(value) > 1024 {
				fieldsTruncated = true
			}
			row[field] = truncateUTF8Prefix(value, 1024)
		}
		if !match {
			continue
		}
		matched++
		encoded, _ := json.Marshal(row)
		if len(items) < 24 && used+len(encoded) < 9000 {
			items = append(items, row)
			used += len(encoded) + 1
		}
	}
	projection := map[string]any{
		"source": "ciatto_bot_local_inventory_selection", "query": query,
		"observed_items": len(inventory.Items), "matched_items": matched, "returned_items": len(items),
		"has_more_matches": matched > len(items), "fields_omitted": true, "fields_truncated": fieldsTruncated,
		"original_result_bytes": len(raw), "deployed_revision_verified": false,
	}
	if inventory.Count != nil {
		projection["provider_count"] = *inventory.Count
	}
	selected, err := json.Marshal(map[string]any{"projection": projection, "items": items})
	if err != nil || len(selected) > 12000 {
		return nil, errInvalid
	}
	return json.Marshal(map[string]any{"content": []any{}, "structuredContent": json.RawMessage(selected), "isError": false})
}

// Inventory URLs are location evidence; embedded credentials, query strings
// and fragments are unnecessary for matching or locating an application.
func inventoryLocation(value string) string {
	parts := strings.Split(value, ",")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if strings.Contains(part, "://") {
			u, err := url.Parse(part)
			if err != nil || u.Hostname() == "" {
				parts[i] = ""
				continue
			}
			u.User, u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = nil, "", "", "", false
			part = u.String()
		}
		parts[i] = part
	}
	return strings.Join(parts, ",")
}
