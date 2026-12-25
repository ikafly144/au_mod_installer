package proximity

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockLobbyBackend struct {
	mu            sync.Mutex
	loggedIn      bool
	notReady      bool
	uid           uint64
	joinCount     int
	updateCount   int
	leaveCount    int
	lastLeftLobby uint64
	lastSecret    string
	lastLobby     map[string]string
	lastMember    map[string]string
	nextLobbyID   uint64
	snap          *LobbyStateSnapshot
	rateLimitErr  bool
	updateErr     error
	leaveErr      error
	failLeaves    int
	deletedCb     func(uint64)
	joinStartedCh chan struct{}
	joinReleaseCh chan struct{}
}

func (m *mockLobbyBackend) IsLoggedIn() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loggedIn
}

func (m *mockLobbyBackend) IsClientReady() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loggedIn && !m.notReady
}

func (m *mockLobbyBackend) CurrentUserID() (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.uid, m.loggedIn
}

func (m *mockLobbyBackend) CreateOrJoinProximityLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
	m.mu.Lock()
	m.joinCount++
	m.lastSecret = secret
	m.lastLobby = maps.Clone(lobbyMeta)
	m.lastMember = maps.Clone(memberMeta)
	if m.rateLimitErr {
		m.mu.Unlock()
		cb(0, ErrRateLimited)
		return
	}
	id := m.nextLobbyID
	if id == 0 {
		id = 999
	}
	startedCh := m.joinStartedCh
	releaseCh := m.joinReleaseCh
	if startedCh != nil || releaseCh != nil {
		m.mu.Unlock()
		if startedCh != nil {
			close(startedCh)
		}
		go func() {
			if releaseCh != nil {
				<-releaseCh
			}
			cb(id, nil)
		}()
		return
	}
	m.snap = &LobbyStateSnapshot{
		LobbyID:           id,
		Secret:            secret,
		Metadata:          maps.Clone(lobbyMeta),
		VoiceParticipants: []uint64{m.uid, 200},
		Members: []LobbyMemberInfo{
			{UserID: m.uid, DisplayName: "Host", Metadata: maps.Clone(memberMeta)},
			{UserID: 200, DisplayName: "Remote", Metadata: map[string]string{MemberMetaClientID: "2"}},
		},
	}
	m.mu.Unlock()
	cb(id, nil)
}

func cloneLobbySnapshot(s *LobbyStateSnapshot) *LobbyStateSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Metadata = maps.Clone(s.Metadata)
	cp.VoiceParticipants = append([]uint64(nil), s.VoiceParticipants...)
	cp.CallInfoParticipants = append([]uint64(nil), s.CallInfoParticipants...)
	cp.VoiceStates = maps.Clone(s.VoiceStates)
	if s.Members != nil {
		cp.Members = make([]LobbyMemberInfo, len(s.Members))
		for i, mem := range s.Members {
			memCopy := mem
			memCopy.Metadata = maps.Clone(mem.Metadata)
			cp.Members[i] = memCopy
		}
	}
	return &cp
}

func (m *mockLobbyBackend) UpdateProximityLobbyMetadata(lobbyID uint64, secret string, lobbyMeta, memberMeta map[string]string, cb func(err error)) {
	m.mu.Lock()
	m.updateCount++
	err := m.updateErr
	if err == nil {
		next := cloneLobbySnapshot(m.snap)
		if lobbyMeta != nil {
			m.lastLobby = maps.Clone(lobbyMeta)
			if next != nil {
				next.Metadata = maps.Clone(lobbyMeta)
			}
		}
		if memberMeta != nil {
			m.lastMember = maps.Clone(memberMeta)
			if next != nil {
				for i := range next.Members {
					if next.Members[i].UserID == m.uid {
						next.Members[i].Metadata = maps.Clone(memberMeta)
						break
					}
				}
			}
		}
		if next != nil {
			m.snap = next
		}
	}
	m.mu.Unlock()
	if cb != nil {
		cb(err)
	}
}

func (m *mockLobbyBackend) LeaveProximityLobby(lobbyID uint64, cb func(err error)) {
	m.mu.Lock()
	m.leaveCount++
	m.lastLeftLobby = lobbyID
	var err error
	if m.failLeaves > 0 {
		m.failLeaves--
		err = m.leaveErr
		if err == nil {
			err = errors.New("leave failed")
		}
	}
	if err == nil {
		m.snap = nil
	}
	m.mu.Unlock()
	if cb != nil {
		cb(err)
	}
}

func stopControllerLoop(ctrl *Controller) {
	ctrl.mu.Lock()
	cancel := ctrl.cancel
	ctrl.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	ctrl.wg.Wait()
}

func (m *mockLobbyBackend) GetProximityLobbySnapshot(lobbyID uint64) (*LobbyStateSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snap == nil || m.snap.LobbyID != lobbyID {
		return nil, false
	}
	return cloneLobbySnapshot(m.snap), true
}

func (m *mockLobbyBackend) AddLobbyChangedCallback(cb func(lobbyID uint64)) int { return 1 }
func (m *mockLobbyBackend) RemoveLobbyChangedCallback(id int)                   {}
func (m *mockLobbyBackend) AddLobbyDeletedCallback(cb func(lobbyID uint64)) int {
	m.mu.Lock()
	m.deletedCb = cb
	m.mu.Unlock()
	return 1
}
func (m *mockLobbyBackend) RemoveLobbyDeletedCallback(id int) {
	m.mu.Lock()
	m.deletedCb = nil
	m.mu.Unlock()
}
func (m *mockLobbyBackend) triggerLobbyDeleted(lobbyID uint64) {
	m.mu.Lock()
	cb := m.deletedCb
	m.snap = nil
	m.mu.Unlock()
	if cb != nil {
		cb(lobbyID)
	}
}

type mockVoiceBackend struct {
	mu           sync.Mutex
	startedLobby uint64
	startCount   int
	endCount     int
	startErr     error
	status       VoiceCallStatus
	lastTargets  map[uint64]ParticipantAudioTarget
	speaking     map[uint64]bool
	selfMute     bool
	selfDeaf     bool
}

func (m *mockVoiceBackend) StartCall(lobbyID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.startCount++
	if m.startErr != nil {
		return m.startErr
	}
	m.startedLobby = lobbyID
	m.status = CallStatusConnected
	return nil
}

func (m *mockVoiceBackend) EndCall(lobbyID uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endCount++
	m.startedLobby = 0
	m.status = CallStatusDisconnected
	return nil
}

func (m *mockVoiceBackend) GetCallStatus() VoiceCallStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *mockVoiceBackend) ApplyTargets(targets map[uint64]ParticipantAudioTarget) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastTargets = maps.Clone(targets)
}

func (m *mockVoiceBackend) SetSelfMute(muted bool) { m.mu.Lock(); m.selfMute = muted; m.mu.Unlock() }
func (m *mockVoiceBackend) SetSelfDeaf(deafened bool) {
	m.mu.Lock()
	m.selfDeaf = deafened
	m.mu.Unlock()
}
func (m *mockVoiceBackend) GetSelfMute() bool                              { m.mu.Lock(); defer m.mu.Unlock(); return m.selfMute }
func (m *mockVoiceBackend) GetSelfDeaf() bool                              { m.mu.Lock(); defer m.mu.Unlock(); return m.selfDeaf }
func (m *mockVoiceBackend) SetAudioMode(mode AudioInputMode)               {}
func (m *mockVoiceBackend) SetPTTActive(active bool)                       {}
func (m *mockVoiceBackend) SetPTTReleaseDelay(ms uint32)                   {}
func (m *mockVoiceBackend) SetVADThreshold(auto bool, thresholdDB float32) {}
func (m *mockVoiceBackend) GetSpeakingUsers() map[uint64]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.speaking)
}
func (m *mockVoiceBackend) AddCallStateChangedCallback(cb func()) int { return 1 }
func (m *mockVoiceBackend) RemoveCallStateChangedCallback(id int)     {}

type mockRoomSession struct {
	token        string
	joinNonce    string
	roomKey      string
	clientID     int
	hostClientID int
	sub          chan RoomVoiceState
}

type mockRoomRecord struct {
	enabled         bool
	effectiveHostID int
	version         uint64
	sessions        map[string]*mockRoomSession
}

type mockRoomVoiceBackend struct {
	mu          sync.Mutex
	rooms       map[string]*mockRoomRecord
	nextTokenID int
	joinCount   int
	joinNonces  []string
	updateCount int
	leaveCount  int
	setCount    int
	lastSetReq  struct {
		roomKey, token string
		enabled        bool
	}
	joinErr error
	setErr  error
	sseErr  error
}

func newMockRoomVoiceBackend() *mockRoomVoiceBackend {
	return &mockRoomVoiceBackend{rooms: make(map[string]*mockRoomRecord)}
}

func (m *mockRoomVoiceBackend) ensureRoomLocked(roomKey string) *mockRoomRecord {
	r, ok := m.rooms[roomKey]
	if !ok {
		r = &mockRoomRecord{sessions: make(map[string]*mockRoomSession)}
		m.rooms[roomKey] = r
	}
	return r
}

func (m *mockRoomVoiceBackend) presetEnabled(roomKey string, enabled bool, hostClientID int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.ensureRoomLocked(roomKey)
	r.enabled = enabled
	r.effectiveHostID = hostClientID
	r.version++
}

func (m *mockRoomVoiceBackend) recomputeLocked(r *mockRoomRecord) bool {
	counts := make(map[int]int)
	for _, s := range r.sessions {
		counts[s.hostClientID]++
	}
	bestID := 0
	bestCount := 0
	for id, cnt := range counts {
		if cnt > bestCount || (cnt == bestCount && id == r.effectiveHostID) {
			bestID = id
			bestCount = cnt
		}
	}
	if bestID != r.effectiveHostID {
		r.effectiveHostID = bestID
		return true
	}
	return false
}

func (m *mockRoomVoiceBackend) stateForLocked(roomKey string, r *mockRoomRecord, s *mockRoomSession, includeToken bool) RoomVoiceState {
	st := RoomVoiceState{
		RoomKey:          roomKey,
		Enabled:          r.enabled,
		EffectiveHostID:  r.effectiveHostID,
		IsAuthorizedHost: s != nil && r.effectiveHostID > 0 && s.clientID == s.hostClientID && s.clientID == r.effectiveHostID,
		Version:          r.version,
		ExpiresAt:        time.Now().Add(time.Minute),
	}
	if includeToken && s != nil {
		st.SessionToken = s.token
	}
	return st
}

func (m *mockRoomVoiceBackend) broadcastLocked(roomKey string, r *mockRoomRecord) {
	for _, s := range r.sessions {
		if s.sub == nil {
			continue
		}
		ev := m.stateForLocked(roomKey, r, s, false)
		select {
		case s.sub <- ev:
		default:
			select {
			case <-s.sub:
			default:
			}
			select {
			case s.sub <- ev:
			default:
			}
		}
	}
}

func (m *mockRoomVoiceBackend) JoinRoomVoiceSession(roomKey string, clientID, hostClientID int, joinNonce string) (RoomVoiceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.joinCount++
	m.joinNonces = append(m.joinNonces, joinNonce)
	if m.joinErr != nil {
		return RoomVoiceState{}, m.joinErr
	}
	r := m.ensureRoomLocked(roomKey)
	for _, existing := range r.sessions {
		if existing.clientID == clientID {
			if joinNonce != "" && existing.joinNonce == joinNonce {
				existing.hostClientID = hostClientID
				if m.recomputeLocked(r) {
					r.version++
					m.broadcastLocked(roomKey, r)
				}
				return m.stateForLocked(roomKey, r, existing, true), nil
			}
			return RoomVoiceState{}, ErrRoomVoiceConflict
		}
	}
	m.nextTokenID++
	tok := fmt.Sprintf("mock-tok-%d", m.nextTokenID)
	s := &mockRoomSession{token: tok, joinNonce: joinNonce, roomKey: roomKey, clientID: clientID, hostClientID: hostClientID}
	r.sessions[tok] = s
	if m.recomputeLocked(r) {
		r.version++
		m.broadcastLocked(roomKey, r)
	}
	return m.stateForLocked(roomKey, r, s, true), nil
}

func (m *mockRoomVoiceBackend) UpdateRoomVoiceSession(roomKey, token string, clientID, hostClientID int) (RoomVoiceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updateCount++
	r, ok := m.rooms[roomKey]
	if !ok {
		return RoomVoiceState{}, ErrRoomVoiceUnauthorized
	}
	s, ok := r.sessions[token]
	if !ok {
		return RoomVoiceState{}, ErrRoomVoiceUnauthorized
	}
	s.hostClientID = hostClientID
	if m.recomputeLocked(r) {
		r.version++
		m.broadcastLocked(roomKey, r)
	}
	return m.stateForLocked(roomKey, r, s, false), nil
}

func (m *mockRoomVoiceBackend) LeaveRoomVoiceSession(roomKey, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaveCount++
	r, ok := m.rooms[roomKey]
	if !ok {
		return nil
	}
	delete(r.sessions, token)
	if len(r.sessions) == 0 {
		delete(m.rooms, roomKey)
		return nil
	}
	if m.recomputeLocked(r) {
		r.version++
		m.broadcastLocked(roomKey, r)
	}
	return nil
}

func (m *mockRoomVoiceBackend) SetRoomVoiceState(roomKey, token string, enabled bool) (RoomVoiceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCount++
	m.lastSetReq.roomKey = roomKey
	m.lastSetReq.token = token
	m.lastSetReq.enabled = enabled
	if m.setErr != nil {
		return RoomVoiceState{}, m.setErr
	}
	r, ok := m.rooms[roomKey]
	if !ok {
		return RoomVoiceState{}, ErrRoomVoiceUnauthorized
	}
	s, ok := r.sessions[token]
	if !ok {
		return RoomVoiceState{}, ErrRoomVoiceUnauthorized
	}
	if r.effectiveHostID <= 0 || s.clientID != s.hostClientID || s.clientID != r.effectiveHostID {
		return RoomVoiceState{}, ErrRoomVoiceForbidden
	}
	if r.enabled != enabled {
		r.enabled = enabled
		r.version++
		m.broadcastLocked(roomKey, r)
	}
	return m.stateForLocked(roomKey, r, s, false), nil
}

func (m *mockRoomVoiceBackend) SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(RoomVoiceState)) error {
	m.mu.Lock()
	if m.sseErr != nil {
		err := m.sseErr
		m.mu.Unlock()
		return err
	}
	r, ok := m.rooms[roomKey]
	if !ok {
		m.mu.Unlock()
		return ErrRoomVoiceUnauthorized
	}
	s, ok := r.sessions[token]
	if !ok {
		m.mu.Unlock()
		return ErrRoomVoiceUnauthorized
	}
	ch := make(chan RoomVoiceState, 8)
	s.sub = ch
	initEv := m.stateForLocked(roomKey, r, s, false)
	m.mu.Unlock()

	if onEvent != nil {
		onEvent(initEv)
	}
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			if s.sub == ch {
				s.sub = nil
			}
			m.mu.Unlock()
			return ctx.Err()
		case ev := <-ch:
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}
}

func TestControllerLifecycleAndStereoToggle(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 555}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Feed simulated room snapshot and enable VC as host
	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "PROX01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseTasks,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Host", X: 0, Y: 0, IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Remote", X: 2.0, Y: 0, Occluded: true, OcclusionFactor: 1.0},
		},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)

	// Wait for joinSettleDelay (350ms) + evaluation tick
	require.Eventually(t, func() bool {
		vs := ctrl.SnapshotViewState()
		return vs.LobbyID == 555 && vs.CallStatus == CallStatusConnected && len(vs.Participants) == 2
	}, 2*time.Second, 30*time.Millisecond)

	vsNow := ctrl.SnapshotViewState()
	assert.True(t, vsNow.StereoEnabled)
	require.Len(t, vsNow.Participants, 2)
	assert.True(t, vsNow.Participants[0].IsSelf)
	assert.Equal(t, uint64(100), vsNow.Participants[0].UserID)
	assert.False(t, vsNow.Participants[1].IsSelf)
	assert.Equal(t, uint64(200), vsNow.Participants[1].UserID)

	voice.mu.Lock()
	assert.Equal(t, 1, voice.startCount)
	target, ok := voice.lastTargets[200]
	voice.mu.Unlock()
	require.True(t, ok)
	assert.False(t, target.Muted)
	assert.InDelta(t, 2.0, target.Distance, 0.01)
	assert.Greater(t, target.Pan, float32(0))
	assert.InDelta(t, 1.0, target.MuffleFactor, 0.01)

	// Stop background loop before direct evaluateStep assertions to avoid ordering races.
	stopControllerLoop(ctrl)

	// Disabling stereo panning zeroes Pan without restarting the call, while preserving gain & wall muffling.
	ctrl.SetStereoEnabled(false)
	assert.False(t, ctrl.SnapshotViewState().StereoEnabled)
	ctrl.evaluateStep(time.Now())
	voice.mu.Lock()
	assert.Equal(t, 1, voice.startCount)
	assert.Equal(t, 0, voice.endCount)
	targetNoStereo := voice.lastTargets[200]
	voice.mu.Unlock()
	assert.Equal(t, float32(0), targetNoStereo.Pan)
	assert.Greater(t, targetNoStereo.Gain, float32(0))
	assert.InDelta(t, 1.0, targetNoStereo.MuffleFactor, 0.01)

	// Re-enabling stereo panning restores Pan without restarting the call.
	ctrl.SetStereoEnabled(true)
	ctrl.evaluateStep(time.Now())
	voice.mu.Lock()
	assert.Equal(t, 1, voice.startCount)
	assert.Greater(t, voice.lastTargets[200].Pan, float32(0))
	voice.mu.Unlock()

	// Game exit disconnects immediately
	ctrl.OnGameExited()
	vs := ctrl.SnapshotViewState()
	assert.Equal(t, uint64(0), vs.LobbyID)
	assert.Equal(t, CallStatusDisconnected, vs.CallStatus)
	lobby.mu.Lock()
	assert.Equal(t, 1, lobby.leaveCount)
	lobby.mu.Unlock()
}

