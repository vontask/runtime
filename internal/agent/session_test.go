package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent/console"
	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
	"github.com/vontask/runtime/internal/release"
)

// speaker is an engine whose applications have a console.
type speaker struct {
	*engine
	mutex    sync.Mutex
	written  []protocol.Line
	consumed int
	changed  chan struct{}
	heard    []string
}

func (fake *speaker) Send(_ context.Context, _, line string) error {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.heard = append(fake.heard, line)
	return nil
}

func (fake *speaker) say(count int, text string) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	for range count {
		at := time.Unix(1_800_000_000, int64(len(fake.written)))
		fake.written = append(fake.written, protocol.Line{At: at, Stream: "stdout", Text: text})
	}
	close(fake.changed)
	fake.changed = make(chan struct{})
}

func (fake *speaker) Follow(ctx context.Context, _ string, after time.Time, tell func(protocol.Line) error) error {
	for index := 0; ; {
		fake.mutex.Lock()
		lines, changed := fake.written[index:], fake.changed
		fake.mutex.Unlock()
		for _, line := range lines {
			if !line.At.Before(after) {
				if err := tell(line); err != nil {
					return err
				}
			}
		}
		index += len(lines)
		fake.mutex.Lock()
		fake.consumed = index
		fake.mutex.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// host is the control plane's end of the channel.
type host struct {
	*rig
	speaker *speaker
	mutex   sync.Mutex
	link    *channel.Link
}

func newHost(t *testing.T) *host {
	r := newRig(t)
	h := &host{rig: r, speaker: &speaker{engine: r.engine, changed: make(chan struct{})}}
	r.provider = h.speaker
	r.plane.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != protocol.PathSessions {
			r.plane.ServeHTTP(w, request)
			return
		}
		if release.HashContent([]byte(strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer "))) != r.plane.owner {
			t.Error("the channel was opened without the agent's credential")
		}
		socket, err := channel.Accept(w, request)
		if err != nil {
			t.Error(err)
			return
		}
		link := channel.New(socket, 1000, channel.NewBudget(1<<30), nil)
		h.mutex.Lock()
		h.link = link
		h.mutex.Unlock()
		_ = link.Run(context.Background())
	})
	t.Cleanup(func() {
		if link := h.current(); link != nil {
			link.Close()
		}
	})
	return h
}

func (h *host) current() *channel.Link {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	return h.link
}

func (h *host) connected() {
	h.t.Helper()
	h.until("the channel is open", func() bool {
		link := h.current()
		if link == nil {
			return false
		}
		select {
		case <-link.Done():
			return false
		default:
			return true
		}
	})
}

func (h *host) session(access protocol.Access) protocol.Session {
	return protocol.Session{
		ID: uuid.NewString(), AgentID: identity, InstanceID: "i1", Placement: 1, Access: access,
		ExpiresAt: h.clock.Now().Add(10 * 365 * 24 * time.Hour),
	}
}

func (h *host) open(session protocol.Session) *channel.Stream {
	h.t.Helper()
	stream, err := h.current().Open(context.Background(), session)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(stream.Close)
	return stream
}

func (h *host) file(request protocol.FileRequest, content string, change func(*protocol.Session)) (protocol.FileReply, string, error) {
	h.t.Helper()
	access := protocol.AccessFileWrite
	if request.Action == protocol.FileList || request.Action == protocol.FileRead ||
		request.Action == protocol.FileSearch {
		access = protocol.AccessFileRead
	}
	session := h.session(access)
	session.File = &request
	if change != nil {
		change(&session)
	}
	stream := h.open(session)
	defer stream.Close()
	if _, err := io.WriteString(stream, content); err != nil {
		return protocol.FileReply{}, "", err
	}
	_ = stream.Finish()
	var reply protocol.FileReply
	if err := channel.ReadMessage(stream, &reply); err != nil {
		return reply, "", err
	}
	rest, err := io.ReadAll(stream)
	return reply, string(rest), err
}

func refused(t *testing.T, code string, err error) {
	t.Helper()
	var fault *channel.Fault
	if !errors.As(err, &fault) || fault.Code != code {
		t.Errorf("err = %v, want %s", err, code)
	}
}

func TestSessionConsoleMasksBeforeRecording(t *testing.T) {
	h := newHost(t)
	stop := h.start()

	succeed(t, h.deploy("o1", h.release("r1", "a", "x: ${password}")))
	h.connected()

	for _, text := range []string{"begin hun", "te", "r2 end", "aHVud", "GVyMg==", "done"} {
		h.speaker.say(1, text)
	}

	h.until("redacted output is recorded", func() bool {
		return h.stored("done")
	})

	session := h.session(protocol.AccessConsoleRead)

	session.Console = &protocol.ConsoleRequest{Tail: 10}

	var output protocol.Output

	if err := channel.ReadMessage(h.open(session), &output); err != nil {
		t.Fatal(err)
	}

	var lines []string

	for _, line := range output.Lines {
		lines = append(lines, line.Text)
	}

	equal(t, "filtered history", lines, []string{
		"begin [redacted]", "[redacted]", "[redacted] end", "[redacted]", "[redacted]", "done",
	})

	stop()

	if h.stored("begin hun") || h.stored("GVyMg==") {
		t.Fatal("a console record contains part of the credential")
	}
}

func TestConsoleOverlappingAndShortSecrets(t *testing.T) {
	filter := newFilter([]string{"ababa", "!", ""})
	line := protocol.Line{Text: "abababa!"}

	filter.apply(&line)

	if line.Text != "[redacted]" {
		t.Fatal("overlapping or short credentials survived filtering")
	}
}

func TestSessionConsole(t *testing.T) {
	h := newHost(t)
	stop := h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "x: ${password}")))
	h.connected()
	h.speaker.say(3, "Hello")
	session := h.session(protocol.AccessConsoleRead)
	session.Console = &protocol.ConsoleRequest{Tail: 2, Follow: true}
	h.until("the output is recorded", func() bool {
		return h.occupied() > 60
	})
	stream := h.open(session)
	var output protocol.Output
	if err := channel.ReadMessage(stream, &output); err != nil || len(output.Lines) != 2 || !output.Earlier {
		t.Fatalf("output = %+v, %v", output, err)
	}
	h.speaker.say(1, "again")
	var next protocol.Output
	if err := channel.ReadMessage(stream, &next); err != nil || next.Lines[0].Text != "again" || next.Lost {
		t.Fatalf("output = %+v, %v", next, err)
	}
	// The channel is lost. A new session continues where the last one stopped, and the deployment is unaffected.
	h.current().Close()
	h.speaker.say(1, "missed")
	h.connected()
	session.Console = &protocol.ConsoleRequest{After: &next.Next, Follow: true}
	if err := channel.ReadMessage(h.open(session), &output); err != nil || len(output.Lines) != 1 || output.Lines[0].Text != "missed" {
		t.Fatalf("output = %+v, %v", output, err)
	}
	session = h.session(protocol.AccessConsoleWrite)
	for line, code := range map[string]string{"stop now": "", "two\nlines": codeInvalid, "": codeInvalid} {
		session.Console = &protocol.ConsoleRequest{Command: line}
		err := channel.ReadMessage(h.open(session), &struct{}{})
		if code == "" && err != nil {
			t.Error(err)
		} else if code != "" {
			refused(t, code, err)
		}
	}
	equal(t, "commands", h.speaker.heard, []string{"stop now"})
	before := h.current()
	stop()
	if h.stored("stop now") {
		t.Error("a command was stored on the machine")
	}
	h.start()
	// The old link can still look open for a moment after the agent stopped.
	h.until("the channel is open again", func() bool { return h.current() != before })
	h.connected()
	h.speaker.say(1, "after a restart")
	h.until("the output after a restart is recorded", func() bool { return h.stored("after a restart") })
	session = h.session(protocol.AccessConsoleRead)
	session.Console = &protocol.ConsoleRequest{Tail: 100}
	stream, err := h.current().Open(context.Background(), session)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := channel.ReadMessage(stream, &output); err != nil {
		t.Fatal(err)
	}
	if len(output.Lines) != 6 {
		t.Fatalf("output after a restart = %+v", output)
	}
}

