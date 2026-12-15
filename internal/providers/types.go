package providers

import (
	"context"
	"encoding/json"
	"time"
)

const (
	ProviderCodex        = "codex"
	ProviderClaude       = "claude"
	ProviderAntigravity  = "antigravity"
	ProviderGrok         = "grok"
	ProviderOpenCode     = "opencode"
	ProviderCursor       = "cursor"
	ProviderCline        = "cline"
	ProviderKimi         = "kimi"
	ProviderDevin        = "devin"
	ProviderCopilot      = "copilot"
	ProviderMistral      = "mistral"
	ProviderHermes       = "hermes"
	ProviderCiattoAI     = "ciatto_ai"
	ProviderOpenAICompat = "openai_compat"
	ProviderCustomACP    = "custom_acp"

	MaxAccountsPerProvider = 20
	MaxBackupModelsPerBot  = 8

	AutonomyAutonomous = "autonomous"
	AutonomySupervised = "supervised"
	AutonomyEnterprise = "enterprise"
)

// BackupModel defines a failover candidate configured on a bot.
type BackupModel struct {
	ProviderID string `json:"provider_id"`
	AccountID  string `json:"account_id,omitempty"`
	ModelID    string `json:"model_id"`
	Effort     string `json:"effort,omitempty"`
}

// AccountConfig stores runtime configuration for one provider account (up to 20 per provider).
type AccountConfig struct {
	WorkspaceID    string            `json:"workspace_id"`
	ProviderID     string            `json:"provider_id"`
	ID             string            `json:"id"`
	Label          string            `json:"label"`
	Email          string            `json:"email,omitempty"`
	PlanType       string            `json:"plan_type,omitempty"`
	AuthMethod     string            `json:"auth_method"` // cli | oauth | device_code | api_key | endpoint
	StateDir       string            `json:"state_dir,omitempty"`
	EndpointURL    string            `json:"endpoint_url,omitempty"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	APIKey         string            `json:"-"` // never serialized in responses
	Env            map[string]string `json:"env,omitempty"`
	Status         string            `json:"status"`
	RateLimitUntil *time.Time        `json:"rate_limit_until,omitempty"`
	Priority       int               `json:"priority"`
	Enabled        bool              `json:"enabled"`
}

// ProviderDetection describes local CLI / service availability.
type ProviderDetection struct {
	ProviderID string        `json:"provider_id"`
	Name       string        `json:"name"`
	Installed  bool          `json:"installed"`
	BinaryPath string        `json:"binary_path,omitempty"`
	Version    string        `json:"version,omitempty"`
	Endpoint   string        `json:"endpoint,omitempty"`
	LoggedIn   bool          `json:"logged_in"`
	AuthDetail string        `json:"auth_detail,omitempty"`
	Models     []ModelOption `json:"models,omitempty"`
	InstallCmd string        `json:"install_cmd,omitempty"`
	Notes      string        `json:"notes,omitempty"`
}

// ModelOption describes an available model advertised by a provider.
type ModelOption struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ProviderID     string   `json:"provider_id"`
	ContextWindow  int64    `json:"context_window,omitempty"`
	SupportsEffort bool     `json:"supports_effort,omitempty"`
	Efforts        []string `json:"efforts,omitempty"`
	Group          string   `json:"group,omitempty"`
}

// RateLimitWindow summarizes one quota window.
type RateLimitWindow struct {
	UsedPercent   float64    `json:"used_percent"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
}

// RateLimitGroup describes per-model-group quota info (e.g. Antigravity buckets).
type RateLimitGroup struct {
	Name      string           `json:"name"`
	Models    []string         `json:"models,omitempty"`
	Primary   *RateLimitWindow `json:"primary,omitempty"`
	Secondary *RateLimitWindow `json:"secondary,omitempty"`
}

