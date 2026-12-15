package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReleaseManifest describes a signed binary update artifact published by Ciatto.
type ReleaseManifest struct {
	Version     string `json:"version"`
	Channel     string `json:"channel"`
	Platform    string `json:"platform"`
	Arch        string `json:"arch"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
	Notes       string `json:"notes,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
}

// UpdateCheckResult summarizes whether an update is newer than CurrentVersion.
type UpdateCheckResult struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	Channel         string `json:"channel"`
	UpdateAvailable bool   `json:"update_available"`
	DownloadURL     string `json:"download_url,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Notes           string `json:"notes,omitempty"`
}

// CompareSemver compares semantic versions a and b (-1 if a<b, 0 if equal, +1 if a>b).
func CompareSemver(a, b string) int {
	pa, preA := parseSemver(a)
	pb, preB := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	if preA == preB {
		return 0
	}
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	return strings.Compare(preA, preB)
}

func parseSemver(raw string) ([3]int, string) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "v"))
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var nums [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		if n > 0 {
			nums[i] = n
		}
	}
	return nums, pre
}

// CheckUpdate evaluates whether manifest represents a newer release than currentVersion.
func CheckUpdate(currentVersion, channel string, manifest ReleaseManifest) UpdateCheckResult {
	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = "stable"
	}
	latest := strings.TrimSpace(manifest.Version)
	if latest == "" {
		latest = currentVersion
	}
	avail := CompareSemver(currentVersion, latest) < 0
	return UpdateCheckResult{
		CurrentVersion:  currentVersion,
		LatestVersion:   latest,
		Channel:         ch,
		UpdateAvailable: avail,
		DownloadURL:     strings.TrimSpace(manifest.DownloadURL),
		SHA256:          strings.ToLower(strings.TrimSpace(manifest.SHA256)),
		Notes:           strings.TrimSpace(manifest.Notes),
	}
}

// VerifySHA256 validates a file's SHA-256 checksum against a hex-encoded expected digest.
func VerifySHA256(path, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if len(expected) != 64 {
		return errors.New("sha256 esperado inválido")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return fmt.Errorf("checksum mismatch: got %s want %s", got, expected)
	}
	return nil
}

// StageAndApply verifies binaryPath against expectedSHA256 and atomically replaces targetPath,
// keeping a .bak backup of any pre-existing target and rolling back if replacement fails.
func StageAndApply(binaryPath, targetPath, expectedSHA256 string) (backupPath string, err error) {
	if strings.TrimSpace(binaryPath) == "" || strings.TrimSpace(targetPath) == "" {
		return "", errors.New("caminhos inválidos para atualização")
	}
	if err := VerifySHA256(binaryPath, expectedSHA256); err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(absTarget)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	tmpStage := absTarget + ".staging"
	if err := copyFile(binaryPath, tmpStage, 0o755); err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmpStage) }()

	if _, statErr := os.Stat(absTarget); statErr == nil {
		backupPath = absTarget + ".bak"
		if err := os.Rename(absTarget, backupPath); err != nil {
			return "", fmt.Errorf("falha ao criar backup: %w", err)
		}
	}

	if err := os.Rename(tmpStage, absTarget); err != nil {
		if backupPath != "" {
			_ = os.Rename(backupPath, absTarget)
		}
		return backupPath, fmt.Errorf("falha ao aplicar atualização (rollback executado): %w", err)
	}
	return backupPath, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
