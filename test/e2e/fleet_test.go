//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	// settingsFile is inherited from a group in every scenario that edits it.
	settingsFile = "settings.yaml"

	inheritedSettings = "title: Storefront\nmotd: hello\nlimits:\n  players: 20\n  memory: 512\n"
)

type object = map[string]any

// fleet is an installation with several agents, each on a data directory of its own.
type fleet struct {
	*stack

	workspace   string
	environment string

	// machines holds the running process of each agent by name.
	machines map[string]*exec.Cmd
}

// outlet is one application of a fleet, in a group of its own.
type outlet struct {
	*fleet

	path        string
	application string
	group       string
	instances   []string

	// policy is the latest version of the application's own loop policy.
	policy document
}

func newFleet(t *testing.T, agents int) *fleet {
	t.Helper()

	stack := newStack(t, false)

	stack.administer()

	// Every agent of a fleet has a journal under its own name.
	delete(stack.journals, "agent")

	fleet := &fleet{
		stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id"),
		environment: stack.must("", "environment", "create", environment, "--name", "Harbour trial").text("id"),
		machines:    map[string]*exec.Cmd{},
	}

	recorded := stack.journals["client"]
	stack.journals["client"] = &journal{}

	for index := range agents {
		name := fmt.Sprintf("agent-%d", index+1)

		fleet.join(name, stack.must("", "enrolment", "create", "--name", name).text("token"))
	}

	stack.journals["client"] = recorded

	stack.wait("every agent to report", func() (bool, error) {
		online := 0

		for _, agent := range fleet.get(fleet.workspace + "/agents").list("items") {
			if agent.text("state") == "online" && len(agent.list("providers")) == 2 {
				online++
			}
		}

		return online == agents, nil
	})

	return fleet
}

// join starts an agent. The machines share one Docker host here, so they must not offer the same ports.
func (fleet *fleet) join(name, enrolment string) {
	fleet.t.Helper()

	var number int

	if _, err := fmt.Sscanf(name, "agent-%d", &number); err != nil {
		fleet.t.Fatal(err)
	}

	first := 20000 + number*1000

	fleet.machines[name] = fleet.attach(
		name, enrolment, fmt.Sprintf("RUNTIME_PORT_RANGE=%d-%d", first, first+999),
	)
}

// with returns the same fleet for a subtest, which reports its own failures.
func (fleet *fleet) with(t *testing.T) *fleet {
	shared, copied := *fleet, *fleet.stack

	copied.t = t
	shared.stack = &copied

	return &shared
}

// post sends a request that must succeed with a certain status.
func (fleet *fleet) post(status int, path string, body any) document {
	fleet.t.Helper()

	got, result := fleet.call(http.MethodPost, fleet.workspace+path, body)

	if got != status {
		fleet.t.Fatalf("POST %s returned %d, want %d: %v", path, got, status, result)
	}

	return result
}

// head returns the number of the newest revision.
func (fleet *fleet) head() int {
	fleet.t.Helper()

	return fleet.get(fleet.workspace + "/revisions?limit=1").list("items")[0].number("number")
}

// open creates an application in a group of its own, with files that the group or the application holds.
func (fleet *fleet) open(name string, inherited, own map[string]string) *outlet {
	fleet.t.Helper()

	group := fleet.must("", "scope", "create", name, "--kind", "group").text("id")

	outlet := &outlet{
		fleet: fleet, path: name + "/stall", group: group,
		application: fleet.must("", "scope", "create", name+"/stall", "--kind", "application").text("id"),
	}

	for _, path := range slices.Sorted(maps.Keys(inherited)) {
		fleet.must(inherited[path], "apply", name, path, "-f", "-")
	}

	for _, path := range slices.Sorted(maps.Keys(own)) {
		fleet.must(own[path], "apply", outlet.path, path, "-f", "-")
	}

	return outlet
}

// place runs the application for the first time. Its instances must be spread over the agents.
func (outlet *outlet) place(provider string, replicas int) {
	t := outlet.t

	t.Helper()

	outlet.must("", "target", "set", outlet.path, "--env", environment, "--provider", provider,
		"--replicas", fmt.Sprint(replicas))
	outlet.roll()

	agents := map[string]bool{}

	for _, instance := range outlet.must("", "instance", "list", "--app", outlet.path).list("items") {
		outlet.instances = append(outlet.instances, instance.text("id"))

		agents[instance.text("agentId")] = true
	}

	if len(outlet.instances) != replicas || len(agents) != min(replicas, len(outlet.machines)) {
		t.Fatalf("%d instances are on %d agents, want %d", len(outlet.instances), len(agents), replicas)
	}
}