func TestControllerDebugModeHostGated(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 610}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Default is false.
	assert.False(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Outside a room, local default enables debug button for local diagnostics.
	localCfg := DefaultRoomConfig()
	localCfg.DebugMode = true
	ctrl.SetDefaultHostConfig(localCfg)
	assert.True(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Joining another host's room immediately hides debug mode even before VC join.
	guestSnap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "DBG001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  2,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Host"},
		},
	}
	rv := newMockRoomVoiceBackend()
	guestRoomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "DBG001")
	rv.presetEnabled(guestRoomKey, true, 2)
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(guestSnap)
	assert.False(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)
	ctrl.AcceptRoomVoice()

	// After joining VC with empty host metadata, debug mode stays false.
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 610
	}, 2*time.Second, 30*time.Millisecond)
	stopControllerLoop(ctrl)

	ctrl.evaluateStep(time.Now())
	assert.False(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Shared lobby metadata alone must NOT be trusted to enable DebugMode.
	hostCfg := DefaultRoomConfig()
	hostCfg.DebugMode = true
	lobby.mu.Lock()
	next := cloneLobbySnapshot(lobby.snap)
	next.Metadata = EncodeLobbyMetadata(hostCfg, 200)
	lobby.snap = next
	lobby.mu.Unlock()
	ctrl.evaluateStep(time.Now())
	assert.False(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Verified host member metadata enabling DebugMode propagates to guest.
	lobby.mu.Lock()
	next = cloneLobbySnapshot(lobby.snap)
	next.Metadata = nil
	for i := range next.Members {
		if next.Members[i].UserID == 200 {
			meta := EncodeLobbyMetadata(hostCfg, 200)
			meta[MemberMetaClientID] = "2"
			next.Members[i].Metadata = meta
		}
	}
	lobby.snap = next
	lobby.mu.Unlock()
	ctrl.evaluateStep(time.Now())
	assert.True(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Verified host member metadata disabling DebugMode hides it again.
	hostCfg.DebugMode = false
	lobby.mu.Lock()
	next = cloneLobbySnapshot(lobby.snap)
	for i := range next.Members {
		if next.Members[i].UserID == 200 {
			meta := EncodeLobbyMetadata(hostCfg, 200)
			meta[MemberMetaClientID] = "2"
			next.Members[i].Metadata = meta
		}
	}
	lobby.snap = next
	lobby.mu.Unlock()
	ctrl.evaluateStep(time.Now())
	assert.False(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)

	// Local host toggling DefaultHostConfig updates activeConfig and stages metadata sync.
	ctrl.OnGameExited()
	ctrl.SetRoomVoiceBackend(nil)
	hostSnap := *guestSnap
	hostSnap.HostClientID = 1
	ctrl.OnGameSnapshot(&hostSnap)
	ctrl.SetHostRoomVoiceEnabled(true)
	ctrl.reconcileMembership(time.Now().Add(joinSettleDelay+time.Second), true)
	assert.Equal(t, uint64(610), ctrl.SnapshotViewState().LobbyID)
	ctrl.evaluateStep(time.Now())
	hostLocalCfg := DefaultRoomConfig()
	hostLocalCfg.DebugMode = true
	ctrl.SetDefaultHostConfig(hostLocalCfg)
	assert.True(t, ctrl.SnapshotViewState().ActiveConfig.DebugMode)
	ctrl.reconcileMembership(time.Now().Add(hostConfigDebounce+time.Second), false)
	lobby.mu.Lock()
	assert.GreaterOrEqual(t, lobby.updateCount, 1)
	lobby.mu.Unlock()
}

func TestControllerVoiceErrorDisconnectReconnectRecovery(t *testing.T) {
	t.Run("disconnect then manual leave and rejoin recovers", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 701}
		voice := &mockVoiceDiagBackend{
			mockVoiceBackend: mockVoiceBackend{status: CallStatusDisconnected},
			diag:             VoiceDiagnostics{ActiveLobbyID: 701},
		}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.OnLegacyLobbyInfo(true, "REC001", "1.1.1.1", 22023, "", 0, "Joined", true)
		ctrl.SetHostRoomVoiceEnabled(true)
		require.Eventually(t, func() bool {
			return ctrl.SnapshotViewState().CallStatus == CallStatusConnected
		}, 2*time.Second, 30*time.Millisecond)

		// Simulate underlying voice drop / detached call.
		voice.mu.Lock()
		voice.status = CallStatusDisconnected
		voice.diag.ActiveLobbyID = 0
		voice.mu.Unlock()

		ctrl.ManualLeave()
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.LobbyID == 0 && vs.CallStatus == CallStatusDisconnected
		}, 2*time.Second, 30*time.Millisecond)

		ctrl.ManualJoin()
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.LobbyID == 701 && vs.CallStatus == CallStatusConnected
		}, 2*time.Second, 30*time.Millisecond)
	})

	t.Run("lobby deleted triggers automatic rejoin", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 702}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.OnLegacyLobbyInfo(true, "DEL001", "1.1.1.1", 22023, "", 0, "Joined", true)
		ctrl.SetHostRoomVoiceEnabled(true)
		require.Eventually(t, func() bool {
			return ctrl.SnapshotViewState().LobbyID == 702 && ctrl.SnapshotViewState().CallStatus == CallStatusConnected
		}, 2*time.Second, 30*time.Millisecond)

		lobby.mu.Lock()
		lobby.nextLobbyID = 703
		lobby.mu.Unlock()
		lobby.triggerLobbyDeleted(702)

		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.LobbyID == 703 && vs.CallStatus == CallStatusConnected
		}, 2*time.Second, 30*time.Millisecond)
	})

	t.Run("in-flight join cancelled by ManualLeave does not leak lobby", func(t *testing.T) {
		startedCh := make(chan struct{})
		releaseCh := make(chan struct{})
		lobby := &mockLobbyBackend{
			loggedIn:      true,
			uid:           100,
			nextLobbyID:   704,
			joinStartedCh: startedCh,
			joinReleaseCh: releaseCh,
		}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.OnLegacyLobbyInfo(true, "CNC001", "1.1.1.1", 22023, "", 0, "Joined", true)
		ctrl.SetHostRoomVoiceEnabled(true)
		select {
		case <-startedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for in-flight lobby join to start")
		}
		assert.True(t, ctrl.SnapshotViewState().Joining)

		ctrl.ManualLeave()
		close(releaseCh)

		require.Eventually(t, func() bool {
			lobby.mu.Lock()
			defer lobby.mu.Unlock()
			return lobby.leaveCount >= 1 && lobby.lastLeftLobby == 704
		}, 2*time.Second, 30*time.Millisecond)

		vs := ctrl.SnapshotViewState()
		assert.Equal(t, uint64(0), vs.LobbyID)
		assert.False(t, vs.Joining)
		voice.mu.Lock()
		assert.Equal(t, 0, voice.startCount)
		voice.mu.Unlock()
	})

	t.Run("repeated StartCall failures rebuild lobby and recover", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 705}
		voice := &mockVoiceBackend{status: CallStatusDisconnected, startErr: errors.New("boom")}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.OnLegacyLobbyInfo(true, "ERR001", "1.1.1.1", 22023, "", 0, "Joined", true)
		ctrl.SetHostRoomVoiceEnabled(true)
		require.Eventually(t, func() bool {
			return ctrl.SnapshotViewState().LobbyID == 705 && ctrl.SnapshotViewState().LastError != ""
		}, 2*time.Second, 30*time.Millisecond)

		// Force retries past backoff until maxConsecutiveCallFails triggers lobby rebuild.
		base := time.Now().Add(time.Minute)
		for i := 0; i < maxConsecutiveCallFails; i++ {
			ctrl.reconcileMembership(base.Add(time.Duration(i)*time.Minute), true)
			ctrl.mu.Lock()
			lid := ctrl.activeLobbyID
			ctrl.mu.Unlock()
			if lid == 0 {
				break
			}
		}

		lobby.mu.Lock()
		assert.GreaterOrEqual(t, lobby.leaveCount, 1)
		lobby.nextLobbyID = 706
		lobby.mu.Unlock()

		voice.mu.Lock()
		voice.startErr = nil
		voice.mu.Unlock()

		ctrl.ManualJoin()
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.LobbyID == 706 && vs.CallStatus == CallStatusConnected && vs.LastError == ""
		}, 2*time.Second, 30*time.Millisecond)
	})
}

func TestControllerRateLimitBackoff(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, rateLimitErr: true}
	voice := &mockVoiceBackend{}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "RATE01", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().RateLimited
	}, 2*time.Second, 30*time.Millisecond)

	// Should not spam retries while backed off
	lobby.mu.Lock()
	countAtBackoff := lobby.joinCount
	lobby.mu.Unlock()
	time.Sleep(250 * time.Millisecond)
	lobby.mu.Lock()
	assert.Equal(t, countAtBackoff, lobby.joinCount)
	lobby.mu.Unlock()
}

func TestControllerWaitsForClientReady(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, notReady: true, uid: 100, nextLobbyID: 777}
	voice := &mockVoiceBackend{}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "WAIT01", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	time.Sleep(600 * time.Millisecond)
	lobby.mu.Lock()
	assert.Equal(t, 0, lobby.joinCount)
	lobby.notReady = false
	lobby.mu.Unlock()

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 777
	}, 2*time.Second, 30*time.Millisecond)
}

func TestControllerLocalPlayerNeverUnlinkedWhenLoggedIn(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 888}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Before lobby join, UnlinkedPlayers must remain empty even with players present.
	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "LINK01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Me", IsLocal: true},
		},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	vsBefore := ctrl.SnapshotViewState()
	assert.Empty(t, vsBefore.UnlinkedPlayers)

	// After joining lobby, even if Discord lobby member metadata is empty, local user auto-links.
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 888
	}, 2*time.Second, 30*time.Millisecond)

	lobby.mu.Lock()
	lobby.snap.Members = []LobbyMemberInfo{
		{UserID: 100, DisplayName: "DifferentDiscordName", Connected: true, Metadata: nil},
	}
	lobby.mu.Unlock()

	vsAfter := ctrl.SnapshotViewState()
	assert.Empty(t, vsAfter.UnlinkedPlayers)

	diag := ctrl.SnapshotDiagnostics()
	assert.Equal(t, uint64(100), diag.LocalDiscordUID)
	assert.Equal(t, uint64(888), diag.ActiveLobbyID)
	assert.Empty(t, diag.UnlinkedPlayers)
	assert.NotEmpty(t, diag.LobbySecretPrefix)
}

func TestControllerMetadataUpdatePreservesBothLobbyAndMemberMeta(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 999}
	voice := &mockVoiceBackend{}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "META01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "HostName", IsLocal: true},
		},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 999
	}, 2*time.Second, 30*time.Millisecond)

	// Update host config -> memberMeta must still be sent (not nil/empty).
	cfg := DefaultRoomConfig()
	cfg.MaxDistance = 8.5
	ctrl.UpdateHostRoomConfig(cfg)

	require.Eventually(t, func() bool {
		lobby.mu.Lock()
		defer lobby.mu.Unlock()
		return lobby.updateCount >= 1
	}, 3*time.Second, 50*time.Millisecond)

	lobby.mu.Lock()
	assert.Equal(t, "1", lobby.lastMember[MemberMetaClientID])
	assert.Equal(t, "HostName", lobby.lastMember[MemberMetaPlayerName])
	assert.NotEmpty(t, lobby.lastLobby[MetaKeyRoomConfig])
	prevUpdates := lobby.updateCount
	lobby.mu.Unlock()

	// Update member identity (player name change) -> lobbyMeta must still be preserved.
	snap2 := *snap
	snap2.Players = []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "RenamedHost", IsLocal: true},
	}
	ctrl.OnGameSnapshot(&snap2)

	require.Eventually(t, func() bool {
		lobby.mu.Lock()
		defer lobby.mu.Unlock()
		return lobby.updateCount > prevUpdates
	}, 3*time.Second, 50*time.Millisecond)

	lobby.mu.Lock()
	assert.Equal(t, "RenamedHost", lobby.lastMember[MemberMetaPlayerName])
	assert.NotEmpty(t, lobby.lastLobby[MetaKeyRoomConfig])
	lobby.mu.Unlock()
}

func TestComputeLobbySecretNormalizesTrailingSlash(t *testing.T) {
	s1 := ComputeLobbySecret("https://modofus.sabafly.net", 443, "1.2.3.4", 22023, "abcd")
	s2 := ComputeLobbySecret("https://modofus.sabafly.net/", 443, "1.2.3.4", 22023, "ABCD")
	assert.NotEmpty(t, s1)
	assert.Equal(t, s1, s2)
}

type mockVoiceDiagBackend struct {
	mockVoiceBackend
	diag VoiceDiagnostics
}

func (m *mockVoiceDiagBackend) DiagnosticInfo() VoiceDiagnostics {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.diag
	d.CallParticipants = append([]uint64(nil), m.diag.CallParticipants...)
	return d
}

func TestControllerShowsSelfAndFallbackParticipants(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 444}
	voice := &mockVoiceDiagBackend{
		mockVoiceBackend: mockVoiceBackend{status: CallStatusConnected},
		diag:             VoiceDiagnostics{ActiveLobbyID: 444, CallParticipants: []uint64{100, 300}},
	}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Even before cachedSnapshot exists, self and call participant fallback appear while connected.
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 444
	ctrl.mu.Unlock()

	vs := ctrl.SnapshotViewState()
	require.Len(t, vs.Participants, 2)
	assert.True(t, vs.Participants[0].IsSelf)
	assert.Equal(t, uint64(100), vs.Participants[0].UserID)
	assert.True(t, vs.Participants[0].IsVoiceActive)
	assert.False(t, vs.Participants[1].IsSelf)
	assert.Equal(t, uint64(300), vs.Participants[1].UserID)
	assert.True(t, vs.Participants[1].IsVoiceActive)

	// CallParticipants from a different lobby ID must not be merged into ViewState or Diagnostics.
	voice.mu.Lock()
	voice.diag.ActiveLobbyID = 999
	voice.diag.CallParticipants = []uint64{900}
	voice.mu.Unlock()

	vsMismatch := ctrl.SnapshotViewState()
	require.Len(t, vsMismatch.Participants, 1)
	assert.True(t, vsMismatch.Participants[0].IsSelf)
	assert.Equal(t, uint64(100), vsMismatch.Participants[0].UserID)

	diagMismatch := ctrl.SnapshotDiagnostics()
	assert.Empty(t, diagMismatch.Members)

	// Alone in a lobby with empty cachedSnapshot Members still shows self.
	ctrl.mu.Lock()
	ctrl.cachedSnapshot = &LobbyStateSnapshot{LobbyID: 444}
	ctrl.mu.Unlock()
	voice.mu.Lock()
	voice.diag.ActiveLobbyID = 444
	voice.diag.CallParticipants = nil
	voice.mu.Unlock()

	vsAlone := ctrl.SnapshotViewState()
	require.Len(t, vsAlone.Participants, 1)
	assert.True(t, vsAlone.Participants[0].IsSelf)
	assert.Equal(t, uint64(100), vsAlone.Participants[0].UserID)
}

