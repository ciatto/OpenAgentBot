package marketplace

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	MaxZipUploadBytes       = 25 << 20
	MaxZipEntries           = 200
	MaxZipUncompressedBytes = 32 << 20
)

type GrokBotImportResult struct {
	Name             string      `json:"name"`
	Nickname         string      `json:"nickname"`
	Role             string      `json:"role"`
	Instructions     string      `json:"instructions"`
	Memory           string      `json:"memory"`
	Capabilities     []string    `json:"capabilities"`
	Responsibilities []string    `json:"responsibilities"`
	Personality      []string    `json:"personality"`
	ModelID          string      `json:"model_id,omitempty"`
	Skills           []SkillSpec `json:"skills"`
	Warnings         []string    `json:"warnings,omitempty"`
}

type InstanceBundle struct {
	FormatVersion   string           `json:"format_version"`
	ExportedAt      time.Time        `json:"exported_at"`
	SourceWorkspace string           `json:"source_workspace"`
	IncludeHistory  bool             `json:"include_history"`
	Bots            []map[string]any `json:"bots,omitempty"`
	Groups          []map[string]any `json:"groups,omitempty"`
	Skills          []map[string]any `json:"skills,omitempty"`
	Workflows       []map[string]any `json:"workflows,omitempty"`
	CRMContacts     []map[string]any `json:"crm_contacts,omitempty"`
	Settings        map[string]any   `json:"settings,omitempty"`
	Messages        []map[string]any `json:"messages,omitempty"`
	PluginsMetadata []map[string]any `json:"plugins_metadata,omitempty"`
}

type bundleManifest struct {
	FormatVersion string    `json:"format_version"`
	ExportedAt    time.Time `json:"exported_at"`
	BundleSHA256  string    `json:"bundle_sha256"`
	SecretPolicy  string    `json:"secret_policy"`
}

func sanitizeZipPath(name string) (string, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(name)))
	if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("caminho ZIP inválido ou inseguro: %s", name)
	}
	return cleaned, nil
}

func readZipEntriesSafe(data []byte) (map[string][]byte, error) {
	if len(data) == 0 || len(data) > MaxZipUploadBytes {
		return nil, errors.New("arquivo ZIP vazio ou excede limite de 25MB")
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("ZIP inválido: %w", err)
	}
	if len(r.File) > MaxZipEntries {
		return nil, fmt.Errorf("ZIP excede máximo de %d arquivos", MaxZipEntries)
	}
	files := make(map[string][]byte, len(r.File))
	var totalBytes int64
	for _, f := range r.File {
		if f.Mode()&^0777 != 0 && !f.FileInfo().IsDir() && !f.Mode().IsRegular() {
			return nil, fmt.Errorf("entrada ZIP com modo não permitido (ex: symlink): %s", f.Name)
		}
		cleanName, err := sanitizeZipPath(f.Name)
		if err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(rc, MaxZipUncompressedBytes-totalBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		totalBytes += int64(len(content))
		if totalBytes > MaxZipUncompressedBytes {
			return nil, errors.New("conteúdo descompactado do ZIP excede 32MB")
		}
		files[cleanName] = content
	}
	return files, nil
}

func stripTopLevelFolderIfCommon(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for k, v := range files {
		out[k] = v
	}
	if _, hasAgent := out["agent.json"]; hasAgent {
		return out
	}
	if _, hasBot := out["bot.yaml"]; hasBot {
		return out
	}
	var prefix string
	common := true
	for k := range out {
		parts := strings.SplitN(k, "/", 2)
		if len(parts) < 2 {
			common = false
			break
		}
		if prefix == "" {
			prefix = parts[0] + "/"
		} else if !strings.HasPrefix(k, prefix) {
			common = false
			break
		}
	}
	if common && prefix != "" {
		stripped := make(map[string][]byte, len(out))
		for k, v := range out {
			stripped[strings.TrimPrefix(k, prefix)] = v
		}
		return stripped
	}
	return out
}

func ParseSkillMD(raw string, fallbackName string) (SkillSpec, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		if norm == "" || fallbackName == "" {
			return SkillSpec{}, false
		}
		return SkillSpec{Name: sanitizeSlug(fallbackName), Description: "Skill importada via bundle", Procedure: norm}, true
	}
	rest := strings.TrimPrefix(norm, "---\n")
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		return SkillSpec{}, false
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if yaml.Unmarshal([]byte(rest[:end]), &fm) != nil {
		return SkillSpec{}, false
	}
	body := strings.TrimSpace(rest[end+5:])
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = sanitizeSlug(fallbackName)
	}
	if name == "" || body == "" {
		return SkillSpec{}, false
	}
	desc := strings.TrimSpace(fm.Description)
	if desc == "" {
		desc = "Skill importada de pacote Grok Bot"
	}
	return SkillSpec{Name: sanitizeSlug(name), Description: desc, Procedure: body, Version: "1.0.0"}, true
}

