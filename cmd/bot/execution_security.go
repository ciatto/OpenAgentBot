package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var approvalSecretHeader = regexp.MustCompile(`(?im)(authorization|cookie|set-cookie|x-api-key|api-key)\s*:\s*[^\r\n]+`)
var approvalBearer = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)

func sensitiveApprovalKey(key string) bool {
	key = strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(key))
	return strings.Contains(key, "secret") || strings.Contains(key, "password") || strings.Contains(key, "token") || strings.Contains(key, "apikey") || key == "authorization" || key == "cookie" || key == "setcookie" || key == "credential" || key == "credentials" || key == "ticket" || key == "privatekey"
}

// The fingerprint always binds the original request. Only the review projection
// is redacted; destinations, verbs and non-secret arguments remain unchanged.
func redactApprovalRequest(raw json.RawMessage) (json.RawMessage, bool) {
	var v any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&v) != nil {
		return json.RawMessage(`null`), false
	}
	redacted := false
	var walk func(any) any
	walk = func(value any) any {
		switch value := value.(type) {
		case map[string]any:
			for key, child := range value {
				if sensitiveApprovalKey(key) && child != nil && child != "" {
					value[key], redacted = "[REDACTED]", true
				} else {
					value[key] = walk(child)
				}
			}
		case []any:
			for i := range value {
				value[i] = walk(value[i])
			}
		case string:
			clean := approvalSecretHeader.ReplaceAllString(value, "$1: [REDACTED]")
			clean = approvalBearer.ReplaceAllString(clean, "Bearer [REDACTED]")
			if clean != value {
				redacted = true
				value = clean
			}
			if u, err := url.Parse(value); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
				changed := false
				if u.User != nil {
					u.User = url.User("REDACTED")
					changed = true
				}
				query := u.Query()
				for key := range query {
					if sensitiveApprovalKey(key) {
						query.Set(key, "[REDACTED]")
						changed = true
					}
				}
				if changed {
					u.RawQuery = query.Encode()
					redacted = true
					return u.String()
				}
			}
			return value
		}
		return value
	}
	clean, err := json.Marshal(walk(v))
	if err != nil {
		return json.RawMessage(`null`), false
	}
	return clean, redacted
}

func (a *application) pluginActionIsReadOnly(ctx context.Context, workspace string, act action) (bool, error) {
	// Native tools never mutate an external system.
	if act.Action == "plugin" && act.PluginID == builtinPluginID && isBuiltinTool(act.Tool) {
		return true, nil
	}
	if act.Action != "plugin" || (!canonicalOpsReadTool(act.Tool) && !pluginCallIsReadOnlyByArguments(act)) {
		return false, nil
	}
	var endpoint string
	var tools json.RawMessage
	if err := a.db.pool.QueryRow(ctx, "SELECT endpoint,tools FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true", workspace, act.PluginID).Scan(&endpoint, &tools); err != nil {
		return false, err
	}
	if !canonicalCiattoOpsEndpoint(endpoint) {
		return false, nil
	}
	// Preserve the existing argument-bound Sendbot GET/HEAD contract. The
	// executor independently rejects tools absent from the live catalog.
	if pluginCallIsReadOnlyByArguments(act) {
		return true, nil
	}
	var catalog []PluginTool
	if json.Unmarshal(tools, &catalog) != nil {
		return false, errInvalid
	}
	for _, tool := range catalog {
		if tool.Name == act.Tool {
			return true, nil
		}
	}
	return false, nil
}

// Reserve durable intent before contacting a write-capable tool. A crashed
// process leaves executing in the ledger, which blocks automatic replay.
func (a *application) reservePluginIntent(ctx context.Context, t task, botID string, step int, act action, approvalID string) (string, error) {
	identity, _ := json.Marshal(a.routerReceiptIdentity(ctx, t.Workspace, act))
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var active bool
	var chain string
	if err = tx.QueryRow(ctx, "SELECT status='running' AND revision=$3 AND lease_until>now() AND bot_id=$4, COALESCE(NULLIF(root_id,''),id) FROM bot_tasks WHERE workspace_id=$1 AND id=$2 FOR UPDATE", t.Workspace, t.ID, t.Revision, botID).Scan(&active, &chain); err != nil {
		return "", err
	}
	if !active {
		return "", errConflict
	}
	fingerprint := actionRequestHash(act)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", t.Workspace+":"+chain+":plugin-write"); err != nil {
		return "", err
	}
	var occupied bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bot_action_receipts r JOIN bot_tasks parent ON parent.workspace_id=r.workspace_id AND parent.id=r.task_id WHERE r.workspace_id=$1 AND COALESCE(NULLIF(parent.root_id,''),parent.id)=$2 AND ((r.request_hash IN ($3,$4) AND r.status='succeeded') OR (r.action='plugin' AND r.status IN ('executing','unknown','failed'))))", t.Workspace, chain, fingerprint, actionLegacyRequestHash(act)).Scan(&occupied); err != nil {
		return "", err
	}
	if occupied {
		return "", errExternalOutcomeUnknown
	}
	id := newID("receipt")
	_, err = tx.Exec(ctx, `INSERT INTO bot_action_receipts(workspace_id,id,task_id,bot_id,step,action,plugin_id,tool,status,summary,request_hash,approval_id,evidence)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,'executing','Intenção persistida antes da chamada externa.',$9,$10,$11)`, t.Workspace, id, t.ID, botID, step, act.Action, act.PluginID, act.Tool, fingerprint, approvalID, identity)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (a *application) finishPluginIntent(ctx context.Context, t task, id, status, summary string, duration time.Duration) error {
	summary = truncateUTF8Prefix(summary, 1600)
	evidence, _ := json.Marshal(map[string]any{"status": status, "summary": summary})
	tag, err := a.db.pool.Exec(ctx, "UPDATE bot_action_receipts SET status=$4,summary=$5,duration_ms=$6,evidence=COALESCE(evidence,'{}'::jsonb)||$7::jsonb WHERE workspace_id=$1 AND task_id=$2 AND id=$3 AND status='executing'", t.Workspace, t.ID, id, status, summary, duration.Milliseconds(), evidence)
	if err == nil && tag.RowsAffected() != 1 {
		return errConflict
	}
	return err
}

func formatApprovalPreview(raw json.RawMessage) string {
	var pretty bytes.Buffer
	if json.Indent(&pretty, raw, "", "  ") != nil {
		return ""
	}
	return pretty.String()
}
