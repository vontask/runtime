package loop_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// A live edit of one key leaves every other one inherited, so later changes above the application still arrive.
func TestEditKeepsInheritance(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	change := f.edit(t, 0, "config.yml", replace(inherited, "id: b\n    port: 2", "id: b\n    port: 9", "motd: hi", "motd: live"))
	published := f.reach(t, change.ID, generated.LoopPublished, "")

	if published.Revision == nil || published.DraftID == nil {
		t.Fatalf("published %+v", published)
	}

	want := `{"operations":[{"op":"set","path":["motd"],"value":"live"},` +
		`{"op":"set","path":["servers",{"match":{"id":"b"}},"port"],"value":9}]}`

	if entry := f.entry(t, "config.yml", &f.preview); entry != want {
		t.Fatalf("entry %s", entry)
	}

	f.publish(t, f.root, file(f.base, "config.yml", replace(
		inherited, "port: 1\nlimits", "port: 25\nlimits", "id: a\n    port: 1", "id: a\n    port: 7", "cpu: 1", "cpu: 1\n  disk: 3",
	)))

	wanted := replace(inherited, "port: 1\nlimits", "port: 25\nlimits", "id: a\n    port: 1", "id: a\n    port: 7",
		"cpu: 1", "cpu: 1\n  disk: 3", "id: b\n    port: 2", "id: b\n    port: 9", "motd: hi", "motd: live")

	if files := f.build(t); files["config.yml"] != wanted {
		t.Errorf("resolved %s", files["config.yml"])
	}

	if f.revisions(t) != 1 {
		t.Errorf("%d revisions", f.revisions(t))
	}
}

// Restoring the inherited value removes the operation and then the entry. An override that the edit did not touch stays
// byte for byte, even one that repeats the inherited value.
func TestRestoredValueInheritsAgain(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)
	f.publish(t, f.root, operations(f.app, &f.preview, "config.yml",
		`{"op":"set","path":["limits","cpu"],"value":1.0},{"op":"set","path":["port"],"value":5}`))

	files := f.build(t)
	change := f.edit(t, 0, "config.yml", replace(files["config.yml"], "port: 5", "port: 1"))

	f.reach(t, change.ID, generated.LoopPublished, "")

	if entry := f.entry(t, "config.yml", &f.preview); entry != `{"operations":[{"op":"set","path":["limits","cpu"],"value":1.0}]}` {
		t.Fatalf("entry %s", entry)
	}

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "patch", "path": "config.yml", "delete": true,
	}, operations(f.app, &f.production, "config.yml", `{"op":"set","path":["port"],"value":5}`))
	f.publish(t, f.root, operations(f.app, &f.preview, "config.yml", `{"op":"set","path":["port"],"value":5}`))
	f.build(t)

	change = f.edit(t, 1, "config.yml", inherited)
	f.reach(t, change.ID, generated.LoopPublished, "")

	if entry := f.entry(t, "config.yml", &f.preview); entry != "" {
		t.Fatalf("entry %s", entry)
	}

	f.publish(t, f.root, file(f.base, "config.yml", replace(inherited, "port: 1\nlimits", "port: 42\nlimits")))

	if files := f.build(t); !strings.Contains(files["config.yml"], "port: 42\nlimits") {
		t.Errorf("resolved %s", files["config.yml"])
	}
}

func TestDeletedNullAndRestoredKeysDiffer(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	for _, step := range []struct{ content, entry string }{
		{replace(inherited, "motd: hi\n", ""), `{"operations":[{"op":"remove","path":["motd"]}]}`},
		{replace(inherited, "motd: hi", "motd: null"), `{"operations":[{"op":"set","path":["motd"],"value":null}]}`},
		{replace(inherited, "motd: hi", "motd: {}"), `{"operations":[{"op":"set","path":["motd"],"value":{}}]}`},
		{inherited, ""},
	} {
		change := f.edit(t, 0, "config.yml", step.content)
		f.reach(t, change.ID, generated.LoopPublished, "")

		if entry := f.entry(t, "config.yml", &f.preview); entry != step.entry {
			t.Errorf("entry %s, want %s", entry, step.entry)
		}

		f.build(t)
	}
}

