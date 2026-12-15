package main

import (
	"context"
	"encoding/json"
)

// Keep only a requested tool identity advertised or successfully described by
// canonical Ops. Descriptor metadata never authorizes execution or replay.
// Never copy nested arguments or mistake this projection for execution proof.
func (a *application) routerReceiptIdentity(ctx context.Context, ws string, act action) map[string]any {
	out := map[string]any{}
	if act.Action != "plugin" || (act.Tool != "ops.invoke_read" && act.Tool != "ops.invoke") || rejectDuplicateJSONKeys(act.Arguments) != nil {
		return out
	}
	var args struct {
		Tool string `json:"tool"`
	}
	if json.Unmarshal(act.Arguments, &args) != nil || !safeMCPIdentifier(args.Tool, 128) {
		return out
	}
	var endpoint string
	var raw json.RawMessage
	if a.db.pool.QueryRow(ctx, "SELECT endpoint,tools FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, act.PluginID).Scan(&endpoint, &raw) != nil || !canonicalCiattoOpsEndpoint(endpoint) {
		return out
	}
	var catalog []PluginTool
	if json.Unmarshal(raw, &catalog) != nil {
		return out
	}
	for _, tool := range catalog {
		if tool.Name == args.Tool {
			out["requested_inner_tool"] = args.Tool
			out["request_identity_only"] = true
			break
		}
	}
	if len(out) != 0 {
		return out
	}
	// Core profiles advertise only routers. Reuse bounded metadata captured
	// from successful descriptions in this workspace/connection; no new network
	// call, request arguments, provider report, or inferred operation name.
	var descriptor json.RawMessage
	err := a.db.pool.QueryRow(ctx, `SELECT evidence->'read_observation'
FROM bot_action_receipts WHERE workspace_id=$1 AND plugin_id=$2 AND action='plugin'
AND tool='ops.describe_tool' AND status='succeeded' AND created_at>=now()-interval '24 hours'
AND evidence->'read_observation'->'records'->0->>'tool'=$3
ORDER BY created_at DESC,id DESC LIMIT 1`, ws, act.PluginID, args.Tool).Scan(&descriptor)
	if err == nil {
		obs := decodeReadObservation(descriptor)
		if obs != nil && obs.Tool == "ops.describe_tool" && obs.Kind == "ops_control_descriptor" && obs.Records[0]["tool"] == args.Tool {
			out["requested_inner_tool"] = args.Tool
			out["request_identity_only"] = true
		}
	}
	return out
}
