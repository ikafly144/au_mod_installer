package proximity

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

type mockLobbyBackend struct {
	mu             sync.Mutex
	loggedIn       bool
	notReady       bool
	uid            uint64
	activeLobbyID  uint64
	setActiveCalls []uint64
	snaps          map[uint64]*LobbyStateSnapshot
	blocked        []uint64
	changedCb      func(uint64)
	deletedCb      func(uint64)
	blockListCb    func()
}

func newMockLobbyBackend(uid uint64) *mockLobbyBackend {
	return &mockLobbyBackend{
		loggedIn: true,
		uid:      uid,
		snaps:    make(map[uint64]*LobbyStateSnapshot),
	}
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

func (m *mockLobbyBackend) SetActiveProximityLobby(lobbyID uint64) {
	m.mu.Lock()
	m.activeLobbyID = lobbyID
	m.setActiveCalls = append(m.setActiveCalls, lobbyID)
	m.mu.Unlock()
}

func (m *mockLobbyBackend) GetProximityLobbySnapshot(lobbyID uint64) (*LobbyStateSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.snaps[lobbyID]
	if !ok || s == nil {
		return nil, false
	}
	return cloneLobbySnapshot(s), true
}

func (m *mockLobbyBackend) AddLobbyChangedCallback(cb func(lobbyID uint64)) int {
	m.mu.Lock()
	m.changedCb = cb
	m.mu.Unlock()
	return 1
}

func (m *mockLobbyBackend) RemoveLobbyChangedCallback(int) {
	m.mu.Lock()
	m.changedCb = nil
	m.mu.Unlock()
}

func (m *mockLobbyBackend) AddLobbyDeletedCallback(cb func(lobbyID uint64)) int {
	m.mu.Lock()
	m.deletedCb = cb
	m.mu.Unlock()
	return 1
}

func (m *mockLobbyBackend) RemoveLobbyDeletedCallback(int) {
	m.mu.Lock()
	m.deletedCb = nil
	m.mu.Unlock()
}

func (m *mockLobbyBackend) BlockedUserIDs() []uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.blocked)
}

func (m *mockLobbyBackend) AddBlockListChangedCallback(cb func()) int {
	m.mu.Lock()
	m.blockListCb = cb
	m.mu.Unlock()
	return 1
}

func (m *mockLobbyBackend) RemoveBlockListChangedCallback(int) {
	m.mu.Lock()
	m.blockListCb = nil
	m.mu.Unlock()
}

func (m *mockLobbyBackend) setSnapshot(snap *LobbyStateSnapshot) {
	m.mu.Lock()
	if snap != nil {
		m.snaps[snap.LobbyID] = cloneLobbySnapshot(snap)
	}
	cb := m.changedCb
	m.mu.Unlock()
	if cb != nil && snap != nil {
		cb(snap.LobbyID)
	}
}

func (m *mockLobbyBackend) triggerLobbyDeleted(lobbyID uint64) {
	m.mu.Lock()
	delete(m.snaps, lobbyID)
	cb := m.deletedCb
	m.mu.Unlock()
	if cb != nil {
		cb(lobbyID)
	}
}

type mockVoiceBackend struct {
	mu           sync.Mutex
	status       VoiceCallStatus
	startedLobby uint64
	startedEpoch uint64
	endedLobby   uint64
	endedEpoch   uint64
	startCalls   int
	endCalls     int
	startErr     error
	targets      map[uint64]ParticipantAudioTarget
	speaking     map[uint64]bool
	selfMute     bool
	selfDeaf     bool
	callCb       func()
}

func (v *mockVoiceBackend) StartCall(lobbyID uint64) error {
	return v.StartCallWithEpoch(lobbyID, 0)
}

func (v *mockVoiceBackend) StartCallWithEpoch(lobbyID, epoch uint64) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.startCalls++
	if v.startErr != nil {
		return v.startErr
	}
	v.startedLobby = lobbyID
	v.startedEpoch = epoch
	v.status = CallStatusConnected
	return nil
}

func (v *mockVoiceBackend) EndCall(lobbyID uint64) error {
	return v.EndCallWithEpoch(lobbyID, 0)
}

func (v *mockVoiceBackend) EndCallWithEpoch(lobbyID, epoch uint64) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.endCalls++
	v.endedLobby = lobbyID
	v.endedEpoch = epoch
	if v.startedEpoch == 0 || epoch == 0 || epoch >= v.startedEpoch {
		v.status = CallStatusDisconnected
		v.startedLobby = 0
		v.startedEpoch = 0
	}
	return nil
}

func (v *mockVoiceBackend) GetCallStatus() VoiceCallStatus {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.status == "" {
		return CallStatusDisconnected
	}
	return v.status
}

func (v *mockVoiceBackend) ApplyTargets(targets map[uint64]ParticipantAudioTarget) {
	v.mu.Lock()
	v.targets = maps.Clone(targets)
	v.mu.Unlock()
}

