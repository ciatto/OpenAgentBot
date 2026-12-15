package providers

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const sessionReloadNote = "[Nota do sistema: apenas a sessão local do provedor foi reaberta após inatividade; nenhum servidor reiniciou e suas tarefas e colegas continuam ativos normalmente.]\n\n"

func antigravityGeminiHome(reg *Registry, acct AccountConfig) string {
	if strings.TrimSpace(acct.StateDir) != "" {
		return acct.StateDir
	}
	if acct.ID == "" || acct.ID == "default" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".gemini")
		}
	}
	return filepath.Join(reg.DataDir, "accounts", "antigravity", acct.ID)
}

func antigravityBuildSpawn(reg *Registry, acct AccountConfig, autonomyMode string) (string, []string, []string, error) {
	bin := reg.ResolveAgy()
	if bin == "" {
		return "", nil, nil, errors.New("antigravity CLI (agy) not installed")
	}
	geminiDir := antigravityGeminiHome(reg, acct)
	appDataDir := "antigravity-acp"
	if err := os.MkdirAll(filepath.Join(geminiDir, appDataDir), 0700); err != nil {
		return "", nil, nil, err
	}

	args := []string{
		"acp",
		"--gemini-dir=" + geminiDir,
		"--app-data-dir=" + appDataDir,
	}
	if autonomyMode != AutonomyEnterprise {
		args = append(args, "--dangerously-skip-permissions")
	}

	env := os.Environ()
	if acct.APIKey != "" {
		settingsPath := filepath.Join(geminiDir, appDataDir, "settings.json")
		_ = os.WriteFile(settingsPath, []byte(`{"modelProvider":"gemini"}`+"\n"), 0600)
		env = setEnvVar(env, "GEMINI_API_KEY", acct.APIKey)
	} else {
		// Isolate extra accounts (id != default) from macOS Keychain collision using
		// WSL_DISTRO_NAME=CiattoBot, while keeping default account reusing the user's
		// existing macOS Keychain login unless a file token already exists.
		tokenFile := filepath.Join(geminiDir, appDataDir, "antigravity-oauth-token")
		_, hasTokenFile := os.Stat(tokenFile)
		if runtime.GOOS != "darwin" || acct.ID != "default" || hasTokenFile == nil {
			env = setEnvVar(env, "WSL_DISTRO_NAME", "CiattoBot")
		}
	}
	for k, v := range acct.Env {
		env = setEnvVar(env, k, v)
	}
	return bin, args, env, nil
}

func parseAgyModelsOutput(raw string) []ModelOption {
	var out []ModelOption
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "Available") || strings.EqualFold(line, "Fetching available models...") || strings.HasPrefix(strings.ToLower(line), "fetching available models") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "ID") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) < 2 {
			fields := strings.Fields(line)
			if len(fields) >= 2 && !strings.HasPrefix(fields[0], "#") {
				parts = []string{fields[0], strings.Join(fields[1:], " ")}
			}
		}
		if len(parts) < 1 || strings.TrimSpace(parts[0]) == "" {
			continue
		}
		id := strings.TrimSpace(parts[0])
		name := id
		if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
			name = strings.TrimSpace(parts[1])
		}
		if strings.Contains(strings.ToLower(id), " ") {
			continue
		}
		out = append(out, ModelOption{
			ID:         id,
			Name:       name,
			ProviderID: ProviderAntigravity,
		})
	}
	return out
}

func listAntigravityModels(ctx context.Context, reg *Registry, acct AccountConfig) ([]ModelOption, error) {
	bin := reg.ResolveAgy()
	if bin == "" {
		return nil, errors.New("agy CLI not installed")
	}
	geminiDir := antigravityGeminiHome(reg, acct)
	cmd := exec.CommandContext(ctx, bin, "models")
	env := os.Environ()
	if acct.APIKey != "" {
		env = setEnvVar(env, "GEMINI_API_KEY", acct.APIKey)
	}
	tokenFile := filepath.Join(geminiDir, "antigravity-acp", "antigravity-oauth-token")
	if _, err := os.Stat(tokenFile); err == nil || acct.ID != "default" {
		env = setEnvVar(env, "WSL_DISTRO_NAME", "CiattoBot")
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	models := parseAgyModelsOutput(string(out))
	if len(models) == 0 && err != nil {
		return nil, fmt.Errorf("agy models: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return models, nil
}

func isAntigravityQuotaText(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "usage limit reached") ||
		strings.Contains(lower, "quota exceeded") ||
		strings.Contains(lower, "rate limit exceeded")
}

func createBrowserURLShim() (shimDir string, urlFile string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "ciatto-agy-shim-*")
	if err != nil {
		return "", "", nil, err
	}
	urlFile = filepath.Join(dir, "oauth_url.txt")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$1\" >> %q\nexit 0\n", urlFile)
	for _, name := range []string{"open", "xdg-open"} {
		p := filepath.Join(dir, name)
		if wErr := os.WriteFile(p, []byte(script), 0700); wErr != nil {
			_ = os.RemoveAll(dir)
			return "", "", nil, wErr
		}
	}
	return dir, urlFile, func() { _ = os.RemoveAll(dir) }, nil
}
