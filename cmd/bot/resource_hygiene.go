package main

import (
	"fmt"
	"strings"
)

const (
	resourceWorkspaceCreatedPrefix = "CIATTO_WORKSPACE_CREATED task="
	resourceCleanupFinishedPrefix  = "CIATTO_CLEANUP_FINISHED task="
	resourceRetainedPrefix         = "CIATTO_RESOURCE_RETAINED task="
)

func resourceHygienePending(taskID, receipts string) bool {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return false
	}
	created := strings.Contains(receipts, resourceWorkspaceCreatedPrefix+taskID)
	if !created {
		return false
	}
	cleaned := strings.Contains(receipts, resourceCleanupFinishedPrefix+taskID)
	retained := strings.Contains(receipts, resourceRetainedPrefix+taskID)
	return !cleaned && !retained
}

func prependBoundedUnique(values []string, value string, max int) []string {
	value = strings.TrimSpace(value)
	if value == "" || max <= 0 {
		return values
	}
	for _, current := range values {
		if strings.EqualFold(strings.TrimSpace(current), value) {
			return values
		}
	}
	out := make([]string, 0, min(max, len(values)+1))
	out = append(out, value)
	for _, current := range values {
		if len(out) >= max {
			break
		}
		out = append(out, current)
	}
	return out
}

func withResourceHygieneBrief(brief executionBrief) executionBrief {
	brief.AcceptanceCriteria = prependBoundedUnique(
		brief.AcceptanceCriteria,
		"Se a execução criar recursos temporários ou descartáveis, eles devem ser removidos após a validação ou explicitamente retidos com motivo e prazo limitado.",
		12,
	)
	brief.EvidenceRequired = prependBoundedUnique(
		brief.EvidenceRequired,
		"Quando houver workspace efêmero Ciatto, exigir receipt CIATTO_CLEANUP_FINISHED ou CIATTO_RESOURCE_RETAINED para o mesmo task_id antes de considerar a tarefa concluída.",
		12,
	)
	return brief
}

func resourceHygieneGuidance(t task) string {
	return fmt.Sprintf(
		"\nHIGIENE DE RECURSOS OBRIGATÓRIA (task_id=%s): se esta tarefa precisar criar clone temporário, build descartável, arquivo intermediário, screenshot temporário, banco de teste, cache específico da tarefa ou outro artefato que não faça parte da entrega persistente, use um workspace efêmero gerenciado quando o alvo Linux/Commander oferecer o helper. Antes do trabalho descartável, execute \x60ciatto-cleanup new %s 12\x60 e trabalhe dentro do path retornado. Recursos Docker descartáveis devem usar label \x60ciatto.ephemeral=true\x60. Depois de validar a entrega, execute \x60ciatto-cleanup finish %s\x60. Se o recurso ainda for realmente necessário, use \x60ciatto-cleanup retain %s <horas> <motivo>\x60 com prazo limitado. Nunca apague código persistente do projeto, dados do usuário, volumes de produção, trabalho não commitado ou backup de rollback ainda necessário. Se um workspace desta task foi criado e não houver receipt de cleanup ou retenção, não declare a tarefa como concluída.\n",
		t.ID, t.ID, t.ID, t.ID,
	)
}
