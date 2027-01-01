package agent

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	detection "github.com/vontask/runtime/internal/sensitive"
)

const nested = `name: lobby
port: 1
database:
  host: localhost
  password: ordinary
`

// spot is where the credential of nested stands.
var spot = []string{"database", "password"}

// absent searches everything that a value must never reach: requests, evidence, log, and the agent's own records.
func (r *rig) absent(values ...string) {
	r.t.Helper()
	r.pass(20 * time.Second)
	sources := map[string][]byte{"log": []byte(r.logs.String())}
	r.plane.with(func() { sources["observations"] = slices.Clone(r.plane.bodies) })
	for _, pattern := range []string{"*", filepath.Join("instances", "i1", loopDirectory, "*")} {
		names, _ := filepath.Glob(filepath.Join(r.directory, pattern))
		for _, name := range names {
			if content, err := os.ReadFile(name); err == nil {
				sources[filepath.Base(name)] = content
			}
		}
	}
	if len(sources["observations"]) == 0 || len(sources["seal.json"]) == 0 || len(sources) < 7 {
		r.t.Fatalf("only %d sources were searched", len(sources))
	}
	for name, content := range sources {
		for _, value := range values {
			// The agent keeps the true digest beside the file itself. It must not leave the machine.
			own := name != "observations" && name != "log" && len(value) == 64
			if !own && strings.Contains(string(content), value) {
				r.t.Errorf("%s holds %q", name, value)
			}
		}
	}
	r.sound()
}

func (r *rig) nested(mandate protocol.Mandate, change func(*release.File)) func() {
	r.t.Helper()
	r.issue(1, mandate)
	stop := r.start()
	source := r.release("r1", "one", nested)
	r.alter(source, change)
	succeed(r.t, r.deploy("o1", source))
	r.inUse(1)

	return stop
}

// RC-SEN-01, RC-SEN-02: only the credential is replaced, and other operations of the same file continue.
func TestCredentialsAreReplaced(t *testing.T) {
	hook := "https://discord.com/api/webhooks/1234/abcdefghijklmnopqrstuvwxyz"
	for name, item := range map[string]struct {
		before, after, value string
		key                  []string
	}{
		"nested password": {"password: ordinary", "password: Xk29vbQq7", "Xk29vbQq7", spot},
		"weak password":   {"password: ordinary", "password: minecraft", "minecraft", spot},
		"webhook":         {"host: localhost", "host: " + hook, "abcdefghijklmnopqrstuvwxyz", []string{"database", "host"}},
		"misleading name": {"name: lobby", "name: ghp_abcdefghijklmnopqrstuvwxyz0123456789", "ghp_", []string{"name"}},
	} {
		for _, template := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				stop := r.nested(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)), func(file *release.File) { file.Template = template })
				content := strings.Replace(strings.Replace(nested, item.before, item.after, 1), "port: 1", "port: 7", 1) + "tokenizer: standard\nmotd: \"${user}\"\n"
				r.edit("app.yml", content)
				change := r.change("app.yml", anything)
				reference := detection.VariableName("app.yml", item.key)
				escaped := strings.Contains(string(change.Patch), `$${user}`)
				if change.Form != protocol.FormPatch || !change.Template || !escaped || !strings.Contains(string(change.Patch), "${"+reference+"}") {
					t.Fatalf("change = %+v, patch = %s", change, change.Patch)
				}
				if len(change.Findings) != 1 || change.Findings[0].Reference != reference || !slices.Equal(change.Findings[0].Key, item.key) || len(change.Withheld) != 0 {
					t.Fatalf("findings = %+v, withheld = %+v", change.Findings, change.Withheld)
				}
				if !strings.Contains(string(change.Patch), "tokenizer") || !strings.Contains(string(change.Patch), "7") {
					t.Fatalf("patch = %s", change.Patch)
				}
				raw := release.HashContent([]byte(content))
				if change.Digest == raw || len(change.Digest) != 64 {
					t.Fatalf("digest = %s", change.Digest)
				}

				// The same content keeps its digest after a restart, so a ruling still matches it.
				stop()
				ruling := ruled(rule(protocol.LoopObserve, protocol.DriftTolerate))
				ruling.Rulings = []protocol.Ruling{{ChangeID: "c1", Path: "app.yml", Digest: change.Digest, Action: protocol.DriftRestore}}
				r.issue(2, ruling)
				r.start()
				r.until("the ruling restores", func() bool { return r.live("i1", "app.yml") == nested })
				r.absent(item.value, raw)
			})
		}
	}
}

