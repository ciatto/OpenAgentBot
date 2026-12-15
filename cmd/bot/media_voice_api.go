package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"golang.org/x/net/websocket"
)

// Cookie-authenticated WebSocket calls require the same exact origin as console mutations.
func voiceSameOrigin(r *http.Request) bool {
	origin, err := url.Parse(strings.TrimSpace(r.Header.Get("Origin")))
	if err != nil || origin.Host == "" || origin.User != nil || origin.Opaque != "" || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || strings.Contains(r.Header.Get("Origin"), "#") {
		return false
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if proto == "" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	return (proto == "http" || proto == "https") && strings.EqualFold(origin.Host, host) && strings.EqualFold(origin.Scheme, proto)
}

func selectVoiceParticipant(bots []Bot, id string) (Bot, bool) {
	for _, b := range bots {
		if (id != "" && b.ID == id) || (id == "" && b.Status == "active") {
			return b, true
		}
	}
	return Bot{}, false
}

func (a *application) voiceSessionWSHTTP(w http.ResponseWriter, r *http.Request) {
	who, viaCookie, err := a.authenticateWSOrCookie(r)
	if err != nil {
		writeActorError(w, err)
		return
	}
	if viaCookie && !voiceSameOrigin(r) {
		writeError(w, http.StatusForbidden, "ORIGIN_MISMATCH", "A mesma origem é necessária para a chamada.")
		return
	}
	botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	locale := strings.TrimSpace(r.URL.Query().Get("locale"))
	if locale == "" {
		locale = a.loadWorkspaceSettings(r.Context(), who.workspace).Locale
	}
	if len(locale) > 20 {
		locale = "pt-BR"
	}
	bots, err := a.bots(r.Context(), who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	activeBot, ok := selectVoiceParticipant(bots, botID)
	if !ok {
		writeError(w, http.StatusNotFound, "VOICE_AGENT_NOT_FOUND", "Agente indisponível.")
		return
	}
	botID = activeBot.ID
	srv := websocket.Server{
		Handshake: func(_ *websocket.Config, req *http.Request) error {
			if viaCookie && !voiceSameOrigin(req) {
				return fmt.Errorf("origin mismatch")
			}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			defer ws.Close()
			ws.MaxPayloadBytes = 64 << 10
			send := func(v map[string]any) bool {
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				return websocket.JSON.Send(ws, v) == nil
			}
			if !send(map[string]any{"type": "ready", "locale": locale, "bot_id": botID}) {
				return
			}
			history := voiceTurnHistory{}
			for {
				_ = ws.SetReadDeadline(time.Now().Add(10 * time.Minute))
				var msg struct {
					Type       string `json:"type"`
					Text       string `json:"text"`
					Locale     string `json:"locale"`
					DataBase64 string `json:"data_base64"`
					MimeType   string `json:"mime_type"`
				}
				if err := websocket.JSON.Receive(ws, &msg); err != nil {
					return
				}
				switch strings.ToLower(strings.TrimSpace(msg.Type)) {
				case "config":
					if value := strings.TrimSpace(msg.Locale); value != "" && len(value) <= 20 {
						locale = value
					}
					if !send(map[string]any{"type": "config_ack", "locale": locale}) {
						return
					}
				case "audio_chunk":
					// Preserve the legacy receipt contract; no transcription is implied.
					if !send(map[string]any{"type": "transcript_ack", "bytes_recv": len(strings.TrimSpace(msg.DataBase64)) * 3 / 4, "locale": locale}) {
						return
					}
				case "transcript":
					prompt := strings.TrimSpace(msg.Text)
					if prompt == "" || len(prompt) > 4800 {
						if !send(map[string]any{"type": "error", "message": "Envie uma mensagem de até 4800 bytes."}) {
							return
						}
						continue
					}
					// A long-lived socket must not outlive the authorization of its participant.
					current, _, authErr := a.authenticateWSOrCookie(ws.Request())
					if authErr != nil || current.workspace != who.workspace || current.subject != who.subject {
						send(map[string]any{"type": "error", "message": "Sessão não autorizada. Entre novamente."})
						return
					}
					available, lookupErr := a.bots(ws.Request().Context(), who.workspace)
					target, found := selectVoiceParticipant(available, botID)
					if lookupErr != nil || !found {
						send(map[string]any{"type": "error", "message": "Agente indisponível."})
						return
					}
					if !send(map[string]any{"type": "transcript_ack", "text": prompt}) {
						return
					}
					replyText, runErr := a.runQuickVoiceOrSideReply(ws.Request().Context(), current, target, history.prompt(prompt), locale)
					if runErr != nil {
						if !send(map[string]any{"type": "error", "message": "A resposta não pôde ser confirmada. Tente novamente."}) {
							return
						}
						continue
					}
					history.add(prompt, replyText)
					if !send(map[string]any{"type": "assistant_reply", "text": replyText, "speak_text": replyText, "locale": locale, "at": time.Now().UTC().Format(time.RFC3339)}) {
						return
					}
				case "ping":
					if !send(map[string]any{"type": "pong"}) {
						return
					}
				}
			}
		},
	}
	srv.ServeHTTP(w, r)
}

func (a *application) runQuickVoiceOrSideReply(ctx context.Context, who actor, bot Bot, prompt, locale string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if strings.TrimSpace(who.workspace) == "" || strings.TrimSpace(bot.ID) == "" ||
		prompt == "" || len(prompt) > 4800 {
		return "", errors.New("quick reply requires an authorized workspace, bot and bounded prompt")
	}
	if locale = strings.TrimSpace(locale); locale == "" || len(locale) > 20 {
		locale = "pt-BR"
	}
	cCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// An explicitly configured provider is an authorization boundary: do not
	// silently route its failed or revoked account to a different paid gateway.
	if bot.ProviderID != "" && bot.ProviderID != providers.ProviderCiattoAI {
		if a.providers == nil {
			return "", errors.New("explicit quick-reply provider unavailable")
		}
		acct, _ := a.findAccountConfig(cCtx, who.workspace, bot.ProviderID, bot.ProviderAccountID)
		out, err := a.providers.RunTurnWithFailover(cCtx, providers.TurnExecutionInput{
			Primary:  providers.ProviderTarget{ProviderID: bot.ProviderID, AccountID: bot.ProviderAccountID, ModelID: bot.ModelID},
			Accounts: []providers.AccountConfig{acct},
			Request: providers.TurnRequest{
				SessionKey:   "voice_" + newID("vc"),
				WorkspaceID:  who.workspace,
				BotID:        bot.ID,
				WorkDir:      os.TempDir(),
				Prompt:       fmt.Sprintf("[Responda de forma concisa no idioma %s] %s", locale, prompt),
				AutonomyMode: providers.AutonomyAutonomous,
			},
		}, nil)
		if err != nil {
			return "", err
		}
		if text := strings.TrimSpace(out.Result.Text); text != "" {
			return text, nil
		}
		return "", errors.New("explicit provider returned no verified reply")
	}

	// Standard CIATTO bots use the audience-bound CIATTO AI gateway, not
	// individual provider credentials. Reuse the existing service token and
	// hashed workspace scope; inference is text-only, with no tools, task
	// mutations or synthetic success on empty/error responses.
	if a.ai == nil || strings.TrimSpace(a.cfg.gatewayURL) == "" {
		return "", errAICredentialsUnavailable
	}
	input := fmt.Sprintf("Responda no idioma %s de forma objetiva e concisa. Responda somente o conteúdo da resposta, sem inventar ações, evidências ou acesso a ferramentas. Esta é uma resposta efêmera, sem execução de ferramentas.\n\nPergunta:\n%s", locale, prompt)
	modelAlias := modelRouteSetting("CIATTO_BOT_MODEL_WORKHORSE", "openai/gpt-6.1-terra")
	result, err := a.generateDetailedV2(withAIWorkspace(cCtx, who.workspace), input, newID("quick"), "quick_reply", modelAlias, "", 320)
	if err != nil {
		return "", err
	}
	if text := strings.TrimSpace(result.Output); text != "" {
		return text, nil
	}
	return "", errors.New("CIATTO AI gateway returned no verified reply")
}

// quickReplyModelAlias describes the selected model route without leaking an
// account secret. For native CIATTO AI it is the configured workhorse alias.
func quickReplyModelAlias(bot Bot) string {
	if strings.TrimSpace(bot.ProviderID) == "" || bot.ProviderID == providers.ProviderCiattoAI {
		return modelRouteSetting("CIATTO_BOT_MODEL_WORKHORSE", "openai/gpt-6.1-terra")
	}
	return bot.ModelID
}

func (a *application) mediaTranscribeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	var in struct {
		AudioBase64 string `json:"audio_base64"`
		MimeType    string `json:"mime_type"`
		Locale      string `json:"locale"`
		TextHint    string `json:"text_hint"`
		BotID       string `json:"bot_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apiError(w, errInvalid)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.AudioBase64))
	if err != nil || len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_AUDIO", "audio_base64 inválido ou vazio.")
		return
	}
	mime := strings.TrimSpace(in.MimeType)
	if mime == "" {
		mime = "audio/webm"
	}
	locale := strings.TrimSpace(in.Locale)
	if locale == "" {
		locale = a.loadWorkspaceSettings(r.Context(), who.workspace).Locale
	}

	if len(raw) > maxPremiumAudioBytes {
		writeError(w, http.StatusBadRequest, "AUDIO_TOO_LARGE", "Áudio acima do limite permitido.")
		return
	}
	key := activePremiumVoice().APIKey
	if key == "" {
		writeError(w, http.StatusServiceUnavailable, "REAL_TRANSCRIPTION_UNAVAILABLE", "Transcrição real não configurada.")
		return
	}
	transcript, err := premiumSTTRequest(r.Context(), voiceHTTPClient(), premiumVoiceEndpoint, key, mime, raw)
	if err != nil {
		writeError(w, http.StatusBadGateway, "TRANSCRIPTION_FAILED", "Não foi possível transcrever o áudio.")
		return
	}
	assetID := newID("med")
	dir := filepath.Join(a.cfg.dataDir, "media", who.workspace)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		apiError(w, err)
		return
	}
	filePath := filepath.Join(dir, assetID+".bin")
	if err := os.WriteFile(filePath, raw, 0o600); err != nil {
		apiError(w, err)
		return
	}

	meta, _ := json.Marshal(map[string]any{"locale": locale, "transcript": transcript, "status": "transcribed"})
	_, err = a.db.pool.Exec(r.Context(), `
INSERT INTO bot_media_assets(workspace_id,id,bot_id,kind,prompt,mime_type,storage_path,size_bytes,metadata)
VALUES($1,$2,$3,'transcript',$4,$5,$6,$7,$8)`,
		who.workspace, assetID, strings.TrimSpace(in.BotID), transcript, mime, filePath, int64(len(raw)), meta)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset_id":   assetID,
		"transcript": transcript,
		"locale":     locale,
		"mime_type":  mime,
		"size_bytes": len(raw),
	})
}

func (a *application) mediaGenerateVideoHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		BotID       string `json:"bot_id"`
		Prompt      string `json:"prompt"`
		DurationSec int    `json:"duration_sec"`
		AspectRatio string `json:"aspect_ratio"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		apiError(w, errInvalid)
		return
	}
	if in.DurationSec <= 0 || in.DurationSec > 60 {
		in.DurationSec = 5
	}
	if in.AspectRatio == "" {
		in.AspectRatio = "16:9"
	}
	assetID := newID("vid")
	dir := filepath.Join(a.cfg.dataDir, "media", who.workspace)
	_ = os.MkdirAll(dir, 0o755)
	filePath := filepath.Join(dir, assetID+".svg")

	safePrompt := strings.NewReplacer("<", "&lt;", ">", "&gt;", "&", "&amp;").Replace(truncateUTF8Prefix(strings.TrimSpace(in.Prompt), 90))
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360" viewBox="0 0 640 360">
  <rect width="640" height="360" fill="#0f172a"/>
  <rect x="20" y="20" width="600" height="320" rx="16" fill="#1e293b" stroke="#10b981" stroke-width="2"/>
  <text x="44" y="72" fill="#34d399" font-family="sans-serif" font-size="18" font-weight="bold">Ciatto Video Storyboard (%ds · %s)</text>
  <text x="44" y="130" fill="#f8fafc" font-family="sans-serif" font-size="15">%s</text>
</svg>`, in.DurationSec, in.AspectRatio, safePrompt)
	if err := os.WriteFile(filePath, []byte(svg), 0o600); err != nil {
		apiError(w, err)
		return
	}

	meta, _ := json.Marshal(map[string]any{
		"status":       "storyboard_preview",
		"duration_sec": in.DurationSec,
		"aspect_ratio": in.AspectRatio,
	})
	_, err := a.db.pool.Exec(r.Context(), `
INSERT INTO bot_media_assets(workspace_id,id,bot_id,kind,prompt,mime_type,storage_path,size_bytes,metadata)
VALUES($1,$2,$3,'video',$4,'image/svg+xml',$5,$6,$7)`,
		who.workspace, assetID, strings.TrimSpace(in.BotID), strings.TrimSpace(in.Prompt), filePath, int64(len(svg)), meta)
	if err != nil {
		apiError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           assetID,
		"kind":         "video",
		"mime_type":    "image/svg+xml",
		"file_url":     "/api/media/assets/" + assetID + "/file",
		"duration_sec": in.DurationSec,
		"aspect_ratio": in.AspectRatio,
		"status":       "storyboard_preview",
	})
}

func (a *application) mediaAnalyzeHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	var in struct {
		BotID      string `json:"bot_id"`
		MimeType   string `json:"mime_type"`
		DataBase64 string `json:"data_base64"`
		AssetID    string `json:"asset_id"`
		Prompt     string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apiError(w, errInvalid)
		return
	}
	mime := strings.TrimSpace(in.MimeType)
	var sizeBytes int
	if strings.TrimSpace(in.DataBase64) != "" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.DataBase64))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MEDIA", "data_base64 inválido.")
			return
		}
		sizeBytes = len(raw)
	} else if strings.TrimSpace(in.AssetID) != "" {
		var sz int64
		_ = a.db.pool.QueryRow(r.Context(), `SELECT mime_type,size_bytes FROM bot_media_assets WHERE workspace_id=$1 AND id=$2`,
			who.workspace, strings.TrimSpace(in.AssetID)).Scan(&mime, &sz)
		sizeBytes = int(sz)
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	family := strings.SplitN(mime, "/", 2)[0]
	summary := fmt.Sprintf("Mídia analisada (%s, %d bytes). Prompt: %s", mime, sizeBytes, strings.TrimSpace(in.Prompt))
	tags := []string{family, "analyzed"}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"mime_type":  mime,
		"size_bytes": sizeBytes,
		"tags":       tags,
		"summary":    summary,
		"analysis":   summary,
	})
}

func (a *application) mediaAssetsListHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	rows, err := a.db.pool.Query(r.Context(), `
SELECT id,bot_id,kind,prompt,mime_type,size_bytes,metadata,created_at
FROM bot_media_assets WHERE workspace_id=$1 ORDER BY created_at DESC LIMIT 60`, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	defer rows.Close()
	assets := []map[string]any{}
	for rows.Next() {
		var id, botID, kind, prompt, mime string
		var sz int64
		var meta json.RawMessage
		var created time.Time
		if rows.Scan(&id, &botID, &kind, &prompt, &mime, &sz, &meta, &created) == nil {
			assets = append(assets, map[string]any{
				"id":         id,
				"bot_id":     botID,
				"kind":       kind,
				"prompt":     prompt,
				"mime_type":  mime,
				"size_bytes": sz,
				"metadata":   meta,
				"file_url":   "/api/media/assets/" + id + "/file",
				"created_at": created,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"assets": assets})
}

func (a *application) mediaAssetFileHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := strings.TrimSpace(r.PathValue("id"))
	var mime, path string
	err := a.db.pool.QueryRow(r.Context(), `
SELECT mime_type,storage_path FROM bot_media_assets WHERE workspace_id=$1 AND id=$2`, who.workspace, id).Scan(&mime, &path)
	if err != nil || path == "" {
		writeError(w, http.StatusNotFound, "ASSET_NOT_FOUND", "Asset não encontrado.")
		return
	}
	cleanDataRoot := filepath.Clean(a.cfg.dataDir)
	cleanPath := filepath.Clean(path)
	if !strings.HasPrefix(cleanPath, cleanDataRoot+string(filepath.Separator)) {
		writeError(w, http.StatusForbidden, "INVALID_PATH", "Caminho de asset inválido.")
		return
	}
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "ASSET_MISSING", "Arquivo do asset indisponível.")
		return
	}
	if mime != "" {
		w.Header().Set("Content-Type", mime)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
