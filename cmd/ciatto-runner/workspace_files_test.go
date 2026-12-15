package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceReadsStayInsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local.txt"), []byte("abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "outside.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct{ name, target string }{
		{"internal", "local.txt"},
		{"external", filepath.Join(outside, "outside.txt")},
		{"external-dir", outside},
	} {
		if err := os.Symlink(link.target, filepath.Join(root, link.name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"local.txt", "/local.txt", "internal"} {
		data, err := safeReadFile(root, name, 3)
		if err != nil || string(data) != "abc" {
			t.Fatalf("%s: data=%q err=%v", name, data, err)
		}
	}
	for _, name := range []string{"../outside.txt", "external", "external-dir/outside.txt", ".", "missing"} {
		if _, err := safeReadFile(root, name, 32); err == nil {
			t.Errorf("unsafe read accepted: %s", name)
		}
	}
	if _, err := safeReadFile(root, "local.txt", -1); err == nil {
		t.Fatal("negative limit accepted")
	}
	entries, err := safeListDir(root, "/")
	if err != nil || len(entries) != 4 {
		t.Fatalf("root listing: %v count=%d", err, len(entries))
	}
	for _, name := range []string{"external-dir", "../", "local.txt", "missing"} {
		if _, err := safeListDir(root, name); err == nil {
			t.Errorf("unsafe listing accepted: %s", name)
		}
	}
}
