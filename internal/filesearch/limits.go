// Package filesearch holds what the server and the agent both apply to a search of files.
package filesearch

import "github.com/vontask/runtime/internal/protocol"

// The names of the limits, in the API and in every report about them.
const (
	LimitEntries = "entries"

	LimitFileBytes = "fileBytes"

	LimitTotalBytes = "totalBytes"

	LimitResults = "results"

	LimitFileMatches = "fileMatches"

	LimitSeconds = "seconds"

	// LimitResponse is the size of one message from the agent, which nobody can change.
	LimitResponse = "response"

	// LimitUnknown means that an older agent did not say which limit it was.
	LimitUnknown = "unknown"
)

// Ceiling is the most that an agent does, whatever a server asks for.
func Ceiling() protocol.SearchLimits {
	return protocol.SearchLimits{
		Entries: 200_000, FileBytes: 16 << 20, TotalBytes: 1 << 30, Results: 1000, FileMatches: 50, Seconds: 60,
	}
}

// Usual returns the limits of a search that names none. They are also what every older agent applies.
func Usual() protocol.SearchLimits {
	return protocol.SearchLimits{
		Entries: 5000, FileBytes: 1 << 20, TotalBytes: 32 << 20, Results: 50, FileMatches: 3, Seconds: 10,
	}
}

// Field is one limit together with its name.
type Field struct {
	Name string

	Value *int64
}

// Fields returns every limit in the order in which people read them.
func Fields(limits *protocol.SearchLimits) []Field {
	return []Field{
		{LimitEntries, &limits.Entries}, {LimitFileBytes, &limits.FileBytes}, {LimitTotalBytes, &limits.TotalBytes},
		{LimitResults, &limits.Results}, {LimitFileMatches, &limits.FileMatches}, {LimitSeconds, &limits.Seconds},
	}
}

// Settle replaces each missing limit with its default and lowers each one above its maximum. It returns the names of
// those that it lowered.
func Settle(wanted, usual, highest protocol.SearchLimits) (protocol.SearchLimits, []string) {
	var lowered []string

	usuals, maxima := Fields(&usual), Fields(&highest)

	for index, field := range Fields(&wanted) {
		if *field.Value <= 0 {
			*field.Value = *usuals[index].Value
		}

		if *field.Value > *maxima[index].Value {
			*field.Value = *maxima[index].Value
			lowered = append(lowered, field.Name)
		}
	}

	return wanted, lowered
}

// Permitted returns the maxima of an installation whose operator chose none.
func Permitted() protocol.SearchLimits {
	return protocol.SearchLimits{
		Entries: 50_000, FileBytes: 8 << 20, TotalBytes: 256 << 20, Results: 200, FileMatches: 20, Seconds: 30,
	}
}
