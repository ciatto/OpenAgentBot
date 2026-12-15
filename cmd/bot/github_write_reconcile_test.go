package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"
)

type reconcileReadTransport struct {
	response     json.RawMessage
	calls        int
	router, tool string
}

func (m *reconcileReadTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	var msg struct {
		Method string
		Params struct {
			Name      string
			Arguments map[string]any
		}
	}
	_ = json.Unmarshal(b, &msg)
	var result any = map[string]any{}
	if msg.Method == "tools/call" {
		m.calls++
		m.router = msg.Params.Name
		m.tool, _ = msg.Params.Arguments["tool"].(string)
		result = m.response
	}
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(payload)), Request: r}, nil
}
func TestGithubReconcileExactExternalEvidence(t *testing.T) {
	for _, action := range []string{"create_issue", "comment_pr"} {
		t.Run(action, func(t *testing.T) {
			fx := prepareGitHubWriteFixture(t, action)
			a, ctx := fx.f.a, t.Context()
			if err := a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
				t.Fatal(err)
			}
			_, err := a.db.pool.Exec(ctx, `UPDATE bot_plugins SET tools='[{"name":"ops.invoke","inputSchema":{"type":"object"}},{"name":"ops.invoke_read","inputSchema":{"type":"object"}}]'::jsonb,grants='{"ciatto":["ops.invoke","ops.invoke_read"]}'::jsonb WHERE workspace_id=$1 AND id=$2`, fx.f.ws, fx.plugin)
			if err != nil {
				t.Fatal(err)
			}
			writer := &githubWriteTransport{errorResult: true}
			if _, err = a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, &http.Client{Transport: writer}); err == nil || writer.calls != 1 {
				t.Fatalf("expected uncertain write: %v", err)
			}
			req, err := githubWorkflowWritePlan(fx.node, fx.input, fx.source, githubWorkflowConfig{Repositories: []string{"ciatto/ciatto-bot"}}, fx.wf, 1)
			if err != nil {
				t.Fatal(err)
			}
			number := 71
			url := "https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-74212"
			if action == "create_issue" {
				number = 99
				url = "https://github.com/ciatto/ciatto-bot/issues/99"
			}
			obj := map[string]any{"id": "74212", "number": number, "title": req.Title, "body": githubWriteMarkedBody(req.Body, fx.run, fx.hash), "html_url": url, "created_at": time.Now().UTC().Format(time.RFC3339)}
			wrap := func() json.RawMessage {
				var data any = obj
				if action == "comment_pr" {
					data = map[string]any{"comments": []any{obj}, "count": 1}
				}
				b, _ := json.Marshal(map[string]any{"structuredContent": data})
				return b
			}
			reader := &reconcileReadTransport{response: wrap()}
			client := &http.Client{Transport: reader}
			in := githubReconcileInput{ApprovalRunID: fx.run, NodeID: fx.node.ID, RequestHash: fx.hash, IssueNumber: number, ExternalID: "74212", Page: 1}
			member := fx.f.owner
			member.role = "member"
			if _, err = a.reconcileGithubWriteWithClient(ctx, member, fx.wf, in, client); err == nil || reader.calls != 0 {
				t.Fatal("non-owner reached connector")
			}
			obj["body"] = req.Body
			reader.response = wrap()
			if _, err = a.reconcileGithubWriteWithClient(ctx, fx.f.owner, fx.wf, in, client); err == nil {
				t.Fatal("unmarked body accepted")
			}
			obj["body"] = githubWriteMarkedBody(req.Body, fx.run, fx.hash)
			obj["created_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
			reader.response = wrap()
			if _, err = a.reconcileGithubWriteWithClient(ctx, fx.f.owner, fx.wf, in, client); err == nil {
				t.Fatal("old object accepted")
			}
			obj["created_at"] = time.Now().UTC().Format(time.RFC3339)
			obj["html_url"] = "https://github.com/other/private/issues/99"
			reader.response = wrap()
			if _, err = a.reconcileGithubWriteWithClient(ctx, fx.f.owner, fx.wf, in, client); err == nil {
				t.Fatal("foreign receipt accepted")
			}
			obj["html_url"] = url
			reader.response = wrap()
			receipt, err := a.reconcileGithubWriteWithClient(ctx, fx.f.owner, fx.wf, in, client)
			expected := "github.get_issue"
			if action == "comment_pr" {
				expected = "github.list_issue_comments"
			}
			if err != nil || receipt.Status != "succeeded" || receipt.ExternalURL != url || reader.router != "ops.invoke_read" || reader.tool != expected || writer.calls != 1 {
				t.Fatalf("reconcile failed: %+v err=%v tool=%s/%s writes=%d", receipt, err, reader.router, reader.tool, writer.calls)
			}
			if err = a.githubWriteRecoveryAllowed(ctx, fx.f.ws, fx.wf, fx.run); err != nil {
				t.Fatal(err)
			}
			if _, err = a.reconcileGithubWriteWithClient(ctx, fx.f.owner, fx.wf, in, client); err == nil {
				t.Fatal("receipt reconciled twice")
			}
			if _, err = a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", fx.run, fx.source, fx.node, fx.input, &http.Client{Transport: writer}); err == nil || writer.calls != 1 {
				t.Fatal("reconciled write dispatched again")
			}
		})
	}
}
