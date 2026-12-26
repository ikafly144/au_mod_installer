package invites

import (
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultTTL is the lifetime of an unanswered invite or join request.
	DefaultTTL = 5 * time.Minute
	// DefaultInviteMsgDedupTTL is how long handled invite message IDs are deduplicated.
	DefaultInviteMsgDedupTTL = 60 * time.Second
)

// Kind identifies whether a pending entry is an incoming room invite or a host join request.
type Kind int

const (
	KindInvite Kind = iota
	KindJoinRequest
)

// Payload represents an opaque native invite handle that must be dropped once no longer needed.
type Payload interface {
	Drop()
}

// Transport executes accept operations on opaque invite payloads.
type Transport interface {
	AcceptInvite(payload Payload, cb func(secret string, err error))
	AcceptJoinRequest(payload Payload, cb func(err error))
}

// JoinRequestRejector is optionally implemented by Transport to send an explicit
// decline signal to the sender when a join request is dismissed.
type JoinRequestRejector interface {
	RejectJoinRequest(payload Payload, cb func(err error))
}

// IncomingInvite carries metadata and an owned payload to be enqueued.
type IncomingInvite struct {
	ID              string
	Kind            Kind
	Source          string
	MessageID       uint64
	SenderID        uint64
	SenderAccountID string
	SenderName      string
	PartyID         string
	RoomID          string
	Payload         Payload
}

