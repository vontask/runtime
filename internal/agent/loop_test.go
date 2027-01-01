package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	proof "github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const base = "name: lobby\nport: 1\nseen: 0\n"

func signer(t *testing.T, seed byte) *proof.Signer {
	t.Helper()
	made, err := proof.NewSigner(bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}

	return made
}

func encoded(key proof.Key) string { return base64.StdEncoding.EncodeToString(key.Bytes()) }

func sealed(signer *proof.Signer, bundle protocol.PolicyBundle, at time.Time) *protocol.SignedBundle {
	payload, _ := json.Marshal(bundle)

	return &protocol.SignedBundle{
		Payload:   payload,
		Statement: signer.Sign(proof.PurposePolicy, bundle.AgentID, proof.Link{Sequence: bundle.Version, Hash: sha256.Sum256(payload)}, at),
		Key:       encoded(signer.Key()),
	}
}

func (r *rig) bundle(version int64, mandates ...protocol.Mandate) protocol.PolicyBundle {
	for index := range mandates {
		if mandates[index].InstanceID == "" {
			mandates[index].InstanceID = "i1"
		}
		if mandates[index].Placement == 0 {
			mandates[index].Placement = 1
		}
		if mandates[index].FreshSeconds == 0 {
			mandates[index].FreshSeconds = 86400
		}
	}

	return protocol.PolicyBundle{Format: 1, AgentID: identity, WorkspaceID: "w1", Version: version, IssuedAt: r.clock.Now(), Mandates: mandates}
}

// issue publishes a bundle the way the control plane does.
func (r *rig) issue(version int64, mandates ...protocol.Mandate) {
	r.t.Helper()
	signed := sealed(signer(r.t, 1), r.bundle(version, mandates...), r.clock.Now())
	r.plane.with(func() { r.plane.bundle, r.plane.announced = signed, version })
}

// inUse waits until the agent has stored a version.
func (r *rig) inUse(version int64) {
	r.t.Helper()
	r.until(fmt.Sprintf("version %d is in use", version), func() bool {
		var kept reckoning

		return readRecord(filepath.Join(r.directory, "tenure.json"), &kept) == nil && kept.Version == version
	})
}

func rule(mode protocol.LoopMode, drift protocol.DriftAction) protocol.LoopRule {
	return protocol.LoopRule{PolicyID: "p1", PolicyVersion: 3, Mode: mode, Drift: drift, SettleSeconds: 10}
}

// alter changes the first file of a release and names its manifest anew.
func (r *rig) alter(source *protocol.Release, change func(*release.File)) {
	r.t.Helper()
	change(&source.Manifest.Files[0])
	if source.Manifest.Files[0].Asset {
		source.Manifest.Format = release.FormatAssets
	}
	_, digest, err := release.EncodeManifest(source.Manifest)
	if err != nil {
		r.t.Fatal(err)
	}
	source.Digest = digest
}

func ruled(rules ...protocol.LoopRule) protocol.Mandate { return protocol.Mandate{Rules: rules} }

func (r *rig) path(name string) string {
	return filepath.Join(r.directory, "instances", "i1", "files", name)
}

func (r *rig) edit(name, content string) {
	r.t.Helper()
	if err := os.WriteFile(r.path(name), []byte(content), 0o666); err != nil {
		r.t.Fatal(err)
	}
}

// observed passes every observation that the control plane was sent, oldest first.
func (r *rig) observed(visit func(protocol.ObservationBatch, protocol.Observation)) {
	r.plane.with(func() {
		for _, batch := range r.plane.observed {
			for _, item := range batch.Observations {
				visit(batch, item)
			}
		}
	})
}

func (r *rig) changes(name string) []protocol.Change {
	var found []protocol.Change
	r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) {
		for _, change := range item.Changes {
			if change.Path == name {
				found = append(found, change)
			}
		}
	})

	return found
}

// change waits until the newest change of a path matches.
func (r *rig) change(name string, condition func(protocol.Change) bool) protocol.Change {
	r.t.Helper()
	var match protocol.Change
	r.until("a matching change of "+name+" arrives", func() bool {
		found := r.changes(name)
		if len(found) == 0 || !condition(found[len(found)-1]) {
			return false
		}
		match = found[len(found)-1]

		return true
	})

	return match
}

func (r *rig) agreed(name string) func() bool {
	return func() bool {
		found := false
		r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) {
			found = found || slices.Contains(item.Settled, name)
		})

		return found
	}
}

func (r *rig) diagnosed(code string) func() bool {
	return func() bool {
		found := false
		r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) {
			found = found || slices.ContainsFunc(item.Diagnostics, func(entry protocol.Diagnostic) bool { return entry.Code == code })
		})

		return found
	}
}

func anything(protocol.Change) bool { return true }

func restored(change protocol.Change) bool { return change.Action == protocol.DriftRestore }

func holding(content string) func(protocol.Change) bool {
	return func(change protocol.Change) bool { return change.Digest == release.HashContent([]byte(content)) }
}

func (r *rig) tally(entry string) int { return count(r.trail(), entry) }

// begin deploys a release under a policy.
func (r *rig) begin(mandate protocol.Mandate) func() {
	r.t.Helper()
	r.issue(1, mandate)
	stop := r.start()
	succeed(r.t, r.deploy("o1", r.release("r1", "one", base)))
	r.inUse(1)

	return stop
}

