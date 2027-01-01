package protocol

import (
	"encoding/json"
	"time"

	"github.com/vontask/runtime/internal/ledger"
)

// CapabilityLoop detects live changes, applies the policy bundle, and searches for unmanaged files.
const CapabilityLoop Capability = "loop"

// PathPolicies serves the policy bundle of the agent that asks for it.
const PathPolicies = "/agent/v1/policies"

// PathObservations accepts what agents found in live files.
const PathObservations = "/agent/v1/observations"

// PathSecrets accepts one credential that the policy bundle asked for.
const PathSecrets = "/agent/v1/secrets"

// LoopMode is what happens to the record of a live change. The agent treats every mode except authoritative and
// disabled alike.
type LoopMode string

const (
	LoopDirect LoopMode = "direct"

	LoopProposal LoopMode = "proposal"

	LoopObserve LoopMode = "observe"

	LoopAuthoritative LoopMode = "authoritative"

	LoopDisabled LoopMode = "disabled"
)

// DriftAction is what happens to a running file that changed.
type DriftAction string

const (
	DriftTolerate DriftAction = "tolerate"

	DriftRestore DriftAction = "restore"

	DriftEscalate DriftAction = "escalate"
)

// Response is what an agent does with an instance once it has lacked current policy or journal space for too long.
type Response string

const (
	ResponseContinue Response = "continue"

	ResponseEscalate Response = "escalate"

	ResponseQuarantine Response = "quarantine"

	ResponseShutdown Response = "shutdown"
)

// SignedBundle is a policy bundle with proof that this installation issued it.
type SignedBundle struct {
	// Payload is the exact encoding of a PolicyBundle that the statement's hash covers.
	Payload []byte `json:"payload"`

	// Statement has the purpose ledger.PurposePolicy, the agent's ID as its chain, and the version as its sequence.
	Statement ledger.Checkpoint `json:"statement"`

	// Key is the public key that signed the statement, which must be the pinned one or follow from it through Keys.
	Key string `json:"key"`

	Keys []ledger.Checkpoint `json:"keys,omitempty"`
}

// PolicyBundle holds everything an agent may decide with. It replaces the previous bundle completely.
type PolicyBundle struct {
	Format int `json:"format"`

	AgentID string `json:"agentId"`

	WorkspaceID string `json:"workspaceId"`

	Version int64 `json:"version"`

	IssuedAt time.Time `json:"issuedAt"`

	Mandates []Mandate `json:"mandates"`
}

// Mandate is the policy of one instance.
type Mandate struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	// FreshSeconds is how long the mandate stays current after the server last confirmed its bundle.
	FreshSeconds int64 `json:"freshSeconds"`

	Noncompliance Noncompliance `json:"noncompliance,omitzero"`

	// Rules are ordered. The first one that covers a path decides it, and a path without one is not detected.
	Rules []LoopRule `json:"rules"`

	Rulings []Ruling `json:"rulings,omitempty"`

	// Uploads lists the files that the server wants in asset storage.
	Uploads []WantedFile `json:"uploads,omitempty"`

	// Secrets lists the credentials that the server wants for its vault.
	Secrets []WantedSecret `json:"secrets,omitempty"`

	// Detection adds to the built-in recognition of credentials. The last rule that matches decides.
	Detection []DetectionRule `json:"detection,omitempty"`

	// Suspended stops every restoration.
	Suspended bool `json:"suspended,omitempty"`

	// Loss stops every restoration as well once that many files are missing, until the server has judged the report.
	// It is absent while the server knows of such a loss and lets the instance go on.
	Loss *LossLimit `json:"loss,omitempty"`

	Discovery *Discovery `json:"discovery,omitempty"`
}

// LossLimit says how many missing files are too many to be routine.
type LossLimit struct {
	Files int `json:"files"`

	// Percent is the share of the managed files that must be missing as well.
	Percent int `json:"percent"`
}

// Reached reports whether both parts of the limit are met.
func (limit LossLimit) Reached(missing int, managed int) bool {
	return missing >= limit.Files && missing*100 >= limit.Percent*managed
}

type Noncompliance struct {
	AfterSeconds int64 `json:"afterSeconds,omitempty"`

	Action Response `json:"action,omitempty"`
}

