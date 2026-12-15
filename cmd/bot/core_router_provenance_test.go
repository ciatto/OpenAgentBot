package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func controlDescriptorFixture(name string) json.RawMessage {
	body, _ := json.Marshal(map[string]any{"tool": name, "read_only": false, "description": "private-description-sentinel", "input_schema": map[string]any{"type": "object", "properties": map[string]any{"repo": map[string]string{"type": "string", "description": "private-schema-sentinel"}}}})
	raw, _ := json.Marshal(map[string]any{"structuredContent": json.RawMessage(body)})
	return raw
}

func descriptorMCP(t *testing.T, descriptor json.RawMessage) *http.Client {
	return &http.Client{Transport: coordinatorTransport(func(req *http.Request) (*http.Response, error) {
		var call struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Fatal(err)
		}
		result := json.RawMessage(`{"supportedVersions":["2026-07-28"]}`)
		if call.Method == "tools/call" {
			result = descriptor
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
}

func TestCoreRouterReceiptsReuseServerObservedDescriptorsWithoutGrants(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	catalog := `[{"name":"ops.describe_tool","inputSchema":{"type":"object"}},{"name":"ops.invoke_read","inputSchema":{"type":"object"}},{"name":"ops.invoke","inputSchema":{"type":"object"}}]`
	if _, err := f.a.db.pool.Exec(ctx, `UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools=$3::jsonb,grants=jsonb_build_object($4::text,jsonb_build_array('ops.describe_tool','ops.invoke_read')) WHERE workspace_id=$1 AND id=$2`, f.ws, plugin, catalog, f.bot.ID); err != nil {
		t.Fatal(err)
	}
	describe := action{Action: "plugin", PluginID: plugin, Tool: "ops.describe_tool", Arguments: json.RawMessage(`{"tool":"github.create_branch"}`)}
	write := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke", Arguments: json.RawMessage(`{"tool":"github.create_branch","arguments":{"repo":"private-repo-sentinel","token":"private-token-sentinel"}}`)}
	if identity := f.a.routerReceiptIdentity(ctx, f.ws, write); len(identity) != 0 {
		t.Fatal("unobserved name became provenance")
	}
	raw, err := f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, describe.Tool, describe.Arguments, nil, descriptorMCP(t, controlDescriptorFixture("github.create_branch")))
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := f.a.normalizeExecutedPluginEvidence(ctx, f.ws, describe, raw)
	if err != nil || evidence.Observation == nil || !strings.Contains(string(evidence.Structured), "input_schema") {
		t.Fatalf("descriptor/schema lost: %+v %v", evidence, err)
	}
	if err = f.a.recordActionReceipt(ctx, tk, "ciatto", 0, describe, "succeeded", "private-provider-report-sentinel", 0, "", evidence.Observation); err != nil {
		t.Fatal(err)
	}
	id, err := f.a.reservePluginIntent(ctx, tk, "ciatto", 1, write, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.a.finishPluginIntent(ctx, tk, id, "unknown", "transport timeout", 0); err != nil {
		t.Fatal(err)
	}
	read := write
	read.Tool = "ops.invoke_read"
	if err = f.a.recordActionReceipt(ctx, tk, "ciatto", 2, read, "failed", "private-provider-report-sentinel", 0, ""); err != nil {
		t.Fatal(err)
	}
	inspected, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	rows := inspected.(map[string]any)["receipts"].([]map[string]any)
	if len(rows) != 3 || rows[1]["requested_inner_tool"] != "github.create_branch" || rows[1]["request_identity_only"] != true || rows[1]["status"] != "unknown" || rows[2]["requested_inner_tool"] != "github.create_branch" {
		t.Fatalf("core identity lost: %#v", rows)
	}
	encoded, _ := json.Marshal(inspected)
	for _, secret := range []string{"private-description-sentinel", "private-schema-sentinel", "private-repo-sentinel", "private-token-sentinel", "private-provider-report-sentinel", "properties"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("descriptor inspection leaked %s", secret)
		}
	}
	replay, err := f.a.receiptContext(ctx, tk)
	if err != nil || !strings.Contains(replay, "requested_inner_tool=github.create_branch (request identity only)") {
		t.Fatalf("replay identity lost: %s %v", replay, err)
	}
	if state, err := f.a.actionReplayGuard(ctx, tk, write); err != nil || state != "outcome_unknown" {
		t.Fatalf("uncertain write reconciled by metadata: %s %v", state, err)
	}
	for _, tool := range []string{"github.create_branch", "ops.invoke"} {
		if _, err = f.a.callPluginWithClient(ctx, f.ws, f.bot.ID, plugin, tool, write.Arguments, nil, coordinatorMCP(t, nil)); !errors.Is(err, errPluginNotExecuted) {
			t.Fatalf("descriptor expanded grant for %s: %v", tool, err)
		}
	}
	otherPlugin := coordinatorPlugin(t, f)
	alien := write
	alien.PluginID = otherPlugin
	if got := f.a.routerReceiptIdentity(ctx, f.ws, alien); len(got) != 0 {
		t.Fatal("descriptor crossed plugin connection")
	}
	if got := f.a.routerReceiptIdentity(ctx, newID("foreign"), write); len(got) != 0 {
		t.Fatal("descriptor crossed workspace")
	}
	if _, err = f.a.db.pool.Exec(ctx, `UPDATE bot_action_receipts SET created_at=now()-interval '25 hours' WHERE workspace_id=$1 AND task_id=$2 AND tool='ops.describe_tool'`, f.ws, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.a.routerReceiptIdentity(ctx, f.ws, write); len(got) != 0 {
		t.Fatal("expired metadata reused")
	}
}

func TestControlDescriptorProjectionRejectsUnboundOrMalformedMetadata(t *testing.T) {
	f, _, _ := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	if _, err := f.a.db.pool.Exec(ctx, `UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp' WHERE workspace_id=$1 AND id=$2`, f.ws, plugin); err != nil {
		t.Fatal(err)
	}
	act := action{Action: "plugin", PluginID: plugin, Tool: "ops.describe_tool", Arguments: json.RawMessage(`{"tool":"github.get_tree"}`)}
	good := controlDescriptorFixture("github.get_tree")
	obs := f.a.observeCanonicalRead(ctx, f.ws, act, good)
	encoded, _ := json.Marshal(obs)
	if obs == nil || decodeReadObservation(encoded) == nil || obs.Source != "canonical_ops_descriptor" || len(obs.Records[0]["input_schema_sha256"]) != 64 {
		t.Fatalf("invalid descriptor projection: %s", encoded)
	}
	for _, bad := range []json.RawMessage{
		controlDescriptorFixture("github.other"),
		json.RawMessage(`{"isError":true,"structuredContent":{"tool":"github.get_tree","read_only":true,"input_schema":{"type":"object"}}}`),
		json.RawMessage(`{"structuredContent":{"tool":"github.get_tree","read_only":null,"input_schema":{"type":"object"}}}`),
		json.RawMessage(`{"structuredContent":{"tool":"github.get_tree","read_only":true,"input_schema":null}}`),
		json.RawMessage(`{"structuredContent":{"tool":"github.get_tree","tool":"github.other","read_only":true,"input_schema":{"type":"object"}}}`),
	} {
		if got := f.a.observeCanonicalRead(ctx, f.ws, act, bad); got != nil {
			t.Fatalf("unbound descriptor accepted: %s", bad)
		}
	}
	for _, badArgs := range []string{`{"tool":"github.get_tree","tool":"github.other"}`, `{"tool":"Bearer private secret"}`} {
		bad := act
		bad.Arguments = json.RawMessage(badArgs)
		if got := f.a.observeCanonicalRead(ctx, f.ws, bad, good); got != nil {
			t.Fatal("unsafe descriptor request accepted")
		}
	}
	for _, endpoint := range []string{"https://example.com/mcp", "https://ops.ciatto.app/mcp?tools=core"} {
		if _, err := f.a.db.pool.Exec(ctx, `UPDATE bot_plugins SET endpoint=$3 WHERE workspace_id=$1 AND id=$2`, f.ws, plugin, endpoint); err != nil {
			t.Fatal(err)
		}
		if got := f.a.observeCanonicalRead(ctx, f.ws, act, good); got != nil {
			t.Fatal("noncanonical descriptor accepted")
		}
	}
}
