// Package schedule computes the run times of one-time and recurring library schedules in the server time zone.
package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	KindOnce      = "once"
	KindRecurring = "recurring"

	RecurrenceDaily  = "daily"
	RecurrenceEveryN = "every_n_days"
	RecurrenceWeekly = "weekly"
)

// Rule describes when a schedule runs. RunAt is the single run for once schedules and the first run for recurring ones.
type Rule struct {
	Kind         string
	RunAt        time.Time
	Recurrence   string
	IntervalDays int
	Weekdays     []int
	RunTime      string
}

// Validate reports whether the rule can be evaluated.
func (r Rule) Validate() error {
	if r.RunAt.IsZero() {
		return errors.New("Startzeitpunkt fehlt")
	}
	switch r.Kind {
	case KindOnce:
		return nil
	case KindRecurring:
	default:
		return fmt.Errorf("unbekannte Art %q", r.Kind)
	}
	if _, _, err := ParseRunTime(r.RunTime); err != nil {
		return err
	}
	switch r.Recurrence {
	case RecurrenceDaily:
	case RecurrenceEveryN:
		if r.IntervalDays < 1 {
			return errors.New("Intervall muss mindestens 1 Tag sein")
		}
	case RecurrenceWeekly:
		if len(r.Weekdays) == 0 {
			return errors.New("Wochentage fehlen")
		}
		for _, day := range r.Weekdays {
			if day < 1 || day > 7 {
				return fmt.Errorf("Wochentag %d ist ungültig", day)
			}
		}
	default:
		return fmt.Errorf("unbekannte Wiederholung %q", r.Recurrence)
	}
	return nil
}

// Next returns the first run strictly after the given time. The bool is false when no further run exists.
func (r Rule) Next(after time.Time) (time.Time, bool) {
	if r.Kind == KindOnce {
		if r.RunAt.After(after) {
			return r.RunAt, true
		}
		return time.Time{}, false
	}
	hour, minute, err := ParseRunTime(r.RunTime)
	if err != nil {
		return time.Time{}, false
	}
	local := after.In(r.RunAt.Location())
	if r.Recurrence == RecurrenceWeekly {
		return r.nextWeekly(local, hour, minute)
	}
	interval := 1
	if r.Recurrence == RecurrenceEveryN {
		interval = r.IntervalDays
	}
	return r.nextEvery(local, interval, hour, minute)
}

func (r Rule) nextEvery(local time.Time, interval, hour, minute int) (time.Time, bool) {
	anchor := r.RunAt
	first := 0
	if days := (dayIndex(local) - dayIndex(anchor)) / interval; days > 1 {
		first = days - 1
	}
	y, m, d := anchor.Date()
	for k := first; ; k++ {
		candidate := time.Date(y, m, d+k*interval, hour, minute, 0, 0, anchor.Location())
		if candidate.After(local) && !candidate.Before(r.RunAt) {
			return candidate, true
		}
	}
}

func (r Rule) nextWeekly(local time.Time, hour, minute int) (time.Time, bool) {
	y, m, d := local.Date()
	for offset := 0; offset <= 14; offset++ {
		candidate := time.Date(y, m, d+offset, hour, minute, 0, 0, local.Location())
		if !containsInt(r.Weekdays, isoWeekday(candidate)) {
			continue
		}
		if candidate.After(local) && !candidate.Before(r.RunAt) {
			return candidate, true
		}
	}
	return time.Time{}, false
}

// Occurrences returns the runs between from and to, inclusive, at most limit values.
func (r Rule) Occurrences(from, to time.Time, limit int) []time.Time {
	result := []time.Time{}
	cursor := from.Add(-time.Nanosecond)
	for len(result) < limit {
		next, ok := r.Next(cursor)
		if !ok || next.After(to) {
			break
		}
		result = append(result, next)
		cursor = next
	}
	return result
}

// ParseRunTime parses a HH:MM value.
func ParseRunTime(value string) (int, int, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, errors.New("Uhrzeit muss HH:MM sein")
	}
	hour, errHour := strconv.Atoi(parts[0])
	minute, errMinute := strconv.Atoi(parts[1])
	if errHour != nil || errMinute != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, errors.New("Uhrzeit muss HH:MM sein")
	}
	return hour, minute, nil
}

// ParseWeekdays parses a comma separated list of ISO weekdays (1 Monday to 7 Sunday).
func ParseWeekdays(value string) ([]int, error) {
	if strings.TrimSpace(value) == "" {
		return []int{}, nil
	}
	result := []int{}
	for _, part := range strings.Split(value, ",") {
		day, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || day < 1 || day > 7 {
			return nil, fmt.Errorf("Wochentag %q ist ungültig", part)
		}
		if !containsInt(result, day) {
			result = append(result, day)
		}
	}
	return result, nil
}

// FormatWeekdays is the inverse of ParseWeekdays.
func FormatWeekdays(days []int) string {
	parts := make([]string, 0, len(days))
	for _, day := range days {
		parts = append(parts, strconv.Itoa(day))
	}
	return strings.Join(parts, ",")
}

func isoWeekday(t time.Time) int {
	return int(t.Weekday()+6)%7 + 1
}

// dayIndex counts calendar days since 1970-01-01 in the local calendar of t.
func dayIndex(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func containsInt(values []int, wanted int) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
