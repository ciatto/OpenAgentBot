package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

type nanoConfig struct{ bin, root, workspace, digest string }

var nanoDigestPattern = regexp.MustCompile("^[a-f0-9]{64}$")

func localNano() (nanoConfig, bool) {
	c := nanoConfig{os.Getenv("CIATTO_RUNNER_NANO_BIN"), os.Getenv("CIATTO_RUNNER_NANO_ROOT"), os.Getenv("CIATTO_RUNNER_NANO_WORKSPACE"), ""}
	if !trainingPathSegment.MatchString(c.workspace) || !filepath.IsAbs(c.bin) || !filepath.IsAbs(c.root) {
		return nanoConfig{}, false
	}
	bin, err := os.Lstat(c.bin)
	if err != nil || !bin.Mode().IsRegular() || bin.Mode().Perm()&0111 == 0 || bin.Mode().Perm()&0022 != 0 {
		return nanoConfig{}, false
	}
	dir, err := os.Lstat(c.root)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0022 != 0 {
		return nanoConfig{}, false
	}
	for _, file := range []string{"train.py", "dataset.py"} {
		st, e := os.Lstat(filepath.Join(c.root, file))
		if e != nil || !st.Mode().IsRegular() {
			return nanoConfig{}, false
		}
	}
	raw, err := readPrivateTrainingFile(filepath.Join(c.root, ".ai-lab/data/manifest.json"), 65536)
	var m struct{ SHA256 string }
	if err != nil || json.Unmarshal(raw, &m) != nil || !nanoDigestPattern.MatchString(m.SHA256) {
		return nanoConfig{}, false
	}
	c.digest = m.SHA256
	return c, true
}

// The child may emit a base64 artifact of up to 350000 decoded bytes.
type nanoOutput struct{ buf bytes.Buffer }

func (w *nanoOutput) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > 512<<10 {
		return 0, errors.New("nano result too large")
	}
	return w.buf.Write(p)
}

func (a *runnerAgent) nanoBatch(parent context.Context, job runner.JobAssignment) runner.JobEventBatch {
	batch := runner.JobEventBatch{JobID: job.JobID, Done: true}
	cfg, ok := localNano()
	if !ok || job.WorkspaceID != cfg.workspace || job.Kind != "nano_train" || job.Nano == nil || job.Nano.JobID != job.JobID || job.Nano.WorkspaceID != job.WorkspaceID || job.Nano.DatasetSHA256 != cfg.digest || !job.Nano.Valid() || job.Path != "" || job.Text != "" || job.Training != nil || job.TrainingServe != nil {
		batch.Error = "nano assignment rejected"
		return batch
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	if !a.reserveTraining(job, cancel) {
		batch.Error = "training runner busy"
		return batch
	}
	defer a.releaseTraining(job.JobID)
	in, err := json.Marshal(job.Nano)
	if err != nil {
		batch.Error = "invalid nano assignment"
		return batch
	}
	cmd := exec.CommandContext(ctx, cfg.bin, "worker")
	cmd.Dir = cfg.root
	cmd.Stdin = bytes.NewReader(in)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=" + os.Getenv("LANG"), "TMPDIR=" + os.Getenv("TMPDIR"), "PYTHONNOUSERSITE=1"}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 4 * time.Second
	var out nanoOutput
	cmd.Stdout = &out
	if err = cmd.Run(); ctx.Err() != nil {
		batch.Error = "nano cancelled or timed out"
		return batch
	}
	if err != nil {
		batch.Error = "nano worker failed"
		return batch
	}
	var result runner.NanoResult
	dec := json.NewDecoder(bytes.NewReader(out.buf.Bytes()))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || !result.Valid(*job.Nano) {
		batch.Error = "invalid nano result"
		return batch
	}
	batch.Data, _ = json.Marshal(result)
	return batch
}
