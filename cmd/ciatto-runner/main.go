package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/ciatto/OpenAgentBot/internal/aitoken"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

const runnerVersion = "2.3.2"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "sandbox" {
		os.Exit(sandboxCommand(os.Args[2:]))
	}
	defaultServer := strings.TrimSpace(os.Getenv("CIATTO_RUNNER_SERVER"))
	defaultToken := strings.TrimSpace(os.Getenv("CIATTO_RUNNER_TOKEN"))
	home, _ := os.UserHomeDir()
	defaultData := strings.TrimSpace(os.Getenv("CIATTO_RUNNER_DATA_DIR"))
	if defaultData == "" && home != "" {
		defaultData = filepath.Join(home, ".agentbot")
	}

	serverURL := flag.String("server", defaultServer, "AgentBot server URL (e.g. https://agentbot.example.invalid or http://127.0.0.1:3100)")
	token := flag.String("token", defaultToken, "Runner pairing token")
	dataDir := flag.String("data-dir", defaultData, "Local data directory for workspaces and isolated provider accounts")
	flag.Parse()

	if strings.TrimSpace(*serverURL) == "" || strings.TrimSpace(*token) == "" {
		log.Fatal("ciatto-runner requires --server and --token (or CIATTO_RUNNER_SERVER / CIATTO_RUNNER_TOKEN)")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(*serverURL), "/")
	if !validRunnerOrigin(baseURL) {
		log.Fatal("AgentBot runner requires an explicit HTTPS or loopback origin")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	bridge, err := mcpbridge.NewBridge()
	if err != nil {
		log.Fatalf("start local mcp bridge: %v", err)
	}
	defer bridge.Close(context.Background())

	mgr := providers.NewManager(*dataDir)
	defer mgr.Shutdown(context.Background())

	br := browser.NewManager(*dataDir)
	defer br.Shutdown(context.Background())

	cu := computeruse.NewController()

	agent := &runnerAgent{
		serverURL:      baseURL,
		token:          strings.TrimSpace(*token),
		dataDir:        *dataDir,
		bridge:         bridge,
		mgr:            mgr,
		browser:        br,
		computer:       cu,
		client:         &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		trainingCancel: make(map[string]context.CancelFunc),
		lifecycle:      ctx,
	}

	defer agent.stopTrainingServe(context.Background(), "", false)
	go agent.heartbeatLoop(ctx)
	log.Printf("ciatto-runner %s connected to %s (data_dir=%s)", runnerVersion, baseURL, *dataDir)
	agent.streamLoop(ctx)
}

type runnerAgent struct {
	serverURL         string
	token             string
	dataDir           string
	bridge            *mcpbridge.Bridge
	mgr               *providers.Manager
	browser           *browser.Manager
	computer          *computeruse.Controller
	client            *http.Client
	trainingMu        sync.Mutex
	trainingWorkspace string
	trainingCancel    map[string]context.CancelFunc
	lifecycle         context.Context
	servingMu         sync.Mutex
	servingCmd        *exec.Cmd
	servingWait       chan error
	servingJobID      string
}

func (a *runnerAgent) heartbeatOnce(ctx context.Context) {
	host, _ := os.Hostname()
	nano, enabled := localNano()
	hb := runner.HeartbeatRequest{
		RunnerCapabilities: runner.RunnerCapabilities{
			OS:                          runtime.GOOS,
			Arch:                        runtime.GOARCH,
			Hostname:                    host,
			Version:                     runnerVersion,
			BrowserAvailable:            browser.FindChromeBinary() != "",
			ComputerUseAvailable:        a.computer.Status(ctx).Supported,
			TrainingAvailable:           trainingAvailable(a.dataDir),
			NanoAvailable:               enabled,
			NanoDatasetSHA256:           nano.digest,
			TrainingEvaluationAvailable: trainingAvailable(a.dataDir),
			Providers:                   a.mgr.DetectAll(ctx),
		},
		SentAt: time.Now().UTC(),
	}
	b, _ := json.Marshal(hb)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.serverURL+"/api/runners/heartbeat", bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("heartbeat failed: %v", err)
		return
	}
	status := resp.StatusCode
	resp.Body.Close()
	if status >= 200 && status < 300 {
		if err := a.reconcileTrainingServe(ctx); err != nil {
			log.Printf("training serving reconcile skipped: %v", err)
		}
	}
}

