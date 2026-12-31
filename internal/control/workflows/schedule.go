package workflows

import (
	"time"

	"github.com/vontask/runtime/internal/control/schedule"
)

// Cron is one parsed five-field schedule expression.
type Cron = schedule.Cron

// ParseCron parses minute, hour, day-of-month, month, and day-of-week fields. Weekdays are 0 (Sunday) to 6.
func ParseCron(expression string) (Cron, error) {
	return schedule.ParseCron(expression)
}

// LoadZone resolves an IANA time zone name.
func LoadZone(name string) (*time.Location, error) {
	return schedule.LoadZone(name)
}

// NextRuns lists the coming occurrences strictly after the given time.
func NextRuns(expression string, zoneName string, after time.Time, count int) ([]time.Time, error) {
	return schedule.NextRuns(expression, zoneName, after, count)
}

// nextRun computes the next occurrence after now, or nil when the schedule is disabled.
func nextRun(expression string, zoneName string, now time.Time, enabled bool) (*time.Time, error) {
	return schedule.NextRun(expression, zoneName, now, enabled)
}

type dueOutcome = schedule.DueOutcome

func evaluateDue(
	expression string,
	zoneName string,
	next time.Time,
	now time.Time,
	grace time.Duration,
	missed string,
) (dueOutcome, error) {
	return schedule.EvaluateDue(expression, zoneName, next, now, grace, missed)
}
