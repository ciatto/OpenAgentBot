package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const maxReadObservationBytes = 6000

// Facts selected by the server from an authorized provider response. This is
// operational evidence, never an execution permission or runtime SHA proof.
type readObservation struct {
	Version                 int                 `json:"version"`
	Source                  string              `json:"source"`
	Tool                    string              `json:"tool"`
	Kind                    string              `json:"kind"`
	CapturedAt              string              `json:"captured_at"`
	ObservedRecords         int                 `json:"observed_records"`
	ProviderCount           *int                `json:"provider_count,omitempty"`
	Records                 []map[string]string `json:"records"`
	RecordsOmitted          bool                `json:"records_omitted"`
	FieldsOmitted           bool                `json:"fields_omitted"`
	FieldsTruncated         bool                `json:"fields_truncated"`
	RuntimeRevisionVerified bool                `json:"runtime_revision_verified"`
	RequestedResource       string              `json:"requested_resource,omitempty"`
	RequestIdentityOnly     bool                `json:"request_identity_only,omitempty"`
}

func readObservationFields(tool string) (string, []string) {
	switch tool {
	case "ops.describe_tool":
		return "ops_control_descriptor", []string{"tool", "read_only", "input_schema_sha256"}
	case "coolify.get_application":
		return "application_configuration", []string{"uuid", "name", "fqdn", "git_repository", "git_branch", "git_commit_sha", "status", "dockerfile_location", "base_directory", "updated_at", "last_online_at", "last_restart_at", "container_present", "environment_id"}
	case "coolify.application_deployments", "coolify.get_deployment":
		return "deployment_record", []string{"deployment_uuid", "application_id", "application_name", "commit", "status", "created_at", "finished_at", "updated_at", "server_id", "server_name", "rollback"}
	}
	return "", nil
}

func readObservationTarget(act action) string {
	if act.Action != "plugin" || rejectDuplicateJSONKeys(act.Arguments) != nil {
		return ""
	}
	name := act.Tool
	if name == "ops.invoke_read" {
		var args struct {
			Tool string `json:"tool"`
		}
		if json.Unmarshal(act.Arguments, &args) != nil {
			return ""
		}
		name = args.Tool
	} else if name == "ops.invoke" {
		return ""
	}
	if kind, _ := readObservationFields(name); kind != "" {
		return name
	}
	return ""
}

