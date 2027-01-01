package sessions_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
)

// plenty is how many files a job works on. How long that takes says nothing, so a gate keeps a job unfinished.
const plenty = 600

// gate holds file jobs after their next item while it is shut. A job that is stopped passes.
type gate struct {
	mutex sync.Mutex
	shut  chan struct{}
}

func (gate *gate) close() {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()
	gate.shut = make(chan struct{})
}

func (gate *gate) open() {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()
	close(gate.shut)
	gate.shut = nil
}

func (gate *gate) pass(ctx context.Context) {
	gate.mutex.Lock()
	shut := gate.shut
	gate.mutex.Unlock()
	if shut == nil {
		return
	}
	select {
	case <-shut:
	case <-ctx.Done():
	}
}

func (e *estate) jobs() string { return e.prefix + "/file-jobs" }

// labour starts a job and requires that the answer does not wait for it.
func (e *estate) labour(caller *controltest.Caller, query string, body object) generated.FileJob {
	e.Helper()
	started := time.Now()
	job := controltest.Expect[generated.FileJob](e, caller, 202, post, e.instance+"/files/jobs"+query, body)
	if taken := time.Since(started); taken > 5*time.Second {
		e.Errorf("starting took %s", taken)
	}
	return job
}

// watched waits until a job is as wanted, and fails when it ends before.
func (e *estate) watched(caller *controltest.Caller, id uuid.UUID, what string, done func(generated.FileJob) bool) generated.FileJob {
	e.Helper()
	var job generated.FileJob
	defer func() {
		if e.Failed() {
			e.Logf("waiting until %s: %s %+v", what, describe(job), job.Phase)
		}
	}()
	e.until(what, 2*time.Minute, func() bool {
		job = controltest.Expect[generated.FileJob](e, caller, 200, get, e.jobs()+"/"+id.String(), nil)
		if done(job) {
			return true
		}
		if job.FinishedAt != nil {
			e.Fatalf("waiting until %s: the job ended: %s", what, describe(job))
		}
		return false
	})
	return job
}

func describe(job generated.FileJob) string {
	code, message := "", ""
	if job.Code != nil {
		code = *job.Code
	}
	if job.Message != nil {
		message = *job.Message
	}
	return fmt.Sprintf("%s %s %s %q partial=%t changed=%d items=%d", job.Action, job.State, code, message, job.Partial, job.Changed, job.Items)
}

func finished(job generated.FileJob) bool { return job.FinishedAt != nil }

func progressing(job generated.FileJob) bool {
	return job.State == generated.FileJobRunning && job.Items > 0
}

func (e *estate) ended(caller *controltest.Caller, id uuid.UUID, state generated.FileJobState) generated.FileJob {
	e.Helper()
	job := e.watched(caller, id, "the job has ended", finished)
	if job.State != state {
		e.Fatalf("the job ended: %s", describe(job))
	}
	return job
}

func (e *estate) place(name string) string {
	return filepath.Join(e.directory, "instances", path.Base(e.instance), "files", filepath.FromSlash(name))
}

// crowd fills a folder of the instance with small files.
func (e *estate) crowd(name string) {
	e.Helper()
	for index := range plenty {
		folder := e.place(fmt.Sprintf("%s/%d", name, index/500))
		if index%500 == 0 {
			if err := os.MkdirAll(folder, 0o755); err != nil {
				e.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprint(index)), []byte("content"), 0o600); err != nil {
			e.Fatal(err)
		}
	}
}

func (e *estate) count(name string) int {
	e.Helper()
	count := 0
	err := filepath.WalkDir(e.place(name), func(_ string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			count++
		}
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		e.Fatal(err)
	}
	return count
}

// clean requires that no unfinished file is left in the instance.
func (e *estate) clean() {
	e.Helper()
	entries, err := os.ReadDir(e.place(""))
	if err != nil {
		e.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".runtime-session-") {
			e.Errorf("%s was left behind", entry.Name())
		}
	}
}

// front passes the agent's connections to one server, which a test replaces as an operator would restart it.
func (e *estate) front() *atomic.Pointer[url.URL] {
	e.Helper()
	target := &atomic.Pointer[url.URL]{}
	direct := func(control *controltest.Control) *url.URL {
		address, err := url.Parse(control.URL)
		if err != nil {
			e.Fatal(err)
		}
		return address
	}
	target.Store(direct(e.near))
	server := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite:      func(request *httputil.ProxyRequest) { request.SetURL(target.Load()) },
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	})
	e.Cleanup(server.Close)
	e.entrance = server.URL
	return target
}

