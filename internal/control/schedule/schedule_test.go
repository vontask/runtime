package schedule

import (
	"testing"
	"time"
)

func TestNextAfterKeepsDaysWithoutMidnight(t *testing.T) {
	zone, err := LoadZone("America/Santiago")

	if err != nil {
		t.Fatal(err)
	}

	cron, err := ParseCron("0 3 * * *")

	if err != nil {
		t.Fatal(err)
	}

	// Chile moves its clocks forward at midnight on 6 September 2026, so that day begins at one o'clock.
	next, err := cron.NextAfter(time.Date(2026, 9, 5, 12, 0, 0, 0, zone), zone)

	if err != nil {
		t.Fatal(err)
	}

	if want := time.Date(2026, 9, 6, 3, 0, 0, 0, zone); !next.Equal(want) {
		t.Fatalf("next run = %s, want %s", next.In(zone), want)
	}
}
