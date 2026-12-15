package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func serverOriginFromRequest(r *http.Request) string {
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "localhost:8787"
	}
	return scheme + "://" + host
}

func (a *application) pairingInvitesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,code,kind,label,permissions,expires_at,claimed_at,claimed_by,created_at
FROM bot_pairing_invites
WHERE workspace_id=$1
ORDER BY created_at DESC LIMIT 50`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	origin := serverOriginFromRequest(r)
	out := []map[string]any{}
	for rows.Next() {
		var id, code, kind, label, claimedBy string
		var perms json.RawMessage
		var expiresAt, createdAt time.Time
		var claimedAt *time.Time
		if rows.Scan(&id, &code, &kind, &label, &perms, &expiresAt, &claimedAt, &claimedBy, &createdAt) == nil {
			deepLink := "ciatto://pair?code=" + url.QueryEscape(code) + "&kind=" + url.QueryEscape(kind) + "&server=" + url.QueryEscape(origin)
			out = append(out, map[string]any{
				"id":          id,
				"code":        code,
				"kind":        kind,
				"label":       label,
				"permissions": perms,
				"expires_at":  expiresAt,
				"claimed_at":  claimedAt,
				"claimed_by":  claimedBy,
				"created_at":  createdAt,
				"deep_link":   deepLink,
				"qr_payload":  deepLink,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": out})
}

func (a *application) pairingInviteCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		Kind        string   `json:"kind"`
		Label       string   `json:"label"`
		TTLMinutes  int      `json:"ttl_minutes"`
		Permissions []string `json:"permissions"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	kind := strings.TrimSpace(in.Kind)
	switch kind {
	case "runner", "mobile", "extension", "cross_server":
	default:
		kind = "runner"
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "Convite " + kind
	}
	ttl := in.TTLMinutes
	if ttl <= 0 {
		ttl = 15
	}
	if ttl > 1440 {
		ttl = 1440
	}
	if len(in.Permissions) == 0 {
		in.Permissions = []string{"read", "write"}
	}
	permsJSON, _ := json.Marshal(in.Permissions)

	id := newID("pinv")
	randPart, err := randomID(12)
	if err != nil {
		apiError(w, err)
		return
	}
	code := "pair_" + randPart
	expiresAt := time.Now().UTC().Add(time.Duration(ttl) * time.Minute)

	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_pairing_invites(workspace_id,id,code,kind,label,permissions,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7)`,
		who.workspace, id, code, kind, label, permsJSON, expiresAt)
	if err != nil {
		apiError(w, err)
		return
	}
	origin := serverOriginFromRequest(r)
	deepLink := "ciatto://pair?code=" + url.QueryEscape(code) + "&kind=" + url.QueryEscape(kind) + "&server=" + url.QueryEscape(origin)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          id,
		"code":        code,
		"kind":        kind,
		"label":       label,
		"permissions": in.Permissions,
		"expires_at":  expiresAt,
		"deep_link":   deepLink,
		"qr_payload":  deepLink,
	})
}

func (a *application) pairingInviteDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_pairing_invites WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) claimPairingCode(ctx context.Context, code, deviceName string) (map[string]any, error) {
	cleanCode := strings.TrimSpace(code)
	if cleanCode == "" {
		return nil, errors.New("código de pareamento obrigatório")
	}
	cleanDevice := strings.TrimSpace(deviceName)
	if cleanDevice == "" {
		cleanDevice = "Dispositivo Pareado"
	}

	tx, err := a.db.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var ws, invID, kind, label string
	var permsRaw []byte
	var expiresAt time.Time
	var claimedAt *time.Time
	err = tx.QueryRow(ctx, `
SELECT workspace_id,id,kind,label,permissions,expires_at,claimed_at
FROM bot_pairing_invites
WHERE code=$1
FOR UPDATE`, cleanCode).Scan(&ws, &invID, &kind, &label, &permsRaw, &expiresAt, &claimedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("convite de pareamento não encontrado")
		}
		return nil, err
	}
	if claimedAt != nil {
		return nil, errors.New("convite de pareamento já utilizado")
	}
	if time.Now().UTC().After(expiresAt) {
		return nil, errors.New("convite de pareamento expirado")
	}

	randTok, err := randomID(32)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"ok":           true,
		"invite_id":    invID,
		"kind":         kind,
		"workspace_id": ws,
		"device_name":  cleanDevice,
	}

	switch kind {
	case "runner":
		token := "crn_" + randTok
		runnerID := newID("run")
		if _, err = tx.Exec(ctx, `
