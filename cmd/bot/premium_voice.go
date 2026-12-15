package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const premiumVoiceEndpoint = "https://api.elevenlabs.io"
const maxPremiumTextBytes = 1800
const maxPremiumAudioBytes = 4 << 20
const maxPremiumResponseBytes = 4 << 20

var voiceIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

type premiumVoiceConfig struct {
	APIKey  string
	VoiceID string
	Model   string
}

func activePremiumVoice() premiumVoiceConfig {
	key := strings.TrimSpace(os.Getenv("CIATTO_BOT_ELEVENLABS_API_KEY"))
	if key == "" {
		key = strings.TrimSpace(os.Getenv("ELEVENLABS_API_KEY"))
	}
	model := strings.TrimSpace(os.Getenv("CIATTO_BOT_ELEVENLABS_MODEL"))
	if model == "" {
		model = "eleven_multilingual_v2"
	}
	return premiumVoiceConfig{APIKey: key, VoiceID: strings.TrimSpace(os.Getenv("CIATTO_BOT_ELEVENLABS_VOICE_ID")), Model: model}
}

func (c premiumVoiceConfig) enabled() bool {
	return c.APIKey != "" && voiceIdentifier.MatchString(c.VoiceID)
}

func voiceHTTPClient() *http.Client {
	return &http.Client{Timeout: 22 * time.Second}
}

type voiceRateWindow struct {
	Start time.Time
	Count int
}

var voiceRateGate = struct {
	sync.Mutex
	Windows map[string]voiceRateWindow
}{Windows: map[string]voiceRateWindow{}}

func allowPremiumVoiceRequest(workspace, operation string, limit int, now time.Time) bool {
	if workspace == "" || operation == "" || limit < 1 {
		return false
	}
	key := workspace + "\\x00" + operation
	voiceRateGate.Lock()
	defer voiceRateGate.Unlock()
	window := voiceRateGate.Windows[key]
	if window.Start.IsZero() || now.Sub(window.Start) >= time.Minute {
		window = voiceRateWindow{Start: now}
	}
	if window.Count >= limit {
		return false
	}
	window.Count++
	voiceRateGate.Windows[key] = window
	if len(voiceRateGate.Windows) > 2048 {
		for k, v := range voiceRateGate.Windows {
			if now.Sub(v.Start) > 2*time.Minute {
				delete(voiceRateGate.Windows, k)
			}
		}
	}
	return true
}

func (a *application) voiceCapabilitiesHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	cfg := activePremiumVoice()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"premium_tts":       cfg.enabled(),
		"premium_stt":       cfg.APIKey != "",
		"mode":              "turn_based",
		"recording_default": false,
		"provider": func() string {
			if cfg.enabled() {
				return "elevenlabs"
			}
			return "not_configured"
		}(),
		"synthetic_voice":  true,
		"consent_required": true,
	})
}

func premiumTTSRequest(ctx context.Context, client *http.Client, endpoint string, cfg premiumVoiceConfig, text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if !cfg.enabled() || text == "" || len(text) > maxPremiumTextBytes {
		return nil, errors.New("premium voice not configured or invalid text")
	}
	body, _ := json.Marshal(map[string]any{
		"text": text, "model_id": cfg.Model,
		"voice_settings": map[string]any{"stability": 0.47, "similarity_boost": 0.78, "style": 0.15, "use_speaker_boost": true},
	})
	uri := strings.TrimRight(endpoint, "/") + "/v1/text-to-speech/" + url.PathEscape(cfg.VoiceID) + "?output_format=mp3_44100_128"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("xi-api-key", cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/mpeg")
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("voice provider request failed")
	}
	reader := io.LimitReader(response.Body, maxPremiumResponseBytes+1)
	audio, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if len(audio) == 0 || len(audio) > maxPremiumResponseBytes {
		return nil, errors.New("voice provider returned invalid audio")
	}
	return audio, nil
}

