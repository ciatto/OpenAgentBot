package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTrainingDigestRejectsOversizedInsteadOfHashingPrefix(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	for _, tc := range []struct {
		input string
		limit int64
		ok    bool
	}{
		{"abc", 3, true}, {"abc", 4, true}, {"abcd", 3, false},
	} {
		got, err := sha256TrainingArtifact(strings.NewReader(tc.input), tc.limit)
		if tc.ok {
			if err != nil || got != hex.EncodeToString(sum[:]) {
				t.Fatalf("digest mismatch: %v", err)
			}
		} else if err == nil || got != "" {
			t.Fatal("oversized artifact accepted")
		}
	}
	root := t.TempDir()
	path := filepath.Join(root, "fixture")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := sha256File(path)
	if err != nil || got != hex.EncodeToString(sum[:]) {
		t.Fatal("file digest failed")
	}
	for _, path := range []string{root, filepath.Join(root, "missing")} {
		if _, err := sha256File(path); err == nil {
			t.Fatal("invalid artifact accepted")
		}
	}
}

func TestTrainingManifestAtomicWriteDoesNotFollowStaleTempSymlink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "active.json")
	outside := filepath.Join(t.TempDir(), "protected")
	if err := os.WriteFile(outside, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path+".tmp"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := writePrivateAtomic(path, trainingServeManifest{WorkspaceID: "fixture", Port: trainingServePort}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "unchanged" {
		t.Fatal("unrelated file modified")
	}
	got, err := loadTrainingServeManifest(path)
	if err != nil || got.WorkspaceID != "fixture" || got.Port != trainingServePort {
		t.Fatalf("invalid manifest: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatal("temporary file leaked")
	}
}
