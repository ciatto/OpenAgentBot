package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

const trainingReviewAck = "CIATTO_REVIEWED_FOR_PRIVATE_FINETUNE"

var trainingPathSegment = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type runnerTrainingResult struct {
	DatasetSHA256      string                     `json:"dataset_sha256"`
	ModelRevision      string                     `json:"model_revision"`
	AdapterSHA256      string                     `json:"adapter_sha256"`
	DurationSeconds    float64                    `json:"duration_seconds"`
	Evaluation         *runner.TrainingEvaluation `json:"evaluation,omitempty"`
	TrainingExecuted   bool                       `json:"training_executed"`
	ProductionPromoted bool                       `json:"production_promoted"`
}

type runnerTrainingConfig struct {
	root, repo, python, model string
}

func trainingConfig(dataDir string) (runnerTrainingConfig, error) {
	cfg := runnerTrainingConfig{
		root:   strings.TrimSpace(os.Getenv("CIATTO_RUNNER_TRAINING_ROOT")),
		repo:   strings.TrimSpace(os.Getenv("CIATTO_RUNNER_TRAINING_AI_REPO")),
		python: strings.TrimSpace(os.Getenv("CIATTO_RUNNER_TRAINING_PYTHON")),
		model:  strings.TrimSpace(os.Getenv("CIATTO_RUNNER_TRAINING_MODEL_SNAPSHOT")),
	}
	if cfg.root == "" {
		cfg.root = filepath.Join(dataDir, "training")
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || cfg.repo == "" || cfg.python == "" || cfg.model == "" {
		return cfg, errors.New("MLX training is not configured on this Apple Silicon runner")
	}
	if !filepath.IsAbs(cfg.root) || !filepath.IsAbs(cfg.repo) || !filepath.IsAbs(cfg.python) || !filepath.IsAbs(cfg.model) {
		return cfg, errors.New("training paths must be absolute")
	}
	if err := os.MkdirAll(cfg.root, 0o700); err != nil {
		return cfg, err
	}
	if err := os.Chmod(cfg.root, 0o700); err != nil {
		return cfg, err
	}
	for _, path := range []string{filepath.Join(cfg.repo, "scripts", "local_inference_train.py"), cfg.python, filepath.Join(cfg.model, "config.json")} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return cfg, errors.New("required MLX training file is unavailable")
		}
	}
	return cfg, nil
}

func trainingAvailable(dataDir string) bool {
	_, err := trainingConfig(dataDir)
	return err == nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("training artifact is not a regular file")
	}
	return sha256TrainingArtifact(f, 256<<20)
}

func sha256TrainingArtifact(r io.Reader, limit int64) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", errors.New("training artifact exceeds digest size limit")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// MLX and Nano share one physical training slot. The owner is fixed until
// the process exits, even after accepting a cancellation request.
func (a *runnerAgent) reserveTraining(job runner.JobAssignment, cancel context.CancelFunc) bool {
	a.trainingMu.Lock()
	defer a.trainingMu.Unlock()
	if len(a.trainingCancel) != 0 {
		return false
	}
	if a.trainingCancel == nil {
		a.trainingCancel = make(map[string]context.CancelFunc)
	}
	a.trainingCancel[job.JobID] = cancel
	a.trainingWorkspace = job.WorkspaceID
	return true
}

func (a *runnerAgent) releaseTraining(id string) {
	a.trainingMu.Lock()
	defer a.trainingMu.Unlock()
	delete(a.trainingCancel, id)
	a.trainingWorkspace = ""
}

