package roomlegacy

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

// RoomVoicePolicy enforces feature flags and global active VC room capacity.
type RoomVoicePolicy interface {
	CheckHostEnable(ctx context.Context, accountID, clientVersion string) (allowed bool, maxActiveRooms int64, err error)
	CheckGuestJoin(ctx context.Context, accountID, clientVersion string) (allowed bool, err error)
	GlobalMaxActiveVCRooms(ctx context.Context) (int64, error)
	AcquireActiveVCRoom(ctx context.Context, roomKey string, maxRooms int64) (acquired bool, err error)
	TouchActiveVCRoom(ctx context.Context, roomKey string) (touched bool, err error)
	ReleaseActiveVCRoom(ctx context.Context, roomKey string) error
}

const (
	roomVoiceSessionTTL               = 90 * time.Second
	roomVoiceSSEDisconnectGrace       = 5 * time.Second
	RoomVoiceSSEKeepaliveInterval     = 15 * time.Second
	roomVoiceReapInterval             = 2 * time.Second
	roomVoiceMaxRooms                 = 1000
	roomVoiceMaxSessionsPerRoom       = 32
	roomVoiceMaxSessionsPerIPRoom     = 8
	roomVoiceRateWindow               = 10 * time.Minute
	roomVoiceMaxJoinsPerWindow        = 60
	roomVoiceMaxStateWritesPerWindow  = 60
	roomVoiceMaxHeartbeatsPerWindow   = 320
	roomVoiceMaxRejectedAuthPerWindow = 60
	roomVoiceSubscriptionBufferCap    = 4
)

var (
	ErrRoomVoiceInvalidKey        = errors.New("invalid room key")
	ErrRoomVoiceInvalidInput      = errors.New("invalid room voice input")
	ErrRoomVoiceInvalidSession    = errors.New("invalid room voice session")
	ErrRoomVoiceNotHost           = errors.New("caller is not authorized room host")
	ErrRoomVoiceDuplicateClient   = errors.New("client_id is already registered in room")
	ErrRoomVoiceRoomFull          = errors.New("room voice session limit reached")
	ErrRoomVoiceRateLimited       = errors.New("room voice rate limited")
	ErrRoomVoiceCapacity          = errors.New("room voice server capacity reached")
	ErrRoomVoiceAuthRequired      = errors.New("account authentication required")
	ErrRoomVoiceFeatureNotEnabled = errors.New("feature not enabled")
	ErrRoomVoiceVCCapacityReached = errors.New("active vc room capacity reached")
)

type roomVoiceSub struct {
	id       uint64
	ch       chan restcommon.RoomVoiceEvent
	done     chan struct{}
	doneOnce sync.Once
}

func (s *roomVoiceSub) close() {
	if s == nil {
		return
	}
	s.doneOnce.Do(func() {
		close(s.done)
	})
}

type roomVoiceSession struct {
	Token             string
	JoinNonce         string
	AccountID         string
	ClientID          int
	HostClientID      int
	IP                string
	JoinedAt          time.Time
	ExpiresAt         time.Time
	SSEDisconnectedAt time.Time
	StateRate         ipRateState
	HeartbeatRate     ipRateState
	ActiveSubID       uint64
	Sub               *roomVoiceSub
}

type roomVoiceRoom struct {
	RoomKey            string
	Enabled            bool
	VCEntitled         bool
	EffectiveHostID    int
	Version            uint64
	SessionsByToken    map[string]*roomVoiceSession
	SessionsByClientID map[int]*roomVoiceSession
}

// RoomVoiceSubscription represents an active SSE subscription for one room voice session.
type RoomVoiceSubscription struct {
	Initial     restcommon.RoomVoiceEvent
	Events      <-chan restcommon.RoomVoiceEvent
	Done        <-chan struct{}
	Touch       func() bool
	Unsubscribe func()
}

// roomVoiceManager coordinates ephemeral per-room proximity VC signaling state.
//
// Trust boundary: Among Us game servers are external, so this server cannot
// cryptographically attest that a caller owns the claimed in-game client_id.
// Session isolation relies on roomKey secrecy, (client IP, joinNonce) binding,
// the 90s session TTL, and host-claim authorization. Stronger identity
// attestation (e.g. host-signed join tickets or Discord identity verification)
// is intentionally deferred to a future PR.
type roomLockEntry struct {
	mu   sync.Mutex
	refs int
}

