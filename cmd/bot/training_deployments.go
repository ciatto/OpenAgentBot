package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
	"github.com/jackc/pgx/v5"
)

const trainingServeEndpoint = "http://127.0.0.1:18081/v1"
const trainingServePort = 18081

var (
	errTrainingDeploymentNotFound = errors.New("training deployment not found")
	errTrainingDeploymentBusy     = errors.New("training deployment already active")
	errTrainingPromotionNotReady  = errors.New("training job is not promotable")
)

type TrainingDeployment struct {
	ID                        string     `json:"id"`
	TrainingJobID             string     `json:"training_job_id"`
	BotID                     string     `json:"bot_id"`
	RunnerID                  string     `json:"runner_id"`
	ProviderAccountID         string     `json:"provider_account_id"`
	EndpointURL               string     `json:"endpoint_url"`
	ModelID                   string     `json:"model_id"`
	BaseBotRevision           int64      `json:"base_bot_revision"`
	PreviousProviderID        string     `json:"previous_provider_id"`
	PreviousProviderAccountID string     `json:"previous_provider_account_id"`
	PreviousModelID           string     `json:"previous_model_id"`
	PreviousRunnerID          string     `json:"previous_runner_id"`
	Status                    string     `json:"status"`
	ErrorCode                 string     `json:"error_code,omitempty"`
	CreatedBy                 string     `json:"created_by"`
	CreatedAt                 time.Time  `json:"created_at"`
	ActivatedAt               *time.Time `json:"activated_at,omitempty"`
	RolledBackAt              *time.Time `json:"rolled_back_at,omitempty"`
}

type trainingPromotionInput struct {
	BotID   string `json:"bot_id"`
	Confirm bool   `json:"confirm"`
}

const trainingDeploymentColumns = `id,training_job_id,bot_id,runner_id,provider_account_id,endpoint_url,model_id,base_bot_revision,previous_provider_id,previous_provider_account_id,previous_model_id,previous_runner_id,status,error_code,created_by,created_at,activated_at,rolled_back_at`

func scanTrainingDeployment(row pgx.Row) (TrainingDeployment, error) {
	var d TrainingDeployment
	err := row.Scan(&d.ID, &d.TrainingJobID, &d.BotID, &d.RunnerID, &d.ProviderAccountID, &d.EndpointURL, &d.ModelID, &d.BaseBotRevision, &d.PreviousProviderID, &d.PreviousProviderAccountID, &d.PreviousModelID, &d.PreviousRunnerID, &d.Status, &d.ErrorCode, &d.CreatedBy, &d.CreatedAt, &d.ActivatedAt, &d.RolledBackAt)
	return d, err
}

func (a *application) workspaceBot(ctx context.Context, ws, id string) (Bot, error) {
	bots, err := a.bots(ctx, ws)
	if err != nil {
		return Bot{}, err
	}
	for _, b := range bots {
		if b.ID == id && b.Status == "active" {
			return b, nil
		}
	}
	return Bot{}, errInvalid
}

func (a *application) markTrainingDeploymentFailed(ctx context.Context, ws, id, code string) {
	_, _ = a.db.pool.Exec(ctx, "UPDATE bot_training_deployments SET status='failed',error_code=$3 WHERE workspace_id=$1 AND id=$2 AND status='activating'", ws, id, code)
}

func (a *application) stopTrainingServeBestEffort(runnerID, ws, trainingJobID string) {
	if a.runners == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, _ = a.runners.dispatch(ctx, runnerID, runner.JobAssignment{Kind: "training_unserve", WorkspaceID: ws, Text: trainingJobID}, nil)
}