func TestControllerSpeakingFilterHidesInaudibleUsers(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 601}
	voice := &mockVoiceBackend{
		status: CallStatusConnected,
		speaking: map[uint64]bool{
			100: true,
			200: true,
		},
	}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 601
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           601,
		VoiceParticipants: []uint64{100, 200},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Self", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "Mate", Metadata: map[string]string{MemberMetaClientID: "2"}},
		},
	}
	lobby.mu.Unlock()

	find := func(vs ViewState, uid uint64) ParticipantView {
		t.Helper()
		for _, p := range vs.Participants {
			if p.UserID == uid {
				return p
			}
		}
		t.Fatalf("participant %d not found", uid)
		return ParticipantView{}
	}

	step := func(snap *GameSnapshot) ViewState {
		ctrl.OnGameSnapshot(snap)
		ctrl.evaluateStep(time.Now())
		return ctrl.SnapshotViewState()
	}

	base := func(phase GamePhase, local, remote PlayerState, comms bool) *GameSnapshot {
		return &GameSnapshot{
			Version:        2,
			Connected:      true,
			LobbyCode:      "SPK001",
			Phase:          phase,
			CommsSabotaged: comms,
			LocalClientID:  1,
			LocalPlayerID:  0,
			Players:        []PlayerState{local, remote},
		}
	}

	// Audible proximity -> both self and remote highlight.
	vs := step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 1, Y: 0},
		false,
	))
	assert.True(t, find(vs, 100).IsSpeaking)
	assert.True(t, find(vs, 200).IsSpeaking)

	// Out of range -> remote hidden, self still lit.
	vs = step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 20, Y: 0},
		false,
	))
	assert.True(t, find(vs, 100).IsSpeaking)
	assert.False(t, find(vs, 200).IsSpeaking)

	// Dead speaker while local alive -> remote hidden.
	vs = step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 0.5, Y: 0, IsDead: true},
		false,
	))
	assert.False(t, find(vs, 200).IsSpeaking)

	// Vent speaker -> remote hidden.
	vs = step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 0.5, Y: 0, InVent: true},
		false,
	))
	assert.False(t, find(vs, 200).IsSpeaking)

	// Comms sabotage -> remote hidden.
	vs = step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 0.5, Y: 0},
		true,
	))
	assert.False(t, find(vs, 200).IsSpeaking)

	// Intro mute -> remote hidden.
	vs = step(base(PhaseIntro,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 0.5, Y: 0},
		false,
	))
	assert.False(t, find(vs, 200).IsSpeaking)

	// Meeting audible -> remote lit; local mute hides remote.
	vs = step(base(PhaseMeeting,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate"},
		false,
	))
	assert.True(t, find(vs, 200).IsSpeaking)
	ctrl.SetUserLocalMute(200, true)
	vs = step(base(PhaseMeeting,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate"},
		false,
	))
	assert.False(t, find(vs, 200).IsSpeaking)
	ctrl.SetUserLocalMute(200, false)

	// 0% user volume -> remote hidden.
	ctrl.SetUserVolume(200, 0)
	vs = step(base(PhaseMeeting,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", IsLocal: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate"},
		false,
	))
	assert.False(t, find(vs, 200).IsSpeaking)
	ctrl.SetUserVolume(200, 100)

	// Ghost-to-ghost -> remote lit.
	vs = step(base(PhaseTasks,
		PlayerState{ClientID: 1, PlayerID: 0, Name: "Me", X: 0, Y: 0, IsLocal: true, IsDead: true},
		PlayerState{ClientID: 2, PlayerID: 1, Name: "Mate", X: 50, Y: 50, IsDead: true},
		false,
	))
	assert.True(t, find(vs, 200).IsSpeaking)

	// Self mute hides self; self deafen hides both self and remote.
	voice.SetSelfMute(true)
	vs = ctrl.SnapshotViewState()
	assert.False(t, find(vs, 100).IsSpeaking)
	assert.True(t, find(vs, 200).IsSpeaking)
	voice.SetSelfMute(false)
	voice.SetSelfDeaf(true)
	vs = ctrl.SnapshotViewState()
	assert.False(t, find(vs, 100).IsSpeaking)
	assert.False(t, find(vs, 200).IsSpeaking)
}

func TestControllerGhostVisibilityTurnDelayAndLocalGhost(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 602}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 602
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           602,
		VoiceParticipants: []uint64{100, 200, 300},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Self", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "Alpha", Metadata: map[string]string{MemberMetaClientID: "2"}},
			{UserID: 300, DisplayName: "Beta", Metadata: map[string]string{MemberMetaClientID: "3"}},
		},
	}
	lobby.mu.Unlock()
	ctrl.evaluateStep(time.Now())

	makeSnap := func(phase GamePhase, localDead, alphaDead, betaDead bool) *GameSnapshot {
		return &GameSnapshot{
			Version:       2,
			Connected:     true,
			LobbyCode:     "GHST01",
			Phase:         phase,
			LocalClientID: 1,
			LocalPlayerID: 0,
			Players: []PlayerState{
				{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true, IsDead: localDead},
				{ClientID: 2, PlayerID: 1, Name: "Alpha", IsDead: alphaDead},
				{ClientID: 3, PlayerID: 2, Name: "Beta", IsDead: betaDead},
			},
		}
	}
	orderOf := func(vs ViewState) []uint64 {
		ids := make([]uint64, len(vs.Participants))
		for i, p := range vs.Participants {
			ids[i] = p.UserID
		}
		return ids
	}
	ghostMap := func(vs ViewState) map[uint64]bool {
		m := make(map[uint64]bool, len(vs.Participants))
		for _, p := range vs.Participants {
			m[p.UserID] = p.DisplayAsGhost
		}
		return m
	}

	// Tasks 1: Alpha dies mid-turn while local is alive -> still shown alive.
	ctrl.OnGameSnapshot(makeSnap(PhaseTasks, false, true, false))
	vs := ctrl.SnapshotViewState()
	baseOrder := orderOf(vs)
	gm := ghostMap(vs)
	assert.False(t, gm[100])
	assert.False(t, gm[200])
	assert.False(t, gm[300])

	// Meeting 1: Alpha is revealed as ghost; card order stays fixed.
	ctrl.OnGameSnapshot(makeSnap(PhaseMeeting, false, true, false))
	vs = ctrl.SnapshotViewState()
	assert.Equal(t, baseOrder, orderOf(vs))
	gm = ghostMap(vs)
	assert.True(t, gm[200])
	assert.False(t, gm[300])

	// Exile: Beta voted out -> still hidden during Exile animation.
	ctrl.OnGameSnapshot(makeSnap(PhaseExile, false, true, true))
	gm = ghostMap(ctrl.SnapshotViewState())
	assert.True(t, gm[200])
	assert.False(t, gm[300])

	// Tasks 2: Beta revealed as ghost upon entering next Tasks turn.
	ctrl.OnGameSnapshot(makeSnap(PhaseTasks, false, true, true))
	vs = ctrl.SnapshotViewState()
	assert.Equal(t, baseOrder, orderOf(vs))
	gm = ghostMap(vs)
	assert.True(t, gm[200])
	assert.True(t, gm[300])

	// Lobby resets ghost state.
	ctrl.OnGameSnapshot(makeSnap(PhaseLobby, false, false, false))
	gm = ghostMap(ctrl.SnapshotViewState())
	assert.False(t, gm[100])
	assert.False(t, gm[200])
	assert.False(t, gm[300])

	// Local player becomes ghost in Tasks -> immediately sees self and newly dead Alpha as ghosts.
	ctrl.OnGameSnapshot(makeSnap(PhaseTasks, true, true, false))
	gm = ghostMap(ctrl.SnapshotViewState())
	assert.True(t, gm[100])
	assert.True(t, gm[200])
	assert.False(t, gm[300])
}

func TestControllerPropagatesPaletteColorsAndNames(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 603}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 603
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           603,
		VoiceParticipants: []uint64{100, 200, 300},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "SelfDiscord", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "ModDiscord", Metadata: map[string]string{MemberMetaClientID: "2"}},
			{UserID: 300, DisplayName: "UnlinkedDiscord"},
		},
	}
	lobby.mu.Unlock()
	ctrl.evaluateStep(time.Now())

	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "COLR01",
		Phase:         PhaseLobby,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "SelfInGame", ColorID: 0, BodyColor: "#C51111", ShadowColor: "#7A0838", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "ModMate", ColorID: 25, BodyColor: "#AA33FF", ShadowColor: "#551188"},
		},
	})

	vs := ctrl.SnapshotViewState()
	require.Len(t, vs.Participants, 3)
	byID := make(map[uint64]ParticipantView, len(vs.Participants))
	for _, p := range vs.Participants {
		byID[p.UserID] = p
	}

	assert.True(t, byID[200].IsLinked)
	assert.Equal(t, "ModMate", byID[200].InGameName)
	assert.Equal(t, "ModDiscord", byID[200].DisplayName)
	assert.Equal(t, 25, byID[200].ColorID)
	assert.Equal(t, "#AA33FF", byID[200].BodyColorHex)
	assert.Equal(t, "#551188", byID[200].ShadowColorHex)

	assert.False(t, byID[300].IsLinked)
	assert.Equal(t, -1, byID[300].ColorID)
	assert.Empty(t, byID[300].InGameName)
	assert.Empty(t, byID[300].BodyColorHex)
}

func TestControllerHostConfigInMemberMetaSurvivesNonHostOverwrite(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 604}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	hostCfg := DefaultRoomConfig()
	hostCfg.MaxDistance = 9.25
	hostCfg.DebugMode = true
	hostMeta := EncodeLobbyMetadata(hostCfg, 200)
	hostMeta[MemberMetaClientID] = "2"

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 604
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           604,
		Metadata:          map[string]string{}, // wiped or overwritten shared lobby metadata
		VoiceParticipants: []uint64{100, 200},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Guest", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "Host", Metadata: hostMeta},
		},
	}
	lobby.mu.Unlock()

	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "HMETA1",
		HostClientID:  2,
		LocalClientID: 1,
		Phase:         PhaseLobby,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Host"},
		},
	})
	ctrl.evaluateStep(time.Now())

	vs := ctrl.SnapshotViewState()
	assert.True(t, vs.HostVerified)
	assert.InDelta(t, 9.25, vs.ActiveConfig.MaxDistance, 0.001)
	assert.True(t, vs.ActiveConfig.DebugMode)
}

func TestControllerV2DisconnectedIgnoresLegacyAndFailsClosed(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 605}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 605
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           605,
		VoiceParticipants: []uint64{100, 200, 300},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Self", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "Mate", Metadata: map[string]string{MemberMetaClientID: "2"}},
			{UserID: 300, DisplayName: "MutedMate", Metadata: map[string]string{MemberMetaClientID: "3"}},
		},
	}
	lobby.mu.Unlock()
	ctrl.SetUserLocalMute(300, true)

	// Feed v2 connected snapshot then v2 disconnected snapshot.
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "V2ONLY",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseTasks,
		LocalClientID: 1,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Mate"},
		},
	})
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:   2,
		Connected: false,
	})
	// Legacy room info after v2 session was seen must be ignored.
	ctrl.OnLegacyLobbyInfo(true, "LEG123", "10.0.0.2", 22023, "", 0, "Joined", true)

	ctrl.mu.Lock()
	_, secret, _, _, _, _ := ctrl.desiredRoomSessionLocked(time.Now())
	ctrl.mu.Unlock()
	assert.Empty(t, secret, "legacy room must not override disconnected v2 session")

	// IPC stall/disconnect must fail closed while preserving manual mute reason.
	ctrl.OnIPCConnectionChanged(false)
	ctrl.evaluateStep(time.Now())

	voice.mu.Lock()
	t200 := voice.lastTargets[200]
	t300 := voice.lastTargets[300]
	voice.mu.Unlock()
	assert.True(t, t200.Muted)
	assert.Equal(t, "ipc_stale", t200.Reason)
	assert.True(t, t300.Muted)
	assert.Equal(t, "manual_mute", t300.Reason)
}

func TestControllerManualLeaveOnlyBlocksSameRoom(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 606}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "ROOMAA", "10.0.0.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 606
	}, 2*time.Second, 30*time.Millisecond)

	ctrl.ManualLeave()
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 0
	}, 2*time.Second, 30*time.Millisecond)

	// Same room must remain manually disconnected.
	ctrl.OnLegacyLobbyInfo(true, "ROOMAA", "10.0.0.1", 22023, "", 0, "Joined", true)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, uint64(0), ctrl.SnapshotViewState().LobbyID)

	// Switching to a different room resets decision and stays off until enabled.
	lobby.mu.Lock()
	lobby.nextLobbyID = 607
	lobby.mu.Unlock()
	ctrl.OnLegacyLobbyInfo(true, "ROOMBB", "10.0.0.1", 22023, "", 0, "Joined", true)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, uint64(0), ctrl.SnapshotViewState().LobbyID)

	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 607
	}, 2*time.Second, 30*time.Millisecond)
}

func TestControllerManualLeavePreservesRevealedDeadPlayers(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 608}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 608
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           608,
		VoiceParticipants: []uint64{100, 200},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Self", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "Alpha", Metadata: map[string]string{MemberMetaClientID: "2"}},
		},
	}
	lobby.mu.Unlock()

	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "KEEPGH",
		Phase:         PhaseMeeting,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Alpha", IsDead: true},
		},
	})
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "KEEPGH",
		Phase:         PhaseTasks,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Alpha", IsDead: true},
		},
	})
	ctrl.ManualLeave()

	ctrl.mu.Lock()
	revealed := ctrl.revealedDeadPlayers[1]
	ctrl.mu.Unlock()
	assert.True(t, revealed, "ManualLeave mid-game must preserve revealedDeadPlayers")
}

func TestControllerPendingHostConfigRetriesAfterUpdateError(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 609, updateErr: errors.New("temp fail")}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "RETRY1",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true},
		},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 609
	ctrl.currentSecret = ComputeLobbySecret(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	ctrl.lastSentMemberMeta = encodeLocalMemberMeta(snap)
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           609,
		Members:           []LobbyMemberInfo{{UserID: 100, DisplayName: "Host", Metadata: encodeLocalMemberMeta(snap)}},
		VoiceParticipants: []uint64{100},
	}
	lobby.mu.Unlock()

	cfg := DefaultRoomConfig()
	cfg.MaxDistance = 11.5
	ctrl.UpdateHostRoomConfig(cfg)

	// First attempt fails -> pendingHostCfg must remain staged.
	ctrl.reconcileMembership(time.Now().Add(hostConfigDebounce+time.Second), false)
	ctrl.mu.Lock()
	require.NotNil(t, ctrl.pendingHostCfg)
	assert.InDelta(t, 11.5, ctrl.pendingHostCfg.MaxDistance, 0.001)
	assert.False(t, ctrl.hostUpdateInFlight)
	ctrl.mu.Unlock()

	// Subsequent attempt succeeds -> pendingHostCfg clears and memberMeta carries new config.
	lobby.mu.Lock()
	lobby.updateErr = nil
	lobby.mu.Unlock()
	ctrl.reconcileMembership(time.Now().Add(2*hostConfigDebounce+2*time.Second), false)
	ctrl.mu.Lock()
	assert.Nil(t, ctrl.pendingHostCfg)
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	assert.Equal(t, 2, lobby.updateCount)
	assert.Contains(t, lobby.lastMember[MetaKeyRoomConfig], "11.5")
	lobby.mu.Unlock()
}

func TestControllerSnapshotsDoNotMutateSharedMapper(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 611}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 611
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{
		LobbyID:           611,
		VoiceParticipants: []uint64{100, 200},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "Self", Metadata: map[string]string{}},
			{UserID: 200, DisplayName: "Mate", Metadata: map[string]string{MemberMetaClientID: "2"}},
		},
	}
	lobby.mu.Unlock()
	ctrl.mapper.SyncMembers(lobby.snap.Members)

	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "RONLY1",
		Phase:         PhaseLobby,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Mate"},
		},
	})

	_ = ctrl.SnapshotViewState()
	_ = ctrl.SnapshotDiagnostics()

	ctrl.mapper.mu.RLock()
	localUID := ctrl.mapper.localUID
	localCID := ctrl.mapper.localClientID
	lastLen := len(ctrl.mapper.lastResolved)
	ctrl.mapper.mu.RUnlock()
	assert.Equal(t, uint64(0), localUID)
	assert.Equal(t, 0, localCID)
	assert.Equal(t, 0, lastLen)
}

func TestControllerLeaveRetriesOnFailure(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 612, failLeaves: 1, leaveErr: errors.New("leave transient")}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 612
	ctrl.mu.Unlock()

	ctrl.leaveActiveLobbyAndCall()
	assert.Contains(t, ctrl.SnapshotViewState().LastError, "leave transient")

	require.Eventually(t, func() bool {
		lobby.mu.Lock()
		done := lobby.leaveCount == 2 && lobby.lastLeftLobby == 612
		lobby.mu.Unlock()
		return done && ctrl.SnapshotViewState().LastError == ""
	}, 3*time.Second, 50*time.Millisecond)
}

type callbackCaptureLobbyBackend struct {
	mockLobbyBackend
	pendingJoinCbs   []func(lobbyID uint64, err error)
	pendingUpdateCbs []func(err error)
}

func (m *callbackCaptureLobbyBackend) CreateOrJoinProximityLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
	m.mu.Lock()
	m.joinCount++
	m.lastSecret = secret
	m.pendingJoinCbs = append(m.pendingJoinCbs, cb)
	m.mu.Unlock()
}

func (m *callbackCaptureLobbyBackend) UpdateProximityLobbyMetadata(lobbyID uint64, secret string, lobbyMeta, memberMeta map[string]string, cb func(err error)) {
	m.mu.Lock()
	m.updateCount++
	m.pendingUpdateCbs = append(m.pendingUpdateCbs, cb)
	m.mu.Unlock()
}

func TestControllerStaleJoinAttemptIgnored(t *testing.T) {
	lobby := &callbackCaptureLobbyBackend{mockLobbyBackend: mockLobbyBackend{loggedIn: true, uid: 100}}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "ATT001", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	t0 := time.Now()
	ctrl.reconcileMembership(t0, true)
	// Expire first attempt and start a retry.
	ctrl.reconcileMembership(t0.Add(joiningTimeout+time.Second), true)

	lobby.mu.Lock()
	require.Len(t, lobby.pendingJoinCbs, 2)
	cb1 := lobby.pendingJoinCbs[0]
	cb2 := lobby.pendingJoinCbs[1]
	lobby.mu.Unlock()

	// Stale first failure must not clear retry joiningSecret or set LastError.
	cb1(0, errors.New("stale join failure"))
	vs := ctrl.SnapshotViewState()
	assert.True(t, vs.Joining)
	assert.Empty(t, vs.LastError)

	// Second attempt succeeds with lobby 902.
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{LobbyID: 902, Members: []LobbyMemberInfo{{UserID: 100}}}
	lobby.mu.Unlock()
	cb2(902, nil)
	assert.Equal(t, uint64(902), ctrl.SnapshotViewState().LobbyID)
}

