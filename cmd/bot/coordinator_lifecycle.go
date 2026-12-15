package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Archive state uses the same immutable revision metadata as personalities
// and group hierarchy. Runtime tables and message/history identifiers stay
// intact; ordinary saves cannot revive an archived revision.
func validateLiveGroupMembersTx(ctx context.Context, tx pgx.Tx, ws string, members []string) error {
	var count int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM bots b LEFT JOIN bot_revisions r
ON r.workspace_id=b.workspace_id AND r.resource_id=b.id AND r.revision=b.revision AND r.kind='bot'
WHERE b.workspace_id=$1 AND b.id=ANY($2::text[]) AND COALESCE(r.snapshot->>'archived','false')='false'`, ws, members).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(members) || count == 0 {
		return errInvalid
	}
	return nil
}

func groupHasLiveChildrenTx(ctx context.Context, tx pgx.Tx, ws, id string) (bool, error) {
	var found bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bot_groups g JOIN bot_revisions r
ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group'
WHERE g.workspace_id=$1 AND r.snapshot->>'parent_id'=$2 AND COALESCE(r.snapshot->>'archived','false')='false')`, ws, id).Scan(&found)
	return found, err
}

func saveLifecycleRevisionTx(ctx context.Context, tx pgx.Tx, who actor, kind, id, operation string, revision int64, snapshot any) error {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,$4,$5)`, who.workspace, id, revision, kind, raw); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,$3,$4,$5)`, who.workspace, who.subject, kind+"."+operation, id, revision)
	return err
}

func saveLifecycleGroupTx(ctx context.Context, tx pgx.Tx, who actor, g Group, operation string) error {
	members, _ := json.Marshal(g.Members)
	tag, err := tx.Exec(ctx, `UPDATE bot_groups SET members=$3,revision=$4 WHERE workspace_id=$1 AND id=$2 AND revision=$5`, who.workspace, g.ID, members, g.Revision+1, g.Revision)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errConflict
	}
	g.Revision++
	return saveLifecycleRevisionTx(ctx, tx, who, "group", g.ID, operation, g.Revision, g)
}

