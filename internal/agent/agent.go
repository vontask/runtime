// Package agent carries out operations from the control plane on one machine and reports what it observes.
package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/update"
)

const (
	// polling is the wait requested from the control plane, short enough for ordinary proxies.
	polling = 25 * time.Second

	// farewell bounds the last delivery attempt during shutdown.
	farewell = 5 * time.Second

	// downloads is how many times one object is requested before preparation fails.
	downloads = 4
)

// Settings configures an Agent. Zero values other than Address, Directory, Providers, and Substitute use defaults.
type Settings struct {
	// Address is the control plane's base URL.
	Address string

	// Token is needed only until the agent has enrolled.
	Token string

	// Directory holds everything the agent owns. Only one agent may use it.
	Directory string

	Name string

	Build string

	Labels map[string]string

	// Capacity overrides what the providers detect, field by field.
	Capacity release.Resources

	// Concurrency limits operations running at once.
	Concurrency int

	// Cache limits stored objects in bytes.
	Cache int64

	// Evidence is the size of the journal in bytes, reserved on disk when the agent starts.
	Evidence int64

	// Grace is how long shutdown waits for an operation that has begun changing an instance.
	Grace time.Duration

	// Retention is how long the files of a removed instance are kept. A negative value keeps them forever.
	Retention time.Duration

	// Exposure is how long rendered files of superseded releases are kept, counted from when they were rendered. A
	// negative value leaves them to the count limits.
	Exposure time.Duration

	// Idle is how long an image that this agent pulled is kept after a release last asked for it. A negative value
	// keeps every image.
	Idle time.Duration

	// Transfers limits how many large files are sent or received at once.
	Transfers int

	// Pace limits the bytes of large files for each second. Zero means no limit.
	Pace int64

	// Archive limits what is packed or unpacked here. The control plane may set lower limits.
	Archive Archive

	// Ports limits the host ports given to workload ports that name none.
	Ports Range

	// Location is the address where other machines reach this one. The agent detects it when it is empty.
	Location string

	// Metrics is the TCP address that serves Prometheus metrics to anybody who can reach it, or empty to serve none.
	Metrics string

	Providers []Provider

	// Commands holds the absolute path of every program that a hook may run, by the name hooks use. None may run by
	// default, because the control plane must not gain a way to run programs on the machine.
	Commands map[string]string

	// Imports lists the absolute directories whose contents may be imported into instances. None may by default, because
	// the control plane must not gain a way to read other data on the machine.
	Imports []string

	// Destinations lists guarded addresses that HTTP hooks may reach, such as a load balancer on this machine.
	Destinations []Destination

	Substitute deploy.Substitute

	// Mailbox is shared with the updater of this agent, or nil when there is none.
	Mailbox *update.Mailbox

	Clock Clock

	Transport http.RoundTripper

	Logger *slog.Logger

	// fetch performs remote file sessions. Nil uses the guarded client that refuses internal addresses. Tests set it
	// to reach a local source; it is not a configuration setting.
	fetch *outbound.Client

	// fault runs before every change to disk, so that tests can interrupt one.
	fault func(step string) error

	// Hold runs after each item of a file job, so that tests can keep one unfinished until they have looked at it. It is
	// not a configuration setting, and must return once the context ends.
	Hold func(ctx context.Context)

	// booted replaces the time when the machine started.
	booted func() time.Time

	// mandate replaces the mandate of an instance in tests.
	mandate func(instance string) *protocol.Mandate

	// started runs once the background work has begun in tests.
	started func()

	// working reports asynchronous work started by a background loop in tests.
	working func(delta int)
}

// Archive limits one archive.
type Archive struct {
	Entries int

	// Bytes counts the content before it is compressed or after it is unpacked.
	Bytes int64
}

