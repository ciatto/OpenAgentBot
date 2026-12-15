package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Registry discovers locally installed AI CLIs, managed runtimes, and local endpoints.
type Registry struct {
	DataDir string
}

// NewRegistry builds a Registry rooted at dataDir (defaulting to ~/.ciatto-bot).
func NewRegistry(dataDir string) *Registry {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dataDir = filepath.Join(home, ".ciatto-bot")
		} else {
			dataDir = ".ciatto-bot"
		}
	}
	return &Registry{DataDir: dataDir}
}

func isExecutableFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0111 != 0
}

func resolveFirstBinary(envOverride string, candidates []string, pathName string) string {
	if envOverride != "" {
		if v := strings.TrimSpace(os.Getenv(envOverride)); v != "" {
			if isExecutableFile(v) {
				return v
			}
			if found, err := exec.LookPath(v); err == nil {
				return found
			}
		}
	}
	for _, c := range candidates {
		if isExecutableFile(c) {
			return c
		}
	}
	if pathName != "" {
		if found, err := exec.LookPath(pathName); err == nil {
			return found
		}
	}
	return ""
}

// ResolveAgy returns the path to Google Antigravity CLI (`agy`).
func (r *Registry) ResolveAgy() string {
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".gemini", "bin", "agy"),
			filepath.Join(home, ".gemini", "antigravity", "bin", "agy"),
			filepath.Join(home, ".local", "bin", "agy"),
		)
	}
	if r != nil && r.DataDir != "" {
		candidates = append(candidates, filepath.Join(r.DataDir, "runtimes", "antigravity", "bin", "agy"))
	}
	return resolveFirstBinary("CIATTO_AGY_BIN", candidates, "agy")
}

// ResolveClaude returns the path to Anthropic Claude Code CLI (`claude`).
func (r *Registry) ResolveClaude() string {
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, ".bun", "bin", "claude"),
			"/opt/homebrew/bin/claude",
			"/usr/local/bin/claude",
		)
	}
	if r != nil && r.DataDir != "" {
		candidates = append(candidates, filepath.Join(r.DataDir, "runtimes", "claude", "node_modules", ".bin", "claude"))
	}
	return resolveFirstBinary("CIATTO_CLAUDE_BIN", candidates, "claude")
}

// ResolveCodex returns the path to OpenAI Codex CLI (`codex`).
func (r *Registry) ResolveCodex() string {
	home, _ := os.UserHomeDir()
	var candidates []string
	if r != nil && r.DataDir != "" {
		candidates = append(candidates,
			filepath.Join(r.DataDir, "runtimes", "codex", "node_modules", ".bin", "codex"),
			filepath.Join(r.DataDir, "runtimes", "codex", "bin", "codex"),
		)
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".bun", "bin", "codex"),
			filepath.Join(home, ".local", "bin", "codex"),
			filepath.Join(home, ".npm-global", "bin", "codex"),
			"/opt/homebrew/bin/codex",
			"/usr/local/bin/codex",
		)
	}
	return resolveFirstBinary("CIATTO_CODEX_BIN", candidates, "codex")
}

// ResolveCommand resolves an arbitrary custom ACP command name or path.
func (r *Registry) ResolveCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	if strings.HasPrefix(command, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			command = filepath.Join(home, command[2:])
		}
	}
	if filepath.IsAbs(command) {
		if isExecutableFile(command) {
			return command
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		for _, dir := range []string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".gemini", "bin"),
			"/opt/homebrew/bin",
			"/usr/local/bin",
		} {
			candidate := filepath.Join(dir, command)
			if isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	if found, err := exec.LookPath(command); err == nil {
		return found
	}
	return ""
}

func commandVersion(ctx context.Context, bin string, args ...string) string {
	if bin == "" {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}

// InstallManagedCodex installs @openai/codex into <DataDir>/runtimes/codex via bun or npm.
func (r *Registry) InstallManagedCodex(ctx context.Context) (string, string, error) {
	if r == nil || r.DataDir == "" {
		return "", "", errors.New("data dir unavailable")
	}
	dir := filepath.Join(r.DataDir, "runtimes", "codex")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}
	pkgPath := filepath.Join(dir, "package.json")
	if _, err := os.Stat(pkgPath); err != nil {
		_ = os.WriteFile(pkgPath, []byte(`{"name":"ciatto-managed-codex","private":true}`+"\n"), 0644)
	}

	var cmd *exec.Cmd
	if bunPath := r.ResolveCommand("bun"); bunPath != "" {
		cmd = exec.CommandContext(ctx, bunPath, "add", "@openai/codex")
		cmd.Dir = dir
	} else if npmPath := r.ResolveCommand("npm"); npmPath != "" {
		cmd = exec.CommandContext(ctx, npmPath, "install", "--no-audit", "--no-fund", "@openai/codex")
		cmd.Dir = dir
	} else {
		return "", "", errors.New("neither bun nor npm was found to install @openai/codex")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("codex install failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	bin := r.ResolveCodex()
	if bin == "" {
		return "", "", errors.New("codex package installed, but codex binary was not resolved")
	}
	ver := commandVersion(ctx, bin, "--version")
	return bin, ver, nil
}

// ProbeLocalEndpoints checks Ollama (11434) and LM Studio (1234) on loopback.
func ProbeLocalEndpoints(ctx context.Context) []ProviderDetection {
	endpoints := []struct {
		name string
		url  string
	}{
		{name: "Ollama (Local)", url: "http://127.0.0.1:11434/v1"},
		{name: "LM Studio (Local)", url: "http://127.0.0.1:1234/v1"},
	}
	client := &http.Client{Timeout: 800 * time.Millisecond}
	var out []ProviderDetection
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.url+"/models", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var wire struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&wire)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		models := make([]ModelOption, 0, len(wire.Data))
		for _, m := range wire.Data {
			if strings.TrimSpace(m.ID) != "" {
				models = append(models, ModelOption{
					ID:         m.ID,
					Name:       m.ID,
					ProviderID: ProviderOpenAICompat,
					Group:      ep.name,
				})
			}
		}
		out = append(out, ProviderDetection{
			ProviderID: ProviderOpenAICompat,
			Name:       ep.name,
			Installed:  true,
			Endpoint:   ep.url,
			LoggedIn:   true,
			AuthDetail: fmt.Sprintf("%d modelos locais detectados", len(models)),
			Models:     models,
		})
	}
	return out
}

// KnownAcpCatalog returns optional external ACP CLIs present on the machine.
func (r *Registry) DetectKnownACPAgents(ctx context.Context) []ProviderDetection {
	known := []struct {
		id   string
		name string
		cmd  string
	}{
		{"opencode", "OpenCode", "opencode"},
		{"grok", "Grok CLI", "grok"},
		{"cursor", "Cursor CLI", "cursor-agent"},
		{"cline", "Cline CLI", "cline"},
		{"kimi", "Kimi Code CLI", "kimi"},
		{"devin", "Devin CLI", "devin"},
		{"copilot", "GitHub Copilot CLI", "copilot"},
		{"mistral", "Mistral Vibe", "vibe"},
		{"hermes", "Hermes Agent", "hermes"},
	}
	var out []ProviderDetection
	for _, k := range known {
		bin := r.ResolveCommand(k.cmd)
		if bin == "" {
			continue
		}
		out = append(out, ProviderDetection{
			ProviderID: ProviderCustomACP,
			Name:       k.name,
			Installed:  true,
			BinaryPath: bin,
			Version:    commandVersion(ctx, bin, "--version"),
			Notes:      k.id,
		})
	}
	return out
}
