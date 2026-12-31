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
)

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
	last   time.Time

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

	for index := len(log.starts) - 1; index >= 0 && log.last.IsZero(); index-- {
		if index < len(log.starts)-1 {
			if content, err = os.ReadFile(log.locate(log.starts[index])); err != nil {
				return fmt.Errorf("read console log: %w", err)
			}
		} else {
			content = content[:complete]
		}

		if lines := decode(content, 0); len(lines) > 0 {
			log.last = lines[len(lines)-1].At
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

// Last returns the time of the newest line, or the zero time when there is none.
func (log *Log) Last() time.Time {
	log.mutex.Lock()

	defer log.mutex.Unlock()

	return log.last
}

// Append stores one line, in parts when it is long.
func (log *Log) Append(line protocol.Line) error {
	mark := byte(markOutput)
	text := strings.TrimRight(line.Text, "\r\n")

	switch {
	case line.Dropped > 0:
		mark = markDropped
		text = strconv.FormatInt(line.Dropped, 10)
	case line.Stream == "stderr":
		mark = markError
	}

	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\n", " ")

	log.mutex.Lock()

	defer log.mutex.Unlock()

	if log.file == nil {
		return fs.ErrClosed
	}

	for {
		part := text

		if len(part) > LineLimit {
			part = strings.ToValidUTF8(part[:LineLimit], "")
		}

		text = text[len(part):]

		record := strconv.AppendInt(nil, line.At.UnixNano(), 10)
		record = append(record, ' ', mark, ' ')
		record = append(record, part...)
		record = append(record, '\n')

		if err := log.write(record); err != nil {
			return err
		}

		if text == "" {
			break
		}
	}

	log.last = line.At

	close(log.changed)

	log.changed = make(chan struct{})

	return nil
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
// reports the loss, and one that never existed continues with new output.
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

		output.Lines = decode(content[:complete], output.Next)
		output.Next += int64(complete)
	}

	return output, nil
}

// Search returns up to count of the newest lines before a position that contain the text, oldest first.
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
		lines := decode(content, starts[index])

		for _, line := range slices.Backward(lines) {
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

// decode skips what it cannot read, such as the rest of a line that a position fell into.
func decode(content []byte, start int64) []protocol.Line {
	var lines []protocol.Line

	for record := range bytes.Lines(content) {
		position := start
		start += int64(len(record))

		moment, rest, _ := bytes.Cut(bytes.TrimSuffix(record, []byte{'\n'}), []byte{' '})
		nanoseconds, err := strconv.ParseInt(string(moment), 10, 64)

		if err != nil || len(rest) < 2 || rest[1] != ' ' {
			continue
		}

		line := protocol.Line{
			Position: position, At: time.Unix(0, nanoseconds).UTC(), Stream: "stdout", Text: string(rest[2:]),
		}

		switch rest[0] {
		case markOutput:
		case markError:
			line.Stream = "stderr"
		case markDropped:
			line.Dropped, _ = strconv.ParseInt(line.Text, 10, 64)
			line.Text = ""
		default:
			continue
		}

		lines = append(lines, line)
	}

	return lines
}
