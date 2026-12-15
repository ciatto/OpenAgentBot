package main

import "testing"

func TestOpenRunnerOrigin(t *testing.T) {
	for _, url := range []string{"https://agentbot.example.invalid", "http://127.0.0.1:3100", "http://[::1]:3100"} {
		if !validRunnerOrigin(url) {
			t.Errorf("explicit origin rejected: %s", url)
		}
	}
	for _, url := range []string{"", "http://example.invalid", "https://user@example.invalid", "https://example.invalid/path", "https://example.invalid?", "https://example.invalid#fragment"} {
		if validRunnerOrigin(url) {
			t.Errorf("unsafe origin accepted: %s", url)
		}
	}
}
