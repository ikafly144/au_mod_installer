package valkey

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryStore_KVAndIncrWithWindow(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	require.NoError(t, store.Ping(ctx))

	require.NoError(t, store.Set(ctx, "k1", "v1", 10*time.Second))
	val, ok, err := store.Get(ctx, "k1")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "v1", val)

	now = now.Add(11 * time.Second)
	_, ok, err = store.Get(ctx, "k1")
	require.NoError(t, err)
	assert.False(t, ok)

	c1, err := store.IncrWithWindow(ctx, "rl:1", 30*time.Second)
	require.NoError(t, err)
	assert.Equal(t, int64(1), c1)

	c2, err := store.IncrWithWindow(ctx, "rl:1", 30*time.Second)
	require.NoError(t, err)
	assert.Equal(t, int64(2), c2)

	now = now.Add(31 * time.Second)
	c3, err := store.IncrWithWindow(ctx, "rl:1", 30*time.Second)
	require.NoError(t, err)
	assert.Equal(t, int64(1), c3)

	// Zero/negative window matches Client.IncrWithWindow's 1ms minimum TTL.
	z1, err := store.IncrWithWindow(ctx, "rl:zero", 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), z1)

	z2, err := store.IncrWithWindow(ctx, "rl:zero", 0)
	require.NoError(t, err)
	assert.Equal(t, int64(2), z2)

	now = now.Add(time.Millisecond)
	z3, err := store.IncrWithWindow(ctx, "rl:zero", 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), z3)
}

