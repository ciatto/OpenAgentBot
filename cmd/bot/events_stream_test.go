package main

import (
	"net/http/httptest"
	"testing"
)

func TestEventStreamHandshakeFlushesBodyImmediately(t *testing.T) {
	res := httptest.NewRecorder()
	if err := writeEventStreamHandshake(res, res); err != nil {
		t.Fatal(err)
	}
	if res.Code != 200 {
		t.Fatalf("status=%d, want 200", res.Code)
	}
	if !res.Flushed {
		t.Fatal("SSE handshake was not flushed immediately")
	}
	if got := res.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content-type=%q", got)
	}
	if got := res.Header().Get("Cache-Control"); got != "no-cache, no-transform" {
		t.Fatalf("cache-control=%q", got)
	}
	if got := res.Body.String(); got != eventStreamReadyFrame {
		t.Fatalf("ready frame=%q, want %q", got, eventStreamReadyFrame)
	}
}
