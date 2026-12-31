package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

var errCrash = errors.New("simulated crash")

// auditor takes evidence the way the control plane must.
type auditor struct {
	journals []string
	sequence map[string]int64
	records  []protocol.Record
	losses   []protocol.Loss
	faults   []string
}

func (auditor *auditor) take(batch protocol.Batch) protocol.Receipt {
	if auditor.sequence == nil {
		auditor.sequence = map[string]int64{}
	}
	if !slices.Contains(auditor.journals, batch.Journal) {
		auditor.journals = append(auditor.journals, batch.Journal)
	}
	for _, record := range batch.Records {
		if hash, err := protocol.HashRecord(record); err != nil || hash != record.Hash {
			auditor.faults = append(auditor.faults, fmt.Sprintf("hash %d", record.Sequence))
		}
		last := auditor.sequence[batch.Journal]
		if record.Sequence <= last {
			index := slices.IndexFunc(auditor.records, func(known protocol.Record) bool { return known.Hash == record.Hash })
			if index < 0 {
				auditor.faults = append(auditor.faults, fmt.Sprintf("changed repeat %d", record.Sequence))
			}

			continue
		}
		if record.Sequence > last+1 {
			auditor.faults = append(auditor.faults, fmt.Sprintf("gap %d-%d", last+1, record.Sequence-1))
		} else if last > 0 && record.Previous != auditor.records[len(auditor.records)-1].Hash {
			auditor.faults = append(auditor.faults, fmt.Sprintf("chain %d", record.Sequence))
		}
		auditor.sequence[batch.Journal] = record.Sequence
		auditor.records = append(auditor.records, record)
	}
	if batch.Lost != nil && (len(auditor.losses) == 0 || !reflect.DeepEqual(auditor.losses[len(auditor.losses)-1], *batch.Lost)) {
		auditor.losses = append(auditor.losses, *batch.Lost)
	}

	return protocol.Receipt{Sequence: auditor.sequence[batch.Journal], Lost: batch.Lost != nil}
}

func (auditor *auditor) collect(t *testing.T, journal *Journal) {
	t.Helper()
	for {
		batch, exists, err := journal.Batch(7)
		if err != nil {
			t.Fatal(err)
		}
		if !exists {
			return
		}
		if progress, err := journal.Acknowledge(batch, auditor.take(batch)); err != nil || !progress {
			t.Fatalf("acknowledge = %v, %v", progress, err)
		}
	}
}

func event(number int) protocol.Record {
	return protocol.Record{Action: protocol.ActionPromote, Phase: protocol.PhaseAnnounced, InstanceID: fmt.Sprint("i", number)}
}

func openJournal(t *testing.T, location string, hook func(string) error) *Journal {
	t.Helper()
	journal, err := OpenJournal(location, smallest, &fakeClock{now: time.Unix(1_800_000_000, 0)}, hook)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })

	return journal
}

// RC-GOV-10: whatever Append accepted survives an interruption at any step, exactly once and in order.
func TestJournalSurvivesInterruptionAtEveryStep(t *testing.T) {
	location := filepath.Join(t.TempDir(), "evidence.journal")
	for step := 1; ; step++ {
		_ = os.Remove(location)
		openJournal(t, location, nil).Close()
		seen := 0
		journal, err := OpenJournal(location, smallest, &fakeClock{}, func(string) error {
			if seen++; seen >= step {
				return errCrash
			}

			return nil
		})
		receiver := &auditor{}
		var accepted []string
		for number := 0; err == nil && number < 12; number++ {
			record := event(number)
			if err = journal.Append(record, ordinary); err != nil {
				break
			}
			accepted = append(accepted, record.InstanceID)
			if number%4 == 3 {
				batch, _, failure := journal.Batch(3)
				if failure != nil {
					t.Fatal(failure)
				}
				_, err = journal.Acknowledge(batch, receiver.take(batch))
			}
		}
		_ = journal.Close()
		if err == nil {
			t.Logf("interrupted at %d steps", step-1)

			return
		}
		reopened := openJournal(t, location, nil)
		if err := reopened.Append(event(99), essential); err != nil {
			t.Fatal(err)
		}
		receiver.collect(t, reopened)
		_ = reopened.Close()
		var delivered []string
		for _, record := range receiver.records {
			delivered = append(delivered, record.InstanceID)
		}
		// A record whose flush failed may or may not have reached the disk.
		attempted := append(slices.Clone(accepted), fmt.Sprint("i", len(accepted)), "i99")
		if !slices.Equal(delivered, append(slices.Clone(accepted), "i99")) && !slices.Equal(delivered, attempted) {
			t.Fatalf("step %d: accepted %v, delivered %v", step, accepted, delivered)
		}
		if len(receiver.faults) != 0 || len(receiver.journals) != 1 {
			t.Fatalf("step %d: faults = %v, journals = %v", step, receiver.faults, receiver.journals)
		}
	}
}

