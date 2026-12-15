package providers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// TurnExecutionInput bundles primary target, account pool, backup models, and turn request.
type TurnExecutionInput struct {
	Primary  ProviderTarget
	Accounts []AccountConfig // same-provider pool (up to 20)
	AllAccts map[string]AccountConfig
	Backups  []BackupModel
	Request  TurnRequest
}

// TurnExecutionOutput includes which candidate ultimately succeeded.
type TurnExecutionOutput struct {
	Result       TurnResult
	UsedTarget   ProviderTarget
	FailoverFrom *ProviderTarget
}

type providerCircuitState struct {
	failures int
	openAt   time.Time
}

// CircuitBreaker tracks consecutive transient failures per provider and temporarily opens to prevent cascading timeouts.
type CircuitBreaker struct {
	mu        sync.Mutex
	states    map[string]*providerCircuitState
	threshold int
	cooldown  time.Duration
	now       func() time.Time
}

func NewCircuitBreaker(threshold int, cooldown time.Duration) *CircuitBreaker {
	if threshold <= 0 {
		threshold = 3
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &CircuitBreaker{
		states:    make(map[string]*providerCircuitState),
		threshold: threshold,
		cooldown:  cooldown,
		now:       time.Now,
	}
}

func (cb *CircuitBreaker) AllowAttempt(providerID string) bool {
	if cb == nil {
		return true
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	st, ok := cb.states[providerID]
	if !ok || st.openAt.IsZero() {
		return true
	}
	if cb.now().Sub(st.openAt) >= cb.cooldown {
		// Half-open: permit single probe
		return true
	}
	return false
}

func (cb *CircuitBreaker) IsOpen(providerID string) bool {
	return !cb.AllowAttempt(providerID)
}

func (cb *CircuitBreaker) RecordSuccess(providerID string) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	delete(cb.states, providerID)
}

func (cb *CircuitBreaker) RecordFailure(providerID string) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	st, ok := cb.states[providerID]
	if !ok {
		st = &providerCircuitState{}
		cb.states[providerID] = st
	}
	st.failures++
	if st.failures >= cb.threshold {
		st.openAt = cb.now()
	}
}

// Manager coordinates all local provider drivers, failover, and active turn steering/interruption.
type Manager struct {
	Registry     *Registry
	RuntimeMgr   *RuntimeManager
	Failover     *FailoverGate
	Breaker      *CircuitBreaker
	drivers      map[string]Driver
	mu           sync.Mutex
	activeDriver map[string]string // sessionKey -> providerID
}

// NewManager constructs a ready-to-use Manager rooted at dataDir.
func NewManager(dataDir string) *Manager {
	reg := NewRegistry(dataDir)
	rm := NewRuntimeManager(dataDir)
	m := &Manager{
		Registry:     reg,
		RuntimeMgr:   rm,
		Failover:     NewFailoverGate(),
		Breaker:      NewCircuitBreaker(3, 30*time.Second),
		activeDriver: make(map[string]string),
	}
	m.drivers = map[string]Driver{
		ProviderCodex:        NewCodexDriver(reg),
		ProviderClaude:       NewClaudeDriver(reg),
		ProviderAntigravity:  NewACPDriver(ProviderAntigravity, reg),
		ProviderGrok:         NewACPDriver(ProviderGrok, reg),
		ProviderOpenCode:     NewACPDriver(ProviderOpenCode, reg),
		ProviderCursor:       NewACPDriver(ProviderCursor, reg),
		ProviderCline:        NewACPDriver(ProviderCline, reg),
		ProviderKimi:         NewACPDriver(ProviderKimi, reg),
		ProviderDevin:        NewACPDriver(ProviderDevin, reg),
		ProviderCopilot:      NewACPDriver(ProviderCopilot, reg),
		ProviderMistral:      NewACPDriver(ProviderMistral, reg),
		ProviderHermes:       NewACPDriver(ProviderHermes, reg),
		ProviderCustomACP:    NewACPDriver(ProviderCustomACP, reg),
		ProviderOpenAICompat: NewOpenAICompatDriver(),
	}
	return m
}