func (a *runnerAgent) cancelTrainingScoped(workspace, target string) bool {
	a.trainingMu.Lock()
	if workspace != a.trainingWorkspace {
		a.trainingMu.Unlock()
		return false
	}
	cancel := a.trainingCancel[target]
	a.trainingMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (a *runnerAgent) executeTrainingJob(parent context.Context, job runner.JobAssignment) {
	batch := runner.JobEventBatch{JobID: job.JobID, Done: true}
	if job.Training == nil || !trainingPathSegment.MatchString(job.JobID) || !trainingPathSegment.MatchString(job.WorkspaceID) {
		batch.Error = "invalid training assignment"
		a.postJobBatch(parent, batch)
		return
	}
	in := *job.Training
	if in.ReviewAck != trainingReviewAck || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(in.DatasetSHA256) || len(in.DatasetJSONL) == 0 || len(in.DatasetJSONL) > 96<<10 || in.Iterations < 1 || in.Iterations > 2000 || in.Layers < 1 || in.Layers > 16 || in.MaxSeqLength < 128 || in.MaxSeqLength > 2048 {
		batch.Error = "training assignment rejected"
		a.postJobBatch(parent, batch)
		return
	}
	sum := sha256.Sum256([]byte(in.DatasetJSONL))
	if hex.EncodeToString(sum[:]) != in.DatasetSHA256 {
		batch.Error = "training dataset checksum mismatch"
		a.postJobBatch(parent, batch)
		return
	}
	cfg, err := trainingConfig(a.dataDir)
	if err != nil {
		batch.Error = "MLX training unavailable"
		a.postJobBatch(parent, batch)
		return
	}

	ctx, cancel := context.WithTimeout(parent, 65*time.Minute)
	defer cancel()
	if !a.reserveTraining(job, cancel) {
		batch.Error = "training runner busy"
		a.postJobBatch(parent, batch)
		return
	}
	defer a.releaseTraining(job.JobID)

	jobDir := filepath.Join(cfg.root, job.WorkspaceID, job.JobID)
	if err = os.MkdirAll(filepath.Dir(jobDir), 0o700); err != nil {
		batch.Error = "training workspace unavailable"
		a.postJobBatch(parent, batch)
		return
	}
	if _, err = os.Stat(jobDir); err == nil || !os.IsNotExist(err) {
		batch.Error = "training job directory already exists"
		a.postJobBatch(parent, batch)
		return
	}
	if err = os.Mkdir(jobDir, 0o700); err != nil {
		batch.Error = "training workspace unavailable"
		a.postJobBatch(parent, batch)
		return
	}
	exportPath := filepath.Join(jobDir, "dataset.jsonl")
	f, err := os.OpenFile(exportPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		batch.Error = "training dataset staging failed"
		a.postJobBatch(parent, batch)
		return
	}
	_, writeErr := io.WriteString(f, in.DatasetJSONL)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		batch.Error = "training dataset staging failed"
		a.postJobBatch(parent, batch)
		return
	}

	dataDir := filepath.Join(jobDir, "data")
	adapterDir := filepath.Join(jobDir, "adapter")
	script := filepath.Join(cfg.repo, "scripts", "local_inference_train.py")
	args := []string{
		script,
		"--data", dataDir,
		"--bot-export", exportPath,
		"--expected-sha256", in.DatasetSHA256,
		"--model-snapshot", cfg.model,
		"--adapter-dir", adapterDir,
		"--python", cfg.python,
		"--iters", strconv.Itoa(in.Iterations),
		"--layers", strconv.Itoa(in.Layers),
		"--max-seq-length", strconv.Itoa(in.MaxSeqLength),
		"--execute",
		"--review-ack", trainingReviewAck,
	}
	cmd := exec.CommandContext(ctx, cfg.python, args...)
	cmd.Dir = cfg.repo
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=" + os.Getenv("LANG"), "TMPDIR=" + os.Getenv("TMPDIR"), "PYTHONUNBUFFERED=1"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		batch.Error = "training cancelled or timed out"
		a.postJobBatch(parent, batch)
		return
	}
	if err != nil {
		batch.Error = "training failed on private runner"
		a.postJobBatch(parent, batch)
		return
	}
	var raw struct {
		DatasetSHA256      map[string]string `json:"dataset_sha256"`
		ModelRevision      string            `json:"model_revision"`
		BotExportSHA256    string            `json:"bot_export_sha256"`
		TrainingExecuted   bool              `json:"training_executed"`
		DurationSeconds    float64           `json:"duration_seconds"`
		AdapterExists      bool              `json:"adapter_exists"`
		ProductionPromoted bool              `json:"production_promoted"`
	}
	if err = json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &raw); err != nil || raw.BotExportSHA256 != in.DatasetSHA256 || !raw.TrainingExecuted || !raw.AdapterExists || raw.ProductionPromoted || !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(raw.ModelRevision) {
		batch.Error = "training result failed integrity validation"
		a.postJobBatch(parent, batch)
		return
	}
	adapterSHA, err := sha256File(filepath.Join(adapterDir, "adapters.safetensors"))
	if err != nil || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(adapterSHA) {
		batch.Error = "training adapter checksum unavailable"
		a.postJobBatch(parent, batch)
		return
	}
	evaluation, err := evaluateTrainingHoldout(ctx, cfg, dataDir, adapterDir, raw.DatasetSHA256["test.jsonl"], in.MaxSeqLength)
	if err != nil {
		batch.Error = "training holdout evaluation failed"
		a.postJobBatch(parent, batch)
		return
	}
	if after, e := sha256File(filepath.Join(adapterDir, "adapters.safetensors")); e != nil || after != adapterSHA {
		batch.Error = "training adapter changed during evaluation"
		a.postJobBatch(parent, batch)
		return
	}
	out, _ := json.Marshal(runnerTrainingResult{
		Evaluation:    evaluation,
		DatasetSHA256: in.DatasetSHA256, ModelRevision: raw.ModelRevision,
		AdapterSHA256: adapterSHA, DurationSeconds: raw.DurationSeconds,
		TrainingExecuted: true, ProductionPromoted: false,
	})
	batch.Data = out
	a.postJobBatch(parent, batch)
}

func trainingCancelData(cancelled bool) json.RawMessage {
	raw, _ := json.Marshal(map[string]bool{"cancelled": cancelled})
	return raw
}
