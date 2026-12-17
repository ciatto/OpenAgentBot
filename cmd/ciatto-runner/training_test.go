package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func TestTrainingJobRejectsInvalidAssignmentBeforeMLX(t *testing.T) {
	batches := make(chan runner.JobEventBatch, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var batch runner.JobEventBatch
		if json.NewDecoder(r.Body).Decode(&batch) != nil {
			t.Fatal("invalid batch")
		}
		batches <- batch
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	a := &runnerAgent{serverURL: srv.URL, token: "fixture", dataDir: t.TempDir(), client: srv.Client(), trainingCancel: map[string]context.CancelFunc{}}
	job := runner.JobAssignment{JobID: "train_fixture", Kind: "training_run", WorkspaceID: "workspace_fixture", Training: &runner.TrainingAssignment{
		DatasetID: "dataset_fixture", DatasetSHA256: "a", DatasetJSONL: "{}\n", Iterations: 1, Layers: 1, MaxSeqLength: 128, ReviewAck: "wrong",
	}}
	a.executeTrainingJob(context.Background(), job)
	select {
	case batch := <-batches:
		if !batch.Done || batch.Error != "training assignment rejected" {
			t.Fatalf("unexpected batch: %+v", batch)
		}
	case <-time.After(time.Second):
		t.Fatal("training rejection was not reported")
	}
}

func TestTrainingCancelSignalsRegisteredProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	a := &runnerAgent{trainingWorkspace: "workspace_fixture", trainingCancel: map[string]context.CancelFunc{"train_fixture": cancel}}
	if !a.cancelTrainingScoped("workspace_fixture", "train_fixture") {
		t.Fatal("registered training was not cancelled")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("cancel function was not invoked")
	}
	if a.cancelTrainingScoped("workspace_fixture", "missing") {
		t.Fatal("missing training reported as cancelled")
	}
}

func TestTrainingServeManifestPrivateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.json")
	want := trainingServeManifest{WorkspaceID: "workspace_fixture", TrainingJobID: "train_fixture", DatasetSHA256: strings.Repeat("a", 64), AdapterSHA256: strings.Repeat("b", 64), ModelRevision: strings.Repeat("c", 40), Port: trainingServePort}
	if err := writePrivateAtomic(path, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info.Mode().Perm(), err)
	}
	got, err := loadTrainingServeManifest(path)
	if err != nil || got != want {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestTrainingServeAssignmentFailsClosed(t *testing.T) {
	valid := &runner.TrainingServeAssignment{TrainingJobID: "train_fixture", DatasetSHA256: strings.Repeat("a", 64), AdapterSHA256: strings.Repeat("b", 64), ModelRevision: strings.Repeat("c", 40), Port: trainingServePort}
	if !validTrainingServeAssignment("workspace_fixture", valid) {
		t.Fatal("valid assignment rejected")
	}
	bad := *valid
	bad.Port = 8080
	if validTrainingServeAssignment("workspace_fixture", &bad) {
		t.Fatal("non-loopback managed port accepted")
	}
}

func TestRunnerStreamReconnectBackoffResetsAfterHealthyStream(t *testing.T) {
	delay, next := runnerStreamReconnectBackoff(16*time.Second, 5*time.Minute)
	if delay != time.Second || next != time.Second {
		t.Fatalf("stable stream retained outage backoff: delay=%s next=%s", delay, next)
	}
	delay, next = runnerStreamReconnectBackoff(4*time.Second, 2*time.Second)
	if delay != 4*time.Second || next != 8*time.Second {
		t.Fatalf("rapid failure backoff changed unexpectedly: delay=%s next=%s", delay, next)
	}
}