func (a *application) promoteTrainingJob(ctx context.Context, who actor, trainingJobID string, in trainingPromotionInput) (TrainingDeployment, error) {
	in.BotID = strings.TrimSpace(in.BotID)
	trainingJobID = strings.TrimSpace(trainingJobID)
	if !in.Confirm || in.BotID == "" || trainingJobID == "" || a.runners == nil {
		return TrainingDeployment{}, errInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		return TrainingDeployment{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":training-deployments"); err != nil {
		return TrainingDeployment{}, err
	}
	job, err := scanTrainingJob(tx.QueryRow(ctx, "SELECT "+trainingJobColumns+" FROM bot_training_jobs WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, trainingJobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return TrainingDeployment{}, errTrainingJobNotFound
	}
	if err != nil {
		return TrainingDeployment{}, err
	}
	if job.Status != "succeeded" || job.AdapterSHA256 == "" || job.ModelRevision == "" || job.RunnerID == "" || !job.Evaluation.Passed() || (job.BotID != "" && job.BotID != in.BotID) {
		return TrainingDeployment{}, errTrainingPromotionNotReady
	}
	var datasetEligible bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bot_training_datasets WHERE workspace_id=$1 AND id=$2 AND sha256=$3 AND review_complete AND revoked_at IS NULL)", who.workspace, job.DatasetID, job.DatasetSHA256).Scan(&datasetEligible); err != nil || !datasetEligible {
		return TrainingDeployment{}, errTrainingPromotionNotReady
	}
	var prevProv, prevAcct, prevModel, prevRunner, status string
	var revision int64
	if err = tx.QueryRow(ctx, "SELECT provider_id,provider_account_id,model_id,runner_id,status,revision FROM bots WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, in.BotID).Scan(&prevProv, &prevAcct, &prevModel, &prevRunner, &status, &revision); err != nil || status != "active" {
		return TrainingDeployment{}, errInvalid
	}
	var capable bool
	if err = tx.QueryRow(ctx, `SELECT status='online' AND last_seen_at>now()-interval '45 seconds' AND COALESCE((capabilities->>'training_available')::boolean,false) FROM bot_runners WHERE workspace_id=$1 AND id=$2`, who.workspace, job.RunnerID).Scan(&capable); err != nil || !capable {
		return TrainingDeployment{}, errTrainingRunner
	}
	var occupied bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bot_training_deployments WHERE workspace_id=$1 AND status IN ('activating','active') AND (bot_id=$2 OR runner_id=$3))", who.workspace, in.BotID, job.RunnerID).Scan(&occupied); err != nil {
		return TrainingDeployment{}, err
	}
	if occupied {
		return TrainingDeployment{}, errTrainingDeploymentBusy
	}
	id := newID("tdep")
	accountID := "mlx_" + id
	modelID := "ciatto-mlx/" + job.ID
	_, err = scanTrainingDeployment(tx.QueryRow(ctx, `INSERT INTO bot_training_deployments(workspace_id,id,training_job_id,bot_id,runner_id,provider_account_id,endpoint_url,model_id,base_bot_revision,previous_provider_id,previous_provider_account_id,previous_model_id,previous_runner_id,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING `+trainingDeploymentColumns, who.workspace, id, job.ID, in.BotID, job.RunnerID, accountID, trainingServeEndpoint, modelID, revision, prevProv, prevAcct, prevModel, prevRunner, who.subject))
	if err != nil {
		return TrainingDeployment{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TrainingDeployment{}, err
	}

	serveCtx, serveCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer serveCancel()
	batch, err := a.runners.dispatch(serveCtx, job.RunnerID, runner.JobAssignment{Kind: "training_serve", WorkspaceID: who.workspace, TrainingServe: &runner.TrainingServeAssignment{TrainingJobID: job.ID, DatasetSHA256: job.DatasetSHA256, AdapterSHA256: job.AdapterSHA256, ModelRevision: job.ModelRevision, Port: trainingServePort}}, nil)
	var served struct {
		Ready         bool   `json:"ready"`
		Endpoint      string `json:"endpoint"`
		TrainingJobID string `json:"training_job_id"`
		AdapterSHA256 string `json:"adapter_sha256"`
		ModelRevision string `json:"model_revision"`
	}
	if err != nil || json.Unmarshal(batch.Data, &served) != nil || !served.Ready || served.Endpoint != trainingServeEndpoint || served.TrainingJobID != job.ID || served.AdapterSHA256 != job.AdapterSHA256 || served.ModelRevision != job.ModelRevision {
		a.markTrainingDeploymentFailed(context.Background(), who.workspace, id, "SERVE_FAILED")
		a.stopTrainingServeBestEffort(job.RunnerID, who.workspace, job.ID)
		return TrainingDeployment{}, errTrainingPromotionNotReady
	}
	_, err = a.db.pool.Exec(context.Background(), `INSERT INTO bot_provider_accounts(workspace_id,provider_id,id,label,auth_method,endpoint_url,status,enabled) VALUES($1,$2,$3,$4,'endpoint',$5,'ready',true) ON CONFLICT(workspace_id,provider_id,id) DO UPDATE SET endpoint_url=EXCLUDED.endpoint_url,status='ready',enabled=true,updated_at=now()`, who.workspace, providers.ProviderOpenAICompat, accountID, "MLX · "+job.ID, trainingServeEndpoint)
	if err != nil {
		a.markTrainingDeploymentFailed(context.Background(), who.workspace, id, "ACCOUNT_FAILED")
		a.stopTrainingServeBestEffort(job.RunnerID, who.workspace, job.ID)
		return TrainingDeployment{}, err
	}
	bot, err := a.workspaceBot(context.Background(), who.workspace, in.BotID)
	if err != nil || bot.Revision != revision {
		a.markTrainingDeploymentFailed(context.Background(), who.workspace, id, "BOT_CHANGED")
		a.stopTrainingServeBestEffort(job.RunnerID, who.workspace, job.ID)
		return TrainingDeployment{}, errConflict
	}
	bot.ProviderID, bot.ProviderAccountID, bot.ModelID, bot.RunnerID = providers.ProviderOpenAICompat, accountID, modelID, job.RunnerID
	if _, err = a.saveBot(context.Background(), who, bot); err != nil {
		_, _ = a.db.pool.Exec(context.Background(), "UPDATE bot_provider_accounts SET enabled=false,status='disabled' WHERE workspace_id=$1 AND provider_id=$2 AND id=$3", who.workspace, providers.ProviderOpenAICompat, accountID)
		a.markTrainingDeploymentFailed(context.Background(), who.workspace, id, "BOT_BIND_FAILED")
		a.stopTrainingServeBestEffort(job.RunnerID, who.workspace, job.ID)
		return TrainingDeployment{}, err
	}
	_, err = a.db.pool.Exec(context.Background(), "UPDATE bot_training_deployments SET status='active',activated_at=now(),error_code='' WHERE workspace_id=$1 AND id=$2 AND status='activating'", who.workspace, id)
	if err != nil {
		return TrainingDeployment{}, err
	}
	_, _ = a.db.pool.Exec(context.Background(), "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.deployment_activated',$3)", who.workspace, who.subject, id)
	return scanTrainingDeployment(a.db.pool.QueryRow(context.Background(), "SELECT "+trainingDeploymentColumns+" FROM bot_training_deployments WHERE workspace_id=$1 AND id=$2", who.workspace, id))
}