func (v *mockVoiceBackend) SetSelfMute(muted bool) {
	v.mu.Lock()
	v.selfMute = muted
	v.mu.Unlock()
}

func (v *mockVoiceBackend) SetSelfDeaf(deafened bool) {
	v.mu.Lock()
	v.selfDeaf = deafened
	v.mu.Unlock()
}

func (v *mockVoiceBackend) GetSelfMute() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.selfMute
}

func (v *mockVoiceBackend) GetSelfDeaf() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.selfDeaf
}

func (v *mockVoiceBackend) SetAudioMode(AudioInputMode)   {}
func (v *mockVoiceBackend) SetPTTActive(bool)             {}
func (v *mockVoiceBackend) SetPTTReleaseDelay(uint32)     {}
func (v *mockVoiceBackend) SetVADThreshold(bool, float32) {}
func (v *mockVoiceBackend) GetSpeakingUsers() map[uint64]bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return maps.Clone(v.speaking)
}
func (v *mockVoiceBackend) AddCallStateChangedCallback(cb func()) int {
	v.mu.Lock()
	v.callCb = cb
	v.mu.Unlock()
	return 1
}
func (v *mockVoiceBackend) RemoveCallStateChangedCallback(int) {
	v.mu.Lock()
	v.callCb = nil
	v.mu.Unlock()
}

type mockRoomVoiceBackend struct {
	mu              sync.Mutex
	roomID          string
	roomKey         string
	state           string
	enabled         bool
	discordLobbyID  uint64
	voiceConfig     map[string]string
	members         []RoomVoiceMember
	authorizedHost  bool
	effectiveHostID int
	version         uint64

	createCalls    int
	heartbeatCalls int
	leaveCalls     int
	updateCalls    int
	sseSubCalls    int

	createErr    error
	heartbeatErr error
	updateErr    error
	sseErr       error

	lastCreateConfig map[string]string
	lastUpdateConfig map[string]string
	lastUpdateEnable *bool
	lastGameState    string

	sseCh chan RoomVoiceState
}

func newMockRoomVoiceBackend(roomID string, authorizedHost bool) *mockRoomVoiceBackend {
	return &mockRoomVoiceBackend{
		roomID:         roomID,
		state:          roomStateLobby,
		authorizedHost: authorizedHost,
		version:        1,
		sseCh:          make(chan RoomVoiceState, 16),
	}
}

func (r *mockRoomVoiceBackend) snapshotLocked() RoomVoiceState {
	return RoomVoiceState{
		RoomID:           r.roomID,
		RoomKey:          r.roomKey,
		State:            r.state,
		Enabled:          r.enabled,
		Entitled:         r.enabled,
		DiscordLobbyID:   r.discordLobbyID,
		VoiceConfig:      maps.Clone(r.voiceConfig),
		Members:          slices.Clone(r.members),
		EffectiveHostID:  r.effectiveHostID,
		IsAuthorizedHost: r.authorizedHost,
		Version:          r.version,
	}
}

func (r *mockRoomVoiceBackend) CreateOrJoinRoom(_ context.Context, roomKey string, clientID, hostClientID int, voiceConfig map[string]string) (RoomVoiceState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createCalls++
	if r.createErr != nil {
		return RoomVoiceState{}, r.createErr
	}
	r.roomKey = roomKey
	if r.effectiveHostID == 0 {
		r.effectiveHostID = hostClientID
	}
	if voiceConfig != nil {
		r.lastCreateConfig = maps.Clone(voiceConfig)
		if r.voiceConfig == nil {
			r.voiceConfig = maps.Clone(voiceConfig)
		}
	}
	return r.snapshotLocked(), nil
}

func (r *mockRoomVoiceBackend) HeartbeatRoom(_ context.Context, roomID string, _, hostClientID int, gameState string) (RoomVoiceState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heartbeatCalls++
	r.lastGameState = gameState
	if r.heartbeatErr != nil {
		return RoomVoiceState{}, r.heartbeatErr
	}
	if r.effectiveHostID == 0 {
		r.effectiveHostID = hostClientID
	}
	return r.snapshotLocked(), nil
}

func (r *mockRoomVoiceBackend) LeaveRoom(context.Context, string) error {
	r.mu.Lock()
	r.leaveCalls++
	r.mu.Unlock()
	return nil
}

func (r *mockRoomVoiceBackend) UpdateRoomVoice(_ context.Context, _ string, enabled *bool, voiceConfig map[string]string) (RoomVoiceState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updateCalls++
	if enabled != nil {
		v := *enabled
		r.lastUpdateEnable = &v
	}
	if voiceConfig != nil {
		r.lastUpdateConfig = maps.Clone(voiceConfig)
	}
	if r.updateErr != nil {
		return RoomVoiceState{}, r.updateErr
	}
	if !r.authorizedHost {
		return RoomVoiceState{}, ErrRoomVoiceForbidden
	}
	if enabled != nil {
		r.enabled = *enabled
		if r.enabled && r.discordLobbyID == 0 {
			r.discordLobbyID = 777001
		}
		if !r.enabled {
			r.discordLobbyID = 0
		}
	}
	if voiceConfig != nil {
		r.voiceConfig = maps.Clone(voiceConfig)
	}
	r.version++
	return r.snapshotLocked(), nil
}

