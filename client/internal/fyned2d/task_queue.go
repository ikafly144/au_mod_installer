package fyned2d

import (
	"sync"
	"sync/atomic"
)

type queuedTask struct {
	fn   func()
	done chan struct{}
}

// TaskQueue manages main-goroutine task dispatch with Fyne-compatible coalescing
// and deadlock-free shutdown draining.
type TaskQueue struct {
	mu      sync.Mutex
	tasks   []queuedTask
	running atomic.Bool
	drained atomic.Bool
	notify  func()
}

// NewTaskQueue creates a TaskQueue that calls notify when transitioning from empty to non-empty.
func NewTaskQueue(notify func()) *TaskQueue {
	return &TaskQueue{notify: notify}
}

// SetRunning marks whether the event loop is actively pumping queued tasks.
func (q *TaskQueue) SetRunning(v bool) {
	q.running.Store(v)
}

// IsRunning reports whether the event loop is marked active.
func (q *TaskQueue) IsRunning() bool {
	return q.running.Load()
}

// Do schedules fn on the main goroutine.
// When called on the main goroutine with wait=false while the loop is running,
// fn is deferred to the queue so repeated fyne.Do calls coalesce cleanly instead
// of causing re-entrant layout/refresh storms.
func (q *TaskQueue) Do(fn func(), wait, isMain bool) {
	if fn == nil {
		return
	}
	if q.drained.Load() || (isMain && (wait || !q.running.Load())) {
		fn()
		return
	}

	var done chan struct{}
	if wait {
		done = make(chan struct{})
	}

	q.mu.Lock()
	if q.drained.Load() {
		q.mu.Unlock()
		fn()
		return
	}
	needPost := len(q.tasks) == 0
	q.tasks = append(q.tasks, queuedTask{fn: fn, done: done})
	q.mu.Unlock()

	if needPost && q.notify != nil {
		q.notify()
	}
	if done != nil {
		<-done
	}
}

// Drain executes all currently queued tasks once.
// Tasks queued while this batch executes remain queued for the next loop iteration.
func (q *TaskQueue) Drain() {
	q.mu.Lock()
	if len(q.tasks) == 0 {
		q.mu.Unlock()
		return
	}
	batch := q.tasks
	q.tasks = nil
	q.mu.Unlock()

	for _, t := range batch {
		t.fn()
		if t.done != nil {
			close(t.done)
		}
	}
}

// DrainAndStop executes all pending tasks until empty and switches the queue into
// drained mode so subsequent Do calls execute inline instead of deadlocking.
func (q *TaskQueue) DrainAndStop() {
	for {
		q.mu.Lock()
		if len(q.tasks) == 0 {
			q.drained.Store(true)
			q.mu.Unlock()
			return
		}
		batch := q.tasks
		q.tasks = nil
		q.mu.Unlock()

		for _, t := range batch {
			t.fn()
			if t.done != nil {
				close(t.done)
			}
		}
	}
}
