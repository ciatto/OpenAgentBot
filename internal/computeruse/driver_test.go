package computeruse

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestComputerUseControllerBoundsAndMockExec(t *testing.T) {
	var called []string
	ctrl := NewControllerWithExec(func(_ context.Context, name string, args ...string) ([]byte, error) {
		called = append(called, name+" "+strings.Join(args, " "))
		if name == "screencapture" && len(args) > 0 {
			return nil, errors.New("mock screenshot stop")
		}
		return []byte("Xcode"), nil
	}, func(file string) (string, error) {
		return "/usr/bin/" + file, nil
	})

	ctx := context.Background()
	st := ctrl.Status(ctx)
	if !st.Supported {
		t.Fatalf("expected supported platform, got %+v", st)
	}

	if _, err := ctrl.PerformAction(ctx, ActionRequest{Action: "click", X: -1, Y: 10}); err == nil {
		t.Fatal("expected negative coordinate rejection")
	}
	if _, err := ctrl.PerformAction(ctx, ActionRequest{Action: "unknown"}); err == nil {
		t.Fatal("expected invalid action rejection")
	}

	res, err := ctrl.PerformAction(ctx, ActionRequest{Action: "active_window"})
	if err != nil || !res.OK {
		t.Fatalf("active_window failed: %+v %v", res, err)
	}
	resType, err := ctrl.PerformAction(ctx, ActionRequest{Action: "type", Text: "hello world"})
	if err != nil || !resType.OK {
		t.Fatalf("type failed: %+v %v", resType, err)
	}
	if _, err := ctrl.ListWindows(ctx); err != nil {
		t.Fatalf("ListWindows failed: %v", err)
	}

	ctrl.SetPolicy(PermissionPolicy{
		AllowScreenshot: false,
		AllowClick:      true,
		AllowType:       true,
		AllowKey:        true,
		AllowOpenApp:    true,
		BlockedApps:     []string{"Terminal"},
	})
	if _, err := ctrl.Screenshot(ctx); err == nil {
		t.Fatal("expected screenshot denied by policy")
	}
	if _, err := ctrl.PerformAction(ctx, ActionRequest{Action: "open_app", AppName: "Terminal"}); err == nil {
		t.Fatal("expected blocked app denied by policy")
	}
	if len(called) < 2 {
		t.Fatalf("expected >=2 calls, got %v", called)
	}
}
