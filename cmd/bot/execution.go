package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var errApprovalPending = errors.New("approval required")
var errActionDenied = errors.New("action denied")
var errExternalOutcomeUnknown = errors.New("external action outcome unknown; automatic retry blocked")

type MemoryItem struct {
	ID           string    `json:"id"`
	BotID        string    `json:"bot_id"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	Content      string    `json:"content"`
	Status       string    `json:"status"`
	SourceTaskID string    `json:"source_task_id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Skill struct {
	ID            string            `json:"id"`
	BotID         string            `json:"bot_id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Procedure     string            `json:"procedure,omitempty"`
	SourceTaskID  string            `json:"source_task_id"`
	SourceKind    string            `json:"source_kind"`
	SourceRef     string            `json:"source_ref"`
	SourceVersion string            `json:"source_version"`
	FormatVersion string            `json:"format_version"`
	License       string            `json:"license"`
	Compatibility string            `json:"compatibility"`
	AllowedTools  string            `json:"allowed_tools"`
	Metadata      map[string]string `json:"metadata"`
	TrustLevel    string            `json:"trust_level"`
	ContentHash   string            `json:"content_hash"`
	Enabled       bool              `json:"enabled"`
	UsageCount    int64             `json:"usage_count"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

type ActionPolicy struct {
	ID        string    `json:"id"`
	BotID     string    `json:"bot_id"`
	Action    string    `json:"action"`
	PluginID  string    `json:"plugin_id"`
	Tool      string    `json:"tool"`
	Mode      string    `json:"mode"`
	CreatedBy string    `json:"created_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Approval struct {
	ID             string          `json:"id"`
	TaskID         string          `json:"task_id"`
	BotID          string          `json:"bot_id"`
	Action         string          `json:"action"`
	PluginID       string          `json:"plugin_id"`
	Tool           string          `json:"tool"`
	Fingerprint    string          `json:"fingerprint"`
	Request        json.RawMessage `json:"request"`
	RequestPreview string          `json:"request_preview"`
	Redacted       bool            `json:"redacted"`
	Status         string          `json:"status"`
	CreatedAt      time.Time       `json:"created_at"`
	ResolvedAt     *time.Time      `json:"resolved_at"`
}

type UsageSummary struct {
	Requests          int64  `json:"requests"`
	LatencyMS         int64  `json:"latency_ms"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CostMicros        int64  `json:"cost_micros"`
	CostKnown         bool   `json:"cost_known"`
	CostKnownRequests int64  `json:"cost_known_requests"`
	LastModelResolved string `json:"last_model_resolved"`
	LastProvider      string `json:"last_provider"`
}

type ExecutionMetrics struct {
	WindowDays       int   `json:"window_days"`
	Tasks            int64 `json:"tasks"`
	Completed        int64 `json:"completed"`
	Partial          int64 `json:"partial"`
	Blocked          int64 `json:"blocked"`
	Waiting          int64 `json:"waiting"`
	Failed           int64 `json:"failed"`
	Active           int64 `json:"active"`
	Cancelled        int64 `json:"cancelled"`
	Unclassified     int64 `json:"unclassified"`
	Approvals        int64 `json:"approvals"`
	Actions          int64 `json:"actions"`
	ActionFailures   int64 `json:"action_failures"`
	AverageTaskMS    int64 `json:"average_task_ms"`
	FeedbackPositive int64 `json:"feedback_positive"`
	FeedbackNegative int64 `json:"feedback_negative"`
}

type taskVerification struct {
	Outcome string `json:"outcome"`
	Summary string `json:"summary"`
}

func validMemoryKind(v string) bool {
	switch v {
	case "project", "decision", "pending", "delivery", "source", "note":
		return true
	}
	return false
}

func validMemoryStatus(v string) bool {
	switch v {
	case "open", "done", "archived":
		return true
	}
	return false
}

func (a *application) saveMemoryItem(ctx context.Context, who actor, in MemoryItem, t task) (MemoryItem, error) {
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.Title = strings.TrimSpace(in.Title)
	in.Content = strings.TrimSpace(in.Content)
	if in.Status == "" {
		in.Status = "open"
	}
	if !validMemoryKind(in.Kind) || !validMemoryStatus(in.Status) || in.Title == "" || len(in.Title) > 160 || in.Content == "" || len(in.Content) > 16000 {
		return in, errInvalid
	}
	if in.BotID != "" {
		var exists bool
		if e := a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2)", who.workspace, in.BotID).Scan(&exists); e != nil || !exists {
			return in, errInvalid
		}
	}
	if in.ID == "" {
		in.ID = newID("memory")
	}
	if in.SourceTaskID == "" {
		in.SourceTaskID = t.ID
	}
	e := a.db.pool.QueryRow(ctx, `INSERT INTO bot_memory_items(workspace_id,id,bot_id,kind,title,content,status,source_task_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT(workspace_id,id) DO UPDATE SET kind=EXCLUDED.kind,title=EXCLUDED.title,content=EXCLUDED.content,status=EXCLUDED.status,updated_at=now()
RETURNING created_at,updated_at`, who.workspace, in.ID, in.BotID, in.Kind, in.Title, in.Content, in.Status, in.SourceTaskID).Scan(&in.CreatedAt, &in.UpdatedAt)
	if e != nil {
		return in, e
	}
	_, _ = a.db.pool.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'memory.saved',$3)", who.workspace, who.subject, in.ID)
	return in, nil
}