func (r *mockRoomVoiceBackend) SubscribeRoomEvents(ctx context.Context, _ string, onEvent func(RoomVoiceState)) error {
	r.mu.Lock()
	r.sseSubCalls++
	err := r.sseErr
	r.mu.Unlock()
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-r.sseCh:
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}
}

func (r *mockRoomVoiceBackend) pushEvent(ev RoomVoiceState) {
	r.mu.Lock()
	if ev.RoomID == "" || ev.RoomID == r.roomID {
		if ev.Version > 0 {
			r.version = ev.Version
		}
		if ev.State != "" {
			r.state = ev.State
		}
		r.enabled = ev.Enabled
		r.discordLobbyID = ev.DiscordLobbyID
		if ev.VoiceConfig != nil {
			r.voiceConfig = maps.Clone(ev.VoiceConfig)
		}
		if ev.Members != nil {
			r.members = slices.Clone(ev.Members)
		}
	}
	r.mu.Unlock()
	r.sseCh <- ev
}

func sampleGameSnap(code string, localCID, hostCID int, phase GamePhase, players []PlayerState) *GameSnapshot {
	return &GameSnapshot{
		Version:        2,
		Connected:      true,
		LobbyCode:      code,
		ServerIP:       "10.0.0.1",
		ServerPort:     22023,
		MatchMakerIP:   "mm.example.com",
		MatchMakerPort: 443,
		GameState:      "Joined",
		Phase:          phase,
		HostClientID:   hostCID,
		LocalClientID:  localCID,
		LocalPlayerID:  0,
		Players:        players,
	}
}

func TestController_HostEnablesVCAndAttachesToBotManagedLobby(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-host-1", true)

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetLauncherVersion("v2.1.0")
	ctrl.SetDefaultHostConfig(DefaultRoomConfig())
	ctrl.SetRoomVoiceBackend(rv)

	snap := sampleGameSnap("ABCD", 1, 1, PhaseLobby, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true},
		{ClientID: 2, PlayerID: 1, Name: "Guest"},
	})
	ctrl.OnGameSnapshot(snap)

	// Host enables VC; server creates Bot lobby 777001.
	ctrl.SetHostRoomVoiceEnabled(true)

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.enabled && rv.discordLobbyID == 777001 && rv.lastCreateConfig[MetaKeyLauncherVersion] == "v2.1.0"
	}, 2*time.Second, 20*time.Millisecond)

	// Before SDK syncs lobby 777001, ActiveLobbyID remains 0 and Joining is true.
	vs := ctrl.SnapshotViewState()
	assert.True(t, vs.RoomVCEnabled)
	assert.True(t, vs.Joining)
	assert.Zero(t, vs.LobbyID)

	// Once Discord SDK emits LobbyCreated / snapshot for 777001, controller attaches and starts call.
	lobby.setSnapshot(&LobbyStateSnapshot{
		LobbyID:           777001,
		Members:           []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}, {UserID: 200, DisplayName: "Guest"}},
		VoiceParticipants: []uint64{100, 200},
	})

	require.Eventually(t, func() bool {
		v := ctrl.SnapshotViewState()
		return v.LobbyID == 777001 && v.CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)

	diag := ctrl.SnapshotDiagnostics()
	assert.Equal(t, "room-host-1", diag.RoomID)
	assert.Equal(t, uint64(777001), diag.ServerDiscordLobbyID)
	assert.True(t, diag.RoomVoiceSessionActive)
	assert.True(t, diag.RoomVoiceAuthorizedHost)

	// Check CurrentRoomIDForKey helper used by room sharing.
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	rid, lcid, hcid, ok := ctrl.CurrentRoomIDForKey(roomKey)
	assert.True(t, ok)
	assert.Equal(t, "room-host-1", rid)
	assert.Equal(t, 1, lcid)
	assert.Equal(t, 1, hcid)
}