func TestJournalWrapsWithoutLosingRecords(t *testing.T) {
	location := filepath.Join(t.TempDir(), "evidence.journal")
	journal := openJournal(t, location, nil)
	receiver := &auditor{}
	for number := range 1500 {
		record := event(number)
		for range number % 5 {
			record.Paths = append(record.Paths, fmt.Sprintf("%0200d", number))
		}
		if err := journal.Append(record, ordinary); err != nil {
			t.Fatal(err)
		}
		if number%40 == 39 {
			receiver.collect(t, journal)
		}
		if number%333 == 0 {
			_ = journal.Close()
			journal = openJournal(t, location, nil)
		}
	}
	receiver.collect(t, journal)
	if len(receiver.records) != 1500 || len(receiver.faults) != 0 {
		t.Fatalf("records = %d, faults = %v", len(receiver.records), receiver.faults)
	}
	if info, err := os.Stat(location); err != nil || info.Size() != smallest {
		t.Fatalf("the journal did not keep its size: %v, %v", info.Size(), err)
	}
}

// RC-GOV-11: a lost receipt makes the agent repeat the same records and the same loss summary.
func TestJournalRepeatsIdenticalBatchUntilAcknowledged(t *testing.T) {
	location := filepath.Join(t.TempDir(), "evidence.journal")
	journal := openJournal(t, location, nil)
	journal.lose(event(0))
	_ = journal.Append(event(1), ordinary)
	first, _, _ := journal.Batch(10)
	journal.lose(event(2))
	_ = journal.Append(event(3), ordinary)
	second, _, _ := journal.Batch(10)
	if first.Records[0].Hash != second.Records[0].Hash || second.Lost.Counts[protocol.ActionPromote] != 1 {
		t.Fatalf("first = %+v, second = %+v", first, second)
	}
	// A receipt cannot delete a record that was not in the batch.
	if progress, err := journal.Acknowledge(first, protocol.Receipt{Sequence: 100, Lost: true}); err != nil || !progress {
		t.Fatalf("acknowledge = %v, %v", progress, err)
	}
	third, _, _ := journal.Batch(10)
	if len(third.Records) != 1 || third.Records[0].Sequence != 2 || third.Lost.Counts[protocol.ActionPromote] != 1 {
		t.Fatalf("third = %+v", third)
	}
	if progress, _ := journal.Acknowledge(first, protocol.Receipt{Sequence: 1}); progress {
		t.Fatal("a late receipt was applied twice")
	}
}

// RC-GOV-11: each loss is counted once whichever step a restart interrupts, before or after the receipt.
func TestLossIsCountedOnceAcrossRestarts(t *testing.T) {
	for step := 1; ; step++ {
		location := filepath.Join(t.TempDir(), "evidence.journal")
		openJournal(t, location, nil).Close()
		seen := 0
		clock := &fakeClock{}
		journal, err := OpenJournal(location, smallest, clock, func(string) error {
			if seen++; seen >= step {
				return errCrash
			}

			return nil
		})
		receiver := &auditor{}
		counted := 0
		lose := func() {
			clock.advance(time.Second)
			journal.lose(event(0))
			// Only what reached the disk can survive the end of the process.
			if !journal.broken {
				counted++
			}
		}
		if err == nil {
			lose()
			batch, exists, _ := journal.Batch(10)
			if exists {
				receiver.take(batch)
			}
			lose()
			batch, exists, _ = journal.Batch(10)
			if exists {
				_, _ = journal.Acknowledge(batch, receiver.take(batch))
			}
		}
		_ = journal.Close()
		reopened := openJournal(t, location, nil)
		receiver.collect(t, reopened)
		_ = reopened.Close()
		total := 0
		for _, loss := range receiver.losses {
			total += int(loss.Counts[protocol.ActionPromote])
		}
		// A header whose flush failed may still have reached the disk. A loss counted twice would exceed two.
		if total < counted || total > 2 {
			t.Fatalf("step %d: counted %d losses, delivered %+v", step, counted, receiver.losses)
		}
		if seen < step {
			if total != 2 || counted != 2 {
				t.Fatalf("counted %d, delivered %d", counted, total)
			}
			t.Logf("interrupted at %d steps", step-1)

			return
		}
	}
}

