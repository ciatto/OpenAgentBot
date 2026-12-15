package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
	"github.com/jackc/pgx/v5"
)

const (
	maxTrainingJobsPerDay = 2
	trainingJobTimeout    = 66 * time.Minute
	trainingReviewAck     = "CIATTO_REVIEWED_FOR_PRIVATE_FINETUNE"
)

var (
	errTrainingJobNotFound = errors.New("training job not found")
	errTrainingJobBusy     = errors.New("training job already active")
	errTrainingJobQuota    = errors.New("training job daily quota reached")
	errTrainingNotReady    = errors.New("training dataset is not MLX-ready")
	errTrainingRunner      = errors.New("training runner unavailable")
	trainingRequestKey     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,159}$`)
)

type TrainingJob struct {
	ID            string                     `json:"id"`
	DatasetID     string                     `json:"dataset_id"`
	DatasetSHA256 string                     `json:"dataset_sha256"`
	BotID         string                     `json:"bot_id,omitempty"`
	RunnerID      string                     `json:"runner_id"`
	RequestKey    string                     `json:"request_key"`
	Status        string                     `json:"status"`
	Iterations    int                        `json:"iterations"`
	Layers        int                        `json:"layers"`
	MaxSeqLength  int                        `json:"max_seq_length"`
	Attempts      int                        `json:"attempts"`
	AdapterSHA256 string                     `json:"adapter_sha256,omitempty"`
	ModelRevision string                     `json:"model_revision,omitempty"`
	Evaluation    *runner.TrainingEvaluation `json:"evaluation,omitempty"`
	DurationMS    int64                      `json:"duration_ms,omitempty"`
	CostNanosUSD  int64                      `json:"cost_nanos_usd"`
	ErrorCode     string                     `json:"error_code,omitempty"`
	CreatedBy     string                     `json:"created_by"`
	CreatedAt     time.Time                  `json:"created_at"`
	StartedAt     *time.Time                 `json:"started_at,omitempty"`
	FinishedAt    *time.Time                 `json:"finished_at,omitempty"`
}

type trainingJobInput struct {
	DatasetID    string `json:"dataset_id"`
	BotID        string `json:"bot_id,omitempty"`
	RunnerID     string `json:"runner_id"`
	RequestKey   string `json:"request_key"`
	Iterations   int    `json:"iterations,omitempty"`
	Layers       int    `json:"layers,omitempty"`
	MaxSeqLength int    `json:"max_seq_length,omitempty"`
	Confirm      bool   `json:"confirm"`
}

const trainingJobColumns = `id,dataset_id,dataset_sha256,bot_id,runner_id,request_key,status,iterations,layers,max_seq_length,attempts,adapter_sha256,model_revision,evaluation,duration_ms,cost_nanos_usd,error_code,created_by,created_at,started_at,finished_at`

func scanTrainingJob(row pgx.Row) (TrainingJob, error) {
	var j TrainingJob
	err := row.Scan(&j.ID, &j.DatasetID, &j.DatasetSHA256, &j.BotID, &j.RunnerID, &j.RequestKey, &j.Status, &j.Iterations, &j.Layers, &j.MaxSeqLength, &j.Attempts, &j.AdapterSHA256, &j.ModelRevision, &j.Evaluation, &j.DurationMS, &j.CostNanosUSD, &j.ErrorCode, &j.CreatedBy, &j.CreatedAt, &j.StartedAt, &j.FinishedAt)
	return j, err
}

func trainingPartition(group string, holdout bool) string {
	if holdout {
		return "test"
	}
	sum := sha256.Sum256([]byte(trainingDatasetFormat + ":" + group))
	n := binary.BigEndian.Uint32(sum[:4]) % 100
	if n < 80 {
		return "train"
	}
	if n < 90 {
		return "valid"
	}
	return "test"
}

func trainingDatasetReadyForMLX(examples []TrainingExample) bool {
	holdoutGroups, groups := map[string]bool{}, map[string]bool{}
	for _, e := range examples {
		groups[e.GroupID] = true
		if e.Holdout {
			holdoutGroups[e.GroupID] = true
		}
	}
	counts := map[string]int{"train": 0, "valid": 0, "test": 0}
	for _, e := range examples {
		counts[trainingPartition(e.GroupID, holdoutGroups[e.GroupID])]++
	}
	return len(groups) >= 25 && counts["train"] >= 100 && counts["valid"] >= 10 && counts["test"] >= 10
}

func normalizedTrainingJobInput(in trainingJobInput) (trainingJobInput, error) {
	in.DatasetID, in.BotID, in.RunnerID, in.RequestKey = strings.TrimSpace(in.DatasetID), strings.TrimSpace(in.BotID), strings.TrimSpace(in.RunnerID), strings.TrimSpace(in.RequestKey)
	if in.Iterations == 0 {
		in.Iterations = 100
	}
	if in.Layers == 0 {
		in.Layers = 4
	}
	if in.MaxSeqLength == 0 {
		in.MaxSeqLength = 512
	}
	if !in.Confirm || in.DatasetID == "" || in.RunnerID == "" || !trainingRequestKey.MatchString(in.RequestKey) || in.Iterations < 1 || in.Iterations > 2000 || in.Layers < 1 || in.Layers > 16 || in.MaxSeqLength < 128 || in.MaxSeqLength > 2048 {
		return in, errInvalid
	}
	return in, nil
}

func (a *application) createTrainingJob(ctx context.Context, who actor, input trainingJobInput) (TrainingJob, bool, error) {
	var err error
	input, err = normalizedTrainingJobInput(input)
	if err != nil {
		return TrainingJob{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		return TrainingJob{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":training-jobs"); err != nil {
		return TrainingJob{}, false, err
	}

	existing, err := scanTrainingJob(tx.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND request_key=$2", who.workspace, input.RequestKey))
	if err == nil {
		if existing.DatasetID != input.DatasetID || existing.BotID != input.BotID || existing.RunnerID != input.RunnerID || existing.Iterations != input.Iterations || existing.Layers != input.Layers || existing.MaxSeqLength != input.MaxSeqLength {
			return TrainingJob{}, false, errConflict
		}
		return existing, false, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TrainingJob{}, false, err
	}

	dataset, examples, _, err := trainingDatasetInTx(ctx, tx, who.workspace, input.DatasetID)
	if err != nil {
		return TrainingJob{}, false, err
	}
	if dataset.RevokedAt != nil {
		return TrainingJob{}, false, errTrainingRevoked
	}
	if !dataset.ReviewComplete {
		return TrainingJob{}, false, errTrainingUnreviewed
	}
	if !trainingDatasetReadyForMLX(examples) {
		return TrainingJob{}, false, errTrainingNotReady
	}
	var trainingCapable bool
	err = tx.QueryRow(ctx, `SELECT COALESCE((capabilities->>'training_available')::boolean,false) AND COALESCE((capabilities->>'training_evaluation_available')::boolean,false) FROM bot_runners WHERE workspace_id=$1 AND id=$2 AND status<>'revoked'`, who.workspace, input.RunnerID).Scan(&trainingCapable)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !trainingCapable {
		return TrainingJob{}, false, errTrainingRunner
	}
	if err != nil {
		return TrainingJob{}, false, err
	}
	if input.BotID != "" {
		var exists bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2 AND status='active')", who.workspace, input.BotID).Scan(&exists); err != nil || !exists {
			if err == nil {
				err = errInvalid
			}
			return TrainingJob{}, false, err
		}
	}
	var active, recent int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM bot_training_jobs WHERE workspace_id=$1 AND status IN ('queued','running')", who.workspace).Scan(&active); err != nil {
		return TrainingJob{}, false, err
	}
	if active > 0 {
		return TrainingJob{}, false, errTrainingJobBusy
	}
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM bot_training_jobs WHERE workspace_id=$1 AND created_at>=now()-interval '24 hours'", who.workspace).Scan(&recent); err != nil {
		return TrainingJob{}, false, err
	}
	if recent >= maxTrainingJobsPerDay {
		return TrainingJob{}, false, errTrainingJobQuota
	}

	id := newID("train")
	job, err := scanTrainingJob(tx.QueryRow(ctx, `INSERT INTO bot_training_jobs
