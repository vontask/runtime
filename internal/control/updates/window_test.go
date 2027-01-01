package updates

import (
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestWindowsFollowClockChanges(t *testing.T) {
	everyDay := []generated.UpdateWeekday{
		"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
	}

	for name, test := range map[string]struct {
		zone     string
		start    string
		minutes  int
		now      string
		open     bool
		next     string
		weekdays []generated.UpdateWeekday
	}{
		// Sydney moves its clocks from 2:00 to 3:00 on 4 October 2026.
		"a skipped start moves to the end of the gap": {
			zone: "Australia/Sydney", start: "02:30", minutes: 60,
			now: "2026-10-03T15:59:59Z", next: "2026-10-03T16:00:00Z",
		},
		"the moved window is open": {
			zone: "Australia/Sydney", start: "02:30", minutes: 60,
			now: "2026-10-03T16:59:59Z", open: true, next: "2026-10-04T15:30:00Z",
		},
		"the moved window keeps its length": {
			zone: "Australia/Sydney", start: "02:30", minutes: 60,
			now: "2026-10-03T17:00:00Z", next: "2026-10-04T15:30:00Z",
		},
		// Berlin repeats the hour from 2:00 to 3:00 on 25 October 2026.
		"a repeated start opens at its first occurrence": {
			zone: "Europe/Berlin", start: "02:30", minutes: 30,
			now: "2026-10-25T00:00:00Z", next: "2026-10-25T00:30:00Z",
		},
		"a repeated start does not open again": {
			zone: "Europe/Berlin", start: "02:30", minutes: 30,
			now: "2026-10-25T01:30:00Z", next: "2026-10-26T01:30:00Z",
		},
		"a window crosses midnight and a change": {
			zone: "America/New_York", start: "23:00", minutes: 300, weekdays: []generated.UpdateWeekday{"saturday"},
			now: "2026-11-01T07:59:00Z", open: true, next: "2026-11-08T04:00:00Z",
		},
		"a weekly window whose day is today has passed": {
			zone: "UTC", start: "03:00", minutes: 15, weekdays: []generated.UpdateWeekday{"friday"},
			now: "2027-01-01T04:00:00Z", next: "2027-01-08T03:00:00Z",
		},
	} {
		t.Run(name, func(t *testing.T) {
			zone, err := time.LoadLocation(test.zone)

			if err != nil {
				t.Fatal(err)
			}

			days := test.weekdays

			if days == nil {
				days = everyDay
			}

			now, _ := time.Parse(time.RFC3339, test.now)
			subject := calendar{zone: zone, windows: []generated.UpdateWindow{{
				Days: days, Start: test.start, DurationMinutes: test.minutes,
			}}}

			open, next := subject.look(now)

			if open != test.open || next.Format(time.RFC3339) != test.next {
				t.Errorf("open %t, next %s, want %t and %s", open, next.Format(time.RFC3339), test.open, test.next)
			}
		})
	}
}
