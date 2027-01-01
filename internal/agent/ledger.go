package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// remembered is how many operations are kept for each instance.
	remembered = 64

	// wording bounds the message kept with an outcome.
	wording = 4096
)

var (
	errRepeated = errors.New("this attempt was already received")

	errSuperseded = errors.New("a newer operation has already acted on this instance")

	errLedger = errors.New("the record of earlier operations cannot be read")

	errFenced = errors.New("the instance has been placed again since this operation was issued")
)

// ledger remembers what each instance's operations did, so that a repeated one cannot act twice. It outlives the
// instance, because a removal can be repeated too. The caller must hold an instance to change its book.
type ledger struct {
	directory string
	trip      func(step string) error

	mutex  sync.Mutex
	books  map[string]book
	owners map[string]string
}

// book lists one instance's operations in the order they first arrived.
type book struct {
	// Floor is the newest operation that was dropped to keep the book bounded.
	Floor string `json:"floor,omitempty"`

	// Placement is the newest generation of the instance's assignment that any operation carried. It outlives the
	// instance's own record, which a removal takes away.
	Placement int64 `json:"placement,omitempty"`

	// Rebuilt is true after a damaged book was replaced, until an operation arrives that cannot have acted before.
	Rebuilt bool `json:"rebuilt,omitempty"`

	Deeds []deed `json:"deeds"`

	damaged bool
}

// deed is one operation and the effects a later attempt must not repeat. It never holds a secret.
type deed struct {
	Operation string `json:"operation"`

	Kind protocol.Kind `json:"kind"`

	// Digest is the manifest the operation was authorised to deploy.
	Digest string `json:"digest,omitempty"`

	Attempt int `json:"attempt"`

	Placement int64 `json:"placement"`

	// Doubtful is true when an earlier attempt may have acted but its record was lost.
	Doubtful bool `json:"doubtful,omitempty"`

	// Restarting is true once Process holds the process that a restart replaces.
	Restarting bool `json:"restarting,omitempty"`

	Process string `json:"process,omitempty"`

	// Retired names the retention directory a removal moves the instance to.
	Retired string `json:"retired,omitempty"`

	// Hooks lists the hooks that have run or may have run.
	Hooks []rite `json:"hooks,omitempty"`

	// Applied is what the operation's files, or its command, mean for change hooks.
	Applied *applied `json:"applied,omitempty"`

	// Installation is what a reinstallation has produced, so that a later attempt does not run the procedure again.
	Installation string `json:"installation,omitempty"`

	// Failure is why a deployed release was given up, recorded before it is rolled back.
	Failure *failure `json:"failure,omitempty"`

	// Result is set once the operation has ended.
	Result *protocol.Result `json:"result,omitempty"`
}

type failure struct {
	Code string `json:"code"`

	Message string `json:"message"`
}

// openLedger reads every book. A damaged one stops operations on its own instance only, until mend replaces it.
func openLedger(directory string, trip func(string) error) (*ledger, error) {
	entries, err := os.ReadDir(directory)

	if err != nil {
		return nil, fmt.Errorf("read operation ledger: %w", err)
	}

	ledger := &ledger{
		directory: directory,
		trip:      trip,
		books:     make(map[string]book, len(entries)),
		owners:    make(map[string]string),
	}

	for _, entry := range entries {
		instance, found := strings.CutSuffix(entry.Name(), ".json")

		if !found {
			continue
		}

		var content book

		if err := readRecord(filepath.Join(directory, entry.Name()), &content); err != nil {
			content = book{damaged: true}
		}

		ledger.adopt(instance, content)
	}

	return ledger, nil
}

// enter records an attempt before it may act and returns what earlier attempts did. An operation that must not act
// returns an error, except a completed one, whose deed holds its result.
func (ledger *ledger) enter(operation protocol.Operation) (deed, error) {
	ledger.mutex.Lock()

	current := ledger.books[operation.InstanceID]
	owner, known := ledger.owners[operation.ID]

	ledger.mutex.Unlock()

	if current.damaged {
		return deed{}, errLedger
	}

	if operation.Attempt < 1 || operation.Placement < 1 || (known && owner != operation.InstanceID) {
		return deed{}, errRepeated
	}

	// Erasing moved data concerns a former placement, so a newer one on the same machine does not supersede it.
	former := operation.Kind == protocol.KindErase && operation.Erase != nil

	if operation.Placement < current.Placement && !former {
		return deed{}, errFenced
	}

	entry := deed{Operation: operation.ID, Kind: operation.Kind}

	if operation.Release != nil {
		entry.Digest = operation.Release.Digest
	}

	index := current.find(operation.ID)

	if index < 0 {
		if precedes(operation.ID, current.Floor) {
			return deed{}, errRepeated
		}

		// The control plane issues a first attempt once, so only a later one can have acted before.
		entry.Doubtful = current.Rebuilt && operation.Attempt > 1
		index = len(current.Deeds)
	} else {
		earlier := current.Deeds[index]

		if operation.Attempt <= earlier.Attempt || earlier.Kind != entry.Kind || earlier.Digest != entry.Digest {
			return deed{}, errRepeated
		}

		entry = earlier
	}

	entry.Attempt = operation.Attempt
	entry.Placement = operation.Placement

	if err := ledger.amend(operation.InstanceID, entry); err != nil {
		return deed{}, err
	}

	// A removal is refused even before a newer operation has ended, because the files may already be that operation's.
	newer := func(later deed) bool { return later.Result != nil || entry.Kind == protocol.KindRemove }

	if index < len(current.Deeds) && entry.Result == nil && slices.ContainsFunc(current.Deeds[index+1:], newer) {
		return entry, errSuperseded
	}

	return entry, nil
}