// Driver returns the concrete Driver for a provider ID.
func (m *Manager) Driver(providerID string) (Driver, bool) {
	if m == nil {
		return nil, false
	}
	d, ok := m.drivers[providerID]
	return d, ok
}

// DetectAll inspects every built-in CLI/endpoint driver concurrently or sequentially.
func (m *Manager) DetectAll(ctx context.Context) []ProviderDetection {
	if m == nil {
		return nil
	}
	order := []string{
		ProviderCodex, ProviderClaude, ProviderAntigravity,
		ProviderGrok, ProviderOpenCode, ProviderCursor, ProviderCline,
		ProviderKimi, ProviderDevin, ProviderCopilot, ProviderMistral, ProviderHermes,
		ProviderOpenAICompat, ProviderCustomACP,
	}
	out := make([]ProviderDetection, 0, len(order))
	for _, id := range order {
		if d, ok := m.drivers[id]; ok {
			out = append(out, d.Detect(ctx))
		}
	}
	return out
}

func resolveAccount(all map[string]AccountConfig, pool []AccountConfig, providerID, accountID string) AccountConfig {
	if accountID == "" {
		accountID = "default"
	}
	if all != nil {
		if a, ok := all[providerID+"\x00"+accountID]; ok {
			return a
		}
	}
	for _, a := range pool {
		if a.ProviderID == providerID && a.ID == accountID {
			return a
		}
	}
	return AccountConfig{
		ProviderID: providerID,
		ID:         accountID,
		Label:      accountID,
		Enabled:    true,
	}
}

