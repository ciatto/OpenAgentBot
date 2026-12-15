package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func trainingDatasetFixtureInput() trainingDatasetInput {
	return trainingDatasetInput{Name: "synthetic-support", Version: 1, Examples: []TrainingExample{reviewedTrainingExample("one"), reviewedTrainingExample("two")}}
}

func trainingDatasetRequest(t *testing.T, a *application, who actor, handler func(http.ResponseWriter, *http.Request, actor), method, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/training-datasets/"+id, strings.NewReader(body))
	r.SetPathValue("id", id)
	r.AddCookie(&http.Cookie{Name: consoleSessionCookie, Value: who.session})
	w := httptest.NewRecorder()
	a.protect(a.owner(handler))(w, r)
	return w
}

func additionalTrainingActor(t *testing.T, f tenancyFixture, newWorkspace bool, role string) actor {
	t.Helper()
	ws, subject := f.ws, newID("usr")
	if newWorkspace {
		ws = newID("ws")
		if _, err := f.a.db.pool.Exec(context.Background(), "INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject) VALUES($1,'personal_x','client_bot',$2)", ws, subject); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.a.db.pool.Exec(context.Background(), "INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,$5,'test')", ws, newID("mem"), f.a.cfg.coreIssuer, subject, role); err != nil {
		t.Fatal(err)
	}
	session, _ := f.login(t, subject, nil)
	who, err := f.a.actorForSession(context.Background(), session)
	if err != nil || who.workspace != ws || who.role != role {
		t.Fatalf("training actor role=%s err=%v", who.role, err)
	}
	return who
}

func TestTrainingDatasetImmutableVersionAndConcurrentIdempotency(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	input := trainingDatasetFixtureInput()
	type result struct {
		dataset TrainingDataset
		created bool
		err     error
	}
	results := make(chan result, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, created, err := f.a.createTrainingDataset(ctx, f.owner, input)
			results <- result{d, created, err}
		}()
	}
	wg.Wait()
	close(results)
	var dataset TrainingDataset
	createdCount := 0
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if dataset.ID != "" && r.dataset.ID != dataset.ID {
			t.Fatal("concurrent retry created a second immutable version")
		}
		dataset = r.dataset
		if r.created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("created=%d", createdCount)
	}
	var examples, audits int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_training_examples WHERE workspace_id=$1 AND dataset_id=$2", f.ws, dataset.ID).Scan(&examples); err != nil {
		t.Fatal(err)
	}
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$2 AND action='training.dataset_created'", f.ws, dataset.ID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if examples != 2 || audits != 1 {
		t.Fatalf("examples=%d audits=%d", examples, audits)
	}
	input.Examples[0], input.Examples[1] = input.Examples[1], input.Examples[0]
	if again, created, err := f.a.createTrainingDataset(ctx, f.owner, input); err != nil || created || again.ID != dataset.ID {
		t.Fatalf("reordered replay created=%v err=%v", created, err)
	}
	input.Examples[0].Completion = "Changed content must require another version."
	if _, _, err := f.a.createTrainingDataset(ctx, f.owner, input); !errors.Is(err, errConflict) {
		t.Fatalf("immutable version overwritten: %v", err)
	}
	input.Version++
	if next, _, err := f.a.createTrainingDataset(ctx, f.owner, input); err != nil || next.ID == dataset.ID || next.SHA256 == dataset.SHA256 {
		t.Fatalf("new version not preserved: %v", err)
	}
	w := trainingDatasetRequest(t, f.a, f.owner, f.a.exportTrainingDatasetHTTP, http.MethodGet, dataset.ID, "")
	if w.Code != http.StatusOK || digest(w.Body.String()) != dataset.SHA256 || w.Header().Get("X-Content-SHA256") != dataset.SHA256 || w.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(w.Header().Get("Content-Disposition"), ".jsonl") {
		t.Fatalf("private export status=%d", w.Code)
	}
	for _, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
		var row TrainingExample
		if err := json.Unmarshal([]byte(line), &row); err != nil || !row.Approved || !row.Verified || row.ApprovalRef == "" || row.GroupID == "" {
			t.Fatalf("compiler JSONL contract invalid: %v", err)
		}
	}
}

