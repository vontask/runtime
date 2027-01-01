//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	// renderedSecret reaches a live file through a reference, and typedSecret is written into one by hand.
	renderedSecret = "e2e-rendered-secret-value-3f70"
	typedSecret    = "e2e-typed-secret-value-c8d2"
)

// TestLoopAgents runs Loop with the server and three agents. Each scenario has an application of its own.
func TestLoopAgents(t *testing.T) {
	parallel(t)

	shared := newFleet(t, 3)

	t.Run("scenarios", func(t *testing.T) {
		for name, scenario := range map[string]func(*testing.T, *fleet){
			"instances": editInstances, "patches": editPatches, "proposals": reviewProposals,
			"authoritative": enforceRelease, "live": followEdits, "loss": loseFiles,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				scenario(t, shared.with(t))
			})
		}
	})

	// This one stops the server and the agents, so it runs alone.
	t.Run("interruption", func(t *testing.T) { interruptLoop(t, shared.with(t)) })

	shared.examine(map[string]string{"rendered secret": renderedSecret, "typed secret": typedSecret})
}

// editInstances changes one file on several instances: alike, in different keys, and in the same key.
func editInstances(t *testing.T, fleet *fleet) {
	app := fleet.open("relay", map[string]string{settingsFile: inheritedSettings}, nil)

	app.place("files", 3)
	app.govern(object{"mode": "direct"})

	start := app.head()
	agreed := replace(inheritedSettings, "motd: hello", "motd: agreed")
	motd, players, memory := set("motd", `"agreed"`), set("limits.players", "30"), set("limits.memory", "640")

	for index := range app.instances {
		app.write(index, settingsFile, agreed)
	}

	published := map[int]bool{}

	for index := range app.instances {
		published[app.reaches(index, settingsFile, "published", "").number("revision")] = true
	}

	if len(published) != 1 {
		t.Errorf("the same edit was published as revisions %v", published)
	}

	app.wrote(start, patched(motd))
	app.roll()

	// Both edits are open before policy lets Loop publish them.
	app.govern(object{"mode": "observe"})
	app.write(0, settingsFile, replace(agreed, "players: 20", "players: 30"))
	app.write(1, settingsFile, replace(agreed, "memory: 512", "memory: 640"))
	app.reaches(0, settingsFile, "observed", "")
	app.reaches(1, settingsFile, "observed", "")
	app.govern(object{"mode": "direct"})

	first := app.reaches(0, settingsFile, "conflict", "instances_diverge")
	second := app.reaches(1, settingsFile, "conflict", "instances_diverge")

	for _, verdict := range app.decide("publish", first, second) {
		if verdict["accepted"] != false || verdict.text("code") != "instances_diverge" {
			t.Errorf("publishing both sides was answered with %v", verdict)
		}
	}

	app.wrote(start, patched(motd))

	// Once a person has chosen one, the other is compared with the source alone, which changed a different key.
	app.accept("publish", first)
	app.reaches(1, settingsFile, "published", "")
	app.wrote(start, patched(motd), patched(motd, players), patched(motd, players, memory))
	app.roll()

	combined := replace(agreed, "players: 20", "players: 30", "memory: 512", "memory: 640")

	app.holds(settingsFile, combined)

	start = app.head()

	app.govern(object{"mode": "observe"})
	app.write(0, settingsFile, replace(combined, "motd: agreed", "motd: losing-side"))
	app.write(1, settingsFile, replace(combined, "motd: agreed", "motd: chosen"))
	app.reaches(0, settingsFile, "observed", "")
	app.reaches(1, settingsFile, "observed", "")
	app.govern(object{"mode": "direct"})
	app.reaches(0, settingsFile, "conflict", "instances_diverge")
	app.accept("publish", app.reaches(1, settingsFile, "conflict", "instances_diverge"))

	losing := app.reaches(0, settingsFile, "conflict", "source_changed")

	app.disputes(losing, "motd")
	app.accept("restore", losing)
	app.becomes(0, settingsFile, combined)
	app.decided(0, settingsFile, losing.text("digest"), "restored", "")
	app.wrote(start, patched(set("motd", `"chosen"`), players, memory))
	app.roll()
	app.holds(settingsFile, replace(combined, "motd: agreed", "motd: chosen"))

	for _, change := range app.changes() {
		if !slices.Contains([]string{"published", "restored", "superseded"}, change.text("state")) {
			t.Errorf("a change is still open: %v", change)
		}
	}
}

