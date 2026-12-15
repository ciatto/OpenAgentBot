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
