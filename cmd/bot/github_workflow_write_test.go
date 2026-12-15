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

type githubWriteTransport struct {
	calls       int
	last        map[string]any
	errorResult bool
	wrongRepo   bool
	createIssue bool
}

func (m *githubWriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	content, _ := io.ReadAll(r.Body)
	var message map[string]any
	_ = json.Unmarshal(content, &message)
	method, _ := message["method"].(string)
	var reply map[string]any
	if method == "tools/call" {
		m.calls++
		m.last, _ = message["params"].(map[string]any)
		result := map[string]any{}
		if m.createIssue {
			result["structuredContent"] = map[string]any{"id": 74212, "number": 99, "html_url": "https://github.com/ciatto/ciatto-bot/issues/99"}
		} else {
			url := "https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-74212"
			if m.wrongRepo {
				url = "https://github.com/other/private/issues/71#issuecomment-74212"
			}
			result["structuredContent"] = map[string]any{"id": 74212, "html_url": url}
		}
		if m.errorResult {
			result["isError"] = true
		}
		reply = map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
	} else {
		reply = map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}}
	}
	encoded, _ := json.Marshal(reply)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(encoded)), Request: r}, nil
}

type githubWriteFixture struct {
	f      tenancyFixture
	wf     string
	run    string
	plugin string
	node   workflows.Node
	input  map[string]any
	source string
	hash   string
}

func prepareGitHubWriteFixture(t *testing.T, action string) githubWriteFixture {
	t.Helper()
	f, _, _ := coordinatorFixture(t)
	ctx := context.Background()
	plugin := newID("plugin")
	sealed, err := f.a.db.seal("", f.ws+":"+plugin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_plugins(workspace_id,id,name,endpoint,auth_type,credential,tools,grants,enabled)
 VALUES($1,$2,'Ops GitHub Writes','https://ops.ciatto.app/mcp','none',$3,
 '[{"name":"ops.invoke","inputSchema":{"type":"object"}}]'::jsonb,
 '{"ciatto":["ops.invoke"]}'::jsonb,true)`, f.ws, plugin, sealed)
	if err != nil {
		t.Fatal(err)
	}
	conf := map[string]any{"action": action, "repo": "same_as_trigger", "plugin_id": plugin}
	if action == "comment_pr" {
		conf["message"] = "CIATTO verified tests completed"
	} else {
		conf["title"] = "Automated, owner-approved triage"
		conf["body"] = "A verified issue created by test"
	}
	node := workflows.Node{ID: "gh", Kind: "github", Label: "Write GitHub", Config: conf}
	nodes := []workflows.Node{{ID: "tr", Kind: "trigger", Label: "Signed webhook"}, {ID: "apv", Kind: "approval", Label: "Owner review"}, node}
	edges := []workflows.Edge{{ID: "a", Source: "tr", Target: "apv"}, {ID: "b", Source: "apv", Target: "gh"}}
	nodesJSON, _ := json.Marshal(nodes)
	edgesJSON, _ := json.Marshal(edges)
	wf := newID("wf")
	_, err = f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_workflows(workspace_id,id,name,bot_id,trigger_kind,github_config,nodes,edges,current_version)
 VALUES($1,$2,'Approved writes','ciatto','github','{"repositories":["ciatto/ciatto-bot"]}'::jsonb,$3,$4,1)`, f.ws, wf, nodesJSON, edgesJSON)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"repository": map[string]any{"full_name": "ciatto/ciatto-bot"}, "pull_request": map[string]any{"number": float64(71)}, "_github_delivery": "dd56d6d7-c3d8-437b-a025-66e8fbc90f22"}
	inputJSON, _ := json.Marshal(input)
	run := newID("wfrun")
	_, err = f.a.db.pool.Exec(ctx, `
 INSERT INTO bot_workflow_runs(workspace_id,id,workflow_id,status,pending_node_id,workflow_version,input_json,trigger_source)
 VALUES($1,$2,$3,'awaiting_approval','apv',1,$4,'github:pull_request')`, f.ws, run, wf, inputJSON)
	if err != nil {
		t.Fatal(err)
	}
	plan, planErr := githubWorkflowWritePlan(node, input, "github:pull_request", githubWorkflowConfig{Repositories: []string{"ciatto/ciatto-bot"}}, wf, 1)
	if planErr != nil {
		t.Fatal(planErr)
	}
	return githubWriteFixture{f: f, wf: wf, run: run, plugin: plugin, node: node, input: input, source: "github:pull_request", hash: plan.RequestHash}
}

