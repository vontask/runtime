package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// DirectoryVariable names the directory that a component shares with its updater.
const DirectoryVariable = "RUNTIME_UPDATE_DIRECTORY"

const (
	// Silence is how long an updater may say nothing before it counts as silent.
	Silence = 2 * time.Minute

	requestName = "request.json"

	answerName = "answer.json"

	statusName = "status.json"

	// requestLimit bounds what an updater reads from its component.
	requestLimit = 4 << 10

	// statusLimit bounds what a component reads from its updater.
	statusLimit = 1 << 20
)

var identifierPattern = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Component is what an updater replaces.
type Component string

const (
	ComponentServer Component = "server"

	ComponentAgent Component = "agent"
)

// Kind is how an updater replaces its component.
type Kind string

const (
	KindDocker Kind = "docker"

	KindProcess Kind = "process"
)

// Snapshot is how the database is recovered when migrations run.
type Snapshot string

const (
	SnapshotAutomatic Snapshot = "automatic"

	SnapshotExternal Snapshot = "external"
)

// Stage is where a replacement is.
type Stage string

const (
	StageVerifying Stage = "verifying"

	StageStaging Stage = "staging"

	StageDraining Stage = "draining"

	StageStopping Stage = "stopping"

	StageSnapshot Stage = "snapshot"

	StageMigrating Stage = "migrating"

	StageChecking Stage = "checking"

	// StageCommitted is the point after which the new version stays.
	StageCommitted Stage = "committed"

	StageRestoring Stage = "restoring"
)

// State is how a replacement stands.
type State string

const (
	StateRunning State = "running"

	StateSucceeded State = "succeeded"

	// StateRestored means that the replacement failed and the previous version runs again.
	StateRestored State = "restored"

	StateFailed State = "failed"
)

// Outcome is how a step ended.
type Outcome string

const (
	OutcomeStarted Outcome = "started"

	OutcomeSucceeded Outcome = "succeeded"

	OutcomeFailed Outcome = "failed"
)

// Request is everything that a component can ask of its updater.
type Request struct {
	ID string `json:"id"`

	Version string `json:"version"`

	// Snapshot is empty for an agent.
	Snapshot Snapshot `json:"snapshot,omitempty"`
}

// Answer tells the updater what it cannot observe itself.
type Answer struct {
	// ID is that of the request that the answer belongs to.
	ID string `json:"id"`

	// Version is the one that answers.
	Version string `json:"version"`

	// Drained means that no operation runs and none will begin.
	Drained bool `json:"drained,omitempty"`

	// Healthy means that everything the version needs has been checked.
	Healthy bool `json:"healthy,omitempty"`

	// Problem says why it is not healthy yet.
	Problem string `json:"problem,omitempty"`
}

// Status is everything that an updater tells its component.
type Status struct {
	Format int `json:"format"`

	Component Component `json:"component"`

	Kind Kind `json:"kind"`

	// Updater is the version of the updater itself.
	Updater string `json:"updater"`

	Installed string `json:"installed,omitempty"`

	ReportedAt time.Time `json:"reportedAt"`

	// Replacement is the last one, whether or not it has ended.
	Replacement *Replacement `json:"replacement,omitempty"`
}

// Replacement is the journal of one replacement. It decides which version is complete after a crash.
type Replacement struct {
	Request

	From string `json:"from"`

	Stage Stage `json:"stage"`

	State State `json:"state"`

	Code string `json:"code,omitempty"`

	Message string `json:"message,omitempty"`

	Remedy *Remedy `json:"remedy,omitempty"`

	// Artifact is what the updater starts for the new version.
	Artifact string `json:"artifact,omitempty"`

	// Copy names the database copy, and Migrated is set before the first migration begins.
	Copy string `json:"copy,omitempty"`

	Migrated bool `json:"migrated,omitempty"`

	StartedAt time.Time `json:"startedAt"`

	FinishedAt *time.Time `json:"finishedAt,omitempty"`

	Steps []Step `json:"steps"`
}

// Ended reports whether the updater has nothing left to do.
func (replacement *Replacement) Ended() bool {
	return replacement.State != StateRunning
}

// Remedy says what became of a component and what a person has to do.
type Remedy struct {
	Automatic bool `json:"automatic"`

	Message string `json:"message"`

	Instructions []Instruction `json:"instructions"`
}

// Instruction is one step for a person. Its command never contains a secret.
type Instruction struct {
	Text string `json:"text"`

	Command string `json:"command,omitempty"`
}

// Step is one entry of the journal.
type Step struct {
	Sequence int `json:"sequence"`

	Stage Stage `json:"stage"`

	Outcome Outcome `json:"outcome"`

	Code string `json:"code,omitempty"`

	Message string `json:"message"`

	At time.Time `json:"at"`
}

// Mailbox is the pair of directories between a component and its updater. A nil mailbox belongs to a component without
// an updater.
type Mailbox struct {
	directory string
}

// NewMailbox returns nil when no directory is given.
func NewMailbox(directory string) *Mailbox {
	if directory == "" {
		return nil
	}

	return &Mailbox{directory: directory}
}

