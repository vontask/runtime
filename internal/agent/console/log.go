// Package console keeps the recent output of one application on disk, within a fixed size.
package console

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// LineLimit bounds one stored line. A longer one is stored in parts.
	LineLimit = 8 << 10

	// batchLimit bounds the text of one answer, which JSON can make six times as long.
	batchLimit = 512 << 10

	// segments is how many files hold the output. The oldest is deleted when a new one is needed.
	segments = 8

	suffix = ".log"
)

const (
	markOutput = 'O'

	markError = 'E'

	markDropped = 'D'

	// markLost precedes output that may not follow what was stored before it, and markEnded follows the output of an
	// application that has exited.
	markLost = 'L'

	markEnded = 'F'
)

// Mark says how far the output of an application was handled. Several lines can have the same time, and the times of
// its two streams are not always in order, so a time alone does not identify a line.
type Mark struct {
	// At is the newest time of any line that was handled.
	At time.Time

	// Count is how many lines were handled from the first one with that time on.
	Count int

	// Ended is true when the application exited and everything that it had written was handled.
	Ended bool
}

// Advance returns the mark after one more line.
func (mark Mark) Advance(at time.Time) Mark {
	if at.After(mark.At) {
		return Mark{At: at, Count: 1}
	}

	return Mark{At: mark.At, Count: mark.Count + 1}
}

// Log stores one record per line. A position is the number of bytes written before a line since the log was created, so
// it stays valid while older files are deleted.
type Log struct {
	directory string
	limit     int64

	mutex sync.Mutex

	// starts holds the first position of each file in order. The last one is open for writing.
	starts []int64
	file   *os.File
	end    int64

	// last is the time of the newest record, and mark what the newest record says about how far recording has come.
	last time.Time
	mark Mark

	// changed is closed and replaced after every write.
	changed chan struct{}
}

// Open continues the log in a directory. Limit is the most it may occupy.
func Open(directory string, limit int64) (*Log, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create console directory: %w", err)
	}

	entries, err := os.ReadDir(directory)

	if err != nil {
		return nil, fmt.Errorf("read console directory: %w", err)
	}

	log := &Log{directory: directory, limit: limit, changed: make(chan struct{})}

	for _, entry := range entries {
		start, err := strconv.ParseInt(strings.TrimSuffix(entry.Name(), suffix), 10, 64)

		if err == nil && start >= 0 && log.locate(start) == filepath.Join(directory, entry.Name()) {
			log.starts = append(log.starts, start)
		}
	}

	slices.Sort(log.starts)

	if len(log.starts) == 0 {
		return log, log.advance()
	}

	return log, log.resume()
}

func (log *Log) locate(start int64) string {
	return filepath.Join(log.directory, fmt.Sprintf("%020d%s", start, suffix))
}

// resume cuts off a line that an interruption left incomplete.
func (log *Log) resume() error {
	start := log.starts[len(log.starts)-1]
	content, err := os.ReadFile(log.locate(start))

	if err != nil {
		return fmt.Errorf("read console log: %w", err)
	}

	complete := bytes.LastIndexByte(content, '\n') + 1

	log.file, err = os.OpenFile(log.locate(start), os.O_WRONLY, 0o600)

	if err != nil {
		return fmt.Errorf("open console log: %w", err)
	}

	if err = log.file.Truncate(int64(complete)); err == nil {
		_, err = log.file.Seek(0, io.SeekEnd)
	}

	if err != nil {
		_ = log.file.Close()

		return fmt.Errorf("repair console log: %w", err)
	}

	log.end = start + int64(complete)

	for index := len(log.starts) - 1; index >= 0 && log.mark.At.IsZero(); index-- {
		if index < len(log.starts)-1 {
			if content, err = os.ReadFile(log.locate(log.starts[index])); err != nil {
				return fmt.Errorf("read console log: %w", err)
			}
		} else {
			content = content[:complete]
		}

		for _, found := range slices.Backward(decode(content, 0)) {
			if log.last.IsZero() {
				log.last = found.line.At
			}

			if !found.mark.At.IsZero() {
				log.mark = found.mark

				break
			}
		}
	}

	return nil
}

// Close ends writing. Reading what is stored still works.
func (log *Log) Close() error {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	if log.file == nil {
		return nil
	}

	err := log.file.Close()

	log.file = nil

	return err
}

// Last returns how far recording has come, or the zero mark when nothing is stored.
func (log *Log) Last() Mark {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	return log.mark
}

// Append stores one line that follows all others in time.
func (log *Log) Append(line protocol.Line) error {
	return log.Record(line, Mark{At: line.At, Count: 1})
}

// Record stores one line, in parts when it is long, and how far recording has come with it. Both are written together,
// so an interruption can neither skip a line nor repeat one. Only a line in parts may have some of them repeated.
func (log *Log) Record(line protocol.Line, mark Mark) error {
	kind := byte(markOutput)
	text := strings.TrimRight(line.Text, "\r\n")

	switch {
	case line.Dropped > 0:
		kind = markDropped
		text = strconv.FormatInt(line.Dropped, 10)
	case line.Stream == "stderr":
		kind = markError
	}

	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\n", " ")

	return log.store(line.At, kind, text, mark)
}

