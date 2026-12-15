package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These cases must fail before any MLX process is started.
func TestTrainingHoldoutRejectsInvalidPrivateInput(t *testing.T) {
	for _, tc := range []struct {
		name, body, want     string
		mode                 os.FileMode
		missing, wrongDigest bool
	}{
		{"missing", "", "invalid private test set", 0600, true, false},
		{"public", "{}\n", "invalid private test set", 0644, false, false},
		{"empty", "", "invalid test size", 0600, false, false},
		{"too few", strings.Repeat("{}\n", 9), "invalid test size", 0600, false, false},
		{"too many", strings.Repeat("{}\n", 257), "invalid test size", 0600, false, false},
		{"incomplete line", strings.Repeat("{}\n", 10) + "{}", "invalid test size", 0600, false, false},
		{"wrong digest", strings.Repeat("{}\n", 10), "test digest mismatch", 0600, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "test.jsonl")
			digest := ""
			if !tc.missing {
				if err := os.WriteFile(path, []byte(tc.body), tc.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, tc.mode); err != nil {
					t.Fatal(err)
				}
				var err error
				digest, err = sha256File(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			if tc.wrongDigest {
				digest = strings.Repeat("0", 64)
			}
			cfg := runnerTrainingConfig{python: filepath.Join(dir, "must-not-run")}
			got, err := evaluateTrainingHoldout(context.Background(), cfg, dir, "", digest, 128)
			if got != nil || err == nil || err.Error() != tc.want {
				t.Fatalf("unexpected holdout result: %v %v", got, err)
			}
		})
	}
}

func TestTrainingRestoreAndStopPreserveUnrelatedState(t *testing.T) {
	a := &runnerAgent{dataDir: t.TempDir()}
	ctx := context.Background()
	if err := a.restoreTrainingServe(ctx); err != nil {
		t.Fatal(err)
	}
	path := a.trainingServeManifestPath()
	if err := writePrivateAtomic(path, trainingServeManifest{WorkspaceID: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := a.restoreTrainingServe(ctx); err == nil || err.Error() != "invalid training serving assignment" {
		t.Fatalf("invalid restored manifest accepted: %v", err)
	}
	a.servingJobID = "fixture_active"
	if err := a.stopTrainingServe(ctx, "fixture_other", true); err == nil {
		t.Fatal("different adapter stopped")
	}
	if a.servingJobID != "fixture_active" {
		t.Fatal("active identity lost")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("unrelated manifest removed")
	}
	if err := a.stopTrainingServe(ctx, "fixture_active", false); err != nil {
		t.Fatal(err)
	}
	if a.servingJobID != "" {
		t.Fatal("stopped identity retained")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("manifest unexpectedly removed")
	}
	if err := a.stopTrainingServe(ctx, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("explicit removal failed")
	}
}
