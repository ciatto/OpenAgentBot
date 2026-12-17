package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/nanogate"
	"github.com/ciatto/OpenAgentBot/internal/runner"
	"github.com/jackc/pgx/v5"
)

type nanoInput struct {
	RequestKey string `json:"request_key"`
	Dataset    string `json:"dataset_sha256"`
	Arch       string `json:"arch"`
	Params     int    `json:"params"`
	Epochs     int    `json:"epochs"`
	Seed       int    `json:"seed"`
	Confirm    bool   `json:"confirm"`
}
type nanoJob struct {
	ID         string                `json:"id"`
	Runner     string                `json:"runner_id"`
	Status     string                `json:"status"`
	Assignment runner.NanoAssignment `json:"assignment"`
	Result     *runner.NanoResult    `json:"result,omitempty"`
	Created    time.Time             `json:"created_at"`
}

const nanoCols = "id,runner_id,status,assignment,result,created_at"

func scanNano(row pgx.Row) (j nanoJob, err error) {
	err = row.Scan(&j.ID, &j.Runner, &j.Status, &j.Assignment, &j.Result, &j.Created)
	return
}

// Callers hold the workspace training-jobs transaction lock.
func checkTrainingQuota(ctx context.Context, tx pgx.Tx, workspace string, withNano bool) error {
	query := "SELECT status,created_at FROM bot_training_jobs WHERE workspace_id=$1"
	if withNano {
		query += " UNION ALL SELECT status,created_at FROM bot_nano_jobs WHERE workspace_id=$1"
	}
	var active, recent int
	err := tx.QueryRow(ctx, "SELECT count(*) FILTER(WHERE status IN ('queued','running')), count(*) FILTER(WHERE created_at>=now()-interval '24 hours') FROM ("+query+") j", workspace).Scan(&active, &recent)
	if err != nil {
		return err
	}
	if active > 0 {
		return errTrainingJobBusy
	}
	if recent >= maxTrainingJobsPerDay {
		return errTrainingJobQuota
	}
	return nil
}

func queueNano(ctx context.Context, tx pgx.Tx, who actor, in nanoInput) (nanoJob, bool, error) {
	var empty nanoJob
	c := runner.NanoAssignment{JobID: newID("nano"), WorkspaceID: who.workspace, DatasetSHA256: in.Dataset, Arch: in.Arch, Params: in.Params, Epochs: in.Epochs, Seed: in.Seed}
	if !in.Confirm || !trainingRequestKey.MatchString(in.RequestKey) || !c.Valid() {
		return empty, false, errInvalid
	}
	if _, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":training-jobs"); e != nil {
		return empty, false, e
	}
	existing, e := scanNano(tx.QueryRow(ctx, "SELECT "+nanoCols+" FROM bot_nano_jobs WHERE workspace_id=$1 AND request_key=$2", who.workspace, in.RequestKey))
	if e == nil {
		c.JobID = existing.ID
		if c != existing.Assignment {
			return empty, false, errConflict
		}
		return existing, false, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return empty, false, e
	}
	if e = checkTrainingQuota(ctx, tx, who.workspace, true); e != nil {
		return empty, false, e
	}
	var id string
	e = tx.QueryRow(ctx, `SELECT r.id FROM bot_runners r WHERE r.workspace_id=$1 AND status='online' AND last_seen_at>now()-interval '45 seconds'
 AND capabilities->>'nano_available'='true' AND capabilities->>'nano_dataset_sha256'=$2
 ORDER BY (SELECT max(j.created_at) FROM bot_nano_jobs j WHERE j.workspace_id=r.workspace_id AND j.runner_id=r.id) NULLS FIRST,last_seen_at DESC,r.id LIMIT 1 FOR SHARE OF r`, who.workspace, in.Dataset).Scan(&id)
	if errors.Is(e, pgx.ErrNoRows) {
		return empty, false, errTrainingRunner
	}
	if e != nil {
		return empty, false, e
	}
	job, e := scanNano(tx.QueryRow(ctx, `INSERT INTO bot_nano_jobs(workspace_id,id,runner_id,request_key,created_by,assignment,status) VALUES($1,$2,$3,$4,$5,$6,'queued') RETURNING `+nanoCols, who.workspace, c.JobID, id, in.RequestKey, who.subject, c))
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'nano.queued',$3)", who.workspace, who.subject, c.JobID)
	}
	return job, true, e
}
func (a *application) nanoHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	if !a.db.nanoReady {
		writeError(w, 503, "NANO_SCHEMA_UNAVAILABLE", "Registro Nano indisponível.")
		return
	}
	var in nanoInput
	if r.Method == "POST" && readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), trainingDatasetTimeout)
	defer cancel()
	tx, e := a.beginTrainingDatasetTx(ctx, who)
	if e != nil {
		writeTrainingJobError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	if r.Method == "POST" {
		j, created, e := queueNano(ctx, tx, who, in)
		if errors.Is(e, errTrainingRunner) {
			writeError(w, 409, "NANO_RUNNER_UNAVAILABLE", "Nenhum runner Nano online com este conjunto de dados.")
			return
		}
		if e == nil {
			e = tx.Commit(ctx)
		}
		if e != nil {
			writeTrainingJobError(w, e)
			return
		}
		status := 200
		if created {
			status = 201
		}
		writeJSON(w, status, j)
		return
	}
	rows, e := tx.Query(ctx, "SELECT "+nanoCols+" FROM bot_nano_jobs WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 100", who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	jobs, e := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nanoJob, error) { return scanNano(row) })
	if e != nil {
		apiError(w, e)
		return
	}
	var history json.RawMessage
	e = tx.QueryRow(ctx, `SELECT coalesce(json_agg(v),'[]') FROM (SELECT revision,job_id,action,created_at FROM bot_nano_versions WHERE workspace_id=$1 ORDER BY revision DESC LIMIT 100) v`, who.workspace).Scan(&history)
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"jobs": jobs, "versions": history})
}

