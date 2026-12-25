package sidebar

import (
	"fmt"
	"sync"
	"time"
)

// DefaultPendingInviteTTL is the lifetime of an unanswered invite or join request.
const DefaultPendingInviteTTL = 5 * time.Minute

// PendingInviteKind identifies whether an entry is an incoming game invite or a host join request.
type PendingInviteKind int

const (
	PendingKindInvite PendingInviteKind = iota
	PendingKindJoinRequest
)

// PendingEntry stores a pending invite or join request along with its owned payload.
type PendingEntry[T any] struct {
	ID         string
	Kind       PendingInviteKind
	MessageID  uint64
	SenderID   uint64
	SenderName string
	PartyID    string
	Payload    T
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// PendingEntrySnapshot is a read-only metadata copy without the owned payload.
type PendingEntrySnapshot struct {
	ID         string
	Kind       PendingInviteKind
	MessageID  uint64
	SenderID   uint64
	SenderName string
	PartyID    string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// PendingStore manages TTL-bounded pending invites/join requests and guarantees
// dropFn is called outside the mutex whenever an entry is discarded, replaced,
// expired, cleared, or closed. Take transfers ownership to the caller.
type PendingStore[T any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	now     func() time.Time
	drop    func(T)
	closed  bool
	nextSeq uint64
	entries []PendingEntry[T]
}

// NewPendingStore creates a new PendingStore.
func NewPendingStore[T any](ttl time.Duration, nowFn func() time.Time, dropFn func(T)) *PendingStore[T] {
	if ttl <= 0 {
		ttl = DefaultPendingInviteTTL
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PendingStore[T]{
		ttl:  ttl,
		now:  nowFn,
		drop: dropFn,
	}
}

func (s *PendingStore[T]) dropAll(items []T) {
	if s.drop == nil || len(items) == 0 {
		return
	}
	for _, item := range items {
		s.drop(item)
	}
}

func (s *PendingStore[T]) dropOne(item T) {
	if s.drop != nil {
		s.drop(item)
	}
}

func (s *PendingStore[T]) pruneLocked(now time.Time) []T {
	if len(s.entries) == 0 {
		return nil
	}
	var dropped []T
	kept := s.entries[:0]
	for _, e := range s.entries {
		if !now.Before(e.ExpiresAt) {
			dropped = append(dropped, e.Payload)
			continue
		}
		kept = append(kept, e)
	}
	// Clear trailing references so GC/finalizers can release them promptly.
	for i := len(kept); i < len(s.entries); i++ {
		var zero PendingEntry[T]
		s.entries[i] = zero
	}
	s.entries = kept
	return dropped
}

// Add inserts an entry at the front (newest first). It returns false and invokes
// dropFn if the store is closed or if an active entry with the same (Kind, MessageID)
// already exists. For PendingKindJoinRequest from the same non-zero SenderID, the
// older entry is replaced and dropped.
func (s *PendingStore[T]) Add(entry PendingEntry[T]) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.dropOne(entry.Payload)
		return false
	}

	now := s.now()
	dropped := s.pruneLocked(now)

	if entry.MessageID != 0 {
		for _, existing := range s.entries {
			if existing.Kind == entry.Kind && existing.MessageID == entry.MessageID {
				s.mu.Unlock()
				s.dropAll(dropped)
				s.dropOne(entry.Payload)
				return false
			}
		}
	}

	if entry.Kind == PendingKindJoinRequest && entry.SenderID != 0 {
		kept := s.entries[:0]
		for _, existing := range s.entries {
			if existing.Kind == PendingKindJoinRequest && existing.SenderID == entry.SenderID {
				dropped = append(dropped, existing.Payload)
				continue
			}
			kept = append(kept, existing)
		}
		for i := len(kept); i < len(s.entries); i++ {
			var zero PendingEntry[T]
			s.entries[i] = zero
		}
		s.entries = kept
	}

	s.nextSeq++
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("pending-%d", s.nextSeq)
	}
	entry.CreatedAt = now
	entry.ExpiresAt = now.Add(s.ttl)

	updated := make([]PendingEntry[T], 0, len(s.entries)+1)
	updated = append(updated, entry)
	updated = append(updated, s.entries...)
	s.entries = updated
	s.mu.Unlock()

	s.dropAll(dropped)
	return true
}

