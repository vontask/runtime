package protocol

// HookLimit bounds every list of change hooks in a message. A workload has no more rules than this.
const HookLimit = 50

// SelectionKind says which change hooks a command runs.
type SelectionKind string

const (
	// SelectPending takes the hooks that wait on the instance.
	SelectPending SelectionKind = "pending"

	// SelectMatched takes those that matched the most recent application of files, including skipped ones.
	SelectMatched SelectionKind = "matched"

	// SelectNamed takes rules by name.
	SelectNamed SelectionKind = "named"
)

// HookSelection is what a run-hooks operation runs.
type HookSelection struct {
	Select SelectionKind `json:"select"`

	// Names is set only with SelectNamed.
	Names []string `json:"names,omitempty"`
}

// OutcomeState is what became of a change hook in one operation.
type OutcomeState string

const (
	OutcomeSucceeded OutcomeState = "succeeded"

	OutcomeFailed OutcomeState = "failed"

	OutcomeInterrupted OutcomeState = "interrupted"

	OutcomeSkipped OutcomeState = "skipped"

	OutcomeDeferred OutcomeState = "deferred"
)

// HookOutcome is one change hook in the result of an operation.
type HookOutcome struct {
	Name string `json:"name"`

	State OutcomeState `json:"state"`

	// Files is how many files matched. It is zero for a hook that a command selected.
	Files int `json:"files,omitempty"`
}

// PendingReason says why a change hook waits.
type PendingReason string

const (
	PendingDeferred PendingReason = "deferred"

	PendingFailed PendingReason = "failed"

	PendingInterrupted PendingReason = "interrupted"
)

// PendingHook is a change hook that waits for somebody to run it.
type PendingHook struct {
	Name string `json:"name"`

	Reason PendingReason `json:"reason"`
}
