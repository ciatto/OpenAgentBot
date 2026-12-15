package main

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

func TestRuntimeV3BufferPreservesEventOrderAndOwnership(t *testing.T) {
	s := newRuntimeV3Stream()
	if !s.empty() || s.hasDirty() {
		t.Fatal("new stream must be empty and clean")
	}
	tool := providers.ToolCallEvent{ID: "one", Name: "fixture", Status: "running", Arguments: json.RawMessage("{}")}
	s.apply(providers.StreamEvent{Type: "tool_start", ToolCall: &tool})
	s.apply(providers.StreamEvent{Type: "tool_start", ToolCall: &providers.ToolCallEvent{ID: "two", Status: "running"}})
	tool.Status = "completed"
	s.apply(providers.StreamEvent{Type: "tool_done", ToolCall: &tool})
	tool.Arguments[0] = 'x'
	usage := providers.ContextUsage{UsedTokens: 50, WindowTokens: 100, Categories: map[string]int64{"tools": 10}}
	s.apply(providers.StreamEvent{Type: "context_usage", ContextUsage: &usage})
	usage.Categories["tools"] = 100
	s.apply(providers.StreamEvent{Type: "text_delta", Text: "first "})
	s.apply(providers.StreamEvent{Type: "text_delta", Text: "second"})
	s.apply(providers.StreamEvent{Type: "thinking_delta", Thinking: "fixture thought"})
	if s.empty() || !s.hasDirty() {
		t.Fatal("event state was not updated")
	}
	var msg Message
	s.snapshot(&msg, "streaming")
	if msg.Content != "first second" || msg.Thinking != "fixture thought" || msg.Status != "streaming" || s.hasDirty() {
		t.Fatalf("bad snapshot: %+v", msg)
	}
	tools, ctx := s.finalize(providers.TurnResult{Text: "fallback", Thinking: "fallback", ContextUsage: &providers.ContextUsage{UsedTokens: 999}})
	if len(tools) != 2 || tools[0].ID != "one" || tools[0].Status != "completed" || tools[1].ID != "two" || string(tools[0].Arguments) != "{}" {
		t.Fatalf("wrong tool state: %+v", tools)
	}
	if ctx.UsedTokens != 50 || ctx.Categories["tools"] != 10 {
		t.Fatalf("usage mutated: %+v", ctx)
	}
	tools[0].Arguments[0] = 'x'
	ctx.Categories["tools"] = 20
	s.snapshot(&msg, "complete")
	if msg.Content != "first second" || msg.Status != "complete" || !json.Valid(msg.ToolCalls) {
		t.Fatalf("bad final snapshot: %+v", msg)
	}
	_, again := s.finalize(providers.TurnResult{})
	if again.Categories["tools"] != 10 {
		t.Fatal("snapshot mutated internal state")
	}
}

func TestRuntimeV3BufferFallbackAndConcurrentSnapshots(t *testing.T) {
	s := newRuntimeV3Stream()
	_, usage := s.finalize(providers.TurnResult{Text: "final", Thinking: "thought", ContextUsage: &providers.ContextUsage{UsedTokens: 1}})
	var msg Message
	s.snapshot(&msg, "complete")
	if msg.Content != "final" || msg.Thinking != "thought" || usage.UsedTokens != 1 {
		t.Fatal("missing provider fallback")
	}
	s = newRuntimeV3Stream()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				s.apply(providers.StreamEvent{Type: "text_delta", Text: "x"})
				var local Message
				s.snapshot(&local, "streaming")
			}
		}()
	}
	wg.Wait()
	s.snapshot(&msg, "complete")
	if msg.Content != strings.Repeat("x", 800) {
		t.Fatal("lost concurrent text")
	}
}
