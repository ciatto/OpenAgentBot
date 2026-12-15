package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

type providerAccountView struct {
	WorkspaceID    string            `json:"workspace_id"`
	ProviderID     string            `json:"provider_id"`
	ID             string            `json:"id"`
	Label          string            `json:"label"`
	Email          string            `json:"email,omitempty"`
	PlanType       string            `json:"plan_type,omitempty"`
	AuthMethod     string            `json:"auth_method"`
	StateDir       string            `json:"state_dir,omitempty"`
	EndpointURL    string            `json:"endpoint_url,omitempty"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	HasAPIKey      bool              `json:"has_api_key"`
	Status         string            `json:"status"`
	RateLimitUntil *time.Time        `json:"rate_limit_until,omitempty"`
	Usage          json.RawMessage   `json:"usage,omitempty"`
	Priority       int               `json:"priority"`
	Enabled        bool              `json:"enabled"`
}

func validProviderID(id string) bool {
	switch id {
	case providers.ProviderCodex,
		providers.ProviderClaude,
		providers.ProviderAntigravity,
		providers.ProviderGrok,
		providers.ProviderOpenCode,
		providers.ProviderCursor,
		providers.ProviderCline,
		providers.ProviderKimi,
		providers.ProviderDevin,
		providers.ProviderCopilot,
		providers.ProviderMistral,
		providers.ProviderHermes,
		providers.ProviderCiattoAI,
		providers.ProviderOpenAICompat,
		providers.ProviderCustomACP:
		return true
	}
	return false
}

func (a *application) loadProviderAccounts(ctx context.Context, ws, filterProvider string) ([]providers.AccountConfig, []providerAccountView, error) {
	query := `
SELECT provider_id,id,label,email,plan_type,auth_method,state_dir,endpoint_url,command,args,secret_encrypted,env_json,status,rate_limit_until,usage_json,priority,enabled
FROM bot_provider_accounts
WHERE workspace_id=$1`
	args := []any{ws}
	if filterProvider != "" {
		query += " AND provider_id=$2"
		args = append(args, filterProvider)
	}
	query += " ORDER BY provider_id, priority, created_at"

	rows, err := a.db.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var configs []providers.AccountConfig
	var views []providerAccountView
	for rows.Next() {
		var cfg providers.AccountConfig
		var argsBytes, envBytes, usageBytes, sealed []byte
		if err := rows.Scan(
			&cfg.ProviderID, &cfg.ID, &cfg.Label, &cfg.Email, &cfg.PlanType,
			&cfg.AuthMethod, &cfg.StateDir, &cfg.EndpointURL, &cfg.Command,
			&argsBytes, &sealed, &envBytes, &cfg.Status, &cfg.RateLimitUntil,
			&usageBytes, &cfg.Priority, &cfg.Enabled,
		); err != nil {
			return nil, nil, err
		}
		cfg.WorkspaceID = ws
		_ = json.Unmarshal(argsBytes, &cfg.Args)
		_ = json.Unmarshal(envBytes, &cfg.Env)
		hasKey := len(sealed) > 0
		if hasKey {
			if plain, openErr := a.db.open(sealed, ws+":provider:"+cfg.ProviderID+":"+cfg.ID); openErr == nil {
				cfg.APIKey = plain
			}
		}
		configs = append(configs, cfg)
		views = append(views, providerAccountView{
			WorkspaceID:    ws,
			ProviderID:     cfg.ProviderID,
			ID:             cfg.ID,
			Label:          cfg.Label,
			Email:          cfg.Email,
			PlanType:       cfg.PlanType,
			AuthMethod:     cfg.AuthMethod,
			StateDir:       cfg.StateDir,
			EndpointURL:    cfg.EndpointURL,
			Command:        cfg.Command,
			Args:           cfg.Args,
			Env:            cfg.Env,
			HasAPIKey:      hasKey,
			Status:         cfg.Status,
			RateLimitUntil: cfg.RateLimitUntil,
			Usage:          usageBytes,
			Priority:       cfg.Priority,
			Enabled:        cfg.Enabled,
		})
	}
	return configs, views, rows.Err()
}

func (a *application) providersCatalogPayload(ctx context.Context, ws string) map[string]any {
	// Cloud mode has no local CLI manager, and detection can also return nil.
	// Never serialize detections as JSON null: consumers expect a list.
	var detections []providers.ProviderDetection
	if a.providers != nil {
		detections = a.providers.DetectAll(ctx)
	}
	if detections == nil {
		detections = []providers.ProviderDetection{}
	}
	_, views, err := a.loadProviderAccounts(ctx, ws, "")
	if err != nil {
		views = []providerAccountView{}
	}
	if views == nil {
		views = []providerAccountView{}
	}

	modelsByProvider := map[string][]providers.ModelOption{
		providers.ProviderCiattoAI: {
			{ID: "openai/gpt-6-luna", Name: "GPT-6 Luna · Econômico", ProviderID: providers.ProviderCiattoAI},
			{ID: "openai/gpt-6.1-terra", Name: "GPT-6.1 Terra · Rotina", ProviderID: providers.ProviderCiattoAI},
			{ID: "openai/gpt-6.2-sol", Name: "GPT-6.2 Sol · Escalação", ProviderID: providers.ProviderCiattoAI},
			{ID: "openai/gpt-6.2-astra", Name: "GPT-6.2 Astra · Premium sob escolha", ProviderID: providers.ProviderCiattoAI},
			{ID: "openai/gpt-6.1-sol", Name: "GPT-6.1 Sol · Compatibilidade", ProviderID: providers.ProviderCiattoAI},
		},
	}
	for _, det := range detections {
		if len(det.Models) > 0 {
			modelsByProvider[det.ProviderID] = append(modelsByProvider[det.ProviderID], det.Models...)
		}
	}
	if a.providers != nil {
		for _, pid := range []string{providers.ProviderClaude, providers.ProviderCodex} {
			if len(modelsByProvider[pid]) == 0 {
				if drv, ok := a.providers.Driver(pid); ok {
					if m, mErr := drv.ListModels(ctx, providers.AccountConfig{ID: "default", ProviderID: pid}); mErr == nil {
						modelsByProvider[pid] = m
					}
				}
			}
		}
	}

	return map[string]any{
		"mode":       a.cfg.mode,
		"detections": detections,
		"accounts":   views,
		"models":     modelsByProvider,
	}
}

func (a *application) providersHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	writeJSON(w, http.StatusOK, a.providersCatalogPayload(r.Context(), who.workspace))
}

func (a *application) saveProviderAccountHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	providerID := strings.TrimSpace(r.PathValue("provider"))
	if !validProviderID(providerID) {
		apiError(w, errInvalid)
		return
	}
	var in struct {
		ID          string            `json:"id"`
		Label       string            `json:"label"`
		Email       string            `json:"email"`
		AuthMethod  string            `json:"auth_method"`
		StateDir    string            `json:"state_dir"`
		EndpointURL string            `json:"endpoint_url"`
		Command     string            `json:"command"`
		Args        []string          `json:"args"`
		APIKey      string            `json:"api_key"`
		Env         map[string]string `json:"env"`
		Priority    int               `json:"priority"`
		Enabled     *bool             `json:"enabled"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("acct")
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = id
	}
	authMethod := strings.TrimSpace(in.AuthMethod)
	if authMethod == "" {
		if strings.TrimSpace(in.APIKey) != "" {
			authMethod = "api_key"
		} else if strings.TrimSpace(in.EndpointURL) != "" {
			authMethod = "endpoint"
		} else {
			authMethod = "cli"
		}
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	var count int
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT count(*) FROM bot_provider_accounts WHERE workspace_id=$1 AND provider_id=$2 AND id<>$3`,
		who.workspace, providerID, id).Scan(&count); err != nil {
		apiError(w, err)
		return
	}
	if count >= providers.MaxAccountsPerProvider {
		writeError(w, http.StatusBadRequest, "ACCOUNT_LIMIT_REACHED", "Limite de 20 contas por provedor atingido.")
		return
	}

	var sealed []byte
	if strings.TrimSpace(in.APIKey) != "" {
		var err error
		sealed, err = a.db.seal(strings.TrimSpace(in.APIKey), who.workspace+":provider:"+providerID+":"+id)
		if err != nil {
			apiError(w, err)
			return
		}
	}
	argsJSON, _ := json.Marshal(in.Args)
	envJSON, _ := json.Marshal(in.Env)

	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_accounts(workspace_id,provider_id,id,label,email,auth_method,state_dir,endpoint_url,command,args,secret_encrypted,env_json,status,priority,enabled)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'ready',$13,$14)
ON CONFLICT(workspace_id,provider_id,id) DO UPDATE SET
 label=EXCLUDED.label,
 email=CASE WHEN EXCLUDED.email<>'' THEN EXCLUDED.email ELSE bot_provider_accounts.email END,
 auth_method=EXCLUDED.auth_method,
 state_dir=EXCLUDED.state_dir,
 endpoint_url=EXCLUDED.endpoint_url,
 command=EXCLUDED.command,
 args=EXCLUDED.args,
 secret_encrypted=CASE WHEN length(EXCLUDED.secret_encrypted)>0 THEN EXCLUDED.secret_encrypted ELSE bot_provider_accounts.secret_encrypted END,
 env_json=EXCLUDED.env_json,
 priority=EXCLUDED.priority,
 enabled=EXCLUDED.enabled,
 updated_at=now()`,
		who.workspace, providerID, id, label, strings.TrimSpace(in.Email), authMethod,
		strings.TrimSpace(in.StateDir), strings.TrimSpace(in.EndpointURL), strings.TrimSpace(in.Command),
		argsJSON, sealed, envJSON, in.Priority, enabled)
	if err != nil {
		apiError(w, err)
		return
	}
	if a.providers != nil {
		a.providers.Failover.ClearAccount(providerID, id)
	}
	_, views, err := a.loadProviderAccounts(r.Context(), who.workspace, providerID)
	if err != nil {
		apiError(w, err)
		return
	}
	for _, v := range views {
		if v.ID == id {
			writeJSON(w, http.StatusOK, v)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "provider_id": providerID})
}

