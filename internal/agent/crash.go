package agent

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	platforms "github.com/shirou/gopsutil/v4/host"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// haltCrashes and haltStorage say why the agent keeps an application stopped that should be running.
	haltCrashes = "crashes"

	haltStorage = "storage"

	// arrears is how many crashes are kept for a control plane that cannot be reached.
	arrears = 200

	// respite is how long an exit waits for maintenance that holds the instance.
	respite = 5 * time.Second
)

// Exit is the end of an application's process.
type Exit struct {
	Instance string

	// Process identifies what ended.
	Process string

	// Started is zero when it is not known.
	Started time.Time

	// At is zero for a process that never began.
	At time.Time

	Code int

	// Exhausted is true when the process was killed because it reached its memory limit.
	Exhausted bool

	// Severed is true when the engine itself stopped or restarted since, which takes applications down with it.
	Severed bool
}

// Overseer is implemented by a provider that declares the crashes capability.
type Overseer interface {
	// Watch reports every exit until ctx ends or the provider can no longer be followed. It begins with those since the
	// given time that nobody asked for, as far as the provider still knows them. An exit may be reported again.
	Watch(ctx context.Context, since time.Time, tell func(exit Exit)) error

	// Examine returns the last exit of an application that has a crash policy and is not running, or nil.
	Examine(ctx context.Context, instance string) (*Exit, error)

	// Recall returns the end of what the application wrote before it exited. It may contain secrets.
	Recall(ctx context.Context, exit Exit) (string, error)
}

// engagement is the time during which the last operation held an instance. Exits in it were caused or judged by the
// operation. The end is zero while it lasts.
type engagement struct {
	start time.Time

	end time.Time
}

func (held engagement) covers(at time.Time) bool {
	return !held.start.IsZero() && at.After(held.start) && (held.end.IsZero() || at.Before(held.end))
}

// vigil remembers until when the exits at each provider are known, so that those in between are found after a gap.
type vigil struct {
	path string

	// mutex guards the times and which providers are being followed.
	mutex    sync.Mutex
	reached  map[string]time.Time
	followed map[string]bool
}

func (vigil *vigil) load(path string) error {
	vigil.path = path
	vigil.reached = make(map[string]time.Time)
	vigil.followed = make(map[string]bool)

	err := readRecord(path, &vigil.reached)

	// Without a record, exits of the past are unknown and nothing else is lost.
	if errors.Is(err, errCorrupt) {
		vigil.reached = make(map[string]time.Time)

		return quarantine(path, path)
	}

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return err
}

func (vigil *vigil) follow(name string, active bool) time.Time {
	vigil.mutex.Lock()

	defer vigil.mutex.Unlock()

	vigil.followed[name] = active

	return vigil.reached[name]
}

// advance records that every exit up to the given time was heard, for the providers that are being followed.
func (vigil *vigil) advance(at time.Time) error {
	vigil.mutex.Lock()

	defer vigil.mutex.Unlock()

	changed := false

	for name, active := range vigil.followed {
		if active && at.Sub(vigil.reached[name]) >= time.Minute {
			vigil.reached[name] = at
			changed = true
		}
	}

	if !changed {
		return nil
	}

	return writeRecord(vigil.path, vigil.reached)
}

// oversee acts on exits as soon as a provider reports them. Maintenance finds those that were missed.
func (agent *Agent) oversee(ctx context.Context, name string, provider Overseer) {
	var pending sync.WaitGroup

	defer pending.Wait()

	delay := newBackoff()

	for {
		began := agent.clock.Elapsed()
		since := agent.vigil.follow(name, true)

		err := provider.Watch(ctx, since, func(exit Exit) {
			pending.Go(func() { agent.answer(ctx, exit) })
		})

		agent.vigil.follow(name, false)

		if ctx.Err() != nil {
			return
		}

		if agent.clock.Elapsed()-began > time.Minute {
			delay.reset()
		}

		agent.logger.Warn("Following events from what an instance runs with failed and will be retried.", "error", err)

		if !pause(ctx, agent.clock, delay.next()) {
			return
		}
	}
}