func TestTrainingDatasetTenantAndOwnerBoundaries(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	d, _, err := f.a.createTrainingDataset(ctx, f.owner, trainingDatasetFixtureInput())
	if err != nil {
		t.Fatal(err)
	}
	foreign := additionalTrainingActor(t, f, true, "owner")
	member := additionalTrainingActor(t, f, false, "member")
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, actor){
		"read": f.a.trainingDatasetHTTP, "export": f.a.exportTrainingDatasetHTTP, "revoke": f.a.revokeTrainingDatasetHTTP,
	} {
		if w := trainingDatasetRequest(t, f.a, foreign, h, http.MethodGet, d.ID, ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Synthetic unit-test") {
			t.Fatalf("foreign %s status=%d", name, w.Code)
		}
	}
	if w := trainingDatasetRequest(t, f.a, foreign, f.a.trainingDatasetsHTTP, http.MethodGet, "", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), d.ID) {
		t.Fatalf("foreign list leaked dataset: status=%d", w.Code)
	}
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, actor){
		"list": f.a.trainingDatasetsHTTP, "create": f.a.createTrainingDatasetHTTP,
		"read": f.a.trainingDatasetHTTP, "export": f.a.exportTrainingDatasetHTTP, "revoke": f.a.revokeTrainingDatasetHTTP,
	} {
		if w := trainingDatasetRequest(t, f.a, member, h, http.MethodGet, d.ID, "{}"); w.Code != http.StatusForbidden {
			t.Fatalf("member %s status=%d", name, w.Code)
		}
	}
	// Even a stale/forged in-process role cannot bypass authoritative membership.
	member.role = "owner"
	if _, _, err := f.a.createTrainingDataset(ctx, member, trainingDatasetFixtureInput()); !errors.Is(err, errTrainingOwner) {
		t.Fatalf("role string bypassed current membership: %v", err)
	}
	if _, err = f.a.db.pool.Exec(ctx, `INSERT INTO bot_training_examples(workspace_id,dataset_id,id,payload,sha256)
VALUES($1,$2,'foreign','{"id":"foreign"}'::jsonb,$3)`, foreign.workspace, d.ID, strings.Repeat("a", 64)); err == nil {
		t.Fatal("composite foreign key admitted a different workspace's dataset")
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_workspaces SET status='suspended' WHERE id=$1", f.ws); err != nil {
		t.Fatal(err)
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.exportTrainingDatasetHTTP, http.MethodGet, d.ID, ""); w.Code != http.StatusForbidden {
		t.Fatalf("suspended workspace export status=%d", w.Code)
	}
}

func TestTrainingDatasetUnreviewedCannotExportAndRevocationIsDurable(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	input := trainingDatasetFixtureInput()
	input.Examples[0].Approved = false
	input.Examples[0].ApprovalRef = ""
	draft, _, err := f.a.createTrainingDataset(ctx, f.owner, input)
	if err != nil || draft.ReviewComplete {
		t.Fatalf("draft err=%v reviewed=%v", err, draft.ReviewComplete)
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.exportTrainingDatasetHTTP, http.MethodGet, draft.ID, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "TRAINING_REVIEW_REQUIRED") || strings.Contains(w.Body.String(), "Synthetic unit-test") {
		t.Fatalf("unreviewed export status=%d", w.Code)
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.trainingDatasetHTTP, http.MethodGet, draft.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("owner cannot inspect pending review: %d", w.Code)
	}
	input.Version++
	input.Examples[0] = reviewedTrainingExample("one")
	approved, _, err := f.a.createTrainingDataset(ctx, f.owner, input)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if w := trainingDatasetRequest(t, f.a, f.owner, f.a.revokeTrainingDatasetHTTP, http.MethodPost, approved.ID, ""); w.Code != http.StatusOK {
			t.Fatalf("revoke retry status=%d", w.Code)
		}
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.exportTrainingDatasetHTTP, http.MethodGet, approved.ID, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "TRAINING_DATASET_REVOKED") {
		t.Fatalf("revoked export status=%d", w.Code)
	}
	if _, _, err = f.a.createTrainingDataset(ctx, f.owner, input); !errors.Is(err, errTrainingRevoked) {
		t.Fatalf("replay reactivated revoked version: %v", err)
	}
	var auditCount int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$2 AND action='training.dataset_revoked'", f.ws, approved.ID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("revocation audits=%d err=%v", auditCount, err)
	}
}