// mend keeps the bytes of a damaged book aside and starts a new one that knows its history is missing. The observe
// function runs before the damaged book is replaced, so an interruption cannot hide the damage.
func (ledger *ledger) mend(instance string, observe func()) error {
	var content book

	location := filepath.Join(ledger.directory, instance+".json")
	err := readRecord(location, &content)

	if err == nil {
		ledger.adopt(instance, content)

		return nil
	}

	if !errors.Is(err, errCorrupt) {
		return fmt.Errorf("%w: %w", errLedger, err)
	}

	if err := ledger.trip("ledger:quarantine"); err != nil {
		return err
	}

	if err := quarantine(location, filepath.Join(ledger.directory, instance)); err != nil {
		return fmt.Errorf("%w: keep damaged record: %w", errLedger, err)
	}

	observe()

	if err := ledger.trip("ledger:rebuild"); err != nil {
		return err
	}

	content = book{Rebuilt: true}

	if err := writeRecord(location, content); err != nil {
		return fmt.Errorf("%w: replace damaged record: %w", errLedger, err)
	}

	ledger.adopt(instance, content)

	return nil
}

// broken lists the instances whose book is damaged.
func (ledger *ledger) broken() []string {
	ledger.mutex.Lock()

	defer ledger.mutex.Unlock()

	var damaged []string

	for instance, content := range ledger.books {
		if content.damaged {
			damaged = append(damaged, instance)
		}
	}

	return damaged
}

func (ledger *ledger) placement(instance string) int64 {
	ledger.mutex.Lock()

	defer ledger.mutex.Unlock()

	return ledger.books[instance].Placement
}

// recall returns what an operation did, unless its record was dropped or lost.
func (ledger *ledger) recall(instance, operation string) (deed, bool) {
	ledger.mutex.Lock()

	defer ledger.mutex.Unlock()

	current := ledger.books[instance]
	index := current.find(operation)

	if index < 0 {
		return deed{}, false
	}

	return current.Deeds[index], true
}

// amend replaces what is known about one operation. It returns once that is on disk.
func (ledger *ledger) amend(instance string, entry deed) error {
	ledger.mutex.Lock()

	current := ledger.books[instance]

	ledger.mutex.Unlock()

	current.Deeds = slices.Clone(current.Deeds)
	current.Placement = max(current.Placement, entry.Placement)

	if index := current.find(entry.Operation); index >= 0 {
		current.Deeds[index] = entry
	} else {
		current.Deeds = append(current.Deeds, entry)

		// Operations on one instance are issued in order, so everything older has ended.
		if current.Rebuilt && !entry.Doubtful {
			current.Rebuilt = false
			current.Floor = entry.Operation
		}
	}

	var dropped []deed

	if extra := len(current.Deeds) - remembered; extra > 0 {
		dropped = slices.Clone(current.Deeds[:extra])
		current.Deeds = slices.Delete(current.Deeds, 0, extra)
	}

	for _, old := range dropped {
		if current.Floor == "" || precedes(current.Floor, old.Operation) {
			current.Floor = old.Operation
		}
	}

	if err := ledger.trip("ledger:record"); err != nil {
		return err
	}

	if err := writeRecord(filepath.Join(ledger.directory, instance+".json"), current); err != nil {
		return fmt.Errorf("record operation: %w", err)
	}

	ledger.adopt(instance, current)

	ledger.mutex.Lock()

	defer ledger.mutex.Unlock()

	for _, old := range dropped {
		delete(ledger.owners, old.Operation)
	}

	return nil
}

func (ledger *ledger) adopt(instance string, content book) {
	ledger.mutex.Lock()

	defer ledger.mutex.Unlock()

	ledger.books[instance] = content

	for _, entry := range content.Deeds {
		ledger.owners[entry.Operation] = instance
	}
}

func (book book) find(operation string) int {
	return slices.IndexFunc(book.Deeds, func(entry deed) bool { return entry.Operation == operation })
}

// precedes reports whether first was created no later than second. Only time-ordered identifiers can tell.
func precedes(first, second string) bool {
	return ordered(first) && ordered(second) && strings.ToLower(first) <= strings.ToLower(second)
}

func ordered(id string) bool {
	return len(id) == 36 && id[14] == '7'
}

// summarise returns what is kept of a result. Its events were already delivered or no longer matter.
func summarise(result protocol.Result) *protocol.Result {
	result.Events = nil
	result.Instance = nil

	if len(result.Message) > wording {
		result.Message = strings.ToValidUTF8(result.Message[:wording], "")
	}

	return &result
}