func (a *runnerAgent) heartbeatLoop(ctx context.Context) {
	a.heartbeatOnce(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.heartbeatOnce(ctx)
		}
	}
}

func runnerStreamReconnectBackoff(current, connectedFor time.Duration) (delay, next time.Duration) {
	if current < time.Second {
		current = time.Second
	}
	// A stream that stayed healthy for at least 30 seconds proved the runner
	// can reach the server. Proxy/SSE lifetime resets must not accumulate the
	// outage backoff used for rapid connection failures.
	if connectedFor >= 30*time.Second {
		return time.Second, time.Second
	}
	delay, next = current, current
	if next < 15*time.Second {
		next *= 2
	}
	return delay, next
}

func (a *runnerAgent) streamLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := a.consumeStream(ctx)
		connectedFor := time.Since(started)
		if ctx.Err() != nil {
			return
		}
		delay, next := runnerStreamReconnectBackoff(backoff, connectedFor)
		log.Printf("runner stream disconnected (%v), reconnecting in %s", err, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		backoff = next
	}
}

func (a *runnerAgent) consumeStream(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.serverURL+"/api/runners/jobs/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "text/event-stream")
	streamClient := &http.Client{}
	resp, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	rd := bufio.NewReaderSize(resp.Body, 64*1024)
	for {
		line, err := rd.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "data:") {
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
			var job runner.JobAssignment
			if json.Unmarshal([]byte(raw), &job) == nil && job.JobID != "" {
				go a.executeJob(ctx, job)
			}
		}
		if err != nil {
			return err
		}
	}
}

func (a *runnerAgent) postJobBatch(ctx context.Context, batch runner.JobEventBatch) {
	b, _ := json.Marshal(batch)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.serverURL+"/api/runners/jobs/"+batch.JobID+"/events", bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("post job %s events failed: %v", batch.JobID, err)
		return
	}
	resp.Body.Close()
}

func (a *runnerAgent) botWorkDir(job runner.JobAssignment) string {
	wd := strings.TrimSpace(job.Request.WorkDir)
	if wd == "" {
		wd = filepath.Join(a.dataDir, "workspaces", job.WorkspaceID, job.BotID)
	}
	_ = os.MkdirAll(wd, 0755)
	return wd
}

