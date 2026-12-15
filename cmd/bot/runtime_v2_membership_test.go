package main

import (
	"errors"
	"testing"
)

func TestRuntimeV2ActiveBotAndGroupMembership(t *testing.T) {
	bots := []Bot{{ID: "active", Status: "active"}, {ID: "disabled", Status: "disabled"}}
	for _, tc := range []struct {
		id      string
		allowed bool
	}{{"active", true}, {"disabled", false}, {"missing", false}, {"", false}} {
		got, err := activeRuntimeV2Bot(bots, tc.id)
		if tc.allowed {
			if err != nil || got.ID != tc.id {
				t.Fatalf("active bot rejected: %v", err)
			}
		} else if !errors.Is(err, errInvalid) {
			t.Fatalf("invalid bot admitted: %s", tc.id)
		}
	}
	for _, tc := range []struct {
		channel, id string
		members     []Bot
		allowed     bool
	}{
		{"group_fixture", "active", bots, true},
		{"group_fixture", "missing", bots, false},
		{"group_fixture", "active", nil, false},
		{"active", "active", nil, true},
		{"ciatto", "active", nil, true},
	} {
		if got := runtimeV2ChannelAllowsBot(tc.channel, tc.id, tc.members); got != tc.allowed {
			t.Fatalf("unexpected group membership result: %+v", tc)
		}
	}
}