func TestExceptionKeepsValueOrdinary(t *testing.T) {
	r := newRig(t)
	mandate := ruled(rule(protocol.LoopObserve, protocol.DriftTolerate))
	mandate.Detection = []protocol.DetectionRule{{Pattern: "app.yml", Key: spot, Ordinary: true}}
	r.nested(mandate, func(*release.File) {})
	r.edit("app.yml", strings.Replace(nested, "ordinary", "minecraft", 1))
	change := r.change("app.yml", anything)
	if len(change.Findings) != 0 || !strings.Contains(string(change.Patch), "minecraft") {
		t.Fatalf("change = %+v, patch = %s", change, change.Patch)
	}
	// Without the exception the same file is captured again, and protected.
	r.issue(2, ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)))
	r.change("app.yml", func(change protocol.Change) bool {
		return len(change.Findings) == 1 && !strings.Contains(string(change.Patch), "minecraft")
	})
}

// What has no reference of its own stays on the machine.
func TestInseparableCredentialIsWithheld(t *testing.T) {
	key := "-----BEGIN PRIVATE KEY-----\nMIIabcdef\n-----END PRIVATE KEY-----\n"
	for _, path := range []string{".env", "server.pem"} {
		t.Run(path, func(t *testing.T) {
			r := newRig(t)
			r.nested(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)), func(file *release.File) { file.Path = path })
			r.edit(path, "some text\n"+key)
			change := r.change(path, anything)
			if change.Form != protocol.FormWithheld || len(change.Content) != 0 || !slices.ContainsFunc(change.Withheld, func(item protocol.Withholding) bool { return item.Reason == reasonCredential }) {
				t.Fatalf("change = %+v", change)
			}
			r.absent("MIIabcdef", release.HashContent([]byte("some text\n"+key)))
		})
	}
}

// Whole text keeps everything but the value, also where policy asks for whole files.
func TestTextIsMasked(t *testing.T) {
	r := newRig(t)
	policy := rule(protocol.LoopObserve, protocol.DriftTolerate)
	policy.Replace = true
	r.nested(ruled(policy), func(*release.File) {})
	r.edit("app.yml", strings.Replace(nested, "ordinary", "minecraft", 1))
	change := r.change("app.yml", anything)
	want := strings.Replace(nested, "ordinary", "${"+detection.VariableName("app.yml", spot)+"}", 1)
	if change.Form != protocol.FormContent || string(change.Content) != want || !change.Template || len(change.Findings) != 1 {
		t.Fatalf("change = %+v, content = %s", change, change.Content)
	}
	r.absent("minecraft")
}

func (r *rig) deliveries() []protocol.SecretDelivery {
	var found []protocol.SecretDelivery
	r.plane.with(func() { found = slices.Clone(r.plane.delivered) })

	return found
}

