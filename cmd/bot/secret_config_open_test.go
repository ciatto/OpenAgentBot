package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenSecretConfig(t *testing.T) {
	const key = "AGENTBOT_TEST_CONFIG"
	dir := t.TempDir()
	private := filepath.Join(dir, "private")
	public := filepath.Join(dir, "public")
	empty := filepath.Join(dir, "empty")
	oversized := filepath.Join(dir, "oversized")
	multiline := filepath.Join(dir, "multiline")
	link := filepath.Join(dir, "link")
	for _, file := range []struct {
		path, value string
		mode        os.FileMode
	}{
		{private, "synthetic-value\n", 0600},
		{public, "synthetic-value", 0644},
		{empty, "", 0600},
		{oversized, strings.Repeat("x", maxSecretConfigBytes+1), 0600},
		{multiline, "first\nsecond", 0600},
	} {
		if err := os.WriteFile(file.path, []byte(file.value), file.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file.path, file.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, direct, file, want string
		reject                   bool
	}{
		{"unset", "", "", "", false},
		{"environment", "synthetic-value", "", "synthetic-value", false},
		{"private_file", "", private, "synthetic-value", false},
		{"conflict", "synthetic-value", private, "", true},
		{"public_file", "", public, "", true},
		{"symlink", "", link, "", true},
		{"directory", "", dir, "", true},
		{"empty", "", empty, "", true},
		{"too_large", "", oversized, "", true},
		{"multiline", "", multiline, "", true},
		{"missing", "", filepath.Join(dir, "missing"), "", true},
		{"invalid_environment", "first\nsecond", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(key, tc.direct)
			t.Setenv(key+"_FILE", tc.file)
			got, err := secretValue(key)
			if (err != nil) != tc.reject || got != tc.want {
				t.Fatalf("unexpected configuration result: error=%v", err != nil)
			}
			if err != nil && (strings.Contains(err.Error(), "synthetic-value") || strings.Contains(err.Error(), dir)) {
				t.Fatal("error exposed private material")
			}
		})
	}
}

func TestAgentBotEnv(t *testing.T) {
	for _, suffix := range []string{"MODE", "CLIENT_ID", "REDIRECT_URL", "DATA_DIR", "WORKER_CONCURRENCY"} {
		t.Run(suffix, func(t *testing.T) {
			oldKey, newKey := "CIATTO_BOT_"+suffix, "AGENTBOT_"+suffix
			t.Setenv(oldKey, "")
			t.Setenv(newKey, "")
			if got := agentBotEnv(oldKey); got != "" {
				t.Fatal("unset value must remain unset")
			}
			t.Setenv(oldKey, "legacy")
			if got := agentBotEnv(oldKey); got != "legacy" {
				t.Fatal("legacy fallback not preserved")
			}
			t.Setenv(newKey, " canonical ")
			if got := agentBotEnv(oldKey); got != "canonical" {
				t.Fatal("canonical value must take precedence")
			}
		})
	}
}

func TestAgentBotSecretAliases(t *testing.T) {
	for _, suffix := range []string{"ENCRYPTION_KEY", "CLIENT_SECRET", "AI_CLIENT_SECRET", "METRICS_TOKEN"} {
		t.Run(suffix, func(t *testing.T) {
			legacy, canonical := "CIATTO_BOT_"+suffix, "AGENTBOT_"+suffix
			private := filepath.Join(t.TempDir(), "private")
			if err := os.WriteFile(private, []byte("synthetic-value"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name, oldValue, oldFile, newValue, newFile, want string
				reject                                           bool
			}{
				{"unset", "", "", "", "", "", false},
				{"legacy_direct", "synthetic-value", "", "", "", "synthetic-value", false},
				{"legacy_file", "", private, "", "", "synthetic-value", false},
				{"canonical_direct", "", "", "synthetic-value", "", "synthetic-value", false},
				{"canonical_file", "", "", "", private, "synthetic-value", false},
				{"mixed_direct", "synthetic-value", "", "synthetic-value", "", "", true},
				{"mixed_file", "", private, "synthetic-value", "", "", true},
				{"canonical_conflict", "", "", "synthetic-value", private, "", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Setenv(legacy, tc.oldValue)
					t.Setenv(legacy+"_FILE", tc.oldFile)
					t.Setenv(canonical, tc.newValue)
					t.Setenv(canonical+"_FILE", tc.newFile)
					got, err := secretValue(legacy)
					if (err != nil) != tc.reject || got != tc.want {
						t.Fatalf("unexpected result: error=%v", err != nil)
					}
					if err != nil && (strings.Contains(err.Error(), "synthetic-value") || strings.Contains(err.Error(), private)) {
						t.Fatal("error exposed private material")
					}
				})
			}
		})
	}
}
