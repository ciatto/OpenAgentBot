package channels

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	PlatformWhatsApp = "whatsapp"
	PlatformTelegram = "telegram"
	PlatformDiscord  = "discord"
	PlatformSlack    = "slack"
)

type InboundEvent struct {
	Platform         string `json:"platform"`
	ExternalChatID   string `json:"external_chat_id"`
	ExternalSenderID string `json:"external_sender_id"`
	SenderName       string `json:"sender_name"`
	Text             string `json:"text"`
	RawID            string `json:"raw_id,omitempty"`
}

type OutboundConfig struct {
	Platform        string `json:"platform"`
	Token           string `json:"token"`
	EndpointURL     string `json:"endpoint_url,omitempty"`
	PhoneNumberID   string `json:"phone_number_id,omitempty"`
	ChannelID       string `json:"channel_id,omitempty"`
	SigningSecret   string `json:"signing_secret,omitempty"`
	APIBaseOverride string `json:"-"` // for tests
}

func ValidPlatform(p string) bool {
	switch p {
	case PlatformWhatsApp, PlatformTelegram, PlatformDiscord, PlatformSlack:
		return true
	}
	return false
}

// VerifyWhatsAppSignature checks X-Hub-Signature-256 ("sha256=<hex>").
func VerifyWhatsAppSignature(secret string, rawBody []byte, header string) bool {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return true
	}
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	return hmac.Equal(got, mac.Sum(nil))
}

func ParseWhatsAppWebhook(rawBody []byte) ([]InboundEvent, error) {
	var payload struct {
		Entry []struct {
			Changes []struct {
				Value struct {
					Contacts []struct {
						WaID    string `json:"wa_id"`
						Profile struct {
							Name string `json:"name"`
						} `json:"profile"`
					} `json:"contacts"`
					Messages []struct {
						ID   string `json:"id"`
						From string `json:"from"`
						Type string `json:"type"`
						Text struct {
							Body string `json:"body"`
						} `json:"text"`
					} `json:"messages"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, err
	}
	var out []InboundEvent
	for _, entry := range payload.Entry {
		for _, ch := range entry.Changes {
			names := map[string]string{}
			for _, c := range ch.Value.Contacts {
				names[c.WaID] = c.Profile.Name
			}
			for _, m := range ch.Value.Messages {
				if strings.TrimSpace(m.Text.Body) == "" {
					continue
				}
				senderName := names[m.From]
				if senderName == "" {
					senderName = m.From
				}
				out = append(out, InboundEvent{
					Platform:         PlatformWhatsApp,
					ExternalChatID:   m.From,
					ExternalSenderID: m.From,
					SenderName:       senderName,
					Text:             strings.TrimSpace(m.Text.Body),
					RawID:            m.ID,
				})
			}
		}
	}
	return out, nil
}

// VerifyTelegramSecret checks X-Telegram-Bot-Api-Secret-Token.
func VerifyTelegramSecret(expected, header string) bool {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return true
	}
	return len(expected) == len(header) && hmac.Equal([]byte(expected), []byte(header))
}

func ParseTelegramWebhook(rawBody []byte) ([]InboundEvent, error) {
	var payload struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			MessageID int64  `json:"message_id"`
			Text      string `json:"text"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
			From struct {
				ID        int64  `json:"id"`
				FirstName string `json:"first_name"`
				Username  string `json:"username"`
				IsBot     bool   `json:"is_bot"`
			} `json:"from"`
		} `json:"message"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, err
	}
	if payload.Message == nil || payload.Message.From.IsBot || strings.TrimSpace(payload.Message.Text) == "" {
		return nil, nil
	}
	name := strings.TrimSpace(payload.Message.From.FirstName)
	if name == "" {
		name = payload.Message.From.Username
	}
	chatID := fmt.Sprintf("%d", payload.Message.Chat.ID)
	senderID := fmt.Sprintf("%d", payload.Message.From.ID)
	if name == "" {
		name = senderID
	}
	return []InboundEvent{{
		Platform:         PlatformTelegram,
		ExternalChatID:   chatID,
		ExternalSenderID: senderID,
		SenderName:       name,
		Text:             strings.TrimSpace(payload.Message.Text),
		RawID:            fmt.Sprintf("%d", payload.Message.MessageID),
	}}, nil
}

func ParseDiscordWebhook(rawBody []byte) ([]InboundEvent, error) {
	var payload struct {
		ID        string `json:"id"`
		ChannelID string `json:"channel_id"`
		Content   string `json:"content"`
		Author    *struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Bot      bool   `json:"bot"`
		} `json:"author"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, err
	}
	if (payload.Author != nil && payload.Author.Bot) || strings.TrimSpace(payload.Content) == "" {
		return nil, nil
	}
	senderID := ""
	senderName := "Discord User"
	if payload.Author != nil {
		senderID = payload.Author.ID
		if payload.Author.Username != "" {
			senderName = payload.Author.Username
		}
	}
	chatID := payload.ChannelID
	if chatID == "" {
		chatID = senderID
	}
	return []InboundEvent{{
		Platform:         PlatformDiscord,
		ExternalChatID:   chatID,
		ExternalSenderID: senderID,
		SenderName:       senderName,
		Text:             strings.TrimSpace(payload.Content),
		RawID:            payload.ID,
	}}, nil
}

// VerifySlackSignature checks X-Slack-Signature ("v0=<hex>") + X-Slack-Request-Timestamp.
func VerifySlackSignature(secret, tsHeader string, rawBody []byte, sigHeader string) bool {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return true
	}
	const prefix = "v0="
	if !strings.HasPrefix(sigHeader, prefix) || strings.TrimSpace(tsHeader) == "" {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(sigHeader, prefix))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + strings.TrimSpace(tsHeader) + ":"))
	mac.Write(rawBody)
	return hmac.Equal(got, mac.Sum(nil))
}

