// Package schedule parses cron expressions and calculates occurrences for workflow and backup schedules.
package schedule

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	// Zone data is embedded so that schedules behave the same on hosts without a system zone database.
	_ "time/tzdata"

	"github.com/vontask/runtime/internal/control/fault"
)

// maxSearchDays bounds how far ahead a schedule looks for its next occurrence.
const maxSearchDays = 366 * 10

// Cron is one parsed five-field schedule expression.
type Cron struct {
	minutes []int

	hours []int

	days []int

	months []int

	weekdays []int

	anyDay bool

	anyWeekday bool
}

// ParseCron parses minute, hour, day-of-month, month, and day-of-week fields. Weekdays are 0 (Sunday) to 6.
func ParseCron(expression string) (Cron, error) {
	fields := strings.Fields(expression)

	if len(fields) != 5 {
		return Cron{}, fault.Invalid("A schedule needs five cron fields: minute, hour, day of month, month, day of week.")
	}

	minutes, err := parseField(fields[0], 0, 59, false)

	if err != nil {
		return Cron{}, fault.Invalid("The minute field is not valid: " + err.Error())
	}

	hours, err := parseField(fields[1], 0, 23, false)

	if err != nil {
		return Cron{}, fault.Invalid("The hour field is not valid: " + err.Error())
	}

	days, err := parseField(fields[2], 1, 31, false)

	if err != nil {
		return Cron{}, fault.Invalid("The day-of-month field is not valid: " + err.Error())
	}

	months, err := parseField(fields[3], 1, 12, false)

	if err != nil {
		return Cron{}, fault.Invalid("The month field is not valid: " + err.Error())
	}

	weekdays, err := parseField(fields[4], 0, 7, true)

	if err != nil {
		return Cron{}, fault.Invalid("The day-of-week field is not valid: " + err.Error())
	}

	return Cron{
		minutes: minutes, hours: hours, days: days, months: months, weekdays: weekdays,
		anyDay: fields[2] == "*", anyWeekday: fields[4] == "*",
	}, nil
}

func parseField(field string, low int, high int, weekday bool) ([]int, error) {
	if field == "" {
		return nil, fmt.Errorf("missing value")
	}

	selected := map[int]bool{}

	for _, part := range strings.Split(field, ",") {
		step := 1
		rangePart := part

		if base, stride, found := strings.Cut(part, "/"); found {
			rangePart = base

			parsed, err := strconv.Atoi(stride)

			if err != nil || parsed <= 0 {
				return nil, fmt.Errorf("step %q is not a positive number", stride)
			}

			step = parsed
		}

		start, end := low, high

		if rangePart != "*" {
			first, last, hasRange := strings.Cut(rangePart, "-")

			parsed, err := strconv.Atoi(first)

			if err != nil {
				return nil, fmt.Errorf("value %q is not a number", first)
			}

			if parsed < low || parsed > high {
				return nil, fmt.Errorf("value %d is outside %d to %d", parsed, low, high)
			}

			start = parsed
			end = parsed

			if hasRange {
				other, err := strconv.Atoi(last)

				if err != nil || other < low || other > high || other < start {
					return nil, fmt.Errorf("range %q is not valid", rangePart)
				}

				end = other
			}
		}

		for value := start; value <= end; value += step {
			normalised := value

			if weekday && normalised == 7 {
				normalised = 0
			}

			selected[normalised] = true
		}
	}

	if len(selected) == 0 {
		return nil, fmt.Errorf("selects no values")
	}

	values := make([]int, 0, len(selected))

	for value := range selected {
		values = append(values, value)
	}

	slices.Sort(values)

	return values, nil
}

// LoadZone resolves an IANA time zone name.
func LoadZone(name string) (*time.Location, error) {
	zone, err := time.LoadLocation(name)

	if err != nil || name == "" || name == "Local" {
		return nil, fault.Invalid("The time zone must be an IANA name such as Europe/Berlin or America/New_York.")
	}

	return zone, nil
}