// A credential leaves the machine only on request, by permission, and while the file is the one that was reported.
func TestWantedSecretIsDelivered(t *testing.T) {
	r := newRig(t)
	allowed := rule(protocol.LoopObserve, protocol.DriftTolerate)
	allowed.Credentials = true
	stop := r.nested(ruled(allowed), func(*release.File) {})
	first := strings.Replace(nested, "ordinary", "minecraft", 1)
	r.edit("app.yml", first)
	change := r.change("app.yml", anything)
	wanted := protocol.WantedSecret{Request: "q1", Path: "app.yml", Digest: change.Digest, Reference: change.Findings[0].Reference}
	version := int64(1)
	ask := func(policy protocol.LoopRule, wanted ...protocol.WantedSecret) {
		version++
		mandate := ruled(policy)
		mandate.Secrets = wanted
		r.issue(version, mandate)
		r.inUse(version)
		r.pass(90 * time.Second)
	}
	refused := func(why string) {
		t.Helper()
		if got := r.deliveries(); len(got) != 0 {
			t.Fatalf("%s: a credential was delivered", why)
		}
	}

	denied := allowed
	denied.Credentials = false
	ask(denied, wanted)
	refused("without permission")

	unkeyed, unknown, whole := wanted, wanted, wanted
	unkeyed.Digest, unknown.Reference, whole.Reference = release.HashContent([]byte(first)), "app.name", ""
	ask(allowed, unkeyed, unknown, whole)
	refused("another digest, finding, or extent")

	r.edit("app.yml", strings.Replace(nested, "ordinary", "terraria", 1))
	ask(allowed, wanted)
	refused("after the file changed")

	// Stale policy does not entitle anybody.
	r.edit("app.yml", first)
	r.plane.with(func() { r.plane.vault = http.StatusServiceUnavailable })
	ask(allowed, wanted)
	r.until("the vault is asked again", func() bool { return len(r.deliveries()) >= 2 })
	stop()
	r.plane.with(func() { r.plane.vault, r.plane.delivered = 0, nil })
	r.start()
	r.until("the credential arrives", func() bool { return len(r.deliveries()) == 1 })
	r.pass(3 * time.Minute)
	got := r.deliveries()
	if len(got) != 1 || string(got[0].Value) != "minecraft" || got[0].Request != "q1" || got[0].InstanceID != "i1" || got[0].Placement != 1 {
		t.Fatalf("deliveries = %d", len(got))
	}
	r.absent("minecraft", "terraria", release.HashContent([]byte(first)))
}

// A person may ask for one credential where policy protects all of them. Nothing else about the request gets easier.
func TestDecidedSecretNeedsNoPermission(t *testing.T) {
	r := newRig(t)
	r.nested(ruled(rule(protocol.LoopObserve, protocol.DriftTolerate)), func(*release.File) {})
	r.edit("app.yml", strings.Replace(nested, "ordinary", "minecraft", 1))
	change := r.change("app.yml", anything)
	wanted := protocol.WantedSecret{
		Request: "q1", Path: "app.yml", Digest: change.Digest, Reference: change.Findings[0].Reference, Decided: true,
	}
	outdated := wanted
	outdated.Request, outdated.Digest = "q2", "other"
	mandate := ruled(rule(protocol.LoopObserve, protocol.DriftTolerate))
	mandate.Secrets = []protocol.WantedSecret{outdated, wanted}
	r.issue(2, mandate)
	r.until("the credential arrives", func() bool { return len(r.deliveries()) > 0 })
	r.pass(3 * time.Minute)
	if got := r.deliveries(); len(got) != 1 || got[0].Request != "q1" || string(got[0].Value) != "minecraft" {
		t.Fatalf("deliveries = %d", len(got))
	}
	r.absent("minecraft")
}

// A request does not outlive the freshness of the policy that carries it.
func TestStaleRequestIsRefused(t *testing.T) {
	r := newRig(t)
	allowed := rule(protocol.LoopObserve, protocol.DriftTolerate)
	allowed.Credentials = true
	mandate := ruled(allowed)
	mandate.FreshSeconds = 600
	r.nested(mandate, func(*release.File) {})
	r.edit("app.yml", strings.Replace(nested, "ordinary", "minecraft", 1))
	change := r.change("app.yml", anything)
	r.plane.with(func() { r.plane.vault = http.StatusServiceUnavailable })
	mandate.Secrets = []protocol.WantedSecret{{Request: "q1", Path: "app.yml", Digest: change.Digest, Reference: change.Findings[0].Reference}}
	r.issue(2, mandate)
	r.until("the vault is asked", func() bool { return len(r.deliveries()) > 0 })
	r.plane.with(func() { r.plane.bundle, r.plane.announced = nil, 0 })
	r.pass(12 * time.Minute)
	r.plane.with(func() { r.plane.vault, r.plane.delivered = 0, nil })
	r.pass(3 * time.Minute)
	if got := r.deliveries(); len(got) != 0 {
		t.Fatal("a stale policy delivered a credential")
	}
}