type roomVoiceManager struct {
	mu                   sync.Mutex
	now                  func() time.Time
	policy               RoomVoicePolicy
	rooms                map[string]*roomVoiceRoom
	joinRateByIP         map[string]*ipRateState
	rejectedAuthRateByIP map[string]*ipRateState
	nextSubID            uint64

	// roomLocks serialize per-room Valkey slot acquire/confirm/release outside m.mu.
	// Lock order is strictly: lockRoom(key) -> m.mu (never acquire lockRoom while holding m.mu).
	roomLocksMu sync.Mutex
	roomLocks   map[string]*roomLockEntry

	startOnce sync.Once
	closeOnce sync.Once
	stopCh    chan struct{}
	wg        sync.WaitGroup
}

func (m *roomVoiceManager) lockRoom(roomKey string) func() {
	m.roomLocksMu.Lock()
	if m.roomLocks == nil {
		m.roomLocks = make(map[string]*roomLockEntry)
	}
	entry, ok := m.roomLocks[roomKey]
	if !ok {
		entry = &roomLockEntry{}
		m.roomLocks[roomKey] = entry
	}
	entry.refs++
	m.roomLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		m.roomLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(m.roomLocks, roomKey)
		}
		m.roomLocksMu.Unlock()
	}
}

func (m *roomVoiceManager) setPolicy(policy RoomVoicePolicy) {
	m.mu.Lock()
	m.policy = policy
	m.mu.Unlock()
}

func (m *roomVoiceManager) getPolicy() RoomVoicePolicy {
	m.mu.Lock()
	p := m.policy
	m.mu.Unlock()
	return p
}