func (agent *Agent) answer(ctx context.Context, exit Exit) {
	agent.mutex.Lock()

	item := agent.instances[exit.Instance]

	agent.mutex.Unlock()

	if item == nil || item.vacant {
		return
	}

	scope, cancel := context.WithTimeout(ctx, respite)

	defer cancel()

	if item.acquire(scope) != nil {
		return
	}

	defer item.free()

	item.mutex.Lock()

	known := item.recovered && item.damage == "" && !item.engaged.covers(exit.At)

	item.mutex.Unlock()

	settled := item.settlement()

	if !known || !settled.Running || settled.Interrupted || settled.Fenced > 0 {
		return
	}

	if err := agent.judge(ctx, item, exit); err != nil {
		agent.logger.Error("Handling a crash failed and will be retried.", "instance", item.id, "error", err)
	}
}

// judge records an exit that the provider follows with a restart of its own, and applies the crash policy to others.
func (agent *Agent) judge(ctx context.Context, item *instance, exit Exit) error {
	engine, err := agent.open(item)

	if err != nil {
		return err
	}

	defer engine.Close()

	provider := agent.providers[item.settlement().Provider]
	supervised, err := agent.supervise(ctx, item, engine, provider)

	if err != nil || supervised {
		return err
	}

	overseer, able := provider.(Overseer)

	if !able {
		return nil
	}

	observation, err := provider.Observe(ctx, item.id)

	if err != nil {
		return err
	}

	notify(agent.changed)

	return agent.chronicle(ctx, item, engine, overseer, exit, observation.State != protocol.StateStopped)
}

// supervise reports whether the active release has a crash policy, which it applies when the application has exited. The
// caller must hold busy.
func (agent *Agent) supervise(
	ctx context.Context,
	item *instance,
	engine *deploy.Engine,
	provider Provider,
) (bool, error) {
	tree, err := engine.Active()

	if errors.Is(err, deploy.ErrUnavailable) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	workload, err := engine.Workload(tree)

	if err != nil || workload.Crash == nil {
		return false, err
	}

	return true, agent.tend(ctx, item, engine, provider, *workload.Crash)
}

// tend applies a crash policy to an application that has exited. Everything is recorded before the application starts
// again, so an interruption neither loses the crash nor counts it twice. The caller must hold busy.
func (agent *Agent) tend(
	ctx context.Context,
	item *instance,
	engine *deploy.Engine,
	provider Provider,
	policy release.Crash,
) error {
	overseer, able := provider.(Overseer)
	settled := item.settlement()

	if !able || !settled.Running || settled.Interrupted {
		return nil
	}

	exit, err := overseer.Examine(ctx, item.id)

	if err != nil || exit == nil {
		return err
	}

	// An earlier attempt to start it again failed, or was interrupted.
	if settled.Handled == exit.Process || exit.At.IsZero() {
		return agent.resume(ctx, item, engine, provider)
	}

	settled.Handled = exit.Process

	// The machine or the engine took the application down with it.
	if exit.Started.Before(agent.booted(ctx)) || (exit.Severed && !exit.Exhausted) {
		if err := item.persist(settled); err != nil {
			return err
		}

		return agent.resume(ctx, item, engine, provider)
	}

	if policy.IgnoreClean && exit.Code == 0 && !exit.Exhausted {
		settled.Running = false

		notify(agent.changed)

		return item.persist(settled)
	}

	period := time.Duration(cmp.Or(policy.PeriodSeconds, release.CrashPeriod)) * time.Second

	settled.Crashes = slices.DeleteFunc(slices.Clone(settled.Crashes), func(at time.Time) bool {
		return !at.After(exit.At.Add(-period))
	})

	settled.Crashes = append(settled.Crashes, exit.At)

	restarted := len(settled.Crashes) <= policy.Restarts

	if err := agent.chronicle(ctx, item, engine, overseer, *exit, restarted); err != nil {
		return err
	}

	if !restarted {
		settled.Running = false
		settled.Halted = haltCrashes
	}

	if err := agent.trip("crash:record"); err != nil {
		return err
	}

	if err := item.persist(settled); err != nil {
		return err
	}

	agent.note(protocol.Record{
		Action: protocol.ActionCrash, Phase: protocol.PhaseObserved, InstanceID: item.id, ReleaseID: item.active(),
	}, ordinary)

	notify(agent.changed)

	if !restarted {
		agent.logger.Warn("An application crashed too often and stays stopped.", "instance", item.id)

		return nil
	}

	return agent.resume(ctx, item, engine, provider)
}

