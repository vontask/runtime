package sessions_test

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	get  = http.MethodGet
	post = http.MethodPost
	put  = http.MethodPut

	// application answers every line of input, and writes far more than the agent keeps when it is told to.
	application = `echo started; while read -r line; do case "$line" in flood) seq 1 1500000; echo flooded;; ` +
		`*) echo "heard $line";; esac; done; sleep 600`
)

type object = map[string]any

func advertise(s *settings.Settings) { s.Replica = s.Origin.String() }

// estate is one deployed instance. Its agent is connected to one server, and everybody uses the other.
type estate struct {
	*testing.T
	near, far *controltest.Control
	root      *controltest.Caller
	prefix    string
	space     generated.Workspace
	app       uuid.UUID
	stage     uuid.UUID
	secret    uuid.UUID
	instance  string
	directory string
	token     string
	route     channeltest.Route
	stop      func()
}

func build(t *testing.T, options ...func(*settings.Settings)) *estate {
	t.Helper()
	return span(t, channeltest.Route{}, options...)
}

// span builds an estate whose agent reaches its server through a route.
func span(t *testing.T, route channeltest.Route, options ...func(*settings.Settings)) *estate {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	e := &estate{T: t, near: controltest.Start(t, options...), directory: t.TempDir(), route: route}
	e.far = controltest.Join(t, e.near)
	t.Cleanup(e.remove)
	e.root = e.far.Setup(t)
	e.space, e.prefix = controltest.Tenant(t, e.root, "main")
	e.app = controltest.Expect[generated.Scope](t, e.root, 201, post, e.prefix+"/scopes", object{
		"parentId": e.space.RootScopeID, "kind": "application", "slug": "app", "name": "app",
	}).ID
	e.stage = controltest.Expect[generated.Environment](t, e.root, 201, post, e.prefix+"/environments", object{
		"slug": "live", "name": "live",
	}).ID
	e.secret = controltest.Expect[generated.Secret](t, e.root, 201, post, e.prefix+"/secrets", object{
		"scopeId": e.app, "name": "password", "value": "hunter-two-three",
	}).ID
	e.token = controltest.Expect[generated.EnrolmentCreated](t, e.root, 201, post, e.prefix+"/enrolments", object{}).Token
	e.join()
	e.publish("one",
		object{"kind": "variable", "path": "password", "variable": object{"secret": object{"id": e.secret, "version": 1}}},
		object{"kind": "file", "path": "settings.txt", "file": object{"text": "level=1\n"}},
		object{"kind": "file", "path": "secret.txt", "file": object{"text": "password=${password}\n", "template": true}},
		object{"kind": "workload", "path": "workload", "workload": object{
			"image": "busybox:1.37.0", "command": []string{"sh", "-c", application}, "mount": "/data", "stopSeconds": 12,
			"volumes": []object{{"name": "world", "mount": "/world"}},
		}},
	)
	controltest.Expect[any](t, e.root, 200, put, fmt.Sprintf("%s/applications/%s/targets/%s", e.prefix, e.app, e.stage),
		object{"replicas": 1, "provider": "docker"})
	e.settle(e.deploy())
	e.instance = e.prefix + "/instances/" +
		controltest.Expect[generated.InstancePage](t, e.root, 200, get, e.prefix+"/instances", nil).Items[0].ID.String()
	return e
}

// join runs the agent until the test ends or stop is called. It may be repeated.
func (e *estate) join() {
	e.Helper()
	docker, err := agent.NewDocker([]netip.Prefix{netip.MustParsePrefix("10.214.0.0/16")}, "")
	if err != nil {
		e.Fatal(err)
	}
	address := e.near.URL
	if e.route != (channeltest.Route{}) {
		address = "http://" + channeltest.Relay(e, strings.TrimPrefix(address, "http://"), e.route)
	}
	process, err := agent.New(agent.Settings{
		Address: address, Token: e.token, Directory: e.directory, Name: "agent", Substitute: resolve.Substitute,
		Providers: []agent.Provider{docker}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Ports: agent.Range{First: 31000, Last: 31099}, Grace: 30 * time.Second,
	})
	if err != nil {
		e.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- process.Run(ctx) }()
	stopped := false
	e.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			e.Error(err)
		}
		_ = docker.Close()
	}
	e.Cleanup(e.stop)
}

func (e *estate) publish(title string, changes ...object) {
	e.Helper()
	draft := controltest.Expect[generated.Draft](e, e.root, 201, post, e.prefix+"/drafts", object{"title": title})
	location := e.prefix + "/drafts/" + draft.ID.String()
	for _, change := range changes {
		change["scopeId"] = e.app
		controltest.Expect[any](e, e.root, 200, put, location+"/changes", change)
	}
	controltest.Expect[any](e, e.root, 201, post, location+"/publish", object{})
}

func (e *estate) deploy() string {
	e.Helper()
	release := controltest.Expect[generated.Release](e, e.root, 201, post, e.prefix+"/releases", object{
		"applicationId": e.app, "environmentId": e.stage,
	})
	return e.prefix + "/deployments/" + controltest.Expect[generated.Deployment](
		e, e.root, 201, post, e.prefix+"/deployments", object{"releaseId": release.ID},
	).ID.String()
}

func (e *estate) until(what string, limit time.Duration, done func() bool) {
	e.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.Fatalf("gave up waiting until %s", what)
		}
	}
}

