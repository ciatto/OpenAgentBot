package main

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestPublicCloudSignupIsOptIn(t *testing.T) {
	for _, tc := range []struct {
		mode, env, value string
		want             bool
	}{
		{"cloud", "production", "true", true},
		{"local", "production", "true", false},
		{"cloud", "development", "true", false},
		{"cloud", "production", "", false},
	} {
		if got := publicCloudSignup(config{mode: tc.mode, environment: tc.env}, tc.value); got != tc.want {
			t.Fatalf("signup(%v) = %v", tc, got)
		}
	}
}

func TestPublicOnboardingWorkspaceIsolationAndIdempotence(t *testing.T) {
	f := newTenancyFixture(t)
	ctx := context.Background()
	first := humanIdentity{Issuer: f.a.cfg.coreIssuer, ClientID: f.a.cfg.coreClientID, Subject: newID("usr"), Email: "first@example.invalid"}
	if err := f.a.onboardPublicWorkspace(ctx, first); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("unverified signup: %v", err)
	}
	first.EmailVerified = true
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- f.a.onboardPublicWorkspace(ctx, first)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	one, err := f.a.activeMembership(ctx, first, "")
	if err != nil || one.Role != "owner" || one.Workspace == f.ws {
		t.Fatalf("unexpected first membership: %+v %v", one, err)
	}
	var count int
	if err := f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_workspaces WHERE owner_subject=$1", first.Subject).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate owner workspaces = %d: %v", count, err)
	}
	second := first
	second.Subject, second.Email = newID("usr"), "second@example.invalid"
	if err := f.a.onboardPublicWorkspace(ctx, second); err != nil {
		t.Fatal(err)
	}
	two, err := f.a.activeMembership(ctx, second, "")
	if err != nil || two.Role != "owner" || two.Workspace == one.Workspace || two.Workspace == f.ws {
		t.Fatalf("unexpected second membership: %+v %v", two, err)
	}
	if _, err := f.a.resolveMembership(ctx, second, one.Workspace); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("cross workspace lookup: %v", err)
	}
	if _, err := f.a.db.pool.Exec(ctx, "UPDATE bot_workspaces SET status='suspended' WHERE id=$1", one.Workspace); err != nil {
		t.Fatal(err)
	}
	if err := f.a.onboardPublicWorkspace(ctx, first); !errors.Is(err, errWorkspaceAccess) {
		t.Fatalf("suspended workspace signup: %v", err)
	}
}