func TestControllerManualJoinRebuildsAfterRepeatedCallFailures(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 801}
	voice := &mockVoiceBackend{status: CallStatusDisconnected, startErr: errors.New("boom")}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "MAN001", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	t0 := time.Now()
	ctrl.reconcileMembership(t0, true)
	assert.Equal(t, uint64(801), ctrl.SnapshotViewState().LobbyID)

	for i := 1; i <= maxConsecutiveCallFails; i++ {
		ctrl.reconcileMembership(t0.Add(time.Duration(i)*time.Minute), false)
	}
	lobby.mu.Lock()
	assert.GreaterOrEqual(t, lobby.leaveCount, 1)
	lobby.nextLobbyID = 802
	lobby.mu.Unlock()

	voice.mu.Lock()
	voice.startErr = nil
	voice.mu.Unlock()

	// Without calling ManualJoin again, the opted-in room still rebuilds.
	ctrl.reconcileMembership(t0.Add(10*time.Minute), false)
	assert.Equal(t, uint64(802), ctrl.SnapshotViewState().LobbyID)
	// Next reconcile step starts the voice call on the rebuilt lobby.
	ctrl.reconcileMembership(t0.Add(10*time.Minute), false)
	assert.Equal(t, CallStatusConnected, ctrl.SnapshotViewState().CallStatus)
}

func TestControllerStaleMetadataCallbackIgnoredAfterLeave(t *testing.T) {
	lobby := &callbackCaptureLobbyBackend{mockLobbyBackend: mockLobbyBackend{loggedIn: true, uid: 100}}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "MET001", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.SetHostRoomVoiceEnabled(true)
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{LobbyID: 910, Members: []LobbyMemberInfo{{UserID: 100}}}
	lobby.mu.Unlock()
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 910
	ctrl.isLocalHost = true
	ctrl.currentSecret = ComputeLobbySecret("", 0, "1.1.1.1", 22023, "MET001")
	ctrl.mu.Unlock()

	cfg := DefaultRoomConfig()
	cfg.MaxDistance = 9.0
	ctrl.SetDefaultHostConfig(cfg)
	ctrl.reconcileMembership(time.Now().Add(hostConfigDebounce+time.Second), false)

	lobby.mu.Lock()
	cbs := append(([]func(err error))(nil), lobby.pendingUpdateCbs...)
	lobby.mu.Unlock()
	require.Len(t, cbs, 1)
	updateCb := cbs[0]

	ctrl.ManualLeave()
	updateCb(errors.New("stale metadata failure"))
	assert.Empty(t, ctrl.SnapshotViewState().LastError)
}

func TestControllerPendingForceDoesNotOverrideManualLeave(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 920}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "FRC001", "1.1.1.1", 22023, "", 0, "Joined", true)
	ctrl.ManualLeave()
	ctrl.reconcileMembership(time.Now(), true)
	lobby.mu.Lock()
	assert.Equal(t, 0, lobby.joinCount)
	lobby.mu.Unlock()
}

type blockAwareMockLobby struct {
	mockLobbyBackend
	blocked []uint64
	cb      func()
}

func (m *blockAwareMockLobby) BlockedUserIDs() []uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]uint64(nil), m.blocked...)
}

func (m *blockAwareMockLobby) AddBlockListChangedCallback(cb func()) int {
	m.mu.Lock()
	m.cb = cb
	m.mu.Unlock()
	return 1
}

func (m *blockAwareMockLobby) RemoveBlockListChangedCallback(id int) {}

func TestControllerBiDirectionalBlockMuting(t *testing.T) {
	lobby := &blockAwareMockLobby{
		mockLobbyBackend: mockLobbyBackend{
			loggedIn: true,
			uid:      100,
			snap: &LobbyStateSnapshot{
				LobbyID:           950,
				VoiceParticipants: []uint64{100, 200, 300},
				Members: []LobbyMemberInfo{
					{UserID: 100, DisplayName: "Self"},
					{UserID: 200, DisplayName: "BlockedByMe"},
					{UserID: 300, DisplayName: "BlockedMe", Metadata: map[string]string{MemberMetaMuteList: "100"}},
				},
			},
		},
		blocked: []uint64{200},
	}
	voice := &mockVoiceBackend{
		status:   CallStatusConnected,
		speaking: map[uint64]bool{200: true, 300: true},
	}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 950
	ctrl.mu.Unlock()
	ctrl.OnGameSnapshot(&GameSnapshot{Version: 2, Connected: true, LobbyCode: "BLKMUT", Phase: PhaseLobby})
	ctrl.evaluateStep(time.Now())

	voice.mu.Lock()
	t200 := voice.lastTargets[200]
	t300 := voice.lastTargets[300]
	voice.mu.Unlock()
	assert.True(t, t200.Muted)
	assert.Equal(t, "blocked", t200.Reason)
	assert.True(t, t300.Muted)
	assert.Equal(t, "blocked_remote", t300.Reason)

	vs := ctrl.SnapshotViewState()
	byID := make(map[uint64]ParticipantView, len(vs.Participants))
	for _, p := range vs.Participants {
		byID[p.UserID] = p
	}
	assert.True(t, byID[200].IsBlockedByLocal)
	assert.False(t, byID[200].IsSpeaking)
	assert.False(t, byID[300].IsBlockedByLocal, "remote block must not leak to UI")
	assert.False(t, byID[300].IsSpeaking)
}

func TestControllerLauncherVersionMismatchWarning(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 613}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	setHostMeta := func(hostVer string) {
		hostMeta := EncodeLobbyMetadata(DefaultRoomConfig(), 200)
		hostMeta[MemberMetaClientID] = "2"
		if hostVer != "" {
			hostMeta[MemberMetaLauncherVersion] = hostVer
		}
		lobby.mu.Lock()
		lobby.snap = &LobbyStateSnapshot{
			LobbyID:           613,
			VoiceParticipants: []uint64{100, 200},
			Members: []LobbyMemberInfo{
				{UserID: 100, DisplayName: "Guest", Metadata: map[string]string{MemberMetaClientID: "1"}},
				{UserID: 200, DisplayName: "Host", Metadata: hostMeta},
			},
		}
		lobby.mu.Unlock()
	}

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 613
	ctrl.mu.Unlock()
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "VER001",
		HostClientID:  2,
		LocalClientID: 1,
		Phase:         PhaseLobby,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Host"},
		},
	})

	// Matching version -> no warning
	ctrl.SetLauncherVersion("v1.6.0")
	setHostMeta("v1.6.0")
	ctrl.evaluateStep(time.Now())
	vs := ctrl.SnapshotViewState()
	assert.False(t, vs.LauncherVersionMismatch)
	assert.Equal(t, "v1.6.0", vs.HostLauncherVersion)
	assert.Equal(t, "v1.6.0", vs.LocalLauncherVersion)

	// Mismatched version -> warning set
	setHostMeta("v1.6.1")
	ctrl.evaluateStep(time.Now())
	vs = ctrl.SnapshotViewState()
	assert.True(t, vs.LauncherVersionMismatch)
	assert.Equal(t, "v1.6.1", vs.HostLauncherVersion)

	// Legacy host without launcher_ver -> warning set with empty HostLauncherVersion
	setHostMeta("")
	ctrl.evaluateStep(time.Now())
	vs = ctrl.SnapshotViewState()
	assert.True(t, vs.LauncherVersionMismatch)
	assert.Empty(t, vs.HostLauncherVersion)

	// Local dev build skips mismatch warning
	ctrl.SetLauncherVersion("(devel)")
	setHostMeta("v1.6.1")
	ctrl.evaluateStep(time.Now())
	vs = ctrl.SnapshotViewState()
	assert.False(t, vs.LauncherVersionMismatch)
	assert.Empty(t, vs.LocalLauncherVersion)
	assert.Equal(t, "v1.6.1", vs.HostLauncherVersion)
}

func TestControllerRoomVCDefaultsOffUntilHostEnables(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 960}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	rv := newMockRoomVoiceBackend()
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "DEF001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)

	// Before settle delay, host prompt is not shown yet.
	vs := ctrl.SnapshotViewState()
	assert.False(t, vs.RoomVCEnabled)
	assert.False(t, vs.ConnectedToVCRoom)
	assert.False(t, vs.CanReconnectVC)
	assert.False(t, vs.NeedsHostEnablePrompt)

	// After settle delay, host prompt appears and no Discord lobby is created yet.
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().NeedsHostEnablePrompt
	}, 2*time.Second, 30*time.Millisecond)
	lobby.mu.Lock()
	assert.Equal(t, 0, lobby.joinCount)
	lobby.mu.Unlock()

	// Dismiss keeps VC off and hides prompt.
	ctrl.DismissHostEnablePrompt()
	vs = ctrl.SnapshotViewState()
	assert.False(t, vs.NeedsHostEnablePrompt)
	assert.False(t, vs.RoomVCEnabled)
	assert.False(t, vs.ConnectedToVCRoom)
	assert.False(t, vs.CanReconnectVC)

	// Enabling VC notifies server and joins Discord lobby.
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		setCount := rv.setCount
		lastEnabled := rv.lastSetReq.enabled
		rv.mu.Unlock()
		return ctrl.SnapshotViewState().LobbyID == 960 && setCount >= 1 && lastEnabled
	}, 2*time.Second, 30*time.Millisecond)
	vs = ctrl.SnapshotViewState()
	assert.True(t, vs.RoomVCEnabled)
	assert.True(t, vs.UserOptedIn)
	assert.True(t, vs.ConnectedToVCRoom)
	assert.False(t, vs.NeedsHostEnablePrompt)
	assert.False(t, vs.CanReconnectVC)
}

func TestControllerHostDisableRoomVCDisconnectsAndNotifiesServer(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "OFF001")
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 961}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	rv := newMockRoomVoiceBackend()
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "OFF001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		enabled := r != nil && r.enabled
		rv.mu.Unlock()
		return ctrl.SnapshotViewState().LobbyID == 961 && enabled
	}, 2*time.Second, 30*time.Millisecond)

	// Host turns VC off -> disconnects locally and disables room state on server.
	ctrl.SetHostRoomVoiceEnabled(false)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		disabled := r != nil && !r.enabled
		lastEnabled := rv.lastSetReq.enabled
		rv.mu.Unlock()
		return disabled && !lastEnabled
	}, 2*time.Second, 30*time.Millisecond)

	vs := ctrl.SnapshotViewState()
	assert.Equal(t, uint64(0), vs.LobbyID)
	assert.False(t, vs.RoomVCEnabled)
	assert.False(t, vs.ConnectedToVCRoom)
	assert.False(t, vs.CanReconnectVC)

	// Exiting game while VC is enabled must leave the session WITHOUT disabling room VC.
	// Keep a second guest session registered so the room stays alive after host exits.
	_, err := rv.JoinRoomVoiceSession(roomKey, 2, 1, "")
	require.NoError(t, err)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		enabled := r != nil && r.enabled
		rv.mu.Unlock()
		return enabled
	}, 2*time.Second, 30*time.Millisecond)

	rv.mu.Lock()
	setCountBeforeExit := rv.setCount
	leaveCountBeforeExit := rv.leaveCount
	rv.mu.Unlock()
	ctrl.OnGameExited()
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.leaveCount > leaveCountBeforeExit
	}, 2*time.Second, 20*time.Millisecond)
	rv.mu.Lock()
	assert.Equal(t, setCountBeforeExit, rv.setCount)
	require.NotNil(t, rv.rooms[roomKey])
	assert.True(t, rv.rooms[roomKey].enabled)
	rv.mu.Unlock()
}

func TestControllerGuestPromptsOnVCEnabledRoomAndRespectsChoice(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "GST001")
	rv := newMockRoomVoiceBackend()
	rv.presetEnabled(roomKey, true, 2)

	// First verify logged-out guest still detects VC-enabled room and sees prompt/login bar.
	loggedOutLobby := &mockLobbyBackend{loggedIn: false, uid: 0, nextLobbyID: 962}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(loggedOutLobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	guestSnap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "GST001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  2,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Host"},
		},
	}
	ctrl.OnGameSnapshot(guestSnap)
	require.Eventually(t, func() bool {
		vs := ctrl.SnapshotViewState()
		return vs.RoomVCEnabled && !vs.NeedsGuestJoinPrompt && vs.CanReconnectVC && !vs.ConnectedToVCRoom && !vs.DiscordLoggedIn
	}, 2*time.Second, 30*time.Millisecond)

	// Declining hides prompt and exposes minimal reconnect bar.
	ctrl.DeclineRoomVoice()
	vs := ctrl.SnapshotViewState()
	assert.False(t, vs.NeedsGuestJoinPrompt)
	assert.False(t, vs.ConnectedToVCRoom)
	assert.True(t, vs.CanReconnectVC)

	// Accepting while logged in joins Discord lobby; leaving returns to reconnect bar.
	loggedOutLobby.mu.Lock()
	loggedOutLobby.loggedIn = true
	loggedOutLobby.uid = 100
	loggedOutLobby.mu.Unlock()
	ctrl.AcceptRoomVoice()
	require.Eventually(t, func() bool {
		vs := ctrl.SnapshotViewState()
		return vs.LobbyID == 962 && vs.ConnectedToVCRoom && !vs.CanReconnectVC
	}, 2*time.Second, 30*time.Millisecond)

	ctrl.ManualLeave()
	vs = ctrl.SnapshotViewState()
	assert.Equal(t, uint64(0), vs.LobbyID)
	assert.False(t, vs.ConnectedToVCRoom)
	assert.True(t, vs.CanReconnectVC)
	assert.False(t, vs.NeedsGuestJoinPrompt)
}

func TestControllerUnconnectedPlayersIncludedInParticipantsGrid(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 963}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "GRID01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseTasks,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "Self", ColorID: 0, BodyColor: "#C51111", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "Zoe", ColorID: 1, BodyColor: "#132ED1"},
			{ClientID: 3, PlayerID: 2, Name: "Amy", ColorID: 2, BodyColor: "#117F2D", IsDead: true},
			{ClientID: 4, PlayerID: 3, Name: "Left", ColorID: 3, Disconnected: true},
		},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	lobbySnap := &LobbyStateSnapshot{
		LobbyID:           963,
		VoiceParticipants: []uint64{100, 200},
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "SelfDiscord", Metadata: map[string]string{MemberMetaClientID: "1"}},
			{UserID: 200, DisplayName: "ZoeDiscord", Metadata: map[string]string{MemberMetaClientID: "2"}},
		},
	}
	lobby.mu.Lock()
	lobby.snap = lobbySnap
	lobby.mu.Unlock()
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 963
	ctrl.cachedSnapshot = lobbySnap
	ctrl.mu.Unlock()
	ctrl.evaluateStep(time.Now())

	vs := ctrl.SnapshotViewState()
	require.True(t, vs.ConnectedToVCRoom)
	require.Len(t, vs.Participants, 3)

	// Self -> Connected remote -> Unconnected in-game player (disconnected skipped).
	assert.True(t, vs.Participants[0].IsSelf)
	assert.True(t, vs.Participants[0].IsConnectedToVC)
	assert.Equal(t, 1, vs.Participants[0].ClientID)

	assert.False(t, vs.Participants[1].IsSelf)
	assert.True(t, vs.Participants[1].IsConnectedToVC)
	assert.Equal(t, uint64(200), vs.Participants[1].UserID)
	assert.Equal(t, 2, vs.Participants[1].ClientID)

	assert.False(t, vs.Participants[2].IsSelf)
	assert.False(t, vs.Participants[2].IsConnectedToVC)
	assert.Equal(t, uint64(0), vs.Participants[2].UserID)
	assert.Equal(t, 3, vs.Participants[2].ClientID)
	assert.Equal(t, 2, vs.Participants[2].PlayerID)
	assert.Equal(t, "Amy", vs.Participants[2].InGameName)
	assert.Equal(t, "#117F2D", vs.Participants[2].BodyColorHex)
	assert.False(t, vs.Participants[2].DisplayAsGhost, "death must not spoil before next turn")

	// Meeting reveals Amy's ghost status on her unconnected card.
	snapMeeting := *snap
	snapMeeting.Phase = PhaseMeeting
	ctrl.OnGameSnapshot(&snapMeeting)
	vs = ctrl.SnapshotViewState()
	require.Len(t, vs.Participants, 3)
	assert.True(t, vs.Participants[2].DisplayAsGhost)
}

