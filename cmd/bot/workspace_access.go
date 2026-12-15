package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Workspace tenancy (1.10.0). A Ciatto Account login proves WHO the human is;
// it never creates or grants a workspace. Access exists only through an active
// bot_workspace_members row, created by migration for the preserved owner or
// by an owner's email invite that the invitee accepts with a Core-verified
// email. Every request and every background task re-checks membership, so a
// revocation takes effect immediately and a fresh Ciatto Account sees nothing.

type workspaceMembership struct {
	Workspace string
	MemberID  string
	Role      string
}

// resolveMembership returns the caller's active membership. preferred limits
// the lookup to one workspace (background tasks, explicit selection); an
// empty preferred value selects the caller's owned workspace first.
func (a *application) resolveMembership(ctx context.Context, id humanIdentity, preferred string) (workspaceMembership, error) {
	if id.Subject == "" || id.Issuer == "" {
		return workspaceMembership{}, errWorkspaceAccess
	}
	m, err := a.activeMembership(ctx, id, preferred)
	if err == nil {
		a.refreshMemberProfile(ctx, id, m)
		return m, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return workspaceMembership{}, err
	}
	if preferred == "" && id.EmailVerified {
		if m, err = a.acceptPendingInvite(ctx, id); err == nil {
			return m, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return workspaceMembership{}, err
		}
	}
	return workspaceMembership{}, errWorkspaceAccess
}

func (a *application) activeMembership(ctx context.Context, id humanIdentity, preferred string) (workspaceMembership, error) {
	var m workspaceMembership
	err := a.db.pool.QueryRow(ctx, `
SELECT m.workspace_id,m.id,m.role
FROM bot_workspace_members m
JOIN bot_workspaces w ON w.id=m.workspace_id
WHERE m.issuer=$1 AND m.subject=$2 AND m.status='active' AND w.status='active'
  AND ($3='' OR m.workspace_id=$3)
ORDER BY (m.role='owner') DESC, m.created_at, m.workspace_id
LIMIT 1`, id.Issuer, id.Subject, preferred).Scan(&m.Workspace, &m.MemberID, &m.Role)
	return m, err
}

// stillMember is the cheap per-heartbeat recheck for long-lived streams; the
// Core identity was verified when the stream was authorized.
func (a *application) stillMember(ctx context.Context, who actor) bool {
	_, err := a.activeMembership(ctx, humanIdentity{Issuer: strings.TrimRight(a.cfg.coreIssuer, "/"), Subject: who.subject}, who.workspace)
	return err == nil
}

// Display metadata only; authorization never reads email or name.
func (a *application) refreshMemberProfile(ctx context.Context, id humanIdentity, m workspaceMembership) {
	email := ""
	if id.EmailVerified {
		email = id.Email
	}
	name := id.DisplayName
	if len(name) > 160 {
		name = name[:160]
	}
	_, _ = a.db.pool.Exec(ctx, `UPDATE bot_workspace_members SET email=CASE WHEN $3<>'' THEN $3 ELSE email END,display_name=$4,updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND (email IS DISTINCT FROM CASE WHEN $3<>'' THEN $3 ELSE email END OR display_name IS DISTINCT FROM $4)`, m.Workspace, m.MemberID, email, name)
}

func (a *application) acceptPendingInvite(ctx context.Context, id humanIdentity) (workspaceMembership, error) {
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return workspaceMembership{}, err
	}
	defer tx.Rollback(ctx)
	var ws, inviteID, role, invitedBy string
	err = tx.QueryRow(ctx, `
SELECT i.workspace_id,i.id,i.role,i.invited_by
FROM bot_workspace_invites i
JOIN bot_workspaces w ON w.id=i.workspace_id
WHERE i.email=$1 AND i.status='pending' AND i.expires_at>now() AND w.status='active'
ORDER BY i.created_at
LIMIT 1
FOR UPDATE OF i`, id.Email).Scan(&ws, &inviteID, &role, &invitedBy)
	if err != nil {
		return workspaceMembership{}, err
	}
	memberID := newID("mem")
	name := id.DisplayName
	if len(name) > 160 {
		name = name[:160]
	}
	// A previously revoked member is re-activated only by a new owner invite.
	if err = tx.QueryRow(ctx, `
INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,status,email,display_name,added_by)
VALUES($1,$2,$3,$4,$5,'active',$6,$7,$8)
ON CONFLICT(workspace_id,issuer,subject) DO UPDATE
SET status='active',revoked_at=NULL,email=EXCLUDED.email,display_name=EXCLUDED.display_name,
    role=CASE WHEN bot_workspace_members.role='owner' THEN 'owner' ELSE EXCLUDED.role END,
    added_by=EXCLUDED.added_by,updated_at=now()
RETURNING id,role`, ws, memberID, id.Issuer, id.Subject, role, id.Email, name, invitedBy).Scan(&memberID, &role); err != nil {
		return workspaceMembership{}, err
	}
	if _, err = tx.Exec(ctx, "UPDATE bot_workspace_invites SET status='accepted',accepted_subject=$3,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND status='pending'", ws, inviteID, id.Subject); err != nil {
		return workspaceMembership{}, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.invite_accepted',$3)", ws, id.Subject, memberID); err != nil {
		return workspaceMembership{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return workspaceMembership{}, err
	}
	return workspaceMembership{Workspace: ws, MemberID: memberID, Role: role}, nil
}

