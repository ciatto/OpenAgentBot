package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func TestRunnerDispatchLocalReadJobsAndUnsupportedKind(t *testing.T) {
	dataDir := t.TempDir()
	wd := filepath.Join(dataDir, "workspaces", "fixture_ws", "fixture_bot")
	if err := os.MkdirAll(wd, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wd, "example.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(wd, "external")); err != nil {
		t.Fatal(err)
	}
	batches := make(chan runner.JobEventBatch, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch runner.JobEventBatch
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/api/runners/jobs/"+batch.JobID+"/events" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid event transport")
		}
		select {
		case batches <- batch:
		default:
			t.Error("duplicate terminal batch")
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	a := &runnerAgent{serverURL: srv.URL, token: "fixture", client: srv.Client(), dataDir: dataDir}
	for _, tc := range []struct {
		kind, path string
		fail       bool
		want       string
	}{
		{"list_files", "/", false, "example.txt"},
		{"read_file", "example.txt", false, "fixture"},
		{"read_file", "external", true, ""},
		{"read_file", "../missing", true, ""},
		{"list_files", "external", true, ""},
		{"git_diff", "", false, "is_repo"},
		{"training_cancel", "", false, "cancelled"},
		{"unknown_fixture", "", true, ""},
	} {
		t.Run(tc.kind+"/"+tc.path, func(t *testing.T) {
			job := runner.JobAssignment{JobID: "fixture_job", Kind: tc.kind, Path: tc.path, WorkspaceID: "fixture_ws", BotID: "fixture_bot"}
			a.executeJob(context.Background(), job)
			select {
			case got := <-batches:
				if !got.Done || got.JobID != job.JobID || (got.Error != "") != tc.fail {
					t.Fatalf("unexpected terminal batch: %+v", got)
				}
				if strings.Contains(string(got.Data), "outside sentinel") || !strings.Contains(string(got.Data), tc.want) {
					t.Fatal("invalid or out-of-scope result")
				}
				if tc.kind == "read_file" && !tc.fail {
					var result struct {
						Content string
						Size    int
					}
					if json.Unmarshal(got.Data, &result) != nil || result.Content != "fixture" || result.Size != 7 {
						t.Fatal("invalid file read result")
					}
				}
			default:
				t.Fatal("no terminal batch delivered")
			}
		})
	}
}
