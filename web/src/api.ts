import {
	apiDelete,
	apiGet,
	apiPost,
	apiPostForm,
	newIdempotencyKey,
	parseResponse,
} from "./api-transport";
import type {
	Attachment,
	AuthConfig,
	Bot,
	BrowserHandoff,
	BrowserProfile,
	BrowserTabInfo,
	ComputerPermissions,
	ComputerWindowInfo,
	FileContentResponse,
	FileEntry,
	FolderItem,
	GitDiffResponse,
	GithubWriteReceipt,
	Group,
	MarketplaceInstall,
	MarketplaceListing,
	Message,
	ProviderAccount,
	ProviderAdapterSpec,
	ProviderCatalog,
	ProviderDiagnostics,
	QueueItem,
	RunnerNode,
	Skill,
	SkillPack,
	SkillRevision,
	ThreadItem,
	WorkflowFolder,
	WorkflowVersion,
	WorkspaceSettings,
	WorkspaceSnapshot,
} from "./types";

export {
	ApiError,
	apiDelete,
	apiGet,
	apiPost,
	newIdempotencyKey,
} from "./api-transport";

export async function apiUpload(
	botId: string,
	file: File,
): Promise<Attachment & { full_path?: string }> {
	const form = new FormData();
	form.append("file", file);
	return apiPostForm<Attachment & { full_path?: string }>(
		`/api/bots/${encodeURIComponent(botId)}/files/upload`,
		form,
	);
}

export async function fetchAuthConfig(): Promise<AuthConfig> {
	return apiGet<AuthConfig>("/api/auth/config");
}

export async function ensureLocalAuth(): Promise<AuthConfig> {
	const cfg = await fetchAuthConfig();
	if (cfg.local_mode) {
		await apiPost("/api/auth/local", {});
	}
	return cfg;
}

export function fetchWorkspace(): Promise<WorkspaceSnapshot> {
	return apiGet<WorkspaceSnapshot>("/api/workspace");
}

export function fetchMessages(
	channelId: string,
	threadId = "main",
): Promise<{ messages: Message[] }> {
	const params = new URLSearchParams({
		channel: channelId,
		thread: threadId || "main",
	});
	return apiGet<{ messages: Message[] }>(`/api/messages?${params.toString()}`);
}

export function sendMessage(input: {
	channel_id: string;
	thread_id?: string;
	content: string;
	attachments?: Attachment[];
	reply_to_id?: string;
}): Promise<{ task_ids: string[] }> {
	const payload: Record<string, unknown> = {
		channel_id: input.channel_id,
		thread_id: input.thread_id || "main",
		content: input.content,
	};
	if (input.attachments && input.attachments.length > 0) {
		payload.attachments = input.attachments;
	}
	if (input.reply_to_id) {
		payload.reply_to_id = input.reply_to_id;
	}
	return apiPost<{ task_ids: string[] }>("/api/messages", payload, {
		"Idempotency-Key": newIdempotencyKey("send"),
	});
}

export function enqueueOrSteer(input: {
	channel_id: string;
	thread_id?: string;
	bot_id?: string;
	content: string;
	attachments?: Attachment[];
	mode: "queue" | "steer";
}): Promise<{ id?: string; status?: string; steered?: boolean }> {
	const payload: Record<string, unknown> = {
		channel_id: input.channel_id,
		thread_id: input.thread_id || "main",
		bot_id: input.bot_id || input.channel_id,
		content: input.content,
		mode: input.mode,
	};
	if (input.attachments && input.attachments.length > 0) {
		payload.attachments = input.attachments;
	}
	return apiPost("/api/queue", payload);
}

export function queueAction(
	id: string,
	action: "pause" | "resume" | "steer",
): Promise<{ ok: boolean }> {
	return apiPost(`/api/queue/${encodeURIComponent(id)}/${action}`);
}

export function removeQueueItem(id: string): Promise<{ cancelled: boolean }> {
	return apiDelete(`/api/queue/${encodeURIComponent(id)}`);
}

export function listQueue(
	channelId?: string,
	threadId?: string,
): Promise<{ queue: QueueItem[] }> {
	const params = new URLSearchParams();
	if (channelId) params.set("channel", channelId);
	if (threadId) params.set("thread", threadId);
	return apiGet(`/api/queue?${params.toString()}`);
}

export function cancelTask(taskId: string): Promise<{ cancelled: boolean }> {
	return apiPost(`/api/tasks/${encodeURIComponent(taskId)}/cancel`);
}

export function approvalAction(
	approvalId: string,
	action: "approve" | "deny",
): Promise<unknown> {
	return apiPost(
		`/api/approvals/${encodeURIComponent(approvalId)}/${action}`,
		{},
	);
}

export function buildBotSavePayload(
	bot: Partial<Bot> & { name: string; nickname: string },
) {
	return {
		id: bot.id || "",
		name: bot.name,
		nickname: bot.nickname,
		role: bot.role ?? "",
		instructions: bot.instructions ?? "",
		memory: bot.memory ?? "",
		status: bot.status || "active",
		revision: bot.revision ?? 0,
		capabilities: bot.capabilities ?? [],
		responsibilities: bot.responsibilities ?? [],
		personality: bot.personality ?? [],
		provider_id: bot.provider_id || "ciatto_ai",
		provider_account_id: bot.provider_account_id || "default",
		model_id: bot.model_id ?? "",
		reasoning_effort: bot.reasoning_effort ?? "",
		backup_models: bot.backup_models ?? [],
		autonomy_mode: bot.autonomy_mode || "autonomous",
		workspace_dir: bot.workspace_dir ?? "",
		runner_id: bot.runner_id ?? "",
		folder_id: bot.folder_id ?? "",
		avatar_color: bot.avatar_color ?? "",
		hidden: Boolean(bot.hidden),
	};
}

export function saveBot(
	bot: Partial<Bot> & { name: string; nickname: string },
): Promise<Bot> {
	return apiPost<Bot>("/api/bots", buildBotSavePayload(bot));
}