func TestMemoryStore_MGetAndSetNX(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	empty, err := store.MGet(ctx)
	require.NoError(t, err)
	assert.Empty(t, empty)

	require.NoError(t, store.Set(ctx, "a", "1", 5*time.Second))
	require.NoError(t, store.Set(ctx, "b", "2", 30*time.Second))
	require.NoError(t, store.Set(ctx, "c", "3", 0))

	got, err := store.MGet(ctx, "a", "b", "c", "missing")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "1", "b": "2", "c": "3"}, got)

	now = now.Add(6 * time.Second)
	got, err = store.MGet(ctx, "a", "b", "c")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b": "2", "c": "3"}, got)

	// SetNX succeeds on new key, fails while unexpired, succeeds after expiry.
	ok, err := store.SetNX(ctx, "lock:1", "owner-a", 10*time.Second)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = store.SetNX(ctx, "lock:1", "owner-b", 10*time.Second)
	require.NoError(t, err)
	assert.False(t, ok)

	val, exists, err := store.Get(ctx, "lock:1")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, "owner-a", val)

	now = now.Add(10 * time.Second)
	ok, err = store.SetNX(ctx, "lock:1", "owner-b", 10*time.Second)
	require.NoError(t, err)
	assert.True(t, ok)

	val, exists, err = store.Get(ctx, "lock:1")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, "owner-b", val)

	// SetNX without TTL persists indefinitely.
	ok, err = store.SetNX(ctx, "perm", "v1", 0)
	require.NoError(t, err)
	assert.True(t, ok)
	now = now.Add(24 * time.Hour)
	ok, err = store.SetNX(ctx, "perm", "v2", 0)
	require.NoError(t, err)
	assert.False(t, ok)

	// Expire extends live key TTL and returns false for missing or expired keys.
	ok, err = store.Expire(ctx, "missing-key", 10*time.Second)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, store.Set(ctx, "exp:k", "v", 5*time.Second))
	now = now.Add(3 * time.Second)
	ok, err = store.Expire(ctx, "exp:k", 10*time.Second)
	require.NoError(t, err)
	assert.True(t, ok)

	now = now.Add(8 * time.Second)
	val, exists, err = store.Get(ctx, "exp:k")
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, "v", val)

	now = now.Add(3 * time.Second)
	ok, err = store.Expire(ctx, "exp:k", 10*time.Second)
	require.NoError(t, err)
	assert.False(t, ok)
	_, exists, err = store.Get(ctx, "exp:k")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestMemoryStore_ZSetOperations(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	// Empty key returns empty slices.
	got, err := store.ZRangeByScore(ctx, "z:empty", 0, 100)
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = store.ZRevRangeWithLimit(ctx, "z:empty", 10)
	require.NoError(t, err)
	assert.Empty(t, got)

	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r3", 300))
	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r1", 100))
	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r2b", 200))
	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r2a", 200))
	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r4", 400))

	// ZRangeByScore orders by score asc, then member asc.
	got, err = store.ZRangeByScore(ctx, "rooms:idx", 100, 300)
	require.NoError(t, err)
	assert.Equal(t, []string{"r1", "r2a", "r2b", "r3"}, got)

	// Updating score changes order.
	require.NoError(t, store.ZAdd(ctx, "rooms:idx", "r1", 500))
	got, err = store.ZRangeByScore(ctx, "rooms:idx", 0, 250)
	require.NoError(t, err)
	assert.Equal(t, []string{"r2a", "r2b"}, got)

	// Inverted range returns empty.
	got, err = store.ZRangeByScore(ctx, "rooms:idx", 500, 100)
	require.NoError(t, err)
	assert.Empty(t, got)

	// ZRevRangeWithLimit orders by score desc, then member desc.
	got, err = store.ZRevRangeWithLimit(ctx, "rooms:idx", 3)
	require.NoError(t, err)
	assert.Equal(t, []string{"r1", "r4", "r3"}, got)

	got, err = store.ZRevRangeWithLimit(ctx, "rooms:idx", 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"r1", "r4", "r3", "r2b", "r2a"}, got)

	// Zero or negative limit returns empty.
	for _, lim := range []int64{0, -1} {
		got, err = store.ZRevRangeWithLimit(ctx, "rooms:idx", lim)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

func TestMemoryStore_ZAcquireWithLimit(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	// Limit = 2 active rooms.
	ok, err := store.ZAcquireWithLimit(ctx, "vc:active", "room1", 100, 200, 2)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = store.ZAcquireWithLimit(ctx, "vc:active", "room2", 100, 150, 2)
	require.NoError(t, err)
	assert.True(t, ok)

	// Refreshing an existing room succeeds even at limit.
	ok, err = store.ZAcquireWithLimit(ctx, "vc:active", "room1", 110, 250, 2)
	require.NoError(t, err)
	assert.True(t, ok)

	// New third room is rejected while both are live.
	ok, err = store.ZAcquireWithLimit(ctx, "vc:active", "room3", 120, 260, 2)
	require.NoError(t, err)
	assert.False(t, ok)

	// After room2 expires (score 150 <= nowUnix 150), room3 is admitted.
	ok, err = store.ZAcquireWithLimit(ctx, "vc:active", "room3", 150, 300, 2)
	require.NoError(t, err)
	assert.True(t, ok)

	// Removing room1 frees capacity immediately.
	require.NoError(t, store.ZRem(ctx, "vc:active", "room1"))
	ok, err = store.ZAcquireWithLimit(ctx, "vc:active", "room4", 160, 310, 2)
	require.NoError(t, err)
	assert.True(t, ok)

	// ZTouch returns true for live members, false for missing or expired members.
	touched, err := store.ZTouch(ctx, "vc:active", "room4", 200, 400)
	require.NoError(t, err)
	assert.True(t, touched)

	touched, err = store.ZTouch(ctx, "vc:active", "missing", 200, 400)
	require.NoError(t, err)
	assert.False(t, touched)

	touched, err = store.ZTouch(ctx, "vc:active", "room4", 400, 500)
	require.NoError(t, err)
	assert.False(t, touched)
}

func TestMemoryStore_PubSub(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	defer store.Close()

	// Validation errors.
	_, _, err := store.Subscribe(ctx)
	assert.Error(t, err)
	_, _, err = store.Subscribe(ctx, "")
	assert.Error(t, err)
	assert.Error(t, store.Publish(ctx, "", "payload"))

	// Duplicate channel names are deduplicated so subscriber receives each publish once.
	ch1, unsub1, err := store.Subscribe(ctx, "room:1", "room:1", "user:1")
	require.NoError(t, err)
	defer unsub1()

	ch2, unsub2, err := store.Subscribe(ctx, "room:1")
	require.NoError(t, err)
	defer unsub2()

	require.NoError(t, store.Publish(ctx, "room:1", `{"type":"update"}`))
	require.NoError(t, store.Publish(ctx, "user:1", `{"type":"invite"}`))
	require.NoError(t, store.Publish(ctx, "other", `{"type":"ignored"}`))

	m1 := <-ch1
	assert.Equal(t, PubSubMessage{Channel: "room:1", Payload: `{"type":"update"}`}, m1)
	m1b := <-ch1
	assert.Equal(t, PubSubMessage{Channel: "user:1", Payload: `{"type":"invite"}`}, m1b)

	m2 := <-ch2
	assert.Equal(t, PubSubMessage{Channel: "room:1", Payload: `{"type":"update"}`}, m2)

	// Unsubscribing closes the channel and is idempotent.
	unsub2()
	unsub2()
	_, ok := <-ch2
	assert.False(t, ok)

	// Context cancellation automatically closes the subscriber channel.
	subCtx, cancel := context.WithCancel(ctx)
	ch3, unsub3, err := store.Subscribe(subCtx, "room:1")
	require.NoError(t, err)
	cancel()
	select {
	case _, ok := <-ch3:
		assert.False(t, ok)
	case <-time.After(time.Second):
		t.Fatal("expected channel to close after context cancel")
	}
	unsub3()

	// Concurrent publish + unsubscribe must remain race-free.
	var wg sync.WaitGroup
	for i := range 8 {
		subCh, unsub, subErr := store.Subscribe(ctx, "stress")
		require.NoError(t, subErr)
		wg.Add(1)
		go func(idx int, c <-chan PubSubMessage, u func()) {
			defer wg.Done()
			for j := range 20 {
				_ = store.Publish(ctx, "stress", fmt.Sprintf("%d-%d", idx, j))
				select {
				case <-c:
				default:
				}
			}
			u()
		}(i, subCh, unsub)
	}
	wg.Wait()

	// Store.Close() closes remaining active subscriptions and rejects new ones.
	store.Close()
	_, ok = <-ch1
	assert.False(t, ok)
	_, _, err = store.Subscribe(ctx, "room:1")
	assert.Error(t, err)
	assert.Error(t, store.Publish(ctx, "room:1", "after-close"))
}