// Agent owns one data directory. Create it with New and call Run once.
type Agent struct {
	id        string
	name      string
	settings  Settings
	client    *Client
	clock     Clock
	logger    *slog.Logger
	providers map[string]Provider
	outbox    *Outbox
	ledger    *ledger
	sequence  *Sequence
	objects   *deploy.Cache
	journal   *Journal
	barrier   *barrier
	ports     *registry
	meter     *meter
	scraper   *scraper
	tally     *tally
	vigil     vigil
	admission admission
	audience  audience
	supplies  *supplies
	jobs      *jobs
	valve     valve

	// testifying allows one evidence request at a time.
	testifying sync.Mutex

	// zone is the time zone of the machine.
	zone string

	// severed asks for the reconnection order to be repeated.
	severed chan struct{}

	// charter holds the agent's policy, and tenure the time that its limits are measured in.
	charter *charter
	tenure  *tenure

	sealer *sealer

	// outdated asks for a newer policy bundle, and observed for live changes to be sent.
	outdated chan struct{}
	observed chan struct{}

	// changed asks for a report before the next interval, and finished asks for the outbox to be sent.
	changed  chan struct{}
	finished chan struct{}

	// mutex guards instances. Each instance guards its own contents.
	mutex     sync.Mutex
	instances map[string]*instance
}

// New validates settings without touching the disk or the network.
func New(settings Settings) (*Agent, error) {
	if settings.Directory == "" || settings.Substitute == nil {
		return nil, errors.New("a data directory and a substitution function are required")
	}

	directory, err := filepath.Abs(settings.Directory)

	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}

	settings.Directory = directory
	settings.Concurrency = max(1, cmp.Or(settings.Concurrency, 4))
	settings.Transfers = max(1, cmp.Or(settings.Transfers, 4))
	settings.Archive.Entries = cmp.Or(settings.Archive.Entries, 50_000)
	settings.Archive.Bytes = cmp.Or(settings.Archive.Bytes, 16<<30)
	settings.Cache = cmp.Or(settings.Cache, 4<<30)
	settings.Evidence = cmp.Or(settings.Evidence, 16<<20)
	settings.Grace = cmp.Or(settings.Grace, time.Minute)
	settings.Retention = cmp.Or(settings.Retention, 30*24*time.Hour)
	settings.Exposure = cmp.Or(settings.Exposure, 7*24*time.Hour)

	settings.Idle = cmp.Or(settings.Idle, 7*24*time.Hour)

	settings.Ports = cmp.Or(settings.Ports, Range{First: 20000, Last: 29999})

	if err := settings.Ports.check(); err != nil {
		return nil, err
	}

	if err := checkCommands(settings.Commands); err != nil {
		return nil, err
	}

	if err := checkImports(settings.Imports, directory); err != nil {
		return nil, err
	}

	if settings.Clock == nil {
		settings.Clock = realtime{origin: time.Now()}
	}

	if settings.Logger == nil {
		settings.Logger = slog.New(slog.DiscardHandler)
	}

	client, err := NewClient(settings.Address, "", settings.Transport)

	if err != nil {
		return nil, err
	}

	agent := &Agent{
		settings:  settings,
		client:    client,
		clock:     settings.Clock,
		logger:    settings.Logger,
		providers: make(map[string]Provider, len(settings.Providers)),
		outbox:    &Outbox{directory: filepath.Join(directory, "outbox")},
		sequence:  &Sequence{path: filepath.Join(directory, "sequence.json")},
		barrier:   newBarrier(),
		ports:     newRegistry(settings.Ports),
		meter:     &meter{},
		scraper:   newScraper(),
		supplies:  &supplies{asked: make(chan struct{}, 1)},
		tally:     newTally(),
		jobs: &jobs{
			directory: filepath.Join(directory, "jobs"), wake: make(chan struct{}, 1), held: map[string]*job{},
		},
		zone:      detectTimezone("/"),
		severed:   make(chan struct{}, 1),
		changed:   make(chan struct{}, 1),
		finished:  make(chan struct{}, 1),
		outdated:  make(chan struct{}, 1),
		observed:  make(chan struct{}, 1),
		instances: make(map[string]*instance),
	}

	agent.tenure = openTenure(filepath.Join(directory, "tenure.json"), settings.Clock)
	agent.sealer = &sealer{path: filepath.Join(directory, "seal.json")}
	agent.charter = &charter{path: filepath.Join(directory, "policy.json")}

	for _, provider := range settings.Providers {
		name := provider.Name()

		if _, exists := agent.providers[name]; exists {
			return nil, fmt.Errorf("duplicate option %q for what instances run with", name)
		}

		agent.providers[name] = provider

		if curator, able := provider.(Curator); able {
			curator.Catalogue(filepath.Join(directory, "images.json"))
		}
	}

	if len(agent.providers) == 0 {
		return nil, errors.New("at least one way to run instances is required")
	}

	return agent, nil
}