// occupied returns the size of all recorded output.
func (h *host) occupied() int64 {
	names, _ := filepath.Glob(filepath.Join(h.directory, "filtered-consoles", "*", "*"))
	total := int64(0)
	for _, name := range names {
		if info, err := os.Stat(name); err == nil {
			total += info.Size()
		}
	}
	return total
}

func TestFollowDropsWhatExceedsTheRate(t *testing.T) {
	h := newHost(t)
	log, err := console.Open(t.TempDir(), memory)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	h.speaker.say(10_000, strings.Repeat("x", 1000))
	go func() {
		done <- (&Agent{clock: h.clock}).follow(ctx, h.speaker, "i1", log, func(*protocol.Line) error { return nil })
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		h.speaker.mutex.Lock()
		consumed := h.speaker.consumed
		h.speaker.mutex.Unlock()
		if consumed >= 10_000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the flood to be read")
		}
		runtime.Gosched()
	}
	h.until("the rate allows output again", func() bool {
		h.speaker.say(1, "later")
		found, err := log.Search(nil, "later", 1)
		return err == nil && len(found.Lines) == 1
	})
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	output := protocol.Output{}
	kept, dropped := int64(0), int64(0)
	for {
		if output, err = log.Read(output.Next); err != nil || output.Lost {
			t.Fatal(err, output.Lost)
		}
		if len(output.Lines) == 0 {
			break
		}
		for _, line := range output.Lines {
			dropped += line.Dropped
			if line.Dropped == 0 {
				kept++
			}
		}
	}
	h.speaker.mutex.Lock()
	defer h.speaker.mutex.Unlock()
	// How many lines fit depends on the speed of the machine, but none may go missing uncounted.
	if dropped == 0 || kept+dropped != int64(len(h.speaker.written)) {
		t.Errorf("kept %d and dropped %d of %d lines", kept, dropped, len(h.speaker.written))
	}
}

