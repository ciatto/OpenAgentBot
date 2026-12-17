package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func visionTaskBinding(who actor, t task) mcpbridge.VisionTaskBinding {
	return mcpbridge.VisionTaskBinding{
		Workspace: who.workspace, Subject: who.subject, Session: who.session,
		Task: t.ID, Agent: t.BotID, Channel: t.Channel, Thread: normalizeThreadID(t.ThreadID),
	}
}

// stageLocalBrowserVision is a trusted in-process desktop handoff, not an API
// endpoint. The caller must display and confirm the exact model/question and
// obtain the browser proof and scoped Router bearer through their own approved
// local pairing/OAuth flow. The task and actor come from the authenticated
// host, never from agent JSON. Local operator fallback is not Core identity.
func (a *application) stageLocalBrowserVision(ctx context.Context, who actor, t task, deviceID, pairingToken, worker string, approved mcpbridge.LocalVisionApproval) error {
	if a.cfg.mode != "local" || a.db == nil || a.sessions == nil || who.role != "owner" ||
		who.workspace != t.Workspace || t.ID == "" || t.Depth != 0 || t.Callback ||
		deviceID == "" || pairingToken == "" {
		return errors.New("local vision binding denied")
	}
	// Check the persisted task's sealed session, not a caller-supplied task
	// identity. The task may be queued or running, but consent cannot move to
	// a different agent, thread, task or authenticated session.
	var sealed []byte
	var agent, channel, thread, runner string
	var depth int
	var callback bool
	if err := a.db.pool.QueryRow(ctx, `SELECT session_id,bot_id,channel_id,thread_id,COALESCE(runner_id,''),depth,is_callback FROM bot_tasks WHERE workspace_id=$1 AND id=$2`, who.workspace, t.ID).Scan(&sealed, &agent, &channel, &thread, &runner, &depth, &callback); err != nil {
		return errors.New("local vision binding denied")
	}
	session, err := a.db.open(sealed, who.workspace+":"+t.ID)
	if err != nil || runner != "" || depth != 0 || callback || session != who.session || agent != t.BotID || channel != t.Channel || normalizeThreadID(thread) != normalizeThreadID(t.ThreadID) {
		return errors.New("local vision binding denied")
	}
	pairHash := hashRunnerToken(pairingToken)
	binding := visionTaskBinding(who, t)
	// Reconstruct live authority on registration AND immediately before
	// dispatch, preserving only the pairing token hash in the closure.
	verify := func(callCtx context.Context) error {
		current, err := a.actorForWorkspaceSession(callCtx, binding.Session, binding.Workspace)
		if err != nil || current.subject != binding.Subject || current.role != "owner" {
			return errors.New("local vision authority denied")
		}
		identity, err := verifyHumanToken(callCtx, a.cfg, current.token)
		if err != nil || identity.Subject != binding.Subject {
			return errors.New("local vision Core authority denied")
		}
		var perms json.RawMessage
		if err = a.db.pool.QueryRow(callCtx, `SELECT permissions FROM bot_pairing_invites WHERE workspace_id=$1 AND id=$2 AND kind='extension' AND claimed_at IS NOT NULL AND token_hash=$3`, binding.Workspace, deviceID, pairHash).Scan(&perms); err != nil {
			return errors.New("local vision device authority denied")
		}
		var scopes []string
		if json.Unmarshal(perms, &scopes) != nil {
			return errors.New("local vision device authority denied")
		}
		for _, scope := range scopes {
			if scope == "browser:vision" {
				return nil
			}
		}
		return errors.New("local vision device scope missing")
	}
	return a.boundVision.Stage(ctx, binding, approved, worker, verify)
}
