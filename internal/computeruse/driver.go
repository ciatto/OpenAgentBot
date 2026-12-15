package computeruse

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

type ExecFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

type WindowInfo struct {
	Title   string `json:"title"`
	AppName string `json:"app_name"`
	Focused bool   `json:"focused"`
}

type PermissionPolicy struct {
	AllowScreenshot bool     `json:"allow_screenshot"`
	AllowClick      bool     `json:"allow_click"`
	AllowType       bool     `json:"allow_type"`
	AllowKey        bool     `json:"allow_key"`
	AllowOpenApp    bool     `json:"allow_open_app"`
	AllowedApps     []string `json:"allowed_apps,omitempty"`
	BlockedApps     []string `json:"blocked_apps,omitempty"`
}

func DefaultPermissionPolicy() PermissionPolicy {
	return PermissionPolicy{
		AllowScreenshot: true,
		AllowClick:      true,
		AllowType:       true,
		AllowKey:        true,
		AllowOpenApp:    true,
	}
}

type Status struct {
	Supported           bool   `json:"supported"`
	Platform            string `json:"platform"`
	ScreenshotAvailable bool   `json:"screenshot_available"`
	InputAvailable      bool   `json:"input_available"`
	Hint                string `json:"hint,omitempty"`
}

type ScreenshotResult struct {
	DataBase64 string `json:"data_base64"`
	MimeType   string `json:"mime_type"`
	Platform   string `json:"platform"`
}

type ActionRequest struct {
	Action  string `json:"action"` // click | type | key | open_app | active_window
	X       int    `json:"x,omitempty"`
	Y       int    `json:"y,omitempty"`
	Text    string `json:"text,omitempty"`
	Key     string `json:"key,omitempty"`
	AppName string `json:"app_name,omitempty"`
}

type ActionResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
}

type Controller struct {
	execFn ExecFunc
	lookFn func(string) (string, error)
	mu     sync.RWMutex
	policy PermissionPolicy
}

func NewController() *Controller {
	return &Controller{
		execFn: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		lookFn: exec.LookPath,
		policy: DefaultPermissionPolicy(),
	}
}

func NewControllerWithExec(execFn ExecFunc, lookFn func(string) (string, error)) *Controller {
	if lookFn == nil {
		lookFn = func(file string) (string, error) { return "/usr/bin/" + file, nil }
	}
	return &Controller{execFn: execFn, lookFn: lookFn, policy: DefaultPermissionPolicy()}
}

func (c *Controller) Policy() PermissionPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.policy
}

func (c *Controller) SetPolicy(p PermissionPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policy = p
}

func (c *Controller) ListWindows(ctx context.Context) ([]WindowInfo, error) {
	return c.platformWindows(ctx)
}

func (c *Controller) Status(ctx context.Context) Status {
	return c.platformStatus(ctx)
}

func (c *Controller) Screenshot(ctx context.Context) (ScreenshotResult, error) {
	if !c.Policy().AllowScreenshot {
		return ScreenshotResult{}, errors.New("captura de tela desabilitada pela política granular de Computer Use")
	}
	raw, mime, plat, err := c.platformScreenshot(ctx)
	if err != nil {
		return ScreenshotResult{}, err
	}
	return ScreenshotResult{
		DataBase64: base64.StdEncoding.EncodeToString(raw),
		MimeType:   mime,
		Platform:   plat,
	}, nil
}

func (c *Controller) PerformAction(ctx context.Context, req ActionRequest) (ActionResult, error) {
	if req.X < 0 || req.Y < 0 || req.X > 16384 || req.Y > 16384 {
		return ActionResult{}, errors.New("coordenadas fora do intervalo válido")
	}
	if len(req.Text) > 8000 {
		return ActionResult{}, errors.New("texto excede o limite de 8000 caracteres")
	}
	pol := c.Policy()
	switch req.Action {
	case "click":
		if !pol.AllowClick {
			return ActionResult{}, errors.New("ação click bloqueada pela política de Computer Use")
		}
	case "type":
		if !pol.AllowType {
			return ActionResult{}, errors.New("ação type bloqueada pela política de Computer Use")
		}
	case "key":
		if !pol.AllowKey {
			return ActionResult{}, errors.New("ação key bloqueada pela política de Computer Use")
		}
	case "open_app":
		if !pol.AllowOpenApp {
			return ActionResult{}, errors.New("abertura de aplicativos bloqueada pela política de Computer Use")
		}
		targetApp := strings.ToLower(strings.TrimSpace(req.AppName))
		for _, blocked := range pol.BlockedApps {
			if strings.EqualFold(strings.TrimSpace(blocked), targetApp) {
				return ActionResult{}, fmt.Errorf("aplicativo %q bloqueado pela política de Computer Use", req.AppName)
			}
		}
		if len(pol.AllowedApps) > 0 {
			ok := false
			for _, allowed := range pol.AllowedApps {
				if strings.EqualFold(strings.TrimSpace(allowed), targetApp) {
					ok = true
					break
				}
			}
			if !ok {
				return ActionResult{}, fmt.Errorf("aplicativo %q não está na allowlist de Computer Use", req.AppName)
			}
		}
	case "active_window":
	default:
		return ActionResult{}, fmt.Errorf("ação desktop inválida: %s", strings.TrimSpace(req.Action))
	}
	return c.platformAction(ctx, req)
}
