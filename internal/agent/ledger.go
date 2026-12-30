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

	// Restarting is true once Process holds the process that a restart replaces.
	Restarting bool `json:"restarting,omitempty"`

	Process string `json:"process,omitempty"`

	// Retired names the retention directory a removal moves the instance to.
	Retired string `json:"retired,omitempty"`

	// Failure is why a deployed release was given up, recorded before it is rolled back.
	Failure *failure `json:"failure,omitempty"`

	// Result is set once the operation has ended.
	Result *protocol.Result `json:"result,omitempty"`
}

type failure struct {
	Code string `json:"code"`

	Message string `json:"message"`
}

// openLedger reads every book. A damaged one stops operations on its own instance only.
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

	if operation.Attempt < 1 || (known && owner != operation.InstanceID) {
		return deed{}, errRepeated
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

		index = len(current.Deeds)
	} else {
		earlier := current.Deeds[index]

		if operation.Attempt <= earlier.Attempt || earlier.Kind != entry.Kind || earlier.Digest != entry.Digest {
			return deed{}, errRepeated
		}

		entry = earlier
	}

	entry.Attempt = operation.Attempt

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

// amend replaces what is known about one operation. It returns once that is on disk.
func (ledger *ledger) amend(instance string, entry deed) error {
	ledger.mutex.Lock()

	current := ledger.books[instance]

	ledger.mutex.Unlock()

	current.Deeds = slices.Clone(current.Deeds)

	if index := current.find(entry.Operation); index >= 0 {
		current.Deeds[index] = entry
	} else {
		current.Deeds = append(current.Deeds, entry)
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