// roll deploys the newest configuration and returns the deployment.
func (outlet *outlet) roll() document {
	outlet.t.Helper()

	return outlet.must("", "deploy", outlet.path, "--env", environment, "--wait")
}

// govern creates the application's loop policy, or replaces its settings.
func (outlet *outlet) govern(loop object) {
	t := outlet.t

	t.Helper()

	if outlet.policy == nil {
		outlet.policy = outlet.post(http.StatusCreated, "/policies", object{
			"kind": "loop", "scopeId": outlet.application, "settings": synchronise(loop),
		})

		return
	}

	status, result := outlet.call(http.MethodPut, outlet.workspace+"/policies/"+outlet.policy.text("id"), object{
		"version": outlet.policy.number("version"), "settings": synchronise(loop),
	})

	if status != http.StatusOK {
		t.Fatalf("replacing the policy returned %d: %v", status, result)
	}

	outlet.policy = result
}

// synchronise returns the settings of a loop policy whose files settle as soon as possible.
func synchronise(loop object) object {
	loop["settleSeconds"] = 2

	return object{
		"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false, "loop": loop,
	}
}

// home returns the directory of an instance on whichever machine holds it.
func (outlet *outlet) home(index int) string {
	outlet.t.Helper()

	found, err := filepath.Glob(filepath.Join(outlet.directory, "agent*", "instances", outlet.instances[index]))

	if err != nil || len(found) != 1 {
		outlet.t.Fatalf("instance %d is in %v, %v", index, found, err)
	}

	return found[0]
}

// read returns a live file, or nothing if there is none.
func (outlet *outlet) read(index int, path string) string {
	outlet.t.Helper()

	content, err := os.ReadFile(filepath.Join(outlet.home(index), "files", filepath.FromSlash(path)))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		outlet.t.Fatal(err)
	}

	return string(content)
}

// write changes a live file as a person on the machine would.
func (outlet *outlet) write(index int, path, content string) {
	outlet.t.Helper()

	name := filepath.Join(outlet.home(index), "files", filepath.FromSlash(path))
	err := os.MkdirAll(filepath.Dir(name), 0o700)

	if err := errors.Join(err, os.WriteFile(name, []byte(content), 0o600)); err != nil {
		outlet.t.Fatal(err)
	}
}

// becomes waits until the live file of one instance has the content.
func (outlet *outlet) becomes(index int, path, content string) {
	outlet.t.Helper()

	err := eventually(outlet.ctx, patience, func() (bool, error) { return outlet.read(index, path) == content, nil })

	if err != nil {
		for _, change := range outlet.changes() {
			if change.text("path") == path {
				outlet.t.Logf("live change: %v", change)
			}
		}

		outlet.t.Fatalf("%s of instance %d is %q, want %q: %v", path, index, outlet.read(index, path), content, err)
	}
}

// holds waits until the live file of every instance has the content.
func (outlet *outlet) holds(path, content string) {
	outlet.t.Helper()

	for index := range outlet.instances {
		outlet.becomes(index, path, content)
	}
}

// backed requires a backup of an instance to hold the content.
func (outlet *outlet) backed(index int, content string) {
	outlet.t.Helper()

	found := false

	err := filepath.WalkDir(outlet.home(index), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.Contains(path, "backups") {
			return err
		}

		copied, err := os.ReadFile(path)
		found = found || string(copied) == content

		return err
	})

	if err != nil || !found {
		outlet.t.Errorf("no backup of instance %d holds the replaced content: %v", index, err)
	}
}

// processes identifies the running container of every instance.
func (outlet *outlet) processes() []string {
	outlet.t.Helper()

	found := make([]string, len(outlet.instances))

	for index, instance := range outlet.instances {
		found[index] = (&journey{stack: outlet.stack, instance: instance}).process()
	}

	return found
}

// changes lists what the server recorded about the application, newest first.
func (outlet *outlet) changes() []document {
	outlet.t.Helper()

	return outlet.get(outlet.workspace + "/loop/changes?limit=200&scopeId=" + outlet.application).list("items")
}