func TestControllerMuteListIntersectionAndMemberJoinRefresh(t *testing.T) {
	lobby := &blockAwareMockLobby{
		mockLobbyBackend: mockLobbyBackend{
			loggedIn:    true,
			uid:         100,
			nextLobbyID: 970,
			snap: &LobbyStateSnapshot{
				LobbyID:           970,
				VoiceParticipants: []uint64{100},
				Members: []LobbyMemberInfo{
					{UserID: 100, DisplayName: "Self", Metadata: map[string]string{MemberMetaClientID: "1"}},
				},
			},
		},
		blocked: []uint64{200, 999}, // 999 is outside the lobby; 200 joins later.
	}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "MUTE01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Self", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 970
	ctrl.currentSecret = ComputeLobbySecret("", 0, "10.0.0.1", 22023, "MUTE01")
	ctrl.mu.Unlock()

	// Initial sync with only Self in lobby must NOT emit non-lobby blocked UIDs.
	ctrl.reconcileMembership(time.Now().Add(memberMetaDebounce+time.Second), false)
	lobby.mu.Lock()
	assert.Empty(t, lobby.lastMember[MemberMetaMuteList])
	lobby.mu.Unlock()

	// Blocked user 200 joins live lobby snapshot -> mute_list emits ONLY 200 (never 999).
	lobby.mu.Lock()
	lobby.snap.Members = append(lobby.snap.Members, LobbyMemberInfo{UserID: 200, DisplayName: "BlockedMate"})
	lobby.mu.Unlock()
	t1 := time.Now().Add(2 * memberMetaDebounce)
	ctrl.reconcileMembership(t1, false)
	ctrl.reconcileMembership(t1.Add(memberMetaDebounce+time.Second), false)
	lobby.mu.Lock()
	assert.Equal(t, "200", lobby.lastMember[MemberMetaMuteList])
	lobby.mu.Unlock()
}

type blockingRoomVoiceBackend struct {
	mu         sync.Mutex
	started    chan struct{}
	release    chan struct{}
	leftTokens chan string
	resp       RoomVoiceState
}

func (b *blockingRoomVoiceBackend) JoinRoomVoiceSession(roomKey string, clientID, hostClientID int, joinNonce string) (RoomVoiceState, error) {
	b.mu.Lock()
	started := b.started
	release := b.release
	resp := b.resp
	resp.RoomKey = roomKey
	b.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return resp, nil
}

func (b *blockingRoomVoiceBackend) UpdateRoomVoiceSession(roomKey, token string, clientID, hostClientID int) (RoomVoiceState, error) {
	return RoomVoiceState{RoomKey: roomKey}, nil
}

func (b *blockingRoomVoiceBackend) LeaveRoomVoiceSession(roomKey, token string) error {
	b.mu.Lock()
	ch := b.leftTokens
	b.mu.Unlock()
	if ch != nil {
		ch <- token
	}
	return nil
}

func (b *blockingRoomVoiceBackend) SetRoomVoiceState(roomKey, token string, enabled bool) (RoomVoiceState, error) {
	return RoomVoiceState{RoomKey: roomKey, Enabled: enabled}, nil
}

func (b *blockingRoomVoiceBackend) SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(RoomVoiceState)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestControllerStaleJoinSessionDoesNotDisconnectNewRoom(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	leftTokens := make(chan string, 4)
	rv := &blockingRoomVoiceBackend{
		started:    started,
		release:    release,
		leftTokens: leftTokens,
		resp:       RoomVoiceState{SessionToken: "stale-tok", Enabled: false, Version: 1},
	}
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 971}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	roomASnap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "ROOMA1",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  2,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(roomASnap)
	ctrl.reconcileMembership(time.Now(), true)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Room A session join to start")
	}

	// Switch to Room B and join as host.
	roomBSnap := *roomASnap
	roomBSnap.LobbyCode = "ROOMB1"
	roomBSnap.HostClientID = 1
	ctrl.OnGameSnapshot(&roomBSnap)
	ctrl.SetHostRoomVoiceEnabled(true)
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 971
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{LobbyID: 971, Members: []LobbyMemberInfo{{UserID: 100}}}
	lobby.mu.Unlock()

	// Release Room A's stale session response and wait until the stale-token cleanup runs.
	close(release)
	select {
	case tok := <-leftTokens:
		assert.Equal(t, "stale-tok", tok)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stale Room A token cleanup")
	}
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return !ctrl.roomSessionJoinInFlight
	}, 2*time.Second, 20*time.Millisecond)

	assert.Equal(t, uint64(971), ctrl.SnapshotViewState().LobbyID)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	lobby.mu.Lock()
	assert.Equal(t, 0, lobby.leaveCount)
	lobby.mu.Unlock()
}

func TestControllerRoomVCSyncErrorClearsOnRecoveryWithoutClobberingOtherErrors(t *testing.T) {
	rv := newMockRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 972}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "SYNC01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)

	// Wait until lobby join, StartCall, and initial server sync are completely settled
	// before injecting a transient sync error so StartCall success cannot race with lastError.
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		settled := ctrl.activeLobbyID == 972 && ctrl.roomSessionToken != "" && ctrl.pendingHostVCIntent == nil
		ctrl.mu.Unlock()
		return settled && voice.GetCallStatus() == CallStatusConnected
	}, 3*time.Second, 20*time.Millisecond)

	// Inject transient sync error and trigger another toggle.
	rv.mu.Lock()
	rv.setErr = errors.New("sync transient error")
	rv.mu.Unlock()
	ctrl.SetHostRoomVoiceEnabled(false)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LastError == "sync transient error"
	}, 2*time.Second, 20*time.Millisecond)

	// Recover sync -> sync error clears automatically.
	rv.mu.Lock()
	rv.setErr = nil
	rv.mu.Unlock()
	ctrl.reconcileMembership(time.Now().Add(roomVCSyncRetryInterval+time.Second), true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		cleared := ctrl.pendingHostVCIntent == nil && !ctrl.lastRoomVCSyncErr
		ctrl.mu.Unlock()
		return cleared && ctrl.SnapshotViewState().LastError == ""
	}, 2*time.Second, 20*time.Millisecond)

	// Unrelated error must NOT be cleared by a subsequent successful room VC sync.
	ctrl.mu.Lock()
	ctrl.lastError = "voice call error"
	ctrl.lastRoomVCSyncErr = false
	v := true
	ctrl.pendingHostVCIntent = &v
	ctrl.pendingHostVCRequestedAt = time.Now()
	ctrl.lastRoomVCSyncAttemptAt = time.Time{}
	ctrl.roomVCEnabled = true
	ctrl.mu.Unlock()
	ctrl.reconcileMembership(time.Now().Add(2*roomVCSyncRetryInterval+time.Second), true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return !ctrl.roomVCSyncInFlight && ctrl.pendingHostVCIntent == nil
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, "voice call error", ctrl.SnapshotViewState().LastError)
}

func TestControllerHostMigrationPreservesVCAndTransfersControl(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "MIG001")
	rv := newMockRoomVoiceBackend()

	hostLobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 973}
	hostVoice := &mockVoiceBackend{status: CallStatusDisconnected}
	hostCtrl := NewController(hostLobby, hostVoice)
	hostCtrl.SetRoomVoiceBackend(rv)
	defer hostCtrl.Close()

	guestLobby := &mockLobbyBackend{loggedIn: true, uid: 200, nextLobbyID: 974}
	guestVoice := &mockVoiceBackend{status: CallStatusDisconnected}
	guestCtrl := NewController(guestLobby, guestVoice)
	guestCtrl.SetRoomVoiceBackend(rv)
	defer guestCtrl.Close()

	hostSnap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "MIG001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players: []PlayerState{
			{ClientID: 1, PlayerID: 0, Name: "OldHost", IsLocal: true},
			{ClientID: 2, PlayerID: 1, Name: "NewHost"},
		},
	}
	guestSnap := *hostSnap
	guestSnap.LocalClientID = 2
	guestSnap.LocalPlayerID = 1
	guestSnap.Players = []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "OldHost"},
		{ClientID: 2, PlayerID: 1, Name: "NewHost", IsLocal: true},
	}

	hostCtrl.OnGameSnapshot(hostSnap)
	hostCtrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		ok := r != nil && r.enabled
		rv.mu.Unlock()
		return ok
	}, 2*time.Second, 20*time.Millisecond)

	// Guest joins room, sees VC enabled (non-intrusive reconnect bar), declines joining VC itself.
	guestCtrl.OnGameSnapshot(&guestSnap)
	require.Eventually(t, func() bool {
		vs := guestCtrl.SnapshotViewState()
		return vs.RoomVCEnabled && !vs.NeedsGuestJoinPrompt && vs.CanReconnectVC
	}, 2*time.Second, 20*time.Millisecond)
	guestCtrl.DeclineRoomVoice()

	// Ensure Discord metadata never leaks prox_rv_key.
	hostCtrl.mu.Lock()
	_, _, lobbyMeta, memberMeta, _, _ := hostCtrl.desiredRoomSessionLocked(time.Now())
	hostCtrl.mu.Unlock()
	_, hasLobbyKey := lobbyMeta["prox_rv_key"]
	_, hasMemberKey := memberMeta["prox_rv_key"]
	assert.False(t, hasLobbyKey)
	assert.False(t, hasMemberKey)

	// Host leaves -> host migrates to guest (who is NOT in VC).
	hostCtrl.OnGameExited()
	migratedSnap := guestSnap
	migratedSnap.HostClientID = 2
	guestCtrl.OnGameSnapshot(&migratedSnap)
	guestCtrl.wakeRunLoop(true)

	require.Eventually(t, func() bool {
		diag := guestCtrl.SnapshotDiagnostics()
		return diag.RoomVoiceAuthorizedHost && diag.RoomVCEnabled && diag.RoomVoiceEffectiveHostID == 2
	}, 2*time.Second, 20*time.Millisecond)

	// New host (even without joining VC) can turn VC OFF for the room.
	guestCtrl.SetHostRoomVoiceEnabled(false)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		disabled := r != nil && !r.enabled
		rv.mu.Unlock()
		return disabled
	}, 2*time.Second, 20*time.Millisecond)
	assert.False(t, guestCtrl.SnapshotViewState().RoomVCEnabled)
}

func TestControllerVanillaHostMigrationKeepsVCEnabled(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "VAN001")
	rv := newMockRoomVoiceBackend()
	rv.presetEnabled(roomKey, true, 99)

	lobby := &mockLobbyBackend{loggedIn: true, uid: 200, nextLobbyID: 977}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "VAN001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  99, // vanilla host without server session
		LocalClientID: 2,
		LocalPlayerID: 1,
		Players:       []PlayerState{{ClientID: 2, PlayerID: 1, Name: "Guest", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	require.Eventually(t, func() bool {
		diag := ctrl.SnapshotDiagnostics()
		return diag.RoomVoiceSessionActive && diag.RoomVCEnabled && diag.RoomVoiceEffectiveHostID == 99 && !diag.RoomVoiceAuthorizedHost
	}, 2*time.Second, 20*time.Millisecond)
}

func TestControllerOptimisticHostToggleRetriesAfter403AndRollsBackOnTimeout(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "OPT001")
	rv := newMockRoomVoiceBackend()
	// Old host 1 still holds authority on server.
	oldTok, err := rv.JoinRoomVoiceSession(roomKey, 1, 1, "")
	require.NoError(t, err)
	_, err = rv.SetRoomVoiceState(roomKey, oldTok.SessionToken, true)
	require.NoError(t, err)

	lobby := &mockLobbyBackend{loggedIn: true, uid: 200, nextLobbyID: 978}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "OPT001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  2, // local game already sees host=2, server hasn't evicted host 1 yet
		LocalClientID: 2,
		LocalPlayerID: 1,
		Players:       []PlayerState{{ClientID: 2, PlayerID: 1, Name: "NewHost", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	require.Eventually(t, func() bool {
		diag := ctrl.SnapshotDiagnostics()
		return diag.RoomVoiceSessionActive && diag.RoomVCEnabled && !diag.RoomVoiceAuthorizedHost
	}, 2*time.Second, 20*time.Millisecond)

	// New host toggles OFF optimistically during handover.
	ctrl.SetHostRoomVoiceEnabled(false)
	assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// Once old host leaves, SSE pushes IsAuthorizedHost=true and queued OFF intent is automatically sent!
	require.NoError(t, rv.LeaveRoomVoiceSession(roomKey, oldTok.SessionToken))
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		r := rv.rooms[roomKey]
		disabled := r != nil && !r.enabled
		rv.mu.Unlock()
		return disabled
	}, 2*time.Second, 20*time.Millisecond)

	// Timeout rollback case: authority never arrives for a new toggle -> rolls back and surfaces error.
	otherTok, err := rv.JoinRoomVoiceSession(roomKey, 3, 3, "")
	require.NoError(t, err)
	ctrl.mu.Lock()
	ctrl.roomSessionAuthorizedHost = false
	ctrl.roomSessionServerEnabled = false
	ctrl.mu.Unlock()
	ctrl.SetHostRoomVoiceEnabled(true)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	ctrl.reconcileMembership(time.Now().Add(roomVCHandoverTimeout+time.Second), true)
	assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)
	assert.Equal(t, ErrRoomVoiceForbidden.Error(), ctrl.SnapshotViewState().LastError)
	_ = otherTok
}

func TestControllerRoomVoiceUnavailableFallsBackToLocalOnly(t *testing.T) {
	rv := newMockRoomVoiceBackend()
	rv.joinErr = ErrRoomVoiceUnavailable
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 979}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "LOC001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		unavail := ctrl.roomSessionUnavailable
		ctrl.mu.Unlock()
		return unavail && ctrl.SnapshotViewState().LobbyID == 979
	}, 2*time.Second, 20*time.Millisecond)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	assert.Empty(t, ctrl.SnapshotViewState().LastError)
}

type scriptableJoinLobbyBackend struct {
	mockLobbyBackend
	pending []func(uint64, error)
	leftIDs []uint64
}

func (l *scriptableJoinLobbyBackend) CreateOrJoinProximityLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
	l.mu.Lock()
	l.joinCount++
	l.pending = append(l.pending, cb)
	l.mu.Unlock()
}

func (l *scriptableJoinLobbyBackend) LeaveProximityLobby(lobbyID uint64, cb func(err error)) {
	l.mu.Lock()
	l.leaveCount++
	l.leftIDs = append(l.leftIDs, lobbyID)
	l.mu.Unlock()
	if cb != nil {
		cb(nil)
	}
}

func TestControllerStaleJoinCompletionCleansUpOrphanLobby(t *testing.T) {
	lobby := &scriptableJoinLobbyBackend{
		mockLobbyBackend: mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 980},
	}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "ORPH01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)

	// Trigger attempt 1, then force timeout and trigger attempt 2 for the SAME secret.
	ctrl.reconcileMembership(time.Now().Add(joinMaxWaitDelay), true)
	ctrl.reconcileMembership(time.Now().Add(joinMaxWaitDelay+joiningTimeout+time.Second), true)
	ctrl.reconcileMembership(time.Now().Add(joinMaxWaitDelay+joiningTimeout+2*time.Second), true)

	lobby.mu.Lock()
	require.Len(t, lobby.pending, 2)
	cb1, cb2 := lobby.pending[0], lobby.pending[1]
	lobby.mu.Unlock()

	// Stale attempt 1 completes while attempt 2 is still in flight for the SAME secret -> recorded as orphan.
	cb1(1111, nil)
	ctrl.mu.Lock()
	assert.Equal(t, uint64(1111), ctrl.orphanLobbyID)
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	assert.Empty(t, lobby.leftIDs)
	lobby.mu.Unlock()

	// Attempt 2 fails -> orphan lobby 1111 MUST be left.
	cb2(0, errors.New("join failed"))
	lobby.mu.Lock()
	assert.Contains(t, lobby.leftIDs, uint64(1111))
	lobby.mu.Unlock()

	// Different-secret stale completion leaves immediately even while another join is in flight.
	ctrl.reconcileMembership(time.Now().Add(joinMaxWaitDelay+joiningTimeout+3*time.Second), true)
	ctrl.mu.Lock()
	ctrl.joiningSecret = "different-secret"
	ctrl.mu.Unlock()
	cb1(2222, nil)
	lobby.mu.Lock()
	assert.Contains(t, lobby.leftIDs, uint64(2222))
	lobby.mu.Unlock()
}

func TestControllerRoomScopedActivationGuards(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 975}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	// Out of room: SetHostRoomVoiceEnabledForRoom returns false and does NOT queue pendingHostEnable.
	assert.False(t, ctrl.SetHostRoomVoiceEnabledForRoom(strings.Repeat("a", 64), true))
	ctrl.mu.Lock()
	assert.False(t, ctrl.pendingHostEnable)
	ctrl.mu.Unlock()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "SCOP01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "SCOP01")
	wrongKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "OTHER1")

	// Wrong room key rejected.
	assert.False(t, ctrl.SetHostRoomVoiceEnabledForRoom(wrongKey, true))
	assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// Correct room key as host succeeds.
	assert.True(t, ctrl.SetHostRoomVoiceEnabledForRoom(roomKey, true))
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// Losing host role causes SetHostRoomVoiceEnabledForRoom to return false.
	guestSnap := *snap
	guestSnap.HostClientID = 2
	ctrl.OnGameSnapshot(&guestSnap)
	assert.False(t, ctrl.SetHostRoomVoiceEnabledForRoom(roomKey, false))
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// AcceptRoomVoiceForRoom rejects wrong key and accepts matching VC-enabled room.
	ctrl.DeclineRoomVoice()
	assert.False(t, ctrl.AcceptRoomVoiceForRoom(wrongKey))
	assert.False(t, ctrl.SnapshotViewState().UserOptedIn)
	assert.True(t, ctrl.AcceptRoomVoiceForRoom(roomKey))
	assert.True(t, ctrl.SnapshotViewState().UserOptedIn)
}

type blockingStartVoiceBackend struct {
	mockVoiceBackend
	started chan struct{}
	release chan struct{}
	endedID uint64
}

func (b *blockingStartVoiceBackend) StartCall(lobbyID uint64) error {
	b.mu.Lock()
	started := b.started
	release := b.release
	b.startCount++
	b.startedLobby = lobbyID
	b.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	b.mu.Lock()
	b.status = CallStatusConnected
	b.mu.Unlock()
	return nil
}

