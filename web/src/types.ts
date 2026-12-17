export interface BackupModel {
	provider_id: string;
	account_id?: string;
	model_id: string;
	effort?: string;
}

export interface Bot {
	archived?: boolean;
	personality: string[];
	capabilities: string[];
	responsibilities: string[];
	id: string;
	name: string;
	nickname: string;
	role: string;
	instructions: string;
	memory: string;
	status: string;
	revision: number;
	presence?: string;
	provider_id?: string;
	provider_account_id?: string;
	model_id?: string;
	reasoning_effort?: string;
	backup_models?: BackupModel[];
	autonomy_mode?: string;
	workspace_dir?: string;
	runner_id?: string;
	folder_id?: string;
	avatar_color?: string;
	hidden?: boolean;
}

export interface Group {
	archived?: boolean;
	kind?: string;
	parent_id?: string | null;
	id: string;
	name: string;
	context: string;
	members: string[];
	revision: number;
}

export interface ToolCallEvent {
	id: string;
	name: string;
	status: "running" | "completed" | "error" | string;
	arguments?: unknown;
	result?: unknown;
	duration_ms?: number;
}

export interface Attachment {
	name: string;
	path: string;
	full_path?: string;
	size?: number;
	url?: string;
	mime_type?: string;
}

export interface Reaction {
	emoji: string;
	users: string[];
}

export interface SkillSuggestion {
	name: string;
	description: string;
	procedure: string;
}

export interface MessageMetadata {
	failover_from?: {
		provider_id: string;
		account_id?: string;
		model_id?: string;
		reason?: string;
	};
	used_target?: {
		provider_id: string;
		account_id?: string;
		model_id?: string;
	};
	skill_suggestion?: SkillSuggestion;
	context_reset?: boolean;
	memories_saved?: number;
	artifact?: MessageArtifact;
}

export interface Message {
	seq: number;
	id: string;
	channel_id: string;
	thread_id?: string;
	sender_id: string;
	sender_name: string;
	role: "user" | "bot" | "system" | string;
	content: string;
	thinking?: string;
	tool_calls?: ToolCallEvent[];
	attachments?: Attachment[];
	reactions?: Reaction[];
	reply_to_id?: string;
	pinned?: boolean;
	quiet?: boolean;
	metadata?: MessageMetadata;
	status: "streaming" | "complete" | "error" | string;
	task_id: string;
	at: string;
}

export interface ModelOption {
	id: string;
	name: string;
	provider_id: string;
	context_window?: number;
	supports_effort?: boolean;
	efforts?: string[];
	group?: string;
}

export interface ProviderDetection {
	provider_id: string;
	name: string;
	installed: boolean;
	binary_path?: string;
	version?: string;
	endpoint?: string;
	logged_in: boolean;
	auth_detail?: string;
	models?: ModelOption[];
	install_cmd?: string;
	notes?: string;
}

export interface RateLimitWindow {
	used_percent: number;
	window_minutes?: number;
	resets_at?: string;
}

export interface ProviderAccount {
	workspace_id?: string;
	provider_id: string;
	id: string;
	label: string;
	email?: string;
	plan_type?: string;
	auth_method: string;
	state_dir?: string;
	endpoint_url?: string;
	command?: string;
	args?: string[];
	env?: Record<string, string>;
	has_api_key: boolean;
	status: string;
	rate_limit_until?: string;
	usage?: {
		primary?: RateLimitWindow;
		secondary?: RateLimitWindow;
		groups?: Array<{
			name: string;
			models?: string[];
			window?: RateLimitWindow;
		}>;
	};
	priority: number;
	enabled: boolean;
}

export interface ProviderCatalog {
	mode: string;
	detections: ProviderDetection[];
	accounts: ProviderAccount[];
	models: Record<string, ModelOption[]>;
}

export interface ThreadItem {
	id: string;
	bot_id: string;
	channel_id: string;
	title: string;
	status: string;
	created_at: string;
	updated_at: string;
}

export interface QueueItem {
	id: string;
	channel_id: string;
	thread_id: string;
	bot_id: string;
	sender_id: string;
	content: string;
	attachments?: Attachment[];
	position: number;
	status: string;
	task_id?: string;
	created_at: string;
}

export interface FolderItem {
	id: string;
	name: string;
	color: string;
	sort_order: number;
}

