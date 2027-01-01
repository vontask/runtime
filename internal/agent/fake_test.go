package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// identity differs between runs, because an agent removes unused networks that carry its ID, and two runs can share an
// engine.
var identity = "agent-" + uuid.NewString()

// progress lets waits observe work between the test goroutine and the agent without timer sleeps.
type progress struct {
	mutex sync.Mutex
	ready chan struct{}
}

// watch returns a channel that closes when progress is next notified.
func (progress *progress) watch() <-chan struct{} {
	progress.mutex.Lock()
	defer progress.mutex.Unlock()
	if progress.ready == nil {
		progress.ready = make(chan struct{})
	}

	return progress.ready
}

// notify wakes every watcher without blocking its caller.
func (progress *progress) notify() {
	progress.mutex.Lock()
	defer progress.mutex.Unlock()
	if progress.ready != nil {
		close(progress.ready)
		progress.ready = nil
	}
}

type fakeClock struct {
	mutex   sync.Mutex
	now     time.Time
	elapsed time.Duration
	waiters []waiter
	signals *progress
}

type waiter struct {
	at     time.Duration
	signal chan time.Time
}

func (clock *fakeClock) Now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()

	return clock.now
}

func (clock *fakeClock) Elapsed() time.Duration {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()

	return clock.elapsed
}

// adjust changes the system clock without any time passing.
func (clock *fakeClock) adjust(change time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(change)
}

func (clock *fakeClock) After(delay time.Duration) <-chan time.Time {
	clock.mutex.Lock()
	signal := make(chan time.Time, 1)
	clock.waiters = append(clock.waiters, waiter{clock.elapsed + delay, signal})
	signals := clock.signals
	clock.mutex.Unlock()
	if signals != nil {
		signals.notify()
	}

	return signal
}

// clear drops waiters left by an agent that has stopped.
func (clock *fakeClock) clear() {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.waiters = nil
}

func (clock *fakeClock) advance(delay time.Duration) int {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(delay)
	clock.elapsed += delay
	fired := 0
	clock.waiters = slices.DeleteFunc(clock.waiters, func(item waiter) bool {
		if item.at > clock.elapsed {
			return false
		}
		item.signal <- clock.now
		fired++

		return true
	})

	return fired
}

// nextWait returns how long until the earliest registered timer fires.
func (clock *fakeClock) nextWait() (time.Duration, bool) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	if len(clock.waiters) == 0 {
		return 0, false
	}
	earliest := clock.waiters[0].at
	for _, item := range clock.waiters[1:] {
		if item.at < earliest {
			earliest = item.at
		}
	}

	return max(earliest-clock.elapsed, 0), true
}

const headerRun = "X-Test-Run"

// tagged names the run of the agent in every request.
type tagged string

func (run tagged) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set(headerRun, string(run))

	return http.DefaultTransport.RoundTrip(request)
}

// plane is an in-process control plane that enforces attempts the way the real one must.
type plane struct {
	mutex    sync.Mutex
	server   *httptest.Server
	down     bool
	enrolled int
	queue    []protocol.Operation
	attempts map[string]int
	cancel   map[string]bool
	renewals map[string]int
	results  map[string]protocol.Result
	reports  []protocol.Report
	blobs    map[string][]byte
	refusals []string
	auditor  auditor
	// dropped is how many more receipts are lost after the evidence was taken.
	dropped int
	revoked bool
	// order lists accepted requests by kind.
	order  []string
	fences []protocol.Fence
	// lost is how many more enrolments succeed without the agent hearing about it, and owner is the credential used.
	lost    int
	owner   string
	onRenew func()
	// bundle is served as it is, and key is what enrolment pins. announced is the version that verdicts name.
	bundle    *protocol.SignedBundle
	key       string
	announced int64
	observed  []protocol.ObservationBatch
	// bodies holds every observation as it was sent.
	bodies []byte
	// delivered lists credentials, which the plane answers with the status in vault.
	delivered []protocol.SecretDelivery
	vault     int
	// offers lists the live files that the agent offered for upload. The plane says that it has each of them already.
	offers []protocol.UploadOffer
	// forgotten lists paths that receipts leave out.
	forgotten []string
	// gone names the runs of the agent that have ended. A request of theirs can still arrive.
	gone map[string]bool
	// inventories holds the delivered searches. While refusing is set, they are answered with its status.
	inventories []protocol.Inventory
	refusing    int
	signals     *progress
	active      atomic.Int32
	inflight    map[string]bool

	// refusal is the code with which permits are refused, and mute answers such a question with an error.
	refusal string
	mute    bool
}