func (a *application) voicePremiumTTSHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "private, no-store")
	cfg := activePremiumVoice()
	if !cfg.enabled() {
		writeError(w, http.StatusServiceUnavailable, "PREMIUM_VOICE_UNAVAILABLE", "Configure uma voz natural autorizada para ativar a fala premium.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct {
		Text string `json:"text"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" || len(in.Text) > maxPremiumTextBytes {
		writeError(w, http.StatusBadRequest, "INVALID_SPEECH_TEXT", "Texto inválido ou longo demais.")
		return
	}
	if !allowPremiumVoiceRequest(who.workspace, "tts", 12, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "VOICE_RATE_LIMIT", "Limite de voz por minuto atingido.")
		return
	}
	audio, err := premiumTTSRequest(r.Context(), voiceHTTPClient(), premiumVoiceEndpoint, cfg, in.Text)
	if err != nil {
		writeError(w, http.StatusBadGateway, "PREMIUM_VOICE_FAILED", "O serviço de voz não conseguiu sintetizar a resposta.")
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Voice-Provider", "elevenlabs")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
}

func premiumSTTRequest(ctx context.Context, client *http.Client, endpoint, key, mime string, audio []byte) (string, error) {
	if key == "" || len(audio) == 0 || len(audio) > maxPremiumAudioBytes {
		return "", errors.New("invalid speech transcription request")
	}
	if mime != "audio/webm" && mime != "audio/ogg" && mime != "audio/mp4" && mime != "audio/mpeg" && mime != "audio/wav" {
		return "", errors.New("unsupported audio MIME")
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	name := "capture.webm"
	switch mime {
	case "audio/mp4":
		name = "capture.m4a"
	case "audio/ogg":
		name = "capture.ogg"
	case "audio/mpeg":
		name = "capture.mp3"
	case "audio/wav":
		name = "capture.wav"
	}
	file, err := writer.CreateFormFile("file", name)
	if err != nil {
		return "", err
	}
	if _, err = file.Write(audio); err != nil {
		return "", err
	}
	if err = writer.WriteField("model_id", "scribe_v2"); err != nil {
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/speech-to-text", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("xi-api-key", key)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("transcription provider request failed")
	}
	var result struct {
		Text string `json:"text"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return "", err
	}
	text := strings.TrimSpace(result.Text)
	if text == "" || len(text) > 4000 {
		return "", errors.New("transcription unavailable")
	}
	return text, nil
}

func (a *application) voicePremiumSTTHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	w.Header().Set("Cache-Control", "private, no-store")
	key := activePremiumVoice().APIKey
	if key == "" {
		writeError(w, http.StatusServiceUnavailable, "PREMIUM_STT_UNAVAILABLE", "Reconhecimento de voz premium não configurado.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	var in struct {
		AudioBase64 string `json:"audio_base64"`
		MimeType    string `json:"mime_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_AUDIO", "Conteúdo de áudio inválido.")
		return
	}
	audio, err := base64.StdEncoding.DecodeString(in.AudioBase64)
	if err != nil || len(audio) == 0 || len(audio) > maxPremiumAudioBytes {
		writeError(w, http.StatusBadRequest, "INVALID_AUDIO", "Áudio ausente ou maior que o limite.")
		return
	}
	if !allowPremiumVoiceRequest(who.workspace, "stt", 10, time.Now()) {
		writeError(w, http.StatusTooManyRequests, "VOICE_RATE_LIMIT", "Limite de transcrição por minuto atingido.")
		return
	}
	transcript, err := premiumSTTRequest(r.Context(), voiceHTTPClient(), premiumVoiceEndpoint, key, in.MimeType, audio)
	if err != nil {
		writeError(w, http.StatusBadGateway, "PREMIUM_STT_FAILED", "Não foi possível reconhecer a fala.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transcript": transcript, "provider": "elevenlabs", "ephemeral": true})
}
