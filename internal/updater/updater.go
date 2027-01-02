// Package updater replaces one component of Runtime with a verified release and puts the previous version back when the
// new one does not work. It has no network listener and accepts nothing from its component but a version.
package updater

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
)

// Move is one replacement as a driver sees it.
type Move struct {
	From string

	To string

	// Artifact is what Stage returned for the new version.
	Artifact string
}

// Driver knows how a component is installed. Every method can be repeated after a crash that interrupted it.
type Driver interface {
	// Kind returns how the component is installed.
	Kind() update.Kind

	// Installed returns the version that a start outside an update would use.
	Installed(ctx context.Context) (string, error)

	// Launch starts the installed version unless the component runs, and keeps it running.
	Launch(ctx context.Context) error

	// Stage obtains the new version, proves that it is what the manifest describes, and runs it once. It changes
	// nothing that the running version uses.
	Stage(ctx context.Context, manifest update.Manifest) (string, error)

	// Stop ends whichever version runs.
	Stop(ctx context.Context) error

	// Begin starts the new version. Nothing restarts it before Settle.
	Begin(ctx context.Context, move Move) error

	// Settle makes the new version the installed one.
	Settle(ctx context.Context, move Move) error

	// Return removes the new version and starts the previous one.
	Return(ctx context.Context, move Move) error

	// Execute runs a version once with the configuration of the component and returns what it prints.
	Execute(ctx context.Context, move Move, version string, arguments ...string) ([]byte, error)

	// Running reports whether the component runs.
	Running(ctx context.Context) (bool, error)
}

// Limits bounds how long an updater waits for its component.
type Limits struct {
	Drain time.Duration

	Health time.Duration

	// Poll is the time between two looks at the component.
	Poll time.Duration
}

// Options configures an Updater.
type Options struct {
	Component update.Component

	// Version is that of the updater.
	Version string

	Source update.Source

	Verifier *trust.Verifier

	Driver Driver

	Mailbox *update.Mailbox

	Limits Limits

	Logger *slog.Logger

	// trip runs between steps in tests and interrupts the replacement with the error that it returns.
	trip func(point string) error
}

// Updater owns the journal of one component. Create it with New and call Run once.
type Updater struct {
	options Options

	// mutex guards status, which the heartbeat publishes while a replacement runs.
	mutex  sync.Mutex
	status update.Status
}

// New does not touch the component.
func New(options Options) *Updater {
	options.Limits.Drain = cmp.Or(options.Limits.Drain, 10*time.Minute)
	options.Limits.Health = cmp.Or(options.Limits.Health, 3*time.Minute)
	options.Limits.Poll = cmp.Or(options.Limits.Poll, time.Second)

	if options.Logger == nil {
		options.Logger = slog.New(slog.DiscardHandler)
	}

	return &Updater{options: options}
}

// fault is a failure with a stable code. Its message is shown to people and never holds output of a program.
type fault struct {
	code    string
	message string
	cause   error
}

func (fault *fault) Error() string {
	if fault.cause == nil {
		return fault.message
	}

	return fault.message + ": " + fault.cause.Error()
}

func (fault *fault) Unwrap() error {
	return fault.cause
}

// interruption marks an end that leaves the journal as it is, like a loss of power.
type interruption struct {
	cause error
}

func (interruption *interruption) Error() string {
	return "the updater was interrupted: " + interruption.cause.Error()
}

func (interruption *interruption) Unwrap() error {
	return interruption.cause
}

// Run finishes what an earlier process left, starts the component, and then waits for requests until ctx ends.
func (updater *Updater) Run(ctx context.Context) error {
	if err := updater.open(ctx); err != nil {
		return err
	}

	var heart sync.WaitGroup

	defer heart.Wait()

	heart.Go(func() { updater.beat(ctx) })

	for ctx.Err() == nil {
		if err := updater.turn(ctx); err != nil && ctx.Err() == nil {
			updater.options.Logger.Error("The updater will try again.", "error", err)

			wait(ctx, 10*updater.options.Limits.Poll)
		}

		wait(ctx, updater.options.Limits.Poll)
	}

	return nil
}

// open reads the journal before anything else happens.
func (updater *Updater) open(ctx context.Context) error {
	if err := updater.options.Mailbox.Prepare(); err != nil {
		return err
	}

	stored, err := updater.options.Mailbox.Status()

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the journal cannot be read, so nothing is changed: %w", err)
	}

	updater.status = update.Status{
		Format: update.Format, Component: updater.options.Component, Kind: updater.options.Driver.Kind(),
		Updater: updater.options.Version, Replacement: stored.Replacement,
	}

	updater.status.Installed, err = updater.options.Driver.Installed(ctx)

	if err != nil {
		return fmt.Errorf("find the installed version: %w", err)
	}

	return updater.publish()
}

