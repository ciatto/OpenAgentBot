package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func attachTrainingServeFixture(t *testing.T, hub *runnerHub, workspace, runnerID string) {
	t.Helper()
	conn := &runnerStreamConn{workspace: workspace, runnerID: runnerID, jobs: make(chan runner.JobAssignment, 4)}
	hub.mu.Lock()
	hub.streams[runnerID] = conn
	hub.mu.Unlock()
	go func() {
		for i := 0; i < 2; i++ {
			job := <-conn.jobs
			batch := runner.JobEventBatch{JobID: job.JobID, Done: true}
			switch job.Kind {
			case "training_serve":
				if job.TrainingServe == nil {
					batch.Error = "missing serve assignment"
					break
				}
				raw, _ := json.Marshal(map[string]any{
					"ready": true, "endpoint": trainingServeEndpoint,
					"training_job_id": job.TrainingServe.TrainingJobID,
					"adapter_sha256":  job.TrainingServe.AdapterSHA256,
					"model_revision":  job.TrainingServe.ModelRevision,
				})
				batch.Data = raw
			case "training_unserve":
				raw, _ := json.Marshal(map[string]any{"stopped": true, "training_job_id": job.Text})
				batch.Data = raw
			default:
				batch.Error = "unexpected job kind"
			}
			hub.mu.Lock()
			pending := hub.jobs[job.JobID]
			hub.mu.Unlock()
			if pending != nil {
				pending.done <- batch
			}
		}
	}()
}

func TestTrainingPromotionAndRollbackPreserveBotBinding(t *testing.T) {
	f := newTenancyFixture(t)
	f.a.runners = newRunnerHub()
	ctx := t.Context()
	dataset, created, err := f.a.createTrainingDataset(ctx, f.owner, readyTrainingDatasetInput(t))
	if err != nil || !created {
		t.Fatalf("dataset: %v %v", created, err)
	}
	runnerID := addTrainingRunner(t, f)
	input := trainingJobInput{DatasetID: dataset.ID, BotID: f.bot.ID, RunnerID: runnerID, RequestKey: "train-promotion-0001", Confirm: true}
	job, created, err := f.a.createTrainingJob(ctx, f.owner, input)
	if err != nil || !created {
		t.Fatalf("job: %v %v", created, err)
	}
	_, claimedID, ok, err := f.a.claimNextTrainingJobForWorkspace(ctx, f.ws)
	if err != nil || !ok || claimedID != job.ID {
		t.Fatalf("claim: %s %v %v", claimedID, ok, err)
	}
	result, _ := json.Marshal(map[string]any{
		"evaluation":       runner.TrainingEvaluation{Version: runner.TrainingEvaluationVersion, TestSHA256: strings.Repeat("c", 64), Samples: 10, BaselineMilli: 2000, AdapterMilli: 1800},
		"dataset_sha256":   dataset.SHA256,
		"model_revision":   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"adapter_sha256":   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"duration_seconds": 1.5, "training_executed": true, "production_promoted": false,
	})
	if err = f.a.applyTrainingRunnerBatch(ctx, runnerAuth{WorkspaceID: f.ws, RunnerID: runnerID}, job.ID, runner.JobEventBatch{JobID: job.ID, Data: result, Done: true}); err != nil {
		t.Fatal(err)
	}
	// A valid but inferior holdout must never be promoted.
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET evaluation=jsonb_set(evaluation,'{adapter_milli}','2100'::jsonb) WHERE workspace_id=$1 AND id=$2", f.ws, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.promoteTrainingJob(ctx, f.owner, job.ID, trainingPromotionInput{BotID: f.bot.ID, Confirm: true}); !errors.Is(err, errTrainingPromotionNotReady) {
		t.Fatalf("inferior adapter: %v", err)
	}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET evaluation=NULL WHERE workspace_id=$1 AND id=$2", f.ws, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.promoteTrainingJob(ctx, f.owner, job.ID, trainingPromotionInput{BotID: f.bot.ID, Confirm: true}); !errors.Is(err, errTrainingPromotionNotReady) {
		t.Fatalf("unscored adapter: %v", err)
	}
	e := runner.TrainingEvaluation{Version: runner.TrainingEvaluationVersion, TestSHA256: strings.Repeat("c", 64), Samples: 10, BaselineMilli: 2000, AdapterMilli: 1800}
	if _, err = f.a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET evaluation=$3 WHERE workspace_id=$1 AND id=$2", f.ws, job.ID, e); err != nil {
		t.Fatal(err)
	}
	attachTrainingServeFixture(t, f.a.runners, f.ws, runnerID)

	before, err := f.a.workspaceBot(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := f.a.promoteTrainingJob(ctx, f.owner, job.ID, trainingPromotionInput{BotID: f.bot.ID, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if deployment.Status != "active" || deployment.PreviousProviderID != before.ProviderID || deployment.PreviousProviderAccountID != before.ProviderAccountID || deployment.PreviousModelID != before.ModelID || deployment.PreviousRunnerID != before.RunnerID {
		t.Fatalf("deployment lost previous binding: %+v", deployment)
	}
	after, err := f.a.workspaceBot(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ProviderID != providers.ProviderOpenAICompat || after.ProviderAccountID != deployment.ProviderAccountID || after.ModelID != deployment.ModelID || after.RunnerID != runnerID {
		t.Fatalf("promotion binding: %+v", after)
	}
	var endpoint string
	var enabled bool
	if err = f.a.db.pool.QueryRow(ctx, "SELECT endpoint_url,enabled FROM bot_provider_accounts WHERE workspace_id=$1 AND provider_id=$2 AND id=$3", f.ws, providers.ProviderOpenAICompat, deployment.ProviderAccountID).Scan(&endpoint, &enabled); err != nil || endpoint != trainingServeEndpoint || !enabled {
		t.Fatalf("provider account: %s %v %v", endpoint, enabled, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/runners/training-serving", nil)
	req.Header.Set("Authorization", "Bearer "+trainingRunnerFixtureToken(runnerID))
	rec := httptest.NewRecorder()
	f.a.trainingServingDesiredHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":true`) || !strings.Contains(rec.Body.String(), job.ID) {
		t.Fatalf("desired active serving: %d %s", rec.Code, rec.Body.String())
	}

	rolled, err := f.a.rollbackTrainingDeployment(ctx, f.owner, deployment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rolled.Status != "rolled_back" {
		t.Fatalf("rollback state: %+v", rolled)
	}
	restored, err := f.a.workspaceBot(ctx, f.ws, f.bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ProviderID != before.ProviderID || restored.ProviderAccountID != before.ProviderAccountID || restored.ModelID != before.ModelID || restored.RunnerID != before.RunnerID {
		t.Fatalf("rollback binding: before=%+v after=%+v", before, restored)
	}
	if err = f.a.db.pool.QueryRow(ctx, "SELECT enabled FROM bot_provider_accounts WHERE workspace_id=$1 AND provider_id=$2 AND id=$3", f.ws, providers.ProviderOpenAICompat, deployment.ProviderAccountID).Scan(&enabled); err != nil || enabled {
		t.Fatalf("promoted account still enabled: %v %v", enabled, err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/runners/training-serving", nil)
	req.Header.Set("Authorization", "Bearer "+trainingRunnerFixtureToken(runnerID))
	rec = httptest.NewRecorder()
	f.a.trainingServingDesiredHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"active":false`) {
		t.Fatalf("desired rollback serving: %d %s", rec.Code, rec.Body.String())
	}
}
