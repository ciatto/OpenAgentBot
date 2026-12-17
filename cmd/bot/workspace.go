package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"github.com/ciatto/OpenAgentBot/internal/providers"
)

type application struct {
	db              *database
	cfg             config
	sessions        *managedSessionStore
	eventStreams    eventDispatcher
	tokenValidation tokenValidationFlights
	ai              aiTokenSource
	mcpBridge       *mcpbridge.Bridge
	providers       *providers.Manager
	runners         *runnerHub
	browser         *browser.Manager
	computer        *computeruse.Controller
	extHubOnce      sync.Once
	extHub          *extensionHub
	// afterActionReviews enables the post-task learning loop (production only;
	// tests drive runAfterActionReview synchronously).
	afterActionReviews bool
}

// actor is an authenticated human acting inside exactly one workspace through
// an active membership. token is the human Core bearer; it is never sent to
// the AI Gateway (see aiBearer).
type actor struct{ workspace, subject, session, token, role string }
type Bot struct {
	Archived          bool                    `json:"archived,omitempty"`
	Personality       []string                `json:"personality"`
	Capabilities      []string                `json:"capabilities"`
	Responsibilities  []string                `json:"responsibilities"`
	ID                string                  `json:"id"`
	Name              string                  `json:"name"`
	Nickname          string                  `json:"nickname"`
	Role              string                  `json:"role"`
	Instructions      string                  `json:"instructions"`
	Memory            string                  `json:"memory"`
	Status            string                  `json:"status"`
	Revision          int64                   `json:"revision"`
	Presence          string                  `json:"presence"`
	ProviderID        string                  `json:"provider_id,omitempty"`
	ProviderAccountID string                  `json:"provider_account_id,omitempty"`
	ModelID           string                  `json:"model_id,omitempty"`
	ReasoningEffort   string                  `json:"reasoning_effort,omitempty"`
	BackupModels      []providers.BackupModel `json:"backup_models,omitempty"`
	AutonomyMode      string                  `json:"autonomy_mode,omitempty"`
	WorkspaceDir      string                  `json:"workspace_dir,omitempty"`
	RunnerID          string                  `json:"runner_id,omitempty"`
	FolderID          string                  `json:"folder_id,omitempty"`
	AvatarColor       string                  `json:"avatar_color,omitempty"`
	Hidden            bool                    `json:"hidden,omitempty"`
}
type Group struct {
	Archived bool     `json:"archived,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	ParentID *string  `json:"parent_id,omitempty"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Context  string   `json:"context"`
	Members  []string `json:"members"`
	Revision int64    `json:"revision"`
}
type Message struct {
	Seq         int64           `json:"seq"`
	ID          string          `json:"id"`
	Channel     string          `json:"channel_id"`
	ThreadID    string          `json:"thread_id,omitempty"`
	SenderID    string          `json:"sender_id"`
	Name        string          `json:"sender_name"`
	Role        string          `json:"role"`
	Content     string          `json:"content"`
	Thinking    string          `json:"thinking,omitempty"`
	ToolCalls   json.RawMessage `json:"tool_calls,omitempty"`
	Attachments json.RawMessage `json:"attachments,omitempty"`
	Reactions   json.RawMessage `json:"reactions,omitempty"`
	ReplyToID   string          `json:"reply_to_id,omitempty"`
	Pinned      bool            `json:"pinned,omitempty"`
	Quiet       bool            `json:"quiet,omitempty"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	Status      string          `json:"status"`
	TaskID      string          `json:"task_id"`
	At          time.Time       `json:"at"`
}

var nicknamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
var errInvalid = errors.New("Dados inválidos, referência não encontrada ou limite atingido.")
var errConflict = errors.New("O registro mudou. Atualize a tela e tente novamente.")

func newID(prefix string) string {
	v, e := randomID(18)
	if e != nil {
		panic(e)
	}
	return prefix + "_" + v
}
func digest(v string) string { s := sha256.Sum256([]byte(v)); return hex.EncodeToString(s[:]) }
func (a *application) actorForSession(ctx context.Context, sessionID string) (actor, error) {
	return a.actorForWorkspaceSession(ctx, sessionID, "")
}

// actorForWorkspaceSession resolves a durable human session into an actor.
// No request-supplied identity is trusted: Core validates the bearer, and the
// workspace comes only from an active membership (never from the token).
// A non-empty workspace pins background work to the workspace that queued it;
// an empty one selects the caller's owned workspace first.
func (a *application) actorForWorkspaceSession(ctx context.Context, sessionID, workspace string) (actor, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return actor{}, errors.New("session missing")
	}
	token, e := a.sessions.ResolveAccessToken(ctx, sessionID)
	if e != nil {
		return actor{}, e
	}
	identity, e := a.validateActorToken(ctx, token)
	if e != nil {
		return actor{}, e
	}
	m, e := a.resolveMembership(ctx, identity, workspace)
	if e != nil {
		return actor{}, e
	}
	return actor{workspace: m.Workspace, subject: identity.Subject, session: sessionID, token: token, role: m.Role}, nil
}

func (a *application) authenticate(r *http.Request) (actor, error) {
	c, e := r.Cookie(consoleSessionCookie)
	if e != nil {
		return actor{}, e
	}
	return a.actorForSession(r.Context(), c.Value)
}
func (a *application) protect(fn func(http.ResponseWriter, *http.Request, actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, e := a.authenticate(r)
		if e != nil {
			writeActorError(w, e)
			return
		}
		fn(w, r, who)
	}
}
func writeActorError(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, errWorkspaceAccess):
		writeError(w, http.StatusForbidden, "WORKSPACE_ACCESS_REQUIRED", "Sua Ciatto Account ainda não participa de nenhum workspace do Ciatto Bot. Peça um convite ao dono do workspace.")
	case errors.Is(e, errCoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, "CORE_AUTH_UNAVAILABLE", "Não foi possível confirmar sua Ciatto Account agora. Tente novamente.")
	default:
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Entre novamente com sua Ciatto Account.")
	}
}
func readBody(w http.ResponseWriter, r *http.Request, out any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return errInvalid
	}
	return nil
}
func (a *application) routes(m *http.ServeMux) {
	m.HandleFunc("GET /api/schedules", a.protect(a.schedulesHTTP))
	m.HandleFunc("POST /api/schedules", a.protect(a.saveScheduleHTTP))
	m.HandleFunc("POST /api/schedules/preview", a.protect(a.previewScheduleHTTP))
	m.HandleFunc("POST /api/schedules/{id}/{action}", a.protect(a.scheduleActionHTTP))
	m.HandleFunc("GET /api/workspace", a.protect(a.snapshot))
	m.HandleFunc("GET /api/hq", a.protect(a.hqHTTP))
	m.HandleFunc("POST /api/skills/import", a.protect(a.importSkillHTTP))
	m.HandleFunc("GET /api/skills/{id}", a.protect(a.skillDetailHTTP))
	m.HandleFunc("POST /api/skills/{id}/{action}", a.protect(a.skillStateHTTP))
	m.HandleFunc("POST /api/bots", a.protect(a.saveBotHTTP))
	m.HandleFunc("POST /api/groups", a.protect(a.saveGroupHTTP))
	m.HandleFunc("GET /api/messages", a.protect(a.messagesHTTP))
	m.HandleFunc("POST /api/messages", a.protect(a.sendHTTP))
	m.HandleFunc("GET /api/events", a.protect(a.eventsHTTP))
	m.HandleFunc("GET /api/tasks/{id}/telemetry", a.protect(a.taskTelemetryHTTP))
	m.HandleFunc("POST /api/tasks/{id}/feedback", a.protect(a.responseFeedbackHTTP))
	m.HandleFunc("POST /api/tasks/{id}/cancel", a.protect(a.cancelHTTP))
	m.HandleFunc("POST /api/approvals/{id}/{action}", a.protect(a.owner(a.approvalActionHTTP)))
	// Plugin credentials and approvals of external effects belong to the
	// workspace owner; invited members collaborate with bots but cannot
	// connect, widen or approve the owner's integrations.
	m.HandleFunc("POST /api/plugins", a.protect(a.owner(a.savePluginHTTP)))
	m.HandleFunc("POST /api/plugins/oauth/start", a.protect(a.owner(a.pluginOAuthStartHTTP)))
	m.HandleFunc("POST /api/plugins/{id}/permissions", a.protect(a.owner(a.pluginPermissionsHTTP)))
	m.HandleFunc("POST /api/plugins/{id}/revoke", a.protect(a.owner(a.revokePluginHTTP)))
	m.HandleFunc("GET /api/workspace/members", a.protect(a.membersHTTP))
	m.HandleFunc("GET /api/assets/{id}", a.protect(a.assetHTTP))
	m.HandleFunc("POST /api/workspace/invites", a.protect(a.owner(a.createInviteHTTP)))
	m.HandleFunc("POST /api/workspace/invites/{id}/revoke", a.protect(a.owner(a.revokeInviteHTTP)))
	m.HandleFunc("POST /api/workspace/members/{id}/revoke", a.protect(a.owner(a.revokeMemberHTTP)))

	// OpenBot Parity v2.0 routes
	m.HandleFunc("GET /api/providers", a.protect(a.providersHTTP))
	m.HandleFunc("POST /api/providers/codex/install", a.protect(a.owner(a.installCodexHTTP)))
	m.HandleFunc("POST /api/providers/{provider}/accounts", a.protect(a.owner(a.saveProviderAccountHTTP)))
	m.HandleFunc("DELETE /api/providers/{provider}/accounts/{id}", a.protect(a.owner(a.deleteProviderAccountHTTP)))
	m.HandleFunc("POST /api/providers/{provider}/accounts/{id}/signin", a.protect(a.owner(a.signInProviderAccountHTTP)))
	m.HandleFunc("POST /api/providers/{provider}/accounts/{id}/test", a.protect(a.testProviderAccountHTTP))

	m.HandleFunc("POST /api/bots/generate-profile", a.protect(a.generateBotProfileHTTP))
	m.HandleFunc("POST /api/bots/{id}/compact", a.protect(a.compactBotContextHTTP))
	m.HandleFunc("POST /api/bots/{id}/reset-context", a.protect(a.resetBotContextHTTP))
	m.HandleFunc("GET /api/bots/{id}/threads", a.protect(a.botThreadsHTTP))
	m.HandleFunc("POST /api/bots/{id}/threads", a.protect(a.createBotThreadHTTP))
	m.HandleFunc("POST /api/threads/{id}/archive", a.protect(a.archiveThreadHTTP))
	m.HandleFunc("GET /api/bots/{id}/files", a.protect(a.botFilesHTTP))
	m.HandleFunc("GET /api/bots/{id}/files/content", a.protect(a.botFileContentHTTP))
	m.HandleFunc("POST /api/bots/{id}/files/upload", a.protect(a.botFileUploadHTTP))
	m.HandleFunc("GET /api/bots/{id}/git-diff", a.protect(a.botGitDiffHTTP))

	m.HandleFunc("GET /api/queue", a.protect(a.queueListHTTP))
	m.HandleFunc("POST /api/queue", a.protect(a.queueEnqueueOrSteerHTTP))
	m.HandleFunc("POST /api/queue/{id}/{action}", a.protect(a.queueItemActionHTTP))
	m.HandleFunc("DELETE /api/queue/{id}", a.protect(a.queueDeleteHTTP))

	m.HandleFunc("GET /api/messages/search", a.protect(a.searchMessagesHTTP))
	m.HandleFunc("POST /api/messages/{id}/react", a.protect(a.reactMessageHTTP))
	m.HandleFunc("POST /api/messages/{id}/pin", a.protect(a.pinMessageHTTP))
	m.HandleFunc("DELETE /api/messages/{id}", a.protect(a.deleteMessageHTTP))
	m.HandleFunc("POST /api/messages/{id}/save-skill", a.protect(a.saveSkillFromMessageHTTP))
	m.HandleFunc("POST /api/channels/{id}/read", a.protect(a.markChannelReadHTTP))

	m.HandleFunc("GET /api/folders", a.protect(a.foldersHTTP))
	m.HandleFunc("POST /api/folders", a.protect(a.saveFolderHTTP))
	m.HandleFunc("DELETE /api/folders/{id}", a.protect(a.deleteFolderHTTP))
	m.HandleFunc("GET /api/workspace/settings", a.protect(a.workspaceSettingsHTTP))
	m.HandleFunc("POST /api/workspace/settings", a.protect(a.owner(a.saveWorkspaceSettingsHTTP)))

	m.HandleFunc("GET /api/runners", a.protect(a.listRunnersHTTP))
	m.HandleFunc("POST /api/runners/pair", a.protect(a.owner(a.pairRunnerHTTP)))
	m.HandleFunc("DELETE /api/runners/{id}", a.protect(a.owner(a.deleteRunnerHTTP)))

	// OpenBot Parity Phases 4-7 routes
	m.HandleFunc("GET /api/bots/{id}/browser/status", a.protect(a.browserStatusHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/open", a.protect(a.browserOpenHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/navigate", a.protect(a.browserNavigateHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/action", a.protect(a.browserActionHTTP))
	m.HandleFunc("GET /api/bots/{id}/browser/screenshot", a.protect(a.browserScreenshotHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/close", a.protect(a.browserCloseHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/autofill", a.protect(a.owner(a.browserAutofillHTTP)))
	m.HandleFunc("GET /api/vault", a.protect(a.owner(a.vaultListHTTP)))
	m.HandleFunc("POST /api/vault", a.protect(a.owner(a.vaultSaveHTTP)))
	m.HandleFunc("DELETE /api/vault/{id}", a.protect(a.owner(a.vaultDeleteHTTP)))

	m.HandleFunc("GET /api/workflows", a.protect(a.workflowsListHTTP))
	m.HandleFunc("POST /api/workflows", a.protect(a.workflowSaveHTTP))
	m.HandleFunc("DELETE /api/workflows/{id}", a.protect(a.workflowDeleteHTTP))
	m.HandleFunc("POST /api/workflows/{id}/run", a.protect(a.workflowRunHTTP))
	m.HandleFunc("GET /api/workflows/{id}/runs", a.protect(a.workflowRunsHTTP))
	m.HandleFunc("GET /api/tokens", a.protect(a.owner(a.listAPITokensHTTP)))
	m.HandleFunc("POST /api/tokens", a.protect(a.owner(a.createAPITokenHTTP)))
	m.HandleFunc("DELETE /api/tokens/{id}", a.protect(a.owner(a.deleteAPITokenHTTP)))

	m.HandleFunc("GET /api/external-channels", a.protect(a.owner(a.listExternalChannelsHTTP)))
	m.HandleFunc("POST /api/external-channels", a.protect(a.owner(a.saveExternalChannelHTTP)))
	m.HandleFunc("DELETE /api/external-channels/{id}", a.protect(a.owner(a.deleteExternalChannelHTTP)))
	m.HandleFunc("POST /api/external-channels/{id}/test", a.protect(a.owner(a.testExternalChannelHTTP)))
	m.HandleFunc("GET /api/external-channels/{id}/messages", a.protect(a.owner(a.externalChannelMessagesHTTP)))

	m.HandleFunc("GET /api/crm/contacts", a.protect(a.crmContactsListHTTP))
	m.HandleFunc("POST /api/crm/contacts", a.protect(a.crmContactSaveHTTP))
	m.HandleFunc("DELETE /api/crm/contacts/{id}", a.protect(a.crmContactDeleteHTTP))
	m.HandleFunc("GET /api/crm/contacts/{id}/interactions", a.protect(a.crmInteractionsListHTTP))
	m.HandleFunc("POST /api/crm/contacts/{id}/interactions", a.protect(a.crmInteractionCreateHTTP))

	m.HandleFunc("GET /api/computer/status", a.protect(a.computerStatusHTTP))
	m.HandleFunc("GET /api/computer/screenshot", a.protect(a.computerScreenshotHTTP))
	m.HandleFunc("POST /api/computer/action", a.protect(a.owner(a.computerActionHTTP)))

	// Stage 1: Marketplace, Apps (MCP+Skills), Immutable Skill Revisions, Skill Packs, Deep Links & Importers
	m.HandleFunc("GET /api/marketplace", a.protect(a.marketplaceListHTTP))
	m.HandleFunc("POST /api/marketplace/publish", a.protect(a.owner(a.marketplacePublishHTTP)))
	m.HandleFunc("GET /api/marketplace/installs", a.protect(a.marketplaceInstallsListHTTP))
	m.HandleFunc("POST /api/marketplace/installs/{id}/update", a.protect(a.owner(a.marketplaceInstallUpdateHTTP)))
	// Reserve the retired commercial path so it cannot resolve as a listing slug.
	m.HandleFunc("GET /api/marketplace/payouts", http.NotFound)
	m.HandleFunc("GET /api/marketplace/{slug}", a.protect(a.marketplaceDetailHTTP))
	m.HandleFunc("POST /api/marketplace/{slug}/install", a.protect(a.owner(a.marketplaceInstallHTTP)))
	m.HandleFunc("GET /api/open/{kind}/{id}", a.protect(a.openDeepLinkHTTP))
	m.HandleFunc("GET /api/skills/{id}/revisions", a.protect(a.skillRevisionsListHTTP))
	m.HandleFunc("POST /api/skills/{id}/revise", a.protect(a.skillReviseHTTP))
	m.HandleFunc("POST /api/skills/{id}/revisions/{rev}/restore", a.protect(a.skillRevisionRestoreHTTP))
	m.HandleFunc("GET /api/skill-packs", a.protect(a.skillPacksListHTTP))
	m.HandleFunc("POST /api/skill-packs", a.protect(a.owner(a.skillPackSaveHTTP)))
	m.HandleFunc("POST /api/skill-packs/{id}/update", a.protect(a.owner(a.skillPackUpdateHTTP)))
	m.HandleFunc("POST /api/import/grok-zip", a.protect(a.owner(a.importGrokZipHTTP)))
	m.HandleFunc("POST /api/instance/export", a.protect(a.owner(a.instanceExportHTTP)))
	m.HandleFunc("POST /api/instance/import", a.protect(a.owner(a.instanceImportHTTP)))

	// Stage 2: Managed Provider Runtimes (12 CLIs), Advanced Browser & Granular Computer Use
	m.HandleFunc("GET /api/providers/catalog", a.protect(a.providerCatalogV3HTTP))
	m.HandleFunc("POST /api/providers/{provider}/runtime/install", a.protect(a.owner(a.installProviderRuntimeHTTP)))
	m.HandleFunc("POST /api/providers/{provider}/runtime/switch", a.protect(a.owner(a.switchProviderRuntimeHTTP)))
	m.HandleFunc("POST /api/providers/{provider}/runtime/update", a.protect(a.owner(a.updateProviderRuntimeHTTP)))
	m.HandleFunc("GET /api/providers/{provider}/diagnostics", a.protect(a.providerDiagnosticsHTTP))
	m.HandleFunc("POST /api/providers/{provider}/settings", a.protect(a.owner(a.saveProviderSettingsHTTP)))

	m.HandleFunc("GET /api/browser/profiles", a.protect(a.browserProfilesListHTTP))
	m.HandleFunc("POST /api/browser/profiles", a.protect(a.owner(a.browserProfileSaveHTTP)))
	m.HandleFunc("DELETE /api/browser/profiles/{id}", a.protect(a.owner(a.browserProfileDeleteHTTP)))
	m.HandleFunc("GET /api/bots/{id}/browser/tabs", a.protect(a.browserTabsListHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/tabs", a.protect(a.browserTabNewHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/tabs/suspend", a.protect(a.browserTabsSuspendHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/tabs/{tabId}/activate", a.protect(a.browserTabActivateHTTP))
	m.HandleFunc("DELETE /api/bots/{id}/browser/tabs/{tabId}", a.protect(a.browserTabCloseHTTP))
	m.HandleFunc("GET /api/bots/{id}/browser/recordings", a.protect(a.browserRecordingsListHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/recordings", a.protect(a.browserRecordingStartHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/recordings/{recId}/step", a.protect(a.browserRecordingStepHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/recordings/{recId}/to-workflow", a.protect(a.browserRecordingToWorkflowHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/sequence", a.protect(a.browserSequenceHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/dialog", a.protect(a.browserDialogHTTP))
	m.HandleFunc("GET /api/bots/{id}/browser/handoffs", a.protect(a.browserHandoffsListHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/handoffs", a.protect(a.browserHandoffCreateHTTP))
	m.HandleFunc("POST /api/bots/{id}/browser/handoffs/{hid}/resolve", a.protect(a.owner(a.browserHandoffResolveHTTP)))

	m.HandleFunc("GET /api/computer/windows", a.protect(a.computerWindowsHTTP))
	m.HandleFunc("GET /api/computer/permissions", a.protect(a.computerPermissionsGetHTTP))
	m.HandleFunc("POST /api/computer/permissions", a.protect(a.owner(a.computerPermissionsSaveHTTP)))

	// Stage 3: Workflow Versioning, Folders, Resume, Approvals & Internal Team Orchestration
	m.HandleFunc("POST /api/workflows/{id}/github-receipts/reconcile", a.protect(a.owner(a.githubWriteReconcileHTTP)))
	m.HandleFunc("GET /api/workflows/{id}/versions", a.protect(a.workflowVersionsListHTTP))
	m.HandleFunc("POST /api/workflows/{id}/versions/{ver}/restore", a.protect(a.workflowVersionRestoreHTTP))
	m.HandleFunc("GET /api/workflows/{id}/runs/{runId}", a.protect(a.workflowRunDetailHTTP))
	m.HandleFunc("POST /api/workflows/{id}/runs/{runId}/resume", a.protect(a.workflowRunResumeHTTP))
	m.HandleFunc("POST /api/workflows/{id}/runs/{runId}/approve", a.protect(a.owner(a.workflowRunApproveHTTP)))
	m.HandleFunc("GET /api/workflow-folders", a.protect(a.workflowFoldersListHTTP))
	m.HandleFunc("POST /api/workflow-folders", a.protect(a.workflowFolderSaveHTTP))
	m.HandleFunc("DELETE /api/workflow-folders/{id}", a.protect(a.workflowFolderDeleteHTTP))

	m.HandleFunc("POST /api/groups/{id}/leader", a.protect(a.owner(a.groupSetLeaderHTTP)))
	m.HandleFunc("POST /api/groups/{id}/delegate", a.protect(a.groupDelegateHTTP))
	m.HandleFunc("POST /api/groups/{id}/restore", a.protect(a.groupRestoreHTTP))
	m.HandleFunc("GET /api/agents/transfers", a.protect(a.agentTransfersListHTTP))
	m.HandleFunc("POST /api/agents/transfers", a.protect(a.agentTransferCreateHTTP))
	m.HandleFunc("GET /api/hosts/{id}/agents", a.protect(a.crossServerAgentsHTTP))
	m.HandleFunc("POST /api/hosts/{id}/agents/{botId}/chat", a.protect(a.crossServerAgentChatHTTP))

	// Stage 4: Auto-Updater, Live Remote Desktop Stream, WebRTC Signaling, QR Pairing, Host Manager, Push, Share & Extension
	m.HandleFunc("GET /api/system/update/check", a.protect(a.systemUpdateCheckHTTP))
	m.HandleFunc("POST /api/system/update/apply", a.protect(a.owner(a.systemUpdateApplyHTTP)))
	m.HandleFunc("GET /api/computer/stream", a.protect(a.computerStreamHTTP))
	m.HandleFunc("POST /api/webrtc/sessions/{id}/signal", a.protect(a.webrtcSignalPostHTTP))
	m.HandleFunc("GET /api/webrtc/sessions/{id}/signals", a.protect(a.webrtcSignalsListHTTP))

	m.HandleFunc("GET /api/pairing/invites", a.protect(a.owner(a.pairingInvitesListHTTP)))
	m.HandleFunc("POST /api/pairing/invites", a.protect(a.owner(a.pairingInviteCreateHTTP)))
	m.HandleFunc("DELETE /api/pairing/invites/{id}", a.protect(a.owner(a.pairingInviteDeleteHTTP)))
	m.HandleFunc("GET /api/hosts", a.protect(a.hostsListHTTP))
	m.HandleFunc("POST /api/hosts", a.protect(a.owner(a.hostSaveHTTP)))
	m.HandleFunc("DELETE /api/hosts/{id}", a.protect(a.owner(a.hostDeleteHTTP)))
	m.HandleFunc("POST /api/hosts/{id}/health", a.protect(a.hostHealthHTTP))

	m.HandleFunc("GET /api/push/devices", a.protect(a.pushDevicesListHTTP))
	m.HandleFunc("POST /api/push/register", a.protect(a.pushRegisterHTTP))
	m.HandleFunc("DELETE /api/push/devices/{id}", a.protect(a.pushDeleteHTTP))
	m.HandleFunc("POST /api/push/test", a.protect(a.owner(a.pushTestHTTP)))
	m.HandleFunc("POST /api/share", a.protect(a.mobileShareHTTP))
	m.HandleFunc("POST /api/extension/commands", a.protect(a.extensionCommandsCreateHTTP))

	// Stage 5: Media/Voice, Branching, Side-Ask, Shared Tables, Storage Hygiene, Diagnostics & Local Themes
	m.HandleFunc("POST /api/media/transcribe", a.protect(a.mediaTranscribeHTTP))
	m.HandleFunc("POST /api/media/generate-video", a.protect(a.mediaGenerateVideoHTTP))
	m.HandleFunc("POST /api/media/analyze", a.protect(a.mediaAnalyzeHTTP))
	m.HandleFunc("GET /api/media/assets", a.protect(a.mediaAssetsListHTTP))
	m.HandleFunc("GET /api/media/assets/{id}/file", a.protect(a.mediaAssetFileHTTP))

	m.HandleFunc("POST /api/messages/{id}/fork", a.protect(a.messageForkHTTP))
	m.HandleFunc("GET /api/channels/{id}/branches", a.protect(a.channelBranchesListHTTP))
	m.HandleFunc("POST /api/threads/{id}/restore", a.protect(a.restoreThreadHTTP))
	m.HandleFunc("POST /api/side-ask", a.protect(a.sideAskHTTP))

	m.HandleFunc("GET /api/tables", a.protect(a.sharedTablesListHTTP))
	m.HandleFunc("POST /api/tables", a.protect(a.sharedTableSaveHTTP))
	m.HandleFunc("GET /api/tables/{id}", a.protect(a.sharedTableGetHTTP))
	m.HandleFunc("DELETE /api/tables/{id}", a.protect(a.sharedTableDeleteHTTP))
	m.HandleFunc("POST /api/tables/{id}/rows", a.protect(a.sharedTableRowUpsertHTTP))
	m.HandleFunc("DELETE /api/tables/{id}/rows/{rowId}", a.protect(a.sharedTableRowDeleteHTTP))
	m.HandleFunc("GET /api/tables/{id}/export", a.protect(a.sharedTableExportHTTP))

	m.HandleFunc("GET /api/system/storage", a.protect(a.systemStorageHTTP))
	m.HandleFunc("POST /api/system/storage/cleanup", a.protect(a.owner(a.systemStorageCleanupHTTP)))
	m.HandleFunc("POST /api/system/diagnostics/export", a.protect(a.owner(a.systemDiagnosticsExportHTTP)))
	m.HandleFunc("GET /api/themes/local", a.protect(a.localThemesListHTTP))
	m.HandleFunc("POST /api/themes/local", a.protect(a.owner(a.localThemeSaveHTTP)))
	m.HandleFunc("DELETE /api/themes/local/{name}", a.protect(a.owner(a.localThemeDeleteHTTP)))

	// AgentBot: AI routing, knowledge retrieval and governance

	m.HandleFunc("GET /api/ai/routing-policy", a.protect(a.aiRoutingPolicyGetHTTP))
	m.HandleFunc("POST /api/ai/routing-policy", a.protect(a.owner(a.aiRoutingPolicySaveHTTP)))
	m.HandleFunc("POST /api/ai/route-preview", a.protect(a.aiRoutePreviewHTTP))

	m.HandleFunc("GET /api/knowledge/docs", a.protect(a.knowledgeDocsListHTTP))
	m.HandleFunc("GET /api/knowledge/learning-versions/{key}", a.protect(a.owner(a.knowledgeLearningLookupHTTP)))
	m.HandleFunc("POST /api/knowledge/docs", a.protect(a.owner(a.knowledgeDocSaveHTTP)))
	m.HandleFunc("GET /api/knowledge/docs/{id}/versions", a.protect(a.owner(a.knowledgeVersionsHTTP)))
	m.HandleFunc("POST /api/knowledge/docs/{id}/restore", a.protect(a.owner(a.knowledgeRestoreHTTP)))
	m.HandleFunc("POST /api/knowledge/docs/{id}/neural-index", a.protect(a.owner(a.knowledgeNeuralIndexHTTP)))
	m.HandleFunc("POST /api/knowledge/neural-search", a.protect(a.owner(a.knowledgeNeuralSearchHTTP)))
	m.HandleFunc("GET /api/knowledge/neural-status", a.protect(a.owner(a.knowledgeNeuralStatusHTTP)))
	m.HandleFunc("DELETE /api/knowledge/docs/{id}", a.protect(a.owner(a.knowledgeDocDeleteHTTP)))
	m.HandleFunc("POST /api/knowledge/search", a.protect(a.knowledgeSearchHTTP))
	m.HandleFunc("POST /api/knowledge/eval", a.protect(a.owner(a.knowledgeEvalHTTP)))

	// Owner-reviewed, immutable training datasets (no automatic training).
	m.HandleFunc("GET /api/training-datasets", a.protect(a.owner(a.trainingDatasetsHTTP)))
	m.HandleFunc("POST /api/training-datasets", a.protect(a.owner(a.createTrainingDatasetHTTP)))
	m.HandleFunc("GET /api/training-datasets/{id}", a.protect(a.owner(a.trainingDatasetHTTP)))
	m.HandleFunc("GET /api/training-datasets/{id}/export", a.protect(a.owner(a.exportTrainingDatasetHTTP)))
	m.HandleFunc("POST /api/training-datasets/{id}/revoke", a.protect(a.owner(a.revokeTrainingDatasetHTTP)))
	m.HandleFunc("GET /api/nano-jobs", a.protect(a.owner(a.nanoHTTP)))
	m.HandleFunc("POST /api/nano-jobs", a.protect(a.owner(a.nanoHTTP)))
	m.HandleFunc("GET /api/nano-jobs/{id}/model", a.protect(a.owner(a.nanoModelHTTP)))
	m.HandleFunc("POST /api/nano-jobs/{id}/promote", a.protect(a.owner(a.nanoVersionHTTP)))
	m.HandleFunc("POST /api/nano-rollback", a.protect(a.owner(a.nanoVersionHTTP)))
	m.HandleFunc("GET /api/training-jobs", a.protect(a.owner(a.trainingJobsHTTP)))
	m.HandleFunc("POST /api/training-jobs", a.protect(a.owner(a.createTrainingJobHTTP)))
	m.HandleFunc("GET /api/training-jobs/{id}", a.protect(a.owner(a.trainingJobHTTP)))
	m.HandleFunc("POST /api/training-jobs/{id}/cancel", a.protect(a.owner(a.cancelTrainingJobHTTP)))
	m.HandleFunc("POST /api/training-jobs/{id}/promote", a.protect(a.owner(a.promoteTrainingJobHTTP)))
	m.HandleFunc("GET /api/training-deployments", a.protect(a.owner(a.trainingDeploymentsHTTP)))
	m.HandleFunc("POST /api/training-deployments/{id}/rollback", a.protect(a.owner(a.rollbackTrainingDeploymentHTTP)))

	m.HandleFunc("GET /api/ops/overview", a.protect(a.opsOverviewHTTP))
	m.HandleFunc("GET /api/ops/audit/verify", a.protect(a.opsAuditVerifyHTTP))

}
func (a *application) bots(ctx context.Context, ws string) ([]Bot, error) {
	return a.botsByArchived(ctx, ws, false)
}

func (a *application) botsByArchived(ctx context.Context, ws string, archived bool) ([]Bot, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT b.id,b.name,b.nickname,b.role,b.instructions,b.memory,b.status,b.revision,b.capabilities,b.responsibilities,COALESCE(r.snapshot->'personality','[]'::jsonb),COALESCE((SELECT CASE WHEN t.status='running' THEN 'working' ELSE 'thinking' END FROM bot_tasks t WHERE t.workspace_id=b.workspace_id AND t.bot_id=b.id AND t.status IN ('queued','running','awaiting_approval') ORDER BY CASE t.status WHEN 'running' THEN 0 WHEN 'awaiting_approval' THEN 1 ELSE 2 END LIMIT 1),'idle'),b.provider_id,b.provider_account_id,b.model_id,b.reasoning_effort,b.backup_models,b.autonomy_mode,b.workspace_dir,b.runner_id,b.folder_id,b.avatar_color,b.hidden FROM bots b LEFT JOIN bot_revisions r ON r.workspace_id=b.workspace_id AND r.resource_id=b.id AND r.revision=b.revision AND r.kind='bot' WHERE b.workspace_id=$1 AND COALESCE(r.snapshot->>'archived','false')=$2 ORDER BY b.created_at`, ws, fmt.Sprint(archived))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		var b Bot
		var backupsBytes []byte
		b.Archived = archived
		if e = rows.Scan(&b.ID, &b.Name, &b.Nickname, &b.Role, &b.Instructions, &b.Memory, &b.Status, &b.Revision, &b.Capabilities, &b.Responsibilities, &b.Personality, &b.Presence, &b.ProviderID, &b.ProviderAccountID, &b.ModelID, &b.ReasoningEffort, &backupsBytes, &b.AutonomyMode, &b.WorkspaceDir, &b.RunnerID, &b.FolderID, &b.AvatarColor, &b.Hidden); e != nil {
			return nil, e
		}
		if len(backupsBytes) > 0 {
			_ = json.Unmarshal(backupsBytes, &b.BackupModels)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
func (a *application) groups(ctx context.Context, ws string) ([]Group, error) {
	return a.groupsByArchived(ctx, ws, false)
}

func (a *application) groupsByArchived(ctx context.Context, ws string, archived bool) ([]Group, error) {
	rows, e := a.db.pool.Query(ctx, `SELECT g.id,g.name,g.context,g.members,g.revision,COALESCE(r.snapshot->>'kind','team'),COALESCE(r.snapshot->>'parent_id','') FROM bot_groups g LEFT JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND COALESCE(r.snapshot->>'archived','false')=$2 ORDER BY g.created_at`, ws, fmt.Sprint(archived))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		var g Group
		g.Archived = archived
		var b []byte
		var parent string
		if e = rows.Scan(&g.ID, &g.Name, &g.Context, &b, &g.Revision, &g.Kind, &parent); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &g.Members); e != nil {
			return nil, e
		}
		if parent != "" {
			g.ParentID = &parent
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
func (a *application) snapshot(w http.ResponseWriter, r *http.Request, who actor) {
	if e := a.reconcileAutoAllowedApprovals(r.Context(), who.workspace); e != nil {
		apiError(w, e)
		return
	}
	// Capture the replay boundary before reading projections. Changes committed
	// while the snapshot is assembled may appear twice, but cannot be skipped.
	cursor, e := a.workspaceEventCursor(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	bots, e := a.bots(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	groups, e := a.groups(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	plugins, e := a.plugins(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	tasks, e := a.taskViews(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	memory, e := a.memoryItems(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	skills, e := a.skills(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	policies, e := a.policies(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	approvals, e := a.approvals(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	hq, e := a.hqProjection(r.Context(), who.workspace, bots, approvals)
	if e != nil {
		apiError(w, e)
		return
	}
	usage, e := a.usageSummary(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	metrics, e := a.executionMetrics(r.Context(), who.workspace)
	if e != nil {
		apiError(w, e)
		return
	}
	folders, _ := a.loadFolders(r.Context(), who.workspace)
	threads, _ := a.loadThreads(r.Context(), who.workspace, "")
	queue, _ := a.loadQueueItems(r.Context(), who.workspace, "", "")
	unread := a.loadUnreadCounts(r.Context(), who.workspace, who.subject)
	settings := a.loadWorkspaceSettings(r.Context(), who.workspace)
	ctxStates := a.loadContextStates(r.Context(), who.workspace)
	providersInfo := a.providersCatalogPayload(r.Context(), who.workspace)
	writeJSON(w, 200, map[string]any{
		"version": version, "mode": a.cfg.mode, "workspace_id": who.workspace, "cursor": cursor,
		"bots": bots, "groups": groups, "plugins": plugins, "tasks": tasks,
		"personalities": personalityCatalog, "memory_items": memory, "skills": skills,
		"policies": policies, "approvals": approvals, "usage": usage, "metrics": metrics, "hq": hq,
		"providers": providersInfo, "folders": folders, "threads": threads, "queue": queue,
		"unread_counts": unread, "settings": settings, "context_states": ctxStates,
	})
}
func validBotStrings(values []string, maxItems, maxLen int) bool {
	if len(values) > maxItems {
		return false
	}
	seen := map[string]bool{}
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
		if values[i] == "" || len(values[i]) > maxLen || seen[strings.ToLower(values[i])] {
			return false
		}
		seen[strings.ToLower(values[i])] = true
	}
	return true
}

func validateBot(b *Bot) error {
	if b.Archived {
		return errInvalid
	}
	if !validPersonality(b.Personality) || !validBotStrings(b.Capabilities, 24, 120) || !validBotStrings(b.Responsibilities, 24, 240) {
		return errInvalid
	}
	b.Name = strings.TrimSpace(b.Name)
	b.Nickname = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(b.Nickname), "@"))
	b.Role = strings.TrimSpace(b.Role)
	if b.Name == "" || len(b.Name) > 80 || !nicknamePattern.MatchString(b.Nickname) || len(b.Role) > 160 || len(b.Instructions) > 16000 || len(b.Memory) > 16000 {
		return errInvalid
	}
	if b.Status == "" {
		b.Status = "active"
	}
	if b.Status != "active" && b.Status != "paused" {
		return errInvalid
	}
	b.ProviderID = strings.TrimSpace(b.ProviderID)
	if b.ProviderID != "" && !validProviderID(b.ProviderID) {
		return errInvalid
	}
	b.AutonomyMode = strings.TrimSpace(b.AutonomyMode)
	if b.AutonomyMode != "" && b.AutonomyMode != providers.AutonomyAutonomous && b.AutonomyMode != providers.AutonomySupervised && b.AutonomyMode != providers.AutonomyEnterprise {
		return errInvalid
	}
	if len(b.BackupModels) > providers.MaxBackupModelsPerBot {
		return errInvalid
	}
	return nil
}
func (a *application) saveBot(ctx context.Context, who actor, b Bot) (Bot, error) {
	return a.saveBotWithAdmission(ctx, who, b, nil)
}

// Autonomous admission and creation share the workspace lock and transaction.
// Human saves retain their existing limits and revision contract.
func (a *application) saveBotWithAdmission(ctx context.Context, who actor, b Bot, source *task) (Bot, error) {
	if source != nil && (source.Workspace != who.workspace || source.BotID != who.subject || b.ID != "") {
		return b, errInvalid
	}
	if e := validateBot(&b); e != nil {
		return b, e
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return b, e
	}
	defer tx.Rollback(ctx)
	b, e = a.saveBotTx(ctx, tx, who, b, source)
	if e != nil {
		return b, e
	}
	return b, tx.Commit(ctx)
}

// saveBotTx uses the caller's transaction for creation and audit, without committing.
func (a *application) saveBotTx(ctx context.Context, tx pgx.Tx, who actor, b Bot, source *task) (Bot, error) {
	if source != nil && (source.Workspace != who.workspace || source.BotID != who.subject || b.ID != "") {
		return b, errInvalid
	}
	if e := validateBot(&b); e != nil {
		return b, e
	}
	var e error
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		return b, e
	}
	if b.ID != "" {
		var archived bool
		var oldProv, oldAcct, oldModel, oldEffort, oldAuton, oldWorkDir, oldRunner, oldFolder, oldColor string
		var oldBackups []byte
		var oldHidden bool
		if e = tx.QueryRow(ctx, `SELECT COALESCE(r.snapshot->>'archived','false')='true',b.provider_id,b.provider_account_id,b.model_id,b.reasoning_effort,b.backup_models,b.autonomy_mode,b.workspace_dir,b.runner_id,b.folder_id,b.avatar_color,b.hidden FROM bots b LEFT JOIN bot_revisions r ON r.workspace_id=b.workspace_id AND r.resource_id=b.id AND r.revision=b.revision AND r.kind='bot' WHERE b.workspace_id=$1 AND b.id=$2`, who.workspace, b.ID).
			Scan(&archived, &oldProv, &oldAcct, &oldModel, &oldEffort, &oldBackups, &oldAuton, &oldWorkDir, &oldRunner, &oldFolder, &oldColor, &oldHidden); e != nil {
			return b, errConflict
		}
		if archived {
			return b, errInvalid
		}
		if b.ProviderID == "" {
			b.ProviderID = oldProv
			if b.ProviderAccountID == "" {
				b.ProviderAccountID = oldAcct
			}
			if b.ModelID == "" {
				b.ModelID = oldModel
			}
			if b.ReasoningEffort == "" {
				b.ReasoningEffort = oldEffort
			}
			if b.BackupModels == nil && len(oldBackups) > 0 {
				_ = json.Unmarshal(oldBackups, &b.BackupModels)
			}
			if b.WorkspaceDir == "" {
				b.WorkspaceDir = oldWorkDir
			}
			if b.RunnerID == "" {
				b.RunnerID = oldRunner
			}
			if b.FolderID == "" {
				b.FolderID = oldFolder
			}
			if b.AvatarColor == "" {
				b.AvatarColor = oldColor
			}
		} else {
			if b.ProviderAccountID == "" {
				b.ProviderAccountID = oldAcct
			}
			if b.AvatarColor == "" {
				b.AvatarColor = oldColor
			}
		}
		if b.AutonomyMode == "" {
			b.AutonomyMode = oldAuton
		}
	}
	if b.ProviderID == "" {
		b.ProviderID = providers.ProviderCiattoAI
	}
	if b.ProviderAccountID == "" {
		b.ProviderAccountID = "default"
	}
	if b.AutonomyMode == "" {
		b.AutonomyMode = providers.AutonomyAutonomous
	}
	if b.BackupModels == nil {
		b.BackupModels = []providers.BackupModel{}
	}
	backupsJSON, _ := json.Marshal(b.BackupModels)
	if source != nil {
		if e = checkTeamGrowthTx(ctx, tx, *source); e != nil {
			return b, e
		}
	}
	if b.ID != "" && (b.Personality == nil || b.Capabilities == nil || b.Responsibilities == nil) {
		var personality, capabilities, responsibilities []string
		if e = tx.QueryRow(ctx, "SELECT COALESCE((SELECT r.snapshot->'personality' FROM bot_revisions r WHERE r.workspace_id=b.workspace_id AND r.resource_id=b.id AND r.revision=b.revision AND r.kind='bot'),'[]'::jsonb),capabilities,responsibilities FROM bots b WHERE b.workspace_id=$1 AND b.id=$2", who.workspace, b.ID).Scan(&personality, &capabilities, &responsibilities); e != nil {
			return b, errConflict
		}
		if b.Personality == nil {
			b.Personality = personality
		}
		if b.Capabilities == nil {
			b.Capabilities = capabilities
		}
		if b.Responsibilities == nil {
			b.Responsibilities = responsibilities
		}
	}
	if b.Personality == nil {
		b.Personality = []string{}
	}
	if b.Capabilities == nil {
		b.Capabilities = []string{}
	}
	if b.Responsibilities == nil {
		b.Responsibilities = []string{}
	}
	capJSON, _ := json.Marshal(b.Capabilities)
	respJSON, _ := json.Marshal(b.Responsibilities)
	isNew := b.ID == ""
	if isNew {
		var count int
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM bots WHERE workspace_id=$1", who.workspace).Scan(&count); e != nil {
			return b, e
		}
		if count >= 100 {
			return b, errInvalid
		}
		b.ID = newID("bot")
		b.Revision = 1
		_, e = tx.Exec(ctx, "INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities,provider_id,provider_account_id,model_id,reasoning_effort,backup_models,autonomy_mode,workspace_dir,runner_id,folder_id,avatar_color,hidden) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)", who.workspace, b.ID, b.Name, b.Nickname, b.Role, b.Instructions, b.Memory, b.Status, capJSON, respJSON, b.ProviderID, b.ProviderAccountID, b.ModelID, b.ReasoningEffort, backupsJSON, b.AutonomyMode, b.WorkspaceDir, b.RunnerID, b.FolderID, b.AvatarColor, b.Hidden)
	} else {
		tag, err := tx.Exec(ctx, "UPDATE bots SET name=$3,nickname=$4,role=$5,instructions=$6,memory=$7,status=$8,capabilities=$9,responsibilities=$10,provider_id=$12,provider_account_id=$13,model_id=$14,reasoning_effort=$15,backup_models=$16,autonomy_mode=$17,workspace_dir=$18,runner_id=$19,folder_id=$20,avatar_color=$21,hidden=$22,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND revision=$11", who.workspace, b.ID, b.Name, b.Nickname, b.Role, b.Instructions, b.Memory, b.Status, capJSON, respJSON, b.Revision, b.ProviderID, b.ProviderAccountID, b.ModelID, b.ReasoningEffort, backupsJSON, b.AutonomyMode, b.WorkspaceDir, b.RunnerID, b.FolderID, b.AvatarColor, b.Hidden)
		e = err
		if e == nil && tag.RowsAffected() != 1 {
			return b, errConflict
		}
		b.Revision++
	}
	if e != nil {
		return b, errInvalid
	}
	_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'bot.saved',$3,$4)", who.workspace, who.subject, b.ID, b.Revision)
	if e != nil {
		return b, e
	}
	if isNew && source != nil {
		// Durable creation admission survives a missing action receipt, restart,
		// random chain IDs and later archival of the created bot.
		if _, e = tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'bot.created.autonomous',$3,1)`, who.workspace, source.ID, b.ID); e != nil {
			return b, e
		}
	}
	snapshot, _ := json.Marshal(b)
	_, e = tx.Exec(ctx, "INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,'bot',$4)", who.workspace, b.ID, b.Revision, snapshot)
	if e != nil {
		return b, e
	}
	return b, nil
}
func (a *application) saveBotHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var b Bot
	if e := readBody(w, r, &b); e != nil {
		apiError(w, errInvalid)
		return
	}
	out, e := a.saveBot(r.Context(), who, b)
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, out)
}
func (a *application) saveGroup(ctx context.Context, who actor, g Group) (Group, error) {
	g.Name = strings.TrimSpace(g.Name)
	if g.Archived || g.Name == "" || len(g.Name) > 80 || len(g.Context) > 16000 || len(g.Members) < 1 || len(g.Members) > 16 {
		return g, errInvalid
	}
	bots, e := a.bots(ctx, who.workspace)
	if e != nil {
		return g, e
	}
	valid := map[string]bool{}
	for _, b := range bots {
		valid[b.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range g.Members {
		if !valid[id] || seen[id] {
			return g, errInvalid
		}
		seen[id] = true
	}
	members, _ := json.Marshal(g.Members)
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return g, e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE", who.workspace); e != nil {
		return g, e
	}
	if e = validateLiveGroupMembersTx(ctx, tx, who.workspace, g.Members); e != nil {
		return g, e
	}
	if g.ID != "" {
		var archived bool
		if e = tx.QueryRow(ctx, `SELECT COALESCE(r.snapshot->>'archived','false')='true' FROM bot_groups g LEFT JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND g.id=$2`, who.workspace, g.ID).Scan(&archived); e != nil || archived {
			return g, errInvalid
		}
	}
	// Metadata lives in the same immutable revision as the group. Old clients
	// may omit it when renaming; preserve the current hierarchy under the
	// workspace lock so parent changes and kind changes cannot race.
	if g.ID != "" && (g.Kind == "" || g.ParentID == nil) {
		var oldKind, oldParent string
		e = tx.QueryRow(ctx, `SELECT COALESCE(r.snapshot->>'kind','team'),COALESCE(r.snapshot->>'parent_id','') FROM bot_groups g LEFT JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND g.id=$2`, who.workspace, g.ID).Scan(&oldKind, &oldParent)
		if e != nil {
			return g, errInvalid
		}
		if g.Kind == "" {
			g.Kind = oldKind
		}
		if g.ParentID == nil && oldParent != "" {
			g.ParentID = &oldParent
		}
	}
	if g.Kind == "" {
		g.Kind = "team"
	}
	if g.Kind != "team" && g.Kind != "sector" {
		return g, errInvalid
	}
	if g.ParentID != nil && *g.ParentID != "" {
		if g.Kind != "team" || *g.ParentID == g.ID {
			return g, errInvalid
		}
		var kind string
		if e = tx.QueryRow(ctx, `SELECT COALESCE(r.snapshot->>'kind','team') FROM bot_groups g LEFT JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND g.id=$2 AND COALESCE(r.snapshot->>'archived','false')='false'`, who.workspace, *g.ParentID).Scan(&kind); e != nil || kind != "sector" {
			return g, errInvalid
		}
	}
	if g.ID != "" && g.Kind != "sector" {
		var children bool
		if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bot_groups g JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND r.snapshot->>'parent_id'=$2 AND COALESCE(r.snapshot->>'archived','false')='false')`, who.workspace, g.ID).Scan(&children); e != nil {
			return g, e
		}
		if children {
			return g, errInvalid
		}
	}
	if g.ID == "" {
		var count int
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM bot_groups WHERE workspace_id=$1", who.workspace).Scan(&count); e != nil {
			return g, e
		}
		if count >= 100 {
			return g, errInvalid
		}
		g.ID = newID("group")
		g.Revision = 1
		_, e = tx.Exec(ctx, "INSERT INTO bot_groups(workspace_id,id,name,context,members) VALUES($1,$2,$3,$4,$5)", who.workspace, g.ID, g.Name, g.Context, members)
	} else {
		tag, err := tx.Exec(ctx, "UPDATE bot_groups SET name=$3,context=$4,members=$5,revision=revision+1 WHERE workspace_id=$1 AND id=$2 AND revision=$6", who.workspace, g.ID, g.Name, g.Context, members, g.Revision)
		e = err
		if e == nil && tag.RowsAffected() != 1 {
			return g, errConflict
		}
		g.Revision++
	}
	if e != nil {
		return g, e
	}
	_, e = tx.Exec(ctx, "INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'group.saved',$3,$4)", who.workspace, who.subject, g.ID, g.Revision)
	if e != nil {
		return g, e
	}
	snapshot, _ := json.Marshal(g)
	_, e = tx.Exec(ctx, "INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,'group',$4)", who.workspace, g.ID, g.Revision, snapshot)
	if e != nil {
		return g, e
	}
	return g, tx.Commit(ctx)
}
func (a *application) saveGroupHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var g Group
	if readBody(w, r, &g) != nil {
		apiError(w, errInvalid)
		return
	}
	out, e := a.saveGroup(r.Context(), who, g)
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, out)
}
func (a *application) channel(ctx context.Context, ws, id string) ([]Bot, string, error) {
	bots, e := a.bots(ctx, ws)
	if e != nil {
		return nil, "", e
	}
	for _, b := range bots {
		if b.ID == id {
			return []Bot{b}, "", nil
		}
	}
	groups, e := a.groups(ctx, ws)
	if e != nil {
		return nil, "", e
	}
	for _, g := range groups {
		if g.ID == id {
			out := []Bot{}
			for _, b := range bots {
				for _, m := range g.Members {
					if b.ID == m {
						out = append(out, b)
					}
				}
			}
			return out, g.Context, nil
		}
	}
	return nil, "", errInvalid
}
func (a *application) messages(ctx context.Context, ws, channel string) ([]Message, error) {
	return a.messagesInThread(ctx, ws, channel, "main")
}
func (a *application) messagesInThread(ctx context.Context, ws, channel, threadID string) ([]Message, error) {
	threadID = normalizeThreadID(threadID)
	rows, e := a.db.pool.Query(ctx, `SELECT seq,id,channel_id,thread_id,sender_id,sender_name,role,content,thinking,tool_calls,attachments,reactions,reply_to_id,pinned,quiet,metadata,status,task_id,created_at FROM (SELECT * FROM bot_messages WHERE workspace_id=$1 AND channel_id=$2 AND thread_id=$3 AND deleted_at IS NULL ORDER BY seq DESC LIMIT 100) m ORDER BY seq`, ws, channel, threadID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if e = rows.Scan(&m.Seq, &m.ID, &m.Channel, &m.ThreadID, &m.SenderID, &m.Name, &m.Role, &m.Content, &m.Thinking, &m.ToolCalls, &m.Attachments, &m.Reactions, &m.ReplyToID, &m.Pinned, &m.Quiet, &m.Metadata, &m.Status, &m.TaskID, &m.At); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (a *application) messagesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	channel := r.URL.Query().Get("channel")
	threadID := normalizeThreadID(r.URL.Query().Get("thread"))
	if _, _, e := a.channel(r.Context(), who.workspace, channel); e != nil {
		apiError(w, e)
		return
	}
	var cursor int64
	if e := a.db.pool.QueryRow(r.Context(), "SELECT COALESCE(max(seq),0) FROM bot_events WHERE workspace_id=$1", who.workspace).Scan(&cursor); e != nil {
		apiError(w, e)
		return
	}
	out, e := a.messagesInThread(r.Context(), who.workspace, channel, threadID)
	if e != nil {
		apiError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"messages": out, "cursor": cursor, "thread_id": threadID})
}
func apiError(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, errInvalid), errors.Is(e, pgx.ErrNoRows):
		writeError(w, 400, "INVALID_REQUEST", errInvalid.Error())
	case errors.Is(e, errConflict):
		writeError(w, 409, "CONFLICT", errConflict.Error())
	default:
		fmt.Printf("workspace operation failed: %T\n", e)
		writeError(w, 503, "UNAVAILABLE", "Não foi possível concluir agora. Tente novamente.")
	}
}
