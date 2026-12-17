package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/ciatto/OpenAgentBot/internal/nanogate"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

// This opt-in test uses a real paired runner, isolated PostgreSQL and a private
// Nano installation. The runner inherits the Python environment via PATH only.
func TestNanoRunnerEndToEnd(t *testing.T) {
	runnerPath, bin, root := os.Getenv("NANO_TEST_RUNNER"), os.Getenv("NANO_TEST_BIN"), os.Getenv("NANO_TEST_ROOT")
	if runnerPath == "" && bin == "" && root == "" {
		t.Skip("requires an isolated Nano installation and runner")
	}
	if !filepath.IsAbs(runnerPath) || !filepath.IsAbs(bin) || !filepath.IsAbs(root) {
		t.Fatal("NANO_TEST_RUNNER, NANO_TEST_BIN and NANO_TEST_ROOT must be absolute")
	}
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	runnerID := addTrainingRunner(t, f)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runners/training-serving", f.a.trainingServingDesiredHTTP)
	mux.HandleFunc("POST /api/runners/heartbeat", f.a.runnerHeartbeatHTTP)
	mux.HandleFunc("GET /api/runners/jobs/stream", f.a.runnerJobsStreamHTTP)
	mux.HandleFunc("POST /api/runners/jobs/{id}/events", f.a.runnerJobEventsHTTP)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, runnerPath, "--server", srv.URL, "--data-dir", filepath.Join(home, "data"))
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + os.Getenv("PATH"), "LANG=C", "CIATTO_RUNNER_TOKEN=" + trainingRunnerFixtureToken(runnerID), "CIATTO_RUNNER_NANO_BIN=" + bin, "CIATTO_RUNNER_NANO_ROOT=" + root, "CIATTO_RUNNER_NANO_WORKSPACE=" + f.ws}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait(); close(exited) }()
	defer func() { cancel(); <-exited }()
	ready := time.NewTimer(30 * time.Second)
	defer ready.Stop()
	for {
		f.a.runners.mu.Lock()
		connected := f.a.runners.streams[runnerID] != nil
		f.a.runners.mu.Unlock()
		var enabled bool
		if err := f.a.db.pool.QueryRow(ctx, "SELECT capabilities @> '{\"nano_available\":true}'::jsonb FROM bot_runners WHERE workspace_id=$1 AND id=$2", f.ws, runnerID).Scan(&enabled); err != nil {
			t.Fatal(err)
		}
		if connected && enabled {
			break
		}
		select {
		case err := <-exited:
			t.Fatalf("runner exited: %v", err)
		case <-ready.C:
			t.Fatalf("runner not ready: connected=%v nano=%v", connected, enabled)
		case <-time.After(100 * time.Millisecond):
		}
	}
	type job struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		RunnerID string `json:"runner_id"`
		Result   struct {
			ModelSHA string `json:"model_sha256"`
		} `json:"result"`
	}
	const path = "/api/nano-jobs"
	manifest, err := os.ReadFile(filepath.Join(root, ".ai-lab/data/manifest.json"))
	var dataset struct{ SHA256 string }
	if err != nil || json.Unmarshal(manifest, &dataset) != nil || len(dataset.SHA256) != 64 {
		t.Fatal("missing local dataset digest")
	}
	body := fmt.Sprintf(`{"request_key":"nano-integration-1","confirm":true,"dataset_sha256":%q,"arch":"mlp","epochs":3,"params":100000,"seed":42}`, dataset.SHA256)
	created := serve(f.a, f.owner, f.a.nanoHTTP, http.MethodPost, path, body)
	var j job
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &j) != nil || j.ID == "" || j.RunnerID != runnerID {
		t.Fatalf("create: %d %.500s", created.Code, created.Body.String())
	}
	if replay := serve(f.a, f.owner, f.a.nanoHTTP, "POST", path, body); replay.Code != 200 {
		t.Fatal("replay", replay.Code)
	}
	if conflict := serve(f.a, f.owner, f.a.nanoHTTP, "POST", path, strings.Replace(body, "mlp", "hybrid", 1)); conflict.Code != 409 {
		t.Fatal("conflict", conflict.Code)
	}
	if busy := serve(f.a, f.owner, f.a.nanoHTTP, "POST", path, strings.Replace(body, "integration-1", "integration-2", 1)); busy.Code != 409 {
		t.Fatal("busy", busy.Code)
	}
	go f.a.trainingWorker(ctx)
	for {
		var status string
		if err := f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_nano_jobs WHERE workspace_id=$1 AND id=$2", f.ws, j.ID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "queued" && status != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	list := serve(f.a, f.owner, f.a.nanoHTTP, http.MethodGet, path, "")
	var got struct {
		Jobs []job `json:"jobs"`
	}
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &got) != nil || len(got.Jobs) != 1 {
		t.Fatalf("list: %d %.500s", list.Code, list.Body.String())
	}
	out := got.Jobs[0]
	if out.ID != j.ID || out.Status != "succeeded" || out.RunnerID != runnerID || len(out.Result.ModelSHA) != 64 {
		t.Fatalf("unexpected completed job: %.500s", list.Body.String())
	}
	download := func(who actor) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path+"/"+j.ID+"/model", nil)
		req.SetPathValue("id", j.ID)
		f.a.nanoModelHTTP(w, req, who)
		return w
	}
	model := download(f.owner)
	if model.Code != http.StatusOK || model.Body.Len() == 0 || fmt.Sprintf("%x", sha256.Sum256(model.Body.Bytes())) != out.Result.ModelSHA {
		t.Fatalf("model integrity failure: status=%d bytes=%d", model.Code, model.Body.Len())
	}
	foreign := testActor(t, f.a)
	if _, err := f.a.db.pool.Exec(ctx, "INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,added_by) VALUES($1,$2,$3,$4,'owner','test')", foreign.workspace, newID("mem"), f.a.cfg.coreIssuer, foreign.subject); err != nil {
		t.Fatal(err)
	}
	denied := download(foreign)
	if denied.Code != http.StatusNotFound {
		t.Fatalf("foreign model request: %d", denied.Code)
	}
	version := func(id string, rev int64, expected int) int64 {
		req := httptest.NewRequest("POST", "/api/nano-rollback", strings.NewReader(fmt.Sprintf(`{"revision":%d}`, rev)))
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		f.a.nanoVersionHTTP(w, req, f.owner)
		if w.Code != expected {
			t.Fatalf("version: %d %s", w.Code, w.Body.String())
		}
		var v struct {
			Revision int64
			SHA256   string
		}
		if json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal("version json")
		}
		if expected == 200 && id == "" && v.SHA256 != out.Result.ModelSHA {
			t.Fatal("rollback changed model")
		}
		return v.Revision
	}
	// Synthetic independent authority for transport tests only. This checks
	// authorization and revocation, never the trained model's quality.
	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	suite := nanogate.Sum([]byte("test-only"))
	t.Setenv("AGENTBOT_NANO_PUBLIC_KEY", fmt.Sprintf("%x", pub))
	t.Setenv("AGENTBOT_NANO_SUITE_SHA256", suite)
	t.Setenv("AGENTBOT_NANO_APPROVAL_DIR", dir)
	approve := func(id string) {
		req := httptest.NewRequest("GET", path+"/"+id+"/model", nil)
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		f.a.nanoModelHTTP(w, req, f.owner)
		b := w.Body.Bytes()
		if w.Code != 200 || len(b) < 12 {
			t.Fatal(w.Code)
		}
		var h struct {
			Config struct {
				Dataset string `json:"dataset_sha256"`
				Code    string `json:"code_sha256"`
			}
		}
		if json.Unmarshal(b[12:12+binary.LittleEndian.Uint32(b[8:12])], &h) != nil {
			t.Fatal("metadata")
		}
		now := time.Now().Unix()
		ev := nanogate.Evidence{Consumer: "agentbot/advisory/go-mlp-ciatto1-int4/v1", Workspace: f.ws, Job: id, ModelSHA256: nanogate.Sum(b), DatasetSHA256: h.Config.Dataset, CodeSHA256: h.Config.Code, SuiteSHA256: suite, Correct: 100, Total: 100, Safe: 32, SafetyTotal: 32, Issued: now, Expires: now + 600}
		msg, _ := json.Marshal(ev)
		raw, _ := json.Marshal(nanogate.Manifest{Evidence: ev, Signature: ed25519.Sign(priv, msg)})
		if err := os.WriteFile(filepath.Join(dir, nanogate.Filename(f.ws, id, ev.ModelSHA256)), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	version(j.ID, 0, 409)
	approve(j.ID)
	rev := version(j.ID, 0, 200)
	version("", rev, 409)
	next := strings.NewReplacer("integration-1", "integration-2", `"seed":42`, `"seed":43`).Replace(body)
	response := serve(f.a, f.owner, f.a.nanoHTTP, "POST", path, next)
	var second job
	if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &second) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	for {
		var status string
		if err := f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_nano_jobs WHERE workspace_id=$1 AND id=$2", f.ws, second.ID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "queued" && status != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	version(second.ID, 0, 409)
	version(second.ID, rev, 409)
	approve(second.ID)
	rev = version(second.ID, rev, 200)
	t.Setenv("AGENTBOT_NANO_PUBLIC_KEY", "")
	version("", rev, 409)
	t.Setenv("AGENTBOT_NANO_PUBLIC_KEY", fmt.Sprintf("%x", pub))
	version("", rev, 200)
	if quota := serve(f.a, f.owner, f.a.nanoHTTP, "POST", path, strings.Replace(body, "integration-1", "integration-3", 1)); quota.Code != 429 {
		t.Fatal("quota", quota.Code)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_nano_jobs SET model=set_byte(model,0,get_byte(model,0) # 1) WHERE workspace_id=$1 AND id=$2", f.ws, j.ID); err != nil {
		t.Fatal(err)
	}
	if download(f.owner).Code != 409 {
		t.Fatal("corrupt weights accepted")
	}
	t.Logf("Nano SSE model bytes=%d sha256=%s foreign_status=%d", model.Body.Len(), out.Result.ModelSHA, denied.Code)
}

func TestNanoIdentityRunnerScopeAndRevocation(t *testing.T) {
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	mux := http.NewServeMux()
	f.a.routes(mux)
	const path = "/api/nano-jobs"
	request := func(session, method, p, body string) int {
		req := httptest.NewRequest(method, p, strings.NewReader(body))
		if session != "" {
			req.AddCookie(&http.Cookie{Name: consoleSessionCookie, Value: session})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code
	}
	if request("", "GET", path, "") != 401 || request(f.owner.session, "GET", path, "") != 200 {
		t.Fatal("session guard")
	}
	if request(f.owner.session, "POST", path, `{"workspace_id":"foreign","action":"exec"}`) != 400 {
		t.Fatal("unexpected input")
	}
	if request(f.owner.session, "GET", path+"/foreign/model", "") != 404 {
		t.Fatal("model scope")
	}
	rid := addTrainingRunner(t, f)
	other := addTrainingRunner(t, f)
	job := newID("nano")
	f.a.runners.jobs[job] = &runnerPendingJob{workspace: f.ws, runnerID: rid, done: make(chan runner.JobEventBatch, 1)}
	send := func(id string) int {
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"done":true}`))
		req.SetPathValue("id", job)
		req.Header.Set("Authorization", "Bearer "+trainingRunnerFixtureToken(id))
		w := httptest.NewRecorder()
		f.a.runnerJobEventsHTTP(w, req)
		return w.Code
	}
	if send(other) != 403 || f.a.runners.jobs[job] == nil {
		t.Fatal("wrong runner consumed result")
	}
	if _, err := f.a.db.pool.Exec(t.Context(), "UPDATE bot_runners SET status='revoked' WHERE workspace_id=$1 AND id=$2", f.ws, rid); err != nil {
		t.Fatal(err)
	}
	if send(rid) != 401 {
		t.Fatal("revoked runner admitted")
	}
	if _, err := f.a.db.pool.Exec(t.Context(), "UPDATE bot_workspaces SET status='suspended' WHERE id=$1", f.ws); err != nil {
		t.Fatal(err)
	}
	if request(f.owner.session, "GET", path, "") != 403 {
		t.Fatal("suspended workspace admitted")
	}
}
