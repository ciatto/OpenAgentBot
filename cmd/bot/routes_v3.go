package main

import "net/http"

// registerPublicAndAPIRoutes registers every non-OIDC public, machine, webhook, /v1, mobile, and workspace API route
// so cmd/bot/main.go and integration tests always expose identical route surfaces.
func (a *application) registerPublicAndAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/config", consoleAuthConfigHandler(a.cfg))
	mux.HandleFunc("POST /api/auth/local", a.localAuthLoginHTTP)
	if a.cfg.mode == "local" {
		mux.HandleFunc("POST /api/browser-vision/oauth/start", a.protect(a.visionOAuthStartHTTP))
		mux.HandleFunc("GET /api/browser-vision/oauth/callback", a.visionOAuthCallbackHTTP)
		mux.HandleFunc("GET /api/browser-vision/oauth/status", a.protect(a.visionOAuthStatusHTTP))
		mux.HandleFunc("DELETE /api/browser-vision/oauth", a.protect(a.visionOAuthRevokeHTTP))
	}

	// Runner machine stream routes (Bearer authenticated)
	mux.HandleFunc("POST /api/runners/heartbeat", a.runnerHeartbeatHTTP)
	mux.HandleFunc("GET /api/runners/training-serving", a.trainingServingDesiredHTTP)
	mux.HandleFunc("GET /api/runners/jobs/stream", a.runnerJobsStreamHTTP)
	mux.HandleFunc("POST /api/runners/jobs/{id}/events", a.runnerJobEventsHTTP)

	// Public feeds & inbound webhooks
	mux.HandleFunc("GET /api/calendar.ics", a.calendarICSHTTP)
	mux.HandleFunc("POST /api/webhooks/workflows/{id}", a.workflowWebhookHTTP)
	mux.HandleFunc("POST /api/webhooks/github/{id}", a.githubWorkflowWebhookHTTP)
	mux.HandleFunc("GET /api/webhooks/channels/{platform}/{id}", a.externalWebhookVerifyHTTP)
	mux.HandleFunc("POST /api/webhooks/channels/{platform}/{id}", a.externalWebhookInboundHTTP)

	// External scripts Bearer /v1 API
	mux.HandleFunc("GET /v1/agents", a.protectLocalAPI(appMethod(a.v1AgentsListHTTP)))
	mux.HandleFunc("GET /v1/groups", a.protectLocalAPI(appMethod(a.v1GroupsListHTTP)))
	mux.HandleFunc("POST /v1/teams/apply", a.protectLocalAPI(appMethod(a.v1TeamApplyHTTP)))
	mux.HandleFunc("POST /v1/agents/{id}/chat", a.protectLocalAPI(appMethod(a.v1AgentChatHTTP)))
	mux.HandleFunc("GET /v1/workflows", a.protectLocalAPI(appMethod(a.v1WorkflowsListHTTP)))
	mux.HandleFunc("POST /v1/workflows/{id}/trigger", a.protectLocalAPI(appMethod(a.v1WorkflowTriggerHTTP)))
	mux.HandleFunc("POST /v1/workflows/{id}/runs/{runId}/resume", a.protectLocalAPI(appMethod(a.v1WorkflowRunResumeHTTP)))
	mux.HandleFunc("GET /v1/memory/search", a.protectLocalAPI(appMethod(a.v1MemorySearchHTTP)))
	mux.HandleFunc("POST /v1/memory", a.protectLocalAPI(appMethod(a.v1MemoryCreateHTTP)))
	mux.HandleFunc("GET /v1/approvals", a.protectLocalAPI(appMethod(a.v1ApprovalsListHTTP)))
	mux.HandleFunc("POST /v1/approvals/{id}/respond", a.protectLocalAPI(appMethod(a.v1ApprovalRespondHTTP)))
	mux.HandleFunc("GET /v1/questions", a.protectLocalAPI(appMethod(a.v1QuestionsListHTTP)))
	mux.HandleFunc("POST /v1/questions/{id}/answer", a.protectLocalAPI(appMethod(a.v1QuestionAnswerHTTP)))
	mux.HandleFunc("GET /v1/deliveries", a.protectLocalAPI(appMethod(a.v1DeliveriesListHTTP)))

	// Public & machine pairing / remote desktop / Chrome Extension / Voice WS routes
	mux.HandleFunc("GET /api/computer/ws", a.computerWSHTTP)
	mux.HandleFunc("GET /api/voice/session", a.voiceSessionWSHTTP)
	mux.HandleFunc("GET /api/voice/capabilities", a.protect(a.voiceCapabilitiesHTTP))
	mux.HandleFunc("POST /api/voice/speech", a.protect(a.voicePremiumTTSHTTP))
	mux.HandleFunc("POST /api/voice/transcribe", a.protect(a.voicePremiumSTTHTTP))
	mux.HandleFunc("POST /api/pairing/claim", a.pairingClaimHTTP)
	mux.HandleFunc("POST /api/extension/connect", a.extensionConnectHTTP)
	mux.HandleFunc("POST /api/extension/tabs", a.extensionTabsPostHTTP)
	mux.HandleFunc("GET /api/extension/tabs", a.extensionTabsGetHTTP)
	mux.HandleFunc("GET /api/extension/commands/poll", a.extensionCommandsPollHTTP)
	mux.HandleFunc("POST /api/extension/commands/{id}/result", a.extensionCommandResultHTTP)

	a.mobileRoutes(mux)
	a.routes(mux)
}

func appMethod(fn func(http.ResponseWriter, *http.Request, actor)) func(http.ResponseWriter, *http.Request, actor) {
	return fn
}
