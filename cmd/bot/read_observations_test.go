package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func deploymentObservationFixture(t *testing.T, count int) json.RawMessage {
	t.Helper()
	rows := []map[string]any{}
	for i := 0; i < count; i++ {
		rows = append(rows, map[string]any{"deployment_uuid": fmt.Sprintf("deploy_%03d", i), "application_id": "473", "application_name": "Cláusula " + strings.Repeat("x", 180), "commit": fmt.Sprintf("%040x", i+1), "status": "finished", "created_at": fmt.Sprintf("2026-11-%02dT12:00:00Z", i+1), "finished_at": fmt.Sprintf("2026-11-%02dT12:01:00Z", i+1), "updated_at": "2026-11-04T12:01:00Z", "server_id": 24, "server_name": "Lab " + strings.Repeat("b", 180), "rollback": false, "logs": strings.Repeat("private-provider-report-sentinel ", 200), "credential": "credential-sentinel"})
	}
	body, _ := json.Marshal(map[string]any{"count": 30, "deployments": rows})
	raw, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(body)}}, "structuredContent": json.RawMessage(body)})
	return raw
}

func TestReadObservationsSurviveShortReceiptsAndPagedCoordinatorInspection(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	if _, err := f.a.db.pool.Exec(ctx, `UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools='[{"name":"ops.invoke_read","inputSchema":{"type":"object"}}]'::jsonb,grants=jsonb_build_object($3::text,jsonb_build_array('ops.invoke_read')) WHERE workspace_id=$1 AND id=$2`, f.ws, plugin, f.bot.ID); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke_read", Arguments: json.RawMessage(`{"tool":"coolify.application_deployments","arguments":{"uuid":"mqhtjapz2aswv4zutgzstxxi"}}`)}
	providerCalls := 0
	client := &http.Client{Transport: coordinatorTransport(func(req *http.Request) (*http.Response, error) {
		var request struct {
			Method string `json:"method"`
		}
		if json.NewDecoder(req.Body).Decode(&request) != nil {
			t.Fatal("bad MCP request")
		}
		result := json.RawMessage(`{"supportedVersions":["2026-07-28"]}`)
		if request.Method == "tools/call" {
			providerCalls++
			result = deploymentObservationFixture(t, 2)
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	raw, err := f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, act.Tool, act.Arguments, nil, client)
	if err != nil || providerCalls != 1 {
		t.Fatalf("authorized MCP read failed: %v", err)
	}
	evidence, err := f.a.normalizeExecutedPluginEvidence(ctx, f.ws, act, raw)
	if err != nil || evidence.Observation == nil {
		t.Fatalf("missing typed observation: %v", err)
	}
	obs := evidence.Observation
	encoded, _ := json.Marshal(obs)
	if len(encoded) <= 1600 || obs.ObservedRecords != 2 || len(obs.Records) != 2 || obs.ProviderCount == nil || *obs.ProviderCount != 30 || obs.RuntimeRevisionVerified || obs.RequestedResource != "mqhtjapz2aswv4zutgzstxxi" || !obs.RequestIdentityOnly {
		t.Fatalf("fixture does not exercise short-receipt loss: %s", encoded)
	}
	for step := 0; step < 6; step++ {
		if err = f.a.recordActionReceipt(ctx, tk, "ciatto", step, act, "succeeded", pluginEvidenceSummary(plugin, act.Tool, evidence), 0, "", obs); err != nil {
			t.Fatal(err)
		}
	}
	var summary string
	var stored json.RawMessage
	if err = f.a.db.pool.QueryRow(ctx, "SELECT summary,evidence->'read_observation' FROM bot_action_receipts WHERE workspace_id=$1 AND task_id=$2 AND action='plugin' ORDER BY created_at,id LIMIT 1", f.ws, tk.ID).Scan(&summary, &stored); err != nil {
		t.Fatal(err)
	}
	if len(summary) > 1600 || decodeReadObservation(stored) == nil || !strings.Contains(string(stored), "2026-11-02T12:01:00Z") {
		t.Fatal("complete selected facts did not survive short summary")
	}
	seen, offset, pages := map[string]bool{}, 0, 0
	for {
		result, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "inspect_task", Target: tk.ID, Offset: offset}, 20)
		if err != nil {
			t.Fatal(err)
		}
		data := result.(map[string]any)
		pageRaw, _ := json.Marshal(data)
		if len(pageRaw) > 11000 || strings.Contains(string(pageRaw), "private-provider-report-sentinel") || strings.Contains(string(pageRaw), "credential-sentinel") || strings.Contains(string(pageRaw), "arguments") {
			t.Fatalf("unsafe/oversized inspection: %s", pageRaw)
		}
		rows := data["receipts"].([]map[string]any)
		for _, row := range rows {
			id := row["id"].(string)
			if seen[id] {
				t.Fatal("inspection repeated a receipt")
			}
			seen[id] = true
			if observation, ok := row["read_observation"].(*readObservation); ok {
				if len(observation.Records) != 2 || observation.Records[1]["status"] != "finished" || observation.Records[1]["finished_at"] != "2026-11-02T12:01:00Z" {
					t.Fatal("second deployment facts were lost")
				}
			} else {
				t.Fatal("inspection omitted a new typed observation")
			}
		}
		pages++
		if data["has_more"] == false {
			break
		}
		next := data["next_offset"].(int)
		if next <= offset {
			t.Fatal("pagination did not advance")
		}
		offset = next
	}
	if len(seen) != 6 || pages < 2 || providerCalls != 1 {
		t.Fatalf("inspection omitted receipt or paging: seen=%d pages=%d", len(seen), pages)
	} // Six durable receipt fixtures; inspection performs no provider reread.
	contextText, err := f.a.receiptContext(ctx, tk)
	if err != nil || !strings.Contains(contextText, "complete_selected_records_via_inspect_task") || !strings.Contains(contextText, strings.Repeat("0", 39)+"1") || strings.Contains(contextText, "credential-sentinel") {
		t.Fatalf("replay context lost typed facts: %s %v", contextText, err)
	}
	handoff := f.a.taskHandoffEvidence(ctx, tk)
	if !strings.Contains(handoff, "finished") || !strings.Contains(handoff, "complete_selected_records_via_inspect_task") || strings.Contains(handoff, "private-provider-report-sentinel") {
		t.Fatalf("handoff lost recoverable facts: %s", handoff)
	}
	foreign := tk
	foreign.Workspace = newID("foreign")
	if _, err = f.a.inspectCoordinatorTask(ctx, foreign, tk.ID, 0); err == nil {
		t.Fatal("cross-workspace observation leaked")
	}
	worker := tk
	worker.BotID = f.bot.ID
	if _, err = f.a.inspectCoordinatorTask(ctx, worker, tk.ID, 0); err == nil {
		t.Fatal("specialist gained coordinator inspection")
	}
}

func TestReadObservationCannotBeForgedByProviderMetadataOrOtherEndpoints(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	act := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke_read", Arguments: json.RawMessage(`{"tool":"coolify.application_deployments"}`)}
	raw := deploymentObservationFixture(t, 2)
	if evidence, err := f.a.normalizeExecutedPluginEvidence(ctx, f.ws, act, raw); err != nil || evidence.Observation != nil {
		t.Fatalf("third party produced a trusted observation: %v", err)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp' WHERE workspace_id=$1 AND id=$2", f.ws, plugin); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{"tool":"coolify.application_deployments","tool":"other.read"}`, `{"tool":"github.get_repo"}`} {
		bad := act
		bad.Arguments = json.RawMessage(args)
		if f.a.observeCanonicalRead(ctx, f.ws, bad, raw) != nil {
			t.Fatal("unsupported/ambiguous destination accepted")
		}
	}
	bad := act
	bad.Tool = "ops.invoke"
	if f.a.observeCanonicalRead(ctx, f.ws, bad, raw) != nil {
		t.Fatal("effectful router became typed read proof")
	}
	errorRaw := json.RawMessage(`{"isError":true,"structuredContent":{"count":0,"deployments":[]},"read_observation":{"source":"canonical_coolify_read"}}`)
	if obs := f.a.observeCanonicalRead(ctx, f.ws, act, errorRaw); obs != nil {
		t.Fatal("provider error became positive evidence")
	}
	if err := f.a.recordActionReceipt(ctx, tk, "ciatto", 1, act, "succeeded", "legacy opaque provider report", 0, ""); err != nil {
		t.Fatal(err)
	}
	result, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range result.(map[string]any)["receipts"].([]map[string]any) {
		if row["read_observation"] != nil {
			t.Fatal("legacy receipt was fabricated")
		}
	}
}

func TestReadObservationSelectsConfigurationWithoutURLCredentialsOrRuntimeClaims(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"uuid": "app_actual", "git_commit_sha": "HEAD", "git_repository": "https://user:repo-secret-sentinel@github.com/ciatto/clausula.ai?token=repo-secret-sentinel", "fqdn": "https://user:url-secret-sentinel@api.clausula.ai?token=url-secret-sentinel#url-secret-sentinel", "status": "running:healthy", "container_present": true, "environment_id": 33, "docker_compose_raw": "compose-secret-sentinel", "http_basic_auth_password": "password-secret-sentinel"})
	raw, _ := json.Marshal(map[string]any{"content": []any{}, "structuredContent": json.RawMessage(body)})
	obs := projectReadObservation("coolify.get_application", raw)
	if obs == nil || obs.Records[0]["git_commit_sha"] != "HEAD" || obs.RuntimeRevisionVerified {
		t.Fatal("configuration/revision semantics lost")
	}
	encoded, _ := json.Marshal(obs)
	for _, secret := range []string{"repo-secret-sentinel", "url-secret-sentinel", "compose-secret-sentinel", "password-secret-sentinel"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("configuration secret survived: %s", secret)
		}
	}
	obs.RuntimeRevisionVerified = true
	encoded, _ = json.Marshal(obs)
	if decodeReadObservation(encoded) != nil {
		t.Fatal("persisted record could assert unproven runtime revision")
	}
	large := projectReadObservation("coolify.application_deployments", deploymentObservationFixture(t, 12))
	encoded, _ = json.Marshal(large)
	if large == nil || !large.RecordsOmitted || len(encoded) > maxReadObservationBytes || decodeReadObservation(encoded) == nil {
		t.Fatal("observation coverage/size bounds lost")
	}
	if preview := compactReadObservation(large); len(preview) > 700 || !strings.HasSuffix(preview, untrustedPluginEnd) {
		t.Fatal("handoff observation framing lost")
	}
}

func TestPluginSummaryBoundsEscapedTextWithoutBreakingEvidenceFrames(t *testing.T) {
	evidence := pluginCallEvidence{Text: strings.Repeat("\x00\\\n", 12000), Structured: json.RawMessage(`{"commit":"abc","status":"finished"}`), RawResultBytes: 100000}
	summary := pluginEvidenceSummary("ops", "read", evidence)
	if len(summary) > 12000 || !strings.HasSuffix(summary, untrustedPluginEnd) || !strings.Contains(summary, "truncated=true") || !strings.Contains(summary, `"status":"finished"`) {
		t.Fatal("bounded summary lost structured facts or trust boundary")
	}
}
