package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

type directReadRecipe struct {
	Action          action
	Brief           executionBrief
	AuthorityMarker string
}

func requiresCompleteCollection(objective string) bool {
	q := strings.ToLower(strings.TrimSpace(objective))
	for _, phrase := range []string{
		"todos os ", "todas as ", "lista completa", "listagem completa", "complete list",
		"exporte", "exportar", "csv", "excel", "planilha", "cada usuário", "cada usuario",
	} {
		if strings.Contains(q, phrase) {
			return true
		}
	}
	return false
}

func hasReadQualifier(objective string) bool {
	q := strings.ToLower(strings.TrimSpace(objective))
	for _, qualifier := range []string{
		"ativo", "ativos", "inativo", "inativos", "assinante", "assinantes",
		"plano", "trial", "teste", "pago", "pagos", "grátis", "gratis", "free",
		"país", "pais", "country", "último acesso", "ultimo acesso", "last active",
		"admin", "administrador", "por workspace", "por data", "criados hoje",
	} {
		if strings.Contains(q, qualifier) {
			return true
		}
	}
	return false
}

func sendbotGlobalUsersFastLaneEligible(objective string) bool {
	return isGlobalSendbotUserObjective(objective) &&
		!requiresCompleteCollection(objective) &&
		!hasReadQualifier(objective)
}

func directReadRecipeForObjective(objective string, tools []pluginToolView) (directReadRecipe, bool) {
	if !sendbotGlobalUsersFastLaneEligible(objective) {
		return directReadRecipe{}, false
	}
	for _, tool := range tools {
		if tool.Tool != "sendbot.api_request" && tool.Tool != "sendbot_api_request" {
			continue
		}
		args, _ := json.Marshal(map[string]any{
			"method": "GET",
			"path":   "/v3/admin/users",
			"query":  map[string]string{"page": "1", "pageSize": "10"},
		})
		return directReadRecipe{
			Action: action{
				Action:    "plugin",
				PluginID:  tool.PluginID,
				Tool:      tool.Tool,
				Arguments: args,
			},
			Brief: executionBrief{
				Objective: objective,
				Requirements: []string{
					"Consultar a fonte administrativa global do Sendbot sem inferir a partir de workspaces",
					"Tratar a primeira página de 10 usuários como amostra quando totalCount indicar mais registros",
				},
				AcceptanceCriteria: []string{
					"Informar o total global retornado pela fonte autoritativa",
					"Se mostrar usuários da primeira página, declarar explicitamente que a lista é parcial",
				},
				Plan: []string{
					"Consultar GET /v3/admin/users",
					"Responder com o total e uma amostra honesta da página retornada",
				},
				EvidenceRequired: []string{
					"Resposta bem-sucedida de GET /v3/admin/users com totalCount e users",
				},
			},
			AuthorityMarker: "DIRECT_READ_AUTHORITY scope=sendbot.global_users route=/v3/admin/users page=1 page_size=10",
		}, true
	}
	return directReadRecipe{}, false
}

type sendbotGlobalUser struct {
	Name  string
	Email string
}

type sendbotGlobalUsersPayload struct {
	TotalCount int
	Users      []sendbotGlobalUser
}

func parseSendbotGlobalUsersEvidence(evidence pluginCallEvidence) (sendbotGlobalUsersPayload, bool) {
	var zero sendbotGlobalUsersPayload
	if evidence.IsError {
		return zero, false
	}
	parse := func(raw []byte) (sendbotGlobalUsersPayload, bool) {
		if len(raw) == 0 || !json.Valid(raw) {
			return zero, false
		}
		var root map[string]any
		if json.Unmarshal(raw, &root) != nil {
			return zero, false
		}
		totalRaw, ok := root["totalCount"]
		if !ok {
			return zero, false
		}
		totalFloat, ok := totalRaw.(float64)
		if !ok || totalFloat < 0 || totalFloat != float64(int(totalFloat)) {
			return zero, false
		}
		usersRaw, ok := root["users"].([]any)
		if !ok {
			return zero, false
		}
		value := sendbotGlobalUsersPayload{TotalCount: int(totalFloat), Users: make([]sendbotGlobalUser, 0, len(usersRaw))}
		for _, item := range usersRaw {
			row, ok := item.(map[string]any)
			if !ok {
				return zero, false
			}
			name, _ := row["name"].(string)
			email, _ := row["email"].(string)
			value.Users = append(value.Users, sendbotGlobalUser{Name: name, Email: email})
		}
		if value.TotalCount > 0 && len(value.Users) == 0 {
			return zero, false
		}
		return value, true
	}
	if value, ok := parse(evidence.Structured); ok {
		return value, true
	}
	return parse([]byte(strings.TrimSpace(evidence.Text)))
}

func sendbotGlobalUsersEvidenceReady(evidence pluginCallEvidence) bool {
	_, ok := parseSendbotGlobalUsersEvidence(evidence)
	return ok
}

func safeMarkdownTableCell(value, empty string) string {
	value = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " "))
	replacer := strings.NewReplacer("|", "¦", "*", "＊", "`", "´")
	value = replacer.Replace(value)
	value = truncateUTF8Prefix(value, 240)
	if value == "" {
		return empty
	}
	return value
}

func objectiveWantsUserSample(objective string) bool {
	q := strings.ToLower(strings.TrimSpace(objective))
	for _, marker := range []string{"quais ", "liste", "lista ", "mostre", "mostrar", "quem são", "quem sao"} {
		if strings.Contains(q, marker) {
			return true
		}
	}
	return false
}

func sendbotGlobalUsersDirectAnswer(objective string, evidence pluginCallEvidence) (string, bool) {
	payload, ok := parseSendbotGlobalUsersEvidence(evidence)
	if !ok {
		return "", false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Agora, o Sendbot retorna **%d contas cadastradas**.", payload.TotalCount)
	if payload.TotalCount == 0 {
		b.WriteString(" Não há usuários cadastrados na fonte global neste momento.")
		return b.String(), true
	}
	if !objectiveWantsUserSample(objective) {
		return b.String(), true
	}
	b.WriteString("\n\nA primeira página retornou estes usuários:\n\n")
	b.WriteString("| Nome | E-mail |\n| --- | --- |\n")
	for _, user := range payload.Users {
		name := safeMarkdownTableCell(user.Name, "Sem nome cadastrado")
		email := safeMarkdownTableCell(user.Email, "Sem e-mail")
		fmt.Fprintf(&b, "| %s | %s |\n", name, email)
	}
	if payload.TotalCount > len(payload.Users) {
		fmt.Fprintf(&b, "\n**Amostra de %d de %d contas.** Esta não é a lista completa.", len(payload.Users), payload.TotalCount)
	}
	return strings.TrimSpace(b.String()), true
}

func directReadEvidenceReady(recipe directReadRecipe, evidence pluginCallEvidence) bool {
	if strings.Contains(recipe.AuthorityMarker, "scope=sendbot.global_users") {
		return sendbotGlobalUsersEvidenceReady(evidence)
	}
	return false
}

func directReadVerification(recipe directReadRecipe, answerReady bool) (taskVerification, bool) {
	if recipe.AuthorityMarker == "" || !answerReady {
		return taskVerification{}, false
	}
	return taskVerification{
		Outcome: "completed",
		Summary: "Consulta de leitura concluída com fonte autoritativa e resposta final validada.",
	}, true
}