// Break notes that output may be missing before the next line.
func (log *Log) Break(at time.Time) error {
	return log.store(at, markLost, "", Mark{})
}

// Finish notes that the application has exited and that everything it had written is stored.
func (log *Log) Finish() error {
	mark := log.Last()

	if mark.At.IsZero() || mark.Ended {
		return nil
	}

	return log.store(mark.At, markEnded, "", mark)
}

func (log *Log) store(at time.Time, kind byte, text string, mark Mark) error {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	if log.file == nil {
		return fs.ErrClosed
	}

	mark.Ended = kind == markEnded

	for {
		part := text

		if len(part) > LineLimit {
			part = strings.ToValidUTF8(part[:LineLimit], "")
		}

		text = text[len(part):]

		reached := mark

		// The line is not stored until its last part is.
		if text != "" {
			reached = Mark{}
		}

		record := stamp(at, reached)
		record = append(record, ' ', kind, ' ')
		record = append(record, part...)
		record = append(record, '\n')

		if err := log.write(record); err != nil {
			return err
		}

		if text == "" {
			break
		}
	}

	log.last = at

	if !mark.At.IsZero() {
		log.mark = mark
	}

	close(log.changed)

	log.changed = make(chan struct{})

	return nil
}

// stamp begins a record with its time. A mark that the time does not imply follows it, as the distance from the time
// and the count. A plus sign says that the record has no mark.
func stamp(at time.Time, mark Mark) []byte {
	moment := strconv.AppendInt(nil, at.UnixNano(), 10)

	if mark.At.IsZero() {
		return append(moment, '+')
	}

	if mark.At.Equal(at) && mark.Count == 1 {
		return moment
	}

	return fmt.Appendf(moment, ":%d:%d", mark.At.UnixNano()-at.UnixNano(), mark.Count)
}

func parse(moment string) (time.Time, Mark, error) {
	first, rest, extended := strings.Cut(strings.TrimSuffix(moment, "+"), ":")
	nanoseconds, err := strconv.ParseInt(first, 10, 64)

	if err != nil {
		return time.Time{}, Mark{}, err
	}

	at := time.Unix(0, nanoseconds).UTC()

	if strings.HasSuffix(moment, "+") {
		return at, Mark{}, nil
	}

	if !extended {
		return at, Mark{At: at, Count: 1}, nil
	}

	distance, count, _ := strings.Cut(rest, ":")
	ahead, err := strconv.ParseInt(distance, 10, 64)

	if err != nil {
		return time.Time{}, Mark{}, err
	}

	handled, err := strconv.Atoi(count)

	if err != nil {
		return time.Time{}, Mark{}, err
	}

	return at, Mark{At: at.Add(time.Duration(ahead)), Count: handled}, nil
}

func (log *Log) write(record []byte) error {
	start := log.starts[len(log.starts)-1]

	if log.end > start && log.end-start+int64(len(record)) > log.limit/segments {
		if err := log.advance(); err != nil {
			return err
		}
	}

	count, err := log.file.Write(record)

	if err != nil {
		// Part of a line would shift every later position.
		_ = log.file.Truncate(log.end - log.starts[len(log.starts)-1])
		_, _ = log.file.Seek(-int64(count), io.SeekCurrent)

		return fmt.Errorf("write console log: %w", err)
	}

	log.end += int64(count)

	return nil
}

// advance begins a new file and deletes the oldest ones beyond the limit.
func (log *Log) advance() error {
	file, err := os.OpenFile(log.locate(log.end), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)

	if err != nil {
		return fmt.Errorf("create console log: %w", err)
	}

	if log.file != nil {
		_ = log.file.Close()
	}

	log.file = file
	log.starts = append(log.starts, log.end)

	for len(log.starts) > segments {
		if err := os.Remove(log.locate(log.starts[0])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("delete console log: %w", err)
		}

		log.starts = log.starts[1:]
	}

	return nil
}

// Expire deletes files whose newest line is older than the given time.
func (log *Log) Expire(before time.Time) error {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	if log.file == nil {
		return nil
	}

	if start := log.starts[len(log.starts)-1]; log.end > start && log.last.Before(before) {
		if err := log.advance(); err != nil {
			return err
		}
	}

	for len(log.starts) > 1 {
		info, err := os.Stat(log.locate(log.starts[0]))

		if err == nil && !info.ModTime().Before(before) {
			return nil
		}

		if err == nil {
			err = os.Remove(log.locate(log.starts[0]))
		}

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("delete console log: %w", err)
		}

		log.starts = log.starts[1:]
	}

	return nil
}

// bounds returns the files as they are now, with the end of the last one.
func (log *Log) bounds() ([]int64, int64) {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	return slices.Clone(log.starts), log.end
}

