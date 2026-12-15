//go:build windows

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
	_, psErr := c.lookFn("powershell.exe")
	return Status{
		Supported:           psErr == nil,
		Platform:            "windows",
		ScreenshotAvailable: psErr == nil,
		InputAvailable:      psErr == nil,
		Hint:                "Windows utiliza PowerShell System.Drawing / SendKeys para Computer Use.",
	}
}

func (c *Controller) platformScreenshot(ctx context.Context) ([]byte, string, string, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ciatto-cu-%d.png", os.Getpid()))
	defer os.Remove(tmp)
	script := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms,System.Drawing;$b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds;$bmp=New-Object System.Drawing.Bitmap $b.Width,$b.Height;$g=[System.Drawing.Graphics]::FromImage($bmp);$g.CopyFromScreen($b.Location,[System.Drawing.Point]::Empty,$b.Size);$bmp.Save('%s')`, tmp)
	if _, err := c.execFn(ctx, "powershell.exe", "-NoProfile", "-Command", script); err != nil {
		return nil, "", "windows", err
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, "", "windows", err
	}
	return data, "image/png", "windows", nil
}

func (c *Controller) platformAction(ctx context.Context, req ActionRequest) (ActionResult, error) {
	switch req.Action {
	case "type":
		b, _ := json.Marshal(req.Text)
		script := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms;[System.Windows.Forms.SendKeys]::SendWait(%s)`, string(b))
		out, err := c.execFn(ctx, "powershell.exe", "-NoProfile", "-Command", script)
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	case "open_app":
		b, _ := json.Marshal(req.AppName)
		out, err := c.execFn(ctx, "powershell.exe", "-NoProfile", "-Command", "Start-Process "+string(b))
		return ActionResult{OK: err == nil, Output: strings.TrimSpace(string(out))}, err
	default:
		return ActionResult{}, errors.New("ação não implementada via PowerShell simples")
	}
}

func (c *Controller) platformWindows(ctx context.Context) ([]WindowInfo, error) {
	script := `Get-Process | Where-Object {$_.MainWindowTitle -ne ""} | Select-Object -ExpandProperty MainWindowTitle`
	out, err := c.execFn(ctx, "powershell.exe", "-NoProfile", "-Command", script)
	if err != nil {
		return nil, err
	}
	var res []WindowInfo
	for _, line := range strings.Split(string(out), "\n") {
		title := strings.TrimSpace(line)
		if title != "" {
			res = append(res, WindowInfo{Title: title, AppName: "windows", Focused: len(res) == 0})
		}
	}
	return res, nil
}
