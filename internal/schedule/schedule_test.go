package schedule

import (
	"testing"
	"time"
)

func at(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestOnceRunsOnlyInTheFuture(t *testing.T) {
	rule := Rule{Kind: KindOnce, RunAt: at(t, "2026-11-10 08:00")}
	next, ok := rule.Next(at(t, "2026-11-09 08:00"))
	if !ok || !next.Equal(rule.RunAt) {
		t.Fatalf("expected run at %v, got %v %v", rule.RunAt, next, ok)
	}
	if _, ok := rule.Next(rule.RunAt); ok {
		t.Fatal("once schedule must not run again at its own time")
	}
}

func TestDailyRunsEveryDayAtRunTime(t *testing.T) {
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceDaily, RunAt: at(t, "2026-11-01 06:30"), RunTime: "06:30"}
	got := rule.Occurrences(at(t, "2026-11-02 00:00"), at(t, "2026-11-04 23:59"), 10)
	want := []time.Time{at(t, "2026-11-02 06:30"), at(t, "2026-11-03 06:30"), at(t, "2026-11-04 06:30")}
	assertTimes(t, got, want)
}

func TestEveryNDaysUsesAnchor(t *testing.T) {
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceEveryN, IntervalDays: 3, RunAt: at(t, "2026-11-01 12:00"), RunTime: "12:00"}
	got := rule.Occurrences(at(t, "2026-11-02 00:00"), at(t, "2026-11-12 00:00"), 10)
	want := []time.Time{at(t, "2026-11-04 12:00"), at(t, "2026-11-07 12:00"), at(t, "2026-11-10 12:00")}
	assertTimes(t, got, want)
}

func TestEveryNDaysBeforeAnchorStartsAtAnchor(t *testing.T) {
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceEveryN, IntervalDays: 7, RunAt: at(t, "2026-11-20 09:00"), RunTime: "09:00"}
	next, ok := rule.Next(at(t, "2026-11-01 00:00"))
	if !ok || !next.Equal(at(t, "2026-11-20 09:00")) {
		t.Fatalf("expected anchor run, got %v %v", next, ok)
	}
}

func TestWeeklySelectedWeekdays(t *testing.T) {
	// 2026-11-02 is a Monday, 2026-11-04 a Wednesday.
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceWeekly, Weekdays: []int{1, 3}, RunAt: at(t, "2026-11-02 18:00"), RunTime: "18:00"}
	got := rule.Occurrences(at(t, "2026-11-02 00:00"), at(t, "2026-11-09 23:59"), 10)
	want := []time.Time{at(t, "2026-11-02 18:00"), at(t, "2026-11-04 18:00"), at(t, "2026-11-09 18:00")}
	assertTimes(t, got, want)
}

func TestWeeklyRespectsStartDate(t *testing.T) {
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceWeekly, Weekdays: []int{1}, RunAt: at(t, "2026-11-05 10:00"), RunTime: "10:00"}
	got := rule.Occurrences(at(t, "2026-11-01 00:00"), at(t, "2026-11-16 23:59"), 10)
	want := []time.Time{at(t, "2026-11-09 10:00"), at(t, "2026-11-16 10:00")}
	assertTimes(t, got, want)
}

func TestOccurrencesRespectLimit(t *testing.T) {
	rule := Rule{Kind: KindRecurring, Recurrence: RecurrenceDaily, RunAt: at(t, "2026-11-01 06:00"), RunTime: "06:00"}
	got := rule.Occurrences(at(t, "2026-11-01 00:00"), at(t, "2026-12-31 00:00"), 3)
	if len(got) != 3 {
		t.Fatalf("expected 3 occurrences, got %d", len(got))
	}
}

func TestValidate(t *testing.T) {
	valid := Rule{Kind: KindRecurring, Recurrence: RecurrenceWeekly, Weekdays: []int{7}, RunAt: at(t, "2026-11-01 06:00"), RunTime: "06:00"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}
	invalid := []Rule{
		{Kind: KindOnce},
		{Kind: "sometimes", RunAt: at(t, "2026-11-01 06:00")},
		{Kind: KindRecurring, Recurrence: RecurrenceWeekly, RunAt: at(t, "2026-11-01 06:00"), RunTime: "06:00"},
		{Kind: KindRecurring, Recurrence: RecurrenceEveryN, IntervalDays: 0, RunAt: at(t, "2026-11-01 06:00"), RunTime: "06:00"},
		{Kind: KindRecurring, Recurrence: RecurrenceDaily, RunAt: at(t, "2026-11-01 06:00"), RunTime: "6:00"},
		{Kind: KindRecurring, Recurrence: RecurrenceWeekly, Weekdays: []int{8}, RunAt: at(t, "2026-11-01 06:00"), RunTime: "06:00"},
	}
	for index, rule := range invalid {
		if err := rule.Validate(); err == nil {
			t.Fatalf("rule %d must be rejected", index)
		}
	}
}

func TestParseWeekdaysRoundTrip(t *testing.T) {
	days, err := ParseWeekdays("5, 1,1")
	if err != nil {
		t.Fatal(err)
	}
	if FormatWeekdays(days) != "5,1" {
		t.Fatalf("unexpected weekdays %q", FormatWeekdays(days))
	}
	if _, err := ParseWeekdays("0"); err == nil {
		t.Fatal("weekday 0 must be rejected")
	}
}

func assertTimes(t *testing.T, got, want []time.Time) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d runs %v, want %d runs %v", len(got), got, len(want), want)
	}
	for index := range want {
		if !got[index].Equal(want[index]) {
			t.Fatalf("run %d: got %v, want %v", index, got[index], want[index])
		}
	}
}