func (e *estate) settle(deployment string) {
	e.Helper()
	e.until("the deployment succeeds", 2*time.Minute, func() bool {
		found := controltest.Expect[generated.Deployment](e, e.root, 200, get, deployment, nil)
		if found.State == generated.DeploymentStateFailed {
			operation := controltest.Expect[generated.OperationPage](e, e.root, 200, get, e.prefix+"/operations?deploymentId="+found.ID.String(), nil).Items[0]
			e.Fatalf("the deployment failed: %s", e.root.Send(e, get, e.prefix+"/operations/"+operation.ID.String(), nil).Body)
		}
		return found.State == generated.DeploymentStateSucceeded
	})
}

// connected waits until the other server can reach the agent.
func (e *estate) connected() {
	e.Helper()
	e.until("the agent can be reached", 30*time.Second, func() bool {
		return e.root.Send(e, get, e.instance+"/files", nil).Status == 200
	})
}

func (e *estate) member(name, role string) *controltest.Caller {
	e.Helper()
	member := controltest.Expect[generated.Member](e, e.root, 201, post, e.prefix+"/members", object{
		"email": name + "@example.com", "name": name, "password": controltest.Password,
	})
	controltest.Expect[any](e, e.root, 201, post, e.prefix+"/grants", object{
		"subjectKind": "user", "subjectId": member.UserID, "role": role, "scopeId": e.app,
	})
	return e.far.Enter(e, name+"@example.com")
}

// message is one server-sent event.
type message struct{ id, kind, data string }

type console struct {
	*testing.T
	messages chan message
	close    func()
	last     string
}

func (e *estate) listen(caller *controltest.Caller, query, last string) *console {
	e.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, get, caller.URL+"/api/v1"+e.instance+"/console/stream"+query, nil)
	caller.Authorise(request)
	if last != "" {
		request.Header.Set("Last-Event-ID", last)
	}
	//nolint:bodyclose // The reading goroutine closes it.
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		cancel()
		e.Fatal(err)
	}
	if response.StatusCode != 200 {
		content, _ := io.ReadAll(response.Body)
		cancel()
		e.Fatalf("console: %d %s", response.StatusCode, content)
	}
	c := &console{T: e.T, messages: make(chan message), last: last}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(c.messages)
		defer response.Body.Close()
		var current message
		reader := bufio.NewReader(response.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\n")
			name, value, _ := strings.Cut(line, ": ")
			switch {
			case line == "" && current.data != "":
				select {
				case c.messages <- current:
				case <-ctx.Done():
					return
				}
				current = message{}
			case name == "id":
				current.id = value
			case name == "event":
				current.kind = value
			case name == "data":
				current.data = value
			}
		}
	}()
	c.close = func() { cancel(); <-done }
	e.Cleanup(c.close)
	return c
}

// lines passes output on until visit returns true, and returns the reason when the stream ends first.
func (c *console) lines(limit time.Duration, visit func(generated.ConsoleLine) bool) string {
	c.Helper()
	timeout := time.After(limit)
	for {
		select {
		case <-timeout:
			c.Fatal("the console did not show what was expected")
		case received, open := <-c.messages:
			if !open {
				return "closed"
			}
			if received.kind == "end" {
				var end generated.SessionEnd
				_ = json.Unmarshal([]byte(received.data), &end)
				return end.Code
			}
			var output generated.ConsoleOutput
			if err := json.Unmarshal([]byte(received.data), &output); err != nil {
				c.Fatal(err)
			}
			if output.Lost {
				c.Error("output was lost")
			}
			c.last = received.id
			found := false
			for _, line := range output.Lines {
				found = visit(line) || found
			}
			if found {
				return ""
			}
		}
	}
}

func (c *console) expect(text string) []string {
	c.Helper()
	var seen []string
	if code := c.lines(20*time.Second, func(line generated.ConsoleLine) bool {
		seen = append(seen, line.Text)
		return line.Text == text
	}); code != "" {
		c.Fatalf("the console ended with %s before %q: %q", code, text, seen)
	}
	return seen
}

func (e *estate) command(caller *controltest.Caller, text string) {
	e.Helper()
	controltest.Expect[any](e, caller, 204, post, e.instance+"/console/commands", object{"command": text})
}

func (e *estate) raw(method, path string, body io.Reader) (int, http.Header, []byte) {
	e.Helper()
	request, _ := http.NewRequestWithContext(e.Context(), method, e.root.URL+"/api/v1"+e.instance+path, body)
	e.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		e.Fatal(err)
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		e.Fatal(err)
	}
	return response.StatusCode, response.Header, content
}

func (e *estate) audited(action string) int {
	e.Helper()
	var count int
	if err := e.near.Pool.QueryRow(e.Context(), "SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded'", action).Scan(&count); err != nil {
		e.Fatal(err)
	}
	return count
}

