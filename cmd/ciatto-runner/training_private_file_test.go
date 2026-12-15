package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateTrainingReadExactLimitAndScope(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "private")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readPrivateTrainingFile(file, 7)
	if err != nil || string(got) != "fixture" {
		t.Fatal("valid private payload rejected")
	}
	if _, err := readPrivateTrainingFile(file, 6); err == nil {
		t.Fatal("oversized payload accepted")
	}
	if _, err := readPrivateTrainingFile(file, -1); err == nil {
		t.Fatal("invalid limit accepted")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivateTrainingFile(file, 7); err == nil {
		t.Fatal("nonprivate file accepted")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivateTrainingFile(link, 7); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := readPrivateTrainingFile(root, 7); err == nil {
		t.Fatal("directory accepted")
	}
	if _, err := readPrivateTrainingFile(filepath.Join(root, "missing"), 7); !os.IsNotExist(err) {
		t.Fatal("missing file identity lost")
	}
}
