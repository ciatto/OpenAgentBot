package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Revalidate local expiry/revocation without acquiring a second pool connection.
// Core token validation/refresh must happen before opening the transaction.
func lockLiveSessionTx(ctx context.Context, tx pgx.Tx, session string) error {
	var alive bool
	err := tx.QueryRow(ctx, "SELECT expires_at>now() FROM bot_sessions WHERE key=$1 FOR SHARE", sessionKey(session)).Scan(&alive)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !alive) {
		return errActionDenied
	}
	return err
}
