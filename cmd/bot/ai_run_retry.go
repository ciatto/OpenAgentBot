package main

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// No provider call is repeated here. Only the idempotent audit INSERT uses
// exactly the same observation ID across bounded retries.
func retryAIRunTelemetryWrite(ctx context.Context, observationID string, write func(context.Context, string) error) (int, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return attempt - 1, err
		}
		err := write(ctx, observationID)
		if err == nil {
			return attempt, nil
		}
		if attempt == 3 || !transientAIRunTelemetryError(err) {
			return attempt, err
		}
		pause := time.Duration(attempt) * 25 * time.Millisecond
		select {
		case <-ctx.Done():
			return attempt, ctx.Err()
		case <-time.After(pause):
		}
	}
	return 0, errors.New("telemetry retry unreachable")
}

func transientAIRunTelemetryError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40001", "40P01", "55P03", "08000", "08003", "08006", "57P01", "57P02", "57P03":
			return true
		}
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var networkErr net.Error
	return errors.As(err, &networkErr)
}

// Driver error text or connection strings can include credentials and SQL.
// Only five-digit SQLSTATE and a coarse error class are logged.
func aiRunTelemetryErrorClass(err error) (category, sqlstate string) {
	if err == nil {
		return "ok", ""
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled", ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline", ""
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if len(pgErr.Code) == 5 {
			return "postgresql", pgErr.Code
		}
		return "postgresql", "unknown"
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return "network", ""
	}
	return "unknown", ""
}
