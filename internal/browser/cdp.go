package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"

	"golang.org/x/net/websocket"
)

type cdpEnvelope struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

type cdpResponse struct {
	Result json.RawMessage
	Err    error
}

// CDPClient speaks Chrome DevTools Protocol JSON-RPC over WebSocket.
type CDPClient struct {
	ws     *websocket.Conn
	nextID atomic.Int64

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[int64]chan cdpResponse
	closed  bool
}

// DialCDP opens a CDP WebSocket connection to a Chrome page target.
func DialCDP(ctx context.Context, wsURL string) (*CDPClient, error) {
	parsed, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	origin := "http://" + parsed.Host
	if parsed.Scheme == "wss" {
		origin = "https://" + parsed.Host
	}
	cfg, err := websocket.NewConfig(wsURL, origin)
	if err != nil {
		return nil, err
	}
	cfg.Dialer = nil
	type dialRes struct {
		conn *websocket.Conn
		err  error
	}
	ch := make(chan dialRes, 1)
	go func() {
		conn, derr := websocket.DialConfig(cfg)
		ch <- dialRes{conn: conn, err: derr}
	}()
	var conn *websocket.Conn
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		conn = r.conn
	}
	conn.MaxPayloadBytes = 32 << 20
	c := &CDPClient{
		ws:      conn,
		pending: make(map[int64]chan cdpResponse),
	}
	go c.readLoop()
	return c, nil
}

func (c *CDPClient) readLoop() {
	for {
		var raw string
		if err := websocket.Message.Receive(c.ws, &raw); err != nil {
			c.failPending(err)
			return
		}
		var env cdpEnvelope
		if err := json.Unmarshal([]byte(raw), &env); err != nil || env.ID == 0 {
			continue
		}
		c.mu.Lock()
		ch := c.pending[env.ID]
		if ch != nil {
			delete(c.pending, env.ID)
		}
		c.mu.Unlock()
		if ch != nil {
			var res cdpResponse
			if env.Error != nil {
				res.Err = env.Error
			} else {
				res.Result = env.Result
			}
			ch <- res
		}
	}
}

func (c *CDPClient) failPending(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- cdpResponse{Err: err}
	}
	c.mu.Unlock()
}

// Call sends a CDP command and waits for its response.
func (c *CDPClient) Call(ctx context.Context, method string, params any, out any) error {
	if c == nil || c.ws == nil {
		return errors.New("cdp client not connected")
	}
	id := c.nextID.Add(1)
	var paramsBytes json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		paramsBytes = b
	}
	reqBytes, err := json.Marshal(cdpEnvelope{
		ID:     id,
		Method: method,
		Params: paramsBytes,
	})
	if err != nil {
		return err
	}

	ch := make(chan cdpResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("cdp connection closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	c.writeMu.Lock()
	wErr := websocket.Message.Send(c.ws, string(reqBytes))
	c.writeMu.Unlock()
	if wErr != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return wErr
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case resp := <-ch:
		if resp.Err != nil {
			return resp.Err
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	}
}

// Close closes the underlying WebSocket connection.
func (c *CDPClient) Close() error {
	if c == nil {
		return nil
	}
	c.failPending(errors.New("cdp connection closed"))
	if c.ws != nil {
		return c.ws.Close()
	}
	return nil
}