func TestConsoleAcrossServers(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	operator := e.member("olive", "operator")
	viewer := e.member("vera", "viewer")

	c := e.listen(operator, "?tail=50", "")
	c.expect("started")
	e.command(operator, "private words")
	c.expect("heard private words")

	for _, path := range []string{"/console/stream", "/console/history", "/files", "/files/text?path=settings.txt"} {
		controltest.Refuse(t, viewer, "forbidden", get, e.instance+path, nil)
	}
	controltest.Refuse(t, viewer, "forbidden", post, e.instance+"/console/commands", object{"command": "no"})
	controltest.Refuse(t, operator, "invalid_request", post, e.instance+"/console/commands", object{"command": "a\nb"})

	// The agent restarts in the middle of the stream. The application goes on, and nothing is lost or repeated.
	e.stop()
	if code := c.lines(20*time.Second, func(generated.ConsoleLine) bool { return false }); code != "session_lost" && code != "agent_unreachable" {
		t.Fatalf("the stream ended with %q", code)
	}
	controltest.Refuse(t, operator, "agent_unreachable", get, e.instance+"/console/history", nil)
	e.join()
	e.connected()
	e.command(operator, "again")
	c = e.listen(operator, "", c.last)
	if seen := c.expect("heard again"); len(seen) != 1 {
		t.Errorf("after reconnecting: %q", seen)
	}

	history := controltest.Expect[generated.ConsoleOutput](t, operator, 200, get, e.instance+"/console/history?search=PRIVATE", nil)
	if len(history.Lines) != 1 || history.Lines[0].Text != "heard private words" {
		t.Errorf("history: %+v", history)
	}

	// A flood reaches somebody who reads it completely as numbers that only increase, and what is missing was counted.
	e.command(operator, "flood")
	number, dropped, missing, others := int64(0), int64(0), int64(0), int64(0)
	var account []string
	balance := func(place string) {
		if difference := missing - dropped; difference != 0 {
			account = append(account, fmt.Sprintf("%s: %+d", place, difference))
		}
	}
	var refused []string
	calm := make(chan struct{})
	probes := make(chan struct{})
	go func() {
		defer close(probes)
		for index := 1; ; index++ {
			select {
			case <-calm:
				return
			case <-time.After(3 * time.Second):
				response := operator.Send(t, post, e.instance+"/console/commands", object{"command": fmt.Sprintf("calm %d", index)})
				if response.Status >= 300 {
					refused = append(refused, fmt.Sprintf("calm %d: %d %s", index, response.Status, response.Body))
				}
			}
		}
	}()
	code := c.lines(3*time.Minute, func(line generated.ConsoleLine) bool {
		dropped += line.Dropped
		if value, err := strconv.ParseInt(line.Text, 10, 64); err == nil {
			if value <= number {
				t.Fatalf("%d came after %d", value, number)
			}
			missing += value - number - 1
			number = value
			balance(line.Text)
			return false
		}
		if line.Dropped > 0 {
			return false
		}
		others++
		// What follows the numbers is "flooded" and one answer for each question, up to this one.
		if index, found := strings.CutPrefix(line.Text, "heard calm "); found && number > 0 {
			questions, _ := strconv.ParseInt(index, 10, 64)
			missing += 1500000 - number + 1 + questions - others
			balance(fmt.Sprintf("end after %d, with %d questions and %d others", number, questions, others))
			return true
		}
		return false
	})
	close(calm)
	<-probes
	if code != "" {
		t.Fatalf("the flood ended the stream: %s", code)
	}
	t.Logf("flood: %d of about 1500000 lines dropped and counted", dropped)
	if missing != dropped {
		t.Errorf("%d lines are missing, but %d were counted. Refused: %q. First differences: %q. Last: %q", missing, dropped,
			refused, account[:min(5, len(account))], account[max(0, len(account)-3):])
		// Which of the two ends lacks the lines tells whether the engine, the agent's log, or the stream lost them.
		kept := controltest.Expect[generated.ConsoleOutput](t, operator, 200, get, e.instance+"/console/history?limit=15", nil)
		for _, line := range kept.Lines {
			t.Logf("kept: %q, dropped %d, at %s", line.Text, line.Dropped, line.At.Format(time.RFC3339Nano))
		}
		e.recite(15)
	}

	never := func(generated.ConsoleLine) bool { return false }

	// Somebody whose access comes from an included instance reads and writes until it leaves the group.
	parts := strings.Split(e.instance, "/")
	instances := []string{parts[len(parts)-1]}
	guest := controltest.Expect[generated.Member](t, e.root, 201, post, e.prefix+"/members", object{
		"email": "gwen@example.com", "name": "gwen", "password": controltest.Password,
	})
	space := controltest.Expect[generated.Workspace](t, e.root, 200, get, e.prefix, nil)
	group := controltest.Expect[generated.Scope](t, e.root, 201, post, e.prefix+"/scopes", object{
		"parentId": space.RootScopeID, "kind": "group", "slug": "group", "name": "Group",
	})
	contents := e.prefix + "/scopes/" + group.ID.String() + "/contents"
	controltest.Expect[any](t, e.root, 200, http.MethodPatch, contents, object{
		"version": 1, "includeInstanceIds": instances,
	})
	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/grants", object{
		"subjectKind": "user", "subjectId": guest.UserID, "role": "operator", "scopeId": group.ID,
	})
	gwen := e.far.Enter(t, "gwen@example.com")
	shared := e.listen(gwen, "?tail=0", "")
	e.command(gwen, "from a group")
	shared.expect("heard from a group")
	controltest.Expect[any](t, gwen, 200, get, e.instance+"/files", nil)
	controltest.Expect[any](t, e.root, 200, http.MethodPatch, contents, object{
		"version": 2, "removeInstanceIds": instances,
	})
	if code := shared.lines(15*time.Second, never); code != "not_found" && code != "forbidden" {
		t.Errorf("leaving the group ended the stream with %q", code)
	}
	controltest.Refuse(t, gwen, "not_found", get, e.instance+"/files", nil)

	// Losing the grant ends the stream, and so does signing out.
	other := e.listen(e.root, "?tail=0", "")
	grants := controltest.Expect[generated.GrantPage](t, e.root, 200, get, e.prefix+"/grants", nil)
	began := time.Now()
	for _, grant := range grants.Items {
		if grant.Role == "operator" {
			controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/grants/"+grant.ID.String(), nil)
		}
	}
	if code := c.lines(15*time.Second, never); code != "not_found" && code != "forbidden" {
		t.Errorf("a lost permission ended the stream with %q", code)
	}
	t.Logf("the permission's loss ended the stream after %s", time.Since(began))
	controltest.Expect[any](t, e.root, 204, http.MethodDelete, "/sessions/current", nil)
	if code := other.lines(15*time.Second, never); code != "unauthenticated" {
		t.Errorf("signing out ended the stream with %q", code)
	}

	if e.audited("console.opened") != 4 || e.audited("console.command_sent") < 3 {
		t.Error("sessions were not audited")
	}
	e.until("the end of every session is audited", 10*time.Second, func() bool { return e.audited("console.closed") == 4 })
	var leaked int
	if err := e.near.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audits a WHERE a::text LIKE '%private words%'").Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("a command was recorded: %d %v", leaked, err)
	}
	if logs := e.near.Logs.String() + e.far.Logs.String(); strings.Contains(logs, "private") || strings.Contains(logs, "heard") {
		t.Error("console content was logged")
	}
}

