package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

type githubWorkflowReadTransport struct {
	calls int
	last  map[string]any
	fail  bool
}

func (m *githubWorkflowReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	var payload map[string]any
	_ = json.Unmarshal(body, &payload)
	method, _ := payload["method"].(string)
	reply := map[string]any{}
	if method == "server/discover" {
		reply = map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}}
	} else if method == "tools/call" {
		m.calls++
		params, _ := payload["params"].(map[string]any)
		m.last = params
		result := map[string]any{"structuredContent": map[string]any{
			"number": 71, "title": "Verified remote issue", "state": "open",
			"html_url": "https://github.com/ciatto/ciatto-bot/issues/71",
		}}
		if m.fail {
			result["isError"] = true
		}
		reply = map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
	} else {
		reply = map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}}
	}
	b, _ := json.Marshal(reply)
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b)), Request: req}, nil
}

func TestWorkflowGitHubReadCallsGrantedCanonicalOpsWithoutWrites(t *testing.T) {
	app, _, _ := testParityApp(t)
	ctx := context.Background()
	var ws string
	if err := app.db.pool.QueryRow(ctx, "SELECT id FROM bot_workspaces ORDER BY created_at LIMIT 1").Scan(&ws); err != nil {
		t.Fatal(err)
	}
	// A freshly initialized local test tenancy fixture has a coordinator that
	// may be "ciatto" rather than a named provider account.
	plugin := newID("plugin")
	sealed, err := app.db.seal("", ws+":"+plugin)
	if err != nil {
		t.Fatal(err)
	}
	catalog := `[{"name":"ops.invoke_read","inputSchema":{"type":"object"}}]`
	_, err = app.db.pool.Exec(ctx, `INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants,enabled)
 VALUES($1,$2,'Ops Read','https://ops.ciatto.app/mcp','none',$3,$4::jsonb,'{"ciatto":["ops.invoke_read"]}'::jsonb,true)`, ws, plugin, sealed, catalog)
	if err != nil {
		t.Fatal(err)
	}
	workflowID := newID("wf")
	_, err = app.db.pool.Exec(ctx, `INSERT INTO bot_workflows(workspace_id,id,name,bot_id,trigger_kind,trigger_config,github_config,nodes,edges)
 VALUES($1,$2,'Read-only inspection','ciatto','github','{}'::jsonb,'{"repositories":["ciatto/ciatto-bot"]}'::jsonb,'[]'::jsonb,'[]'::jsonb)`, ws, workflowID)
	if err != nil {
		t.Fatal(err)
	}
	node := workflows.Node{Kind: "github", Config: map[string]any{"action": "get_issue", "repo": "ciatto/ciatto-bot", "plugin_id": plugin, "issue_number": 71}}
	transport := &githubWorkflowReadTransport{}
	client := &http.Client{Transport: transport}
	output, err := app.workflowGithubReadWithClient(ctx, ws, workflowID, "ciatto", "manual", node, nil, client)
	if err != nil || !strings.Contains(output, `"status":"verified_read"`) {
		t.Fatalf("verified read failed: %s %v", output, err)
	}
	if transport.calls != 1 {
		t.Fatalf("expected exactly one real MCP tools/call, got %d", transport.calls)
	}
	if transport.last["name"] != "ops.invoke_read" {
		t.Fatalf("not canonical read route: %v", transport.last["name"])
	}
	arguments, _ := transport.last["arguments"].(map[string]any)
	if arguments["tool"] != "github.get_issue" {
		t.Fatalf("unexpected tool: %v", arguments)
	}
	inner, _ := arguments["arguments"].(map[string]any)
	if inner["owner"] != "ciatto" || inner["repo"] != "ciatto-bot" || inner["issue_number"] != float64(71) {
		t.Fatalf("unexpected arguments: %#v", inner)
	}
	// No grants: the same signed workflow may never borrow the service token.
	_, err = app.db.pool.Exec(ctx, "UPDATE bot_plugins SET grants='{}'::jsonb WHERE workspace_id=$1 AND id=$2", ws, plugin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.workflowGithubReadWithClient(ctx, ws, workflowID, "ciatto", "manual", node, nil, client)
	if err == nil || transport.calls != 1 {
		t.Fatalf("grant revocation did not stop connector invocation: %d %v", transport.calls, err)
	}
	// Restore read grant but change the stored endpoint: reject an impersonator
	// even if it advertises a tool named ops.invoke_read.
	_, err = app.db.pool.Exec(ctx, "UPDATE bot_plugins SET grants='{\"ciatto\":[\"ops.invoke_read\"]}'::jsonb,endpoint='https://not-ops.example/mcp' WHERE workspace_id=$1 AND id=$2", ws, plugin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.workflowGithubReadWithClient(ctx, ws, workflowID, "ciatto", "manual", node, nil, client)
	if err == nil || transport.calls != 1 {
		t.Fatalf("endpoint impersonation not blocked: %d %v", transport.calls, err)
	}
}