func (a *application) owner(fn func(http.ResponseWriter, *http.Request, actor)) func(http.ResponseWriter, *http.Request, actor) {
	return func(w http.ResponseWriter, r *http.Request, who actor) {
		if who.role != "owner" {
			writeError(w, http.StatusForbidden, "WORKSPACE_OWNER_REQUIRED", "Somente o dono do workspace pode fazer esta alteração.")
			return
		}
		fn(w, r, who)
	}
}

type workspaceMemberView struct {
	ID          string    `json:"id"`
	DisplayName string    `json:"display_name"`
	Email       string    `json:"email"`
	Role        string    `json:"role"`
	Status      string    `json:"status"`
	You         bool      `json:"you"`
	CreatedAt   time.Time `json:"created_at"`
}

type workspaceInviteView struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

func (a *application) membersHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `SELECT id,display_name,email,role,status,subject=$2,created_at FROM bot_workspace_members
WHERE workspace_id=$1 AND status='active' ORDER BY (role='owner') DESC,created_at`, who.workspace, who.subject)
	if err != nil {
		apiError(w, err)
		return
	}
	members := []workspaceMemberView{}
	for rows.Next() {
		var m workspaceMemberView
		if err = rows.Scan(&m.ID, &m.DisplayName, &m.Email, &m.Role, &m.Status, &m.You, &m.CreatedAt); err != nil {
			rows.Close()
			apiError(w, err)
			return
		}
		members = append(members, m)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		apiError(w, err)
		return
	}
	invites := []workspaceInviteView{}
	if who.role == "owner" {
		rows, err = a.db.pool.Query(r.Context(), `SELECT id,email,role,status,expires_at,created_at FROM bot_workspace_invites
WHERE workspace_id=$1 AND status='pending' AND expires_at>now() ORDER BY created_at DESC LIMIT 100`, who.workspace)
		if err != nil {
			apiError(w, err)
			return
		}
		for rows.Next() {
			var i workspaceInviteView
			if err = rows.Scan(&i.ID, &i.Email, &i.Role, &i.Status, &i.ExpiresAt, &i.CreatedAt); err != nil {
				rows.Close()
				apiError(w, err)
				return
			}
			invites = append(invites, i)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			apiError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"role": who.role, "members": members, "invites": invites})
}

func (a *application) createInviteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Email string `json:"email"`
	}
	if readBody(w, r, &in) != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", errInvalid.Error())
		return
	}
	email := normalizeEmail(in.Email)
	if email == "" {
		writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Informe um e-mail válido da Ciatto Account.")
		return
	}
	tx, err := a.db.pool.Begin(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", who.workspace+":members"); err != nil {
		apiError(w, err)
		return
	}
	var already bool
	if err = tx.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM bot_workspace_members WHERE workspace_id=$1 AND status='active' AND email=$2)", who.workspace, email).Scan(&already); err != nil {
		apiError(w, err)
		return
	}
	if already {
		writeError(w, http.StatusConflict, "ALREADY_MEMBER", "Esta conta já participa do workspace.")
		return
	}
	var pending int
	if err = tx.QueryRow(r.Context(), "SELECT count(*) FROM bot_workspace_invites WHERE workspace_id=$1 AND status='pending' AND expires_at>now()", who.workspace).Scan(&pending); err != nil {
		apiError(w, err)
		return
	}
	if pending >= 50 {
		writeError(w, http.StatusTooManyRequests, "INVITE_LIMIT", "Limite de convites pendentes atingido.")
		return
	}
	// Expired invites stop blocking a new one for the same email.
	if _, err = tx.Exec(r.Context(), "UPDATE bot_workspace_invites SET status='revoked',updated_at=now() WHERE workspace_id=$1 AND email=$2 AND status='pending' AND expires_at<=now()", who.workspace, email); err != nil {
		apiError(w, err)
		return
	}
	invite := workspaceInviteView{ID: newID("inv"), Email: email, Role: "member", Status: "pending"}
	err = tx.QueryRow(r.Context(), `INSERT INTO bot_workspace_invites(workspace_id,id,email,role,invited_by,expires_at)
VALUES($1,$2,$3,'member',$4,now()+interval '7 days')
ON CONFLICT(workspace_id,email) WHERE status='pending' DO UPDATE SET expires_at=EXCLUDED.expires_at,updated_at=now()
RETURNING id,expires_at,created_at`, who.workspace, invite.ID, email, who.subject).Scan(&invite.ID, &invite.ExpiresAt, &invite.CreatedAt)
	if err != nil {
		apiError(w, err)
		return
	}
	if _, err = tx.Exec(r.Context(), "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.invite_created',$3)", who.workspace, who.subject, invite.ID); err != nil {
		apiError(w, err)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invite)
}

func (a *application) revokeInviteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	tag, err := a.db.pool.Exec(r.Context(), "UPDATE bot_workspace_invites SET status='revoked',updated_at=now() WHERE workspace_id=$1 AND id=$2 AND status='pending'", who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Convite não encontrado.")
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.invite_revoked',$3)", who.workspace, who.subject, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *application) revokeMemberHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	// Owners cannot be revoked through the API (and the database forbids a
	// revoked owner), so a workspace can never be locked out of its owner.
	tag, err := a.db.pool.Exec(r.Context(), "UPDATE bot_workspace_members SET status='revoked',revoked_at=now(),updated_at=now() WHERE workspace_id=$1 AND id=$2 AND status='active' AND role<>'owner'", who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Membro não encontrado ou não pode ser removido.")
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'workspace.member_revoked',$3)", who.workspace, who.subject, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