func TestFileJobsOutliveWhatStartedThem(t *testing.T) {
	var target *atomic.Pointer[url.URL]
	e := raise(t, channeltest.Route{}, func(e *estate) { target = e.front() }, advertise)
	e.connected()
	e.crowd("world")
	e.member("olive", "operator")
	operator := e.far.Enter(t, "olive@example.com")

	// The person signs out at once. The job goes on, and is there when the same person returns on another device.
	e.gate.close()
	job := e.labour(operator, "", object{"action": "copy", "path": "world", "target": "first"})
	if job.FinishedAt != nil {
		t.Fatalf("the job is too short to prove anything: %s", describe(job))
	}
	controltest.Expect[any](t, operator, 204, http.MethodDelete, "/sessions/current", nil)
	http.DefaultClient.CloseIdleConnections()
	operator = e.far.Enter(t, "olive@example.com")
	running := e.watched(operator, job.ID, "progress is reported", progressing)
	// A slow machine may not count the files in the time that the agent allows itself. TestFileJobRules requires the
	// total of a smaller job.
	if total := running.TotalItems; total != nil && (*total < plenty || running.Items > *total) || !running.Connected {
		t.Errorf("progress: %+v", running)
	}
	e.gate.open()
	job = e.ended(operator, job.ID, generated.FileJobSucceeded)
	if job.Changed != plenty || e.count("first") != plenty || job.Result == nil || *job.Result != "first" {
		t.Errorf("first: %s", describe(job))
	}

	// Every control plane ends in the middle of a job, and another one finds out how it went.
	e.gate.close()
	job = e.labour(operator, "", object{"action": "copy", "path": "world", "target": "second"})
	e.watched(operator, job.ID, "the second copy has begun", progressing)
	e.far.Stop()
	e.near.Stop()
	e.near = controltest.Join(t, e.near, advertise)
	address, err := url.Parse(e.near.URL)
	if err != nil {
		t.Fatal(err)
	}
	target.Store(address)
	e.far = controltest.Join(t, e.near, advertise)
	operator = e.far.Enter(t, "olive@example.com")
	e.gate.open()
	job = e.ended(operator, job.ID, generated.FileJobSucceeded)
	if job.Changed != plenty || e.count("second") != plenty {
		t.Errorf("second: %s", describe(job))
	}

	// The agent ends in the middle of a job. The copy was not in place yet, so the next start makes it again.
	e.gate.close()
	job = e.labour(operator, "", object{"action": "copy", "path": "world", "target": "third"})
	e.watched(operator, job.ID, "the third copy has begun", progressing)
	e.stop()
	if count := e.count("third"); count != 0 {
		t.Errorf("%d files of an unfinished copy are in place", count)
	}
	e.gate.open()
	e.join()
	job = e.ended(operator, job.ID, generated.FileJobSucceeded)
	if job.Changed != plenty || e.count("third") != plenty {
		t.Errorf("third: %s", describe(job))
	}
	e.clean()

	// Cancelling reaches an agent that is away as soon as it returns.
	e.gate.close()
	job = e.labour(operator, "", object{"action": "copy", "path": "world", "target": "fourth"})
	e.watched(operator, job.ID, "the fourth copy has begun", progressing)
	e.stop()
	job = controltest.Expect[generated.FileJob](t, operator, 202, post, e.jobs()+"/"+job.ID.String()+"/cancel", nil)
	if !job.Cancelling || job.FinishedAt != nil {
		t.Errorf("cancelled while the agent was away: %s", describe(job))
	}
	e.join()
	job = e.ended(operator, job.ID, generated.FileJobCancelled)
	e.gate.open()
	if job.Partial || e.count("fourth") != 0 {
		t.Errorf("fourth: %s", describe(job))
	}
	e.clean()

	e.gate.close()
	job = e.labour(operator, "", object{"action": "delete", "paths": []string{"first", "second"}})
	e.watched(operator, job.ID, "the deletion has begun", progressing)
	e.stop()
	e.gate.open()
	e.join()
	job = e.ended(operator, job.ID, generated.FileJobSucceeded)
	if job.Changed != 2 || e.count("first")+e.count("second") != 0 {
		t.Errorf("deletion: %s", describe(job))
	}
	e.clean()
}

