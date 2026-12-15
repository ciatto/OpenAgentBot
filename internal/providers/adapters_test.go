package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAll12DedicatedAdaptersAndIsolatedVersioning(t *testing.T) {
	adapters := AllDedicatedAdapters()
	if len(adapters) != 12 {
		t.Fatalf("expected 12 dedicated adapters, got %d", len(adapters))
	}

	tmp := t.TempDir()
	rm := NewRuntimeManagerWithExec(tmp, func(_ context.Context, dir, bin string, args ...string) ([]byte, error) {
		binDir := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(binDir, "grok"), []byte("#!/bin/sh\necho 1.2.3\n"), 0755); err != nil {
			return nil, err
		}
		return []byte("installed"), nil
	})

	ctx := context.Background()
	if _, _, err := rm.InstallVersion(ctx, ProviderGrok, "1.1.0"); err != nil {
		t.Fatalf("install 1.1.0 failed: %v", err)
	}
	if _, bin, err := rm.InstallVersion(ctx, ProviderGrok, "1.2.0"); err != nil || bin == "" {
		t.Fatalf("install 1.2.0 failed: %v bin=%s", err, bin)
	}
	if got := rm.ActiveVersion(ProviderGrok); got != "1.2.0" {
		t.Fatalf("expected active 1.2.0, got %s", got)
	}
	if err := rm.SwitchVersion(ProviderGrok, "1.1.0"); err != nil {
		t.Fatalf("switch back to 1.1.0 failed: %v", err)
	}
	if got := rm.ActiveVersion(ProviderGrok); got != "1.1.0" {
		t.Fatalf("expected switched version 1.1.0, got %s", got)
	}

	diag := rm.DiagnoseProvider(ctx, NewACPDriver(ProviderGrok, NewRegistry(tmp)), AccountConfig{ProviderID: ProviderGrok, APIKey: "xai-test"}, map[string]any{"live_search": true})
	if !diag.Installed || !diag.Managed || !diag.LoggedIn || !diag.SessionRecoverySupported {
		t.Fatalf("unexpected diagnostics: %+v", diag)
	}
}