// RC-LOOP-09: a tolerated edit is reported once it has settled, with only what changed, and the file stays as it is.
func TestLiveChangeIsObserved(t *testing.T) {
	for _, mode := range []protocol.LoopMode{protocol.LoopObserve, protocol.LoopDirect, protocol.LoopProposal} {
		t.Run(string(mode), func(t *testing.T) {
			r := newRig(t)
			r.begin(ruled(rule(mode, protocol.DriftTolerate)))
			r.pass(15 * time.Second)
			r.edit("app.yml", strings.Replace(base, "port: 1", "port: 2", 1))
			change := r.change("app.yml", anything)
			if change.Form != protocol.FormPatch || !strings.Contains(string(change.Patch), "port") || strings.Contains(string(change.Patch), "lobby") {
				t.Fatalf("change = %+v", change)
			}
			if change.Count != 1 || change.Origin.Kind != "unknown" || change.PolicyID != "p1" || change.PolicyVersion != 3 || change.Action != "" || change.Baseline != release.HashContent([]byte(base)) {
				t.Fatalf("change = %+v", change)
			}
			r.latest(func(report protocol.Report) bool {
				return slices.Equal(report.Instances[0].Drifted, []string{"app.yml"})
			})
			r.pass(2 * time.Minute)
			if len(r.changes("app.yml")) != 1 || !strings.Contains(r.live("i1", "app.yml"), "port: 2") {
				t.Fatalf("changes = %+v", r.changes("app.yml"))
			}
			r.edit("app.yml", base)
			r.until("the path agrees again", r.agreed("app.yml"))
			r.latest(func(report protocol.Report) bool { return len(report.Instances[0].Drifted) == 0 })
			r.sound()
		})
	}
}

// A file that keeps changing is not used, and several edits become one change.
func TestChangingFileIsNotCaptured(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	for index := range 8 {
		r.edit("app.yml", fmt.Sprintf("%sline: %d\n", base, index))
		r.pass(6 * time.Second)
	}
	if found := r.changes("app.yml"); len(found) != 0 {
		t.Fatalf("changes = %+v", found)
	}
	first := r.change("app.yml", anything)
	r.edit("app.yml", base+"line: 100\n")
	second := r.change("app.yml", holding(base+"line: 100\n"))
	if second.Count != 2 || !second.First.Equal(first.First) || !second.Latest.After(second.First) {
		t.Fatalf("second = %+v", second)
	}
}

// Without a policy that this agent understands, nothing is stored, sent, or written.
func TestDisabledLoopDoesNothing(t *testing.T) {
	for name, mandates := range map[string][]protocol.Mandate{
		"no mandate":      {},
		"disabled":        {ruled(rule(protocol.LoopDisabled, protocol.DriftRestore))},
		"other placement": {{Placement: 9, Rules: []protocol.LoopRule{rule(protocol.LoopAuthoritative, protocol.DriftRestore)}}},
		"unknown mode":    {ruled(rule("sideways", protocol.DriftRestore))},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.issue(1, mandates...)
			r.start()
			succeed(t, r.deploy("o1", r.release("r1", "one", base)))
			r.edit("app.yml", "port: 5\n")
			r.pass(2 * time.Minute)
			_, err := os.Stat(filepath.Join(r.directory, "instances", "i1", loopDirectory))
			r.plane.with(func() {
				if len(r.plane.observed) != 0 || !errors.Is(err, os.ErrNotExist) {
					t.Errorf("observed = %+v, err = %v", r.plane.observed, err)
				}
			})
			if r.live("i1", "app.yml") != "port: 5\n" {
				t.Error("the file was changed")
			}
		})
	}
}

// Reformatting and volatile keys are no change, and a volatile key that matches nothing is reported.
func TestMeaninglessChangesAreIgnored(t *testing.T) {
	r := newRig(t)
	policy := rule(protocol.LoopAuthoritative, protocol.DriftRestore)
	policy.Volatile = []protocol.Volatile{{Pattern: "*.yml", Key: []string{"seen"}}, {Pattern: "*.yml", Key: []string{"absent"}}}
	r.begin(ruled(policy))
	text := "name:   lobby\nport: 1   # default\nseen: 42\n"
	r.edit("app.yml", text)
	r.until("the unmatched key is reported", r.diagnosed(codeVolatile))
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != text || len(r.changes("app.yml")) != 0 {
		t.Fatalf("live = %q, changes = %+v", r.live("i1", "app.yml"), r.changes("app.yml"))
	}
}

// Authoritative policy restores with a backup and evidence of both steps.
func TestAuthoritativePolicyRestores(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopAuthoritative, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 7\n")
	change := r.change("app.yml", restored)
	if r.live("i1", "app.yml") != base || !holding("port: 7\n")(change) {
		t.Fatalf("live = %q, change = %+v", r.live("i1", "app.yml"), change)
	}
	backups, _ := filepath.Glob(filepath.Join(r.directory, "instances", "i1", "state", "backups", "*", "app.yml"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	r.until("the evidence arrives", r.recorded("drift.restored:ended"))
	r.plane.with(func() {
		for _, record := range r.plane.auditor.records {
			if record.Action == protocol.ActionRestore && (record.PolicyID != "p1" || record.PolicyVersion != 3 || !slices.Equal(record.Paths, []string{"app.yml"})) {
				t.Errorf("record = %+v", record)
			}
		}
	})
	r.latest(func(report protocol.Report) bool { return len(report.Instances[0].Drifted) == 0 })
	r.sound()
}

func TestMissingFileIsRestored(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftRestore)))
	r.edit("world.dat", "mine")
	if err := os.Remove(r.path("app.yml")); err != nil {
		t.Fatal(err)
	}
	change := r.change("app.yml", restored)
	if change.Form != protocol.FormMissing || change.Digest != "" || r.live("i1", "app.yml") != base {
		t.Fatalf("change = %+v", change)
	}
}

