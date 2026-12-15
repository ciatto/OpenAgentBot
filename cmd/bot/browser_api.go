package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func (a *application) botBrowserKey(ws, botID string) string {
	return ws + ":" + botID
}

func (a *application) resolveBotRunner(ctx context.Context, ws, botID string) (string, error) {
	bots, err := a.bots(ctx, ws)
	if err != nil {
		return "", err
	}
	for _, b := range bots {
		if b.ID == botID {
			return strings.TrimSpace(b.RunnerID), nil
		}
	}
	return "", errInvalid
}

func (a *application) browserStatusHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	runnerID, err := a.resolveBotRunner(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "status"})
		if batch, dErr := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "browser_action", WorkspaceID: who.workspace, BotID: botID, Text: string(raw),
		}, nil); dErr == nil && len(batch.Data) > 0 {
			writeRunnerJSON(w, batch.Data)
			return
		}
	}
	if a.browser == nil {
		writeJSON(w, http.StatusOK, browser.BrowserStatus{Available: browser.FindChromeBinary() != ""})
		return
	}
	writeJSON(w, http.StatusOK, a.browser.Status(r.Context(), a.botBrowserKey(who.workspace, botID)))
}

func (a *application) browserOpenHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	runnerID, err := a.resolveBotRunner(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	var in browser.OpenOptions
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.ProfileID != "" {
		var pProxy, pUA, pExit string
		if pErr := a.db.pool.QueryRow(r.Context(), `
SELECT proxy_url,user_agent,exit_runner_id FROM bot_browser_profiles WHERE workspace_id=$1 AND id=$2`,
			who.workspace, strings.TrimSpace(in.ProfileID)).Scan(&pProxy, &pUA, &pExit); pErr == nil {
			if in.ProxyURL == "" {
				in.ProxyURL = pProxy
			}
			if in.UserAgent == "" {
				in.UserAgent = pUA
			}
			if in.ExitRunnerID == "" {
				in.ExitRunnerID = pExit
			}
		}
	}
	if runnerID == "" && in.ExitRunnerID != "" {
		runnerID = strings.TrimSpace(in.ExitRunnerID)
	}
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "open", "url": in.URL, "headed": in.Headed, "profile_id": in.ProfileID, "proxy_url": in.ProxyURL})
		batch, dErr := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "browser_action", WorkspaceID: who.workspace, BotID: botID, Text: string(raw),
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "BROWSER_RUNNER_FAILED", dErr.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.browser == nil {
		writeError(w, http.StatusBadRequest, "BROWSER_UNAVAILABLE", "Gerenciador de navegador não inicializado.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	st, err := a.browser.Open(ctx, a.botBrowserKey(who.workspace, botID), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BROWSER_OPEN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *application) browserNavigateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	runnerID, err := a.resolveBotRunner(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.URL) == "" {
		apiError(w, errInvalid)
		return
	}
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "navigate", "url": in.URL})
		batch, dErr := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "browser_action", WorkspaceID: who.workspace, BotID: botID, Text: string(raw),
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "BROWSER_RUNNER_FAILED", dErr.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.browser == nil {
		writeError(w, http.StatusBadRequest, "BROWSER_UNAVAILABLE", "Gerenciador de navegador não inicializado.")
		return
	}
	key := a.botBrowserKey(who.workspace, botID)
	if err := a.browser.Navigate(r.Context(), key, in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "BROWSER_NAVIGATE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.browser.Status(r.Context(), key))
}

