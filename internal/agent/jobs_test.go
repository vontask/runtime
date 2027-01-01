package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

// order is a job for the first instance, which may work for a day.
func (h *host) order(request protocol.FileRequest) protocol.Session {
	session := h.session(protocol.AccessFileJob)
	session.File = &request
	session.Until = h.clock.Now().Add(24 * time.Hour)
	return session
}

func (h *host) employ(session protocol.Session) (protocol.JobReport, error) {
	h.t.Helper()
	stream := h.open(session)
	defer stream.Close()
	_ = stream.Finish()
	var report protocol.JobReport
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = channel.ReadMessage(stream, &report)
		h.signals.notify()
	}()
	h.until("the job is answered", func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	return report, err
}

// instruct sends orders and returns what the agent reports about the first of them.
func (h *host) instruct(orders ...protocol.JobOrder) protocol.JobReport {
	h.t.Helper()
	session := protocol.Session{
		ID: "orders", AgentID: identity, Access: protocol.AccessFileJobs, ExpiresAt: h.clock.Now().Add(time.Hour), Jobs: orders,
	}
	stream := h.open(session)
	defer stream.Close()
	_ = stream.Finish()
	var reply protocol.JobsReply
	if err := channel.ReadMessage(stream, &reply); err != nil {
		h.t.Fatal(err)
	}
	if len(reply.Jobs) == 0 {
		return protocol.JobReport{}
	}
	return reply.Jobs[0]
}

func (h *host) lease(id string) protocol.JobOrder {
	return protocol.JobOrder{ID: id, ExpiresAt: h.clock.Now().Add(365 * 24 * time.Hour)}
}

func (h *host) finished(order protocol.JobOrder) protocol.JobReport {
	h.t.Helper()
	var report protocol.JobReport
	h.until("the job has ended", func() bool {
		report = h.instruct(order)
		return report.State.Ended()
	})
	return report
}

func (h *host) put(names ...string) {
	h.t.Helper()
	for _, name := range names {
		target := filepath.Join(h.directory, "instances", "i1", "files", filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(target), 0o755), os.WriteFile(target, []byte(name), 0o600)); err != nil {
			h.t.Fatal(err)
		}
	}
}

// present lists every file of the instance that is not the release's, hidden ones included.
func (h *host) present() string {
	h.t.Helper()
	root := filepath.Join(h.directory, "instances", "i1", "files")
	var names []string
	err := filepath.WalkDir(root, func(location string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(root, location)
		if name != "app.yml" {
			names = append(names, filepath.ToSlash(name))
		}
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.Join(names, " ")
}

// leave writes the record that an agent which was killed in the middle of a job would find.
func (h *host) leave(session protocol.Session, change func(*jobRecord)) {
	h.t.Helper()
	record := jobRecord{
		Session: session, Accepted: h.clock.Now(),
		Report: protocol.JobReport{ID: session.ID, State: protocol.JobRunning, StartedAt: h.clock.Now()},
	}
	change(&record)
	content, err := json.Marshal(record)
	if err == nil {
		err = os.WriteFile(filepath.Join(h.directory, "jobs", session.ID+".json"), content, 0o600)
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) journal(id string) string {
	content, _ := os.ReadFile(filepath.Join(h.directory, "jobs", id+".json"))
	return string(content)
}

func deployed(t *testing.T) (*host, func()) {
	h := newHost(t)
	stop := h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	h.connected()
	return h, stop
}

func TestJobsChangeFilesAndAreForgotten(t *testing.T) {
	h, _ := deployed(t)
	h.put("world/a", "world/deep/b", "notes.txt")

	copying := h.order(protocol.FileRequest{Action: protocol.FileCopy, Path: "world", Target: "copy"})
	report, err := h.employ(copying)
	if err != nil {
		t.Fatal(err)
	}
	report = h.finished(h.lease(copying.ID))
	if report.State != protocol.JobSucceeded || report.Changed != 2 || report.Result != "copy" || report.Partial ||
		report.Items != 4 || report.TotalItems == nil || *report.TotalItems != 4 || report.Bytes != 19 {
		t.Errorf("copy: %+v", report)
	}

	// A repeated request finds the same job, and does not copy again.
	if again, err := h.employ(copying); err != nil || again.State != protocol.JobSucceeded {
		t.Errorf("repeated: %+v, %v", again, err)
	}

	deleting := h.order(protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"world", "notes.txt"}})
	if _, err := h.employ(deleting); err != nil {
		t.Fatal(err)
	}
	if report = h.finished(h.lease(deleting.ID)); report.State != protocol.JobSucceeded || report.Changed != 2 {
		t.Errorf("deletion: %+v", report)
	}
	if found := h.present(); found != "copy/a copy/deep/b" {
		t.Errorf("files: %s", found)
	}

	h.instruct(protocol.JobOrder{ID: copying.ID, Forget: true})
	if report = h.instruct(h.lease(copying.ID)); report.State != protocol.JobUnknown || h.journal(copying.ID) != "" {
		t.Errorf("forgotten: %+v", report)
	}

	refusing := h.order(protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"app.yml"}})
	if _, err := h.employ(refusing); err != nil {
		t.Fatal(err)
	}
	if report = h.finished(h.lease(refusing.ID)); report.State != protocol.JobFailed || report.Code != files.CodeManaged ||
		report.Partial {
		t.Errorf("managed: %+v", report)
	}

	stale := h.order(protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"copy"}})
	stale.Placement = 2
	_, err = h.employ(stale)
	refused(t, codeEnded, err)
}

