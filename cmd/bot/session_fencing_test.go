package main

import (
	"context"
	"testing"
	"time"
)

func TestSessionFenceRejectsRefreshCommitAfterLogout(t *testing.T) {
	ctx := context.Background()
	store := newMemorySessionStore()
	valueKey := sessionKey("session-a")
	lockKey := sessionRefreshLockKey("session-a")
	if err := store.Set(ctx, valueKey, "old-session", time.Hour); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	token, acquired, err := store.AcquireFence(ctx, lockKey, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire fence: acquired=%v err=%v", acquired, err)
	}
	if err := store.RevokeFencedValue(ctx, valueKey, lockKey); err != nil {
		t.Fatalf("revoke session: %v", err)
	}
	committed, err := store.CommitFence(ctx, lockKey, token, valueKey, "resurrected", time.Hour)
	if err != nil {
		t.Fatalf("stale commit: %v", err)
	}
	if committed {
		t.Fatal("stale refresh recreated a logged-out session")
	}
	if _, err := store.Get(ctx, valueKey); err == nil {
		t.Fatal("logged-out session was recreated")
	}
}

func TestSessionFenceRejectsSupersededRefreshOwner(t *testing.T) {
	ctx := context.Background()
	store := newMemorySessionStore()
	valueKey := sessionKey("session-b")
	lockKey := sessionRefreshLockKey("session-b")
	oldToken, acquired, err := store.AcquireFence(ctx, lockKey, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire old fence: acquired=%v err=%v", acquired, err)
	}
	if released, err := store.ReleaseFence(ctx, lockKey, oldToken); err != nil || !released {
		t.Fatalf("release old fence: released=%v err=%v", released, err)
	}
	newToken, acquired, err := store.AcquireFence(ctx, lockKey, time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire successor fence: acquired=%v err=%v", acquired, err)
	}
	if committed, err := store.CommitFence(ctx, lockKey, oldToken, valueKey, "stale", time.Hour); err != nil || committed {
		t.Fatalf("superseded owner commit: committed=%v err=%v", committed, err)
	}
	if committed, err := store.CommitFence(ctx, lockKey, newToken, valueKey, "winner", time.Hour); err != nil || !committed {
		t.Fatalf("successor commit: committed=%v err=%v", committed, err)
	}
	got, err := store.Get(ctx, valueKey)
	if err != nil {
		t.Fatalf("read committed session: %v", err)
	}
	if got != "winner" {
		t.Fatalf("session value = %q, want winner", got)
	}
}

func TestManagedSessionRevokeInvalidatesRefreshFence(t *testing.T) {
	ctx := context.Background()
	base := newMemorySessionStore()
	store := &managedSessionStore{base: base}
	id := "session-c"
	if err := base.Set(ctx, sessionKey(id), "old-session", time.Hour); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	token, acquired, err := base.AcquireFence(ctx, sessionRefreshLockKey(id), time.Minute)
	if err != nil || !acquired {
		t.Fatalf("acquire fence: acquired=%v err=%v", acquired, err)
	}
	if err := store.RevokeSession(ctx, id); err != nil {
		t.Fatalf("managed revoke: %v", err)
	}
	if committed, err := base.CommitFence(ctx, sessionRefreshLockKey(id), token, sessionKey(id), "resurrected", time.Hour); err != nil || committed {
		t.Fatalf("commit after managed revoke: committed=%v err=%v", committed, err)
	}
}
