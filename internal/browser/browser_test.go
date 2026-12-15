package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/websocket"
)

func TestBrowserManagerCDPActionsAndFillLogin(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var lastFillExpr string

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		for {
			var raw string
			if err := websocket.Message.Receive(ws, &raw); err != nil {
				return
			}
			var req cdpEnvelope
			if json.Unmarshal([]byte(raw), &req) != nil {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()

			var result any
			switch req.Method {
			case "Page.navigate":
				result = map[string]any{"frameId": "f1"}
			case "Page.captureScreenshot":
				result = map[string]any{"data": "/9j/fakejpegbase64=="}
			case "Target.getTargets":
				result = map[string]any{"targetInfos": []map[string]any{
					{"targetId": "tab_1", "type": "page", "title": "Active", "url": "https://example.test/login", "attached": true},
					{"targetId": "tab_2", "type": "page", "title": "Idle Tab", "url": "https://example.test/docs", "attached": false},
				}}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tab_3"}
			case "Target.activateTarget", "Target.closeTarget", "Page.handleJavaScriptDialog":
				result = map[string]any{}
			case "Input.dispatchMouseEvent", "Input.insertText", "Input.dispatchKeyEvent", "Page.reload":
				result = map[string]any{}
			case "Runtime.evaluate":
				var params struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &params)
				switch {
				case params.Expression == "document.readyState":
					result = map[string]any{"result": map[string]any{"value": "complete"}}
				case strings.Contains(params.Expression, "location.href") && strings.Contains(params.Expression, "elements"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"url":          "https://example.test/login",
						"title":        "Login",
						"text_preview": "Sign in",
						"elements":     []map[string]any{{"tag": "input", "type": "password", "selector": "#pass"}},
					}}}
				case strings.Contains(params.Expression, "innerWidth"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"url": "https://example.test/login", "title": "Login", "w": 1280, "h": 800,
					}}}
				case strings.Contains(params.Expression, "input[type=\"password\"]"):
					mu.Lock()
					lastFillExpr = params.Expression
					mu.Unlock()
					result = map[string]any{"result": map[string]any{"value": 2}}
				default:
					result = map[string]any{"result": map[string]any{"value": map[string]any{"ok": true}}}
				}
			}

			resBytes, _ := json.Marshal(result)
			respBytes, _ := json.Marshal(cdpEnvelope{ID: req.ID, Result: resBytes})
			_ = websocket.Message.Send(ws, string(respBytes))
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx := context.Background()
	cdp, err := DialCDP(ctx, wsURL)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(t.TempDir())
	mgr.InjectTestClient("ws1:bot1", cdp)
	defer mgr.Shutdown(ctx)

	if err := mgr.Navigate(ctx, "ws1:bot1", "file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// URL to be rejected")
	}
	if err := mgr.Navigate(ctx, "ws1:bot1", "https://example.test/login"); err != nil {
		t.Fatal(err)
	}
	shot, err := mgr.Screenshot(ctx, "ws1:bot1")
	if err != nil || shot.DataBase64 != "/9j/fakejpegbase64==" || shot.URL != "https://example.test/login" {
		t.Fatalf("unexpected screenshot: %+v %v", shot, err)
	}
	if err := mgr.Click(ctx, "ws1:bot1", 120, 240); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Type(ctx, "ws1:bot1", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PressKey(ctx, "ws1:bot1", "Enter"); err != nil {
		t.Fatal(err)
	}
	snap, err := mgr.SnapshotDOM(ctx, "ws1:bot1")
	if err != nil || len(snap.Elements) != 1 || snap.Title != "Login" {
		t.Fatalf("unexpected dom snapshot: %+v %v", snap, err)
	}
	filled, err := mgr.FillLogin(ctx, "ws1:bot1", "alice@example.test", "secret-pass")
	if err != nil || filled != 2 || !strings.Contains(lastFillExpr, "alice@example.test") {
		t.Fatalf("fill login failed: filled=%d err=%v", filled, err)
	}
	_ = http.StatusOK

	if _, err := ValidateProxyURL("socks5://127.0.0.1:9050"); err != nil {
		t.Fatalf("valid socks5 proxy rejected: %v", err)
	}
	if _, err := ValidateProxyURL("ftp://badproxy:21"); err == nil {
		t.Fatal("expected unsupported proxy scheme rejected")
	}
	tabs, err := mgr.ListTabs(ctx, "ws1:bot1")
	if err != nil || len(tabs) != 2 {
		t.Fatalf("expected 2 tabs, got %+v err=%v", tabs, err)
	}
	suspended, err := mgr.SuspendIdleTabs(ctx, "ws1:bot1")
	if err != nil || suspended != 1 {
		t.Fatalf("expected 1 suspended idle tab, got %d err=%v", suspended, err)
	}
	if err := mgr.HandleDialog(ctx, "ws1:bot1", true, ""); err != nil {
		t.Fatalf("HandleDialog failed: %v", err)
	}
	seqRes, err := mgr.RunSequence(ctx, "ws1:bot1", []SequenceStep{
		{Action: "click", X: 10, Y: 20},
		{Action: "type", Text: "ciatto"},
		{Action: "snapshot"},
	})
	if err != nil || seqRes.CompletedSteps != 3 {
		t.Fatalf("RunSequence failed: %+v err=%v", seqRes, err)
	}
	nodes, edges := RecordingToWorkflow("Login Flow", "bot1", "https://example.test", []RecordedStep{
		{Action: "click", X: 10, Y: 20},
		{Action: "type", Text: "hello"},
	})
	if len(nodes) != 5 || len(edges) != 4 {
		t.Fatalf("unexpected RecordingToWorkflow counts: nodes=%d edges=%d", len(nodes), len(edges))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) < 6 {
		t.Fatalf("expected >=6 CDP calls, got %d", len(methods))
	}
}