func TestProtectedFilesAcrossServers(t *testing.T) {
	e := build(t, advertise)

	e.connected()

	local := e.member("local", "admin")
	files := e.instance + "/files"
	policies := e.prefix + "/policies"
	settings := object{"mandatory": true, "approvals": 0, "separateAuthors": false, "separatePublisher": false}

	controltest.Expect[any](t, e.root, 201, post, policies, object{
		"kind": "protected", "scopeId": e.space.RootScopeID, "path": "settings.txt", "settings": settings,
	})

	list := controltest.Expect[generated.FileListing](t, local, 200, get, files, nil)

	for _, entry := range list.Entries {
		if entry.Name == "settings.txt" {
			t.Fatal("the listing disclosed a protected name")
		}
	}

	controltest.Expect[any](t, e.root, 200, get, files+"/text?path=settings.txt", nil)

	for _, path := range []string{"/text?path=settings.txt", "/content?path=settings.txt"} {
		controltest.Refuse(t, local, "path_protected", get, files+path, nil)
	}

	controltest.Refuse(t, local, "path_protected", post, files+"/transfers", object{
		"direction": "download", "path": "settings.txt",
	})

	controltest.Refuse(t, local, "path_protected", post, files+"/compress", object{
		"paths": []string{"settings.txt"}, "target": "export.zip",
	})

	controltest.Refuse(t, local, "path_protected", post, files+"/move", object{
		"path": "settings.txt", "target": "export.txt",
	})

	const planted = "inherited-credential-7254"

	e.near.Seeds().Add(planted)
	e.far.Seeds().Add(planted)

	shared := controltest.Expect[generated.Secret](t, e.root, 201, post, e.prefix+"/secrets", object{
		"scopeId": e.space.RootScopeID, "name": "shared", "value": planted,
	})

	e.publish("inherit", object{
		"kind": "variable", "path": "password", "variable": object{"secret": object{"id": shared.ID}},
	})

	e.settle(e.deploy())
	controltest.Refuse(t, local, "secret_protected", get, files+"/text?path=secret.txt", nil)

	member := controltest.Expect[generated.Member](t, e.root, 201, post, e.prefix+"/members", object{
		"email": "single@example.com", "name": "single", "password": controltest.Password,
	})

	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/instance-grants", object{
		"subjectKind": "user", "subjectId": member.UserID, "role": "admin", "instanceId": path.Base(e.instance),
	})

	single := e.far.Enter(t, "single@example.com")

	controltest.Refuse(t, single, "secret_protected", get, files+"/content?path=secret.txt", nil)
	controltest.Refuse(t, single, "not_found", get, e.prefix+"/secrets/"+shared.ID.String(), nil)
}

