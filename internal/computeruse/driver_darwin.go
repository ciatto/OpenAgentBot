//go:build darwin

package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Controller) platformStatus(_ context.Context) Status {
	_, scErr := c.lookFn("screencapture")
	_, osaErr := c.lookFn("osascript")
	_, clickErr := c.lookFn("cliclick")
	hint := "macOS suporta screencapture + osascript (conceda Gravação de Tela e Acessibilidade em Ajustes do Sistema caso solicitado)."
	if clickErr == nil {
		hint += " cliclick detectado para cliques precisos."
	}
	return Status{
		Supported:           true,
		Platform:            "darwin",
		ScreenshotAvailable: scErr == nil,
		InputAvailable:      osaErr == nil,
		Hint:                hint,
	}
}

func (c *Controller) platformScreenshot(ctx context.Context) ([]byte, string, string, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ciatto-cu-%d.jpg", os.Getpid()))
	defer os.Remove(tmp)
	if _, err := c.execFn(ctx, "screencapture", "-x", "-t", "jpg", tmp); err != nil {
		return nil, "", "darwin", err
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, "", "darwin", err
	}
	return data, "image/jpeg", "darwin", nil
}

func appleScriptString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (c *Controller) platformAction(ctx context.Context, req ActionRequest) (ActionResult, error) {
	switch req.Action {
	case "click":
		if _, err := c.lookFn("cliclick"); err == nil {
			out, err := c.execFn(ctx, "cliclick", fmt.Sprintf("c:%d,%d", req.X, req.Y))
			return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
		}
		script := fmt.Sprintf(`tell application "System Events" to click at {%d, %d}`, req.X, req.Y)
		out, err := c.execFn(ctx, "osascript", "-e", script)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err

	case "type":
		if strings.TrimSpace(req.Text) == "" {
			return ActionResult{}, errors.New("text obrigatório")
		}
		script := fmt.Sprintf(`tell application "System Events" to keystroke %s`, appleScriptString(req.Text))
		out, err := c.execFn(ctx, "osascript", "-e", script)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err

	case "key":
		code := 36 // Return default
		switch strings.ToLower(strings.TrimSpace(req.Key)) {
		case "enter", "return":
			code = 36
		case "escape", "esc":
			code = 53
		case "tab":
			code = 48
		case "space":
			code = 49
		case "backspace":
			code = 51
		}
		script := fmt.Sprintf(`tell application "System Events" to key code %d`, code)
		out, err := c.execFn(ctx, "osascript", "-e", script)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err

	case "open_app":
		name := strings.TrimSpace(req.AppName)
		if name == "" || strings.ContainsAny(name, `/\;|&$`) {
			return ActionResult{}, errors.New("nome do aplicativo inválido")
		}
		out, err := c.execFn(ctx, "open", "-a", name)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err

	case "active_window":
		script := `tell application "System Events" to get name of first application process whose frontmost is true`
		out, err := c.execFn(ctx, "osascript", "-e", script)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err

	default:
		return ActionResult{}, errors.New("ação não suportada")
	}
}

func (c *Controller) platformWindows(ctx context.Context) ([]WindowInfo, error) {
	script := `tell application "System Events" to get {name, (frontmost)} of every application process whose visible is true`
	out, err := c.execFn(ctx, "osascript", "-e", script)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(string(out))
	var res []WindowInfo
	for _, token := range strings.Split(raw, ",") {
		name := strings.TrimSpace(token)
		if name == "" || name == "true" || name == "false" {
			continue
		}
		res = append(res, WindowInfo{Title: name, AppName: name, Focused: len(res) == 0})
	}
	return res, nil
}
