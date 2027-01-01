package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/update"
)

const (
	// pointerName is the file that names the installed version.
	pointerName = "current.json"

	// executing bounds work on the database, which takes as long as the database is large.
	executing = 6 * time.Hour

	// introducing bounds the first run of a new program.
	introducing = time.Minute

	// enduring is how long a program has to run before its next failure counts as the first.
	enduring = time.Minute
)

// ProcessOptions configures a Process.
type ProcessOptions struct {
	Component update.Component

	// Directory holds one directory for each version, and nothing else may be written there.
	Directory string

	// Seed is a directory with the programs of the version to install when there is none.
	Seed string

	// Arguments are passed to the component, after the command that starts it.
	Arguments []string

	// Environment is that of the component.
	Environment []string

	// Grace is how long the component may take to stop.
	Grace time.Duration

	Source update.Source

	Output io.Writer

	Logger *slog.Logger

	trip func(point string) error
}

// Process runs the component as its child, so that it can replace the program. The component stops when the updater
// does, which leaves the service manager one program to look after.
type Process struct {
	options ProcessOptions

	// mutex guards the child and how soon it is started again after it ended.
	mutex    sync.Mutex
	child    *child
	failures int
	next     time.Time
}

type child struct {
	version string
	command *exec.Cmd
	input   io.WriteCloser
	done    chan struct{}
	began   time.Time
}

// NewProcess does not start anything.
func NewProcess(options ProcessOptions) *Process {
	if options.Grace == 0 {
		options.Grace = 90 * time.Second
	}

	if options.Output == nil {
		options.Output = os.Stderr
	}

	if options.Logger == nil {
		options.Logger = slog.New(slog.DiscardHandler)
	}

	return &Process{options: options}
}

// Kind returns how the component is installed.
func (process *Process) Kind() update.Kind {
	return update.KindProcess
}

func (process *Process) program() string {
	name := "runtime-" + string(process.options.Component)

	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	return name
}

func (process *Process) home(version string) string {
	return filepath.Join(process.options.Directory, "versions", version)
}

type pointer struct {
	Version string `json:"version"`
}

// Installed reads which version is current, and installs the one beside the updater when there is none yet.
func (process *Process) Installed(ctx context.Context) (string, error) {
	content, err := os.ReadFile(filepath.Join(process.options.Directory, pointerName))

	if errors.Is(err, fs.ErrNotExist) {
		return process.adopt(ctx)
	}

	if err != nil {
		return "", fmt.Errorf("read the current version: %w", err)
	}

	var current pointer

	if err := json.Unmarshal(content, &current); err != nil {
		return "", fmt.Errorf("read the current version: %w", err)
	}

	if current.Version == "" || filepath.Base(current.Version) != current.Version {
		return "", errors.New("the current version is not valid")
	}

	return current.Version, nil
}

// adopt copies the programs that were unpacked beside the updater, so that the first installation needs no other step.
func (process *Process) adopt(ctx context.Context) (string, error) {
	source := process.options.Seed
	version, err := process.introduce(ctx, filepath.Join(source, process.program()))

	if err != nil {
		return "", fmt.Errorf("no version is installed, and the directory of the updater has none: %w", err)
	}

	if filepath.Base(version) != version {
		return "", errors.New("the program gives an invalid version")
	}

	target := process.home(version)

	if err := os.RemoveAll(target); err != nil {
		return "", fmt.Errorf("prepare the first version: %w", err)
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", fmt.Errorf("prepare the first version: %w", err)
	}

	if err := copyFile(filepath.Join(source, process.program()), filepath.Join(target, process.program())); err != nil {
		return "", err
	}

	dashboard := filepath.Join(source, "dashboard")

	if _, err := os.Stat(dashboard); err == nil && process.options.Component == update.ComponentServer {
		if err := os.CopyFS(filepath.Join(target, "dashboard"), os.DirFS(dashboard)); err != nil {
			return "", fmt.Errorf("copy the dashboard: %w", err)
		}
	}

	return version, process.point(version)
}