// Use the existing training worker and the paired runner's authenticated SSE channel.
// A bounded lease expires even if the dispatching process dies.
func (a *application) runNextNano(parent context.Context, scope string) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Minute)
	defer cancel()
	_, err := a.db.pool.Exec(ctx, `UPDATE bot_nano_jobs SET status='failed',finished_at=now() WHERE ($1='' OR workspace_id=$1) AND
 ((status='running' AND started_at<now()-interval '7 minutes') OR (status='queued' AND created_at<now()-interval '2 minutes'))`, scope)
	if err != nil {
		return
	}
	var job runner.NanoAssignment
	var rid, subject string
	err = a.db.pool.QueryRow(ctx, `WITH picked AS (
 SELECT j.workspace_id,j.id FROM bot_nano_jobs j JOIN bot_runners r ON r.workspace_id=j.workspace_id AND r.id=j.runner_id
 JOIN bot_workspaces w ON w.id=j.workspace_id JOIN bot_workspace_members m ON m.workspace_id=w.id AND m.subject=j.created_by
 WHERE j.status='queued' AND ($1='' OR j.workspace_id=$1) AND w.status='active' AND m.status='active' AND m.role='owner' AND m.issuer=$2
 AND r.status='online' AND r.last_seen_at>now()-interval '45 seconds' AND r.capabilities->>'nano_available'='true'
 AND r.capabilities->>'nano_dataset_sha256'=j.assignment->>'dataset_sha256'
 ORDER BY j.created_at FOR UPDATE OF j SKIP LOCKED LIMIT 1)
 UPDATE bot_nano_jobs j SET status='running',started_at=now() FROM picked p WHERE j.workspace_id=p.workspace_id AND j.id=p.id
 RETURNING j.assignment,j.runner_id,j.created_by`, scope, strings.TrimRight(a.cfg.coreIssuer, "/")).Scan(&job, &rid, &subject)
	if err != nil {
		return
	}
	success := false
	defer func() {
		if !success {
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_, _ = a.db.pool.Exec(cleanup, "UPDATE bot_nano_jobs SET status='failed',finished_at=now() WHERE workspace_id=$1 AND id=$2 AND status='running'", job.WorkspaceID, job.JobID)
		}
	}()
	res, e := a.runners.dispatch(ctx, rid, runner.JobAssignment{Kind: "nano_train", JobID: job.JobID, WorkspaceID: job.WorkspaceID, Nano: &job}, nil)
	var result runner.NanoResult
	if e != nil || !res.Done || json.Unmarshal(res.Data, &result) != nil || !result.Valid(job) {
		return
	}
	data, _ := base64.StdEncoding.DecodeString(result.ModelBase64)
	result.ModelBase64 = ""
	data, e = a.db.seal(string(data), "nano:"+job.WorkspaceID+":"+job.JobID)
	if e != nil {
		return
	}
	tx, e := a.beginTrainingDatasetTx(ctx, actor{workspace: job.WorkspaceID, role: "owner", subject: subject})
	if e != nil {
		return
	}
	defer tx.Rollback(ctx)
	var authorized bool
	e = tx.QueryRow(ctx, `SELECT status<>'revoked' AND capabilities->>'nano_available'='true' AND capabilities->>'nano_dataset_sha256'=$3 FROM bot_runners WHERE workspace_id=$1 AND id=$2 FOR SHARE`, job.WorkspaceID, rid, job.DatasetSHA256).Scan(&authorized)
	if e != nil || !authorized {
		return
	}
	tag, e := tx.Exec(ctx, `UPDATE bot_nano_jobs SET result=$3,model=$4,status='succeeded',finished_at=now() WHERE workspace_id=$1 AND id=$2 AND status='running' AND runner_id=$5`, job.WorkspaceID, job.JobID, result, data, rid)
	if e != nil || tag.RowsAffected() != 1 {
		return
	}
	_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'nano.registered',$3)", job.WorkspaceID, rid, job.JobID)
	success = e == nil && tx.Commit(ctx) == nil
}
func (a *application) verifiedNano(ctx context.Context, tx pgx.Tx, ws, id string) ([]byte, string, error) {
	var model []byte
	var c runner.NanoAssignment
	var result runner.NanoResult
	e := tx.QueryRow(ctx, "SELECT assignment,result,model FROM bot_nano_jobs WHERE workspace_id=$1 AND id=$2 AND status='succeeded' FOR SHARE", ws, id).Scan(&c, &result, &model)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, "", errTrainingJobNotFound
	}
	if e != nil {
		return nil, "", e
	}
	plain, e := a.db.open(model, "nano:"+ws+":"+id)
	if e != nil {
		return nil, "", errConflict
	}
	model = []byte(plain)
	result.ModelBase64 = base64.StdEncoding.EncodeToString(model)
	if c.WorkspaceID != ws || c.JobID != id || !result.Valid(c) {
		return nil, "", errConflict
	}
	return model, result.ModelSHA256, nil
}
func (a *application) nanoModelHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	if !a.db.nanoReady {
		writeError(w, 503, "NANO_SCHEMA_UNAVAILABLE", "Registro Nano indisponível.")
		return
	}
	ctx := r.Context()
	tx, e := a.beginTrainingDatasetTx(ctx, who)
	if e != nil {
		writeTrainingJobError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	data, sha, e := a.verifiedNano(ctx, tx, who.workspace, r.PathValue("id"))
	if e != nil {
		writeTrainingJobError(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=int4.nano")
	w.Header().Set("X-SHA256", sha)
	w.Write(data)
}
func (a *application) nanoVersionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	privateTrainingResponse(w)
	if !a.db.nanoReady {
		writeError(w, 503, "NANO_SCHEMA_UNAVAILABLE", "Registro Nano indisponível.")
		return
	}
	ctx := r.Context()
	var in struct {
		Revision int64 `json:"revision"`
	}
	if readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	tx, e := a.beginTrainingDatasetTx(ctx, who)
	if e != nil {
		writeTrainingJobError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":nano-version")
	if e != nil {
		apiError(w, e)
		return
	}
	var rev int64
	var current string
	e = tx.QueryRow(ctx, "SELECT revision,job_id FROM bot_nano_versions WHERE workspace_id=$1 ORDER BY revision DESC LIMIT 1", who.workspace).Scan(&rev, &current)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		apiError(w, e)
		return
	}
	id := r.PathValue("id")
	action := "promote"
	if id == "" {
		action = "rollback"
		e = tx.QueryRow(ctx, "SELECT job_id FROM bot_nano_versions WHERE workspace_id=$1 ORDER BY revision DESC OFFSET 1 LIMIT 1", who.workspace).Scan(&id)
		if e != nil {
			writeTrainingJobError(w, errConflict)
			return
		}
	}
	if rev != in.Revision || id == current {
		writeTrainingJobError(w, errConflict)
		return
	}
	data, sha, e := a.verifiedNano(ctx, tx, who.workspace, id)
	if e != nil {
		writeTrainingJobError(w, e)
		return
	}
	proof, err := nanogate.Verify(data, who.workspace, id)
	if err != nil {
		writeError(w, 409, "NANO_APPROVAL_REQUIRED", "Aprovação independente ausente ou inválida.")
		return
	}
	e = tx.QueryRow(ctx, "INSERT INTO bot_nano_versions(workspace_id,job_id,action,created_by) VALUES($1,$2,$3,$4) RETURNING revision", who.workspace, id, action, who.subject).Scan(&rev)
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,$3,$4,$5)", who.workspace, who.subject, "nano."+action, id, rev)
		if e == nil {
			_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'nano.evidence',$3,$4)", who.workspace, who.subject, proof, rev)
		}
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"job_id": id, "revision": rev, "sha256": sha, "evidence_sha256": proof})
}
