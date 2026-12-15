package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type RuntimeExecFunc func(ctx context.Context, dir, bin string, args ...string) ([]byte, error)

type ProviderDiagnostics struct {
	ProviderID               string           `json:"provider_id"`
	Name                     string           `json:"name"`
	Installed                bool             `json:"installed"`
	Managed                  bool             `json:"managed"`
	BinaryPath               string           `json:"binary_path,omitempty"`
	ActiveVersion            string           `json:"active_version,omitempty"`
	InstalledVersions        []string         `json:"installed_versions"`
	LatestVersion            string           `json:"latest_version,omitempty"`
	UpdateAvailable          bool             `json:"update_available"`
	LoggedIn                 bool             `json:"logged_in"`
	AuthValid                bool             `json:"auth_valid"`
	AuthDetail               string           `json:"auth_detail,omitempty"`
	SessionRecoverySupported bool             `json:"session_recovery_supported"`
	RateLimits               *RateLimitStatus `json:"rate_limits,omitempty"`
	LatencyMs                int64            `json:"latency_ms"`
	Warnings                 []string         `json:"warnings,omitempty"`
	ProviderSettings         map[string]any   `json:"provider_settings,omitempty"`
	CheckedAt                time.Time        `json:"checked_at"`
}

// RuntimeManager manages isolated CLI versions under <DataDir>/runtimes/<provider>/<version>/
// with a `current` symlink/marker so global host binaries are never modified.
type RuntimeManager struct {
	dataDir string
	reg     *Registry
	execFn  RuntimeExecFunc
}

func NewRuntimeManager(dataDir string) *RuntimeManager {
	reg := NewRegistry(dataDir)
	return &RuntimeManager{
		dataDir: reg.DataDir,
		reg:     reg,
		execFn: func(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			return cmd.CombinedOutput()
		},
	}
}

func NewRuntimeManagerWithExec(dataDir string, fn RuntimeExecFunc) *RuntimeManager {
	rm := NewRuntimeManager(dataDir)
	if fn != nil {
		rm.execFn = fn
	}
	return rm
}

func (rm *RuntimeManager) providerRoot(providerID string) string {
	return filepath.Join(rm.dataDir, "runtimes", providerID)
}

func (rm *RuntimeManager) ActiveVersion(providerID string) string {
	root := rm.providerRoot(providerID)
	curLink := filepath.Join(root, "current")
	if target, err := os.Readlink(curLink); err == nil {
		return filepath.Base(target)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "current_version")); err == nil {
		return strings.TrimSpace(string(raw))
	}
	return ""
}

func (rm *RuntimeManager) ListInstalledVersions(providerID string) []string {
	root := rm.providerRoot(providerID)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == "current" || strings.HasPrefix(name, ".") {
			continue
		}
		out = append(out, name)
	}
	return out
}