// Independent keys combine, and a key that both sides changed is left out by name.
func TestSourceAndLiveChangeDifferentKeys(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	change := f.edit(t, 0, "config.yml", replace(inherited, "motd: hi", "motd: live", "memory: 2", "memory: 3"))

	f.publish(t, f.root, file(f.base, "config.yml", replace(inherited, "motd: hi", "motd: source", "cpu: 1", "cpu: 8")))
	f.policy(t, generated.LoopDirect)

	found := f.reach(t, change.ID, generated.LoopConflict, "source_changed")

	if len(found.Detail.Conflicts) != 1 || found.Detail.Conflicts[0].Path != "motd" {
		t.Errorf("conflicts %+v", found.Detail.Conflicts)
	}

	if entry := f.entry(t, "config.yml", &f.preview); entry != `{"operations":[{"op":"set","path":["limits","memory"],"value":3}]}` {
		t.Errorf("entry %s", entry)
	}

	f.settled(t)

	if f.revisions(t) != 1 {
		t.Errorf("%d revisions", f.revisions(t))
	}

	// Whoever publishes the rest chooses the live side of the contested key.
	verdicts := f.decide(t, f.root, "publish", change.ID)

	if !verdicts[0].Accepted {
		t.Fatalf("verdict %+v", *verdicts[0].Message)
	}

	if files := f.build(t); files["config.yml"] != replace(inherited, "motd: hi", "motd: live", "memory: 2", "memory: 3", "cpu: 1", "cpu: 8") {
		t.Errorf("resolved %s", files["config.yml"])
	}
}

// A mandatory entry fixes a whole file. Other files of the same instance continue.
func TestMandatoryConfigurationIsHeld(t *testing.T) {
	f := newFixture(t)

	fixed := file(f.group, "config.yml", inherited)
	fixed["mandatory"] = true

	f.publish(t, f.root, fixed)
	f.build(t)
	f.policy(t, generated.LoopDirect)

	f.report(t, f.observation(t, f.instances[0], map[string]string{
		"config.yml": replace(inherited, "motd: hi", "motd: live"), "notes.txt": "one\ntwo\nlive\nfour\nfive\n",
	}))

	f.reach(t, f.latest(t, 0, "config.yml").ID, generated.LoopHeld, "mandatory_configuration")
	f.reach(t, f.latest(t, 0, "notes.txt").ID, generated.LoopPublished, "")
}

func TestReferenceInSiblingSurvives(t *testing.T) {
	f := newFixture(t)

	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets", object{
		"scopeId": f.base, "name": "token", "value": "hunter2-very-secret",
	})
	templated := file(f.group, "bot.yml", "token: ${bot-token}\nlimit: 1\n")
	templated["file"].(object)["template"] = true

	f.publish(t, f.root, templated, object{
		"scopeId": f.base, "kind": "variable", "path": "bot-token", "variable": object{"secret": object{"id": secret.ID}},
	})
	f.build(t)
	f.policy(t, generated.LoopDirect)

	change := f.edit(t, 0, "bot.yml", "token: ${bot-token}\nlimit: 2\n")
	f.reach(t, change.ID, generated.LoopPublished, "")

	if files := f.build(t); files["bot.yml"] != "token: ${bot-token}\nlimit: 2\n" {
		t.Errorf("resolved %s", files["bot.yml"])
	}

	// The control plane compares content with the values once more, because an agent may be older.
	leaked := f.edit(t, 0, "bot.yml", "token: ${bot-token}\nlimit: 2\ncopy: hunter2-very-secret\n")

	if leaked.State != generated.LoopWithheld || *leaked.Reason != "secret_present" {
		t.Errorf("leaked %s", leaked.State)
	}
}

// The environment's own patch decides a key, so it is amended there although the destination is the application.
func TestEnvironmentPatchDecides(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, operations(f.app, &f.preview, "config.yml", `{"op":"set","path":["port"],"value":5}`))

	files := f.build(t)

	f.policy(t, generated.LoopDirect, func(added *policy) {
		added.settings.Destination = new(generated.DestinationApplication)
	})

	change := f.edit(t, 0, "config.yml", replace(files["config.yml"], "port: 5", "port: 6", "motd: hi", "motd: live"))
	f.reach(t, change.ID, generated.LoopPublished, "")

	environment, general := f.entry(t, "config.yml", &f.preview), f.entry(t, "config.yml", nil)

	if environment != `{"operations":[{"op":"set","path":["port"],"value":6}]}` ||
		general != `{"operations":[{"op":"set","path":["motd"],"value":"live"}]}` {
		t.Errorf("environment %s, application %s", environment, general)
	}
}

