package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/installconfig"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"github.com/ciatto/OpenAgentBot/internal/providers"
)

const version = "3.4.25"

type config struct {
	addr, dist, gatewayURL, databaseURL, encryptionKey, environment, coreIssuer, coreClientID, coreClientSecret, coreRedirectURL, coreScopes string
	visionOAuthClientID, visionOAuthRedirectURL                                                                                              string
	pluginOAuthClientID, pluginOAuthRedirectURL                                                                                              string
	knowledgeEmbeddingModel, knowledgeEmbeddingRevision                                                                                      string
	aiIssuer, aiClientID, aiClientSecret, aiAudience                                                                                         string
	mode, dataDir                                                                                                                            string

	allowManualAuth                         bool
	workerConcurrency, workspaceConcurrency int
}

func (c config) oidcEnabled() bool {
	return c.coreIssuer != "" && c.coreClientID != "" && c.coreClientSecret != "" && c.coreRedirectURL != ""
}
func envOr(k, d string) string {
	if v := agentBotEnv(k); v != "" {
		return v
	}
	return d
}
func boundedEnvInt(key string, fallback, min, max int) int {
	v, err := strconv.Atoi(agentBotEnv(key))
	if err != nil || v < min || v > max {
		return fallback
	}
	return v
}
func main() {
	checkOnly := false
	if len(os.Args) > 1 {
		switch {
		case len(os.Args) == 2 && os.Args[1] == "--check-config":
			checkOnly = true
		case len(os.Args) == 2 && os.Args[1] == "--print-schema":
			if _, err := fmt.Fprint(os.Stdout, schema); err != nil {
				panic("schema output failed")
			}
			return
		case len(os.Args) == 2 && os.Args[1] == "--init-empty-local-db":
			if err := initEmptyLocalDBFromEnv(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Println("AgentBot local schema initialized.")
			return
		default:
			fmt.Fprintln(os.Stderr, "Unsupported AgentBot argument.")
			os.Exit(2)
		}
	}
	secrets := map[string]string{}
	for _, key := range []string{"DATABASE_URL", "CIATTO_BOT_ENCRYPTION_KEY", "CIATTO_BOT_CLIENT_SECRET", "CIATTO_BOT_AI_CLIENT_SECRET", "CIATTO_BOT_METRICS_TOKEN"} {
		value, err := secretValue(key)
		if err != nil {
			panic(err)
		}
		secrets[key] = value
	}
	cfg := config{addr: envOr("PORT", "3100"), dist: envOr("WEB_DIST", "web/dist"), gatewayURL: strings.TrimSpace(os.Getenv("CIATTO_AI_URL")), databaseURL: secrets["DATABASE_URL"], encryptionKey: secrets["CIATTO_BOT_ENCRYPTION_KEY"], environment: envOr("ENVIRONMENT", "development"), coreIssuer: strings.TrimSpace(os.Getenv("CIATTO_CORE_ISSUER")), coreClientID: agentBotEnv("CIATTO_BOT_CLIENT_ID"), coreClientSecret: secrets["CIATTO_BOT_CLIENT_SECRET"], coreRedirectURL: strings.TrimSpace(agentBotEnv("CIATTO_BOT_REDIRECT_URL")), coreScopes: "openid profile email offline_access"}
	// Human sign-in proves identity only; AI calls use a separate Core service
	// client (client_credentials, ai:generate) bound to the gateway audience.
	cfg.aiIssuer = strings.TrimSpace(os.Getenv("AGENTBOT_AI_ISSUER"))
	cfg.aiClientID = strings.TrimSpace(agentBotEnv("CIATTO_BOT_AI_CLIENT_ID"))
	cfg.aiClientSecret = secrets["CIATTO_BOT_AI_CLIENT_SECRET"]
	cfg.aiAudience = strings.TrimSpace(os.Getenv("CIATTO_AI_AUDIENCE"))
	cfg.knowledgeEmbeddingModel = strings.TrimSpace(agentBotEnv("CIATTO_BOT_KNOWLEDGE_EMBEDDING_MODEL"))
	cfg.knowledgeEmbeddingRevision = strings.TrimSpace(os.Getenv("AGENTBOT_EMBEDDING_REVISION"))
	cfg.workerConcurrency = boundedEnvInt("CIATTO_BOT_WORKER_CONCURRENCY", 2, 1, 16)
	cfg.workspaceConcurrency = boundedEnvInt("CIATTO_BOT_WORKSPACE_CONCURRENCY", 2, 1, 8)
	runtime, err := installconfig.Resolve(agentBotEnv("CIATTO_BOT_MODE"), cfg.environment, cfg.addr, cfg.oidcEnabled())
	if err != nil {
		panic(err)
	}
	cfg.mode, cfg.addr, cfg.environment = runtime.Mode, runtime.Address, runtime.Environment
	cfg.visionOAuthClientID = strings.TrimSpace(os.Getenv("AGENTBOT_VISION_OAUTH_CLIENT_ID"))
	cfg.visionOAuthRedirectURL = strings.TrimSpace(os.Getenv("AGENTBOT_VISION_OAUTH_REDIRECT_URL"))
	cfg.pluginOAuthClientID = strings.TrimSpace(agentBotEnv("CIATTO_BOT_PLUGIN_OAUTH_CLIENT_ID"))
	cfg.pluginOAuthRedirectURL = strings.TrimSpace(agentBotEnv("CIATTO_BOT_PLUGIN_OAUTH_REDIRECT_URL"))
	cfg.dataDir = envOr("CIATTO_BOT_DATA_DIR", defaultDataDir())
	metricsToken := secrets["CIATTO_BOT_METRICS_TOKEN"]
	if err := validateStartupConfig(cfg, metricsToken, envOr("AUTO_MIGRATE", "false")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if checkOnly {
		if err := json.NewEncoder(os.Stdout).Encode(startupConfigReport(cfg)); err != nil {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := openDB(ctx, cfg)
	if err != nil {
		panic(err)
	}
	defer db.pool.Close()
	sessions := &managedSessionStore{base: db, cfg: cfg}
	app := &application{
		db: db, cfg: cfg, sessions: sessions, ai: newClientCredentialsAIToken(cfg),
		runners: newRunnerHub(), browser: browser.NewManager(cfg.dataDir), computer: computeruse.NewController(),
		afterActionReviews: true,
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if app.browser != nil {
			_ = app.browser.Shutdown(shutCtx)
		}
	}()
	if cfg.isLocalOrHybrid() {
		bridge, bErr := mcpbridge.NewBridge()
		if bErr != nil {
			panic(bErr)
		}
		app.mcpBridge = bridge
		app.providers = providers.NewManager(cfg.dataDir)
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = app.providers.Shutdown(shutCtx)
			_ = app.mcpBridge.Close(shutCtx)
		}()
		if err := app.ensureLocalBootstrap(ctx); err != nil {
			panic(err)
		}
	}
	warmPythonSandbox()
	if cfg.aiClientSecret == "" && cfg.mode == "cloud" {
		fmt.Println("AgentBot managed AI is not configured; connect a user-provided provider and runner to execute agents.")
	}
	mux := http.NewServeMux()
	metrics := newProcessMetrics()
	metrics.register(mux, metricsToken)
	registerLiveness(mux, cfg.mode)
	mux.HandleFunc("GET /health/ready", runtimeReadinessHandler(cfg, db.pool.Ping, app.runtimeSchemaReady, pythonSandboxStatus))
	mux.HandleFunc("GET /api/auth/login", consoleOIDCLoginHandler(cfg, sessions))
	if publicCloudSignup(cfg, agentBotEnv("AGENTBOT_PUBLIC_SIGNUP")) {
		mux.HandleFunc("GET /api/auth/callback", consoleOIDCCallbackHandler(cfg, sessions, app.onboardPublicWorkspace))
	} else {
		mux.HandleFunc("GET /api/auth/callback", consoleOIDCCallbackHandler(cfg, sessions))
	}
	mux.HandleFunc("GET /api/auth/session", consoleSessionContextHandler(cfg, sessions))
	mux.HandleFunc("POST /api/auth/logout", consoleAuthLogoutHandler(sessions))
	mux.HandleFunc("GET /oauth/client-metadata.json", pluginClientMetadataHTTP(cfg))
	mux.HandleFunc("GET /api/plugins/oauth/callback", app.pluginOAuthCallbackHTTP)
	app.registerPublicAndAPIRoutes(mux)
	mux.Handle("/", staticSPA(cfg.dist))
	server := &http.Server{Addr: cfg.addr, Handler: withRequestID(metrics.observe(securityHeaders(csrfProtection(mux)))), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 5 * time.Minute, IdleTimeout: 60 * time.Second}
	go app.worker(ctx)
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(c)
	}()
	fmt.Printf("AgentBot %s listening on %s\n", version, cfg.addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		panic(err)
	}
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' data: blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(self), geolocation=()")
		if requestIsHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