// reaches waits until the server has decided in a certain way about the present content of a live file.
func (outlet *outlet) reaches(index int, path, state, reason string) document {
	outlet.t.Helper()

	return outlet.decided(index, path, digest(outlet.read(index, path)), state, reason)
}

// decided is the same for content that may no longer be there.
func (outlet *outlet) decided(index int, path, digest, state, reason string) document {
	outlet.t.Helper()

	var found document

	err := eventually(outlet.ctx, patience, func() (bool, error) {
		changes := outlet.changes()

		at := slices.IndexFunc(changes, func(change document) bool {
			return change.text("instanceId") == outlet.instances[index] && change.text("path") == path &&
				change.text("digest") == digest
		})

		if at < 0 {
			return false, nil
		}

		found = changes[at]

		return found.text("state") == state && found.text("reason") == reason, nil
	})

	if err != nil {
		outlet.t.Fatalf("%s of instance %d is not %s %s but %v: %v", path, index, state, reason, found, err)
	}

	return found
}

func digest(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func (outlet *outlet) decide(action string, changes ...document) []document {
	outlet.t.Helper()

	ids := make([]string, len(changes))

	for index, change := range changes {
		ids[index] = change.text("id")
	}

	return outlet.post(http.StatusOK, "/loop/decisions", object{
		"changeIds": ids, "action": action, "reason": "Decided in the scenario",
	}).list("items")
}

// accept carries out a decision that must not be refused.
func (outlet *outlet) accept(action string, changes ...document) {
	outlet.t.Helper()

	for _, verdict := range outlet.decide(action, changes...) {
		if verdict["accepted"] != true {
			outlet.t.Fatalf("the decision to %s was refused: %v", action, verdict)
		}
	}
}

// disputes requires a conflict to name exactly one key.
func (outlet *outlet) disputes(change document, key string) {
	outlet.t.Helper()

	detail := outlet.get(outlet.workspace + "/loop/changes/" + change.text("id")).object("detail")

	if places := detail.list("conflicts"); len(places) != 1 || places[0].text("path") != key {
		outlet.t.Errorf("the conflict names %v, want %s", places, key)
	}
}

// entry is what a revision wrote at an application. Its content is the digest of a file, or the operations of a patch.
type entry struct {
	path    string
	kind    string
	content string
	deleted bool
}

func whole(path, content string) entry {
	return entry{path: path, kind: "file", content: digest(content)}
}

// patched is an entry of settingsFile. The operations may be in any order.
func patched(operations ...string) entry {
	slices.Sort(operations)

	return entry{path: settingsFile, kind: "patch", content: strings.Join(operations, "\n")}
}

// set names an operation as patches are compared here.
func set(path, value string) string {
	encoded, _ := json.Marshal(strings.Split(path, "."))

	return fmt.Sprintf("set %s %s", encoded, value)
}

// wrote requires the revisions after a certain one to have written exactly these entries at the application, oldest
// first. Whatever Loop publishes without reason would show here.
func (outlet *outlet) wrote(since int, wanted ...entry) {
	t := outlet.t

	t.Helper()

	var found []entry

	for _, revision := range outlet.get(outlet.workspace + "/revisions?limit=200").list("items") {
		number := revision.number("number")

		if number <= since {
			break
		}

		for _, item := range outlet.get(fmt.Sprintf("%s/revisions/%d/entries", outlet.workspace, number)).list("items") {
			if item.text("scopeId") == outlet.application {
				found = append(found, describe(t, item))
			}
		}
	}

	slices.Reverse(found)

	if !slices.Equal(found, wanted) {
		t.Fatalf("the revisions wrote\n%+v\nwant\n%+v", found, wanted)
	}
}

func describe(t *testing.T, item document) entry {
	t.Helper()

	found := entry{path: item.text("path"), kind: item.text("kind"), deleted: item["deleted"] == true}

	if found.deleted {
		return found
	}

	found.content = item.object("file").text("digest")

	if found.kind != "patch" {
		return found
	}

	var operations []string

	for _, operation := range item.object("patch").list("operations") {
		path, err := json.Marshal(operation["path"])
		value, failure := json.Marshal(operation["value"])

		if err := errors.Join(err, failure); err != nil {
			t.Fatal(err)
		}

		operations = append(operations, fmt.Sprintf("%s %s %s", operation.text("op"), path, value))
	}

	slices.Sort(operations)

	found.content = strings.Join(operations, "\n")

	return found
}

func replace(content string, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(content)
}
