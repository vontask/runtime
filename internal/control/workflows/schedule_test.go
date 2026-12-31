package workflows_test

import (
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/workflows"
)

func TestNextRunsAcrossTimeZonesAndDST(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cron string
		zone string
		from string
		want []string
	}{
		{
			name: "berlin spring forward skips a nonexistent local time",
			cron: "30 2 * * *",
			zone: "Europe/Berlin",
			from: "2026-03-28T12:00:00Z",
			// 02:30 CET on 28 March is 01:30 UTC. 02:30 on 29 March does not exist; 02:30 CEST on 30 March is 00:30 UTC.
			want: []string{"2026-03-30T00:30:00Z", "2026-03-31T00:30:00Z"},
		},
		{
			name: "new york and utc share the same instant for the same local wall time",
			cron: "0 9 * * 1-5",
			zone: "America/New_York",
			from: "2026-01-05T00:00:00Z",
			// 09:00 EST is 14:00 UTC while the offset is -05:00.
			want: []string{"2026-01-05T14:00:00Z", "2026-01-06T14:00:00Z"},
		},
		{
			name: "auckland is ahead of utc and crosses the date line",
			cron: "0 0 1 * *",
			zone: "Pacific/Auckland",
			from: "2026-01-15T00:00:00Z",
			// 00:00 NZDT (UTC+13) on 1 February is 11:00 UTC on 31 January.
			want: []string{"2026-01-31T11:00:00Z"},
		},
		{
			name: "monthly on the first weekday uses cron day matching",
			cron: "15 8 * * *",
			zone: "UTC",
			from: "2026-12-31T23:59:00Z",
			want: []string{"2027-01-01T08:15:00Z", "2027-01-02T08:15:00Z"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			from, err := time.Parse(time.RFC3339, testCase.from)

			if err != nil {
				t.Fatal(err)
			}

			got, err := workflows.NextRuns(testCase.cron, testCase.zone, from, len(testCase.want))

			if err != nil {
				t.Fatalf("NextRuns: %v", err)
			}

			for index, want := range testCase.want {
				parsed, err := time.Parse(time.RFC3339, want)

				if err != nil {
					t.Fatal(err)
				}

				if !got[index].Equal(parsed) {
					t.Errorf("run %d = %s, want %s", index, got[index].Format(time.RFC3339), want)
				}
			}
		})
	}
}

func TestNextRunsRejectsInvalidSchedules(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name string
		cron string
		zone string
	}{
		{name: "four fields", cron: "* * * *", zone: "UTC"},
		{name: "minute out of range", cron: "60 * * * *", zone: "UTC"},
		{name: "unknown time zone", cron: "* * * * *", zone: "Mars/Olympus"},
		{name: "local alias", cron: "* * * * *", zone: "Local"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := workflows.NextRuns(testCase.cron, testCase.zone, time.Unix(0, 0).UTC(), 1); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
