package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func parsePlannerAction(raw string) (action, error) {
	var act action
	if json.Unmarshal([]byte(trimModelJSONV2(raw)), &act) != nil {
		return act, errors.New("planner returned invalid JSON")
	}
	if !isControlActionName(strings.TrimSpace(act.Action)) {
		return act, errors.New("planner returned unknown action")
	}
	return act, nil
}

func truncatePlannerOutput(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = truncateUTF8Prefix(raw, 8000)
	return raw
}

func (a *application) plannerActionV2(ctx context.Context, t task, token, prompt, actionCatalog string, step int) (action, string, bool, error) {
	key := fmt.Sprintf("%s:plan:%d", t.ID, step)
	raw, err := a.generateForTaskV2(ctx, t, prompt, key, "plan", 1800)
	if isAIQuotaError(err) {
		return action{}, "", false, err
	}
	if err != nil {
		retryPrompt := prompt + "\nA tentativa anterior de planejamento falhou. Tente novamente e responda estritamente com um único objeto JSON válido do catálogo."
		raw, err = a.generateForTaskV2(ctx, t, retryPrompt, key+":retry", "plan_retry", 1800)
		if isAIQuotaError(err) {
			return action{}, "", false, err
		}
		if err != nil {
			return action{}, "O planejador não conseguiu gerar a próxima ação após uma nova tentativa.", false, nil
		}
	}
	if act, parseErr := parsePlannerAction(raw); parseErr == nil {
		return act, "", true, nil
	}

	repairPrompt := actionCatalog +
		"\nA saída abaixo veio de um planejador e não é um objeto de ação válido. Corrija somente a estrutura, preservando a intenção e usando UMA ação do catálogo. Responda exclusivamente com JSON válido.\nSAIDA_INVALIDA:\n" +
		truncatePlannerOutput(raw)
	repaired, repairErr := a.generateForTaskV2(ctx, t, repairPrompt, key+":repair", "plan_repair", 1200)
	if isAIQuotaError(repairErr) {
		return action{}, "", false, repairErr
	}
	if repairErr != nil {
		return action{}, "O planejador produziu uma ação inválida e o reparo automático falhou.", false, nil
	}
	act, parseErr := parsePlannerAction(repaired)
	if parseErr != nil {
		return action{}, "O planejador continuou retornando uma ação inválida após o reparo automático.", false, nil
	}
	return act, "", true, nil
}