export interface WorkspaceSettings {
	autonomy_default: "autonomous" | "supervised" | "enterprise" | string;
	memory_review_interval: number;
	default_provider_id: string;
	default_model_id: string;
	theme: "system" | "dark" | "light" | "custom" | string;
	custom_theme_json?: string;
	locale?: string;
	storage_quota_mb?: number;
	retention_days?: number;
	theme_dir?: string;
}

export interface ContextState {
	bot_id: string;
	channel_id: string;
	thread_id: string;
	provider_id: string;
	account_id: string;
	model_id: string;
	context_used_tokens: number;
	context_window_tokens: number;
	context_breakdown?: Record<string, number>;
	last_compacted_at?: string;
	updated_at?: string;
}

export interface RunnerNode {
	id: string;
	name: string;
	os: string;
	arch: string;
	hostname: string;
	capabilities?: {
		version?: string;
		nano_available?: boolean;
		nano_dataset_sha256?: string;
		training_available?: boolean;
		training_evaluation_available?: boolean;
		providers?: ProviderDetection[];
	};
	status: string;
	last_seen_at?: string;
	created_at: string;
}

export interface FileEntry {
	name: string;
	path: string;
	is_dir: boolean;
	size: number;
	modified: string;
}

export interface FileContentResponse {
	path: string;
	name: string;
	size: number;
	mime_type: string;
	binary?: boolean;
	content?: string;
}

export interface GitDiffResponse {
	is_repo: boolean;
	status: string;
	diff: string;
}

export interface AuthConfig {
	oidc_enabled: boolean;
	manual_enabled: boolean;
	local_mode: boolean;
	mode: string;
}

export interface Skill {
	id: string;
	bot_id: string;
	name: string;
	description: string;
	procedure?: string;
	source_kind?: string;
	source_ref?: string;
	source_version?: string;
	format_version?: string;
	license?: string;
	compatibility?: string;
	trust_level?: string;
	enabled?: boolean;
	usage_count: number;
}

export interface MemoryItem {
	id: string;
	bot_id: string;
	kind: string;
	title: string;
	content: string;
	status: string;
	created_at?: string;
	updated_at?: string;
}

export interface TaskView {
	id: string;
	channel_id: string;
	bot_id: string;
	sender_id: string;
	status: string;
	root_id: string;
	depth: number;
	revision: number;
	error_code?: string;
	outcome?: string;
	result_summary?: string;
}

export interface Approval {
	id: string;
	task_id: string;
	bot_id: string;
	channel_id?: string;
	action: string;
	plugin_id?: string;
	tool?: string;
	status: string;
	fingerprint?: string;
	request?: unknown;
	request_preview?: string;
	created_at?: string;
}

export interface PluginTool {
	name: string;
	description: string;
	inputSchema?: unknown;
}

export interface Plugin {
	id: string;
	name: string;
	endpoint: string;
	auth_type: string;
	tools: PluginTool[];
	grants: Record<string, string[]>;
	enabled: boolean;
}

export interface HQProjection {
	version: string;
	generated_at: string;
	summary: {
		agents: number;
		working: number;
		queued: number;
		waiting_approval: number;
		attention: number;
	};
	agents: Array<{
		id: string;
		name: string;
		nickname: string;
		state: string;
		task_id?: string;
		task_state?: string;
		objective?: string;
		sender_id?: string;
	}>;
	attention: Array<{
		id: string;
		kind: string;
		bot_id: string;
		task_id?: string;
		title: string;
		detail?: string;
		created_at: string;
	}>;
}

export interface PersonalityOption {
	id: string;
	label: string;
	description: string;
	style: "warm" | "playful" | "focused" | "formal" | "gentle" | "curious";
	energy: number;
}

export interface UsageSummary {
	total_cost_usd?: number;
	total_input_tokens?: number;
	total_output_tokens?: number;
	runs?: number;
}

export interface WorkspaceSnapshot {
	version: string;
	mode: string;
	workspace_id: string;
	cursor: number;
	bots: Bot[];
	groups: Group[];
	plugins: Plugin[];
	tasks: TaskView[];
	personalities: PersonalityOption[];
	memory_items: MemoryItem[];
	skills: Skill[];
	policies?: unknown[];
	approvals: Approval[];
	usage: UsageSummary;
	metrics?: Record<string, unknown>;
	hq?: HQProjection;
	providers: ProviderCatalog;
	folders: FolderItem[];
	threads: ThreadItem[];
	queue: QueueItem[];
	unread_counts: Record<string, number>;
	settings: WorkspaceSettings;
	context_states: ContextState[];
}

// Phase 4-7 Types

