package main

import (
	"context"
	"strings"
)

func (a *application) revalidateRuntimeV2Action(ctx context.Context, session string, t task, bot Bot) error {
	if _, e := a.sessions.ResolveAccessToken(ctx, session); e != nil {
		return e
	}
	var state string
	if e := a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE id=$1 AND workspace_id=$2 AND revision=$3", t.ID, t.Workspace, t.Revision).Scan(&state); e != nil || state != "running" {
		return context.Canceled
	}
	if e := a.db.pool.QueryRow(ctx, "SELECT status FROM bots WHERE workspace_id=$1 AND id=$2", t.Workspace, bot.ID).Scan(&state); e != nil || state != "active" {
		return context.Canceled
	}
	if strings.HasPrefix(t.Channel, "group_") {
		current, _, err := a.channel(ctx, t.Workspace, t.Channel)
		if err != nil {
			return err
		}
		found := false
		for _, member := range current {
			if member.ID == bot.ID {
				found = true
				break
			}
		}
		if !found {
			return errInvalid
		}
	}

	return nil
}