func (a *application) saveSkill(ctx context.Context, who actor, in Skill, t task) (Skill, error) {
	return a.saveSkillWithAdmission(ctx, who, in, t, nil)
}

func (a *application) saveSkillWithAdmission(ctx context.Context, who actor, in Skill, t task, admission *task) (Skill, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Procedure = strings.TrimSpace(in.Procedure)
	if in.Name == "" || len(in.Name) > 120 || len(in.Description) > 1024 || in.Procedure == "" || len(in.Procedure) > 100000 {
		return in, errInvalid
	}
	if err := normalizeSkillMetadata(&in); err != nil {
		return in, err
	}
	shared := in.BotID == "workspace"
	if shared {
		in.BotID = ""
	}
	if in.BotID == "" && t.BotID != "" && !shared {
		in.BotID = t.BotID
	}
	if in.BotID != "" {
		var exists bool
		if e := a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2)", who.workspace, in.BotID).Scan(&exists); e != nil || !exists {
			return in, errInvalid
		}
	}
	if in.ID == "" {
		in.ID = newID("skill")
	}
	if in.SourceTaskID == "" {
		in.SourceTaskID = t.ID
	}
	var tx pgx.Tx
	queryRow := a.db.pool.QueryRow
	execute := a.db.pool.Exec
	if admission != nil {
		var err error
		tx, err = a.db.pool.Begin(ctx)
		if err != nil {
			return in, err
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); err != nil {
			return in, err
		}
		if err = a.checkCoordinatorOwnerTx(ctx, tx, who, *admission); err != nil {
			return in, err
		}
		var blocked bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bot_skills WHERE workspace_id=$1 AND bot_id=$2 AND name=$3 AND (NOT enabled OR trust_level<>'community'))`, who.workspace, in.BotID, in.Name).Scan(&blocked); err != nil {
			return in, err
		}
		if blocked {
			return in, errConflict
		}
		queryRow = tx.QueryRow
		execute = tx.Exec
	}
	in.Enabled = true
	metadata, _ := json.Marshal(in.Metadata)
	e := queryRow(ctx, `INSERT INTO bot_skills(
workspace_id,id,bot_id,name,description,procedure,source_task_id,source_kind,source_ref,source_version,format_version,
license,compatibility,allowed_tools,metadata,trust_level,content_hash,enabled)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15::jsonb,$16,$17,$18)
ON CONFLICT(workspace_id,bot_id,name) DO UPDATE SET
description=EXCLUDED.description,procedure=EXCLUDED.procedure,source_task_id=EXCLUDED.source_task_id,
source_kind=EXCLUDED.source_kind,source_ref=EXCLUDED.source_ref,source_version=EXCLUDED.source_version,
format_version=EXCLUDED.format_version,license=EXCLUDED.license,compatibility=EXCLUDED.compatibility,
allowed_tools=EXCLUDED.allowed_tools,metadata=EXCLUDED.metadata,trust_level=EXCLUDED.trust_level,
content_hash=EXCLUDED.content_hash,enabled=EXCLUDED.enabled,updated_at=now()
WHERE $19 OR (bot_skills.enabled AND ((EXCLUDED.source_kind='imported' AND bot_skills.trust_level='community') OR (EXCLUDED.source_kind='learned' AND bot_skills.source_kind='learned' AND bot_skills.trust_level='workspace')))
RETURNING id,usage_count,created_at,updated_at`,
		who.workspace, in.ID, in.BotID, in.Name, in.Description, in.Procedure, in.SourceTaskID, in.SourceKind,
		in.SourceRef, in.SourceVersion, in.FormatVersion, in.License, in.Compatibility, in.AllowedTools,
		string(metadata), in.TrustLevel, in.ContentHash, in.Enabled, t.ID == "").Scan(&in.ID, &in.UsageCount, &in.CreatedAt, &in.UpdatedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		return in, errConflict
	}
	if e != nil {
		return in, e
	}
	if _, e = execute(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'skill.saved',$3)", who.workspace, who.subject, in.ID); e != nil {
		return in, e
	}
	var nextRev int
	if revErr := queryRow(ctx, "SELECT COALESCE(MAX(revision),0)+1 FROM bot_skill_revisions WHERE workspace_id=$1 AND skill_id=$2", who.workspace, in.ID).Scan(&nextRev); revErr == nil {
		_, _ = execute(ctx, `