INSERT INTO bot_runners(workspace_id,id,name,token_hash,status)
VALUES($1,$2,$3,$4,'offline')`, ws, runnerID, cleanDevice, hashRunnerToken(token)); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `
UPDATE bot_pairing_invites SET claimed_at=now(),claimed_by=$2 WHERE id=$1`, invID, cleanDevice); err != nil {
			return nil, err
		}
		out["runner_id"] = runnerID
		out["token"] = token
	case "extension":
		token := "cext_" + randTok
		if _, err = tx.Exec(ctx, `
UPDATE bot_pairing_invites SET claimed_at=now(),claimed_by=$2,token_hash=$3 WHERE id=$1`,
			invID, cleanDevice, hashRunnerToken(token)); err != nil {
			return nil, err
		}
		out["extension_id"] = invID
		out["token"] = token
	default: // mobile | cross_server
		token := "cbt_" + randTok
		tokID := newID("tok")
		if len(permsRaw) == 0 {
			permsRaw = []byte(`["read","write"]`)
		}
		if _, err = tx.Exec(ctx, `
INSERT INTO bot_api_tokens(workspace_id,id,name,token_hash,scopes)
VALUES($1,$2,$3,$4,$5)`, ws, tokID, cleanDevice, hashRunnerToken(token), permsRaw); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `
UPDATE bot_pairing_invites SET claimed_at=now(),claimed_by=$2,token_hash=$3 WHERE id=$1`,
			invID, cleanDevice, hashRunnerToken(token)); err != nil {
			return nil, err
		}
		out["token_id"] = tokID
		out["token"] = token
	}

	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *application) pairingClaimHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
		Platform   string `json:"platform"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	res, err := a.claimPairingCode(r.Context(), in.Code, in.DeviceName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PAIRING_CLAIM_FAILED", err.Error())
		return
	}
	res["server_url"] = serverOriginFromRequest(r)
	writeJSON(w, http.StatusOK, res)
}

func (a *application) hostsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,name,base_url,length(auth_token_encrypted)>0,status,version,capabilities,last_health_at,created_at
FROM bot_host_servers
WHERE workspace_id=$1
ORDER BY created_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	hosts := []map[string]any{}
	for rows.Next() {
		var id, name, baseURL, status, ver string
		var hasTok bool
		var caps json.RawMessage
		var lastHealth *time.Time
		var createdAt time.Time
		if rows.Scan(&id, &name, &baseURL, &hasTok, &status, &ver, &caps, &lastHealth, &createdAt) == nil {
			hosts = append(hosts, map[string]any{
				"id":             id,
				"name":           name,
				"base_url":       baseURL,
				"has_token":      hasTok,
				"status":         status,
				"version":        ver,
				"capabilities":   caps,
				"last_health_at": lastHealth,
				"created_at":     createdAt,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

func (a *application) hostSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		BaseURL   string `json:"base_url"`
		AuthToken string `json:"auth_token"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	name := strings.TrimSpace(in.Name)
	rawURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	parsed, err := url.Parse(rawURL)
	if name == "" || err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeError(w, http.StatusBadRequest, "INVALID_HOST", "Informe nome e base_url http(s) válidos.")
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("host")
	}
	var sealedTok []byte
	if strings.TrimSpace(in.AuthToken) != "" {
		sealedTok, err = a.db.seal(strings.TrimSpace(in.AuthToken), who.workspace+":host:"+id)
		if err != nil {
			apiError(w, err)
			return
		}
	}
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_host_servers(workspace_id,id,name,base_url,auth_token_encrypted,status)
VALUES($1,$2,$3,$4,$5,'unknown')
ON CONFLICT(workspace_id,id) DO UPDATE SET
  name=EXCLUDED.name,
  base_url=EXCLUDED.base_url,
  auth_token_encrypted=CASE WHEN length(EXCLUDED.auth_token_encrypted)>0 THEN EXCLUDED.auth_token_encrypted ELSE bot_host_servers.auth_token_encrypted END`,
		who.workspace, id, name, rawURL, sealedTok)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        id,
		"name":      name,
		"base_url":  rawURL,
		"has_token": len(sealedTok) > 0,
		"status":    "unknown",
	})
}