// Run works until ctx ends. It then finishes operations that have begun changing an instance, within the grace period,
// and abandons the rest. It never stops an application because of its own shutdown or an unreachable control plane.
func (agent *Agent) Run(ctx context.Context) error {
	for _, name := range []string{"", "instances", "jobs", "ledger", "outbox", "retired", "transfers", "volumes"} {
		if err := os.MkdirAll(filepath.Join(agent.settings.Directory, name), 0o700); err != nil {
			return fmt.Errorf("create data directory: %w", err)
		}
	}

	// Everything below holds secrets or the agent's credential, including files that an earlier version left open.
	if err := protect(agent.settings.Directory); err != nil {
		return fmt.Errorf("protect data directory: %w", err)
	}

	lock, err := lockFile(filepath.Join(agent.settings.Directory, "agent.lock"))

	if err != nil {
		return fmt.Errorf("the data directory is in use by another agent: %w", err)
	}

	defer lock.Close()

	conceal, err := agent.expose()

	if err != nil {
		return err
	}

	defer conceal()

	directory := filepath.Join(agent.settings.Directory, "objects")

	agent.objects, err = deploy.NewCache(directory, agent.settings.Cache, agent.fetch)

	if err != nil {
		return err
	}

	agent.objects.Extend(agent.retrieve)

	agent.ledger, err = openLedger(filepath.Join(agent.settings.Directory, "ledger"), agent.trip)

	if err != nil {
		return err
	}

	if err := agent.vigil.load(filepath.Join(agent.settings.Directory, "exits.json")); err != nil {
		return fmt.Errorf("read which exits are known: %w", err)
	}

	agent.record()

	defer agent.journal.Close()

	for _, instance := range agent.ledger.broken() {
		if err := agent.mend(instance); err != nil {
			agent.logger.Error("Replacing a damaged record failed.", "instance", instance, "error", err)
		}
	}

	var stored credentials

	// Whatever recovery creates must carry the agent's ID. Enrolment reports a record that cannot be read.
	if err := readRecord(filepath.Join(agent.settings.Directory, "identity.json"), &stored); err == nil {
		agent.id = stored.Identity.AgentID
	}

	agent.attach()

	// Local recovery needs nothing from the control plane, so it also happens when enrolment is not possible yet.
	if err := agent.discover(ctx); err != nil {
		return err
	}

	if err := agent.enrol(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}

		return err
	}

	agent.pledge()

	if err := agent.jobs.load(); err != nil {
		agent.logger.Error("Some records of file jobs could not be read.", "error", err)
	}

	if err := agent.prove(ctx); err != nil {
		return nil //nolint:nilerr // Only the end of ctx interrupts a trial.
	}

	// Shutdown must not cancel renewals and results of operations that are still finishing.
	work, abandon := context.WithCancel(context.WithoutCancel(ctx))

	defer abandon()

	var background sync.WaitGroup

	background.Go(func() { agent.link(work) })
	background.Go(func() { agent.drain(work) })
	background.Go(func() { agent.report(work) })
	background.Go(func() { agent.deliver(work) })
	background.Go(func() { agent.maintain(work) })
	background.Go(func() { agent.gauge(work) })
	background.Go(func() { agent.weigh(work) })
	background.Go(func() { agent.scrape(work) })
	background.Go(func() { agent.attune(work) })
	background.Go(func() { agent.listen(work) })
	background.Go(func() { agent.patrol(work) })
	background.Go(func() { agent.seek(ctx) })
	background.Go(func() { agent.heed(work) })
	background.Go(func() { agent.glance(work) })
	background.Go(func() { agent.relay(work) })
	background.Go(func() { agent.oblige(work) })
	background.Go(func() { agent.mediate(work) })

	// An unfinished transfer continues after the next start, so shutdown does not wait for one.
	background.Go(func() { agent.exchange(ctx) })
	background.Go(func() { agent.supplyFiles(ctx) })
	background.Go(func() { agent.employ(ctx) })

	for name, provider := range agent.providers {
		if overseer, able := provider.(Overseer); able {
			background.Go(func() { agent.oversee(work, name, overseer) })
		}
	}

	if agent.settings.started != nil {
		agent.settings.started()
	}

	var operations sync.WaitGroup

	agent.claim(ctx, work, &operations)

	agent.logger.Info("Stopping. Waiting for operations that have already changed an instance.")

	drained := make(chan struct{})

	go func() {
		operations.Wait()
		close(drained)
	}()

	select {
	case <-drained:
	case <-agent.clock.After(agent.settings.Grace):
		agent.logger.Warn("The grace period ended. Unfinished operations will be recovered at the next start.")
	}

	abandon()
	background.Wait()

	<-drained

	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), farewell)

	defer cancel()

	for range drains {
		if progress, err := agent.testify(last); err != nil || !progress {
			break
		}
	}

	agent.flush(last)

	return nil
}

