// Package protocol defines the messages exchanged between agents and the control plane.
package protocol

import (
	"time"

	"github.com/vontask/runtime/internal/release"
)

// Version changes when an older agent or server could misinterpret a message.
const Version = 3

// Minimum is the oldest version that a server still accepts. Raise it only when every release that an installation can
// update from already has a newer one.
const Minimum = 3

// Accepts reports whether this build's server understands an agent.
func Accepts(version int) bool {
	return version >= Minimum && version <= Version
}

// Supported returns every version that Accepts accepts, for a comparison in the database.
func Supported() []int {
	versions := make([]int, 0, Version-Minimum+1)

	for version := Minimum; version <= Version; version++ {
		versions = append(versions, version)
	}

	return versions
}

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

	// PathUpdates is answered whatever version the agent speaks, so that an agent which is too old can still be updated.
	PathUpdates = "/agent/v1/updates"
)

// Kind names the work an operation performs.
type Kind string

const (
	KindDeploy Kind = "deploy"

	KindStart Kind = "start"

	KindStop Kind = "stop"

	KindRestart Kind = "restart"

	KindRemove Kind = "remove"

	// KindRunHooks runs change hooks. It changes no files and restarts nothing.
	KindRunHooks Kind = "run-hooks"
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

	// CapabilityConsole accepts lines for the application's own console.
	CapabilityConsole Capability = "console"

	// CapabilityDirectory means that the provider decides where an instance's files are, so it must create the instance
	// before they can be written.
	CapabilityDirectory Capability = "directory"

	// CapabilityHold keeps others from starting an instance while its files are replaced.
	CapabilityHold Capability = "hold"

	// CapabilityAdoption finds objects of other owners and takes one over when an operator asks for it.
	CapabilityAdoption Capability = "adoption"

	// CapabilityQuarantine withdraws the published ports of an instance while its application keeps running.
	CapabilityQuarantine Capability = "quarantine"
)

// CapabilityLive means that the agent carries out an operation marked as live without stopping the application. An
// agent without it would ignore the mark and might restart the application, so it never receives such an operation.
const CapabilityLive Capability = "live"

// CapabilitySearch means that the agent accepts regular expressions, letter case, and limits in a search of files.
const CapabilitySearch Capability = "file_search"

// CapabilityFileJobs means that the agent carries out changes to files that outlive the session that began them.
const CapabilityFileJobs Capability = "file_jobs"

// CapabilityChangeHooks means that the agent carries out KindRunHooks.
const CapabilityChangeHooks Capability = "change_hooks"

// CapabilityRestoreUndo means that the agent asks for a permit before it replaces data, and can undo a restore. An agent
// without it would finish a restore whose author has lost the right to it, so it never receives one.
const CapabilityRestoreUndo Capability = "restore_undo"

type Enrolment struct {
	Token string `json:"token"`

	Name string `json:"name"`

	Build string `json:"build"`

	Platform string `json:"platform"`

	Labels map[string]string `json:"labels"`

	// Credential is the hexadecimal SHA-256 digest of the credential the agent created for itself. A repeated request
	// with the same token and digest returns the same agent, and no other request can use the token again.
	Credential string `json:"credential"`
}

type Identity struct {
	AgentID string `json:"agentId"`

	// Name is what the control plane calls the agent, which may differ from the name it asked for.
	Name string `json:"name"`

	// Key is the public key that signs policy bundles. The agent pins it, and pins the first one it receives when an
	// earlier server sent none.
	Key string `json:"key,omitempty"`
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

	// Capabilities lists what the agent itself can do, whichever provider holds an instance.
	Capabilities []Capability `json:"capabilities,omitempty"`

	Instances []Instance `json:"instances"`

	// Usage is empty while nothing has been measured. It never affects what else the report says.
	Usage []Usage `json:"usage,omitempty"`

	// Metrics holds the numbers that applications publish about themselves. An older server ignores it.
	Metrics []Metric `json:"metrics,omitempty"`

	// Crashes lists the oldest ones that no report has delivered yet, up to CrashLimit.
	Crashes []Crash `json:"crashes,omitempty"`

	Retained []Retained `json:"retained,omitempty"`

	// Moved lists what relocations left on this machine, keyed by the placement that ended.
	Moved []Moved `json:"moved,omitempty"`
}

// Moved is the data of an instance that a relocation left on its former machine.
type Moved struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	Files bool `json:"files,omitempty"`

	Volumes []Storage `json:"volumes"`

	FilesBytes *int64 `json:"filesBytes,omitempty"`
}

type Provider struct {
	Name string `json:"name"`

	// Available is false when the provider is configured but its engine cannot be reached.
	Available bool `json:"available"`

	Message string `json:"message,omitempty"`

	Capabilities []Capability `json:"capabilities"`

	// Limit is the most instances the provider could hold, including those it has. It is nil when nothing limits them.
	Limit *int `json:"limit,omitempty"`
}

type Instance struct {
	ID string `json:"id"`

	// Placement is the generation the agent holds, or zero when its record was lost.
	Placement int64 `json:"placement,omitempty"`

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

	// PendingHooks lists the change hooks that wait on the instance.
	PendingHooks []PendingHook `json:"pendingHooks,omitempty"`
}

// Verdict answers a report.
type Verdict struct {
	// Fenced lists reported instances that the agent no longer holds.
	Fenced []Fence `json:"fenced,omitempty"`

	// Policy is the version of the newest bundle for the agent. It is zero when there is none or the server could not
	// tell, so zero confirms nothing and never discards a bundle.
	Policy int64 `json:"policy,omitempty"`
}