// LoopRule is one policy as it applies to matching paths, with mandatory settings already in place.
type LoopRule struct {
	PolicyID string `json:"policyId"`

	PolicyVersion int `json:"policyVersion"`

	// Pattern is empty for every path. Otherwise * stays within one segment and ** spans any number of them.
	Pattern string `json:"pattern,omitempty"`

	// Within must match as well unless it is empty. It is the pattern of a mandatory policy that fixes some settings
	// for a part of what the policy covers. One pattern cannot express what two of them have in common.
	Within string `json:"within,omitempty"`

	// Mandatory is true when the drift action continues although the mandate is stale.
	Mandatory bool `json:"mandatory,omitempty"`

	Mode LoopMode `json:"mode"`

	Drift DriftAction `json:"drift"`

	// ToleranceSeconds is zero when a tolerated change may stay.
	ToleranceSeconds int64 `json:"toleranceSeconds,omitempty"`

	FollowUp DriftAction `json:"followUp,omitempty"`

	SettleSeconds int64 `json:"settleSeconds"`

	// Assets includes managed assets, which are otherwise not compared by Loop.
	Assets bool `json:"assets,omitempty"`

	// Replace sends whole files even in formats with semantic patches.
	Replace bool `json:"replace,omitempty"`

	// Credentials allows the agent to answer requests for secrets in matching files.
	Credentials bool `json:"credentials,omitempty"`

	Volatile []Volatile `json:"volatile,omitempty"`
}

// DetectionRule says that a key does or does not hold a credential, whatever its name and value suggest.
type DetectionRule struct {
	Pattern string `json:"pattern"`

	// Key is empty for a whole file. * matches one field and ** any number of them.
	Key []string `json:"key,omitempty"`

	// Ordinary is true for an exception. Otherwise the key always holds a credential.
	Ordinary bool `json:"ordinary,omitempty"`

	// Variable is the name to use for the value, if an administrator chose one.
	Variable string `json:"variable,omitempty"`

	Mandatory bool `json:"mandatory,omitempty"`
}

// Finding is a credential that was recognised. It never describes the value itself.
type Finding struct {
	// Kind is name, section, address, format, file, random, or rule: the strongest evidence.
	Kind string `json:"kind"`

	// Confidence is certain, likely, or possible.
	Confidence string `json:"confidence"`

	// Key is empty in text without structure, where Reference still identifies the place.
	Key []string `json:"key,omitempty"`

	// Reference is the variable that stands in the content in place of the value. It is empty when the value could not be
	// separated from the text, so that the content is absent.
	Reference string `json:"reference,omitempty"`

	// Line helps a person to find the value on the machine.
	Line int `json:"line,omitempty"`
}

// Volatile excludes one key from comparison in the files that match the pattern.
type Volatile struct {
	Pattern string `json:"pattern"`

	// Key names the fields from the document's root. A field called * matches any.
	Key []string `json:"key"`
}

// WantedFile asks for the bytes of one file, and only while it still has this digest.
type WantedFile struct {
	Path string `json:"path"`

	Digest string `json:"digest"`

	Size int64 `json:"size"`
}

// WantedSecret asks for one recognised credential, and only while the file still has this digest.
type WantedSecret struct {
	// Request identifies the answer. The server accepts each one once.
	Request string `json:"request"`

	Path string `json:"path"`

	Digest string `json:"digest"`

	// Reference repeats the finding's. It is empty for the whole text of a dedicated file.
	Reference string `json:"reference,omitempty"`

	// Decided is true when a person asked for this credential, which needs no policy that adopts.
	Decided bool `json:"decided,omitempty"`
}

// SecretDelivery is the only message in which an agent sends a credential. Neither side logs it.
type SecretDelivery struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	Request string `json:"request"`

	Value []byte `json:"value"`
}

// Ruling decides one exact content of one path. It prevails over the rule.
type Ruling struct {
	ChangeID string `json:"changeId"`

	Path string `json:"path"`

	// Digest is empty for a file that is missing.
	Digest string `json:"digest,omitempty"`

	// Action is tolerate or restore.
	Action DriftAction `json:"action"`
}

// ObservationBatch carries what changed since the last acknowledged one.
type ObservationBatch struct {
	// PolicyVersion is the bundle that was in use.
	PolicyVersion int64 `json:"policyVersion"`

	Observations []Observation `json:"observations"`
}

type Observation struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	// ReleaseID is the active release that the files were compared with.
	ReleaseID string `json:"releaseId"`

	At time.Time `json:"at"`

	Managed int `json:"managed"`

	Missing int `json:"missing"`

	// Unmarked is true when the live directory lacks Runtime's own directory, so it may be another one altogether.
	Unmarked bool `json:"unmarked,omitempty"`

	Changes []Change `json:"changes,omitempty"`

	// Settled lists paths that agree with the release again after an acknowledged change, unless Runtime itself wrote
	// them.
	Settled []string `json:"settled,omitempty"`

	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// Diagnostic reports a policy that cannot work as intended, or state that had to be rebuilt.
type Diagnostic struct {
	Code string `json:"code"`

	Path string `json:"path,omitempty"`

	PolicyID string `json:"policyId,omitempty"`

	Message string `json:"message"`
}

// ChangeForm says how a change carries its content.
type ChangeForm string

const (
	// FormPatch carries a semantic patch from the rendered file to the live one, without volatile keys. It applies to
	// the source, so the values it expects are those of the template, with their references.
	FormPatch ChangeForm = "patch"

	// FormContent carries the whole file with its references restored.
	FormContent ChangeForm = "content"

	// FormAsset names a binary whose bytes the server may ask for.
	FormAsset ChangeForm = "asset"

	FormMissing ChangeForm = "missing"

	FormWithheld ChangeForm = "withheld"
)