(workspace_id,id,dataset_id,dataset_sha256,bot_id,runner_id,request_key,status,iterations,layers,max_seq_length,created_by)
VALUES($1,$2,$3,$4,$5,$6,$7,'queued',$8,$9,$10,$11) RETURNING `+trainingJobColumns,
		who.workspace, id, dataset.ID, dataset.SHA256, input.BotID, input.RunnerID, input.RequestKey, input.Iterations, input.Layers, input.MaxSeqLength, who.subject))
	if err != nil {
		return TrainingJob{}, false, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.job_queued',$3)", who.workspace, who.subject, id); err != nil {
		return TrainingJob{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TrainingJob{}, false, err
	}
	return job, true, nil
}

func (a *application) claimNextTrainingJob(ctx context.Context) (string, string, bool, error) {
	return a.claimNextTrainingJobForWorkspace(ctx, "")
}

func (a *application) claimNextTrainingJobForWorkspace(ctx context.Context, onlyWorkspace string) (string, string, bool, error) {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return "", "", false, err
	}
	defer tx.Rollback(ctx)
	var workspace, id string
	err = tx.QueryRow(ctx, `SELECT j.workspace_id,j.id FROM bot_training_jobs j JOIN bot_runners r ON r.workspace_id=j.workspace_id AND r.id=j.runner_id
