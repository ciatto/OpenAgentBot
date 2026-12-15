package main

import (
	"context"
	"errors"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

type runtimeV3ProviderPlan struct {
	Primary     providers.ProviderTarget
	Autonomy    string
	Accounts    []providers.AccountConfig
	AllAccounts map[string]providers.AccountConfig
}

func planRuntimeV3Provider(bot Bot, allAcctsCfg []providers.AccountConfig) runtimeV3ProviderPlan {
	provID := bot.ProviderID
	if provID == "" {
		provID = providers.ProviderCiattoAI
	}
	acctID := bot.ProviderAccountID
	if acctID == "" {
		acctID = "default"
	}
	autonomy := bot.AutonomyMode
	if autonomy == "" {
		autonomy = providers.AutonomyAutonomous
	}

	sameProvPool := make([]providers.AccountConfig, 0)
	allAcctsMap := make(map[string]providers.AccountConfig)
	for _, ac := range allAcctsCfg {
		allAcctsMap[ac.ProviderID+"\x00"+ac.ID] = ac
		if ac.ProviderID == provID {
			sameProvPool = append(sameProvPool, ac)
		}
	}

	return runtimeV3ProviderPlan{
		Primary:  providers.ProviderTarget{ProviderID: provID, AccountID: acctID, ModelID: bot.ModelID, Effort: bot.ReasoningEffort},
		Autonomy: autonomy, Accounts: sameProvPool, AllAccounts: allAcctsMap,
	}
}

func (a *application) runRuntimeV3Provider(ctx context.Context, t task, bot Bot, sessionKey string, plan runtimeV3ProviderPlan, turnReq providers.TurnRequest, applyEvent func(providers.StreamEvent)) (providers.TurnExecutionOutput, error) {
	var execOut providers.TurnExecutionOutput
	var runErr error

	if bot.RunnerID != "" && a.runners != nil {
		batch, dErr := a.runners.dispatch(ctx, bot.RunnerID, runner.JobAssignment{
			JobID:       newID("job"),
			Kind:        "run_turn",
			WorkspaceID: t.Workspace,
			BotID:       bot.ID,
			SessionKey:  sessionKey,
			Primary:     plan.Primary,
			Accounts:    plan.Accounts,
			Backups:     bot.BackupModels,
			Request:     turnReq,
		}, func(events []providers.StreamEvent) {
			for _, ev := range events {
				applyEvent(ev)
			}
		})
		runErr = dErr
		if batch.Result != nil {
			execOut = *batch.Result
		}
	} else if a.providers != nil {
		execOut, runErr = a.providers.RunTurnWithFailover(ctx, providers.TurnExecutionInput{
			Primary:  plan.Primary,
			Accounts: plan.Accounts,
			AllAccts: plan.AllAccounts,
			Backups:  bot.BackupModels,
			Request:  turnReq,
		}, applyEvent)
	} else {
		runErr = errors.New("provider runtime unavailable")
	}

	return execOut, runErr
}
