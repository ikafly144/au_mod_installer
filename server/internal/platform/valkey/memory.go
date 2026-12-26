package valkey

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
)

type memoryEntry struct {
	value     string
	expiresAt time.Time
}

type memorySubscriber struct {
	ch       chan PubSubMessage
	channels []string
	closed   bool
}

type scoredMember struct {
	member string
	score  int64
}

// MemoryStore is an in-process Store implementation for unit tests and local
// development when VALKEY_URL is not configured.
type MemoryStore struct {
	mu     sync.Mutex
	closed bool
	now    func() time.Time
	kv     map[string]memoryEntry
	zsets  map[string]map[string]int64
	subs   map[string]map[*memorySubscriber]struct{}
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore creates a new in-memory Valkey Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		now:   time.Now,
		kv:    make(map[string]memoryEntry),
		zsets: make(map[string]map[string]int64),
		subs:  make(map[string]map[*memorySubscriber]struct{}),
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

func (m *MemoryStore) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	for _, chSubs := range m.subs {
		for sub := range chSubs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
	}
	clear(m.subs)
}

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

func (m *MemoryStore) MGet(_ context.Context, keys ...string) (map[string]string, error) {
	res := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return res, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for _, key := range keys {
		entry, ok := m.kv[key]
		if !ok {
			continue
		}
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			delete(m.kv, key)
			continue
		}
		res[key] = entry.value
	}
	return res, nil
}

func (m *MemoryStore) Set(_ context.Context, key string, value string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var exp time.Time
	if ttl > 0 {
		exp = m.now().Add(max(ttl, time.Millisecond))
	}
	m.kv[key] = memoryEntry{value: value, expiresAt: exp}
	return nil
}

func (m *MemoryStore) SetNX(_ context.Context, key string, value string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if entry, ok := m.kv[key]; ok {
		if entry.expiresAt.IsZero() || now.Before(entry.expiresAt) {
			return false, nil
		}
		delete(m.kv, key)
	}
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(max(ttl, time.Millisecond))
	}
	m.kv[key] = memoryEntry{value: value, expiresAt: exp}
	return true, nil
}

func (m *MemoryStore) Expire(_ context.Context, key string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.kv[key]
	if !ok {
		return false, nil
	}
	now := m.now()
	if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
		delete(m.kv, key)
		return false, nil
	}
	entry.expiresAt = now.Add(max(ttl, time.Millisecond))
	m.kv[key] = entry
	return true, nil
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

func (m *MemoryStore) ZAdd(_ context.Context, key string, member string, score int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	z := m.zsets[key]
	if z == nil {
		z = make(map[string]int64)
		m.zsets[key] = z
	}
	z[member] = score
	return nil
}

func (m *MemoryStore) ZRangeByScore(_ context.Context, key string, minScore, maxScore int64) ([]string, error) {
	if minScore > maxScore {
		return []string{}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	z := m.zsets[key]
	if len(z) == 0 {
		return []string{}, nil
	}
	matched := make([]scoredMember, 0, len(z))
	for member, score := range z {
		if score >= minScore && score <= maxScore {
			matched = append(matched, scoredMember{member: member, score: score})
		}
	}
	slices.SortFunc(matched, func(a, b scoredMember) int {
		return cmp.Or(cmp.Compare(a.score, b.score), cmp.Compare(a.member, b.member))
	})
	res := make([]string, len(matched))
	for i, item := range matched {
		res[i] = item.member
	}
	return res, nil
}

func (m *MemoryStore) ZRevRangeWithLimit(_ context.Context, key string, limit int64) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	z := m.zsets[key]
	if len(z) == 0 {
		return []string{}, nil
	}
	items := make([]scoredMember, 0, len(z))
	for member, score := range z {
		items = append(items, scoredMember{member: member, score: score})
	}
	slices.SortFunc(items, func(a, b scoredMember) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.member, a.member))
	})
	n := int(min(int64(len(items)), limit))
	res := make([]string, n)
	for i := range n {
		res[i] = items[i].member
	}
	return res, nil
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

func (m *MemoryStore) Publish(ctx context.Context, channel string, payload string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if channel == "" {
		return fmt.Errorf("channel name must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("valkey store is closed")
	}
	msg := PubSubMessage{Channel: channel, Payload: payload}
	for sub := range m.subs[channel] {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- msg:
		default:
		}
	}
	return nil
}

func (m *MemoryStore) Subscribe(ctx context.Context, channels ...string) (<-chan PubSubMessage, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	unique, err := normalizeChannels(channels)
	if err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, nil, fmt.Errorf("valkey store is closed")
	}
	sub := &memorySubscriber{
		ch:       make(chan PubSubMessage, pubSubChannelBuffer),
		channels: unique,
	}
	for _, ch := range unique {
		set := m.subs[ch]
		if set == nil {
			set = make(map[*memorySubscriber]struct{})
			m.subs[ch] = set
		}
		set[sub] = struct{}{}
	}
	m.mu.Unlock()

	stopAfter := context.AfterFunc(ctx, func() {
		m.removeSubscriber(sub)
	})
	unsubscribe := func() {
		stopAfter()
		m.removeSubscriber(sub)
	}
	return sub.ch, unsubscribe, nil
}

func (m *MemoryStore) removeSubscriber(sub *memorySubscriber) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sub.closed {
		return
	}
	sub.closed = true
	for _, ch := range sub.channels {
		if set := m.subs[ch]; set != nil {
			delete(set, sub)
			if len(set) == 0 {
				delete(m.subs, ch)
			}
		}
	}
	close(sub.ch)
}
