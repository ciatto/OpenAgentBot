package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func nanoFixture() runner.JobAssignment {
	n := runner.NanoAssignment{JobID: "job1", WorkspaceID: "ws1", Arch: "mlp", Params: 100000, Epochs: 2, Seed: 42, DatasetSHA256: strings.Repeat("a", 64)}
	return runner.JobAssignment{JobID: n.JobID, WorkspaceID: n.WorkspaceID, Kind: "nano_train", Nano: &n}
}

func TestNanoScope(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CIATTO_RUNNER_NANO_ROOT", root)
	t.Setenv("CIATTO_RUNNER_NANO_WORKSPACE", "ws1")
	t.Setenv("CIATTO_RUNNER_NANO_BIN", "")
	if _, ok := localNano(); ok {
		t.Fatal("enabled without worker")
	}
	if err := os.MkdirAll(filepath.Join(root, ".ai-lab/data"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"dataset.py", "train.py", ".ai-lab/data/manifest.json", "worker"} {
		if err := os.WriteFile(filepath.Join(root, file), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CIATTO_RUNNER_NANO_BIN", filepath.Join(root, "worker"))
	if err := os.WriteFile(filepath.Join(root, ".ai-lab/data/manifest.json"), []byte(`{"sha256":"`+strings.Repeat("a", 64)+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if c, ok := localNano(); !ok || c.digest != nanoFixture().Nano.DatasetSHA256 {
		t.Fatal("missing opt-in")
	}
	a := &runnerAgent{}
	for _, mutate := range []func(*runner.JobAssignment){
		func(j *runner.JobAssignment) { j.Nano = nil },
		func(j *runner.JobAssignment) { j.Nano.DatasetSHA256 = strings.Repeat("b", 64) },
		func(j *runner.JobAssignment) { j.Nano.WorkspaceID = "other"; j.WorkspaceID = "other" },
		func(j *runner.JobAssignment) { j.Nano.JobID = "mismatch" },
		func(j *runner.JobAssignment) { j.Nano.Epochs = 100 },
		func(j *runner.JobAssignment) { j.Path = "remote" },
		func(j *runner.JobAssignment) { j.Kind = "training_run" },
	} {
		j := nanoFixture()
		mutate(&j)
		if got := a.nanoBatch(t.Context(), j); got.Error != "nano assignment rejected" || !got.Done || len(got.Data) != 0 {
			t.Fatal(got.Error)
		}
	}
	j := nanoFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if !a.reserveTraining(j, cancel) {
		t.Fatal("slot not available")
	}
	if got := a.nanoBatch(t.Context(), j); got.Error != "training runner busy" {
		t.Fatal(got.Error)
	}
	if a.cancelTrainingScoped("ws2", j.JobID) || a.cancelTrainingScoped("ws1", "other") || ctx.Err() != nil {
		t.Fatal("unauthorized cancellation")
	}
	if !a.cancelTrainingScoped("ws1", j.JobID) || ctx.Err() == nil {
		t.Fatal("not cancelled")
	}
	if a.reserveTraining(j, cancel) {
		t.Fatal("released before exit")
	}
	a.releaseTraining(j.JobID)
	var output nanoOutput
	if _, err := output.Write(make([]byte, 512<<10+1)); err == nil {
		t.Fatal("unbounded output")
	}
}

// Optional integration gate. Use a dedicated local corpus, worker and workspace.
func TestNanoWorkerStream(t *testing.T) {
	digest := os.Getenv("CIATTO_TEST_NANO_DATASET_SHA256")
	if digest == "" {
		t.Skip("requires an admitted private Nano worker")
	}
	j := nanoFixture()
	j.WorkspaceID = os.Getenv("CIATTO_RUNNER_NANO_WORKSPACE")
	j.Nano.WorkspaceID = j.WorkspaceID
	j.Nano.DatasetSHA256 = digest
	j.JobID = fmt.Sprintf("integration_%d", time.Now().UnixNano())
	j.Nano.JobID = j.JobID
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	result := make(chan runner.JobEventBatch, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer localtest" {
			w.WriteHeader(403)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/runners/jobs/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			b, _ := json.Marshal(j)
			fmt.Fprintf(w, "data: %s\n\n", b)
		case "POST /api/runners/jobs/" + j.JobID + "/events":
			var batch runner.JobEventBatch
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
				t.Error(err)
			}
			result <- batch
		default:
			t.Error("unexpected runner path")
		}
	}))
	defer srv.Close()
	a := &runnerAgent{serverURL: srv.URL, client: srv.Client(), token: "localtest"}
	if err := a.consumeStream(ctx); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	select {
	case batch := <-result:
		var got runner.NanoResult
		if !batch.Done || batch.JobID != j.JobID || batch.Error != "" || json.Unmarshal(batch.Data, &got) != nil || !got.Valid(*j.Nano) {
			t.Fatalf("invalid batch: %s", batch.Error)
		}
		t.Logf("job=%s model=%s bytes=%d accuracy=%.6f f1=%.6f challenge=%.6f", j.JobID, got.ModelSHA256, got.Bytes, got.Accuracy, got.F1, got.ChallengeAccuracy)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
