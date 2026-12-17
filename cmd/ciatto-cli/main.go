// ciatto-cli uses the existing scoped /v1 API; it does not control the host,
// install agent CLIs, or bypass workspace membership and action policy.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

const cliVersion = "0.4.0"

const (
	exitOK         = 0
	exitArgs       = 2
	exitAuth       = 3
	exitTransport  = 4
	exitRemote     = 5
	exitIncomplete = 6
)

type client struct {
	base  string
	token string
	http  *http.Client
}

type output struct {
	OK         bool            `json:"ok"`
	Command    string          `json:"command"`
	HTTPStatus int             `json:"http_status,omitempty"`
	Status     string          `json:"status,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
}

func printResult(w io.Writer, res output) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(res)
}

func allowedOrigin(raw string) (string, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || u.Opaque != "" {
		return "", errors.New("server must be an origin URL, without credentials, path, query or fragment")
	}
	if u.Scheme != "https" {
		host := strings.ToLower(u.Hostname())
		ip := net.ParseIP(host)
		if u.Scheme != "http" || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return "", errors.New("insecure HTTP is only supported on loopback")
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func tokenFromEnv() (string, error) {
	raw := strings.TrimSpace(os.Getenv("CIATTO_BOT_API_TOKEN"))
	file := strings.TrimSpace(os.Getenv("CIATTO_BOT_API_TOKEN_FILE"))
	if raw != "" && file != "" {
		return "", errors.New("use either CIATTO_BOT_API_TOKEN or CIATTO_BOT_API_TOKEN_FILE")
	}
	if file != "" {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			return "", errors.New("token file unavailable")
		}
		if info.Mode().Perm()&0o077 != 0 {
			return "", errors.New("token file must be private (chmod 600)")
		}
		b, err := os.ReadFile(file)
		if err != nil || len(b) > 8192 {
			return "", errors.New("token file unreadable or oversized")
		}
		raw = strings.TrimSpace(string(b))
	}
	if !strings.HasPrefix(raw, "cbt_") || len(raw) < 12 || strings.ContainsFunc(raw, func(r rune) bool { return r <= 32 }) {
		return "", errors.New("a valid cbt_ API token is required in the environment or private file")
	}
	return raw, nil
}

func makeClient() (client, error) {
	server := strings.TrimSpace(os.Getenv("CIATTO_BOT_API_URL"))
	if server == "" {
		return client{}, errors.New("configure CIATTO_BOT_API_URL explicitly for this AgentBot installation")
	}
	origin, err := allowedOrigin(server)
	if err != nil {
		return client{}, err
	}
	token, err := tokenFromEnv()
	if err != nil {
		return client{}, err
	}
	return client{base: origin, token: token, http: &http.Client{
		Timeout:       55 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c client) request(ctx context.Context, method, route string, payload any) (output, int) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return output{Error: "invalid JSON payload"}, exitArgs
		}
		if len(b) > 512<<10 {
			return output{Error: "payload exceeds 512 KiB"}, exitArgs
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+route, body)
	if err != nil {
		return output{Error: "invalid request"}, exitArgs
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return output{Error: "request failed or timed out"}, exitTransport
	}
	defer res.Body.Close()
	content, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if err != nil || len(content) > 2<<20 {
		return output{Error: "server response exceeded 2 MiB"}, exitRemote
	}
	out := output{HTTPStatus: res.StatusCode}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		out.Error = "token rejected or insufficient API scopes"
		return out, exitAuth
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		out.Error = fmt.Sprintf("server returned HTTP %d", res.StatusCode)
		return out, exitRemote
	}
	if !json.Valid(content) {
		out.Error = "server returned invalid JSON"
		return out, exitRemote
	}
	out.OK = true
	out.Result = content
	var data map[string]any
	if json.Unmarshal(content, &data) == nil {
		out.Status, _ = data["status"].(string)
	}
	return out, exitOK
}

func usage() string {
	return "usage: ciatto-cli run --agent ID --message TEXT [--wait] [--json]; agents list; groups list; workflows list|trigger --id ID [--input FILE]; approvals list; team validate|plan|check|apply --file team.yaml [--check]; nano chat [--lang pt|en|es] [--model FILE --sha256 HASH]; nano [--experimental] --model FILE --sha256 HASH --text TEXT; version"
}

func run(ctx context.Context, args []string) (output, int) {
	if len(args) == 0 {
		return output{Error: usage()}, exitArgs
	}
	if args[0] == "nano" {
		if len(args) > 1 && args[1] == "chat" {
			return runNanoChat(args[2:], os.Stdin, os.Stdout)
		}
		return runNano(args[1:])
	}
	if args[0] == "version" {
		return output{OK: true, Command: "version", Status: cliVersion}, exitOK
	}
	kind := args[0]
	var route, method, command string
	var payload any
	var wait bool
	var content string
	switch kind {
	case "run":
		flags := flag.NewFlagSet("run", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		agent := flags.String("agent", "", "")
		msg := flags.String("message", "", "")
		file := flags.String("file", "", "")
		thread := flags.String("thread", "", "")
		flags.BoolVar(&wait, "wait", false, "")
		_ = flags.Bool("json", true, "")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *agent == "" || (*msg == "" && *file == "") || (*msg != "" && *file != "") {
			return output{Command: "run", Error: usage()}, exitArgs
		}
		content = *msg
		if *file != "" {
			var b []byte
			var err error
			if *file == "-" {
				b, err = io.ReadAll(io.LimitReader(os.Stdin, 65537))
			} else {
				b, err = os.ReadFile(*file)
			}
			if err != nil || len(b) > 65536 {
				return output{Command: "run", Error: "message input unreadable or oversized"}, exitArgs
			}
			content = string(b)
		}
		if strings.TrimSpace(content) == "" || len(content) > 65536 {
			return output{Command: "run", Error: "message required (max 64 KiB)"}, exitArgs
		}
		route = "/v1/agents/" + url.PathEscape(*agent) + "/chat"
		method = http.MethodPost
		payload = map[string]any{"message": content, "thread_id": *thread, "wait": wait}
		command = "run"
	case "agents":
		if len(args) != 2 || args[1] != "list" {
			return output{Command: "agents", Error: usage()}, exitArgs
		}
		route = "/v1/agents"
		method = http.MethodGet
		command = "agents.list"
	case "groups":
		if len(args) != 2 || args[1] != "list" {
			return output{Command: "groups", Error: usage()}, exitArgs
		}
		route = "/v1/groups"
		method = http.MethodGet
		command = "groups.list"
	case "team":
		return teamCommand(ctx, args[1:])
	case "workflows":
		if len(args) < 2 {
			return output{Command: "workflows", Error: usage()}, exitArgs
		}
		command = "workflows." + args[1]
		switch args[1] {
		case "list":
			if len(args) != 2 {
				return output{Command: command, Error: usage()}, exitArgs
			}
			route = "/v1/workflows"
			method = http.MethodGet
		case "trigger":
			flags := flag.NewFlagSet("workflows trigger", flag.ContinueOnError)
			flags.SetOutput(io.Discard)
			id := flags.String("id", "", "")
			input := flags.String("input", "", "")
			_ = flags.Bool("json", true, "")
			if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *id == "" {
				return output{Command: command, Error: usage()}, exitArgs
			}
			payload = map[string]any{}
			if *input != "" {
				file, err := os.Open(*input)
				if err != nil {
					return output{Command: command, Error: "input JSON file unreadable"}, exitArgs
				}
				b, err := io.ReadAll(io.LimitReader(file, (512<<10)+1))
				_ = file.Close()
				if err != nil || len(b) > 512<<10 || json.Unmarshal(b, &payload) != nil {
					return output{Command: command, Error: "expected a JSON object <=512 KiB"}, exitArgs
				}
				if _, ok := payload.(map[string]any); !ok {
					return output{Command: command, Error: "workflow input must be an object"}, exitArgs
				}
			}
			route = "/v1/workflows/" + url.PathEscape(*id) + "/trigger"
			method = http.MethodPost
		default:
			return output{Command: command, Error: usage()}, exitArgs
		}
	case "approvals":
		if len(args) != 2 || args[1] != "list" {
			return output{Command: "approvals", Error: usage()}, exitArgs
		}
		command = "approvals.list"
		route = "/v1/approvals"
		method = http.MethodGet
	default:
		return output{Command: kind, Error: usage()}, exitArgs
	}
	// Prevent malformed IDs from introducing "/" or non-canonical path segments.
	// Empty IDs were rejected above; one path segment only is permitted.
	if method == http.MethodPost {
		parts := strings.Split(strings.Trim(route, "/"), "/")
		for _, part := range parts {
			unescaped, err := url.PathUnescape(part)
			if err != nil || unescaped == "." || unescaped == ".." || (strings.ContainsRune(unescaped, 47) || strings.ContainsRune(unescaped, 92)) {
				return output{Command: command, Error: "invalid identifier"}, exitArgs
			}
		}
	}
	c, err := makeClient()
	if err != nil {
		return output{Command: command, Error: err.Error()}, exitArgs
	}
	_ = path.Clean(route)
	out, exit := c.request(ctx, method, route, payload)
	out.Command = command
	if exit != exitOK {
		return out, exit
	}
	if command == "run" && wait {
		if out.Status == "failed" || out.Status == "cancelled" || out.Status == "interrupted" {
			out.OK = false
			out.Error = "task finished unsuccessfully"
			return out, exitRemote
		}
		if out.Status != "succeeded" {
			// A 202 is an accepted task, not a completed task. Never invent success.
			out.OK = false
			out.Error = "task accepted but not completed within the wait window"
			return out, exitIncomplete
		}
	}
	if command == "workflows.trigger" {
		if out.Status == "failed" || out.Status == "cancelled" {
			out.OK = false
			out.Error = "workflow failed"
			return out, exitRemote
		}
		if out.Status == "awaiting_approval" {
			out.OK = false
			out.Error = "workflow awaits human approval"
			return out, exitIncomplete
		}
	}
	return out, exitOK
}

func main() {
	res, code := run(context.Background(), os.Args[1:])
	printResult(os.Stdout, res)
	os.Exit(code)
}