func copyFile(source string, target string) (failure error) {
	input, err := os.Open(source)

	if err != nil {
		return fmt.Errorf("copy program: %w", err)
	}

	defer input.Close()

	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)

	if err != nil {
		return fmt.Errorf("copy program: %w", err)
	}

	defer func() {
		failure = errors.Join(failure, output.Close())
	}()

	if _, err := io.Copy(output, input); err != nil {
		return fmt.Errorf("copy program: %w", err)
	}

	return output.Sync()
}

func (process *Process) point(version string) error {
	content, err := json.Marshal(pointer{version})

	if err != nil {
		return fmt.Errorf("encode the current version: %w", err)
	}

	return update.WriteFile(filepath.Join(process.options.Directory, pointerName), content, 0o644)
}

// introduce runs a program once to learn its version.
func (process *Process) introduce(ctx context.Context, path string) (string, error) {
	limited, cancel := context.WithTimeout(ctx, introducing)

	defer cancel()

	output, err := exec.CommandContext(limited, path, "version").Output()

	if err != nil {
		return "", fmt.Errorf("run %s: %w", filepath.Base(path), err)
	}

	return strings.TrimSpace(string(output)), nil
}

// Stage unpacks the release beside the installed one.
func (process *Process) Stage(ctx context.Context, manifest update.Manifest) (string, error) {
	archive, err := manifest.FindArchive(runtime.GOOS, runtime.GOARCH)

	if err != nil {
		return "", &fault{"artifact_missing", "The release has no programs for this system.", err}
	}

	staging := filepath.Join(process.options.Directory, "staging")

	if err := errors.Join(os.RemoveAll(staging), os.MkdirAll(filepath.Join(staging, "content"), 0o755)); err != nil {
		return "", fmt.Errorf("prepare directory: %w", err)
	}

	download := filepath.Join(staging, archive.Name)

	if err := update.Fetch(ctx, process.options.Source, manifest.Version, archive, download); err != nil {
		return "", err
	}

	if err := update.Unpack(download, filepath.Join(staging, "content")); err != nil {
		return "", err
	}

	version, err := process.introduce(ctx, filepath.Join(staging, "content", process.program()))

	if err != nil {
		return "", &fault{"start_failed", "The new program does not run on this system.", err}
	}

	if version != manifest.Version {
		return "", &fault{"release_refused", "The new program gives another version than its release.", nil}
	}

	target := process.home(manifest.Version)

	if err := errors.Join(os.RemoveAll(target), os.MkdirAll(filepath.Dir(target), 0o755)); err != nil {
		return "", fmt.Errorf("prepare directory: %w", err)
	}

	if err := rename(filepath.Join(staging, "content"), target); err != nil {
		return "", err
	}

	return "", os.RemoveAll(staging)
}

// rename tries again, because virus scanners on Windows open new programs for a moment.
func rename(source string, target string) error {
	for attempt := 0; ; attempt++ {
		err := os.Rename(source, target)

		if err == nil {
			return nil
		}

		if attempt == 50 {
			return fmt.Errorf("place the new version: %w", err)
		}

		time.Sleep(100 * time.Millisecond)
	}
}

// Launch starts the installed version again after it ended, with growing pauses.
func (process *Process) Launch(ctx context.Context) error {
	process.mutex.Lock()

	current, due := process.child, time.Now().After(process.next)

	process.mutex.Unlock()

	if current != nil {
		if current.alive() {
			return nil
		}

		process.mutex.Lock()

		if time.Since(current.began) >= enduring {
			process.failures = 0
		}

		process.failures++

		process.next = time.Now().Add(min(time.Second<<min(process.failures, 6), time.Minute))
		process.child = nil

		process.mutex.Unlock()

		process.options.Logger.Warn("The component ended and will be started again.", "version", current.version)

		return nil
	}

	if !due {
		return nil
	}

	version, err := process.Installed(ctx)

	if err != nil {
		return err
	}

	return process.start(version)
}

func (child *child) alive() bool {
	select {
	case <-child.done:
		return false
	default:
		return true
	}
}