func TestController_GuestReceivesAuthoritativeVoiceConfigAndMembers(t *testing.T) {
	lobby := newMockLobbyBackend(200)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-guest-1", false)

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetLauncherVersion("v2.1.0")
	ctrl.SetRoomVoiceBackend(rv)

	snap := sampleGameSnap("WXYZ", 2, 1, PhaseTasks, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host", X: 0, Y: 0},
		{ClientID: 2, PlayerID: 1, Name: "Guest", X: 1, Y: 0, IsLocal: true},
	})
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	ctrl.SetPresetGuestVoiceDecision(roomKey, RoomDecisionAccepted)
	ctrl.OnGameSnapshot(snap)

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.sseSubCalls >= 1
	}, 2*time.Second, 20*time.Millisecond)

	// Server broadcasts host VoiceConfig (with mismatched launcher version) and authoritative Members.
	hostCfg := DefaultRoomConfig()
	hostCfg.MaxDistance = 9.0
	hostMeta := attachLobbyLauncherVersion(EncodeLobbyMetadata(hostCfg, 100), "v2.0.0")
	rv.pushEvent(RoomVoiceState{
		RoomID:         "room-guest-1",
		RoomKey:        roomKey,
		State:          roomStateInMatch,
		Enabled:        true,
		Entitled:       true,
		DiscordLobbyID: 888002,
		VoiceConfig:    hostMeta,
		Members: []RoomVoiceMember{
			{AccountID: "h", DiscordUserID: 100, ClientID: 1, Role: "host", VoiceStatus: "joined"},
			{AccountID: "g", DiscordUserID: 200, ClientID: 2, Role: "member", VoiceStatus: "joined"},
		},
		EffectiveHostID: 1,
		Version:         2,
	})

	// SDK lobby arrives without client metadata — authoritative Members still link UID 100 -> ClientID 1.
	lobby.setSnapshot(&LobbyStateSnapshot{
		LobbyID:           888002,
		Members:           []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}, {UserID: 200, DisplayName: "Guest"}},
		VoiceParticipants: []uint64{100, 200},
	})

	require.Eventually(t, func() bool {
		v := ctrl.SnapshotViewState()
		return v.LobbyID == 888002 && v.HostVerified && v.ActiveConfig.MaxDistance == 9.0 && v.LauncherVersionMismatch
	}, 2*time.Second, 20*time.Millisecond)

	vs := ctrl.SnapshotViewState()
	assert.Equal(t, "v2.0.0", vs.HostLauncherVersion)
	var hostLinked bool
	for _, p := range vs.Participants {
		if p.UserID == 100 && p.IsLinked && p.ClientID == 1 {
			hostLinked = true
		}
	}
	assert.True(t, hostLinked, "server-authoritative Members must link Discord UID to Among Us ClientID")

	// Blocking host locally mutes host audio target without modifying Discord lobby metadata.
	lobby.mu.Lock()
	lobby.blocked = []uint64{100}
	cb := lobby.blockListCb
	lobby.mu.Unlock()
	if cb != nil {
		cb()
	}
	require.Eventually(t, func() bool {
		voice.mu.Lock()
		defer voice.mu.Unlock()
		return voice.targets[100].Muted
	}, 2*time.Second, 20*time.Millisecond)
}

func TestController_HostConfigUpdateDebouncedViaRoomAPI(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-cfg-1", true)
	rv.enabled = true
	rv.discordLobbyID = 900111
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetLauncherVersion("v2.1.0")
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("CFGR", 1, 1, PhaseLobby, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true},
	}))
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 900111, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.createCalls >= 1
	}, 2*time.Second, 20*time.Millisecond)

	updated := DefaultRoomConfig()
	updated.MaxDistance = 12.5
	ctrl.UpdateHostRoomConfig(updated)
	// Fast-forward dirty timestamp so test doesn't wait full 2s debounce.
	ctrl.mu.Lock()
	ctrl.hostConfigDirtyAt = time.Now().Add(-hostConfigDebounce)
	ctrl.mu.Unlock()
	ctrl.wakeRunLoop(true)

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.updateCalls >= 1 && rv.lastUpdateConfig[MetaKeyRoomConfig] != ""
	}, 2*time.Second, 20*time.Millisecond)
	rv.mu.Lock()
	cfg, ok := decodeRoomConfigFromMap(rv.lastUpdateConfig)
	rv.mu.Unlock()
	require.True(t, ok)
	assert.Equal(t, float32(12.5), cfg.MaxDistance)
}

func TestController_RoomClosedAndNotFoundRecovery(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-rec-1", true)
	rv.enabled = true
	rv.discordLobbyID = 444111
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	snap := sampleGameSnap("RECO", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}})
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	ctrl.OnGameSnapshot(snap)
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 444111, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyID == 444111
	}, 2*time.Second, 20*time.Millisecond)

	// Server emits room.closed -> controller detaches and re-creates room on next reconcile.
	rv.mu.Lock()
	rv.roomID = "room-rec-2"
	rv.enabled = false
	rv.discordLobbyID = 0
	rv.version = 1
	rv.mu.Unlock()
	rv.pushEvent(RoomVoiceState{
		RoomID:  "room-rec-1",
		RoomKey: roomKey,
		State:   roomStateClosed,
	})

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		calls := rv.createCalls
		rv.mu.Unlock()
		return calls >= 2 && ctrl.SnapshotDiagnostics().RoomID == "room-rec-2"
	}, 3*time.Second, 20*time.Millisecond)

	// Heartbeat ErrRoomNotFound triggers re-create as well.
	rv.mu.Lock()
	rv.heartbeatErr = ErrRoomNotFound
	rv.mu.Unlock()
	ctrl.mu.Lock()
	ctrl.roomSessionLastHeartbeatAt = time.Time{}
	ctrl.mu.Unlock()
	ctrl.wakeRunLoop(true)

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.heartbeatCalls >= 1 && rv.createCalls >= 3
	}, 3*time.Second, 20*time.Millisecond)
}

