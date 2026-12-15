package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOpenVoiceTurnHistory(t *testing.T) {
	var h voiceTurnHistory
	if h.prompt("first") != "first" {
		t.Fatal("empty context altered prompt")
	}
	h.add("first question", "first answer")
	value := h.prompt("follow-up")
	if !strings.Contains(value, "first question") || !strings.Contains(value, "first answer") || !strings.HasSuffix(value, "follow-up") {
		t.Fatal("missing prior context")
	}
	for _, s := range []string{"second", "third", "fourth"} {
		h.add(s, "reply")
	}
	if len(h.turns) != 3 || strings.Contains(h.prompt("current"), "first question") {
		t.Fatal("history not bounded")
	}
	h.add(strings.Repeat("á", 2000), strings.Repeat("😀", 2000))
	for _, turn := range h.turns {
		if !utf8.ValidString(turn.User) || !utf8.ValidString(turn.Assistant) || len(turn.User) > 1500 || len(turn.Assistant) > 1500 {
			t.Fatal("invalid bounded turn")
		}
	}
	current := strings.Repeat("x", 4800)
	if h.prompt(current) != current {
		t.Fatal("current message must not be truncated")
	}
	if value := h.prompt("next"); len(value) > 4800 || !utf8.ValidString(value) {
		t.Fatal("invalid prompt budget")
	}
}
func TestOpenVoiceParticipantPinned(t *testing.T) {
	bots := []Bot{{ID: "a", Status: "active"}, {ID: "b", Status: "active"}}
	if b, ok := selectVoiceParticipant(bots, "b"); !ok || b.ID != "b" {
		t.Fatal("wrong target")
	}
	if _, ok := selectVoiceParticipant(bots, "missing"); ok {
		t.Fatal("explicit missing ID fell back")
	}
	if b, ok := selectVoiceParticipant(bots, ""); !ok || b.ID != "a" {
		t.Fatal("legacy active default broken")
	}
}
func TestOpenVoiceCookieOrigin(t *testing.T) {
	for _, c := range []struct {
		origin, host, forwardHost, forwardProto string
		want                                    bool
	}{
		{"http://127.0.0.1:3100", "127.0.0.1:3100", "", "", true},
		{"http://[::1]:3100", "[::1]:3100", "", "", true},
		{"http://127.0.0.1:3101", "127.0.0.1:3100", "", "", false},
		{"http://agentbot.example.invalid.attacker.invalid", "agentbot.example.invalid", "", "", false},
		{"http://attacker.invalid/agentbot.example.invalid", "agentbot.example.invalid", "", "", false},
		{"", "agentbot.example.invalid", "", "", false},
		{"https://agentbot.example.invalid", "127.0.0.1:3100", "agentbot.example.invalid", "https", true},
		{"http://agentbot.example.invalid", "127.0.0.1:3100", "agentbot.example.invalid", "https", false},
		{"https://agentbot.example.invalid?", "agentbot.example.invalid", "", "https", false},
	} {
		r := httptest.NewRequest("GET", "http://"+c.host+"/api/voice/session", nil)
		r.Header.Set("Origin", c.origin)
		r.Header.Set("X-Forwarded-Host", c.forwardHost)
		r.Header.Set("X-Forwarded-Proto", c.forwardProto)
		if voiceSameOrigin(r) != c.want {
			t.Fatalf("origin validation mismatch for %q", c.origin)
		}
	}
}
