package settings_test

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/filesearch"
)

func TestSearchLimitsHaveDefaults(t *testing.T) {
	loaded, err := loadWith(t, nil)

	if err != nil || loaded.Searches.Usual != filesearch.Usual() || loaded.Searches.Highest != filesearch.Permitted() {
		t.Fatalf("unexpected defaults: %+v, %v", loaded.Searches, err)
	}
}

func TestSearchLimitsFollowEachOther(t *testing.T) {
	loaded, err := loadWith(t, map[string]string{
		"RUNTIME_SEARCH_ENTRIES":         "60000",
		"RUNTIME_SEARCH_RESULTS_MAXIMUM": "20",
		"RUNTIME_SEARCH_SECONDS":         "5",
		"RUNTIME_SEARCH_SECONDS_MAXIMUM": "5",
	})

	if err != nil {
		t.Fatal(err)
	}

	usual, highest := loaded.Searches.Usual, loaded.Searches.Highest

	if usual.Entries != 60000 || highest.Entries != 60000 || usual.Results != 20 || highest.Results != 20 ||
		usual.Seconds != 5 || highest.Seconds != 5 {
		t.Errorf("usual = %+v, highest = %+v", usual, highest)
	}
}

func TestSearchLimitMistakesAreReportedTogether(t *testing.T) {
	_, err := loadWith(t, map[string]string{
		"RUNTIME_SEARCH_ENTRIES":              "0",
		"RUNTIME_SEARCH_FILE_BYTES":           "1 MiB",
		"RUNTIME_SEARCH_SECONDS_MAXIMUM":      "61",
		"RUNTIME_SEARCH_FILE_MATCHES":         "9",
		"RUNTIME_SEARCH_FILE_MATCHES_MAXIMUM": "8",
	})

	if err == nil {
		t.Fatal("the mistakes were accepted")
	}

	for _, text := range []string{
		"RUNTIME_SEARCH_ENTRIES must be a number from 1 to 200000",
		"RUNTIME_SEARCH_FILE_BYTES must be a number",
		"RUNTIME_SEARCH_SECONDS_MAXIMUM must be a number from 1 to 60",
		"RUNTIME_SEARCH_FILE_MATCHES must not be above RUNTIME_SEARCH_FILE_MATCHES_MAXIMUM",
	} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%q is missing from %v", text, err)
		}
	}
}