export function generateBotProfile(input: {
	prompt: string;
	provider_id?: string;
	account_id?: string;
	model_id?: string;
}): Promise<Bot> {
	return apiPost<Bot>("/api/bots/generate-profile", {
		prompt: input.prompt,
		provider_id: input.provider_id ?? "",
		account_id: input.account_id ?? "",
		model_id: input.model_id ?? "",
	});
}

export function saveGroup(
	group: Partial<Group> & { name: string; members: string[] },
): Promise<Group> {
	return apiPost<Group>("/api/groups", {
		id: group.id || "",
		name: group.name,
		context: group.context ?? "",
		members: group.members,
		revision: group.revision ?? 0,
		kind: group.kind || "team",
		parent_id: group.parent_id ?? null,
	});
}

export function compactBotContext(
	botId: string,
	channelId: string,
	threadId = "main",
): Promise<{ compacted: boolean }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/compact`, {
		channel_id: channelId,
		thread_id: threadId,
	});
}

export function resetBotContext(
	botId: string,
	channelId: string,
	threadId = "main",
): Promise<{ reset: boolean }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/reset-context`, {
		channel_id: channelId,
		thread_id: threadId,
	});
}

export function listBotThreads(
	botId: string,
): Promise<{ threads: ThreadItem[] }> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/threads`);
}

export function createBotThread(
	botId: string,
	channelId: string,
	title: string,
): Promise<ThreadItem> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/threads`, {
		channel_id: channelId,
		title,
	});
}

export function archiveThread(
	threadId: string,
): Promise<{ archived: boolean }> {
	return apiPost(`/api/threads/${encodeURIComponent(threadId)}/archive`);
}

export function listBotFiles(
	botId: string,
	path = "",
): Promise<{ workspace_dir?: string; path: string; entries: FileEntry[] }> {
	const params = new URLSearchParams();
	if (path) params.set("path", path);
	return apiGet(
		`/api/bots/${encodeURIComponent(botId)}/files?${params.toString()}`,
	);
}

export function readBotFileContent(
	botId: string,
	path: string,
): Promise<FileContentResponse> {
	const params = new URLSearchParams({ path });
	return apiGet(
		`/api/bots/${encodeURIComponent(botId)}/files/content?${params.toString()}`,
	);
}

export function fetchBotGitDiff(botId: string): Promise<GitDiffResponse> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/git-diff`);
}

export function searchMessages(
	query: string,
	channelId?: string,
): Promise<{ messages: Message[] }> {
	const params = new URLSearchParams({ q: query });
	if (channelId) params.set("channel", channelId);
	return apiGet(`/api/messages/search?${params.toString()}`);
}

export function reactMessage(
	messageId: string,
	emoji: string,
): Promise<{ reactions: Array<{ emoji: string; users: string[] }> }> {
	return apiPost(`/api/messages/${encodeURIComponent(messageId)}/react`, {
		emoji,
	});
}

export function pinMessage(
	messageId: string,
	pinned: boolean,
): Promise<{ pinned: boolean }> {
	return apiPost(`/api/messages/${encodeURIComponent(messageId)}/pin`, {
		pinned,
	});
}

export function deleteMessage(
	messageId: string,
): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/messages/${encodeURIComponent(messageId)}`);
}

export function saveSkillFromMessage(messageId: string): Promise<unknown> {
	return apiPost(`/api/messages/${encodeURIComponent(messageId)}/save-skill`);
}

export function markChannelRead(
	channelId: string,
): Promise<{ channel_id: string; last_read_seq: number }> {
	return apiPost(`/api/channels/${encodeURIComponent(channelId)}/read`);
}

export function saveFolder(folder: {
	id?: string;
	name: string;
	color: string;
	sort_order?: number;
}): Promise<FolderItem> {
	return apiPost("/api/folders", {
		id: folder.id || "",
		name: folder.name,
		color: folder.color || "#00d084",
		sort_order: folder.sort_order ?? 0,
	});
}

export function deleteFolder(folderId: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/folders/${encodeURIComponent(folderId)}`);
}

export function saveWorkspaceSettings(
	settings: WorkspaceSettings,
): Promise<WorkspaceSettings> {
	return apiPost("/api/workspace/settings", {
		autonomy_default: settings.autonomy_default || "autonomous",
		memory_review_interval: Number(settings.memory_review_interval) || 20,
		default_provider_id: settings.default_provider_id ?? "",
		default_model_id: settings.default_model_id ?? "",
		theme: settings.theme || "system",
		custom_theme_json: settings.custom_theme_json ?? "",
	});
}

export function fetchProvidersCatalog(): Promise<ProviderCatalog> {
	return apiGet("/api/providers");
}

export function installCodexCLI(): Promise<{
	installed: boolean;
	binary_path: string;
	version: string;
}> {
	return apiPost("/api/providers/codex/install");
}

export function saveProviderAccount(
	providerId: string,
	input: {
		id?: string;
		label: string;
		email?: string;
		auth_method?: string;
		state_dir?: string;
		endpoint_url?: string;
		command?: string;
		args?: string[];
		api_key?: string;
		env?: Record<string, string>;
		priority?: number;
		enabled?: boolean;
	},
): Promise<ProviderAccount> {
	return apiPost(`/api/providers/${encodeURIComponent(providerId)}/accounts`, {
		id: input.id ?? "",
		label: input.label,
		email: input.email ?? "",
		auth_method: input.auth_method ?? "",
		state_dir: input.state_dir ?? "",
		endpoint_url: input.endpoint_url ?? "",
		command: input.command ?? "",
		args: input.args ?? [],
		api_key: input.api_key ?? "",
		env: input.env ?? {},
		priority: input.priority ?? 0,
		enabled: input.enabled ?? true,
	});
}

export function deleteProviderAccount(
	providerId: string,
	accountId: string,
): Promise<{ deleted: boolean }> {
	return apiDelete(
		`/api/providers/${encodeURIComponent(providerId)}/accounts/${encodeURIComponent(accountId)}`,
	);
}

export function signInProviderAccount(
	providerId: string,
	accountId: string,
	input: { method?: string; api_key?: string } = {},
): Promise<{
	auth_url?: string;
	user_code?: string;
	instructions?: string;
	completed?: boolean;
	message?: string;
}> {
	return apiPost(
		`/api/providers/${encodeURIComponent(providerId)}/accounts/${encodeURIComponent(accountId)}/signin`,
		{
			method: input.method ?? "",
			api_key: input.api_key ?? "",
		},
	);
}

export function testProviderAccount(
	providerId: string,
	accountId: string,
): Promise<{
	status?: {
		logged_in: boolean;
		email?: string;
		plan_type?: string;
		auth_method?: string;
	};
	models?: unknown[];
	error?: string;
}> {
	return apiPost(
		`/api/providers/${encodeURIComponent(providerId)}/accounts/${encodeURIComponent(accountId)}/test`,
	);
}

export function fetchRunners(): Promise<{ runners: RunnerNode[] }> {
	return apiGet("/api/runners");
}

export function pairRunner(
	name: string,
): Promise<{ id: string; name: string; token: string; command: string }> {
	return apiPost("/api/runners/pair", { name });
}

export function deleteRunner(runnerId: string): Promise<{ revoked: boolean }> {
	return apiDelete(`/api/runners/${encodeURIComponent(runnerId)}`);
}

import type {
	APITokenItem,
	BrowserScreenshot,
	BrowserStatus,
	ComputerScreenshot,
	ComputerStatus,
	CRMContact,
	CRMInteraction,
	ExternalChannel,
	ExternalMessage,
	VaultCredential,
	WorkflowEdge,
	WorkflowItem,
	WorkflowNode,
	WorkflowRun,
} from "./types";

// Phase 4: Browser, Live View & Credential Vault

export function fetchBrowserStatus(botId: string): Promise<BrowserStatus> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/browser/status`);
}