func cancelRetiredWorkTx(ctx context.Context, tx pgx.Tx, ws, bot, channel string) (int64, error) {
	tag, err := tx.Exec(ctx, `WITH RECURSIVE retired(id) AS (
SELECT id FROM bot_tasks WHERE workspace_id=$1 AND (($2<>'' AND bot_id=$2) OR ($3<>'' AND channel_id=$3))
UNION SELECT child.id FROM bot_tasks child JOIN retired parent ON child.workspace_id=$1
AND (starts_with(child.request_key,parent.id||':delegate:') OR starts_with(child.request_key,parent.id||':result:') OR starts_with(child.request_key,parent.id||':failure:'))
), cancelled AS (
UPDATE bot_tasks SET status='cancelled',revision=revision+1,completed_at=now(),lease_until=NULL
WHERE workspace_id=$1 AND id IN (SELECT id FROM retired) AND status IN ('queued','running','awaiting_approval') RETURNING id
), approvals AS (
UPDATE bot_approvals SET status='denied',resolved_at=now() WHERE workspace_id=$1 AND task_id IN (SELECT id FROM cancelled) AND status='pending'
) UPDATE bot_messages SET status='error' WHERE workspace_id=$1 AND task_id IN (SELECT id FROM cancelled) AND status='streaming'`, ws, bot, channel)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (a *application) coordinatorResourceLifecycle(ctx context.Context, t task, act action) (any, error) {
	if envOr("CIATTO_BOT_RESOURCE_LIFECYCLE_ENABLED", "true") != "true" {
		return nil, errors.New("alterações de exclusão/restauração estão temporariamente desativadas; leitura e histórico permanecem disponíveis")
	}
	owner, err := a.coordinatorOwner(ctx, t)
	if err != nil {
		return nil, err
	}
	if act.ExpectedRevision < 1 || strings.TrimSpace(act.Target) == "" {
		return nil, errInvalid
	}
	if (act.Action == "delete_bot" || act.Action == "restore_bot") && (act.Target == "self" || act.Target == "ciatto" || act.Target == "@ciatto") {
		return nil, errors.New("o coordenador não pode excluir ou restaurar a si mesmo")
	}
	restore := act.Action == "restore_bot" || act.Action == "restore_group"
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", t.Workspace); err != nil {
		return nil, err
	}
	if err = a.checkCoordinatorOwnerTx(ctx, tx, owner, t); err != nil {
		return nil, err
	}
	groups, err := a.groupsByArchived(ctx, t.Workspace, false)
	if err != nil {
		return nil, err
	}
	operation := "archived"
	if restore {
		operation = "restored"
	}
	result := map[string]any{"status": operation, "history_preserved": true, "recoverable": true, "permissions_restored": false, "schedules_resumed": false}
	if act.Action == "delete_bot" || act.Action == "restore_bot" {
		bots, loadErr := a.botsByArchived(ctx, t.Workspace, restore)
		if loadErr != nil {
			return nil, loadErr
		}
		bot, resolveErr := resolveBotTargetV2(act.Target, bots, "ciatto")
		if resolveErr != nil {
			return nil, errInvalid
		}
		if bot.ID == "ciatto" || bot.ID == t.BotID {
			return nil, errors.New("o coordenador não pode excluir a si mesmo")
		}
		if bot.Revision != act.ExpectedRevision {
			return nil, errConflict
		}
		if restore {
			live, loadErr := a.bots(ctx, t.Workspace)
			if loadErr != nil {
				return nil, loadErr
			}
			if len(live) >= maxBotsPerWorkspace {
				return nil, errTeamCapacity
			}
		} else {
			if _, err = cancelRetiredWorkTx(ctx, tx, t.Workspace, bot.ID, ""); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `UPDATE bot_schedules SET status='archived',revision=revision+1,next_run_at=NULL WHERE workspace_id=$1 AND bot_id=$2 AND status<>'archived'`, t.Workspace, bot.ID); err != nil {
				return nil, err
			}
			if _, err = tx.Exec(ctx, `WITH revoked AS (UPDATE bot_plugins SET grants=grants-$2 WHERE workspace_id=$1 AND grants ? $2 RETURNING id)
INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) SELECT $1,$3,'plugin.permissions.revoked',id FROM revoked`, t.Workspace, bot.ID, owner.subject); err != nil {
				return nil, err
			}
			for _, group := range groups {
				remaining := []string{}
				for _, member := range group.Members {
					if member != bot.ID {
						remaining = append(remaining, member)
					}
				}
				if len(remaining) == len(group.Members) {
					continue
				}
				groupOperation := "saved"
				if len(remaining) == 0 {
					children, childErr := groupHasLiveChildrenTx(ctx, tx, t.Workspace, group.ID)
					if childErr != nil {
						return nil, childErr
					}
					if children {
						return nil, errors.New("reorganize os membros do setor antes de excluir seu último bot; há equipes vinculadas")
					}
					group.Archived, groupOperation = true, "archived"
					if _, err = cancelRetiredWorkTx(ctx, tx, t.Workspace, "", group.ID); err != nil {
						return nil, err
					}
				} else {
					group.Members = remaining
				}
				if err = saveLifecycleGroupTx(ctx, tx, owner, group, groupOperation); err != nil {
					return nil, err
				}
			}
		}
		bot.Status, bot.Archived = "paused", !restore
		bot.Revision++
		if _, err = tx.Exec(ctx, `UPDATE bots SET status='paused',revision=$3,updated_at=now() WHERE workspace_id=$1 AND id=$2`, t.Workspace, bot.ID, bot.Revision); err != nil {
			return nil, err
		}
		if err = saveLifecycleRevisionTx(ctx, tx, owner, "bot", bot.ID, operation, bot.Revision, bot); err != nil {
			return nil, err
		}
		result["bot_id"], result["revision"], result["bot_status"] = bot.ID, bot.Revision, bot.Status
	} else {
		if act.Action != "delete_group" && act.Action != "restore_group" {
			return nil, errInvalid
		}
		if restore {
			groups, err = a.groupsByArchived(ctx, t.Workspace, true)
			if err != nil {
				return nil, err
			}
		}
		var group Group
		for _, candidate := range groups {
			if candidate.ID == act.Target {
				group = candidate
			}
		}
		if group.ID == "" {
			return nil, errInvalid
		}
		if group.Revision != act.ExpectedRevision {
			return nil, errConflict
		}
		if restore {
			if err = validateLiveGroupMembersTx(ctx, tx, t.Workspace, group.Members); err != nil {
				return nil, err
			}
			if group.ParentID != nil && *group.ParentID != "" {
				var validParent bool
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bot_groups g JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND g.id=$2 AND r.snapshot->>'kind'='sector' AND COALESCE(r.snapshot->>'archived','false')='false')`, t.Workspace, *group.ParentID).Scan(&validParent); err != nil || !validParent {
					return nil, errInvalid
				}
			}
		} else {
			children, childErr := groupHasLiveChildrenTx(ctx, tx, t.Workspace, group.ID)
			if childErr != nil {
				return nil, childErr
			}
			if children {
				return nil, errors.New("reorganize ou exclua as equipes vinculadas antes de excluir o setor")
			}
			if _, err = cancelRetiredWorkTx(ctx, tx, t.Workspace, "", group.ID); err != nil {
				return nil, err
			}
		}
		group.Archived = !restore
		if err = saveLifecycleGroupTx(ctx, tx, owner, group, operation); err != nil {
			return nil, err
		}
		result["group_id"], result["revision"] = group.ID, group.Revision+1
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

func (a *application) inspectArchivedResources(ctx context.Context, t task, offset int) (any, error) {
	if _, err := a.coordinatorOwner(ctx, t); err != nil {
		return nil, err
	}
	bots, err := a.botsByArchived(ctx, t.Workspace, true)
	if err != nil {
		return nil, err
	}
	groups, err := a.groupsByArchived(ctx, t.Workspace, true)
	if err != nil {
		return nil, err
	}
	if offset < 0 || offset > max(len(bots), len(groups)) {
		return nil, errInvalid
	}
	end := min(offset+10, max(len(bots), len(groups)))
	botRows, groupRows := []map[string]any{}, []map[string]any{}
	for _, b := range bots[min(offset, len(bots)):min(end, len(bots))] {
		botRows = append(botRows, map[string]any{"id": b.ID, "name": b.Name, "nickname": b.Nickname, "revision": b.Revision})
	}
	for _, g := range groups[min(offset, len(groups)):min(end, len(groups))] {
		groupRows = append(groupRows, map[string]any{"id": g.ID, "name": g.Name, "kind": g.Kind, "revision": g.Revision})
	}
	return map[string]any{"source": "workspace_database", "counts": map[string]int{"bots": len(bots), "groups": len(groups)}, "bots": botRows, "groups": groupRows, "next_offset": end, "has_more": end < max(len(bots), len(groups)), "recovery": "restore_bot ou restore_group com id e expected_revision; bot retorna pausado, sem reativar ferramentas ou rotinas"}, nil
}
