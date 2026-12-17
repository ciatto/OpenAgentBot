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
	var agent, channel, thread, runner, organization string
	var depth int
	var callback bool
	if err := a.db.pool.QueryRow(ctx, `SELECT t.session_id,t.bot_id,t.channel_id,t.thread_id,COALESCE(t.runner_id,''),t.depth,t.is_callback,w.organization_id FROM bot_tasks t JOIN bot_workspaces w ON w.id=t.workspace_id WHERE t.workspace_id=$1 AND t.id=$2 AND w.status='active'`, who.workspace, t.ID).Scan(&sealed, &agent, &channel, &thread, &runner, &depth, &callback, &organization); err != nil {
		return errors.New("local vision binding denied")
	}
	session, err := a.db.open(sealed, who.workspace+":"+t.ID)
	if err != nil || organization == "" || organization == "local_org" || runner != "" || depth != 0 || callback || session != who.session || agent != t.BotID || channel != t.Channel || normalizeThreadID(thread) != normalizeThreadID(t.ThreadID) {
		return errors.New("local vision binding denied")
	}
	// Never trust identity restrictions supplied by the caller.
	approved.Subject = who.subject
	approved.Organization = organization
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
		var currentOrganization string
		if err = a.db.pool.QueryRow(callCtx, `SELECT organization_id FROM bot_workspaces WHERE id=$1 AND status='active'`, binding.Workspace).Scan(&currentOrganization); err != nil || currentOrganization != organization {
			return errors.New("local vision organization denied")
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
	// OAuth is independent of capture approval. Only the exact authenticated
	// session may consume the short-lived resource grant; never trust a caller bearer.
	if approved.RouterBearer != "" {
		return errors.New("caller supplied Router bearer denied")
	}
	bearer, expires, err := a.visionOAuth.Take(mcpbridge.VisionOAuthOwner{Workspace: who.workspace, Subject: who.subject, Session: who.session, Organization: organization})
	if err != nil {
		return errors.New("Router OAuth authorization required")
	}
	approved.RouterBearer = bearer
	if approved.ExpiresAt.After(expires) {
		approved.ExpiresAt = expires
	}
	return a.boundVision.Stage(ctx, binding, approved, worker, verify)
}