func (a *application) hostDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_host_servers WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) hostHealthHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var name, baseURL string
	err := a.db.pool.QueryRow(r.Context(), `
SELECT name,base_url FROM bot_host_servers WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&name, &baseURL)
	if err != nil {
		writeError(w, http.StatusNotFound, "HOST_NOT_FOUND", "Servidor não encontrado.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	status := "offline"
	ver := ""
	capsBytes := []byte(`{}`)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/healthz", nil)
	if err == nil {
		resp, doErr := http.DefaultClient.Do(req)
		if doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				status = "online"
				var parsed map[string]any
				if json.NewDecoder(http.MaxBytesReader(w, resp.Body, 128<<10)).Decode(&parsed) == nil {
					if v, ok := parsed["version"].(string); ok {
						ver = v
					}
					capsBytes, _ = json.Marshal(parsed)
				}
			}
		}
	}
	_, _ = a.db.pool.Exec(r.Context(), `
UPDATE bot_host_servers
SET status=$3,version=$4,capabilities=$5,last_health_at=now()
WHERE workspace_id=$1 AND id=$2`, who.workspace, id, status, ver, capsBytes)

	writeJSON(w, http.StatusOK, map[string]any{
		"id":             id,
		"name":           name,
		"base_url":       baseURL,
		"status":         status,
		"version":        ver,
		"last_health_at": time.Now().UTC(),
	})
}

func (a *application) pushDevicesListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,platform,device_name,length(live_activity_token)>0,enabled,updated_at
FROM bot_push_devices WHERE workspace_id=$1 ORDER BY updated_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, platform, deviceName string
		var hasLA, enabled bool
		var updated time.Time
		if rows.Scan(&id, &platform, &deviceName, &hasLA, &enabled, &updated) == nil {
			out = append(out, map[string]any{
				"id":                id,
				"platform":          platform,
				"device_name":       deviceName,
				"has_live_activity": hasLA,
				"enabled":           enabled,
				"updated_at":        updated,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (a *application) pushRegisterHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID                string `json:"id"`
		Platform          string `json:"platform"`
		DeviceToken       string `json:"device_token"`
		DeviceName        string `json:"device_name"`
		LiveActivityToken string `json:"live_activity_token"`
		Enabled           *bool  `json:"enabled"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	platform := strings.ToLower(strings.TrimSpace(in.Platform))
	switch platform {
	case "ios", "android", "web":
	default:
		writeError(w, http.StatusBadRequest, "INVALID_PLATFORM", "Plataforma deve ser ios, android ou web.")
		return
	}
	if strings.TrimSpace(in.DeviceToken) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_TOKEN", "device_token é obrigatório.")
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("pdev")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_push_devices(workspace_id,id,platform,device_token,device_name,live_activity_token,enabled)
VALUES($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT(workspace_id,id) DO UPDATE SET
  platform=EXCLUDED.platform,
  device_token=EXCLUDED.device_token,
  device_name=EXCLUDED.device_name,
  live_activity_token=CASE WHEN EXCLUDED.live_activity_token<>'' THEN EXCLUDED.live_activity_token ELSE bot_push_devices.live_activity_token END,
  enabled=EXCLUDED.enabled,
  updated_at=now()`,
		who.workspace, id, platform, strings.TrimSpace(in.DeviceToken), strings.TrimSpace(in.DeviceName),
		strings.TrimSpace(in.LiveActivityToken), enabled)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"id":       id,
		"platform": platform,
		"enabled":  enabled,
	})
}

func (a *application) pushDeleteHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_push_devices WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) notifyApprovalPush(ctx context.Context, workspaceID, approvalID, summary string) (int, map[string]any) {
	var count int
	_ = a.db.pool.QueryRow(ctx, `SELECT count(*) FROM bot_push_devices WHERE workspace_id=$1 AND enabled=true`, workspaceID).Scan(&count)
	payload := map[string]any{
		"category":    "CIATTO_APPROVAL",
		"approval_id": approvalID,
		"title":       "Aprovação necessária no Ciatto Bot",
		"body":        summary,
		"actions": []map[string]string{
			{"id": "APPROVE", "title": "Aprovar"},
			{"id": "DENY", "title": "Recusar"},
		},
		"live_activity_state": map[string]any{
			"status":      "awaiting_approval",
			"approval_id": approvalID,
			"summary":     summary,
		},
	}
	if hook := strings.TrimSpace(envOr("CIATTO_PUSH_WEBHOOK_URL", "")); hook != "" && count > 0 {
		if parsed, err := url.Parse(hook); err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") {
			raw, _ := json.Marshal(payload)
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(c, http.MethodPost, hook, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			if resp, rErr := http.DefaultClient.Do(req); rErr == nil {
				_ = resp.Body.Close()
			}
		}
	}
	return count, payload
}

func (a *application) pushTestHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ApprovalID string `json:"approval_id"`
		Summary    string `json:"summary"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in)
	}
	appID := strings.TrimSpace(in.ApprovalID)
	if appID == "" {
		appID = "approval_test_preview"
	}
	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		summary = "Confirmação interativa via Push Notification"
	}
	count, payload := a.notifyApprovalPush(r.Context(), who.workspace, appID, summary)
	_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'push.test',$3)`,
		who.workspace, who.subject, appID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"dispatched_count": count,
		"payload":          payload,
	})
}

func (a *application) mobileShareHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	var in struct {
		BotID      string `json:"bot_id"`
		ChannelID  string `json:"channel_id"`
		Title      string `json:"title"`
		Text       string `json:"text"`
		URL        string `json:"url"`
		MimeType   string `json:"mime_type"`
		FileName   string `json:"file_name"`
		DataBase64 string `json:"data_base64"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&in); err != nil {
		apiError(w, errInvalid)
		return
	}
	targetChannel := strings.TrimSpace(in.ChannelID)
	if targetChannel == "" {
		targetChannel = strings.TrimSpace(in.BotID)
	}
	if targetChannel == "" {
		bots, err := a.bots(r.Context(), who.workspace)
		if err == nil {
			for _, b := range bots {
				if b.Status == "active" {
					targetChannel = b.ID
					break
				}
			}
		}
	}
	if targetChannel == "" {
		writeError(w, http.StatusBadRequest, "NO_TARGET_CHANNEL", "Nenhum agente ou canal de destino encontrado.")
		return
	}

	var attachmentPath string
	var attachmentsJSON json.RawMessage
	if strings.TrimSpace(in.DataBase64) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.DataBase64))
		if err != nil || len(decoded) > 10<<20 {
			writeError(w, http.StatusBadRequest, "INVALID_ATTACHMENT", "Anexo inválido ou maior que 10MB.")
			return
		}
		cleanName := filepath.Base(strings.TrimSpace(in.FileName))
		if cleanName == "" || cleanName == "." || cleanName == ".." {
			cleanName = "shared_item.bin"
		}
		dir := filepath.Join(a.cfg.dataDir, "shared", who.workspace)
		_ = os.MkdirAll(dir, 0o755)
		fileID := newID("shr")
		attachmentPath = filepath.Join(dir, fileID+"_"+cleanName)
		if wErr := os.WriteFile(attachmentPath, decoded, 0o600); wErr != nil {
			apiError(w, wErr)
			return
		}
		attachmentsJSON, _ = json.Marshal([]map[string]any{{
			"id":        fileID,
			"name":      cleanName,
			"mime_type": strings.TrimSpace(in.MimeType),
			"size":      len(decoded),
			"path":      attachmentPath,
		}})
	}

	var parts []string
	if t := strings.TrimSpace(in.Title); t != "" {
		parts = append(parts, "**"+t+"**")
	}
	if u := strings.TrimSpace(in.URL); u != "" {
		parts = append(parts, u)
	}
	if txt := strings.TrimSpace(in.Text); txt != "" {
		parts = append(parts, txt)
	}
	if attachmentPath != "" && len(parts) == 0 {
		parts = append(parts, "Arquivo compartilhado pelo dispositivo móvel.")
	}
	if len(parts) == 0 {
		apiError(w, errInvalid)
		return
	}

	msg := Message{
		ID:          newID("msg"),
		Channel:     targetChannel,
		SenderID:    who.subject,
		Name:        "Compartilhado (Mobile)",
		Role:        "user",
		Content:     strings.Join(parts, "\n\n"),
		Attachments: attachmentsJSON,
		Status:      "complete",
		At:          time.Now().UTC(),
	}
	if err := a.persistStandaloneMessage(r.Context(), who.workspace, &msg); err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"channel_id":      targetChannel,
		"message_id":      msg.ID,
		"attachment_path": attachmentPath,
	})
}
