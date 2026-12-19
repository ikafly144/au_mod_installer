package proximity

import (
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockLobbyBackend struct {
	mu           sync.Mutex
	loggedIn     bool
	notReady     bool
	uid          uint64
	joinCount    int
	updateCount  int
	leaveCount   int
	lastSecret   string
	lastLobby    map[string]string
	lastMember   map[string]string
	nextLobbyID  uint64
	snap         *LobbyStateSnapshot
	rateLimitErr bool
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

func (m *mockLobbyBackend) UpdateProximityLobbyMetadata(lobbyID uint64, secret string, lobbyMeta, memberMeta map[string]string, cb func(err error)) {
	m.mu.Lock()
	m.updateCount++
	if lobbyMeta != nil {
		m.lastLobby = maps.Clone(lobbyMeta)
		if m.snap != nil {
			m.snap.Metadata = maps.Clone(lobbyMeta)
		}
	}
	if memberMeta != nil {
		m.lastMember = maps.Clone(memberMeta)
	}
	m.mu.Unlock()
	if cb != nil {
		cb(nil)
	}
}

func (m *mockLobbyBackend) LeaveProximityLobby(lobbyID uint64, cb func(err error)) {
	m.mu.Lock()
	m.leaveCount++
	m.snap = nil
	m.mu.Unlock()
	if cb != nil {
		cb(nil)
	}
}

func (m *mockLobbyBackend) GetProximityLobbySnapshot(lobbyID uint64) (*LobbyStateSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snap == nil || m.snap.LobbyID != lobbyID {
		return nil, false
	}
	return m.snap, true
}

func (m *mockLobbyBackend) AddLobbyChangedCallback(cb func(lobbyID uint64)) int { return 1 }
func (m *mockLobbyBackend) RemoveLobbyChangedCallback(id int)                   {}

type mockVoiceBackend struct {
	mu           sync.Mutex
	startedLobby uint64
	startedMode  SpatialMode
	startCount   int
	endCount     int
	status       VoiceCallStatus
	lastTargets  map[uint64]ParticipantAudioTarget
	selfMute     bool
	selfDeaf     bool
}

func (m *mockVoiceBackend) StartCall(lobbyID uint64, mode SpatialMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.startCount++
	m.startedLobby = lobbyID
	m.startedMode = mode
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
func (m *mockVoiceBackend) GetSpeakingUsers() map[uint64]bool              { return nil }
func (m *mockVoiceBackend) AddCallStateChangedCallback(cb func()) int      { return 1 }
func (m *mockVoiceBackend) RemoveCallStateChangedCallback(id int)          {}

func TestControllerLifecycleAndSpatialModeSwitch(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, nextLobbyID: 555}
	voice := &mockVoiceBackend{status: CallStatusDisconnected}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	// Feed simulated room snapshot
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
			{ClientID: 2, PlayerID: 1, Name: "Remote", X: 2.0, Y: 0},
		},
	}
	ctrl.OnGameSnapshot(snap)

	// Wait for joinSettleDelay (350ms) + evaluation tick
	require.Eventually(t, func() bool {
		vs := ctrl.SnapshotViewState()
		return vs.LobbyID == 555 && vs.CallStatus == CallStatusConnected && len(vs.Participants) == 2
	}, 2*time.Second, 30*time.Millisecond)

	vsNow := ctrl.SnapshotViewState()
	require.Len(t, vsNow.Participants, 2)
	assert.True(t, vsNow.Participants[0].IsSelf)
	assert.Equal(t, uint64(100), vsNow.Participants[0].UserID)
	assert.False(t, vsNow.Participants[1].IsSelf)
	assert.Equal(t, uint64(200), vsNow.Participants[1].UserID)

	voice.mu.Lock()
	assert.Equal(t, 1, voice.startCount)
	assert.Equal(t, SpatialModeVolumeOnly, voice.startedMode)
	target, ok := voice.lastTargets[200]
	voice.mu.Unlock()
	require.True(t, ok)
	assert.False(t, target.Muted)
	assert.InDelta(t, 2.0, target.Distance, 0.01)

	// Switching spatial mode restarts call with new mode
	ctrl.SetSpatialMode(SpatialModeStereoDSP)
	voice.mu.Lock()
	assert.Equal(t, 2, voice.startCount)
	assert.Equal(t, 1, voice.endCount)
	assert.Equal(t, SpatialModeStereoDSP, voice.startedMode)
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

func TestControllerRateLimitBackoff(t *testing.T) {
	lobby := &mockLobbyBackend{loggedIn: true, uid: 100, rateLimitErr: true}
	voice := &mockVoiceBackend{}
	ctrl := NewController(lobby, voice)
	defer ctrl.Close()

	ctrl.OnLegacyLobbyInfo(true, "RATE01", "1.1.1.1", 22023, "", 0, "Joined", true)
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
