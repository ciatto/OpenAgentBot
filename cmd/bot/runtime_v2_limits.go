package main

// runtimeV2StepLimit preserves the action fence for callback and conversation turns.
func runtimeV2StepLimit(budget executionBudget, callbackReturnOnly, conversationalOnly, directRead bool, receipts string) (int, string) {
	maxSteps := budget.MaxSteps
	if callbackReturnOnly {
		maxSteps = 0
		receipts += "\nCALLBACK_RETURN_ONLY: síntese reservada; planner de ações, plugins, delegações e mutações desativados."
	} else if conversationalOnly {
		maxSteps = 0
		receipts += "\nCONVERSATION_ONLY: nenhuma mutação, delegação ou tool call foi autorizada para este pedido."
	} else if directRead {
		receipts += "\nDIRECT_READ_FAST_LANE: uma leitura autoritativa determinística foi selecionada; planner generativo e delegação estão desativados para a primeira tentativa. Se a evidência vier inválida ou a tool falhar, o fluxo volta ao planner completo."
	}
	return maxSteps, receipts
}