INSERT INTO bot_skill_revisions(workspace_id,skill_id,revision,name,description,procedure,metadata,content_hash,created_by)
VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9)`,
			who.workspace, in.ID, nextRev, in.Name, in.Description, in.Procedure, string(metadata), in.ContentHash, who.subject)
	}
	if tx != nil {
		if e = tx.Commit(ctx); e != nil {
			return in, e
		}
	}
	return in, nil
}

func (a *application) savePolicy(ctx context.Context, who actor, p ActionPolicy, defaultBot string) (ActionPolicy, error) {
	return a.savePolicyWithAdmission(ctx, who, p, defaultBot, nil)
}

func (a *application) savePolicyWithAdmission(ctx context.Context, who actor, p ActionPolicy, defaultBot string, admission *task) (ActionPolicy, error) {
	var agent bool
	if err := a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2)", who.workspace, who.subject).Scan(&agent); err != nil {
		return p, err
	}
	if agent {
		return p, errActionDenied
	}
	p.BotID = strings.TrimSpace(p.BotID)
	p.Action = strings.TrimSpace(p.Action)
	p.PluginID = strings.TrimSpace(p.PluginID)
	p.Tool = strings.TrimSpace(p.Tool)
	p.Mode = strings.ToLower(strings.TrimSpace(p.Mode))
	if p.BotID == "self" {
		p.BotID = defaultBot
	}
	if p.Action == "" {
		p.Action = "*"
	}
	if p.Mode != "allow" && p.Mode != "confirm" && p.Mode != "deny" {
		return p, errInvalid
	}
	if p.BotID != "" {
		var exists bool
		if e := a.db.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id=$2)", who.workspace, p.BotID).Scan(&exists); e != nil || !exists {
			return p, errInvalid
		}
	}
	p.ID = newID("policy")
	p.CreatedBy = who.subject
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return p, e
	}
	defer tx.Rollback(ctx)
	if admission != nil {
		if e = a.checkCoordinatorOwnerTx(ctx, tx, who, *admission); e != nil {
			return p, e
		}
	}
	e = tx.QueryRow(ctx, `INSERT INTO bot_action_policies(workspace_id,id,bot_id,action,plugin_id,tool,mode,created_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING updated_at`, who.workspace, p.ID, p.BotID, p.Action, p.PluginID, p.Tool, p.Mode, p.CreatedBy).Scan(&p.UpdatedAt)
	if e != nil {
		return p, e
	}
	if _, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'policy.saved',$3)", who.workspace, who.subject, p.ID); e != nil {
		return p, e
	}
	return p, tx.Commit(ctx)
}

func riskyTool(name string) bool {
	name = strings.ToLower(name)
	readPrefixes := []string{"get", "list", "read", "search", "find", "fetch", "status", "health", "logs", "inspect", "preview", "query", "count", "show", "describe", "compare"}
	for _, p := range readPrefixes {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	return true
}

func actionLegacyRequestHash(act action) string {
	body, _ := json.Marshal(act)
	return digest(string(body))
}

func actionRequestHash(act action) string {
	var body []byte
	if act.Action == "plugin" {
		body, _ = json.Marshal(struct {
			Action    string          `json:"action"`
			PluginID  string          `json:"plugin_id"`
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
		}{act.Action, act.PluginID, act.Tool, act.Arguments})
	} else {
		body, _ = json.Marshal(act)
	}
	var canonical any
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if decoder.Decode(&canonical) == nil {
		body, _ = json.Marshal(canonical)
	}
	return digest(string(body))
}

// pluginCallIsReadOnlyByArguments handles universal tools whose safety depends
// on their arguments. Keep this allowlist intentionally narrow: a generic tool
// is never treated as read-only merely because it exposes a "method" field.
// Explicit workspace/bot policies still take precedence in actionPolicy.
func pluginCallIsReadOnlyByArguments(act action) bool {
	if act.Action != "plugin" || act.Tool != "sendbot.api_request" || len(act.Arguments) == 0 || rejectDuplicateJSONKeys(act.Arguments) != nil {
		return false
	}
	var args struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(act.Arguments, &args) != nil {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(args.Method)) {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

func (a *application) actionPolicy(ctx context.Context, ws, botID string, act action) (string, error) {
	if coordinatorAdminAction(act.Action) && botID != "ciatto" {
		return "deny", nil
	}
	var mode string
	e := a.db.pool.QueryRow(ctx, `SELECT mode FROM bot_action_policies
WHERE workspace_id=$1
AND (bot_id='' OR bot_id=$2)
AND (action='*' OR action=$3)
AND (plugin_id='' OR plugin_id=$4)
AND (tool='' OR tool=$5)
AND (mode<>'allow' OR NOT EXISTS (SELECT 1 FROM bots b WHERE b.workspace_id=$1 AND b.id=bot_action_policies.created_by))
ORDER BY CASE mode WHEN 'deny' THEN 2 WHEN 'confirm' THEN 1 ELSE 0 END DESC, (CASE WHEN bot_id<>'' THEN 8 ELSE 0 END)+(CASE WHEN action<>'*' THEN 4 ELSE 0 END)+(CASE WHEN plugin_id<>'' THEN 2 ELSE 0 END)+(CASE WHEN tool<>'' THEN 1 ELSE 0 END) DESC, updated_at DESC
LIMIT 1`, ws, botID, act.Action, act.PluginID, act.Tool).Scan(&mode)
	if e == nil {
		return mode, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return "", e
	}
	if act.Action == "plugin" && act.PluginID == builtinPluginID {
		// Native tools are allowed unless an explicit workspace/bot policy
		// above denied or gated them.
		if isBuiltinTool(act.Tool) {
			return "allow", nil
		}
		return "deny", nil
	}
	if act.Action == "plugin" {
		var raw []byte
		var endpoint string
		if e := a.db.pool.QueryRow(ctx, "SELECT tools,endpoint FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", ws, act.PluginID).Scan(&raw, &endpoint); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return "deny", nil
			}
			return "", e
		}
		var tools []PluginTool
		if json.Unmarshal(raw, &tools) != nil {
			return "", errInvalid
		}
		for _, tool := range tools {
			if tool.Name == act.Tool {
				if canonicalCiattoOpsEndpoint(endpoint) && (canonicalOpsReadTool(act.Tool) || pluginCallIsReadOnlyByArguments(act)) {
					return "allow", nil
				}
				return "confirm", nil
			}
		}
		return "deny", nil
	}
	return "allow", nil
}

func (a *application) actionReplayGuard(ctx context.Context, t task, act action) (string, error) {
	fp := actionRequestHash(act)
	chain := ""
	safe := false
	if act.Action == "plugin" {
		var err error
		safe, err = a.pluginActionIsReadOnly(ctx, t.Workspace, act)
		if err != nil {
			return "", err
		}
		if !safe {
			if err = a.db.pool.QueryRow(ctx, "SELECT COALESCE(NULLIF(root_id,''),id) FROM bot_tasks WHERE workspace_id=$1 AND id=$2", t.Workspace, t.ID).Scan(&chain); err != nil {
				return "", err
			}
			var unresolved bool
			if err = a.db.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bot_action_receipts r JOIN bot_tasks parent ON parent.workspace_id=r.workspace_id AND parent.id=r.task_id
WHERE r.workspace_id=$1 AND COALESCE(NULLIF(parent.root_id,''),parent.id)=$2 AND r.action='plugin' AND r.status IN ('executing','unknown','failed'))`, t.Workspace, chain).Scan(&unresolved); err != nil {
				return "", err
			}
			if unresolved {
				return "outcome_unknown", nil
			}
		}
	}
	var succeeded, failed, unknown, executing int
	e := a.db.pool.QueryRow(ctx, `SELECT
count(*) FILTER (WHERE r.status='succeeded'),
count(*) FILTER (WHERE r.status='failed'),
count(*) FILTER (WHERE r.status='unknown'),
count(*) FILTER (WHERE r.status='executing')
FROM bot_action_receipts r JOIN bot_tasks parent ON parent.workspace_id=r.workspace_id AND parent.id=r.task_id
WHERE r.workspace_id=$1 AND r.request_hash IN ($3,$4)
AND (r.task_id=$2 OR ($5<>'' AND COALESCE(NULLIF(parent.root_id,''),parent.id)=$5))`, t.Workspace, t.ID, fp, actionLegacyRequestHash(act), chain).Scan(&succeeded, &failed, &unknown, &executing)
	if e != nil {
		return "", e
	}
	if succeeded > 0 {
		return "already_succeeded", nil
	}
	// An in-flight attempt cannot be repeated, including a read. An
	// outcome-unknown mutating action requires reconciliation even when
	// another task in its chain would like to continue.
	if executing > 0 || (unknown > 0 && !safe) {
		return "outcome_unknown", nil
	}
	if failed > 0 && act.Action == "plugin" && !safe {
		return "outcome_unknown", nil
	}
	// A canonical, authorized read can be retried after a lost response:
	// retain the original unknown receipt and count it against the same
	// bounded per-action retry budget. No permissions or budgets expand.
	if failed+unknown >= 2 {
		return "retry_budget_exhausted", nil
	}
	return "allow", nil
}

