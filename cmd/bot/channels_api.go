package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/channels"
)

type externalChannelView struct {
	ID              string          `json:"id"`
	Platform        string          `json:"platform"`
	Label           string          `json:"label"`
	BotID           string          `json:"bot_id"`
	ChannelID       string          `json:"channel_id"`
	Enabled         bool            `json:"enabled"`
	ConfigJSON      json.RawMessage `json:"config_json"`
	HasSecret       bool            `json:"has_secret"`
	OwnerExternalID string          `json:"owner_external_id"`
	AllowDelegation bool            `json:"allow_delegation"`
	Status          string          `json:"status"`
	WebhookURL      string          `json:"webhook_url"`
	LastEventAt     *time.Time      `json:"last_event_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

func (a *application) listExternalChannelsHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,platform,label,bot_id,channel_id,enabled,config_json,length(secret_encrypted)>0,owner_external_id,allow_delegation,status,last_event_at,created_at
FROM bot_external_channels WHERE workspace_id=$1 ORDER BY created_at DESC`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []externalChannelView{}
	for rows.Next() {
		var v externalChannelView
		if rows.Scan(&v.ID, &v.Platform, &v.Label, &v.BotID, &v.ChannelID, &v.Enabled, &v.ConfigJSON, &v.HasSecret, &v.OwnerExternalID, &v.AllowDelegation, &v.Status, &v.LastEventAt, &v.CreatedAt) == nil {
			v.WebhookURL = fmt.Sprintf("%s://%s/api/webhooks/channels/%s/%s", scheme, r.Host, v.Platform, v.ID)
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

func (a *application) saveExternalChannelHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		ID              string          `json:"id"`
		Platform        string          `json:"platform"`
		Label           string          `json:"label"`
		BotID           string          `json:"bot_id"`
		ChannelID       string          `json:"channel_id"`
		Enabled         *bool           `json:"enabled"`
		ConfigJSON      json.RawMessage `json:"config_json"`
		Token           string          `json:"token"`
		SigningSecret   string          `json:"signing_secret"`
		VerifyToken     string          `json:"verify_token"`
		EndpointURL     string          `json:"endpoint_url"`
		PhoneNumberID   string          `json:"phone_number_id"`
		TargetChannelID string          `json:"target_channel_id"`
		OwnerExternalID string          `json:"owner_external_id"`
		AllowDelegation bool            `json:"allow_delegation"`
	}
	if err := readBody(w, r, &in); err != nil || !channels.ValidPlatform(in.Platform) || strings.TrimSpace(in.Label) == "" {
		apiError(w, errInvalid)
		return
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newID("extch")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	cfgMap := map[string]any{}
	if len(in.ConfigJSON) > 0 {
		_ = json.Unmarshal(in.ConfigJSON, &cfgMap)
	}
	if in.VerifyToken != "" {
		cfgMap["verify_token"] = in.VerifyToken
	}
	if in.EndpointURL != "" {
		cfgMap["endpoint_url"] = in.EndpointURL
	}
	if in.PhoneNumberID != "" {
		cfgMap["phone_number_id"] = in.PhoneNumberID
	}
	if in.TargetChannelID != "" {
		cfgMap["target_channel_id"] = in.TargetChannelID
	}
	cfgBytes, _ := json.Marshal(cfgMap)

	var sealed []byte
	if strings.TrimSpace(in.Token) != "" || strings.TrimSpace(in.SigningSecret) != "" {
		secRaw, _ := json.Marshal(map[string]string{
			"token":          strings.TrimSpace(in.Token),
			"signing_secret": strings.TrimSpace(in.SigningSecret),
		})
		var err error
		sealed, err = a.db.seal(string(secRaw), who.workspace+":extch:"+id)
		if err != nil {
			apiError(w, err)
			return
		}
	}
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		botID = "ciatto"
	}
	chID := strings.TrimSpace(in.ChannelID)
	if chID == "" {
		chID = botID
	}

	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_external_channels(workspace_id,id,platform,label,bot_id,channel_id,enabled,config_json,secret_encrypted,owner_external_id,allow_delegation,status)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'active')
ON CONFLICT(workspace_id,id) DO UPDATE SET
 platform=EXCLUDED.platform,
 label=EXCLUDED.label,
 bot_id=EXCLUDED.bot_id,
 channel_id=EXCLUDED.channel_id,
 enabled=EXCLUDED.enabled,
 config_json=EXCLUDED.config_json,
 secret_encrypted=CASE WHEN length(EXCLUDED.secret_encrypted)>0 THEN EXCLUDED.secret_encrypted ELSE bot_external_channels.secret_encrypted END,
 owner_external_id=EXCLUDED.owner_external_id,
 allow_delegation=EXCLUDED.allow_delegation,
 updated_at=now()`,
		who.workspace, id, in.Platform, strings.TrimSpace(in.Label), botID, chID, enabled, cfgBytes, sealed, strings.TrimSpace(in.OwnerExternalID), in.AllowDelegation)
	if err != nil {
		apiError(w, err)
		return
	}
	a.emitWorkspaceWake(r.Context(), who.workspace, "", map[string]any{"external_channel_saved": id})
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":          id,
		"platform":    in.Platform,
		"webhook_url": fmt.Sprintf("%s://%s/api/webhooks/channels/%s/%s", scheme, r.Host, in.Platform, id),
	})
}

func (a *application) deleteExternalChannelHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	_, err := a.db.pool.Exec(r.Context(), `DELETE FROM bot_external_channels WHERE workspace_id=$1 AND id=$2`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *application) externalChannelMessagesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,platform,external_chat_id,external_sender_id,sender_name,direction,content,internal_task_id,created_at
FROM bot_external_messages WHERE workspace_id=$1 AND connector_id=$2 ORDER BY created_at DESC LIMIT 60`, who.workspace, id)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var mid, plat, chatID, senderID, senderName, dir, content, taskID string
		var at time.Time
		if rows.Scan(&mid, &plat, &chatID, &senderID, &senderName, &dir, &content, &taskID, &at) == nil {
			out = append(out, map[string]any{
				"id": mid, "platform": plat, "external_chat_id": chatID,
				"external_sender_id": senderID, "sender_name": senderName,
				"direction": dir, "content": content, "internal_task_id": taskID, "created_at": at,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

func (a *application) testExternalChannelHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Recipient string `json:"recipient"`
		Message   string `json:"message"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	if strings.TrimSpace(in.Message) == "" {
		in.Message = "Teste de conexão Ciatto Bot v2"
	}
	cfg, err := a.loadOutboundConnectorConfig(r.Context(), who.workspace, id)
	if err != nil {
		apiError(w, errInvalid)
		return
	}
	if err := channels.Send(r.Context(), cfg, in.Recipient, in.Message); err != nil {
		writeError(w, http.StatusBadRequest, "CHANNEL_SEND_FAILED", err.Error())
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_external_messages(workspace_id,id,connector_id,platform,external_chat_id,sender_name,direction,content)
VALUES($1,$2,$3,$4,$5,'Ciatto Bot','outbound',$6)`, who.workspace, newID("extm"), id, cfg.Platform, in.Recipient, in.Message)
	writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
}

func (a *application) loadOutboundConnectorConfig(ctx context.Context, ws, id string) (channels.OutboundConfig, error) {
	var platform string
	var cfgRaw, sealed []byte
	err := a.db.pool.QueryRow(ctx, `
SELECT platform,config_json,secret_encrypted FROM bot_external_channels WHERE workspace_id=$1 AND id=$2`, ws, id).
		Scan(&platform, &cfgRaw, &sealed)
	if err != nil {
		return channels.OutboundConfig{}, err
	}
	var cfgMap map[string]string
	_ = json.Unmarshal(cfgRaw, &cfgMap)
	var secMap map[string]string
	if len(sealed) > 0 {
		if plain, oErr := a.db.open(sealed, ws+":extch:"+id); oErr == nil {
			_ = json.Unmarshal([]byte(plain), &secMap)
		}
	}
	return channels.OutboundConfig{
		Platform:      platform,
		Token:         secMap["token"],
		SigningSecret: secMap["signing_secret"],
		EndpointURL:   cfgMap["endpoint_url"],
		PhoneNumberID: cfgMap["phone_number_id"],
		ChannelID:     cfgMap["target_channel_id"],
	}, nil
}

func (a *application) externalWebhookVerifyHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var cfgRaw []byte
	if err := a.db.pool.QueryRow(r.Context(), `SELECT config_json FROM bot_external_channels WHERE id=$1`, id).Scan(&cfgRaw); err != nil {
		http.NotFound(w, r)
		return
	}
	var cfgMap map[string]string
	_ = json.Unmarshal(cfgRaw, &cfgMap)
	mode := r.URL.Query().Get("hub.mode")
	token := r.URL.Query().Get("hub.verify_token")
	challenge := r.URL.Query().Get("hub.challenge")
	if mode == "subscribe" && (cfgMap["verify_token"] == "" || channels.VerifyTelegramSecret(cfgMap["verify_token"], token)) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, challenge)
		return
	}
	w.WriteHeader(http.StatusForbidden)
}

