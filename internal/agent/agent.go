// Package agent carries out operations from the control plane on one machine and reports what it observes.
package agent

import (
	"cmp"
	"context"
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
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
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

	Providers []Provider

	Substitute deploy.Substitute

	Clock Clock

	Transport http.RoundTripper

	Logger *slog.Logger

	// fault runs before every change to disk, so that tests can interrupt one.
	fault func(step string) error
}

// Agent owns one data directory. Create it with New and call Run once.
type Agent struct {
	id        string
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

	// testifying allows one evidence request at a time.
	testifying sync.Mutex

	// severed asks for the reconnection order to be repeated.
	severed chan struct{}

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
	settings.Cache = cmp.Or(settings.Cache, 4<<30)
	settings.Evidence = cmp.Or(settings.Evidence, 16<<20)
	settings.Grace = cmp.Or(settings.Grace, time.Minute)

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
		severed:   make(chan struct{}, 1),
		changed:   make(chan struct{}, 1),
		finished:  make(chan struct{}, 1),
		instances: make(map[string]*instance),
	}

	for _, provider := range settings.Providers {
		name := provider.Name()

		if _, exists := agent.providers[name]; exists {
			return nil, fmt.Errorf("duplicate provider %q", name)
		}

		agent.providers[name] = provider
	}

	if len(agent.providers) == 0 {
		return nil, errors.New("at least one provider is required")
	}

	return agent, nil
}

// Run works until ctx ends. It then finishes operations that have begun changing an instance, within the grace period,
// and abandons the rest. It never stops an application because of its own shutdown or an unreachable control plane.
func (agent *Agent) Run(ctx context.Context) error {
	for _, name := range []string{"", "instances", "ledger", "outbox", "retired"} {
		if err := os.MkdirAll(filepath.Join(agent.settings.Directory, name), 0o700); err != nil {
			return fmt.Errorf("create data directory: %w", err)
		}
	}

	lock, err := lockFile(filepath.Join(agent.settings.Directory, "agent.lock"))

	if err != nil {
		return fmt.Errorf("the data directory is in use by another agent: %w", err)
	}

	defer lock.Close()

	directory := filepath.Join(agent.settings.Directory, "objects")

	agent.objects, err = deploy.NewCache(directory, agent.settings.Cache, agent.fetch)

	if err != nil {
		return err
	}

	agent.ledger, err = openLedger(filepath.Join(agent.settings.Directory, "ledger"), agent.trip)

	if err != nil {
		return err
	}

	agent.record()

	defer agent.journal.Close()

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

	// Shutdown must not cancel renewals and results of operations that are still finishing.
	work, abandon := context.WithCancel(context.WithoutCancel(ctx))

	defer abandon()

	var background sync.WaitGroup

	background.Go(func() { agent.link(work) })
	background.Go(func() { agent.drain(work) })
	background.Go(func() { agent.report(work) })
	background.Go(func() { agent.deliver(work) })
	background.Go(func() { agent.maintain(work) })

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

func (agent *Agent) enrol(ctx context.Context) error {
	path := filepath.Join(agent.settings.Directory, "identity.json")

	var stored credentials

	err := readRecord(path, &stored)

	if err == nil {
		if stored.Address != agent.client.address {
			return fmt.Errorf("this data directory is enrolled with %s, not %s", stored.Address, agent.client.address)
		}

		agent.client.credential = stored.Identity.Credential
		agent.id = stored.Identity.AgentID

		return nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read identity: %w", err)
	}

	if agent.settings.Token == "" {
		return errors.New("an enrolment token is required because this agent has not enrolled")
	}

	enrolment := protocol.Enrolment{
		Token:    agent.settings.Token,
		Name:     agent.settings.Name,
		Build:    agent.settings.Build,
		Platform: platform(),
		Labels:   agent.settings.Labels,
	}

	delay := newBackoff()

	for {
		identity, err := agent.client.Enrol(ctx, enrolment)

		if err == nil {
			stored = credentials{Address: agent.client.address, Identity: identity}

			if err := writeRecord(path, stored); err != nil {
				return fmt.Errorf("store identity: %w", err)
			}

			agent.id = identity.AgentID

			agent.logger.Info("Enrolled.", "agent", identity.AgentID)

			return nil
		}

		var failure *Failure

		// Retrying a refused token only adds noise to the control plane's audit record.
		if !isTransient(err) || (errors.As(err, &failure) && failure.Status == http.StatusUnauthorized) {
			return fmt.Errorf("enrol: %w", err)
		}

		agent.logger.Warn("Enrolment failed and will be retried.", "error", err)

		if !pause(ctx, agent.clock, delay.next()) {
			return ctx.Err()
		}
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

		if !agent.admit(ctx) {
			return
		}

		began := mark(agent.clock)
		operation, err := agent.client.Claim(ctx, polling)

		if err == nil && operation != nil {
			delay.reset()

			operations.Go(func() {
				defer func() { <-slots }()

				agent.execute(ctx, work, *operation, began)
			})

			continue
		}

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
			logger.Warn("The control plane rejected a result.", "error", err)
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

func notify(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
