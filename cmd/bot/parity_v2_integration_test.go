package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/browser"
	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func testParityApp(t *testing.T) (*application, *httptest.Server, *http.Client) {
	t.Helper()
	dbURL := os.Getenv("CIATTO_BOT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("isolated PostgreSQL required")
	}
	t.Setenv("AUTO_MIGRATE", "true")
	cfg := config{
		databaseURL:   dbURL,
		encryptionKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, 32)),
		environment:   "development",
		mode:          "local",
		dataDir:       t.TempDir(),
	}
	db, err := openDB(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.pool.Close)

	bridge, err := mcpbridge.NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = bridge.Close(c)
	})
	mgr := providers.NewManager(cfg.dataDir)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = mgr.Shutdown(c)
	})

	br := browser.NewManager(cfg.dataDir)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = br.Shutdown(c)
	})

	app := &application{
		db:        db,
		cfg:       cfg,
		sessions:  &managedSessionStore{base: db, cfg: cfg},
		mcpBridge: bridge,
		providers: mgr,
		runners:   newRunnerHub(),
		browser:   br,
		computer:  computeruse.NewController(),
	}
	mux := http.NewServeMux()
	app.registerPublicAndAPIRoutes(mux)

	srv := httptest.NewServer(csrfProtection(mux))
	t.Cleanup(srv.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	return app, srv, client
}

func doJSONReq(t *testing.T, client *http.Client, baseURL, method, path string, body any) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, baseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", baseURL)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestParityV2LocalAuthWorkspaceProvidersAndLimit(t *testing.T) {
	_, srv, client := testParityApp(t)

	// Clean local workspace before bootstrap assertions (in case parallel tests shared DB; local ws uses ws_local).
	// Wait for /api/auth/local login
	resp := doJSONReq(t, client, srv.URL, "POST", "/api/auth/local", nil)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("local auth failed (%d): %s", resp.StatusCode, b)
	}

	wsResp := doJSONReq(t, client, srv.URL, "GET", "/api/workspace", nil)
	defer wsResp.Body.Close()
	if wsResp.StatusCode != 200 {
		b, _ := io.ReadAll(wsResp.Body)
		t.Fatalf("workspace failed (%d): %s", wsResp.StatusCode, b)
	}
	var snap map[string]any
	if err := json.NewDecoder(wsResp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mode", "providers", "folders", "threads", "queue", "unread_counts", "settings", "context_states", "bots"} {
		if _, ok := snap[key]; !ok {
			t.Fatalf("GET /api/workspace missing v2 field %q", key)
		}
	}

	// Test provider account creation, AES-GCM redaction, and 20-account limit.
	acctIDs := make([]string, 0, providers.MaxAccountsPerProvider)
	for i := 0; i < providers.MaxAccountsPerProvider; i++ {
		id := fmt.Sprintf("acct_test_%02d", i)
		r := doJSONReq(t, client, srv.URL, "POST", "/api/providers/openai_compat/accounts", map[string]any{
			"id":           id,
			"label":        fmt.Sprintf("Account %d", i),
			"endpoint_url": "http://127.0.0.1:11434/v1",
			"api_key":      "super-secret-plaintext-key-999",
			"priority":     i,
		})
		bodyBytes, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("expected 200 creating account %d, got %d: %s", i, r.StatusCode, bodyBytes)
		}
		if strings.Contains(string(bodyBytes), "super-secret-plaintext-key-999") {
			t.Fatalf("API response leaked plaintext api_key")
		}
		var view map[string]any
		_ = json.Unmarshal(bodyBytes, &view)
		if view["has_api_key"] != true {
			t.Fatalf("expected has_api_key=true, got %#v", view["has_api_key"])
		}
		acctIDs = append(acctIDs, id)
	}

	// 21st account must fail with 400 ACCOUNT_LIMIT_REACHED
	over := doJSONReq(t, client, srv.URL, "POST", "/api/providers/openai_compat/accounts", map[string]any{
		"id":    "acct_over_limit",
		"label": "Over Limit",
	})
	overBody, _ := io.ReadAll(over.Body)
	over.Body.Close()
	if over.StatusCode != 400 || !strings.Contains(string(overBody), "ACCOUNT_LIMIT_REACHED") {
		t.Fatalf("expected 400 ACCOUNT_LIMIT_REACHED, got %d: %s", over.StatusCode, overBody)
	}

	// Cleanup created accounts
	for _, id := range acctIDs {
		del := doJSONReq(t, client, srv.URL, "DELETE", "/api/providers/openai_compat/accounts/"+id, nil)
		del.Body.Close()
		if del.StatusCode != 200 {
			t.Fatalf("failed deleting test account %s: %d", id, del.StatusCode)
		}
	}
}