// load reads part of one file. A file that was deleted meanwhile has nothing.
func (log *Log) load(start int64, from int64, until int64) ([]byte, error) {
	file, err := os.Open(log.locate(start))

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("open console log: %w", err)
	}

	defer file.Close()

	content := make([]byte, until-from)

	count, err := file.ReadAt(content, from-start)

	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read console log: %w", err)
	}

	return content[:count], nil
}

// Read returns the lines that follow a position. A position that is no longer stored continues with the oldest line and
// reports the loss, and one that never existed continues with new output. Output that follows a break comes separately,
// so that the loss is reported in its place.
func (log *Log) Read(after int64) (protocol.Output, error) {
	starts, end := log.bounds()

	if after > end || after < 0 {
		return protocol.Output{Next: end, Lost: true}, nil
	}

	output := protocol.Output{Next: after}

	if after < starts[0] {
		output.Lost = true
		output.Next = starts[0]
	}

	index := len(starts) - 1

	for index > 0 && starts[index] > output.Next {
		index--
	}

	for ; index < len(starts) && len(output.Lines) == 0; index++ {
		limit := end

		if index+1 < len(starts) {
			limit = starts[index+1]
		}

		content, err := log.load(starts[index], output.Next, min(limit, output.Next+batchLimit))

		if err != nil {
			return protocol.Output{}, err
		}

		// The file was deleted to make room, so the reader fell behind.
		if len(content) == 0 && limit > output.Next {
			output.Lost = true
			output.Next = limit

			continue
		}

		complete := bytes.LastIndexByte(content, '\n') + 1

		start := output.Next
		output.Next += int64(complete)

		for _, found := range decode(content[:complete], start) {
			if found.kind == markLost && len(output.Lines) > 0 {
				output.Next = found.line.Position

				break
			}

			switch found.kind {
			case markLost:
				output.Lost = true
			case markEnded:
			default:
				output.Lines = append(output.Lines, found.line)
			}
		}
	}

	return output, nil
}

// Search returns up to count of the newest lines before a position that contain the text, oldest first. Without a text
// it stops where output may be missing, so that the loss is reported in its place.
func (log *Log) Search(before *int64, text string, count int) (protocol.Output, error) {
	starts, end := log.bounds()

	if before != nil && *before >= 0 && *before < end {
		end = *before
	}

	output := protocol.Output{Next: end}
	text = strings.ToLower(text)
	stored := 0

	for index := len(starts) - 1; index >= 0; index-- {
		if starts[index] >= end {
			continue
		}

		content, err := log.load(starts[index], starts[index], end)

		if err != nil {
			return protocol.Output{}, err
		}

		// A position from somewhere else may fall inside a line.
		content = content[:bytes.LastIndexByte(content, '\n')+1]

		for _, found := range slices.Backward(decode(content, starts[index])) {
			line := found.line

			if found.kind == markLost && text == "" && len(output.Lines) > 0 {
				output.Lost = true
				output.Earlier = true

				slices.Reverse(output.Lines)

				return output, nil
			}

			if found.kind == markLost || found.kind == markEnded {
				continue
			}

			if text != "" && !strings.Contains(strings.ToLower(line.Text), text) {
				continue
			}

			if stored += len(line.Text); len(output.Lines) == count || stored > batchLimit {
				output.Earlier = true

				slices.Reverse(output.Lines)

				return output, nil
			}

			output.Lines = append(output.Lines, line)
		}

		end = starts[index]
	}

	slices.Reverse(output.Lines)

	return output, nil
}

// Wait returns once something follows the position, or when the context ends.
func (log *Log) Wait(ctx context.Context, after int64) error {
	for {
		log.mutex.Lock()

		ready := log.end > after
		changed := log.changed

		log.mutex.Unlock()

		if ready {
			return nil
		}

		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-changed:
		}
	}
}

// entry is one record as it was stored.
type entry struct {
	line protocol.Line
	kind byte
	mark Mark
}

// decode skips what it cannot read, such as the rest of a line that a position fell into.
func decode(content []byte, start int64) []entry {
	var entries []entry

	for record := range bytes.Lines(content) {
		position := start
		start += int64(len(record))

		moment, rest, _ := bytes.Cut(bytes.TrimSuffix(record, []byte{'\n'}), []byte{' '})
		at, mark, err := parse(string(moment))

		if err != nil || len(rest) < 2 || rest[1] != ' ' {
			continue
		}

		kind := rest[0]
		line := protocol.Line{Position: position, At: at, Stream: "stdout", Text: string(rest[2:])}

		switch kind {
		case markOutput, markLost:
		case markError:
			line.Stream = "stderr"
		case markDropped:
			line.Dropped, _ = strconv.ParseInt(line.Text, 10, 64)
			line.Text = ""
		case markEnded:
			mark.Ended = true
		default:
			continue
		}

		entries = append(entries, entry{line: line, kind: kind, mark: mark})
	}

	return entries
}