func (a *application) deleteProviderAccountHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	providerID := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	if !validProviderID(providerID) || id == "" {
		apiError(w, errInvalid)
		return
	}
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_provider_accounts WHERE workspace_id=$1 AND provider_id=$2 AND id=$3`, who.workspace, providerID, id)
	if err != nil {
		apiError(w, err)
		return
	}
	if a.providers != nil {
		a.providers.Failover.ClearAccount(providerID, id)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) findAccountConfig(ctx context.Context, ws, providerID, accountID string) (providers.AccountConfig, error) {
	cfgs, _, err := a.loadProviderAccounts(ctx, ws, providerID)
	if err != nil {
		return providers.AccountConfig{}, err
	}
	for _, c := range cfgs {
		if c.ID == accountID {
			return c, nil
		}
	}
	return providers.AccountConfig{
		WorkspaceID: ws,
		ProviderID:  providerID,
		ID:          accountID,
		Label:       accountID,
		Enabled:     true,
	}, nil
}

func (a *application) signInProviderAccountHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	providerID := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	if !validProviderID(providerID) || id == "" {
		apiError(w, errInvalid)
		return
	}
	var in struct {
		Method string `json:"method"`
		APIKey string `json:"api_key"`
	}
	_ = readBody(w, r, &in)
	if a.providers == nil {
		writeError(w, http.StatusBadRequest, "RUNNER_REQUIRED", "Nenhum runtime local ativo neste servidor; execute via ciatto-runner pareado.")
		return
	}
	drv, ok := a.providers.Driver(providerID)
	if !ok {
		apiError(w, errInvalid)
		return
	}
	acct, err := a.findAccountConfig(r.Context(), who.workspace, providerID, id)
	if err != nil {
		apiError(w, err)
		return
	}
	if strings.TrimSpace(in.APIKey) != "" {
		acct.APIKey = strings.TrimSpace(in.APIKey)
		sealed, sealErr := a.db.seal(acct.APIKey, who.workspace+":provider:"+providerID+":"+id)
		if sealErr == nil {
			_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_accounts(workspace_id,provider_id,id,label,auth_method,secret_encrypted,status,enabled)
VALUES($1,$2,$3,$3,'api_key',$4,'ready',true)
ON CONFLICT(workspace_id,provider_id,id) DO UPDATE SET secret_encrypted=EXCLUDED.secret_encrypted,auth_method='api_key',status='ready',updated_at=now()`,
				who.workspace, providerID, id, sealed)
		}
	}
	res, err := drv.StartSignIn(r.Context(), acct, in.Method)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SIGNIN_FAILED", err.Error())
		return
	}
	a.providers.Failover.ClearAccount(providerID, id)
	writeJSON(w, http.StatusOK, res)
}

