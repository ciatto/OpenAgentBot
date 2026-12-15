package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

const trainingServePort = 18081

var sha256Hex = regexp.MustCompile(`^[a-f0-9]{64}$`)
var revisionHex = regexp.MustCompile(`^[a-f0-9]{40}$`)

type trainingServeManifest struct {
	WorkspaceID   string `json:"workspace_id"`
	TrainingJobID string `json:"training_job_id"`
	DatasetSHA256 string `json:"dataset_sha256"`
	AdapterSHA256 string `json:"adapter_sha256"`
	ModelRevision string `json:"model_revision"`
	Port          int    `json:"port"`
}

type trainingServeResult struct {
	Ready         bool   `json:"ready"`
	Endpoint      string `json:"endpoint"`
	TrainingJobID string `json:"training_job_id"`
	AdapterSHA256 string `json:"adapter_sha256"`
	ModelRevision string `json:"model_revision"`
}

func (a *runnerAgent) trainingServeManifestPath() string {
	return filepath.Join(a.dataDir, "training", "active-serve.json")
}

func writePrivateAtomic(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".training-serve-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(append(raw, 10)); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadTrainingServeManifest(path string) (trainingServeManifest, error) {
	var m trainingServeManifest
	raw, err := readPrivateTrainingFile(path, 16<<10)
	if err != nil {
		return m, err
	}
	if json.Unmarshal(raw, &m) != nil {
		return m, errors.New("invalid training serving manifest")
	}
	return m, nil
}

func validTrainingServeAssignment(ws string, in *runner.TrainingServeAssignment) bool {
	return in != nil && trainingPathSegment.MatchString(ws) && trainingPathSegment.MatchString(in.TrainingJobID) &&
		sha256Hex.MatchString(in.DatasetSHA256) && sha256Hex.MatchString(in.AdapterSHA256) && revisionHex.MatchString(in.ModelRevision) && in.Port == trainingServePort
}

