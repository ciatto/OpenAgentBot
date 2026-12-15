package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

type executionBudget struct {
	MaxSteps        int `json:"max_steps"`
	MaxDelegations  int `json:"max_delegations"`
	MaxToolFailures int `json:"max_tool_failures"`
}

func normalizeExecutionBudget(b executionBudget) executionBudget {
	if b.MaxSteps < 1 || b.MaxSteps > 20 {
		b.MaxSteps = 8
	}
	if b.MaxDelegations < 0 || b.MaxDelegations > 8 {
		b.MaxDelegations = 3
	}
	if b.MaxToolFailures < 1 || b.MaxToolFailures > 5 {
		b.MaxToolFailures = 2
	}
	return b
}

func (a *application) executionBudgetForTask(ctx context.Context, t task) (executionBudget, error) {
	var raw []byte
	if e := a.db.pool.QueryRow(ctx, "SELECT execution_budget FROM bot_tasks WHERE workspace_id=$1 AND id=$2", t.Workspace, t.ID).Scan(&raw); e != nil {
		return executionBudget{}, e
	}
	var budget executionBudget
	_ = json.Unmarshal(raw, &budget)
	return normalizeExecutionBudget(budget), nil
}

// Admission runs under the workspace row lock held by enqueueTxWithOptions.
// Count durable child tasks, not in-memory counters or receipts: a process can
// stop after enqueue commits and before its action receipt is persisted.
var errDelegationBudgetExhausted = errors.New("delegation budget exhausted")

func checkDelegationBudgetTx(ctx context.Context, tx pgx.Tx, workspace string, parent task, targetCount int) error {
	var raw []byte
	err := tx.QueryRow(ctx, `
SELECT execution_budget FROM bot_tasks
WHERE workspace_id=$1 AND id=$2 AND bot_id=$3 AND root_id=$4
AND revision=$5 AND status='running' AND lease_until>now()
FOR UPDATE`,
		workspace, parent.ID, parent.BotID, parent.RootID, parent.Revision).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return errConflict
	}
	if err != nil {
		return err
	}
	var budget executionBudget
	if err = json.Unmarshal(raw, &budget); err != nil {
		return err
	}
	budget = normalizeExecutionBudget(budget)
	var admitted int
	prefix := parent.ID + ":delegate:"
	err = tx.QueryRow(ctx, `
SELECT count(*) FROM bot_tasks
WHERE workspace_id=$1 AND root_id=$2 AND NOT is_callback
AND left(request_key,length($3))=$3`, workspace, parent.RootID, prefix).Scan(&admitted)
	if err != nil {
		return err
	}
	if admitted+targetCount > budget.MaxDelegations {
		return errDelegationBudgetExhausted
	}
	return nil
}

// Snapshot, not a reservation: admission still rechecks durable counters in its
// transaction. Steps are per execution; failures are shared by the root chain.
func (a *application) plannerExecutionControls(ctx context.Context, t task, budget executionBudget, maxSteps, step, failures int) (string, error) {
	var delegated int
	err := a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_tasks child
 JOIN bot_tasks parent ON parent.workspace_id=$1 AND parent.id=$2
 WHERE child.workspace_id=parent.workspace_id AND child.root_id=parent.root_id
 AND NOT child.is_callback
 AND left(child.request_key,length(parent.id||':delegate:'))=parent.id||':delegate:'`, t.Workspace, t.ID).Scan(&delegated)
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(map[string]any{
		"source": "server_execution_controls", "task_id": t.ID, "snapshot_not_reservation": true,
		"steps":           map[string]any{"scope": "current_execution", "configured_limit": budget.MaxSteps, "effective_limit": maxSteps, "used": step, "remaining": max(0, maxSteps-step)},
		"delegations":     map[string]any{"scope": "current_task", "limit": budget.MaxDelegations, "used": delegated, "remaining": max(0, budget.MaxDelegations-delegated)},
		"tool_failures":   map[string]any{"scope": "root_chain", "limit": budget.MaxToolFailures, "used": failures, "remaining": max(0, budget.MaxToolFailures-failures)},
		"financial_limit": false,
	})
	return "CONTROLES REAIS DESTA EXECUÇÃO (definidos pelo servidor; não são permissões nem limite financeiro):\n" + string(data) +
		"\nOs limites acima já são conhecidos: não exija que o usuário os recupere antes de trabalhar. O servidor revalida grants, políticas, contadores e replay antes da execução. Não transforme falha de tarefa antiga em bloqueio global da nova tarefa.", nil
}
