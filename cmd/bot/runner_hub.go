package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

type runnerAuth struct {
	WorkspaceID string
	RunnerID    string
	Name        string
}

type runnerStreamConn struct {
	workspace string
	runnerID  string
	jobs      chan runner.JobAssignment
}

type runnerPendingJob struct {
	workspace, runnerID string
	onEvents            func([]providers.StreamEvent)
	done                chan runner.JobEventBatch
}

type runnerHub struct {
	mu      sync.Mutex
	streams map[string]*runnerStreamConn
	jobs    map[string]*runnerPendingJob
}

func newRunnerHub() *runnerHub {
	return &runnerHub{
		streams: make(map[string]*runnerStreamConn),
		jobs:    make(map[string]*runnerPendingJob),
	}
}

func hashRunnerToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func (a *application) authenticateRunner(r *http.Request) (runnerAuth, error) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return runnerAuth{}, errors.New("runner token missing")
	}
	token := strings.TrimSpace(hdr[7:])
	if token == "" {
		return runnerAuth{}, errors.New("runner token empty")
	}
	var auth runnerAuth
	err := a.db.pool.QueryRow(r.Context(), `
SELECT workspace_id,id,name FROM bot_runners
WHERE token_hash=$1 AND status<>'revoked'`, hashRunnerToken(token)).Scan(&auth.WorkspaceID, &auth.RunnerID, &auth.Name)
	return auth, err
}