func (a *application) testProviderAccountHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	providerID := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	if !validProviderID(providerID) || id == "" {
		apiError(w, errInvalid)
		return
	}
	if providerID == providers.ProviderCiattoAI {
		configured := a.cfg.aiClientSecret != ""
		writeJSON(w, http.StatusOK, map[string]any{
			"status": providers.AccountStatus{
				ProviderID: providerID,
				AccountID:  id,
				LoggedIn:   configured,
				AuthMethod: "client_credentials",
			},
			"models": []providers.ModelOption{},
		})
		return
	}
	if a.providers == nil {
		writeError(w, http.StatusBadRequest, "RUNNER_REQUIRED", "Runtime local indisponível no modo cloud puro; conecte um ciatto-runner.")
		return
	}
	drv, ok := a.providers.Driver(providerID)
	if !ok {
		apiError(w, errInvalid)
		return
	}
	acct, err := a.findAccountConfig(r.Context(), who.workspace, providerID, id)
	if err != nil {
		apiError(w, err)
		return
	}
	st, stErr := drv.AccountStatus(r.Context(), acct)
	models, _ := drv.ListModels(r.Context(), acct)
	if stErr == nil && st.LoggedIn {
		usageJSON, _ := json.Marshal(st.RateLimits)
		_, _ = a.db.pool.Exec(r.Context(), `
UPDATE bot_provider_accounts
SET email=CASE WHEN $4<>'' THEN $4 ELSE email END,
    plan_type=CASE WHEN $5<>'' THEN $5 ELSE plan_type END,
    status='ready',usage_json=$6,updated_at=now()
WHERE workspace_id=$1 AND provider_id=$2 AND id=$3`,
			who.workspace, providerID, id, st.Email, st.PlanType, usageJSON)
		a.providers.Failover.ClearAccount(providerID, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": st,
		"models": models,
		"error":  errorString(stErr),
	})
}