// NextAfter returns the first occurrence strictly after the given time.
func (cron Cron) NextAfter(after time.Time, zone *time.Location) (time.Time, error) {
	local := after.In(zone)

	// Dates are counted in UTC. Midnight does not exist in every zone on every date, and a day counted from such a
	// midnight would be lost.
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)

	for offset := range maxSearchDays {
		date := day.AddDate(0, 0, offset)

		if !cron.matchesDate(date) {
			continue
		}

		for _, hour := range cron.hours {
			for _, minute := range cron.minutes {
				candidate := time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, zone)

				// A daylight-saving jump can skip a local time, which time.Date normalises to another one.
				if candidate.Hour() != hour || candidate.Minute() != minute ||
					candidate.Day() != date.Day() || candidate.Month() != date.Month() {
					continue
				}

				if candidate.After(after) {
					return candidate.UTC(), nil
				}
			}
		}
	}

	return time.Time{}, fault.Invalid("The schedule has no occurrence within ten years.")
}

func (cron Cron) matchesDate(date time.Time) bool {
	if !slices.Contains(cron.months, int(date.Month())) {
		return false
	}

	byDay := slices.Contains(cron.days, date.Day())
	byWeekday := slices.Contains(cron.weekdays, int(date.Weekday()))

	switch {
	case cron.anyDay && cron.anyWeekday:
		return true
	case cron.anyDay:
		return byWeekday
	case cron.anyWeekday:
		return byDay
	default:
		// Standard cron matches when either restricted field matches.
		return byDay || byWeekday
	}
}

// NextRuns lists the coming occurrences strictly after the given time.
func NextRuns(expression string, zoneName string, after time.Time, count int) ([]time.Time, error) {
	cron, err := ParseCron(expression)

	if err != nil {
		return nil, err
	}

	zone, err := LoadZone(zoneName)

	if err != nil {
		return nil, err
	}

	items := make([]time.Time, 0, count)
	cursor := after.UTC()

	for range count {
		next, err := cron.NextAfter(cursor, zone)

		if err != nil {
			return nil, err
		}

		items = append(items, next)
		cursor = next
	}

	return items, nil
}

// NextRun computes the next occurrence after now, or nil when the schedule is disabled.
func NextRun(expression string, zoneName string, now time.Time, enabled bool) (*time.Time, error) {
	cron, err := ParseCron(expression)

	if err != nil {
		return nil, err
	}

	zone, err := LoadZone(zoneName)

	if err != nil {
		return nil, err
	}

	if !enabled {
		return nil, nil
	}

	next, err := cron.NextAfter(now, zone)

	if err != nil {
		return nil, err
	}

	return &next, nil
}

// DueOutcome says whether a schedule that became due at Next fires, when it was meant to run, and its following
// occurrence. At most one run is created for each wake of the scheduler.
type DueOutcome struct {
	Fire bool

	ScheduledFor time.Time

	Next time.Time
}

// EvaluateDue applies the missed-run rule. An occurrence noticed within the grace period runs late. One noticed
// later is missed: skip drops it, and run_once creates a single catch-up run. Occurrences between a run and the
// current time are always folded into that one run.
func EvaluateDue(expression string, zoneName string, next time.Time, now time.Time, grace time.Duration, missed string) (DueOutcome, error) {
	cron, err := ParseCron(expression)

	if err != nil {
		return DueOutcome{}, err
	}

	zone, err := LoadZone(zoneName)

	if err != nil {
		return DueOutcome{}, err
	}

	if next.After(now) {
		return DueOutcome{Next: next}, nil
	}

	latest := next

	for range 1000 {
		following, err := cron.NextAfter(latest, zone)

		if err != nil {
			return DueOutcome{}, err
		}

		if following.After(now) {
			if now.Sub(latest) <= grace || missed == "run_once" {
				return DueOutcome{Fire: true, ScheduledFor: latest.UTC(), Next: following}, nil
			}

			return DueOutcome{Next: following}, nil
		}

		latest = following
	}

	// A thousand occurrences passed, which is far beyond any useful grace period.
	following, err := cron.NextAfter(now, zone)

	if err != nil {
		return DueOutcome{}, err
	}

	if missed == "run_once" {
		return DueOutcome{Fire: true, ScheduledFor: latest.UTC(), Next: following}, nil
	}

	return DueOutcome{Next: following}, nil
}