// source serves a file whose second half waits until proceed is closed.
func source(t *testing.T, proceed chan struct{}) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("first"))
		_ = http.NewResponseController(w).Flush()
		select {
		case <-proceed:
			_, _ = w.Write([]byte("other"))
		case <-request.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	return server.URL + "/world.bin?token=private-token"
}

func TestJobsStopAndContinueAfterARestart(t *testing.T) {
	h := newHost(t)
	h.fetch = outbound.NewClient(func(address netip.Addr) bool { return address.IsLoopback() })
	stop := h.start()
	succeed(t, h.deploy("o1", h.release("r1", "a", "one")))
	h.connected()
	proceed := make(chan struct{})
	address := source(t, proceed)

	halfway := func(session protocol.Session) {
		if _, err := h.employ(session); err != nil {
			t.Fatal(err)
		}
		h.until("half the file has arrived", func() bool {
			report := h.instruct(h.lease(session.ID))
			return report.State == protocol.JobRunning && report.Bytes == 5 && report.TotalBytes != nil && *report.TotalBytes == 10
		})
	}

	cancelled := h.order(protocol.FileRequest{Action: protocol.FileFetch, URL: address, Path: "cancelled.bin"})
	halfway(cancelled)
	order := h.lease(cancelled.ID)
	order.Stop = protocol.JobStop
	if report := h.finished(order); report.State != protocol.JobCancelled || report.Code != "" || report.Partial {
		t.Errorf("cancelled: %+v", report)
	}
	if found := h.present(); found != "" {
		t.Errorf("left behind: %s", found)
	}

	// Access that was withdrawn is reported with its reason.
	withdrawn := h.order(protocol.FileRequest{Action: protocol.FileFetch, URL: address, Path: "withdrawn.bin"})
	halfway(withdrawn)
	order = h.lease(withdrawn.ID)
	order.Stop = "forbidden"
	if report := h.finished(order); report.State != protocol.JobCancelled || report.Code != "forbidden" {
		t.Errorf("withdrawn: %+v", report)
	}

	continued := h.order(protocol.FileRequest{Action: protocol.FileFetch, URL: address, Path: "world.bin"})
	halfway(continued)
	before := h.current()
	stop()
	close(proceed)
	h.start()
	h.until("the channel is open again", func() bool { return h.current() != before })
	h.connected()
	report := h.finished(h.lease(continued.ID))
	if report.State != protocol.JobSucceeded || h.live("i1", "world.bin") != "firstother" || h.present() != "world.bin" {
		t.Errorf("continued: %+v, %s", report, h.present())
	}
	for _, id := range []string{cancelled.ID, withdrawn.ID, continued.ID} {
		if record := h.journal(id); record == "" || strings.Contains(record, "private-token") {
			t.Errorf("record: %s", record)
		}
	}
	if strings.Contains(h.logs.String(), "private-token") {
		t.Error("the address was logged")
	}
}

// A job that no one allows to go on never commits, and ends by itself.
func TestJobsWithoutTheControlPlane(t *testing.T) {
	h, stop := deployed(t)
	h.put("a.txt")
	stop()
	waiting := h.order(protocol.FileRequest{Action: protocol.FileCopy, Path: "a.txt", Target: "b.txt"})
	waiting.ExpiresAt = h.clock.Now()
	h.leave(waiting, func(record *jobRecord) { record.Report.State = protocol.JobQueued })
	before := h.current()
	h.start()
	h.until("the channel is open again", func() bool { return h.current() != before })
	h.connected()
	h.pass(time.Minute)
	if report := h.instruct(protocol.JobOrder{ID: waiting.ID}); report.State != protocol.JobQueued || h.present() != "a.txt" {
		t.Errorf("without consent: %+v, %s", report, h.present())
	}
	if report := h.finished(h.lease(waiting.ID)); report.State != protocol.JobSucceeded || h.present() != "a.txt b.txt" {
		t.Errorf("with consent: %+v, %s", report, h.present())
	}
}