// editPatches keeps the inheritance of an application intact while its group changes as well.
func editPatches(_ *testing.T, fleet *fleet) {
	app := fleet.open("market", map[string]string{settingsFile: inheritedSettings}, nil)
	players, open := set("limits.players", "50"), set("motd", `"open"`)

	app.must(`{"operations":[{"op":"set","path":["limits","players"],"value":50}]}`,
		"apply", app.path, settingsFile, "--kind", "patch", "-f", "-", "--env", environment)
	app.place("files", 1)
	app.govern(object{"mode": "direct"})

	start := app.head()
	present := replace(inheritedSettings, "players: 20", "players: 50")

	// The group changes another key after the release that the edit is compared with.
	app.must(replace(inheritedSettings, "memory: 512", "memory: 1024"), "apply", "market", settingsFile, "-f", "-")
	app.write(0, settingsFile, replace(present, "motd: hello", "motd: open"))
	app.reaches(0, settingsFile, "published", "")
	app.wrote(start, patched(players, open))
	app.roll()

	present = replace(present, "memory: 512", "memory: 1024")

	app.holds(settingsFile, replace(present, "motd: hello", "motd: open"))

	// A key that returns to its inherited value loses its operation, and the last one takes the entry with it.
	app.write(0, settingsFile, present)
	app.reaches(0, settingsFile, "published", "")

	present = replace(present, "players: 50", "players: 20")

	app.write(0, settingsFile, present)
	app.reaches(0, settingsFile, "published", "")
	app.wrote(
		start, patched(players, open), patched(players), entry{path: settingsFile, kind: "patch", deleted: true},
	)
	app.roll()
	app.holds(settingsFile, present)

	start = app.head()

	app.must(
		replace(inheritedSettings, "memory: 512", "memory: 1024", "motd: hello", "motd: theirs"),
		"apply", "market", settingsFile, "-f", "-",
	)
	app.write(0, settingsFile, replace(present, "motd: hello", "motd: mine"))

	contested := app.reaches(0, settingsFile, "conflict", "source_changed")

	app.disputes(contested, "motd")
	app.wrote(start)
	app.accept("publish", contested)
	app.wrote(start, patched(set("motd", `"mine"`)))
	app.roll()
	app.holds(settingsFile, replace(present, "motd: hello", "motd: mine"))
}

// reviewProposals approves one proposal and rejects another, after which one file is restored and the other stays.
func reviewProposals(t *testing.T, fleet *fleet) {
	app := fleet.open("review", nil, map[string]string{"restored.yml": "level: 1\n", "kept.yml": "level: 1\n"})

	app.place("files", 1)
	app.govern(object{"mode": "proposal", "followUp": "restore"})
	app.post(http.StatusCreated, "/policies", object{
		"kind": "loop", "scopeId": app.application, "path": "kept.yml",
		"settings": synchronise(object{"mode": "proposal", "followUp": "escalate"}),
	})
	app.post(http.StatusCreated, "/policies", object{
		"kind": "publication", "scopeId": app.application, "settings": object{
			"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false,
		},
	})

	start := app.head()

	app.write(0, "restored.yml", "level: 2\n")

	proposal := "/proposals/" + app.reaches(0, "restored.yml", "proposed", "").text("proposalId")

	if status, _ := app.call(http.MethodPost, app.workspace+proposal+"/publish", object{}); status != 403 {
		t.Errorf("publishing without an approval returned %d", status)
	}

	app.wrote(start)

	readiness := app.get(app.workspace + proposal).object("readiness")

	app.post(http.StatusOK, proposal+"/approve", object{
		"content": readiness.text("content"), "impact": readiness.text("impact"),
	})
	app.post(http.StatusOK, proposal+"/publish", object{})
	app.reaches(0, "restored.yml", "published", "")
	app.wrote(start, entry{path: "restored.yml", kind: "patch", content: set("level", "2")})
	app.roll()

	start = app.head()

	app.write(0, "restored.yml", "level: 3\n")
	app.write(0, "kept.yml", "level: 3\n")

	refused := app.reaches(0, "restored.yml", "proposed", "")
	kept := app.reaches(0, "kept.yml", "proposed", "")

	if refused.text("proposalId") != kept.text("proposalId") {
		t.Errorf("one review has the proposals %s and %s", refused.text("proposalId"), kept.text("proposalId"))
	}

	app.post(http.StatusOK, "/proposals/"+kept.text("proposalId")+"/reject", object{"comment": "Not like this"})
	app.becomes(0, "restored.yml", "level: 2\n")
	app.decided(0, "restored.yml", refused.text("digest"), "restored", "")
	app.reaches(0, "kept.yml", "rejected", "proposal_rejected")
	app.becomes(0, "kept.yml", "level: 3\n")
	app.wrote(start)
}

// enforceRelease lets an agent return a file to its release, and finds what was there in a backup.
func enforceRelease(_ *testing.T, fleet *fleet) {
	app := fleet.open("depot", map[string]string{settingsFile: inheritedSettings}, nil)

	app.place("files", 1)
	app.govern(object{"mode": "authoritative"})

	start := app.head()
	edited := replace(inheritedSettings, "motd: hello", "motd: overruled")

	app.write(0, settingsFile, edited)
	app.becomes(0, settingsFile, inheritedSettings)
	app.backed(0, edited)
	app.decided(0, settingsFile, digest(edited), "restored", "")
	app.wrote(start)
}