func newPlane(t *testing.T) *plane {
	fake := &plane{
		attempts: map[string]int{}, cancel: map[string]bool{}, renewals: map[string]int{},
		results: map[string]protocol.Result{}, blobs: map[string][]byte{}, gone: map[string]bool{},
		inflight: map[string]bool{},
	}
	fake.server = httptest.NewServer(fake)
	t.Cleanup(fake.server.Close)

	return fake
}

func (fake *plane) with(change func()) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	change()
}

// occupied reports whether an operation has been claimed but its result is not yet stored.
func (fake *plane) occupied() bool {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()

	return len(fake.inflight) > 0
}

func refuse(writer http.ResponseWriter, status int, code string) {
	writer.WriteHeader(status)
	fmt.Fprintf(writer, `{"error":{"code":%q,"message":"refused","requestId":"r"}}`, code)
}

func (fake *plane) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	fake.active.Add(1)
	defer fake.active.Add(-1)
	if fake.signals != nil {
		defer fake.signals.notify()
	}
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if request.Context().Err() != nil || fake.gone[request.Header.Get(headerRun)] {
		// A claim abandoned by a stopped agent must not take work from the next one. A real server would issue that work
		// again when the lease ends, but this one has no leases.
		return
	}
	if fake.down {
		refuse(writer, http.StatusServiceUnavailable, "unavailable")

		return
	}
	if request.Header.Get(protocol.HeaderVersion) != strconv.Itoa(protocol.Version) {
		refuse(writer, http.StatusBadRequest, codeProtocol)

		return
	}
	if request.URL.Path == protocol.PathEnrol {
		var enrolment protocol.Enrolment
		_ = json.NewDecoder(request.Body).Decode(&enrolment)
		if enrolment.Token != "token" || (fake.enrolled > 0 && enrolment.Credential != fake.owner) {
			refuse(writer, http.StatusUnauthorized, "unauthorised")

			return
		}
		fake.enrolled, fake.owner = 1, enrolment.Credential
		if fake.lost > 0 {
			fake.lost--
			refuse(writer, http.StatusBadGateway, "")

			return
		}
		_ = json.NewEncoder(writer).Encode(protocol.Identity{AgentID: identity, Name: "host", Key: fake.key})

		return
	}
	bearer := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
	if release.HashContent([]byte(bearer)) != fake.owner || fake.revoked {
		refuse(writer, http.StatusUnauthorized, "unauthorised")

		return
	}
	parts := strings.Split(strings.TrimPrefix(request.URL.Path, "/agent/v1/"), "/")
	// Transfers have a claim of their own, which must not pass for a claim of work.
	if parts[0] == "transfers" {
		fake.order = append(fake.order, parts[0])
	} else {
		fake.order = append(fake.order, parts[len(parts)-1])
	}
	switch {
	case request.URL.Path == protocol.PathEvidence:
		var batch protocol.Batch
		_ = json.NewDecoder(request.Body).Decode(&batch)
		receipt := fake.auditor.take(batch)
		if fake.dropped > 0 {
			fake.dropped--
			refuse(writer, http.StatusBadGateway, "")

			return
		}
		_ = json.NewEncoder(writer).Encode(receipt)
	case request.URL.Path == protocol.PathReports:
		var report protocol.Report
		_ = json.NewDecoder(request.Body).Decode(&report)
		fake.reports = append(fake.reports, report)
		_ = json.NewEncoder(writer).Encode(protocol.Verdict{Fenced: fake.fences, Policy: fake.announced})
	case request.URL.Path == protocol.PathInventories:
		var inventory protocol.Inventory
		_ = json.NewDecoder(request.Body).Decode(&inventory)
		if fake.refusing != 0 {
			refuse(writer, fake.refusing, "refused")

			return
		}
		fake.inventories = append(fake.inventories, inventory)
		writer.WriteHeader(http.StatusNoContent)
	case request.URL.Path == protocol.PathPolicies:
		if fake.bundle == nil {
			writer.WriteHeader(http.StatusNoContent)

			return
		}
		_ = json.NewEncoder(writer).Encode(fake.bundle)
	case request.URL.Path == protocol.PathObservations:
		var batch protocol.ObservationBatch
		body, _ := io.ReadAll(request.Body)
		_ = json.Unmarshal(body, &batch)
		fake.observed, fake.bodies = append(fake.observed, batch), append(fake.bodies, body...)
		_ = json.NewEncoder(writer).Encode(fake.accept(batch))
	case request.URL.Path == protocol.PathUploads:
		var offer protocol.UploadOffer
		_ = json.NewDecoder(request.Body).Decode(&offer)
		fake.offers = append(fake.offers, offer)
		_ = json.NewEncoder(writer).Encode(protocol.UploadAnswer{State: protocol.UploadStored})
	case request.URL.Path == protocol.PathSecrets:
		var delivery protocol.SecretDelivery
		_ = json.NewDecoder(request.Body).Decode(&delivery)
		fake.delivered = append(fake.delivered, delivery)
		writer.WriteHeader(cmp.Or(fake.vault, http.StatusNoContent))
	case strings.HasPrefix(request.URL.Path, protocol.PathAssets+"/"):
		digest, content := strings.CutSuffix(strings.TrimPrefix(request.URL.Path, protocol.PathAssets+"/"), "/content")
		if !content {
			_ = json.NewEncoder(writer).Encode(protocol.Location{})

			return
		}
		_, _ = writer.Write(fake.blobs[digest])
	case request.URL.Path == protocol.PathClaims:
		if len(fake.queue) == 0 {
			writer.WriteHeader(http.StatusNoContent)

			return
		}
		operation := fake.queue[0]
		fake.queue = fake.queue[1:]
		fake.attempts[operation.ID] = operation.Attempt
		fake.inflight[operation.ID] = true
		_ = json.NewEncoder(writer).Encode(operation)
	case parts[0] == "blobs":
		content, ok := fake.blobs[parts[1]]
		if !ok {
			refuse(writer, http.StatusNotFound, "not_found")

			return
		}
		_, _ = writer.Write(content)
	case parts[0] == "operations" && parts[2] == "renewals":
		var renewal protocol.Renewal
		_ = json.NewDecoder(request.Body).Decode(&renewal)
		fake.renewals[parts[1]]++
		if fake.onRenew != nil {
			fake.onRenew()
		}
		if renewal.Attempt != fake.attempts[parts[1]] {
			refuse(writer, http.StatusConflict, codeLost)

			return
		}
		directive := protocol.Directive{Cancel: fake.cancel[parts[1]]}
		if fake.mute {
			refuse(writer, http.StatusServiceUnavailable, "unavailable")

			return
		}
		if renewal.Permit {
			directive.Permit = &protocol.Permit{Granted: fake.refusal == "", Code: fake.refusal}
		}
		_ = json.NewEncoder(writer).Encode(directive)
	case parts[0] == "operations" && parts[2] == "results":
		var result protocol.Result
		_ = json.NewDecoder(request.Body).Decode(&result)
		if result.Attempt != fake.attempts[parts[1]] {
			fake.refusals = append(fake.refusals, parts[1])
			refuse(writer, http.StatusConflict, codeLost)

			return
		}
		fake.results[parts[1]] = result
		delete(fake.inflight, parts[1])
		writer.WriteHeader(http.StatusNoContent)
	default:
		refuse(writer, http.StatusNotFound, "not_found")
	}
}