func (a *runnerAgent) trainingServerHealthy(ctx context.Context, port int) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/v1/models", port), nil)
	if err != nil {
		return false
	}
	// A readiness response must come directly from the local model service,
	// not from an environment proxy or a redirected origin.
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport, Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (a *runnerAgent) startTrainingServe(ctx context.Context, ws string, in *runner.TrainingServeAssignment, persist bool) (trainingServeResult, error) {
	var out trainingServeResult
	if !validTrainingServeAssignment(ws, in) {
		return out, errors.New("invalid training serving assignment")
	}
	cfg, err := trainingConfig(a.dataDir)
	if err != nil {
		return out, err
	}
	if filepath.Base(cfg.model) != in.ModelRevision {
		return out, errors.New("training base model revision mismatch")
	}
	adapterDir := filepath.Join(cfg.root, ws, in.TrainingJobID, "adapter")
	adapterFile := filepath.Join(adapterDir, "adapters.safetensors")
	observed, err := sha256File(adapterFile)
	if err != nil || observed != in.AdapterSHA256 {
		return out, errors.New("training adapter checksum mismatch")
	}
	if info, statErr := os.Stat(filepath.Join(adapterDir, "adapter_config.json")); statErr != nil || !info.Mode().IsRegular() {
		return out, errors.New("training adapter config missing")
	}

	a.servingMu.Lock()
	if a.servingJobID != "" {
		same := a.servingJobID == in.TrainingJobID
		a.servingMu.Unlock()
		if same && a.trainingServerHealthy(ctx, in.Port) {
			return trainingServeResult{Ready: true, Endpoint: fmt.Sprintf("http://127.0.0.1:%d/v1", in.Port), TrainingJobID: in.TrainingJobID, AdapterSHA256: in.AdapterSHA256, ModelRevision: in.ModelRevision}, nil
		}
		if same {
			_ = a.stopTrainingServe(context.Background(), in.TrainingJobID, false)
			a.servingMu.Lock()
		} else {
			return out, errors.New("another training adapter is already active on this runner")
		}
	}
	lifecycle := a.lifecycle
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	cmd := exec.CommandContext(lifecycle, cfg.python, "-m", "mlx_lm", "server", "--model", cfg.model, "--adapter-path", adapterDir, "--host", "127.0.0.1", "--port", fmt.Sprint(in.Port), "--max-tokens", "1024", "--prompt-concurrency", "1", "--decode-concurrency", "1", "--log-level", "WARNING")
	cmd.Dir = cfg.repo
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=" + os.Getenv("LANG"), "TMPDIR=" + os.Getenv("TMPDIR"), "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "HF_HUB_DISABLE_IMPLICIT_TOKEN=1", "PYTHONUNBUFFERED=1"}
	logPath := filepath.Join(cfg.root, ws, in.TrainingJobID, "server.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		a.servingMu.Unlock()
		return out, err
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err = cmd.Start(); err != nil {
		_ = logFile.Close()
		a.servingMu.Unlock()
		return out, err
	}
	_ = logFile.Close()
	wait := make(chan error, 1)
	a.servingCmd, a.servingWait, a.servingJobID = cmd, wait, in.TrainingJobID
	a.servingMu.Unlock()
	go func() { wait <- cmd.Wait() }()

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if a.trainingServerHealthy(ctx, in.Port) {
			if persist {
				m := trainingServeManifest{WorkspaceID: ws, TrainingJobID: in.TrainingJobID, DatasetSHA256: in.DatasetSHA256, AdapterSHA256: in.AdapterSHA256, ModelRevision: in.ModelRevision, Port: in.Port}
				if err = writePrivateAtomic(a.trainingServeManifestPath(), m); err != nil {
					_ = a.stopTrainingServe(context.Background(), in.TrainingJobID, false)
					return out, err
				}
			}
			return trainingServeResult{Ready: true, Endpoint: fmt.Sprintf("http://127.0.0.1:%d/v1", in.Port), TrainingJobID: in.TrainingJobID, AdapterSHA256: in.AdapterSHA256, ModelRevision: in.ModelRevision}, nil
		}
		select {
		case <-ctx.Done():
			_ = a.stopTrainingServe(context.Background(), in.TrainingJobID, false)
			return out, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	_ = a.stopTrainingServe(context.Background(), in.TrainingJobID, false)
	return out, errors.New("MLX adapter server did not become ready")
}

func (a *runnerAgent) stopTrainingServe(ctx context.Context, expectedJobID string, removeManifest bool) error {
	a.servingMu.Lock()
	jobID, cmd, wait := a.servingJobID, a.servingCmd, a.servingWait
	if expectedJobID != "" && jobID != "" && jobID != expectedJobID {
		a.servingMu.Unlock()
		return errors.New("different training adapter is active")
	}
	a.servingJobID, a.servingCmd, a.servingWait = "", nil, nil
	a.servingMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-wait:
		case <-ctx.Done():
			_ = cmd.Process.Kill()
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	if removeManifest {
		_ = os.Remove(a.trainingServeManifestPath())
	}
	return nil
}

func (a *runnerAgent) restoreTrainingServe(ctx context.Context) error {
	m, err := loadTrainingServeManifest(a.trainingServeManifestPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = a.startTrainingServe(ctx, m.WorkspaceID, &runner.TrainingServeAssignment{TrainingJobID: m.TrainingJobID, DatasetSHA256: m.DatasetSHA256, AdapterSHA256: m.AdapterSHA256, ModelRevision: m.ModelRevision, Port: m.Port}, false)
	return err
}

func (a *runnerAgent) executeTrainingServeJob(ctx context.Context, job runner.JobAssignment) {
	res, err := a.startTrainingServe(ctx, job.WorkspaceID, job.TrainingServe, true)
	raw, _ := json.Marshal(res)
	batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
	if err != nil {
		batch.Error = err.Error()
	}
	a.postJobBatch(ctx, batch)
}

func (a *runnerAgent) executeTrainingUnserveJob(ctx context.Context, job runner.JobAssignment) {
	target := strings.TrimSpace(job.Text)
	err := a.stopTrainingServe(ctx, target, true)
	raw, _ := json.Marshal(map[string]any{"stopped": err == nil, "training_job_id": target})
	batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
	if err != nil {
		batch.Error = err.Error()
	}
	a.postJobBatch(ctx, batch)
}

func (a *runnerAgent) reconcileTrainingServe(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.serverURL+"/api/runners/training-serving", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("training serving desired state HTTP %d", resp.StatusCode)
	}
	var desired struct {
		Active        bool   `json:"active"`
		WorkspaceID   string `json:"workspace_id"`
		TrainingJobID string `json:"training_job_id"`
		DatasetSHA256 string `json:"dataset_sha256"`
		AdapterSHA256 string `json:"adapter_sha256"`
		ModelRevision string `json:"model_revision"`
		Port          int    `json:"port"`
	}
	const desiredLimit = 32 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, desiredLimit+1))
	if err != nil {
		return err
	}
	if len(raw) > desiredLimit {
		return errors.New("training serving desired state exceeds size limit")
	}
	if err = json.Unmarshal(raw, &desired); err != nil {
		return err
	}
	// An absent or null active field is not an instruction to stop serving.
	var presence struct{ Active *bool }
	if err = json.Unmarshal(raw, &presence); err != nil || presence.Active == nil {
		return errors.New("training serving desired state missing active flag")
	}

	if !desired.Active {
		a.servingMu.Lock()
		current := a.servingJobID
		a.servingMu.Unlock()
		if current != "" {
			return a.stopTrainingServe(ctx, current, true)
		}
		_ = os.Remove(a.trainingServeManifestPath())
		return nil
	}
	_, err = a.startTrainingServe(ctx, desired.WorkspaceID, &runner.TrainingServeAssignment{TrainingJobID: desired.TrainingJobID, DatasetSHA256: desired.DatasetSHA256, AdapterSHA256: desired.AdapterSHA256, ModelRevision: desired.ModelRevision, Port: desired.Port}, true)
	return err
}
