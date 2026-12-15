package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

func toolEvidenceOrigin(actionName, pluginID, tool string) string {
	if actionName != "plugin" {
		return "native_action"
	}
	if pluginID == builtinPluginID && isBuiltinTool(tool) {
		return "native_tool"
	}
	return "connected_plugin"
}

func (a *application) inspectCoordinatorTask(ctx context.Context, current task, target string, offset int) (any, error) {
	if _, err := a.coordinatorOwner(ctx, current); err != nil {
		return nil, err
	}
	if strings.TrimSpace(target) == "" || offset < 0 {
		return nil, errInvalid
	}
	var bot, root, status, outcome, summary, code string
	var depth int
	var callback bool
	var created time.Time
	var completed *time.Time
	err := a.db.pool.QueryRow(ctx, `SELECT bot_id,root_id,status,outcome,result_summary,error_code,depth,is_callback,created_at,completed_at
FROM bot_tasks WHERE workspace_id=$1 AND id=$2`, current.Workspace, target).
		Scan(&bot, &root, &status, &outcome, &summary, &code, &depth, &callback, &created, &completed)
	if err != nil {
		return nil, errInvalid
	}
	var total int
	if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2", current.Workspace, target).Scan(&total); err != nil {
		return nil, err
	}
	if offset > total {
		return nil, errInvalid
	}
	rows, err := a.db.pool.Query(ctx, `SELECT id,action,plugin_id,tool,status,summary,created_at,COALESCE(evidence->>'requested_inner_tool',''),COALESCE(evidence->'read_observation','null'::jsonb)
FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 ORDER BY created_at,id LIMIT 4 OFFSET $3`, current.Workspace, target, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	receipts := []map[string]any{}
	result := map[string]any{"source": "workspace_database", "observed_at": time.Now().UTC(), "task_id": target, "bot_id": bot, "root_id": root, "status": status, "outcome": outcome, "result_summary": truncateUTF8Prefix(summary, 1000), "error_code": code, "depth": depth, "callback": callback, "created_at": created, "completed_at": completed, "receipt_count": total, "offset": offset}
	page := func(items []map[string]any) {
		result["receipts"] = items
		result["next_offset"] = offset + len(items)
		result["has_more"] = offset+len(items) < total
	}
	for rows.Next() {
		var id, actionName, plugin, tool, receiptStatus, text, requestedInner string
		var executed time.Time
		var observation json.RawMessage
		if err = rows.Scan(&id, &actionName, &plugin, &tool, &receiptStatus, &text, &executed, &requestedInner, &observation); err != nil {
			return nil, err
		}
		if actionName == "plugin" {
			text = "Conteúdo do provedor omitido nesta inspeção; consulte o resultado original autorizado."
		} else {
			switch actionName {
			case "delegate", "inspect_workspace", "inspect_models", "coordination_contract", "coordination_resume":
			default:
				text = "Conteúdo da ação omitido; estado e identidade preservados."
			}
		}
		// The review projection removes credential-like material while preserving
		// the actual invocation identity. No arguments, reports or tokens are read.
		raw, _ := json.Marshal(map[string]string{"summary": truncateUTF8Prefix(text, 1200)})
		clean, _ := redactApprovalRequest(raw)
		var projection map[string]string
		_ = json.Unmarshal(clean, &projection)
		row := map[string]any{"id": id, "action": actionName, "plugin_id": plugin, "tool": tool,
			"origin": toolEvidenceOrigin(actionName, plugin, tool), "status": receiptStatus, "summary": projection["summary"], "executed_at": executed}
		if safeMCPIdentifier(requestedInner, 128) {
			row["requested_inner_tool"], row["request_identity_only"] = requestedInner, true
		}
		if actionName == "plugin" && receiptStatus == "succeeded" {
			if obs := decodeReadObservation(observation); obs != nil {
				row["read_observation"] = obs
			}
		}
		candidate := append(receipts, row)
		page(candidate)
		encoded, _ := json.Marshal(result)
		if len(encoded) > 11000 && len(receipts) > 0 {
			page(receipts)
			break
		}
		if len(encoded) > 11000 {
			row["summary"] = "Resumo textual omitido pelo limite da página; estado e observação estruturada preservados."
			result["result_summary"] = ""
		}
		receipts = candidate
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	page(receipts)
	return result, nil
}
