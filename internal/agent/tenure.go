package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	proof "github.com/vontask/runtime/internal/ledger"
)

// saving is how much time may pass before the record is written again. An agent that stops counts what follows the last
// write by the system clock.
const saving = time.Minute

// tenure measures time across restarts. A reading never goes backwards, whatever happens to the system clock, and
// includes the time that the agent was not running. It is written only once the agent has held a policy bundle.
type tenure struct {
	path  string
	clock Clock

	mutex sync.Mutex
	last  moment
	saved time.Duration
	kept  reckoning
}

// reckoning is the durable part of a tenure. Every duration is a reading, and zero means that it never happened.
type reckoning struct {
	Total time.Duration `json:"total"`

	Wall time.Time `json:"wall"`

	// Version and Hash name the newest policy bundle that was accepted.
	Version int64 `json:"version,omitempty"`

	Hash proof.Hash `json:"hash,omitzero"`

	// Confirmed is when the server last named that bundle as its newest, and Doubted when the agent noticed that it does
	// not know.
	Confirmed time.Duration `json:"confirmed,omitempty"`

	Doubted time.Duration `json:"doubted,omitempty"`

	// Unkept is when the journal could no longer keep essential records.
	Unkept time.Duration `json:"unkept,omitempty"`
}

func openTenure(path string, clock Clock) *tenure {
	return &tenure{path: path, clock: clock, last: mark(clock), kept: reckoning{Total: time.Second}}
}

// load continues an earlier record. One that is damaged is set aside, which leaves the bundle unconfirmed.
func (tenure *tenure) load() error {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	var kept reckoning

	err := readRecord(tenure.path, &kept)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if errors.Is(err, errCorrupt) {
		return errors.Join(err, quarantine(tenure.path, tenure.path))
	}

	if err != nil {
		return err
	}

	tenure.last = mark(tenure.clock)
	kept.Total += max(tenure.last.wall.Sub(kept.Wall), 0)
	tenure.kept = kept
	tenure.saved = kept.Total

	return nil
}

func (tenure *tenure) read() time.Duration {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	return tenure.count()
}

// count requires the mutex.
func (tenure *tenure) count() time.Duration {
	tenure.kept.Total += max(tenure.last.age(tenure.clock), 0)
	tenure.last = mark(tenure.clock)

	return tenure.kept.Total
}

// raise makes sure that a reading stored elsewhere is not in the future, which it is after the record was lost.
func (tenure *tenure) raise(reading time.Duration) {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	tenure.kept.Total = max(tenure.count(), reading)
}

func (tenure *tenure) state() reckoning {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	tenure.count()

	return tenure.kept
}

// amend changes the record and writes it at once.
func (tenure *tenure) amend(change func(kept *reckoning)) error {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	tenure.count()

	change(&tenure.kept)

	return tenure.write()
}

// confirm notes that the server named the held bundle in reply to a request sent at the reading.
func (tenure *tenure) confirm(reading time.Duration) error {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	first := tenure.kept.Confirmed == 0

	tenure.kept.Confirmed = max(tenure.kept.Confirmed, reading)
	tenure.kept.Doubted = 0

	if !first && tenure.count()-tenure.saved < saving {
		return nil
	}

	return tenure.write()
}

// keep writes the record when the last write is old enough.
func (tenure *tenure) keep() error {
	tenure.mutex.Lock()

	defer tenure.mutex.Unlock()

	if tenure.count()-tenure.saved < saving {
		return nil
	}

	return tenure.write()
}

func (tenure *tenure) write() error {
	tenure.kept.Wall = tenure.last.wall

	if err := writeRecord(tenure.path, tenure.kept); err != nil {
		return fmt.Errorf("record elapsed time: %w", err)
	}

	tenure.saved = tenure.kept.Total

	return nil
}