export function openBrowser(
	botId: string,
	url = "",
	headed = false,
): Promise<BrowserStatus> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/open`, {
		url,
		headed,
	});
}

export function navigateBrowser(
	botId: string,
	url: string,
): Promise<BrowserStatus> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/navigate`, {
		url,
	});
}

export function browserAction(
	botId: string,
	payload: {
		action:
			| "click"
			| "scroll"
			| "type"
			| "key"
			| "back"
			| "reload"
			| "eval"
			| "snapshot";
		x?: number;
		y?: number;
		delta_x?: number;
		delta_y?: number;
		text?: string;
		key?: string;
		script?: string;
	},
): Promise<unknown> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/action`, {
		action: payload.action,
		x: payload.x ?? 0,
		y: payload.y ?? 0,
		delta_x: payload.delta_x ?? 0,
		delta_y: payload.delta_y ?? 0,
		text: payload.text ?? "",
		key: payload.key ?? "",
		script: payload.script ?? "",
	});
}

export function fetchBrowserScreenshot(
	botId: string,
): Promise<BrowserScreenshot> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/browser/screenshot`);
}

export function closeBrowser(botId: string): Promise<{ closed: boolean }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/close`);
}

export function autofillBrowserVault(
	botId: string,
	credentialId: string,
): Promise<{ filled_fields: number }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/autofill`, {
		credential_id: credentialId,
	});
}

export function listVaultCredentials(
	botId = "",
): Promise<{ credentials: VaultCredential[] }> {
	const params = new URLSearchParams();
	if (botId) params.set("bot_id", botId);
	return apiGet(`/api/vault?${params.toString()}`);
}

export function saveVaultCredential(input: {
	id?: string;
	bot_id?: string;
	domain: string;
	label: string;
	username: string;
	secret: string;
	totp?: string;
	notes?: string;
}): Promise<VaultCredential> {
	return apiPost("/api/vault", {
		id: input.id ?? "",
		bot_id: input.bot_id ?? "",
		domain: input.domain,
		label: input.label,
		username: input.username,
		secret: input.secret,
		totp: input.totp ?? "",
		notes: input.notes ?? "",
	});
}

export function deleteVaultCredential(
	id: string,
): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/vault/${encodeURIComponent(id)}`);
}

// Phase 5: Workflows DAG & Local API Tokens

export function listWorkflows(): Promise<{ workflows: WorkflowItem[] }> {
	return apiGet("/api/workflows");
}

export function saveWorkflow(input: {
	id?: string;
	name: string;
	description?: string;
	bot_id?: string;
	folder_id?: string;
	enabled?: boolean;
	trigger_kind: string;
	trigger_config?: Record<string, unknown>;
	quiet_rules?: Record<string, unknown>;
	github_config?: Record<string, unknown>;
	change_note?: string;
	nodes: WorkflowNode[];
	edges: WorkflowEdge[];
}): Promise<{
	workflow?: WorkflowItem;
	webhook_secret?: string;
	github_webhook_secret?: string;
}> {
	return apiPost("/api/workflows", {
		id: input.id ?? "",
		name: input.name,
		description: input.description ?? "",
		bot_id: input.bot_id ?? "",
		folder_id: input.folder_id ?? "",
		enabled: input.enabled ?? true,
		trigger_kind: input.trigger_kind || "manual",
		trigger_config: input.trigger_config ?? {},
		quiet_rules: input.quiet_rules ?? {},
		github_config: input.github_config ?? {},
		change_note: input.change_note ?? "",
		nodes: input.nodes,
		edges: input.edges,
	});
}

export function deleteWorkflow(id: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/workflows/${encodeURIComponent(id)}`);
}

export function runWorkflow(
	id: string,
	input: Record<string, unknown> = {},
): Promise<WorkflowRun> {
	return apiPost(`/api/workflows/${encodeURIComponent(id)}/run`, { input });
}

export function listWorkflowRuns(id: string): Promise<{
	runs: WorkflowRun[];
	github_write_receipts?: GithubWriteReceipt[];
}> {
	return apiGet(`/api/workflows/${encodeURIComponent(id)}/runs`);
}