func (a *application) externalWebhookInboundHTTP(w http.ResponseWriter, r *http.Request) {
	platform := strings.TrimSpace(r.PathValue("platform"))
	id := strings.TrimSpace(r.PathValue("id"))
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	var ws, botID, channelID, ownerExtID string
	var enabled, allowDelegation bool
	var sealed []byte
	err = a.db.pool.QueryRow(r.Context(), `
SELECT workspace_id,bot_id,channel_id,enabled,secret_encrypted,owner_external_id,allow_delegation
FROM bot_external_channels WHERE id=$1 AND platform=$2`, id, platform).
		Scan(&ws, &botID, &channelID, &enabled, &sealed, &ownerExtID, &allowDelegation)
	if err != nil || !enabled {
		writeError(w, http.StatusNotFound, "CONNECTOR_NOT_FOUND", "Conector não encontrado.")
		return
	}

	var secMap map[string]string
	if len(sealed) > 0 {
		if plain, oErr := a.db.open(sealed, ws+":extch:"+id); oErr == nil {
			_ = json.Unmarshal([]byte(plain), &secMap)
		}
	}
	sigSecret := secMap["signing_secret"]

	switch platform {
	case channels.PlatformWhatsApp:
		if !channels.VerifyWhatsAppSignature(sigSecret, rawBody, r.Header.Get("X-Hub-Signature-256")) {
			writeError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Assinatura WhatsApp inválida.")
			return
		}
	case channels.PlatformTelegram:
		if !channels.VerifyTelegramSecret(sigSecret, r.Header.Get("X-Telegram-Bot-Api-Secret-Token")) {
			writeError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Secret token Telegram inválido.")
			return
		}
	case channels.PlatformSlack:
		if !channels.VerifySlackSignature(sigSecret, r.Header.Get("X-Slack-Request-Timestamp"), rawBody, r.Header.Get("X-Slack-Signature")) {
			writeError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Assinatura Slack inválida.")
			return
		}
		var challenge struct {
			Type      string `json:"type"`
			Challenge string `json:"challenge"`
		}
		if json.Unmarshal(rawBody, &challenge) == nil && challenge.Type == "url_verification" && challenge.Challenge != "" {
			writeJSON(w, http.StatusOK, map[string]string{"challenge": challenge.Challenge})
			return
		}
	case channels.PlatformDiscord:
		if sigSecret != "" && !channels.VerifyTelegramSecret(sigSecret, r.Header.Get("X-Ciatto-Webhook-Secret")) {
			writeError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Assinatura Discord inválida.")
			return
		}
	}

	var events []channels.InboundEvent
	switch platform {
	case channels.PlatformWhatsApp:
		events, err = channels.ParseWhatsAppWebhook(rawBody)
	case channels.PlatformTelegram:
		events, err = channels.ParseTelegramWebhook(rawBody)
	case channels.PlatformDiscord:
		events, err = channels.ParseDiscordWebhook(rawBody)
	case channels.PlatformSlack:
		events, err = channels.ParseSlackWebhook(rawBody)
	}
	if err != nil {
		apiError(w, errInvalid)
		return
	}

	_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_external_channels SET last_event_at=now(),updated_at=now() WHERE workspace_id=$1 AND id=$2`, ws, id)

	processed := 0
	for _, ev := range events {
		if ownerExtID != "" && !allowDelegation && ev.ExternalSenderID != ownerExtID {
			continue
		}
		msgID := newID("extm")
		_, _ = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_external_messages(workspace_id,id,connector_id,platform,external_chat_id,external_sender_id,sender_name,direction,content)
VALUES($1,$2,$3,$4,$5,$6,$7,'inbound',$8)`,
			ws, msgID, id, platform, ev.ExternalChatID, ev.ExternalSenderID, ev.SenderName, ev.Text)

		// Auto-upsert CRM contact & log inbound interaction.
		a.recordExternalCRMInbound(r.Context(), ws, botID, ev)

		// Record message into internal workspace chat for full visibility.
		who := actor{workspace: ws, subject: localOperatorSubject, role: "owner"}
		prompt := fmt.Sprintf("[%s · %s]: %s", strings.ToUpper(platform), ev.SenderName, ev.Text)
		if a.cfg.isLocalOrHybrid() {
			tok := localOperatorToken(a.cfg.encryptionKey, ws)
			if a.sessions != nil {
				if sid, _, sErr := createSession(r.Context(), a.sessions, tok, true); sErr == nil {
					who.session = sid
				}
			}
		}
		if who.session != "" {
			if bots, bErr := a.bots(r.Context(), ws); bErr == nil {
				for _, b := range bots {
					if b.ID == botID && b.Status == "active" {
						if ids, qErr := a.enqueueWithOptions(r.Context(), who, channelID, prompt, "", []Bot{b}, newID("ext"), "", 0, enqueueOptions{UserMessage: true}); qErr == nil && len(ids) > 0 {
							_, _ = a.db.pool.Exec(r.Context(), `UPDATE bot_external_messages SET internal_task_id=$3 WHERE workspace_id=$1 AND id=$2`, ws, msgID, ids[0])
						}
						break
					}
				}
			}
		} else {
			m := Message{
				ID: newID("msg"), Channel: channelID, ThreadID: "main", SenderID: "external_" + platform, Name: ev.SenderName, Role: "user",
				Content: prompt, Status: "complete", At: time.Now().UTC(),
			}
			_ = a.persistStandaloneMessage(r.Context(), ws, &m)
		}
		processed++
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "processed": processed})
}
