package settings

import (
	"fmt"
	"strconv"

	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/filesearch"
)

// loadSearches reads the default and the maximum of each limit of a file search. A maximum below the usual default
// lowers that as well.
func loadSearches(lookup func(string) string) (sessions.Searches, []error) {
	searches := sessions.Searches{Usual: filesearch.Usual(), Highest: filesearch.Permitted()}
	ceiling := filesearch.Ceiling()

	variables := map[string]string{
		filesearch.LimitEntries: "RUNTIME_SEARCH_ENTRIES", filesearch.LimitFileBytes: "RUNTIME_SEARCH_FILE_BYTES",
		filesearch.LimitTotalBytes: "RUNTIME_SEARCH_TOTAL_BYTES", filesearch.LimitResults: "RUNTIME_SEARCH_RESULTS",
		filesearch.LimitFileMatches: "RUNTIME_SEARCH_FILE_MATCHES", filesearch.LimitSeconds: "RUNTIME_SEARCH_SECONDS",
	}

	var problems []error

	read := func(name string, highest int64, number *int64) bool {
		text := lookup(name)

		if text == "" {
			return false
		}

		value, err := strconv.ParseInt(text, 10, 64)

		if err != nil || value < 1 || value > highest {
			problems = append(problems, fmt.Errorf("%s must be a number from 1 to %d", name, highest))

			return false
		}

		*number = value

		return true
	}

	usuals, ceilings := filesearch.Fields(&searches.Usual), filesearch.Fields(&ceiling)

	for index, highest := range filesearch.Fields(&searches.Highest) {
		name, usual := variables[highest.Name], usuals[index].Value
		limited := read(name+"_MAXIMUM", *ceilings[index].Value, highest.Value)
		chosen := read(name, *ceilings[index].Value, usual)

		switch {
		case *usual <= *highest.Value:
		case chosen && limited:
			problems = append(problems, fmt.Errorf("%s must not be above %s_MAXIMUM", name, name))
		case chosen:
			*highest.Value = *usual
		default:
			*usual = *highest.Value
		}
	}

	return searches, problems
}
