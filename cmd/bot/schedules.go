package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Schedule struct {
	IntervalMinutes int        `json:"interval_minutes"`
	Days            []int      `json:"days"`
	WindowStart     string     `json:"window_start"`
	WindowEnd       string     `json:"window_end"`
	UseRole         bool       `json:"use_role"`
	Notify          string     `json:"notify"`
	ID              string     `json:"id"`
	BotID           string     `json:"bot_id"`
	Title           string     `json:"title"`
	Objective       string     `json:"objective"`
	Kind            string     `json:"kind"`
	Timezone        string     `json:"timezone"`
	LocalTime       string     `json:"local_time"`
	Weekday         int        `json:"weekday"`
	OnceAt          string     `json:"once_at"`
	Status          string     `json:"status"`
	Revision        int64      `json:"revision"`
	NextRun         *time.Time `json:"next_run_at"`
	AuthorizedUntil time.Time  `json:"authorized_until"`
}
type ScheduleRun struct {
	ID          string     `json:"id"`
	ScheduleID  string     `json:"schedule_id"`
	RootID      string     `json:"root_id"`
	Status      string     `json:"status"`
	DueAt       time.Time  `json:"due_at"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at"`
}

const scheduleColumns = `id,bot_id,definition,status,revision,next_run_at,authorized_until`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var s Schedule
	var definition []byte
	e := row.Scan(&s.ID, &s.BotID, &definition, &s.Status, &s.Revision, &s.NextRun, &s.AuthorizedUntil)
	if e != nil {
		return s, e
	}
	var spec Schedule
	if e = json.Unmarshal(definition, &spec); e != nil {
		return s, e
	}
	spec.ID = s.ID
	spec.BotID = s.BotID
	spec.Status = s.Status
	spec.Revision = s.Revision
	spec.NextRun = s.NextRun
	spec.AuthorizedUntil = s.AuthorizedUntil
	return spec, nil
}
func (a *application) schedulesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	ctx := r.Context()
	rows, e := a.db.pool.Query(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND bot_id=$2 AND status<>'archived' ORDER BY created_at DESC", who.workspace, r.URL.Query().Get("bot"))
	if e != nil {
		apiError(w, e)
		return
	}
	schedules := []Schedule{}
	for rows.Next() {
		s, e := scanSchedule(rows)
		if e != nil {
			rows.Close()
			apiError(w, e)
			return
		}
		schedules = append(schedules, s)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		apiError(w, e)
		return
	}
	rows, e = a.db.pool.Query(ctx, `SELECT r.id,r.schedule_id,r.root_id,r.status,r.due_at,r.created_at,r.completed_at FROM bot_schedule_runs r JOIN bot_schedules s ON s.workspace_id=r.workspace_id AND s.id=r.schedule_id WHERE r.workspace_id=$1 AND s.bot_id=$2 ORDER BY r.created_at DESC LIMIT 50`, who.workspace, r.URL.Query().Get("bot"))
	if e != nil {
		apiError(w, e)
		return
	}
	defer rows.Close()
	runs := []ScheduleRun{}
	for rows.Next() {
		var v ScheduleRun
		if e = rows.Scan(&v.ID, &v.ScheduleID, &v.RootID, &v.Status, &v.DueAt, &v.CreatedAt, &v.CompletedAt); e != nil {
			apiError(w, e)
			return
		}
		runs = append(runs, v)
	}
	if e = rows.Err(); e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"schedules": schedules, "runs": runs})
}
func (a *application) saveScheduleHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var s Schedule
	if readBody(w, r, &s) != nil {
		apiError(w, errInvalid)
		return
	}
	s.Title = strings.TrimSpace(s.Title)
	s.Objective = strings.TrimSpace(s.Objective)
	if s.Title == "" || len(s.Title) > 120 || (!s.UseRole && s.Objective == "") || len(s.Objective) > 16000 {
		apiError(w, errInvalid)
		return
	}
	if s.Notify == "" {
		s.Notify = "always"
	}
	if s.Notify != "always" && s.Notify != "errors" {
		apiError(w, errInvalid)
		return
	}
	slices.Sort(s.Days)
	next, e := nextSchedule(s, time.Now())
	if e != nil {
		writeError(w, 400, "INVALID_SCHEDULE", e.Error())
		return
	}
	session, e := loadConsoleSession(r.Context(), a.sessions, who.session)
	if e != nil {
		apiError(w, e)
		return
	}
	tx, e := a.db.pool.Begin(r.Context())
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(r.Context())
	ctx := r.Context()
	_, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	var active, instructions string
	if e = tx.QueryRow(ctx, "SELECT status,instructions FROM bots WHERE workspace_id=$1 AND id=$2", who.workspace, s.BotID).Scan(&active, &instructions); e != nil || active != "active" {
		apiError(w, errInvalid)
		return
	}
	if s.UseRole && strings.TrimSpace(instructions) == "" {
		writeError(w, 400, "MISSING_ROLE", "Defina as instruções do bot antes de ativar uma rotina por responsabilidade.")
		return
	}
	creating := s.ID == ""
	if creating {
		key := r.Header.Get("Idempotency-Key")
		if len(key) < 12 || len(key) > 120 {
			apiError(w, errInvalid)
			return
		}
		s.ID = "schedule_" + digest(key)[:36]
		previous, lookup := scanSchedule(tx.QueryRow(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID))
		if lookup == nil {
			if previous.BotID != s.BotID || previous.Title != s.Title || previous.Objective != s.Objective || previous.Kind != s.Kind || previous.Timezone != s.Timezone || previous.LocalTime != s.LocalTime || previous.Weekday != s.Weekday || previous.OnceAt != s.OnceAt || previous.IntervalMinutes != s.IntervalMinutes || !slices.Equal(previous.Days, s.Days) || previous.WindowStart != s.WindowStart || previous.WindowEnd != s.WindowEnd || previous.UseRole != s.UseRole || (previous.Notify != "" && previous.Notify != s.Notify) {
				apiError(w, errConflict)
				return
			}
			writeJSON(w, 200, previous)
			return
		}
		if !errors.Is(lookup, pgx.ErrNoRows) {
			apiError(w, lookup)
			return
		}
		var count int
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM bot_schedules WHERE workspace_id=$1 AND status<>'archived'", who.workspace).Scan(&count); e != nil || count >= 100 {
			apiError(w, errInvalid)
			return
		}

		s.Revision = 1
		s.Status = "active"
	} else {
		var rev int64
		var bot, status string
		e = tx.QueryRow(ctx, "SELECT revision,bot_id,status FROM bot_schedules WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, s.ID).Scan(&rev, &bot, &status)
		if e != nil || rev != s.Revision || bot != s.BotID || status == "archived" {
			apiError(w, errConflict)
			return
		}
		s.Revision++
		s.Status = "active"
	}
	sealed, e := a.db.seal(who.session, who.workspace+":"+s.ID)
	if e != nil {
		apiError(w, e)
		return
	}
	s.NextRun = &next
	s.AuthorizedUntil = session.ExpiresAt
	definition, _ := json.Marshal(s)
	if creating {
		_, e = tx.Exec(ctx, `INSERT INTO bot_schedules(workspace_id,id,bot_id,definition,status,revision,next_run_at,session_id,authorized_until) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, who.workspace, s.ID, s.BotID, definition, s.Status, s.Revision, next, sealed, s.AuthorizedUntil)
	} else {
		_, e = tx.Exec(ctx, `UPDATE bot_schedules SET definition=$3,status=$4,revision=$5,next_run_at=$6,session_id=$7,authorized_until=$8,updated_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, s.ID, definition, s.Status, s.Revision, next, sealed, s.AuthorizedUntil)
	}
	if e == nil {
		_, e = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'schedule.save',$3,$4)`, who.workspace, who.subject, s.ID, s.Revision)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, s.BotID, "workspace", map[string]any{"schedule_id": s.ID})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, s)
}
func (a *application) scheduleActionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Revision int64 `json:"revision"`
	}
	if readBody(w, r, &in) != nil {
		apiError(w, errInvalid)
		return
	}
	action := r.PathValue("action")
	if action != "pause" && action != "resume" && action != "archive" && action != "renew" {
		apiError(w, errInvalid)
		return
	}
	ctx := r.Context()
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	s, e := scanSchedule(tx.QueryRow(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, r.PathValue("id")))
	if e != nil || s.Revision != in.Revision || s.Status == "archived" {
		apiError(w, errConflict)
		return
	}
	if action == "pause" {
		s.Status = "paused"
	}
	if action == "archive" {
		s.Status = "archived"
	}
	if action == "resume" || action == "renew" {
		next, e := nextSchedule(s, time.Now())
		if e != nil {
			writeError(w, 400, "INVALID_SCHEDULE", e.Error())
			return
		}
		s.NextRun = &next
		s.Status = "active"
		session, e := loadConsoleSession(ctx, a.sessions, who.session)
		if e != nil {
			apiError(w, e)
			return
		}
		sealed, e := a.db.seal(who.session, who.workspace+":"+s.ID)
		if e != nil {
			apiError(w, e)
			return
		}
		s.AuthorizedUntil = session.ExpiresAt
		_, e = tx.Exec(ctx, "UPDATE bot_schedules SET session_id=$3,authorized_until=$4 WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID, sealed, s.AuthorizedUntil)
		if e != nil {
			apiError(w, e)
			return
		}
	}
	s.Revision++
	_, e = tx.Exec(ctx, "UPDATE bot_schedules SET status=$3,revision=$4,next_run_at=$5,updated_at=now() WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID, s.Status, s.Revision, s.NextRun)
	if e == nil {
		_, e = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,$3,$4,$5)`, who.workspace, who.subject, "schedule."+action, s.ID, s.Revision)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, s.BotID, "workspace", map[string]any{"schedule_id": s.ID})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, s)
}
func (a *application) scheduleWorker(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			work, cancel := context.WithTimeout(ctx, 25*time.Second)
			if e := a.dispatchSchedule(work); e != nil && !errors.Is(e, pgx.ErrNoRows) && !errors.Is(e, context.Canceled) {
				log.Print("schedule dispatch deferred")
			}
			if e := a.reportScheduleRuns(work); e != nil && !errors.Is(e, context.Canceled) {
				log.Print("schedule reporting deferred")
			}
			cancel()
		}
	}
}
func (a *application) dispatchSchedule(ctx context.Context) error {
	var ws, id string
	var preflightSession, preflightDefinition []byte
	var preflightRevision int64
	e := a.db.pool.QueryRow(ctx, `SELECT s.workspace_id,s.id,s.session_id,s.definition,s.revision FROM bot_schedules s JOIN bots b ON b.workspace_id=s.workspace_id AND b.id=s.bot_id WHERE s.status='active' AND s.next_run_at<=now() AND b.status='active' AND (SELECT count(*) FROM bot_tasks t WHERE t.workspace_id=s.workspace_id AND t.status IN ('queued','running'))<12 AND NOT EXISTS(SELECT 1 FROM bot_schedule_runs r WHERE r.workspace_id=s.workspace_id AND r.schedule_id=s.id AND r.status='running') ORDER BY s.next_run_at LIMIT 1`).Scan(&ws, &id, &preflightSession, &preflightDefinition, &preflightRevision)
	if e != nil {
		return e
	}
	// Resolve/refresh human authority without holding the workspace transaction.
	// Revalidate the unchanged session, definition and membership inside it.
	var preflight Schedule
	if json.Unmarshal(preflightDefinition, &preflight) != nil {
		return errInvalid
	}
	authResolved := scheduleMayStart(preflight, time.Now())
	var who actor
	var authErr error
	if authResolved {
		session, err := a.db.open(preflightSession, ws+":"+id)
		if err != nil {
			return err
		}
		who, authErr = a.actorForWorkspaceSession(ctx, session, ws)
		if errors.Is(authErr, errCoreUnavailable) {
			return authErr
		}
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", ws)
	if e != nil {
		return e
	}
	s, e := scanSchedule(tx.QueryRow(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND id=$2 AND status='active' AND next_run_at<=now() FOR UPDATE SKIP LOCKED", ws, id))
	if e != nil {
		return e
	}
	var n int
	e = tx.QueryRow(ctx, `SELECT count(*) FROM bot_schedule_runs WHERE workspace_id=$1 AND schedule_id=$2 AND status='running'`, ws, id).Scan(&n)
	if e != nil || n > 0 {
		return e
	}
	if !scheduleMayStart(s, time.Now()) {
		next, e := nextSchedule(s, time.Now())
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, "UPDATE bot_schedules SET next_run_at=$3,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2", ws, id, next)
		if e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	var encrypted []byte
	if e = tx.QueryRow(ctx, "SELECT session_id FROM bot_schedules WHERE workspace_id=$1 AND id=$2", ws, id).Scan(&encrypted); e != nil {
		return e
	}
	if !authResolved || s.Revision != preflightRevision || !bytes.Equal(encrypted, preflightSession) {
		return errConflict // A changed authorization/window is retried from fresh state.
	}
	if authErr == nil {
		if e = lockLiveSessionTx(ctx, tx, who.session); e != nil {
			if !errors.Is(e, errActionDenied) {
				return e
			}
			authErr = e
		}
	}
	if authErr == nil {
		var role string
		e = tx.QueryRow(ctx, "SELECT role FROM bot_workspace_members WHERE workspace_id=$1 AND subject=$2 AND issuer=$3 AND status='active' FOR SHARE", ws, who.subject, a.cfg.coreIssuer).Scan(&role)
		if errors.Is(e, pgx.ErrNoRows) {
			authErr = errActionDenied
		} else if e != nil {
			return e
		} else {
			who.role = role
		}
	}
	if authErr != nil {
		_, e = tx.Exec(ctx, "UPDATE bot_schedules SET status='auth_required',revision=revision+1 WHERE workspace_id=$1 AND id=$2", ws, id)
		if e != nil {
			return e
		}
		if e = coordinatorMessage(ctx, tx, ws, "A tarefa “"+s.Title+"” está aguardando renovação da autorização. Abra Tarefas no bot para retomar.", ""); e != nil {
			return e
		}
		return tx.Commit(ctx)
	}
	root := newID("chain")
	runID := newID("run")
	input := "Rotina: " + s.Title + "\n\n" + s.Objective
	if s.UseRole {
		input = "Rotina: " + s.Title + "\n\nCuide das responsabilidades definidas nas suas instruções e escolha o próximo trabalho útil dentro dos acessos concedidos."
		if s.Objective != "" {
			input += "\n\nOrientações adicionais: " + s.Objective
		}
	}
	_, e = a.enqueueTx(ctx, tx, who, s.BotID, input, "", []Bot{{ID: s.BotID}}, "schedule:"+runID, root, 0, false)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO bot_schedule_runs(workspace_id,id,schedule_id,root_id,due_at) VALUES($1,$2,$3,$4,$5)`, ws, runID, id, root, s.NextRun)
	if e != nil {
		return e
	}
	var next *time.Time
	status := "completed"
	if s.Kind != "once" {
		t, e := nextSchedule(s, time.Now())
		if e != nil {
			return e
		}
		next = &t
		status = "active"
	}
	_, e = tx.Exec(ctx, "UPDATE bot_schedules SET status=$3,next_run_at=$4,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2", ws, id, status, next)
	if e != nil {
		return e
	}
	if s.Notify != "errors" {
		if e = coordinatorMessage(ctx, tx, ws, "Acionei a rotina “"+s.Title+"”. Vou acompanhar o trabalho e avisar por aqui quando houver resultados.", ""); e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}
func coordinatorMessage(ctx context.Context, tx pgx.Tx, ws, content, taskID string) error {
	m := Message{ID: newID("msg"), Channel: "ciatto", SenderID: "ciatto", Name: "Ciatto", Role: "bot", Content: content, Status: "complete", TaskID: taskID, At: time.Now().UTC()}
	if e := insertMessage(ctx, tx, ws, &m); e != nil {
		return e
	}
	if e := emit(ctx, tx, ws, "ciatto", "message", m); e != nil {
		return e
	}
	return emit(ctx, tx, ws, "ciatto", "workspace", map[string]any{"changed": true})
}
func (a *application) reportScheduleRuns(ctx context.Context) error {
	rows, e := a.db.pool.Query(ctx, "SELECT workspace_id,id FROM bot_schedule_runs WHERE status='running' ORDER BY created_at LIMIT 100")
	if e != nil {
		return e
	}
	type ref struct{ ws, id string }
	refs := []ref{}
	for rows.Next() {
		var r ref
		if e = rows.Scan(&r.ws, &r.id); e != nil {
			rows.Close()
			return e
		}
		refs = append(refs, r)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, r := range refs {
		if e = a.reportScheduleRun(ctx, r.ws, r.id); e != nil {
			return e
		}
	}
	return nil
}
func (a *application) reportScheduleRun(ctx context.Context, ws, id string) error {
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", ws)
	if e != nil {
		return e
	}
	var root string
	e = tx.QueryRow(ctx, "SELECT root_id FROM bot_schedule_runs WHERE workspace_id=$1 AND id=$2 AND status='running' FOR UPDATE", ws, id).Scan(&root)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	var notify string
	e = tx.QueryRow(ctx, "SELECT COALESCE(s.definition->>'notify','always') FROM bot_schedules s JOIN bot_schedule_runs r ON r.workspace_id=s.workspace_id AND r.schedule_id=s.id WHERE r.workspace_id=$1 AND r.id=$2", ws, id).Scan(&notify)
	if e != nil {
		return e
	}
	rows, e := tx.Query(ctx, `SELECT t.id,t.bot_id,t.status,b.name,COALESCE((SELECT m.content FROM bot_messages m WHERE m.workspace_id=t.workspace_id AND m.task_id=t.id AND m.sender_id=t.bot_id AND m.role='bot' AND m.status='complete' ORDER BY m.seq DESC LIMIT 1),'') FROM bot_tasks t JOIN bots b ON b.workspace_id=t.workspace_id AND b.id=t.bot_id WHERE t.workspace_id=$1 AND t.root_id=$2 ORDER BY t.created_at`, ws, root)
	if e != nil {
		return e
	}
	type result struct{ id, bot, status, name, content string }
	results := []result{}
	pending := []string{}
	failed := false
	for rows.Next() {
		var v result
		if e = rows.Scan(&v.id, &v.bot, &v.status, &v.name, &v.content); e != nil {
			rows.Close()
			return e
		}
		results = append(results, v)
		if v.status == "queued" || v.status == "running" {
			pending = append(pending, v.name)
		} else if v.status != "succeeded" {
			failed = true
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, v := range results {
		if v.status == "queued" || v.status == "running" {
			continue
		}
		tag, e := tx.Exec(ctx, "INSERT INTO bot_schedule_reports(workspace_id,run_id,task_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", ws, id, v.id)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if notify == "errors" && v.status == "succeeded" {
			continue
		}
		content := fmt.Sprintf("%s terminou a etapa.", v.name)
		if v.status != "succeeded" {
			content = fmt.Sprintf("A etapa de %s foi %s. O trabalho registrado foi preservado; não repetirei ações externas automaticamente.", v.name, map[string]string{"failed": "interrompida por uma falha", "cancelled": "cancelada", "interrupted": "interrompida"}[v.status])
		} else if v.content != "" {
			runes := []rune(v.content)
			if len(runes) > 1400 {
				v.content = string(runes[:1400]) + "… (resultado completo na conversa do bot)"
			}
			content += "\n\nResultado informado por " + v.name + ":\n" + v.content
		}
		if len(pending) > 0 {
			content += "\n\nAinda estou aguardando: " + strings.Join(pending, ", ") + "."
		}
		if e = coordinatorMessage(ctx, tx, ws, content, v.id); e != nil {
			return e
		}
	}
	if len(results) > 0 && len(pending) == 0 {
		status := "succeeded"
		if failed {
			status = "failed"
		}
		_, e = tx.Exec(ctx, "UPDATE bot_schedule_runs SET status=$3,completed_at=now() WHERE workspace_id=$1 AND id=$2", ws, id, status)
		if e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}

func (a *application) previewScheduleHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var s Schedule
	if readBody(w, r, &s) != nil {
		apiError(w, errInvalid)
		return
	}
	after := time.Now()
	next := []time.Time{}
	for i := 0; i < 3; i++ {
		t, e := nextSchedule(s, after)
		if e != nil {
			writeError(w, 400, "INVALID_SCHEDULE", e.Error())
			return
		}
		next = append(next, t)
		after = t
		if s.Kind == "once" {
			break
		}
	}
	writeJSON(w, 200, map[string]any{"next_runs": next})
}