func (b *blockingStartVoiceBackend) EndCall(lobbyID uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.endCount++
	b.endedID = lobbyID
	b.status = CallStatusDisconnected
	return nil
}

func TestControllerStartCallCompensatesEndCallOnConcurrentExit(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 976}
	voice := &blockingStartVoiceBackend{
		mockVoiceBackend: mockVoiceBackend{status: CallStatusDisconnected},
		started:          started,
		release:          release,
	}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "RACE01",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 976
	ctrl.currentSecret = ComputeLobbySecret("", 0, "10.0.0.1", 22023, "RACE01")
	ctrl.mu.Unlock()
	lobby.mu.Lock()
	lobby.snap = &LobbyStateSnapshot{LobbyID: 976, Members: []LobbyMemberInfo{{UserID: 100}}}
	lobby.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		ctrl.reconcileMembership(time.Now(), true)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for StartCall to begin")
	}

	// Exit game while StartCall is in flight.
	ctrl.OnGameExited()
	voice.mu.Lock()
	endsBeforeRelease := voice.endCount
	voice.mu.Unlock()

	// Let StartCall succeed after exit -> Controller must invoke compensating EndCall(976).
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reconcileMembership to finish")
	}

	voice.mu.Lock()
	assert.Greater(t, voice.endCount, endsBeforeRelease)
	assert.Equal(t, uint64(976), voice.endedID)
	assert.Equal(t, CallStatusDisconnected, voice.status)
	voice.mu.Unlock()
}

func TestControllerCloseInvalidatesInFlightRoomSessionJoin(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	leftTokens := make(chan string, 2)
	rv := &blockingRoomVoiceBackend{
		started:    started,
		release:    release,
		leftTokens: leftTokens,
		resp:       RoomVoiceState{SessionToken: "post-close-tok", Enabled: false, Version: 1},
	}
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 981}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "CLS001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for session join to start")
	}

	ctrl.Close()
	close(release)

	select {
	case tok := <-leftTokens:
		assert.Equal(t, "post-close-tok", tok)
	case <-time.After(2 * time.Second):
		t.Fatal("expected delayed post-Close session token to be left on server")
	}
	ctrl.mu.Lock()
	assert.Empty(t, ctrl.roomSessionToken)
	ctrl.mu.Unlock()
}

type blockingSetStateRoomVoiceBackend struct {
	mockRoomVoiceBackend
	setStarted chan bool
	setRelease chan struct{}
	setHistory []bool
}

func (b *blockingSetStateRoomVoiceBackend) SetRoomVoiceState(roomKey, token string, enabled bool) (RoomVoiceState, error) {
	b.mu.Lock()
	b.setHistory = append(b.setHistory, enabled)
	started := b.setStarted
	release := b.setRelease
	b.mu.Unlock()
	if !enabled && started != nil {
		select {
		case started <- enabled:
		default:
		}
		if release != nil {
			<-release
		}
	}
	return b.mockRoomVoiceBackend.SetRoomVoiceState(roomKey, token, enabled)
}

func TestControllerHostToggleGenerationSurvivesOppositeInFlightAndStaleSSE(t *testing.T) {
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "GEN001")
	started := make(chan bool, 2)
	release := make(chan struct{})
	rv := &blockingSetStateRoomVoiceBackend{
		mockRoomVoiceBackend: *newMockRoomVoiceBackend(),
		setStarted:           started,
		setRelease:           release,
	}
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 982}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	ctrl.SetRoomVoiceBackend(rv)
	defer ctrl.Close()

	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "GEN001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.roomSessionToken != "" && ctrl.pendingHostVCIntent == nil && ctrl.roomSessionServerEnabled
	}, 2*time.Second, 20*time.Millisecond)

	// Host toggles OFF (stalls in-flight), then quickly toggles ON again.
	ctrl.SetHostRoomVoiceEnabled(false)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OFF request to start")
	}
	ctrl.SetHostRoomVoiceEnabled(true)

	// Stale SSE snapshot matching the NEW value (true) arrives while OFF is still in flight ->
	// MUST NOT clear pendingHostVCIntent!
	ctrl.mu.Lock()
	gen := ctrl.roomStateGen
	tok := ctrl.roomSessionToken
	ver := ctrl.roomSessionVersion
	ctrl.applyServerRoomVoiceStateLocked(RoomVoiceState{
		RoomKey:          roomKey,
		Enabled:          true,
		EffectiveHostID:  1,
		IsAuthorizedHost: true,
		Version:          ver,
	}, gen, tok, 0)
	stillPending := ctrl.pendingHostVCIntent != nil && *ctrl.pendingHostVCIntent
	ctrl.mu.Unlock()
	assert.True(t, stillPending)

	// Release OFF -> controller MUST resend ON and converge on enabled=true.
	close(release)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		r := rv.rooms[roomKey]
		return len(rv.setHistory) >= 3 && rv.setHistory[len(rv.setHistory)-1] && r != nil && r.enabled
	}, 2*time.Second, 20*time.Millisecond)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
}

func TestControllerLegacyIPCBlockedWhenRoomVoiceConfigured(t *testing.T) {
	rv := newMockRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 983}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	ctrl.SetHostDefaultConfig(true, true)
	ctrl.OnLegacyLobbyInfo(true, "LEG001", "10.0.0.1", 22023, "", 0, "NotStarted", true)
	ctrl.reconcileMembership(time.Now().Add(roomPromptSettleDelay+time.Second), true)

	// Host enable, auto-enable, prompt, and reconnect are all blocked in legacy IPC when roomVoice is configured.
	ctrl.SetHostRoomVoiceEnabled(true)
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "LEG001")
	assert.False(t, ctrl.SetHostRoomVoiceEnabledForRoom(roomKey, true))
	ctrl.AcceptRoomVoice()
	assert.False(t, ctrl.AcceptRoomVoiceForRoom(roomKey))

	ctrl.reconcileMembership(time.Now().Add(roomVCHandoverTimeout+5*time.Second), true)
	vs := ctrl.SnapshotViewState()
	assert.False(t, vs.RoomVCEnabled)
	assert.False(t, vs.NeedsHostEnablePrompt)
	assert.False(t, vs.CanReconnectVC)
	assert.Empty(t, vs.LastError)
	ctrl.mu.Lock()
	assert.Nil(t, ctrl.pendingHostVCIntent)
	assert.False(t, ctrl.pendingHostEnable)
	ctrl.mu.Unlock()
	rv.mu.Lock()
	assert.Equal(t, 0, rv.joinCount)
	rv.mu.Unlock()
	lobby.mu.Lock()
	assert.Equal(t, 0, lobby.joinCount)
	lobby.mu.Unlock()

	// Once a v2 GameSnapshot arrives, normal server-authorized session join proceeds.
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "LEG001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	})
	ctrl.reconcileMembership(time.Now(), true)
	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.joinCount > 0
	}, 2*time.Second, 20*time.Millisecond)
}

func TestControllerJoinRoomVoiceReusesJoinNonceOnRetry(t *testing.T) {
	rv := newMockRoomVoiceBackend()
	rv.joinErr = errors.New("simulated lost response")
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 984}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "NON001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.reconcileMembership(time.Now(), true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return !ctrl.roomSessionJoinInFlight
	}, 2*time.Second, 20*time.Millisecond)

	rv.mu.Lock()
	rv.joinErr = nil
	rv.mu.Unlock()
	ctrl.reconcileMembership(time.Now().Add(roomSessionRetryInterval+time.Second), true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.roomSessionToken != "" && ctrl.roomJoinNonce == ""
	}, 2*time.Second, 20*time.Millisecond)

	rv.mu.Lock()
	require.Len(t, rv.joinNonces, 2)
	assert.NotEmpty(t, rv.joinNonces[0])
	assert.Equal(t, rv.joinNonces[0], rv.joinNonces[1])
	rv.mu.Unlock()
}

type epochMockVoiceBackend struct {
	mockVoiceBackend
	activeEpoch   uint64
	activeLobbyID uint64
	ignoredEnds   int
	effectiveEnds int
}

func (e *epochMockVoiceBackend) StartCallWithEpoch(lobbyID, epoch uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.activeLobbyID = lobbyID
	e.activeEpoch = epoch
	e.status = CallStatusConnected
	return nil
}

func (e *epochMockVoiceBackend) EndCallWithEpoch(lobbyID, epoch uint64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if epoch != 0 && e.activeEpoch != 0 && epoch < e.activeEpoch {
		e.ignoredEnds++
		return nil
	}
	e.effectiveEnds++
	e.activeEpoch = 0
	e.activeLobbyID = 0
	e.status = CallStatusDisconnected
	return nil
}

func TestControllerStaleEndCallUsesEpochToProtectReusedLobbyID(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 985}
	voice := &epochMockVoiceBackend{mockVoiceBackend: mockVoiceBackend{status: CallStatusDisconnected}}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	// Start call at epoch 1 on lobby 985.
	require.NoError(t, ctrl.startVoiceCall(985, 1))
	// Newer call reuses lobby 985 at epoch 2.
	require.NoError(t, ctrl.startVoiceCall(985, 2))
	// Stale EndCall from epoch 1 must be ignored.
	require.NoError(t, ctrl.endVoiceCall(985, 1))

	voice.mu.Lock()
	assert.Equal(t, 1, voice.ignoredEnds)
	assert.Equal(t, 0, voice.effectiveEnds)
	assert.Equal(t, uint64(2), voice.activeEpoch)
	assert.Equal(t, CallStatusConnected, voice.status)
	voice.mu.Unlock()

	// Matching epoch 2 ends the call cleanly.
	require.NoError(t, ctrl.endVoiceCall(985, 2))
	voice.mu.Lock()
	assert.Equal(t, 1, voice.effectiveEnds)
	assert.Equal(t, CallStatusDisconnected, voice.status)
	voice.mu.Unlock()
}

func TestControllerAuthorizedHostTimeoutPreservesNetworkError(t *testing.T) {
	rv := newMockRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 986}
	voice := &mockVoiceBackend{status: CallStatusConnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	snap := &GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "ERR001",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
		Players:       []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.mu.Lock()
	ctrl.roomKey = ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "ERR001")
	ctrl.roomSessionToken = "tok-auth"
	ctrl.roomSessionClientID = 1
	ctrl.roomSessionHostClientID = 1
	ctrl.roomSessionAuthorizedHost = true
	ctrl.roomSessionServerEnabled = false
	v := true
	ctrl.roomVCEnabled = true
	ctrl.pendingHostVCIntent = &v
	ctrl.pendingHostVCGen = 1
	ctrl.pendingHostVCRequestedAt = time.Now().Add(-roomVCHandoverTimeout - time.Second)
	ctrl.lastError = "request failed with status code 500"
	ctrl.lastRoomVCSyncErr = true
	ctrl.mu.Unlock()

	ctrl.reconcileMembership(time.Now(), true)
	assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)
	assert.Equal(t, "request failed with status code 500", ctrl.SnapshotViewState().LastError)
}

type blockingJoinRoomVoiceBackend struct {
	*mockRoomVoiceBackend
	joinStarted chan string
	joinRelease map[string]chan RoomVoiceState
	mu2         sync.Mutex
	leaveCalls  []string
}

func newBlockingJoinRoomVoiceBackend() *blockingJoinRoomVoiceBackend {
	return &blockingJoinRoomVoiceBackend{
		mockRoomVoiceBackend: newMockRoomVoiceBackend(),
		joinStarted:          make(chan string, 16),
		joinRelease:          make(map[string]chan RoomVoiceState),
	}
}

func (b *blockingJoinRoomVoiceBackend) releaseChan(key string) chan RoomVoiceState {
	b.mu2.Lock()
	defer b.mu2.Unlock()
	ch, ok := b.joinRelease[key]
	if !ok {
		ch = make(chan RoomVoiceState, 1)
		b.joinRelease[key] = ch
	}
	return ch
}

func (b *blockingJoinRoomVoiceBackend) JoinRoomVoiceSession(roomKey string, clientID, hostClientID int, joinNonce string) (RoomVoiceState, error) {
	b.mu.Lock()
	b.joinNonces = append(b.joinNonces, joinNonce)
	b.mu.Unlock()
	id := roomKey + "|" + joinNonce
	b.joinStarted <- id
	st := <-b.releaseChan(id)
	return st, nil
}

func (b *blockingJoinRoomVoiceBackend) LeaveRoomVoiceSession(roomKey, token string) error {
	b.mu2.Lock()
	b.leaveCalls = append(b.leaveCalls, roomKey+"|"+token)
	b.mu2.Unlock()
	return b.mockRoomVoiceBackend.LeaveRoomVoiceSession(roomKey, token)
}

func TestControllerJoinSeqPreventsCrossRoomClearAndSharedNonceLeave(t *testing.T) {
	rv := newBlockingJoinRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 990}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)

	// Start join for room A.
	ctrl.mu.Lock()
	ctrl.roomStateGen = 1
	ctrl.roomKey = "ROOMA"
	ctrl.mu.Unlock()
	ctrl.joinRoomVoiceSessionAsync("ROOMA", 1, 1, "nonce-a", 1)
	callA := <-rv.joinStarted

	// Switch to room B and start join B1.
	ctrl.mu.Lock()
	ctrl.detachRoomSessionLocked()
	ctrl.roomStateGen = 2
	ctrl.roomKey = "ROOMB"
	ctrl.lastSnapshot = &GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "ROOMB", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
	}
	ctrl.lastSnapshotAt = time.Now()
	ctrl.mu.Unlock()
	ctrl.joinRoomVoiceSessionAsync("ROOMB", 1, 1, "nonce-b", 2)
	callB1 := <-rv.joinStarted

	// Delayed response for room A must NOT clear room B's in-flight flag.
	rv.releaseChan(callA) <- RoomVoiceState{RoomKey: "ROOMA", SessionToken: "tok-a", Version: 1}
	require.Eventually(t, func() bool {
		rv.mu2.Lock()
		defer rv.mu2.Unlock()
		return len(rv.leaveCalls) == 1 && rv.leaveCalls[0] == "ROOMA|tok-a"
	}, 2*time.Second, 10*time.Millisecond)

	ctrl.mu.Lock()
	assert.True(t, ctrl.roomSessionJoinInFlight, "room A response must not clear room B joinInFlight")
	assert.Equal(t, 1, ctrl.roomSessionJoiningClientID)
	// Simulate duplicate in-flight B2 sharing the same nonce (force start).
	ctrl.roomSessionJoinInFlight = false
	ctrl.mu.Unlock()

	ctrl.joinRoomVoiceSessionAsync("ROOMB", 1, 1, "nonce-b", 2)
	callB2 := <-rv.joinStarted

	// B1 returns tok-b and is adopted; B2 returns the same tok-b and must NOT leave it!
	rv.releaseChan(callB1) <- RoomVoiceState{RoomKey: "ROOMB", SessionToken: "tok-b", Version: 1}
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.roomSessionToken == "tok-b"
	}, 2*time.Second, 10*time.Millisecond)

	rv.releaseChan(callB2) <- RoomVoiceState{RoomKey: "ROOMB", SessionToken: "tok-b", Version: 1}
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return !ctrl.roomSessionJoinInFlight
	}, 2*time.Second, 5*time.Millisecond)

	rv.mu2.Lock()
	defer rv.mu2.Unlock()
	assert.Equal(t, []string{"ROOMA|tok-a"}, rv.leaveCalls, "adopted token returned by duplicate nonce response must not be left")
}

func TestControllerJoinDiscardDuringIPCDisconnectClearsJoinNonce(t *testing.T) {
	rv := newBlockingJoinRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 994}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "IPCDROP")
	snap := &GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "IPCDROP", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
	}
	ctrl.OnGameSnapshot(snap)
	ctrl.mu.Lock()
	ctrl.roomStateGen = 1
	ctrl.roomKey = roomKey
	ctrl.roomJoinNonce = "nonce-ipc-drop"
	ctrl.roomJoinNonceClientID = 1
	ctrl.mu.Unlock()

	ctrl.joinRoomVoiceSessionAsync(roomKey, 1, 1, "nonce-ipc-drop", 1)
	call := <-rv.joinStarted

	// Simulate temporary IPC disconnect while join is in flight (curLocalClientID becomes 0).
	ctrl.mu.Lock()
	ctrl.lastSnapshot = nil
	ctrl.lastSnapshotAt = time.Time{}
	ctrl.mu.Unlock()

	rv.releaseChan(call) <- RoomVoiceState{RoomKey: roomKey, SessionToken: "tok-ipc-drop", Version: 1}
	require.Eventually(t, func() bool {
		rv.mu2.Lock()
		defer rv.mu2.Unlock()
		return len(rv.leaveCalls) == 1 && rv.leaveCalls[0] == roomKey+"|tok-ipc-drop"
	}, 2*time.Second, 10*time.Millisecond)

	ctrl.mu.Lock()
	assert.Empty(t, ctrl.roomSessionToken, "discarded token must not be adopted")
	assert.Empty(t, ctrl.roomJoinNonce, "nonce for discarded join during IPC disconnect must be cleared")
	assert.Zero(t, ctrl.roomJoinNonceClientID)
	ctrl.mu.Unlock()
}