export interface BrowserStatus {
	available: boolean;
	running: boolean;
	headed: boolean;
	binary_path?: string;
	url?: string;
	title?: string;
	width: number;
	height: number;
}

export interface BrowserScreenshot {
	data_base64: string;
	mime_type: string;
	url: string;
	title: string;
	width: number;
	height: number;
	headed: boolean;
}

export interface VaultCredential {
	id: string;
	bot_id: string;
	domain: string;
	label: string;
	username: string;
	has_totp: boolean;
	notes: string;
	created_at: string;
	updated_at: string;
}

export interface WorkflowNode {
	id: string;
	kind:
		| "trigger"
		| "agent"
		| "model"
		| "approval"
		| "loop"
		| "condition"
		| "http"
		| "browser"
		| "github"
		| "delay"
		| "notify"
		| string;
	label: string;
	x: number;
	y: number;
	config?: Record<string, unknown>;
	output_schema?: {
		type?: string;
		required?: string[];
		properties?: Record<string, string>;
	};
}

export interface WorkflowEdge {
	id: string;
	source: string;
	target: string;
	condition?: string;
	match_value?: string;
}

export interface WorkflowItem {
	id: string;
	name: string;
	description: string;
	bot_id: string;
	folder_id?: string;
	enabled: boolean;
	trigger_kind: "manual" | "cron" | "webhook" | "github" | string;
	trigger_config?: Record<string, unknown>;
	quiet_rules?: {
		suppress_if_unchanged_hash?: boolean;
		suppress_if_empty?: boolean;
		suppress_if_matches_regex?: string;
	};
	github_config?: { events?: string[]; repositories?: string[] };
	current_version?: number;
	nodes: WorkflowNode[];
	edges: WorkflowEdge[];
	webhook_url?: string;
	github_webhook_url?: string;
	created_at: string;
	updated_at: string;
}

export interface WorkflowFolder {
	id: string;
	name: string;
	parent_id?: string;
	position: number;
}

export interface WorkflowVersion {
	version: number;
	name: string;
	trigger_kind: string;
	change_note?: string;
	created_at: string;
}

export interface WorkflowNodeState {
	node_id: string;
	kind: string;
	label: string;
	status: string;
	output?: string;
	schema_valid?: boolean;
	error?: string;
	duration_ms: number;
}

export interface GithubWriteReceipt {
	approval_run_id: string;
	node_id: string;
	workflow_version: number;
	action: "comment_pr" | "create_issue";
	repository: string;
	target_number?: number;
	request_hash: string;
	status: "approved" | "executing" | "unknown" | "succeeded";
	external_id?: string;
	external_url?: string;
	updated_at: string;
}

export interface WorkflowRun {
	id: string;
	workflow_id: string;
	status: string;
	trigger_source: string;
	node_states: WorkflowNodeState[];
	output_text: string;
	error_message?: string;
	pending_node_id?: string;
	github_write_review?: {
		action: "create_issue" | "comment_pr";
		repository: string;
		target_number?: number;
		title?: string;
		body: string;
		receipt_marker?: string;
		request_hash: string;
		workflow_version: number;
	};
	workflow_version?: number;
	resumed_from_run_id?: string;
	suppressed_by_quiet?: boolean;
	started_at: string;
	completed_at?: string;
}

export interface APITokenItem {
	id: string;
	name: string;
	scopes: string[];
	last_used_at?: string;
	created_at: string;
}

export interface ExternalChannel {
	id: string;
	platform: "whatsapp" | "telegram" | "discord" | "slack" | string;
	label: string;
	bot_id: string;
	channel_id: string;
	enabled: boolean;
	config_json?: Record<string, unknown>;
	has_secret: boolean;
	owner_external_id: string;
	allow_delegation: boolean;
	status: string;
	webhook_url: string;
	last_event_at?: string;
	created_at: string;
}

export interface ExternalMessage {
	id: string;
	platform: string;
	external_chat_id: string;
	external_sender_id: string;
	sender_name: string;
	direction: "inbound" | "outbound" | string;
	content: string;
	internal_task_id?: string;
	created_at: string;
}

export interface CRMContact {
	id: string;
	name: string;
	email: string;
	phone: string;
	company: string;
	stage: "lead" | "qualified" | "proposal" | "customer" | "archived" | string;
	tags: string[];
	external_handles: Record<string, string>;
	notes: string;
	owner_bot_id: string;
	last_contact_at?: string;
	created_at: string;
	updated_at: string;
}

export interface CRMInteraction {
	id: string;
	contact_id: string;
	channel: string;
	direction: string;
	summary: string;
	sentiment: string;
	created_at: string;
}