// record opens the evidence journal. Applications are kept running without one, but no work is claimed.
func (agent *Agent) record() {
	path := filepath.Join(agent.settings.Directory, "evidence.journal")
	journal, err := OpenJournal(path, agent.settings.Evidence, agent.clock, agent.trip)

	if err != nil {
		agent.logger.Error("The evidence journal is unavailable and will be retried.", "error", err)
	}

	contact := &contact{clock: agent.clock, journal: journal, last: mark(agent.clock)}

	journal.reached = contact.reached.Load
	agent.client.heard = contact.hear
	agent.journal = journal
}

func (agent *Agent) mend(instance string) error {
	return agent.ledger.mend(instance, func() {
		agent.logger.Error("A damaged operation record was set aside and replaced.", "instance", instance)

		record := protocol.Record{Action: protocol.ActionRebuild, Phase: protocol.PhaseObserved}

		// Any file name can appear in the ledger directory, but only an identifier belongs in evidence.
		if identifier.MatchString(instance) {
			record.InstanceID = instance
		}

		agent.note(record, essential)
	})
}

func (agent *Agent) enrol(ctx context.Context) error {
	path := filepath.Join(agent.settings.Directory, "identity.json")

	var stored credentials

	err := readRecord(path, &stored)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read identity: %w", err)
	}

	if stored.Identity.AgentID != "" {
		if stored.Address != agent.client.address {
			return fmt.Errorf("this data directory is set up for %s, not %s", stored.Address, agent.client.address)
		}

		agent.adopt(stored)

		return nil
	}

	if agent.settings.Token == "" {
		return errors.New("a setup token is required because this machine has not been added yet")
	}

	token := release.HashContent([]byte(agent.settings.Token))

	if stored.Address != agent.client.address || stored.Token != token {
		// The prefix lets secret scanners recognise the value.
		stored = credentials{
			Address: agent.client.address, Token: token, Credential: "vta_" + rand.Text() + rand.Text(),
		}

		// The credential must outlive the request, or a lost response would spend the token for nothing.
		if err := writeRecord(path, stored); err != nil {
			return fmt.Errorf("store credential: %w", err)
		}
	}

	enrolment := protocol.Enrolment{
		Token:      agent.settings.Token,
		Name:       agent.settings.Name,
		Build:      agent.settings.Build,
		Platform:   platform(),
		Labels:     agent.settings.Labels,
		Credential: release.HashContent([]byte(stored.Credential)),
	}

	delay := newBackoff()

	for {
		identity, err := agent.client.Enrol(ctx, enrolment)

		if err == nil {
			stored.Identity = identity

			if err := writeRecord(path, stored); err != nil {
				return fmt.Errorf("store identity: %w", err)
			}

			agent.adopt(stored)

			agent.logger.Info("Added this machine.", "agent", identity.AgentID)

			return nil
		}

		var failure *Failure

		// Retrying a refused token only adds noise to the control plane's audit record.
		if !isTransient(err) || (errors.As(err, &failure) && failure.Status == http.StatusUnauthorized) {
			return fmt.Errorf("enrol: %w", err)
		}

		agent.logger.Warn("Adding this machine failed and will be retried.", "error", err)

		if !pause(ctx, agent.clock, delay.next()) {
			return ctx.Err()
		}
	}
}

