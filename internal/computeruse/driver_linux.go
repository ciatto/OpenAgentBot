//go:build linux

package computeruse

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (c *Controller) platformStatus(_ context.Context) Status {
	_, scrotErr := c.lookFn("scrot")
	_, grimErr := c.lookFn("grim")
	_, xdoErr := c.lookFn("xdotool")
	return Status{
		Supported:           scrotErr == nil || grimErr == nil || xdoErr == nil,
		Platform:            "linux",
		ScreenshotAvailable: scrotErr == nil || grimErr == nil,
		InputAvailable:      xdoErr == nil,
		Hint:                "Instale scrot/grim e xdotool com DISPLAY ou WAYLAND_DISPLAY configurado.",
	}
}

func (c *Controller) platformScreenshot(ctx context.Context) ([]byte, string, string, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ciatto-cu-%d.png", os.Getpid()))
	defer os.Remove(tmp)
	if _, err := c.lookFn("scrot"); err == nil {
		if _, err := c.execFn(ctx, "scrot", tmp); err != nil {
			return nil, "", "linux", err
		}
	} else {
		if _, err := c.execFn(ctx, "grim", tmp); err != nil {
			return nil, "", "linux", err
		}
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, "", "linux", err
	}
	return data, "image/png", "linux", nil
}

func (c *Controller) platformAction(ctx context.Context, req ActionRequest) (ActionResult, error) {
	switch req.Action {
	case "click":
		out, err := c.execFn(ctx, "xdotool", "mousemove", "--sync", fmt.Sprint(req.X), fmt.Sprint(req.Y), "click", "1")
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	case "type":
		out, err := c.execFn(ctx, "xdotool", "type", "--clearmodifiers", req.Text)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	case "key":
		key := req.Key
		if strings.EqualFold(key, "enter") {
			key = "Return"
		}
		out, err := c.execFn(ctx, "xdotool", "key", key)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	case "active_window":
		out, err := c.execFn(ctx, "xdotool", "getactivewindow", "getwindowname")
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	default:
		return ActionResult{}, errors.New("ação não suportada em Linux headless")
	}
}

func (c *Controller) platformWindows(ctx context.Context) ([]WindowInfo, error) {
	out, err := c.execFn(ctx, "wmctrl", "-l")
	if err != nil {
		out, err = c.execFn(ctx, "xdotool", "getactivewindow", "getwindowname")
		if err != nil {
			return nil, err
		}
		title := strings.TrimSpace(string(out))
		if title == "" {
			return nil, nil
		}
		return []WindowInfo{{Title: title, AppName: "linux-x11", Focused: true}}, nil
	}
	var res []WindowInfo
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 {
			title := strings.Join(fields[3:], " ")
			res = append(res, WindowInfo{Title: title, AppName: fields[2], Focused: len(res) == 0})
		}
	}
	return res, nil
}