func ParseSlackWebhook(rawBody []byte) ([]InboundEvent, error) {
	var payload struct {
		Type  string `json:"type"`
		Event *struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			BotID   string `json:"bot_id"`
			User    string `json:"user"`
			Channel string `json:"channel"`
			Text    string `json:"text"`
			TS      string `json:"ts"`
		} `json:"event"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		return nil, err
	}
	if payload.Event == nil || payload.Event.BotID != "" || payload.Event.Subtype == "bot_message" {
		return nil, nil
	}
	if strings.TrimSpace(payload.Event.Text) == "" {
		return nil, nil
	}
	return []InboundEvent{{
		Platform:         PlatformSlack,
		ExternalChatID:   payload.Event.Channel,
		ExternalSenderID: payload.Event.User,
		SenderName:       payload.Event.User,
		Text:             strings.TrimSpace(payload.Event.Text),
		RawID:            payload.Event.TS,
	}}, nil
}

func Send(ctx context.Context, cfg OutboundConfig, recipient, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("empty outbound message")
	}
	client := &http.Client{Timeout: 12 * time.Second}

	switch cfg.Platform {
	case PlatformWhatsApp:
		if cfg.PhoneNumberID == "" && cfg.APIBaseOverride == "" && cfg.EndpointURL == "" {
			return errors.New("phone_number_id obrigatório para WhatsApp")
		}
		targetURL := cfg.EndpointURL
		if targetURL == "" {
			base := cfg.APIBaseOverride
			if base == "" {
				base = "https://graph.facebook.com/v21.0"
			}
			targetURL = strings.TrimRight(base, "/") + "/" + cfg.PhoneNumberID + "/messages"
		}
		body, _ := json.Marshal(map[string]any{
			"messaging_product": "whatsapp",
			"to":                recipient,
			"type":              "text",
			"text":              map[string]string{"body": text},
		})
		return doPostJSON(ctx, client, targetURL, "Bearer "+cfg.Token, body)

	case PlatformTelegram:
		targetURL := cfg.EndpointURL
		if targetURL == "" {
			base := cfg.APIBaseOverride
			if base == "" {
				base = "https://api.telegram.org"
			}
			targetURL = strings.TrimRight(base, "/") + "/bot" + cfg.Token + "/sendMessage"
		}
		chatID := recipient
		if chatID == "" {
			chatID = cfg.ChannelID
		}
		body, _ := json.Marshal(map[string]any{
			"chat_id": chatID,
			"text":    text,
		})
		return doPostJSON(ctx, client, targetURL, "", body)

	case PlatformDiscord:
		targetURL := cfg.EndpointURL
		auth := ""
		if targetURL == "" {
			base := cfg.APIBaseOverride
			if base == "" {
				base = "https://discord.com/api/v10"
			}
			ch := recipient
			if ch == "" {
				ch = cfg.ChannelID
			}
			targetURL = strings.TrimRight(base, "/") + "/channels/" + ch + "/messages"
			auth = "Bot " + cfg.Token
		}
		body, _ := json.Marshal(map[string]any{"content": text})
		return doPostJSON(ctx, client, targetURL, auth, body)

	case PlatformSlack:
		targetURL := cfg.EndpointURL
		auth := ""
		payload := map[string]any{"text": text}
		if targetURL == "" {
			base := cfg.APIBaseOverride
			if base == "" {
				base = "https://slack.com/api"
			}
			targetURL = strings.TrimRight(base, "/") + "/chat.postMessage"
			auth = "Bearer " + cfg.Token
			ch := recipient
			if ch == "" {
				ch = cfg.ChannelID
			}
			payload["channel"] = ch
		}
		body, _ := json.Marshal(payload)
		return doPostJSON(ctx, client, targetURL, auth, body)

	default:
		return fmt.Errorf("plataforma não suportada: %s", cfg.Platform)
	}
}

func doPostJSON(ctx context.Context, client *http.Client, targetURL, authHeader string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("connector HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