func (a *application) rollbackTrainingDeployment(ctx context.Context, who actor, id string) (TrainingDeployment, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TrainingDeployment{}, errInvalid
	}
	d, err := scanTrainingDeployment(a.db.pool.QueryRow(ctx, "SELECT "+trainingDeploymentColumns+" FROM bot_training_deployments WHERE workspace_id=$1 AND id=$2", who.workspace, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return TrainingDeployment{}, errTrainingDeploymentNotFound
	}
	if err != nil {
		return TrainingDeployment{}, err
	}
	if d.Status != "active" {
		return TrainingDeployment{}, errConflict
	}
	bot, err := a.workspaceBot(ctx, who.workspace, d.BotID)
	if err != nil {
		return TrainingDeployment{}, err
	}
	if bot.ProviderID != providers.ProviderOpenAICompat || bot.ProviderAccountID != d.ProviderAccountID || bot.ModelID != d.ModelID || bot.RunnerID != d.RunnerID {
		return TrainingDeployment{}, errConflict
	}
	bot.ProviderID, bot.ProviderAccountID, bot.ModelID, bot.RunnerID = d.PreviousProviderID, d.PreviousProviderAccountID, d.PreviousModelID, d.PreviousRunnerID
	if _, err = a.saveBot(ctx, who, bot); err != nil {
		return TrainingDeployment{}, err
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return TrainingDeployment{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "UPDATE bot_training_deployments SET status='rolled_back',rolled_back_at=now() WHERE workspace_id=$1 AND id=$2 AND status='active'", who.workspace, id); err != nil {
		return TrainingDeployment{}, err
	}
	if _, err = tx.Exec(ctx, "UPDATE bot_provider_accounts SET enabled=false,status='disabled',updated_at=now() WHERE workspace_id=$1 AND provider_id=$2 AND id=$3", who.workspace, providers.ProviderOpenAICompat, d.ProviderAccountID); err != nil {
		return TrainingDeployment{}, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'training.deployment_rolled_back',$3)", who.workspace, who.subject, id); err != nil {
		return TrainingDeployment{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TrainingDeployment{}, err
	}
	a.stopTrainingServeBestEffort(d.RunnerID, who.workspace, d.TrainingJobID)
	return scanTrainingDeployment(a.db.pool.QueryRow(context.Background(), "SELECT "+trainingDeploymentColumns+" FROM bot_training_deployments WHERE workspace_id=$1 AND id=$2", who.workspace, id))
}

func writeTrainingDeploymentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTrainingDeploymentNotFound):
		writeError(w, http.StatusNotFound, "TRAINING_DEPLOYMENT_NOT_FOUND", "Deploy de treinamento não encontrado.")
	case errors.Is(err, errTrainingDeploymentBusy):
		writeError(w, http.StatusConflict, "TRAINING_DEPLOYMENT_ACTIVE", "Este bot ou runner já possui um adapter MLX ativo.")
	case errors.Is(err, errTrainingPromotionNotReady):
		writeError(w, http.StatusConflict, "TRAINING_PROMOTION_NOT_READY", "O adapter ainda não passou na avaliação holdout, o dataset foi revogado ou o runner privado não está pronto.")
	default:
		writeTrainingJobError(w, err)
	}
}

