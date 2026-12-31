package agent

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"slices"
	"sync"
	"uuid"

	"github.com/vontask/runtime/internal/protocol"
)

// The journal file is two header slots followed by a ring of frames. The ring never overwrites an unacknowledged
// record, and its space is written with zeros up front so that a full disk cannot take it away later.
const (
	// slot holds one header. The newer valid slot wins, so an interrupted header write loses nothing.
	slot = 4096

	// sector aligns frames, which lets a scan find the next record after a damaged one.
	sector = 512

	// widest is the largest frame. It bounds what one append may need.
	widest = 4096

	// prefix is a frame's magic number, sequence, payload length, and checksum.
	prefix = 24

	// smallest leaves room for several operations' outcomes in the reserve.
	smallest = 256 << 10

	// listing and naming bound the paths in one record.
	listing = 20

	naming = 2048
)

const (
	magicFrame = 0x56525645

	magicHeader = 0x56524844
)

// urgency decides which part of the journal a record may use.
type urgency int

const (
	// ordinary records stop at the reserve.
	ordinary urgency = iota

	// essential records end or repair work that has already begun.
	essential
)

var (
	errFull = errors.New("the evidence journal is full")

	errJournal = errors.New("the evidence journal is unavailable, so new work cannot begin")
)

// Journal stores evidence until the control plane acknowledges it. It is safe for concurrent use.
type Journal struct {
	location string
	wanted   int64

	clock Clock
	hook  func(step string) error

	// reached tells whether the control plane is reachable, for the Connected field.
	reached func() bool

	// arrived is notified after each append.
	arrived chan struct{}

	mutex sync.Mutex
	// file is nil until the journal could be opened.
	file    *os.File
	size    int64
	header  heading
	frames  []frame
	last    protocol.Record
	broken  bool
	drifts  map[string]*protocol.Record
	pressed bool
}

// heading is the durable part that changes in place.
type heading struct {
	Generation int64 `json:"generation"`

	Journal string `json:"journal"`

	Size int64 `json:"size"`

	// Acknowledged is the last sequence the control plane committed, and Hash the hash of that record.
	Acknowledged int64 `json:"acknowledged"`

	Hash string `json:"hash,omitempty"`

	// Offset is where the oldest unacknowledged frame starts.
	Offset int64 `json:"offset"`

	Lost *protocol.Loss `json:"lost,omitempty"`

	// Offered is the loss summary being delivered. It must not change until it is acknowledged, even across a restart,
	// or the control plane could not recognise it as a repeat.
	Offered *protocol.Loss `json:"offered,omitempty"`
}

type frame struct {
	offset   int64
	length   int64
	sequence int64
	hash     string
}

// OpenJournal reads the journal at location, or creates one with a new identity when there is none or its headers are
// gone. An existing journal keeps its size until everything in it is acknowledged. A journal is returned even with an
// error. It admits no work, counts what it cannot keep, and tries the disk again whenever Admits is called.
func OpenJournal(location string, size int64, clock Clock, hook func(string) error) (*Journal, error) {
	journal := &Journal{
		location: location,
		wanted:   max(size, smallest) / sector * sector,
		clock:    clock,
		hook:     hook,
		reached:  func() bool { return false },
		arrived:  make(chan struct{}, 1),
		broken:   true,
		drifts:   make(map[string]*protocol.Record),
	}

	return journal, journal.load()
}

// Close releases the file. Drift that was still being combined is written first when there is room.
func (journal *Journal) Close() error {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	journal.release()

	if journal.file == nil {
		return nil
	}

	err := journal.file.Close()
	journal.file = nil

	return err
}

// Append flushes record before returning. A record that cannot be kept is counted as lost.
func (journal *Journal) Append(record protocol.Record, need urgency) error {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	if err := journal.write(record, need); err != nil {
		journal.lose(record)

		return err
	}

	journal.press()

	return nil
}