func (fake *plane) accept(batch protocol.ObservationBatch) protocol.ObservationReceipt {
	receipt := protocol.ObservationReceipt{Accepted: []protocol.AcceptedChange{}}
	add := func(item protocol.AcceptedChange) {
		if !slices.Contains(fake.forgotten, item.Path) {
			receipt.Accepted = append(receipt.Accepted, item)
		}
	}
	for _, item := range batch.Observations {
		for _, change := range item.Changes {
			add(protocol.AcceptedChange{InstanceID: item.InstanceID, Path: change.Path, Digest: change.Digest, Form: change.Form})
		}
		for _, path := range item.Settled {
			add(protocol.AcceptedChange{InstanceID: item.InstanceID, Path: path})
		}
	}

	return receipt
}

type process struct {
	spec    Spec
	digest  string
	owner   string
	running bool
	number  int
	started time.Time
	// withdrawn is true while the ports are not published, which a start undoes.
	withdrawn bool
}

// engine is a provider held in memory. Hooks run without its lock so they can block.
type engine struct {
	mutex     sync.Mutex
	clock     Clock
	down      bool
	processes map[string]*process
	log       []string
	signals   *progress
	counter   int
	onPrepare func(context.Context, Spec) error
	onStart   func(context.Context, string) error
	// onEffect runs before and after every change the provider makes.
	onEffect func(string)
	// address is where the ports of every instance answer.
	address    string
	running    int
	concurrent int
}

