package main

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/ciatto/OpenAgentBot/internal/providers"
)

// runtimeV3Stream owns the buffered events of one provider turn. Its state
// never escapes the lock; snapshots are independent of provider-owned data.
type runtimeV3Stream struct {
	mu             sync.Mutex
	text, thinking strings.Builder
	tools          map[string]providers.ToolCallEvent
	order          []string
	usage          *providers.ContextUsage
	dirty          bool
}

func newRuntimeV3Stream() *runtimeV3Stream {
	return &runtimeV3Stream{tools: make(map[string]providers.ToolCallEvent)}
}
func cloneRuntimeUsage(in *providers.ContextUsage) *providers.ContextUsage {
	if in == nil {
		return nil
	}
	out := *in
	if in.Categories != nil {
		out.Categories = make(map[string]int64, len(in.Categories))
		for k, v := range in.Categories {
			out.Categories[k] = v
		}
	}
	return &out
}
func cloneRuntimeTool(in providers.ToolCallEvent) providers.ToolCallEvent {
	in.Arguments = append(json.RawMessage(nil), in.Arguments...)
	return in
}
func (s *runtimeV3Stream) apply(ev providers.StreamEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch ev.Type {
	case "text_delta":
		s.text.WriteString(ev.Text)
		s.dirty = true
	case "thinking_delta":
		s.thinking.WriteString(ev.Thinking)
		s.dirty = true
	case "tool_start", "tool_update", "tool_done":
		if ev.ToolCall != nil {
			tc := cloneRuntimeTool(*ev.ToolCall)
			if _, ok := s.tools[tc.ID]; !ok {
				s.order = append(s.order, tc.ID)
			}
			s.tools[tc.ID] = tc
			s.dirty = true
		}
	case "context_usage":
		if ev.ContextUsage != nil {
			s.usage = cloneRuntimeUsage(ev.ContextUsage)
		}
	}
}
func (s *runtimeV3Stream) hasDirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}
func (s *runtimeV3Stream) empty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Len() == 0 && s.thinking.Len() == 0 && len(s.order) == 0
}
func (s *runtimeV3Stream) orderedTools() []providers.ToolCallEvent {
	out := make([]providers.ToolCallEvent, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, cloneRuntimeTool(s.tools[id]))
	}
	return out
}
func (s *runtimeV3Stream) snapshot(msg *Message, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg.Content = s.text.String()
	msg.Thinking = s.thinking.String()
	if tools := s.orderedTools(); len(tools) > 0 {
		msg.ToolCalls, _ = json.Marshal(tools)
	}
	msg.Status = status
	s.dirty = false
}
func (s *runtimeV3Stream) finalize(result providers.TurnResult) ([]providers.ToolCallEvent, *providers.ContextUsage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.text.Len() == 0 && result.Text != "" {
		s.text.WriteString(result.Text)
	}
	if s.thinking.Len() == 0 && result.Thinking != "" {
		s.thinking.WriteString(result.Thinking)
	}
	if s.usage == nil && result.ContextUsage != nil {
		s.usage = cloneRuntimeUsage(result.ContextUsage)
	}
	return s.orderedTools(), cloneRuntimeUsage(s.usage)
}
