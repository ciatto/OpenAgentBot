package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTrainingConfigRequiresConfiguredAppleSilicon(t *testing.T) {
	for _, key := range []string{"CIATTO_RUNNER_TRAINING_ROOT", "CIATTO_RUNNER_TRAINING_AI_REPO", "CIATTO_RUNNER_TRAINING_PYTHON", "CIATTO_RUNNER_TRAINING_MODEL_SNAPSHOT"} {
		t.Setenv(key, "")
	}
	data := t.TempDir()
	cfg, err := trainingConfig(data)
	if err == nil || cfg.root != filepath.Join(data, "training") || trainingAvailable(data) {
		t.Fatal("unconfigured training marked available")
	}
	if _, err := os.Stat(cfg.root); !os.IsNotExist(err) {
		t.Fatal("unconfigured training created a directory")
	}
}

func TestTrainingConfigValidatesFixtureFilesAndPrivateRoot(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("MLX configuration is Apple Silicon only")
	}
	root := t.TempDir()
	repo, model, python := filepath.Join(root, "repo"), filepath.Join(root, "model"), filepath.Join(root, "python")
	script := filepath.Join(repo, "scripts", "local_inference_train.py")
	for _, dir := range []string{filepath.Dir(script), model} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{script, python, filepath.Join(model, "config.json")} {
		if err := os.WriteFile(file, []byte("fixture only"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CIATTO_RUNNER_TRAINING_AI_REPO", " "+repo+" ")
	t.Setenv("CIATTO_RUNNER_TRAINING_PYTHON", python)
	t.Setenv("CIATTO_RUNNER_TRAINING_MODEL_SNAPSHOT", model)
	t.Setenv("CIATTO_RUNNER_TRAINING_ROOT", "")
	cfg, err := trainingConfig(root)
	if err != nil || cfg.repo != repo || cfg.root != filepath.Join(root, "training") || !trainingAvailable(root) {
		t.Fatalf("valid fixture rejected: %v", err)
	}
	info, err := os.Stat(cfg.root)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("training root is not private")
	}
	t.Setenv("CIATTO_RUNNER_TRAINING_ROOT", "relative")
	if _, err := trainingConfig(root); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatal("relative root accepted")
	}
	t.Setenv("CIATTO_RUNNER_TRAINING_ROOT", python)
	if _, err := trainingConfig(root); err == nil {
		t.Fatal("regular file accepted as root")
	}
	t.Setenv("CIATTO_RUNNER_TRAINING_ROOT", cfg.root)
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	if trainingAvailable(root) {
		t.Fatal("missing script accepted")
	}
	if err := os.Mkdir(script, 0700); err != nil {
		t.Fatal(err)
	}
	if trainingAvailable(root) {
		t.Fatal("directory accepted as script")
	}
}