// releaseRoomsBestEffort releases inactive active-VC slots in Valkey.
// Invariant: callers holding lockRoom(heldKey) must not pass any key other than heldKey.
func (m *roomVoiceManager) releaseRoomsBestEffort(roomKeys []string, heldKey ...string) {
	if len(roomKeys) == 0 {
		return
	}
	policy := m.getPolicy()
	if policy == nil {
		return
	}
	alreadyHeld := ""
	if len(heldKey) > 0 {
		alreadyHeld = heldKey[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	seen := make(map[string]struct{}, len(roomKeys))
	for _, key := range roomKeys {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		var unlock func()
		if key != alreadyHeld {
			unlock = m.lockRoom(key)
		}
		m.mu.Lock()
		r, ok := m.rooms[key]
		stillActive := ok && r.Enabled
		m.mu.Unlock()
		if !stillActive {
			if err := policy.ReleaseActiveVCRoom(ctx, key); err != nil {
				slog.Warn("Failed to release active VC room slot", "room_key", key, "error", err)
			}
		}
		if unlock != nil {
			unlock()
		}
	}
}

func splitReleasedRoomKey(roomKeys []string, selfKey string) (releaseSelf bool, others []string) {
	for _, k := range roomKeys {
		if k == selfKey {
			releaseSelf = true
			continue
		}
		others = append(others, k)
	}
	return releaseSelf, others
}

func (m *roomVoiceManager) recoverLostSlot(ctx context.Context, key string) {
	policy := m.getPolicy()
	if policy == nil {
		return
	}
	unlock := m.lockRoom(key)
	defer unlock()

	m.mu.Lock()
	r, ok := m.rooms[key]
	if !ok || !r.Enabled {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	maxRooms, err := policy.GlobalMaxActiveVCRooms(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to read global active VC room cap for slot recovery; disabling room", "room_key", key, "error", err)
	} else {
		acquired, acqErr := policy.AcquireActiveVCRoom(ctx, key, maxRooms)
		if acqErr != nil {
			slog.WarnContext(ctx, "Failed to re-acquire lost active VC room slot; disabling room", "room_key", key, "error", acqErr)
		} else if acquired {
			return
		}
	}

	m.mu.Lock()
	disabled := false
	if r, ok := m.rooms[key]; ok && r.Enabled {
		r.Enabled = false
		r.Version++
		broadcastRoomLocked(r)
		disabled = true
	}
	m.mu.Unlock()
	if disabled {
		relCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := policy.ReleaseActiveVCRoom(relCtx, key); err != nil {
			slog.WarnContext(ctx, "Failed to release active VC room slot after disabling room", "room_key", key, "error", err)
		}
	}
}

func newRoomVoiceManager() *roomVoiceManager {
	return &roomVoiceManager{
		now:                  time.Now,
		rooms:                make(map[string]*roomVoiceRoom),
		joinRateByIP:         make(map[string]*ipRateState),
		rejectedAuthRateByIP: make(map[string]*ipRateState),
		roomLocks:            make(map[string]*roomLockEntry),
		stopCh:               make(chan struct{}),
	}
}

func (m *roomVoiceManager) startReaper() {
	m.startOnce.Do(func() {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			ticker := time.NewTicker(roomVoiceReapInterval)
			defer ticker.Stop()
			for {
				select {
				case <-m.stopCh:
					return
				case <-ticker.C:
					m.reapNow()
				}
			}
		}()
	})
}

func (m *roomVoiceManager) reapNow() {
	now := m.now()
	m.mu.Lock()
	released := m.cleanupLocked(now)
	m.mu.Unlock()
	m.releaseRoomsBestEffort(released)
}

func (m *roomVoiceManager) close() {
	m.closeOnce.Do(func() {
		close(m.stopCh)
	})
	var released []string
	m.mu.Lock()
	for key, room := range m.rooms {
		if room.Enabled {
			room.Enabled = false
			released = append(released, key)
		}
		for _, sess := range room.SessionsByToken {
			if sess.Sub != nil {
				sess.Sub.close()
				sess.Sub = nil
				sess.ActiveSubID = 0
			}
		}
	}
	clear(m.rooms)
	m.mu.Unlock()
	m.releaseRoomsBestEffort(released)
	m.wg.Wait()
}

func isValidRoomKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isValidJoinNonce(nonce string) bool {
	if len(nonce) < 16 || len(nonce) > 128 {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		c := nonce[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isAuthorizedHost(room *roomVoiceRoom, sess *roomVoiceSession) bool {
	return room != nil && sess != nil &&
		room.EffectiveHostID > 0 &&
		sess.ClientID == sess.HostClientID &&
		sess.ClientID == room.EffectiveHostID
}

func buildSessionResponse(room *roomVoiceRoom, sess *roomVoiceSession, includeToken bool) *restcommon.RoomVoiceSessionResponse {
	resp := &restcommon.RoomVoiceSessionResponse{
		RoomKey:          room.RoomKey,
		Enabled:          room.Enabled,
		EffectiveHostID:  room.EffectiveHostID,
		IsAuthorizedHost: isAuthorizedHost(room, sess),
		Version:          room.Version,
		ExpiresAt:        sess.ExpiresAt,
	}
	if includeToken {
		resp.SessionToken = sess.Token
	}
	return resp
}

func buildRoomEvent(room *roomVoiceRoom, sess *roomVoiceSession) restcommon.RoomVoiceEvent {
	return restcommon.RoomVoiceEvent{
		RoomKey:          room.RoomKey,
		Enabled:          room.Enabled,
		EffectiveHostID:  room.EffectiveHostID,
		IsAuthorizedHost: isAuthorizedHost(room, sess),
		Version:          room.Version,
		ExpiresAt:        sess.ExpiresAt,
	}
}

func (m *roomVoiceManager) joinSession(ctx context.Context, ip, accountID, clientVersion string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	key := strings.TrimSpace(req.RoomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}
	if req.ClientID <= 0 || req.HostClientID <= 0 {
		return nil, ErrRoomVoiceInvalidInput
	}
	nonce := strings.TrimSpace(req.JoinNonce)
	if nonce != "" && !isValidJoinNonce(nonce) {
		return nil, ErrRoomVoiceInvalidInput
	}

	// Fast-path idempotent retry for an already-registered valid session before applying guest_join_enabled.
	if nonce != "" {
		now := m.now()
		m.mu.Lock()
		released := m.cleanupLocked(now)
		if room, exists := m.rooms[key]; exists {
			if existing, dup := room.SessionsByClientID[req.ClientID]; dup &&
				existing.JoinNonce != "" && existing.IP == ip &&
				subtle.ConstantTimeCompare([]byte(existing.JoinNonce), []byte(nonce)) == 1 {
				if err := allowRateMapLocked(m.joinRateByIP, ip, roomVoiceMaxJoinsPerWindow, now); err != nil {
					m.mu.Unlock()
					m.releaseRoomsBestEffort(released)
					return nil, err
				}
				existing.HostClientID = req.HostClientID
				if accountID != "" {
					existing.AccountID = accountID
				}
				existing.ExpiresAt = now.Add(roomVoiceSessionTTL)
				existing.SSEDisconnectedAt = time.Time{}
				if recomputeEffectiveHostLocked(room) {
					room.Version++
					broadcastRoomLocked(room)
				}
				resp := buildSessionResponse(room, existing, true)
				m.mu.Unlock()
				m.releaseRoomsBestEffort(released)
				return resp, nil
			}
		}
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
	}

	if policy := m.getPolicy(); policy != nil {
		allowed, err := policy.CheckGuestJoin(ctx, accountID, clientVersion)
		if err != nil {
			return nil, err
		}
		if !allowed {
			// When guest_join_enabled is false, still allow authorized hosts to create their room session.
			if req.ClientID == req.HostClientID && accountID != "" {
				hostAllowed, _, hErr := policy.CheckHostEnable(ctx, accountID, clientVersion)
				if hErr != nil {
					return nil, hErr
				}
				if !hostAllowed {
					return nil, ErrRoomVoiceFeatureNotEnabled
				}
			} else {
				return nil, ErrRoomVoiceFeatureNotEnabled
			}
		}
	}

	now := m.now()
	m.mu.Lock()
	released := m.cleanupLocked(now)

	if err := allowRateMapLocked(m.joinRateByIP, ip, roomVoiceMaxJoinsPerWindow, now); err != nil {
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		return nil, err
	}

	room, exists := m.rooms[key]
	if exists {
		if existing, dup := room.SessionsByClientID[req.ClientID]; dup {
			if nonce != "" && existing.JoinNonce != "" && existing.IP == ip &&
				subtle.ConstantTimeCompare([]byte(existing.JoinNonce), []byte(nonce)) == 1 {
				existing.HostClientID = req.HostClientID
				if accountID != "" {
					existing.AccountID = accountID
				}
				existing.ExpiresAt = now.Add(roomVoiceSessionTTL)
				existing.SSEDisconnectedAt = time.Time{}
				if recomputeEffectiveHostLocked(room) {
					room.Version++
					broadcastRoomLocked(room)
				}
				resp := buildSessionResponse(room, existing, true)
				m.mu.Unlock()
				m.releaseRoomsBestEffort(released)
				return resp, nil
			}
			m.mu.Unlock()
			m.releaseRoomsBestEffort(released)
			return nil, ErrRoomVoiceDuplicateClient
		}
	} else {
		if len(m.rooms) >= roomVoiceMaxRooms {
			m.mu.Unlock()
			m.releaseRoomsBestEffort(released)
			return nil, ErrRoomVoiceCapacity
		}
		room = &roomVoiceRoom{
			RoomKey:            key,
			SessionsByToken:    make(map[string]*roomVoiceSession),
			SessionsByClientID: make(map[int]*roomVoiceSession),
		}
	}

	if len(room.SessionsByToken) >= roomVoiceMaxSessionsPerRoom {
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		return nil, ErrRoomVoiceRoomFull
	}
	ipCount := 0
	for _, s := range room.SessionsByToken {
		if s.IP == ip {
			ipCount++
		}
	}
	if ipCount >= roomVoiceMaxSessionsPerIPRoom {
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		return nil, ErrRoomVoiceRoomFull
	}

	token, err := randomURLToken(32)
	if err != nil {
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		return nil, err
	}
	if !exists {
		m.rooms[key] = room
	}

	sess := &roomVoiceSession{
		Token:        token,
		JoinNonce:    nonce,
		AccountID:    accountID,
		ClientID:     req.ClientID,
		HostClientID: req.HostClientID,
		IP:           ip,
		JoinedAt:     now,
		ExpiresAt:    now.Add(roomVoiceSessionTTL),
	}
	room.SessionsByToken[token] = sess
	room.SessionsByClientID[req.ClientID] = sess

	if recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}

	resp := buildSessionResponse(room, sess, true)
	m.mu.Unlock()
	m.releaseRoomsBestEffort(released)
	return resp, nil
}

func (m *roomVoiceManager) updateSession(ctx context.Context, ip, token, accountID string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	key := strings.TrimSpace(req.RoomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}
	if req.ClientID <= 0 || req.HostClientID <= 0 {
		return nil, ErrRoomVoiceInvalidInput
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrRoomVoiceInvalidSession
	}

	now := m.now()
	m.mu.Lock()
	released := m.cleanupLocked(now)

	room, ok := m.rooms[key]
	if !ok {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	if sess.ClientID != req.ClientID {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidInput
	}
	if err := allowRateStateLocked(&sess.HeartbeatRate, roomVoiceMaxHeartbeatsPerWindow, now); err != nil {
		m.mu.Unlock()
		m.releaseRoomsBestEffort(released)
		return nil, err
	}

	if accountID != "" {
		sess.AccountID = accountID
	}
	sess.HostClientID = req.HostClientID
	sess.ExpiresAt = now.Add(roomVoiceSessionTTL)
	sess.SSEDisconnectedAt = time.Time{}

	if recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}

	touchActive := room.Enabled
	resp := buildSessionResponse(room, sess, false)
	m.mu.Unlock()

	m.releaseRoomsBestEffort(released)
	if touchActive {
		if policy := m.getPolicy(); policy != nil {
			touched, err := policy.TouchActiveVCRoom(ctx, key)
			if err != nil {
				slog.WarnContext(ctx, "Failed to touch active VC room slot", "room_key", key, "error", err)
			} else if !touched {
				m.recoverLostSlot(ctx, key)
				m.mu.Lock()
				if r, ok := m.rooms[key]; ok {
					if s, ok := r.SessionsByToken[token]; ok {
						resp = buildSessionResponse(r, s, false)
					}
				}
				m.mu.Unlock()
			}
		}
	}
	return resp, nil
}

func (m *roomVoiceManager) leaveSession(roomKey, token string) error {
	key := strings.TrimSpace(roomKey)
	if !isValidRoomKey(key) {
		return ErrRoomVoiceInvalidKey
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrRoomVoiceInvalidSession
	}

	unlock := m.lockRoom(key)
	defer unlock()

	now := m.now()
	m.mu.Lock()
	room, ok := m.rooms[key]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	deleted, releaseSelf := m.cleanupRoomLocked(key, room, now)
	if deleted {
		m.mu.Unlock()
		if releaseSelf {
			m.releaseRoomsBestEffort([]string{key}, key)
		}
		return nil
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		m.mu.Unlock()
		return nil
	}

	if sess.Sub != nil {
		sess.Sub.close()
		sess.Sub = nil
		sess.ActiveSubID = 0
	}
	delete(room.SessionsByToken, token)
	delete(room.SessionsByClientID, sess.ClientID)

	if len(room.SessionsByToken) == 0 {
		shouldRelease := room.Enabled
		delete(m.rooms, key)
		m.mu.Unlock()
		if shouldRelease {
			m.releaseRoomsBestEffort([]string{key}, key)
		}
		return nil
	}
	if recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}
	m.mu.Unlock()
	return nil
}

func (m *roomVoiceManager) setState(ctx context.Context, ip, token, accountID, clientVersion string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	key := strings.TrimSpace(req.RoomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrRoomVoiceInvalidSession
	}

	policy := m.getPolicy()
	if req.Enabled && policy != nil {
		if accountID == "" {
			return nil, ErrRoomVoiceAuthRequired
		}
		// Prune expired rooms and release their Valkey slots before lockRoom(key)
		// so freed capacity is visible to AcquireActiveVCRoom without nested room locks.
		m.mu.Lock()
		preReleased := m.cleanupLocked(m.now())
		m.mu.Unlock()
		m.releaseRoomsBestEffort(preReleased)
	}

	// Release other expired rooms after unlock() (LIFO defer order) to avoid lock-order deadlocks.
	var deferredRelease []string
	defer func() {
		if len(deferredRelease) > 0 {
			m.releaseRoomsBestEffort(deferredRelease)
		}
	}()
	// Serialize acquire/confirm/release transitions for this room outside m.mu.
	unlock := m.lockRoom(key)
	defer unlock()

	releaseSplit := func(keys []string) {
		releaseSelf, others := splitReleasedRoomKey(keys, key)
		if len(others) > 0 {
			deferredRelease = append(deferredRelease, others...)
		}
		if releaseSelf {
			m.releaseRoomsBestEffort([]string{key}, key)
		}
	}

	if req.Enabled && policy != nil {
		// Verify host authority before hitting external DB/Valkey policy checks.
		now := m.now()
		m.mu.Lock()
		released := m.cleanupLocked(now)
		room, ok := m.rooms[key]
		if !ok {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			m.mu.Unlock()
			releaseSplit(released)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceInvalidSession
		}
		sess, ok := room.SessionsByToken[token]
		if !ok {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			m.mu.Unlock()
			releaseSplit(released)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceInvalidSession
		}
		if !isAuthorizedHost(room, sess) {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			m.mu.Unlock()
			releaseSplit(released)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceNotHost
		}
		m.mu.Unlock()
		releaseSplit(released)

		allowed, maxRooms, err := policy.CheckHostEnable(ctx, accountID, clientVersion)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrRoomVoiceFeatureNotEnabled
		}
		acquired, err := policy.AcquireActiveVCRoom(ctx, key, maxRooms)
		if err != nil {
			return nil, err
		}
		if !acquired {
			return nil, ErrRoomVoiceVCCapacityReached
		}

		now = m.now()
		m.mu.Lock()
		released2 := m.cleanupLocked(now)
		room, ok = m.rooms[key]
		if !ok {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			released2 = append(released2, key)
			m.mu.Unlock()
			releaseSplit(released2)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceInvalidSession
		}
		sess, ok = room.SessionsByToken[token]
		if !ok {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			if !room.Enabled {
				released2 = append(released2, key)
			}
			m.mu.Unlock()
			releaseSplit(released2)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceInvalidSession
		}
		if !isAuthorizedHost(room, sess) {
			err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
			if !room.Enabled {
				released2 = append(released2, key)
			}
			m.mu.Unlock()
			releaseSplit(released2)
			if err != nil {
				return nil, err
			}
			return nil, ErrRoomVoiceNotHost
		}
		if err := allowRateStateLocked(&sess.StateRate, roomVoiceMaxStateWritesPerWindow, now); err != nil {
			if !room.Enabled {
				released2 = append(released2, key)
			}
			m.mu.Unlock()
			releaseSplit(released2)
			return nil, err
		}
		sess.AccountID = accountID
		sess.ExpiresAt = now.Add(roomVoiceSessionTTL)
		sess.SSEDisconnectedAt = time.Time{}
		room.VCEntitled = true
		if !room.Enabled {
			room.Enabled = true
			room.Version++
			broadcastRoomLocked(room)
		}
		resp := buildSessionResponse(room, sess, false)
		m.mu.Unlock()
		releaseSplit(released2)
		return resp, nil
	}

	now := m.now()
	m.mu.Lock()
	released := m.cleanupLocked(now)

	room, ok := m.rooms[key]
	if !ok {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		releaseSplit(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		releaseSplit(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	if !isAuthorizedHost(room, sess) {
		err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now)
		m.mu.Unlock()
		releaseSplit(released)
		if err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceNotHost
	}
	if err := allowRateStateLocked(&sess.StateRate, roomVoiceMaxStateWritesPerWindow, now); err != nil {
		m.mu.Unlock()
		releaseSplit(released)
		return nil, err
	}

	if accountID != "" {
		sess.AccountID = accountID
	}
	sess.ExpiresAt = now.Add(roomVoiceSessionTTL)
	sess.SSEDisconnectedAt = time.Time{}

	if room.Enabled != req.Enabled {
		if !req.Enabled {
			released = append(released, key)
		}
		room.Enabled = req.Enabled
		room.Version++
		broadcastRoomLocked(room)
	}
	resp := buildSessionResponse(room, sess, false)
	m.mu.Unlock()
	releaseSplit(released)
	return resp, nil
}

func (m *roomVoiceManager) subscribeEvents(roomKey, token string) (*RoomVoiceSubscription, error) {
	key := strings.TrimSpace(roomKey)
	if !isValidRoomKey(key) {
		return nil, ErrRoomVoiceInvalidKey
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrRoomVoiceInvalidSession
	}

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()

	room, ok := m.rooms[key]
	if !ok {
		return nil, ErrRoomVoiceInvalidSession
	}
	deleted, releaseSelf := m.cleanupRoomLocked(key, room, now)
	if deleted {
		if releaseSelf {
			go m.releaseRoomsBestEffort([]string{key})
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		return nil, ErrRoomVoiceInvalidSession
	}

	if sess.Sub != nil {
		sess.Sub.close()
	}
	m.nextSubID++
	sub := &roomVoiceSub{
		id:   m.nextSubID,
		ch:   make(chan restcommon.RoomVoiceEvent, roomVoiceSubscriptionBufferCap),
		done: make(chan struct{}),
	}
	sess.Sub = sub
	sess.ActiveSubID = sub.id
	sess.SSEDisconnectedAt = time.Time{}
	sess.ExpiresAt = now.Add(roomVoiceSessionTTL)

	initial := buildRoomEvent(room, sess)
	return &RoomVoiceSubscription{
		Initial: initial,
		Events:  sub.ch,
		Done:    sub.done,
		Touch: func() bool {
			now := m.now()
			m.mu.Lock()
			r, ok := m.rooms[key]
			if !ok {
				m.mu.Unlock()
				return false
			}
			s, ok := r.SessionsByToken[token]
			if !ok || s.ActiveSubID != sub.id {
				m.mu.Unlock()
				return false
			}
			s.ExpiresAt = now.Add(roomVoiceSessionTTL)
			s.SSEDisconnectedAt = time.Time{}
			touchActive := r.Enabled
			policy := m.policy
			m.mu.Unlock()
			if touchActive && policy != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				touched, err := policy.TouchActiveVCRoom(ctx, key)
				if err != nil {
					slog.Warn("Failed to touch active VC room slot on SSE keepalive", "room_key", key, "error", err)
				} else if !touched {
					m.recoverLostSlot(ctx, key)
				}
				cancel()
			}
			return true
		},
		Unsubscribe: func() {
			now := m.now()
			m.mu.Lock()
			if r, ok := m.rooms[key]; ok {
				if s, ok := r.SessionsByToken[token]; ok && s.ActiveSubID == sub.id {
					s.Sub = nil
					s.ActiveSubID = 0
					s.SSEDisconnectedAt = now
				}
			}
			m.mu.Unlock()
			sub.close()
		},
	}, nil
}

func recomputeEffectiveHostLocked(room *roomVoiceRoom) bool {
	type voteKey struct {
		ip     string
		hostID int
	}
	type candidate struct {
		hostID           int
		votes            int
		hasVote          bool
		earliestVoteJoin time.Time
		hasSelfClaim     bool
		earliestSelfJoin time.Time
	}

	seen := make(map[voteKey]struct{}, len(room.SessionsByToken))
	candidates := make(map[int]*candidate)

	for _, sess := range room.SessionsByToken {
		hostID := sess.HostClientID
		if hostID <= 0 {
			continue
		}
		cand, ok := candidates[hostID]
		if !ok {
			cand = &candidate{hostID: hostID}
			candidates[hostID] = cand
		}
		vk := voteKey{ip: sess.IP, hostID: hostID}
		if _, dup := seen[vk]; !dup {
			seen[vk] = struct{}{}
			cand.votes++
		}
		if !cand.hasVote || sess.JoinedAt.Before(cand.earliestVoteJoin) {
			cand.hasVote = true
			cand.earliestVoteJoin = sess.JoinedAt
		}
		if sess.ClientID == hostID {
			if !cand.hasSelfClaim || sess.JoinedAt.Before(cand.earliestSelfJoin) {
				cand.hasSelfClaim = true
				cand.earliestSelfJoin = sess.JoinedAt
			}
		}
	}

	prev := room.EffectiveHostID
	var winner *candidate
	for _, cand := range candidates {
		if winner == nil {
			winner = cand
			continue
		}
		if cand.votes != winner.votes {
			if cand.votes > winner.votes {
				winner = cand
			}
			continue
		}
		if prev > 0 {
			if cand.hostID == prev {
				winner = cand
				continue
			}
			if winner.hostID == prev {
				continue
			}
		}
		if cand.hasSelfClaim != winner.hasSelfClaim {
			if cand.hasSelfClaim {
				winner = cand
			}
			continue
		}
		if cand.hasSelfClaim && winner.hasSelfClaim {
			if !cand.earliestSelfJoin.Equal(winner.earliestSelfJoin) {
				if cand.earliestSelfJoin.Before(winner.earliestSelfJoin) {
					winner = cand
				}
				continue
			}
		}
		if !cand.earliestVoteJoin.Equal(winner.earliestVoteJoin) {
			if cand.earliestVoteJoin.Before(winner.earliestVoteJoin) {
				winner = cand
			}
			continue
		}
		if cand.hostID < winner.hostID {
			winner = cand
		}
	}

	next := 0
	if winner != nil {
		next = winner.hostID
	}
	room.EffectiveHostID = next
	return prev != next
}

func broadcastRoomLocked(room *roomVoiceRoom) {
	for _, sess := range room.SessionsByToken {
		if sess.Sub == nil {
			continue
		}
		ev := buildRoomEvent(room, sess)
		select {
		case sess.Sub.ch <- ev:
		default:
			select {
			case <-sess.Sub.ch:
			default:
			}
			select {
			case sess.Sub.ch <- ev:
			default:
			}
		}
	}
}

func allowRateStateLocked(state *ipRateState, maxPerWindow int, now time.Time) error {
	if state.WindowStart.IsZero() || now.Sub(state.WindowStart) >= roomVoiceRateWindow {
		state.WindowStart = now
		state.Count = 1
		return nil
	}
	if state.Count >= maxPerWindow {
		return ErrRoomVoiceRateLimited
	}
	state.Count++
	return nil
}

func allowRateMapLocked(rateMap map[string]*ipRateState, ip string, maxPerWindow int, now time.Time) error {
	state, ok := rateMap[ip]
	if !ok || now.Sub(state.WindowStart) >= roomVoiceRateWindow {
		rateMap[ip] = &ipRateState{
			WindowStart: now,
			Count:       1,
		}
		return nil
	}
	if state.Count >= maxPerWindow {
		return ErrRoomVoiceRateLimited
	}
	state.Count++
	return nil
}

func (m *roomVoiceManager) isRoomEnabled(roomKey string) bool {
	if !isValidRoomKey(roomKey) {
		return false
	}
	now := m.now()
	m.mu.Lock()
	room, ok := m.rooms[roomKey]
	if !ok {
		m.mu.Unlock()
		return false
	}
	deleted, releaseSelf := m.cleanupRoomLocked(roomKey, room, now)
	if deleted {
		m.mu.Unlock()
		if releaseSelf {
			go m.releaseRoomsBestEffort([]string{roomKey})
		}
		return false
	}
	room, ok = m.rooms[roomKey]
	enabled := ok && room.Enabled
	m.mu.Unlock()
	return enabled
}

func (m *roomVoiceManager) cleanupRoomLocked(key string, room *roomVoiceRoom, now time.Time) (deleted bool, releaseActive bool) {
	pruned := false
	for token, sess := range room.SessionsByToken {
		expired := !sess.ExpiresAt.After(now)
		sseTimedOut := !sess.SSEDisconnectedAt.IsZero() && now.Sub(sess.SSEDisconnectedAt) >= roomVoiceSSEDisconnectGrace
		if !expired && !sseTimedOut {
			continue
		}
		if sess.Sub != nil {
			sess.Sub.close()
			sess.Sub = nil
			sess.ActiveSubID = 0
		}
		delete(room.SessionsByToken, token)
		delete(room.SessionsByClientID, sess.ClientID)
		pruned = true
	}
	if len(room.SessionsByToken) == 0 {
		releaseActive = room.Enabled
		delete(m.rooms, key)
		return true, releaseActive
	}
	if pruned && recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}
	return false, false
}

func (m *roomVoiceManager) cleanupLocked(now time.Time) []string {
	for ip, state := range m.joinRateByIP {
		if now.Sub(state.WindowStart) >= roomVoiceRateWindow {
			delete(m.joinRateByIP, ip)
		}
	}
	for ip, state := range m.rejectedAuthRateByIP {
		if now.Sub(state.WindowStart) >= roomVoiceRateWindow {
			delete(m.rejectedAuthRateByIP, ip)
		}
	}
	var released []string
	for key, room := range m.rooms {
		deleted, releaseActive := m.cleanupRoomLocked(key, room, now)
		if deleted && releaseActive {
			released = append(released, key)
		}
	}
	return released
}