// stored searches everything the agent keeps.
func (h *host) stored(text string) bool {
	found := strings.Contains(h.logs.String(), text)
	_ = filepath.WalkDir(h.directory, func(name string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			content, _ := os.ReadFile(name)
			found = found || strings.Contains(string(content), text)
		}
		return nil
	})
	return found
}

func TestSessionFloodIsBoundedAndCounted(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "x: ${password}")))
	h.connected()
	session := h.session(protocol.AccessConsoleRead)
	session.Console = &protocol.ConsoleRequest{Follow: true}
	slow := h.open(session)
	var output protocol.Output
	if err := channel.ReadMessage(slow, &output); err != nil {
		t.Fatal(err)
	}
	const written = 60_000
	h.speaker.say(written, strings.Repeat("x", 1000))
	h.until("the flood was handled", func() bool {
		total := h.occupied()
		if total > memory {
			t.Fatalf("the output occupies %d bytes", total)
		}
		return total > swell/2
	})
	h.speaker.say(1, "the end")
	seen, dropped, lost := int64(0), int64(0), false
	for {
		h.clock.advance(time.Second)
		if err := channel.ReadMessage(slow, &output); err != nil {
			t.Fatal(err)
		}
		lost = lost || output.Lost
		for _, line := range output.Lines {
			dropped += line.Dropped
			if line.Dropped == 0 {
				seen++
			}
			if line.Text == "the end" {
				if !lost && seen+dropped < written {
					t.Errorf("seen %d and dropped %d of %d lines, lost = %v", seen, dropped, written, lost)
				}
				return
			}
		}
		h.speaker.say(1, "the end")
	}
}

func TestSessionFiles(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "x: ${password}")))
	h.connected()
	reveal := func(session *protocol.Session) { session.Reveal = true }
	managed := func(session *protocol.Session) { session.Managed = true }
	read := protocol.FileRequest{Action: protocol.FileRead, Path: "app.yml"}
	_, _, err := h.file(read, "", nil)
	refused(t, files.CodeSecret, err)
	if _, content, err := h.file(read, "", reveal); err != nil || content != "x: hunter2" {
		t.Errorf("content = %q, %v", content, err)
	}
	reply, _, err := h.file(protocol.FileRequest{Action: protocol.FileList}, "", nil)
	if err != nil || len(reply.Entries) != 1 || !reply.Entries[0].Managed || !reply.Entries[0].Rendered {
		t.Errorf("reply = %+v, %v", reply, err)
	}
	if reply, _, err = h.file(protocol.FileRequest{Action: protocol.FileWrite, Path: "notes.txt"}, "hello", nil); err != nil ||
		reply.Digest != release.HashContent([]byte("hello")) || reply.Entry == nil || reply.Entry.Size != 5 {
		t.Errorf("reply = %+v, %v", reply, err)
	}
	edit := protocol.FileRequest{Action: protocol.FileWrite, Path: "app.yml", Replace: true}
	_, _, err = h.file(edit, "changed by hand", nil)
	refused(t, files.CodeManaged, err)
	if _, _, err = h.file(edit, "changed by hand", managed); err != nil {
		t.Fatal(err)
	}
	if h.live("i1", "app.yml") != "changed by hand" || h.live("i1", "notes.txt") != "hello" {
		t.Error("the files were not written")
	}
	// The edit is drift at once, and evidence names the session but no unowned file reaches the audit log from here.
	h.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && len(report.Instances[0].Drifted) == 1
	})
	h.until("the change is evidence", h.recorded(protocol.ActionFile+":ended"))
	// A read session cannot write, and an unknown instance is not created.
	session := h.session(protocol.AccessFileRead)
	session.File = &protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"notes.txt"}}
	refused(t, codeInvalid, channel.ReadMessage(h.open(session), &reply))
	for _, change := range []func(*protocol.Session){
		func(session *protocol.Session) { session.InstanceID = "other" },
		func(session *protocol.Session) { session.Placement = 2 },
		func(session *protocol.Session) { session.AgentID = "other" },
		func(session *protocol.Session) { session.ExpiresAt = h.clock.Now().Add(-time.Second) },
	} {
		_, _, err := h.file(protocol.FileRequest{Action: protocol.FileList}, "", change)
		refused(t, codeEnded, err)
	}
	if _, err := os.Stat(filepath.Join(h.directory, "instances", "other")); err == nil {
		t.Error("a session created an instance")
	}
	h.empty()
}

