package usage

import (
	"testing"
	"time"
)

func TestWeeklyTimezoneChangeRetainsWindow(t *testing.T) {
	parse := func(value string) time.Time {
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for _, tc := range []struct {
		name, from, to, change, start, reset, next string
	}{
		{"west", "UTC", "America/New_York", "2026-10-15T12:00:00Z", "2026-10-12T00:00:00Z", "2026-10-19T00:00:00Z", "2026-10-19T04:00:00Z"},
		{"east", "America/New_York", "UTC", "2026-10-15T12:00:00Z", "2026-10-12T04:00:00Z", "2026-10-19T04:00:00Z", "2026-10-26T00:00:00Z"},
		{"exact reset", "UTC", "America/New_York", "2026-10-19T00:00:00Z", "2026-10-19T00:00:00Z", "2026-10-26T00:00:00Z", "2026-10-26T04:00:00Z"},
		{"DST", "America/New_York", "Europe/Lisbon", "2026-10-29T12:00:00Z", "2026-10-26T04:00:00Z", "2026-11-02T05:00:00Z", "2026-11-09T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			change, reset := parse(tc.change), parse(tc.reset)
			w := (WeeklyLimits{Timezone: tc.from}).ChangeTimezone(tc.to, change)
			if zone, effective := w.PendingChange(change); zone != tc.to || effective == nil || !effective.Equal(reset) {
				t.Fatalf("pending change %q at %v", zone, effective)
			}
			check := func(at time.Time, zone, start, end string) {
				t.Helper()
				from, to := w.Window(at)
				if w.ZoneAt(at) != zone || !from.Equal(parse(start)) || !to.Equal(parse(end)) {
					t.Fatalf("at %s: zone %s, %s to %s, want %s, %s to %s", at, w.ZoneAt(at), from, to, zone, start, end)
				}
			}
			check(change, tc.from, tc.start, tc.reset)
			check(reset.Add(-time.Nanosecond), tc.from, tc.start, tc.reset)
			check(reset, tc.to, tc.reset, tc.next)
			if zone, effective := w.PendingChange(reset); zone != "" || effective != nil {
				t.Fatal("effective change is still pending")
			}
			// A later ordinary settings save must retain the clipped transition start.
			w = w.ChangeTimezone(tc.to, reset.Add(time.Minute))
			check(reset.Add(time.Minute), tc.to, tc.reset, tc.next)
			// A second change waits for that same current period's end.
			w = w.ChangeTimezone(tc.from, reset.Add(2*time.Minute))
			check(reset.Add(2*time.Minute), tc.to, tc.reset, tc.next)
			if w.TimezoneEffectiveAt == nil || !w.TimezoneEffectiveAt.Equal(parse(tc.next)) {
				t.Fatal("second change moved the reset", w)
			}
		})
	}
}

func TestWeeklyTimezonePendingReplacementAndCancellation(t *testing.T) {
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	w := (WeeklyLimits{Timezone: "UTC"}).ChangeTimezone("America/New_York", at)
	_, reset := w.Window(at)
	w = w.ChangeTimezone("Europe/Lisbon", at.Add(time.Hour))
	if w.PendingTimezone != "Europe/Lisbon" || w.TimezoneEffectiveAt == nil || !w.TimezoneEffectiveAt.Equal(reset) {
		t.Fatal("replacement moved the reset", w)
	}
	w = w.ChangeTimezone("UTC", at.Add(2*time.Hour))
	if w.PendingTimezone != "" || w.TimezoneEffectiveAt != nil {
		t.Fatal("could not cancel pending timezone", w)
	}
	_, end := w.Window(at)
	if !end.Equal(reset) {
		t.Fatal("cancel changed the reset", end)
	}
}