// PendingInvite is a read-only metadata snapshot without the owned payload.
type PendingInvite struct {
	ID              string
	Kind            Kind
	Source          string
	MessageID       uint64
	SenderID        uint64
	SenderAccountID string
	SenderName      string
	PartyID         string
	RoomID          string
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

type storedEntry struct {
	PendingInvite
	payload Payload
}

// Manager manages TTL-bounded pending invites/join requests with strict payload
// drop guarantees outside the mutex and change subscriptions for UI layers.
type Manager struct {
	mu          sync.Mutex
	ttl         time.Duration
	now         func() time.Time
	transport   Transport
	closed      bool
	nextSeq     uint64
	entries     []storedEntry
	handledMsgs map[uint64]time.Time
	nextSubID   int
	subscribers map[int]func([]PendingInvite)
}

// NewManager creates a new invite Manager.
func NewManager(transport Transport, ttl time.Duration, nowFn func() time.Time) *Manager {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Manager{
		ttl:         ttl,
		now:         nowFn,
		transport:   transport,
		handledMsgs: make(map[uint64]time.Time),
		subscribers: make(map[int]func([]PendingInvite)),
	}
}

func dropAll(items []Payload) {
	for _, p := range items {
		if p != nil {
			p.Drop()
		}
	}
}

func dropOne(p Payload) {
	if p != nil {
		p.Drop()
	}
}

func (m *Manager) snapshotLocked() []PendingInvite {
	out := make([]PendingInvite, len(m.entries))
	for i, e := range m.entries {
		out[i] = e.PendingInvite
	}
	return out
}

func (m *Manager) subscribersLocked() []func([]PendingInvite) {
	if len(m.subscribers) == 0 {
		return nil
	}
	subs := make([]func([]PendingInvite), 0, len(m.subscribers))
	for _, fn := range m.subscribers {
		if fn != nil {
			subs = append(subs, fn)
		}
	}
	return subs
}

func notifySubscribers(subs []func([]PendingInvite), snap []PendingInvite) {
	for _, fn := range subs {
		cp := make([]PendingInvite, len(snap))
		copy(cp, snap)
		fn(cp)
	}
}

func (m *Manager) pruneLocked(now time.Time) []Payload {
	if len(m.entries) == 0 {
		return nil
	}
	var dropped []Payload
	kept := m.entries[:0]
	for _, e := range m.entries {
		if !now.Before(e.ExpiresAt) {
			dropped = append(dropped, e.payload)
			continue
		}
		kept = append(kept, e)
	}
	for i := len(kept); i < len(m.entries); i++ {
		m.entries[i] = storedEntry{}
	}
	m.entries = kept
	return dropped
}

// Subscribe registers fn to receive a snapshot whenever pending invites change.
// fn is never invoked while holding the internal mutex.
func (m *Manager) Subscribe(fn func([]PendingInvite)) int {
	if m == nil || fn == nil {
		return 0
	}
	m.mu.Lock()
	m.nextSubID++
	id := m.nextSubID
	m.subscribers[id] = fn
	m.mu.Unlock()
	return id
}

// Unsubscribe removes a previously registered subscriber.
func (m *Manager) Unsubscribe(id int) {
	if m == nil || id == 0 {
		return
	}
	m.mu.Lock()
	delete(m.subscribers, id)
	m.mu.Unlock()
}

// MarkInviteMessageHandled records msgID and reports true if it was already handled
// within DefaultInviteMsgDedupTTL. A zero msgID is never deduplicated.
func (m *Manager) MarkInviteMessageHandled(msgID uint64) bool {
	if m == nil || msgID == 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.handledMsgs == nil {
		m.handledMsgs = make(map[uint64]time.Time)
	}
	for id, t := range m.handledMsgs {
		if now.Sub(t) > DefaultInviteMsgDedupTTL {
			delete(m.handledMsgs, id)
		}
	}
	if t, ok := m.handledMsgs[msgID]; ok && now.Sub(t) <= DefaultInviteMsgDedupTTL {
		return true
	}
	m.handledMsgs[msgID] = now
	return false
}

// Enqueue inserts an incoming invite at the front (newest first).
// It returns false and drops the payload if the manager is closed or if an active
// entry with the same (Kind, MessageID) already exists.
// For KindJoinRequest from the same non-zero SenderID, the older entry is replaced and dropped.
func (m *Manager) Enqueue(in IncomingInvite) bool {
	if m == nil {
		dropOne(in.Payload)
		return false
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		dropOne(in.Payload)
		return false
	}

	now := m.now()
	dropped := m.pruneLocked(now)

	if in.MessageID != 0 {
		for _, existing := range m.entries {
			if existing.Kind == in.Kind && existing.MessageID == in.MessageID {
				changed := len(dropped) > 0
				var snap []PendingInvite
				var subs []func([]PendingInvite)
				if changed {
					snap = m.snapshotLocked()
					subs = m.subscribersLocked()
				}
				m.mu.Unlock()
				dropAll(dropped)
				dropOne(in.Payload)
				if changed {
					notifySubscribers(subs, snap)
				}
				return false
			}
		}
	}

	if in.Kind == KindJoinRequest && (in.SenderID != 0 || in.SenderAccountID != "") {
		kept := m.entries[:0]
		for _, existing := range m.entries {
			sameDiscord := in.SenderID != 0 && existing.SenderID == in.SenderID
			sameNative := in.SenderAccountID != "" && existing.SenderAccountID == in.SenderAccountID
			if existing.Kind == KindJoinRequest && (sameDiscord || sameNative) {
				dropped = append(dropped, existing.payload)
				continue
			}
			kept = append(kept, existing)
		}
		for i := len(kept); i < len(m.entries); i++ {
			m.entries[i] = storedEntry{}
		}
		m.entries = kept
	}

	m.nextSeq++
	id := in.ID
	if id == "" {
		id = fmt.Sprintf("pending-%d", m.nextSeq)
	}
	entry := storedEntry{
		PendingInvite: PendingInvite{
			ID:              id,
			Kind:            in.Kind,
			Source:          in.Source,
			MessageID:       in.MessageID,
			SenderID:        in.SenderID,
			SenderAccountID: in.SenderAccountID,
			SenderName:      in.SenderName,
			PartyID:         in.PartyID,
			RoomID:          in.RoomID,
			CreatedAt:       now,
			ExpiresAt:       now.Add(m.ttl),
		},
		payload: in.Payload,
	}

	updated := make([]storedEntry, 0, len(m.entries)+1)
	updated = append(updated, entry)
	updated = append(updated, m.entries...)
	m.entries = updated
	snap := m.snapshotLocked()
	subs := m.subscribersLocked()
	m.mu.Unlock()

	dropAll(dropped)
	notifySubscribers(subs, snap)
	return true
}

func (m *Manager) take(id string) (storedEntry, bool) {
	if m == nil || id == "" {
		return storedEntry{}, false
	}
	m.mu.Lock()
	now := m.now()
	dropped := m.pruneLocked(now)
	idx := -1
	for i, e := range m.entries {
		if e.ID == id {
			idx = i
			break
		}
	}
	var (
		entry   storedEntry
		ok      bool
		changed = len(dropped) > 0
		snap    []PendingInvite
		subs    []func([]PendingInvite)
	)
	if idx >= 0 {
		entry = m.entries[idx]
		last := len(m.entries) - 1
		copy(m.entries[idx:], m.entries[idx+1:])
		m.entries[last] = storedEntry{}
		m.entries = m.entries[:last]
		ok = true
		changed = true
	}
	if changed {
		snap = m.snapshotLocked()
		subs = m.subscribersLocked()
	}
	m.mu.Unlock()

	dropAll(dropped)
	if changed {
		notifySubscribers(subs, snap)
	}
	return entry, ok
}

// AcceptInvite removes the invite with id, delegates acceptance to the transport,
// and guarantees the underlying payload is dropped.
func (m *Manager) AcceptInvite(id string, onResult func(secret string, err error)) bool {
	entry, ok := m.take(id)
	if !ok {
		return false
	}
	payload := entry.payload
	if m.transport == nil || payload == nil {
		dropOne(payload)
		return true
	}
	m.transport.AcceptInvite(payload, func(secret string, err error) {
		defer dropOne(payload)
		if onResult != nil {
			onResult(secret, err)
		}
	})
	return true
}

// AcceptJoinRequest removes the join request with id, delegates approval to the
// transport, and guarantees the underlying payload is dropped.
func (m *Manager) AcceptJoinRequest(id string, onDone func(err error)) bool {
	entry, ok := m.take(id)
	if !ok {
		return false
	}
	payload := entry.payload
	if m.transport == nil || payload == nil {
		dropOne(payload)
		return true
	}
	m.transport.AcceptJoinRequest(payload, func(err error) {
		defer dropOne(payload)
		if onDone != nil {
			onDone(err)
		}
	})
	return true
}

// RejectJoinRequest removes the join request with id, delegates rejection to the
// transport if it implements JoinRequestRejector, and guarantees the payload is dropped.
func (m *Manager) RejectJoinRequest(id string, onDone func(err error)) bool {
	entry, ok := m.take(id)
	if !ok {
		return false
	}
	payload := entry.payload
	if rejector, ok := m.transport.(JoinRequestRejector); ok && payload != nil {
		rejector.RejectJoinRequest(payload, func(err error) {
			defer dropOne(payload)
			if onDone != nil {
				onDone(err)
			}
		})
		return true
	}
	dropOne(payload)
	if onDone != nil {
		onDone(nil)
	}
	return true
}

// Dismiss removes the entry with id and drops its payload.
func (m *Manager) Dismiss(id string) bool {
	entry, ok := m.take(id)
	if !ok {
		return false
	}
	dropOne(entry.payload)
	return true
}

// ClearJoinRequests removes and drops all unanswered join requests.
func (m *Manager) ClearJoinRequests() int {
	return m.clearByKind(KindJoinRequest)
}

func (m *Manager) clearByKind(kind Kind) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	dropped := m.pruneLocked(m.now())
	expiredCount := len(dropped)
	kept := m.entries[:0]
	var removed int
	for _, e := range m.entries {
		if e.Kind == kind {
			dropped = append(dropped, e.payload)
			removed++
			continue
		}
		kept = append(kept, e)
	}
	for i := len(kept); i < len(m.entries); i++ {
		m.entries[i] = storedEntry{}
	}
	m.entries = kept
	changed := removed > 0 || expiredCount > 0
	var snap []PendingInvite
	var subs []func([]PendingInvite)
	if changed {
		snap = m.snapshotLocked()
		subs = m.subscribersLocked()
	}
	m.mu.Unlock()

	dropAll(dropped)
	if changed {
		notifySubscribers(subs, snap)
	}
	return removed
}

