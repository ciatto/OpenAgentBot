package mcpbridge

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const defaultToolTimeout = 180 * time.Second

// SessionOptions configures a single isolated MCP bridge route for an agent session.
type SessionOptions struct {
	SessionName string
	Tools       []ToolSpec
	ToolTimeout time.Duration
	onClose     func()
}

// Session represents an active authenticated loopback MCP route.
type Session struct {
	Name   string
	URL    string
	Token  string
	bridge *Bridge
}

// Close unregisters this session's Bearer token immediately.
func (s *Session) Close() {
	if s == nil || s.bridge == nil {
		return
	}
	s.bridge.removeRoute(s.Token)
}

type route struct {
	token       string
	sessionID   string
	catalog     *catalog
	toolTimeout time.Duration
	onClose     func()
}

// Bridge runs a loopback-only HTTP Streamable MCP server (127.0.0.1:<ephemeral>)
// shared across local provider sessions, isolating each session by a random 32-byte
// Bearer token verified with constant-time comparison.
type Bridge struct {
	mu       sync.RWMutex
	listener net.Listener
	server   *http.Server
	baseURL  string
	routes   map[string]*route
	closed   bool
}

// NewBridge starts a loopback-only HTTP server on 127.0.0.1:0.
func NewBridge() (*Bridge, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen mcp bridge: %w", err)
	}
	b := &Bridge{
		listener: ln,
		baseURL:  "http://" + ln.Addr().String() + "/mcp",
		routes:   make(map[string]*route),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", b.handleMCP)
	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      defaultToolTimeout + 30*time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		_ = b.server.Serve(ln)
	}()
	return b, nil
}

// BaseURL returns the loopback MCP endpoint URL.
func (b *Bridge) BaseURL() string {
	return b.baseURL
}

// CreateSession registers a fresh authenticated MCP route for one agent session.
func (b *Bridge) CreateSession(opts SessionOptions) (*Session, error) {
	if b == nil {
		return nil, errors.New("mcp bridge is nil")
	}
	token, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	sessID, err := randomToken(16)
	if err != nil {
		return nil, err
	}
	timeout := opts.ToolTimeout
	if timeout <= 0 {
		timeout = defaultToolTimeout
	}
	name := strings.TrimSpace(opts.SessionName)
	if name == "" {
		name = "ciatto"
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("mcp bridge closed")
	}
	b.routes[token] = &route{
		token:       token,
		sessionID:   sessID,
		catalog:     newCatalog(opts.Tools),
		toolTimeout: timeout,
		onClose:     opts.onClose,
	}
	return &Session{
		Name:   name,
		URL:    b.baseURL,
		Token:  token,
		bridge: b,
	}, nil
}

func (b *Bridge) removeRoute(token string) {
	b.mu.Lock()
	rt := b.routes[token]
	delete(b.routes, token)
	b.mu.Unlock()
	if rt != nil && rt.onClose != nil {
		rt.onClose()
	}
}

func (b *Bridge) lookupRoute(authHeader string) (*route, bool) {
	const prefix = "Bearer "
	if len(authHeader) <= len(prefix) || !strings.EqualFold(authHeader[:len(prefix)], prefix) {
		return nil, false
	}
	presented := strings.TrimSpace(authHeader[len(prefix):])
	if presented == "" {
		return nil, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	var matched *route
	for tok, r := range b.routes {
		if len(tok) == len(presented) && subtle.ConstantTimeCompare([]byte(tok), []byte(presented)) == 1 {
			matched = r
		}
	}
	return matched, matched != nil
}

// Close shuts down the loopback HTTP server gracefully.
func (b *Bridge) Close(ctx context.Context) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	routes := b.routes
	b.routes = make(map[string]*route)
	srv := b.server
	b.mu.Unlock()
	for _, rt := range routes {
		if rt.onClose != nil {
			rt.onClose()
		}
	}
	if srv != nil {
		return srv.Shutdown(ctx)
	}
	return nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (b *Bridge) handleMCP(w http.ResponseWriter, r *http.Request) {
	rt, ok := b.lookupRoute(r.Header.Get("Authorization"))
	if !ok {
		writeRPCError(w, http.StatusUnauthorized, nil, -32001, "unauthorized")
		return
	}
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"error":"use POST for JSON-RPC"}`))
		return
	case http.MethodPost:
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "invalid request body")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.Method) == "" {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "invalid JSON-RPC payload")
		return
	}

	w.Header().Set("Mcp-Session-Id", rt.sessionID)
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
		return
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
		return
	case "initialize":
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "ciatto-mcp-bridge",
				"version": "2.0.0",
			},
		})
		return
	case "server/discover":
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2026-07-28",
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "ciatto-mcp-bridge",
				"version": "2.0.0",
			},
			"tools": rt.catalog.mcpToolList(),
		})
		return
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{
			"tools": rt.catalog.mcpToolList(),
		})
		return
	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil || strings.TrimSpace(callParams.Name) == "" {
			writeRPCError(w, http.StatusOK, req.ID, -32602, "missing tool name")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), rt.toolTimeout)
		defer cancel()
		res := rt.dispatch(ctx, callParams.Name, callParams.Arguments)
		writeRPCResult(w, req.ID, res)
		return
	default:
		if isNotification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCError(w, http.StatusOK, req.ID, -32601, "method not found: "+req.Method)
	}
}

func (rt *route) dispatch(ctx context.Context, name string, args json.RawMessage) ToolResult {
	name = strings.TrimSpace(name)
	switch name {
	case "tool_search":
		return rt.catalog.handleSearch(args)
	case "tool_describe":
		return rt.catalog.handleDescribe(args)
	case "tool_call":
		return rt.catalog.handleToolCall(ctx, args)
	}
	spec, ok := rt.catalog.resolve(name)
	if !ok || spec.Handler == nil {
		return TextResult(fmt.Sprintf("Tool %q is not available in this session.", name), nil, true)
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	res, err := spec.Handler(ctx, args)
	if err != nil {
		return TextResult(err.Error(), nil, true)
	}
	return res
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage(`null`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage(`null`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func randomToken(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