func TestController_ManualLeaveAndRejoinReuseBotLobby(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-rejoin-1", true)
	rv.enabled = true
	rv.discordLobbyID = 555222
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("RJIN", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 555222, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)

	ctrl.ManualLeave()
	vs := ctrl.SnapshotViewState()
	assert.Equal(t, CallStatusDisconnected, vs.CallStatus)
	assert.Zero(t, vs.LobbyID)
	assert.True(t, vs.CanReconnectVC)

	// ManualJoin re-attaches directly to the existing Bot lobby without disabling server room VC.
	ctrl.ManualJoin()
	require.Eventually(t, func() bool {
		v := ctrl.SnapshotViewState()
		return v.LobbyID == 555222 && v.CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)
}

func TestController_VCCapacityAndFeatureNotEnabledErrors(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-cap-1", true)
	rv.updateErr = ErrRoomVoiceVCCapacityReached

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("CAPS", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))

	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LastError == ErrRoomVoiceVCCapacityReached.Error()
	}, 2*time.Second, 20*time.Millisecond)
	assert.False(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// FeatureNotEnabled disables hostVCFlagAllowed silently.
	rv.mu.Lock()
	rv.updateErr = ErrRoomVoiceFeatureNotEnabled
	rv.mu.Unlock()
	ctrl.SetHostRoomVoiceEnabled(true)
	require.Eventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return !ctrl.hostVCFlagAllowed
	}, 2*time.Second, 20*time.Millisecond)
	assert.Empty(t, ctrl.SnapshotViewState().LastError)
}

func TestController_LobbyDeletedEndsCallAndClearsActiveLobby(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-del-1", true)
	rv.enabled = true
	rv.discordLobbyID = 666333
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("DELL", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 666333, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)

	lobby.triggerLobbyDeleted(666333)
	require.Eventually(t, func() bool {
		voice.mu.Lock()
		endCalls := voice.endCalls
		voice.mu.Unlock()
		return endCalls >= 1 && ctrl.SnapshotViewState().LobbyID == 0
	}, 2*time.Second, 20*time.Millisecond)
}

func TestController_GhostSpoilerSafety(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Living local player cannot see a dead player until meeting/tasks reveal.
	ctrl.OnGameSnapshot(sampleGameSnap("GHST", 1, 1, PhaseTasks, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Alive", IsLocal: true, IsDead: false},
		{ClientID: 2, PlayerID: 1, Name: "Dead", IsDead: true},
	}))
	ctrl.mu.Lock()
	assert.Empty(t, ctrl.revealedDeadPlayers)
	ctrl.mu.Unlock()

	ctrl.OnGameSnapshot(sampleGameSnap("GHST", 1, 1, PhaseMeeting, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Alive", IsLocal: true, IsDead: false},
		{ClientID: 2, PlayerID: 1, Name: "Dead", IsDead: true},
	}))
	ctrl.mu.Lock()
	assert.True(t, ctrl.revealedDeadPlayers[1])
	ctrl.mu.Unlock()
}

func TestController_VoiceCallFailureTriggersMaxRetryLeave(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{startErr: errors.New("call failed")}
	rv := newMockRoomVoiceBackend("room-fail-1", true)
	rv.enabled = true
	rv.discordLobbyID = 777444
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("FAIL", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 777444, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LastError == "call failed"
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, uint64(777444), ctrl.SnapshotViewState().LobbyID)
}

func TestController_OnGameExitedLeavesRoomWithoutDisablingVC(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-exit-1", true)
	rv.enabled = true
	rv.discordLobbyID = 888555
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("EXIT", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 888555, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)

	ctrl.OnGameExited()

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		leaves := rv.leaveCalls
		stillEnabled := rv.enabled
		lastEnable := rv.lastUpdateEnable
		rv.mu.Unlock()
		return leaves >= 1 && stillEnabled && lastEnable == nil
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, CallStatusDisconnected, ctrl.SnapshotViewState().CallStatus)
	assert.Zero(t, ctrl.SnapshotViewState().LobbyID)
}

func TestController_OnDiscordLoggedOutEndsCallAndClearsLobby(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-out-1", true)
	rv.enabled = true
	rv.discordLobbyID = 888666
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("OUTX", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))
	ctrl.AcceptRoomVoice()
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 888666, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}}})

	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().CallStatus == CallStatusConnected
	}, 2*time.Second, 20*time.Millisecond)

	ctrl.OnDiscordLoggedOut()

	vs := ctrl.SnapshotViewState()
	assert.Equal(t, CallStatusDisconnected, vs.CallStatus)
	assert.Zero(t, vs.LobbyID)
	assert.False(t, vs.UserOptedIn)
}

