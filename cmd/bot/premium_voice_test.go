package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPremiumVoiceSpeechProxyContract(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != "POST" || r.URL.Path != "/v1/text-to-speech/voice12345" || r.Header.Get("xi-api-key") != "test-key" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			Text    string `json:"text"`
			ModelID string `json:"model_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Text != "Olá!" || payload.ModelID != "eleven_multilingual_v2" {
			t.Errorf("incorrect TTS payload: %+v", payload)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("fixture-mp3"))
	}))
	defer server.Close()
	cfg := premiumVoiceConfig{APIKey: "test-key", VoiceID: "voice12345", Model: "eleven_multilingual_v2"}
	audio, err := premiumTTSRequest(context.Background(), server.Client(), server.URL, cfg, "Olá!")
	if err != nil || !called || !bytes.Equal(audio, []byte("fixture-mp3")) {
		t.Fatalf("premium speech did not return provider bytes: %q %v", audio, err)
	}
	if _, err = premiumTTSRequest(context.Background(), server.Client(), server.URL, cfg, strings.Repeat("x", maxPremiumTextBytes+1)); err == nil {
		t.Fatal("oversized speech allowed")
	}
	cfg.VoiceID = "../unauthorized"
	if _, err = premiumTTSRequest(context.Background(), server.Client(), server.URL, cfg, "Hello"); err == nil {
		t.Fatal("invalid voice ID accepted")
	}
}

func TestPremiumVoiceTranscriptionProxyContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/speech-to-text" || r.Header.Get("xi-api-key") != "test-key" {
			t.Error("incorrect provider request")
		}
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("model_id") != "scribe_v2" {
			t.Error("model missing")
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		audio, _ := io.ReadAll(file)
		if string(audio) != "fixture-audio" {
			t.Errorf("audio changed: %q", audio)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"Transcrição confirmada."}`))
	}))
	defer server.Close()
	text, err := premiumSTTRequest(context.Background(), server.Client(), server.URL, "test-key", "audio/webm", []byte("fixture-audio"))
	if err != nil || text != "Transcrição confirmada." {
		t.Fatalf("real provider STT request failed: %q %v", text, err)
	}
	if _, err = premiumSTTRequest(context.Background(), server.Client(), server.URL, "test-key", "text/html", []byte("hi")); err == nil {
		t.Fatal("non-audio MIME accepted")
	}
	if _, err = premiumSTTRequest(context.Background(), server.Client(), server.URL, "test-key", "audio/webm", nil); err == nil {
		t.Fatal("empty audio accepted")
	}
}

func TestPremiumVoiceEndpointsFailClosedWithoutCredentials(t *testing.T) {
	t.Setenv("CIATTO_BOT_ELEVENLABS_API_KEY", "")
	t.Setenv("ELEVENLABS_API_KEY", "")
	t.Setenv("CIATTO_BOT_ELEVENLABS_VOICE_ID", "")
	_, ts, client := testParityApp(t)
	v3LocalAuth(t, client, ts.URL)
	caps := doJSONReq(t, client, ts.URL, "GET", "/api/voice/capabilities", nil)
	var status struct {
		PremiumTTS     bool `json:"premium_tts"`
		PremiumSTT     bool `json:"premium_stt"`
		SyntheticVoice bool `json:"synthetic_voice"`
	}
	if err := json.NewDecoder(caps.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	caps.Body.Close()
	if status.PremiumTTS || status.PremiumSTT || !status.SyntheticVoice {
		t.Fatal("false voice capability claim")
	}
	tts := doJSONReq(t, client, ts.URL, "POST", "/api/voice/speech", map[string]any{"text": "Test"})
	if tts.StatusCode != 503 {
		t.Fatalf("TTS without key returned HTTP %d", tts.StatusCode)
	}
	tts.Body.Close()
	stt := doJSONReq(t, client, ts.URL, "POST", "/api/voice/transcribe", map[string]any{"audio_base64": "YQ==", "mime_type": "audio/webm"})
	if stt.StatusCode != 503 {
		t.Fatalf("STT without key returned HTTP %d", stt.StatusCode)
	}
	stt.Body.Close()
}