// Secret values stay on the machine, although the file is still restored.
func TestSecretIsWithheld(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftRestore)))
	r.edit("app.yml", base+"copy: hunter2\n")
	change := r.change("app.yml", restored)
	if change.Form != protocol.FormWithheld || len(change.Withheld) != 1 || !strings.HasPrefix(change.Withheld[0].Reason, "secret_") {
		t.Fatalf("change = %+v", change)
	}
	r.plane.with(func() {
		if content, _ := json.Marshal(r.plane.observed); strings.Contains(string(content), "hunter2") {
			t.Error("a secret left the machine")
		}
	})
	names, _ := filepath.Glob(filepath.Join(r.directory, "instances", "i1", loopDirectory, "*"))
	for _, name := range names {
		if content, _ := os.ReadFile(name); strings.Contains(string(content), "hunter2") {
			t.Errorf("%s holds a secret", name)
		}
	}
	r.sound()
}

// RC-GOV-06: a tolerance runs out offline, across a restart, and although the clock was moved back.
func TestToleranceEndsOffline(t *testing.T) {
	for _, follow := range []protocol.DriftAction{protocol.DriftRestore, protocol.DriftEscalate} {
		t.Run(string(follow), func(t *testing.T) {
			r := newRig(t)
			policy := rule(protocol.LoopObserve, protocol.DriftTolerate)
			policy.ToleranceSeconds, policy.FollowUp = 1800, follow
			stop := r.begin(ruled(policy))
			r.edit("app.yml", "port: 7\n")
			change := r.change("app.yml", anything)
			if change.Due == nil || change.Due.Sub(change.First) < 29*time.Minute || change.Due.Sub(change.First) > 31*time.Minute {
				t.Fatalf("change = %+v", change)
			}
			r.down(true)
			r.pass(10 * time.Minute)
			r.clock.adjust(-48 * time.Hour)
			r.pass(10 * time.Minute)
			if r.live("i1", "app.yml") != "port: 7\n" {
				t.Fatal("the tolerance ended early")
			}
			stop()
			r.start()
			r.pass(11 * time.Minute)
			if restored := r.live("i1", "app.yml") == base; restored != (follow == protocol.DriftRestore) {
				t.Fatalf("live = %q", r.live("i1", "app.yml"))
			}
			r.down(false)
			r.change("app.yml", func(change protocol.Change) bool { return change.Action == follow })
			if follow == protocol.DriftEscalate {
				r.until("the escalation is recorded", r.recorded("drift.escalated:observed"))
				r.pass(time.Minute)
				if r.tally("drift.escalated:observed") != 1 {
					t.Fatalf("trail = %v", r.trail())
				}
			}
			r.sound()
		})
	}
}

// Stale policy restores only what is mandatory, and all of it once the server confirms the policy again.
func TestStalePolicyRestoresOnlyWhatIsMandatory(t *testing.T) {
	r := newRig(t)
	firm, loose := rule(protocol.LoopAuthoritative, protocol.DriftRestore), rule(protocol.LoopObserve, protocol.DriftRestore)
	firm.Pattern, firm.Mandatory, firm.PolicyID = "firm.yml", true, "p2"
	mandate := ruled(firm, loose)
	mandate.FreshSeconds = 3600
	r.issue(1, mandate)
	stop := r.start()
	source := r.release("r1", "one", base)
	second := source.Manifest.Files[0]
	second.Path = "firm.yml"
	source.Manifest.Files = append(source.Manifest.Files, second)
	r.alter(source, func(*release.File) {})
	succeed(t, r.deploy("o1", source))
	r.inUse(1)
	r.down(true)
	r.pass(50 * time.Minute)
	stop()
	r.clock.adjust(-time.Hour)
	r.start()
	r.pass(25 * time.Minute)
	r.edit("app.yml", "port: 8\n")
	r.edit("firm.yml", "port: 9\n")
	r.until("the mandatory file is restored", func() bool { return r.live("i1", "firm.yml") == base })
	r.pass(2 * time.Minute)
	if r.live("i1", "app.yml") != "port: 8\n" {
		t.Fatal("a stale policy that is not mandatory restored a file")
	}
	r.down(false)
	r.until("the other file is restored", func() bool { return r.live("i1", "app.yml") == base })
	r.sound()
}