func TestFilesAcrossServers(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	operator := e.member("olive", "operator")
	files := e.instance + "/files"

	listing := controltest.Expect[generated.FileListing](t, operator, 200, get, files, nil)
	found := map[string]generated.FileEntry{}
	for _, entry := range listing.Entries {
		found[entry.Name] = entry
	}
	if preview := found["secret.txt"].Preview; preview == nil || *preview != "[redacted]" {
		t.Fatal("expected a masked preview")
	}

	if !found["settings.txt"].Managed || found["settings.txt"].Rendered || !found["secret.txt"].Rendered {
		t.Fatalf("listing: %+v", listing)
	}

	text := controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=settings.txt", nil)
	if text.Content != "level=1\n" {
		t.Fatalf("text: %+v", text)
	}
	controltest.Refuse(t, operator, "secret_protected", get, files+"/text?path=secret.txt", nil)
	controltest.Refuse(t, operator, "secret_protected", get, files+"/content?path=secret.txt", nil)
	for path, code := range map[string]string{
		"../journal": "path_invalid", "/etc/passwd": "path_invalid", "a/../../b": "path_invalid", "absent": "file_not_found",
	} {
		controltest.Refuse(t, operator, code, get, files+"/text?path="+url.QueryEscape(path), nil)
	}

	// Files of people and applications.
	content := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)
	digest := sha256.Sum256(content)
	status, _, body := e.raw(put, "/files/content?path=world.bin&digest="+hex.EncodeToString(digest[:]), bytes.NewReader(content))
	if status != 200 {
		t.Fatalf("upload: %s", body)
	}
	status, _, body = e.raw(put, "/files/content?path=other.bin&digest="+strings.Repeat("0", 64), strings.NewReader("x"))
	if status != 409 {
		t.Errorf("a damaged upload returned %d: %s", status, body)
	}
	_, header, body := e.raw(get, "/files/content?path=world.bin", nil)
	if !bytes.Equal(body, content) || header.Get("Content-Disposition") != "attachment; filename=world.bin" {
		t.Errorf("download: %d bytes, %v", len(body), header)
	}
	controltest.Refuse(t, operator, "file_not_found", get, files+"/text?path=other.bin", nil)
	controltest.Refuse(t, operator, "file_too_large", get, files+"/text?path=world.bin", nil)
	controltest.Expect[any](t, operator, 200, post, files+"/folders", object{"path": "notes"})
	written := controltest.Expect[generated.FileChange](t, operator, 200, put, files+"/text", object{"path": "notes/a.txt", "content": "one"})
	controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": "notes/a.txt", "content": "two", "expected": *written.Digest})
	controltest.Refuse(t, operator, "file_changed", put, files+"/text", object{"path": "notes/a.txt", "content": "three", "expected": *written.Digest})
	controltest.Expect[any](t, operator, 200, post, files+"/move", object{"path": "notes/a.txt", "target": "notes/b.txt"})
	controltest.Expect[any](t, operator, 200, post, files+"/compress", object{"paths": []string{"notes"}, "target": "notes.zip"})
	controltest.Expect[any](t, operator, 200, post, files+"/delete", object{"paths": []string{"notes"}})
	controltest.Expect[any](t, operator, 200, post, files+"/extract", object{"path": "notes.zip"})
	if text = controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=notes/b.txt", nil); text.Content != "two" {
		t.Errorf("extracted: %+v", text)
	}

	// The files of a volume are apart from the live directory.
	stored := object{"path": "level.txt", "content": "seed"}
	controltest.Expect[any](t, operator, 200, put, files+"/text?volume=world", stored)
	controltest.Refuse(t, operator, "file_not_found", get, files+"/text?path=level.txt", nil)
	if text = controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=level.txt&volume=world", nil); text.Content != "seed" {
		t.Errorf("volume: %+v", text)
	}
	if output, err := exec.Command("docker", "exec", e.container(), "cat", "/world/level.txt").CombinedOutput(); err != nil || string(output) != "seed" {
		t.Errorf("the application sees %q: %v", output, err)
	}
	response := operator.Send(t, get, files+"?volume=absent", nil)
	if response.Status < 400 {
		t.Errorf("a missing volume was listed: %s", response.Body)
	}
	if audits := string(e.root.Send(t, get, e.prefix+"/audit?action=file.written&outcome=succeeded", nil).Body); !strings.Contains(audits, `"volume":"world"`) {
		t.Errorf("audit: %s", audits)
	}

	var hostile bytes.Buffer
	archive := zip.NewWriter(&hostile)
	member, _ := archive.Create("../../escaped.txt")
	_, _ = member.Write([]byte("x"))
	_ = archive.Close()
	if status, _, body = e.raw(put, "/files/content?path=hostile.zip", &hostile); status != 200 {
		t.Fatalf("upload: %s", body)
	}
	controltest.Refuse(t, operator, "archive_invalid", post, files+"/extract", object{"path": "hostile.zip"})

	// Files of the release.
	edit := object{"path": "settings.txt", "content": "level=2\n", "replace": true}
	controltest.Refuse(t, operator, "path_managed", put, files+"/text", edit)
	edit["managed"] = true
	controltest.Expect[any](t, operator, 200, put, files+"/text", edit)
	e.until("the edit is reported as drift", 20*time.Second, func() bool {
		drifted := controltest.Expect[generated.Instance](t, e.root, 200, get, e.instance, nil).Observed.Drifted
		return len(drifted) == 1 && drifted[0] == "settings.txt"
	})
	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/policies", object{
		"kind": "publication", "scopeId": e.app, "path": "settings*",
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})
	controltest.Refuse(t, operator, "approval_required", put, files+"/text", edit)
	controltest.Refuse(t, operator, "approval_required", post, files+"/delete", object{"paths": []string{"secret.txt"}, "managed": true})
	controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": "free.txt", "content": "still allowed"})

	var requested, succeeded int
	const count = `SELECT count(*) FILTER (WHERE action = 'file.change_requested'), count(*) FILTER (WHERE action = 'file.written'
		AND outcome = 'succeeded') FROM audits WHERE action LIKE 'file.%'`
	if err := e.near.Pool.QueryRow(t.Context(), count).Scan(&requested, &succeeded); err != nil || requested < 10 || succeeded != 5 {
		t.Errorf("audited %d requests and %d writes: %v", requested, succeeded, err)
	}

	// The application ignores the signal to stop, so its deployment holds the instance for seconds.
	e.publish("two", object{"kind": "variable", "path": "password", "variable": object{"secret": object{"id": e.secret, "version": 1}}}, object{"kind": "workload", "path": "workload", "workload": object{
		"image": "busybox:1.37.0", "command": []string{"sh", "-c", application}, "mount": "/data", "stopSeconds": 13,
		"volumes": []object{{"name": "world", "mount": "/world"}},
	}})
	deployment := e.deploy()
	busy := 0
	e.until("the deployment refuses an edit", time.Minute, func() bool {
		response := operator.Send(t, put, files+"/text", object{"path": "free.txt", "content": "during", "replace": true})
		if response.Status == 409 && strings.Contains(string(response.Body), "instance_busy") {
			busy++
		} else if response.Status != 200 {
			t.Fatalf("an edit during a deployment returned %d: %s", response.Status, response.Body)
		}
		// Reading never waits for a deployment.
		controltest.Expect[any](t, operator, 200, get, files+"/text?path=free.txt", nil)
		return busy > 0
	})
	e.settle(deployment)
	controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": "free.txt", "content": "after", "replace": true})
	if text = controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=settings.txt", nil); text.Content != "level=1\n" {
		t.Errorf("the deployment left the edit in place: %q", text.Content)
	}

	// A token that is revoked during an upload ends it, and nothing is stored.
	created := controltest.Expect[generated.TokenCreated](t, e.root, 201, post, e.prefix+"/tokens", object{"name": "robot"})
	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/grants", object{
		"subjectKind": "token", "subjectId": created.Token.ID, "role": "operator", "scopeId": e.app,
	})
	reader, writer := io.Pipe()
	request, _ := http.NewRequestWithContext(t.Context(), put, e.far.URL+"/api/v1"+files+"/content?path=slow.bin", reader)
	e.far.Bearer(created.Value).Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")
	finished := make(chan string, 1)
	go func() {
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			finished <- err.Error()
			return
		}
		defer response.Body.Close()
		content, _ := io.ReadAll(response.Body)
		finished <- string(content)
	}()
	if _, err := writer.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/tokens/"+created.Token.ID.String(), nil)
	select {
	case result := <-finished:
		if !strings.Contains(result, "unauthenticated") {
			t.Errorf("the revoked upload ended with %s", result)
		}
	case <-time.After(20 * time.Second):
		stacks := make([]byte, 1<<20)
		t.Errorf("the upload went on after its token was revoked\n%s", stacks[:runtime.Stack(stacks, true)])
	}
	_ = writer.Close()
	e.until("the unfinished file is gone", 10*time.Second, func() bool {
		listing := controltest.Expect[generated.FileListing](t, operator, 200, get, files, nil)
		for _, entry := range listing.Entries {
			if entry.Name == "slow.bin" || strings.HasSuffix(entry.Name, ".tmp") {
				return false
			}
		}
		return true
	})
}

