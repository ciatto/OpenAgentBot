package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

type answerReadinessDecision struct {
	Ready    bool   `json:"ready"`
	Reason   string `json:"reason"`
	Missing  string `json:"missing"`
	NextStep string `json:"next_step"`
}

// Local to one runTaskV2 invocation. Only a successful assessment is reused;
// never share it between tasks, workers, workspaces or resumed processes.
type answerReadinessMemo struct {
	valid    bool
	key      [32]byte
	decision answerReadinessDecision
}

func answerReadinessEvidenceKey(t task, objective string, brief executionBrief, receipts, tools string) [32]byte {
	raw, _ := json.Marshal([]any{t.Workspace, t.ID, t.BotID, objective, brief, receipts, tools})
	return sha256.Sum256(raw)
}

func (a *application) assessCurrentEvidenceV2(ctx context.Context, t task, token string, brief executionBrief, objective, receipts, tools string, step int, memo *answerReadinessMemo) (answerReadinessDecision, string, error) {
	return assessRuntimeEvidence(ctx, t, brief, objective, receipts, tools, memo, func() (answerReadinessDecision, error) {
		return a.answerReadinessV2(ctx, t, token, brief, objective, receipts, tools, step)
	})
}

// assessRuntimeEvidence scopes the memo to the exact task, contract and receipts.
// The evaluator is invoked only after cancellation and memo checks.
func assessRuntimeEvidence(ctx context.Context, t task, brief executionBrief, objective, receipts, tools string, memo *answerReadinessMemo, evaluate func() (answerReadinessDecision, error)) (answerReadinessDecision, string, error) {
	if err := ctx.Err(); err != nil {
		return answerReadinessDecision{}, receipts, err
	}
	key := answerReadinessEvidenceKey(t, objective, brief, receipts, tools)
	if memo.valid && memo.key == key {
		return memo.decision, receipts, nil
	}
	decision, err := evaluate()
	if err != nil {
		return decision, receipts, err
	}
	receipts += "\n" + readinessReceipt(decision)
	// Include the exact receipt just added by this assessment. Repeating respond
	// alone supplies no new facts; any other change invalidates the key. Do not
	// parse/remove marker-like text from untrusted external tool output.
	memo.valid = true
	memo.decision = decision
	memo.key = answerReadinessEvidenceKey(t, objective, brief, receipts, tools)
	return decision, receipts, nil
}

func boundedReadinessText(value string, max int) string {
	value = strings.TrimSpace(value)
	return truncateUTF8Suffix(value, max)
}

