package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestMarketplaceNicknameFallbackAfterCollisions(t *testing.T) {
	a := testDB(t)
	who := testActor(t, a)
	ctx := context.Background()
	const base = "ab"
	for i := 1; i <= 20; i++ {
		nickname := base
		if i > 1 {
			nickname = fmt.Sprintf("%s_%d", base, i)
		}
		if _, err := a.saveBot(ctx, who, Bot{Name: "Fixture", Nickname: nickname}); err != nil {
			t.Fatalf("collision fixture %s: %v", nickname, err)
		}
	}
	got := a.allocateUniqueNickname(ctx, who.workspace, base)
	if !strings.HasPrefix(got, base+"_") || !nicknamePattern.MatchString(got) {
		t.Fatalf("invalid fallback nickname: %q", got)
	}
	if _, err := a.saveBot(ctx, who, Bot{Name: "New fixture", Nickname: got}); err != nil {
		t.Fatalf("fallback nickname not usable: %v", err)
	}
	other := testActor(t, a)
	if got := a.allocateUniqueNickname(ctx, other.workspace, base); got != base {
		t.Fatalf("another workspace influenced name: %q", got)
	}
}
