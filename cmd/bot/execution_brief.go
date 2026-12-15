package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type executionBrief struct {
	DeliveryMode       string   `json:"delivery_mode,omitempty"`
	Objective          string   `json:"objective"`
	Requirements       []string `json:"requirements"`
	AcceptanceCriteria []string `json:"acceptance_criteria"`
	Plan               []string `json:"plan"`
	EvidenceRequired   []string `json:"evidence_required"`
}

func validExecutionBrief(b executionBrief) bool {
	return (b.DeliveryMode == "" || b.DeliveryMode == "actions" || b.DeliveryMode == "text_only") && strings.TrimSpace(b.Objective) != "" &&
		len(b.Requirements) <= 12 && len(b.AcceptanceCriteria) > 0 && len(b.AcceptanceCriteria) <= 12 &&
		len(b.Plan) > 0 && len(b.Plan) <= 12 && len(b.EvidenceRequired) <= 12
}

func fallbackExecutionBrief(objective string) executionBrief {
	if isResearchObjective(objective) {
		return researchFallbackBrief(objective)
	}
	return executionBrief{
		Objective:          strings.TrimSpace(objective),
		Requirements:       []string{"Usar somente capacidades e ferramentas realmente disponíveis ao executor"},
		AcceptanceCriteria: []string{"Responder ao objetivo com evidência suficiente ou explicar claramente o bloqueio"},
		Plan:               []string{"Inspecionar capacidades disponíveis", "Executar a ação ou consulta necessária", "Validar o resultado", "Responder ao usuário"},
		EvidenceRequired:   []string{"Receipts de ações externas quando houver execução"},
	}
}

func (a *application) executionBriefForTask(ctx context.Context, t task, token, capabilityCatalog string) (executionBrief, error) {
	var brief executionBrief
	var raw, rawBudget []byte
	if e := a.db.pool.QueryRow(ctx, "SELECT execution_brief,execution_budget FROM bot_tasks WHERE workspace_id=$1 AND id=$2", t.Workspace, t.ID).Scan(&raw, &rawBudget); e != nil {
		return brief, e
	}
	if len(raw) > 2 && json.Unmarshal(raw, &brief) == nil && validExecutionBrief(brief) {
		return brief, nil
	}
	var budget executionBudget
	_ = json.Unmarshal(rawBudget, &budget)
	budgetJSON, _ := json.Marshal(normalizeExecutionBudget(budget))
	prompt := "Transforme o pedido em um contrato curto de execução. Não execute nada.\n" +
		"Pedido: " + t.Input + "\n" +
		"Limites configurados pelo servidor para esta tarefa (não financeiros; contadores atuais serão fornecidos a cada passo): " + string(budgetJSON) + "\n" + knownReadRecoveryGuidance() +
		"Manifesto de capacidades disponível: " + capabilityCatalog + "\n" +
		"Responda somente JSON: {\"delivery_mode\":\"actions|text_only\",\"objective\":\"...\",\"requirements\":[\"...\"],\"acceptance_criteria\":[\"...\"],\"plan\":[\"...\"],\"evidence_required\":[\"...\"]}. " +
		"delivery_mode=text_only somente quando a entrega é o próprio texto/análise, sem pesquisa atual, leitura de sistemas, delegação, monitoramento ou publicação externa. Escrever sobre como publicar, propor testes sem executar e redigir um rascunho são text_only; escrever E publicar, consultar dados atuais ou organizar entrega por especialistas são actions. Esta classificação só pode reduzir ações disponíveis, nunca conceder permissões. " +
		"O plano deve usar capacidades reais e exigir verificação de mutações. Quando qualquer agente ou equipe receber pedido de trabalho colaborativo, " +
		"planeje divisão direta entre especialistas habilitados, dependências entre etapas, retorno verificável e revisão sem intermediários obrigatórios; ter a ferramenta também disponível não impede delegar. Nos demais casos, prefira ação local/tool do executor antes de delegação." + researchQualityGuidance(t.Input)
	generated, e := a.generateForTaskV2(ctx, t, prompt, t.ID+":brief", "brief", 900)
	if isAIQuotaError(e) {
		return brief, e
	}
	if e != nil || json.Unmarshal([]byte(trimModelJSONV2(generated)), &brief) != nil || !validExecutionBrief(brief) {
		brief = fallbackExecutionBrief(t.Input)
	}
	encoded, _ := json.Marshal(brief)
	tag, e := a.db.pool.Exec(ctx, "UPDATE bot_tasks SET execution_brief=$3 WHERE workspace_id=$1 AND id=$2 AND execution_brief='{}'::jsonb", t.Workspace, t.ID, encoded)
	if e != nil {
		return brief, e
	}
	if tag.RowsAffected() == 0 {
		var current []byte
		if e = a.db.pool.QueryRow(ctx, "SELECT execution_brief FROM bot_tasks WHERE workspace_id=$1 AND id=$2", t.Workspace, t.ID).Scan(&current); e != nil {
			return brief, e
		}
		if json.Unmarshal(current, &brief) != nil || !validExecutionBrief(brief) {
			return brief, errors.New("invalid persisted execution brief")
		}
	}
	return brief, nil
}
