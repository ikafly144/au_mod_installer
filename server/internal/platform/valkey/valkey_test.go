package valkey

import (
	"context"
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
