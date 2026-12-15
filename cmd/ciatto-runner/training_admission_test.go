package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func TestTrainingAdmissionRejectsBeforeCreatingArtifacts(t *testing.T) {
	for _, key := range []string{"CIATTO_RUNNER_TRAINING_ROOT", "CIATTO_RUNNER_TRAINING_AI_REPO", "CIATTO_RUNNER_TRAINING_PYTHON", "CIATTO_RUNNER_TRAINING_MODEL_SNAPSHOT"} {
		t.Setenv(key, "")
	}
	const dataset = "{}\n"
	sum := sha256.Sum256([]byte(dataset))
	good := runner.TrainingAssignment{DatasetID: "dataset_fixture", DatasetJSONL: dataset, DatasetSHA256: hex.EncodeToString(sum[:]), ReviewAck: trainingReviewAck, Iterations: 1, Layers: 1, MaxSeqLength: 128}
	for _, tc := range []struct {
		name, want string
		change     func(*runner.JobAssignment)
	}{
		{"missing assignment", "invalid training assignment", func(j *runner.JobAssignment) { j.Training = nil }},
		{"invalid job identity", "invalid training assignment", func(j *runner.JobAssignment) { j.JobID = "invalid.fixture" }},
		{"invalid workspace", "invalid training assignment", func(j *runner.JobAssignment) { j.WorkspaceID = "" }},
		{"missing review", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.ReviewAck = "" }},
		{"invalid digest", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.DatasetSHA256 = "invalid" }},
		{"empty data", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.DatasetJSONL = "" }},
		{"oversized data", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.DatasetJSONL = strings.Repeat("x", (96<<10)+1) }},
		{"iterations low", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.Iterations = 0 }},
		{"iterations high", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.Iterations = 2001 }},
		{"layers low", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.Layers = 0 }},
		{"layers high", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.Layers = 17 }},
		{"sequence low", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.MaxSeqLength = 127 }},
		{"sequence high", "training assignment rejected", func(j *runner.JobAssignment) { j.Training.MaxSeqLength = 2049 }},
		{"checksum mismatch", "training dataset checksum mismatch", func(j *runner.JobAssignment) { j.Training.DatasetSHA256 = strings.Repeat("0", 64) }},
		{"unconfigured", "MLX training unavailable", func(j *runner.JobAssignment) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			in := good
			job := runner.JobAssignment{JobID: "train_fixture", Kind: "training_run", WorkspaceID: "workspace_fixture", Training: &in}
			tc.change(&job)
			batches := make(chan runner.JobEventBatch, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected receipt transport")
				}
				var batch runner.JobEventBatch
				if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				select {
				case batches <- batch:
				default:
					t.Error("duplicate terminal batch")
				}
				w.WriteHeader(200)
			}))
			defer srv.Close()
			a := &runnerAgent{serverURL: srv.URL, token: "fixture", dataDir: dir, client: srv.Client(), trainingCancel: map[string]context.CancelFunc{}}
			a.executeTrainingJob(context.Background(), job)
			select {
			case got := <-batches:
				if !got.Done || got.JobID != job.JobID || got.Error != tc.want || len(got.Data) != 0 {
					t.Fatalf("unexpected rejection: %+v", got)
				}
			default:
				t.Fatal("missing terminal rejection")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 || len(a.trainingCancel) != 0 {
				t.Fatal("rejected assignment created artifacts or registered training")
			}
		})
	}
}