func TestUnsupportedDocumentsAreHeld(t *testing.T) {
	f := newFixture(t)

	const anchored = "base: &base\n  a: 1\nuse:\n  <<: *base\n  b: 2\nfree: 1\n"

	f.publish(t, f.root, file(f.base, "anchored.yml", anchored))
	f.build(t)
	f.policy(t, generated.LoopDirect)

	held := f.edit(t, 0, "anchored.yml", replace(anchored, "b: 2", "b: 3"))
	f.reach(t, held.ID, generated.LoopHeld, "unsupported_document")

	free := f.edit(t, 0, "anchored.yml", replace(anchored, "free: 1", "free: 2"))
	f.reach(t, free.ID, generated.LoopPublished, "")

	// Permissions alone cannot be part of a patch, and a copy of the file would end its inheritance.
	observed := f.observation(t, f.instances[0], map[string]string{"config.yml": inherited})
	observed.Changes[0].Form, observed.Changes[0].Patch = "content", nil
	observed.Changes[0].Content, observed.Changes[0].Executable = []byte(inherited), true
	f.report(t, observed)
	f.reach(t, f.latest(t, 0, "config.yml").ID, generated.LoopHeld, "unsupported_document")

	if entry := f.entry(t, "config.yml", &f.preview); entry != "" {
		t.Errorf("entry %s", entry)
	}
}

func TestWholeFiles(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	text := f.edit(t, 0, "notes.txt", "one\ntwo\nthree\nfour\nlive\n")
	f.reach(t, text.ID, generated.LoopPublished, "")

	f.publish(t, f.root, file(f.app, "config.yml", "# ours\n"+inherited))
	files := f.build(t)

	owned := f.edit(t, 0, "config.yml", replace(files["config.yml"], "motd: hi", "motd: live"))
	f.reach(t, owned.ID, generated.LoopPublished, "")

	f.policy(t, generated.LoopDirect, func(added *policy) {
		added.settings.Representation = new(generated.RepresentationFile)
	})

	files = f.build(t)

	if files["notes.txt"] != "one\ntwo\nthree\nfour\nlive\n" {
		t.Errorf("notes %q", files["notes.txt"])
	}

	if entry := f.entry(t, "config.yml", &f.preview); entry != `{"operations":[{"op":"set","path":["motd"],"value":"live"}]}` {
		t.Errorf("entry %s", entry)
	}

	whole := f.edit(t, 0, "config.yml", replace(files["config.yml"], "motd: live", "motd: whole"))
	f.reach(t, whole.ID, generated.LoopPublished, "")

	if files := f.build(t); f.entry(t, "config.yml", &f.preview) != "file" ||
		!slices.Contains(strings.Split(files["config.yml"], "\n"), "motd: whole") {
		t.Errorf("entry %s of %s", f.entry(t, "config.yml", &f.preview), files["config.yml"])
	}
}

// Loop may repeat a credential that somebody allowed in a published file, but never adds one in plain text.
func TestAllowedCredentials(t *testing.T) {
	f := newFixture(t)

	allowed := inherited + "mail:\n  password: correct-horse-battery-9\n"
	change := file(f.app, "config.yml", allowed)
	change["credentials"] = object{"all": "allow"}

	f.publish(t, f.root, change)
	f.policy(t, generated.LoopDirect, func(added *policy) {
		added.settings.Representation = new(generated.RepresentationFile)
	})

	files := f.build(t)
	edited := f.edit(t, 0, "config.yml", replace(files["config.yml"], "motd: hi", "motd: live"))
	f.reach(t, edited.ID, generated.LoopPublished, "")

	if entry := f.entry(t, "config.yml", &f.preview); entry != "file" {
		t.Errorf("entry %s", entry)
	}

	files = f.build(t)
	replaced := f.edit(t, 0, "config.yml", replace(files["config.yml"], "correct-horse-battery-9", "other-Staple-clock-77"))
	f.reach(t, replaced.ID, generated.LoopHeld, "credentials_detected")

	if files := f.build(t); strings.Contains(files["config.yml"], "other-Staple-clock-77") {
		t.Error("Loop published a credential in plain text")
	}
}
