package transfers

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	slotWait = 20 * time.Second

	// urgentClass is the last class for which one place is kept free.
	urgentClass = 1

	turnLimit = 1000
)

// slots bounds the parts that pass through this server at once.
type slots struct {
	mutex sync.Mutex

	free int

	kept int

	waiting []*ticket

	// turns holds when each workspace and transfer was last served, so that those of one class take turns.
	turns map[uuid.UUID]int64

	served int64
}

type ticket struct {
	class int

	workspace uuid.UUID

	work uuid.UUID

	granted chan struct{}
}

func newSlots(count int) *slots {
	// With a single place, keeping it free would stop everything else.
	return &slots{free: count, kept: min(count-1, 1), turns: map[uuid.UUID]int64{}}
}

func (slots *slots) take(ctx context.Context, class int, workspace uuid.UUID, work uuid.UUID) (func(), error) {
	waiting := &ticket{class: class, workspace: workspace, work: work, granted: make(chan struct{})}

	slots.mutex.Lock()

	slots.waiting = append(slots.waiting, waiting)

	slots.grant()

	slots.mutex.Unlock()

	timer := time.NewTimer(slotWait)

	defer timer.Stop()

	var failure error

	select {
	case <-waiting.granted:
		return sync.OnceFunc(slots.release), nil
	case <-ctx.Done():
		failure = ctx.Err()
	case <-timer.C:
		failure = busy(5 * time.Second)
	}

	slots.mutex.Lock()

	defer slots.mutex.Unlock()

	if position := slices.Index(slots.waiting, waiting); position >= 0 {
		slots.waiting = slices.Delete(slots.waiting, position, position+1)

		return nil, failure
	}

	// The place was granted at the last moment.
	slots.free++

	slots.grant()

	return nil, failure
}

func (slots *slots) release() {
	slots.mutex.Lock()

	defer slots.mutex.Unlock()

	slots.free++

	slots.grant()
}

// grant serves whoever comes first for as long as there are places. The caller holds the mutex.
func (slots *slots) grant() {
	for len(slots.waiting) > 0 && slots.free > 0 {
		next := slices.MinFunc(slots.waiting, func(first *ticket, second *ticket) int {
			if first.class != second.class {
				return first.class - second.class
			}

			if order := slots.turns[first.workspace] - slots.turns[second.workspace]; order != 0 {
				return int(order)
			}

			return int(slots.turns[first.work] - slots.turns[second.work])
		})

		if next.class > urgentClass && slots.free <= slots.kept {
			return
		}

		if len(slots.turns) > turnLimit {
			clear(slots.turns)
		}

		slots.served++
		slots.free--

		slots.turns[next.workspace] = slots.served
		slots.turns[next.work] = slots.served

		slots.waiting = slices.DeleteFunc(slots.waiting, func(waiting *ticket) bool {
			return waiting == next
		})

		close(next.granted)
	}
}
