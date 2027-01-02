package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	proof "github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	detection "github.com/vontask/runtime/internal/sensitive"
)

const (
	// bundled is the format of a policy bundle that this agent understands.
	bundled = 1

	// consulting is how often the agent asks for its bundle although nothing says that there is a newer one.
	consulting = time.Hour

	// freshness limits a mandate that names no limit.
	freshness = 24 * time.Hour
)

const (
	codeSignature = "signature_invalid"

	codeAddressee = "policy_foreign"

	codeOutdated = "policy_outdated"

	codePolicy = "policy_invalid"
)

// errUnheard means that the control plane did not answer, rather than that its answer was refused.
var errUnheard = errors.New("the Runtime server did not return a policy bundle")

// charter holds the policy bundle that the agent decides with.
type charter struct {
	path string

	// loading allows one request at a time.
	loading sync.Mutex

	mutex   sync.Mutex
	key     string
	held    *policy
	refused string
}

// policy is a verified bundle, indexed by instance.
type policy struct {
	version   int64
	hash      proof.Hash
	workspace string
	mandates  map[string]*mandate
}

// mandate is the policy of one instance as this agent can apply it.
type mandate struct {
	protocol.Mandate

	// detector recognises credentials as the rules of this place say.
	detector *detection.Detector

	// detects is false when no rule asks for detection, which must then cost nothing.
	detects bool

	// digest identifies the rules for changes and credentials. Rulings and suspension do not change what was captured.
	digest string

	diagnostics []protocol.Diagnostic
}

// verify returns the policy in a bundle and the key that signed it, or the code of the reason to refuse it.
func (charter *charter) verify(signed protocol.SignedBundle, owner, pinned string) (*policy, string, error) {
	refuse := func(code, reason string) (*policy, string, error) {
		return nil, "", fail(code, errors.New(reason))
	}

	named, err := proof.Parse(signed.Key)

	if err != nil {
		return refuse(codeSignature, "the signing key is not valid")
	}

	keys := proof.Keys{named}

	if pinned != "" {
		key, err := proof.Parse(pinned)

		if err != nil {
			return refuse(codeSignature, "the pinned key is not valid")
		}

		keys = proof.Keys{key}.Extend(signed.Keys, proof.PurposeSucceed)
		keys = slices.DeleteFunc(keys, func(key proof.Key) bool { return key.ID != named.ID })
	}

	if !keys.Accepts(signed.Statement, proof.PurposePolicy, owner) {
		return refuse(codeSignature, "the signature does not follow from the pinned key")
	}

	if signed.Statement.Hash != sha256.Sum256(signed.Payload) {
		return refuse(codeSignature, "the content does not match the signature")
	}

	var bundle protocol.PolicyBundle

	if err := json.Unmarshal(signed.Payload, &bundle); err != nil || bundle.Format != bundled {
		return refuse(codePolicy, "the format is not supported")
	}

	if bundle.AgentID != owner || bundle.WorkspaceID == "" {
		return refuse(codeAddressee, "the bundle belongs to another agent")
	}

	if bundle.Version <= 0 || bundle.Version != signed.Statement.Sequence {
		return refuse(codePolicy, "the version does not match the signature")
	}

	read := &policy{
		version:   bundle.Version,
		hash:      signed.Statement.Hash,
		workspace: bundle.WorkspaceID,
		mandates:  make(map[string]*mandate, len(bundle.Mandates)),
	}

	for _, item := range bundle.Mandates {
		if _, exists := read.mandates[item.InstanceID]; exists || !identifier.MatchString(item.InstanceID) {
			return refuse(codePolicy, "a mandate does not name one instance")
		}

		read.mandates[item.InstanceID] = newMandate(item)
	}

	return read, signed.Key, nil
}

// newMandate disables every rule that this agent does not fully understand, because a guess could write to a file.
func newMandate(source protocol.Mandate) *mandate {
	read := &mandate{Mandate: source, detector: detection.NewDetector(source.Detection)}
	read.Rules = slices.Clone(source.Rules)

	for index := range read.Rules {
		rule := &read.Rules[index]

		if !understood(*rule) {
			rule.Mode = protocol.LoopDisabled

			read.diagnostics = append(read.diagnostics, protocol.Diagnostic{
				Code: codePolicy, PolicyID: rule.PolicyID,
				Message: "The agent does not support this policy and leaves its files alone.",
			})
		}

		if rule.Mode != protocol.LoopDisabled {
			read.detects = true
		}
	}

	switch source.Noncompliance.Action {
	case "", protocol.ResponseContinue, protocol.ResponseEscalate, protocol.ResponseQuarantine, protocol.ResponseShutdown:
	default:
		read.Noncompliance = protocol.Noncompliance{}

		read.diagnostics = append(read.diagnostics, protocol.Diagnostic{
			Code: codePolicy, Message: "The agent does not support the action for noncompliance and takes none.",
		})
	}

	// Plain values always encode.
	content, _ := json.Marshal(struct {
		Rules     []protocol.LoopRule
		Detection []protocol.DetectionRule
	}{read.Rules, read.Detection})

	read.digest = release.HashContent(content)

	return read
}