// Drift records changed paths. Under pressure, further changes to one instance are combined into a single record.
func (journal *Journal) Drift(instance, release string, paths []string) {
	record := protocol.Record{
		Action:     protocol.ActionDrift,
		Phase:      protocol.PhaseObserved,
		InstanceID: instance,
		ReleaseID:  release,
		Paths:      paths,
	}

	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	if !journal.pressed {
		if err := journal.write(record, ordinary); err != nil {
			journal.lose(record)
		}

		journal.press()

		return
	}

	combined, exists := journal.drifts[instance]

	if !exists {
		record.Count = 1
		record.Paths = slices.Clone(paths)
		journal.drifts[instance] = &record

		return
	}

	combined.Count++
	combined.ReleaseID = release

	for _, name := range paths {
		if !slices.Contains(combined.Paths, name) && len(combined.Paths) < listing {
			combined.Paths = append(combined.Paths, name)
		}
	}
}

// Admits reports whether new work may be claimed.
func (journal *Journal) Admits() bool {
	return journal.Sound(ordinary)
}

// Sound reports whether a record of this urgency could be kept now. After a failed write it tries the disk again first.
func (journal *Journal) Sound(need urgency) bool {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	if journal.file == nil && journal.load() != nil {
		return false
	}

	if journal.broken && journal.save(journal.header) != nil {
		return false
	}

	journal.broken = false

	if journal.header.Lost != nil {
		notify(journal.arrived)
	}

	return journal.fits(widest, need)
}

// Batch returns the oldest records, or false when there is nothing to deliver.
func (journal *Journal) Batch(limit int) (protocol.Batch, bool, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	batch := protocol.Batch{Journal: journal.header.Journal, Records: []protocol.Record{}}

	if journal.file == nil {
		return batch, false, nil
	}

	if lost := journal.header.Lost; lost != nil && journal.header.Offered == nil {
		header := journal.header
		header.Offered = &protocol.Loss{Counts: maps.Clone(lost.Counts), First: lost.First, Last: lost.Last}

		// A summary that could change after a restart waits until the disk accepts it. Records do not.
		if journal.save(header) != nil {
			journal.broken = true
		}
	}

	batch.Lost = journal.header.Offered

	for _, item := range journal.frames[:min(limit, len(journal.frames))] {
		record, _, err := journal.read(item.offset)

		if err != nil {
			return protocol.Batch{}, false, fmt.Errorf("read evidence: %w", err)
		}

		batch.Records = append(batch.Records, record)
	}

	return batch, len(batch.Records) > 0 || batch.Lost != nil, nil
}

// Acknowledge deletes what the receipt for batch confirms and reports whether that was anything. A receipt cannot
// delete a record that was never sent.
func (journal *Journal) Acknowledge(batch protocol.Batch, receipt protocol.Receipt) (bool, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	if batch.Journal != journal.header.Journal {
		return false, nil
	}

	header := journal.header
	count := 0

	for index := range min(len(batch.Records), len(journal.frames)) {
		item := journal.frames[index]

		if item.sequence > receipt.Sequence || item.sequence != batch.Records[index].Sequence {
			break
		}

		header.Acknowledged = item.sequence
		header.Hash = item.hash
		header.Offset = item.offset + item.length
		count++
	}

	settled := receipt.Lost && batch.Lost != nil

	if settled {
		header.Lost = subtractLoss(header.Lost, batch.Lost)
		header.Offered = nil
	}

	if count == 0 && !settled {
		return false, nil
	}

	if err := journal.save(header); err != nil {
		journal.broken = true

		return false, err
	}

	journal.frames = slices.Delete(journal.frames, 0, count)

	journal.press()

	return true, nil
}

func (journal *Journal) load() error {
	lost := journal.header.Lost

	if err := journal.announce("journal:open"); err != nil {
		return fmt.Errorf("open evidence journal: %w", err)
	}

	file, err := os.OpenFile(journal.location, os.O_CREATE|os.O_RDWR, 0o600)

	if err != nil {
		return fmt.Errorf("open evidence journal: %w", err)
	}

	journal.file = file
	journal.frames = nil

	info, err := file.Stat()
	found := false

	if err == nil {
		found, err = journal.restore()
	}

	if err == nil && found {
		err = journal.scan(info.Size())
	} else if err == nil {
		err = journal.create(journal.wanted)
	}

	if err == nil && len(journal.frames) == 0 && journal.size != journal.wanted {
		err = journal.resize(journal.wanted)
	}

	if err == nil && lost != nil {
		header := journal.header
		header.Lost = addLoss(header.Lost, lost)
		err = journal.save(header)
	}

	if err != nil {
		journal.file = nil
		journal.header = heading{Lost: lost}

		return fmt.Errorf("prepare evidence journal: %w", errors.Join(err, file.Close()))
	}

	journal.broken = false

	return nil
}

