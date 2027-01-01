package files

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"sync/atomic"
	"time"
)

const (
	// surveyLimit and surveyTime bound the count that comes before long work. Above either, there is no total.
	surveyLimit = 200_000

	surveyTime = 3 * time.Second
)

// Total is how much work there is.
type Total struct {
	Items int64

	Bytes int64
}

// Meter counts what long work has done, and may be read at any time. A nil meter counts nothing.
type Meter struct {
	items atomic.Int64
	bytes atomic.Int64
	total atomic.Pointer[Total]
	hold  func()
}

// Read returns what was done, and how much there is in all, or nil when that is unknown.
func (meter *Meter) Read() (Total, *Total) {
	return Total{Items: meter.items.Load(), Bytes: meter.bytes.Load()}, meter.total.Load()
}

// Hold sets what runs after each item is counted. It must be called before the work begins.
func (meter *Meter) Hold(hold func()) {
	meter.hold = hold
}

// Reset begins another phase.
func (meter *Meter) Reset() {
	meter.total.Store(nil)
	meter.items.Store(0)
	meter.bytes.Store(0)
}

func (meter *Meter) expect(total Total) {
	if meter != nil {
		meter.total.Store(&total)
	}
}

func (meter *Meter) addItem() {
	if meter == nil {
		return
	}

	meter.items.Add(1)

	if meter.hold != nil {
		meter.hold()
	}
}

func (meter *Meter) addBytes(count int64) {
	if meter != nil {
		meter.bytes.Add(count)
	}
}

// metered counts what is read.
type metered struct {
	source io.Reader
	meter  *Meter
}

func (reader metered) Read(target []byte) (int, error) {
	count, err := reader.source.Read(target)

	reader.meter.addBytes(int64(count))

	return count, err
}

// census counts files and folders without opening a file.
type census struct {
	ctx      context.Context
	deadline time.Time
	total    Total
}

// Survey counts everything beneath the names. It returns false without a meter, and when the count would take long or
// something cannot be read. The work itself reports what is wrong.
func (tree *Tree) Survey(ctx context.Context, names []string) (Total, bool) {
	if tree.options.Meter == nil {
		return Total{}, false
	}

	census := &census{ctx: ctx, deadline: time.Now().Add(surveyTime)}

	for _, name := range names {
		if name == "." {
			if !census.walk(tree.root) {
				return Total{}, false
			}

			continue
		}

		parent, err := tree.enter(path.Dir(name), false)

		if err != nil {
			return Total{}, false
		}

		known := census.count(parent.root, path.Base(name))

		parent.close()

		if !known {
			return Total{}, false
		}
	}

	return census.total, true
}

func (census *census) count(parent *os.Root, name string) bool {
	info, err := parent.Lstat(name)

	if err != nil || census.total.Items >= surveyLimit || census.ctx.Err() != nil || time.Now().After(census.deadline) {
		return false
	}

	census.total.Items++
	census.total.Bytes += size(info)

	if !info.IsDir() {
		return true
	}

	child, err := descend(parent, name, false)

	if err != nil {
		return false
	}

	defer child.Close()

	return census.walk(child)
}

func (census *census) walk(directory *os.Root) bool {
	names, truncated, err := readNames(directory, surveyLimit)

	if err != nil || truncated {
		return false
	}

	for _, name := range names {
		if !census.count(directory, name) {
			return false
		}
	}

	return true
}

// size returns the content of a regular file, and zero for everything else.
func size(info fs.FileInfo) int64 {
	if info.Mode().IsRegular() {
		return info.Size()
	}

	return 0
}