// ClearAll removes and drops all pending invites and join requests.
func (m *Manager) ClearAll() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	if len(m.entries) == 0 {
		m.mu.Unlock()
		return 0
	}
	dropped := make([]Payload, 0, len(m.entries))
	for _, e := range m.entries {
		dropped = append(dropped, e.payload)
	}
	n := len(m.entries)
	m.entries = nil
	subs := m.subscribersLocked()
	m.mu.Unlock()

	dropAll(dropped)
	notifySubscribers(subs, nil)
	return n
}

// PruneExpired drops any entries whose TTL has elapsed and returns how many were pruned.
func (m *Manager) PruneExpired() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	dropped := m.pruneLocked(m.now())
	var snap []PendingInvite
	var subs []func([]PendingInvite)
	if len(dropped) > 0 {
		snap = m.snapshotLocked()
		subs = m.subscribersLocked()
	}
	m.mu.Unlock()

	dropAll(dropped)
	if len(dropped) > 0 {
		notifySubscribers(subs, snap)
	}
	return len(dropped)
}

// Snapshot returns active pending invite metadata (pruning any expired entries first).
func (m *Manager) Snapshot() []PendingInvite {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	dropped := m.pruneLocked(m.now())
	snap := m.snapshotLocked()
	var subs []func([]PendingInvite)
	if len(dropped) > 0 {
		subs = m.subscribersLocked()
	}
	m.mu.Unlock()

	dropAll(dropped)
	if len(dropped) > 0 {
		notifySubscribers(subs, snap)
	}
	return snap
}

// Close marks the manager closed and drops all pending payloads outside the mutex.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	dropped := make([]Payload, 0, len(m.entries))
	for _, e := range m.entries {
		dropped = append(dropped, e.payload)
	}
	m.entries = nil
	subs := m.subscribersLocked()
	m.mu.Unlock()

	dropAll(dropped)
	notifySubscribers(subs, nil)
}
