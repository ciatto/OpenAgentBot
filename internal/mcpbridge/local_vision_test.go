package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func syntheticVisionApproval() LocalVisionApproval {
	return LocalVisionApproval{
		Proof: strings.Repeat("ab", 32), RouterBearer: "synthetic-only", Subject: "usr_fixture", Organization: "org_fixture",
		Model: "fixture/vision", Question: "synthetic question", ExpiresAt: time.Now().Add(10 * time.Second),
	}
}

func TestLocalVisionSessionOneShotIsolation(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	var calls atomic.Int32
	s, err := b.createLocalVisionSession(SessionOptions{SessionName: "local"}, syntheticVisionApproval(), func(_ context.Context, wire []byte) (ToolResult, error) {
		calls.Add(1)
		var payload map[string]any
		if json.Unmarshal(wire, &payload) != nil || payload["model"] != "fixture/vision" || payload["bearer"] != "synthetic-only" {
			t.Fatal("wrong local worker grant")
		}
		return TextResult("synthetic answer", nil, false), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := b.CreateSession(SessionOptions{SessionName: "other"})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	rt, ok := b.lookupRoute("Bearer " + s.Token)
	if !ok {
		t.Fatal("missing route")
	}
	rtOther, _ := b.lookupRoute("Bearer " + other.Token)
	if !rtOther.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`)).IsError {
		t.Fatal("cross-session tool leaked")
	}
	if !rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{"model":"override"}`)).IsError {
		t.Fatal("override accepted")
	}
	if calls.Load() != 0 {
		t.Fatal("invalid call dispatched")
	}
	res := rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`))
	if res.IsError || res.Content[0].Text != "synthetic answer" {
		t.Fatal("valid invocation failed")
	}
	if !rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`)).IsError || calls.Load() != 1 {
		t.Fatal("replay accepted")
	}
	s.Close()
	if _, ok = b.lookupRoute("Bearer " + s.Token); ok {
		t.Fatal("session not revoked")
	}
}

func TestLocalVisionCloseCancelsInflight(t *testing.T) {
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	started := make(chan struct{})
	finished := make(chan ToolResult, 1)
	s, err := b.createLocalVisionSession(SessionOptions{}, syntheticVisionApproval(), func(ctx context.Context, _ []byte) (ToolResult, error) {
		close(started)
		<-ctx.Done()
		return ToolResult{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := b.lookupRoute("Bearer " + s.Token)
	go func() { finished <- rt.dispatch(context.Background(), localVisionTool, json.RawMessage(`{}`)) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker not started")
	}
	s.Close()
	select {
	case res := <-finished:
		if !res.IsError {
			t.Fatal("cancelled call succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("worker not cancelled")
	}
}

func TestLocalVisionWorkerProcessContract(t *testing.T) {
	executable := os.Getenv("PLUGAVEL_TEST_WORKER")
	if executable == "" {
		t.Skip("requires compiled isolated Rust test worker")
	}
	b, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	approved := syntheticVisionApproval()
	// Invalid alias is intentionally rejected before catalog lookup/network.
	approved.Model = "pool/chat"
	s, err := b.CreateLocalVisionSession(SessionOptions{}, approved, executable)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	call := func() ToolResult {
		req, err := http.NewRequest(http.MethodPost, s.URL, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plugavel_browser_analyze","arguments":{}}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+s.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			Result ToolResult `json:"result"`
		}
		if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Result
	}
	first := call()
	if !first.IsError || len(first.Content) != 1 || first.Content[0].Text != "invalid_selection" {
		t.Fatal("worker protocol mismatch")
	}
	second := call()
	if !second.IsError || len(second.Content) != 1 || second.Content[0].Text != "consent_required" {
		t.Fatal("worker replay accepted")
	}
}