export function reconcileGithubWrite(
	workflowId: string,
	input: {
		approval_run_id: string;
		node_id: string;
		request_hash: string;
		issue_number: number;
		external_id: string;
		page: number;
	},
): Promise<GithubWriteReceipt> {
	return apiPost(
		`/api/workflows/${encodeURIComponent(workflowId)}/github-receipts/reconcile`,
		input,
	);
}

export function listAPITokens(): Promise<{ tokens: APITokenItem[] }> {
	return apiGet("/api/tokens");
}

export function createAPIToken(
	name: string,
	scopes = ["read", "write"],
): Promise<{ id: string; name: string; token: string }> {
	return apiPost("/api/tokens", { name, scopes });
}

export function revokeAPIToken(id: string): Promise<{ revoked: boolean }> {
	return apiDelete(`/api/tokens/${encodeURIComponent(id)}`);
}

// Phase 6: External Channels & CRM

export function listExternalChannels(): Promise<{
	channels: ExternalChannel[];
}> {
	return apiGet("/api/external-channels");
}

export function saveExternalChannel(input: {
	id?: string;
	platform: string;
	label: string;
	bot_id?: string;
	channel_id?: string;
	enabled?: boolean;
	token?: string;
	signing_secret?: string;
	verify_token?: string;
	endpoint_url?: string;
	phone_number_id?: string;
	target_channel_id?: string;
	owner_external_id?: string;
	allow_delegation?: boolean;
}): Promise<{ id: string; platform: string; webhook_url: string }> {
	return apiPost("/api/external-channels", {
		id: input.id ?? "",
		platform: input.platform,
		label: input.label,
		bot_id: input.bot_id ?? "ciatto",
		channel_id: input.channel_id ?? input.bot_id ?? "ciatto",
		enabled: input.enabled ?? true,
		token: input.token ?? "",
		signing_secret: input.signing_secret ?? "",
		verify_token: input.verify_token ?? "",
		endpoint_url: input.endpoint_url ?? "",
		phone_number_id: input.phone_number_id ?? "",
		target_channel_id: input.target_channel_id ?? "",
		owner_external_id: input.owner_external_id ?? "",
		allow_delegation: Boolean(input.allow_delegation),
	});
}

export function deleteExternalChannel(
	id: string,
): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/external-channels/${encodeURIComponent(id)}`);
}

export function testExternalChannel(
	id: string,
	recipient: string,
	message: string,
): Promise<{ sent: boolean }> {
	return apiPost(`/api/external-channels/${encodeURIComponent(id)}/test`, {
		recipient,
		message,
	});
}

export function listExternalChannelMessages(
	id: string,
): Promise<{ messages: ExternalMessage[] }> {
	return apiGet(`/api/external-channels/${encodeURIComponent(id)}/messages`);
}

export function listCRMContacts(
	query = "",
	stage = "",
): Promise<{ contacts: CRMContact[] }> {
	const params = new URLSearchParams();
	if (query) params.set("q", query);
	if (stage) params.set("stage", stage);
	return apiGet(`/api/crm/contacts?${params.toString()}`);
}

export function saveCRMContact(input: {
	id?: string;
	name: string;
	email?: string;
	phone?: string;
	company?: string;
	stage?: string;
	tags?: string[];
	external_handles?: Record<string, string>;
	notes?: string;
	owner_bot_id?: string;
}): Promise<CRMContact> {
	return apiPost("/api/crm/contacts", {
		id: input.id ?? "",
		name: input.name,
		email: input.email ?? "",
		phone: input.phone ?? "",
		company: input.company ?? "",
		stage: input.stage || "lead",
		tags: input.tags ?? [],
		external_handles: input.external_handles ?? {},
		notes: input.notes ?? "",
		owner_bot_id: input.owner_bot_id ?? "",
	});
}

export function deleteCRMContact(id: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/crm/contacts/${encodeURIComponent(id)}`);
}

export function listCRMInteractions(
	contactId: string,
): Promise<{ interactions: CRMInteraction[] }> {
	return apiGet(
		`/api/crm/contacts/${encodeURIComponent(contactId)}/interactions`,
	);
}

export function createCRMInteraction(
	contactId: string,
	input: {
		channel?: string;
		direction?: string;
		summary: string;
		sentiment?: string;
	},
): Promise<CRMInteraction> {
	return apiPost(
		`/api/crm/contacts/${encodeURIComponent(contactId)}/interactions`,
		{
			channel: input.channel || "note",
			direction: input.direction || "outbound",
			summary: input.summary,
			sentiment: input.sentiment || "neutral",
		},
	);
}

// Phase 7: Computer Use

export function fetchComputerStatus(runnerId = ""): Promise<ComputerStatus> {
	const params = new URLSearchParams();
	if (runnerId) params.set("runner_id", runnerId);
	return apiGet(`/api/computer/status?${params.toString()}`);
}

export function fetchComputerScreenshot(
	runnerId = "",
): Promise<ComputerScreenshot> {
	const params = new URLSearchParams();
	if (runnerId) params.set("runner_id", runnerId);
	return apiGet(`/api/computer/screenshot?${params.toString()}`);
}

export function performComputerAction(payload: {
	runner_id?: string;
	action: "click" | "type" | "key" | "open_app" | "active_window";
	x?: number;
	y?: number;
	text?: string;
	key?: string;
	app_name?: string;
}): Promise<{ ok: boolean; output?: string }> {
	return apiPost("/api/computer/action", {
		runner_id: payload.runner_id ?? "",
		action: payload.action,
		x: payload.x ?? 0,
		y: payload.y ?? 0,
		text: payload.text ?? "",
		key: payload.key ?? "",
		app_name: payload.app_name ?? "",
	});
}

// v3.0 Stage 1: Marketplace, Skill Revisions, Packs, Deep Links & Importers

export function listMarketplace(params?: {
	kind?: string;
	category?: string;
	q?: string;
}): Promise<{ listings: MarketplaceListing[] }> {
	const qs = new URLSearchParams();
	if (params?.kind) qs.set("kind", params.kind);
	if (params?.category) qs.set("category", params.category);
	if (params?.q) qs.set("q", params.q);
	return apiGet(`/api/marketplace?${qs.toString()}`);
}