func TestCancelledFileJobsLeaveNothingHalfDone(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	e.crowd("world")
	operator := e.member("olive", "operator")
	viewer := e.member("vera", "viewer")

	// Every job here is held until it is cancelled.
	e.gate.close()
	cancel := func(job generated.FileJob) {
		t.Helper()
		controltest.Refuse(t, viewer, "not_found", post, e.jobs()+"/"+job.ID.String()+"/cancel", nil)
		for range 2 {
			controltest.Expect[any](t, operator, 202, post, e.jobs()+"/"+job.ID.String()+"/cancel", nil)
		}
	}
	for _, body := range []object{
		{"action": "copy", "path": "world", "target": "result"},
		{"action": "compress", "paths": []string{"world"}, "target": "result.zip"},
	} {
		job := e.labour(operator, "", body)
		e.watched(operator, job.ID, "the job has begun", progressing)
		cancel(job)
		job = e.ended(operator, job.ID, generated.FileJobCancelled)
		if job.Partial || job.Result != nil || job.Cancelling {
			t.Errorf("cancelled: %s", describe(job))
		}
		if e.count("result")+e.count("result.zip") != 0 {
			t.Errorf("%s left a result", job.Action)
		}
		controltest.Refuse(t, operator, "file_job_finished", post, e.jobs()+"/"+job.ID.String()+"/cancel", nil)
		e.clean()
	}

	// What a cancelled deletion has not erased yet is back in its place, and the record says that something is gone.
	job := e.labour(operator, "", object{"action": "delete", "paths": []string{"world"}})
	e.watched(operator, job.ID, "the deletion erases", func(job generated.FileJob) bool {
		return progressing(job) && job.Phase != nil && *job.Phase == generated.FileJobErasing
	})
	cancel(job)
	job = e.ended(operator, job.ID, generated.FileJobCancelled)
	left := e.count("world")
	if !job.Partial || left == 0 || left >= plenty {
		t.Errorf("deletion: %s, %d files left", describe(job), left)
	}
	e.clean()

	if e.audited("file.cancel_requested") != 3 {
		t.Errorf("%d cancellations were audited", e.audited("file.cancel_requested"))
	}
	audits := string(e.root.Send(t, get, e.prefix+"/audit?action=file.deleted&outcome=failed", nil).Body)
	if !strings.Contains(audits, `"code":"cancelled"`) || !strings.Contains(audits, `"partial":true`) ||
		!strings.Contains(audits, "olive") {
		t.Errorf("audit: %s", audits)
	}
}