func sanitizeSlug(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	var b strings.Builder
	lastDash := false
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// ParseGrokBotZip extracts a Grok Bot / OpenBot portable agent ZIP into a Ciatto Bot configuration + skills.
func ParseGrokBotZip(data []byte) (GrokBotImportResult, error) {
	rawFiles, err := readZipEntriesSafe(data)
	if err != nil {
		return GrokBotImportResult{}, err
	}
	files := stripTopLevelFolderIfCommon(rawFiles)
	var out GrokBotImportResult

	var cfg struct {
		Name             string   `json:"name" yaml:"name"`
		Nickname         string   `json:"nickname" yaml:"nickname"`
		Handle           string   `json:"handle" yaml:"handle"`
		Role             string   `json:"role" yaml:"role"`
		Instructions     string   `json:"instructions" yaml:"instructions"`
		SystemPrompt     string   `json:"system_prompt" yaml:"system_prompt"`
		Memory           string   `json:"memory" yaml:"memory"`
		Capabilities     []string `json:"capabilities" yaml:"capabilities"`
		Responsibilities []string `json:"responsibilities" yaml:"responsibilities"`
		Personality      []string `json:"personality" yaml:"personality"`
		Model            string   `json:"model" yaml:"model"`
	}

	for _, name := range []string{"agent.json", "bot.json", "manifest.json"} {
		if raw, ok := files[name]; ok {
			_ = json.Unmarshal(raw, &cfg)
			break
		}
	}
	if cfg.Name == "" {
		for _, name := range []string{"agent.yaml", "bot.yaml", "agent.yml"} {
			if raw, ok := files[name]; ok {
				_ = yaml.Unmarshal(raw, &cfg)
				break
			}
		}
	}

	out.Name = strings.TrimSpace(cfg.Name)
	out.Nickname = strings.TrimSpace(cfg.Nickname)
	if out.Nickname == "" {
		out.Nickname = strings.TrimSpace(cfg.Handle)
	}
	out.Role = strings.TrimSpace(cfg.Role)
	out.Instructions = strings.TrimSpace(cfg.Instructions)
	if out.Instructions == "" {
		out.Instructions = strings.TrimSpace(cfg.SystemPrompt)
	}
	out.Memory = strings.TrimSpace(cfg.Memory)
	out.Capabilities = cfg.Capabilities
	out.Responsibilities = cfg.Responsibilities
	out.Personality = cfg.Personality
	out.ModelID = strings.TrimSpace(cfg.Model)

	for _, mdName := range []string{"instructions.md", "INSTRUCTIONS.md", "SOUL.md", "AGENTS.md", "prompt.md"} {
		if raw, ok := files[mdName]; ok && strings.TrimSpace(string(raw)) != "" {
			if out.Instructions == "" {
				out.Instructions = strings.TrimSpace(string(raw))
			} else {
				out.Instructions += "\n\n" + strings.TrimSpace(string(raw))
			}
		}
	}
	for _, memName := range []string{"memory.md", "MEMORY.md"} {
		if raw, ok := files[memName]; ok && out.Memory == "" {
			out.Memory = strings.TrimSpace(string(raw))
		}
	}

	for path, raw := range files {
		if strings.HasPrefix(path, "skills/") && strings.HasSuffix(strings.ToLower(path), ".md") {
			base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			if strings.EqualFold(base, "SKILL") {
				base = filepath.Base(filepath.Dir(path))
			}
			if sk, ok := ParseSkillMD(string(raw), base); ok {
				out.Skills = append(out.Skills, sk)
			} else {
				out.Warnings = append(out.Warnings, "skill ignorada por formato inválido: "+path)
			}
		}
	}

	if out.Name == "" {
		return GrokBotImportResult{}, errors.New("pacote Grok Bot inválido: agent.json/bot.yaml ou nome ausente")
	}
	if out.Nickname == "" {
		out.Nickname = strings.ReplaceAll(sanitizeSlug(out.Name), "-", "_")
	}
	return out, nil
}

func ExportInstanceZip(bundle InstanceBundle) ([]byte, error) {
	if bundle.FormatVersion == "" {
		bundle.FormatVersion = "ciatto-instance/v3"
	}
	if bundle.ExportedAt.IsZero() {
		bundle.ExportedAt = time.Now().UTC()
	}
	bundleBytes, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(bundleBytes)
	manifestBytes, err := json.MarshalIndent(bundleManifest{
		FormatVersion: bundle.FormatVersion,
		ExportedAt:    bundle.ExportedAt,
		BundleSHA256:  hex.EncodeToString(sum[:]),
		SecretPolicy:  "redacted",
	}, "", "  ")
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"manifest.json", manifestBytes},
		{"bundle.json", bundleBytes},
		{"README.txt", []byte("Ciatto Bot Portable Instance Export (secrets redacted by policy).\n")},
	} {
		fw, err := zw.Create(entry.name)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(entry.data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func ImportInstanceZip(data []byte) (InstanceBundle, error) {
	files, err := readZipEntriesSafe(data)
	if err != nil {
		return InstanceBundle{}, err
	}
	manifestRaw, okManifest := files["manifest.json"]
	bundleRaw, okBundle := files["bundle.json"]
	if !okManifest || !okBundle {
		return InstanceBundle{}, errors.New("arquivo de instância inválido: manifest.json ou bundle.json ausente")
	}
	var man bundleManifest
	if err := json.Unmarshal(manifestRaw, &man); err != nil {
		return InstanceBundle{}, errors.New("manifest.json inválido")
	}
	sum := sha256.Sum256(bundleRaw)
	if hex.EncodeToString(sum[:]) != man.BundleSHA256 {
		return InstanceBundle{}, errors.New("verificação de integridade SHA-256 da instância falhou")
	}
	var bundle InstanceBundle
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		return InstanceBundle{}, errors.New("bundle.json inválido")
	}
	return bundle, nil
}
