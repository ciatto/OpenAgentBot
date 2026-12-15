package providers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type stubFailingDriver struct {
	id         string
	attempts   int
	failErr    error
	succeedAt  int
	mu         sync.Mutex
	responseOK string
}

func (s *stubFailingDriver) ID() string { return s.id }
func (s *stubFailingDriver) Detect(context.Context) ProviderDetection {
	return ProviderDetection{ProviderID: s.id, Installed: true, LoggedIn: true}
}
func (s *stubFailingDriver) AccountStatus(context.Context, AccountConfig) (AccountStatus, error) {
	return AccountStatus{LoggedIn: true}, nil
}
func (s *stubFailingDriver) StartSignIn(context.Context, AccountConfig, string) (SignInResult, error) {
	return SignInResult{}, nil
}
func (s *stubFailingDriver) ListModels(context.Context, AccountConfig) ([]ModelOption, error) {
	return nil, nil
}
func (s *stubFailingDriver) Compact(context.Context, AccountConfig, string, string, string) (string, error) {
	return "", nil
}
func (s *stubFailingDriver) Steer(context.Context, string, string) error { return nil }
func (s *stubFailingDriver) Interrupt(context.Context, string) error     { return nil }
func (s *stubFailingDriver) CloseSession(context.Context, string) error  { return nil }
func (s *stubFailingDriver) Shutdown(context.Context) error              { return nil }

func (s *stubFailingDriver) RunTurn(_ context.Context, _ AccountConfig, _ TurnRequest, _ func(StreamEvent)) (TurnResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	if s.succeedAt > 0 && s.attempts >= s.succeedAt {
		return TurnResult{Text: s.responseOK}, nil
	}
	return TurnResult{Acted: false}, s.failErr
}

func TestCircuitBreakerAndTransientRetry(t *testing.T) {
	cb := NewCircuitBreaker(3, 5*time.Second)
	for i := 0; i < 3; i++ {
		if !cb.AllowAttempt("codex") {
			t.Fatalf("expected breaker closed before threshold at attempt %d", i)
		}
		cb.RecordFailure("codex")
	}
	if !cb.IsOpen("codex") {
		t.Fatalf("expected circuit breaker open after 3 failures")
	}
	cb.RecordSuccess("codex")
	if cb.IsOpen("codex") {
		t.Fatalf("expected breaker reset after RecordSuccess")
	}

	// Test Manager transient retry succeeds on 2nd attempt + failover across open circuit
	drvA := &stubFailingDriver{id: "drv_a", failErr: errors.New("connection refused"), succeedAt: 2, responseOK: "recovered_on_retry"}
	drvB := &stubFailingDriver{id: "drv_b", succeedAt: 1, responseOK: "backup_ok"}
	mgr := &Manager{
		Failover:     NewFailoverGate(),
		Breaker:      NewCircuitBreaker(2, 30*time.Second),
		activeDriver: make(map[string]string),
		drivers:      map[string]Driver{"drv_a": drvA, "drv_b": drvB},
	}

	out, err := mgr.RunTurnWithFailover(context.Background(), TurnExecutionInput{
		Primary: ProviderTarget{ProviderID: "drv_a", AccountID: "default", ModelID: "m1"},
		Backups: []BackupModel{{ProviderID: "drv_b", AccountID: "default", ModelID: "m2"}},
		Request: TurnRequest{SessionKey: "s1", Prompt: "hello"},
	}, nil)
	if err != nil || out.Result.Text != "recovered_on_retry" || drvA.attempts != 2 {
		t.Fatalf("expected transient retry recovery, got text=%q err=%v attempts=%d", out.Result.Text, err, drvA.attempts)
	}

	// Trip drv_a breaker and verify mgr skips directly to drv_b
	mgr.Breaker.RecordFailure("drv_a")
	mgr.Breaker.RecordFailure("drv_a")
	out2, err2 := mgr.RunTurnWithFailover(context.Background(), TurnExecutionInput{
		Primary: ProviderTarget{ProviderID: "drv_a", AccountID: "default", ModelID: "m1"},
		Backups: []BackupModel{{ProviderID: "drv_b", AccountID: "default", ModelID: "m2"}},
		Request: TurnRequest{SessionKey: "s2", Prompt: "hello"},
	}, nil)
	if err2 != nil || out2.UsedTarget.ProviderID != "drv_b" {
		t.Fatalf("expected breaker to route straight to drv_b, got %+v err=%v", out2, err2)
	}
}