// RC-GOV-05: only a newer bundle that follows from the pinned key and names this agent replaces the held one.
func TestBundleIsRefused(t *testing.T) {
	r := newRig(t)
	r.plane.with(func() { r.plane.key = encoded(signer(t, 1).Key()) })
	observe := rule(protocol.LoopObserve, protocol.DriftTolerate)
	stop := r.begin(ruled(observe))
	r.issue(5, ruled(observe))
	r.inUse(5)
	hostile := ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore))
	foreign, workspace := r.bundle(6, hostile), r.bundle(6, hostile)
	foreign.AgentID, workspace.WorkspaceID = "somebody", "w2"
	tampered := sealed(signer(t, 1), r.bundle(6, hostile), r.clock.Now())
	tampered.Payload = bytes.Replace(tampered.Payload, []byte(`"settleSeconds":10`), []byte(`"settleSeconds":11`), 1)
	refusals := 0
	for _, item := range []struct {
		name, code string
		bundle     *protocol.SignedBundle
	}{
		{"tampered", codeSignature, tampered},
		{"another key", codeSignature, sealed(signer(t, 2), r.bundle(6, hostile), r.clock.Now())},
		{"another agent", codeSignature, sealed(signer(t, 1), foreign, r.clock.Now())},
		{"another workspace", codeAddressee, sealed(signer(t, 1), workspace, r.clock.Now())},
		{"older", codeOutdated, sealed(signer(t, 1), r.bundle(4, hostile), r.clock.Now())},
		{"rewritten", codeOutdated, sealed(signer(t, 1), r.bundle(5, hostile), r.clock.Now())},
	} {
		r.plane.with(func() { r.plane.bundle, r.plane.announced = item.bundle, 6 })
		refusals++
		r.until(item.name+" is refused", func() bool { return r.tally("policy.refused:observed") == refusals })
		r.plane.with(func() {
			records := slices.DeleteFunc(slices.Clone(r.plane.auditor.records), func(record protocol.Record) bool { return record.Action != protocol.ActionPolicy })
			if code := records[len(records)-1].Code; code != item.code {
				t.Errorf("%s: code = %s", item.name, code)
			}
		})
	}
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != "port: 7\n" || r.tally("policy.refused:observed") != refusals {
		t.Fatalf("live = %q, trail = %v", r.live("i1", "app.yml"), r.trail())
	}

	// A new key is accepted when the old one names it, and is pinned afterwards.
	next := sealed(signer(t, 2), r.bundle(7, hostile), r.clock.Now())
	next.Keys = []proof.Checkpoint{signer(t, 1).Name(proof.PurposeSucceed, signer(t, 2).Key(), r.clock.Now())}
	r.plane.with(func() { r.plane.bundle, r.plane.announced = next, 7 })
	r.inUse(7)
	r.until("the new policy restores", func() bool { return r.live("i1", "app.yml") == base })
	var stored credentials
	if err := readRecord(filepath.Join(r.directory, "identity.json"), &stored); err != nil || stored.Identity.Key != next.Key {
		t.Fatalf("stored = %+v, %v", stored.Identity, err)
	}

	// The stored bundle is verified again, and without it nothing is decided.
	stop()
	r.down(true)
	damaged := *next
	damaged.Payload = bytes.Replace(next.Payload, []byte("w1"), []byte("w3"), 1)
	if err := writeRecord(filepath.Join(r.directory, "policy.json"), damaged); err != nil {
		t.Fatal(err)
	}
	r.start()
	r.edit("app.yml", "port: 9\n")
	r.pass(2 * time.Minute)
	if r.live("i1", "app.yml") != "port: 9\n" {
		t.Fatal("an unverifiable bundle was applied")
	}
	r.down(false)
	r.until("the fetched bundle restores", func() bool { return r.live("i1", "app.yml") == base })
	r.sound()
}

// An agent that enrolled without a key pins that of its first bundle, once and also across a restart.
func TestFirstBundlePinsItsKey(t *testing.T) {
	r := newRig(t)
	stop := r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	hostile := ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore))
	for refusals := 1; refusals <= 2; refusals++ {
		other := sealed(signer(t, 2), r.bundle(int64(refusals)+1, hostile), r.clock.Now())
		r.plane.with(func() { r.plane.bundle, r.plane.announced = other, int64(refusals)+1 })
		r.until("the other key is refused", func() bool { return r.tally("policy.refused:observed") == refusals })
		stop()
		stop = r.start()
	}
	var stored credentials
	if err := readRecord(filepath.Join(r.directory, "identity.json"), &stored); err != nil || stored.Identity.Key != encoded(signer(t, 1).Key()) {
		t.Fatalf("stored = %+v, %v", stored.Identity, err)
	}
	fingerprint := release.HashContent(signer(t, 1).Key().Bytes())
	if count := strings.Count(r.logs.String(), fingerprint); count != 1 {
		t.Fatalf("the fingerprint was logged %d times", count)
	}

	// The server cannot tell which version is the newest. That confirms nothing, and takes nothing away.
	r.plane.with(func() { r.plane.bundle, r.plane.announced = nil, 0 })
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
}

// A ruling decides exactly one content, before the rule does.
func TestRulingDecidesOneContent(t *testing.T) {
	r := newRig(t)
	mandate := ruled(rule(protocol.LoopObserve, protocol.DriftRestore))
	mandate.Rulings = []protocol.Ruling{{ChangeID: "c1", Path: "app.yml", Digest: release.HashContent([]byte("port: 7\n")), Action: protocol.DriftTolerate}}
	r.begin(mandate)
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != "port: 7\n" {
		t.Fatal("a kept change was restored")
	}
	r.edit("app.yml", "port: 8\n")
	r.until("other content is restored", func() bool { return r.live("i1", "app.yml") == base })
	tolerant := ruled(rule(protocol.LoopObserve, protocol.DriftTolerate))
	tolerant.Rulings = []protocol.Ruling{{ChangeID: "c2", Path: "app.yml", Digest: release.HashContent([]byte("port: 9\n")), Action: protocol.DriftRestore}}
	r.issue(2, tolerant)
	r.inUse(2)
	r.edit("app.yml", "port: 9\n")
	r.until("the ruling restores", func() bool { return r.live("i1", "app.yml") == base })
	r.edit("app.yml", "port: 10\n")
	r.change("app.yml", holding("port: 10\n"))
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != "port: 10\n" {
		t.Fatal("a ruling was applied to other content")
	}
}