func (agent *Agent) adopt(stored credentials) {
	agent.client.credential = stored.Credential
	agent.id = stored.Identity.AgentID
	agent.name = stored.Identity.Name
	agent.charter.key = stored.Identity.Key

	agent.attach()
}

func (agent *Agent) attach() {
	for _, provider := range agent.providers {
		provider.Attach(agent.id)
	}
}

// claim takes a slot before asking for work, so the agent never holds an operation it cannot start.
func (agent *Agent) claim(ctx, work context.Context, operations *sync.WaitGroup) {
	slots := make(chan struct{}, agent.settings.Concurrency)
	delay := newBackoff()

	for {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}

		if !agent.admit(ctx) || !agent.valve.enter(ctx) {
			return
		}

		began := mark(agent.clock)
		operation, err := agent.client.Claim(ctx, polling)

		if err == nil && operation != nil {
			delay.reset()

			operations.Go(func() {
				defer func() {
					agent.valve.leave()
					<-slots
				}()

				agent.execute(ctx, work, *operation, began)
			})

			continue
		}

		agent.valve.leave()
		<-slots

		if ctx.Err() != nil {
			return
		}

		if err != nil && isTransient(err) {
			agent.logger.Warn("Claiming work failed and will be retried.", "error", err)

			agent.sever()

			continue
		}

		var wait time.Duration

		if err != nil {
			wait = delay.next()

			agent.logger.Warn("Claiming work failed and will be retried.", "error", err, "delay", wait)
		} else {
			delay.reset()

			// A server that answers at once must not turn long polling into a busy loop.
			wait = time.Second - (agent.clock.Elapsed() - began.elapsed)
		}

		if wait > 0 && !pause(ctx, agent.clock, wait) {
			return
		}
	}
}

// deliver sends new results. Those left by an outage or an earlier process are sent while synchronising.
func (agent *Agent) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-agent.finished:
		}

		if !agent.barrier.pass(ctx) {
			return
		}

		if !agent.flush(ctx) {
			agent.sever()
		}
	}
}

// flush returns false when a result still has to be retried.
func (agent *Agent) flush(ctx context.Context) bool {
	parcels, err := agent.outbox.List()

	if err != nil {
		agent.logger.Error("Reading stored results failed.", "error", err)

		return false
	}

	complete := true

	for _, item := range parcels {
		logger := agent.logger.With("operation", item.Operation)
		err := agent.client.Finish(ctx, item.Operation, item.Result)

		if err != nil && isTransient(err) {
			logger.Warn("Delivering a result failed and will be retried.", "error", err)

			complete = false

			continue
		}

		if err != nil {
			logger.Warn("The Runtime server rejected a result.", "error", err)
		}

		if err := agent.outbox.Drop(item); err != nil {
			logger.Error("Removing a delivered result failed.", "error", err)

			complete = false
		}
	}

	return complete
}

func (agent *Agent) fetch(ctx context.Context, digest string) (io.ReadCloser, error) {
	delay := newBackoff()

	for attempt := 1; ; attempt++ {
		body, err := agent.client.Download(ctx, digest)

		if err == nil || !isTransient(err) || attempt == downloads {
			return body, err
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return nil, ctx.Err()
		}
	}
}

func (agent *Agent) trip(step string) error {
	if agent.settings.fault == nil {
		return nil
	}

	return agent.settings.fault(step)
}

func (agent *Agent) working(delta int) {
	if agent.settings.working != nil {
		agent.settings.working(delta)
	}
}

func notify(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
