package providers

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// FailureCause classifies provider failures so FailoverGate can decide whether
// to rotate accounts or fail over to a backup model before any turn output.
type FailureCause string

const (
	FailureUnknown             FailureCause = "unknown"
	FailureRateLimit           FailureCause = "rate_limit"
	FailureUsageLimit          FailureCause = "usage_limit"
	FailureBilling             FailureCause = "billing"
	FailureProviderUnavailable FailureCause = "provider_unavailable"
	FailureAuthentication      FailureCause = "authentication"
	FailureNetwork             FailureCause = "network"
	FailureTimeout             FailureCause = "timeout"
)

const transientHoldDuration = 10 * time.Minute

// ClassifyFailure inspects an error message or hint into a canonical FailureCause.
func ClassifyFailure(hint FailureCause, message string) FailureCause {
	if hint != "" && hint != FailureUnknown {
		return hint
	}
	m := strings.ToLower(strings.TrimSpace(message))
	if m == "" {
		return FailureUnknown
	}
	switch {
	case strings.Contains(m, "usage limit reached") ||
		strings.Contains(m, "usage_limit") ||
		strings.Contains(m, "plan limit") ||
		strings.Contains(m, "quota exceeded") ||
		strings.Contains(m, "quota reached") ||
		strings.Contains(m, "insufficient_quota"):
		return FailureUsageLimit
	case strings.Contains(m, "rate limit") ||
		strings.Contains(m, "rate_limit") ||
		strings.Contains(m, "429") ||
		strings.Contains(m, "too many requests"):
		return FailureRateLimit
	case strings.Contains(m, "billing") ||
		strings.Contains(m, "credit") && strings.Contains(m, "exhaust") ||
		strings.Contains(m, "payment required") ||
		strings.Contains(m, "402"):
		return FailureBilling
	case strings.Contains(m, "unauthenticated") ||
		strings.Contains(m, "auth required") ||
		strings.Contains(m, "authentication") ||
		strings.Contains(m, "invalid api key") ||
		strings.Contains(m, "401") ||
		strings.Contains(m, "not logged in"):
		return FailureAuthentication
	case strings.Contains(m, "overloaded") ||
		strings.Contains(m, "service unavailable") ||
		strings.Contains(m, "502") ||
		strings.Contains(m, "503") ||
		strings.Contains(m, "504") ||
		strings.Contains(m, "model unavailable") ||
		strings.Contains(m, "capacity"):
		return FailureProviderUnavailable
	case strings.Contains(m, "deadline exceeded") ||
		strings.Contains(m, "timed out") ||
		strings.Contains(m, "timeout"):
		return FailureTimeout
	case strings.Contains(m, "connection refused") ||
		strings.Contains(m, "connection reset") ||
		strings.Contains(m, "eof") ||
		strings.Contains(m, "network") ||
		strings.Contains(m, "dial tcp") ||
		strings.Contains(m, "no such host"):
		return FailureNetwork
	default:
		return FailureUnknown
	}
}

// FailoverEligible reports whether a cause warrants silent pre-action failover.
func FailoverEligible(cause FailureCause) bool {
	switch cause {
	case FailureRateLimit, FailureUsageLimit, FailureBilling, FailureProviderUnavailable, FailureAuthentication, FailureNetwork, FailureTimeout:
		return true
	}
	return false
}

// ProviderTarget identifies one concrete (provider, account, model, effort) choice.
type ProviderTarget struct {
	ProviderID string `json:"provider_id"`
	AccountID  string `json:"account_id"`
	ModelID    string `json:"model_id"`
	Effort     string `json:"effort,omitempty"`
}

type holdEntry struct {
	cause  FailureCause
	reason string
	until  time.Time
}

// FailoverGate tracks temporary cooldowns for accounts and backup models and
// chooses the next ready candidate when a primary hits a limit or transient error.
type FailoverGate struct {
	mu    sync.Mutex
	holds map[string]holdEntry
	now   func() time.Time
}

// NewFailoverGate constructs a FailoverGate using wall-clock time.
func NewFailoverGate() *FailoverGate {
	return &FailoverGate{
		holds: make(map[string]holdEntry),
		now:   time.Now,
	}
}

func holdKey(providerID, accountID, modelID string) string {
	return strings.TrimSpace(providerID) + "\x00" + strings.TrimSpace(accountID) + "\x00" + strings.TrimSpace(modelID)
}

func accountHoldKey(providerID, accountID string) string {
	return strings.TrimSpace(providerID) + "\x00" + strings.TrimSpace(accountID) + "\x00*"
}