// turn does the next piece of work, if there is any.
func (updater *Updater) turn(ctx context.Context) error {
	replacement := updater.status.Replacement

	if replacement != nil && !replacement.Ended() {
		return updater.recover(ctx, replacement)
	}

	if err := updater.options.Driver.Launch(ctx); err != nil {
		return fmt.Errorf("start the component: %w", err)
	}

	request, err := updater.options.Mailbox.Request()

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("the request was refused: %w", err)
	}

	if replacement != nil && replacement.ID == request.ID {
		return nil
	}

	return updater.Replace(ctx, request)
}

// beat shows the component that the updater works.
func (updater *Updater) beat(ctx context.Context) {
	for wait(ctx, update.Silence/4) {
		if err := updater.publish(); err != nil {
			updater.options.Logger.Warn("The status could not be written.", "error", err)
		}
	}
}

func (updater *Updater) publish() error {
	updater.mutex.Lock()

	defer updater.mutex.Unlock()

	updater.status.ReportedAt = time.Now().UTC()

	return updater.options.Mailbox.Publish(updater.status)
}

// change applies a change to the journal and returns once the disk has it.
func (updater *Updater) change(apply func(*update.Replacement)) error {
	updater.mutex.Lock()

	apply(updater.status.Replacement)

	updater.mutex.Unlock()

	if err := updater.publish(); err != nil {
		return &interruption{err}
	}

	return nil
}

func (updater *Updater) trip(ctx context.Context, point string) error {
	if err := ctx.Err(); err != nil {
		return &interruption{err}
	}

	if updater.options.trip == nil {
		return nil
	}

	if err := updater.options.trip(point); err != nil {
		return &interruption{err}
	}

	return nil
}

// stage records a stage before its work begins and its success afterwards.
func (updater *Updater) stage(ctx context.Context, stage update.Stage, message string, work func() error) error {
	err := updater.change(func(replacement *update.Replacement) {
		replacement.Stage = stage

		note(replacement, update.OutcomeStarted, "", message)
	})

	if err != nil {
		return err
	}

	updater.options.Logger.Info(message, "stage", stage)

	if err := updater.trip(ctx, "before "+string(stage)); err != nil {
		return err
	}

	if err := work(); err != nil {
		if ctx.Err() != nil {
			return &interruption{err}
		}

		return err
	}

	if err := updater.trip(ctx, "after "+string(stage)); err != nil {
		return err
	}

	return updater.change(func(replacement *update.Replacement) {
		note(replacement, update.OutcomeSucceeded, "", "Finished.")
	})
}

func note(replacement *update.Replacement, outcome update.Outcome, code string, message string) {
	replacement.Steps = append(slices.Clone(replacement.Steps), update.Step{
		Sequence: len(replacement.Steps) + 1, Stage: replacement.Stage, Outcome: outcome, Code: code, Message: message,
		At: time.Now().UTC(),
	})
}

// Replace carries out one request. It returns an error only when the outcome is still open.
func (updater *Updater) Replace(ctx context.Context, request update.Request) error {
	installed, err := updater.options.Driver.Installed(ctx)

	if err != nil {
		return fmt.Errorf("find the installed version: %w", err)
	}

	updater.mutex.Lock()

	replacement := &update.Replacement{
		Request: request, From: installed, State: update.StateRunning, StartedAt: time.Now().UTC(), Steps: []update.Step{},
	}

	updater.status.Replacement = replacement

	updater.mutex.Unlock()

	err = updater.advance(ctx, replacement)

	var interrupted *interruption

	if err == nil || errors.As(err, &interrupted) {
		return err
	}

	return updater.resolve(ctx, replacement, err)
}