export interface ComputerStatus {
	supported: boolean;
	platform: string;
	screenshot_available: boolean;
	input_available: boolean;
	hint?: string;
}

export interface ComputerScreenshot {
	data_base64: string;
	mime_type: string;
	platform: string;
}

// v3.0 Stage 1: Marketplace, Apps, Skill Revisions & Skill Packs
export interface MarketplaceListing {
	id: string;
	workspace_id?: string;
	slug: string;
	kind: "agent" | "skill" | "app" | "template" | "skill_pack" | string;
	title: string;
	summary: string;
	description: string;
	category: string;
	author_name: string;
	visibility: string;
	version: string;
	price_cents: number;
	currency: string;
	revenue_share_bps: number;
	install_count: number;
	rating_avg: number;
	manifest: {
		template?: {
			name: string;
			nickname: string;
			role: string;
			instructions: string;
			capabilities?: string[];
			responsibilities?: string[];
		};
		skill?: {
			name: string;
			description: string;
			procedure: string;
			version?: string;
		};
		skills?: Array<{
			name: string;
			description: string;
			procedure: string;
			version?: string;
		}>;
		mcp?: {
			id: string;
			name: string;
			endpoint: string;
			auth_type: string;
			tools: string[];
		};
		required_permissions?: string[];
		tags?: string[];
	};
	share_url?: string;
	deep_link_uri?: string;
}

export interface MarketplaceInstall {
	id: string;
	listing_id: string;
	slug: string;
	title: string;
	kind: string;
	latest_version: string;
	target_bot_id: string;
	installed_version: string;
	granted_permissions: string[];
	local_modified: boolean;
	auto_update: boolean;
	installed_at: string;
}

export interface SkillRevision {
	revision: number;
	name: string;
	description: string;
	procedure: string;
	content_hash: string;
	created_by: string;
	created_at: string;
}

export interface SkillPack {
	id: string;
	slug: string;
	name: string;
	source_url: string;
	version: string;
	skill_ids: string[];
	checksum: string;
	locked_hashes: Record<string, string>;
}

// v3.0 Stage 2: Managed Provider Runtimes, Advanced Browser & Granular Computer Use
export interface ProviderSettingField {
	key: string;
	label: string;
	kind: string;
	options?: string[];
	default?: string;
}

export interface ProviderAdapterSpec {
	provider_id: string;
	name: string;
	subtitle: string;
	package_name: string;
	binary_names: string[];
	login_command: string;
	supports_recovery: boolean;
	settings_schema?: ProviderSettingField[];
}

export interface ProviderDiagnostics {
	provider_id: string;
	name: string;
	installed: boolean;
	managed: boolean;
	binary_path?: string;
	active_version?: string;
	installed_versions?: string[];
	latest_version?: string;
	update_available: boolean;
	logged_in: boolean;
	auth_valid: boolean;
	auth_detail?: string;
	session_recovery_supported: boolean;
	latency_ms: number;
	warnings?: string[];
}

export interface BrowserProfile {
	id: string;
	name: string;
	shared: boolean;
	proxy_url: string;
	exit_runner_id: string;
	idle_suspend_seconds: number;
	user_agent?: string;
}

export interface BrowserTabInfo {
	target_id: string;
	title: string;
	url: string;
	active: boolean;
	suspended: boolean;
}

export interface BrowserHandoff {
	id: string;
	bot_id: string;
	reason: string;
	url: string;
	message: string;
	status: string;
	created_at: string;
}

export interface ComputerWindowInfo {
	title: string;
	app_name: string;
	focused: boolean;
}

export interface ComputerPermissions {
	allow_screenshot: boolean;
	allow_click: boolean;
	allow_type: boolean;
	allow_key: boolean;
	allow_open_app: boolean;
	allowed_apps?: string[];
	blocked_apps?: string[];
}

// v3.0 Stage 4: QR Pairing, Host Manager, Extension Bridge, Remote Stream & Updater
export interface PairingInvite {
	id: string;
	code: string;
	kind: "runner" | "mobile" | "extension" | "cross_server";
	label: string;
	permissions: string[];
	expires_at: string;
	claimed_at?: string;
	claimed_by?: string;
	deep_link: string;
	qr_payload: string;
}

export interface HostServer {
	id: string;
	name: string;
	base_url: string;
	has_token: boolean;
	status: string;
	version?: string;
	last_health_at?: string;
}

