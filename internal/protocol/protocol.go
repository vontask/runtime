// Package protocol defines the messages exchanged between agents and the control plane.
package protocol

import (
	"time"

	"github.com/vontask/runtime/internal/release"
)

// Version changes when an older agent or server could misinterpret a message.
const Version = 1

const (
	// LeaseDuration is how long an attempt remains valid without renewal.
	LeaseDuration = 30 * time.Second

	// RenewInterval leaves two missed renewals before a lease expires.
	RenewInterval = 10 * time.Second

	// ReportInterval is the longest gap between complete state reports.
	ReportInterval = 10 * time.Second

	// ReportDeadline is when the control plane stops trusting an agent's last report.
	ReportDeadline = 35 * time.Second
)

const (
	HeaderVersion = "Runtime-Protocol"

	PathEnrol = "/agent/v1/enrol"

	PathReports = "/agent/v1/reports"

	PathClaims = "/agent/v1/claims"

	PathOperations = "/agent/v1/operations"

	PathBlobs = "/agent/v1/blobs"

	PathEvidence = "/agent/v1/evidence"
)

// Kind names the work an operation performs.
type Kind string

const (
	KindDeploy Kind = "deploy"

	KindStart Kind = "start"

	KindStop Kind = "stop"

	KindRestart Kind = "restart"

	KindRemove Kind = "remove"
)

// Status is the final outcome of an attempt.
type Status string

const (
	StatusSucceeded Status = "succeeded"

	StatusFailed Status = "failed"

	StatusCancelled Status = "cancelled"
)

// State is what an agent observed, never what someone requested.
type State string

const (
	StateStarting State = "starting"

	StateRunning State = "running"

	StateStopped State = "stopped"

	StateFailed State = "failed"

	StateDamaged State = "damaged"

	// StateManaged is reported by providers that maintain files without controlling a process.
	StateManaged State = "managed"
)

// Capability names something a provider can do.
type Capability string

const (
	CapabilityFiles Capability = "files"

	CapabilityLifecycle Capability = "lifecycle"

	CapabilityReadiness Capability = "readiness"

	CapabilityResources Capability = "resources"

	CapabilityPorts Capability = "ports"
)

type Enrolment struct {
	Token string `json:"token"`

	Name string `json:"name"`

	Build string `json:"build"`

	Platform string `json:"platform"`

	Labels map[string]string `json:"labels"`
}

type Identity struct {
	AgentID string `json:"agentId"`

	Credential string `json:"credential"`
}

// Report replaces everything the control plane knows about an agent's observed state.
type Report struct {
	// Sequence increases across restarts. An older sequence is ignored.
	Sequence int64 `json:"sequence"`

	Build string `json:"build"`

	Platform string `json:"platform"`

	Labels map[string]string `json:"labels"`

	Capacity release.Resources `json:"capacity"`

	Providers []Provider `json:"providers"`

	Instances []Instance `json:"instances"`
}

type Provider struct {
	Name string `json:"name"`

	// Available is false when the provider is configured but its engine cannot be reached.
	Available bool `json:"available"`

	Message string `json:"message,omitempty"`

	Capabilities []Capability `json:"capabilities"`
}

type Instance struct {
	ID string `json:"id"`

	State State `json:"state"`

	// Ready is true only after the workload's readiness check has passed for the current process.
	Ready bool `json:"ready"`

	// ReleaseID is the last completed promotion, or empty when none has completed.
	ReleaseID string `json:"releaseId,omitempty"`

	Message string `json:"message,omitempty"`

	StartedAt *time.Time `json:"startedAt,omitempty"`

	Ports []release.Port `json:"ports,omitempty"`

	// Drifted lists managed paths whose live content no longer matches the promoted release.
	Drifted []string `json:"drifted,omitempty"`
}

type Claim struct {
	// WaitSeconds is capped by the server.
	WaitSeconds int `json:"waitSeconds"`
}

// Operation authorises one attempt by one agent. It is valid only for the lease.
type Operation struct {
	// AgentID is the only agent that may act on it.
	AgentID string `json:"agentId"`

	ID string `json:"id"`

	// Attempt is the fencing token required on every renewal and result.
	Attempt int `json:"attempt"`

	Kind Kind `json:"kind"`

	InstanceID string `json:"instanceId"`

	// Name is a readable label for provider objects. It is not an identity.
	Name string `json:"name"`

	Provider string `json:"provider"`

	// Running is whether the application should be running when the operation finishes.
	Running bool `json:"running"`

	Release *Release `json:"release,omitempty"`
}

type Release struct {
	ID string `json:"id"`

	Digest string `json:"digest"`

	Manifest release.Manifest `json:"manifest"`

	// Secrets maps variable names to values. It must never be logged or written outside a staged file.
	Secrets map[string]string `json:"secrets,omitempty"`
}

type Renewal struct {
	Attempt int `json:"attempt"`

	Events []Event `json:"events,omitempty"`
}

type Directive struct {
	Cancel bool `json:"cancel"`
}

// Event is one observable step. Sequence makes redelivery harmless.
type Event struct {
	Sequence int `json:"sequence"`

	Stage string `json:"stage"`

	Message string `json:"message"`

	At time.Time `json:"at"`
}

type Result struct {
	Attempt int `json:"attempt"`

	Status Status `json:"status"`

	Code string `json:"code,omitempty"`

	Message string `json:"message,omitempty"`

	// RolledBack is true when a failed deployment restored the last known good release.
	RolledBack bool `json:"rolledBack,omitempty"`

	Events []Event `json:"events,omitempty"`

	// Instance is the state observed after the operation, when known.
	Instance *Instance `json:"instance,omitempty"`
}

// Batch delivers journalled events in sequence order.
type Batch struct {
	// Journal identifies one uninterrupted sequence. A new value from a known agent means events may be lost.
	Journal string `json:"journal"`

	Records []Record `json:"records"`

	// Lost describes events that could not be journalled. It is repeated until acknowledged.
	Lost *Loss `json:"lost,omitempty"`
}

// Record is one audit event observed by an agent. It never contains secret values, file content, or provider error text.
type Record struct {
	ID string `json:"id"`

	Sequence int64 `json:"sequence"`

	// Previous is the hash of the record before it in the journal, or empty for the first.
	Previous string `json:"previous,omitempty"`

	// Hash covers every other field in this record.
	Hash string `json:"hash"`

	Action string `json:"action"`

	// Phase is announced before an action begins, ended after it, or observed for something the agent did not do.
	Phase string `json:"phase"`

	Outcome Status `json:"outcome,omitempty"`

	Code string `json:"code,omitempty"`

	InstanceID string `json:"instanceId,omitempty"`

	OperationID string `json:"operationId,omitempty"`

	Attempt int `json:"attempt,omitempty"`

	ReleaseID string `json:"releaseId,omitempty"`

	// Paths names affected managed files, up to a fixed limit.
	Paths []string `json:"paths,omitempty"`

	// Count is how many identical observations the record represents.
	Count int `json:"count"`

	// Connected is whether the control plane was reachable when the event was journalled.
	Connected bool `json:"connected"`

	// At is the agent's clock. It is reported and never used to order records or decide authority.
	At time.Time `json:"at"`
}

// Loss counts events that exhausted the journal, by action.
type Loss struct {
	Counts map[string]int64 `json:"counts"`

	First time.Time `json:"first"`

	Last time.Time `json:"last"`
}

// Receipt names the highest contiguous sequence committed to the audit log.
type Receipt struct {
	Sequence int64 `json:"sequence"`

	// Lost confirms that the batch's loss summary was committed and may be cleared.
	Lost bool `json:"lost,omitempty"`
}
