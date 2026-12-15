package main

// This is a reduction in execution authority, never an allow decision. The
// semantic brief is persisted once; normal action admission remains unchanged.
func specialistTextOnlyBrief(t task, botID string, b executionBrief, reviewObjective string) bool {
	return botID != "ciatto" && !t.Callback && reviewObjective == "" && b.DeliveryMode == "text_only"
}
