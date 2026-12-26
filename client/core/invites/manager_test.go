package invites

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePayload struct {
	name   string
	drops  atomic.Int32
	onDrop func(string)
}

func (f *fakePayload) Drop() {
	f.drops.Add(1)
	if f.onDrop != nil {
		f.onDrop(f.name)
	}
}

type fakeTransport struct {
	acceptInviteFn      func(p Payload, cb func(string, error))
	acceptJoinRequestFn func(p Payload, cb func(error))
	rejectJoinRequestFn func(p Payload, cb func(error))
}

func (t *fakeTransport) AcceptInvite(p Payload, cb func(string, error)) {
	if t.acceptInviteFn != nil {
		t.acceptInviteFn(p, cb)
	}
}

func (t *fakeTransport) AcceptJoinRequest(p Payload, cb func(error)) {
	if t.acceptJoinRequestFn != nil {
		t.acceptJoinRequestFn(p, cb)
	}
}

func (t *fakeTransport) RejectJoinRequest(p Payload, cb func(error)) {
	if t.rejectJoinRequestFn != nil {
		t.rejectJoinRequestFn(p, cb)
	}
}

func TestManagerNativeAccountDedupAndReject(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	var rejectedPayload Payload
	tr := &fakeTransport{
		rejectJoinRequestFn: func(p Payload, cb func(error)) {
			rejectedPayload = p
			cb(nil)
		},
	}
	mgr := NewManager(tr, DefaultTTL, func() time.Time { return now })

	p1 := &fakePayload{name: "native-1"}
	p2 := &fakePayload{name: "native-2"}
	require.True(t, mgr.Enqueue(IncomingInvite{
		ID:              "nr-1",
		Kind:            KindJoinRequest,
		Source:          "native",
		SenderAccountID: "acc-42",
		SenderName:      "Crew",
		RoomID:          "room-9",
		Payload:         p1,
	}))
	require.True(t, mgr.Enqueue(IncomingInvite{
		ID:              "nr-2",
		Kind:            KindJoinRequest,
		Source:          "native",
		SenderAccountID: "acc-42",
		SenderName:      "Crew",
		RoomID:          "room-9",
		Payload:         p2,
	}))
	assert.Equal(t, int32(1), p1.drops.Load())
	snap := mgr.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, "nr-2", snap[0].ID)
	assert.Equal(t, "native", snap[0].Source)
	assert.Equal(t, "room-9", snap[0].RoomID)

	var doneCalled atomic.Bool
	assert.True(t, mgr.RejectJoinRequest("nr-2", func(err error) {
		assert.NoError(t, err)
		doneCalled.Store(true)
	}))
	assert.Same(t, p2, rejectedPayload)
	assert.True(t, doneCalled.Load())
	assert.Equal(t, int32(1), p2.drops.Load())
	assert.Empty(t, mgr.Snapshot())
}

func TestManagerOrderingAndDedup(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var dropped []string
	recordDrop := func(name string) {
		mu.Lock()
		dropped = append(dropped, name)
		mu.Unlock()
	}

	mgr := NewManager(nil, DefaultTTL, func() time.Time { return now })

	assert.True(t, mgr.Enqueue(IncomingInvite{
		Kind:       KindInvite,
		MessageID:  101,
		SenderID:   1,
		SenderName: "Alice",
		Payload:    &fakePayload{name: "inv-1", onDrop: recordDrop},
	}))

	// Duplicate (Kind, MessageID) is rejected and dropped immediately.
	assert.False(t, mgr.Enqueue(IncomingInvite{
		Kind:       KindInvite,
		MessageID:  101,
		SenderID:   1,
		SenderName: "Alice",
		Payload:    &fakePayload{name: "inv-1-dup", onDrop: recordDrop},
	}))
	assert.Equal(t, []string{"inv-1-dup"}, dropped)

	// Same MessageID with a different kind is allowed.
	assert.True(t, mgr.Enqueue(IncomingInvite{
		Kind:       KindJoinRequest,
		MessageID:  101,
		SenderID:   2,
		SenderName: "Bob",
		Payload:    &fakePayload{name: "req-1", onDrop: recordDrop},
	}))

	snap := mgr.Snapshot()
	require.Len(t, snap, 2)
	assert.Equal(t, "Bob", snap[0].SenderName)
	assert.Equal(t, "Alice", snap[1].SenderName)

	// Duplicate join request from same sender replaces older entry and drops it.
	now = now.Add(time.Minute)
	assert.True(t, mgr.Enqueue(IncomingInvite{
		Kind:       KindJoinRequest,
		MessageID:  202,
		SenderID:   2,
		SenderName: "Bob",
		Payload:    &fakePayload{name: "req-2", onDrop: recordDrop},
	}))
	assert.Equal(t, []string{"inv-1-dup", "req-1"}, dropped)

	snap = mgr.Snapshot()
	require.Len(t, snap, 2)
	assert.Equal(t, uint64(202), snap[0].MessageID)
	assert.Equal(t, now.Add(DefaultTTL), snap[0].ExpiresAt)
}