func (journal *Journal) announce(step string) error {
	if journal.hook == nil {
		return nil
	}

	return journal.hook(step)
}

func (journal *Journal) create(size int64) error {
	if err := journal.announce("journal:create"); err != nil {
		return err
	}

	// The old headers must not outlive the content they described.
	if err := journal.file.Truncate(0); err != nil {
		return err
	}

	if err := journal.fill(0, size); err != nil {
		return err
	}

	journal.size = size
	journal.last = protocol.Record{}

	return journal.save(heading{Journal: uuid.New().String(), Size: size, Offset: 2 * slot})
}

// fill writes zeros instead of extending the file, because an extended file is only a promise of space.
func (journal *Journal) fill(start, end int64) error {
	zeros := make([]byte, 1<<16)

	for offset := start; offset < end; offset += int64(len(zeros)) {
		if _, err := journal.file.WriteAt(zeros[:min(int64(len(zeros)), end-offset)], offset); err != nil {
			return err
		}
	}

	return journal.file.Sync()
}

// resize keeps the journal's identity and sequence. It requires an empty ring.
func (journal *Journal) resize(size int64) error {
	if err := journal.file.Truncate(max(size, 2*slot)); err != nil {
		return err
	}

	if err := journal.fill(2*slot, size); err != nil {
		return err
	}

	journal.size = size

	header := journal.header
	header.Size = size
	header.Offset = 2 * slot

	return journal.save(header)
}

// restore loads the newer valid header. A read error is not evidence that the journal is gone.
func (journal *Journal) restore() (bool, error) {
	journal.header = heading{}
	found := false

	for index := range int64(2) {
		content := make([]byte, slot)

		_, err := journal.file.ReadAt(content, index*slot)

		if errors.Is(err, io.EOF) {
			continue
		}

		if err != nil {
			return false, err
		}

		length := int64(binary.LittleEndian.Uint32(content[4:]))

		if binary.LittleEndian.Uint32(content) != magicHeader || length > slot-12 {
			continue
		}

		payload := content[12 : 12+length]

		if crc32.ChecksumIEEE(payload) != binary.LittleEndian.Uint32(content[8:]) {
			continue
		}

		var header heading

		if json.Unmarshal(payload, &header) != nil || header.Size < smallest || header.Size%sector != 0 {
			continue
		}

		if header.Offset < 2*slot || header.Offset > header.Size || header.Offset%sector != 0 {
			continue
		}

		if !found || header.Generation > journal.header.Generation {
			journal.header = header
			found = true
		}
	}

	journal.size = journal.header.Size

	return found, nil
}

// scan rebuilds the index. A damaged record followed by intact ones is left as a gap for the control plane to report,
// and only what follows the last intact record is treated as an interrupted write.
func (journal *Journal) scan(actual int64) error {
	truncated := actual < journal.size
	altered := truncated

	if truncated {
		if err := journal.fill(actual/sector*sector, journal.size); err != nil {
			return err
		}
	}

	journal.last = protocol.Record{Sequence: journal.header.Acknowledged, Hash: journal.header.Hash}

	offset := journal.header.Offset

	for remaining := journal.size - 2*slot; remaining >= sector; {
		if offset >= journal.size {
			offset = 2 * slot
		}

		record, length, err := journal.read(offset)

		if err != nil && !errors.Is(err, errFrame) {
			return err
		}

		// Older records that were acknowledged before the ring wrapped have lower sequences.
		if err != nil || record.Sequence <= journal.last.Sequence {
			offset += sector
			remaining -= sector

			continue
		}

		hash, err := protocol.HashRecord(record)

		if err != nil {
			return err
		}

		if hash != record.Hash {
			altered = true
			offset += length
			remaining -= length

			continue
		}

		if record.Sequence != journal.last.Sequence+1 || record.Previous != journal.last.Hash {
			altered = true
		}

		journal.last = record
		journal.frames = append(journal.frames, frame{
			offset: offset, length: length, sequence: record.Sequence, hash: record.Hash,
		})

		offset += length
		remaining -= length
	}

	if truncated {
		// Any number of records may have followed. Skipping as many as the file could hold means no sequence is ever
		// used for two different records.
		journal.last.Sequence += journal.size / sector
	}

	journal.pressed = journal.used() >= journal.ring()*3/4

	if !altered {
		return nil
	}

	record := protocol.Record{Action: protocol.ActionAltered, Phase: protocol.PhaseObserved}

	if err := journal.write(record, essential); err != nil {
		journal.lose(record)
	}

	return nil
}

