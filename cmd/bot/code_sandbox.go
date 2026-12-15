package main

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// run_python executes CPython 3.12 compiled to WASI inside wazero, in process.
// The guest has no filesystem mounts, no sockets (WASI preview 1 has none),
// no environment variables, a fixed clock source, 256 MiB of linear memory and
// a wall-clock deadline enforced by closing the module. The interpreter binary
// is pinned by SHA-256 so a tampered artifact is refused at load.
const (
	pythonWasmSHA256   = "e5dc5a398b07b54ea8fdb503bf68fb583d533f10ec3f930963e02b9505f7a763"
	pythonMemoryPages  = 4096 // 4096 * 64 KiB = 256 MiB
	pythonMaxOutput    = 24 << 10
	pythonMaxCodeBytes = 60000
	pythonConcurrency  = 2
)

// pythonTimeout is a variable only so tests can exercise the deadline quickly.
var pythonTimeout = 20 * time.Second

type pythonRunResult struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	Truncated  bool   `json:"truncated"`
	DurationMS int64  `json:"duration_ms"`
}

type pythonSandbox struct {
	once    sync.Once
	state   atomic.Int32 // 0 loading, 1 ready, 2 unavailable
	err     error
	runtime wazero.Runtime
	module  wazero.CompiledModule
	slots   chan struct{}
}

var sharedPython = &pythonSandbox{slots: make(chan struct{}, pythonConcurrency)}

func pythonWasmPath() string {
	if path := strings.TrimSpace(os.Getenv("CIATTO_BOT_PYTHON_WASM")); path != "" {
		return path
	}
	return "/app/runtime/python.wasm"
}

func (p *pythonSandbox) load() error {
	p.once.Do(func() {
		binary, err := os.ReadFile(pythonWasmPath())
		if err != nil {
			p.err = errBuiltinUnavailable
			return
		}
		sum := sha256.Sum256(binary)
		if hex.EncodeToString(sum[:]) != pythonWasmSHA256 {
			p.err = errors.New("python sandbox artifact checksum mismatch")
			return
		}
		ctx := context.Background()
		rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
			WithMemoryLimitPages(pythonMemoryPages).
			WithCloseOnContextDone(true))
		if _, err = wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
			p.err = err
			return
		}
		module, err := rt.CompileModule(ctx, binary)
		if err != nil {
			p.err = err
			return
		}
		p.runtime, p.module = rt, module
	})
	if p.err != nil {
		p.state.Store(2)
	} else {
		p.state.Store(1)
	}
	return p.err
}

// pythonSandboxStatus reports readiness for operators without loading it.
func pythonSandboxStatus() string {
	switch sharedPython.state.Load() {
	case 1:
		return "ready"
	case 2:
		return "unavailable"
	}
	return "loading"
}

// Warm compiles the interpreter in the background so the first tool call does
// not pay the multi-second compilation cost.
func warmPythonSandbox() {
	go func() { _ = sharedPython.load() }()
}

type cappedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if remaining := c.limit - c.Len(); remaining > 0 {
		if len(p) > remaining {
			c.Buffer.Write(p[:remaining])
			c.truncated = true
		} else {
			c.Buffer.Write(p)
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	return len(p), nil
}

func runPythonSandbox(ctx context.Context, code string) (pythonRunResult, error) {
	return sharedPython.run(ctx, code)
}

func (p *pythonSandbox) run(ctx context.Context, code string) (pythonRunResult, error) {
	if strings.TrimSpace(code) == "" || len(code) > pythonMaxCodeBytes || strings.ContainsRune(code, 0) {
		return pythonRunResult{}, errInvalid
	}
	if err := p.load(); err != nil {
		return pythonRunResult{}, err
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return pythonRunResult{}, ctx.Err()
	}
	runCtx, cancel := context.WithTimeout(ctx, pythonTimeout)
	defer cancel()
	stdout := &cappedBuffer{limit: pythonMaxOutput}
	stderr := &cappedBuffer{limit: pythonMaxOutput}
	// -I isolates from environment and user site; -S skips site imports;
	// -B avoids bytecode writes. Code arrives on stdin, never via argv.
	config := wazero.NewModuleConfig().
		WithName("").
		WithArgs("python", "-I", "-S", "-B", "-").
		WithStdin(strings.NewReader(code)).
		WithStdout(stdout).
		WithStderr(stderr).
		WithSysWalltime().
		WithSysNanotime().
		WithRandSource(cryptoRandReader{})
	started := time.Now()
	module, err := p.runtime.InstantiateModule(runCtx, p.module, config)
	if module != nil {
		_ = module.Close(context.Background())
	}
	result := pythonRunResult{DurationMS: time.Since(started).Milliseconds()}
	var exit *sys.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && exit.ExitCode() == sys.ExitCodeDeadlineExceeded:
		result.TimedOut, result.ExitCode = true, 124
	case errors.As(err, &exit) && exit.ExitCode() == sys.ExitCodeContextCanceled:
		return pythonRunResult{}, context.Canceled
	case errors.As(err, &exit):
		result.ExitCode = int(exit.ExitCode())
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		result.TimedOut, result.ExitCode = true, 124
	default:
		return pythonRunResult{}, err
	}
	result.Stdout = strings.ToValidUTF8(stdout.String(), "�")
	result.Stderr = trimPythonTraceback(strings.ToValidUTF8(stderr.String(), "�"))
	result.Truncated = stdout.truncated || stderr.truncated
	return result, nil
}

// Keep the actionable tail of a traceback; the head is interpreter frames.
func trimPythonTraceback(stderr string) string {
	stderr = strings.TrimSpace(stderr)
	lines := strings.Split(stderr, "\n")
	if len(lines) > 30 {
		lines = append([]string{"..."}, lines[len(lines)-30:]...)
	}
	return strings.Join(lines, "\n")
}

type cryptoRandReader struct{}

func (cryptoRandReader) Read(p []byte) (int, error) { return cryptorand.Read(p) }