func (a *application) listRunnersHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,os,arch,hostname,capabilities,status,last_seen_at,created_at
FROM bot_runners
WHERE workspace_id=$1 AND status<>'revoked'
ORDER BY created_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, osName, arch, host, status string
		var caps json.RawMessage
		var seen *time.Time
		var created time.Time
		if err := rows.Scan(&id, &name, &osName, &arch, &host, &caps, &status, &seen, &created); err != nil {
			apiError(w, err)
			return
		}
		if seen != nil && time.Since(*seen) > time.Minute && status == "online" {
			status = "offline"
		}
		out = append(out, map[string]any{
			"id":           id,
			"name":         name,
			"os":           osName,
			"arch":         arch,
			"hostname":     host,
			"capabilities": caps,
			"status":       status,
			"last_seen_at": seen,
			"created_at":   created,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runners": out})
}

func (a *application) pairRunnerHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		name = "Mac / VPS Runner"
	}
	id := newID("run")
	rawTok, err := randomID(32)
	if err != nil {
		apiError(w, err)
		return
	}
	token := "crn_" + rawTok
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_runners(workspace_id,id,name,token_hash,status)
VALUES($1,$2,$3,$4,'offline')`, who.workspace, id, name, hashRunnerToken(token))
	if err != nil {
		apiError(w, err)
		return
	}
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	serverURL := scheme + "://" + r.Host
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"name":    name,
		"token":   token,
		"command": fmt.Sprintf("ciatto-runner --server %s --token %s", serverURL, token),
	})
}

func (a *application) deleteRunnerHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		apiError(w, errInvalid)
		return
	}
	_, err := a.db.pool.Exec(r.Context(), `UPDATE bot_runners SET status='revoked' WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (a *application) runnerHeartbeatHTTP(w http.ResponseWriter, r *http.Request) {
	auth, err := a.authenticateRunner(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid runner token.")
		return
	}
	var hb runner.HeartbeatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&hb); err != nil {
		apiError(w, errInvalid)
		return
	}
	caps, _ := json.Marshal(hb.RunnerCapabilities)
	_, err = a.db.pool.Exec(r.Context(), `
UPDATE bot_runners
SET os=$3,arch=$4,hostname=$5,capabilities=$6,status='online',last_seen_at=now()
WHERE workspace_id=$1 AND id=$2 AND status<>'revoked'`,
		auth.WorkspaceID, auth.RunnerID, hb.OS, hb.Arch, hb.Hostname, caps)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *application) runnerJobsStreamHTTP(w http.ResponseWriter, r *http.Request) {
	auth, err := a.authenticateRunner(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid runner token.")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		apiError(w, errInvalid)
		return
	}
	conn := &runnerStreamConn{
		workspace: auth.WorkspaceID,
		runnerID:  auth.RunnerID,
		jobs:      make(chan runner.JobAssignment, 32),
	}
	a.runners.mu.Lock()
	a.runners.streams[auth.RunnerID] = conn
	a.runners.mu.Unlock()
	defer func() {
		a.runners.mu.Lock()
		if a.runners.streams[auth.RunnerID] == conn {
			delete(a.runners.streams, auth.RunnerID)
		}
		a.runners.mu.Unlock()
	}()

	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_runners SET status='online',last_seen_at=now() WHERE workspace_id=$1 AND id=$2 AND status<>'revoked'`, auth.WorkspaceID, auth.RunnerID)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": runner-ready\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case job := <-conn.jobs:
			// A Nano assignment can expire while the stream is backpressured.
			if job.Kind == "nano_train" && !a.runners.nanoPending(conn, job) {
				continue
			}
			raw, _ := json.Marshal(job)
			if _, err := fmt.Fprintf(w, "event: job\ndata: %s\n\n", raw); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (h *runnerHub) nanoPending(conn *runnerStreamConn, job runner.JobAssignment) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.jobs[job.JobID]
	return pending != nil && h.streams[conn.runnerID] == conn && conn.workspace == job.WorkspaceID &&
		pending.workspace == conn.workspace && pending.runnerID == conn.runnerID
}

// Scope all in-memory receipts before exposing events or removing a pending
// job. MLX still reconciles durable receipts in applyTrainingRunnerBatch.
func (h *runnerHub) receipt(auth runnerAuth, batch runner.JobEventBatch) (*runnerPendingJob, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.jobs[batch.JobID]
	if pending != nil && (pending.runnerID != auth.RunnerID || pending.workspace != auth.WorkspaceID) {
		return nil, false
	}
	if strings.HasPrefix(batch.JobID, "nano_") && (pending == nil || !batch.Done) {
		return nil, false
	}
	if batch.Done && pending != nil {
		delete(h.jobs, batch.JobID)
	}
	return pending, true
}

func (a *application) runnerJobEventsHTTP(w http.ResponseWriter, r *http.Request) {
	auth, err := a.authenticateRunner(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid runner token.")
		return
	}
	jobID := strings.TrimSpace(r.PathValue("id"))
	var batch runner.JobEventBatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&batch); err != nil {
		apiError(w, errInvalid)
		return
	}
	batch.JobID = jobID
	if trainingErr := a.applyTrainingRunnerBatch(r.Context(), auth, jobID, batch); trainingErr != nil && strings.HasPrefix(jobID, "train_") && batch.Error == "" {
		batch.Error = "training result rejected"
	}

	pending, ok := a.runners.receipt(auth, batch)
	if !ok {
		writeError(w, http.StatusForbidden, "JOB_SCOPE", "Invalid job scope.")
		return
	}

	if pending != nil {
		if len(batch.Events) > 0 && pending.onEvents != nil {
			pending.onEvents(batch.Events)
		}
		if batch.Done {
			select {
			case pending.done <- batch:
			default:
			}
			close(pending.done)
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *runnerHub) dispatch(ctx context.Context, runnerID string, job runner.JobAssignment, onEvents func([]providers.StreamEvent)) (runner.JobEventBatch, error) {
	if h == nil || strings.TrimSpace(runnerID) == "" {
		return runner.JobEventBatch{}, errors.New("runner unavailable")
	}
	if err := ctx.Err(); err != nil {
		return runner.JobEventBatch{}, err
	}
	if job.JobID == "" {
		job.JobID = newID("job")
	}
	pending := &runnerPendingJob{
		workspace: job.WorkspaceID, runnerID: runnerID,
		onEvents: onEvents,
		done:     make(chan runner.JobEventBatch, 1),
	}

	h.mu.Lock()
	conn := h.streams[runnerID]
	if conn == nil || job.WorkspaceID == "" || conn.workspace != job.WorkspaceID || conn.runnerID != runnerID {
		h.mu.Unlock()
		return runner.JobEventBatch{}, errors.New("paired runner is offline")
	}
	if h.jobs[job.JobID] != nil {
		h.mu.Unlock()
		return runner.JobEventBatch{}, errors.New("runner job already pending")
	}
	h.jobs[job.JobID] = pending
	h.mu.Unlock()

	delivered := false
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.jobs[job.JobID] != pending {
			return
		}
		delete(h.jobs, job.JobID)
		// Never block cleanup on an unavailable SSE client. The local
		// deadline and database lease remain authoritative after disconnect.
		if delivered && job.Kind == "nano_train" && ctx.Err() != nil {
			current := h.streams[runnerID]
			if current != nil && current.runnerID == runnerID && current.workspace == job.WorkspaceID {
				select {
				case current.jobs <- runner.JobAssignment{Kind: "training_cancel", JobID: newID("job"), WorkspaceID: job.WorkspaceID, Text: job.JobID}:
				default:
				}
			}
		}
	}()
	select {
	case conn.jobs <- job:
		delivered = true
	case <-time.After(3 * time.Second):
		return runner.JobEventBatch{}, errors.New("runner queue full")
	case <-ctx.Done():
		return runner.JobEventBatch{}, ctx.Err()
	}

	select {
	case res := <-pending.done:
		if res.Error != "" {
			return res, errors.New(res.Error)
		}
		return res, nil
	case <-ctx.Done():
		return runner.JobEventBatch{}, ctx.Err()
	}
}