func (updater *Updater) advance(ctx context.Context, replacement *update.Replacement) error {
	var manifest update.Manifest

	driver := updater.options.Driver

	err := updater.stage(ctx, update.StageVerifying, "Verifying the release.", func() (failure error) {
		manifest, failure = updater.examine(ctx, replacement)

		return failure
	})

	if err != nil {
		return err
	}

	move := Move{From: replacement.From, To: replacement.Version}
	pending := false

	err = updater.stage(ctx, update.StageStaging, "Obtaining the new version.", func() (failure error) {
		move.Artifact, failure = driver.Stage(ctx, manifest)

		if failure != nil {
			return classify(failure, "staging_failed", "The new version could not be prepared.")
		}

		if updater.options.Component == update.ComponentServer {
			pending, failure = updater.inspect(ctx, move)
		}

		return failure
	})

	if err != nil {
		return err
	}

	// The artifact is part of the journal, because a crash can leave the new version to be started by another process.
	if err := updater.change(func(current *update.Replacement) { current.Artifact = move.Artifact }); err != nil {
		return err
	}

	if updater.options.Component == update.ComponentAgent {
		err := updater.stage(ctx, update.StageDraining, "Waiting for running operations.", func() error {
			return updater.drain(ctx, replacement)
		})

		if err != nil {
			return err
		}
	}

	err = updater.stage(ctx, update.StageStopping, "Stopping the previous version.", func() error {
		return classify(driver.Stop(ctx), "stop_failed", "The previous version could not be stopped.")
	})

	if err != nil {
		return err
	}

	if pending {
		if err := updater.migrate(ctx, replacement, move); err != nil {
			return err
		}
	}

	err = updater.stage(ctx, update.StageChecking, "Trying the new version.", func() error {
		if err := driver.Begin(ctx, move); err != nil {
			return classify(err, "start_failed", "The new version could not be started.")
		}

		return updater.observe(ctx, replacement)
	})

	if err != nil {
		return err
	}

	return updater.complete(ctx, replacement)
}

// examine refuses a release that is not genuine or does not fit.
func (updater *Updater) examine(ctx context.Context, replacement *update.Replacement) (update.Manifest, error) {
	manifest, _, err := trust.Obtain(ctx, updater.options.Source, updater.options.Verifier, replacement.Version)

	if errors.Is(err, update.ErrUnavailable) {
		return update.Manifest{}, &fault{"update_source_unavailable", "The release could not be downloaded.", err}
	}

	if err != nil {
		return update.Manifest{}, &fault{"release_refused", "The release could not be verified.", err}
	}

	err = manifest.Fits(replacement.From)

	switch {
	case errors.Is(err, update.ErrOlder):
		return update.Manifest{}, &fault{"downgrade_unsupported", "An older or equal version is never installed.", err}
	case errors.Is(err, update.ErrSource):
		return update.Manifest{}, &fault{"source_too_old", "The release needs an intermediate version first.", err}
	case err != nil:
		return update.Manifest{}, &fault{"release_refused", "The release does not fit this installation.", err}
	}

	return manifest, nil
}

func (updater *Updater) inspect(ctx context.Context, move Move) (bool, error) {
	output, err := updater.options.Driver.Execute(ctx, move, move.To, "update", "inspect")

	if err != nil {
		return false, classify(err, "database_unreachable", "The new version could not read the database.")
	}

	var state struct {
		Pending int `json:"pending"`
	}

	if err := json.Unmarshal(output, &state); err != nil {
		return false, &fault{"staging_failed", "The new version gave no usable answer.", err}
	}

	return state.Pending > 0, nil
}

// drain waits until the agent says that no operation runs. Its process is not stopped otherwise.
func (updater *Updater) drain(ctx context.Context, replacement *update.Replacement) error {
	limit := time.Now().Add(updater.options.Limits.Drain)

	for time.Now().Before(limit) {
		answer, err := updater.options.Mailbox.Answer()

		if err == nil && answer.ID == replacement.ID && answer.Version == replacement.From && answer.Drained {
			return nil
		}

		if !wait(ctx, updater.options.Limits.Poll) {
			return ctx.Err()
		}
	}

	return &fault{"drain_timeout", "Operations were still running when the time for them ended.", nil}
}

// migrate copies the database unless an administrator vouched for a backup, and then changes it.
func (updater *Updater) migrate(ctx context.Context, replacement *update.Replacement, move Move) error {
	driver := updater.options.Driver

	if replacement.Snapshot != update.SnapshotExternal {
		name := "update_" + time.Now().UTC().Format("20060102150405")

		// The name is recorded first, so that a copy which a crash leaves behind can be found.
		if err := updater.change(func(current *update.Replacement) { current.Copy = name }); err != nil {
			return err
		}

		err := updater.stage(ctx, update.StageSnapshot, "Copying the database.", func() error {
			_, err := driver.Execute(ctx, move, move.From, "update", "copy", name)

			return classify(err, "snapshot_failed", "The database could not be copied.")
		})

		if err != nil {
			return err
		}
	}

	if err := updater.change(func(current *update.Replacement) { current.Migrated = true }); err != nil {
		return err
	}

	return updater.stage(ctx, update.StageMigrating, "Running the migrations.", func() error {
		_, err := driver.Execute(ctx, move, move.To, "update", "migrate")

		return classify(err, "migration_failed", "A migration failed.")
	})
}

