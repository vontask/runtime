package sessions_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// floodLength is how many numbers the application writes, after which it writes "flooded".
const floodLength = 1500000

// tally checks that every line of a flood was either shown or counted. Questions are sent meanwhile, and the
// application answers each of them once the flood is over.
type tally struct {
	number, dropped, missing, others int64

	// ended is true after the first answer. Several can arrive in one batch, and only one may close the account.
	ended bool

	// disorder names a number that did not increase, and account where missing and counted lines began to differ.
	disorder string
	account  []string
}

func (flood *tally) balance(place string) {
	if difference := flood.missing - flood.dropped; difference != 0 {
		flood.account = append(flood.account, fmt.Sprintf("%s: %+d", place, difference))
	}
}

// visit takes the next line and returns true once the account is closed.
func (flood *tally) visit(line generated.ConsoleLine) bool {
	if flood.ended {
		return true
	}
	flood.dropped += line.Dropped
	if value, err := strconv.ParseInt(line.Text, 10, 64); err == nil {
		if value <= flood.number && flood.disorder == "" {
			flood.disorder = fmt.Sprintf("%d came after %d", value, flood.number)
		}
		flood.missing += value - flood.number - 1
		flood.number = value
		flood.balance(line.Text)
		return false
	}
	if line.Dropped > 0 {
		return false
	}
	flood.others++
	// What follows the numbers is "flooded" and one answer for each question, up to this one.
	if index, found := strings.CutPrefix(line.Text, "heard calm "); found && flood.number > 0 {
		questions, _ := strconv.ParseInt(index, 10, 64)
		flood.missing += floodLength - flood.number + 1 + questions - flood.others
		place := fmt.Sprintf("end after %d, with %d questions and %d others", flood.number, questions, flood.others)

		flood.balance(place)
		flood.ended = true
	}
	return flood.ended
}

// Both floods once failed the test with 8 and 3 lines too many, although the agent had counted every line. Two answers
// had arrived in one batch, and each of them closed the account.
func TestFloodIsCountedOnceWhenAnswersArriveTogether(t *testing.T) {
	said := func(text string) generated.ConsoleLine { return generated.ConsoleLine{Text: text} }
	counted := func(count int64) generated.ConsoleLine { return generated.ConsoleLine{Dropped: count} }
	floods := map[string][]generated.ConsoleLine{
		"eight": {counted(8), said("heard calm 2"), said("heard calm 3")},
		"three": {counted(3), said("heard calm 2"), counted(2), said("heard calm 5")},
	}
	last := map[string]int64{"eight": 1499994, "three": 1499999}
	for name, batch := range floods {
		t.Run(name, func(t *testing.T) {
			flood := tally{}
			flood.visit(counted(last[name] - 1))
			flood.visit(said(strconv.FormatInt(last[name], 10)))
			for _, line := range batch {
				flood.visit(line)
			}
			if flood.missing != flood.dropped || !flood.ended || flood.disorder != "" {
				t.Errorf("%d lines are missing, but %d were counted: %q", flood.missing, flood.dropped, flood.account)
			}
		})
	}
	// A line that nobody counted must still fail.
	flood := tally{}
	for _, line := range []generated.ConsoleLine{said("1"), counted(floodLength - 1), said("heard calm 1")} {
		flood.visit(line)
	}
	if flood.missing-flood.dropped != 1 {
		t.Errorf("an uncounted line gave a difference of %d", flood.missing-flood.dropped)
	}
}