// list returns the mandates with the rules that this agent does not understand disabled.
func (policy *policy) list() []protocol.Mandate {
	mandates := make([]protocol.Mandate, 0, len(policy.mandates))

	for _, item := range policy.mandates {
		mandates = append(mandates, item.Mandate)
	}

	return mandates
}

func understood(rule protocol.LoopRule) bool {
	modes := []protocol.LoopMode{
		protocol.LoopDirect, protocol.LoopProposal, protocol.LoopObserve, protocol.LoopAuthoritative,
		protocol.LoopDisabled,
	}

	actions := []protocol.DriftAction{protocol.DriftTolerate, protocol.DriftRestore, protocol.DriftEscalate}
	patterns := []string{rule.Pattern, rule.Within}

	for _, volatile := range rule.Volatile {
		patterns = append(patterns, volatile.Pattern)
	}

	for _, pattern := range patterns {
		if pattern != "" && !protocol.ValidPattern(pattern) {
			return false
		}
	}

	return slices.Contains(modes, rule.Mode) &&
		(slices.Contains(actions, rule.Drift) || rule.Mode == protocol.LoopDisabled) &&
		(rule.FollowUp == "" || slices.Contains(actions, rule.FollowUp))
}

// rule returns the one that decides a path, or nil when the path is not detected.
func (mandate *mandate) rule(name string) *protocol.LoopRule {
	for index := range mandate.Rules {
		if !mandate.Rules[index].Covers(name) {
			continue
		}

		if mandate.Rules[index].Mode == protocol.LoopDisabled {
			return nil
		}

		return &mandate.Rules[index]
	}

	return nil
}

func (mandate *mandate) limit() time.Duration {
	if mandate.FreshSeconds <= 0 {
		return freshness
	}

	return time.Duration(mandate.FreshSeconds) * time.Second
}

// lapsed returns since when the mandate has been stale, or zero while it is current.
func (mandate *mandate) lapsed(kept reckoning) time.Duration {
	if kept.Confirmed == 0 {
		return max(kept.Doubted, 1)
	}

	if end := kept.Confirmed + mandate.limit(); kept.Total > end {
		return end
	}

	return 0
}

// current returns the held bundle, or nil when there is none that verifies.
func (charter *charter) current() *policy {
	charter.mutex.Lock()

	defer charter.mutex.Unlock()

	return charter.held
}

// pledge reads the stored bundle before anything is decided. One that does not verify is treated as missing.
func (agent *Agent) pledge() {
	if err := agent.tenure.load(); err != nil {
		agent.logger.Error("Reading the record of elapsed time failed. Policy counts as unconfirmed.", "error", err)
	}

	var signed protocol.SignedBundle

	err := readRecord(agent.charter.path, &signed)

	if errors.Is(err, fs.ErrNotExist) {
		return
	}

	if errors.Is(err, errCorrupt) {
		err = fail(codePolicy, err)
	}

	var read *policy
	var key string

	if err == nil {
		read, key, err = agent.charter.verify(signed, agent.id, agent.charter.key)
	}

	kept := agent.tenure.state()

	if err == nil && (read.version < kept.Version || (read.version == kept.Version && read.hash != kept.Hash)) {
		err = fail(codeOutdated, errors.New("a newer bundle had been accepted"))
	}

	if err != nil {
		agent.reject(err, "stored", signed.Statement.Sequence)

		return
	}

	// An interruption may have come between writing the bundle and writing what follows from it.
	if err := agent.ratify(read, key, 0); err != nil {
		agent.logger.Error("Recording the policy bundle failed.", "error", err)
	}
}

// ratify takes a stored bundle into use. The reading is that of the request which returned it, or zero.
func (agent *Agent) ratify(read *policy, key string, reading time.Duration) error {
	err := agent.pin(key)

	if failure := agent.tenure.amend(func(kept *reckoning) {
		if reading > 0 {
			kept.Confirmed = max(kept.Confirmed, reading)
			kept.Doubted = 0
		} else if kept.Confirmed == 0 && kept.Doubted == 0 {
			kept.Doubted = kept.Total
		}

		kept.Version = read.version
		kept.Hash = read.hash
	}); failure != nil {
		err = errors.Join(err, failure)
	}

	agent.charter.mutex.Lock()

	agent.charter.held = read
	agent.charter.refused = ""

	agent.charter.mutex.Unlock()

	agent.Demand(read.list())

	return err
}

// pin remembers the key that the next bundle must follow from. An agent that enrolled before keys existed takes the
// first one over the same authenticated connection that enrolment uses.
func (agent *Agent) pin(key string) error {
	agent.charter.mutex.Lock()

	defer agent.charter.mutex.Unlock()

	if agent.charter.key == key {
		return nil
	}

	var stored credentials

	path := filepath.Join(agent.settings.Directory, "identity.json")

	if err := readRecord(path, &stored); err != nil {
		return fmt.Errorf("read identity: %w", err)
	}

	stored.Identity.Key = key

	if err := writeRecord(path, stored); err != nil {
		return fmt.Errorf("pin the policy key: %w", err)
	}

	if named, err := proof.Parse(key); err == nil && agent.charter.key == "" {
		agent.logger.Info("The key for policy bundles is pinned.", "fingerprint", release.HashContent(named.Bytes()))
	}

	agent.charter.key = key

	return nil
}

