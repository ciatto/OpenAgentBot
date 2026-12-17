package mcpbridge

import (
	"context"
	"errors"
	"sync"
	"time"
)

// VisionTaskBinding is reconstructed by the trusted host from the authenticated
// actor and exact task. It is never accepted from a tool request.
type VisionTaskBinding struct {
	Workspace, Subject, Session, Task, Agent, Channel, Thread string
}

func (b VisionTaskBinding) valid() bool {
	for _, v := range []string{b.Workspace, b.Subject, b.Session, b.Task, b.Agent, b.Channel, b.Thread} {
		if len(v) == 0 || len(v) > 512 {
			return false
		}
	}
	return true
}

// BoundVisionRegistry owns ephemeral consent between the desktop host and the
// task's real MCP session. Only in-process trusted callers may register.
// No HTTP endpoints, DB persistence, shared credentials or ambient device access.
type BoundVisionRegistry struct {
	mu      sync.Mutex
	pending map[VisionTaskBinding]*pendingVision
	active  map[VisionTaskBinding]*activeVision
}

type activeVision struct {
	cancel context.CancelFunc
	timer  *time.Timer
}

type pendingVision struct {
	approval   LocalVisionApproval
	executable string
	verify     func(context.Context) error
	timer      *time.Timer
}

func (p *pendingVision) clear() {
	p.approval = LocalVisionApproval{}
	p.executable = ""
	p.verify = nil
	if p.timer != nil {
		p.timer.Stop()
	}
}

func (r *BoundVisionRegistry) Stage(ctx context.Context, binding VisionTaskBinding, approval LocalVisionApproval, executable string, verify func(context.Context) error) error {
	now := time.Now()
	if !binding.valid() || verify == nil || executable == "" || !approval.ExpiresAt.After(now) || approval.ExpiresAt.After(now.Add(time.Minute)) {
		return errors.New("invalid bound vision approval")
	}
	if err := verify(ctx); err != nil || ctx.Err() != nil {
		return errors.New("vision authority unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !approval.ExpiresAt.After(time.Now()) {
		return errors.New("vision approval expired")
	}
	if r.pending == nil {
		r.pending = make(map[VisionTaskBinding]*pendingVision)
	}
	if len(r.pending)+len(r.active) >= 32 || r.pending[binding] != nil || r.active[binding] != nil {
		return errors.New("vision approval already staged or capacity reached")
	}
	p := &pendingVision{approval: approval, executable: executable, verify: verify}
	r.pending[binding] = p
	p.timer = time.AfterFunc(time.Until(approval.ExpiresAt), func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.pending[binding] == p {
			delete(r.pending, binding)
			p.clear()
		}
	})
	return nil
}

func (r *BoundVisionRegistry) Revoke(binding VisionTaskBinding) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.pending[binding]; p != nil {
		delete(r.pending, binding)
		p.clear()
	}
	if a := r.active[binding]; a != nil {
		delete(r.active, binding)
		a.cancel()
		a.timer.Stop()
	}
}

// CreateTaskSession consumes a matching approval exactly once; missing
// consent leaves the ordinary task session unchanged. Revalidation runs
// again inside the tool handler before the worker is started.
func (r *BoundVisionRegistry) CreateTaskSession(b *Bridge, opts SessionOptions, binding VisionTaskBinding) (*Session, error) {
	r.mu.Lock()
	p := r.pending[binding]
	if p == nil {
		r.mu.Unlock()
		return b.CreateSession(opts)
	}
	delete(r.pending, binding)
	approved, executable, verify := p.approval, p.executable, p.verify
	p.clear()
	if !approved.ExpiresAt.After(time.Now()) {
		r.mu.Unlock()
		return b.CreateSession(opts)
	}
	authority, cancel := context.WithDeadline(context.Background(), approved.ExpiresAt)
	active := &activeVision{cancel: cancel}
	if r.active == nil {
		r.active = make(map[VisionTaskBinding]*activeVision)
	}
	r.active[binding] = active
	release := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.active[binding] == active {
			delete(r.active, binding)
			active.timer.Stop()
		}
		cancel()
	}
	active.timer = time.AfterFunc(time.Until(approved.ExpiresAt), release)
	r.mu.Unlock()
	previousClose := opts.onClose
	opts.onClose = func() {
		release()
		if previousClose != nil {
			previousClose()
		}
	}
	session, err := b.createBoundVisionSession(opts, approved, executable, verify, authority)
	if err != nil {
		release()
	}
	return session, err
}