// followEdits carries an edit of one running instance to the other one, and then an edit back.
func followEdits(t *testing.T, fleet *fleet) {
	app := fleet.open("plaza", map[string]string{settingsFile: inheritedSettings}, map[string]string{"index.txt": "one\n"})
	container := workload(0)

	delete(container, "environment")

	definition, err := json.Marshal(container)

	if err != nil {
		t.Fatal(err)
	}

	app.must(string(definition), "apply", app.path, "workload", "--kind", "workload", "-f", "-")
	app.place("docker", 2)
	app.govern(object{"mode": "direct", "apply": "live"})

	start := app.head()
	processes := app.processes()
	edited := replace(inheritedSettings, "motd: hello", "motd: everywhere")

	app.write(0, settingsFile, edited)
	app.reaches(0, settingsFile, "published", "")
	app.becomes(1, settingsFile, edited)

	// If the second instance answered what it received, its answer would come before the edit that follows.
	app.write(1, "index.txt", "two\n")
	app.reaches(1, "index.txt", "published", "")
	app.becomes(0, "index.txt", "two\n")

	app.wait("the newest revision to be in place", func() (bool, error) {
		target := app.get(
			app.workspace + "/applications/" + app.application + "/targets/" + app.environment,
		)

		return target.object("live").text("state") == "current" && target.object("status").number("ready") == 2, nil
	})

	app.holds(settingsFile, edited)
	app.wrote(start, patched(set("motd", `"everywhere"`)), whole("index.txt", "two\n"))

	if changes := app.changes(); len(changes) != 2 {
		t.Errorf("two edits were recorded as %v", changes)
	}

	if after := app.processes(); !slices.Equal(after, processes) {
		t.Errorf("the processes were %q and are %q", processes, after)
	}

	live := 0

	for _, deployment := range app.must("", "deployment", "list").list("items") {
		if deployment.text("applicationId") == app.application && deployment["live"] == true {
			live++
		}
	}

	if live != 2 {
		t.Errorf("two edits led to %d live deployments", live)
	}
}

// loseFiles removes most files of one instance, which stops Loop for the application until a person lets it go on.
func loseFiles(t *testing.T, fleet *fleet) {
	files := map[string]string{}

	for index := range 8 {
		files[fmt.Sprintf("shelf-%d.txt", index)] = fmt.Sprintf("shelf %d\nempty\n", index)
	}

	app := fleet.open("stockroom", nil, files)

	app.place("files", 2)
	app.govern(object{"mode": "direct", "drift": "restore"})

	// The agent works with this policy once it has restored a file.
	app.write(0, "shelf-7.txt", "shelf 7\nin use\n")
	app.becomes(0, "shelf-7.txt", files["shelf-7.txt"])
	app.latest(map[string]string{"shelf-7.txt": "published"})
	app.roll()

	start := app.head()
	gone := slices.Sorted(maps.Keys(files))[:7]

	for _, path := range gone {
		if err := os.Remove(filepath.Join(app.home(0), "files", path)); err != nil {
			t.Fatal(err)
		}
	}

	suspension := func() document {
		found := app.get(app.workspace + "/loop/targets?suspended=true&scopeId=" + app.application).list("items")

		if len(found) == 0 {
			return nil
		}

		return found[0].object("suspension")
	}

	app.wait("the application to be suspended", func() (bool, error) { return suspension() != nil, nil })

	found := suspension()

	if found.text("code") != "loss" || found.text("instanceId") != app.instances[0] ||
		found.number("missing") != 7 || found.number("managed") != 8 {
		t.Errorf("the suspension is %v", found)
	}

	app.write(1, "shelf-7.txt", "shelf 7\nmoved\n")

	held := app.reaches(1, "shelf-7.txt", "held", "suspended")

	status, answer := app.call(http.MethodPost, app.workspace+"/loop/decisions", object{
		"changeIds": []string{held.text("id")}, "action": "publish", "reason": "Try it anyway",
	})

	if !strings.Contains(fmt.Sprint(answer), "loop_suspended") {
		t.Errorf("publishing during the suspension returned %d: %v", status, answer)
	}

	app.wrote(start)

	for _, path := range gone {
		if app.read(0, path) != "" {
			t.Errorf("%s was restored during the suspension", path)
		}
	}

	app.post(http.StatusOK, "/loop/releases", object{
		"targets": []object{{"applicationId": app.application, "environmentId": app.environment}},
		"once":    false, "reason": "The shelves were cleared by mistake",
	})

	for _, path := range gone {
		app.becomes(0, path, files[path])
	}

	app.decided(1, "shelf-7.txt", held.text("digest"), "published", "")
	app.wrote(start, whole("shelf-7.txt", "shelf 7\nmoved\n"))

	if suspension() != nil {
		t.Error("the application was suspended again")
	}
}

