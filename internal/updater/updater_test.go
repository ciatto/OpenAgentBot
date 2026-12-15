package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareSemverAndCheckUpdate(t *testing.T) {
	if CompareSemver("3.0.0", "3.1.0") >= 0 {
		t.Fatalf("expected 3.0.0 < 3.1.0")
	}
	if CompareSemver("v3.1.0", "3.1.0") != 0 {
		t.Fatalf("expected v3.1.0 == 3.1.0")
	}
	if CompareSemver("3.1.0-beta.1", "3.1.0") >= 0 {
		t.Fatalf("expected prerelease < release")
	}
	res := CheckUpdate("3.0.0", "stable", ReleaseManifest{
		Version:     "3.0.2",
		DownloadURL: "https://downloads.ciatto.app/ciatto-3.0.2",
		SHA256:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Notes:       "Security & speed fixes",
	})
	if !res.UpdateAvailable || res.LatestVersion != "3.0.2" {
		t.Fatalf("unexpected update result: %+v", res)
	}
}

func TestStageAndApplyChecksumAndRollback(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ciatto-bot")
	if err := os.WriteFile(target, []byte("old-binary-v3.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "candidate")
	newPayload := []byte("new-binary-v3.1.0")
	if err := os.WriteFile(candidate, newPayload, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(newPayload)
	sumHex := hex.EncodeToString(sum[:])

	// Bad checksum must reject without touching target
	if _, err := StageAndApply(candidate, target, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatalf("expected checksum mismatch error")
	}
	gotOld, _ := os.ReadFile(target)
	if string(gotOld) != "old-binary-v3.0.0" {
		t.Fatalf("target modified on bad checksum: %q", string(gotOld))
	}

	// Valid checksum replaces atomically and writes .bak
	backup, err := StageAndApply(candidate, target, sumHex)
	if err != nil {
		t.Fatalf("StageAndApply failed: %v", err)
	}
	if backup == "" {
		t.Fatalf("expected backup path")
	}
	gotNew, _ := os.ReadFile(target)
	if string(gotNew) != "new-binary-v3.1.0" {
		t.Fatalf("expected new payload, got %q", string(gotNew))
	}
	gotBak, _ := os.ReadFile(backup)
	if string(gotBak) != "old-binary-v3.0.0" {
		t.Fatalf("expected backup payload, got %q", string(gotBak))
	}
}