func TestController_SetHostDefaultConfigAutoEnablesVC(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-auto-1", true)

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetHostVCFlagAllowed(true)
	ctrl.SetHostDefaultConfig(true, true)
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.OnGameSnapshot(sampleGameSnap("AUTO", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}}))

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.enabled && rv.discordLobbyID == 777001
	}, 2*time.Second, 20*time.Millisecond)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	assert.True(t, ctrl.SnapshotViewState().UserOptedIn)
}

func TestController_PresetGuestDecisionDeclinedSuppressesAutoJoin(t *testing.T) {
	lobby := newMockLobbyBackend(200)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-decl-1", false)
	rv.enabled = true
	rv.discordLobbyID = 888777
	rv.version = 2

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)

	snap := sampleGameSnap("DECL", 2, 1, PhaseLobby, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host"},
		{ClientID: 2, PlayerID: 1, Name: "Guest", IsLocal: true},
	})
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	ctrl.SetPresetGuestVoiceDecision(roomKey, RoomDecisionDeclined)
	ctrl.OnGameSnapshot(snap)
	lobby.setSnapshot(&LobbyStateSnapshot{LobbyID: 888777, Members: []LobbyMemberInfo{{UserID: 100, DisplayName: "Host"}, {UserID: 200, DisplayName: "Guest"}}})

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.createCalls >= 1 && ctrl.SnapshotViewState().RoomVCEnabled
	}, 2*time.Second, 20*time.Millisecond)

	// Give reconcile ticks a brief window to confirm it stays declined and never joins call.
	time.Sleep(150 * time.Millisecond)
	vs := ctrl.SnapshotViewState()
	assert.False(t, vs.UserOptedIn)
	assert.Zero(t, vs.LobbyID)
	assert.Equal(t, CallStatusDisconnected, vs.CallStatus)
	assert.True(t, vs.CanReconnectVC)
	voice.mu.Lock()
	assert.Zero(t, voice.startCalls)
	voice.mu.Unlock()
}

func TestController_LobbyLifecycleCreatingPermanentAndRetryAfter(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-lc-1", true)

	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.SetHostVCFlagAllowed(true)

	snap := sampleGameSnap("LIFE", 1, 1, PhaseLobby, []PlayerState{{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true}})
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
	ctrl.OnGameSnapshot(snap)

	require.Eventually(t, func() bool {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.sseSubCalls >= 1
	}, 2*time.Second, 20*time.Millisecond)

	// 1. creating status suppresses duplicate UpdateRoomVoice requests even on forced reconcile.
	ctrl.mu.Lock()
	vTrue := true
	ctrl.pendingHostVCIntent = &vTrue
	ctrl.pendingHostVCGen++
	ctrl.pendingHostVCRequestedAt = time.Now()
	ctrl.roomVCEnabled = true
	ctrl.userOptedIn = true
	ctrl.mu.Unlock()

	rv.pushEvent(RoomVoiceState{
		RoomID:           "room-lc-1",
		RoomKey:          roomKey,
		State:            "lobby",
		Enabled:          false,
		LobbyStatus:      "creating",
		IsAuthorizedHost: true,
		Version:          2,
	})
	require.Eventually(t, func() bool {
		return ctrl.SnapshotViewState().LobbyStatus == "creating"
	}, 2*time.Second, 20*time.Millisecond)

	beforeCalls := func() int {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.updateCalls
	}()
	ctrl.reconcileMembership(time.Now(), true)
	time.Sleep(100 * time.Millisecond)
	rv.mu.Lock()
	afterCreatingCalls := rv.updateCalls
	rv.mu.Unlock()
	assert.Equal(t, beforeCalls, afterCreatingCalls, "must not resend UpdateRoomVoice while creating")

	// 2. Permanent failure stops auto-retry and rolls back roomVCEnabled.
	rv.pushEvent(RoomVoiceState{
		RoomID:              "room-lc-1",
		RoomKey:             roomKey,
		State:               "lobby",
		Enabled:             false,
		LobbyStatus:         "failed",
		LobbyErrorCode:      "discord_unauthorized",
		LobbyErrorPermanent: true,
		IsAuthorizedHost:    true,
		Version:             3,
	})
	require.Eventually(t, func() bool {
		vs := ctrl.SnapshotViewState()
		return vs.LobbyStatus == "failed" && vs.LobbyErrorPermanent && !vs.RoomVCEnabled && vs.LastError == "discord_unauthorized"
	}, 2*time.Second, 20*time.Millisecond)
	diag := ctrl.SnapshotDiagnostics()
	assert.Equal(t, "failed", diag.ServerLobbyStatus)
	assert.Equal(t, "discord_unauthorized", diag.ServerLobbyErrorCode)
	assert.True(t, diag.ServerLobbyErrorPermanent)

	// 3. Transient failure honors RetryAfter and blocks forced reconcile until RetryAfter elapses.
	retryAt := time.Now().Add(30 * time.Second)
	ctrl.mu.Lock()
	ctrl.pendingHostVCIntent = &vTrue
	ctrl.pendingHostVCGen++
	ctrl.pendingHostVCRequestedAt = time.Now()
	ctrl.roomVCEnabled = true
	ctrl.applyServerRoomVoiceStateLocked(RoomVoiceState{
		RoomID:              "room-lc-1",
		RoomKey:             roomKey,
		State:               "lobby",
		Enabled:             false,
		LobbyStatus:         "failed",
		LobbyErrorCode:      "discord_rate_limited",
		LobbyErrorPermanent: false,
		LobbyRetryAfter:     retryAt,
		IsAuthorizedHost:    true,
		Version:             4,
	}, ctrl.roomStateGen, "room-lc-1", ctrl.pendingHostVCGen)
	ctrl.mu.Unlock()

	beforeTransientCalls := func() int {
		rv.mu.Lock()
		defer rv.mu.Unlock()
		return rv.updateCalls
	}()
	ctrl.reconcileMembership(time.Now(), true)
	time.Sleep(100 * time.Millisecond)
	rv.mu.Lock()
	afterTransientCalls := rv.updateCalls
	rv.mu.Unlock()
	assert.Equal(t, beforeTransientCalls, afterTransientCalls, "must honor LobbyRetryAfter before retrying")
	assert.Equal(t, "discord_rate_limited", ctrl.SnapshotViewState().LobbyErrorCode)
}