func (fake *engine) with(change func()) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	change()
}

func (fake *engine) signal() {
	if fake.signals != nil {
		fake.signals.notify()
	}
}

func (*engine) Name() string { return "docker" }

func (*engine) Capabilities() []protocol.Capability { return (&Docker{}).Capabilities() }

func (*engine) Attach(string) {}

func (*engine) Check(release.Manifest) error { return nil }

func (fake *engine) Probe(context.Context) (release.Resources, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if fake.down {
		return release.Resources{}, errors.New("engine down")
	}

	return release.Resources{MemoryBytes: 1000, CPUMillis: 2000}, nil
}

func (fake *engine) List(context.Context) (map[string]Observation, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if fake.down {
		return nil, errors.New("engine down")
	}
	found := map[string]Observation{}
	for id, item := range fake.processes {
		found[id] = item.observation()
	}

	return found, nil
}

func (item *process) observation() Observation {
	state := protocol.StateStopped
	if item.running {
		state = protocol.StateRunning
	}
	started := item.started

	return Observation{Exists: true, Owner: item.owner, State: state, Digest: item.digest, Process: fmt.Sprint(item.number), Started: &started, Ports: item.spec.Workload.Ports}
}

func (fake *engine) Observe(_ context.Context, instance string) (Observation, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if fake.down {
		return Observation{}, errors.New("engine down")
	}
	if item := fake.processes[instance]; item != nil {
		return item.observation(), nil
	}

	return Observation{State: protocol.StateStopped}, nil
}

func (fake *engine) Prepare(ctx context.Context, spec Spec) error {
	fake.mutex.Lock()
	hook := fake.onPrepare
	fake.running++
	fake.concurrent = max(fake.concurrent, fake.running)
	fake.mutex.Unlock()
	defer func() {
		fake.with(func() { fake.running-- })
		fake.signal()
	}()
	fake.signal()
	if hook != nil {
		return hook(ctx, spec)
	}

	return nil
}

func (fake *engine) effect(step string) {
	fake.mutex.Lock()
	hook := fake.onEffect
	fake.mutex.Unlock()
	fake.signal()
	if hook != nil {
		hook("engine:" + step)
	}
	fake.signal()
}

func (fake *engine) Ensure(_ context.Context, spec Spec) error {
	digest, err := spec.Digest()
	if err != nil {
		return err
	}
	fake.effect("ensure")
	fake.with(func() {
		if item := fake.processes[spec.Instance]; item != nil && item.digest == digest {
			return
		}
		fake.log = append(fake.log, "create "+spec.Workload.Image)
		fake.processes[spec.Instance] = &process{spec: spec, digest: digest}
	})
	fake.effect("ensured")

	return nil
}

func (fake *engine) Start(ctx context.Context, instance string) error {
	fake.mutex.Lock()
	hook := fake.onStart
	fake.mutex.Unlock()
	fake.signal()
	if hook != nil {
		if err := hook(ctx, instance); err != nil {
			return err
		}
	}
	fake.effect("start")
	var err error
	fake.with(func() {
		item := fake.processes[instance]
		if item == nil {
			err = errors.New("no container")

			return
		}
		if !item.running {
			fake.counter++
			item.running, item.number, item.started, item.withdrawn = true, fake.counter, fake.clock.Now(), false
			fake.log = append(fake.log, "start "+item.spec.Workload.Image)
		}
	})
	fake.effect("started")

	return err
}

func (fake *engine) Stop(_ context.Context, instance string) error {
	fake.effect("stop")
	var err error
	fake.with(func() {
		if fake.down {
			err = errors.New("engine down")

			return
		}
		if item := fake.processes[instance]; item != nil && item.running {
			item.running = false
			fake.log = append(fake.log, "stop "+item.spec.Workload.Image)
		}
	})
	fake.effect("stopped")

	return err
}

func (fake *engine) Ready(_ context.Context, spec Spec, observation Observation) error {
	if strings.HasPrefix(spec.Workload.Image, "broken") {
		return errors.New("no answer from hunter2")
	}

	return nil
}