// Take removes the entry with the given ID and transfers payload ownership to the caller.
// If the entry is missing or already expired, it returns ok=false (dropping any expired payload).
func (s *PendingStore[T]) Take(id string) (PendingEntry[T], bool) {
	var zero PendingEntry[T]
	if id == "" {
		return zero, false
	}

	s.mu.Lock()
	now := s.now()
	dropped := s.pruneLocked(now)
	idx := -1
	for i, e := range s.entries {
		if e.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		s.dropAll(dropped)
		return zero, false
	}
	entry := s.entries[idx]
	s.entries = append(s.entries[:idx], s.entries[idx+1:]...)
	s.mu.Unlock()

	s.dropAll(dropped)
	return entry, true
}

// Dismiss removes the entry with the given ID and drops its payload.
func (s *PendingStore[T]) Dismiss(id string) bool {
	if id == "" {
		return false
	}

	s.mu.Lock()
	now := s.now()
	dropped := s.pruneLocked(now)
	idx := -1
	for i, e := range s.entries {
		if e.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		s.dropAll(dropped)
		return false
	}
	dropped = append(dropped, s.entries[idx].Payload)
	s.entries = append(s.entries[:idx], s.entries[idx+1:]...)
	s.mu.Unlock()

	s.dropAll(dropped)
	return true
}

// PruneExpired removes and drops all expired entries, returning the count removed.
func (s *PendingStore[T]) PruneExpired() int {
	s.mu.Lock()
	dropped := s.pruneLocked(s.now())
	s.mu.Unlock()

	s.dropAll(dropped)
	return len(dropped)
}

// ClearByKind removes and drops all entries of the specified kind.
func (s *PendingStore[T]) ClearByKind(kind PendingInviteKind) int {
	s.mu.Lock()
	var dropped []T
	kept := s.entries[:0]
	for _, e := range s.entries {
		if e.Kind == kind {
			dropped = append(dropped, e.Payload)
			continue
		}
		kept = append(kept, e)
	}
	for i := len(kept); i < len(s.entries); i++ {
		var zero PendingEntry[T]
		s.entries[i] = zero
	}
	s.entries = kept
	s.mu.Unlock()

	s.dropAll(dropped)
	return len(dropped)
}

// ClearAll removes and drops all entries.
func (s *PendingStore[T]) ClearAll() int {
	s.mu.Lock()
	if len(s.entries) == 0 {
		s.mu.Unlock()
		return 0
	}
	dropped := make([]T, 0, len(s.entries))
	for _, e := range s.entries {
		dropped = append(dropped, e.Payload)
	}
	s.entries = nil
	s.mu.Unlock()

	s.dropAll(dropped)
	return len(dropped)
}

// Snapshot prunes expired entries and returns metadata in newest-first order.
func (s *PendingStore[T]) Snapshot() []PendingEntrySnapshot {
	s.mu.Lock()
	dropped := s.pruneLocked(s.now())
	out := make([]PendingEntrySnapshot, len(s.entries))
	for i, e := range s.entries {
		out[i] = PendingEntrySnapshot{
			ID:         e.ID,
			Kind:       e.Kind,
			MessageID:  e.MessageID,
			SenderID:   e.SenderID,
			SenderName: e.SenderName,
			PartyID:    e.PartyID,
			CreatedAt:  e.CreatedAt,
			ExpiresAt:  e.ExpiresAt,
		}
	}
	s.mu.Unlock()

	s.dropAll(dropped)
	return out
}

// Close idempotently marks the store closed and drops all remaining entries.
func (s *PendingStore[T]) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	var dropped []T
	if len(s.entries) > 0 {
		dropped = make([]T, 0, len(s.entries))
		for _, e := range s.entries {
			dropped = append(dropped, e.Payload)
		}
		s.entries = nil
	}
	s.mu.Unlock()

	s.dropAll(dropped)
}
