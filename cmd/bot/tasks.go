package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/ciatto/OpenAgentBot/internal/runner"
	"github.com/jackc/pgx/v5"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type task struct {
	ID         string `json:"id"`
	Workspace  string `json:"-"`
	Channel    string `json:"channel_id"`
	ThreadID   string `json:"thread_id,omitempty"`
	BotID      string `json:"bot_id"`
	SenderID   string `json:"sender_id"`
	Input      string `json:"-"`
	Status     string `json:"status"`
	Session    []byte `json:"-"`
	RootID     string `json:"root_id"`
	Depth      int    `json:"depth"`
	Callback   bool   `json:"callback"`
	Revision   int64  `json:"revision"`
	Error      string `json:"error_code"`
	Outcome    string `json:"outcome"`
	Summary    string `json:"result_summary"`
	ProviderID string `json:"provider_id,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
	RunnerID   string `json:"runner_id,omitempty"`
	Goal       bool   `json:"-"`
}

var mentions = regexp.MustCompile(`(?:^|\s)@([a-z][a-z0-9_]{1,31})\b`)

type enqueueOptions struct {
	Callback     bool
	UserMessage  bool
	Delegation   *task
	Budget       *executionBudget
	ReviewParent *task
	Internal     bool
	ThreadID     string
	Attachments  json.RawMessage
}

const maxTaskDepth = 6
const maxCallbackDepth = maxTaskDepth + 2
const maxTaskInputBytes = 24000

func validTaskEnqueueShape(depth, targetCount, inputLen int) bool {
	return depth >= 0 && depth <= maxTaskDepth && targetCount > 0 && targetCount <= 4 && inputLen <= maxTaskInputBytes
}

func validCallbackEnqueueShape(depth, targetCount, inputLen int, sender, root string) bool {
	return depth > 0 && depth <= maxCallbackDepth && targetCount == 1 &&
		inputLen <= maxTaskInputBytes && strings.TrimSpace(sender) != "" && strings.TrimSpace(root) != ""
}

func recipients(text string, members []Bot) ([]Bot, error) {
	out := []Bot{}
	seen := map[string]bool{}
	for _, m := range mentions.FindAllStringSubmatch(strings.ToLower(text), -1) {
		found := false
		for _, b := range members {
			if b.Nickname == m[1] {
				if b.Status != "active" {
					return nil, errInvalid
				}
				if !seen[b.ID] {
					out = append(out, b)
					seen[b.ID] = true
				}
				found = true
			}
		}
		if !found {
			return nil, errInvalid
		}
	}
	if len(out) == 0 {
		for _, b := range members {
			if b.Status == "active" {
				out = append(out, b)
				break
			}
		}
	}
	if len(out) == 0 || len(out) > 4 {
		return nil, errInvalid
	}
	return out, nil
}
func (a *application) sendHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Channel     string          `json:"channel_id"`
		ThreadID    string          `json:"thread_id"`
		Content     string          `json:"content"`
		Attachments json.RawMessage `json:"attachments"`
		ReplyToID   string          `json:"reply_to_id"`
	}
	if readBody(w, r, &in) != nil || len(in.Content) > maxTaskInputBytes || strings.TrimSpace(in.Content) == "" {
		apiError(w, errInvalid)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) < 12 || len(key) > 120 {
		apiError(w, errInvalid)
		return
	}
	members, _, e := a.channel(r.Context(), who.workspace, in.Channel)
	if e != nil {
		apiError(w, e)
		return
	}
	if !strings.HasPrefix(in.Channel, "group_") {
		members, e = a.bots(r.Context(), who.workspace)
		if e != nil {
			apiError(w, e)
			return
		}
		for i, b := range members {
			if b.ID == in.Channel {
				members[0], members[i] = members[i], members[0]
				break
			}
		}
	}
	targets, e := recipients(in.Content, members)
	if e != nil {
		apiError(w, e)
		return
	}
	if strings.HasPrefix(in.Channel, "group_") && len(mentions.FindAllStringSubmatch(strings.ToLower(in.Content), -1)) == 0 {
		manifests, err := a.capabilityManifests(r.Context(), who.workspace, members, in.Content)
		if err != nil {
			apiError(w, err)
			return
		}
		best := bestCapableBot(manifests, in.Content)
		for _, candidate := range members {
			if candidate.ID == best {
				targets = []Bot{candidate}
				break
			}
		}
	}
	threadID := normalizeThreadID(in.ThreadID)
	ids, e := a.enqueueWithOptions(r.Context(), who, in.Channel, in.Content, "", targets, key, "", 0,
		enqueueOptions{ThreadID: threadID, Attachments: in.Attachments})
	if e != nil {
		apiError(w, e)
		return
	}
	// Coordinators are no longer mandatory. Each explicit recipient is the
	// owner of its task; agents may still delegate through native handoffs.
	writeJSON(w, http.StatusAccepted, map[string]any{"task_ids": ids, "coordinated": false})

}
func (a *application) enqueue(ctx context.Context, who actor, channel, input, sender string, targets []Bot, key, root string, depth int, callback bool) ([]string, error) {
	return a.enqueueWithOptions(ctx, who, channel, input, sender, targets, key, root, depth, enqueueOptions{Callback: callback})
}

func (a *application) enqueueWithOptions(ctx context.Context, who actor, channel, input, sender string, targets []Bot, key, root string, depth int, opts enqueueOptions) ([]string, error) {
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback(ctx)
	ids, e := a.enqueueTxWithOptions(ctx, tx, who, channel, input, sender, targets, key, root, depth, opts)
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, e
	}
	a.eventStreams.notify(who.workspace)
	return ids, nil
}

func (a *application) enqueueTx(ctx context.Context, tx pgx.Tx, who actor, channel, input, sender string, targets []Bot, key, root string, depth int, callback bool) ([]string, error) {
	return a.enqueueTxWithOptions(ctx, tx, who, channel, input, sender, targets, key, root, depth, enqueueOptions{Callback: callback})
}

func (a *application) enqueueTxWithOptions(ctx context.Context, tx pgx.Tx, who actor, channel, input, sender string, targets []Bot, key, root string, depth int, opts enqueueOptions) ([]string, error) {
	validShape := validTaskEnqueueShape(depth, len(targets), len(input))
	if opts.Callback {
		validShape = validCallbackEnqueueShape(depth, len(targets), len(input), sender, root)
	}
	if !validShape {
		return nil, errInvalid
	}
	var e error
	// Serialize admission per workspace: bounded queue, unique request, chain budget.
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		return nil, e
	}
	fingerprint := digest(channel + "\x00" + input + "\x00" + sender)
	// A single user request may fan out to up to four bots. Idempotent
	// replay must return the complete original task set, not only :0.
	existing := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		var oldID, oldFP string
		err := tx.QueryRow(ctx,
			"SELECT id,fingerprint FROM bot_tasks WHERE workspace_id=$1 AND request_key=$2",
			who.workspace, fmt.Sprintf("%s:%d", key, i),
		).Scan(&oldID, &oldFP)
		if errors.Is(err, pgx.ErrNoRows) {
			if i == 0 {
				break
			}
			return existing, nil
		}
		if err != nil {
			return nil, err
		}
		if oldFP != fingerprint {
			return nil, errConflict
		}
		existing = append(existing, oldID)
	}
	if len(existing) > 0 {
		return existing, nil
	}
	if opts.Delegation != nil {
		if e = checkDelegationBudgetTx(ctx, tx, who.workspace, *opts.Delegation, len(targets)); e != nil {
			return nil, e
		}
	}
	if opts.ReviewParent != nil {
		if opts.Delegation == nil || opts.Delegation.ID != opts.ReviewParent.ID || sender != "ciatto" || opts.Callback {
			return nil, errActionDenied
		}
		if e = a.checkCoordinatorOwnerTx(ctx, tx, who, *opts.ReviewParent); e != nil {
			return nil, e
		}
	}
	var n int
	if !opts.Callback {
		e = tx.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND status IN ('queued','running') AND NOT is_callback", who.workspace).Scan(&n)
		if e != nil {
			return nil, e
		}
		if n+len(targets) > 12 {
			return nil, errInvalid
		}
	}
	if root == "" {
		root = newID("chain")
	} else if !opts.Callback {
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND root_id=$2 AND NOT is_callback", who.workspace, root).Scan(&n); e != nil {
			return nil, e
		}
		if n+len(targets) > 12 {
			return nil, errInvalid
		}
	}
	budget := budgetForEnqueue(input, opts.Budget)
	budgetJSON, _ := json.Marshal(budget)
	ids := []string{}
	for i, b := range targets {
		var active string
		if e = tx.QueryRow(ctx, "SELECT status FROM bots WHERE workspace_id=$1 AND id=$2", who.workspace, b.ID).Scan(&active); e != nil || active != "active" {
			return nil, errInvalid
		}
		id := newID("task")
		sealed, e := a.db.seal(who.session, who.workspace+":"+id)
		if e != nil {
			return nil, e
		}
		_, e = tx.Exec(ctx, "INSERT INTO bot_tasks(id,workspace_id,channel_id,thread_id,bot_id,sender_id,input,session_id,root_id,depth,request_key,fingerprint,is_callback,execution_budget,provider_id,model_id,runner_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)", id, who.workspace, channel, normalizeThreadID(opts.ThreadID), b.ID, sender, input, sealed, root, depth, fmt.Sprintf("%s:%d", key, i), fingerprint, opts.Callback, budgetJSON, b.ProviderID, b.ModelID, b.RunnerID)
		if e != nil {
			return nil, e
		}
		if opts.ReviewParent != nil {
			if e = registerCoordinationContractTx(ctx, tx, who.workspace, id, *opts.ReviewParent); e != nil {
				return nil, e
			}
		}
		if sender != "" {
			actionName := "agent.delegated"
			if opts.UserMessage {
				actionName = "agent.user_delegated"
			} else if opts.Callback {
				actionName = "agent.handoff.queued"
			}
			if _, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,$3,$4)", who.workspace, sender, actionName, id); e != nil {
				return nil, e
			}
		}
		ids = append(ids, id)
	}
	role, name, senderID := "user", "Você", who.subject
	if sender != "" && !opts.UserMessage {
		role = "bot"
		senderID = sender
		if e = tx.QueryRow(ctx, "SELECT name FROM bots WHERE workspace_id=$1 AND id=$2", who.workspace, sender).Scan(&name); e != nil {
			return nil, e
		}
	}
	if !opts.Callback && !opts.Internal {
		m := Message{ID: newID("msg"), Channel: channel, ThreadID: normalizeThreadID(opts.ThreadID), SenderID: senderID, Name: name, Role: role, Content: input, Attachments: opts.Attachments, Status: "complete", TaskID: ids[0], At: time.Now().UTC()}
		if e = insertMessage(ctx, tx, who.workspace, &m); e != nil {
			return nil, e
		}
		if e = emit(ctx, tx, who.workspace, channel, "message", m); e != nil {
			return nil, e
		}
	}
	if e = emit(ctx, tx, who.workspace, channel, "workspace", map[string]any{"changed": true}); e != nil {
		return nil, e
	}
	return ids, nil
}
func insertMessage(ctx context.Context, tx pgx.Tx, ws string, m *Message) error {
	if len(m.ToolCalls) == 0 {
		m.ToolCalls = json.RawMessage(`[]`)
	}
	if len(m.Attachments) == 0 {
		m.Attachments = json.RawMessage(`[]`)
	}
	if len(m.Reactions) == 0 {
		m.Reactions = json.RawMessage(`[]`)
	}
	if len(m.Metadata) == 0 {
		m.Metadata = json.RawMessage(`{}`)
	}
	m.ThreadID = normalizeThreadID(m.ThreadID)
	return tx.QueryRow(ctx, "INSERT INTO bot_messages(id,workspace_id,channel_id,thread_id,sender_id,sender_name,role,content,thinking,tool_calls,attachments,reactions,reply_to_id,quiet,metadata,status,task_id,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING seq", m.ID, ws, m.Channel, m.ThreadID, m.SenderID, m.Name, m.Role, m.Content, m.Thinking, m.ToolCalls, m.Attachments, m.Reactions, m.ReplyToID, m.Quiet, m.Metadata, m.Status, m.TaskID, m.At).Scan(&m.Seq)
}
func emit(ctx context.Context, tx pgx.Tx, ws, channel, kind string, data any) error {
	if _, e := tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", ws); e != nil {
		return e
	}
	b, e := json.Marshal(data)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, "INSERT INTO bot_events(workspace_id,channel_id,event_type,data) VALUES($1,$2,$3,$4)", ws, channel, kind, b)
	return e
}
func (a *application) persistMessage(ctx context.Context, t task, m *Message) error {
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var status string
	var revision int64
	e = tx.QueryRow(ctx, "SELECT status,revision FROM bot_tasks WHERE workspace_id=$1 AND id=$2 AND lease_until>now() FOR UPDATE", t.Workspace, t.ID).Scan(&status, &revision)
	if e != nil || status != "running" || revision != t.Revision {
		return errConflict
	}
	if m.Seq == 0 {
		e = insertMessage(ctx, tx, t.Workspace, m)
	} else {
		_, e = tx.Exec(ctx, "UPDATE bot_messages SET content=$3,status=$4 WHERE workspace_id=$1 AND id=$2", t.Workspace, m.ID, m.Content, m.Status)
	}
	if e != nil {
		return e
	}
	if e = emit(ctx, tx, t.Workspace, m.Channel, "message", m); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	a.eventStreams.notify(t.Workspace)
	return nil
}
func (a *application) taskViews(ctx context.Context, ws string) ([]task, error) {
	rows, e := a.db.pool.Query(ctx, "SELECT id,channel_id,bot_id,sender_id,status,root_id,depth,revision,error_code,outcome,result_summary FROM bot_tasks WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 60", ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []task{}
	for rows.Next() {
		var t task
		if e = rows.Scan(&t.ID, &t.Channel, &t.BotID, &t.SenderID, &t.Status, &t.RootID, &t.Depth, &t.Revision, &t.Error, &t.Outcome, &t.Summary); e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (a *application) cancelHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	ctx := r.Context()
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		apiError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	// Keep the same lock order as enqueueTxWithOptions. This makes cancellation
	// and child admission mutually exclusive instead of allowing cancel to lock
	// the parent while admission already owns the workspace lock.
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		apiError(w, e)
		return
	}
	id := r.PathValue("id")
	var channel, status string
	e = tx.QueryRow(ctx, "SELECT channel_id,status FROM bot_tasks WHERE workspace_id=$1 AND id=$2 FOR UPDATE", who.workspace, id).Scan(&channel, &status)
	if e != nil {
		apiError(w, errInvalid)
		return
	}
	if status != "queued" && status != "running" && status != "awaiting_approval" {
		apiError(w, errInvalid)
		return
	}
	rows, e := tx.Query(ctx, `
WITH RECURSIVE task_tree(id) AS (
 SELECT id FROM bot_tasks WHERE workspace_id=$1 AND id=$2
 UNION
 SELECT child.id FROM bot_tasks child
 JOIN task_tree parent ON child.workspace_id=$1
  AND (starts_with(child.request_key,parent.id || ':delegate:')
    OR starts_with(child.request_key,parent.id || ':result:')
    OR starts_with(child.request_key,parent.id || ':failure:'))
)
UPDATE bot_tasks SET status='cancelled',completed_at=now(),revision=revision+1
WHERE workspace_id=$1 AND id IN (SELECT id FROM task_tree)
AND status IN ('queued','running','awaiting_approval')
RETURNING id`, who.workspace, id)
	cancelled := make([]string, 0, 4)
	if e == nil {
		for rows.Next() {
			var taskID string
			if e = rows.Scan(&taskID); e != nil {
				break
			}
			cancelled = append(cancelled, taskID)
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
	}
	if e == nil {
		_, e = tx.Exec(ctx, "UPDATE bot_messages SET status='error' WHERE workspace_id=$1 AND task_id=ANY($2::text[]) AND status='streaming'", who.workspace, cancelled)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, channel, "workspace", map[string]any{"status": "cancelled", "task_id": id, "cancelled_tasks": len(cancelled)})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	a.eventStreams.notify(who.workspace)
	for _, cid := range cancelled {
		var botID, chID, thID, runnerID string
		if a.db.pool.QueryRow(ctx, `SELECT bot_id,channel_id,thread_id,runner_id FROM bot_tasks WHERE workspace_id=$1 AND id=$2`, who.workspace, cid).Scan(&botID, &chID, &thID, &runnerID) == nil {
			sessKey := runtimeSessionKey(who.workspace, botID, chID, thID)
			if a.providers != nil {
				_ = a.providers.Interrupt(context.Background(), sessKey)
			}
			if runnerID != "" && a.runners != nil {
				go func(rid, bid, sk string) {
					ictx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_, _ = a.runners.dispatch(ictx, rid, runner.JobAssignment{
						Kind:        "interrupt",
						WorkspaceID: who.workspace,
						BotID:       bid,
						SessionKey:  sk,
					}, nil)
				}(runnerID, botID, sessKey)
			}
		}
	}
	writeJSON(w, 200, map[string]bool{"cancelled": true})
}
func (a *application) worker(ctx context.Context) {
	go a.scheduleWorker(ctx)
	go a.trainingWorker(ctx)
	_ = a.reconcileAllAutoAllowedApprovals(ctx)
	if err := a.sweepExpiredTaskLeases(ctx); err != nil {
		log.Printf("ciatto-bot expired task sweep failed: %v", err)
	}
	for i := 0; i < a.workerConcurrency(); i++ {
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					t, claimed, claimErr := a.claimNextTask(ctx)
					if claimErr != nil {
						if ctx.Err() == nil {
							log.Printf("ciatto-bot task claim failed: %v", claimErr)
						}
						continue
					}
					if claimed {
						a.executeTaskV2(ctx, t)
					}
				}
			}
		}()
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C: // A crashed external call is never replayed speculatively.
			_ = a.reconcileAllAutoAllowedApprovals(ctx)
			if err := a.sweepExpiredTaskLeases(ctx); err != nil {
				log.Printf("ciatto-bot expired task sweep failed: %v", err)
			}
			_, _ = a.db.pool.Exec(ctx, "DELETE FROM bot_sessions WHERE expires_at<now()-interval '1 day'")
			_, _ = a.db.pool.Exec(ctx, "DELETE FROM bot_events WHERE created_at<now()-interval '7 days'")
		}
	}
}

const eventStreamReadyFrame = ": ciatto-ready\n\n"

func writeEventStreamHandshake(w http.ResponseWriter, f http.Flusher) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, eventStreamReadyFrame); err != nil {
		return err
	}
	f.Flush()
	return nil
}

func (a *application) eventsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	f, ok := w.(http.Flusher)
	if !ok {
		apiError(w, errInvalid)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if resume, e := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); e == nil && resume > after {
		after = resume
	}
	if after < 0 {
		after = 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	// Subscribe before replaying, so an event committed during replay also
	// wakes the stream. Each active workspace shares one database poll.
	sub, release, err := a.eventStreams.subscribe(ctx, who.workspace, a.workspaceEventCursor)
	if err != nil {
		apiError(w, err)
		return
	}
	defer release()
	if err = writeEventStreamHandshake(w, f); err != nil {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	replay := true
	for {
		if replay {
			var more bool
			after, more, err = a.replayWorkspaceEvents(ctx, w, f, who.workspace, after)
			if err != nil {
				return
			}
			if more {
				sub.notify()
			}
			replay = false
		}
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			// Preserve fail-closed session revocation and token refresh checks,
			// and end the stream as soon as the membership is revoked.
			if _, err = a.sessions.ResolveAccessToken(ctx, who.session); err != nil {
				return
			}
			if !a.stillMember(ctx, who) {
				return
			}
			if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			f.Flush()
		case <-sub.wake:
			replay = true
		}
	}
}
