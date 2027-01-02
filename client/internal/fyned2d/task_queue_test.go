package fyned2d

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskQueueDeferOnMainWhenRunning(t *testing.T) {
	var notifies atomic.Int32
	q := NewTaskQueue(func() {
		notifies.Add(1)
	})
	q.SetRunning(true)

	var pending atomic.Bool
	var refreshCount atomic.Int32
	requestRefresh := func() {
		if !pending.CompareAndSwap(false, true) {
			return
		}
		q.Do(func() {
			pending.Store(false)
			refreshCount.Add(1)
		}, false, true)
	}

	for range 31 {
		requestRefresh()
	}

	if got := refreshCount.Load(); got != 0 {
		t.Fatalf("expected deferred refresh before Drain, got %d", got)
	}
	if got := notifies.Load(); got != 1 {
		t.Fatalf("expected 1 notify for empty->non-empty transition, got %d", got)
	}

	q.Drain()
	if got := refreshCount.Load(); got != 1 {
		t.Fatalf("expected 31 requests to coalesce into 1 refresh, got %d", got)
	}
	if pending.Load() {
		t.Fatalf("expected pending flag cleared after Drain")
	}

	// Re-entrant enqueue during Drain should wait for the next Drain.
	var secondRan atomic.Bool
	q.Do(func() {
		q.Do(func() {
			secondRan.Store(true)
		}, false, true)
	}, false, true)

	q.Drain()
	if secondRan.Load() {
		t.Fatalf("expected task enqueued during Drain to defer until next Drain")
	}
	q.Drain()
	if !secondRan.Load() {
		t.Fatalf("expected deferred task to run on second Drain")
	}
}

func TestTaskQueueInlineWhenNotRunningOrWaitOnMain(t *testing.T) {
	var notifies atomic.Int32
	q := NewTaskQueue(func() {
		notifies.Add(1)
	})

	ran := false
	q.Do(func() { ran = true }, false, true)
	if !ran {
		t.Fatalf("expected inline execution on main when not running")
	}
	if got := notifies.Load(); got != 0 {
		t.Fatalf("expected no notify for inline execution, got %d", got)
	}

	q.SetRunning(true)
	ranWait := false
	q.Do(func() { ranWait = true }, true, true)
	if !ranWait {
		t.Fatalf("expected inline execution for wait=true on main while running")
	}
	if got := notifies.Load(); got != 0 {
		t.Fatalf("expected no notify for wait=true inline execution on main, got %d", got)
	}
}

func TestTaskQueueWaitFromBackgroundGoroutine(t *testing.T) {
	notifyCh := make(chan struct{}, 1)
	q := NewTaskQueue(func() {
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	})
	q.SetRunning(true)

	done := make(chan struct{})
	var ran atomic.Bool
	go func() {
		q.Do(func() {
			ran.Store(true)
		}, true, false)
		close(done)
	}()

	select {
	case <-notifyCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for notify")
	}

	select {
	case <-done:
		t.Fatalf("expected background Do(wait=true) to block until Drain")
	default:
	}

	q.Drain()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for background Do(wait=true) to finish")
	}
	if !ran.Load() {
		t.Fatalf("expected queued task to have executed")
	}
}

func TestTaskQueueDrainAndStopPreventsShutdownDeadlock(t *testing.T) {
	notifyCh := make(chan struct{}, 1)
	q := NewTaskQueue(func() {
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	})
	q.SetRunning(true)

	var wg sync.WaitGroup
	var preStopRan atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.Do(func() {
			preStopRan.Store(true)
		}, true, false)
	}()

	select {
	case <-notifyCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pre-stop enqueue")
	}

	q.SetRunning(false)
	q.DrainAndStop()

	donePre := make(chan struct{})
	go func() {
		wg.Wait()
		close(donePre)
	}()
	select {
	case <-donePre:
	case <-time.After(2 * time.Second):
		t.Fatalf("pre-stop waiting goroutine deadlocked")
	}
	if !preStopRan.Load() {
		t.Fatalf("expected pre-stop task to execute during DrainAndStop")
	}

	// Simulate lifecycle RunEventQueue calling Do(fn, true, false) after DrainAndStop.
	var postStopRan atomic.Bool
	donePost := make(chan struct{})
	go func() {
		q.Do(func() {
			postStopRan.Store(true)
		}, true, false)
		close(donePost)
	}()
	select {
	case <-donePost:
	case <-time.After(2 * time.Second):
		t.Fatalf("post-stop Do(wait=true) deadlocked")
	}
	if !postStopRan.Load() {
		t.Fatalf("expected post-stop task to execute inline")
	}
}