export function getMarketplaceListing(
	slug: string,
): Promise<{ listing: MarketplaceListing }> {
	return apiGet(`/api/marketplace/${encodeURIComponent(slug)}`);
}

export function publishMarketplaceListing(input: {
	slug?: string;
	kind: string;
	title?: string;
	summary?: string;
	description?: string;
	category?: string;
	visibility?: string;
	version?: string;
	price_cents?: number;
	bot_id?: string;
	skill_id?: string;
}): Promise<{
	listing: MarketplaceListing;
	share_url: string;
	deep_link_uri: string;
}> {
	return apiPost("/api/marketplace/publish", input);
}

export function installMarketplaceListing(
	slug: string,
	input: {
		target_bot_id?: string;
		nickname?: string;
		granted_permissions?: string[];
		auto_update?: boolean;
	} = {},
): Promise<{
	install_id: string;
	listing_slug: string;
	installed_bot?: Bot;
	installed_skills?: Skill[];
	installed_plugin_id?: string;
}> {
	return apiPost(`/api/marketplace/${encodeURIComponent(slug)}/install`, input);
}

export function listMarketplaceInstalls(): Promise<{
	installs: MarketplaceInstall[];
}> {
	return apiGet("/api/marketplace/installs");
}

export function updateMarketplaceInstall(
	id: string,
	force = false,
): Promise<{ updated: boolean; version: string }> {
	return apiPost(`/api/marketplace/installs/${encodeURIComponent(id)}/update`, {
		force,
	});
}

export function resolveDeepLink(
	kind: string,
	id: string,
): Promise<{
	kind: string;
	target_view: string;
	item?: MarketplaceListing;
	channel_id?: string;
	skill_id?: string;
	workflow_id?: string;
}> {
	return apiGet(
		`/api/open/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
	);
}

export function listSkillRevisions(
	skillId: string,
): Promise<{ skill_id: string; revisions: SkillRevision[] }> {
	return apiGet(`/api/skills/${encodeURIComponent(skillId)}/revisions`);
}

export function reviseSkill(
	skillId: string,
	description: string,
	procedure: string,
): Promise<Skill> {
	return apiPost(`/api/skills/${encodeURIComponent(skillId)}/revise`, {
		description,
		procedure,
	});
}

export function restoreSkillRevision(
	skillId: string,
	revision: number,
): Promise<{ restored_from: number; skill: Skill }> {
	return apiPost(
		`/api/skills/${encodeURIComponent(skillId)}/revisions/${revision}/restore`,
		{},
	);
}

export function listSkillPacks(): Promise<{ skill_packs: SkillPack[] }> {
	return apiGet("/api/skill-packs");
}

export async function importGrokZipFile(
	file: File,
	nickname = "",
): Promise<{ bot: Bot; skills: Skill[]; warnings?: string[] }> {
	const form = new FormData();
	form.append("file", file);
	if (nickname) form.append("nickname", nickname);
	return apiPostForm("/api/import/grok-zip", form, {
		code: "IMPORT_FAILED",
		message: "Falha ao importar ZIP.",
	});
}

export function exportInstanceJson(includeHistory: boolean): Promise<{
	file_name: string;
	bot_count: number;
	skill_count: number;
	message_count: number;
	zip_base64: string;
}> {
	return apiPost("/api/instance/export", {
		include_history: includeHistory,
		format: "json",
	});
}

export async function importInstanceZipFile(file: File): Promise<{
	imported: boolean;
	imported_bots: number;
	imported_skills: number;
	imported_messages: number;
}> {
	const form = new FormData();
	form.append("file", file);
	return apiPostForm("/api/instance/import", form, {
		code: "IMPORT_FAILED",
		message: "Falha ao importar instância.",
	});
}

// v3.0 Stage 2: Managed Provider Runtimes, Advanced Browser & Granular Computer Use

export function fetchProvidersCatalogV3(): Promise<
	ProviderCatalog & {
		adapters: ProviderAdapterSpec[];
		runtimes: Record<
			string,
			{
				active_version?: string;
				installed_versions?: string[];
				install_status?: string;
				provider_settings?: Record<string, unknown>;
			}
		>;
	}
> {
	return apiGet("/api/providers/catalog");
}

export function installProviderRuntime(
	providerId: string,
	version = "",
): Promise<{ installed: boolean; version: string; binary_path: string }> {
	return apiPost(
		`/api/providers/${encodeURIComponent(providerId)}/runtime/install`,
		{ version },
	);
}

export function switchProviderRuntime(
	providerId: string,
	version: string,
): Promise<{ switched: boolean; version: string }> {
	return apiPost(
		`/api/providers/${encodeURIComponent(providerId)}/runtime/switch`,
		{ version },
	);
}

export function diagnoseProvider(
	providerId: string,
): Promise<{ diagnostics: ProviderDiagnostics }> {
	return apiGet(`/api/providers/${encodeURIComponent(providerId)}/diagnostics`);
}

export function saveProviderSettings(
	providerId: string,
	settings: Record<string, unknown>,
): Promise<{ provider_id: string }> {
	return apiPost(`/api/providers/${encodeURIComponent(providerId)}/settings`, {
		settings,
	});
}

export function listBrowserProfiles(): Promise<{ profiles: BrowserProfile[] }> {
	return apiGet("/api/browser/profiles");
}

export function saveBrowserProfile(
	profile: Partial<BrowserProfile> & { name: string },
): Promise<BrowserProfile> {
	return apiPost("/api/browser/profiles", profile);
}

export function listBrowserTabs(
	botId: string,
): Promise<{ tabs: BrowserTabInfo[] }> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/browser/tabs`);
}

