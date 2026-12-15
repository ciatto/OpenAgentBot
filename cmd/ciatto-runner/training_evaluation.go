package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

var mlxTestLoss = regexp.MustCompile(`(?m)^Test loss ([0-9]+)\.([0-9]{3}), Test ppl [^\r\n]+\.\r?$`)

func parseMLXTestLoss(raw []byte) (int64, error) {
	matches := mlxTestLoss.FindAllSubmatch(raw, -1)
	if len(matches) != 1 {
		return 0, errors.New("invalid MLX test loss")
	}
	whole, err := strconv.ParseInt(string(matches[0][1]), 10, 64)
	if err != nil || whole > 1000 {
		return 0, errors.New("invalid MLX test loss")
	}
	fractional, err := strconv.ParseInt(string(matches[0][2]), 10, 64)
	if err != nil {
		return 0, err
	}
	return whole*1000 + fractional, nil
}

func evaluateTrainingHoldout(ctx context.Context, cfg runnerTrainingConfig, dataDir, adapterDir, testSHA string, maxSeq int) (*runner.TrainingEvaluation, error) {
	test := filepath.Join(dataDir, "test.jsonl")
	payload, err := readPrivateTrainingFile(test, 64<<20)
	if err != nil {
		return nil, errors.New("invalid private test set")
	}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	if digest != testSHA {
		return nil, errors.New("test digest mismatch")
	}
	count := bytes.Count(payload, []byte{'\n'})
	if count < 10 || count > 256 || !bytes.HasSuffix(payload, []byte{'\n'}) {
		return nil, errors.New("invalid test size")
	}
	run := func(adapter string) (int64, error) {
		cmd := exec.CommandContext(ctx, cfg.python, "-m", "mlx_lm", "lora", "--model", cfg.model, "--data", dataDir, "--test", "--test-batches", "-1", "--batch-size", "1", "--max-seq-length", strconv.Itoa(maxSeq), "--seed", "42", "--mask-prompt", "--adapter-path", adapter)
		cmd.Dir = cfg.repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=" + os.Getenv("LANG"), "TMPDIR=" + os.Getenv("TMPDIR"), "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "HF_HUB_DISABLE_IMPLICIT_TOKEN=1", "PYTHONUNBUFFERED=1", "NO_COLOR=1"}
		raw, err := cmd.Output()
		if err != nil {
			return 0, errors.New("private MLX evaluation failed")
		}
		return parseMLXTestLoss([]byte(strings.TrimSpace(string(raw))))
	}
	baseline, err := run("")
	if err != nil {
		return nil, err
	}
	candidate, err := run(adapterDir)
	if err != nil {
		return nil, err
	}
	after, err := readPrivateTrainingFile(test, 64<<20)
	if err != nil || sha256.Sum256(after) != sum {
		return nil, errors.New("test digest changed")
	}
	e := &runner.TrainingEvaluation{Version: runner.TrainingEvaluationVersion, TestSHA256: digest, Samples: count, BaselineMilli: baseline, AdapterMilli: candidate}
	if !e.Valid() {
		return nil, errors.New("invalid evaluation receipt")
	}
	return e, nil
}