// RC-GRD-01: a suspended or wiped instance is reported and never restored.
func TestSuspensionAndWipePreventRestoration(t *testing.T) {
	r := newRig(t)
	firm := rule(protocol.LoopAuthoritative, protocol.DriftRestore)
	firm.Mandatory = true
	suspended := ruled(firm)
	suspended.Suspended = true
	r.begin(suspended)
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != "port: 7\n" {
		t.Fatal("a suspended instance was restored")
	}
	entries, err := os.ReadDir(r.path(""))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(r.path(entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
	r.issue(2, ruled(firm))
	r.until("the wipe is reported", func() bool {
		found := false
		r.observed(func(batch protocol.ObservationBatch, item protocol.Observation) {
			found = found || (batch.PolicyVersion == 2 && item.Unmarked && item.Missing == 1 && item.Managed == 1)
		})

		return found
	})
	r.pass(time.Minute)
	if _, err := os.Stat(r.path("app.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a directory without its marker was restored")
	}
}

// RC-GRD-01: the agent does not answer a large loss by itself, and restores the files once the server lets it.
func TestLargeLossAwaitsControlPlane(t *testing.T) {
	r := newRig(t)
	guarded := ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore))
	guarded.Loss = &protocol.LossLimit{Files: 1, Percent: 50}
	r.begin(guarded)
	if err := os.Remove(r.path("app.yml")); err != nil {
		t.Fatal(err)
	}
	r.until("the loss is reported", func() bool { return r.latestMissing() == 1 })
	r.pass(5 * time.Minute)
	if _, err := os.Stat(r.path("app.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the file was restored before the server had judged the loss")
	}
	r.issue(2, ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore)))
	r.until("the file is restored", func() bool { return r.live("i1", "app.yml") == base })
	r.until("the loss is over", func() bool { return r.latestMissing() == 0 })
}

// latestMissing returns how many files were missing in the last observation.
func (r *rig) latestMissing() int {
	missing := 0
	r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) { missing = item.Missing })

	return missing
}

// An application that rewrites a file is not fought, and that is visible.
func TestContestedFileIsRestoredLessOften(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore)))
	for limit := r.clock.Elapsed() + 20*time.Minute; r.clock.Elapsed() < limit; r.pass(5 * time.Second) {
		if r.live("i1", "app.yml") == base {
			r.edit("app.yml", "port: 7\n")
		}
	}
	r.until("the contest is reported", r.diagnosed(codeContested))
	if got := r.tally("drift.restored:announced"); got < 4 || got > 8 {
		t.Fatalf("restored %d times", got)
	}
}

// A restoration that was interrupted is repeated after a restart, and what was captured before is still delivered.
func TestRestartDuringRestoration(t *testing.T) {
	r := newRig(t)
	failing := make(chan struct{})
	r.fault = func(step string) error {
		select {
		case <-failing:
			return nil
		default:
		}
		if step == "files:rename:app.yml" && r.live("i1", "app.yml") != "" {
			return errors.New("interrupted")
		}

		return nil
	}
	stop := r.begin(ruled(rule(protocol.LoopAuthoritative, protocol.DriftRestore)))
	r.down(true)
	r.edit("app.yml", "port: 7\n")
	r.until("a restoration fails", func() bool { return strings.Contains(r.logs.String(), "Restoring live files failed") })
	stop()
	if r.live("i1", "app.yml") != "port: 7\n" {
		t.Fatal("the live file was damaged")
	}
	close(failing)
	stop = r.start()
	r.until("the file is restored", func() bool { return r.live("i1", "app.yml") == base })
	r.pass(20 * time.Second)
	stop()
	r.down(false)
	r.start()
	if change := r.change("app.yml", restored); !strings.Contains(string(change.Patch), "port") {
		t.Fatalf("change = %+v", change)
	}
	r.sound()
}

// The agent stopped after the file was in place and before it could note that.
func TestInterruptedRestorationIsRecognised(t *testing.T) {
	r := newRig(t)
	stop := r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	stop()
	name := filepath.Join(r.directory, "instances", "i1", loopDirectory, (&track{Change: protocol.Change{Path: "app.yml"}}).name())
	var stored track
	if err := readRecord(name, &stored); err != nil {
		t.Fatal(err)
	}
	stored.Attempted = true
	if err := writeRecord(name, stored); err != nil {
		t.Fatal(err)
	}
	r.edit("app.yml", base)
	r.start()
	r.change("app.yml", restored)
}