// RateLimitStatus summarizes account usage and limits.
type RateLimitStatus struct {
	AccountID string           `json:"account_id"`
	Primary   *RateLimitWindow `json:"primary,omitempty"`
	Secondary *RateLimitWindow `json:"secondary,omitempty"`
	Groups    []RateLimitGroup `json:"groups,omitempty"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// AccountStatus is returned by Driver.AccountStatus.
type AccountStatus struct {
	ProviderID  string           `json:"provider_id"`
	AccountID   string           `json:"account_id"`
	LoggedIn    bool             `json:"logged_in"`
	Email       string           `json:"email,omitempty"`
	PlanType    string           `json:"plan_type,omitempty"`
	AuthMethod  string           `json:"auth_method,omitempty"`
	RateLimits  *RateLimitStatus `json:"rate_limits,omitempty"`
	Error       string           `json:"error,omitempty"`
	NeedsSignIn bool             `json:"needs_sign_in,omitempty"`
}

// SignInResult represents a non-blocking authentication step (OAuth URL or Device Code).
type SignInResult struct {
	Method          string `json:"method"`
	AuthURL         string `json:"auth_url,omitempty"`
	VerificationURL string `json:"verification_url,omitempty"`
	UserCode        string `json:"user_code,omitempty"`
	Message         string `json:"message,omitempty"`
	Completed       bool   `json:"completed,omitempty"`
}

// MCPServerSpec configures an HTTP MCP server passed into a provider runtime.
type MCPServerSpec struct {
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	BearerToken string            `json:"bearer_token,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// Attachment references a user-supplied file or image for a turn.
type Attachment struct {
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	URL      string `json:"url,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// TurnRequest defines the full input to execute one turn on a provider.
type TurnRequest struct {
	SessionKey      string          `json:"session_key"`
	WorkspaceID     string          `json:"workspace_id"`
	BotID           string          `json:"bot_id"`
	ChannelID       string          `json:"channel_id"`
	ThreadID        string          `json:"thread_id"`
	NativeSessionID string          `json:"native_session_id,omitempty"`
	ReloadedSession bool            `json:"reloaded_session,omitempty"`
	Prompt          string          `json:"prompt"`
	SystemPrompt    string          `json:"system_prompt,omitempty"`
	WorkDir         string          `json:"work_dir"`
	Model           string          `json:"model,omitempty"`
	Effort          string          `json:"effort,omitempty"`
	AutonomyMode    string          `json:"autonomy_mode"`
	MCPServers      []MCPServerSpec `json:"mcp_servers,omitempty"`
	Attachments     []Attachment    `json:"attachments,omitempty"`
	IsRoutine       bool            `json:"is_routine,omitempty"`
	IsChannel       bool            `json:"is_channel,omitempty"`
}

// ToolCallEvent represents live execution state of a tool inside a provider turn.
type ToolCallEvent struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Server    string          `json:"server,omitempty"`
	Status    string          `json:"status"` // running | completed | failed
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Result    string          `json:"result,omitempty"`
}

// ContextUsage reports token occupancy inside the active model window.
type ContextUsage struct {
	UsedTokens   int64            `json:"used_tokens"`
	WindowTokens int64            `json:"window_tokens"`
	Estimated    bool             `json:"estimated,omitempty"`
	Categories   map[string]int64 `json:"categories,omitempty"`
}

// TurnUsage reports token & cost usage of a single completed turn.
type TurnUsage struct {
	InputTokens        int64   `json:"input_tokens"`
	CachedInputTokens  int64   `json:"cached_input_tokens,omitempty"`
	CacheCreationInput int64   `json:"cache_creation_input_tokens,omitempty"`
	OutputTokens       int64   `json:"output_tokens"`
	ThinkingTokens     int64   `json:"thinking_tokens,omitempty"`
	CostUSD            float64 `json:"cost_usd,omitempty"`
}

// StreamEvent is emitted asynchronously during RunTurn.
type StreamEvent struct {
	Type         string         `json:"type"` // text_delta | thinking_delta | tool_start | tool_update | tool_done | plan | context_usage | compaction | session_init | error | done
	Text         string         `json:"text,omitempty"`
	Thinking     string         `json:"thinking,omitempty"`
	ToolCall     *ToolCallEvent `json:"tool_call,omitempty"`
	Plan         any            `json:"plan,omitempty"`
	ContextUsage *ContextUsage  `json:"context_usage,omitempty"`
	Usage        *TurnUsage     `json:"usage,omitempty"`
	SessionID    string         `json:"session_id,omitempty"`
	Model        string         `json:"model,omitempty"`
	Error        string         `json:"error,omitempty"`
	FailureCause FailureCause   `json:"failure_cause,omitempty"`
	ResetsAt     *time.Time     `json:"resets_at,omitempty"`
	Done         bool           `json:"done,omitempty"`
}

// TurnResult summarizes the completed turn.
type TurnResult struct {
	NativeSessionID string          `json:"native_session_id"`
	Model           string          `json:"model"`
	Text            string          `json:"text"`
	Thinking        string          `json:"thinking,omitempty"`
	ToolCalls       []ToolCallEvent `json:"tool_calls,omitempty"`
	Usage           TurnUsage       `json:"usage"`
	ContextUsage    *ContextUsage   `json:"context_usage,omitempty"`
	Acted           bool            `json:"acted"` // true if visible output or tool calls were produced before any error
}

// Driver abstracts a concrete AI CLI or endpoint integration.
type Driver interface {
	ID() string
	Detect(ctx context.Context) ProviderDetection
	AccountStatus(ctx context.Context, acct AccountConfig) (AccountStatus, error)
	ListModels(ctx context.Context, acct AccountConfig) ([]ModelOption, error)
	StartSignIn(ctx context.Context, acct AccountConfig, method string) (SignInResult, error)
	RunTurn(ctx context.Context, acct AccountConfig, req TurnRequest, emit func(StreamEvent)) (TurnResult, error)
	Steer(ctx context.Context, sessionKey, text string) error
	Interrupt(ctx context.Context, sessionKey string) error
	Compact(ctx context.Context, acct AccountConfig, sessionKey, nativeSessionID, workDir string) (string, error)
	CloseSession(ctx context.Context, sessionKey string) error
	Shutdown(ctx context.Context) error
}