func (a *runnerAgent) executeJob(parent context.Context, job runner.JobAssignment) {
	switch job.Kind {
	case "steer":
		err := a.mgr.Steer(parent, job.SessionKey, job.Text)
		batch := runner.JobEventBatch{JobID: job.JobID, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "interrupt":
		err := a.mgr.Interrupt(parent, job.SessionKey)
		batch := runner.JobEventBatch{JobID: job.JobID, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "compact":
		sid, err := a.mgr.Compact(parent, job.Account, job.SessionKey, job.Request.NativeSessionID, a.botWorkDir(job))
		raw, _ := json.Marshal(map[string]string{"native_session_id": sid})
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "list_models":
		drv, ok := a.mgr.Driver(job.Account.ProviderID)
		if !ok {
			a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Error: "unknown provider", Done: true})
			return
		}
		models, err := drv.ListModels(parent, job.Account)
		raw, _ := json.Marshal(models)
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "account_status":
		drv, ok := a.mgr.Driver(job.Account.ProviderID)
		if !ok {
			a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Error: "unknown provider", Done: true})
			return
		}
		st, err := drv.AccountStatus(parent, job.Account)
		raw, _ := json.Marshal(st)
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "sign_in":
		drv, ok := a.mgr.Driver(job.Account.ProviderID)
		if !ok {
			a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Error: "unknown provider", Done: true})
			return
		}
		res, err := drv.StartSignIn(parent, job.Account, job.Method)
		raw, _ := json.Marshal(res)
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "list_files":
		wd := a.botWorkDir(job)
		entries, err := safeListDir(wd, job.Path)
		raw, _ := json.Marshal(entries)
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "read_file":
		wd := a.botWorkDir(job)
		rawBytes, err := safeReadFile(wd, job.Path, 2<<20)
		raw, _ := json.Marshal(map[string]any{"content": string(rawBytes), "size": len(rawBytes)})
		batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(parent, batch)
	case "git_diff":
		wd := a.botWorkDir(job)
		diff := readGitDiff(parent, wd)
		raw, _ := json.Marshal(diff)
		a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true})
	case "browser_action":
		a.executeBrowserJob(parent, job)
	case "computer_action":
		a.executeComputerJob(parent, job)
	case "nano_train":
		if trainingPathSegment.MatchString(job.JobID) {
			a.postJobBatch(parent, a.nanoBatch(parent, job))
		}
	case "training_run":
		a.executeTrainingJob(parent, job)
	case "training_cancel":
		a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Data: trainingCancelData(a.cancelTrainingScoped(job.WorkspaceID, strings.TrimSpace(job.Text))), Done: true})
	case "training_serve":
		a.executeTrainingServeJob(parent, job)
	case "training_unserve":
		a.executeTrainingUnserveJob(parent, job)
	case "run_turn":
		a.executeTurnJob(parent, job)
	default:
		a.postJobBatch(parent, runner.JobEventBatch{JobID: job.JobID, Error: "unsupported job kind: " + job.Kind, Done: true})
	}
}