func TestControllerJoinRejectsStaleLocalClientIDInSameRoom(t *testing.T) {
	rv := newBlockingJoinRoomVoiceBackend()
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 991}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.SetRoomVoiceBackend(rv)
	roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "RECON1")
	snap1 := &GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "RECON1", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
	}
	ctrl.OnGameSnapshot(snap1)
	ctrl.mu.Lock()
	ctrl.roomStateGen = 1
	ctrl.roomKey = roomKey
	ctrl.roomJoinNonce = "nonce-cid1"
	ctrl.roomJoinNonceClientID = 1
	ctrl.mu.Unlock()

	ctrl.joinRoomVoiceSessionAsync(roomKey, 1, 1, "nonce-cid1", 1)
	callOld := <-rv.joinStarted

	// Same room reconnect changes LocalClientID from 1 to 2 before old response arrives.
	snap2 := *snap1
	snap2.LocalClientID = 2
	ctrl.OnGameSnapshot(&snap2)

	rv.releaseChan(callOld) <- RoomVoiceState{RoomKey: roomKey, SessionToken: "tok-old-cid", Version: 1}
	require.Eventually(t, func() bool {
		rv.mu2.Lock()
		defer rv.mu2.Unlock()
		return len(rv.leaveCalls) == 1 && rv.leaveCalls[0] == roomKey+"|tok-old-cid"
	}, 2*time.Second, 10*time.Millisecond)

	ctrl.mu.Lock()
	assert.Empty(t, ctrl.roomSessionToken, "stale ClientID response must not be adopted")
	assert.Empty(t, ctrl.roomJoinNonce, "nonce for stale ClientID must be cleared")
	ctrl.mu.Unlock()
}

func TestControllerLeaveBeforeCallStartUsesNonZeroEpoch(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 992}
	voice := &epochMockVoiceBackend{mockVoiceBackend: mockVoiceBackend{status: CallStatusDisconnected}}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	ctrl.mu.Lock()
	ctrl.activeLobbyID = 992
	ctrl.activeCallEpoch = 0 // leaving before call started
	lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen := ctrl.leaveActiveLobbyAndCallLocked()
	ctrl.mu.Unlock()

	assert.NotZero(t, endCallEpoch, "pre-call leave must not pass epoch 0")
	// Start a newer call on the same lobby with the next epoch.
	ctrl.mu.Lock()
	ctrl.callEpoch++
	newerEpoch := ctrl.callEpoch
	ctrl.mu.Unlock()
	require.NoError(t, ctrl.startVoiceCall(992, newerEpoch))

	ctrl.finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen)
	voice.mu.Lock()
	assert.Equal(t, 1, voice.ignoredEnds)
	assert.Equal(t, CallStatusConnected, voice.status)
	assert.Equal(t, newerEpoch, voice.activeEpoch)
	voice.mu.Unlock()
}

func TestControllerPreviousRoomCallErrorDoesNotLeakToNewRoom(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 993}
	voice := &mockVoiceDiagBackend{
		mockVoiceBackend: mockVoiceBackend{status: CallStatusDisconnected},
		diag: VoiceDiagnostics{
			LastError:        "call error: Disconnected (detail=7)",
			LastErrorLobbyID: 993,
			LastErrorEpoch:   1,
		},
	}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	// Room A started a call at epoch 1 and then host disabled VC and moved to Room B.
	ctrl.mu.Lock()
	ctrl.callEpoch = 1
	ctrl.activeLobbyID = 993
	ctrl.roomKey = "ROOMA"
	ctrl.roomVCEnabled = true
	ctrl.userOptedIn = true
	ctrl.mu.Unlock()

	assert.Equal(t, "call error: Disconnected (detail=7)", ctrl.SnapshotViewState().LastError)

	// Host disables VC (advancing floor to callEpoch=1) and moves to Room B.
	snapB := &GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "ROOMB", ServerIP: "10.0.0.2", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
		Players: []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
	}
	ctrl.OnGameSnapshot(snapB)
	ctrl.mu.Lock()
	_, _, _ = ctrl.resetPerRoomStateLocked(ComputeRoomVoiceKey("", 0, "10.0.0.2", 22023, "ROOMB"), true)
	ctrl.activeLobbyID = 0
	ctrl.isLocalHost = true
	ctrl.mu.Unlock()

	assert.Empty(t, ctrl.SnapshotViewState().LastError, "stale Room A call error must not appear in Room B")

	// Room B host authority failure MUST still appear.
	ctrl.mu.Lock()
	ctrl.lastError = ErrRoomVoiceForbidden.Error()
	ctrl.lastRoomVCSyncErr = true
	ctrl.mu.Unlock()
	assert.Equal(t, ErrRoomVoiceForbidden.Error(), ctrl.SnapshotViewState().LastError)
}

type failingJoinRoomVoiceBackend struct {
	*mockRoomVoiceBackend
	joinStarted  chan string
	joinRelease  chan error
	leaveStarted chan string
	leaveRelease chan struct{}
	leaveFn      func(attempt int, roomKey, token string) error
	mu2          sync.Mutex
	joinCount    int
	leaveCount   int
}

func (b *failingJoinRoomVoiceBackend) JoinRoomVoiceSession(roomKey string, clientID, hostClientID int, joinNonce string) (RoomVoiceState, error) {
	b.mu2.Lock()
	b.joinCount++
	n := b.joinCount
	b.mu2.Unlock()
	if b.joinStarted != nil {
		b.joinStarted <- roomKey + "|" + joinNonce
	}
	if b.joinRelease != nil {
		if err := <-b.joinRelease; err != nil {
			return RoomVoiceState{}, err
		}
	}
	tok := "tok-new"
	if n == 1 {
		tok = "tok-stale"
	}
	return RoomVoiceState{RoomKey: roomKey, SessionToken: tok, Version: uint64(n)}, nil
}

func (b *failingJoinRoomVoiceBackend) UpdateRoomVoiceSession(roomKey, token string, clientID, hostClientID int) (RoomVoiceState, error) {
	return RoomVoiceState{RoomKey: roomKey, SessionToken: token}, nil
}

func (b *failingJoinRoomVoiceBackend) SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(RoomVoiceState)) error {
	<-ctx.Done()
	return ctx.Err()
}

func (b *failingJoinRoomVoiceBackend) LeaveRoomVoiceSession(roomKey, token string) error {
	b.mu2.Lock()
	b.leaveCount++
	n := b.leaveCount
	fn := b.leaveFn
	b.mu2.Unlock()
	if b.leaveStarted != nil {
		select {
		case b.leaveStarted <- roomKey + "|" + token:
		default:
		}
	}
	if b.leaveRelease != nil && n == 1 {
		<-b.leaveRelease
	}
	if fn != nil {
		return fn(n, roomKey, token)
	}
	return nil
}

func TestControllerStaleJoinUnavailableDoesNotClobberNewBackendOrRoom(t *testing.T) {
	t.Run("after SetRoomVoiceBackend", func(t *testing.T) {
		oldRV := &failingJoinRoomVoiceBackend{
			mockRoomVoiceBackend: newMockRoomVoiceBackend(),
			joinStarted:          make(chan string, 1),
			joinRelease:          make(chan error, 1),
		}
		newRV := newMockRoomVoiceBackend()
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		ctrl.SetRoomVoiceBackend(oldRV)
		joinDone := make(chan struct{}, 1)
		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "UNAVAIL1")
		ctrl.mu.Lock()
		ctrl.onRoomVoiceJoinDone = func() {
			select {
			case joinDone <- struct{}{}:
			default:
			}
		}
		ctrl.roomStateGen = 1
		ctrl.roomKey = roomKey
		ctrl.mu.Unlock()

		ctrl.joinRoomVoiceSessionAsync(roomKey, 1, 1, "nonce-old", 1)
		<-oldRV.joinStarted

		// Switch backend and seed active state for the new backend.
		ctrl.SetRoomVoiceBackend(newRV)
		intent := true
		ctrl.mu.Lock()
		ctrl.roomStateGen = 2
		ctrl.roomKey = roomKey
		ctrl.roomJoinNonce = "nonce-new"
		ctrl.roomJoinNonceClientID = 1
		ctrl.pendingHostVCIntent = &intent
		ctrl.mu.Unlock()

		oldRV.joinRelease <- ErrRoomVoiceUnavailable
		select {
		case <-joinDone:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for stale join completion")
		}

		ctrl.mu.Lock()
		assert.False(t, ctrl.roomSessionUnavailable, "stale backend unavailable must not disable new backend")
		assert.Equal(t, "nonce-new", ctrl.roomJoinNonce)
		require.NotNil(t, ctrl.pendingHostVCIntent)
		assert.True(t, *ctrl.pendingHostVCIntent)
		ctrl.mu.Unlock()
	})

	t.Run("after switching rooms", func(t *testing.T) {
		rv := &failingJoinRoomVoiceBackend{
			mockRoomVoiceBackend: newMockRoomVoiceBackend(),
			joinStarted:          make(chan string, 1),
			joinRelease:          make(chan error, 1),
		}
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		ctrl.SetRoomVoiceBackend(rv)
		joinDone := make(chan struct{}, 1)
		ctrl.mu.Lock()
		ctrl.onRoomVoiceJoinDone = func() {
			select {
			case joinDone <- struct{}{}:
			default:
			}
		}
		ctrl.roomStateGen = 1
		ctrl.roomKey = "ROOMA"
		ctrl.mu.Unlock()

		ctrl.joinRoomVoiceSessionAsync("ROOMA", 1, 1, "nonce-a", 1)
		<-rv.joinStarted

		intent := true
		ctrl.mu.Lock()
		ctrl.detachRoomSessionLocked()
		ctrl.roomStateGen = 2
		ctrl.roomKey = "ROOMB"
		ctrl.roomJoinNonce = "nonce-b"
		ctrl.roomJoinNonceClientID = 1
		ctrl.pendingHostVCIntent = &intent
		ctrl.mu.Unlock()

		rv.joinRelease <- ErrRoomVoiceUnavailable
		select {
		case <-joinDone:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for stale join completion")
		}

		ctrl.mu.Lock()
		assert.False(t, ctrl.roomSessionUnavailable, "old room unavailable must not disable new room")
		assert.Equal(t, "nonce-b", ctrl.roomJoinNonce)
		require.NotNil(t, ctrl.pendingHostVCIntent)
		assert.True(t, *ctrl.pendingHostVCIntent)
		ctrl.mu.Unlock()
	})
}

func TestControllerStaleTokenLeaveRetriesAndGatesRejoin(t *testing.T) {
	t.Run("retries transient failures and gates rejoin for same room and clientID", func(t *testing.T) {
		leaveStarted := make(chan string, 1)
		leaveRelease := make(chan struct{})
		rv := &failingJoinRoomVoiceBackend{
			mockRoomVoiceBackend: newMockRoomVoiceBackend(),
			joinStarted:          make(chan string, 4),
			leaveStarted:         leaveStarted,
			leaveRelease:         leaveRelease,
			leaveFn: func(attempt int, roomKey, token string) error {
				if attempt < 3 {
					return errors.New("transient leave error")
				}
				return nil
			},
		}
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.mu.Lock()
		ctrl.staleLeaveRetryDelay = 10 * time.Millisecond
		ctrl.mu.Unlock()
		ctrl.SetRoomVoiceBackend(rv)

		snap := &GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "STALELEAVE", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
		}
		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "STALELEAVE")
		ctrl.mu.Lock()
		ctrl.roomStateGen = 1
		ctrl.roomKey = roomKey
		ctrl.roomJoinNonce = "nonce-1"
		ctrl.roomJoinNonceClientID = 1
		ctrl.lastSnapshot = snap
		ctrl.lastSnapshotAt = time.Now()
		ctrl.mu.Unlock()

		// Start join #1 directly and simulate IPC disconnect before response is processed.
		rv.joinRelease = make(chan error, 1)
		ctrl.joinRoomVoiceSessionAsync(roomKey, 1, 1, "nonce-1", 1)
		<-rv.joinStarted

		ctrl.mu.Lock()
		ctrl.lastSnapshot = nil
		ctrl.lastSnapshotAt = time.Time{}
		ctrl.mu.Unlock()
		rv.joinRelease <- nil

		// Wait until stale-token leave #1 is blocked in flight.
		assert.Equal(t, roomKey+"|tok-stale", <-leaveStarted)

		// Restore snapshot and wake runLoop: rejoin for same (roomKey, clientID) must stay gated.
		ctrl.OnGameSnapshot(snap)
		ctrl.mu.Lock()
		ctrl.roomSessionNextAttemptAt = time.Time{}
		ctrl.mu.Unlock()
		ctrl.wakeRunLoop(true)
		time.Sleep(40 * time.Millisecond)

		rv.mu2.Lock()
		assert.Equal(t, 1, rv.joinCount, "new join must wait until stale-token leave completes")
		rv.mu2.Unlock()

		// Release leave attempts (1 & 2 fail transiently, 3 succeeds).
		close(leaveRelease)
		// Allow join #2 to return immediately.
		rv.joinRelease <- nil

		require.Eventually(t, func() bool {
			rv.mu2.Lock()
			lc := rv.leaveCount
			jc := rv.joinCount
			rv.mu2.Unlock()
			ctrl.mu.Lock()
			pending := len(ctrl.pendingStaleLeaves)
			tok := ctrl.roomSessionToken
			ctrl.mu.Unlock()
			return lc == 3 && jc == 2 && pending == 0 && tok == "tok-new"
		}, 2*time.Second, 10*time.Millisecond)
	})

	t.Run("stops retrying immediately on unauthorized", func(t *testing.T) {
		rv := &failingJoinRoomVoiceBackend{
			mockRoomVoiceBackend: newMockRoomVoiceBackend(),
			leaveFn: func(attempt int, roomKey, token string) error {
				return ErrRoomVoiceUnauthorized
			},
		}
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.mu.Lock()
		ctrl.staleLeaveRetryDelay = 10 * time.Millisecond
		backendGen := ctrl.roomVoiceGen
		key := staleRoomSessionKey{roomKey: "ROOMU", clientID: 1}
		ctrl.pendingStaleLeaves[key] = 1
		ctrl.mu.Unlock()

		ctrl.leaveStaleRoomSessionWithRetry(rv, backendGen, "ROOMU", 1, "tok-unauth")
		require.Eventually(t, func() bool {
			ctrl.mu.Lock()
			defer ctrl.mu.Unlock()
			return len(ctrl.pendingStaleLeaves) == 0
		}, time.Second, 5*time.Millisecond)
		time.Sleep(40 * time.Millisecond)

		rv.mu2.Lock()
		assert.Equal(t, 1, rv.leaveCount, "ErrRoomVoiceUnauthorized must stop retries immediately")
		rv.mu2.Unlock()
	})
}

func TestControllerHostDefaultConfigBehavior(t *testing.T) {
	hostSnap := func(code string) *GameSnapshot {
		return &GameSnapshot{
			Version: 2, Connected: true, LobbyCode: code, ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
			Players: []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}},
		}
	}

	t.Run("unprompted shows first-time dialog", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 995}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()

		ctrl.OnGameSnapshot(hostSnap("DEF001"))
		require.Eventually(t, func() bool {
			return ctrl.SnapshotViewState().NeedsHostEnablePrompt
		}, 2*time.Second, 30*time.Millisecond)
	})

	t.Run("prompted off skips prompt and stays disabled", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 996}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()
		ctrl.SetHostDefaultConfig(false, true)

		ctrl.OnGameSnapshot(hostSnap("DEF002"))
		ctrl.wakeRunLoop(true)
		time.Sleep(600 * time.Millisecond)
		vs := ctrl.SnapshotViewState()
		assert.False(t, vs.NeedsHostEnablePrompt)
		assert.False(t, vs.RoomVCEnabled)
	})

	t.Run("prompted on auto-enables when logged in", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 997}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()
		ctrl.SetHostDefaultConfig(true, true)

		ctrl.OnGameSnapshot(hostSnap("DEF003"))
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.RoomVCEnabled && vs.UserOptedIn && !vs.NeedsHostEnablePrompt
		}, 2*time.Second, 20*time.Millisecond)
	})

	t.Run("prompted on does not auto-enable when logged out", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: false}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()
		ctrl.SetHostDefaultConfig(true, true)

		ctrl.OnGameSnapshot(hostSnap("DEF004"))
		ctrl.wakeRunLoop(true)
		time.Sleep(150 * time.Millisecond)
		vs := ctrl.SnapshotViewState()
		assert.False(t, vs.RoomVCEnabled)
		assert.False(t, vs.NeedsHostEnablePrompt)
	})

	t.Run("guest promoted to host does not auto-enable or prompt", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 998}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		defer ctrl.Close()
		ctrl.SetHostDefaultConfig(true, true)

		guestSnap := &GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "DEF005", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 2, LocalClientID: 1, LocalPlayerID: 0,
			Players: []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Guest", IsLocal: true}, {ClientID: 2, PlayerID: 1, Name: "Host"}},
		}
		ctrl.OnGameSnapshot(guestSnap)
		ctrl.wakeRunLoop(true)
		time.Sleep(100 * time.Millisecond)

		promotedSnap := *guestSnap
		promotedSnap.HostClientID = 1
		ctrl.OnGameSnapshot(&promotedSnap)
		ctrl.wakeRunLoop(true)
		time.Sleep(600 * time.Millisecond)
		vs := ctrl.SnapshotViewState()
		assert.False(t, vs.RoomVCEnabled)
		assert.False(t, vs.NeedsHostEnablePrompt)
	})
}

