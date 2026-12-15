package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

// An old unknown receipt from an authorized read is not evidence of a
// mutation. Retry remains strictly bounded. A write with the same uncertain
// outcome is still blocked, as is any currently executing attempt.
func TestCanonicalUnknownReadRetriedWithoutReplayingWrites(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	catalog := `[{"name":"ops.invoke_read","inputSchema":{"type":"object"}},{"name":"ops.invoke","inputSchema":{"type":"object"}},{"name":"github.get_tree","inputSchema":{"type":"object"}},{"name":"github.create_branch","inputSchema":{"type":"object"}}]`
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_plugins SET endpoint='https://ops.ciatto.app/mcp',tools=$3::jsonb WHERE workspace_id=$1 AND id=$2", f.ws, plugin, catalog); err != nil {
		t.Fatal(err)
	}
	read := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke_read", Arguments: json.RawMessage(`{"tool":"github.get_tree","arguments":{"repo":"private-repo-sentinel","token":"secret-sentinel"}}`)}
	if safe, err := f.a.pluginActionIsReadOnly(ctx, f.ws, read); err != nil || !safe {
		t.Fatalf("canonical read classification: %t %v", safe, err)
	}
	if err := f.a.recordActionReceipt(ctx, tk, "ciatto", 0, read, "unknown", "old read timed out", 0, ""); err != nil {
		t.Fatal(err)
	}
	if state, err := f.a.actionReplayGuard(ctx, tk, read); err != nil || state != "allow" {
		t.Fatalf("authorized unknown read must be retryable once, got %q %v", state, err)
	}
	if failures, err := f.a.toolFailureCount(ctx, tk); err != nil || failures != 1 {
		t.Fatalf("unknown read escaped tool budget: %d %v", failures, err)
	}
	if err := f.a.recordActionReceipt(ctx, tk, "ciatto", 1, read, "failed", "second read failed", 0, ""); err != nil {
		t.Fatal(err)
	}
	if state, err := f.a.actionReplayGuard(ctx, tk, read); err != nil || state != "retry_budget_exhausted" {
		t.Fatalf("unbounded read retries: %q %v", state, err)
	}
	// Never duplicate an attempt that is still executing, even for a read.
	inflight := read
	inflight.Arguments = json.RawMessage(`{"tool":"github.get_tree","arguments":{"repo":"inflight-repo"}}`)
	if err := f.a.recordActionReceipt(ctx, tk, "ciatto", 3, inflight, "executing", "read in progress", 0, ""); err != nil {
		t.Fatal(err)
	}
	if state, err := f.a.actionReplayGuard(ctx, tk, inflight); err != nil || state != "outcome_unknown" {
		t.Fatalf("in-flight read was duplicated: %q %v", state, err)
	}
	// A new, distinct authorized read has not inherited the stale replay
	// fingerprint; the chain-wide failure budget remains separately enforced.
	another := read
	another.Arguments = json.RawMessage(`{"tool":"github.get_tree","arguments":{"repo":"fresh-current-repo"}}`)
	if state, err := f.a.actionReplayGuard(ctx, tk, another); err != nil || state != "allow" {
		t.Fatalf("stale read blocked different authorized request: %q %v", state, err)
	}
	write := action{Action: "plugin", PluginID: plugin, Tool: "ops.invoke", Arguments: json.RawMessage(`{"tool":"github.create_branch","arguments":{"repo":"private","name":"new"}}`)}
	if err := f.a.recordActionReceipt(ctx, tk, "ciatto", 2, write, "unknown", "write may have executed", 0, ""); err != nil {
		t.Fatal(err)
	}
	if state, err := f.a.actionReplayGuard(ctx, tk, write); err != nil || state != "outcome_unknown" {
		t.Fatalf("write uncertainty escaped reconciliation: %q %v", state, err)
	}
	inspected, err := f.a.inspectCoordinatorTask(ctx, tk, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(inspected)
	if strings.Contains(string(encoded), "secret-sentinel") || strings.Contains(string(encoded), "private-repo-sentinel") {
		t.Fatalf("private read arguments leaked into inspection: %s", encoded)
	}
}

func TestV3ProviderUsageSurvivesExpiredTurnContext(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.a.recordProviderTelemetry(ctx, tk, "anthropic", "provider-model", 75*time.Millisecond, providers.TurnResult{
		Usage: providers.TurnUsage{InputTokens: 123, OutputTokens: 18, CostUSD: 0.0025},
	}, false)
	var count int
	var success, costKnown bool
	var inputTokens, costMicros int64
	err := f.a.db.pool.QueryRow(context.Background(),
		"SELECT count(*),bool_and(success),bool_and(cost_known),max(input_tokens),max(cost_micros) FROM bot_ai_runs WHERE workspace_id=$1 AND task_id=$2 AND phase='turn'",
		f.ws, tk.ID).Scan(&count, &success, &costKnown, &inputTokens, &costMicros)
	if err != nil || count != 1 || success || !costKnown || inputTokens != 123 || costMicros != 2500 {
		t.Fatalf("v3 failed turn lost telemetry: count=%d success=%t costKnown=%t input=%d micros=%d err=%v", count, success, costKnown, inputTokens, costMicros, err)
	}
}