// RC-LOOP-11: damaged state is set aside, rebuilt, and reported.
func TestDamagedStateIsRebuilt(t *testing.T) {
	r := newRig(t)
	stop := r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	stop()
	name := filepath.Join(r.directory, "instances", "i1", loopDirectory, (&track{Change: protocol.Change{Path: "app.yml"}}).name())
	if err := os.WriteFile(name, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.plane.with(func() { r.plane.observed = nil })
	r.start()
	r.until("the damage is reported", r.diagnosed(codeState))
	r.change("app.yml", anything)
	r.until("the replacement is recorded", r.recorded("record.rebuilt:observed"))
	r.sound()
}

// What the server did not store is sent again, and nothing else is.
func TestUnacknowledgedChangesAreRepeated(t *testing.T) {
	r := newRig(t)
	r.plane.with(func() { r.plane.forgotten = []string{"app.yml"} })
	r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 7\n")
	r.until("the change is repeated", func() bool { return len(r.changes("app.yml")) >= 3 })
	r.plane.with(func() { r.plane.forgotten = nil })
	r.pass(6 * time.Minute)
	sent := len(r.changes("app.yml"))
	r.pass(6 * time.Minute)
	if got := len(r.changes("app.yml")); got != sent {
		t.Fatalf("a stored change was repeated: %d and %d", sent, got)
	}
}

// RC-LOOP-08: nothing is detected while an operation holds the instance. An edit that had not settled is captured
// before it is replaced and sent for its own release, and a deployment never settles a change.
func TestDeploymentKeepsEditsItReplaces(t *testing.T) {
	r := newRig(t)
	r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 7\n")
	r.change("app.yml", anything)
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onEffect = func(step string) {
			if step == "engine:stopped" {
				r.engine.with(func() { r.engine.onEffect = nil })
				reached <- struct{}{}
				<-proceed
			}
		}
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "port: 3\n")})
	r.until("the deployment holds the instance", arrived(reached))
	r.edit("app.yml", "port: 6\n")
	r.pass(time.Minute)
	if found := r.changes("app.yml"); len(found) != 1 {
		t.Fatalf("a change was detected during an operation: %+v", found)
	}
	close(proceed)
	succeed(t, r.result("o2"))
	if change := r.change("app.yml", holding("port: 6\n")); change.Count != 2 || change.Baseline != release.HashContent([]byte(base)) {
		t.Fatalf("change = %+v", change)
	}
	r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) {
		if len(item.Changes) > 0 && item.ReleaseID != "r1" {
			t.Errorf("release = %s", item.ReleaseID)
		}
	})
	r.pass(time.Minute)
	if found := r.changes("app.yml"); len(found) != 2 || r.agreed("app.yml")() || r.live("i1", "app.yml") != "port: 3\n" {
		t.Fatalf("changes = %+v", found)
	}
	r.edit("app.yml", "port: 4\n")
	if change := r.change("app.yml", holding("port: 4\n")); change.Count != 1 || change.Baseline != release.HashContent([]byte("port: 3\n")) {
		t.Fatalf("change = %+v", change)
	}

	// Deploying the same release again replaces the edit as well.
	succeed(t, r.deploy("o3", r.release("r2", "two", "port: 3\n")))
	r.until("the edit is replaced", func() bool { return r.live("i1", "app.yml") == "port: 3\n" })
	r.pass(time.Minute)
	if r.agreed("app.yml")() {
		t.Fatal("a deployment settled a change")
	}
	r.edit("app.yml", "port: 5\n")
	r.change("app.yml", holding("port: 5\n"))
	r.edit("app.yml", "port: 3\n")
	r.until("a person settles the change", r.agreed("app.yml"))
}

// What an operation replaced is still delivered after a restart, beside a newer edit of the same file.
func TestReplacedEditOutlivesRestart(t *testing.T) {
	r := newRig(t)
	r.plane.with(func() { r.plane.forgotten = []string{"app.yml"} })
	stop := r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("app.yml", "port: 6\n")
	succeed(t, r.deploy("o2", r.release("r2", "two", "port: 3\n")))
	r.edit("app.yml", "port: 4\n")
	r.change("app.yml", holding("port: 4\n"))
	stop()
	r.plane.with(func() { r.plane.forgotten, r.plane.observed = nil, nil })
	r.start()
	seen := map[string]string{}
	r.until("both edits arrive", func() bool {
		r.observed(func(_ protocol.ObservationBatch, item protocol.Observation) {
			for _, change := range item.Changes {
				seen[item.ReleaseID] = change.Digest
			}
		})

		return len(seen) == 2
	})
	if seen["r1"] != release.HashContent([]byte("port: 6\n")) || seen["r2"] != release.HashContent([]byte("port: 4\n")) {
		t.Fatalf("seen = %v", seen)
	}
	r.sound()
}

// Replacing a file often deletes it first, so it is missing only after a minute, which a restart does not extend.
func TestFileIsMissingAfterMinute(t *testing.T) {
	r := newRig(t)
	stop := r.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.edit("world.dat", "mine")
	remove := func() {
		if err := os.Remove(r.path("app.yml")); err != nil {
			t.Fatal(err)
		}
	}
	remove()
	r.pass(40 * time.Second)
	r.edit("app.yml", "port: 7\n")
	if change := r.change("app.yml", anything); change.Form == protocol.FormMissing || change.Count != 1 {
		t.Fatalf("change = %+v", change)
	}
	remove()
	r.pass(40 * time.Second)
	if found := r.changes("app.yml"); len(found) != 1 {
		t.Fatalf("changes = %+v", found)
	}
	stop()
	r.start()
	before := r.clock.Elapsed()
	r.change("app.yml", func(change protocol.Change) bool { return change.Form == protocol.FormMissing })
	if waited := r.clock.Elapsed() - before; waited > 45*time.Second {
		t.Fatalf("the restart extended the wait to %v", waited)
	}
}

// Assets are compared only where a rule includes them, and only their digest and size are sent.
func TestAssetsNeedTheirRule(t *testing.T) {
	r := newRig(t)
	r.issue(1, ruled(rule(protocol.LoopObserve, protocol.DriftRestore)))
	r.start()
	source := r.release("r1", "one", "PK\x00one")
	r.alter(source, func(file *release.File) { file.Asset, file.Template = true, false })
	succeed(t, r.deploy("o1", source))
	r.inUse(1)
	r.edit("app.yml", "PK\x00two")
	r.pass(time.Minute)
	if len(r.changes("app.yml")) != 0 || r.live("i1", "app.yml") != "PK\x00two" {
		t.Fatal("an asset was compared without a rule")
	}
	policy := rule(protocol.LoopObserve, protocol.DriftTolerate)
	policy.Assets = true
	r.issue(2, ruled(policy))
	change := r.change("app.yml", anything)
	if change.Form != protocol.FormAsset || change.Size != 6 || !holding("PK\x00two")(change) || len(change.Content)+len(change.Patch) != 0 {
		t.Fatalf("change = %+v", change)
	}
}