func TestFileOperationsAcrossServers(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	operator := e.member("oscar", "operator")
	viewer := e.member("vera", "viewer")
	nora := e.member("nora", "operator")
	files := e.instance + "/files"

	controltest.Expect[any](t, operator, 200, post, files+"/folders", object{"path": "src"})
	controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": "src/a.txt", "content": "alpha needle\nbeta\n"})
	copied := controltest.Expect[generated.FileChange](t, operator, 200, post, files+"/copy", object{"path": "src", "target": "dst"})
	if copied.Changed != 1 || copied.Entry == nil || copied.Entry.Kind != generated.EntryFolder {
		t.Fatalf("copy: %+v", copied)
	}
	if text := controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=dst/a.txt", nil); text.Content != "alpha needle\nbeta\n" {
		t.Errorf("copied text: %+v", text)
	}
	controltest.Refuse(t, operator, "file_exists", post, files+"/copy", object{"path": "src/a.txt", "target": "dst/a.txt"})
	controltest.Expect[any](t, operator, 200, post, files+"/copy", object{"path": "src/a.txt", "target": "dst/a.txt", "replace": true})
	controltest.Refuse(t, operator, "path_invalid", post, files+"/copy", object{"path": "src", "target": "src/inner"})
	controltest.Refuse(t, viewer, "forbidden", post, files+"/copy", object{"path": "src", "target": "viewer"})
	controltest.Refuse(t, viewer, "forbidden", post, files+"/mode", object{"path": "src/a.txt", "mode": 0o600})
	controltest.Refuse(t, viewer, "forbidden", get, files+"/search?name=a", nil)

	mode := controltest.Expect[generated.FileChange](t, operator, 200, post, files+"/mode", object{"path": "dst/a.txt", "mode": 0o600})
	if mode.Changed != 1 || mode.Entry == nil {
		t.Fatalf("mode: %+v", mode)
	}
	if runtime.GOOS != "windows" && mode.Entry.Mode != 0o600 {
		t.Errorf("mode = %o", mode.Entry.Mode)
	}
	controltest.Refuse(t, operator, "mode_invalid", post, files+"/mode", object{"path": "src/a.txt", "mode": 0o1000})
	controltest.Refuse(t, operator, "path_invalid", post, files+"/mode", object{"path": ".", "mode": 0o700})

	// A remote fetch is checked before any request reaches the agent, and the agent refuses internal addresses.
	controltest.Refuse(t, operator, "url_scheme", post, files+"/fetch", object{"url": "file:///etc/passwd", "path": "x"})
	controltest.Refuse(t, operator, "url_credentials", post, files+"/fetch", object{
		"url": "http://user:pass@example.com/x", "path": "x",
	})
	controltest.Refuse(t, operator, "address_forbidden", post, files+"/fetch", object{
		"url": "http://127.0.0.1/x", "path": "x",
	})
	controltest.Refuse(t, operator, "url_invalid", post, files+"/fetch", object{"url": "not a url", "path": "x"})
	controltest.Refuse(t, viewer, "forbidden", post, files+"/fetch", object{
		"url": "http://example.invalid/x", "path": "fetched.bin",
	})
	refusedFetch := controltest.Refuse(t, operator, "address_forbidden", post, files+"/fetch", object{
		"url": "http://localhost:1/secret-path?token=secret-token", "path": "fetched.bin",
	})
	if strings.Contains(refusedFetch.Message, "secret-token") || strings.Contains(refusedFetch.Message, "localhost") {
		t.Errorf("a refusal repeated the address: %q", refusedFetch.Message)
	}
	if audits := string(e.root.Send(t, get, e.prefix+"/audit?action=file.change_requested&outcome=succeeded", nil).Body); !strings.Contains(audits, `"url":"http://localhost:1"`) ||
		strings.Contains(audits, "secret-token") || strings.Contains(audits, "secret-path") {
		t.Errorf("fetch audit: %s", audits)
	}

	controltest.Refuse(t, operator, "path_managed", post, files+"/copy", object{"path": "settings.txt", "target": "settings-copy.txt"})
	controltest.Expect[any](t, operator, 200, post, files+"/copy", object{
		"path": "settings.txt", "target": "settings-copy.txt", "managed": true,
	})
	controltest.Refuse(t, operator, "secret_protected", post, files+"/copy", object{"path": "secret.txt", "target": "secret-copy.txt", "managed": true})
	controltest.Refuse(t, operator, "path_managed", post, files+"/mode", object{"path": "settings.txt", "mode": 0o640})
	controltest.Expect[any](t, operator, 200, post, files+"/mode", object{"path": "settings.txt", "mode": 0o640, "managed": true})

	found := controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?name=a.txt", nil)
	paths := map[string]generated.FileMatch{}
	for _, match := range found.Matches {
		paths[match.Path] = match
	}
	if _, ok := paths["src/a.txt"]; !ok || found.Scanned == 0 {
		t.Errorf("name search: %+v", found)
	}
	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?content=NEEDLE", nil)
	if len(found.Matches) < 2 || found.Matches[0].Lines == nil || (*found.Matches[0].Lines)[0].Number != 1 ||
		!strings.Contains((*found.Matches[0].Lines)[0].Text, "alpha needle") {
		t.Errorf("content search: %+v", found)
	}
	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?content=hunter-two-three", nil)
	if len(found.Matches) != 0 || found.Skipped == 0 {
		t.Errorf("secret content search: %+v", found)
	}
	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?name=secret.txt", nil)
	if len(found.Matches) != 1 || !found.Matches[0].Entry.Rendered || found.Matches[0].Lines != nil {
		t.Errorf("secret name search: %+v", found)
	}
	controltest.Refuse(t, operator, "invalid_request", get, files+"/search", nil)
	controltest.Refuse(t, operator, "filter_invalid", get, files+"/search?minSize=2&maxSize=1", nil)

	controltest.Expect[any](t, operator, 200, put, files+"/text?volume=world", object{"path": "v.txt", "content": "volume needle\n"})
	controltest.Expect[any](t, operator, 200, post, files+"/copy?volume=world", object{"path": "v.txt", "target": "v2.txt"})
	controltest.Expect[any](t, operator, 200, post, files+"/mode?volume=world", object{"path": "v2.txt", "mode": 0o600})
	found = controltest.Expect[generated.FileSearchResult](t, operator, 200, get, files+"/search?volume=world&content=needle", nil)
	if len(found.Matches) != 2 {
		t.Errorf("volume search: %+v", found)
	}
	if audits := string(e.root.Send(t, get, e.prefix+"/audit?action=file.searched&outcome=succeeded", nil).Body); !strings.Contains(audits, `"volume":"world"`) ||
		strings.Contains(audits, "needle") || strings.Contains(audits, "hunter-two-three") {
		t.Errorf("search audit: %s", audits)
	}
	for _, action := range []string{"file.copied", "file.mode_changed", "file.searched"} {
		if e.audited(action) == 0 {
			t.Errorf("%s was not audited", action)
		}
	}

	controltest.Expect[any](t, e.root, 201, post, e.prefix+"/policies", object{
		"kind": "publication", "scopeId": e.app, "path": "settings*",
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})
	controltest.Refuse(t, operator, "approval_required", post, files+"/copy", object{
		"path": "settings.txt", "target": "settings-again.txt", "managed": true,
	})
	controltest.Refuse(t, operator, "approval_required", post, files+"/mode", object{
		"path": "settings.txt", "mode": 0o600, "managed": true,
	})
	controltest.Refuse(t, operator, "approval_required", post, files+"/fetch", object{
		"url": "http://example.invalid/x", "path": "settings.txt", "managed": true,
	})

	// An administrative hold refuses a fetch before the source is contacted, and releasing it allows access again.
	instanceID := uuid.MustParse(e.instance[strings.LastIndex(e.instance, "/")+1:])
	hold := controltest.Expect[generated.Hold](t, e.root, 201, post, e.prefix+"/holds", object{
		"instanceId": instanceID, "reason": "investigation",
	})
	controltest.Refuse(t, operator, "instance_held", post, files+"/fetch", object{
		"url": "http://example.invalid/x", "path": "held.bin",
	})
	controltest.Expect[any](t, e.root, 200, post, e.prefix+"/holds/"+hold.ID.String()+"/release", object{})

	// Withdrawing the grant ends access to every file operation at once.
	grants := controltest.Expect[generated.GrantPage](t, e.root, 200, get, e.prefix+"/grants", nil)
	for _, grant := range grants.Items {
		if grant.Role == "operator" {
			controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/grants/"+grant.ID.String(), nil)
		}
	}
	for _, call := range []struct {
		method string
		path   string
		body   any
	}{
		{get, files + "/search?name=a", nil},
		{post, files + "/copy", object{"path": "src/a.txt", "target": "denied.txt"}},
		{post, files + "/mode", object{"path": "src/a.txt", "mode": 0o644}},
		{post, files + "/fetch", object{"url": "http://example.invalid/x", "path": "denied.bin"}},
	} {
		controltest.Refuse(t, nora, "not_found", call.method, call.path, call.body)
	}
}