func (a *application) installCodexHTTP(w http.ResponseWriter, r *http.Request, _ actor) {
	if a.providers == nil {
		writeError(w, http.StatusBadRequest, "LOCAL_UNAVAILABLE", "Instalação gerenciada exige modo local ou híbrido.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	bin, ver, err := a.providers.Registry.InstallManagedCodex(ctx)
	if err != nil {
		writeError(w, http.StatusBadRequest, "CODEX_INSTALL_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"installed":   true,
		"binary_path": bin,
		"version":     ver,
	})
}

func errorString(err error) string {
	if err == nil || errors.Is(err, context.Canceled) {
		return ""
	}
	return err.Error()
}

// v3 Stage 2: 12 Managed Provider Runtimes, Isolated Versioning, Diagnostics & Settings

func (a *application) loadRuntimeRows(ctx context.Context, ws string) map[string]map[string]any {
	out := map[string]map[string]any{}
	rows, err := a.db.pool.Query(ctx, `
SELECT provider_id,active_version,installed_versions,binary_path,install_status,diagnostics_json,provider_settings
FROM bot_provider_runtimes WHERE workspace_id=$1`, ws)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var pid, activeVer, binPath, instStatus string
		var versionsRaw, diagRaw, settingsRaw []byte
		if rows.Scan(&pid, &activeVer, &versionsRaw, &binPath, &instStatus, &diagRaw, &settingsRaw) == nil {
			var versions []string
			var diag, settings map[string]any
			_ = json.Unmarshal(versionsRaw, &versions)
			_ = json.Unmarshal(diagRaw, &diag)
			_ = json.Unmarshal(settingsRaw, &settings)
			out[pid] = map[string]any{
				"provider_id":        pid,
				"active_version":     activeVer,
				"installed_versions": versions,
				"binary_path":        binPath,
				"install_status":     instStatus,
				"diagnostics":        diag,
				"provider_settings":  settings,
			}
		}
	}
	return out
}

func (a *application) providerCatalogV3HTTP(w http.ResponseWriter, r *http.Request, who actor) {
	payload := a.providersCatalogPayload(r.Context(), who.workspace)
	payload["adapters"] = providers.AllDedicatedAdapters()
	payload["runtimes"] = a.loadRuntimeRows(r.Context(), who.workspace)
	writeJSON(w, http.StatusOK, payload)
}

func (a *application) installProviderRuntimeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	pid := strings.TrimSpace(r.PathValue("provider"))
	if !validProviderID(pid) || a.providers == nil || a.providers.RuntimeMgr == nil {
		apiError(w, errInvalid)
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	_ = readBody(w, r, &in)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	ver, bin, err := a.providers.RuntimeMgr.InstallVersion(ctx, pid, in.Version)
	if err != nil {
		writeError(w, http.StatusBadRequest, "RUNTIME_INSTALL_FAILED", err.Error())
		return
	}
	versionsJSON, _ := json.Marshal(a.providers.RuntimeMgr.ListInstalledVersions(pid))
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_runtimes(workspace_id,provider_id,active_version,installed_versions,binary_path,install_status,last_checked_at)
VALUES($1,$2,$3,$4::jsonb,$5,'installed',now())
ON CONFLICT(workspace_id,provider_id) DO UPDATE SET
 active_version=EXCLUDED.active_version,installed_versions=EXCLUDED.installed_versions,
 binary_path=EXCLUDED.binary_path,install_status='installed',last_checked_at=now()`,
		who.workspace, pid, ver, string(versionsJSON), bin)
	writeJSON(w, http.StatusOK, map[string]any{"installed": true, "provider_id": pid, "version": ver, "binary_path": bin})
}

func (a *application) switchProviderRuntimeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	pid := strings.TrimSpace(r.PathValue("provider"))
	var in struct {
		Version string `json:"version"`
	}
	if !validProviderID(pid) || readBody(w, r, &in) != nil || strings.TrimSpace(in.Version) == "" || a.providers == nil || a.providers.RuntimeMgr == nil {
		apiError(w, errInvalid)
		return
	}
	if err := a.providers.RuntimeMgr.SwitchVersion(pid, in.Version); err != nil {
		writeError(w, http.StatusBadRequest, "RUNTIME_SWITCH_FAILED", err.Error())
		return
	}
	bin := a.providers.RuntimeMgr.ResolveAnyBinary(pid)
	versionsJSON, _ := json.Marshal(a.providers.RuntimeMgr.ListInstalledVersions(pid))
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_runtimes(workspace_id,provider_id,active_version,installed_versions,binary_path,install_status,last_checked_at)
VALUES($1,$2,$3,$4::jsonb,$5,'installed',now())
ON CONFLICT(workspace_id,provider_id) DO UPDATE SET active_version=EXCLUDED.active_version,binary_path=EXCLUDED.binary_path,last_checked_at=now()`,
		who.workspace, pid, strings.TrimSpace(in.Version), string(versionsJSON), bin)
	writeJSON(w, http.StatusOK, map[string]any{"switched": true, "provider_id": pid, "version": in.Version, "binary_path": bin})
}