func (a *application) toolFailureCount(ctx context.Context, t task) (int, error) {
	var failures int
	err := a.db.pool.QueryRow(ctx, `
SELECT count(*)
FROM bot_action_receipts receipt
JOIN bot_tasks current_task
  ON current_task.workspace_id=$1 AND current_task.id=$2
JOIN bot_tasks receipt_task
  ON receipt_task.workspace_id=receipt.workspace_id
 AND receipt_task.id=receipt.task_id
 AND receipt_task.root_id=current_task.root_id
WHERE receipt.workspace_id=$1
  AND receipt.action='plugin'
  AND receipt.status IN ('failed','unknown')
`, t.Workspace, t.ID).Scan(&failures)
	return failures, err
}

func (a *application) ensureApproval(ctx context.Context, who actor, t task, bot Bot, act action, force ...bool) (string, error) {
	mode, e := a.actionPolicy(ctx, who.workspace, bot.ID, act)
	if e != nil {
		return "", e
	}
	// Enterprise mode explicitly requests confirmation for mutating actions,
	// even if no individual policy was configured. Existing callers retain
	// policy-driven behavior when force is omitted.
	if mode == "allow" && !(len(force) > 0 && force[0]) {
		return "", nil
	}
	if mode == "deny" {
		return "", errActionDenied
	}
	fp := actionRequestHash(act)
	var approval Approval
	e = a.db.pool.QueryRow(ctx, `SELECT id,status,created_at,resolved_at FROM bot_approvals
WHERE workspace_id=$1 AND task_id=$2 AND fingerprint IN ($3,$4) ORDER BY created_at DESC LIMIT 1`, who.workspace, t.ID, fp, actionLegacyRequestHash(act)).
		Scan(&approval.ID, &approval.Status, &approval.CreatedAt, &approval.ResolvedAt)
	if e == nil {
		switch approval.Status {
		case "approved":
			return approval.ID, nil
		case "pending":
			return approval.ID, errApprovalPending
		case "denied":
			return approval.ID, errActionDenied
		}
	}
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return "", e
	}
	approval.ID = newID("approval")
	raw, _ := json.Marshal(act)
	_, e = a.db.pool.Exec(ctx, `INSERT INTO bot_approvals(workspace_id,id,task_id,bot_id,action,plugin_id,tool,fingerprint,request)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, who.workspace, approval.ID, t.ID, bot.ID, act.Action, act.PluginID, act.Tool, fp, raw)
	if e != nil {
		return "", e
	}
	if e = a.recordActionReceipt(ctx, t, bot.ID, -1, act, "approval_required", "Aguardando aprovação do usuário.", 0, approval.ID); e != nil {
		return "", e
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return "", e
	}
	defer tx.Rollback(ctx)
	label := act.Action
	if act.Action == "plugin" {
		label = act.Tool
	}
	msg := Message{ID: newID("msg"), Channel: t.Channel, SenderID: "ciatto", Name: "Ciatto", Role: "system", Content: "Preciso da sua aprovação antes de executar “" + label + "”. A ação ficou pausada e não foi executada.", Status: "complete", TaskID: t.ID, At: time.Now().UTC()}
	if e = insertMessage(ctx, tx, who.workspace, &msg); e == nil {
		e = emit(ctx, tx, who.workspace, t.Channel, "message", msg)
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, t.Channel, "workspace", map[string]any{"task_id": t.ID, "approval_id": approval.ID})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		return "", e
	}
	_, _ = a.notifyApprovalPush(ctx, who.workspace, approval.ID, label)
	return approval.ID, errApprovalPending
}

func (a *application) consumeApproval(ctx context.Context, ws, id string) {
	if id == "" {
		return
	}
	_, _ = a.db.pool.Exec(ctx, "UPDATE bot_approvals SET status='consumed',resolved_at=COALESCE(resolved_at,now()) WHERE workspace_id=$1 AND id=$2 AND status='approved'", ws, id)
}

func (a *application) recordActionReceipt(ctx context.Context, t task, botID string, step int, act action, status, summary string, duration time.Duration, approvalID string, observations ...*readObservation) error {
	summary = truncateUTF8Prefix(summary, 1600)
	projection := a.routerReceiptIdentity(ctx, t.Workspace, act)
	projection["status"], projection["summary"], projection["action"] = status, summary, act.Action
	projection["plugin_id"], projection["tool"] = act.PluginID, act.Tool
	if len(observations) == 1 && observations[0] != nil && status == "succeeded" && readObservationTarget(act) == observations[0].Tool {
		raw, _ := json.Marshal(observations[0])
		if obs := decodeReadObservation(raw); obs != nil {
			projection["read_observation"] = obs
		}
	}
	evidence, _ := json.Marshal(projection)
	_, e := a.db.pool.Exec(ctx, `INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash,duration_ms,approval_id,evidence)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, t.Workspace, newID("receipt"), t.ID, botID, step, act.Action, act.PluginID, act.Tool, status, summary, actionRequestHash(act), duration.Milliseconds(), approvalID, evidence)
	return e
}