func TestParityV2QueueThreadsMessagesFilesRunnersAndSettings(t *testing.T) {
	app, srv, client := testParityApp(t)
	ctx := context.Background()

	login := doJSONReq(t, client, srv.URL, "POST", "/api/auth/local", nil)
	login.Body.Close()
	if login.StatusCode != 200 {
		t.Fatalf("local login failed: %d", login.StatusCode)
	}

	who := actor{workspace: localWorkspaceID, subject: localOperatorSubject, session: "test-sess", role: "owner"}

	// Create dedicated test bot with explicit provider/model/folder, then verify clearing works on save.
	bot, err := app.saveBotWithAdmission(ctx, who, Bot{
		Name:            "Parity Bot",
		Nickname:        fmt.Sprintf("parity_%d", time.Now().UnixNano()%1_000_000_000),
		Role:            "Tester",
		ProviderID:      providers.ProviderCodex,
		ModelID:         "gpt-5.3-codex",
		ReasoningEffort: "high",
		AutonomyMode:    providers.AutonomyAutonomous,
		WorkspaceDir:    t.TempDir(),
		FolderID:        "fld_tmp",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	bot.ModelID = ""
	bot.FolderID = ""
	bot.RunnerID = ""
	updatedBot, err := app.saveBotWithAdmission(ctx, who, bot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updatedBot.ModelID != "" || updatedBot.FolderID != "" {
		t.Fatalf("expected explicit save with ProviderID!=empty to clear ModelID/FolderID, got model=%q folder=%q", updatedBot.ModelID, updatedBot.FolderID)
	}

	// 1. FIFO Queue + pause / resume / delete
	qRes := doJSONReq(t, client, srv.URL, "POST", "/api/queue", map[string]any{
		"channel_id": bot.ID,
		"thread_id":  "main",
		"bot_id":     bot.ID,
		"content":    "queued task 1",
		"mode":       "queue",
	})
	var qCreated struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	_ = json.NewDecoder(qRes.Body).Decode(&qCreated)
	qRes.Body.Close()
	if qRes.StatusCode != 200 || qCreated.ID == "" {
		t.Fatalf("queue enqueue failed: %d %+v", qRes.StatusCode, qCreated)
	}
	pauseRes := doJSONReq(t, client, srv.URL, "POST", "/api/queue/"+qCreated.ID+"/pause", nil)
	pauseRes.Body.Close()
	if pauseRes.StatusCode != 200 {
		t.Fatalf("queue pause failed: %d", pauseRes.StatusCode)
	}
	resumeRes := doJSONReq(t, client, srv.URL, "POST", "/api/queue/"+qCreated.ID+"/resume", nil)
	resumeRes.Body.Close()
	if resumeRes.StatusCode != 200 {
		t.Fatalf("queue resume failed: %d", resumeRes.StatusCode)
	}
	qDel := doJSONReq(t, client, srv.URL, "DELETE", "/api/queue/"+qCreated.ID, nil)
	qDel.Body.Close()
	if qDel.StatusCode != 200 {
		t.Fatalf("queue delete failed: %d", qDel.StatusCode)
	}

	// 2. Side Threads create + list + archive
	thrRes := doJSONReq(t, client, srv.URL, "POST", "/api/bots/"+bot.ID+"/threads", map[string]any{
		"channel_id": bot.ID,
		"title":      "Side investigation",
	})
	var thrCreated threadView
	_ = json.NewDecoder(thrRes.Body).Decode(&thrCreated)
	thrRes.Body.Close()
	if thrRes.StatusCode != 200 || thrCreated.ID == "" {
		t.Fatalf("thread create failed: %d", thrRes.StatusCode)
	}
	listThr := doJSONReq(t, client, srv.URL, "GET", "/api/bots/"+bot.ID+"/threads", nil)
	listThrBody, _ := io.ReadAll(listThr.Body)
	listThr.Body.Close()
	if listThr.StatusCode != 200 || !strings.Contains(string(listThrBody), thrCreated.ID) {
		t.Fatalf("thread list missing created thread: %s", listThrBody)
	}
	archRes := doJSONReq(t, client, srv.URL, "POST", "/api/threads/"+thrCreated.ID+"/archive", nil)
	archRes.Body.Close()
	if archRes.StatusCode != 200 {
		t.Fatalf("thread archive failed: %d", archRes.StatusCode)
	}

	// 3. Messages: persist -> react toggle -> pin -> search -> read receipt -> soft-delete
	msg := Message{
		ID:       newID("msg"),
		Channel:  bot.ID,
		ThreadID: "main",
		SenderID: bot.ID,
		Name:     bot.Name,
		Role:     "bot",
		Content:  "Encontrei_marker_unico_xyz no código",
		Status:   "complete",
		At:       time.Now().UTC(),
	}
	if err := app.persistStandaloneMessage(ctx, who.workspace, &msg); err != nil {
		t.Fatal(err)
	}
	react1 := doJSONReq(t, client, srv.URL, "POST", "/api/messages/"+msg.ID+"/react", map[string]any{"emoji": "👍"})
	b1, _ := io.ReadAll(react1.Body)
	react1.Body.Close()
	if react1.StatusCode != 200 || !strings.Contains(string(b1), localOperatorSubject) {
		t.Fatalf("react add failed: %d %s", react1.StatusCode, b1)
	}
	react2 := doJSONReq(t, client, srv.URL, "POST", "/api/messages/"+msg.ID+"/react", map[string]any{"emoji": "👍"})
	b2, _ := io.ReadAll(react2.Body)
	react2.Body.Close()
	if react2.StatusCode != 200 || strings.Contains(string(b2), localOperatorSubject) {
		t.Fatalf("react toggle remove failed: %d %s", react2.StatusCode, b2)
	}
	pinRes := doJSONReq(t, client, srv.URL, "POST", "/api/messages/"+msg.ID+"/pin", map[string]any{"pinned": true})
	pinRes.Body.Close()
	if pinRes.StatusCode != 200 {
		t.Fatalf("pin failed: %d", pinRes.StatusCode)
	}
	searchRes := doJSONReq(t, client, srv.URL, "GET", "/api/messages/search?channel="+bot.ID+"&q=Encontrei_marker_unico_xyz", nil)
	sBody, _ := io.ReadAll(searchRes.Body)
	searchRes.Body.Close()
	if searchRes.StatusCode != 200 || !strings.Contains(string(sBody), msg.ID) {
		t.Fatalf("message search failed: %d %s", searchRes.StatusCode, sBody)
	}
	readRes := doJSONReq(t, client, srv.URL, "POST", "/api/channels/"+bot.ID+"/read", nil)
	readRes.Body.Close()
	if readRes.StatusCode != 200 {
		t.Fatalf("mark read failed: %d", readRes.StatusCode)
	}
	delRes := doJSONReq(t, client, srv.URL, "DELETE", "/api/messages/"+msg.ID, nil)
	delRes.Body.Close()
	if delRes.StatusCode != 200 {
		t.Fatalf("message delete failed: %d", delRes.StatusCode)
	}
	msgsAfter := doJSONReq(t, client, srv.URL, "GET", "/api/messages?channel="+bot.ID, nil)
	maBody, _ := io.ReadAll(msgsAfter.Body)
	msgsAfter.Body.Close()
	if strings.Contains(string(maBody), msg.ID) {
		t.Fatalf("soft-deleted message still returned by GET /api/messages")
	}

	// 4. Contained workspace files: upload, list, read, and reject traversal
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "hello.txt")
	_, _ = fw.Write([]byte("conteudo teste v2"))
	mw.Close()
	upReq, _ := http.NewRequest("POST", srv.URL+"/api/bots/"+bot.ID+"/files/upload", &mpBuf)
	upReq.Header.Set("Origin", srv.URL)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := client.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	var upOut map[string]any
	_ = json.NewDecoder(upResp.Body).Decode(&upOut)
	upResp.Body.Close()
	if upResp.StatusCode != 200 || upOut["path"] == nil {
		t.Fatalf("upload failed: %d %+v", upResp.StatusCode, upOut)
	}
	relPath := upOut["path"].(string)

	listFiles := doJSONReq(t, client, srv.URL, "GET", "/api/bots/"+bot.ID+"/files?path=uploads", nil)
	lfBody, _ := io.ReadAll(listFiles.Body)
	listFiles.Body.Close()
	if listFiles.StatusCode != 200 || !strings.Contains(string(lfBody), "hello.txt") {
		t.Fatalf("files list failed: %d %s", listFiles.StatusCode, lfBody)
	}

	readFile := doJSONReq(t, client, srv.URL, "GET", "/api/bots/"+bot.ID+"/files/content?path="+url.QueryEscape(relPath), nil)
	rfBody, _ := io.ReadAll(readFile.Body)
	readFile.Body.Close()
	if readFile.StatusCode != 200 || !strings.Contains(string(rfBody), "conteudo teste v2") {
		t.Fatalf("file content failed: %d %s", readFile.StatusCode, rfBody)
	}

	trav := doJSONReq(t, client, srv.URL, "GET", "/api/bots/"+bot.ID+"/files/content?path=../../etc/passwd", nil)
	trav.Body.Close()
	if trav.StatusCode != 400 {
		t.Fatalf("expected 400 rejecting traversal path, got %d", trav.StatusCode)
	}

	// 5. Runner pairing + Bearer heartbeat without Origin + list + revoke
	pairRes := doJSONReq(t, client, srv.URL, "POST", "/api/runners/pair", map[string]any{"name": "Mac Studio"})
	var pairOut struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.NewDecoder(pairRes.Body).Decode(&pairOut)
	pairRes.Body.Close()
	if pairRes.StatusCode != 200 || pairOut.ID == "" || pairOut.Token == "" {
		t.Fatalf("runner pair failed: %d", pairRes.StatusCode)
	}

	hbPayload, _ := json.Marshal(runner.HeartbeatRequest{
		RunnerCapabilities: runner.RunnerCapabilities{
			OS:       "darwin",
			Arch:     "arm64",
			Hostname: "mac-studio.local",
			Version:  "2.0.0",
		},
		SentAt: time.Now().UTC(),
	})
	// Note: intentionally omit Origin header and cookies to verify csrfProtection Bearer allowance.
	hbClient := &http.Client{Timeout: 5 * time.Second}
	hbReq, _ := http.NewRequest("POST", srv.URL+"/api/runners/heartbeat", bytes.NewReader(hbPayload))
	hbReq.Header.Set("Authorization", "Bearer "+pairOut.Token)
	hbReq.Header.Set("Content-Type", "application/json")
	hbResp, err := hbClient.Do(hbReq)
	if err != nil {
		t.Fatal(err)
	}
	hbResp.Body.Close()
	if hbResp.StatusCode != 200 {
		t.Fatalf("runner heartbeat failed: %d", hbResp.StatusCode)
	}

	listRunners := doJSONReq(t, client, srv.URL, "GET", "/api/runners", nil)
	lrBody, _ := io.ReadAll(listRunners.Body)
	listRunners.Body.Close()
	if listRunners.StatusCode != 200 || !strings.Contains(string(lrBody), `"online"`) {
		t.Fatalf("expected runner status online in list, got: %s", lrBody)
	}

	revRunner := doJSONReq(t, client, srv.URL, "DELETE", "/api/runners/"+pairOut.ID, nil)
	revRunner.Body.Close()
	if revRunner.StatusCode != 200 {
		t.Fatalf("runner revoke failed: %d", revRunner.StatusCode)
	}

	// 6. Workspace settings theme JSON validation
	badSet := doJSONReq(t, client, srv.URL, "POST", "/api/workspace/settings", map[string]any{
		"autonomy_default":  "autonomous",
		"theme":             "custom",
		"custom_theme_json": "{not valid json",
	})
	badSet.Body.Close()
	if badSet.StatusCode != 400 {
		t.Fatalf("expected 400 for invalid custom_theme_json, got %d", badSet.StatusCode)
	}
	goodSet := doJSONReq(t, client, srv.URL, "POST", "/api/workspace/settings", map[string]any{
		"autonomy_default":  "autonomous",
		"theme":             "dark",
		"custom_theme_json": `{"--cw-green":"#10b981"}`,
	})
	goodSet.Body.Close()
	if goodSet.StatusCode != 200 {
		t.Fatalf("expected 200 for valid workspace settings, got %d", goodSet.StatusCode)
	}
}
