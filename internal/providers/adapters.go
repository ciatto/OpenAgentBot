package providers

type SettingField struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // text | select | boolean | secret
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
	EnvVar  string   `json:"env_var,omitempty"`
}

// AdapterSpec captures isolated install/versioning, login, models, recovery,
// and provider-specific configuration schema for all 12 dedicated CLIs.
type AdapterSpec struct {
	ProviderID       string         `json:"provider_id"`
	Name             string         `json:"name"`
	Subtitle         string         `json:"subtitle"`
	PackageManager   string         `json:"package_manager"` // npm | uv | binary
	PackageName      string         `json:"package_name"`
	DefaultVersion   string         `json:"default_version"`
	LatestVersion    string         `json:"latest_version"`
	BinaryNames      []string       `json:"binary_names"`
	ACPArgs          []string       `json:"acp_args"`
	LoginCommand     string         `json:"login_command"`
	AuthEnvVars      []string       `json:"auth_env_vars,omitempty"`
	AuthFiles        []string       `json:"auth_files,omitempty"`
	SupportsRecovery bool           `json:"supports_recovery"`
	DefaultModels    []ModelOption  `json:"default_models"`
	SettingsSchema   []SettingField `json:"settings_schema,omitempty"`
}

func AllDedicatedAdapters() []AdapterSpec {
	return []AdapterSpec{
		{
			ProviderID: ProviderCodex, Name: "OpenAI Codex CLI", Subtitle: "app-server JSON-RPC · GPT-5.3 / Spark",
			PackageManager: "npm", PackageName: "@openai/codex", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"codex"}, ACPArgs: []string{"app-server"}, LoginCommand: "codex login",
			AuthEnvVars: []string{"OPENAI_API_KEY"}, AuthFiles: []string{"~/.codex/auth.json"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex", ProviderID: ProviderCodex, SupportsEffort: true, Efforts: []string{"low", "medium", "high"}},
				{ID: "gpt-5.3-codex-spark", Name: "GPT-5.3 Codex Spark", ProviderID: ProviderCodex},
			},
			SettingsSchema: []SettingField{
				{Key: "sandbox_mode", Label: "Sandbox Codex", Kind: "select", Options: []string{"workspace-write", "read-only", "danger-full-access"}, Default: "workspace-write"},
				{Key: "approval_policy", Label: "Política de Aprovação", Kind: "select", Options: []string{"never", "on-request"}, Default: "never"},
			},
		},
		{
			ProviderID: ProviderClaude, Name: "Anthropic Claude Code", Subtitle: "stream-json · Opus / Sonnet / Haiku",
			PackageManager: "npm", PackageName: "@anthropic-ai/claude-code", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"claude"}, ACPArgs: []string{"--output-format", "stream-json"}, LoginCommand: "claude auth login",
			AuthEnvVars: []string{"ANTHROPIC_API_KEY"}, AuthFiles: []string{"~/.claude/.credentials.json"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", ProviderID: ProviderClaude, SupportsEffort: true, Efforts: []string{"low", "medium", "high"}},
				{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", ProviderID: ProviderClaude, SupportsEffort: true, Efforts: []string{"low", "medium", "high"}},
				{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", ProviderID: ProviderClaude},
			},
			SettingsSchema: []SettingField{
				{Key: "permission_mode", Label: "Permission Mode", Kind: "select", Options: []string{"bypassPermissions", "acceptEdits", "default"}, Default: "bypassPermissions"},
				{Key: "max_turns", Label: "Máximo de Turnos", Kind: "text", Default: "16"},
			},
		},
		{
			ProviderID: ProviderAntigravity, Name: "Gemini (Antigravity CLI)", Subtitle: "agy acp · Gemini & Claude orchestrators",
			PackageManager: "npm", PackageName: "@google/antigravity", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"agy"}, ACPArgs: []string{"acp"}, LoginCommand: "agy auth login",
			AuthEnvVars: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "gemini-3.8-flash-medium", Name: "Gemini 3.8 Flash", ProviderID: ProviderAntigravity, SupportsEffort: true, Efforts: []string{"low", "medium", "high"}},
				{ID: "gemini-3.8-pro", Name: "Gemini 3.8 Pro", ProviderID: ProviderAntigravity, SupportsEffort: true, Efforts: []string{"medium", "high"}},
			},
			SettingsSchema: []SettingField{
				{Key: "thinking_level", Label: "Nível de Raciocínio", Kind: "select", Options: []string{"low", "medium", "high"}, Default: "medium"},
			},
		},
		{
			ProviderID: ProviderGrok, Name: "Grok CLI (xAI)", Subtitle: "grok acp · Grok 4 / Coding Fast",
			PackageManager: "npm", PackageName: "@xai/grok-cli", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"grok"}, ACPArgs: []string{"acp"}, LoginCommand: "grok auth login",
			AuthEnvVars: []string{"XAI_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "grok-4", Name: "Grok 4", ProviderID: ProviderGrok, ContextWindow: 256000},
				{ID: "grok-code-fast-1", Name: "Grok Code Fast", ProviderID: ProviderGrok, ContextWindow: 256000},
			},
			SettingsSchema: []SettingField{
				{Key: "live_search", Label: "X/Web Live Search", Kind: "boolean", Default: "true", EnvVar: "GROK_LIVE_SEARCH"},
			},
		},
		{
			ProviderID: ProviderOpenCode, Name: "OpenCode CLI", Subtitle: "opencode acp · Multi-model agent CLI",
			PackageManager: "npm", PackageName: "opencode-ai", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"opencode"}, ACPArgs: []string{"acp"}, LoginCommand: "opencode auth login",
			AuthEnvVars: []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "opencode/default", Name: "OpenCode Default", ProviderID: ProviderOpenCode},
				{ID: "anthropic/claude-sonnet-4-6", Name: "Sonnet via OpenCode", ProviderID: ProviderOpenCode},
			},
			SettingsSchema: []SettingField{
				{Key: "agent_profile", Label: "Perfil OpenCode", Kind: "select", Options: []string{"build", "plan"}, Default: "build"},
			},
		},
		{
			ProviderID: ProviderCursor, Name: "Cursor CLI (cursor-agent)", Subtitle: "cursor-agent acp · Composer & Frontier Models",
			PackageManager: "npm", PackageName: "@cursor/cli", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"cursor-agent", "cursor"}, ACPArgs: []string{"acp"}, LoginCommand: "cursor-agent login",
			AuthEnvVars: []string{"CURSOR_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "cursor-composer-2", Name: "Cursor Composer 2", ProviderID: ProviderCursor},
				{ID: "cursor-auto", Name: "Cursor Auto", ProviderID: ProviderCursor},
			},
			SettingsSchema: []SettingField{
				{Key: "workspace_rules", Label: "Carregar .cursorrules", Kind: "boolean", Default: "true"},
			},
		},
		{
			ProviderID: ProviderCline, Name: "Cline CLI", Subtitle: "cline acp · Autonomous terminal/file agent",
			PackageManager: "npm", PackageName: "cline", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"cline"}, ACPArgs: []string{"acp"}, LoginCommand: "cline auth",
			AuthEnvVars: []string{"CLINE_API_KEY", "OPENROUTER_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "cline-default", Name: "Cline Auto", ProviderID: ProviderCline},
			},
			SettingsSchema: []SettingField{
				{Key: "auto_approve_read", Label: "Auto-aprovar leituras", Kind: "boolean", Default: "true"},
			},
		},
		{
			ProviderID: ProviderKimi, Name: "Kimi Code CLI", Subtitle: "kimi acp · Moonshot Kimi K2.5",
			PackageManager: "npm", PackageName: "@moonshotai/kimi-cli", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"kimi"}, ACPArgs: []string{"acp"}, LoginCommand: "kimi login",
			AuthEnvVars: []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "kimi-k2.5", Name: "Kimi K2.5", ProviderID: ProviderKimi, ContextWindow: 256000},
				{ID: "kimi-thinking", Name: "Kimi Thinking", ProviderID: ProviderKimi},
			},
			SettingsSchema: []SettingField{
				{Key: "thinking_budget", Label: "Thinking Budget", Kind: "select", Options: []string{"auto", "high", "low"}, Default: "auto"},
			},
		},
		{
			ProviderID: ProviderDevin, Name: "Devin CLI", Subtitle: "devin acp · Autonomous SWE runtime",
			PackageManager: "npm", PackageName: "@cognition/devin-cli", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"devin"}, ACPArgs: []string{"acp"}, LoginCommand: "devin login",
			AuthEnvVars: []string{"DEVIN_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "devin-swe-latest", Name: "Devin SWE", ProviderID: ProviderDevin},
			},
			SettingsSchema: []SettingField{
				{Key: "session_timeout_min", Label: "Timeout Sessão (min)", Kind: "text", Default: "30"},
			},
		},
		{
			ProviderID: ProviderCopilot, Name: "GitHub Copilot CLI", Subtitle: "copilot acp · GitHub Copilot Enterprise",
			PackageManager: "npm", PackageName: "@github/copilot", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"copilot", "github-copilot-cli"}, ACPArgs: []string{"--acp"}, LoginCommand: "copilot auth login",
			AuthEnvVars: []string{"GITHUB_TOKEN", "COPILOT_TOKEN"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "copilot-gpt-5", Name: "Copilot GPT-5", ProviderID: ProviderCopilot},
				{ID: "copilot-claude-sonnet", Name: "Copilot Claude Sonnet", ProviderID: ProviderCopilot},
			},
			SettingsSchema: []SettingField{
				{Key: "org_policy", Label: "Enterprise Org Filter", Kind: "text", Default: ""},
			},
		},
		{
			ProviderID: ProviderMistral, Name: "Mistral Vibe CLI", Subtitle: "vibe acp · Devstral & Mistral Large",
			PackageManager: "npm", PackageName: "@mistralai/mistral-vibe", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"vibe", "mistral-vibe"}, ACPArgs: []string{"acp"}, LoginCommand: "vibe auth",
			AuthEnvVars: []string{"MISTRAL_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "devstral-latest", Name: "Devstral Latest", ProviderID: ProviderMistral},
				{ID: "mistral-large-latest", Name: "Mistral Large", ProviderID: ProviderMistral},
			},
			SettingsSchema: []SettingField{
				{Key: "eu_residency", Label: "EU Data Residency", Kind: "boolean", Default: "false", EnvVar: "MISTRAL_EU_ONLY"},
			},
		},
		{
			ProviderID: ProviderHermes, Name: "Hermes Agent CLI", Subtitle: "hermes acp · Nous Hermes Agent",
			PackageManager: "npm", PackageName: "@nousresearch/hermes-cli", DefaultVersion: "latest", LatestVersion: "latest",
			BinaryNames: []string{"hermes"}, ACPArgs: []string{"acp"}, LoginCommand: "hermes auth",
			AuthEnvVars: []string{"HERMES_API_KEY", "OPENROUTER_API_KEY"}, SupportsRecovery: true,
			DefaultModels: []ModelOption{
				{ID: "hermes-4-405b", Name: "Hermes 4 405B", ProviderID: ProviderHermes},
			},
			SettingsSchema: []SettingField{
				{Key: "reflection_passes", Label: "Passes de Reflexão", Kind: "select", Options: []string{"1", "2", "3"}, Default: "1"},
			},
		},
	}
}

func LookupAdapter(providerID string) (AdapterSpec, bool) {
	for _, a := range AllDedicatedAdapters() {
		if a.ProviderID == providerID {
			return a, true
		}
	}
	return AdapterSpec{}, false
}