// Fence tells an agent to stop an instance and leave it alone until an operation carries at least this placement.
type Fence struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	// Retain asks the agent to keep the files and volumes of the placement that ended as moved data.
	Retain bool `json:"retain,omitempty"`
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

	// Placement is the generation of the instance's assignment to this agent. An agent refuses one older than it knows.
	Placement int64 `json:"placement"`

	// Name is a readable label for provider objects. It is not an identity.
	Name string `json:"name"`

	// Ordinal numbers the instance within its application and environment, from zero.
	Ordinal int `json:"ordinal"`

	// ServerUUID is the identity that the application should see instead of InstanceID. Empty chooses none.
	ServerUUID string `json:"serverUuid,omitempty"`

	Provider string `json:"provider"`

	// Running is whether the application should be running when the operation finishes.
	Running bool `json:"running"`

	// Live allows a deployment only while the application keeps running. An agent refuses it when anything but files
	// differs from the release that runs.
	Live bool `json:"live,omitempty"`

	// ChangeHooks is the mode a deployment chose for its change hooks. Empty leaves the configured ones.
	ChangeHooks string `json:"changeHooks,omitempty"`

	// Selection is present only for KindRunHooks.
	Selection *HookSelection `json:"selection,omitempty"`

	Release *Release `json:"release,omitempty"`

	// Registry is set when the workspace has stored access to the registry of the operation's image.
	Registry *Registry `json:"registry,omitempty"`

	// Registries does the same for the images of procedures.
	Registries []Registry `json:"registries,omitempty"`

	// Takeover is present only for KindTakeover.
	Takeover *Takeover `json:"takeover,omitempty"`

	// Erase is present only for KindErase of moved data on a former agent.
	Erase *Erase `json:"erase,omitempty"`

	// Restore is present only for KindRestore.
	Restore *Restore `json:"restore,omitempty"`

	// Import is present only for KindImport.
	Import *Import `json:"import,omitempty"`

	// Quiesce asks a stop to keep the application stopped until a later operation or placement may start it.
	Quiesce bool `json:"quiesce,omitempty"`
}

// Erase names the moved data of a former placement that the operation deletes.
type Erase struct {
	Placement int64 `json:"placement"`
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

	Placement int64 `json:"placement"`

	Events []Event `json:"events,omitempty"`

	// Permit asks whether the author of a restore may still change the instance. The agent asks immediately before the
	// first step that the instance would notice, and continues only when the answer grants it.
	Permit bool `json:"permit,omitempty"`
}

type Directive struct {
	Cancel bool `json:"cancel"`

	// Permit answers a renewal that asked for one. It is absent otherwise, and from a control plane that is too old.
	Permit *Permit `json:"permit,omitempty"`
}

// Permit is the go-ahead for the irreversible part of one attempt. Code says why it was refused.
type Permit struct {
	Granted bool `json:"granted"`

	Code string `json:"code,omitempty"`
}

// Event is one observable step. Sequence makes redelivery harmless.
type Event struct {
	Sequence int `json:"sequence"`

	Stage string `json:"stage"`

	Message string `json:"message"`

	At time.Time `json:"at"`

	// Hook is set when the event is about one run of a lifecycle hook. The message then ends with its output.
	Hook *Passage `json:"hook,omitempty"`

	// Procedure is set when the event is the agent's report about a procedure or output from it.
	Procedure *ProcedurePassage `json:"procedure,omitempty"`
}

// ProcedurePassage marks one event from an installation or upgrade procedure.
type ProcedurePassage struct {
	// Name is the procedure that produced the event.
	Name string `json:"name"`

	// Phase is started, output, succeeded, or failed.
	Phase string `json:"phase"`

	// Code explains a failure.
	Code string `json:"code,omitempty"`
}

// Passage describes one run of a lifecycle hook.
type Passage struct {
	Phase string `json:"phase"`

	// Rule names the change hook. Other phases have one hook each.
	Rule string `json:"rule,omitempty"`

	Kind string `json:"kind"`

	State PassageState `json:"state"`

	// Code explains a failure.
	Code string `json:"code,omitempty"`

	// Try counts the runs of this hook in the operation, from one.
	Try int `json:"try"`

	Milliseconds int64 `json:"milliseconds,omitempty"`
}

// PassageState is how far one run of a hook has come.
type PassageState string

const (
	PassageStarted PassageState = "started"

	PassageSucceeded PassageState = "succeeded"

	PassageFailed PassageState = "failed"
)

type Result struct {
	Attempt int `json:"attempt"`

	Placement int64 `json:"placement"`

	Status Status `json:"status"`

	Code string `json:"code,omitempty"`

	Message string `json:"message,omitempty"`

	// RolledBack is true when a failed deployment restored the last known good release.
	RolledBack bool `json:"rolledBack,omitempty"`

	Events []Event `json:"events,omitempty"`

	// Hooks lists the change hooks that matched the files, or that a command selected, and what became of each.
	Hooks []HookOutcome `json:"hooks,omitempty"`

	// Imported is what a pass of an import found and copied.
	Imported *Imported `json:"imported,omitempty"`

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

	// SessionID is the session through which a person caused the event.
	SessionID string `json:"sessionId,omitempty"`

	// PolicyID and PolicyVersion name the policy that asked for the action. Without an ID, the version is that of the
	// policy bundle.
	PolicyID string `json:"policyId,omitempty"`

	PolicyVersion int64 `json:"policyVersion,omitempty"`

	// Paths names affected managed files, up to a fixed limit.
	Paths []string `json:"paths,omitempty"`

	// Exchange describes the volume a takeover exchanged and how far the agent verified it.
	Exchange *VolumeExchange `json:"exchange,omitempty"`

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