func (a *application) observeCanonicalRead(ctx context.Context, ws string, act action, raw json.RawMessage) *readObservation {
	tool := readObservationTarget(act)
	if tool == "" {
		return nil
	}
	var endpoint string
	if a.db.pool.QueryRow(ctx, "SELECT endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, act.PluginID).Scan(&endpoint) != nil || !canonicalCiattoOpsEndpoint(endpoint) {
		return nil
	}
	obs := projectReadObservation(tool, raw)
	if obs != nil {
		if obs.Kind == "ops_control_descriptor" {
			var requested struct {
				Tool string `json:"tool"`
			}
			if act.Tool != "ops.describe_tool" || json.Unmarshal(act.Arguments, &requested) != nil || len(obs.Records) != 1 || requested.Tool != obs.Records[0]["tool"] {
				return nil
			}
			return obs
		}
		body := act.Arguments
		if act.Tool == "ops.invoke_read" {
			var wrapper struct {
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(body, &wrapper)
			body = wrapper.Arguments
		}
		var args struct {
			UUID string `json:"uuid"`
		}
		_ = json.Unmarshal(body, &args)
		if safeCoolifyResourceID(args.UUID) {
			obs.RequestedResource = args.UUID
			obs.RequestIdentityOnly = true
		}
		encoded, _ := json.Marshal(obs)
		if len(encoded) > maxReadObservationBytes {
			obs.RequestedResource = ""
			obs.RequestIdentityOnly = false
		}
	}
	return obs
}

func safeCoolifyResourceID(value string) bool {
	if len(value) != 24 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func observationFieldLimit(field string) int {
	if field == "fqdn" {
		return 512
	}
	return 256
}

func projectReadObservation(tool string, raw json.RawMessage) *readObservation {
	kind, fields := readObservationFields(tool)
	if kind == "" || len(raw) > maxPluginCallResultBytes || rejectDuplicateJSONKeys(raw) != nil {
		return nil
	}
	var envelope struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.IsError {
		return nil
	}
	body := envelope.Structured
	if len(body) == 0 || string(body) == "null" {
		if len(envelope.Content) != 1 || envelope.Content[0].Type != "text" {
			return nil
		}
		body = json.RawMessage(envelope.Content[0].Text)
	}
	if rejectDuplicateJSONKeys(body) != nil {
		return nil
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(body, &source) != nil || source == nil {
		return nil
	}
	if tool == "ops.describe_tool" {
		var name string
		var readOnly bool
		var schema map[string]any
		if json.Unmarshal(source["tool"], &name) != nil || !safeMCPIdentifier(name, 128) || json.Unmarshal(source["read_only"], &readOnly) != nil || string(source["read_only"]) == "null" || len(source["input_schema"]) > 65536 || json.Unmarshal(source["input_schema"], &schema) != nil || schema["type"] != "object" {
			return nil
		}
		canonical, _ := json.Marshal(schema)
		digest := fmt.Sprintf("%x", sha256.Sum256(canonical))
		return &readObservation{Version: 1, Source: "canonical_ops_descriptor", Tool: tool, Kind: kind, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), ObservedRecords: 1, Records: []map[string]string{{"tool": name, "read_only": fmt.Sprint(readOnly), "input_schema_sha256": digest}}, FieldsOmitted: true}
	}
	rows := []map[string]json.RawMessage{source}
	obs := &readObservation{Version: 1, Source: "canonical_coolify_read", Tool: tool, Kind: kind, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Records: []map[string]string{}, FieldsOmitted: true}
	if tool == "coolify.application_deployments" {
		if json.Unmarshal(source["deployments"], &rows) != nil || rows == nil {
			return nil
		}
		if count, ok := source["count"]; ok {
			var total int
			if json.Unmarshal(count, &total) != nil || total < 0 {
				return nil
			}
			obs.ProviderCount = &total
		}
	}
	obs.ObservedRecords = len(rows)
	for _, row := range rows {
		if row == nil {
			return nil
		}
		identity := "uuid"
		if kind == "deployment_record" {
			identity = "deployment_uuid"
		}
		var id string
		if json.Unmarshal(row[identity], &id) != nil || !safeMCPIdentifier(id, 128) {
			return nil
		}
		selected := map[string]string{}
		for _, field := range fields {
			value, ok := row[field]
			if !ok || string(value) == "null" {
				continue
			}
			var scalar any
			decoder := json.NewDecoder(bytes.NewReader(value))
			decoder.UseNumber()
			if decoder.Decode(&scalar) != nil {
				return nil
			}
			var text string
			switch v := scalar.(type) {
			case string:
				text = v
			case json.Number:
				text = v.String()
			case bool:
				if v {
					text = "true"
				} else {
					text = "false"
				}
			default:
				return nil
			}
			if field == "fqdn" || field == "git_repository" {
				text = inventoryLocation(text)
			}
			if len(text) > observationFieldLimit(field) {
				obs.FieldsTruncated = true
			}
			selected[field] = truncateUTF8Prefix(text, observationFieldLimit(field))
		}
		if len(obs.Records) >= 8 {
			obs.RecordsOmitted = true
			continue
		}
		obs.Records = append(obs.Records, selected)
		encoded, _ := json.Marshal(obs)
		if len(encoded) > maxReadObservationBytes {
			obs.Records = obs.Records[:len(obs.Records)-1]
			obs.RecordsOmitted = true
		}
	}
	return obs
}

// Recheck persisted facts without accepting arbitrary legacy provider reports.
func decodeReadObservation(raw json.RawMessage) *readObservation {
	if len(raw) == 0 || len(raw) > maxReadObservationBytes || rejectDuplicateJSONKeys(raw) != nil {
		return nil
	}
	var obs readObservation
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&obs) != nil || obs.Version != 1 || obs.RuntimeRevisionVerified || !obs.FieldsOmitted || len(obs.Records) > 8 || obs.ObservedRecords < len(obs.Records) || obs.ProviderCount != nil && *obs.ProviderCount < 0 {
		return nil
	}
	kind, fields := readObservationFields(obs.Tool)
	if kind == "" || obs.Kind != kind {
		return nil
	}
	if kind == "ops_control_descriptor" {
		if obs.Source != "canonical_ops_descriptor" || obs.ObservedRecords != 1 || len(obs.Records) != 1 || obs.ProviderCount != nil || obs.RecordsOmitted || obs.FieldsTruncated || obs.RequestedResource != "" || obs.RequestIdentityOnly {
			return nil
		}
		row := obs.Records[0]
		if len(row) != 3 || !safeMCPIdentifier(row["tool"], 128) || (row["read_only"] != "true" && row["read_only"] != "false") || len(row["input_schema_sha256"]) != 64 || strings.Trim(row["input_schema_sha256"], "0123456789abcdef") != "" {
			return nil
		}
	} else if obs.Source != "canonical_coolify_read" {
		return nil
	}
	if obs.Tool != "coolify.application_deployments" && obs.ObservedRecords != 1 {
		return nil
	}
	if obs.RequestedResource != "" && (!safeCoolifyResourceID(obs.RequestedResource) || !obs.RequestIdentityOnly) || obs.RequestedResource == "" && obs.RequestIdentityOnly {
		return nil
	}
	if obs.ObservedRecords > len(obs.Records) && !obs.RecordsOmitted {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, obs.CapturedAt); err != nil {
		return nil
	}
	allowed := map[string]bool{}
	for _, field := range fields {
		allowed[field] = true
	}
	for _, row := range obs.Records {
		if row == nil {
			return nil
		}
		identity := "uuid"
		if kind == "deployment_record" {
			identity = "deployment_uuid"
		} else if kind == "ops_control_descriptor" {
			identity = "tool"
		}
		if !safeMCPIdentifier(row[identity], 128) {
			return nil
		}
		for field, value := range row {
			if !allowed[field] || !utf8.ValidString(value) || len(value) > observationFieldLimit(field) {
				return nil
			}
		}
	}
	return &obs
}

func compactReadObservation(obs *readObservation) string {
	// Keep the first record's key facts in handoffs; the complete selected
	// response remains available through the coordinator's paged inspection.
	row := map[string]string{}
	if len(obs.Records) > 0 {
		fields := []string{"deployment_uuid", "commit", "status", "created_at"}
		if obs.Kind == "application_configuration" {
			fields = []string{"uuid", "git_repository", "git_commit_sha", "status"}
		} else if obs.Kind == "ops_control_descriptor" {
			fields = []string{"tool", "read_only"}
		}
		for _, field := range fields {
			if value, ok := obs.Records[0][field]; ok {
				row[field] = truncateUTF8Prefix(value, 64)
			}
		}
	}
	preview := map[string]any{"tool": obs.Tool, "captured_at": obs.CapturedAt, "first_record_preview": row, "observed_records": obs.ObservedRecords, "complete_selected_records_via_inspect_task": true, "runtime_revision_verified": false}
	if obs.RequestedResource != "" {
		preview["requested_resource"], preview["request_identity_only"] = obs.RequestedResource, true
	}
	data, _ := json.Marshal(preview)
	if len(untrustedPluginDataBlock("", data)) > 700 {
		delete(preview, "first_record_preview")
		data, _ = json.Marshal(preview)
	}
	return untrustedPluginDataBlock("", data)
}

func applyReadObservation(evidence pluginCallEvidence, obs *readObservation) pluginCallEvidence {
	if obs == nil || evidence.IsError {
		return evidence
	}
	evidence.Observation = obs
	if obs.Kind == "ops_control_descriptor" {
		// Keep the full input schema available to the executing planner. The
		// durable projection is only metadata, never a grant or cached schema.
		return evidence
	}
	if strings.TrimSpace(evidence.Text) == "" {
		evidence.Text = string(evidence.Structured)
	}
	evidence.Structured, _ = json.Marshal(obs)
	return evidence
}

func (a *application) normalizeExecutedPluginEvidence(ctx context.Context, ws string, act action, raw json.RawMessage) (pluginCallEvidence, error) {
	evidence, err := normalizePluginCallResult(raw)
	if err != nil {
		return pluginCallEvidence{}, err
	}
	return applyReadObservation(evidence, a.observeCanonicalRead(ctx, ws, act, raw)), nil
}
