package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func normalizeSchedule(s *Schedule) error {
	s.Title = strings.TrimSpace(s.Title)
	s.Objective = strings.TrimSpace(s.Objective)
	if s.Title == "" || len(s.Title) > 120 || (!s.UseRole && s.Objective == "") || len(s.Objective) > 16000 {
		return errInvalid
	}
	if s.Notify == "" {
		s.Notify = "always"
	}
	if s.Notify != "always" && s.Notify != "errors" {
		return errInvalid
	}
	return nil
}

func (a *application) saveScheduleInternal(ctx context.Context, who actor, s Schedule, idempotencyKey string) (Schedule, error) {
	if e := normalizeSchedule(&s); e != nil {
		return s, e
	}
	next, e := nextSchedule(s, time.Now())
	if e != nil {
		return s, e
	}
	session, e := loadConsoleSession(ctx, a.sessions, who.session)
	if e != nil {
		return s, e
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return s, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		return s, e
	}
	var active, instructions string
	if e = tx.QueryRow(ctx, "SELECT status,instructions FROM bots WHERE workspace_id=$1 AND id=$2", who.workspace, s.BotID).Scan(&active, &instructions); e != nil || active != "active" {
		return s, errInvalid
	}
	if s.UseRole && strings.TrimSpace(instructions) == "" {
		return s, errInvalid
	}
	creating := s.ID == ""
	if creating {
		if idempotencyKey == "" {
			idempotencyKey = newID("schedule_key")
		}
		s.ID = "schedule_" + digest(idempotencyKey)[:36]
		previous, lookup := scanSchedule(tx.QueryRow(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID))
		if lookup == nil {
			return previous, tx.Commit(ctx)
		}
		if !errors.Is(lookup, pgx.ErrNoRows) {
			return s, lookup
		}
		var count int
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM bot_schedules WHERE workspace_id=$1 AND status<>'archived'", who.workspace).Scan(&count); e != nil || count >= 100 {
			return s, errInvalid
		}
		s.Revision = 1
		s.Status = "active"
	} else {
		var rev int64
		var botID, status string
		e = tx.QueryRow(ctx, "SELECT revision,bot_id,status FROM bot_schedules WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, s.ID).Scan(&rev, &botID, &status)
		if e != nil || botID != s.BotID || status == "archived" {
			return s, errInvalid
		}
		if s.Revision != 0 && rev != s.Revision {
			return s, errConflict
		}
		s.Revision = rev + 1
		s.Status = "active"
	}
	sealed, e := a.db.seal(who.session, who.workspace+":"+s.ID)
	if e != nil {
		return s, e
	}
	s.NextRun = &next
	s.AuthorizedUntil = session.ExpiresAt
	definition, _ := json.Marshal(s)
	if creating {
		_, e = tx.Exec(ctx, `INSERT INTO bot_schedules(workspace_id,id,bot_id,definition,status,revision,next_run_at,session_id,authorized_until)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, who.workspace, s.ID, s.BotID, definition, s.Status, s.Revision, next, sealed, s.AuthorizedUntil)
	} else {
		_, e = tx.Exec(ctx, `UPDATE bot_schedules SET definition=$3,status=$4,revision=$5,next_run_at=$6,session_id=$7,authorized_until=$8,updated_at=now()
WHERE workspace_id=$1 AND id=$2`, who.workspace, s.ID, definition, s.Status, s.Revision, next, sealed, s.AuthorizedUntil)
	}
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'schedule.save',$3,$4)", who.workspace, who.subject, s.ID, s.Revision)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, s.BotID, "workspace", map[string]any{"schedule_id": s.ID})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	return s, e
}

func (a *application) scheduleControlInternal(ctx context.Context, who actor, id, actionName string) (Schedule, error) {
	if actionName != "pause" && actionName != "resume" && actionName != "archive" && actionName != "renew" {
		return Schedule{}, errInvalid
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return Schedule{}, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		return Schedule{}, e
	}
	s, e := scanSchedule(tx.QueryRow(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, id))
	if e != nil || s.Status == "archived" {
		return s, errInvalid
	}
	switch actionName {
	case "pause":
		s.Status = "paused"
	case "archive":
		s.Status = "archived"
	case "resume", "renew":
		next, err := nextSchedule(s, time.Now())
		if err != nil {
			return s, err
		}
		s.NextRun = &next
		s.Status = "active"
		session, err := loadConsoleSession(ctx, a.sessions, who.session)
		if err != nil {
			return s, err
		}
		sealed, err := a.db.seal(who.session, who.workspace+":"+s.ID)
		if err != nil {
			return s, err
		}
		s.AuthorizedUntil = session.ExpiresAt
		if _, err = tx.Exec(ctx, "UPDATE bot_schedules SET session_id=$3,authorized_until=$4 WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID, sealed, s.AuthorizedUntil); err != nil {
			return s, err
		}
	}
	s.Revision++
	_, e = tx.Exec(ctx, "UPDATE bot_schedules SET status=$3,revision=$4,next_run_at=$5,updated_at=now() WHERE workspace_id=$1 AND id=$2", who.workspace, s.ID, s.Status, s.Revision, s.NextRun)
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,$3,$4,$5)", who.workspace, who.subject, "schedule."+actionName, s.ID, s.Revision)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, s.BotID, "workspace", map[string]any{"schedule_id": s.ID})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	return s, e
}

func (a *application) scheduleContext(ctx context.Context, ws, botID string) (string, error) {
	rows, e := a.db.pool.Query(ctx, "SELECT "+scheduleColumns+" FROM bot_schedules WHERE workspace_id=$1 AND bot_id=$2 AND status<>'archived' ORDER BY created_at DESC LIMIT 20", ws, botID)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return "", err
		}
		next := "sem próxima execução"
		if s.NextRun != nil {
			next = s.NextRun.Format(time.RFC3339)
		}
		out.WriteString("\n[rotina:" + s.ID + "] " + s.Title + " | " + s.Kind + " | " + s.Status + " | " + next)
	}
	return out.String(), rows.Err()
}