// empty checks that no unfinished file is remembered.
func (h *host) empty() {
	h.t.Helper()
	h.until("nothing is unfinished", func() bool {
		entries, err := os.ReadDir(filepath.Join(h.directory, "sessions"))
		return err == nil && len(entries) == 0
	})
}

func TestSessionChangeDuringDeployment(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	h.connected()
	entered, proceed := make(chan struct{}), make(chan struct{})
	h.engine.with(func() {
		h.engine.onStart = func(context.Context, string) error {
			close(entered)
			<-proceed
			return nil
		}
	})
	h.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: h.release("r2", "b", "two")})
	h.until("the deployment holds the instance", func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	edit := protocol.FileRequest{Action: protocol.FileWrite, Path: "notes.txt", Replace: true}
	_, _, err := h.file(edit, "hello", nil)
	refused(t, codeBusy, err)
	if reply, _, err := h.file(protocol.FileRequest{Action: protocol.FileList}, "", nil); err != nil || len(reply.Entries) != 1 {
		t.Errorf("listing during a deployment: %+v, %v", reply, err)
	}
	close(proceed)
	succeed(t, h.result("o2"))
	if _, _, err := h.file(edit, "hello", nil); err != nil {
		t.Error(err)
	}
	if h.live("i1", "app.yml") != "two" || h.live("i1", "notes.txt") != "hello" {
		t.Error("the files are wrong")
	}
	h.empty()
}

func TestSessionEndsWithItsPlacement(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	h.connected()
	session := h.session(protocol.AccessConsoleRead)
	session.Console = &protocol.ConsoleRequest{Follow: true}
	stream := h.open(session)
	var output protocol.Output
	if err := channel.ReadMessage(stream, &output); err != nil {
		t.Fatal(err)
	}
	h.plane.with(func() { h.plane.fences = []protocol.Fence{{InstanceID: "i1", Placement: 2}} })
	h.until("the session ends", func() bool { return stream.Context().Err() != nil })
	refused(t, codeEnded, channel.ReadMessage(stream, &output))
}

func TestSessionsAreLimitedForEachInstance(t *testing.T) {
	h := newHost(t)
	h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	h.connected()
	session := h.session(protocol.AccessConsoleRead)
	session.Console = &protocol.ConsoleRequest{Follow: true}
	var output protocol.Output
	for range crowd {
		if err := channel.ReadMessage(h.open(session), &output); err != nil {
			t.Fatal(err)
		}
	}
	refused(t, channel.CodeLimit, channel.ReadMessage(h.open(session), &output))
}

func TestUnfinishedFilesAreDeletedAtTheNextStart(t *testing.T) {
	h := newHost(t)
	stop := h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	stop()
	name := ".runtime-session-abc.tmp"
	left := filepath.Join(h.directory, "instances", "i1", "files", name)
	record := filepath.Join(h.directory, "sessions", "x.json")
	if err := errors.Join(os.WriteFile(left, []byte("half"), 0o600),
		os.WriteFile(record, []byte(fmt.Sprintf(`{"instance":"i1","path":%q}`, name)), 0o600)); err != nil {
		t.Fatal(err)
	}
	h.start()
	h.empty()
	if _, err := os.Stat(left); err == nil {
		t.Error("the unfinished file is still there")
	}
}