func (a *application) updateProviderRuntimeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	pid := strings.TrimSpace(r.PathValue("provider"))
	if !validProviderID(pid) || a.providers == nil || a.providers.RuntimeMgr == nil {
		apiError(w, errInvalid)
		return
	}
	spec, ok := providers.LookupAdapter(pid)
	if !ok {
		apiError(w, errInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	ver, bin, err := a.providers.RuntimeMgr.InstallVersion(ctx, pid, spec.LatestVersion)
	if err != nil {
		writeError(w, http.StatusBadRequest, "RUNTIME_UPDATE_FAILED", err.Error())
		return
	}
	versionsJSON, _ := json.Marshal(a.providers.RuntimeMgr.ListInstalledVersions(pid))
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_runtimes(workspace_id,provider_id,active_version,installed_versions,binary_path,install_status,last_checked_at)
VALUES($1,$2,$3,$4::jsonb,$5,'installed',now())
ON CONFLICT(workspace_id,provider_id) DO UPDATE SET active_version=EXCLUDED.active_version,installed_versions=EXCLUDED.installed_versions,binary_path=EXCLUDED.binary_path,last_checked_at=now()`,
		who.workspace, pid, ver, string(versionsJSON), bin)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "provider_id": pid, "version": ver, "binary_path": bin})
}

func (a *application) providerDiagnosticsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	pid := strings.TrimSpace(r.PathValue("provider"))
	if !validProviderID(pid) || a.providers == nil || a.providers.RuntimeMgr == nil {
		apiError(w, errInvalid)
		return
	}
	drv, _ := a.providers.Driver(pid)
	acct, _ := a.findAccountConfig(r.Context(), who.workspace, pid, "default")
	var settingsRaw []byte
	_ = a.db.pool.QueryRow(r.Context(), `SELECT provider_settings FROM bot_provider_runtimes WHERE workspace_id=$1 AND provider_id=$2`, who.workspace, pid).Scan(&settingsRaw)
	settings := map[string]any{}
	_ = json.Unmarshal(settingsRaw, &settings)

	diag := a.providers.RuntimeMgr.DiagnoseProvider(r.Context(), drv, acct, settings)
	diagJSON, _ := json.Marshal(diag)
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_runtimes(workspace_id,provider_id,active_version,binary_path,install_status,diagnostics_json,last_checked_at)
VALUES($1,$2,$3,$4,$5,$6::jsonb,now())
ON CONFLICT(workspace_id,provider_id) DO UPDATE SET diagnostics_json=EXCLUDED.diagnostics_json,last_checked_at=now()`,
		who.workspace, pid, diag.ActiveVersion, diag.BinaryPath, map[bool]string{true: "installed", false: "not_installed"}[diag.Installed], string(diagJSON))
	writeJSON(w, http.StatusOK, map[string]any{"diagnostics": diag})
}

func (a *application) saveProviderSettingsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	pid := strings.TrimSpace(r.PathValue("provider"))
	if !validProviderID(pid) {
		apiError(w, errInvalid)
		return
	}
	var in struct {
		Settings map[string]any `json:"settings"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	settingsJSON, _ := json.Marshal(in.Settings)
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_provider_runtimes(workspace_id,provider_id,provider_settings,last_checked_at)
VALUES($1,$2,$3::jsonb,now())
ON CONFLICT(workspace_id,provider_id) DO UPDATE SET provider_settings=EXCLUDED.provider_settings,last_checked_at=now()`,
		who.workspace, pid, string(settingsJSON))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider_id": pid, "settings": in.Settings})
}