func (a *application) browserActionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	runnerID, err := a.resolveBotRunner(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	var in struct {
		Action string  `json:"action"` // click | scroll | type | key | back | reload | eval | snapshot
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		DeltaX float64 `json:"delta_x"`
		DeltaY float64 `json:"delta_y"`
		Text   string  `json:"text"`
		Key    string  `json:"key"`
		Script string  `json:"script"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Action) == "" {
		apiError(w, errInvalid)
		return
	}
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{
			"op": "action", "action": in.Action, "x": in.X, "y": in.Y,
			"delta_x": in.DeltaX, "delta_y": in.DeltaY, "text": in.Text, "key": in.Key, "script": in.Script,
		})
		batch, dErr := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "browser_action", WorkspaceID: who.workspace, BotID: botID, Text: string(raw),
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "BROWSER_RUNNER_FAILED", dErr.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.browser == nil {
		writeError(w, http.StatusBadRequest, "BROWSER_UNAVAILABLE", "Gerenciador de navegador não inicializado.")
		return
	}
	key := a.botBrowserKey(who.workspace, botID)
	switch in.Action {
	case "click":
		err = a.browser.Click(r.Context(), key, in.X, in.Y)
	case "scroll":
		err = a.browser.Scroll(r.Context(), key, in.DeltaX, in.DeltaY)
	case "type":
		err = a.browser.Type(r.Context(), key, in.Text)
	case "key":
		err = a.browser.PressKey(r.Context(), key, in.Key)
	case "back":
		err = a.browser.Back(r.Context(), key)
	case "reload":
		err = a.browser.Reload(r.Context(), key)
	case "eval":
		val, eErr := a.browser.Evaluate(r.Context(), key, in.Script)
		if eErr != nil {
			writeError(w, http.StatusBadRequest, "BROWSER_EVAL_FAILED", eErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": val})
		return
	case "snapshot":
		snap, sErr := a.browser.SnapshotDOM(r.Context(), key)
		if sErr != nil {
			writeError(w, http.StatusBadRequest, "BROWSER_SNAPSHOT_FAILED", sErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
		return
	default:
		apiError(w, errInvalid)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "BROWSER_ACTION_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *application) browserScreenshotHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	runnerID, err := a.resolveBotRunner(r.Context(), who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "screenshot"})
		batch, dErr := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "browser_action", WorkspaceID: who.workspace, BotID: botID, Text: string(raw),
		}, nil)
		if dErr != nil {
			writeError(w, http.StatusBadGateway, "BROWSER_RUNNER_FAILED", dErr.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.browser == nil {
		writeError(w, http.StatusBadRequest, "BROWSER_UNAVAILABLE", "Gerenciador de navegador não inicializado.")
		return
	}
	shot, err := a.browser.Screenshot(r.Context(), a.botBrowserKey(who.workspace, botID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "BROWSER_SCREENSHOT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, shot)
}

func (a *application) browserCloseHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	if _, err := a.resolveBotRunner(r.Context(), who.workspace, botID); err != nil {
		apiError(w, err)
		return
	}
	if a.browser != nil {
		_ = a.browser.Close(r.Context(), a.botBrowserKey(who.workspace, botID))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"closed": true})
}

func (a *application) browserAutofillHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	if _, err := a.resolveBotRunner(r.Context(), who.workspace, botID); err != nil {
		apiError(w, err)
		return
	}
	var in struct {
		CredentialID string `json:"credential_id"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.CredentialID) == "" {
		apiError(w, errInvalid)
		return
	}
	if a.browser == nil {
		writeError(w, http.StatusBadRequest, "BROWSER_UNAVAILABLE", "Gerenciador de navegador não inicializado.")
		return
	}
	var username string
	var sealed []byte
	err := a.db.pool.QueryRow(r.Context(), `
SELECT username,secret_encrypted FROM bot_vault_credentials WHERE workspace_id=$1 AND id=$2`,
		who.workspace, strings.TrimSpace(in.CredentialID)).Scan(&username, &sealed)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	secret, err := a.db.open(sealed, who.workspace+":vault:"+strings.TrimSpace(in.CredentialID))
	if err != nil {
		apiError(w, err)
		return
	}
	filled, err := a.browser.FillLogin(r.Context(), a.botBrowserKey(who.workspace, botID), username, secret)
	if err != nil {
		writeError(w, http.StatusBadRequest, "AUTOFILL_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"filled_fields": filled})
}

type vaultCredentialView struct {
	ID        string    `json:"id"`
	BotID     string    `json:"bot_id"`
	Domain    string    `json:"domain"`
	Label     string    `json:"label"`
	Username  string    `json:"username"`
	HasTOTP   bool      `json:"has_totp"`
	Notes     string    `json:"notes"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (a *application) vaultListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,domain,label,username,length(totp_encrypted)>0,notes,created_at,updated_at
FROM bot_vault_credentials
WHERE workspace_id=$1 AND ($2='' OR bot_id='' OR bot_id=$2)
ORDER BY updated_at DESC LIMIT 200`, who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []vaultCredentialView{}
	for rows.Next() {
		var v vaultCredentialView
		if rows.Scan(&v.ID, &v.BotID, &v.Domain, &v.Label, &v.Username, &v.HasTOTP, &v.Notes, &v.CreatedAt, &v.UpdatedAt) == nil {
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": out})
}

func (a *application) vaultSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID       string `json:"id"`
		BotID    string `json:"bot_id"`
		Domain   string `json:"domain"`
		Label    string `json:"label"`
		Username string `json:"username"`
		Secret   string `json:"secret"`
		TOTP     string `json:"totp"`
		Notes    string `json:"notes"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Label) == "" || len(in.Label) > 120 {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("cred")
	}
	if id != "" && strings.TrimSpace(in.Secret) == "" {
		// Require secret for new credentials.
		var exists bool
		_ = a.db.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM bot_vault_credentials WHERE workspace_id=$1 AND id=$2)`, who.workspace, id).Scan(&exists)
		if !exists {
			apiError(w, errInvalid)
			return
		}
	}
	var sealedSecret, sealedTOTP []byte
	var err error
	if strings.TrimSpace(in.Secret) != "" {
		sealedSecret, err = a.db.seal(in.Secret, who.workspace+":vault:"+id)
		if err != nil {
			apiError(w, err)
			return
		}
	}
	if strings.TrimSpace(in.TOTP) != "" {
		sealedTOTP, err = a.db.seal(strings.TrimSpace(in.TOTP), who.workspace+":vault-totp:"+id)
		if err != nil {
			apiError(w, err)
			return
		}
	}
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_vault_credentials(workspace_id,id,bot_id,domain,label,username,secret_encrypted,totp_encrypted,notes)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT(workspace_id,id) DO UPDATE SET
 bot_id=EXCLUDED.bot_id,
 domain=EXCLUDED.domain,
 label=EXCLUDED.label,
 username=EXCLUDED.username,
 secret_encrypted=CASE WHEN length(EXCLUDED.secret_encrypted)>0 THEN EXCLUDED.secret_encrypted ELSE bot_vault_credentials.secret_encrypted END,
 totp_encrypted=CASE WHEN length(EXCLUDED.totp_encrypted)>0 THEN EXCLUDED.totp_encrypted ELSE bot_vault_credentials.totp_encrypted END,
 notes=EXCLUDED.notes,
 updated_at=now()`,
		who.workspace, id, strings.TrimSpace(in.BotID), strings.TrimSpace(in.Domain),
		strings.TrimSpace(in.Label), strings.TrimSpace(in.Username), sealedSecret, sealedTOTP, strings.TrimSpace(in.Notes))
	if err != nil {
		apiError(w, err)
		return
	}
	var out vaultCredentialView
	_ = a.db.pool.QueryRow(r.Context(), `
SELECT id,bot_id,domain,label,username,length(totp_encrypted)>0,notes,created_at,updated_at
FROM bot_vault_credentials WHERE workspace_id=$1 AND id=$2`, who.workspace, id).
		Scan(&out.ID, &out.BotID, &out.Domain, &out.Label, &out.Username, &out.HasTOTP, &out.Notes, &out.CreatedAt, &out.UpdatedAt)
	writeJSON(w, http.StatusOK, out)
}

func (a *application) vaultDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_vault_credentials WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// v3 Stage 2: Shared Named Profiles, Proxies, Multi-Tabs & Idle Suspend, Recorder -> Workflow & Human Handoff

func (a *application) browserProfilesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,shared,proxy_url,exit_runner_id,idle_suspend_seconds,user_agent,created_at,updated_at
FROM bot_browser_profiles WHERE workspace_id=$1 ORDER BY updated_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, proxyURL, exitRunner, ua string
		var shared bool
		var suspendSec int
		var cr, up time.Time
		if rows.Scan(&id, &name, &shared, &proxyURL, &exitRunner, &suspendSec, &ua, &cr, &up) == nil {
			out = append(out, map[string]any{
				"id": id, "name": name, "shared": shared, "proxy_url": proxyURL,
				"exit_runner_id": exitRunner, "idle_suspend_seconds": suspendSec,
				"user_agent": ua, "created_at": cr, "updated_at": up,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

func (a *application) browserProfileSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID                 string `json:"id"`
		Name               string `json:"name"`
		Shared             *bool  `json:"shared"`
		ProxyURL           string `json:"proxy_url"`
		ExitRunnerID       string `json:"exit_runner_id"`
		IdleSuspendSeconds int    `json:"idle_suspend_seconds"`
		UserAgent          string `json:"user_agent"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		apiError(w, errInvalid)
		return
	}
	proxyURL, err := browser.ValidateProxyURL(in.ProxyURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PROXY", err.Error())
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("bprof")
	}
	shared := true
	if in.Shared != nil {
		shared = *in.Shared
	}
	if in.IdleSuspendSeconds <= 0 {
		in.IdleSuspendSeconds = 300
	}
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_browser_profiles(workspace_id,id,name,shared,proxy_url,exit_runner_id,idle_suspend_seconds,user_agent)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT(workspace_id,id) DO UPDATE SET
 name=EXCLUDED.name,shared=EXCLUDED.shared,proxy_url=EXCLUDED.proxy_url,
 exit_runner_id=EXCLUDED.exit_runner_id,idle_suspend_seconds=EXCLUDED.idle_suspend_seconds,
 user_agent=EXCLUDED.user_agent,updated_at=now()`,
		who.workspace, id, strings.TrimSpace(in.Name), shared, proxyURL, strings.TrimSpace(in.ExitRunnerID), in.IdleSuspendSeconds, strings.TrimSpace(in.UserAgent))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "name": strings.TrimSpace(in.Name), "shared": shared,
		"proxy_url": proxyURL, "exit_runner_id": in.ExitRunnerID, "idle_suspend_seconds": in.IdleSuspendSeconds,
	})
}

func (a *application) browserProfileDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_browser_profiles WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) browserTabsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	if a.browser == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tabs": []any{}})
		return
	}
	tabs, err := a.browser.ListTabs(r.Context(), a.botBrowserKey(who.workspace, botID))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"tabs": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tabs": tabs})
}

func (a *application) browserTabNewHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		URL string `json:"url"`
	}
	_ = readBody(w, r, &in)
	if a.browser == nil {
		apiError(w, errInvalid)
		return
	}
	tab, err := a.browser.NewTab(r.Context(), a.botBrowserKey(who.workspace, botID), in.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TAB_OPEN_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tab": tab})
}

func (a *application) browserTabActivateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	tabID := strings.TrimSpace(r.PathValue("tabId"))
	if a.browser == nil || tabID == "" {
		apiError(w, errInvalid)
		return
	}
	if err := a.browser.ActivateTab(r.Context(), a.botBrowserKey(who.workspace, botID), tabID); err != nil {
		writeError(w, http.StatusBadRequest, "TAB_ACTIVATE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"activated": true})
}

func (a *application) browserTabCloseHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	tabID := strings.TrimSpace(r.PathValue("tabId"))
	if a.browser == nil || tabID == "" {
		apiError(w, errInvalid)
		return
	}
	if err := a.browser.CloseTab(r.Context(), a.botBrowserKey(who.workspace, botID), tabID); err != nil {
		writeError(w, http.StatusBadRequest, "TAB_CLOSE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"closed": true})
}

func (a *application) browserTabsSuspendHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	if a.browser == nil {
		apiError(w, errInvalid)
		return
	}
	count, err := a.browser.SuspendIdleTabs(r.Context(), a.botBrowserKey(who.workspace, botID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "TAB_SUSPEND_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"suspended_count": count})
}

func (a *application) browserRecordingsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,profile_id,name,start_url,steps,status,created_at,updated_at
FROM bot_browser_recordings WHERE workspace_id=$1 AND ($2='' OR bot_id=$2) ORDER BY updated_at DESC LIMIT 50`, who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, bid, pid, name, startURL, status string
		var stepsRaw []byte
		var cr, up time.Time
		if rows.Scan(&id, &bid, &pid, &name, &startURL, &stepsRaw, &status, &cr, &up) == nil {
			var steps []browser.RecordedStep
			_ = json.Unmarshal(stepsRaw, &steps)
			out = append(out, map[string]any{
				"id": id, "bot_id": bid, "profile_id": pid, "name": name,
				"start_url": startURL, "steps": steps, "status": status, "created_at": cr, "updated_at": up,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recordings": out})
}

func (a *application) browserRecordingStartHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Name      string `json:"name"`
		ProfileID string `json:"profile_id"`
		StartURL  string `json:"start_url"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if in.Name == "" {
		in.Name = "Gravação Browser"
	}
	id := newID("brec")
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_browser_recordings(workspace_id,id,bot_id,profile_id,name,start_url,steps,status)
VALUES($1,$2,$3,$4,$5,$6,'[]'::jsonb,'recording')`,
		who.workspace, id, botID, strings.TrimSpace(in.ProfileID), strings.TrimSpace(in.Name), strings.TrimSpace(in.StartURL))
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": in.Name, "status": "recording", "start_url": in.StartURL})
}

func (a *application) browserRecordingStepHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	recID := strings.TrimSpace(r.PathValue("recId"))
	var step browser.RecordedStep
	if err := readBody(w, r, &step); err != nil || strings.TrimSpace(step.Action) == "" {
		apiError(w, errInvalid)
		return
	}
	if step.Timestamp == "" {
		step.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	var stepsRaw []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT steps FROM bot_browser_recordings WHERE workspace_id=$1 AND id=$2`, who.workspace, recID).Scan(&stepsRaw); err != nil {
		apiError(w, errInvalid)
		return
	}
	var steps []browser.RecordedStep
	_ = json.Unmarshal(stepsRaw, &steps)
	steps = append(steps, step)
	nextRaw, _ := json.Marshal(steps)
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_browser_recordings SET steps=$3::jsonb,updated_at=now() WHERE workspace_id=$1 AND id=$2`,
		who.workspace, recID, string(nextRaw))
	writeJSON(w, http.StatusOK, map[string]any{"id": recID, "step_count": len(steps), "steps": steps})
}

func (a *application) browserRecordingToWorkflowHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	recID := strings.TrimSpace(r.PathValue("recId"))
	var name, startURL string
	var stepsRaw []byte
	if err := a.db.pool.QueryRow(r.Context(), `
SELECT name,start_url,steps FROM bot_browser_recordings WHERE workspace_id=$1 AND id=$2`, who.workspace, recID).
		Scan(&name, &startURL, &stepsRaw); err != nil {
		writeError(w, http.StatusNotFound, "RECORDING_NOT_FOUND", "Gravação não encontrada.")
		return
	}
	var steps []browser.RecordedStep
	_ = json.Unmarshal(stepsRaw, &steps)
	nodes, edges := browser.RecordingToWorkflow(name, botID, startURL, steps)
	wfID := newID("wf")
	nodesJSON, _ := json.Marshal(nodes)
	edgesJSON, _ := json.Marshal(edges)
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_workflows(workspace_id,id,name,description,bot_id,enabled,trigger_kind,nodes,edges)
VALUES($1,$2,$3,'Workflow gerado a partir de gravação do navegador',$4,true,'manual',$5::jsonb,$6::jsonb)`,
		who.workspace, wfID, "Auto: "+name, botID, string(nodesJSON), string(edgesJSON))
	if err != nil {
		apiError(w, err)
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_browser_recordings SET status='saved',updated_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, recID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"workflow_id": wfID,
		"name":        "Auto: " + name,
		"nodes":       nodes,
		"edges":       edges,
	})
}

func (a *application) browserSequenceHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Steps []browser.SequenceStep `json:"steps"`
	}
	if err := readBody(w, r, &in); err != nil || len(in.Steps) == 0 {
		apiError(w, errInvalid)
		return
	}
	if a.browser == nil {
		apiError(w, errInvalid)
		return
	}
	res, err := a.browser.RunSequence(r.Context(), a.botBrowserKey(who.workspace, botID), in.Steps)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SEQUENCE_FAILED", err.Error())
		return
	}
	if res.HandoffRequired {
		hid := newID("bho")
		_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_browser_handoffs(workspace_id,id,bot_id,reason,message,status)
VALUES($1,$2,$3,$4,'Sequência aguardando intervenção humana no navegador','waiting')`,
			who.workspace, hid, botID, res.HandoffReason)
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *application) browserDialogHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Accept     bool   `json:"accept"`
		PromptText string `json:"prompt_text"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if a.browser == nil {
		apiError(w, errInvalid)
		return
	}
	if err := a.browser.HandleDialog(r.Context(), a.botBrowserKey(who.workspace, botID), in.Accept, in.PromptText); err != nil {
		writeError(w, http.StatusBadRequest, "DIALOG_HANDLE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"handled": true})
}

func (a *application) browserHandoffsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,profile_id,tab_id,reason,url,message,status,created_at,resolved_at
FROM bot_browser_handoffs WHERE workspace_id=$1 AND ($2='' OR bot_id=$2) ORDER BY created_at DESC LIMIT 50`, who.workspace, botID)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, bid, pid, tid, reason, urlStr, msg, st string
		var cr time.Time
		var resAt *time.Time
		if rows.Scan(&id, &bid, &pid, &tid, &reason, &urlStr, &msg, &st, &cr, &resAt) == nil {
			out = append(out, map[string]any{
				"id": id, "bot_id": bid, "profile_id": pid, "tab_id": tid, "reason": reason,
				"url": urlStr, "message": msg, "status": st, "created_at": cr, "resolved_at": resAt,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"handoffs": out})
}