// chronicle stores a crash for the next report. The same exit always gives the same record.
func (agent *Agent) chronicle(
	ctx context.Context,
	item *instance,
	engine *deploy.Engine,
	overseer Overseer,
	exit Exit,
	restarted bool,
) error {
	crash := protocol.Crash{
		ID:              release.HashContent([]byte(item.id + "/" + exit.Process))[:32],
		InstanceID:      item.id,
		Placement:       item.settlement().Placement,
		ReleaseID:       item.active(),
		At:              exit.At.UTC(),
		ExitCode:        exit.Code,
		MemoryExhausted: exit.Exhausted,
		Restarted:       restarted,
	}

	if !exit.Started.IsZero() {
		crash.StartedAt = &exit.Started
	}

	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	// Without the values to replace, the output must not leave the machine.
	tree, err := engine.Active()

	var masks []string

	if err == nil {
		masks, err = engine.Masks(tree)
	}

	if err == nil && masks == nil {
		err = errors.New("the secrets of this release were not recorded")
	}

	if err == nil {
		crash.Output, err = overseer.Recall(scope, exit)
	}

	if err != nil {
		agent.logger.Warn("A crash is recorded without output.", "instance", item.id, "error", err)

		crash.Output = ""
	}

	crash.Output = cutOutput(clean(crash.Output, masks))

	directory := filepath.Join(agent.settings.Directory, "crashes")

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}

	name := crash.At.Format("20060102T150405.000000000") + "-" + crash.ID + ".json"

	if err := writeRecord(filepath.Join(directory, name), crash); err != nil {
		return err
	}

	names, err := agent.unreported()

	if err != nil {
		return err
	}

	for _, name := range names[:max(len(names)-arrears, 0)] {
		_ = os.Remove(filepath.Join(directory, name))
	}

	return nil
}

// unreported lists the stored crashes, oldest first.
func (agent *Agent) unreported() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(agent.settings.Directory, "crashes"))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	var names []string

	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

// confess returns the crashes for one report and the function that forgets them once the control plane has them.
func (agent *Agent) confess() ([]protocol.Crash, func()) {
	names, err := agent.unreported()

	if err != nil {
		agent.logger.Error("Reading stored crashes failed.", "error", err)
	}

	names = names[:min(len(names), protocol.CrashLimit)]

	var crashes []protocol.Crash

	for _, name := range names {
		var crash protocol.Crash

		// A damaged one can never be delivered and is forgotten with the others.
		if readRecord(filepath.Join(agent.settings.Directory, "crashes", name), &crash) == nil {
			crashes = append(crashes, crash)
		}
	}

	return crashes, func() {
		for _, name := range names {
			_ = os.Remove(filepath.Join(agent.settings.Directory, "crashes", name))
		}
	}
}

// booted returns when the machine started, or the zero time when the platform does not say.
func (agent *Agent) booted(ctx context.Context) time.Time {
	if agent.settings.booted != nil {
		return agent.settings.booted()
	}

	seconds, err := platforms.BootTimeWithContext(ctx)

	if err != nil {
		return time.Time{}
	}

	return time.Unix(int64(seconds), 0)
}

// cutOutput keeps the end of the text.
func cutOutput(text string) string {
	if len(text) <= protocol.OutputLimit {
		return text
	}

	text = text[len(text)-protocol.OutputLimit:]

	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}

	return text
}
