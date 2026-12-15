package main

import (
	"testing"
	"time"
)

func TestContinuousScheduleCalendar(t *testing.T) {
	for _, tc := range []struct {
		name        string
		s           Schedule
		after, want string
	}{
		{"hourly", Schedule{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60}, "2026-10-01T10:17:00Z", "2026-10-01T11:00:00Z"},
		{"weekend closes", Schedule{Kind: "interval", Timezone: "Europe/London", IntervalMinutes: 15, Days: []int{1, 2, 3, 4, 5}, WindowStart: "09:00", WindowEnd: "18:00"}, "2026-10-02T16:45:00Z", "2026-10-05T08:00:00Z"},
		{"custom starts at opening", Schedule{Kind: "interval", Timezone: "UTC", IntervalMinutes: 70, WindowStart: "09:15", WindowEnd: "18:00"}, "2026-10-01T09:16:00Z", "2026-10-01T10:25:00Z"},
		{"overnight Monday continues Tuesday", Schedule{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{1}, WindowStart: "22:00", WindowEnd: "02:00"}, "2026-10-06T00:10:00Z", "2026-10-06T01:00:00Z"},
		{"overnight end exclusive", Schedule{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{1}, WindowStart: "22:00", WindowEnd: "02:00"}, "2026-10-06T01:00:00Z", "2026-10-12T22:00:00Z"},
		{"several weekdays", Schedule{Kind: "weekly", Timezone: "UTC", LocalTime: "09:00", Days: []int{1, 3, 5}}, "2026-10-01T10:00:00Z", "2026-10-02T09:00:00Z"},
		{"spring gap", Schedule{Kind: "interval", Timezone: "America/New_York", IntervalMinutes: 30}, "2026-03-08T06:30:00Z", "2026-03-08T07:00:00Z"},
		{"fall no repeated slot", Schedule{Kind: "interval", Timezone: "America/New_York", IntervalMinutes: 30}, "2026-11-01T05:30:00Z", "2026-11-01T07:00:00Z"},
		{"half-hour transition", Schedule{Kind: "interval", Timezone: "Australia/Lord_Howe", IntervalMinutes: 15}, "2026-10-03T15:15:00Z", "2026-10-03T15:30:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, _ := time.Parse(time.RFC3339, tc.after)
			got, e := nextSchedule(tc.s, after)
			if e != nil || got.Format(time.RFC3339) != tc.want {
				t.Fatalf("got %v %v, want %s", got, e, tc.want)
			}
		})
	}
}

func TestContinuousScheduleAdmissionAndValidation(t *testing.T) {
	s := Schedule{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{1}, WindowStart: "22:00", WindowEnd: "02:00"}
	for _, tc := range []struct {
		at   string
		want bool
	}{
		{"2026-10-05T21:59:00Z", false}, {"2026-10-05T22:00:00Z", true},
		{"2026-10-06T01:59:00Z", true}, {"2026-10-06T02:00:00Z", false},
		{"2026-10-06T22:00:00Z", false},
	} {
		v, _ := time.Parse(time.RFC3339, tc.at)
		if got := scheduleMayStart(s, v); got != tc.want {
			t.Fatalf("admission %s = %v", tc.at, got)
		}
	}
	for _, bad := range []Schedule{
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 4},
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 1441},
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, WindowStart: "09:00"},
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, WindowStart: "09:00", WindowEnd: "09:00"},
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{1, 1}},
		{Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{7}},
	} {
		if _, e := nextSchedule(bad, time.Now()); e == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