func (rm *RuntimeManager) ResolveManagedBinary(providerID string) string {
	spec, ok := LookupAdapter(providerID)
	if !ok {
		return ""
	}
	cur := filepath.Join(rm.providerRoot(providerID), "current")
	for _, b := range spec.BinaryNames {
		for _, candidate := range []string{
			filepath.Join(cur, "bin", b),
			filepath.Join(cur, "node_modules", ".bin", b),
			filepath.Join(cur, b),
		} {
			if isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	return ""
}

func (rm *RuntimeManager) ResolveAnyBinary(providerID string) string {
	if managed := rm.ResolveManagedBinary(providerID); managed != "" {
		return managed
	}
	if spec, ok := LookupAdapter(providerID); ok {
		for _, b := range spec.BinaryNames {
			if found := rm.reg.ResolveCommand(b); found != "" {
				return found
			}
		}
	}
	switch providerID {
	case ProviderCodex:
		return rm.reg.ResolveCodex()
	case ProviderClaude:
		return rm.reg.ResolveClaude()
	case ProviderAntigravity:
		return rm.reg.ResolveAgy()
	}
	return ""
}

// InstallVersion downloads and activates package@version strictly inside <DataDir>/runtimes/<provider>/<version>/.
func (rm *RuntimeManager) InstallVersion(ctx context.Context, providerID, version string) (string, string, error) {
	spec, ok := LookupAdapter(providerID)
	if !ok {
		return "", "", fmt.Errorf("provedor desconhecido para instalação gerenciada: %s", providerID)
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = spec.DefaultVersion
	}
	if strings.ContainsAny(version, `/\ ;|&$`) {
		return "", "", errors.New("versão inválida")
	}

	verDir := filepath.Join(rm.providerRoot(providerID), version)
	if err := os.MkdirAll(verDir, 0755); err != nil {
		return "", "", err
	}
	pkgJSON := filepath.Join(verDir, "package.json")
	if _, err := os.Stat(pkgJSON); err != nil {
		_ = os.WriteFile(pkgJSON, []byte(`{"name":"ciatto-managed-runtime","private":true}`+"\n"), 0644)
	}

	pkgArg := spec.PackageName
	if version != "latest" {
		pkgArg = spec.PackageName + "@" + version
	}

	if bunBin := rm.reg.ResolveCommand("bun"); bunBin != "" {
		if out, err := rm.execFn(ctx, verDir, bunBin, "add", pkgArg); err != nil {
			return "", "", fmt.Errorf("instalação gerenciada (%s) falhou: %w: %s", pkgArg, err, strings.TrimSpace(string(out)))
		}
	} else if npmBin := rm.reg.ResolveCommand("npm"); npmBin != "" {
		if out, err := rm.execFn(ctx, verDir, npmBin, "install", "--no-audit", "--no-fund", pkgArg); err != nil {
			return "", "", fmt.Errorf("instalação gerenciada (%s) falhou: %w: %s", pkgArg, err, strings.TrimSpace(string(out)))
		}
	} else {
		// Allow injectable test execFn even when bun/npm aren't on minimal PATH.
		if _, err := rm.execFn(ctx, verDir, "install", pkgArg); err != nil {
			return "", "", fmt.Errorf("nenhum gerenciador bun/npm disponível: %w", err)
		}
	}

	if err := rm.SwitchVersion(providerID, version); err != nil {
		return "", "", err
	}
	return version, rm.ResolveManagedBinary(providerID), nil
}

// SwitchVersion atomically repoints `current` symlink to a previously installed isolated version.
func (rm *RuntimeManager) SwitchVersion(providerID, version string) error {
	version = strings.TrimSpace(version)
	if version == "" || strings.ContainsAny(version, `/\ ;|&$`) {
		return errors.New("versão inválida")
	}
	root := rm.providerRoot(providerID)
	target := filepath.Join(root, version)
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return fmt.Errorf("versão gerenciada %q não instalada para %s", version, providerID)
	}
	cur := filepath.Join(root, "current")
	_ = os.Remove(cur)
	if err := os.Symlink(target, cur); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(root, "current_version"), []byte(version+"\n"), 0644)
	return nil
}

func (rm *RuntimeManager) CheckUpdate(providerID string) (active string, latest string, updateAvailable bool) {
	spec, ok := LookupAdapter(providerID)
	if !ok {
		return "", "", false
	}
	active = rm.ActiveVersion(providerID)
	latest = spec.LatestVersion
	if active != "" && latest != "" && active != latest {
		updateAvailable = true
	}
	return active, latest, updateAvailable
}

func (rm *RuntimeManager) DiagnoseProvider(ctx context.Context, drv Driver, acct AccountConfig, settings map[string]any) ProviderDiagnostics {
	start := time.Now()
	spec, ok := LookupAdapter(acct.ProviderID)
	name := acct.ProviderID
	if ok {
		name = spec.Name
	}
	bin := rm.ResolveAnyBinary(acct.ProviderID)
	managedBin := rm.ResolveManagedBinary(acct.ProviderID)
	activeVer, latestVer, upd := rm.CheckUpdate(acct.ProviderID)
	diag := ProviderDiagnostics{
		ProviderID:               acct.ProviderID,
		Name:                     name,
		Installed:                bin != "",
		Managed:                  managedBin != "",
		BinaryPath:               bin,
		ActiveVersion:            activeVer,
		InstalledVersions:        rm.ListInstalledVersions(acct.ProviderID),
		LatestVersion:            latestVer,
		UpdateAvailable:          upd,
		SessionRecoverySupported: ok && spec.SupportsRecovery,
		ProviderSettings:         settings,
		CheckedAt:                time.Now().UTC(),
	}
	if bin != "" && diag.ActiveVersion == "" {
		diag.ActiveVersion = commandVersion(ctx, bin, "--version")
	}
	if drv != nil {
		st, err := drv.AccountStatus(ctx, acct)
		diag.LoggedIn = st.LoggedIn
		diag.AuthValid = err == nil && st.LoggedIn
		diag.RateLimits = st.RateLimits
		if err != nil {
			diag.Warnings = append(diag.Warnings, err.Error())
		} else if st.Error != "" {
			diag.Warnings = append(diag.Warnings, st.Error)
		}
		if st.NeedsSignIn {
			diag.Warnings = append(diag.Warnings, "Autenticação pendente. Execute: "+spec.LoginCommand)
		}
	}
	for _, envName := range spec.AuthEnvVars {
		if os.Getenv(envName) != "" || acct.APIKey != "" {
			diag.AuthValid = true
			diag.LoggedIn = true
			diag.AuthDetail = "Credencial configurada"
			break
		}
	}
	if !diag.Installed {
		diag.Warnings = append(diag.Warnings, "CLI não instalada localmente. Use Instalação Gerenciada Isolada.")
	}
	diag.LatencyMs = time.Since(start).Milliseconds()
	return diag
}