// RC-GOV-12: damage is reported and never hidden by reusing a sequence.
func TestJournalReportsAlterationTruncationAndReplacement(t *testing.T) {
	prepare := func() (string, *auditor) {
		location := filepath.Join(t.TempDir(), "evidence.journal")
		journal := openJournal(t, location, nil)
		receiver := &auditor{}
		for number := range 3 {
			_ = journal.Append(event(number), ordinary)
		}
		receiver.collect(t, journal)
		for number := range 6 {
			_ = journal.Append(event(number+3), ordinary)
		}
		_ = journal.Close()

		return location, receiver
	}
	deliver := func(location string, receiver *auditor) []string {
		journal := openJournal(t, location, nil)
		_ = journal.Append(event(99), ordinary)
		receiver.collect(t, journal)
		var actions []string
		for _, record := range receiver.records {
			actions = append(actions, record.Action)
		}

		return actions
	}

	location, receiver := prepare()
	content, _ := os.ReadFile(location)
	content[2*slot+4*sector+prefix+20] ^= 1
	_ = os.WriteFile(location, content, 0o600)
	actions := deliver(location, receiver)
	if !slices.Equal(receiver.faults, []string{"gap 5-5"}) || !slices.Contains(actions, protocol.ActionAltered) {
		t.Fatalf("altered: faults = %v, actions = %v", receiver.faults, actions)
	}

	location, receiver = prepare()
	if err := os.Truncate(location, 2*slot+5*sector); err != nil {
		t.Fatal(err)
	}
	actions = deliver(location, receiver)
	if len(receiver.faults) != 1 || receiver.faults[0][:5] != "gap 6" || !slices.Contains(actions, protocol.ActionAltered) {
		t.Fatalf("truncated: faults = %v, actions = %v", receiver.faults, actions)
	}

	location, receiver = prepare()
	_ = os.Remove(location)
	deliver(location, receiver)
	if len(receiver.journals) != 2 || len(receiver.faults) != 0 {
		t.Fatalf("replaced: journals = %v, faults = %v", receiver.journals, receiver.faults)
	}
}

// RC-GOV-13: every stage of exhaustion keeps the oldest records and counts the rest.
func TestJournalExhaustionStages(t *testing.T) {
	location := filepath.Join(t.TempDir(), "evidence.journal")
	journal := openJournal(t, location, nil)
	total := 0
	for !journal.pressed {
		if err := journal.Append(event(total), ordinary); err != nil {
			t.Fatal(err)
		}
		total++
	}
	if !journal.Admits() {
		t.Fatal("a journal under pressure must still admit work")
	}
	before := len(journal.frames)
	for index := range 50 {
		journal.Drift("i1", "r1", []string{fmt.Sprint("f", index%30)})
	}
	if len(journal.frames) != before {
		t.Fatal("drift was not combined under pressure")
	}
	for journal.Append(event(total), ordinary) == nil {
		total++
	}
	if journal.Admits() {
		t.Fatal("a journal without ordinary space admitted work")
	}
	reserve := 0
	for journal.Append(event(total), essential) == nil {
		total++
		reserve++
	}
	if reserve < 20 {
		t.Fatalf("the reserve held %d records", reserve)
	}
	_ = journal.Append(event(total), essential)
	_ = journal.Close()

	journal = openJournal(t, location, nil)
	receiver := &auditor{}
	receiver.collect(t, journal)
	if !journal.Admits() || journal.pressed {
		t.Fatal("an acknowledged journal must admit work again")
	}
	if receiver.records[0].InstanceID != "i0" || len(receiver.faults) != 0 {
		t.Fatalf("first = %+v, faults = %v", receiver.records[0], receiver.faults)
	}
	kept, pressure := 0, 0
	for _, record := range receiver.records {
		if record.Action == protocol.ActionPromote {
			kept++
		}
		if record.Action == protocol.ActionPressure {
			pressure++
		}
	}
	if len(receiver.losses) != 1 {
		t.Fatalf("losses = %+v", receiver.losses)
	}
	counts := receiver.losses[0].Counts
	if kept != total || pressure != 1 || counts[protocol.ActionPromote] != 3 || counts[protocol.ActionDrift] != 50 {
		t.Fatalf("kept %d of %d, pressure = %d, lost = %v", kept, total, pressure, counts)
	}
}

func TestCombinedDriftIsWrittenWhenPressureEnds(t *testing.T) {
	journal := openJournal(t, filepath.Join(t.TempDir(), "evidence.journal"), nil)
	for number := 0; !journal.pressed; number++ {
		_ = journal.Append(event(number), ordinary)
	}
	journal.Drift("i1", "r1", []string{"a"})
	journal.Drift("i1", "r1", []string{"b"})
	receiver := &auditor{}
	receiver.collect(t, journal)
	last := receiver.records[len(receiver.records)-1]
	if last.Action != protocol.ActionDrift || last.Count != 2 || !slices.Equal(last.Paths, []string{"a", "b"}) {
		t.Fatalf("last = %+v", last)
	}
}

func TestUnavailableJournalRecoversAndReportsLoss(t *testing.T) {
	location := filepath.Join(t.TempDir(), "missing", "evidence.journal")
	journal, err := OpenJournal(location, smallest, &fakeClock{}, nil)
	if err == nil || journal.Admits() {
		t.Fatal("a journal without a file admitted work")
	}
	if err := journal.Append(event(0), essential); !errors.Is(err, errJournal) {
		t.Fatalf("err = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(location), 0o700); err != nil {
		t.Fatal(err)
	}
	if !journal.Admits() {
		t.Fatal("the journal was not opened again")
	}
	receiver := &auditor{}
	receiver.collect(t, journal)
	_ = journal.Close()
	if len(receiver.losses) != 1 || receiver.losses[0].Counts[protocol.ActionPromote] != 1 {
		t.Fatalf("losses = %+v", receiver.losses)
	}
}