func TestTrainingDatasetExportFailsClosedOnStorageMismatch(t *testing.T) {
	f := newTenancyFixture(t)
	d, _, err := f.a.createTrainingDataset(context.Background(), f.owner, trainingDatasetFixtureInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.db.pool.Exec(context.Background(), `UPDATE bot_training_examples SET payload=jsonb_set(payload,'{completion}','"tampered"'::jsonb) WHERE workspace_id=$1 AND dataset_id=$2 AND id='one'`, f.ws, d.ID); err != nil {
		t.Fatal(err)
	}
	w := trainingDatasetRequest(t, f.a, f.owner, f.a.exportTrainingDatasetHTTP, http.MethodGet, d.ID, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "TRAINING_DATASET_INTEGRITY") || strings.Contains(w.Body.String(), "tampered") {
		t.Fatalf("inconsistent data exported: status=%d", w.Code)
	}
	var exports int
	if err = f.a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$2 AND action='training.dataset_exported'", f.ws, d.ID).Scan(&exports); err != nil || exports != 0 {
		t.Fatalf("failed export recorded success: count=%d err=%v", exports, err)
	}
}

func TestTrainingDatasetCreateRejectsTenantInjectionAndOversizedBody(t *testing.T) {
	f := newTenancyFixture(t)
	input := trainingDatasetFixtureInput()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	withTenant := strings.TrimSuffix(string(raw), "}") + `,"workspace_id":"foreign"}`
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.createTrainingDatasetHTTP, http.MethodPost, "", withTenant); w.Code != http.StatusBadRequest {
		t.Fatalf("request-supplied tenant status=%d", w.Code)
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.createTrainingDatasetHTTP, http.MethodPost, "", string(raw)+strings.Repeat(" ", 128<<10)); w.Code != http.StatusBadRequest {
		t.Fatalf("oversized request status=%d", w.Code)
	}
	if w := trainingDatasetRequest(t, f.a, f.owner, f.a.createTrainingDatasetHTTP, http.MethodPost, "", string(raw)); w.Code != http.StatusCreated {
		t.Fatalf("valid create status=%d", w.Code)
	}
}

func TestTrainingDatasetWorkspaceLimitIsAtomic(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	example := reviewedTrainingExample("seed")
	line, err := trainingExampleLine(example)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.a.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Seed complete immutable fixtures immediately below admission capacity.
	if _, err = tx.Exec(ctx, `INSERT INTO bot_training_datasets(workspace_id,id,name,version,format,sha256,example_count,byte_size,review_complete,created_by)
SELECT $1,'seed_'||n::text,'seed-series',n,'ciatto-ai-v1',$2,1,$3,true,$4 FROM generate_series(1,$5::integer) AS n`, f.ws, digest(string(line)), len(line), f.owner.subject, maxTrainingDatasetVersions-1); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bot_training_examples(workspace_id,dataset_id,id,payload,sha256)
SELECT $1,'seed_'||n::text,$2,$3::jsonb,$4 FROM generate_series(1,$5::integer) AS n`, f.ws, example.ID, string(line), digest(string(line)), maxTrainingDatasetVersions-1); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	type result struct {
		dataset TrainingDataset
		err     error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for version := maxTrainingDatasetVersions; version <= maxTrainingDatasetVersions+1; version++ {
		wg.Add(1)
		go func(version int) {
			defer wg.Done()
			input := trainingDatasetFixtureInput()
			input.Name, input.Version = "seed-series", version
			d, _, err := f.a.createTrainingDataset(ctx, f.owner, input)
			results <- result{d, err}
		}(version)
	}
	wg.Wait()
	close(results)
	accepted, rejected := 0, 0
	var acceptedDataset TrainingDataset
	for r := range results {
		switch {
		case r.err == nil:
			accepted++
			acceptedDataset = r.dataset
		case errors.Is(r.err, errInvalid):
			rejected++
		default:
			t.Fatal(r.err)
		}
	}
	var count int
	if err = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_training_datasets WHERE workspace_id=$1", f.ws).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if accepted != 1 || rejected != 1 || count != maxTrainingDatasetVersions {
		t.Fatalf("admission accepted=%d rejected=%d total=%d", accepted, rejected, count)
	}
	input := trainingDatasetFixtureInput()
	input.Name, input.Version = acceptedDataset.Name, acceptedDataset.Version
	if replay, created, err := f.a.createTrainingDataset(ctx, f.owner, input); err != nil || created || replay.ID != acceptedDataset.ID {
		t.Fatalf("admission limit broke idempotent retry: created=%v err=%v", created, err)
	}
}
