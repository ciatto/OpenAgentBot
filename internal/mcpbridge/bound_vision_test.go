package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundVisionRegistryExactTaskAndRevoke(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	var reg BoundVisionRegistry
	binding := VisionTaskBinding{Workspace: "workspace", Subject: "subject", Session: "session", Task: "task", Agent: "agent", Channel: "channel", Thread: "thread"}
	var verified atomic.Int32
	verify := func(context.Context) error { verified.Add(1); return nil }
	approved := syntheticVisionApproval()
	// Only the fixture verifies registry admission. A worker is not executed.
	if err = reg.Stage(context.Background(), binding, approved, "/synthetic/worker", verify); err != nil {
		t.Fatal(err)
	}
	other := binding
	other.Session = "other"
	s, err := reg.CreateTaskSession(b, SessionOptions{}, other)
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := b.lookupRoute("Bearer " + s.Token)
	if _, ok := rt.catalog.resolve(localVisionTool); ok {
		t.Fatal("foreign session inherited approval")
	}
	s.Close()
	if err = reg.Stage(context.Background(), binding, approved, "/synthetic/worker", verify); err == nil {
		t.Fatal("duplicate approval")
	}
	reg.Revoke(binding)
	s, err = reg.CreateTaskSession(b, SessionOptions{}, binding)
	if err != nil {
		t.Fatal(err)
	}
	rt, _ = b.lookupRoute("Bearer " + s.Token)
	if _, ok := rt.catalog.resolve(localVisionTool); ok {
		t.Fatal("revoked grant advertised")
	}
	s.Close()
	if verified.Load() != 2 {
		t.Fatal("authority not revalidated on registration")
	}
	approved.ExpiresAt = time.Now().Add(-time.Second)
	if reg.Stage(context.Background(), binding, approved, "/synthetic/worker", verify) == nil {
		t.Fatal("expired grant accepted")
	}
}

func TestBoundVisionRevalidatesBeforeWorkerAndConsumes(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	var reg BoundVisionRegistry
	binding := VisionTaskBinding{Workspace: "workspace", Subject: "subject", Session: "session", Task: "task", Agent: "agent", Channel: "channel", Thread: "thread"}
	var checks atomic.Int32
	verify := func(context.Context) error {
		if checks.Add(1) > 1 {
			return errors.New("device revoked")
		}
		return nil
	}
	// Deliberately nonfunctional executable; the verifier must deny before
	// exec. A returned process error would fail this assertion.
	exe := filepath.Join(t.TempDir(), "not-a-worker")
	if err = os.WriteFile(exe, []byte("not an executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = reg.Stage(context.Background(), binding, syntheticVisionApproval(), exe, verify); err != nil {
		t.Fatal(err)
	}
	s, err := reg.CreateTaskSession(b, SessionOptions{}, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rt, _ := b.lookupRoute("Bearer " + s.Token)
	res := rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`))
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "authorization_required" {
		t.Fatal("revoked authority reached worker")
	}
	res = rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`))
	if !res.IsError || res.Content[0].Text != "consent_required" || checks.Load() != 2 {
		t.Fatal("consumed authority reused")
	}
	again, err := reg.CreateTaskSession(b, SessionOptions{}, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	rt, _ = b.lookupRoute("Bearer " + again.Token)
	if _, ok := rt.catalog.resolve(localVisionTool); ok {
		t.Fatal("approval inherited by next session")
	}
}

func TestBoundVisionRevokeAfterAttach(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	var reg BoundVisionRegistry
	binding := VisionTaskBinding{Workspace: "workspace", Subject: "subject", Session: "session", Task: "task", Agent: "agent", Channel: "channel", Thread: "thread"}
	var checks atomic.Int32
	verify := func(context.Context) error { checks.Add(1); return nil }
	exe := filepath.Join(t.TempDir(), "not-a-worker")
	if err = os.WriteFile(exe, []byte("not an executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = reg.Stage(context.Background(), binding, syntheticVisionApproval(), exe, verify); err != nil {
		t.Fatal(err)
	}
	s, err := reg.CreateTaskSession(b, SessionOptions{}, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = reg.Stage(context.Background(), binding, syntheticVisionApproval(), exe, verify); err == nil {
		t.Fatal("active binding overwritten")
	}
	reg.Revoke(binding)
	rt, _ := b.lookupRoute("Bearer " + s.Token)
	res := rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`))
	if !res.IsError || res.Content[0].Text != "authorization_required" {
		t.Fatal("revoked attached session reached worker")
	}
	if checks.Load() != 2 {
		t.Fatal("revoked invocation revalidated or executed")
	}
}

func TestBoundVisionRevokeDuringVerification(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	var reg BoundVisionRegistry
	binding := VisionTaskBinding{Workspace: "workspace", Subject: "subject", Session: "session", Task: "task", Agent: "agent", Channel: "channel", Thread: "thread"}
	var checks atomic.Int32
	started := make(chan struct{})
	verify := func(ctx context.Context) error {
		if checks.Add(1) == 1 {
			return nil
		}
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	exe := filepath.Join(t.TempDir(), "not-a-worker")
	if err = os.WriteFile(exe, []byte("not an executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = reg.Stage(context.Background(), binding, syntheticVisionApproval(), exe, verify); err != nil {
		t.Fatal(err)
	}
	s, err := reg.CreateTaskSession(b, SessionOptions{}, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rt, _ := b.lookupRoute("Bearer " + s.Token)
	done := make(chan ToolResult, 1)
	go func() { done <- rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`)) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("verification not started")
	}
	reg.Revoke(binding)
	select {
	case result := <-done:
		if !result.IsError || result.Content[0].Text != "authorization_required" {
			t.Fatal("revoked verification reached worker")
		}
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel verification")
	}
}