// Change is what an application or a person did to one managed file.
type Change struct {
	Path string `json:"path"`

	// Digest is the live content's, and empty for a missing file. The agent keys it when the file holds a finding.
	Digest string `json:"digest,omitempty"`

	// Baseline is the digest of what Runtime last wrote.
	Baseline string `json:"baseline"`

	Size int64 `json:"size,omitempty"`

	Executable bool `json:"executable,omitempty"`

	Form ChangeForm `json:"form"`

	Patch json.RawMessage `json:"patch,omitempty"`

	Content []byte `json:"content,omitempty"`

	// Template is true when the patch or content belongs to a template. Its text is then escaped where it would
	// otherwise be read as a reference.
	Template bool `json:"template,omitempty"`

	// Successor is the other version of a missing asset that somebody installed under another name.
	Successor *Successor `json:"successor,omitempty"`

	// Withheld lists what stayed on the machine. A patch may omit some keys while it carries others.
	Withheld []Withholding `json:"withheld,omitempty"`

	// Findings lists the credentials whose places the patch or content fills with references.
	Findings []Finding `json:"findings,omitempty"`

	// First and Latest bound the changes since the path last agreed, which Count counts.
	First time.Time `json:"first"`

	Latest time.Time `json:"latest"`

	Count int `json:"count"`

	Origin Origin `json:"origin"`

	PolicyID string `json:"policyId,omitempty"`

	PolicyVersion int `json:"policyVersion,omitempty"`

	// Action is what the agent has already done to the file. It is empty while nothing was due.
	Action DriftAction `json:"action,omitempty"`

	// Due is when the follow-up of a tolerated change runs.
	Due *time.Time `json:"due,omitempty"`
}

// Successor is a file that no release owns, and whose bytes the server may ask for.
type Successor struct {
	Path string `json:"path"`

	Digest string `json:"digest"`

	Size int64 `json:"size"`

	Executable bool `json:"executable,omitempty"`
}

type Withholding struct {
	// Reason is secret_changed, secret_present, credential, binary, too_large, asset, malformed, or unsupported_document.
	// The last one means that the format has semantic patches but none can express the change.
	Reason string `json:"reason"`

	// Key names the fields from the document's root. An item of a list appears as the value that identifies it.
	Key []string `json:"key,omitempty"`
}

// Origin says who changed a file, as far as the agent knows. Kind is session or unknown.
type Origin struct {
	Kind string `json:"kind"`

	SessionID string `json:"sessionId,omitempty"`
}

// ObservationReceipt acknowledges exactly what was stored.
type ObservationReceipt struct {
	Accepted []AcceptedChange `json:"accepted"`
}

// AcceptedChange names a change, or a settled path when the digest and the form are empty.
type AcceptedChange struct {
	InstanceID string `json:"instanceId"`

	Path string `json:"path"`

	Digest string `json:"digest,omitempty"`

	Form ChangeForm `json:"form,omitempty"`
}

// Discovery says where to look for files that no release owns.
type Discovery struct {
	// Rules are ordered from the workspace to the instance. The last one that matches a path decides it, and a path
	// without one is not listed.
	Rules []DiscoveryRule `json:"rules"`

	// Request changes when somebody asks for another search.
	Request int64 `json:"request,omitempty"`
}

// DiscoveryRule lists or leaves out the files that match a pattern.
type DiscoveryRule struct {
	Pattern string `json:"pattern"`

	// Exclude leaves matching files out.
	Exclude bool `json:"exclude,omitempty"`

	// Content asks for the text of eligible files as well.
	Content bool `json:"content,omitempty"`

	// Adopt imports matching files without a person. The agent reports such files soon instead of once a day.
	Adopt bool `json:"adopt,omitempty"`
}

// Inventory is the result of one search.
type Inventory struct {
	InstanceID string `json:"instanceId"`

	Placement int64 `json:"placement"`

	ReleaseID string `json:"releaseId"`

	Request int64 `json:"request,omitempty"`

	At time.Time `json:"at"`

	// Complete is false when a limit ended the search, so files that are absent here may still exist.
	Complete bool `json:"complete"`

	Limit string `json:"limit,omitempty"`

	Candidates []Candidate `json:"candidates"`

	// Folders are the largest contributors to the search.
	Folders []Folder `json:"folders,omitempty"`
}

type Candidate struct {
	Path string `json:"path"`

	Digest string `json:"digest,omitempty"`

	Size int64 `json:"size"`

	Modified time.Time `json:"modified"`

	Content []byte `json:"content,omitempty"`

	// Withheld is why the content is absent although policy asks for it.
	Withheld string `json:"withheld,omitempty"`

	Findings []Finding `json:"findings,omitempty"`
}

type Folder struct {
	Path string `json:"path"`

	Files int `json:"files"`

	Bytes int64 `json:"bytes"`
}