export function newBrowserTab(
	botId: string,
	url = "",
): Promise<{ tab: BrowserTabInfo }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/tabs`, {
		url,
	});
}

export function activateBrowserTab(
	botId: string,
	tabId: string,
): Promise<{ activated: boolean }> {
	return apiPost(
		`/api/bots/${encodeURIComponent(botId)}/browser/tabs/${encodeURIComponent(tabId)}/activate`,
		{},
	);
}

export function suspendIdleBrowserTabs(
	botId: string,
): Promise<{ suspended_count: number }> {
	return apiPost(
		`/api/bots/${encodeURIComponent(botId)}/browser/tabs/suspend`,
		{},
	);
}

export function startBrowserRecording(
	botId: string,
	name: string,
	startUrl: string,
	profileId = "",
): Promise<{ id: string; status: string }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/recordings`, {
		name,
		start_url: startUrl,
		profile_id: profileId,
	});
}

export function addBrowserRecordingStep(
	botId: string,
	recId: string,
	step: {
		action: string;
		url?: string;
		x?: number;
		y?: number;
		text?: string;
		selector?: string;
	},
): Promise<{ step_count: number }> {
	return apiPost(
		`/api/bots/${encodeURIComponent(botId)}/browser/recordings/${encodeURIComponent(recId)}/step`,
		step,
	);
}

export function convertBrowserRecordingToWorkflow(
	botId: string,
	recId: string,
): Promise<{ workflow_id: string; name: string }> {
	return apiPost(
		`/api/bots/${encodeURIComponent(botId)}/browser/recordings/${encodeURIComponent(recId)}/to-workflow`,
		{},
	);
}

export function handleBrowserDialog(
	botId: string,
	accept: boolean,
	promptText = "",
): Promise<{ handled: boolean }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/dialog`, {
		accept,
		prompt_text: promptText,
	});
}

export function listBrowserHandoffs(
	botId: string,
): Promise<{ handoffs: BrowserHandoff[] }> {
	return apiGet(`/api/bots/${encodeURIComponent(botId)}/browser/handoffs`);
}

export function createBrowserHandoff(
	botId: string,
	reason: string,
	message: string,
	url = "",
): Promise<{ id: string; status: string }> {
	return apiPost(`/api/bots/${encodeURIComponent(botId)}/browser/handoffs`, {
		reason,
		message,
		url,
	});
}

export function resolveBrowserHandoff(
	botId: string,
	hid: string,
	status = "resolved",
): Promise<{ id: string; status: string }> {
	return apiPost(
		`/api/bots/${encodeURIComponent(botId)}/browser/handoffs/${encodeURIComponent(hid)}/resolve`,
		{ status },
	);
}

export function listComputerWindows(): Promise<{
	windows: ComputerWindowInfo[];
}> {
	return apiGet("/api/computer/windows");
}

export function fetchComputerPermissions(): Promise<{
	policy: ComputerPermissions;
}> {
	return apiGet("/api/computer/permissions");
}

export function saveComputerPermissions(
	policy: ComputerPermissions,
): Promise<{ policy: ComputerPermissions }> {
	return apiPost("/api/computer/permissions", policy);
}

// v3.0 Stage 3: Workflow Versioning, Folders, Resume/Approval & Team Channel Orchestration

export function listWorkflowVersions(
	id: string,
): Promise<{ versions: WorkflowVersion[] }> {
	return apiGet(`/api/workflows/${encodeURIComponent(id)}/versions`);
}

export function restoreWorkflowVersion(
	id: string,
	version: number,
): Promise<{ restored_from: number; current_version: number }> {
	return apiPost(
		`/api/workflows/${encodeURIComponent(id)}/versions/${version}/restore`,
		{},
	);
}

export function listWorkflowFolders(): Promise<{ folders: WorkflowFolder[] }> {
	return apiGet("/api/workflow-folders");
}

export function saveWorkflowFolder(
	name: string,
	id = "",
): Promise<WorkflowFolder> {
	return apiPost("/api/workflow-folders", { id, name });
}

export function resumeWorkflowRun(
	id: string,
	runId: string,
): Promise<WorkflowRun> {
	return apiPost(
		`/api/workflows/${encodeURIComponent(id)}/runs/${encodeURIComponent(runId)}/resume`,
		{},
	);
}

export function approveWorkflowRun(
	id: string,
	runId: string,
	approved: boolean,
	requestHash = "",
): Promise<WorkflowRun> {
	return apiPost(
		`/api/workflows/${encodeURIComponent(id)}/runs/${encodeURIComponent(runId)}/approve`,
		{ approved, request_hash: requestHash },
	);
}

export function delegateGroupTask(
	groupId: string,
	toBotId: string,
	objective: string,
): Promise<{ delegated: boolean; task_ids: string[] }> {
	return apiPost(`/api/groups/${encodeURIComponent(groupId)}/delegate`, {
		to_bot_id: toBotId,
		objective,
	});
}

export function transferAgentFile(input: {
	from_bot_id: string;
	to_bot_id: string;
	file_name: string;
	content: string;
	note?: string;
}): Promise<{ id: string; sha256: string }> {
	return apiPost("/api/agents/transfers", input);
}

// v3.0 Stage 4: QR Pairing, Host Manager, Extension Bridge, WebRTC & Auto-Updater

export function listPairingInvites(): Promise<{
	invites: import("./types").PairingInvite[];
}> {
	return apiGet("/api/pairing/invites");
}

export function createPairingInvite(input: {
	kind: string;
	label?: string;
	ttl_minutes?: number;
}): Promise<import("./types").PairingInvite> {
	return apiPost("/api/pairing/invites", input);
}

export function deletePairingInvite(id: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/pairing/invites/${encodeURIComponent(id)}`);
}

export function listHosts(): Promise<{
	hosts: import("./types").HostServer[];
}> {
	return apiGet("/api/hosts");
}

export function saveHost(input: {
	id?: string;
	name: string;
	base_url: string;
	auth_token?: string;
}): Promise<import("./types").HostServer> {
	return apiPost("/api/hosts", input);
}