func TestFileJobRules(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	operator := e.member("olive", "operator")
	other := e.member("oscar", "operator")
	viewer := e.member("vera", "viewer")
	files := e.instance + "/files"
	start := files + "/jobs"
	instance := path.Base(e.instance)
	for _, name := range []string{"a.txt", "b.txt", "private.txt"} {
		controltest.Expect[any](t, operator, 200, put, files+"/text", object{"path": name, "content": name})
	}

	// Requests are checked before anything is recorded.
	for _, body := range []object{
		{"action": "delete"}, {"action": "delete", "paths": []string{"a.txt"}, "target": "x"},
		{"action": "copy", "path": "a.txt"}, {"action": "move", "path": "a.txt", "target": "x"},
		{"action": "delete", "paths": []string{"a\x00"}},
	} {
		controltest.Refuse(t, operator, "invalid_request", post, start, body)
	}
	remove := object{"action": "delete", "paths": []string{"a.txt"}}
	controltest.Refuse(t, viewer, "forbidden", post, start, remove)
	controltest.Refuse(t, operator, "url_credentials", post, start, object{
		"action": "fetch", "url": "http://user:pass@example.com/x", "path": "x",
	})

	// A repeated key returns the same job, and another request with it is refused.
	keyed := *operator
	keyed.Header = http.Header{"Idempotency-Key": {"once"}}
	duplicate := object{"action": "copy", "path": "a.txt", "target": "copy.txt"}
	first := controltest.Expect[generated.FileJob](t, &keyed, 202, post, start, duplicate)
	job := e.ended(operator, first.ID, generated.FileJobSucceeded)
	if job.Author.Name != "olive" || job.Digest != nil || job.TotalItems == nil {
		t.Errorf("copy: %+v", job)
	}
	if second := controltest.Expect[generated.FileJob](t, &keyed, 202, post, start, duplicate); second.ID != first.ID ||
		second.State != generated.FileJobSucceeded {
		t.Errorf("repeated: %s", describe(second))
	}
	controltest.Refuse(t, &keyed, "idempotency_mismatch", post, start, remove)

	// The address of a fetch is not kept, whatever becomes of it.
	address := "http://localhost:1/secret-path?token=secret-token"
	job = e.labour(operator, "", object{"action": "fetch", "url": address, "path": "fetched.bin"})
	job = e.ended(operator, job.ID, generated.FileJobFailed)
	if job.Code == nil || *job.Code != "address_forbidden" || job.Source == nil || *job.Source != "http://localhost:1" {
		t.Errorf("fetch: %s", describe(job))
	}
	var hidden bool
	err := e.near.Pool.QueryRow(t.Context(), `SELECT bool_or(row_to_json(j)::text ~ 'secret-(path|token)') FROM file_jobs j`).Scan(&hidden)
	if err != nil || hidden {
		t.Errorf("the address is stored: %t, %v", hidden, err)
	}
	err = filepath.WalkDir(filepath.Join(e.directory, "jobs"), func(location string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil //nolint:nilerr // The agent deletes records meanwhile.
		}
		if content, _ := os.ReadFile(location); strings.Contains(string(content), "secret-token") {
			t.Error("the agent still has the address")
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	e.until("the agent has forgotten its jobs", 20*time.Second, func() bool {
		entries, err := os.ReadDir(filepath.Join(e.directory, "jobs"))
		return err == nil && len(entries) == 0
	})

	// Managed files need their own confirmation, and a volume is worked on like the live files.
	job = e.labour(operator, "", object{"action": "delete", "paths": []string{"settings.txt"}})
	if job = e.ended(operator, job.ID, generated.FileJobFailed); job.Code == nil || *job.Code != "path_managed" {
		t.Errorf("managed: %s", describe(job))
	}
	controltest.Expect[any](t, operator, 200, put, files+"/text?volume=world", object{"path": "v.txt", "content": "v"})
	job = e.labour(operator, "?volume=world", object{"action": "copy", "path": "v.txt", "target": "w.txt"})
	if job = e.ended(operator, job.ID, generated.FileJobSucceeded); job.Volume == nil || *job.Volume != "world" {
		t.Errorf("volume: %+v", job)
	}

	// Everybody who may read the files sees the jobs, in every scope that contains the instance.
	workspace := controltest.Expect[generated.FileJobPage](t, other, 200, get, e.jobs(), nil)
	if len(workspace.Items) != 4 || workspace.Items[0].ID != job.ID {
		t.Errorf("workspace: %d jobs", len(workspace.Items))
	}
	for query, count := range map[string]int{
		"?instanceId=" + instance: 4, "?scopeId=" + e.app.String(): 4, "?environmentId=" + e.stage.String(): 4,
		"?action=copy": 2, "?state=failed": 2, "?state=failed&state=succeeded": 4, "?state=running": 0,
		"?scopeId=" + uuid.NewString(): 0, "?agentId=" + job.AgentID.String() + "&limit=3": 3,
	} {
		if page := controltest.Expect[generated.FileJobPage](t, other, 200, get, e.jobs()+query, nil); len(page.Items) != count {
			t.Errorf("%s: %d jobs, want %d", query, len(page.Items), count)
		}
	}
	page := controltest.Expect[generated.FileJobPage](t, other, 200, get, e.jobs()+"?limit=3", nil)
	page = controltest.Expect[generated.FileJobPage](t, other, 200, get, e.jobs()+"?limit=3&cursor="+*page.NextCursor, nil)
	if len(page.Items) != 1 || page.Items[0].ID != first.ID || page.NextCursor != nil {
		t.Errorf("second page: %+v", page)
	}
	controltest.Refuse(t, other, "not_found", get, e.jobs()+"?groupId="+uuid.NewString(), nil)
	if seen := controltest.Expect[generated.FileJobPage](t, viewer, 200, get, e.jobs(), nil); len(seen.Items) != 0 {
		t.Errorf("a viewer sees %d jobs", len(seen.Items))
	}
	controltest.Refuse(t, viewer, "not_found", get, e.jobs()+"/"+first.ID.String(), nil)

	// A protected path is refused to others, and its name stays hidden from them in the jobs of an exempt person.
	controltest.Protect(t, e.root, e.prefix, object{"scopeId": e.app, "path": "private.txt"})
	protected := object{"action": "copy", "path": "private.txt", "target": "b2.txt"}
	protectedFailure(t, operator, post, start, protected)
	job = e.labour(e.root, "", protected)
	job = e.ended(e.root, job.ID, generated.FileJobSucceeded)
	if job.Path == nil || *job.Path != "private.txt" || job.Concealed {
		t.Errorf("own job: %+v", job)
	}
	response := operator.Send(t, get, e.jobs()+"/"+job.ID.String(), nil)
	if response.Status != 200 || strings.Contains(string(response.Body), "private") ||
		!strings.Contains(string(response.Body), `"concealed":true`) {
		t.Errorf("another person's job: %d %s", response.Status, response.Body)
	}

	// An agent that is too old says so, as does one that is away.
	execute := func(statement string) {
		t.Helper()
		if _, err := e.near.Pool.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	execute("UPDATE agents SET capabilities = array_remove(capabilities, 'file_jobs')")
	controltest.Refuse(t, operator, "agent_unsupported", post, start, remove)
	execute("UPDATE agents SET capabilities = array_append(capabilities, 'file_jobs')")

	hold := controltest.Expect[generated.Hold](t, e.root, 201, post, e.prefix+"/holds", object{
		"instanceId": instance, "reason": "investigation",
	})
	controltest.Refuse(t, operator, "instance_held", post, start, remove)
	controltest.Expect[any](t, e.root, 200, post, e.prefix+"/holds/"+hold.ID.String()+"/release", object{})

	// Jobs whose agent has lost them end, and say whether something may have changed.
	e.stop()
	lost := func(accepted string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := e.near.Pool.Exec(t.Context(), `INSERT INTO file_jobs (id, workspace_id, instance_id, application_id,
			environment_id, agent_id, placement, action, paths, author_kind, author_id, author_name, author, created_at,
			expires_at, accepted_at)
			SELECT $1, workspace_id, instance_id, application_id, environment_id, agent_id, placement, 'delete', '{a.txt}',
				author_kind, author_id, author_name, author, now() - interval '2 minutes', now() + interval '1 day', `+accepted+`
			FROM file_jobs WHERE id = $2`, id, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	never, once := lost("NULL"), lost("now()")
	e.join()
	if job = e.ended(operator, never, generated.FileJobFailed); *job.Code != "not_started" || job.Partial {
		t.Errorf("never accepted: %s", describe(job))
	}
	if job = e.ended(operator, once, generated.FileJobFailed); *job.Code != "outcome_unknown" || !job.Partial {
		t.Errorf("accepted: %s", describe(job))
	}
	if content := controltest.Expect[generated.FileText](t, operator, 200, get, files+"/text?path=a.txt", nil); content.Content != "a.txt" {
		t.Errorf("a.txt: %+v", content)
	}
}

// A job ends when its author loses access, even though nobody cancels it.
func TestFileJobsEndWithTheAccessOfTheirAuthor(t *testing.T) {
	e := build(t, advertise)
	e.connected()
	e.crowd("world")
	operator := e.member("olive", "operator")
	e.gate.close()
	job := e.labour(operator, "", object{"action": "compress", "paths": []string{"world"}, "target": "world.zip"})
	e.watched(operator, job.ID, "the job has begun", progressing)
	for _, grant := range controltest.Expect[generated.GrantPage](t, e.root, 200, get, e.prefix+"/grants", nil).Items {
		if grant.Role == "operator" {
			controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/grants/"+grant.ID.String(), nil)
		}
	}
	job = e.ended(e.root, job.ID, generated.FileJobCancelled)
	if job.Code == nil || *job.Code != "forbidden" || e.count("world.zip") != 0 {
		t.Errorf("ended: %s", describe(job))
	}
	controltest.Refuse(t, operator, "not_found", get, e.jobs()+"/"+job.ID.String(), nil)
	e.clean()
}