func (a *application) receiptContext(ctx context.Context, t task) (string, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT r.action,r.plugin_id,r.tool,r.status,r.summary,COALESCE(a.status,''),r.created_at,COALESCE(r.evidence->>'requested_inner_tool',''),COALESCE(r.evidence->'read_observation','null'::jsonb)
FROM bot_action_receipts r LEFT JOIN bot_approvals a ON a.workspace_id=r.workspace_id AND a.id=r.approval_id
WHERE r.workspace_id=$1 AND r.task_id=$2 ORDER BY r.created_at LIMIT 30`, t.Workspace, t.ID)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var actionName, pluginID, tool, status, summary, approval, requestedInner string
		var executed time.Time
		var observation json.RawMessage
		if e = rows.Scan(&actionName, &pluginID, &tool, &status, &summary, &approval, &executed, &requestedInner, &observation); e != nil {
			return "", e
		}
		isPlugin := actionName == "plugin"
		origin := toolEvidenceOrigin(actionName, pluginID, tool)
		if tool != "" {
			actionName += ":" + tool
		}
		if safeMCPIdentifier(requestedInner, 128) {
			actionName += " requested_inner_tool=" + requestedInner + " (request identity only)"
		}
		if approval != "" {
			status += "/approval=" + approval
		}
		if isPlugin {
			summary = persistedPluginEvidence(status, summary, observation)
		}
		fmt.Fprintf(&b, "\n- %s => %s (origin=%s executed_at=%s): %s", actionName, status, origin, executed.UTC().Format(time.RFC3339Nano), summary)
	}
	return b.String(), rows.Err()
}

func (a *application) workContext(ctx context.Context, ws, botID string) (string, error) {
	var out strings.Builder
	rows, e := a.db.pool.Query(ctx, `SELECT kind,title,content,status FROM bot_memory_items
WHERE workspace_id=$1 AND status<>'archived' AND (bot_id='' OR bot_id=$2) ORDER BY updated_at DESC LIMIT 20`, ws, botID)
	if e != nil {
		return "", e
	}
	for rows.Next() {
		var kind, title, content, status string
		if e = rows.Scan(&kind, &title, &content, &status); e != nil {
			rows.Close()
			return "", e
		}
		content = truncateUTF8Prefix(content, 1200)
		fmt.Fprintf(&out, "\n[%s/%s] %s: %s", kind, status, title, content)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return "", e
	}
	rows, e = a.db.pool.Query(ctx, `SELECT id,name,description,procedure FROM bot_skills
WHERE workspace_id=$1 AND (bot_id='' OR bot_id=$2) ORDER BY updated_at DESC LIMIT 12`, ws, botID)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, description, procedure string
		if e = rows.Scan(&id, &name, &description, &procedure); e != nil {
			return "", e
		}
		procedure = truncateUTF8Prefix(procedure, 1800)
		fmt.Fprintf(&out, "\n[skill:%s] %s — %s\nProcedimento: %s", id, name, description, procedure)
	}
	return out.String(), rows.Err()
}

func (a *application) workContextRelevant(ctx context.Context, ws, botID, objective string) (string, error) {
	return a.workContextRelevantForTask(ctx, ws, botID, objective, "")
}

func (a *application) workContextRelevantForTask(ctx context.Context, ws, botID, objective, taskID string) (string, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT kind,title,content,status FROM bot_memory_items
WHERE workspace_id=$1 AND status<>'archived' AND (bot_id='' OR bot_id=$2) ORDER BY updated_at DESC LIMIT 80`, ws, botID)
	if e != nil {
		return "", e
	}
	entries := []string{}
	for rows.Next() {
		var kind, title, content, status string
		if e = rows.Scan(&kind, &title, &content, &status); e != nil {
			rows.Close()
			return "", e
		}
		content = truncateUTF8Prefix(content, 1200)
		entries = append(entries, fmt.Sprintf("[%s/%s] %s: %s", kind, status, title, content))
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return "", e
	}
	memory := strings.Join(relevantWorkEntries(objective, entries, 9), "\n")
	skills, e := a.skillContextRelevant(ctx, ws, botID, objective, taskID)
	if e != nil {
		return "", e
	}
	if memory == "" {
		return strings.TrimSpace(skills), nil
	}
	return memory + skills, nil
}