export function deleteHost(id: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/hosts/${encodeURIComponent(id)}`);
}

export function checkHostHealth(
	id: string,
): Promise<import("./types").HostServer> {
	return apiPost(`/api/hosts/${encodeURIComponent(id)}/health`, {});
}

export function getExtensionTabs(): Promise<import("./types").ExtensionStatus> {
	return apiGet("/api/extension/tabs");
}

export function sendExtensionCommand(input: {
	tab_id?: number;
	action: string;
	selector?: string;
	text?: string;
	url?: string;
}): Promise<{
	ok: boolean;
	command_id: string;
	completed: boolean;
	result?: unknown;
}> {
	return apiPost("/api/extension/commands", input);
}

export function postWebRTCSignal(
	sessionId: string,
	senderRole: string,
	signalType: string,
	payload: unknown = {},
): Promise<{ ok: boolean; seq: number }> {
	return apiPost(
		`/api/webrtc/sessions/${encodeURIComponent(sessionId)}/signal`,
		{
			sender_role: senderRole,
			signal_type: signalType,
			payload,
		},
	);
}

export function checkSystemUpdate(channel = "stable"): Promise<{
	check: import("./types").UpdateCheckResult;
	platform: string;
	arch: string;
}> {
	return apiGet(
		`/api/system/update/check?channel=${encodeURIComponent(channel)}`,
	);
}

// v3.0 Stage 5: Voice/Media, Branching, Side-Ask, Shared Tables, Storage, Diagnostics & Local Themes

export function forkMessage(
	messageId: string,
	title = "",
): Promise<{
	branch: { id: string; branch_thread_id: string };
	thread: import("./types").ThreadItem;
}> {
	return apiPost(`/api/messages/${encodeURIComponent(messageId)}/fork`, {
		title,
	});
}

export function sideAsk(input: {
	bot_id?: string;
	channel_id?: string;
	thread_id?: string;
	question: string;
	context_excerpt?: string;
}): Promise<{ ephemeral: boolean; answer: string; model?: string }> {
	return apiPost("/api/side-ask", input);
}

export function transcribeAudio(input: {
	audio_base64: string;
	mime_type: string;
	locale?: string;
	text_hint?: string;
	bot_id?: string;
}): Promise<{ asset_id: string; transcript: string }> {
	return apiPost("/api/media/transcribe", input);
}

export function generateVideoAsset(input: {
	bot_id?: string;
	prompt: string;
	duration_sec?: number;
	aspect_ratio?: string;
}): Promise<{ id: string; file_url: string; status: string }> {
	return apiPost("/api/media/generate-video", input);
}

export function listSharedTables(): Promise<{
	tables: import("./types").SharedTable[];
}> {
	return apiGet("/api/tables");
}

export function saveSharedTable(input: {
	id?: string;
	name: string;
	description?: string;
	schema_json: import("./types").SharedTableColumn[];
}): Promise<import("./types").SharedTable> {
	return apiPost("/api/tables", input);
}

export function upsertSharedTableRow(
	tableId: string,
	values: Record<string, unknown>,
	rowId = "",
): Promise<{
	row_id: string;
	revision: number;
	rows: Array<Record<string, unknown>>;
}> {
	return apiPost(`/api/tables/${encodeURIComponent(tableId)}/rows`, {
		row_id: rowId,
		values,
	});
}

export function deleteSharedTable(id: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/tables/${encodeURIComponent(id)}`);
}

export function getStorageSummary(): Promise<import("./types").StorageSummary> {
	return apiGet("/api/system/storage");
}

export function cleanupStorage(
	olderThanDays?: number,
): Promise<{ ok: boolean; removed_count: number; freed_bytes: number }> {
	return apiPost(
		"/api/system/storage/cleanup",
		olderThanDays !== undefined ? { older_than_days: olderThanDays } : {},
	);
}

export function listLocalThemes(): Promise<{
	themes: import("./types").LocalThemeFile[];
	theme_dir: string;
}> {
	return apiGet("/api/themes/local");
}

export function saveLocalTheme(
	name: string,
	variables: Record<string, string>,
): Promise<import("./types").LocalThemeFile> {
	return apiPost("/api/themes/local", { name, variables });
}

export function deleteLocalTheme(name: string): Promise<{ deleted: boolean }> {
	return apiDelete(`/api/themes/local/${encodeURIComponent(name)}`);
}

// AgentBot: AI routing, knowledge retrieval and governance

export function getAIRoutingPolicy(): Promise<{
	policy: import("./types").AIRoutingPolicy;
}> {
	return apiGet("/api/ai/routing-policy");
}

export function saveAIRoutingPolicy(
	policy: import("./types").AIRoutingPolicy,
): Promise<{ policy: import("./types").AIRoutingPolicy }> {
	return apiPost("/api/ai/routing-policy", policy);
}

export function previewAIRoute(input: {
	complexity: string;
	estimated_tokens: number;
	policy?: import("./types").AIRoutingPolicy;
}): Promise<import("./types").RouteDecision> {
	return apiPost("/api/ai/route-preview", input);
}

export function listKnowledgeDocs(
	collection = "",
): Promise<{ docs: import("./types").KnowledgeDoc[] }> {
	return apiGet(
		`/api/knowledge/docs${collection ? `?collection=${encodeURIComponent(collection)}` : ""}`,
	);
}

export function saveKnowledgeDoc(input: {
	id?: string;
	bot_id?: string;
	request_key?: string;
	expected_revision?: number;
	title: string;
	content: string;
	collection?: string;
	tags?: string[];
	retention_days?: number;
}): Promise<{ id: string; revision: number }> {
	return apiPost("/api/knowledge/docs", input);
}

export function listKnowledgeVersions(
	id: string,
): Promise<{ versions: import("./types").KnowledgeHistoricalVersion[] }> {
	return apiGet(`/api/knowledge/docs/${encodeURIComponent(id)}/versions`);
}

export function restoreKnowledgeVersion(
	id: string,
	expected_revision: number,
	source_revision: number,
): Promise<{ id: string; revision: number }> {
	return apiPost(`/api/knowledge/docs/${encodeURIComponent(id)}/restore`, {
		expected_revision,
		source_revision,
	});
}

