package channels

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSignatureVerificationAndParsingAllPlatforms(t *testing.T) {
	waBody := []byte(`{"entry":[{"changes":[{"value":{"contacts":[{"wa_id":"55119999","profile":{"name":"Alice"}}],"messages":[{"id":"wamid.1","from":"55119999","type":"text","text":{"body":"Oi bot"}}]}}]}`)
	waBody = []byte(`{"entry":[{"changes":[{"value":{"contacts":[{"wa_id":"55119999","profile":{"name":"Alice"}}],"messages":[{"id":"wamid.1","from":"55119999","type":"text","text":{"body":"Oi bot"}}]}}]}]}`)
	mac := hmac.New(sha256.New, []byte("wa-sec"))
	mac.Write(waBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !VerifyWhatsAppSignature("wa-sec", waBody, sig) || VerifyWhatsAppSignature("wa-sec", waBody, "sha256=deadbeef") {
		t.Fatal("whatsapp signature verification mismatch")
	}
	waEvs, err := ParseWhatsAppWebhook(waBody)
	if err != nil || len(waEvs) != 1 || waEvs[0].SenderName != "Alice" || waEvs[0].Text != "Oi bot" {
		t.Fatalf("unexpected wa parse: %+v %v", waEvs, err)
	}

	if !VerifyTelegramSecret("tg-sec", "tg-sec") || VerifyTelegramSecret("tg-sec", "wrong") {
		t.Fatal("telegram secret mismatch")
	}
	tgEvs, err := ParseTelegramWebhook([]byte(`{"update_id":1,"message":{"message_id":9,"text":"/status","chat":{"id":42},"from":{"id":7,"first_name":"Bob","is_bot":false}}}`))
	if err != nil || len(tgEvs) != 1 || tgEvs[0].ExternalChatID != "42" || tgEvs[0].Text != "/status" {
		t.Fatalf("unexpected telegram parse: %+v %v", tgEvs, err)
	}

	dcEvs, err := ParseDiscordWebhook([]byte(`{"id":"d1","channel_id":"chan_9","content":"Help me","author":{"id":"u1","username":"Carol","bot":false}}`))
	if err != nil || len(dcEvs) != 1 || dcEvs[0].SenderName != "Carol" || dcEvs[0].ExternalChatID != "chan_9" {
		t.Fatalf("unexpected discord parse: %+v %v", dcEvs, err)
	}

	slackBody := []byte(`{"type":"event_callback","event":{"type":"message","user":"U123","channel":"C456","text":"Deploy pronto","ts":"1700.1"}}`)
	ts := "1700000000"
	sm := hmac.New(sha256.New, []byte("sl-sec"))
	sm.Write([]byte("v0:" + ts + ":"))
	sm.Write(slackBody)
	slackSig := "v0=" + hex.EncodeToString(sm.Sum(nil))
	if !VerifySlackSignature("sl-sec", ts, slackBody, slackSig) || VerifySlackSignature("sl-sec", ts, slackBody, "v0=00") {
		t.Fatal("slack signature verification mismatch")
	}
	slEvs, err := ParseSlackWebhook(slackBody)
	if err != nil || len(slEvs) != 1 || slEvs[0].ExternalChatID != "C456" || slEvs[0].Text != "Deploy pronto" {
		t.Fatalf("unexpected slack parse: %+v %v", slEvs, err)
	}
}

func TestOutboundSendAllPlatforms(t *testing.T) {
	var mu sync.Mutex
	var paths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, r.URL.Path+":"+string(body))
		mu.Unlock()
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	ctx := context.Background()
	for _, cfg := range []OutboundConfig{
		{Platform: PlatformWhatsApp, Token: "t1", PhoneNumberID: "1001", APIBaseOverride: srv.URL},
		{Platform: PlatformTelegram, Token: "tg1", ChannelID: "42", APIBaseOverride: srv.URL},
		{Platform: PlatformDiscord, Token: "dc1", ChannelID: "c1", APIBaseOverride: srv.URL},
		{Platform: PlatformSlack, Token: "sl1", ChannelID: "C9", APIBaseOverride: srv.URL},
	} {
		if err := Send(ctx, cfg, "dest", "Olá equipe!"); err != nil {
			t.Fatalf("send %s failed: %v", cfg.Platform, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 4 {
		t.Fatalf("expected 4 outbound calls, got %d", len(paths))
	}
	joined := strings.Join(paths, "\n")
	for _, needle := range []string{"/1001/messages", "/bottg1/sendMessage", "/channels/dest/messages", "/chat.postMessage"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("missing path %q in %s", needle, joined)
		}
	}
}