func TestController_ReviewAndStagingRegressions(t *testing.T) {
	lobby := newMockLobbyBackend(100)
	voice := &mockVoiceBackend{}
	rv := newMockRoomVoiceBackend("room-regr-1", true)
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()
	ctrl.SetRoomVoiceBackend(rv)
	ctrl.SetHostVCFlagAllowed(true)

	snap := sampleGameSnap("REGR", 1, 1, PhaseLobby, []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host", IsLocal: true},
		{ClientID: 2, PlayerID: 1, Name: "いかふぇ", IsLocal: false},
	})
	roomKey := ComputeRoomVoiceKey(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)

	ctrl.mu.Lock()
	ctrl.roomKey = roomKey
	ctrl.roomID = "room-regr-1"
	ctrl.roomSessionAuthorizedHost = true
	ctrl.wasHostInRoom = true
	ctrl.lastSnapshot = snap
	ctrl.lastSnapshotAt = time.Now()
	ctrl.ipcConnected = true
	ctrl.v2SessionSeen = true
	ctrl.mu.Unlock()

	// #2: Handover timeout (12s) must not expire pendingHostVCIntent while waiting on RetryAfter or creating.
	baseNow := time.Now()
	vTrue := true
	ctrl.mu.Lock()
	ctrl.pendingHostVCIntent = &vTrue
	ctrl.pendingHostVCGen = 1
	ctrl.pendingHostVCRequestedAt = baseNow
	ctrl.roomVCEnabled = true
	ctrl.userOptedIn = true
	ctrl.roomLobbyStatus = "creating"
	ctrl.mu.Unlock()

	ctrl.reconcileMembership(baseNow.Add(roomVCHandoverTimeout+5*time.Second), false)
	ctrl.mu.Lock()
	assert.NotNil(t, ctrl.pendingHostVCIntent, "must not time out pendingHostVCIntent while creating")
	ctrl.roomLobbyStatus = "failed"
	ctrl.roomVCSyncNextAttemptAt = baseNow.Add(30 * time.Second)
	ctrl.mu.Unlock()

	ctrl.reconcileMembership(baseNow.Add(roomVCHandoverTimeout+5*time.Second), false)
	ctrl.mu.Lock()
	assert.NotNil(t, ctrl.pendingHostVCIntent, "must not time out pendingHostVCIntent during RetryAfter backoff")
	ctrl.mu.Unlock()

	// #3: Stale HTTP failure response (confirmedIntentGen=1) must not cancel newer intent (gen=2).
	ctrl.mu.Lock()
	ctrl.pendingHostVCGen = 2
	ctrl.applyServerRoomVoiceStateLocked(RoomVoiceState{
		RoomID:              "room-regr-1",
		RoomKey:             roomKey,
		State:               "lobby",
		Enabled:             false,
		LobbyStatus:         "failed",
		LobbyErrorCode:      "discord_unauthorized",
		LobbyErrorPermanent: true,
		IsAuthorizedHost:    true,
		Version:             10,
	}, ctrl.roomStateGen, "room-regr-1", 1)
	assert.NotNil(t, ctrl.pendingHostVCIntent, "stale HTTP failure must not cancel newer intent")
	assert.True(t, ctrl.roomVCEnabled)
	ctrl.mu.Unlock()

	// #5: Duplicate delivery of the same failed snapshot version must not double-increment fail count.
	ctrl.mu.Lock()
	ctrl.roomVCSyncFailCount = 0
	ctrl.roomVCSyncNextAttemptAt = time.Time{}
	ctrl.lastAppliedFailedVersion = 0
	expiredRetry := time.Now().Add(-time.Second)
	failedSnap := RoomVoiceState{
		RoomID:           "room-regr-1",
		RoomKey:          roomKey,
		State:            "lobby",
		Enabled:          false,
		LobbyStatus:      "failed",
		LobbyErrorCode:   "discord_upstream_error",
		LobbyRetryAfter:  expiredRetry,
		IsAuthorizedHost: true,
		Version:          11,
	}
	ctrl.applyServerRoomVoiceStateLocked(failedSnap, ctrl.roomStateGen, "room-regr-1", 2)
	firstFailCount := ctrl.roomVCSyncFailCount
	firstNextAt := ctrl.roomVCSyncNextAttemptAt
	ctrl.applyServerRoomVoiceStateLocked(failedSnap, ctrl.roomStateGen, "room-regr-1", 0) // duplicate via SSE
	assert.Equal(t, firstFailCount, ctrl.roomVCSyncFailCount)
	assert.Equal(t, firstNextAt, ctrl.roomVCSyncNextAttemptAt)
	ctrl.mu.Unlock()

	// #4: When pendingHostVCIntent is nil (already active VC) and server reports failed + Enabled=false,
	// controller must apply Enabled=false and request leave from active lobby.
	ctrl.mu.Lock()
	ctrl.pendingHostVCIntent = nil
	ctrl.roomVCEnabled = true
	ctrl.userOptedIn = true
	ctrl.activeLobbyID = 777999
	shouldLeave, changed, _ := ctrl.applyServerRoomVoiceStateLocked(RoomVoiceState{
		RoomID:              "room-regr-1",
		RoomKey:             roomKey,
		State:               "lobby",
		Enabled:             false,
		LobbyStatus:         "failed",
		LobbyErrorCode:      "discord_lobby_not_found",
		LobbyErrorPermanent: false,
		IsAuthorizedHost:    true,
		Version:             12,
	}, ctrl.roomStateGen, "room-regr-1", 0)
	assert.True(t, shouldLeave)
	assert.True(t, changed)
	assert.False(t, ctrl.roomVCEnabled)
	assert.False(t, ctrl.userOptedIn)
	ctrl.mu.Unlock()

	// Staging Bug A: Bot-added lobby member not in voice call must NOT appear as VC-connected "User <id>".
	// Linked in-game player appears in non-VC list with in-game name; unlinked offline member is omitted.
	ctrl.mu.Lock()
	ctrl.roomVCEnabled = true
	ctrl.userOptedIn = true
	ctrl.activeLobbyID = 888999
	ctrl.roomDiscordLobbyID = 888999
	ctrl.roomMembers = []RoomVoiceMember{
		{AccountID: "host-acc", DiscordUserID: 100, ClientID: 1, Role: "host", VoiceStatus: "joined"},
		{AccountID: "guest-acc", DiscordUserID: 1586366094841479190, ClientID: 2, Role: "member", VoiceStatus: "joined"},
	}
	ctrl.cachedSnapshot = &LobbyStateSnapshot{
		LobbyID: 888999,
		Members: []LobbyMemberInfo{
			{UserID: 100, DisplayName: "ikafly", Connected: true, Metadata: map[string]string{"client_id": "1"}},
			{UserID: 1586366094841479190, DisplayName: "", Connected: false, Metadata: map[string]string{"client_id": "2"}},
			{UserID: 999999999, DisplayName: "", Connected: false},
		},
		VoiceParticipants: []uint64{100},
	}
	ctrl.mu.Unlock()
	ctrl.mapper.SyncMembers(ctrl.cachedSnapshot.Members)

	vs := ctrl.SnapshotViewState()
	require.Len(t, vs.Participants, 2)
	assert.Equal(t, uint64(100), vs.Participants[0].UserID)
	assert.True(t, vs.Participants[0].IsConnectedToVC)
	assert.Equal(t, "いかふぇ", vs.Participants[1].DisplayName)
	assert.False(t, vs.Participants[1].IsConnectedToVC)
	assert.Equal(t, 2, vs.Participants[1].ClientID)

	// Staging Bug B: UID mismatch between local Discord SDK and server SelfDiscordUserID surfaces clear error.
	ctrl.mu.Lock()
	ctrl.activeLobbyID = 0
	ctrl.roomDiscordLobbyID = 888999
	ctrl.roomSelfDiscordUserID = 1586366094841479190 // server thinks guest is provisional UID, local SDK is UID 100
	ctrl.lastError = ""
	ctrl.mu.Unlock()
	ctrl.reconcileMembership(time.Now(), false)
	assert.Contains(t, ctrl.SnapshotViewState().LastError, "Discord account mismatch")
}
