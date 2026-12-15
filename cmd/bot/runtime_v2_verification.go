package main

import "strings"

// finalizeRuntimeV2Verification never promotes an unrecognized outcome or
// completed work that still lacks evidence or resource cleanup.
func finalizeRuntimeV2Verification(t task, verification taskVerification, readinessMemo answerReadinessMemo, answerReady bool, receipts string) taskVerification {
	switch verification.Outcome {
	case "completed", "partial", "blocked", "waiting":
	default:
		verification.Outcome = "blocked"
	}
	verification.Summary = strings.TrimSpace(verification.Summary)
	if verification.Summary == "" {
		verification.Summary = "Resultado sem verificação conclusiva; nova evidência ou revisão é necessária."
	}
	verification.Summary = truncateUTF8Prefix(verification.Summary, 1000)
	if readinessMemo.valid && !readinessMemo.decision.Ready && !answerReady && verification.Outcome == "completed" {
		verification.Outcome = "partial"
		pending := readinessMemo.decision.Missing
		if strings.TrimSpace(pending) == "" {
			pending = readinessMemo.decision.NextStep
		}
		verification.Summary = "A entrega ainda não atende aos critérios verificados; falta: " + boundedReadinessText(pending, 600)
	}

	if resourceHygienePending(t.ID, receipts) {
		if verification.Outcome == "completed" {
			verification.Outcome = "partial"
		}
		verification.Summary = "A entrega possui evidência, mas um workspace temporário desta tarefa continua sem cleanup ou retenção com prazo; a tarefa não pode ser marcada como concluída."
	}

	return verification
}