func TestControllerPresetGuestVoiceDecision(t *testing.T) {
	t.Run("accepted preset auto-joins VC on room entry", func(t *testing.T) {
		rv := newMockRoomVoiceBackend()
		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "PRE001")
		rv.presetEnabled(roomKey, true, 2)

		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 999}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		ctrl.SetRoomVoiceBackend(rv)
		defer ctrl.Close()

		ctrl.SetPresetGuestVoiceDecision(roomKey, RoomDecisionAccepted)
		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "PRE001", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 2, LocalClientID: 1, LocalPlayerID: 0,
		})
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.RoomVCEnabled && vs.UserOptedIn && vs.ConnectedToVCRoom && !vs.NeedsGuestJoinPrompt
		}, 2*time.Second, 20*time.Millisecond)
	})

	t.Run("declined preset stays out of VC and shows reconnect bar", func(t *testing.T) {
		rv := newMockRoomVoiceBackend()
		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "PRE002")
		rv.presetEnabled(roomKey, true, 2)

		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 1000}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		ctrl.SetRoomVoiceBackend(rv)
		defer ctrl.Close()

		ctrl.SetPresetGuestVoiceDecision(roomKey, RoomDecisionDeclined)
		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "PRE002", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 2, LocalClientID: 1, LocalPlayerID: 0,
		})
		require.Eventually(t, func() bool {
			vs := ctrl.SnapshotViewState()
			return vs.RoomVCEnabled && !vs.UserOptedIn && !vs.ConnectedToVCRoom && vs.CanReconnectVC && !vs.NeedsGuestJoinPrompt
		}, 2*time.Second, 20*time.Millisecond)
	})

	t.Run("expired preset is ignored", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "PRE003")
		ctrl.mu.Lock()
		ctrl.presetGuestDecisions[roomKey] = presetGuestDecision{
			decision: RoomDecisionAccepted,
			setAt:    time.Now().Add(-presetGuestDecisionTTL - time.Minute),
		}
		ctrl.resetPerRoomStateLocked(roomKey, false)
		optedIn := ctrl.userOptedIn
		dec := ctrl.guestDecision
		_, exists := ctrl.presetGuestDecisions[roomKey]
		ctrl.mu.Unlock()

		assert.False(t, optedIn)
		assert.Equal(t, RoomDecisionUndecided, dec)
		assert.False(t, exists)
	})
}

func TestControllerSetPresetGuestVoiceDecisionUsesCurrentHostState(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	defer ctrl.Close()

	roomBKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "HOSTB1")
	now := time.Now()
	ctrl.mu.Lock()
	ctrl.isLocalHost = true // stale cached value from a previous room where user was host
	ctrl.roomKey = roomBKey
	ctrl.lastSnapshot = &GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "HOSTB1", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 2, LocalPlayerID: 1,
	}
	ctrl.lastSnapshotAt = now
	ctrl.mu.Unlock()

	ctrl.SetPresetGuestVoiceDecision(roomBKey, RoomDecisionAccepted)

	ctrl.mu.Lock()
	dec := ctrl.guestDecision
	optedIn := ctrl.userOptedIn
	_, deferred := ctrl.presetGuestDecisions[roomBKey]
	ctrl.mu.Unlock()
	assert.Equal(t, RoomDecisionAccepted, dec)
	assert.True(t, optedIn)
	assert.False(t, deferred, "guest decision should apply immediately when current snapshot is non-host")
}

func TestControllerUnresolvedHostIDDoesNotLatchWasNonHostInRoom(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	rv := newMockRoomVoiceBackend()
	ctrl := NewController(lobby, voice)
	stopControllerLoop(ctrl)
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.SetHostDefaultConfig(true, true)
	defer ctrl.Close()

	// Feed a v2 snapshot where LocalClientID is set but HostClientID is not yet resolved (0).
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "HOSTID", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 0, LocalClientID: 1, LocalPlayerID: 0,
	})
	ctrl.reconcileMembership(time.Now(), false)
	ctrl.mu.Lock()
	assert.False(t, ctrl.wasNonHostInRoom, "unresolved HostClientID must not latch wasNonHostInRoom")
	assert.False(t, ctrl.roomVCEnabled)
	ctrl.mu.Unlock()

	// Once HostClientID resolves to the local client, host default auto-enable must still fire.
	ctrl.OnGameSnapshot(&GameSnapshot{
		Version: 2, Connected: true, LobbyCode: "HOSTID", ServerIP: "10.0.0.1", ServerPort: 22023,
		Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
	})
	ctrl.reconcileMembership(time.Now(), false)
	ctrl.mu.Lock()
	assert.True(t, ctrl.roomVCEnabled)
	assert.True(t, ctrl.userOptedIn)
	ctrl.mu.Unlock()
}

func TestControllerHostVCFlagEnforcementAndErrorRevert(t *testing.T) {
	t.Run("flag false suppresses prompt, auto-enable, and manual enable", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		ctrl.SetHostVCFlagAllowed(false)
		ctrl.SetHostDefaultConfig(true, false)
		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "FLAG01", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
		})
		ctrl.mu.Lock()
		ctrl.roomDetectedAt = time.Now().Add(-roomPromptSettleDelay - time.Second)
		ctrl.mu.Unlock()
		ctrl.reconcileMembership(time.Now(), false)

		vs := ctrl.SnapshotViewState()
		assert.False(t, vs.NeedsHostEnablePrompt)
		assert.False(t, vs.RoomVCEnabled)

		// Manual enable is a no-op while flag is false.
		ctrl.SetHostRoomVoiceEnabled(true)
		assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)

		// With hostDefaultPrompted=true and hostDefaultEnabled=true, still no auto-enable while flag is false.
		ctrl.SetHostDefaultConfig(true, true)
		ctrl.reconcileMembership(time.Now(), false)
		assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)

		// Once flag turns true while still in lobby, auto-enable fires because hostPromptState stayed Undecided.
		ctrl.SetHostVCFlagAllowed(true)
		ctrl.reconcileMembership(time.Now(), false)
		assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	})

	t.Run("feature_not_enabled and vc_capacity_reached revert without retry", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			err         error
			wantAllowed bool
			wantErr     string
		}{
			{
				name:        "feature_not_enabled",
				err:         ErrRoomVoiceFeatureNotEnabled,
				wantAllowed: false,
				wantErr:     "",
			},
			{
				name:        "vc_capacity_reached",
				err:         ErrRoomVoiceVCCapacityReached,
				wantAllowed: true,
				wantErr:     ErrRoomVoiceVCCapacityReached.Error(),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rv := newMockRoomVoiceBackend()
				rv.setErr = tc.err
				lobby := &mockLobbyBackend{loggedIn: true, uid: 100}
				voice := &mockVoiceBackend{status: CallStatusDisconnected}
				ctrl := NewController(lobby, voice)
				stopControllerLoop(ctrl)
				ctrl.SetRoomVoiceBackend(rv)
				defer ctrl.Close()

				roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "FLGREV")
				ctrl.mu.Lock()
				ctrl.roomKey = roomKey
				ctrl.roomVCEnabled = true
				ctrl.userOptedIn = true
				ctrl.roomSessionToken = "tok-1"
				ctrl.roomSessionServerEnabled = false
				ctrl.roomSessionAuthorizedHost = true
				intent := true
				ctrl.pendingHostVCIntent = &intent
				ctrl.pendingHostVCGen = 1
				gen := ctrl.roomStateGen
				ctrl.mu.Unlock()

				ctrl.syncRoomVoiceStateAsync(roomKey, "tok-1", true, 1, gen)
				require.Eventually(t, func() bool {
					ctrl.mu.Lock()
					defer ctrl.mu.Unlock()
					return !ctrl.roomVCSyncInFlight && ctrl.pendingHostVCIntent == nil
				}, 2*time.Second, 10*time.Millisecond)

				ctrl.mu.Lock()
				assert.False(t, ctrl.roomVCEnabled)
				assert.False(t, ctrl.userOptedIn)
				assert.Equal(t, tc.wantAllowed, ctrl.hostVCFlagAllowed)
				assert.Equal(t, tc.wantErr, ctrl.lastError)
				ctrl.mu.Unlock()
			})
		}
	})

	t.Run("SetHostVCFlagAllowed false clears pendingHostEnable", func(t *testing.T) {
		ctrl := NewController(&mockLobbyBackend{loggedIn: true, uid: 100}, &mockVoiceBackend{status: CallStatusDisconnected})
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		ctrl.SetHostRoomVoiceEnabled(true)
		ctrl.mu.Lock()
		assert.True(t, ctrl.pendingHostEnable)
		ctrl.mu.Unlock()

		ctrl.SetHostVCFlagAllowed(false)
		ctrl.mu.Lock()
		assert.False(t, ctrl.pendingHostEnable)
		ctrl.mu.Unlock()
	})

	t.Run("stale denial does not clear newer pendingHostVCGen OFF intent", func(t *testing.T) {
		for _, errVal := range []error{ErrRoomVoiceFeatureNotEnabled, ErrRoomVoiceVCCapacityReached} {
			t.Run(errVal.Error(), func(t *testing.T) {
				rv := newMockRoomVoiceBackend()
				rv.setErr = errVal
				ctrl := NewController(&mockLobbyBackend{loggedIn: true, uid: 100}, &mockVoiceBackend{status: CallStatusDisconnected})
				stopControllerLoop(ctrl)
				ctrl.SetRoomVoiceBackend(rv)
				defer ctrl.Close()

				roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "FLGGEN")
				ctrl.mu.Lock()
				ctrl.roomKey = roomKey
				ctrl.roomVCEnabled = false
				ctrl.roomSessionToken = "tok-1"
				ctrl.roomSessionAuthorizedHost = true
				newerOff := false
				ctrl.pendingHostVCIntent = &newerOff
				ctrl.pendingHostVCGen = 2
				gen := ctrl.roomStateGen
				ctrl.mu.Unlock()

				ctrl.syncRoomVoiceStateAsync(roomKey, "tok-1", true, 1, gen)
				require.Eventually(t, func() bool {
					ctrl.mu.Lock()
					defer ctrl.mu.Unlock()
					return !ctrl.roomVCSyncInFlight
				}, 2*time.Second, 10*time.Millisecond)

				ctrl.mu.Lock()
				require.NotNil(t, ctrl.pendingHostVCIntent, "newer OFF intent must be preserved")
				assert.False(t, *ctrl.pendingHostVCIntent)
				assert.Equal(t, uint64(2), ctrl.pendingHostVCGen)
				ctrl.mu.Unlock()
			})
		}
	})

	t.Run("server-backed host waits for server approval before joining Discord lobby", func(t *testing.T) {
		rv := newMockRoomVoiceBackend()
		rv.setErr = ErrRoomVoiceFeatureNotEnabled
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 555}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		ctrl.SetRoomVoiceBackend(rv)
		defer ctrl.Close()

		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "APRV01", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
		})
		ctrl.SetHostRoomVoiceEnabled(true)
		ctrl.reconcileMembership(time.Now(), true)

		lobby.mu.Lock()
		assert.Zero(t, lobby.joinCount, "must not join Discord lobby before server confirms Enabled=true")
		lobby.mu.Unlock()
	})

	t.Run("guest_join_enabled false blocks AcceptRoomVoice and hides CanReconnectVC", func(t *testing.T) {
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 556}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		defer ctrl.Close()

		roomKey := ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "GSTOFF")
		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "GSTOFF", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 2, LocalClientID: 1, LocalPlayerID: 0,
		})
		ctrl.mu.Lock()
		ctrl.roomKey = roomKey
		ctrl.roomVCEnabled = true
		ctrl.userOptedIn = false
		ctrl.mu.Unlock()

		ctrl.SetGuestVCJoinFlagAllowed(false)
		assert.False(t, ctrl.SnapshotViewState().CanReconnectVC)

		ctrl.AcceptRoomVoice()
		assert.False(t, ctrl.SnapshotViewState().UserOptedIn)
		assert.False(t, ctrl.AcceptRoomVoiceForRoom(roomKey))

		ctrl.SetGuestVCJoinFlagAllowed(true)
		assert.True(t, ctrl.SnapshotViewState().CanReconnectVC)
		assert.True(t, ctrl.AcceptRoomVoiceForRoom(roomKey))
		assert.True(t, ctrl.SnapshotViewState().UserOptedIn)
	})

	t.Run("guest flag false suppresses session join and feature_not_enabled stops retries until re-allowed", func(t *testing.T) {
		rv := newMockRoomVoiceBackend()
		lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 557}
		voice := &mockVoiceBackend{status: CallStatusDisconnected}
		ctrl := NewController(lobby, voice)
		stopControllerLoop(ctrl)
		ctrl.SetRoomVoiceBackend(rv)
		defer ctrl.Close()

		ctrl.SetGuestVCJoinFlagAllowed(false)
		ctrl.OnGameSnapshot(&GameSnapshot{
			Version: 2, Connected: true, LobbyCode: "NOGST1", ServerIP: "10.0.0.1", ServerPort: 22023,
			Phase: PhaseLobby, HostClientID: 2, LocalClientID: 1, LocalPlayerID: 0,
		})
		ctrl.reconcileMembership(time.Now(), true)
		rv.mu.Lock()
		assert.Equal(t, 0, rv.joinCount, "non-host guest must not call JoinRoomVoiceSession while guest flag is false")
		rv.mu.Unlock()

		// Re-allowing guest flag clears block and lets server reject with feature_not_enabled.
		rv.mu.Lock()
		rv.joinErr = ErrRoomVoiceFeatureNotEnabled
		rv.mu.Unlock()
		ctrl.SetGuestVCJoinFlagAllowed(true)
		ctrl.reconcileMembership(time.Now(), true)
		require.Eventually(t, func() bool {
			rv.mu.Lock()
			c := rv.joinCount
			rv.mu.Unlock()
			ctrl.mu.Lock()
			blocked := ctrl.roomSessionFeatureBlocked
			inFlight := ctrl.roomSessionJoinInFlight
			ctrl.mu.Unlock()
			return c == 1 && blocked && !inFlight
		}, 2*time.Second, 10*time.Millisecond)

		// Even after roomSessionRetryInterval elapses, no retry is attempted while feature-blocked.
		ctrl.reconcileMembership(time.Now().Add(roomSessionRetryInterval+time.Second), true)
		rv.mu.Lock()
		assert.Equal(t, 1, rv.joinCount, "ErrRoomVoiceFeatureNotEnabled must not retry every 3 seconds")
		rv.mu.Unlock()

		// Re-applying the same true flag after a refresh clears roomSessionFeatureBlocked and immediately retries.
		rv.mu.Lock()
		rv.joinErr = nil
		rv.mu.Unlock()
		ctrl.SetGuestVCJoinFlagAllowed(true)
		ctrl.reconcileMembership(time.Now(), false)
		require.Eventually(t, func() bool {
			rv.mu.Lock()
			defer rv.mu.Unlock()
			return rv.joinCount == 2
		}, 2*time.Second, 10*time.Millisecond)

		// Re-applying SetHostVCFlagAllowed(true) with the same value also clears roomSessionFeatureBlocked.
		ctrl.mu.Lock()
		ctrl.hostVCFlagAllowed = true
		ctrl.roomSessionFeatureBlocked = true
		ctrl.mu.Unlock()
		ctrl.SetHostVCFlagAllowed(true)
		ctrl.mu.Lock()
		assert.False(t, ctrl.roomSessionFeatureBlocked)
		ctrl.mu.Unlock()
	})

	t.Run("pendingHostEnable does not queue pendingHostVCIntent when host flag is false", func(t *testing.T) {
		for _, sameRoom := range []bool{false, true} {
			name := "switched room"
			if sameRoom {
				name = "same room"
			}
			t.Run(name, func(t *testing.T) {
				rv := newMockRoomVoiceBackend()
				ctrl := NewController(&mockLobbyBackend{loggedIn: true, uid: 100}, &mockVoiceBackend{status: CallStatusDisconnected})
				stopControllerLoop(ctrl)
				ctrl.SetRoomVoiceBackend(rv)
				defer ctrl.Close()

				if sameRoom {
					ctrl.OnGameSnapshot(&GameSnapshot{
						Version: 2, Connected: true, LobbyCode: "PND001", ServerIP: "10.0.0.1", ServerPort: 22023,
						Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
					})
					ctrl.reconcileMembership(time.Now(), false)
					ctrl.mu.Lock()
					ctrl.hostVCFlagAllowed = false
					ctrl.pendingHostEnable = true
					ctrl.mu.Unlock()
					ctrl.reconcileMembership(time.Now(), false)
				} else {
					ctrl.mu.Lock()
					ctrl.hostVCFlagAllowed = false
					ctrl.pendingHostEnable = true
					ctrl.mu.Unlock()
					ctrl.OnGameSnapshot(&GameSnapshot{
						Version: 2, Connected: true, LobbyCode: "PND002", ServerIP: "10.0.0.1", ServerPort: 22023,
						Phase: PhaseLobby, HostClientID: 1, LocalClientID: 1, LocalPlayerID: 0,
					})
					ctrl.reconcileMembership(time.Now(), false)
				}

				ctrl.mu.Lock()
				assert.False(t, ctrl.pendingHostEnable)
				assert.False(t, ctrl.roomVCEnabled)
				assert.Nil(t, ctrl.pendingHostVCIntent)
				ctrl.mu.Unlock()
			})
		}
	})
}
