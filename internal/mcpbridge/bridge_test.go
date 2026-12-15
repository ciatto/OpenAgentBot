package mcpbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func rpcCall(t *testing.T, url, token, method string, id any, params any) (int, map[string]any) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	if id != nil {
		payload["id"] = id
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return resp.StatusCode, nil
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode rpc %s status=%d err=%v", method, resp.StatusCode, err)
	}
	return resp.StatusCode, out
}

func TestBridgeAuthAndLazyDiscoveryFlow(t *testing.T) {
	bridge, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close(context.Background())

	var invokedQuery string
	sess, err := bridge.CreateSession(SessionOptions{
		SessionName: "ciatto",
		Tools: []ToolSpec{
			{
				Namespace:   "ciatto",
				Name:        "list_agents",
				Description: "List workspace bots",
				Direct:      true,
				ReadOnly:    true,
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					return TextResult(`["ciatto","nilo"]`, nil, false), nil
				},
			},
			{
				Namespace:   "ciatto",
				Name:        "web_search",
				Description: "Search the web with citations",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
				Guidance:    "Cite URLs in final answer.",
				Direct:      false,
				ReadOnly:    true,
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					var in struct {
						Query string `json:"query"`
					}
					_ = json.Unmarshal(args, &in)
					invokedQuery = in.Query
					return TextResult("found: "+in.Query, map[string]any{"ok": true}, false), nil
				},
			},
			{
				Namespace:   "coolify",
				Name:        "list_applications",
				Description: "List deployed applications in Coolify",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"server":{"type":"string"}}}`),
				Direct:      false,
				ReadOnly:    true,
				Handler: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
					return TextResult("apps: 3", nil, false), nil
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unauthorized must fail with 401
	status, _ := rpcCall(t, sess.URL, "wrong-token", "tools/list", 1, map[string]any{})
	if status != http.StatusUnauthorized {
		t.Fatalf("status=%d, want 401", status)
	}

	// 2. Initialize + initialized notification
	status, initResp := rpcCall(t, sess.URL, sess.Token, "initialize", 1, map[string]any{"protocolVersion": "2025-11-25"})
	if status != http.StatusOK || initResp["result"] == nil {
		t.Fatalf("init failed: %d %+v", status, initResp)
	}
	status, _ = rpcCall(t, sess.URL, sess.Token, "notifications/initialized", nil, map[string]any{})
	if status != http.StatusAccepted {
		t.Fatalf("initialized notification status=%d, want 202", status)
	}

	// 3. tools/list must include only direct tool + 3 discovery tools
	status, listResp := rpcCall(t, sess.URL, sess.Token, "tools/list", 2, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d", status)
	}
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "list_agents") || !strings.Contains(joined, "tool_search") || !strings.Contains(joined, "tool_describe") || !strings.Contains(joined, "tool_call") {
		t.Fatalf("missing expected direct/discovery tools: %v", names)
	}
	if strings.Contains(joined, "web_search") || strings.Contains(joined, "list_applications") {
		t.Fatalf("deferred tools leaked into tools/list: %v", names)
	}

	// 4. tool_search strong match includes inline inputSchema
	status, searchResp := rpcCall(t, sess.URL, sess.Token, "tools/call", 3, map[string]any{
		"name":      "tool_search",
		"arguments": map[string]any{"query": "web_search"},
	})
	if status != http.StatusOK {
		t.Fatalf("tool_search status=%d", status)
	}
	searchText := searchResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(searchText, "ciatto.web_search") || !strings.Contains(searchText, "inputSchema") || !strings.Contains(searchText, "Cite URLs") {
		t.Fatalf("tool_search missing inline schema/guidance: %s", searchText)
	}

	// 5. tool_describe resolves deferred tool
	status, descResp := rpcCall(t, sess.URL, sess.Token, "tools/call", 4, map[string]any{
		"name":      "tool_describe",
		"arguments": map[string]any{"name": "coolify.list_applications"},
	})
	if status != http.StatusOK {
		t.Fatalf("tool_describe status=%d", status)
	}
	descText := descResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(descText, "coolify.list_applications") || !strings.Contains(descText, "server") {
		t.Fatalf("tool_describe failed: %s", descText)
	}

	// 6. tool_call blocks recursive discovery calls
	_, recResp := rpcCall(t, sess.URL, sess.Token, "tools/call", 5, map[string]any{
		"name":      "tool_call",
		"arguments": map[string]any{"name": "tool_search", "arguments": map[string]any{}},
	})
	if recResp["result"].(map[string]any)["isError"] != true {
		t.Fatalf("recursive discovery call was not rejected: %+v", recResp)
	}

	// 7. tool_call invokes deferred tool cleanly
	_, callResp := rpcCall(t, sess.URL, sess.Token, "tools/call", 6, map[string]any{
		"name":      "tool_call",
		"arguments": map[string]any{"tool": "ciatto.web_search", "arguments": map[string]any{"query": "golang 1.27"}},
	})
	if invokedQuery != "golang 1.27" || callResp["result"].(map[string]any)["isError"] == true {
		t.Fatalf("tool_call failed: query=%q resp=%+v", invokedQuery, callResp)
	}

	// 8. Close revokes route immediately
	sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = ctx
	status, _ = rpcCall(t, sess.URL, sess.Token, "tools/list", 7, map[string]any{})
	if status != http.StatusUnauthorized {
		t.Fatalf("closed route still responded %d", status)
	}
}

// Both entry points resolve the same session-bound handler, including errors.
func TestBridgeDirectAndDeferredDispatchShareHandler(t *testing.T) {
	bridge, err := NewBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close(context.Background())
	handler := func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("guarded", map[string]any{"arguments": string(args)}, true), nil
	}
	session, err := bridge.CreateSession(SessionOptions{Tools: []ToolSpec{{Namespace: "fixture", Name: "guarded", Direct: true, Handler: handler}}})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	other, err := bridge.CreateSession(SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	args := map[string]any{"value": "fixture"}
	_, direct := rpcCall(t, session.URL, session.Token, "tools/call", 1, map[string]any{"name": "guarded", "arguments": args})
	_, deferred := rpcCall(t, session.URL, session.Token, "tools/call", 2, map[string]any{"name": "tool_call", "arguments": map[string]any{"name": "fixture.guarded", "arguments": args}})
	d, _ := json.Marshal(direct["result"])
	f, _ := json.Marshal(deferred["result"])
	if string(d) != string(f) || direct["result"].(map[string]any)["isError"] != true {
		t.Fatalf("guard mismatch direct=%s deferred=%s", d, f)
	}
	for _, call := range []map[string]any{{"name": "fixture.guarded", "arguments": args}, {"name": "tool_call", "arguments": map[string]any{"name": "fixture.guarded", "arguments": args}}} {
		_, denied := rpcCall(t, other.URL, other.Token, "tools/call", 3, call)
		if denied["result"].(map[string]any)["isError"] != true {
			t.Fatal("foreign session executed tool")
		}
	}
}