// reject records a refused bundle once, however often the server repeats it.
func (agent *Agent) reject(cause error, digest string, version int64) {
	_, code := judge(cause, codePolicy)

	agent.charter.mutex.Lock()

	known := agent.charter.refused == code+digest
	agent.charter.refused = code + digest

	agent.charter.mutex.Unlock()

	if known {
		return
	}

	agent.logger.Error("A policy bundle was refused.", "code", code, "error", cause)

	agent.note(protocol.Record{
		Action: protocol.ActionPolicy, Phase: protocol.PhaseObserved, Code: code, PolicyVersion: max(version, 0),
	}, essential)
}

// consult asks for the newest bundle and takes it into use once it is verified and stored. An error is worth another
// attempt.
func (agent *Agent) consult(ctx context.Context) error {
	agent.charter.loading.Lock()

	defer agent.charter.loading.Unlock()

	reading := agent.tenure.read()
	signed, err := agent.client.Policies(ctx)

	// A server without a bundle for this agent leaves the one that it holds to grow old.
	if err != nil && !isTransient(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("%w: %w", errUnheard, err)
	}

	if signed == nil {
		return nil
	}

	digest := release.HashContent(slices.Concat(signed.Payload, signed.Statement.Signature))

	agent.charter.mutex.Lock()

	pinned := agent.charter.key
	held := agent.charter.held

	agent.charter.mutex.Unlock()

	read, key, err := agent.charter.verify(*signed, agent.id, pinned)
	kept := agent.tenure.state()

	switch {
	case err != nil:
	case held != nil && held.workspace != read.workspace:
		err = fail(codeAddressee, errors.New("the bundle belongs to another workspace"))
	case read.version < kept.Version || (read.version == kept.Version && read.hash != kept.Hash):
		err = fail(codeOutdated, errors.New("a newer bundle had been accepted"))
	case held != nil && read.version == held.version:
		return agent.tenure.confirm(reading)
	}

	if err != nil {
		agent.reject(err, digest, signed.Statement.Sequence)

		return err
	}

	if err := writeRecord(agent.charter.path, signed); err != nil {
		return fmt.Errorf("store the policy bundle: %w", err)
	}

	if err := agent.trip("policy:stored"); err != nil {
		return err
	}

	if err := agent.ratify(read, key, reading); err != nil {
		return err
	}

	agent.logger.Info("A policy bundle is in use.", "version", read.version)

	return nil
}

// heed fetches the bundle when a report names a newer one, and at long intervals otherwise.
func (agent *Agent) heed(ctx context.Context) {
	delay := newBackoff()
	delay.limit = auditing

	for {
		select {
		case <-ctx.Done():
			return
		case <-agent.outdated:
		case <-agent.clock.After(consulting):
		}

		if !agent.barrier.pass(ctx) {
			return
		}

		err := agent.consult(ctx)

		if err == nil {
			delay.reset()

			continue
		}

		if ctx.Err() == nil {
			agent.logger.Warn("Fetching the policy bundle failed and will be retried.", "error", err)
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return
		}

		notify(agent.outdated)
	}
}

// reconcile compares a version from the server with the held one. A request sent at the reading confirms the bundle when
// both agree. A lower version, or none, confirms nothing.
func (agent *Agent) reconcile(version int64, reading time.Duration) {
	held := agent.charter.current()

	if version > 0 && (held == nil || version > held.version) {
		notify(agent.outdated)

		return
	}

	if held == nil || version != held.version {
		return
	}

	if err := agent.tenure.confirm(reading); err != nil {
		agent.logger.Error("Recording that policy is current failed.", "error", err)
	}
}

// Policies returns the newest policy bundle, or nil when there is none.
func (client *Client) Policies(ctx context.Context) (*protocol.SignedBundle, error) {
	scope, cancel := context.WithTimeout(ctx, patience)

	defer cancel()

	response, err := client.send(scope, http.MethodGet, protocol.PathPolicies, nil)

	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	if response.StatusCode == http.StatusNoContent {
		return nil, nil
	}

	var signed protocol.SignedBundle

	if err := json.NewDecoder(io.LimitReader(response.Body, ceiling)).Decode(&signed); err != nil {
		return nil, fmt.Errorf("decode the policy bundle: %w", err)
	}

	return &signed, nil
}

// Observe delivers live changes and returns which of them were stored.
func (client *Client) Observe(
	ctx context.Context,
	batch protocol.ObservationBatch,
) (protocol.ObservationReceipt, error) {
	var receipt protocol.ObservationReceipt

	_, err := client.exchange(ctx, patience, protocol.PathObservations, batch, &receipt)

	return receipt, err
}