func (a *application) memoryItems(ctx context.Context, ws string) ([]MemoryItem, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT id,bot_id,kind,title,content,status,source_task_id,created_at,updated_at
FROM bot_memory_items WHERE workspace_id=$1 ORDER BY updated_at DESC LIMIT 100`, ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []MemoryItem{}
	for rows.Next() {
		var v MemoryItem
		if e = rows.Scan(&v.ID, &v.BotID, &v.Kind, &v.Title, &v.Content, &v.Status, &v.SourceTaskID, &v.CreatedAt, &v.UpdatedAt); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *application) skills(ctx context.Context, ws string) ([]Skill, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT id,bot_id,name,description,'' AS procedure,source_task_id,source_kind,source_ref,source_version,
format_version,license,compatibility,allowed_tools,metadata,trust_level,content_hash,enabled,usage_count,created_at,updated_at
FROM bot_skills WHERE workspace_id=$1 ORDER BY updated_at DESC LIMIT 200`, ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Skill{}
	for rows.Next() {
		var v Skill
		var metadata []byte
		if e = rows.Scan(&v.ID, &v.BotID, &v.Name, &v.Description, &v.Procedure, &v.SourceTaskID, &v.SourceKind,
			&v.SourceRef, &v.SourceVersion, &v.FormatVersion, &v.License, &v.Compatibility, &v.AllowedTools, &metadata,
			&v.TrustLevel, &v.ContentHash, &v.Enabled, &v.UsageCount, &v.CreatedAt, &v.UpdatedAt); e != nil {
			return nil, e
		}
		if len(metadata) > 0 {
			_ = json.Unmarshal(metadata, &v.Metadata)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *application) policies(ctx context.Context, ws string) ([]ActionPolicy, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT id,bot_id,action,plugin_id,tool,mode,created_by,updated_at
FROM bot_action_policies WHERE workspace_id=$1 ORDER BY updated_at DESC LIMIT 100`, ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []ActionPolicy{}
	for rows.Next() {
		var v ActionPolicy
		if e = rows.Scan(&v.ID, &v.BotID, &v.Action, &v.PluginID, &v.Tool, &v.Mode, &v.CreatedBy, &v.UpdatedAt); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type pendingApprovalReconcile struct {
	ID      string
	TaskID  string
	BotID   string
	Request []byte
}

func (a *application) reconcileAllAutoAllowedApprovals(ctx context.Context) error {
	rows, e := a.db.pool.Query(ctx, "SELECT DISTINCT workspace_id FROM bot_approvals WHERE status='pending' ORDER BY workspace_id LIMIT 100")
	if e != nil {
		return e
	}
	workspaces := []string{}
	for rows.Next() {
		var ws string
		if e = rows.Scan(&ws); e != nil {
			rows.Close()
			return e
		}
		workspaces = append(workspaces, ws)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, ws := range workspaces {
		if e = a.reconcileAutoAllowedApprovals(ctx, ws); e != nil {
			return e
		}
	}
	return nil
}

func (a *application) reconcileAutoAllowedApprovals(ctx context.Context, ws string) error {
	rows, e := a.db.pool.Query(ctx, `SELECT id,task_id,bot_id,request
FROM bot_approvals WHERE workspace_id=$1 AND status='pending' ORDER BY created_at LIMIT 50`, ws)
	if e != nil {
		return e
	}
	pending := []pendingApprovalReconcile{}
	for rows.Next() {
		var item pendingApprovalReconcile
		if e = rows.Scan(&item.ID, &item.TaskID, &item.BotID, &item.Request); e != nil {
			rows.Close()
			return e
		}
		pending = append(pending, item)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, item := range pending {
		var act action
		if json.Unmarshal(item.Request, &act) != nil {
			continue
		}
		mode, policyErr := a.actionPolicy(ctx, ws, item.BotID, act)
		if policyErr != nil {
			return policyErr
		}
		if mode != "allow" {
			continue
		}
		if e = func() error {
			tx, txErr := a.db.pool.Begin(ctx)
			if txErr != nil {
				return txErr
			}
			defer tx.Rollback(ctx)
			tag, txErr := tx.Exec(ctx, `UPDATE bot_approvals
SET status='consumed',resolved_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='pending'`, ws, item.ID)
			if txErr != nil {
				return txErr
			}
			if tag.RowsAffected() != 1 {
				return nil
			}
			var channel string
			txErr = tx.QueryRow(ctx, `UPDATE bot_tasks
SET status='queued',error_code='',lease_until=NULL,revision=revision+1
WHERE workspace_id=$1 AND id=$2 AND status='awaiting_approval'
RETURNING channel_id`, ws, item.TaskID).Scan(&channel)
			if errors.Is(txErr, pgx.ErrNoRows) {
				return tx.Commit(ctx)
			}
			if txErr != nil {
				return txErr
			}
			if txErr = emit(ctx, tx, ws, channel, "workspace", map[string]any{
				"task_id": item.TaskID, "approval_id": item.ID, "status": "queued",
				"approval_reconciled": true,
			}); txErr != nil {
				return txErr
			}
			return tx.Commit(ctx)
		}(); e != nil {
			return e
		}
	}
	return nil
}

func (a *application) approvals(ctx context.Context, ws string) ([]Approval, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT id,task_id,bot_id,action,plugin_id,tool,fingerprint,status,created_at,resolved_at,request
FROM bot_approvals WHERE workspace_id=$1 AND status IN ('pending','approved') ORDER BY created_at DESC LIMIT 50`, ws)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		var v Approval
		if e = rows.Scan(&v.ID, &v.TaskID, &v.BotID, &v.Action, &v.PluginID, &v.Tool, &v.Fingerprint, &v.Status, &v.CreatedAt, &v.ResolvedAt, &v.Request); e != nil {
			return nil, e
		}
		v.Request, v.Redacted = redactApprovalRequest(v.Request)
		v.RequestPreview = formatApprovalPreview(v.Request)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *application) usageSummary(ctx context.Context, ws string) (UsageSummary, error) {
	var u UsageSummary
	e := a.db.pool.QueryRow(ctx, `SELECT count(*),COALESCE(sum(latency_ms),0),COALESCE(sum(input_tokens),0),COALESCE(sum(output_tokens),0),
COALESCE(sum(CASE WHEN cost_known THEN cost_micros ELSE 0 END),0),
count(*) FILTER (WHERE cost_known),COALESCE(bool_and(cost_known),false)
FROM bot_ai_runs WHERE workspace_id=$1 AND created_at>now()-interval '30 days'`, ws).
		Scan(&u.Requests, &u.LatencyMS, &u.InputTokens, &u.OutputTokens, &u.CostMicros, &u.CostKnownRequests, &u.CostKnown)
	if e != nil {
		return u, e
	}
	_ = a.db.pool.QueryRow(ctx, `SELECT model_resolved,provider FROM bot_ai_runs WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 1`, ws).Scan(&u.LastModelResolved, &u.LastProvider)
	return u, nil
}

func (a *application) executionMetrics(ctx context.Context, ws string) (ExecutionMetrics, error) {
	m := ExecutionMetrics{WindowDays: 30}
	e := a.db.pool.QueryRow(ctx, `WITH classified AS (
SELECT created_at,completed_at,
CASE
 WHEN status='cancelled' THEN 'cancelled'
 WHEN status IN ('queued','running') THEN 'active'
 WHEN status='awaiting_approval' THEN 'waiting'
 WHEN status IN ('failed','interrupted') OR outcome='failed' THEN 'failed'
 WHEN outcome='completed' THEN 'completed'
 WHEN outcome='partial' THEN 'partial'
 WHEN outcome='blocked' THEN 'blocked'
 WHEN outcome='waiting' THEN 'waiting'
 ELSE 'unclassified'
END AS category
FROM bot_tasks WHERE workspace_id=$1 AND created_at>now()-interval '30 days'
)
SELECT
count(*),
count(*) FILTER (WHERE category='completed'),
count(*) FILTER (WHERE category='partial'),
count(*) FILTER (WHERE category='blocked'),
count(*) FILTER (WHERE category='waiting'),
count(*) FILTER (WHERE category='failed'),
count(*) FILTER (WHERE category='active'),
count(*) FILTER (WHERE category='cancelled'),
count(*) FILTER (WHERE category='unclassified'),
COALESCE(avg(EXTRACT(EPOCH FROM (completed_at-created_at))*1000) FILTER (WHERE completed_at IS NOT NULL),0)::bigint
FROM classified`, ws).
		Scan(&m.Tasks, &m.Completed, &m.Partial, &m.Blocked, &m.Waiting, &m.Failed, &m.Active, &m.Cancelled, &m.Unclassified, &m.AverageTaskMS)
	if e != nil {
		return m, e
	}
	if e = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_approvals WHERE workspace_id=$1 AND created_at>now()-interval '30 days'`, ws).Scan(&m.Approvals); e != nil {
		return m, e
	}
	if e = a.db.pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE status IN ('failed','denied')) FROM bot_action_receipts WHERE workspace_id=$1 AND created_at>now()-interval '30 days'`, ws).Scan(&m.Actions, &m.ActionFailures); e != nil {
		return m, e
	}
	if e = a.db.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE rating=1),count(*) FILTER (WHERE rating=-1) FROM bot_response_feedback WHERE workspace_id=$1 AND updated_at>now()-interval '30 days'`, ws).Scan(&m.FeedbackPositive, &m.FeedbackNegative); e != nil {
		return m, e
	}
	return m, nil
}

func (a *application) recordAIRun(ctx context.Context, t task, phase, modelAlias, modelResolved, provider, requestID, inferenceID string, latency time.Duration, inputChars, outputChars int, inputTokens, promptTokensRaw, cachedInputTokens, cacheCreationInputTokens, outputTokens, costMicros int64, costKnown, success bool) {
	id := aiRunObservationID(t, inferenceID)
	write := func(writeCtx context.Context, observationID string) error {
		_, err := a.db.pool.Exec(writeCtx, `INSERT INTO bot_ai_runs(workspace_id,id,task_id,bot_id,phase,model_alias,model_resolved,provider,request_id,latency_ms,input_chars,output_chars,input_tokens,prompt_tokens_raw,cached_input_tokens,cache_creation_input_tokens,output_tokens,cost_micros,cost_known,success)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20) ON CONFLICT(workspace_id,id) DO NOTHING`, t.Workspace, observationID, t.ID, t.BotID, phase, modelAlias, modelResolved, provider, requestID, latency.Milliseconds(), inputChars, outputChars, inputTokens, promptTokensRaw, cachedInputTokens, cacheCreationInputTokens, outputTokens, costMicros, costKnown, success)
		return err
	}
	attempts, err := retryAIRunTelemetryWrite(ctx, id, write)
	if err != nil {
		category, sqlstate := aiRunTelemetryErrorClass(err)
		log.Printf("ciatto-bot ai-run-telemetry-write-failed task_id=%s bot_id=%s phase=%s category=%s sqlstate=%s attempts=%d", t.ID, t.BotID, phase, category, sqlstate, attempts)
		return
	}
	if phase == "final" {
		log.Printf("ciatto-bot final-model task_id=%s bot_id=%s model_alias=%s model=%s provider=%s request_id=%s latency_ms=%d input_tokens=%d output_tokens=%d success=%t",
			t.ID, t.BotID, modelAlias, modelResolved, provider, requestID, latency.Milliseconds(), inputTokens, outputTokens, success)
	}
}

type approvalActionInput struct {
	Remember string `json:"remember"`
}

func rememberApprovalPolicyTx(ctx context.Context, tx pgx.Tx, who actor, approval Approval, remember string) error {
	remember = strings.TrimSpace(strings.ToLower(remember))
	if remember == "" {
		return nil
	}
	if approval.Action != "plugin" || approval.PluginID == "" {
		return errInvalid
	}
	var botID, tool string
	switch remember {
	case "tool":
		botID, tool = approval.BotID, approval.Tool
		if tool == "" {
			return errInvalid
		}
		_, _ = tx.Exec(ctx, `DELETE FROM bot_action_policies WHERE workspace_id=$1 AND mode='allow' AND bot_id=$2 AND action='plugin' AND plugin_id=$3 AND tool=$4`, who.workspace, botID, approval.PluginID, tool)
	case "plugin_bot", "plugin_workspace":
		return errInvalid
	default:
		return errInvalid
	}
	policyID := newID("policy")
	_, err := tx.Exec(ctx, `INSERT INTO bot_action_policies(workspace_id,id,bot_id,action,plugin_id,tool,mode,created_by) VALUES($1,$2,$3,'plugin',$4,$5,'allow',$6)`, who.workspace, policyID, botID, approval.PluginID, tool, who.subject)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'approval.remembered',$3)`, who.workspace, who.subject, policyID)
	return err
}

