package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrainingManifestRejectsUnsafeFixtureFiles(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		mode       os.FileMode
	}{
		{"malformed", "{", 0600},
		{"truncated", "{\"workspace_id\":", 0600},
		{"public", "{}", 0644},
		{"oversized", strings.Repeat(" ", (16<<10)+1), 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "manifest.json")
			if err := os.WriteFile(path, []byte(tc.body), tc.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			if _, err := loadTrainingServeManifest(path); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
	root := t.TempDir()
	for _, path := range []string{root, filepath.Join(root, "missing")} {
		if _, err := loadTrainingServeManifest(path); err == nil {
			t.Fatal("invalid manifest path accepted")
		}
	}
	target := filepath.Join(root, "valid")
	if err := writePrivateAtomic(target, trainingServeManifest{WorkspaceID: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTrainingServeManifest(filepath.Join(root, "link")); err == nil {
		t.Fatal("manifest symlink accepted")
	}
}

func TestTrainingManifestWriteFailureLeavesPriorState(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "manifest.json")
	want := trainingServeManifest{WorkspaceID: "fixture"}
	if err := writePrivateAtomic(path, want); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateAtomic(path, make(chan int)); err == nil {
		t.Fatal("unserializable manifest accepted")
	}
	got, err := loadTrainingServeManifest(path)
	if err != nil || got != want {
		t.Fatal("failed write replaced prior state")
	}
	if err := writePrivateAtomic(filepath.Join(path, "child"), want); err == nil {
		t.Fatal("invalid parent accepted")
	}
	if err := writePrivateAtomic(root, want); err == nil {
		t.Fatal("directory replaced")
	}
}