func TestInterruptedJobsEndHonestly(t *testing.T) {
	const temporary = ".runtime-session-abc.tmp"
	remove := protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"one", "two"}}
	duplicate := protocol.FileRequest{Action: protocol.FileCopy, Path: "one", Target: "three"}
	aside := func(name string) files.Withdrawn {
		return files.Withdrawn{Path: name, Temporary: ".runtime-session-" + name + ".tmp"}
	}
	for name, test := range map[string]struct {
		request protocol.FileRequest
		files   []string
		change  func(*jobRecord)
		state   protocol.JobState
		code    string
		partial bool
		left    string
	}{
		"before anything was put in place": {
			request: duplicate, files: []string{"one/a", temporary + "/a"},
			change: func(record *jobRecord) { record.Temporary = temporary },
			state:  protocol.JobSucceeded, left: "one/a three/a",
		},
		"before the rename": {
			request: duplicate, files: []string{"one/a", temporary + "/a"},
			change: func(record *jobRecord) { record.Temporary, record.Step = temporary, stepPlacing },
			state:  protocol.JobSucceeded, left: "one/a three/a",
		},
		"after the rename": {
			request: duplicate, files: []string{"one/a", "one/new", "three/a"},
			change: func(record *jobRecord) { record.Temporary, record.Step = temporary, stepPlacing },
			state:  protocol.JobSucceeded, left: "one/a one/new three/a",
		},
		"while files were being extracted": {
			request: protocol.FileRequest{Action: protocol.FileExtract, Path: "x.zip", Target: "out"},
			files:   []string{"x.zip", "out/a", temporary + "/b"},
			change:  func(record *jobRecord) { record.Temporary, record.Step = temporary, stepPlacing },
			state:   protocol.JobFailed, code: protocol.JobUncertain, partial: true, left: "out/a x.zip",
		},
		"while items were being taken out of place": {
			request: remove, files: []string{aside("one").Temporary + "/a", "two/b"},
			change: func(record *jobRecord) {
				record.Step, record.Withdrawn = stepPlacing, []files.Withdrawn{aside("one"), aside("two")}
			},
			state: protocol.JobSucceeded,
		},
		"while items were being erased": {
			request: remove, files: []string{aside("two").Temporary + "/b", "one/recreated"},
			change: func(record *jobRecord) {
				record.Step, record.Withdrawn = stepErasing, []files.Withdrawn{aside("one"), aside("two")}
			},
			state: protocol.JobSucceeded, left: "one/recreated",
		},
		"while items were being put back": {
			request: remove, files: []string{aside("one").Temporary + "/a", "one/recreated"},
			change: func(record *jobRecord) {
				record.Step, record.Withdrawn = stepRestoring, []files.Withdrawn{aside("one"), aside("two")}
				record.Verdict, record.Report.Partial = protocol.JobCancelled, true
			},
			state: protocol.JobCancelled, partial: true, left: "one/recreated one.restored-1/a",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, stop := deployed(t)
			stop()
			h.put(test.files...)
			session := h.order(test.request)
			h.leave(session, test.change)
			before := h.current()
			h.start()
			h.until("the channel is open again", func() bool { return h.current() != before })
			h.connected()
			report := h.finished(h.lease(session.ID))
			if report.State != test.state || report.Code != test.code || report.Partial != test.partial {
				t.Errorf("report: %+v", report)
			}
			if found := h.present(); found != test.left {
				t.Errorf("files: %q, want %q", found, test.left)
			}
		})
	}
}

// Nobody can cancel a deletion at an exact moment from outside, so the work is called directly.
func TestStoppedDeletionPutsTheRestBack(t *testing.T) {
	h, _ := deployed(t)
	h.put("one/a", "one/b", "two/c")
	session := h.order(protocol.FileRequest{Action: protocol.FileDelete, Paths: []string{"one", "two"}})
	session.ExpiresAt = h.clock.Now().Add(-time.Second)
	item, err := h.agent.jobs.add(session, h.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	item.obey(h.lease(session.ID))
	item.activate(true)
	scope, cancel := context.WithCancelCause(context.Background())
	place, err := h.agent.placed(session)
	if err != nil {
		t.Fatal(err)
	}
	options := h.agent.equip(item)
	tree, err := h.agent.inside(place, session, options)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if err := tree.Withdraw(session.File.Paths); err != nil {
		t.Fatal(err)
	}
	if err := tree.Erase(context.Background(), item.snapshot().Withdrawn[1]); err != nil {
		t.Fatal(err)
	}
	cancel(&halt{code: protocol.JobStop})
	change := &change{tree: tree, request: *session.File, clean: func() {}}
	h.agent.finalise(item, h.agent.erase(context.Background(), scope, item, place, change))
	report := item.report()
	if report.State != protocol.JobCancelled || report.Changed != 1 || h.present() != "one/a one/b" {
		t.Errorf("stopped: %+v, %s", report, h.present())
	}
}