func TestReplicasWithoutAddressSaySo(t *testing.T) {
	e := build(t)
	e.until("the channel is recorded", 30*time.Second, func() bool {
		return e.root.Send(e, get, e.instance+"/files", nil).Status == 503 && strings.Contains(
			string(e.root.Send(e, get, e.instance+"/files", nil).Body), "channel_elsewhere")
	})
	direct := *e.root
	direct.URL = e.near.URL
	direct.Origin = e.near.URL
	controltest.Expect[any](t, &direct, 200, get, e.instance+"/files", nil)

	// A revoked agent loses its channel, not only its next request.
	agents := controltest.Expect[generated.AgentPage](t, e.root, 200, get, e.prefix+"/agents", nil)
	id := agents.Items[0].ID.String()
	controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/agents/"+id, nil)
	e.until("the channel closes", 15*time.Second, func() bool {
		return strings.Contains(string(direct.Send(t, get, e.instance+"/files", nil).Body), "agent_unreachable")
	})
}

func TestReplicaEndpointNeedsSignature(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	control := controltest.Start(t, advertise)
	now := strconv.FormatInt(time.Now().Unix(), 10)
	for _, proof := range []string{
		"", "x", now + " nonce " + uuid.NewString() + " " + uuid.NewString() + " " + strings.Repeat("00", 32),
	} {
		//nolint:bodyclose // The library closes the body of a refusal.
		_, response, err := websocket.Dial(t.Context(), control.URL+sessions.PathReplica, &websocket.DialOptions{
			HTTPHeader: http.Header{"Runtime-Replica": {proof}},
		})
		if err == nil || response == nil || response.StatusCode != 401 {
			t.Errorf("proof %q: %v %v", proof, response, err)
		}
	}
}