// An asset that somebody installed in another version under a new name is one change, which restoring would undo by half.
// Anything that could be a coincidence is not taken for one.
func TestReplacedAssetNamesItsSuccessor(t *testing.T) {
	r := newRig(t)
	policy := rule(protocol.LoopDirect, protocol.DriftRestore)
	policy.Assets = true
	r.issue(1, ruled(policy))
	r.start()
	source := r.release("r1", "one", "PK\x00one")
	r.alter(source, func(file *release.File) { file.Path, file.Asset, file.Template = "tool-1.0.jar", true, false })
	succeed(t, r.deploy("o1", source))
	r.inUse(1)
	r.edit("other-1.1.jar", "PK\x00other")
	r.edit("tool-1.1.jar", "PK\x00two")
	if err := os.Remove(r.path("tool-1.0.jar")); err != nil {
		t.Fatal(err)
	}
	want := protocol.Successor{Path: "tool-1.1.jar", Digest: release.HashContent([]byte("PK\x00two")), Size: 6}
	change := r.change("tool-1.0.jar", anything)
	if change.Form != protocol.FormMissing || change.Successor == nil {
		t.Fatalf("change = %+v", change)
	}
	// Windows has no executable bit to read.
	if want.Executable = change.Successor.Executable; *change.Successor != want {
		t.Fatalf("successor = %+v", change.Successor)
	}
	r.pass(time.Minute)
	if _, err := os.Stat(r.path("tool-1.0.jar")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old version came back beside the new one: %v", err)
	}
	r.edit("tool-1.1.jar", "PK\x00three")
	r.change("tool-1.0.jar", func(change protocol.Change) bool {
		return change.Successor != nil && change.Successor.Digest == release.HashContent([]byte("PK\x00three"))
	})
	r.edit("tool-1.2.jar", "PK\x00four")
	r.change("tool-1.0.jar", func(change protocol.Change) bool { return change.Successor == nil })
}

// A bundle asks for live files as soon as it is in use, also when the agent reads it from its disk after a restart. One
// that does not verify asks for nothing.
func TestBundleAsksForUploads(t *testing.T) {
	r := newRig(t)
	first := protocol.WantedFile{Path: "plugins/one.jar", Digest: release.HashContent([]byte("one")), Size: 3}
	forged := protocol.WantedFile{Path: "plugins/two.jar", Digest: release.HashContent([]byte("two")), Size: 3}
	asking := func(file protocol.WantedFile) protocol.Mandate {
		policy := rule(protocol.LoopObserve, protocol.DriftTolerate)
		policy.Assets = true

		return protocol.Mandate{Rules: []protocol.LoopRule{policy}, Uploads: []protocol.WantedFile{file}}
	}
	offers := func() []protocol.UploadOffer {
		var found []protocol.UploadOffer
		r.plane.with(func() { found = slices.Clone(r.plane.offers) })

		return found
	}
	want := protocol.UploadOffer{InstanceID: "i1", Placement: 1, WantedFile: first}
	stop := r.begin(asking(first))
	r.until("the file is offered", func() bool { return len(offers()) == 1 })
	other := sealed(signer(t, 2), r.bundle(2, asking(forged)), r.clock.Now())
	r.plane.with(func() { r.plane.bundle, r.plane.announced = other, 2 })
	r.until("the other bundle is refused", func() bool { return r.tally("policy.refused:observed") > 0 })
	stop()
	r.plane.with(func() { r.plane.bundle, r.plane.announced = nil, 0 })
	r.start()
	r.until("the stored bundle asks again", func() bool { return len(offers()) > 1 })
	r.pass(time.Minute)
	if got := offers(); !slices.Equal(got, []protocol.UploadOffer{want, want}) {
		t.Fatalf("offers = %+v", got)
	}
}