export interface ExtensionTab {
	tab_id: number;
	window_id: number;
	title: string;
	url: string;
	active: boolean;
	is_x: boolean;
}

export interface ExtensionStatus {
	connected: boolean;
	extension_id?: string;
	browser_name?: string;
	version?: string;
	tabs: ExtensionTab[];
	queued_count?: number;
}

export interface UpdateCheckResult {
	current_version: string;
	latest_version: string;
	channel: string;
	update_available: boolean;
	download_url?: string;
	notes?: string;
}

// v3.0 Stage 5: Shared Tables, Media Assets, Branching, Local Themes, Storage & Rich Artifacts
export interface MessageArtifact {
	kind: "html" | "svg" | "mermaid" | "video" | "audio" | string;
	title?: string;
	content?: string;
	url?: string;
}

export interface SharedTableColumn {
	key: string;
	label: string;
	type: string;
}

export interface SharedTable {
	id: string;
	name: string;
	description: string;
	schema_json: SharedTableColumn[];
	rows_json: Array<Record<string, unknown>>;
	owner_bot_id: string;
	shared_with: string[];
	revision: number;
	updated_at?: string;
}

export interface StorageSummary {
	total_bytes: number;
	quota_mb: number;
	retention_days: number;
	used_percent: number;
	breakdown_bytes: Record<string, number>;
	messages_count: number;
	media_assets: number;
}

export interface LocalThemeFile {
	name: string;
	variables: Record<string, string>;
}

// AgentBot: AI routing, knowledge retrieval and governance
export interface AIRoutingPolicy {
	strategy:
		| "balanced"
		| "lowest_cost"
		| "highest_quality"
		| "latency"
		| "enterprise_strict"
		| string;
	max_cost_per_turn_usd: number;
	allowed_providers?: string[];
	fallback_chain?: string[];
}

export interface RouteDecision {
	selected: {
		provider_id: string;
		model_id: string;
		quality_score: number;
		latency_ms: number;
		enterprise_compliant: boolean;
	};
	estimated_turn_usd: number;
	fallbacks: Array<{ provider_id: string; model_id: string }>;
	strategy: string;
	reason: string;
}

export interface KnowledgeDoc {
	id: string;
	bot_id?: string;
	revision?: number;
	collection: string;
	title: string;
	content: string;
	tags: string[];
	eval_score: number;
}

export interface KnowledgeHistoricalVersion {
	revision: number;
	title: string;
	collection: string;
	content: string;
	saved_at: string;
	replaced_at: string;
}

export interface OpsOverview {
	bots_count: number;
	hosts_count: number;
	runners_count: number;
	pending_approvals: number;
	workflows_count: number;
	knowledge_docs_count: number;
	audit_entries_count: number;
}

// Owner-managed training preparation, not a fine-tuning job.
export interface TrainingExample {
	id: string;
	group_id: string;
	approval_ref: string;
	kind: string;
	instruction: string;
	context: string;
	completion: string;
	approved: boolean;
	verified: boolean;
	holdout: boolean;
}

export interface TrainingDataset {
	id: string;
	name: string;
	version: number;
	format: string;
	sha256: string;
	example_count: number;
	byte_size: number;
	review_complete: boolean;
	created_by: string;
	created_at: string;
	revoked_at?: string | null;
	revoked_by?: string;
}

export interface TrainingJob {
	id: string;
	dataset_id: string;
	dataset_sha256: string;
	bot_id?: string;
	runner_id: string;
	request_key: string;
	status: "queued" | "running" | "succeeded" | "failed" | "cancelled";
	iterations: number;
	layers: number;
	max_seq_length: number;
	attempts: number;
	adapter_sha256?: string;
	model_revision?: string;
	evaluation?: {
		version: string;
		test_sha256: string;
		samples: number;
		baseline_milli: number;
		adapter_milli: number;
	};
	duration_ms?: number;
	cost_nanos_usd: number;
	error_code?: string;
	created_by: string;
	created_at: string;
	started_at?: string | null;
	finished_at?: string | null;
}

export interface TrainingDeployment {
	id: string;
	training_job_id: string;
	bot_id: string;
	runner_id: string;
	provider_account_id: string;
	endpoint_url: string;
	model_id: string;
	base_bot_revision: number;
	previous_provider_id: string;
	previous_provider_account_id: string;
	previous_model_id: string;
	previous_runner_id: string;
	status: "activating" | "active" | "rolled_back" | "failed";
	error_code?: string;
	created_by: string;
	created_at: string;
	activated_at?: string | null;
	rolled_back_at?: string | null;
}