func TestGitHubWriteApprovedOnlyOnceWithDurableExternalReceipt(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	ctx := context.Background()
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	transport := &githubWriteTransport{}
	client := &http.Client{Transport: transport}
	output, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client)
	if err != nil || !strings.Contains(output, `"status":"verified_write"`) {
		t.Fatalf("real connector was not called: output=%s err=%v", output, err)
	}
	if transport.calls != 1 || transport.last["name"] != "ops.invoke" {
		t.Fatalf("wrong connector dispatch: calls=%d payload=%#v", transport.calls, transport.last)
	}
	args, _ := transport.last["arguments"].(map[string]any)
	if args["tool"] != "github.add_issue_comment" {
		t.Fatalf("wrong inner tool: %#v", args)
	}
	// The Ciatto Ops write control requires confirm=true after owner review.
	if inner, _ := args["arguments"].(map[string]any); inner["confirm"] != true {
		t.Fatal("governed Ciatto Ops write must carry confirm=true")
	}

	inner, _ := args["arguments"].(map[string]any)
	if inner["issue_number"] != float64(71) || inner["repo"] != "ciatto-bot" || inner["body"] != githubWriteMarkedBody("CIATTO verified tests completed", fx.run, fx.hash) {
		t.Fatalf("invalid routed args: %#v", inner)
	}
	if _, err = fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client); err == nil || transport.calls != 1 {
		t.Fatalf("duplicate external comment: err=%v calls=%d", err, transport.calls)
	}
	var status, externalID, externalURL, hash string
	err = fx.f.a.db.pool.QueryRow(ctx, `
 SELECT status,external_id,external_url,request_hash FROM bot_workflow_github_writes
 WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id='gh'`, fx.f.ws, fx.wf, fx.run).
		Scan(&status, &externalID, &externalURL, &hash)
	if err != nil || status != "succeeded" || externalID != "74212" || externalURL != "https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-74212" || len(hash) != 64 {
		t.Fatalf("external receipt missing: status=%s id=%s url=%s hash=%s err=%v", status, externalID, externalURL, hash, err)
	}
}

func TestGitHubWriteCannotExecuteWithoutApprovalOrAfterContentChanges(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	ctx := context.Background()
	transport := &githubWriteTransport{}
	client := &http.Client{Transport: transport}
	if _, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client); err == nil || transport.calls != 0 {
		t.Fatalf("unauthorized action allowed: %v calls=%d", err, transport.calls)
	}
	member := fx.f.owner
	member.role = "member"
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, member, fx.wf, fx.run, "apv", fx.hash); err == nil {
		t.Fatal("member approved GitHub write")
	}
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	mutated := fx.node
	mutated.Config = map[string]any{}
	for k, v := range fx.node.Config {
		mutated.Config[k] = v
	}
	mutated.Config["message"] = "the model changed the approved comment"
	if _, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, mutated, fx.input, client); err == nil || transport.calls != 0 {
		t.Fatalf("changed content escaped signed approval: %v calls=%d", err, transport.calls)
	}
	wrongRepo := fx.input
	wrongRepo = map[string]any{}
	for k, v := range fx.input {
		wrongRepo[k] = v
	}
	wrongRepo["repository"] = map[string]any{"full_name": "other/private"}
	if _, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, wrongRepo, client); err == nil || transport.calls != 0 {
		t.Fatalf("foreign repository escaped allowlist: %v calls=%d", err, transport.calls)
	}
	if _, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, "manual", fx.node, fx.input, client); err == nil || transport.calls != 0 {
		t.Fatalf("unsigned Same as trigger accepted: %v calls=%d", err, transport.calls)
	}
}

func TestGitHubWriteProviderErrorLeavesUnknownAndDoesNotRetry(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	ctx := context.Background()
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	transport := &githubWriteTransport{errorResult: true}
	client := &http.Client{Transport: transport}
	_, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client)
	if err == nil || transport.calls != 1 {
		t.Fatalf("provider failure treated as success: %v calls=%d", err, transport.calls)
	}
	var status string
	if e := fx.f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_workflow_github_writes WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id='gh'", fx.f.ws, fx.wf, fx.run).Scan(&status); e != nil || status != "unknown" {
		t.Fatalf("uncertain provider result failed to fence retry status=%q error=%v", status, e)
	}
	_, err = fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client)
	if err == nil || transport.calls != 1 {
		t.Fatalf("unknown action was resent: %v calls=%d", err, transport.calls)
	}
}

