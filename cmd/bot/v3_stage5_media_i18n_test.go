package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestV3Stage5VoiceMediaBranchingSideAskTablesThemesAndDiagnostics(t *testing.T) {
	app, ts, client := testParityApp(t)
	v3LocalAuth(t, client, ts.URL)

	// 1. Voice Realtime WebSocket
	tokResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/tokens", map[string]any{
		"name": "voice-ws", "scopes": []string{"read", "write"},
	})
	var tok struct {
		Token string `json:"token"`
	}
	v3DecodeJSON(t, tokResp, &tok)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/voice/session?token=" + tok.Token
	ws, err := websocket.Dial(wsURL, "", ts.URL)
	if err != nil {
		t.Fatalf("voice ws dial failed: %v", err)
	}
	var ready map[string]any
	_ = websocket.JSON.Receive(ws, &ready)
	if ready["type"] != "ready" {
		t.Fatalf("expected voice ready msg, got %+v", ready)
	}
	_ = websocket.JSON.Send(ws, map[string]any{"type": "transcript", "text": "Olá Ciatto"})
	var ack, reply map[string]any
	_ = websocket.JSON.Receive(ws, &ack)
	_ = websocket.JSON.Receive(ws, &reply)
	if reply["type"] != "error" && (reply["type"] != "assistant_reply" || reply["text"] == "") {
		t.Fatalf("expected assistant_reply, got %+v", reply)
	}
	_ = ws.Close()

	// 2. Media Transcribe, Video Storyboard & Analyze + Asset serve
	trResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/media/transcribe", map[string]any{
		"audio_base64": "Q2lhdHRvQXVkaW8=", "mime_type": "audio/webm", "locale": "pt-BR",
	})
	if trResp.StatusCode != http.StatusOK && trResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("transcribe unexpectedly failed: %d", trResp.StatusCode)
	}
	_ = trResp.Body.Close()

	vidResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/media/generate-video", map[string]any{
		"prompt": "Apresentação SaaS Ciatto Bot v3", "duration_sec": 6,
	})
	var vid struct {
		ID      string `json:"id"`
		FileURL string `json:"file_url"`
	}
	v3DecodeJSON(t, vidResp, &vid)
	if vid.ID == "" || vid.FileURL == "" {
		t.Fatalf("expected generated video id/file_url")
	}
	fileGet := doJSONReq(t, client, ts.URL, http.MethodGet, vid.FileURL, nil)
	if fileGet.StatusCode != http.StatusOK {
		t.Fatalf("expected video storyboard file download 200, got %d", fileGet.StatusCode)
	}
	_ = fileGet.Body.Close()

	anResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/media/analyze", map[string]any{
		"asset_id": vid.ID, "prompt": "Descreva a cena",
	})
	if anResp.StatusCode != http.StatusOK {
		t.Fatalf("media analyze failed: %d", anResp.StatusCode)
	}
	_ = anResp.Body.Close()

	// 3. Message Fork + Thread Restore + Ephemeral Side-Ask (does NOT pollute bot_messages)
	seedMsg := Message{
		ID: newID("msg"), Channel: "ciatto", ThreadID: "main", SenderID: "user",
		Name: "Elton", Role: "user", Content: "Ponto de ramificação", Status: "complete", At: time.Now().UTC(),
	}
	if err := app.persistStandaloneMessage(t.Context(), localWorkspaceID, &seedMsg); err != nil {
		t.Fatal(err)
	}
	var beforeCount int
	_ = app.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id='ciatto' AND thread_id='main'`, localWorkspaceID).Scan(&beforeCount)

	sideResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/side-ask", map[string]any{
		"bot_id": "ciatto", "question": "O que significa SLA?", "context_excerpt": "Contrato Cloud",
	})
	var sideOut struct {
		Ephemeral bool   `json:"ephemeral"`
		Answer    string `json:"answer"`
	}
	if sideResp.StatusCode == http.StatusOK {
		v3DecodeJSON(t, sideResp, &sideOut)
		if !sideOut.Ephemeral || sideOut.Answer == "" {
			t.Fatalf("unexpected side-ask response: %+v", sideOut)
		}
	} else if sideResp.StatusCode == http.StatusServiceUnavailable {
		_ = sideResp.Body.Close()
	} else {
		t.Fatalf("unexpected side-ask status: %d", sideResp.StatusCode)
	}
	var afterSideCount int
	_ = app.db.pool.QueryRow(t.Context(), `SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND channel_id='ciatto' AND thread_id='main'`, localWorkspaceID).Scan(&afterSideCount)
	if afterSideCount != beforeCount {
		t.Fatalf("side-ask must not pollute main bot_messages: before=%d after=%d", beforeCount, afterSideCount)
	}

	forkResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/messages/"+seedMsg.ID+"/fork", map[string]any{"title": "Ramo B"})
	var forkOut struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	v3DecodeJSON(t, forkResp, &forkOut)
	if forkOut.Thread.ID == "" {
		t.Fatalf("expected forked thread id")
	}

	// 4. Shared Tables CRUD + Row Upsert + CSV Export
	tblSave := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/tables", map[string]any{
		"name": "Pipeline Clientes",
		"schema_json": []map[string]string{
			{"key": "empresa", "label": "Empresa", "type": "text"},
			{"key": "plano", "label": "Plano", "type": "status"},
		},
	})
	var tbl struct {
		ID string `json:"id"`
	}
	v3DecodeJSON(t, tblSave, &tbl)
	rowAdd := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/tables/"+tbl.ID+"/rows", map[string]any{
		"values": map[string]any{"empresa": "Acme Corp", "plano": "Enterprise"},
	})
	if rowAdd.StatusCode != http.StatusOK {
		t.Fatalf("table row upsert failed: %d", rowAdd.StatusCode)
	}
	_ = rowAdd.Body.Close()

	csvResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/tables/"+tbl.ID+"/export?format=csv", nil)
	var csvBuf bytes.Buffer
	_, _ = csvBuf.ReadFrom(csvResp.Body)
	_ = csvResp.Body.Close()
	if !strings.Contains(csvBuf.String(), "Acme Corp") {
		t.Fatalf("expected Acme Corp in CSV export, got %q", csvBuf.String())
	}

	// 5. Local Themes (reject unsafe CSS, allow safe theme) & Workspace RTL Locale + Diagnostics ZIP
	badTheme := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/themes/local", map[string]any{
		"name": "evil", "variables": map[string]string{"--v2-accent": "url(https://evil.example)"},
	})
	if badTheme.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsafe local theme, got %d", badTheme.StatusCode)
	}
	_ = badTheme.Body.Close()

	goodTheme := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/themes/local", map[string]any{
		"name": "emerald_rtl", "variables": map[string]string{"base": "dark", "--v2-accent": "#10b981"},
	})
	if goodTheme.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 saving safe local theme, got %d", goodTheme.StatusCode)
	}
	_ = goodTheme.Body.Close()

	saveSet := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/workspace/settings", map[string]any{
		"autonomy_default": "autonomous", "locale": "ar-SA", "storage_quota_mb": 4096, "retention_days": 30,
	})
	if saveSet.StatusCode != http.StatusOK {
		t.Fatalf("save settings locale failed: %d", saveSet.StatusCode)
	}
	_ = saveSet.Body.Close()

	diagResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/system/diagnostics/export", map[string]any{})
	var zipBuf bytes.Buffer
	_, _ = zipBuf.ReadFrom(diagResp.Body)
	_ = diagResp.Body.Close()
	zr, zErr := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if zErr != nil || len(zr.File) < 2 {
		t.Fatalf("expected valid diagnostics zip, err=%v files=%d", zErr, len(zr.File))
	}

	cleanResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/system/storage/cleanup", map[string]any{"older_than_days": 0})
	if cleanResp.StatusCode != http.StatusOK {
		t.Fatalf("storage cleanup failed: %d", cleanResp.StatusCode)
	}
	_ = cleanResp.Body.Close()
}