func TestManagerTTLExpiration(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var dropped []string
	recordDrop := func(name string) { dropped = append(dropped, name) }

	mgr := NewManager(nil, DefaultTTL, func() time.Time { return now })
	require.True(t, mgr.Enqueue(IncomingInvite{
		ID:      "e1",
		Kind:    KindInvite,
		Payload: &fakePayload{name: "inv-expire", onDrop: recordDrop},
	}))

	now = now.Add(DefaultTTL - time.Second)
	assert.Equal(t, 0, mgr.PruneExpired())
	assert.Len(t, mgr.Snapshot(), 1)

	now = now.Add(time.Second)
	assert.False(t, mgr.AcceptInvite("e1", nil))
	assert.Equal(t, []string{"inv-expire"}, dropped)
	assert.Empty(t, mgr.Snapshot())
}

func TestManagerAcceptAndDropGuarantees(t *testing.T) {
	wantErr := errors.New("boom")
	tr := &fakeTransport{
		acceptInviteFn: func(p Payload, cb func(string, error)) {
			cb("secret-123", nil)
		},
		acceptJoinRequestFn: func(p Payload, cb func(error)) {
			cb(wantErr)
		},
	}

	mgr := NewManager(tr, DefaultTTL, time.Now)
	p1 := &fakePayload{name: "inv"}
	p2 := &fakePayload{name: "req"}
	require.True(t, mgr.Enqueue(IncomingInvite{ID: "i1", Kind: KindInvite, Payload: p1}))
	require.True(t, mgr.Enqueue(IncomingInvite{ID: "r1", Kind: KindJoinRequest, Payload: p2}))

	var gotSecret string
	var gotInvErr error
	require.True(t, mgr.AcceptInvite("i1", func(secret string, err error) {
		gotSecret = secret
		gotInvErr = err
	}))
	assert.Equal(t, "secret-123", gotSecret)
	assert.NoError(t, gotInvErr)
	assert.Equal(t, int32(1), p1.drops.Load())

	var gotReqErr error
	require.True(t, mgr.AcceptJoinRequest("r1", func(err error) {
		gotReqErr = err
	}))
	assert.ErrorIs(t, gotReqErr, wantErr)
	assert.Equal(t, int32(1), p2.drops.Load())

	// Nil transport still drops payload.
	nilMgr := NewManager(nil, DefaultTTL, time.Now)
	p3 := &fakePayload{name: "nil-tr"}
	require.True(t, nilMgr.Enqueue(IncomingInvite{ID: "n1", Kind: KindInvite, Payload: p3}))
	assert.True(t, nilMgr.AcceptInvite("n1", nil))
	assert.Equal(t, int32(1), p3.drops.Load())
}

func TestManagerDismissClearCloseAndSubscribe(t *testing.T) {
	mgr := NewManager(nil, DefaultTTL, time.Now)
	var notifications []int
	subID := mgr.Subscribe(func(snap []PendingInvite) {
		// Calling Snapshot inside subscriber verifies mutex is not held.
		_ = mgr.Snapshot()
		notifications = append(notifications, len(snap))
	})

	p1 := &fakePayload{name: "i1"}
	p2 := &fakePayload{name: "r1"}
	p3 := &fakePayload{name: "i2"}
	require.True(t, mgr.Enqueue(IncomingInvite{ID: "i1", Kind: KindInvite, Payload: p1}))
	require.True(t, mgr.Enqueue(IncomingInvite{ID: "r1", Kind: KindJoinRequest, Payload: p2}))
	require.True(t, mgr.Enqueue(IncomingInvite{ID: "i2", Kind: KindInvite, Payload: p3}))

	assert.True(t, mgr.Dismiss("i1"))
	assert.Equal(t, int32(1), p1.drops.Load())

	assert.Equal(t, 1, mgr.ClearJoinRequests())
	assert.Equal(t, int32(1), p2.drops.Load())

	mgr.Unsubscribe(subID)
	countBefore := len(notifications)

	mgr.Close()
	assert.Equal(t, int32(1), p3.drops.Load())
	assert.Equal(t, countBefore, len(notifications))

	// Enqueue after Close drops immediately.
	p4 := &fakePayload{name: "after-close"}
	assert.False(t, mgr.Enqueue(IncomingInvite{ID: "i3", Kind: KindInvite, Payload: p4}))
	assert.Equal(t, int32(1), p4.drops.Load())

	// Second Close is a no-op.
	mgr.Close()
	assert.Equal(t, []int{1, 2, 3, 2, 1}, notifications)
}

func TestManagerMarkInviteMessageHandled(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	mgr := NewManager(nil, DefaultTTL, func() time.Time { return now })

	assert.False(t, mgr.MarkInviteMessageHandled(0))
	assert.False(t, mgr.MarkInviteMessageHandled(0))
	assert.False(t, mgr.MarkInviteMessageHandled(42))
	assert.True(t, mgr.MarkInviteMessageHandled(42))

	now = now.Add(DefaultInviteMsgDedupTTL)
	assert.True(t, mgr.MarkInviteMessageHandled(42))
	now = now.Add(time.Millisecond)
	assert.False(t, mgr.MarkInviteMessageHandled(42))
}

func TestManagerConcurrentAccess(t *testing.T) {
	mgr := NewManager(nil, DefaultTTL, time.Now)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			p := &fakePayload{name: "c"}
			mgr.Enqueue(IncomingInvite{
				Kind:      Kind(id % 2),
				MessageID: uint64(id + 1),
				SenderID:  uint64(id + 1),
				Payload:   p,
			})
			_ = mgr.Snapshot()
			_ = mgr.PruneExpired()
			_ = mgr.MarkInviteMessageHandled(uint64(id + 1))
		}(i)
	}
	wg.Wait()
	mgr.Close()
}