func (fake *engine) Reach(context.Context, string, string, Observation) (string, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if fake.address == "" {
		return "", errors.New("no port")
	}

	return fake.address, nil
}

func (fake *engine) Remove(_ context.Context, instance string) error {
	fake.effect("remove")
	fake.with(func() {
		if item := fake.processes[instance]; item != nil {
			delete(fake.processes, instance)
			fake.log = append(fake.log, "remove "+item.spec.Workload.Image)
		}
	})
	fake.effect("removed")

	return nil
}

func (fake *engine) history() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()

	return slices.Clone(fake.log)
}

func (fake *engine) Quarantine(_ context.Context, instance string) error {
	fake.with(func() {
		if item := fake.processes[instance]; item != nil && item.running && !item.withdrawn {
			item.withdrawn = true
			fake.log = append(fake.log, "withdraw "+item.spec.Workload.Image)
		}
	})
	fake.signal()

	return nil
}

func (fake *engine) Readmit(_ context.Context, instance string) error {
	fake.with(func() {
		if item := fake.processes[instance]; item != nil && item.withdrawn {
			item.withdrawn = false
			fake.log = append(fake.log, "publish "+item.spec.Workload.Image)
		}
	})
	fake.signal()

	return nil
}

type rig struct {
	t         *testing.T
	clock     *fakeClock
	plane     *plane
	engine    *engine
	agent     *Agent
	fetch     *outbound.Client
	directory string
	location  string
	logs      *logBuffer
	fault     func(string) error

	// provider replaces engine, and the others are what the machine's operator allows hooks to use.
	provider     Provider
	commands     map[string]string
	destinations []Destination
	metrics      string
	imports      []string
	booted       func() time.Time
	mandate      func(instance string) *protocol.Mandate

	// step is what the clock advances for each real millisecond, and patience ends a wait. Both have defaults.
	step     time.Duration
	patience time.Duration
	signals  *progress
	working  atomic.Int32
	agents   atomic.Int32

	// looping counts the agents whose background loops run.
	looping atomic.Int32
}

func (r *rig) supplied() Provider {
	if r.provider != nil {
		return r.provider
	}

	return r.engine
}

type logBuffer struct {
	mutex   sync.Mutex
	text    strings.Builder
	signals *progress
}

func (buffer *logBuffer) Write(content []byte) (int, error) {
	buffer.mutex.Lock()
	written, err := buffer.text.Write(content)
	signals := buffer.signals
	buffer.mutex.Unlock()
	if signals != nil {
		signals.notify()
	}

	return written, err
}

func (buffer *logBuffer) String() string {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()

	return buffer.text.String()
}

func newRig(t *testing.T) *rig {
	signals := &progress{}
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0), signals: signals}
	plane := newPlane(t)
	plane.signals = signals
	logs := &logBuffer{signals: signals}

	return &rig{
		t: t, clock: clock, plane: plane, directory: t.TempDir(), logs: logs,
		engine:  &engine{clock: clock, processes: map[string]*process{}, signals: signals},
		signals: signals,
	}
}

const (
	// quietWait lets work started by a timer finish before virtual time moves again.
	quietWait = time.Millisecond

	// busyWait bounds how long an active operation can be silent before time steps.
	busyWait = time.Millisecond

	// tailWait lets work begun by the final timer of a pass finish before it returns.
	tailWait = quietWait

	// loopWait bounds how long the loops of an agent may take to set their timers.
	loopWait = 5 * time.Second
)

// waitQuiet reports whether the condition holds, waiting while work remains active up to timeout.
func (r *rig) waitQuiet(watch <-chan struct{}, condition func() bool, timeout time.Duration) bool {
	for {
		if condition() {
			return true
		}
		select {
		case <-watch:
			watch = r.signals.watch()
			continue
		default:
		}
		timer := time.NewTimer(timeout)
		select {
		case <-watch:
			timer.Stop()
			watch = r.signals.watch()
		case <-timer.C:
			if r.working.Load() > 0 {
				continue
			}

			return false
		}
	}
}

