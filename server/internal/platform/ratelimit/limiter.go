package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

// Limiter enforces fixed-window counters backed by a valkey.Store.
type Limiter struct {
	store valkey.Store
}

// New creates a Limiter using the provided Valkey store.
func New(store valkey.Store) *Limiter {
	return &Limiter{store: store}
}

// Allow increments the counter for (namespace, key) within window and returns true
// when the updated count is within limit.
func (l *Limiter) Allow(ctx context.Context, namespace, key string, limit int64, window time.Duration) (bool, error) {
	if l == nil || l.store == nil || limit <= 0 {
		return true, nil
	}
	fullKey := fmt.Sprintf("rl:%s:%s", namespace, key)
	count, err := l.store.IncrWithWindow(ctx, fullKey, window)
	if err != nil {
		return false, err
	}
	return count <= limit, nil
}
