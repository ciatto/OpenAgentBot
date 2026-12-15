package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestTrainingHealthRequiresDirectLoopbackSuccess(t *testing.T) {
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	for _, tc := range []struct {
		name   string
		status int
		want   bool
	}{
		{"ready", 200, true}, {"not ready", 503, false}, {"not found", 404, false}, {"redirect", 302, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
					t.Error("invalid health request")
				}
				if tc.status == 302 {
					w.Header().Set("Location", other.URL)
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			port := srv.Listener.Addr().(*net.TCPAddr).Port
			a := &runnerAgent{}
			if got := a.trainingServerHealthy(context.Background(), port); got != tc.want {
				t.Fatalf("health=%t, want %t", got, tc.want)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if a.trainingServerHealthy(ctx, port) {
				t.Fatal("cancelled health request succeeded")
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("readiness followed redirect")
	}
}