export function searchKnowledge(
	query: string,
	collection = "",
	bot_id = "",
	mode: "lexical" | "hybrid_local" = "lexical",
): Promise<{
	hits: Array<{
		id: string;
		title: string;
		snippet: string;
		score: number;
		match_type?: "lexical" | "fuzzy_local";
	}>;
}> {
	return apiPost("/api/knowledge/search", {
		query,
		collection,
		bot_id,
		mode,
		limit: 8,
	});
}

export function getKnowledgeNeuralStatus(): Promise<{
	configured: boolean;
	model: string;
	index_daily_limit: number;
	query_daily_limit: number;
}> {
	return apiGet("/api/knowledge/neural-status");
}
export function indexKnowledgeNeural(
	id: string,
	expected_revision: number,
): Promise<{ chunks: number; model: string }> {
	return apiPost(`/api/knowledge/docs/${encodeURIComponent(id)}/neural-index`, {
		expected_revision,
		confirm: true,
	});
}
export function searchKnowledgeNeural(
	query: string,
	bot_id: string,
): Promise<{
	hits: Array<{
		id: string;
		title: string;
		snippet: string;
		score: number;
		match_type: "neural";
	}>;
	model: string;
}> {
	return apiPost("/api/knowledge/neural-search", {
		query,
		bot_id,
		limit: 8,
		confirm: true,
	});
}
export function evalKnowledge(
	queries: Array<{ query: string; expected_doc_id: string }>,
): Promise<{ recall: number; mrr: number }> {
	return apiPost("/api/knowledge/eval", { queries });
}

export function getOpsOverview(): Promise<import("./types").OpsOverview> {
	return apiGet("/api/ops/overview");
}

export function verifyOpsAudit(): Promise<{
	ok: boolean;
	total_entries: number;
	chain_digest: string;
}> {
	return apiGet("/api/ops/audit/verify");
}

// Immutable owner-reviewed datasets for future Ciatto AI specialization.
export function listTrainingDatasets(): Promise<{
	datasets: import("./types").TrainingDataset[];
}> {
	return apiGet("/api/training-datasets");
}

export function createTrainingDataset(input: {
	name: string;
	version: number;
	examples: import("./types").TrainingExample[];
}): Promise<import("./types").TrainingDataset> {
	return apiPost("/api/training-datasets", input);
}

export function revokeTrainingDataset(
	id: string,
): Promise<import("./types").TrainingDataset> {
	return apiPost(`/api/training-datasets/${encodeURIComponent(id)}/revoke`, {});
}

export function listTrainingJobs(): Promise<{
	jobs: import("./types").TrainingJob[];
	daily_limit: number;
}> {
	return apiGet("/api/training-jobs");
}

export function createTrainingJob(input: {
	dataset_id: string;
	runner_id: string;
	bot_id?: string;
	request_key: string;
	iterations?: number;
	layers?: number;
	max_seq_length?: number;
	confirm: boolean;
}): Promise<import("./types").TrainingJob> {
	return apiPost("/api/training-jobs", input);
}

export function cancelTrainingJob(
	id: string,
): Promise<import("./types").TrainingJob> {
	return apiPost(`/api/training-jobs/${encodeURIComponent(id)}/cancel`, {});
}

export function listTrainingDeployments(): Promise<{
	deployments: import("./types").TrainingDeployment[];
}> {
	return apiGet("/api/training-deployments");
}

export function promoteTrainingJob(
	id: string,
	botId: string,
): Promise<import("./types").TrainingDeployment> {
	return apiPost(`/api/training-jobs/${encodeURIComponent(id)}/promote`, {
		bot_id: botId,
		confirm: true,
	});
}

export function rollbackTrainingDeployment(
	id: string,
): Promise<import("./types").TrainingDeployment> {
	return apiPost(
		`/api/training-deployments/${encodeURIComponent(id)}/rollback`,
		{ confirm: true },
	);
}

export async function verifyTrainingDatasetExport(
	blob: Blob,
	expected: string,
	header: string | null,
): Promise<void> {
	return verifyPrivateExport(blob, expected, header, 96 * 1024);
}

async function verifyPrivateExport(
	blob: Blob,
	expected: string,
	header: string | null,
	limit: number,
): Promise<void> {
	if (
		!/^[a-f0-9]{64}$/.test(expected) ||
		header !== expected ||
		blob.size === 0 ||
		blob.size > limit ||
		!globalThis.crypto?.subtle
	) {
		throw new Error("Integridade da exportação não confirmada.");
	}
	const bytes = await crypto.subtle.digest("SHA-256", await blob.arrayBuffer());
	const observed = Array.from(new Uint8Array(bytes), (x) =>
		x.toString(16).padStart(2, "0"),
	).join("");
	if (observed !== expected)
		throw new Error("SHA-256 da exportação divergente.");
}

export async function downloadTrainingDataset(
	id: string,
	expected: string,
): Promise<Blob> {
	const res = await fetch(
		`/api/training-datasets/${encodeURIComponent(id)}/export`,
		{
			method: "GET",
			credentials: "same-origin",
			cache: "no-store",
		},
	);
	if (!res.ok) {
		await parseResponse(res);
		throw new Error("Exportação indisponível.");
	}
	const blob = await res.blob();
	await verifyTrainingDatasetExport(
		blob,
		expected,
		res.headers.get("X-Content-SHA256"),
	);
	return blob;
}

export async function downloadNanoModel(
	id: string,
	expected: string,
): Promise<Blob> {
	const res = await fetch(`/api/nano-jobs/${encodeURIComponent(id)}/model`, {
		credentials: "same-origin",
		cache: "no-store",
	});
	if (!res.ok) {
		await parseResponse(res);
		throw new Error("Modelo indisponível.");
	}
	const blob = await res.blob();
	await verifyPrivateExport(
		blob,
		expected,
		res.headers.get("X-SHA256"),
		350000,
	);
	return blob;
}