func (process *Process) command(ctx context.Context, version string, arguments ...string) *exec.Cmd {
	home := process.home(version)
	command := exec.CommandContext(ctx, filepath.Join(home, process.program()), arguments...)

	command.Env = append(append([]string{}, process.options.Environment...),
		update.DirectoryVariable+"="+filepath.Join(process.options.Directory, "exchange"))

	if _, err := os.Stat(filepath.Join(home, "dashboard")); err == nil {
		command.Env = append(command.Env, "RUNTIME_DASHBOARD_DIR="+filepath.Join(home, "dashboard"))
	}

	command.Stderr = process.options.Output

	return command
}

// start gives the component an input that ends when it has to stop. This works on every system, and also when the
// updater is killed.
func (process *Process) start(version string) error {
	var arguments []string

	if process.options.Component == update.ComponentAgent {
		arguments = append(arguments, "run")
	}

	command := process.command(context.Background(), version, append(arguments, process.options.Arguments...)...)

	command.Env = append(command.Env, update.SupervisedVariable+"=1")
	command.Stdout = process.options.Output

	input, err := command.StdinPipe()

	if err != nil {
		return fmt.Errorf("prepare the component: %w", err)
	}

	if err := command.Start(); err != nil {
		return fmt.Errorf("start the component: %w", err)
	}

	started := &child{version: version, command: command, input: input, done: make(chan struct{}), began: time.Now()}

	go func() {
		_ = command.Wait()

		close(started.done)
	}()

	process.mutex.Lock()

	process.child = started

	process.mutex.Unlock()

	return nil
}

// Stop closes the input of the component and ends it when it takes too long.
func (process *Process) Stop(ctx context.Context) error {
	process.mutex.Lock()

	current := process.child

	process.child, process.failures, process.next = nil, 0, time.Time{}

	process.mutex.Unlock()

	if current == nil {
		return nil
	}

	_ = current.input.Close()

	select {
	case <-current.done:
		return nil
	case <-time.After(process.options.Grace):
	case <-ctx.Done():
	}

	if err := current.command.Process.Kill(); err != nil && current.alive() {
		return fmt.Errorf("end the component: %w", err)
	}

	<-current.done

	return nil
}

// Begin starts the new version, which nothing starts again until it is settled.
func (process *Process) Begin(ctx context.Context, move Move) error {
	if err := process.Stop(ctx); err != nil {
		return err
	}

	return process.start(move.To)
}

// Settle names the new version as the current one and removes those before the previous one.
func (process *Process) Settle(ctx context.Context, move Move) error {
	if err := process.point(move.To); err != nil {
		return err
	}

	if process.options.trip != nil {
		if err := process.options.trip("pointed"); err != nil {
			return err
		}
	}

	entries, err := os.ReadDir(filepath.Join(process.options.Directory, "versions"))

	if err != nil {
		return fmt.Errorf("list versions: %w", err)
	}

	for _, entry := range entries {
		if entry.Name() == move.To || entry.Name() == move.From {
			continue
		}

		if err := os.RemoveAll(process.home(entry.Name())); err != nil {
			process.options.Logger.Warn("An old version could not be removed.", "version", entry.Name(), "error", err)
		}
	}

	return process.Launch(ctx)
}

// Return starts the previous version, which is still the current one, and removes the new one.
func (process *Process) Return(ctx context.Context, move Move) error {
	if err := process.Stop(ctx); err != nil {
		return err
	}

	if err := process.point(move.From); err != nil {
		return err
	}

	if err := os.RemoveAll(process.home(move.To)); err != nil {
		process.options.Logger.Warn("The refused version could not be removed.", "version", move.To, "error", err)
	}

	return process.Launch(ctx)
}

// Execute runs a version once. Its errors go to the log of the component, because they can quote the configuration.
func (process *Process) Execute(
	ctx context.Context, _ Move, version string, arguments ...string,
) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, executing)

	defer cancel()

	var output bytes.Buffer

	command := process.command(limited, version, arguments...)
	command.Stdout = &output

	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("run version %s: %w", version, err)
	}

	return output.Bytes(), nil
}

// Running reports whether the component runs.
func (process *Process) Running(context.Context) (bool, error) {
	process.mutex.Lock()

	defer process.mutex.Unlock()

	return process.child != nil && process.child.alive(), nil
}
