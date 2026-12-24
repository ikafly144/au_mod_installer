package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func TestLimiter_AllowAndReset(t *testing.T) {
	ctx := context.Background()
	store := valkey.NewMemoryStore()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })

	lim := New(store)
	for range 3 {
		allowed, err := lim.Allow(ctx, "auth_anon", "203.0.113.1", 3, time.Minute)
		require.NoError(t, err)
		assert.True(t, allowed)
	}
	allowed, err := lim.Allow(ctx, "auth_anon", "203.0.113.1", 3, time.Minute)
	require.NoError(t, err)
	assert.False(t, allowed)

	// Distinct IP is unaffected.
	allowed, err = lim.Allow(ctx, "auth_anon", "203.0.113.2", 3, time.Minute)
	require.NoError(t, err)
	assert.True(t, allowed)

	// Window expiration resets counter.
	now = now.Add(time.Minute)
	allowed, err = lim.Allow(ctx, "auth_anon", "203.0.113.1", 3, time.Minute)
	require.NoError(t, err)
	assert.True(t, allowed)
}
