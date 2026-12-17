package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

// Exercise two distinct runner credentials on real SSE streams and PostgreSQL.
// These protocol clients simulate failures, not physical hosts or trainers.
func TestNanoTwoStreamDistribution(t *testing.T) {
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runners/jobs/stream", f.a.runnerJobsStreamHTTP)
	mux.HandleFunc("POST /api/runners/jobs/{id}/events", f.a.runnerJobEventsHTTP)
	mux.HandleFunc("POST /api/runners/heartbeat", f.a.runnerHeartbeatHTTP)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	request := func(rid, method, path, body string) *http.Response {
		req, e := http.NewRequestWithContext(ctx, method, srv.URL+"/api/runners/"+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+trainingRunnerFixtureToken(rid))
		resp, e := srv.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		return resp
	}
	post := func(rid, path, body string, want int) {
		resp := request(rid, "POST", path, body)
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: %d expected %d", path, resp.StatusCode, want)
		}
	}
	digest := strings.Repeat("a", 64)
	streams := map[string]*bufio.Scanner{}
	for i := 0; i < 2; i++ {
		rid := addTrainingRunner(t, f)
		resp := request(rid, "GET", "jobs/stream", "")
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal("stream", resp.StatusCode)
		}
		streams[rid] = bufio.NewScanner(resp.Body)
		post(rid, "heartbeat", fmt.Sprintf(`{"nano_available":true,"nano_dataset_sha256":%q,"hostname":"fixture-%d"}`, digest, i), 200)
	}
	next := func(rid string) runner.JobAssignment {
		s := streams[rid]
		var job runner.JobAssignment
		for s.Scan() {
			if data, ok := strings.CutPrefix(s.Text(), "data: "); ok {
				if e := json.Unmarshal([]byte(data), &job); e != nil {
					t.Fatal(e)
				}
				return job
			}
		}
		t.Fatal("stream ended", s.Err())
		return job
	}
	last := ""
	for i := 0; i < 2; i++ {
		body := fmt.Sprintf(`{"request_key":"distribution-%d","confirm":true,"dataset_sha256":%q,"arch":"mlp","epochs":1,"params":100000,"seed":42}`, i, digest)
		w := serve(f.a, f.owner, f.a.nanoHTTP, "POST", "/api/nano-jobs", body)
		var j nanoJob
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &j) != nil || streams[j.Runner] == nil || j.Runner == last {
			t.Fatalf("automatic placement failed: %d %.300s", w.Code, w.Body.String())
		}
		last = j.Runner
		jobCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); f.a.runNextNano(jobCtx, f.ws) }()
		msg := next(j.Runner)
		if msg.JobID != j.ID || msg.WorkspaceID != f.ws || msg.Kind != "nano_train" || msg.Nano == nil || *msg.Nano != j.Assignment {
			cancel()
			t.Fatal("assignment mismatch")
		}
		path := "jobs/" + j.ID + "/events"
		const failure = `{"done":true,"error":"synthetic worker failure"}`
		for other := range streams {
			if other != j.Runner {
				post(other, path, failure, 403)
			}
		}
		if i == 0 {
			post(j.Runner, path, failure, 200)
		} else {
			cancel()
			c := next(j.Runner)
			if c.Kind != "training_cancel" || c.Text != j.ID || c.WorkspaceID != f.ws {
				t.Fatal("missing scoped cancellation")
			}
		}
		select {
		case <-done:
		case <-ctx.Done():
			cancel()
			t.Fatal(ctx.Err())
		}
		cancel()
		post(j.Runner, path, failure, 403)
		var failed bool
		if e := f.a.db.pool.QueryRow(ctx, "SELECT status='failed' AND finished_at IS NOT NULL AND model IS NULL FROM bot_nano_jobs WHERE id=$1 AND workspace_id=$2", j.ID, f.ws).Scan(&failed); e != nil || !failed {
			t.Fatalf("unreconciled failure: %v", e)
		}
	}
}

// Simulate an interrupted process using backdated records. No lease may
// migrate to a different runner or release another workspace's slot.
func TestNanoExpiredLeaseScope(t *testing.T) {
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	other := newTenancyFixture(t)
	ctx := t.Context()
	for _, tenant := range []tenancyFixture{f, other} {
		rid := addTrainingRunner(t, tenant)
		_, err := tenant.a.db.pool.Exec(ctx, `INSERT INTO bot_nano_jobs
      (workspace_id,runner_id,id,request_key,created_by,assignment,status,created_at,started_at)
      VALUES ($1,$2,'nano_old','q1',$3,'{}','running',now()-interval '8 minutes',now()-interval '8 minutes'),
             ($1,$2,'nano_live','q2',$3,'{}','running',now(),now()),
             ($1,$2,'nano_wait','q3',$3,'{}','queued',now()-interval '3 minutes',NULL)`, tenant.ws, rid, tenant.owner.subject)
		if err != nil {
			t.Fatal(err)
		}
	}
	f.a.runNextNano(ctx, f.ws)
	for _, tenant := range []tenancyFixture{f, other} {
		var n int
		if err := f.a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_nano_jobs
     WHERE workspace_id=$1 AND ((id='nano_live' AND status='running' AND finished_at IS NULL)
       OR (id IN ('nano_old','nano_wait') AND
         CASE WHEN workspace_id=$2 THEN status='failed' AND finished_at IS NOT NULL
           ELSE status IN ('running','queued') AND finished_at IS NULL END))`, tenant.ws, f.ws).Scan(&n); err != nil || n != 3 {
			t.Fatalf("scope violation: %d %v", n, err)
		}
	}
}
