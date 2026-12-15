package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestV3Stage4RemoteDesktopPairingHostsPushShareAndExtension(t *testing.T) {
	app, ts, client := testParityApp(t)
	v3LocalAuth(t, client, ts.URL)

	// 1. Auto-Updater check & atomic apply
	chkResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/system/update/check?channel=beta", nil)
	if chkResp.StatusCode != http.StatusOK {
		t.Fatalf("update check failed: %d", chkResp.StatusCode)
	}
	var chkOut struct {
		Check struct {
			CurrentVersion string `json:"current_version"`
			Channel        string `json:"channel"`
		} `json:"check"`
	}
	v3DecodeJSON(t, chkResp, &chkOut)
	if chkOut.Check.CurrentVersion != version || chkOut.Check.Channel != "beta" {
		t.Fatalf("unexpected update check result: %+v", chkOut)
	}

	stageFile := filepath.Join(t.TempDir(), "ciatto-next")
	targetFile := filepath.Join(t.TempDir(), "ciatto-bot-bin")
	_ = os.WriteFile(targetFile, []byte("v3.0.0"), 0o755)
	newBin := []byte("v3.0.1-signed")
	_ = os.WriteFile(stageFile, newBin, 0o755)
	sum := sha256.Sum256(newBin)
	applyResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/system/update/apply", map[string]any{
		"staged_path": stageFile,
		"target_path": targetFile,
		"sha256":      hex.EncodeToString(sum[:]),
	})
	if applyResp.StatusCode != http.StatusOK {
		t.Fatalf("update apply failed: %d", applyResp.StatusCode)
	}
	_ = applyResp.Body.Close()

	// 2. MJPEG Remote Desktop Stream (2 frames)
	streamResp := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/computer/stream?fps=10&max_frames=2", nil)
	if streamResp.StatusCode != http.StatusOK || !strings.Contains(streamResp.Header.Get("Content-Type"), "multipart/x-mixed-replace") {
		t.Fatalf("unexpected MJPEG stream response: %d ct=%s", streamResp.StatusCode, streamResp.Header.Get("Content-Type"))
	}
	streamBody, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if !bytes.Contains(streamBody, []byte("--ciattoframe")) {
		t.Fatalf("expected MJPEG boundary in stream body")
	}

	// 3. WebSocket Interactive Remote Desktop (/api/computer/ws) via local API token
	tokResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/tokens", map[string]any{
		"name": "ws-test", "scopes": []string{"read", "write"},
	})
	var tokData struct {
		Token string `json:"token"`
	}
	v3DecodeJSON(t, tokResp, &tokData)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/computer/ws?token=" + tokData.Token
	ws, err := websocket.Dial(wsURL, "", ts.URL)
	if err != nil {
		t.Fatalf("websocket dial failed: %v", err)
	}
	var initialMsg map[string]any
	if err := websocket.JSON.Receive(ws, &initialMsg); err != nil {
		t.Fatalf("ws initial frame receive failed: %v", err)
	}
	if initialMsg["type"] != "frame" || initialMsg["data_base64"] == "" {
		t.Fatalf("expected initial frame msg, got %+v", initialMsg)
	}
	_ = websocket.JSON.Send(ws, map[string]any{"type": "ping"})
	var pong map[string]any
	if err := websocket.JSON.Receive(ws, &pong); err != nil || pong["type"] != "pong" {
		t.Fatalf("expected pong, got %+v err=%v", pong, err)
	}
	_ = ws.Close()

	// 4. WebRTC Signaling persistence & polling
	sigPost := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/webrtc/sessions/sess_alpha_1/signal", map[string]any{
		"sender_role": "viewer",
		"signal_type": "offer",
		"payload":     map[string]string{"sdp": "v=0\r\n"},
	})
	if sigPost.StatusCode != http.StatusOK {
		t.Fatalf("webrtc post failed: %d", sigPost.StatusCode)
	}
	_ = sigPost.Body.Close()
	sigList := doJSONReq(t, client, ts.URL, http.MethodGet, "/api/webrtc/sessions/sess_alpha_1/signals?since_seq=0", nil)
	var sigData struct {
		Signals []map[string]any `json:"signals"`
	}
	v3DecodeJSON(t, sigList, &sigData)
	if len(sigData.Signals) != 1 {
		t.Fatalf("expected 1 signal, got %d", len(sigData.Signals))
	}

	// 5. QR Pairing Invites & Claim (runner + mobile)
	invResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/pairing/invites", map[string]any{
		"kind": "runner", "label": "MacBook Sala", "ttl_minutes": 30,
	})
	var inv struct {
		ID       string `json:"id"`
		Code     string `json:"code"`
		DeepLink string `json:"deep_link"`
	}
	v3DecodeJSON(t, invResp, &inv)
	if !strings.HasPrefix(inv.DeepLink, "ciatto://pair?") {
		t.Fatalf("expected ciatto://pair deep link, got %q", inv.DeepLink)
	}

	// Unauthenticated claim without cookies
	anonClient := &http.Client{}
	claimBody, _ := json.Marshal(map[string]string{"code": inv.Code, "device_name": "Mac Runner"})
	claimReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/pairing/claim", bytes.NewReader(claimBody))
	claimReq.Header.Set("Content-Type", "application/json")
	claimResp, err := anonClient.Do(claimReq)
	if err != nil || claimResp.StatusCode != http.StatusOK {
		t.Fatalf("pairing claim failed: status=%v err=%v", claimResp, err)
	}
	var claimOut struct {
		OK       bool   `json:"ok"`
		Kind     string `json:"kind"`
		RunnerID string `json:"runner_id"`
		Token    string `json:"token"`
	}
	v3DecodeJSON(t, claimResp, &claimOut)
	if !claimOut.OK || claimOut.Kind != "runner" || claimOut.RunnerID == "" || !strings.HasPrefix(claimOut.Token, "crn_") {
		t.Fatalf("unexpected runner claim output: %+v", claimOut)
	}

	// 6. Multi-Server Host Manager + Health check
	remoteHealth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": "3.0.0"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer remoteHealth.Close()

	hostSave := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/hosts", map[string]any{
		"name": "VPS Europa", "base_url": remoteHealth.URL, "auth_token": "tok_demo_abc",
	})
	var hostObj struct {
		ID       string `json:"id"`
		HasToken bool   `json:"has_token"`
	}
	v3DecodeJSON(t, hostSave, &hostObj)
	if hostObj.ID == "" || !hostObj.HasToken {
		t.Fatalf("unexpected host save: %+v", hostObj)
	}
	healthResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/hosts/"+hostObj.ID+"/health", map[string]any{})
	var healthOut struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	v3DecodeJSON(t, healthResp, &healthOut)
	if healthOut.Status != "online" || healthOut.Version != "3.0.0" {
		t.Fatalf("expected online 3.0.0 host, got %+v", healthOut)
	}

	// 7. Push Registration + Interactive Test + Mobile Share Receiver
	pushReg := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/push/register", map[string]any{
		"platform": "ios", "device_token": "apns_dev_token_123", "device_name": "iPhone Elton", "live_activity_token": "la_tok_1",
	})
	if pushReg.StatusCode != http.StatusOK {
		t.Fatalf("push register failed: %d", pushReg.StatusCode)
	}
	_ = pushReg.Body.Close()

	pushTest := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/push/test", map[string]any{
		"approval_id": "apr_demo_1", "summary": "Aprovar deploy staging?",
	})
	var pushOut struct {
		OK              bool `json:"ok"`
		DispatchedCount int  `json:"dispatched_count"`
	}
	v3DecodeJSON(t, pushTest, &pushOut)
	if !pushOut.OK || pushOut.DispatchedCount < 1 {
		t.Fatalf("unexpected push test result: %+v", pushOut)
	}

	shareResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/share", map[string]any{
		"title": "Artigo Go", "url": "https://go.dev", "text": "Resumo importante",
		"file_name": "nota.txt", "mime_type": "text/plain", "data_base64": "Q2lhdHRvIEJvdA==",
	})
	var shareOut struct {
		OK             bool   `json:"ok"`
		MessageID      string `json:"message_id"`
		AttachmentPath string `json:"attachment_path"`
	}
	v3DecodeJSON(t, shareResp, &shareOut)
	if !shareOut.OK || shareOut.MessageID == "" || shareOut.AttachmentPath == "" {
		t.Fatalf("unexpected share result: %+v", shareOut)
	}

	// 8. Chrome Extension Connect + Tabs + Command Enqueue/Poll/Result
	extInvResp := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/pairing/invites", map[string]any{
		"kind": "extension", "label": "Chrome Principal",
	})
	var extInv struct {
		Code string `json:"code"`
	}
	v3DecodeJSON(t, extInvResp, &extInv)

	extConnBody, _ := json.Marshal(map[string]string{"code": extInv.Code, "browser_name": "Chrome", "version": "3.0.0"})
	extConnReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/extension/connect", bytes.NewReader(extConnBody))
	extConnReq.Header.Set("Content-Type", "application/json")
	extConnResp, err := anonClient.Do(extConnReq)
	if err != nil || extConnResp.StatusCode != http.StatusOK {
		t.Fatalf("extension connect failed: %v", err)
	}
	var extConn struct {
		Token string `json:"token"`
	}
	v3DecodeJSON(t, extConnResp, &extConn)
	if !strings.HasPrefix(extConn.Token, "cext_") {
		t.Fatalf("expected cext_ token, got %q", extConn.Token)
	}

	tabsBody, _ := json.Marshal(map[string]any{
		"tabs": []map[string]any{
			{"tab_id": 42, "window_id": 1, "title": "Home / X", "url": "https://x.com/home", "active": true},
		},
	})
	tabsReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/extension/tabs", bytes.NewReader(tabsBody))
	tabsReq.Header.Set("Authorization", "Bearer "+extConn.Token)
	tabsReq.Header.Set("Content-Type", "application/json")
	tabsResp, _ := anonClient.Do(tabsReq)
	if tabsResp.StatusCode != http.StatusOK {
		t.Fatalf("extension tabs sync failed: %d", tabsResp.StatusCode)
	}
	_ = tabsResp.Body.Close()

	if len(app.extensionHub().ListTabs(localWorkspaceID)) != 1 || !app.extensionHub().ListTabs(localWorkspaceID)[0].IsX {
		t.Fatalf("expected 1 X tab in extensionHub")
	}

	cmdCreate := doJSONReq(t, client, ts.URL, http.MethodPost, "/api/extension/commands", map[string]any{
		"tab_id": 42, "action": "x_read_feed",
	})
	var cmdOut struct {
		CommandID string `json:"command_id"`
	}
	v3DecodeJSON(t, cmdCreate, &cmdOut)

	pollReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/extension/commands/poll", nil)
	pollReq.Header.Set("Authorization", "Bearer "+extConn.Token)
	pollResp, _ := anonClient.Do(pollReq)
	var pollOut struct {
		Commands []map[string]any `json:"commands"`
	}
	v3DecodeJSON(t, pollResp, &pollOut)
	if len(pollOut.Commands) != 1 || pollOut.Commands[0]["id"] != cmdOut.CommandID {
		t.Fatalf("expected queued command on poll, got %+v", pollOut.Commands)
	}

	resBody, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"count": 3}})
	resReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/extension/commands/"+cmdOut.CommandID+"/result", bytes.NewReader(resBody))
	resReq.Header.Set("Authorization", "Bearer "+extConn.Token)
	resReq.Header.Set("Content-Type", "application/json")
	resPost, _ := anonClient.Do(resReq)
	if resPost.StatusCode != http.StatusOK {
		t.Fatalf("extension result post failed: %d", resPost.StatusCode)
	}
	_ = resPost.Body.Close()
}