func (a *application) browserHandoffCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	botID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		ProfileID string `json:"profile_id"`
		TabID     string `json:"tab_id"`
		Reason    string `json:"reason"`
		URL       string `json:"url"`
		Message   string `json:"message"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	switch in.Reason {
	case "login", "captcha", "confirmation", "auth_prompt":
	default:
		in.Reason = "confirmation"
	}
	id := newID("bho")
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_browser_handoffs(workspace_id,id,bot_id,profile_id,tab_id,reason,url,message,status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,'waiting')`,
		who.workspace, id, botID, in.ProfileID, in.TabID, in.Reason, in.URL, in.Message)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, botID, map[string]any{"browser_handoff": id, "reason": in.Reason})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "status": "waiting", "reason": in.Reason})
}

func (a *application) browserHandoffResolveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	hid := strings.TrimSpace(r.PathValue("hid"))
	var in struct {
		Status string `json:"status"`
	}
	_ = readBody(w, r, &in)
	if in.Status != "cancelled" {
		in.Status = "resolved"
	}
	_, err := a.db.pool.Exec(r.Context(), `
UPDATE bot_browser_handoffs SET status=$3,resolved_at=now() WHERE workspace_id=$1 AND id=$2`, who.workspace, hid, in.Status)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"browser_handoff_resolved": hid, "status": in.Status})
	writeJSON(w, http.StatusOK, map[string]any{"id": hid, "status": in.Status})
}