func TestGitHubCreateIssuePersistsVerifiedProviderReceipt(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "create_issue")
	ctx := context.Background()
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	transport := &githubWriteTransport{createIssue: true}
	client := &http.Client{Transport: transport}
	out, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client)
	if err != nil || !strings.Contains(out, `"number":99`) {
		t.Fatalf("issue not created: out=%s err=%v", out, err)
	}
	if transport.calls != 1 || transport.last["name"] != "ops.invoke" {
		t.Fatalf("unexpected MCP dispatch: %v calls=%d", transport.last, transport.calls)
	}
	args, _ := transport.last["arguments"].(map[string]any)
	if args["tool"] != "github.create_issue" {
		t.Fatalf("wrong inner tool: %#v", args)
	}
	inner, _ := args["arguments"].(map[string]any)
	if inner["title"] != "Automated, owner-approved triage" || inner["repo"] != "ciatto-bot" {
		t.Fatalf("wrong issue details: %#v", inner)
	}
	var status, url string
	if err = fx.f.a.db.pool.QueryRow(ctx, "SELECT status,external_url FROM bot_workflow_github_writes WHERE workspace_id=$1 AND workflow_id=$2 AND approval_run_id=$3 AND node_id='gh'", fx.f.ws, fx.wf, fx.run).Scan(&status, &url); err != nil || status != "succeeded" || url != "https://github.com/ciatto/ciatto-bot/issues/99" {
		t.Fatalf("external issue receipt not persisted: %s %s %v", status, url, err)
	}
}

func TestGitHubWriteRejectsForgedURLAndLimitsTenant(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	ctx := context.Background()
	if err := fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	transport := &githubWriteTransport{wrongRepo: true}
	client := &http.Client{Transport: transport}
	if out, err := fx.f.a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client); err == nil || out != "" {
		t.Fatalf("provider forged external URL: %s %v", out, err)
	}
	foreign := newID("ws")
	_, err := fx.f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'unrelated-org','client',$2)", foreign, newID("usr"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fx.f.a.workflowGithubWriteWithClient(ctx, foreign, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, client); err == nil || transport.calls != 1 {
		t.Fatalf("cross-tenant access reached connector: %v calls=%d", err, transport.calls)
	}
}

func TestGitHubWritePlanDeniesUntrustedActions(t *testing.T) {
	cfg := githubWorkflowConfig{Repositories: []string{"ciatto/ciatto-bot"}}
	input := map[string]any{"repository": map[string]any{"full_name": "ciatto/ciatto-bot"}, "pull_request": map[string]any{"number": float64(71)}, "_github_delivery": "dd56d6d7-c3d8-437b-a025-66e8fbc90f22"}
	base := workflows.Node{ID: "gh", Kind: "github", Config: map[string]any{"action": "comment_pr", "plugin_id": "plugin_1", "repo": "same_as_trigger", "message": "Approved review"}}
	plan, err := githubWorkflowWritePlan(base, input, "github:pull_request", cfg, "wf_1", 1)
	if err != nil || plan.RequestHash == "" || plan.Number != 71 {
		t.Fatalf("valid plan rejected: %+v %v", plan, err)
	}
	for _, tc := range []struct {
		title  string
		node   workflows.Node
		in     map[string]any
		source string
	}{
		{"unsigned same_as_trigger", base, input, "manual"},
		{"missing signed delivery", base, map[string]any{"repository": input["repository"], "pull_request": input["pull_request"]}, "github:pull_request"},
		{"unknown write action", workflows.Node{ID: "gh", Kind: "github", Config: map[string]any{"action": "delete_repo", "plugin_id": "plugin_1", "repo": "ciatto/ciatto-bot"}}, input, "manual"},
		{"unapproved repository", workflows.Node{ID: "gh", Kind: "github", Config: map[string]any{"action": "create_issue", "plugin_id": "plugin_1", "repo": "foreign/private", "title": "No"}}, input, "manual"},
		{"empty comment", workflows.Node{ID: "gh", Kind: "github", Config: map[string]any{"action": "comment_pr", "plugin_id": "plugin_1", "repo": "ciatto/ciatto-bot", "pull_number": 71}}, input, "manual"},
	} {
		if _, err := githubWorkflowWritePlan(tc.node, tc.in, tc.source, cfg, "wf_1", 1); err == nil {
			t.Fatalf("invalid %s accepted", tc.title)
		}
	}
	if plan2, err := githubWorkflowWritePlan(base, input, "github:pull_request", cfg, "wf_1", 2); err != nil || plan2.RequestHash == plan.RequestHash {
		t.Fatal("workflow revision missing from approval hash")
	}
}
