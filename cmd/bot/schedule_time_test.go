package main

import (
	"testing"
	"time"
)

func TestScheduleWallClock(t *testing.T) {
	for _, tc := range []struct {
		name, zone, clock, after, want string
		kind                           string
		day                            int
	}{
		{"daily Brazil", "America/Sao_Paulo", "09:00", "2026-10-01T10:00:00Z", "2026-10-01T12:00:00Z", "daily", 0},
		{"skip nonexistent hour", "America/New_York", "02:30", "2026-03-08T05:00:00Z", "2026-03-09T06:30:00Z", "daily", 0},
		{"first repeated hour", "America/New_York", "01:30", "2026-11-01T04:00:00Z", "2026-11-01T05:30:00Z", "daily", 0},
		{"never repeat fall hour", "America/New_York", "01:30", "2026-11-01T05:31:00Z", "2026-11-02T06:30:00Z", "daily", 0},
		{"weekly next Monday", "Europe/London", "09:00", "2026-10-01T10:00:00Z", "2026-10-05T08:00:00Z", "weekly", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, _ := time.Parse(time.RFC3339, tc.after)
			got, e := nextSchedule(Schedule{Kind: tc.kind, Timezone: tc.zone, LocalTime: tc.clock, Weekday: tc.day}, after)
			if e != nil || got.Format(time.RFC3339) != tc.want {
				t.Fatalf("got %v %v want %s", got, e, tc.want)
			}
		})
	}
}
func TestScheduleRejectsInvalidInputs(t *testing.T) {
	for _, s := range []Schedule{{Kind: "daily", Timezone: "Atlantis", LocalTime: "09:00"}, {Kind: "daily", Timezone: "UTC", LocalTime: "25:00"}, {Kind: "weekly", Timezone: "UTC", LocalTime: "09:00", Weekday: 7}, {Kind: "once", Timezone: "UTC", OnceAt: "2020-01-01T00:00:00Z"}, {Kind: "cron", Timezone: "UTC"}} {
		if _, e := nextSchedule(s, time.Now()); e == nil {
			t.Fatalf("accepted %+v", s)
		}
	}
}
