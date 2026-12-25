package valkey

import (
	"context"
	"strconv"
	"sync"
	"time"
)

type memoryEntry struct {
	value     string
	expiresAt time.Time
}

// MemoryStore is an in-process Store implementation for unit tests and local
// development when VALKEY_URL is not configured.
type MemoryStore struct {
	mu    sync.Mutex
	now   func() time.Time
	kv    map[string]memoryEntry
	zsets map[string]map[string]int64
}

// NewMemoryStore creates a new in-memory Valkey Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		now:   time.Now,
		kv:    make(map[string]memoryEntry),
		zsets: make(map[string]map[string]int64),
	}
}

// SetClock overrides the clock used for TTL checks (useful in tests).
func (m *MemoryStore) SetClock(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.now = time.Now
		return
	}
	m.now = fn
}

func (m *MemoryStore) Ping(context.Context) error { return nil }
func (m *MemoryStore) Close()                     {}

func (m *MemoryStore) Get(_ context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.kv[key]
	if !ok {
		return "", false, nil
	}
	if !entry.expiresAt.IsZero() && !m.now().Before(entry.expiresAt) {
		delete(m.kv, key)
		return "", false, nil
	}
	return entry.value, true, nil
}

func (m *MemoryStore) Set(_ context.Context, key string, value string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var exp time.Time
	if ttl > 0 {
		exp = m.now().Add(ttl)
	}
	m.kv[key] = memoryEntry{value: value, expiresAt: exp}
	return nil
}

func (m *MemoryStore) Del(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.kv, k)
		delete(m.zsets, k)
	}
	return nil
}

func (m *MemoryStore) IncrWithWindow(_ context.Context, key string, window time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	entry, ok := m.kv[key]
	if !ok || (!entry.expiresAt.IsZero() && !now.Before(entry.expiresAt)) {
		effWindow := max(window, time.Millisecond)
		m.kv[key] = memoryEntry{value: "1", expiresAt: now.Add(effWindow)}
		return 1, nil
	}
	n, err := strconv.ParseInt(entry.value, 10, 64)
	if err != nil {
		return 0, err
	}
	n++
	entry.value = strconv.FormatInt(n, 10)
	m.kv[key] = entry
	return n, nil
}

func (m *MemoryStore) ZAcquireWithLimit(_ context.Context, key string, member string, nowUnix, expireUnix int64, maxMembers int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	z := m.zsets[key]
	if z == nil {
		z = make(map[string]int64)
		m.zsets[key] = z
	}
	for existingMember, score := range z {
		if score <= nowUnix {
			delete(z, existingMember)
		}
	}
	if _, exists := z[member]; exists {
		z[member] = expireUnix
		return true, nil
	}
	if int64(len(z)) >= maxMembers {
		return false, nil
	}
	z[member] = expireUnix
	return true, nil
}

func (m *MemoryStore) ZTouch(_ context.Context, key string, member string, nowUnix, expireUnix int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	z := m.zsets[key]
	if z == nil {
		return false, nil
	}
	score, exists := z[member]
	if !exists {
		return false, nil
	}
	if score <= nowUnix {
		delete(z, member)
		return false, nil
	}
	z[member] = expireUnix
	return true, nil
}

func (m *MemoryStore) ZRem(_ context.Context, key string, members ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if z := m.zsets[key]; z != nil {
		for _, member := range members {
			delete(z, member)
		}
	}
	return nil
}
