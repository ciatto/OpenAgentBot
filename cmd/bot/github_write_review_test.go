package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOwnerGitHubWriteReviewRequiresExactHashBeforeApproval(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "comment_pr")
	ctx := t.Context()
	review, err := fx.f.a.workflowGithubWriteReview(ctx, fx.f.ws, fx.wf, fx.run, "apv")
	if err != nil || review == nil || review.RequestHash != fx.hash ||
		review.Repository != "ciatto/ciatto-bot" || review.Action != "comment_pr" || review.TargetNumber != 71 ||
		review.Body != "CIATTO verified tests completed" {
		t.Fatalf("owner preview differs from authorized request: %+v err=%v", review, err)
	}
	if err = fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", ""); err == nil {
		t.Fatal("blind owner approval accepted")
	}
	if err = fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", strings.Repeat("0", 64)); err == nil {
		t.Fatal("stale or substituted preview hash accepted")
	}
	var count int
	if err = fx.f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_workflow_github_writes WHERE workspace_id=$1 AND workflow_id=$2", fx.f.ws, fx.wf).Scan(&count); err != nil || count != 0 {
		t.Fatalf("review mismatch created grant: %d %v", count, err)
	}
	if err = fx.f.a.approveWorkflowGithubWrite(ctx, fx.f.owner, fx.wf, fx.run, "apv", review.RequestHash); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowRunsAndV1ApprovalsExposeExactOwnerGitHubReview(t *testing.T) {
	fx := prepareGitHubWriteFixture(t, "create_issue")
	ctx := t.Context()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/api/workflows/"+fx.wf+"/runs", nil)
	request.SetPathValue("id", fx.wf)
	fx.f.a.workflowRunsHTTP(recorder, request, fx.f.owner)
	if recorder.Code != 200 {
		t.Fatalf("runs query: %d %s", recorder.Code, recorder.Body.String())
	}
	var runs struct {
		Runs []workflowRunView `json:"runs"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &runs); err != nil || len(runs.Runs) != 1 {
		t.Fatalf("runs response missing: %v %#v", err, runs)
	}
	r := runs.Runs[0].GithubWriteReview
	if r == nil || r.Action != "create_issue" || r.Title != "Automated, owner-approved triage" || r.RequestHash != fx.hash {
		t.Fatalf("runs API omitted approved scope: %+v", r)
	}
	recorder = httptest.NewRecorder()
	fx.f.a.v1ApprovalsListHTTP(recorder, httptest.NewRequest("GET", "/v1/approvals", nil), fx.f.owner)
	if recorder.Code != 200 {
		t.Fatalf("approvals query: %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), fx.hash) {
		t.Fatal("CLI approvals lack request hash")
	}
	member := fx.f.owner
	member.role = "member"
	recorder = httptest.NewRecorder()
	fx.f.a.workflowRunsHTTP(recorder, request, member)
	if strings.Contains(recorder.Body.String(), fx.hash) {
		t.Fatal("non-owner received owner-only GitHub write authorization preview")
	}
	_, err := fx.f.a.workflowGithubWriteReview(ctx, fx.f.ws, fx.wf, fx.run, "wrong_node")
	if err == nil {
		t.Fatal("unrelated approval node shared same hash")
	}
}

func TestGithubWriteEvidenceLargeExternalIDNotRounded(t *testing.T) {
	expected := githubWorkflowWriteRequest{Action: "comment_pr", Repo: "ciatto/ciatto-bot", Number: 71}
	raw := json.RawMessage(`{"structuredContent":{"id":9007199254740999,"html_url":"https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-9007199254740999"},"isError":false}`)
	id, link, number, err := githubWriteEvidence(raw, expected)
	if err != nil || id != "9007199254740999" || number != 71 || !strings.HasSuffix(link, id) {
		t.Fatalf("large GitHub numeric ID was rounded: id=%q link=%q number=%d error=%v", id, link, number, err)
	}
}