WHERE j.status='queued' AND j.attempts<3 AND r.status='online' AND r.last_seen_at>now()-interval '45 seconds'
AND COALESCE((r.capabilities->>'training_evaluation_available')::boolean,false) AND ($1='' OR j.workspace_id=$1)
ORDER BY j.created_at FOR UPDATE OF j SKIP LOCKED LIMIT 1`, strings.TrimSpace(onlyWorkspace)).Scan(&workspace, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	tag, err := tx.Exec(ctx, "UPDATE bot_training_jobs SET status='running',started_at=now(),attempts=attempts+1,error_code='' WHERE workspace_id=$1 AND id=$2 AND status='queued'", workspace, id)
	if err != nil || tag.RowsAffected() != 1 {
		return "", "", false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", "", false, err
	}
	return workspace, id, true, nil
}

func (a *application) executeTrainingJob(ctx context.Context, workspace, id string) {
	job, err := scanTrainingJob(a.db.pool.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2", workspace, id))
	if err != nil || job.Status != "running" {
		return
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		a.failTrainingJob(ctx, workspace, id, "DATABASE_UNAVAILABLE", false)
		return
	}
	dataset, _, payload, err := trainingDatasetInTx(ctx, tx, workspace, job.DatasetID)
	_ = tx.Rollback(ctx)
	if err != nil || dataset.SHA256 != job.DatasetSHA256 || dataset.RevokedAt != nil || !dataset.ReviewComplete {
		a.failTrainingJob(ctx, workspace, id, "DATASET_UNAVAILABLE", false)
		return
	}
	assignment := runner.JobAssignment{JobID: job.ID, Kind: "training_run", WorkspaceID: workspace, BotID: job.BotID, Training: &runner.TrainingAssignment{DatasetID: job.DatasetID, DatasetSHA256: job.DatasetSHA256, DatasetJSONL: string(payload), Iterations: job.Iterations, Layers: job.Layers, MaxSeqLength: job.MaxSeqLength, ReviewAck: trainingReviewAck}}
	dispatchCtx, cancel := context.WithTimeout(ctx, trainingJobTimeout)
	defer cancel()
	_, err = a.runners.dispatch(dispatchCtx, job.RunnerID, assignment, nil)
	if err == nil {
		return
	}
	var status string
	var attempts int
	if qerr := a.db.pool.QueryRow(context.Background(), "SELECT status,attempts FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2", workspace, id).Scan(&status, &attempts); qerr != nil || status != "running" {
		return
	}
	retry := attempts < 3 && (strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "queue full"))
	a.failTrainingJob(context.Background(), workspace, id, "RUNNER_UNAVAILABLE", retry)
}

func (a *application) failTrainingJob(ctx context.Context, workspace, id, code string, retry bool) {
	if retry {
		_, _ = a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET status='queued',started_at=NULL,error_code=$3 WHERE workspace_id=$1 AND id=$2 AND status='running'", workspace, id, code)
		return
	}
	_, _ = a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET status='failed',finished_at=now(),error_code=$3 WHERE workspace_id=$1 AND id=$2 AND status='running'", workspace, id, code)
}

func (a *application) applyTrainingRunnerBatch(ctx context.Context, auth runnerAuth, jobID string, batch runner.JobEventBatch) error {
	if !strings.HasPrefix(jobID, "train_") || !batch.Done {
		return nil
	}
	job, err := scanTrainingJob(a.db.pool.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2 AND runner_id=$3", auth.WorkspaceID, jobID, auth.RunnerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return errTrainingJobNotFound
	}
	if err != nil || job.Status == "cancelled" || job.Status == "succeeded" || job.Status == "failed" {
		return err
	}
	if job.Status != "running" {
		return errConflict
	}
	if batch.Error != "" {
		_, err = a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET status='failed',finished_at=now(),error_code='RUNNER_FAILED' WHERE workspace_id=$1 AND id=$2 AND status='running'", auth.WorkspaceID, jobID)
		return err
	}
	var result struct {
		DatasetSHA256      string                     `json:"dataset_sha256"`
		ModelRevision      string                     `json:"model_revision"`
		AdapterSHA256      string                     `json:"adapter_sha256"`
		Evaluation         *runner.TrainingEvaluation `json:"evaluation"`
		DurationSeconds    float64                    `json:"duration_seconds"`
		TrainingExecuted   bool                       `json:"training_executed"`
		ProductionPromoted bool                       `json:"production_promoted"`
	}
	if len(batch.Data) == 0 || len(batch.Data) > 64<<10 || json.Unmarshal(batch.Data, &result) != nil || result.DatasetSHA256 != job.DatasetSHA256 || !result.TrainingExecuted || result.ProductionPromoted || !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(result.ModelRevision) || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(result.AdapterSHA256) || !result.Evaluation.Valid() || result.DurationSeconds < 0 || result.DurationSeconds > 3900 {
		_, _ = a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET status='failed',finished_at=now(),error_code='RESULT_INTEGRITY' WHERE workspace_id=$1 AND id=$2 AND status='running'", auth.WorkspaceID, jobID)
		return errTrainingIntegrity
	}
	durationMS := int64(result.DurationSeconds * 1000)
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE bot_training_jobs SET status='succeeded',finished_at=now(),adapter_sha256=$3,model_revision=$4,duration_ms=$5,evaluation=$7,cost_nanos_usd=0,error_code='' WHERE workspace_id=$1 AND id=$2 AND runner_id=$6 AND status='running'`, auth.WorkspaceID, jobID, result.AdapterSHA256, result.ModelRevision, durationMS, auth.RunnerID, result.Evaluation)
	if err != nil || tag.RowsAffected() != 1 {
		return errConflict
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.job_succeeded',$3)", auth.WorkspaceID, "runner:"+auth.RunnerID, jobID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *application) trainingWorker(ctx context.Context) {
	_, _ = a.db.pool.Exec(ctx, "UPDATE bot_training_jobs SET status='failed',finished_at=now(),error_code='STALE_RUNNING' WHERE status='running' AND started_at<now()-interval '70 minutes'")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			workspace, id, ok, err := a.claimNextTrainingJob(ctx)
			if err == nil && ok {
				go a.executeTrainingJob(ctx, workspace, id)
			}
		}
	}
}

func writeTrainingJobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTrainingJobNotFound):
		writeError(w, http.StatusNotFound, "TRAINING_JOB_NOT_FOUND", "Job de treinamento não encontrado.")
	case errors.Is(err, errTrainingNotReady):
		writeError(w, http.StatusConflict, "TRAINING_DATASET_NOT_READY", "O dataset ainda não atende aos mínimos do compilador MLX: 100 treino, 10 validação, 10 teste e 25 grupos independentes.")
	case errors.Is(err, errTrainingRunner):
		writeError(w, http.StatusConflict, "TRAINING_RUNNER_UNAVAILABLE", "O runner selecionado não possui o treinamento MLX privado configurado.")
	case errors.Is(err, errTrainingJobBusy):
		writeError(w, http.StatusConflict, "TRAINING_JOB_ACTIVE", "Este workspace já possui um treinamento ativo.")
	case errors.Is(err, errTrainingJobQuota):
		writeError(w, http.StatusTooManyRequests, "TRAINING_DAILY_LIMIT", "Limite de dois treinamentos por workspace em 24 horas atingido.")
	default:
		writeTrainingDatasetError(w, err)
	}
}

func (a *application) createTrainingJobHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	var in trainingJobInput
	if readBody(w, r, &in) != nil {
		writeTrainingJobError(w, errInvalid)
		return
	}
	job, created, err := a.createTrainingJob(r.Context(), who, in)
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, job)
}

func (a *application) trainingJobsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 ORDER BY created_at DESC,id LIMIT 100", who.workspace)
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	jobs := []TrainingJob{}
	for rows.Next() {
		job, scanErr := scanTrainingJob(rows)
		if scanErr != nil {
			rows.Close()
			writeTrainingJobError(w, scanErr)
			return
		}
		jobs = append(jobs, job)
	}
	rows.Close()
	if err = rows.Err(); err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs, "daily_limit": maxTrainingJobsPerDay})
}

func (a *application) trainingJobHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	job, err := scanTrainingJob(tx.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2", who.workspace, r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		err = errTrainingJobNotFound
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (a *application) cancelTrainingJobHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	job, err := scanTrainingJob(tx.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		err = errTrainingJobNotFound
	}
	wasRunning := err == nil && job.Status == "running"
	if err == nil && (job.Status == "queued" || job.Status == "running") {
		job, err = scanTrainingJob(tx.QueryRow(ctx, `UPDATE bot_training_jobs SET status='cancelled',finished_at=now(),error_code='CANCELLED' WHERE workspace_id=$1 AND id=$2 RETURNING `+trainingJobColumns, who.workspace, job.ID))
		if err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.job_cancelled',$3)", who.workspace, who.subject, job.ID)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingJobError(w, err)
		return
	}
	if wasRunning && a.runners != nil {
		go func(runnerID, target, workspace string) {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = a.runners.dispatch(cancelCtx, runnerID, runner.JobAssignment{Kind: "training_cancel", WorkspaceID: workspace, Text: target}, nil)
		}(job.RunnerID, job.ID, who.workspace)
	}
	writeJSON(w, http.StatusOK, job)
}
