package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

var githubDeliveryIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{12,100}$`)

// One signed webhook can be consumed even when execution is interrupted or
// never started. No automatic retry once a claim was durable.
type githubWebhookDelivery struct {
	DeliveryID    string
	PayloadSHA256 string
	Event         string
	RunID         string
	Status        string
}

// Claim by BOTH GitHub's delivery ID and exact signed event bytes. The latter
// rejects replays that change the UNSIGNED X-GitHub-Delivery header.
func (a *application) claimGithubWebhookDelivery(ctx context.Context, ws, wfID, deliveryID, event string, body []byte) (githubWebhookDelivery, bool, error) {
	if !githubDeliveryIDPattern.MatchString(deliveryID) || len(body) == 0 {
		return githubWebhookDelivery{}, false, errors.New("GITHUB_DELIVERY_ID_REQUIRED")
	}
	sha := sha256.Sum256(body)
	hash := hex.EncodeToString(sha[:])
	tag, err := a.db.pool.Exec(ctx, `
INSERT INTO bot_github_deliveries(workspace_id,workflow_id,delivery_id,event,payload_sha256)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT DO NOTHING`, ws, wfID, deliveryID, event, hash)
	if err != nil {
		return githubWebhookDelivery{}, false, err
	}
	initial := githubWebhookDelivery{DeliveryID: deliveryID, Event: event, PayloadSHA256: hash, Status: "claimed"}
	if tag.RowsAffected() == 1 {
		return initial, false, nil
	}
	var prior githubWebhookDelivery
	err = a.db.pool.QueryRow(ctx, `
SELECT delivery_id,event,payload_sha256,run_id,status FROM bot_github_deliveries
WHERE workspace_id=$1 AND workflow_id=$2
AND (delivery_id=$3 OR payload_sha256=$4)
ORDER BY (delivery_id=$3) DESC LIMIT 1`, ws, wfID, deliveryID, hash).
		Scan(&prior.DeliveryID, &prior.Event, &prior.PayloadSHA256, &prior.RunID, &prior.Status)
	if err != nil {
		return githubWebhookDelivery{}, false, err
	}
	if prior.PayloadSHA256 != hash || prior.Event != event {
		return githubWebhookDelivery{}, false, errors.New("GITHUB_DELIVERY_CONFLICT")
	}
	return prior, true, nil
}

func (a *application) finalizeGithubWebhookDelivery(ctx context.Context, ws, wfID, deliveryID, runID, status string) error {
	switch status {
	case "succeeded", "failed", "awaiting_approval", "paused":
	default:
		status = "failed"
	}
	tag, err := a.db.pool.Exec(ctx, `
UPDATE bot_github_deliveries SET status='recorded',run_id=$4,run_status=$5,updated_at=now()
WHERE workspace_id=$1 AND workflow_id=$2 AND delivery_id=$3 AND status='claimed'`, ws, wfID, deliveryID, runID, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("GITHUB_DELIVERY_FINALIZE_CONFLICT")
	}
	return nil
}

func validGithubDeliveryID(raw string) bool {
	return githubDeliveryIDPattern.MatchString(strings.TrimSpace(raw)) && raw == strings.TrimSpace(raw)
}

func claimRunStatus(ctx context.Context, a *application, ws, wfID, runID string) string {
	if runID == "" {
		return ""
	}
	var status string
	_ = a.db.pool.QueryRow(ctx, "SELECT status FROM bot_workflow_runs WHERE workspace_id=$1 AND workflow_id=$2 AND id=$3", ws, wfID, runID).Scan(&status)
	return status
}