func (a *application) promoteTrainingJobHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	var in trainingPromotionInput
	if readBody(w, r, &in) != nil {
		writeTrainingDeploymentError(w, errInvalid)
		return
	}
	d, err := a.promoteTrainingJob(r.Context(), who, r.PathValue("id"), in)
	if err != nil {
		writeTrainingDeploymentError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (a *application) trainingDeploymentsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, err := a.beginTrainingDatasetTx(ctx, who)
	if err != nil {
		writeTrainingDeploymentError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, "SELECT "+trainingDeploymentColumns+" FROM bot_training_deployments WHERE workspace_id=$1 ORDER BY created_at DESC,id LIMIT 100", who.workspace)
	if err != nil {
		writeTrainingDeploymentError(w, err)
		return
	}
	out := []TrainingDeployment{}
	for rows.Next() {
		d, scanErr := scanTrainingDeployment(rows)
		if scanErr != nil {
			rows.Close()
			writeTrainingDeploymentError(w, scanErr)
			return
		}
		out = append(out, d)
	}
	rows.Close()
	if err = rows.Err(); err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeTrainingDeploymentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployments": out})
}

func (a *application) rollbackTrainingDeploymentHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if readBody(w, r, &in) != nil || !in.Confirm {
		writeTrainingDeploymentError(w, errInvalid)
		return
	}
	d, err := a.rollbackTrainingDeployment(r.Context(), who, r.PathValue("id"))
	if err != nil {
		writeTrainingDeploymentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (a *application) trainingServingDesiredHTTP(w http.ResponseWriter, r *http.Request) {
	auth, err := a.authenticateRunner(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid runner token.")
		return
	}
	var jobID, datasetSHA, adapterSHA, modelRevision, status string
	err = a.db.pool.QueryRow(r.Context(), `SELECT d.training_job_id,j.dataset_sha256,j.adapter_sha256,j.model_revision,d.status
FROM bot_training_deployments d JOIN bot_training_jobs j ON j.workspace_id=d.workspace_id AND j.id=d.training_job_id
WHERE d.workspace_id=$1 AND d.runner_id=$2 AND d.status IN ('activating','active') ORDER BY d.created_at DESC LIMIT 1`, auth.WorkspaceID, auth.RunnerID).Scan(&jobID, &datasetSHA, &adapterSHA, &modelRevision, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": true, "status": status, "workspace_id": auth.WorkspaceID, "training_job_id": jobID, "dataset_sha256": datasetSHA, "adapter_sha256": adapterSHA, "model_revision": modelRevision, "port": trainingServePort})
}
