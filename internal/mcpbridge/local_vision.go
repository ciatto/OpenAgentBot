package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

const localVisionTool = "plugavel_browser_analyze"
const maxVisionWire = 32768
const maxVisionReply = 256 * 1024

// LocalVisionApproval is supplied only by the authenticated desktop host,
// after confirming the exact user, device, conversation, model and question.
// It must never be decoded from an agent/tool request, or sent to a cloud bot.
// The host owns the actual Core identity and pairing checks.
type LocalVisionApproval struct {
	Proof, RouterBearer, Model, Question string
	Subject, Organization                string
	ExpiresAt                            time.Time
}

type visionWorker func(context.Context, []byte) (ToolResult, error)

type localVision struct {
	mu      sync.Mutex
	wire    []byte
	expires time.Time
	cancel  context.CancelFunc
	timer   *time.Timer
	closed  bool
	run     visionWorker
}

// CreateLocalVisionSession adds a one-use local vision tool to the existing
// authenticated loopback MCP bridge. No global catalog or remote extension
// queue changes. The executable path is trusted installation configuration,
// never agent input. The parent sends the approved grant only via stdin.
func (b *Bridge) CreateLocalVisionSession(opts SessionOptions, approved LocalVisionApproval, executable string) (*Session, error) {
	return b.createVerifiedVisionSession(opts, approved, executable, nil)
}

func (b *Bridge) createVerifiedVisionSession(opts SessionOptions, approved LocalVisionApproval, executable string, verify func(context.Context) error) (*Session, error) {
	return b.createBoundVisionSession(opts, approved, executable, verify, context.Background())
}

func (b *Bridge) createBoundVisionSession(opts SessionOptions, approved LocalVisionApproval, executable string, verify func(context.Context) error, authority context.Context) (*Session, error) {
	if !filepath.IsAbs(executable) {
		return nil, errors.New("invalid local vision installation")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, errors.New("local vision worker unavailable")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("local vision worker unavailable")
	}
	return b.createLocalVisionSession(opts, approved, func(ctx context.Context, wire []byte) (ToolResult, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(authority, cancel)
		defer stop()
		if authority.Err() != nil {
			return TextResult("authorization_required", nil, true), nil
		}
		if verify != nil {
			if err := verify(ctx); err != nil || ctx.Err() != nil || authority.Err() != nil {
				return TextResult("authorization_required", nil, true), nil
			}
		}
		cmd := exec.CommandContext(ctx, executable)
		cmd.Env = []string{"HOME=" + home}
		cmd.Stdin = bytes.NewReader(wire)
		cmd.Stderr = io.Discard
		var out boundedVisionReply
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return ToolResult{}, errors.New("vision delivery uncertain")
		}
		defer clear(out.data)
		var reply struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		}
		dec := json.NewDecoder(bytes.NewReader(out.data))
		dec.DisallowUnknownFields()
		if dec.Decode(&reply) != nil || len(reply.Content) != 1 ||
			reply.Content[0].Type != "text" || reply.Content[0].Text == "" {
			return ToolResult{}, errors.New("invalid vision reply")
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			return ToolResult{}, errors.New("invalid vision reply")
		}
		return TextResult(reply.Content[0].Text, nil, reply.IsError), nil
	})
}

type boundedVisionReply struct{ data []byte }

func (w *boundedVisionReply) Write(p []byte) (int, error) {
	if len(p) > maxVisionReply-len(w.data) {
		return 0, errors.New("vision reply too large")
	}
	w.data = append(w.data, p...)
	return len(p), nil
}

func (b *Bridge) createLocalVisionSession(opts SessionOptions, approved LocalVisionApproval, worker visionWorker) (*Session, error) {
	now := time.Now()
	if worker == nil || approved.ExpiresAt.After(now.Add(time.Minute)) || !approved.ExpiresAt.After(now) ||
		len(approved.Proof) != 64 || len(approved.RouterBearer) == 0 || len(approved.RouterBearer) > 8192 ||
		len(approved.Subject) == 0 || len(approved.Subject) > 256 || len(approved.Organization) == 0 || len(approved.Organization) > 256 ||
		len(approved.Model) == 0 || len(approved.Model) > 256 || len(approved.Question) == 0 || len(approved.Question) > 4096 {
		return nil, errors.New("invalid local vision approval")
	}
	for _, c := range []byte(approved.Proof) {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return nil, errors.New("invalid local vision approval")
		}
	}
	for _, tool := range opts.Tools {
		if tool.Name == localVisionTool || tool.QualifiedName() == localVisionTool {
			return nil, errors.New("duplicate local vision tool")
		}
	}
	wire, err := json.Marshal(struct {
		Proof        string `json:"proof"`
		Bearer       string `json:"bearer"`
		Model        string `json:"model"`
		Question     string `json:"question"`
		Expires      int64  `json:"expires_at_ms"`
		Subject      string `json:"subject"`
		Organization string `json:"organization"`
	}{approved.Proof, approved.RouterBearer, approved.Model, approved.Question, approved.ExpiresAt.UnixMilli(), approved.Subject, approved.Organization})
	if err != nil || len(wire) > maxVisionWire {
		clear(wire)
		return nil, errors.New("invalid local vision approval")
	}
	v := &localVision{wire: wire, expires: approved.ExpiresAt, run: worker}
	v.mu.Lock()
	v.timer = time.AfterFunc(time.Until(v.expires), v.close)
	v.mu.Unlock()
	opts.Tools = append(append([]ToolSpec(nil), opts.Tools...), ToolSpec{
		Name: localVisionTool, Direct: true,
		Description: "Analyze one fresh frame of the locally approved browser session using the preapproved model and question. One use; returns text only.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Handler:     v.call,
	})
	previousClose := opts.onClose
	opts.onClose = func() {
		v.close()
		if previousClose != nil {
			previousClose()
		}
	}
	session, err := b.CreateSession(opts)
	if err != nil {
		v.close()
	}
	return session, err
}

func (v *localVision) close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
	clear(v.wire)
	v.wire = nil
	if v.timer != nil {
		v.timer.Stop()
	}
	if v.cancel != nil {
		v.cancel()
	}
}

func (v *localVision) call(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	var obj map[string]json.RawMessage
	if len(args) > 1024 || json.Unmarshal(args, &obj) != nil || obj == nil || len(obj) != 0 {
		return TextResult("invalid_arguments", nil, true), nil
	}
	v.mu.Lock()
	if v.closed || len(v.wire) == 0 || !time.Now().Before(v.expires) {
		v.mu.Unlock()
		return TextResult("consent_required", nil, true), nil
	}
	wire := v.wire
	v.wire = nil // consume before dispatch; no retry even on ambiguous completion
	callCtx, cancel := context.WithDeadline(ctx, v.expires)
	v.cancel = cancel
	v.mu.Unlock()
	defer clear(wire)
	defer cancel()
	result, err := v.run(callCtx, wire)
	if err != nil || callCtx.Err() != nil {
		return TextResult("delivery_uncertain_no_retry", nil, true), nil
	}
	return result, nil
}