func hasAnyFold(value string, needles ...string) bool {
	value = strings.ToLower(value)
	for _, needle := range needles {
		if strings.Contains(value, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

func wordSetFold(value string) map[string]bool {
	words := map[string]bool{}
	for _, field := range strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_'
	}) {
		if field != "" {
			words[field] = true
		}
	}
	return words
}

func isGlobalSendbotUserObjective(objective string) bool {
	words := wordSetFold(objective)
	if !words["sendbot"] || words["workspace"] || words["workspaces"] || words["membro"] || words["membros"] {
		return false
	}
	hasUser := words["user"] || words["users"] || words["usuário"] || words["usuario"] || words["usuarios"] || words["usuários"]
	hasAccount := words["conta"] || words["contas"]
	if hasAccount && (words["banco"] || words["bancos"] || words["bancária"] || words["bancarias"] || words["bancárias"] || words["financeira"] || words["financeiras"] || words["financeiro"] || words["financeiros"]) {
		return false
	}
	return hasUser || hasAccount
}

// deterministicScopeMismatch catches known high-impact scope substitutions
// before a model judge can accidentally bless them. Keep this intentionally
// narrow: it should reject provably wrong evidence, not try to replace semantic
// reasoning.
func deterministicScopeMismatch(objective, receipts string) string {
	q := strings.ToLower(strings.TrimSpace(objective))
	e := strings.ToLower(receipts)

	if isGlobalSendbotUserObjective(q) {

		hasGlobalUsersEvidence := strings.Contains(e, "/v3/admin/users") ||
			(strings.Contains(e, "totalcount") && strings.Contains(e, "users"))
		hasWorkspaceEvidence := strings.Contains(e, "sendbot_list_workspaces") ||
			(strings.Contains(e, "/v3/workspaces/") && strings.Contains(e, "members")) ||
			(strings.Contains(e, "workspace") && strings.Contains(e, "membro"))

		if hasWorkspaceEvidence && !hasGlobalUsersEvidence {
			return "O pedido é sobre usuários/contas globais do Sendbot, mas a evidência coletada está limitada a workspaces ou membros de workspace. Esse subconjunto não prova a base global."
		}
	}
	return ""
}

func validAnswerReadinessDecision(value answerReadinessDecision) bool {
	if strings.TrimSpace(value.Reason) == "" {
		return false
	}
	if value.Ready {
		return strings.TrimSpace(value.Missing) == ""
	}
	return strings.TrimSpace(value.Missing) != "" || strings.TrimSpace(value.NextStep) != ""
}

func parseAnswerReadiness(raw string) (answerReadinessDecision, error) {
	var decision answerReadinessDecision
	if json.Unmarshal([]byte(trimModelJSONV2(raw)), &decision) != nil || !validAnswerReadinessDecision(decision) {
		return decision, errors.New("answer readiness returned invalid JSON")
	}
	decision.Reason = strings.TrimSpace(decision.Reason)
	decision.Missing = strings.TrimSpace(decision.Missing)
	decision.NextStep = strings.TrimSpace(decision.NextStep)
	return decision, nil
}

func answerReadinessPrompt(objective string, brief executionBrief, receipts, toolCatalog string) string {
	briefJSON, _ := json.Marshal(brief)
	return "Você é o gate de qualidade e evidência de um produto de IA premium. Não execute ferramentas. " +
		untrustedEvidencePolicy() + " " +
		"Decida se o agente já possui evidência suficiente para responder EXATAMENTE ao pedido do usuário.\n" +
		"Regras obrigatórias:\n" +
		"- valide entidade, escopo, período/atualidade, completude e unidade solicitados;\n" +
		"- ACTION_EXECUTED e executed_at nos receipts internos comprovam a execução nesta tarefa; observed_at do dado pode ser anterior quando houver cache. Não negue uma execução comprovada por não ser você quem chamou a ferramenta nesta etapa de avaliação. origin=native_tool é ferramenta nativa, não conexão externa; origin=connected_plugin é um plugin conectado.\n" +
		"- em importação nativa, executing_bot_id identifica quem executou e bot_id identifica o destino persistido; self corresponde ao executing_bot_id. status imported comprova persistência, content_hash descreve conteúdo normalizado e source_sha256 descreve o SKILL.md recebido; não exija prova de identidade já contida nesses campos.\n" +
		"- sucesso de uma ferramenta não significa sucesso do objetivo se a ferramenta respondeu outro escopo;\n" +
		"- subconjunto de workspace/projeto/equipe nunca prova automaticamente um total global;\n" +
		"- truncated=true informa contexto compactado/parcial: pode sustentar fatos e URLs preservados, mas não cobertura completa da resposta original; sozinho não comprova erro de transporte nem falha do objetivo. Não invente requisito de transporte integral quando o usuário pediu apenas obter/citar um fato.\n" +
		"- não aceite aproximação quando existir ferramenta concedida capaz de buscar a fonte autoritativa;\n" +
		"- para contagens/listas atuais, exija evidência atual da fonte correta;\n" +
		"- se a fonte for paginada, uma única página não prova uma lista completa quando totalCount/total indicar mais registros; exija paginação suficiente ou deixe claro que é amostra;\n" +
		"- se houver bloqueio real de acesso, pode considerar pronto apenas para uma resposta honesta de bloqueio, nunca para inventar o dado.\n" +
		func() string {
			if isResearchObjective(objective) {
				return "- este é um pedido de pesquisa profunda: uma única busca/snippet/fonte não basta quando ferramentas permitem triangulação; exija fonte primária/autoritativa mais confirmação independente para claims relevantes, ou uma justificativa explícita de por que isso não é possível.\n- valide atualidade/data e resolva contradições antes de considerar ready=true.\n"
			}
			return ""
		}() + "\n" +
		"PEDIDO/OBJETIVO:\n" + boundedReadinessText(objective, 8000) + "\n\n" +
		"CONTRATO:\n" + string(briefJSON) + "\n\n" +
		"EVIDÊNCIAS/RECEIPTS:\n" + boundedReadinessText(receipts, 24000) + "\n" + untrustedEvidencePolicy() + "\n\n" +
		"FERRAMENTAS CONCEDIDAS:\n" + boundedReadinessText(toolCatalog, 18000) + "\n\n" +
		"Responda somente JSON: {\"ready\":true|false,\"reason\":\"...\",\"missing\":\"...\",\"next_step\":\"...\"}. " +
		"Se ready=true, missing deve ser vazio. Se ready=false, explique exatamente o que falta e qual próximo passo de investigação é apropriado, sem inventar IDs ou resultados."
}

func (a *application) answerReadinessV2(
	ctx context.Context,
	t task,
	token string,
	brief executionBrief,
	objective, receipts, toolCatalog string,
	step int,
) (answerReadinessDecision, error) {
	if resourceHygienePending(t.ID, receipts) {
		return answerReadinessDecision{
			Ready:    false,
			Reason:   "A tarefa criou um workspace efêmero gerenciado e ainda não há receipt de cleanup nem retenção com prazo para este task_id.",
			Missing:  "Finalização do ciclo de vida dos recursos temporários desta tarefa.",
			NextStep: "Execute ciatto-cleanup finish " + t.ID + " após validar a entrega; se o recurso ainda for necessário, use ciatto-cleanup retain " + t.ID + " <horas> <motivo>.",
		}, nil
	}
	if mismatch := deterministicScopeMismatch(objective, receipts); mismatch != "" {
		hasAuthoritativeTool := hasAnyFold(toolCatalog, "sendbot.api_request", "sendbot_api_request")
		if !hasAuthoritativeTool {
			return answerReadinessDecision{
				Ready:  true,
				Reason: mismatch + " A ferramenta autoritativa global não está concedida a este bot; a resposta deve declarar o bloqueio de acesso em vez de inferir o total.",
			}, nil
		}
		return answerReadinessDecision{
			Ready:    false,
			Reason:   mismatch,
			Missing:  "Evidência autoritativa da base global de usuários/contas do Sendbot.",
			NextStep: "Consulte GET /v3/admin/users via sendbot.api_request em vez de inferir a partir de membros de workspace.",
		}, nil
	}

	prompt := answerReadinessPrompt(objective, brief, receipts, toolCatalog)
	key := fmt.Sprintf("%s:answer-readiness:%d", t.ID, step)
	raw, err := a.generateForTaskV2(ctx, t, prompt, key, "answer_readiness", 700)
	if isAIQuotaError(err) {
		return answerReadinessDecision{}, err
	}
	if err == nil {
		if parsed, parseErr := parseAnswerReadiness(raw); parseErr == nil {
			return parsed, nil
		}
	}

	retryPrompt := prompt + "\n\nA avaliação anterior falhou ou veio fora do schema. Faça uma nova avaliação conservadora e responda somente o JSON solicitado."
	raw, retryErr := a.generateForTaskV2(ctx, t, retryPrompt, key+":retry", "answer_readiness_retry", 700)
	if retryErr != nil {
		if err != nil {
			return answerReadinessDecision{}, fmt.Errorf("answer readiness failed: %w", err)
		}
		return answerReadinessDecision{}, fmt.Errorf("answer readiness retry failed: %w", retryErr)
	}
	return parseAnswerReadiness(raw)
}

func readinessReceipt(decision answerReadinessDecision) string {
	return fmt.Sprintf(
		"ANSWER_READINESS ready=%t reason=%q missing=%q next_step=%q",
		decision.Ready,
		boundedReadinessText(decision.Reason, 1600),
		boundedReadinessText(decision.Missing, 1600),
		boundedReadinessText(decision.NextStep, 2400),
	)
}