func (a *application) approvalActionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	actionName := r.PathValue("action")
	if actionName != "approve" && actionName != "deny" {
		apiError(w, errInvalid)
		return
	}
	var in approvalActionInput
	if r.Body != nil {
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
		if err != nil && !errors.Is(err, io.EOF) {
			apiError(w, errInvalid)
			return
		}
	}
	if actionName == "deny" && strings.TrimSpace(in.Remember) != "" {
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
	var taskID, channel, status string
	approval := Approval{ID: r.PathValue("id")}
	e = tx.QueryRow(ctx, `SELECT a.task_id,t.channel_id,a.status,a.bot_id,a.action,a.plugin_id,a.tool,a.fingerprint,a.created_at,a.resolved_at FROM bot_approvals a
JOIN bot_tasks t ON t.id=a.task_id AND t.workspace_id=a.workspace_id
WHERE a.workspace_id=$1 AND a.id=$2 FOR UPDATE`, who.workspace, r.PathValue("id")).Scan(&taskID, &channel, &status, &approval.BotID, &approval.Action, &approval.PluginID, &approval.Tool, &approval.Fingerprint, &approval.CreatedAt, &approval.ResolvedAt)
	if e != nil || status != "pending" {
		apiError(w, errConflict)
		return
	}
	next := "approved"
	if actionName == "deny" {
		next = "denied"
	}
	_, e = tx.Exec(ctx, "UPDATE bot_approvals SET status=$3,resolved_at=now() WHERE workspace_id=$1 AND id=$2", who.workspace, r.PathValue("id"), next)
	if e == nil && actionName == "approve" {
		e = rememberApprovalPolicyTx(ctx, tx, who, approval, in.Remember)
	}
	if e == nil {
		_, e = tx.Exec(ctx, "UPDATE bot_tasks SET status='queued',error_code='',lease_until=NULL,completed_at=NULL,revision=revision+1 WHERE workspace_id=$1 AND id=$2 AND status='awaiting_approval'", who.workspace, taskID)
	}
	if e == nil && actionName == "deny" {
		_, e = tx.Exec(ctx, "UPDATE bot_action_receipts SET status='denied',summary='Ação negada pelo usuário.' WHERE workspace_id=$1 AND task_id=$2 AND approval_id=$3 AND status='approval_required'", who.workspace, taskID, r.PathValue("id"))
	}
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,$3,$4)", who.workspace, who.subject, "approval."+actionName, r.PathValue("id"))
	}
	if e == nil {
		e = emit(ctx, tx, who.workspace, channel, "workspace", map[string]any{"task_id": taskID, "approval_id": r.PathValue("id"), "approval_status": next})
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]string{"status": next, "task_id": taskID, "remembered": strings.TrimSpace(in.Remember)})
}