// observe waits until the new version has checked everything that it needs.
func (updater *Updater) observe(ctx context.Context, replacement *update.Replacement) error {
	limit := time.Now().Add(updater.options.Limits.Health)
	absent := 0
	problem := ""

	for time.Now().Before(limit) {
		answer, err := updater.options.Mailbox.Answer()

		if err == nil && answer.ID == replacement.ID && answer.Version == replacement.Version {
			if answer.Healthy {
				return nil
			}

			problem = answer.Problem
		}

		running, err := updater.options.Driver.Running(ctx)

		if err == nil && !running {
			absent++
		} else {
			absent = 0
		}

		if absent >= 3 {
			return &fault{"start_failed", "The new version stopped by itself.", nil}
		}

		if !wait(ctx, updater.options.Limits.Poll) {
			return ctx.Err()
		}
	}

	message := "The new version was not healthy in time."

	if problem != "" {
		message += " It reported: " + problem
	}

	return &fault{"unhealthy", message, nil}
}

// complete passes the point after which the new version stays. Everything in it can be repeated.
func (updater *Updater) complete(ctx context.Context, replacement *update.Replacement) error {
	err := updater.stage(ctx, update.StageCommitted, "Keeping the new version.", func() error {
		move := Move{From: replacement.From, To: replacement.Version, Artifact: replacement.Artifact}

		if err := updater.options.Driver.Settle(ctx, move); err != nil {
			return &interruption{err}
		}

		return nil
	})

	if err != nil {
		return err
	}

	updater.mutex.Lock()

	updater.status.Installed = replacement.Version

	updater.mutex.Unlock()

	return updater.end(update.StateSucceeded)
}

func (updater *Updater) end(state update.State) error {
	return updater.change(func(replacement *update.Replacement) {
		now := time.Now().UTC()

		replacement.State = state
		replacement.FinishedAt = &now
	})
}

// recover decides by the journal alone which version is complete.
func (updater *Updater) recover(ctx context.Context, replacement *update.Replacement) error {
	updater.options.Logger.Warn("Finishing a replacement that was interrupted.", "stage", replacement.Stage)

	if replacement.Stage == update.StageCommitted {
		return updater.complete(ctx, replacement)
	}

	cause := &fault{"interrupted", "The updater stopped before the new version was confirmed.", nil}

	return updater.resolve(ctx, replacement, cause)
}

// resolve ends a replacement that failed before it was committed.
func (updater *Updater) resolve(ctx context.Context, replacement *update.Replacement, cause error) error {
	if replacement.Stage != update.StageRestoring {
		updater.options.Logger.Error("The replacement failed.", "stage", replacement.Stage, "error", cause)

		err := updater.change(func(current *update.Replacement) {
			current.Code, current.Message = describe(cause)

			note(current, update.OutcomeFailed, current.Code, current.Message)
		})

		if err != nil {
			return err
		}
	}

	if slices.Contains([]update.Stage{
		update.StageVerifying, update.StageStaging, update.StageDraining, "",
	}, replacement.Stage) {
		err := updater.change(func(current *update.Replacement) {
			current.Remedy = &update.Remedy{
				Automatic: true, Message: "Nothing was changed, and the previous version continues to run.",
				Instructions: []update.Instruction{},
			}
		})

		return errors.Join(err, updater.end(update.StateFailed))
	}

	return updater.restore(ctx, replacement)
}