// remove deletes what the agent leaves in Docker when it stops.
// container returns the ID of the instance's container.
func (e *estate) container() string {
	e.Helper()
	id := e.instance[strings.LastIndex(e.instance, "/")+1:]
	output, err := exec.Command("docker", "ps", "-q", "--filter", "label=com.vontask.runtime.instance="+id).Output()
	if err != nil {
		e.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

// recite logs the end of what the engine recorded of every container of the agent.
func (e *estate) recite(count int) {
	var id string
	if err := e.near.Pool.QueryRow(context.Background(), "SELECT id FROM agents").Scan(&id); err != nil {
		e.Error(err)
		return
	}
	found, err := exec.Command("docker", "container", "ls", "-aq", "--filter", "label=com.vontask.runtime.agent="+id).Output()
	if err != nil {
		e.Error(err)
	}
	for name := range strings.FieldsSeq(string(found)) {
		output, err := exec.Command("docker", "logs", "--timestamps", "--tail", strconv.Itoa(count), name).CombinedOutput()
		e.Logf("container %s: %v\n%s", name, err, output)
	}
}

func (e *estate) remove() {
	var id string
	if err := e.near.Pool.QueryRow(context.Background(), "SELECT id FROM agents").Scan(&id); err != nil {
		e.Error(err)
		return
	}
	for _, kind := range [][]string{{"container", "ls", "-aq"}, {"network", "ls", "-q"}} {
		found, err := exec.Command("docker", append(kind, "--filter", "label=com.vontask.runtime.agent="+id)...).Output()
		if err != nil {
			e.Error(err)
		}
		for name := range strings.FieldsSeq(string(found)) {
			arguments := []string{kind[0], "rm", "-f", name}
			if output, err := exec.Command("docker", arguments...).CombinedOutput(); err != nil {
				e.Errorf("%v: %s", err, output)
			}
		}
	}
}
