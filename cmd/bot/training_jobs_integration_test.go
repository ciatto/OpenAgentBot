package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func readyTrainingDatasetInput(t *testing.T) trainingDatasetInput {
	t.Helper()
	target := map[string]int{"train": 100, "valid": 10, "test": 10}
	counts := map[string]int{"train": 0, "valid": 0, "test": 0}
	examples := make([]TrainingExample, 0, 120)
	for i := 0; len(examples) < 120 && i < 10000; i++ {
		group := fmt.Sprintf("source-%04d", i)
		part := trainingPartition(group, false)
		if counts[part] >= target[part] {
			continue
		}
		counts[part]++
		examples = append(examples, TrainingExample{
			ID: fmt.Sprintf("reviewed-%04d", i), GroupID: group,
			ApprovalRef: fmt.Sprintf("review:%04d", i), Kind: "support",
			Instruction: fmt.Sprintf("Handle reviewed support case %04d deterministically", i),
			Completion:  fmt.Sprintf("Verified resolution for case %04d", i),
			Approved:    true, Verified: true,
		})
	}
	if len(examples) != 120 || !trainingDatasetReadyForMLX(examples) {
		t.Fatalf("fixture is not training-ready: len=%d counts=%v", len(examples), counts)
	}
	return trainingDatasetInput{Name: "internal-specialization", Version: 1, Examples: examples}
}

func trainingRunnerFixtureToken(id string) string { return "fixture-runner-token-" + id }

func addTrainingRunner(t *testing.T, f tenancyFixture) string {
	t.Helper()
	id := newID("run")
	caps := `{"training_available":true,"training_evaluation_available":true}`
	if _, err := f.a.db.pool.Exec(t.Context(), `INSERT INTO bot_runners(workspace_id,id,name,os,arch,hostname,token_hash,capabilities,status,last_seen_at)
VALUES($1,$2,'Mac MLX','darwin','arm64','test-mac',$3,$4::jsonb,'online',now())`, f.ws, id, hashRunnerToken(trainingRunnerFixtureToken(id)), caps); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTrainingJobDurableIdempotentScopedAndMetered(t *testing.T) {
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	ctx := t.Context()
	dataset, created, err := f.a.createTrainingDataset(ctx, f.owner, readyTrainingDatasetInput(t))
	if err != nil || !created {
		t.Fatalf("dataset: created=%v err=%v", created, err)
	}
	runnerID := addTrainingRunner(t, f)
	in := trainingJobInput{DatasetID: dataset.ID, BotID: f.bot.ID, RunnerID: runnerID, RequestKey: "train-fixture-0001", Confirm: true}
	job, created, err := f.a.createTrainingJob(ctx, f.owner, in)
	if err != nil || !created || job.Status != "queued" || job.CostNanosUSD != 0 {
		t.Fatalf("job: %+v created=%v err=%v", job, created, err)
	}
	again, created, err := f.a.createTrainingJob(ctx, f.owner, in)
	if err != nil || created || again.ID != job.ID {
		t.Fatalf("idempotency: %+v created=%v err=%v", again, created, err)
	}
	changed := in
	changed.Iterations = 101
	if _, _, err = f.a.createTrainingJob(ctx, f.owner, changed); !errors.Is(err, errConflict) {
		t.Fatalf("request key reused with different job: %v", err)
	}
	parallel := in
	parallel.RequestKey = "train-fixture-0002"
	if _, _, err = f.a.createTrainingJob(ctx, f.owner, parallel); !errors.Is(err, errTrainingJobBusy) {
		t.Fatalf("parallel job admitted: %v", err)
	}

	ws, claimedID, ok, err := f.a.claimNextTrainingJobForWorkspace(ctx, f.ws)
	if err != nil || !ok || ws != f.ws || claimedID != job.ID {
		t.Fatalf("claim: ws=%s id=%s ok=%v err=%v", ws, claimedID, ok, err)
	}
	result, _ := json.Marshal(map[string]any{
		"evaluation":          runner.TrainingEvaluation{Version: runner.TrainingEvaluationVersion, TestSHA256: strings.Repeat("c", 64), Samples: 10, BaselineMilli: 2000, AdapterMilli: 1800},
		"dataset_sha256":      dataset.SHA256,
		"model_revision":      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"adapter_sha256":      "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"duration_seconds":    12.5,
		"training_executed":   true,
		"production_promoted": false,
	})
	if err = f.a.applyTrainingRunnerBatch(ctx, runnerAuth{WorkspaceID: f.ws, RunnerID: runnerID}, job.ID, runner.JobEventBatch{JobID: job.ID, Data: result, Done: true}); err != nil {
		t.Fatal(err)
	}
	finished, err := scanTrainingJob(f.a.db.pool.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2", f.ws, job.ID))
	if err != nil || finished.Status != "succeeded" || finished.CostNanosUSD != 0 || finished.DurationMS != 12500 || finished.AdapterSHA256 == "" || finished.ModelRevision == "" {
		t.Fatalf("terminal job: %+v err=%v", finished, err)
	}

	second, created, err := f.a.createTrainingJob(ctx, f.owner, parallel)
	if err != nil || !created || second.Status != "queued" {
		t.Fatalf("second job: %+v created=%v err=%v", second, created, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/training-jobs/"+second.ID+"/cancel", nil)
	req.SetPathValue("id", second.ID)
	rec := httptest.NewRecorder()
	f.a.cancelTrainingJobHTTP(rec, req, f.owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cancelled TrainingJob
	if json.Unmarshal(rec.Body.Bytes(), &cancelled) != nil || cancelled.Status != "cancelled" {
		t.Fatalf("cancelled job: %s", rec.Body.String())
	}
	third := in
	third.RequestKey = "train-fixture-0003"
	if _, _, err = f.a.createTrainingJob(ctx, f.owner, third); !errors.Is(err, errTrainingJobQuota) {
		t.Fatalf("daily quota not enforced: %v", err)
	}

	foreign := f.owner
	foreign.workspace = newID("foreign")
	if _, _, err = f.a.createTrainingJob(ctx, foreign, in); !errors.Is(err, errTrainingOwner) {
		t.Fatalf("foreign workspace reached training data: %v", err)
	}
}
