package updates

import (
	"fmt"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// calendar is when a run that waits for maintenance may begin a replacement.
type calendar struct {
	windows []generated.UpdateWindow
	zone    *time.Location
}

// restricted reports whether there is any time at which nothing may begin.
func (calendar calendar) restricted() bool {
	return len(calendar.windows) > 0
}

// look says whether a window is open and when the next one opens. Without windows it is always open.
func (calendar calendar) look(now time.Time) (bool, time.Time) {
	var next time.Time

	if !calendar.restricted() {
		return true, next
	}

	open := false
	local := now.In(calendar.zone)

	// A window of a full day that began two dates ago can still be open when a clock change lengthens a day. The last
	// offset covers a weekly window whose start today has passed.
	for offset := -2; offset <= 8; offset++ {
		date := time.Date(local.Year(), local.Month(), local.Day()+offset, 0, 0, 0, 0, time.UTC)

		for _, window := range calendar.windows {
			if !slices.Contains(window.Days, weekday(date)) {
				continue
			}

			start := begin(date, window.Start, calendar.zone)
			end := start.Add(time.Duration(window.DurationMinutes) * time.Minute)

			if !now.Before(start) && now.Before(end) {
				open = true
			}

			if start.After(now) && (next.IsZero() || start.Before(next)) {
				next = start
			}
		}
	}

	return open, next.UTC()
}

func weekday(date time.Time) generated.UpdateWeekday {
	return [...]generated.UpdateWeekday{
		"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday",
	}[date.Weekday()]
}

// begin finds the moment at which a window opens on a date. A start that a clock change skips moves to the first moment
// after the gap, and one that occurs twice means its first occurrence.
func begin(date time.Time, text string, zone *time.Location) time.Time {
	var hour, minute int

	// The settings accept nothing but this format.
	_, _ = fmt.Sscanf(text, "%d:%d", &hour, &minute)

	wanted := time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, time.UTC)
	found := time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, zone)
	from, until := found.ZoneBounds()

	if shown := wall(found); !shown.Equal(wanted) {
		if shown.After(wanted) {
			return from
		}

		return until
	}

	if from.IsZero() {
		return found
	}

	_, current := found.Zone()
	_, previous := from.Add(-time.Second).Zone()

	earlier := found.Add(time.Duration(current-previous) * time.Second)

	if earlier.Before(from) && wall(earlier).Equal(wanted) {
		return earlier
	}

	return found
}

// wall returns what a clock on the wall shows, as if it were UTC.
func wall(moment time.Time) time.Time {
	return time.Date(
		moment.Year(), moment.Month(), moment.Day(), moment.Hour(), moment.Minute(), moment.Second(), 0, time.UTC,
	)
}
