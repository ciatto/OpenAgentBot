package main

import (
	"strings"
	"testing"
)

func TestNativeVisualSystemPrompt(t *testing.T) {
	prompt := buildBotSystemPrompt(Bot{Name: "QA", Nickname: "qa"}, "", "")
	if !strings.Contains(prompt, "\x60\x60\x60ciatto-ui") || !strings.Contains(prompt, "\"kind\":\"line\"") {
		t.Fatal("missing native visual response contract")
	}
	if !strings.Contains(prompt, "dados fictícios") || !strings.Contains(prompt, "senhas, tokens") {
		t.Fatal("missing visual data handling constraints")
	}
}
