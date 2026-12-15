package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

type rpcWireMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCClient manages bidirectional JSON-RPC 2.0 over newline-delimited stdin/stdout.
type RPCClient struct {
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	writeMu      sync.Mutex
	pendingMu    sync.Mutex
	pending      map[string]chan rpcWireMessage
	nextID       atomic.Int64
	closed       atomic.Bool
	done         chan struct{}
	exitErrMu    sync.Mutex
	exitErr      error
	stderrTail   []string
	stderrMu     sync.Mutex
	onNotify     func(method string, params json.RawMessage)
	onRequest    func(method string, params json.RawMessage) (any, *RPCError)
	onDiagnostic func(line string)
}

func startRPCClient(
	cmd *exec.Cmd,
	groupProcess bool,
	onNotify func(method string, params json.RawMessage),
	onRequest func(method string, params json.RawMessage) (any, *RPCError),
	onDiagnostic func(line string),
) (*RPCClient, error) {
	if groupProcess {
		setProcessGroup(cmd)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	c := &RPCClient{
		cmd:          cmd,
		stdin:        stdin,
		pending:      make(map[string]chan rpcWireMessage),
		done:         make(chan struct{}),
		onNotify:     onNotify,
		onRequest:    onRequest,
		onDiagnostic: onDiagnostic,
	}

	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		c.readStdout(stdout)
	}()
	go func() {
		defer readers.Done()
		c.readStderr(stderr)
	}()
	go func() {
		readers.Wait()
		err := cmd.Wait()
		c.exitErrMu.Lock()
		c.exitErr = err
		c.exitErrMu.Unlock()
		c.failAllPending(err)
		close(c.done)
	}()
	return c, nil
}

func (c *RPCClient) readStdout(r io.Reader) {
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			c.handleLine(trimmed)
		}
		if err != nil {
			return
		}
	}
}

func (c *RPCClient) readStderr(r io.Reader) {
	reader := bufio.NewReaderSize(r, 16*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			c.stderrMu.Lock()
			if len(c.stderrTail) >= 30 {
				c.stderrTail = append(c.stderrTail[1:], trimmed)
			} else {
				c.stderrTail = append(c.stderrTail, trimmed)
			}
			c.stderrMu.Unlock()
			if c.onDiagnostic != nil {
				c.onDiagnostic(trimmed)
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *RPCClient) StderrSummary() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.Join(c.stderrTail, "\n")
}

func normalizeRPCID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	return s
}

func (c *RPCClient) handleLine(line string) {
	var msg rpcWireMessage
	if json.Unmarshal([]byte(line), &msg) != nil {
		if c.onDiagnostic != nil {
			c.onDiagnostic(line)
		}
		return
	}
	idKey := normalizeRPCID(msg.ID)
	if msg.Method != "" && idKey != "" {
		// Server-initiated RPC request
		go func(m rpcWireMessage) {
			var res any
			var rpcErr *RPCError
			if c.onRequest != nil {
				res, rpcErr = c.onRequest(m.Method, m.Params)
			} else {
				rpcErr = &RPCError{Code: -32601, Message: "method not handled: " + m.Method}
			}
			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      m.ID,
			}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				if res == nil {
					res = map[string]any{}
				}
				resp["result"] = res
			}
			_ = c.writeJSONLine(resp)
		}(msg)
		return
	}
	if msg.Method != "" {
		if c.onNotify != nil {
			c.onNotify(msg.Method, msg.Params)
		}
		return
	}
	if idKey != "" {
		c.pendingMu.Lock()
		ch := c.pending[idKey]
		if ch != nil {
			delete(c.pending, idKey)
		}
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- msg
			close(ch)
		}
	}
}

func (c *RPCClient) writeJSONLine(v any) error {
	if c.closed.Load() {
		return errors.New("rpc client closed")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("rpc client closed")
	}
	_, err = c.stdin.Write(b)
	return err
}

// Call invokes a JSON-RPC method and waits for its response.
func (c *RPCClient) Call(ctx context.Context, method string, params any, out any) error {
	idNum := c.nextID.Add(1)
	idKey := strconv.FormatInt(idNum, 10)
	ch := make(chan rpcWireMessage, 1)

	c.pendingMu.Lock()
	if c.closed.Load() {
		c.pendingMu.Unlock()
		return errors.New("rpc client closed")
	}
	c.pending[idKey] = ch
	c.pendingMu.Unlock()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      idNum,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := c.writeJSONLine(req); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		return ctx.Err()
	case <-c.done:
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		c.exitErrMu.Lock()
		exitErr := c.exitErr
		c.exitErrMu.Unlock()
		tail := c.StderrSummary()
		if tail != "" {
			return fmt.Errorf("process exited (%v): %s", exitErr, tail)
		}
		if exitErr != nil {
			return fmt.Errorf("process exited: %w", exitErr)
		}
		return errors.New("process exited unexpectedly")
	case msg, ok := <-ch:
		if !ok {
			return errors.New("rpc response channel closed")
		}
		if msg.Error != nil {
			return msg.Error
		}
		if out != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, out); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	}
}

// Notify sends a JSON-RPC notification without expecting a response.
func (c *RPCClient) Notify(method string, params any) error {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		payload["params"] = params
	}
	return c.writeJSONLine(payload)
}

func (c *RPCClient) failAllPending(err error) {
	c.closed.Store(true)
	msg := "process exited"
	if err != nil {
		msg = err.Error()
	}
	c.pendingMu.Lock()
	pending := c.pending
	c.pending = make(map[string]chan rpcWireMessage)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		ch <- rpcWireMessage{Error: &RPCError{Code: -32000, Message: msg}}
		close(ch)
	}
}

// Done returns a channel closed when the underlying process finishes.
func (c *RPCClient) Done() <-chan struct{} {
	return c.done
}

// Close closes stdin and terminates the child process.
func (c *RPCClient) Close(groupProcess bool, grace time.Duration) {
	if c == nil {
		return
	}
	c.closed.Store(true)
	_ = c.stdin.Close()
	select {
	case <-c.done:
		return
	case <-time.After(250 * time.Millisecond):
	}
	if groupProcess {
		terminateProcessGroup(c.cmd, c.done, grace)
	} else {
		terminateProcessOnly(c.cmd, c.done, grace)
	}
	select {
	case <-c.done:
	case <-time.After(grace + time.Second):
	}
}