func (a *runnerAgent) executeBrowserJob(ctx context.Context, job runner.JobAssignment) {
	var payload struct {
		Op     string  `json:"op"`
		URL    string  `json:"url"`
		Headed bool    `json:"headed"`
		Action string  `json:"action"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		DeltaX float64 `json:"delta_x"`
		DeltaY float64 `json:"delta_y"`
		Text   string  `json:"text"`
		Key    string  `json:"key"`
		Script string  `json:"script"`
	}
	_ = json.Unmarshal([]byte(job.Text), &payload)
	bKey := job.WorkspaceID + ":" + job.BotID
	var out any
	var err error
	switch payload.Op {
	case "status":
		out = a.browser.Status(ctx, bKey)
	case "open":
		out, err = a.browser.Open(ctx, bKey, browser.OpenOptions{URL: payload.URL, Headed: payload.Headed})
	case "navigate":
		if err = a.browser.Navigate(ctx, bKey, payload.URL); err == nil {
			out = a.browser.Status(ctx, bKey)
		}
	case "screenshot":
		out, err = a.browser.Screenshot(ctx, bKey)
	case "action":
		switch payload.Action {
		case "click":
			err = a.browser.Click(ctx, bKey, payload.X, payload.Y)
		case "scroll":
			err = a.browser.Scroll(ctx, bKey, payload.DeltaX, payload.DeltaY)
		case "type":
			err = a.browser.Type(ctx, bKey, payload.Text)
		case "key":
			err = a.browser.PressKey(ctx, bKey, payload.Key)
		case "back":
			err = a.browser.Back(ctx, bKey)
		case "reload":
			err = a.browser.Reload(ctx, bKey)
		case "eval":
			out, err = a.browser.Evaluate(ctx, bKey, payload.Script)
		case "snapshot":
			out, err = a.browser.SnapshotDOM(ctx, bKey)
		}
		if out == nil && err == nil {
			out = map[string]bool{"ok": true}
		}
	default:
		err = fmt.Errorf("unsupported browser op: %s", payload.Op)
	}
	raw, _ := json.Marshal(out)
	batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
	if err != nil {
		batch.Error = err.Error()
	}
	a.postJobBatch(ctx, batch)
}

func (a *runnerAgent) executeComputerJob(ctx context.Context, job runner.JobAssignment) {
	var payload struct {
		Op      string                    `json:"op"`
		Request computeruse.ActionRequest `json:"request"`
	}
	_ = json.Unmarshal([]byte(job.Text), &payload)
	var out any
	var err error
	switch payload.Op {
	case "status":
		out = a.computer.Status(ctx)
	case "screenshot":
		out, err = a.computer.Screenshot(ctx)
	case "action":
		out, err = a.computer.PerformAction(ctx, payload.Request)
	default:
		err = fmt.Errorf("unsupported computer op: %s", payload.Op)
	}
	raw, _ := json.Marshal(out)
	batch := runner.JobEventBatch{JobID: job.JobID, Data: raw, Done: true}
	if err != nil {
		batch.Error = err.Error()
	}
	a.postJobBatch(ctx, batch)
}

func (a *runnerAgent) executeTurnJob(parent context.Context, job runner.JobAssignment) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()

	job.Request.WorkDir = a.botWorkDir(job)

	var bufMu sync.Mutex
	var buf []providers.StreamEvent
	flush := func(done bool, res *providers.TurnExecutionOutput, err error) {
		bufMu.Lock()
		events := buf
		buf = nil
		bufMu.Unlock()
		batch := runner.JobEventBatch{
			JobID:  job.JobID,
			Events: events,
			Result: res,
			Done:   done,
		}
		if err != nil {
			batch.Error = err.Error()
		}
		a.postJobBatch(context.Background(), batch)
	}

	stopTicker := make(chan struct{})
	go func() {
		t := time.NewTicker(150 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stopTicker:
				return
			case <-t.C:
				bufMu.Lock()
				hasEvents := len(buf) > 0
				bufMu.Unlock()
				if hasEvents {
					flush(false, nil, nil)
				}
			}
		}
	}()

	out, err := a.mgr.RunTurnWithFailover(ctx, providers.TurnExecutionInput{
		Primary:  job.Primary,
		Accounts: job.Accounts,
		Backups:  job.Backups,
		Request:  job.Request,
	}, func(ev providers.StreamEvent) {
		bufMu.Lock()
		buf = append(buf, ev)
		bufMu.Unlock()
	})
	close(stopTicker)
	flush(true, &out, err)
}

// Paths are relative to the workspace; a leading slash denotes its root.
func workspaceRelativePath(rel string) (string, error) {
	rel = strings.TrimLeft(strings.TrimSpace(rel), "/")
	if rel == "" {
		return ".", nil
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("path escapes workspace")
	}
	return filepath.Clean(rel), nil
}

func safeListDir(root, rel string) ([]map[string]any, error) {
	name, err := workspaceRelativePath(rel)
	if err != nil {
		return nil, err
	}
	scope, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	// Root.FS keeps resolution confined even when a symlink changes.
	items, err := fs.ReadDir(scope.FS(), name)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		info, _ := it.Info()
		size := int64(0)
		mod := time.Time{}
		if info != nil {
			size = info.Size()
			mod = info.ModTime().UTC()
		}
		out = append(out, map[string]any{
			"name":     it.Name(),
			"is_dir":   it.IsDir(),
			"size":     size,
			"modified": mod,
		})
	}
	return out, nil
}

func safeReadFile(root, rel string, maxBytes int64) ([]byte, error) {
	name, err := workspaceRelativePath(rel)
	if err != nil {
		return nil, err
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("invalid file read limit")
	}
	scope, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	info, err := scope.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	f, err := scope.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func readGitDiff(ctx context.Context, root string) map[string]any {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stOut, stErr := exec.CommandContext(cctx, "git", "-C", root, "status", "--porcelain").CombinedOutput()
	if stErr != nil {
		return map[string]any{"is_repo": false}
	}
	diffOut, _ := exec.CommandContext(cctx, "git", "-C", root, "diff").CombinedOutput()
	return map[string]any{
		"is_repo": true,
		"status":  string(stOut),
		"diff":    string(diffOut),
	}
}

func validRunnerOrigin(raw string) bool {
	if !aitoken.ValidEndpoint(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Path == "" && u.RawPath == ""
}