// interruptLoop loses the server before edits can reach it, and then the agents that recorded them.
func interruptLoop(t *testing.T, fleet *fleet) {
	edge := fleet.open("edge", nil, map[string]string{"login.yml": "user: quay\nretries: 3\nregion: north\n"})

	edge.must(renderedSecret+"\n", "secret", "create", "edge-token", "--scope", edge.path, "--env", environment)
	edge.must("", "draft", "create", "Edge token")
	edge.must("", "draft", "set", "variable", "Edge token", edge.path, "token", "--secret", "edge-token",
		"--env", environment)
	edge.must("endpoint: north\ntoken: ${token}\nretries: 3\n",
		"draft", "set", "file", "Edge token", edge.path, "service.yml", "-f", "-", "--template")
	edge.must("", "draft", "publish", "Edge token")
	edge.place("files", 1)
	edge.govern(object{"mode": "direct"})

	guard := fleet.open("guard", nil, map[string]string{"first.txt": "first\n", "second.txt": "second\n"})

	guard.place("files", 1)
	guard.govern(object{"mode": "authoritative"})

	// The agents work with both policies once they have answered an edit under each.
	edge.write(0, "service.yml", "endpoint: south\ntoken: "+renderedSecret+"\nretries: 3\n")
	guard.write(0, "first.txt", "before\n")
	guard.becomes(0, "first.txt", "first\n")
	guard.decided(0, "first.txt", digest("before\n"), "restored", "")
	edge.latest(map[string]string{"service.yml": "published"})

	start := edge.head()

	kill(edge.server)

	edge.write(0, "service.yml", "endpoint: west\ntoken: "+renderedSecret+"\nretries: 3\n")
	edge.write(0, "login.yml", "user: quay\nretries: 3\nregion: north\npassword: "+typedSecret+"\n")
	edge.wait("the agent to record both edits", func() (bool, error) {
		return edge.recorded(0, "west") && edge.recorded(0, "login.yml"), nil
	})

	for name, machine := range edge.machines {
		kill(machine)

		edge.join(name, "")
	}

	// The new processes have never spoken to the server. What their predecessors stored still tells them what to do.
	guard.write(0, "second.txt", "without a server\n")
	guard.becomes(0, "second.txt", "second\n")
	guard.backed(0, "without a server\n")

	edge.serve()
	edge.latest(map[string]string{"service.yml": "published", "login.yml": "held"})
	guard.latest(map[string]string{"first.txt": "restored", "second.txt": "restored"})

	edge.reasons("login.yml", "credential")
	edge.wrote(start, entry{path: "service.yml", kind: "patch", content: set("endpoint", `"west"`)})
	guard.wrote(start)

	if edits, restorations := len(edge.changes()), len(guard.changes()); edits != 3 || restorations != 2 {
		t.Errorf("three edits and two restorations were recorded as %d and %d changes", edits, restorations)
	}
}

// reasons requires the newest change of a file to be explained in a certain way.
func (outlet *outlet) reasons(path, reason string) {
	outlet.t.Helper()

	changes := outlet.changes()
	at := slices.IndexFunc(changes, func(change document) bool { return change.text("path") == path })

	if at < 0 || changes[at].text("reason") != reason {
		outlet.t.Errorf("the changes %v do not explain %s with %s", changes, path, reason)
	}
}

// latest waits until the newest changes of the application's files have these states.
func (outlet *outlet) latest(wanted map[string]string) {
	outlet.t.Helper()

	var states map[string]string

	err := eventually(outlet.ctx, patience, func() (bool, error) {
		states = map[string]string{}

		for _, change := range outlet.changes() {
			if _, known := states[change.text("path")]; !known {
				states[change.text("path")] = change.text("state")
			}
		}

		return maps.Equal(states, wanted), nil
	})

	if err != nil {
		outlet.t.Fatalf("the changes are %v, want %v: %v", states, wanted, err)
	}
}

// recorded reports whether the agent has stored a change whose content or path has the text.
func (outlet *outlet) recorded(index int, text string) bool {
	outlet.t.Helper()

	stored, err := filepath.Glob(filepath.Join(outlet.home(index), "loop", "*"))

	if err != nil {
		outlet.t.Fatal(err)
	}

	return slices.ContainsFunc(stored, func(path string) bool {
		// A file may be replaced between the listing and the reading.
		content, err := os.ReadFile(path)

		return err == nil && strings.Contains(string(content), text)
	})
}
