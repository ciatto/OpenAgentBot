package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ciatto/OpenAgentBot/internal/installconfig"
	"github.com/ciatto/OpenAgentBot/internal/providers"
)

const (
	localWorkspaceID         = "ws_local"
	localOperatorIssuer      = "local"
	localOperatorSubject     = "usr_local_operator"
	localOperatorTokenPrefix = "local-operator:"
)

func defaultDataDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".agentbot")
	}
	return ".agentbot"
}

func (c config) isLocalOrHybrid() bool {
	return c.mode == "local" || c.mode == "hybrid"
}

func localOperatorToken(encKey, workspaceID string) string {
	mac := hmac.New(sha256.New, []byte("ciatto-bot-local-operator-v1\x00"+encKey))
	mac.Write([]byte(workspaceID))
	return localOperatorTokenPrefix + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *application) verifyLocalOperatorToken(token string) (humanIdentity, bool) {
	if !a.cfg.isLocalOrHybrid() || a.cfg.encryptionKey == "" {
		return humanIdentity{}, false
	}
	expected := localOperatorToken(a.cfg.encryptionKey, localWorkspaceID)
	if len(token) != len(expected) || hmac.Equal([]byte(token), []byte(expected)) == false {
		return humanIdentity{}, false
	}
	return humanIdentity{
		Issuer:        localOperatorIssuer,
		Subject:       localOperatorSubject,
		Email:         "local@ciatto.app",
		EmailVerified: true,
		DisplayName:   "Operador Local",
	}, true
}

func (a *application) localAuthLoginHTTP(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.isLocalOrHybrid() {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Local authentication is disabled in cloud mode.")
		return
	}
	if !installconfig.DirectLocalRequest(r) {
		writeError(w, http.StatusForbidden, "LOCAL_ONLY", "Local authentication requires a direct loopback request.")
		return
	}
	ctx := r.Context()
	if err := a.ensureLocalBootstrap(ctx); err != nil {
		apiError(w, err)
		return
	}
	tok := localOperatorToken(a.cfg.encryptionKey, localWorkspaceID)
	id, ttl, err := createSession(ctx, a.sessions, tok, true)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "SESSION_UNAVAILABLE", "Não foi possível criar sessão local.")
		return
	}
	setSessionCookie(w, r, id, ttl, true)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"mode":         a.cfg.mode,
		"workspace_id": localWorkspaceID,
		"identity": map[string]any{
			"display_name": "Operador Local",
			"subject":      localOperatorSubject,
		},
	})
}

func (a *application) ensureLocalBootstrap(ctx context.Context) error {
	if !a.cfg.isLocalOrHybrid() || a.db == nil {
		return nil
	}
	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
INSERT INTO bot_workspaces(id,organization_id,application_id,owner_subject,status)
VALUES($1,'local_org','local_ciatto_bot',$2,'active')
ON CONFLICT(id) DO NOTHING`, localWorkspaceID, localOperatorSubject); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO bot_workspace_members(workspace_id,id,issuer,subject,role,status,email,display_name,added_by)
VALUES($1,'mem_local_owner',$2,$3,'owner','active','local@ciatto.app','Operador Local','bootstrap')
ON CONFLICT(workspace_id,issuer,subject) DO NOTHING`, localWorkspaceID, localOperatorIssuer, localOperatorSubject); err != nil {
		return err
	}

	var hasCoordinator bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bots WHERE workspace_id=$1 AND id='ciatto')`, localWorkspaceID).Scan(&hasCoordinator); err != nil {
		return err
	}
	if !hasCoordinator {
		defaultProvider := providers.ProviderCiattoAI
		defaultModel := ""
		if a.providers != nil {
			for _, det := range a.providers.DetectAll(ctx) {
				if det.Installed && det.LoggedIn && det.ProviderID != providers.ProviderOpenAICompat && det.ProviderID != providers.ProviderCustomACP {
					defaultProvider = det.ProviderID
					if len(det.Models) > 0 {
						defaultModel = det.Models[0].ID
					}
					break
				}
			}
		}
		caps, _ := json.Marshal([]string{"Coordenação", "Pesquisa", "Código", "Automação"})
		resps, _ := json.Marshal([]string{"Organizar equipe e ferramentas", "Executar tarefas locais e em nuvem com autonomia"})
		workDir := filepath.Join(a.cfg.dataDir, "workspaces", localWorkspaceID, "ciatto")
		_ = os.MkdirAll(workDir, 0755)
		_, err = tx.Exec(ctx, `
INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities,provider_id,provider_account_id,model_id,autonomy_mode,workspace_dir)
VALUES($1,'ciatto','Ciatto','ciatto','Coordenador Geral','Você é o coordenador autônomo do workspace. Execute pedidos de ponta a ponta usando ferramentas locais, MCPs e sua equipe de bots.','','active',$2,$3,$4,'default',$5,'autonomous',$6)
ON CONFLICT(workspace_id,id) DO NOTHING`,
			localWorkspaceID, caps, resps, defaultProvider, defaultModel, workDir)
		if err != nil {
			return err
		}
		snapshot, _ := json.Marshal(Bot{
			ID:                "ciatto",
			Name:              "Ciatto",
			Nickname:          "ciatto",
			Role:              "Coordenador Geral",
			Status:            "active",
			Revision:          1,
			Capabilities:      []string{"Coordenação", "Pesquisa", "Código", "Automação"},
			Responsibilities:  []string{"Organizar equipe e ferramentas", "Executar tarefas locais e em nuvem com autonomia"},
			Personality:       []string{"estrategico", "pragmatico", "acolhedor"},
			ProviderID:        defaultProvider,
			ProviderAccountID: "default",
			ModelID:           defaultModel,
			AutonomyMode:      providers.AutonomyAutonomous,
			WorkspaceDir:      workDir,
		})
		_, _ = tx.Exec(ctx, `INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,'ciatto',1,'bot',$2) ON CONFLICT DO NOTHING`, localWorkspaceID, snapshot)
	}

	for _, p := range []struct {
		id    string
		label string
		auth  string
	}{
		{providers.ProviderCodex, "Codex Padrão (~/.codex)", "cli"},
		{providers.ProviderClaude, "Claude Padrão (~/.claude)", "cli"},
		{providers.ProviderAntigravity, "Gemini Antigravity Padrão", "oauth"},
		{providers.ProviderCiattoAI, "Ciatto AI Gateway", "service"},
	} {
		_, _ = tx.Exec(ctx, `
INSERT INTO bot_provider_accounts(workspace_id,provider_id,id,label,auth_method,status,priority,enabled)
VALUES($1,$2,'default',$3,$4,'ready',0,true)
ON CONFLICT(workspace_id,provider_id,id) DO NOTHING`, localWorkspaceID, p.id, p.label, p.auth)
	}

	return tx.Commit(ctx)
}
