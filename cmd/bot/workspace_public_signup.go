package main

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Public signup allocates only a new private workspace, never access to one
// owned by someone else. It is opt-in and only available in cloud production.
func publicCloudSignup(cfg config, value string) bool {
	return cfg.mode == "cloud" && cfg.environment == "production" && value == "true"
}

func (a *application) onboardPublicWorkspace(ctx context.Context, identity humanIdentity) error {
	if _, err := a.resolveMembership(ctx, identity, ""); !errors.Is(err, errWorkspaceAccess) {
		return err
	}
	issuer := strings.TrimRight(a.cfg.coreIssuer, "/")
	email := normalizeEmail(identity.Email)
	if issuer == "" || identity.Issuer != issuer || identity.Subject == "" ||
		identity.ClientID != a.cfg.coreClientID || identity.ClientID == "" ||
		!identity.EmailVerified || email == "" {
		return errWorkspaceAccess
	}
	// Include issuer and client so the personal namespace is stable for this
	// identity but never depends on mutable email or request-supplied tenant IDs.
	key := digest(issuer + "\x00" + identity.ClientID + "\x00" + identity.Subject)
	ws, org := "ws_public_"+key[:36], "personal_"+key
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var existing bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
 SELECT 1 FROM bot_workspace_members m JOIN bot_workspaces w ON w.id=m.workspace_id
 WHERE m.issuer=$1 AND m.subject=$2 AND m.status='active' AND w.status='active'
)`, issuer, identity.Subject).Scan(&existing); err != nil {
		return err
	}
	if existing {
		return tx.Commit(ctx)
	}
	var inserted string
	err = tx.QueryRow(ctx, `
INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject)
VALUES($1,$2,$3,$4)
ON CONFLICT DO NOTHING
RETURNING id`, ws, org, identity.ClientID, identity.Subject).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		// A concurrent login may have provisioned this identity. Never attach
		// membership to an existing row or reactivate a suspended workspace.
		var valid bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (
 SELECT 1 FROM bot_workspaces w JOIN bot_workspace_members m ON m.workspace_id=w.id
 WHERE w.id=$1 AND w.organization_id=$2 AND w.application_id=$3
   AND w.owner_subject=$4 AND w.status='active'
   AND m.issuer=$5 AND m.subject=$4 AND m.role='owner' AND m.status='active'
)`, ws, org, identity.ClientID, identity.Subject, issuer).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return errWorkspaceAccess
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	memberID := newID("mem")
	name := []rune(identity.DisplayName)
	if len(name) > 160 {
		name = name[:160]
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,status,email,display_name,added_by)
VALUES($1,$2,$3,$4,'owner','active',$5,$6,$4)`,
		inserted, memberID, issuer, identity.Subject, email, string(name)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id)
VALUES($1,$2,'workspace.public_signup',$1)`, inserted, identity.Subject); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
