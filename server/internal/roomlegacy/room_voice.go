package roomlegacy

import (
	"crypto/subtle"
	"errors"
	"strings"
	"sync"
	"time"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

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
	ErrRoomVoiceInvalidKey      = errors.New("invalid room key")
	ErrRoomVoiceInvalidInput    = errors.New("invalid room voice input")
	ErrRoomVoiceInvalidSession  = errors.New("invalid room voice session")
	ErrRoomVoiceNotHost         = errors.New("caller is not authorized room host")
	ErrRoomVoiceDuplicateClient = errors.New("client_id is already registered in room")
	ErrRoomVoiceRoomFull        = errors.New("room voice session limit reached")
	ErrRoomVoiceRateLimited     = errors.New("room voice rate limited")
	ErrRoomVoiceCapacity        = errors.New("room voice server capacity reached")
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
type roomVoiceManager struct {
	mu                   sync.Mutex
	now                  func() time.Time
	rooms                map[string]*roomVoiceRoom
	joinRateByIP         map[string]*ipRateState
	rejectedAuthRateByIP map[string]*ipRateState
	nextSubID            uint64

	startOnce sync.Once
	closeOnce sync.Once
	stopCh    chan struct{}
	wg        sync.WaitGroup
}

func newRoomVoiceManager() *roomVoiceManager {
	return &roomVoiceManager{
		now:                  time.Now,
		rooms:                make(map[string]*roomVoiceRoom),
		joinRateByIP:         make(map[string]*ipRateState),
		rejectedAuthRateByIP: make(map[string]*ipRateState),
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
	m.cleanupLocked(now)
	m.mu.Unlock()
}

func (m *roomVoiceManager) close() {
	m.closeOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	for _, room := range m.rooms {
		for _, sess := range room.SessionsByToken {
			if sess.Sub != nil {
				sess.Sub.close()
				sess.Sub = nil
				sess.ActiveSubID = 0
			}
		}
	}
	m.mu.Unlock()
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

func (m *roomVoiceManager) joinSession(ip string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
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

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupLocked(now)

	if err := allowRateMapLocked(m.joinRateByIP, ip, roomVoiceMaxJoinsPerWindow, now); err != nil {
		return nil, err
	}

	room, exists := m.rooms[key]
	if exists {
		if existing, dup := room.SessionsByClientID[req.ClientID]; dup {
			if nonce != "" && existing.JoinNonce != "" && existing.IP == ip &&
				subtle.ConstantTimeCompare([]byte(existing.JoinNonce), []byte(nonce)) == 1 {
				existing.HostClientID = req.HostClientID
				existing.ExpiresAt = now.Add(roomVoiceSessionTTL)
				existing.SSEDisconnectedAt = time.Time{}
				if recomputeEffectiveHostLocked(room) {
					room.Version++
					broadcastRoomLocked(room)
				}
				return buildSessionResponse(room, existing, true), nil
			}
			return nil, ErrRoomVoiceDuplicateClient
		}
	} else {
		if len(m.rooms) >= roomVoiceMaxRooms {
			return nil, ErrRoomVoiceCapacity
		}
		room = &roomVoiceRoom{
			RoomKey:            key,
			SessionsByToken:    make(map[string]*roomVoiceSession),
			SessionsByClientID: make(map[int]*roomVoiceSession),
		}
	}

	if len(room.SessionsByToken) >= roomVoiceMaxSessionsPerRoom {
		return nil, ErrRoomVoiceRoomFull
	}
	ipCount := 0
	for _, s := range room.SessionsByToken {
		if s.IP == ip {
			ipCount++
		}
	}
	if ipCount >= roomVoiceMaxSessionsPerIPRoom {
		return nil, ErrRoomVoiceRoomFull
	}

	token, err := randomURLToken(32)
	if err != nil {
		return nil, err
	}
	if !exists {
		m.rooms[key] = room
	}

	sess := &roomVoiceSession{
		Token:        token,
		JoinNonce:    nonce,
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

	return buildSessionResponse(room, sess, true), nil
}

func (m *roomVoiceManager) updateSession(ip, token string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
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
	defer m.mu.Unlock()
	m.cleanupLocked(now)

	room, ok := m.rooms[key]
	if !ok {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	if sess.ClientID != req.ClientID {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidInput
	}
	if err := allowRateStateLocked(&sess.HeartbeatRate, roomVoiceMaxHeartbeatsPerWindow, now); err != nil {
		return nil, err
	}

	sess.HostClientID = req.HostClientID
	sess.ExpiresAt = now.Add(roomVoiceSessionTTL)
	sess.SSEDisconnectedAt = time.Time{}

	if recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}

	return buildSessionResponse(room, sess, false), nil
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

	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()

	room, ok := m.rooms[key]
	if !ok {
		return nil
	}
	if m.cleanupRoomLocked(key, room, now) {
		return nil
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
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
		delete(m.rooms, key)
		return nil
	}
	if recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}
	return nil
}

func (m *roomVoiceManager) setState(ip, token string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	key := strings.TrimSpace(req.RoomKey)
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
	m.cleanupLocked(now)

	room, ok := m.rooms[key]
	if !ok {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	sess, ok := room.SessionsByToken[token]
	if !ok {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceInvalidSession
	}
	if !isAuthorizedHost(room, sess) {
		if err := allowRateMapLocked(m.rejectedAuthRateByIP, ip, roomVoiceMaxRejectedAuthPerWindow, now); err != nil {
			return nil, err
		}
		return nil, ErrRoomVoiceNotHost
	}
	if err := allowRateStateLocked(&sess.StateRate, roomVoiceMaxStateWritesPerWindow, now); err != nil {
		return nil, err
	}

	sess.ExpiresAt = now.Add(roomVoiceSessionTTL)
	sess.SSEDisconnectedAt = time.Time{}

	if room.Enabled != req.Enabled {
		room.Enabled = req.Enabled
		room.Version++
		broadcastRoomLocked(room)
	}
	return buildSessionResponse(room, sess, false), nil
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
	if m.cleanupRoomLocked(key, room, now) {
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
			defer m.mu.Unlock()
			r, ok := m.rooms[key]
			if !ok {
				return false
			}
			s, ok := r.SessionsByToken[token]
			if !ok || s.ActiveSubID != sub.id {
				return false
			}
			s.ExpiresAt = now.Add(roomVoiceSessionTTL)
			s.SSEDisconnectedAt = time.Time{}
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
	defer m.mu.Unlock()
	room, ok := m.rooms[roomKey]
	if !ok {
		return false
	}
	if m.cleanupRoomLocked(roomKey, room, now) {
		return false
	}
	room, ok = m.rooms[roomKey]
	return ok && room.Enabled
}

func (m *roomVoiceManager) cleanupRoomLocked(key string, room *roomVoiceRoom, now time.Time) bool {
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
		delete(m.rooms, key)
		return true
	}
	if pruned && recomputeEffectiveHostLocked(room) {
		room.Version++
		broadcastRoomLocked(room)
	}
	return false
}

func (m *roomVoiceManager) cleanupLocked(now time.Time) {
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
	for key, room := range m.rooms {
		m.cleanupRoomLocked(key, room, now)
	}
}
