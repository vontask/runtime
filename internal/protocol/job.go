package protocol

import "time"

// JobState is where a file job is. An unknown job is one that the agent holds no record of.
type JobState string

const (
	JobUnknown JobState = "unknown"

	JobQueued JobState = "queued"

	JobRunning JobState = "running"

	JobSucceeded JobState = "succeeded"

	JobFailed JobState = "failed"

	JobCancelled JobState = "cancelled"
)

// Ended reports whether the state is final.
func (state JobState) Ended() bool {
	return state == JobSucceeded || state == JobFailed || state == JobCancelled
}

// JobPhase is what a running file job does now.
type JobPhase string

const (
	JobPreparing JobPhase = "preparing"

	JobPlacing JobPhase = "placing"

	JobErasing JobPhase = "erasing"

	JobRestoring JobPhase = "restoring"
)

const (
	// JobStop is the order of a person who cancelled the job. Every other order is the code of what ended the access.
	JobStop = "cancelled"

	// JobExpired ends a job that did not finish in time, and JobUncertain one whose result nobody knows.
	JobExpired = "file_job_expired"

	JobUncertain = "outcome_unknown"
)

// JobOrder is what the control plane wants of one file job.
type JobOrder struct {
	ID string `json:"id"`

	// ExpiresAt extends the period in which the job may change the instance.
	ExpiresAt time.Time `json:"expiresAt"`

	// Stop ends the job with this code.
	Stop string `json:"stop,omitempty"`

	// Forget deletes the record of a job whose end the control plane has stored.
	Forget bool `json:"forget,omitempty"`
}

// JobReport is the state of one file job. It holds no address of a fetch.
type JobReport struct {
	ID string `json:"id"`

	State JobState `json:"state"`

	Phase JobPhase `json:"phase,omitempty"`

	// Items and Bytes count what the phase has processed. The totals are absent when they are unknown.
	Items int64 `json:"items,omitempty"`

	Bytes int64 `json:"bytes,omitempty"`

	TotalItems *int64 `json:"totalItems,omitempty"`

	TotalBytes *int64 `json:"totalBytes,omitempty"`

	Changed int `json:"changed,omitempty"`

	Skipped int `json:"skipped,omitempty"`

	// Partial is true when a job that did not succeed has, or may have, had some effect.
	Partial bool `json:"partial,omitempty"`

	Digest string `json:"digest,omitempty"`

	// Result is the path of the new file or folder.
	Result string `json:"result,omitempty"`

	Code string `json:"code,omitempty"`

	Message string `json:"message,omitempty"`

	StartedAt time.Time `json:"startedAt,omitzero"`
}

// JobsReply answers a session that follows file jobs, with one report for each order that did not forget a job.
type JobsReply struct {
	Jobs []JobReport `json:"jobs"`
}
