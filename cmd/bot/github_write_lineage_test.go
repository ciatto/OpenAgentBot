package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func relatedGithubRun(t *testing.T, fx githubWriteFixture, parent string) string {
	t.Helper()
	id := newID("wfrun")
	input, _ := json.Marshal(fx.input)
	_, err := fx.f.a.db.pool.Exec(t.Context(), `
 INSERT INTO bot_workflow_runs(workspace_id,id,workflow_id,status,pending_node_id,workflow_version,input_json,trigger_source,resumed_from_run_id)
 VALUES($1,$2,$3,'awaiting_approval','apv',1,$4,'github:pull_request',$5)`, fx.f.ws, id, fx.wf, input, parent)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestGithubWriteRetryFamilyCannotReapproveAfterUncertainProvider(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	a, ctx := fx.f.a, t.Context()
	sibling := relatedGithubRun(t, fx, fx.run)
	nested := relatedGithubRun(t, fx, sibling)
	if err := a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, sibling, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	transport := &githubWriteTransport{errorResult: true}
	if _, err := a.workflowGithubWriteWithClient(ctx, fx.f.ws, fx.wf, "ciatto", sibling, fx.source, fx.node, fx.input, &http.Client{Transport: transport}); err == nil || transport.calls != 1 {
		t.Fatalf("expected one uncertain dispatch: %v calls=%d", err, transport.calls)
	}
	for _, run := range []string{fx.run, sibling, nested} {
		if err := a.githubWriteRecoveryAllowed(ctx, fx.f.ws, fx.wf, run); err == nil {
			t.Fatalf("recovery not fenced for %s", run)
		}
		if _, err := a.resumeWorkflowRunInternal(ctx, fx.f.ws, fx.wf, run, "resume", ""); err == nil {
			t.Fatal("ordinary resume bypassed receipt fence")
		}
	}
	for _, run := range []string{fx.run, nested} {
		if err := a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, run, "apv", fx.hash); err == nil || !strings.Contains(err.Error(), "LINEAGE_ALREADY_APPROVED") {
			t.Fatalf("new approval bypassed family fence: %v", err)
		}
	}
	receipts, err := a.githubWriteReceipts(ctx, fx.f.ws, fx.wf)
	if err != nil || len(receipts) != 1 || receipts[0].Status != "unknown" || receipts[0].ApprovalRunID != sibling || receipts[0].ExternalID != "" {
		t.Fatalf("wrong receipt: %+v %v", receipts, err)
	}
}

func TestGithubWriteConcurrentSiblingApprovalOneGrant(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	a, ctx := fx.f.a, t.Context()
	left, right := relatedGithubRun(t, fx, fx.run), relatedGithubRun(t, fx, fx.run)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{left, right} {
		wg.Add(1)
		go func(run string) {
			defer wg.Done()
			results <- a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, run, "apv", fx.hash)
		}(id)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !strings.Contains(err.Error(), "LINEAGE_ALREADY_APPROVED") {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatalf("expected one accepted approval, got %d", accepted)
	}
	receipts, err := a.githubWriteReceipts(ctx, fx.f.ws, fx.wf)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("multiple grants: %+v %v", receipts, err)
	}
	// A different independent execution family must not be globally frozen.
	independent := relatedGithubRun(t, fx, "")
	if err := a.githubWriteRecoveryAllowed(ctx, fx.f.ws, fx.wf, independent); err != nil {
		t.Fatal(err)
	}
}

func TestGithubReceiptLedgerOwnerOnlyAndScoped(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	a, ctx := fx.f.a, t.Context()
	if err := a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", fx.hash); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/workflows/"+fx.wf+"/runs", nil)
	req.SetPathValue("id", fx.wf)
	recorder := httptest.NewRecorder()
	a.workflowRunsHTTP(recorder, req, fx.f.owner)
	var result struct {
		Receipts []githubWriteReceiptView `json:"github_write_receipts"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || recorder.Code != 200 || len(result.Receipts) != 1 || result.Receipts[0].RequestHash != fx.hash {
		t.Fatalf("missing ledger: %d %s", recorder.Code, recorder.Body.String())
	}
	member := fx.f.owner
	member.role = "member"
	recorder = httptest.NewRecorder()
	a.workflowRunsHTTP(recorder, req, member)
	if strings.Contains(recorder.Body.String(), "github_write_receipts") {
		t.Fatal("non-owner saw receipt ledger")
	}
	foreign := testActor(t, a)
	entries, err := a.githubWriteReceipts(ctx, foreign.workspace, fx.wf)
	if err != nil || len(entries) != 0 {
		t.Fatalf("foreign ledger leaked: %+v %v", entries, err)
	}
}