// errFrame means that no intact record starts at an offset.
var errFrame = errors.New("no record")

func (journal *Journal) read(offset int64) (protocol.Record, int64, error) {
	var start [prefix]byte

	if _, err := journal.file.ReadAt(start[:], offset); err != nil {
		if errors.Is(err, io.EOF) {
			err = errFrame
		}

		return protocol.Record{}, 0, err
	}

	length := int64(binary.LittleEndian.Uint32(start[12:]))

	oversized := length > widest-prefix || offset+prefix+length > journal.size

	if binary.LittleEndian.Uint32(start[:]) != magicFrame || oversized {
		return protocol.Record{}, 0, errFrame
	}

	payload := make([]byte, length)

	if _, err := journal.file.ReadAt(payload, offset+prefix); err != nil {
		return protocol.Record{}, 0, err
	}

	var record protocol.Record

	intact := crc32.ChecksumIEEE(payload) == binary.LittleEndian.Uint32(start[16:])

	if !intact || json.Unmarshal(payload, &record) != nil {
		return protocol.Record{}, 0, errFrame
	}

	if uint64(record.Sequence) != binary.LittleEndian.Uint64(start[4:]) {
		return protocol.Record{}, 0, errFrame
	}

	return record, align(prefix + length), nil
}

// write requires the mutex. The in-memory tail moves only after the flush, so a failed write is simply overwritten.
func (journal *Journal) write(record protocol.Record, need urgency) error {
	if journal.file == nil {
		return errJournal
	}

	record.ID = uuid.New().String()
	record.Sequence = journal.last.Sequence + 1
	record.Previous = journal.last.Hash
	record.Count = max(record.Count, 1)
	record.Connected = journal.reached()
	record.At = journal.clock.Now().UTC().Round(0)
	record.Paths = limitPaths(record.Paths)

	hash, err := protocol.HashRecord(record)

	if err != nil {
		return err
	}

	record.Hash = hash

	payload, err := json.Marshal(record)

	if err != nil {
		return err
	}

	length := align(prefix + int64(len(payload)))

	if length > widest {
		return fmt.Errorf("evidence record of %d bytes is too large", length)
	}

	offset, fits := journal.place(length)

	if !fits || !journal.fits(length, need) {
		return errFull
	}

	content := make([]byte, length)

	binary.LittleEndian.PutUint32(content, magicFrame)
	binary.LittleEndian.PutUint64(content[4:], uint64(record.Sequence))
	binary.LittleEndian.PutUint32(content[12:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(content[16:], crc32.ChecksumIEEE(payload))
	copy(content[prefix:], payload)

	if err := journal.store(content, offset, "journal:append"); err != nil {
		journal.broken = true

		return fmt.Errorf("write evidence: %w", err)
	}

	journal.broken = false
	journal.last = record
	journal.frames = append(journal.frames, frame{
		offset: offset, length: length, sequence: record.Sequence, hash: hash,
	})

	notify(journal.arrived)

	return nil
}

func (journal *Journal) store(content []byte, offset int64, step string) error {
	if err := journal.announce(step); err != nil {
		// Leave a torn write behind, as a real interruption would.
		_, _ = journal.file.WriteAt(content[:len(content)/2], offset)

		return err
	}

	if _, err := journal.file.WriteAt(content, offset); err != nil {
		return err
	}

	if err := journal.announce(step + ":flush"); err != nil {
		return err
	}

	return journal.file.Sync()
}

func (journal *Journal) save(header heading) error {
	header.Generation = journal.header.Generation + 1

	payload, err := json.Marshal(header)

	if err != nil {
		return err
	}

	content := make([]byte, slot)

	if len(payload) > slot-12 {
		return errors.New("journal header is too large")
	}

	binary.LittleEndian.PutUint32(content, magicHeader)
	binary.LittleEndian.PutUint32(content[4:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(content[8:], crc32.ChecksumIEEE(payload))
	copy(content[12:], payload)

	if err := journal.store(content, header.Generation%2*slot, "journal:header"); err != nil {
		return err
	}

	journal.header = header

	return nil
}

// lose counts a record that could not be kept. The count stays in memory when the header cannot be written either, and
// goes to disk with the next header that can.
func (journal *Journal) lose(record protocol.Record) {
	now := journal.clock.Now().UTC().Round(0)
	counts := map[string]int64{record.Action: int64(max(record.Count, 1))}
	header := journal.header
	header.Lost = addLoss(header.Lost, &protocol.Loss{Counts: counts, First: now, Last: now})

	if journal.file == nil || journal.save(header) != nil {
		journal.header.Lost = header.Lost
		journal.broken = true
	}

	notify(journal.arrived)
}

// press starts combining drift at three quarters full and writes the combined records once there is room again.
func (journal *Journal) press() {
	full := journal.used() >= journal.ring()*3/4

	if full == journal.pressed {
		return
	}

	journal.pressed = full

	if !full {
		journal.release()

		return
	}

	record := protocol.Record{Action: protocol.ActionPressure, Phase: protocol.PhaseObserved}

	if err := journal.write(record, ordinary); err != nil {
		journal.lose(record)
	}
}

func (journal *Journal) release() {
	for _, instance := range slices.Sorted(maps.Keys(journal.drifts)) {
		record := *journal.drifts[instance]

		delete(journal.drifts, instance)

		if err := journal.write(record, ordinary); err != nil {
			journal.lose(record)
		}
	}
}

func (journal *Journal) ring() int64 {
	return journal.size - 2*slot
}

// used counts everything between the oldest and newest record, including sectors skipped at the end of the file.
func (journal *Journal) used() int64 {
	if len(journal.frames) == 0 {
		return 0
	}

	first := journal.frames[0]
	newest := journal.frames[len(journal.frames)-1]
	end := newest.offset + newest.length

	if newest.offset >= first.offset {
		return end - first.offset
	}

	return end - first.offset + journal.ring()
}

func (journal *Journal) fits(length int64, need urgency) bool {
	limit := journal.ring()

	if need == ordinary {
		limit -= journal.ring() / 8
	}

	// A frame never wraps, so up to one frame of space at the end of the file may be skipped.
	return journal.used()+length+widest <= limit
}

// place finds the next frame position without wrapping a frame around the end of the file.
func (journal *Journal) place(length int64) (int64, bool) {
	if len(journal.frames) == 0 {
		offset := journal.header.Offset

		if offset+length > journal.size {
			offset = 2 * slot
		}

		return offset, true
	}

	first := journal.frames[0].offset
	newest := journal.frames[len(journal.frames)-1]
	offset := newest.offset + newest.length

	if newest.offset < first {
		return offset, offset+length <= first
	}

	if offset+length <= journal.size {
		return offset, true
	}

	return 2 * slot, 2*slot+length <= first
}

func addLoss(earlier, later *protocol.Loss) *protocol.Loss {
	if earlier == nil {
		return later
	}

	combined := &protocol.Loss{Counts: maps.Clone(earlier.Counts), First: earlier.First, Last: later.Last}

	for action, count := range later.Counts {
		combined.Counts[action] += count
	}

	return combined
}

// subtractLoss keeps losses counted after a summary was sent.
func subtractLoss(current, sent *protocol.Loss) *protocol.Loss {
	if current == nil {
		return nil
	}

	remaining := &protocol.Loss{Counts: map[string]int64{}, First: sent.Last, Last: current.Last}

	for action, count := range current.Counts {
		if left := count - sent.Counts[action]; left > 0 {
			remaining.Counts[action] = left
		}
	}

	if len(remaining.Counts) == 0 {
		return nil
	}

	return remaining
}

func limitPaths(paths []string) []string {
	total := 0

	for index, name := range paths {
		// Escaping can make the encoded form several times longer than the path.
		encoded, _ := json.Marshal(name)
		total += len(encoded)

		if index == listing || total > naming {
			return slices.Clone(paths[:index])
		}
	}

	return slices.Clone(paths)
}

func align(length int64) int64 {
	return (length + sector - 1) / sector * sector
}