// until advances the clock while real I/O settles.
func (r *rig) until(what string, condition func() bool) {
	r.t.Helper()
	limit := time.Now().Add(cmp.Or(r.patience, 30*time.Second))
	step := cmp.Or(r.step, 250*time.Millisecond)
	for {
		if condition() {
			return
		}
		if time.Now().After(limit) {
			r.t.Fatalf("timed out waiting until %s\n%s", what, r.logs)
		}
		busy := r.plane.active.Load() > 0 || r.plane.occupied() || r.working.Load() > 0
		if busy {
			if r.waitQuiet(r.signals.watch(), condition, busyWait) {
				return
			}
			watch := r.signals.watch()
			fired := r.clock.advance(step)
			if fired > 0 && r.waitQuiet(watch, condition, quietWait) {
				return
			}

			continue
		}
		delay := step
		if r.step == 0 {
			var waiting bool
			delay, waiting = r.nextWait()
			if !waiting {
				if r.waitQuiet(r.signals.watch(), condition, quietWait) {
					return
				}
				delay = step
			}
		}
		watch := r.signals.watch()
		fired := r.clock.advance(delay)
		// A fixed step is a pace in real time, which holds while no timer fires as well.
		if (fired > 0 || r.step > 0) && r.waitQuiet(watch, condition, quietWait) {
			return
		}
	}
}

// trip reports agent progress, then runs the test's fault injection when it has one.
func (r *rig) trip(step string) error {
	r.signals.notify()
	if r.fault == nil {
		return nil
	}

	return r.fault(step)
}

// awaitTimers lets a freshly started agent register its first timers so virtual time waits for it.
// nextWait returns how long until the earliest timer fires. The loops of a running agent always include some that wait
// for no longer than peering. A longer wait means that they have not set their timers yet, and skipping ahead would
// then pass an hour at once, so it gives them real time first.
func (r *rig) nextWait() (time.Duration, bool) {
	timer := time.NewTimer(loopWait)
	defer timer.Stop()
	for {
		watch := r.signals.watch()
		delay, waiting := r.clock.nextWait()
		if r.looping.Load() == 0 || (waiting && delay <= peering) {
			return delay, waiting
		}
		select {
		case <-watch:
		case <-timer.C:
			return delay, waiting
		}
	}
}

func (r *rig) live(instance, name string) string {
	content, err := os.ReadFile(filepath.Join(r.directory, "instances", instance, "files", name))
	if err != nil {
		return ""
	}

	return string(content)
}

func (r *rig) release(id, image, content string) *protocol.Release {
	digest := release.HashContent([]byte(content))
	r.plane.with(func() { r.plane.blobs[digest] = []byte(content) })
	manifest := release.Manifest{
		Format:    release.Format,
		Files:     []release.File{{Path: "app.yml", Digest: digest, Size: int64(len(content)), Template: true}},
		Variables: []release.Variable{{Name: "password", Secret: &release.Secret{ID: "s", Version: 1}}},
		Workload:  release.Workload{Image: image, Mount: "/data", Environment: map[string]string{"P": "${password}"}},
	}
	_, manifestDigest, err := release.EncodeManifest(manifest)
	if err != nil {
		r.t.Fatal(err)
	}

	return &protocol.Release{ID: id, Digest: manifestDigest, Manifest: manifest, Secrets: map[string]string{"password": "hunter2"}}
}

func (r *rig) push(operation protocol.Operation) {
	if operation.Attempt == 0 {
		operation.Attempt = 1
	}
	if operation.Placement == 0 {
		operation.Placement = 1
	}
	if operation.Provider == "" {
		operation.Provider = "docker"
	}
	if operation.InstanceID == "" {
		operation.InstanceID = "i1"
	}
	if operation.AgentID == "" {
		operation.AgentID = identity
	}
	operation.Name = "lobby"
	r.plane.with(func() { r.plane.queue = append(r.plane.queue, operation) })
}

func (r *rig) result(id string) protocol.Result {
	r.t.Helper()
	var result protocol.Result
	r.until("operation "+id+" has a result", func() bool {
		var ok bool
		r.plane.with(func() { result, ok = r.plane.results[id] })

		return ok
	})

	return result
}

func (r *rig) deploy(id string, source *protocol.Release) protocol.Result {
	r.t.Helper()
	r.push(protocol.Operation{ID: id, Kind: protocol.KindDeploy, Running: true, Release: source})

	return r.result(id)
}

func (r *rig) latest(condition func(protocol.Report) bool) protocol.Report {
	r.t.Helper()
	var latest protocol.Report
	r.until("a matching report arrives", func() bool {
		found := false
		r.plane.with(func() {
			if count := len(r.plane.reports); count > 0 {
				latest = r.plane.reports[count-1]
				found = condition(latest)
			}
		})

		return found
	})

	return latest
}
