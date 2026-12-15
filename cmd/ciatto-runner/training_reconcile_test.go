package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTrainingReconcileRequiresCompleteExplicitDesiredState(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		inactive   bool
	}{
		{"inactive", "{\"active\":false}", 200, true},
		{"missing", "{}", 200, false},
		{"null", "{\"active\":null}", 200, false},
		{"invalid", "{\"active\":false} trailing", 200, false},
		{"oversized", "{\"active\":false}" + strings.Repeat(" ", 32<<10), 200, false},
		{"upstream error", "{\"active\":false}", 503, false},
		{"invalid assignment", "{\"active\":true}", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/runners/training-serving" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected request")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			a := &runnerAgent{serverURL: srv.URL, token: "fixture", client: srv.Client(), dataDir: t.TempDir()}
			path := a.trainingServeManifestPath()
			if err := writePrivateAtomic(path, trainingServeManifest{WorkspaceID: "fixture"}); err != nil {
				t.Fatal(err)
			}
			err := a.reconcileTrainingServe(context.Background())
			_, statErr := os.Stat(path)
			if tc.inactive {
				if err != nil || !os.IsNotExist(statErr) {
					t.Fatalf("explicit stop failed: %v %v", err, statErr)
				}
			} else if err == nil || statErr != nil {
				t.Fatalf("invalid state changed manifest: %v %v", err, statErr)
			}
		})
	}
}
