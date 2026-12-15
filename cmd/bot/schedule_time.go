package main

import (
	"errors"
	"slices"
	"time"
	_ "time/tzdata"
)

func clockMinutes(value string) (int, error) {
	t, e := time.Parse("15:04", value)
	if e != nil {
		return 0, errors.New("Informe o horário no formato HH:MM.")
	}
	return t.Hour()*60 + t.Minute(), nil
}
func scheduleWindow(s Schedule) (int, int, error) {
	if s.WindowStart == "" && s.WindowEnd == "" {
		return 0, 1440, nil
	}
	start, e := clockMinutes(s.WindowStart)
	if e != nil {
		return 0, 0, e
	}
	end, e := clockMinutes(s.WindowEnd)
	if e != nil {
		return 0, 0, e
	}
	if start == end {
		return 0, 0, errors.New("Para trabalhar o dia inteiro, desative o período de funcionamento.")
	}
	if end < start {
		end += 1440
	}
	return start, end, nil
}
func scheduleDay(s Schedule, day time.Weekday) bool {
	if len(s.Days) > 0 {
		return slices.Contains(s.Days, int(day))
	}
	return s.Kind != "weekly" || s.Weekday == int(day)
}
func validateScheduleTiming(s Schedule) error {
	if s.Timezone == "" || s.Timezone == "Local" {
		return errors.New("Escolha um fuso horário válido.")
	}
	if _, e := time.LoadLocation(s.Timezone); e != nil {
		return errors.New("Escolha um fuso horário válido.")
	}
	if len(s.Days) > 7 {
		return errInvalid
	}
	seen := map[int]bool{}
	for _, d := range s.Days {
		if d < 0 || d > 6 || seen[d] {
			return errInvalid
		}
		seen[d] = true
	}
	if s.Kind == "once" {
		return nil
	}
	if s.Kind == "interval" {
		if s.IntervalMinutes < 5 || s.IntervalMinutes > 1440 {
			return errors.New("Escolha um intervalo entre 5 minutos e 24 horas.")
		}
		_, _, e := scheduleWindow(s)
		return e
	}
	if s.Kind != "daily" && s.Kind != "weekly" {
		return errInvalid
	}
	if s.Weekday < 0 || s.Weekday > 6 {
		return errInvalid
	}
	_, e := clockMinutes(s.LocalTime)
	return e
}

// Choose the first valid instance of a wall time, skipping DST gaps entirely.
// Offsets are sampled across the transition, including non-hour DST changes.
func firstWallTime(day time.Time, minute int, loc *time.Location) time.Time {
	wall := time.Date(day.Year(), day.Month(), day.Day(), 0, minute, 0, 0, time.UTC)
	var first time.Time
	seen := map[int]bool{}
	for h := -48; h <= 48; h += 6 {
		_, offset := wall.Add(time.Duration(h) * time.Hour).In(loc).Zone()
		if seen[offset] {
			continue
		}
		seen[offset] = true
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		v := candidate.In(loc)
		if v.Year() == wall.Year() && v.YearDay() == wall.YearDay() && v.Hour() == wall.Hour() && v.Minute() == wall.Minute() && (first.IsZero() || candidate.Before(first)) {
			first = candidate
		}
	}
	return first
}
func nextSchedule(s Schedule, after time.Time) (time.Time, error) {
	if e := validateScheduleTiming(s); e != nil {
		return time.Time{}, e
	}
	loc, _ := time.LoadLocation(s.Timezone)
	if s.Kind == "once" {
		t, e := time.Parse(time.RFC3339, s.OnceAt)
		if e != nil || !t.After(after) {
			return time.Time{}, errors.New("Escolha uma data futura.")
		}
		return t.UTC(), nil
	}
	start, end, step := 0, 0, 0
	if s.Kind == "interval" {
		start, end, _ = scheduleWindow(s)
		step = s.IntervalMinutes
	} else {
		start, _ = clockMinutes(s.LocalTime)
		end = start + 1
		step = 1
	}
	date := after.In(loc)
	// Include yesterday because its overnight work window can continue today.
	for i := -1; i < 370; i++ {
		day := time.Date(date.Year(), date.Month(), date.Day()+i, 12, 0, 0, 0, loc)
		if !scheduleDay(s, day.Weekday()) {
			continue
		}
		for minute := start; minute < end; minute += step {
			candidate := firstWallTime(day, minute, loc)
			if !candidate.IsZero() && candidate.After(after) {
				return candidate.UTC(), nil
			}
		}
	}
	return time.Time{}, errInvalid
}

// Restrict admission, including missed occurrences, to the selected work period.
// A job already in progress may finish after the work period closes.
func scheduleMayStart(s Schedule, now time.Time) bool {
	if s.Kind == "once" {
		return true
	}
	loc, e := time.LoadLocation(s.Timezone)
	if e != nil {
		return false
	}
	local := now.In(loc)
	if s.Kind != "interval" {
		return scheduleDay(s, local.Weekday())
	}
	start, end, e := scheduleWindow(s)
	if e != nil {
		return false
	}
	minute := local.Hour()*60 + local.Minute()
	if minute >= start && minute < end && scheduleDay(s, local.Weekday()) {
		return true
	}
	return end > 1440 && minute < end-1440 && scheduleDay(s, local.AddDate(0, 0, -1).Weekday())
}