// An edit through Runtime names its session. A later one by the application names nobody.
func TestSessionEditNamesItsAuthor(t *testing.T) {
	h := newHost(t)
	h.begin(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	h.connected()
	var session string
	owned := func(s *protocol.Session) { s.Managed, session = true, s.ID }
	if _, _, err := h.file(protocol.FileRequest{Action: protocol.FileWrite, Path: "app.yml", Replace: true}, "port: 7\n", owned); err != nil {
		t.Fatal(err)
	}
	if change := h.change("app.yml", anything); change.Origin.Kind != "session" || change.Origin.SessionID != session {
		t.Fatalf("origin = %+v", change.Origin)
	}
	h.edit("app.yml", "port: 8\n")
	if change := h.change("app.yml", holding("port: 8\n")); change.Origin.Kind != "unknown" || change.Origin.SessionID != "" {
		t.Fatalf("origin = %+v", change.Origin)
	}
}

func lapsing(action protocol.Response) protocol.Mandate {
	mandate := ruled(rule(protocol.LoopObserve, protocol.DriftTolerate))
	mandate.FreshSeconds, mandate.Noncompliance = 600, protocol.Noncompliance{AfterSeconds: 600, Action: action}

	return mandate
}

// RC-GOV-19: each response begins offline after its grace period, survives a restart, and ends without starting
// anything that was stopped.
func TestProlongedNoncompliance(t *testing.T) {
	for action, want := range map[protocol.Response][]string{
		protocol.ResponseContinue:   {"create one", "start one"},
		protocol.ResponseEscalate:   {"create one", "start one"},
		protocol.ResponseQuarantine: {"create one", "start one", "withdraw one", "publish one"},
		protocol.ResponseShutdown:   {"create one", "start one", "stop one"},
	} {
		t.Run(string(action), func(t *testing.T) {
			r := newRig(t)
			stop := r.begin(lapsing(action))
			r.down(true)
			r.pass(18 * time.Minute)
			if got := r.engine.history(); len(got) != 2 {
				t.Fatalf("history = %v", got)
			}
			stop()
			r.start()
			r.pass(4 * time.Minute)
			during := want
			if action == protocol.ResponseQuarantine {
				during = want[:3]
			}
			// Time can pass before the restarted agent has had its turn to act.
			r.until("the response takes effect", func() bool { return len(r.engine.history()) >= len(during) })
			if got := r.engine.history(); !slices.Equal(got, during) {
				t.Fatalf("history = %v", got)
			}
			r.pass(70 * time.Minute)
			r.down(false)
			if action == protocol.ResponseContinue {
				r.pass(time.Minute)
				if r.tally("instance.noncompliant:observed") != 0 {
					t.Fatal("a policy without a response raised one")
				}

				return
			}
			r.until("compliance returns", r.recorded("instance.compliant:observed"))
			r.pass(time.Minute)
			if got := r.engine.history(); !slices.Equal(got, want) || r.tally("instance.noncompliant:observed") != 2 {
				t.Fatalf("history = %v, trail = %v", got, r.trail())
			}
			if action == protocol.ResponseShutdown {
				r.latest(func(report protocol.Report) bool {
					return strings.Contains(report.Instances[0].Message, "Policy stopped")
				})
				r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStart})
				succeed(t, r.result("o2"))
				r.pass(time.Minute)
				if got := r.engine.history(); got[len(got)-1] != "start one" {
					t.Fatalf("history = %v", got)
				}
			}
			r.sound()
		})
	}
}

func TestQuarantineAcceptsOnlyRepair(t *testing.T) {
	r := newRig(t)
	r.begin(lapsing(protocol.ResponseQuarantine))
	// The bundle stops being confirmed although the server answers.
	r.plane.with(func() { r.plane.announced, r.plane.bundle = 0, nil })
	r.until("the ports are withdrawn", func() bool { return count(r.engine.history(), "withdraw one") == 1 })
	r.latest(func(report protocol.Report) bool {
		return !report.Instances[0].Ready && report.Instances[0].State == protocol.StateRunning && report.Instances[0].Message != ""
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRestart})
	if result := r.result("o2"); result.Code != codeQuarantined {
		t.Fatalf("result = %+v", result)
	}
	succeed(t, r.deploy("o3", r.release("r2", "two", "port: 3\n")))
	if got := r.engine.history(); got[len(got)-1] != "withdraw two" {
		t.Fatalf("history = %v", got)
	}
}

// Policy also covers a journal that cannot keep evidence. An instance that the server had stopped is left alone.
func TestUnwritableJournalIsNoncompliant(t *testing.T) {
	r := newRig(t)
	broken := make(chan struct{})
	r.fault = func(step string) error {
		select {
		case <-broken:
			if strings.HasPrefix(step, "journal:") {
				return errors.New("disk failure")
			}
		default:
		}

		return nil
	}
	other := lapsing(protocol.ResponseShutdown)
	other.InstanceID = "i2"
	r.issue(1, lapsing(protocol.ResponseShutdown), other)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", base)))
	r.push(protocol.Operation{ID: "o2", InstanceID: "i2", Kind: protocol.KindDeploy, Release: r.release("r1", "two", base)})
	succeed(t, r.result("o2"))
	close(broken)
	// The next record shows that the journal cannot be written.
	r.edit("app.yml", "port: 7\n")
	r.until("the application is stopped", func() bool { return count(r.engine.history(), "stop one") == 1 })
	r.pass(time.Minute)
	if got := r.engine.history(); slices.Contains(got, "stop two") || slices.Contains(got, "start two") {
		t.Fatalf("history = %v", got)
	}
}

func TestFirstRuleDecides(t *testing.T) {
	r := newRig(t)
	off := rule(protocol.LoopDisabled, "")
	off.Pattern = "app.yml"
	r.begin(ruled(off, rule(protocol.LoopAuthoritative, protocol.DriftRestore)))
	r.edit("app.yml", "port: 7\n")
	r.pass(time.Minute)
	if r.live("i1", "app.yml") != "port: 7\n" || len(r.changes("app.yml")) != 0 {
		t.Fatal("a disabled path was acted on")
	}
}

// A reading includes the time between two runs and never runs backwards.
func TestTenureNeverShrinks(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	path := filepath.Join(t.TempDir(), "tenure.json")
	first := openTenure(path, clock)
	clock.advance(time.Hour)
	if err := first.confirm(first.read()); err != nil {
		t.Fatal(err)
	}
	clock.adjust(-24 * time.Hour)
	clock.advance(time.Hour)
	if err := first.keep(); err != nil {
		t.Fatal(err)
	}
	before := first.read()
	clock.adjust(30 * time.Minute)
	second := openTenure(path, clock)
	if err := second.load(); err != nil {
		t.Fatal(err)
	}
	if got := second.read(); got-before != 30*time.Minute || before < 2*time.Hour {
		t.Fatalf("before = %v, after = %v", before, got)
	}
	clock.adjust(-time.Hour)
	third := openTenure(path, clock)
	if err := third.load(); err != nil || third.read() < before {
		t.Fatalf("a restart with an earlier clock lost time: %v, %v", third.read(), err)
	}
}