// RunTurnWithFailover runs a turn on the primary target and automatically fails over
// to backup accounts or backup models ONLY if a failure occurs before any visible text
// or tool execution (`!res.Acted`).
func (m *Manager) RunTurnWithFailover(
	ctx context.Context,
	in TurnExecutionInput,
	emit func(StreamEvent),
) (TurnExecutionOutput, error) {
	if m == nil {
		return TurnExecutionOutput{}, errors.New("provider manager unavailable")
	}
	candidates := m.Failover.BuildCandidateList(in.Primary, in.Accounts, in.Backups)
	// Prioritize candidates whose circuit breaker is not open.
	var closedFirst, openFallback []ProviderTarget
	for _, c := range candidates {
		if m.Breaker == nil || m.Breaker.AllowAttempt(c.ProviderID) {
			closedFirst = append(closedFirst, c)
		} else {
			openFallback = append(openFallback, c)
		}
	}
	if len(closedFirst) > 0 {
		candidates = append(closedFirst, openFallback...)
	}

	var lastErr error
	for idx, cand := range candidates {
		drv, ok := m.drivers[cand.ProviderID]
		if !ok {
			lastErr = fmt.Errorf("unsupported provider %q", cand.ProviderID)
			continue
		}
		acct := resolveAccount(in.AllAccts, in.Accounts, cand.ProviderID, cand.AccountID)
		req := in.Request
		req.Model = cand.ModelID
		if cand.Effort != "" {
			req.Effort = cand.Effort
		}
		// Never reuse a native session ID from a different provider/account.
		if idx > 0 && (cand.ProviderID != in.Primary.ProviderID || cand.AccountID != in.Primary.AccountID) {
			req.NativeSessionID = ""
		}

		var res TurnResult
		var err error
		var capturedCause FailureCause
		var resetsAt = acct.RateLimitUntil

		for transientAttempt := 0; transientAttempt < 2; transientAttempt++ {
			if transientAttempt > 0 {
				select {
				case <-ctx.Done():
					return TurnExecutionOutput{Result: res, UsedTarget: cand}, ctx.Err()
				case <-time.After(120 * time.Millisecond):
				}
			}
			m.mu.Lock()
			m.activeDriver[req.SessionKey] = cand.ProviderID
			m.mu.Unlock()

			capturedCause = ""
			res, err = drv.RunTurn(ctx, acct, req, func(ev StreamEvent) {
				if ev.Type == "error" {
					if ev.FailureCause != "" {
						capturedCause = ev.FailureCause
					}
					if ev.ResetsAt != nil {
						resetsAt = ev.ResetsAt
					}
					// Suppress intermediate pre-action error events when another candidate exists.
					if idx+1 < len(candidates) && FailoverEligible(ClassifyFailure(capturedCause, ev.Error)) {
						return
					}
				}
				if emit != nil {
					emit(ev)
				}
			})

			m.mu.Lock()
			delete(m.activeDriver, req.SessionKey)
			m.mu.Unlock()

			if err == nil {
				break
			}
			c := ClassifyFailure(capturedCause, err.Error())
			if res.Acted || ctx.Err() != nil || (c != FailureNetwork && c != FailureTimeout && c != FailureProviderUnavailable && c != FailureRateLimit) {
				break
			}
		}

		if err == nil {
			m.Failover.RecordSuccess(cand.ProviderID, cand.AccountID, cand.ModelID)
			m.Breaker.RecordSuccess(cand.ProviderID)
			out := TurnExecutionOutput{
				Result:     res,
				UsedTarget: cand,
			}
			if idx > 0 {
				p := in.Primary
				out.FailoverFrom = &p
			}
			return out, nil
		}

		lastErr = err
		cause := ClassifyFailure(capturedCause, err.Error())
		m.Failover.RecordFailure(cand.ProviderID, cand.AccountID, cand.ModelID, cause, resetsAt)
		m.Breaker.RecordFailure(cand.ProviderID)
		if res.Acted || !FailoverEligible(cause) || ctx.Err() != nil {
			return TurnExecutionOutput{Result: res, UsedTarget: cand}, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no ready provider candidate")
	}
	return TurnExecutionOutput{}, lastErr
}

// Steer sends a live mid-turn steering prompt to whichever driver is currently executing sessionKey.
func (m *Manager) Steer(ctx context.Context, sessionKey, text string) error {
	if m == nil {
		return errors.New("provider manager unavailable")
	}
	m.mu.Lock()
	prov := m.activeDriver[sessionKey]
	m.mu.Unlock()
	if prov == "" {
		return errors.New("no active turn for session")
	}
	drv, ok := m.drivers[prov]
	if !ok {
		return errors.New("active driver not found")
	}
	return drv.Steer(ctx, sessionKey, text)
}

// Interrupt cancels the active turn for sessionKey across any driver.
func (m *Manager) Interrupt(ctx context.Context, sessionKey string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	prov := m.activeDriver[sessionKey]
	m.mu.Unlock()
	if prov != "" {
		if drv, ok := m.drivers[prov]; ok {
			return drv.Interrupt(ctx, sessionKey)
		}
	}
	for _, drv := range m.drivers {
		_ = drv.CloseSession(ctx, sessionKey)
	}
	return nil
}

// Compact triggers context compaction or session handoff on the target driver.
func (m *Manager) Compact(ctx context.Context, acct AccountConfig, sessionKey, nativeSessionID, workDir string) (string, error) {
	if m == nil {
		return nativeSessionID, errors.New("provider manager unavailable")
	}
	drv, ok := m.drivers[acct.ProviderID]
	if !ok {
		return "", nil
	}
	return drv.Compact(ctx, acct, sessionKey, nativeSessionID, workDir)
}

// Shutdown cleanly closes all active provider processes.
// CloseSession releases any provider-native session associated with a
// conversation key. Used when per-task MCP credentials are about to expire:
// an idle native process must not retain the revoked transport identity.
func (m *Manager) CloseSession(ctx context.Context, sessionKey string) error {
	if m == nil || sessionKey == "" {
		return nil
	}
	m.mu.Lock()
	delete(m.activeDriver, sessionKey)
	drivers := make([]Driver, 0, len(m.drivers))
	for _, drv := range m.drivers {
		drivers = append(drivers, drv)
	}
	m.mu.Unlock()
	var firstErr error
	for _, drv := range drivers {
		if err := drv.CloseSession(ctx, sessionKey); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) Shutdown(ctx context.Context) error {
	if m == nil {
		return nil
	}
	var firstErr error
	for _, drv := range m.drivers {
		if err := drv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