// RecordFailure places a model or account on temporary hold.
func (g *FailoverGate) RecordFailure(providerID, accountID, modelID string, cause FailureCause, resetsAt *time.Time) {
	if g == nil || !FailoverEligible(cause) {
		return
	}
	now := g.now()
	until := now.Add(transientHoldDuration)
	if resetsAt != nil && resetsAt.After(now) {
		until = *resetsAt
	}
	if accountID == "" {
		accountID = "default"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if cause == FailureAuthentication || cause == FailureBilling || cause == FailureUsageLimit && modelID == "" {
		g.holds[accountHoldKey(providerID, accountID)] = holdEntry{
			cause:  cause,
			reason: string(cause),
			until:  until,
		}
		return
	}
	g.holds[holdKey(providerID, accountID, modelID)] = holdEntry{
		cause:  cause,
		reason: string(cause),
		until:  until,
	}
}

// RecordSuccess clears holds on the given (provider, account, model).
func (g *FailoverGate) RecordSuccess(providerID, accountID, modelID string) {
	if g == nil {
		return
	}
	if accountID == "" {
		accountID = "default"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.holds, holdKey(providerID, accountID, modelID))
	delete(g.holds, accountHoldKey(providerID, accountID))
}

// ClearAccount clears all holds associated with an account (e.g. after sign-in or reset).
func (g *FailoverGate) ClearAccount(providerID, accountID string) {
	if g == nil {
		return
	}
	if accountID == "" {
		accountID = "default"
	}
	prefix := strings.TrimSpace(providerID) + "\x00" + strings.TrimSpace(accountID) + "\x00"
	g.mu.Lock()
	defer g.mu.Unlock()
	for k := range g.holds {
		if strings.HasPrefix(k, prefix) {
			delete(g.holds, k)
		}
	}
}

// IsHeld reports whether a specific (provider, account, model) is currently cooled down.
func (g *FailoverGate) IsHeld(providerID, accountID, modelID string) (bool, string, time.Time) {
	if g == nil {
		return false, "", time.Time{}
	}
	if accountID == "" {
		accountID = "default"
	}
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, key := range []string{accountHoldKey(providerID, accountID), holdKey(providerID, accountID, modelID)} {
		entry, ok := g.holds[key]
		if !ok {
			continue
		}
		if !now.Before(entry.until) {
			delete(g.holds, key)
			continue
		}
		return true, entry.reason, entry.until
	}
	return false, "", time.Time{}
}

// BuildCandidateList returns ordered execution candidates:
// 1. Primary (provider, primaryAccount, model, effort)
// 2. Other enabled accounts for the same provider (multi-account pool rotation, up to 20)
// 3. Configured backup models (up to 8) across providers/accounts
func (g *FailoverGate) BuildCandidateList(
	primary ProviderTarget,
	sameProviderAccounts []AccountConfig,
	backups []BackupModel,
) []ProviderTarget {
	if primary.AccountID == "" {
		primary.AccountID = "default"
	}
	seen := make(map[string]struct{})
	candidates := make([]ProviderTarget, 0, 1+len(sameProviderAccounts)+len(backups))
	add := func(t ProviderTarget) {
		if strings.TrimSpace(t.ProviderID) == "" {
			return
		}
		if t.AccountID == "" {
			t.AccountID = "default"
		}
		k := holdKey(t.ProviderID, t.AccountID, t.ModelID)
		if _, dup := seen[k]; dup {
			return
		}
		if held, _, _ := g.IsHeld(t.ProviderID, t.AccountID, t.ModelID); held {
			return
		}
		seen[k] = struct{}{}
		candidates = append(candidates, t)
	}

	add(primary)
	for i, acct := range sameProviderAccounts {
		if i >= MaxAccountsPerProvider {
			break
		}
		if !acct.Enabled || acct.ID == primary.AccountID {
			continue
		}
		if acct.RateLimitUntil != nil && acct.RateLimitUntil.After(g.now()) {
			continue
		}
		add(ProviderTarget{
			ProviderID: primary.ProviderID,
			AccountID:  acct.ID,
			ModelID:    primary.ModelID,
			Effort:     primary.Effort,
		})
	}
	for i, b := range backups {
		if i >= MaxBackupModelsPerBot {
			break
		}
		acctID := strings.TrimSpace(b.AccountID)
		if acctID == "" {
			acctID = "default"
		}
		effort := strings.TrimSpace(b.Effort)
		if effort == "" {
			effort = primary.Effort
		}
		add(ProviderTarget{
			ProviderID: strings.TrimSpace(b.ProviderID),
			AccountID:  acctID,
			ModelID:    strings.TrimSpace(b.ModelID),
			Effort:     effort,
		})
	}
	if len(candidates) == 0 {
		// Always return primary as final fallback if everything is on hold so caller
		// surfaces the live diagnostic instead of silently dropping the turn.
		return []ProviderTarget{primary}
	}
	return candidates
}

// FormatHoldError formats a concise human-readable hold message.
func FormatHoldError(target ProviderTarget, reason string, until time.Time) string {
	return fmt.Sprintf("provider=%s account=%s model=%s held (%s) until %s",
		target.ProviderID, target.AccountID, target.ModelID, reason, until.Format(time.RFC3339))
}