func (updater *Updater) restore(ctx context.Context, replacement *update.Replacement) error {
	driver := updater.options.Driver
	move := Move{From: replacement.From, To: replacement.Version, Artifact: replacement.Artifact}
	manual := replacement.Migrated && replacement.Snapshot == update.SnapshotExternal

	err := updater.stage(ctx, update.StageRestoring, "Returning to the previous version.", func() error {
		if err := driver.Stop(ctx); err != nil {
			return fmt.Errorf("stop the new version: %w", err)
		}

		if err := updater.trip(ctx, "stopped for restoring"); err != nil {
			return err
		}

		if replacement.Migrated && !manual {
			if _, err := driver.Execute(ctx, move, move.From, "update", "restore", replacement.Copy); err != nil {
				return fmt.Errorf("return to the copy of the database: %w", err)
			}
		} else if replacement.Copy != "" {
			if _, err := driver.Execute(ctx, move, move.From, "update", "discard", replacement.Copy); err != nil {
				updater.options.Logger.Warn("An unfinished copy of the database was left.", "error", err)
			}
		}

		if err := updater.trip(ctx, "restored the database"); err != nil {
			return err
		}

		if err := driver.Return(ctx, move); err != nil {
			return fmt.Errorf("start the previous version: %w", err)
		}

		return nil
	})

	if err != nil {
		return err
	}

	remedy, state := updater.conclude(ctx, replacement, manual)

	if err := updater.change(func(current *update.Replacement) { current.Remedy = remedy }); err != nil {
		return err
	}

	return updater.end(state)
}

// conclude says what a person still has to do.
func (updater *Updater) conclude(
	ctx context.Context, replacement *update.Replacement, manual bool,
) (*update.Remedy, update.State) {
	if manual {
		return &update.Remedy{
			Message: "Migrations have changed the database, and only the backup that you confirmed can undo them. The " +
				"previous version is in place, but refuses to start until then.",
			Instructions: []update.Instruction{
				{Text: "Restore the database from the backup that was taken before this update."},
				{Text: "Version " + replacement.From + " starts by itself as soon as the database is restored. Check that it is ready."},
			},
		}, update.StateFailed
	}

	remedy := &update.Remedy{
		Automatic: true, Message: "Version " + replacement.From + " runs again.",
		Instructions: proceed(updater.options.Component, replacement),
	}

	if replacement.Migrated {
		remedy.Message += " The database is the one from before the update."
	}

	if !updater.confirm(ctx, replacement) {
		remedy.Message = "Version " + replacement.From + " was started again, but has not confirmed that it works. " +
			"The cause may therefore lie outside the release."

		remedy.Instructions = []update.Instruction{
			{Text: "Read the log of the " + string(updater.options.Component) + " on its machine."},
			{Text: "Check that it can reach everything that it needs, such as the database or the Runtime server."},
		}
	}

	return remedy, update.StateRestored
}

// proceed tells a person what to do after the previous version has returned.
func proceed(component update.Component, replacement *update.Replacement) []update.Instruction {
	switch replacement.Code {
	case "snapshot_failed":
		return []update.Instruction{
			{Text: "Read the reason in the log of the updater. The machine of the database needs free space for the copy, " +
				"its access rules have to allow connections to the copy, and no other program may be connected to the " +
				"database. You can also take a backup yourself and choose an external one."},
			{Text: "Start the update to version " + replacement.Version + " again."},
		}
	case "interrupted":
		return []update.Instruction{
			{Text: "Find out why the updater stopped, for example because its machine was restarted."},
			{Text: "Start the update to version " + replacement.Version + " again."},
		}
	}

	return []update.Instruction{
		{Text: "Read the log of the updater on the machine of the " + string(component) + ". It shows why version " +
			replacement.Version + " failed."},
		{Text: "Correct the cause and start the update again, or keep version " + replacement.From + " and update to a " +
			"later release. An automatic run does not try version " + replacement.Version + " again."},
	}
}

func (updater *Updater) confirm(ctx context.Context, replacement *update.Replacement) bool {
	limit := time.Now().Add(updater.options.Limits.Health)

	for time.Now().Before(limit) {
		answer, err := updater.options.Mailbox.Answer()

		if err == nil && answer.ID == replacement.ID && answer.Version == replacement.From && answer.Healthy {
			return true
		}

		if !wait(ctx, updater.options.Limits.Poll) {
			return false
		}
	}

	return false
}

func classify(err error, code string, message string) error {
	if err == nil {
		return nil
	}

	var known *fault

	if errors.As(err, &known) {
		return err
	}

	if errors.Is(err, update.ErrUntrusted) {
		return &fault{"release_refused", "The downloaded files are not those of the release.", err}
	}

	if errors.Is(err, update.ErrUnavailable) {
		return &fault{"update_source_unavailable", "The release could not be downloaded.", err}
	}

	return &fault{code, message, err}
}

func describe(err error) (string, string) {
	var known *fault

	if errors.As(err, &known) {
		return known.code, strings.TrimSpace(known.message)
	}

	return "update_failed", "The update failed. The log of the updater has the reason."
}

// wait returns false when ctx ends first.
func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
