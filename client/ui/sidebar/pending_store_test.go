package sidebar

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeHandle struct {
	name string
}

func TestPendingStoreOrderingAndDedup(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var dropped []string

	store := NewPendingStore(DefaultPendingInviteTTL, func() time.Time { return now }, func(h *fakeHandle) {
		mu.Lock()
		dropped = append(dropped, h.name)
		mu.Unlock()
	})

	assert.True(t, store.Add(PendingEntry[*fakeHandle]{
		Kind:       PendingKindInvite,
		MessageID:  101,
		SenderID:   1,
		SenderName: "Alice",
		Payload:    &fakeHandle{name: "inv-1"},
	}))

	// Duplicate (Kind, MessageID) is rejected and dropped immediately.
	assert.False(t, store.Add(PendingEntry[*fakeHandle]{
		Kind:       PendingKindInvite,
		MessageID:  101,
		SenderID:   1,
		SenderName: "Alice",
		Payload:    &fakeHandle{name: "inv-1-dup"},
	}))
	assert.Equal(t, []string{"inv-1-dup"}, dropped)

	// Same MessageID with a different kind is allowed.
	assert.True(t, store.Add(PendingEntry[*fakeHandle]{
		Kind:       PendingKindJoinRequest,
		MessageID:  101,
		SenderID:   2,
		SenderName: "Bob",
		Payload:    &fakeHandle{name: "req-1"},
	}))

	// Newest-first order.
	snap := store.Snapshot()
	require.Len(t, snap, 2)
	assert.Equal(t, "Bob", snap[0].SenderName)
	assert.Equal(t, "Alice", snap[1].SenderName)

	// Duplicate join request from same sender replaces older entry and drops it.
	now = now.Add(time.Minute)
	assert.True(t, store.Add(PendingEntry[*fakeHandle]{
		Kind:       PendingKindJoinRequest,
		MessageID:  202,
		SenderID:   2,
		SenderName: "Bob",
		Payload:    &fakeHandle{name: "req-2"},
	}))
	assert.Equal(t, []string{"inv-1-dup", "req-1"}, dropped)

	snap = store.Snapshot()
	require.Len(t, snap, 2)
	assert.Equal(t, uint64(202), snap[0].MessageID)
	assert.Equal(t, now.Add(DefaultPendingInviteTTL), snap[0].ExpiresAt)
}

func TestPendingStoreTTLExpiration(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var dropped []string

	store := NewPendingStore(DefaultPendingInviteTTL, func() time.Time { return now }, func(h *fakeHandle) {
		dropped = append(dropped, h.name)
	})

	require.True(t, store.Add(PendingEntry[*fakeHandle]{
		ID:      "e1",
		Kind:    PendingKindInvite,
		Payload: &fakeHandle{name: "inv-expire"},
	}))

	now = now.Add(DefaultPendingInviteTTL - time.Second)
	assert.Equal(t, 0, store.PruneExpired())
	assert.Len(t, store.Snapshot(), 1)

	now = now.Add(time.Second)
	// Take on an expired entry returns false and drops payload.
	_, ok := store.Take("e1")
	assert.False(t, ok)
	assert.Equal(t, []string{"inv-expire"}, dropped)
	assert.Empty(t, store.Snapshot())
}

func TestPendingStoreTakeDismissClearAndClose(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var dropped []string

	store := NewPendingStore(DefaultPendingInviteTTL, func() time.Time { return now }, func(h *fakeHandle) {
		dropped = append(dropped, h.name)
	})

	require.True(t, store.Add(PendingEntry[*fakeHandle]{ID: "inv1", Kind: PendingKindInvite, Payload: &fakeHandle{name: "inv1"}}))
	require.True(t, store.Add(PendingEntry[*fakeHandle]{ID: "inv2", Kind: PendingKindInvite, Payload: &fakeHandle{name: "inv2"}}))
	require.True(t, store.Add(PendingEntry[*fakeHandle]{ID: "req1", Kind: PendingKindJoinRequest, SenderID: 10, Payload: &fakeHandle{name: "req1"}}))
	require.True(t, store.Add(PendingEntry[*fakeHandle]{ID: "req2", Kind: PendingKindJoinRequest, SenderID: 11, Payload: &fakeHandle{name: "req2"}}))

	// Take transfers ownership without calling drop.
	taken, ok := store.Take("inv1")
	require.True(t, ok)
	assert.Equal(t, "inv1", taken.Payload.name)
	assert.Empty(t, dropped)

	// Dismiss drops payload.
	assert.True(t, store.Dismiss("inv2"))
	assert.False(t, store.Dismiss("inv2"))
	assert.Equal(t, []string{"inv2"}, dropped)

	// ClearByKind removes only join requests.
	assert.Equal(t, 2, store.ClearByKind(PendingKindJoinRequest))
	assert.ElementsMatch(t, []string{"inv2", "req1", "req2"}, dropped)
	assert.Empty(t, store.Snapshot())

	// Close drops remaining entries and rejects subsequent adds by dropping immediately.
	require.True(t, store.Add(PendingEntry[*fakeHandle]{ID: "inv3", Kind: PendingKindInvite, Payload: &fakeHandle{name: "inv3"}}))
	store.Close()
	store.Close() // idempotent
	assert.ElementsMatch(t, []string{"inv2", "req1", "req2", "inv3"}, dropped)

	assert.False(t, store.Add(PendingEntry[*fakeHandle]{ID: "inv4", Kind: PendingKindInvite, Payload: &fakeHandle{name: "inv4"}}))
	assert.ElementsMatch(t, []string{"inv2", "req1", "req2", "inv3", "inv4"}, dropped)
}

func TestPendingStoreConcurrentRace(t *testing.T) {
	var mu sync.Mutex
	dropCount := 0
	takeCount := 0

	store := NewPendingStore(time.Minute, time.Now, func(_ *fakeHandle) {
		mu.Lock()
		dropCount++
		mu.Unlock()
	})

	const total = 200
	var wg sync.WaitGroup
	for i := range total {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := ""
			kind := PendingKindInvite
			if n%2 == 0 {
				kind = PendingKindJoinRequest
			}
			store.Add(PendingEntry[*fakeHandle]{
				ID:        id,
				Kind:      kind,
				MessageID: uint64(n + 1),
				SenderID:  uint64(n%10 + 1),
				Payload:   &fakeHandle{name: "x"},
			})
			snap := store.Snapshot()
			if len(snap) > 0 && n%3 == 0 {
				if _, ok := store.Take(snap[0].ID); ok {
					mu.Lock()
					takeCount++
					mu.Unlock()
				}
			}
			if n%5 == 0 {
				store.PruneExpired()
			}
		}(i)
	}
	wg.Wait()
	store.Close()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, total, dropCount+takeCount, "every added handle must be either taken or dropped exactly once")
}