// Prepare creates the directories. Only the updater calls it.
func (mailbox *Mailbox) Prepare() error {
	for _, name := range []string{"requests", "status"} {
		if err := os.MkdirAll(filepath.Join(mailbox.directory, name), 0o755); err != nil {
			return fmt.Errorf("create update directory: %w", err)
		}
	}

	return nil
}

// Send asks the updater for a replacement. A later request takes the place of one that the updater has not seen.
func (mailbox *Mailbox) Send(request Request) error {
	return writeJSON(filepath.Join(mailbox.directory, "requests", requestName), request)
}

// Withdraw takes back a request, whether or not the updater has seen it. What the updater has begun continues.
func (mailbox *Mailbox) Withdraw() error {
	err := os.Remove(filepath.Join(mailbox.directory, "requests", requestName))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("withdraw the request for an update: %w", err)
	}

	return nil
}

// Respond tells the updater how the component stands.
func (mailbox *Mailbox) Respond(answer Answer) error {
	return writeJSON(filepath.Join(mailbox.directory, "requests", answerName), answer)
}

// Publish stores the status durably. Only the updater calls it.
func (mailbox *Mailbox) Publish(status Status) error {
	return writeJSON(filepath.Join(mailbox.directory, "status", statusName), status)
}

// Status returns what the updater published last. Its absence means that no updater has run.
func (mailbox *Mailbox) Status() (Status, error) {
	content, err := readRegular(filepath.Join(mailbox.directory, "status"), statusName, statusLimit)

	if err != nil {
		return Status{}, err
	}

	var status Status

	if err := json.Unmarshal(content, &status); err != nil {
		return Status{}, fmt.Errorf("read updater status: %w", err)
	}

	if status.Format != Format {
		return Status{}, fmt.Errorf("the updater status has format %d, and this build reads %d", status.Format, Format)
	}

	return status, nil
}

// Request returns what the component asks for. It refuses anything that is not exactly a request.
func (mailbox *Mailbox) Request() (Request, error) {
	var request Request

	if err := mailbox.receive(requestName, &request); err != nil {
		return Request{}, err
	}

	if !identifierPattern.MatchString(request.ID) {
		return Request{}, errors.New("the request has no valid ID")
	}

	if !slices.Contains([]Snapshot{"", SnapshotAutomatic, SnapshotExternal}, request.Snapshot) {
		return Request{}, errors.New("the request names an unknown kind of database recovery")
	}

	if _, err := ParseVersion(request.Version); err != nil {
		return Request{}, err
	}

	return request, nil
}

// Answer returns what the component last said.
func (mailbox *Mailbox) Answer() (Answer, error) {
	var answer Answer

	err := mailbox.receive(answerName, &answer)

	return answer, err
}

func (mailbox *Mailbox) receive(name string, target any) error {
	content, err := readRegular(filepath.Join(mailbox.directory, "requests"), name, requestLimit)

	if err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.DisallowUnknownFields()

	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s holds more than one value", name)
	}

	return nil
}

// Trial returns the replacement that a version is being tried for, or nil. Such a version may change nothing yet.
func (mailbox *Mailbox) Trial(version string) (*Replacement, error) {
	if mailbox == nil {
		return nil, nil
	}

	status, err := mailbox.Status()

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	replacement := status.Replacement

	if replacement == nil || replacement.Version != version || replacement.Stage == StageCommitted {
		return nil, nil
	}

	return replacement, nil
}

// readRegular refuses links, so that whoever owns the other side cannot make this one read another file.
func readRegular(directory string, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return nil, fmt.Errorf("open update directory: %w", err)
	}

	defer root.Close()

	named, err := root.Lstat(name)

	if err != nil {
		return nil, fmt.Errorf("find %s: %w", name, err)
	}

	if !named.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not an ordinary file", name)
	}

	file, err := root.Open(name)

	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}

	defer file.Close()

	opened, err := file.Stat()

	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", name, err)
	}

	// The writer may have replaced the file in between, which is harmless unless it became something else.
	if !opened.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not an ordinary file", name)
	}

	content, err := io.ReadAll(io.LimitReader(file, limit+1))

	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}

	if int64(len(content)) > limit {
		return nil, fmt.Errorf("%s is too large", name)
	}

	return content, nil
}

func writeJSON(path string, value any) error {
	content, err := json.MarshalIndent(value, "", "  ")

	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}

	return WriteFile(path, append(content, '\n'), 0o644)
}

// WriteFile replaces a file completely or not at all, and returns once the disk has it.
func WriteFile(path string, content []byte, mode fs.FileMode) (failure error) {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, "."+filepath.Base(path)+"-*")

	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}

	defer func() {
		if failure != nil {
			_ = os.Remove(file.Name())
		}
	}()

	_, err = file.Write(content)
	err = errors.Join(err, os.Chmod(file.Name(), mode), file.Sync(), file.Close())

	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}

	// Windows refuses to replace a file while somebody reads it.
	for attempt := 0; ; attempt++ {
		err = os.Rename(file.Name(), path)

		if err == nil {
			break
		}

		if attempt == 50 {
			return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
		}

		time.Sleep(20 * time.Millisecond)
	}

	return syncDirectory(directory)
}
