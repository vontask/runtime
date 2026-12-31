package protocol

import "math"

// The problems that explain why a metric has no value. The application's own answer is never repeated.
const (
	// ProblemUnsupported means that the provider cannot reach the ports of its instances.
	ProblemUnsupported = "unsupported"

	ProblemStopped = "not_running"

	ProblemUnreachable = "unreachable"

	ProblemTimeout = "timeout"

	// ProblemStatus means that the application answered with a status other than 200, which includes a redirect.
	ProblemStatus = "status"

	ProblemLarge = "too_large"

	ProblemMalformed = "malformed"

	// ProblemAbsent means that no series has the declared name and labels.
	ProblemAbsent = "absent"

	// ProblemAmbiguous means that several series do, and the metric does not add them.
	ProblemAmbiguous = "ambiguous"

	// ProblemRange means that ValidNumber refuses the value.
	ProblemRange = "out_of_range"
)

// numberLimit leaves enough room to add the values of a whole fleet.
const numberLimit = 1e100

// Metric is the latest reading of one number that an application publishes about itself.
type Metric struct {
	InstanceID string `json:"instanceId"`

	Name string `json:"name"`

	Unit string `json:"unit,omitempty"`

	Kind string `json:"kind"`

	// Age is how many milliseconds ago it was read, or published if the application says when that was.
	Age int64 `json:"age"`

	// Value is nil when there is a problem, which differs from zero.
	Value *float64 `json:"value,omitempty"`

	// Rate is the increase of a counter per second. It needs two readings of the same process.
	Rate *float64 `json:"rate,omitempty"`

	Problem string `json:"problem,omitempty"`
}

// ValidNumber refuses what is not a number, infinity, and values that are too large to add.
func ValidNumber(value float64) bool {
	return !math.IsNaN(value) && math.Abs(value) <= numberLimit
}
