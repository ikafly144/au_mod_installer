package proximity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
)

const (
	evalInterval                 = 50 * time.Millisecond // 20Hz audio spatial update
	uiNotifyInterval             = 100 * time.Millisecond
	ipcStaleThreshold            = 3 * time.Second
	joinSettleDelay              = 350 * time.Millisecond
	joinMaxWaitDelay             = 1500 * time.Millisecond
	memberMetaDebounce           = 1500 * time.Millisecond
	hostConfigDebounce           = 2000 * time.Millisecond
	disconnectGraceDelay         = 3000 * time.Millisecond
	rateLimitBackoff             = 2 * time.Minute
	joiningTimeout               = 15 * time.Second
	callRetryInitialBackoff      = 2 * time.Second
	callRetryMaxBackoff          = 15 * time.Second
	callStartGraceDelay          = 3 * time.Second
	maxConsecutiveCallFails      = 3
	missingLobbySnapTimeout      = 3 * time.Second
	legacyFallbackGrace          = 3 * time.Second
	roomPromptSettleDelay        = 500 * time.Millisecond
	roomSessionHeartbeatInterval = 30 * time.Second
	roomSessionRetryInterval     = 3 * time.Second
	roomSSEReconnectInitial      = 1 * time.Second
	roomSSEReconnectMax          = 15 * time.Second
	roomVCHandoverTimeout        = 12 * time.Second
	roomVCSyncRetryInterval      = 2 * time.Second
	staleRoomLeaveRetryBaseDelay = 200 * time.Millisecond
	staleRoomLeaveMaxRetries     = 3
	presetGuestDecisionTTL       = 15 * time.Minute
	maxPresetGuestDecisions      = 16
)

type presetGuestDecision struct {
	decision RoomDecision
	setAt    time.Time
}

type staleRoomSessionKey struct {
	roomKey  string
	clientID int
}

// Controller coordinates Among Us game state, Discord lobby synchronization,
// 20Hz spatial audio evaluation, and read-only UI ViewState notifications.
type Controller struct {
	lobby     LobbyBackend
	voice     VoiceBackend
	roomVoice RoomVoiceBackend
	mapper    *PlayerMapper

	mu sync.Mutex

	stereoEnabled   bool
	launcherVersion string
	userPrefs       UserAudioPrefs
	defaultCfg      RoomConfig

	// Per-room VC activation & signaling state
	roomStateGen               uint64
	roomKey                    string
	roomVCEnabled              bool
	userOptedIn                bool
	hostDefaultEnabled         bool
	hostDefaultPrompted        bool
	hostVCFlagAllowed          bool
	guestVCJoinFlagAllowed     bool
	wasNonHostInRoom           bool
	presetGuestDecisions       map[string]presetGuestDecision
	hostPromptState            RoomDecision
	guestDecision              RoomDecision
	pendingHostEnable          bool
	wasHostInRoom              bool
	roomSessionToken           string
	roomJoinNonce              string
	roomJoinNonceClientID      int
	roomSessionClientID        int
	roomSessionHostClientID    int
	roomSessionVersion         uint64
	roomSessionEffectiveHost   int
	roomSessionAuthorizedHost  bool
	roomSessionServerEnabled   bool
	roomSessionUnavailable     bool
	roomSessionFeatureBlocked  bool
	roomSessionJoinInFlight    bool
	roomSessionJoinSeq         uint64
	roomSessionJoiningClientID int
	roomSessionUpdateInFlight  bool
	roomSessionUpdateSeq       uint64
	roomSessionNextAttemptAt   time.Time
	roomSessionLastHeartbeatAt time.Time
	roomSSECancel              context.CancelFunc
	roomSSEConnected           bool
	roomSSERetryAt             time.Time
	roomSSEFailCount           int
	pendingHostVCIntent        *bool
	pendingHostVCGen           uint64
	pendingHostVCRequestedAt   time.Time
	roomVCSyncInFlight         bool
	roomVCSyncSeq              uint64
	lastRoomVCSyncAttemptAt    time.Time
	lastRoomVCSyncErr          bool
	roomCallEpochFloor         uint64
	roomVoiceGen               uint64
	onRoomVoiceJoinDone        func()
	pendingStaleLeaves         map[staleRoomSessionKey]int
	staleLeaveRetryDelay       time.Duration

	// Game / IPC state
	ipcConnected    bool
	v2SessionSeen   bool
	lastSnapshot    *GameSnapshot
	lastSnapshotAt  time.Time
	legacyRoom      *legacyRoomInfo
	legacyRoomSince time.Time

	// Active Discord lobby / call state
	sessionGen               uint64
	joinAttemptID            uint64
	currentSecret            string
	joiningSecret            string
	joiningStartedAt         time.Time
	activeLobbyID            uint64
	orphanLobbyID            uint64
	manualDisconnected       bool
	manualDisconnectedSecret string
	manualJoinSecret         string
	manualJoinPending        bool
	callStartedLobbyID       uint64
	callEpoch                uint64
	activeCallEpoch          uint64
	callStartedAt            time.Time
	callRetryAt              time.Time
	callFailCount            int
	missingSnapSince         time.Time
	lastSentMemberMeta       map[string]string
	lastSentHostCfg          *RoomConfig

	// Timers / debouncing (timestamps evaluated in ticker or via scheduled timers)
	roomDetectedAt      time.Time
	disconnectedAt      time.Time
	memberMetaDirtyAt   time.Time
	hostConfigDirtyAt   time.Time
	pendingHostCfg      *RoomConfig
	hostCfgGen          uint64
	hostUpdateInFlight  bool
	hostUpdateGen       uint64
	rateLimitUntil      time.Time
	lastError           string
	lastLeaveErrLobbyID uint64
	noAudioInputWarning bool
	pttActive           bool

	// Rule evaluation history
	prevTargets             map[uint64]ParticipantAudioTarget
	activeConfig            RoomConfig
	hostVerified            bool
	isLocalHost             bool
	hostLauncherVersion     string
	launcherVersionMismatch bool
	blockedByLocal          map[uint64]bool
	cachedSnapshot          *LobbyStateSnapshot

	// Spoiler-safe ghost reveal tracking
	ghostTrackLobbyCode string
	lastObservedPhase   GamePhase
	revealedDeadPlayers map[int]bool

	// Listener subscriptions
	listenersMu      sync.RWMutex
	listeners        map[int]func(ViewState)
	nextListenerID   int
	lastUINotifyTime time.Time

	lobbyCbID        int
	lobbyDeletedCbID int
	blockListCbID    int
	voiceCbID        int
	reconcileCh      chan struct{}
	forceReconcile   bool
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
}

type legacyRoomInfo struct {
	Connected      bool
	LobbyCode      string
	ServerIP       string
	ServerPort     int
	MatchMakerIP   string
	MatchMakerPort int
	GameState      string
	IsHost         bool
}

// NewController constructs a proximity voice Controller and starts its 20Hz evaluation loop.
func NewController(lobby LobbyBackend, voice VoiceBackend) *Controller {
	c := &Controller{
		lobby:                  lobby,
		voice:                  voice,
		mapper:                 NewPlayerMapper(),
		stereoEnabled:          true,
		hostVCFlagAllowed:      true,
		guestVCJoinFlagAllowed: true,
		defaultCfg:             DefaultRoomConfig(),
		activeConfig:           DefaultRoomConfig(),
		userPrefs: UserAudioPrefs{
			ParticipantVolumes: make(map[uint64]float32),
			LocalMuted:         make(map[uint64]bool),
		},
		prevTargets:          make(map[uint64]ParticipantAudioTarget),
		revealedDeadPlayers:  make(map[int]bool),
		pendingStaleLeaves:   make(map[staleRoomSessionKey]int),
		presetGuestDecisions: make(map[string]presetGuestDecision),
		listeners:            make(map[int]func(ViewState)),
		reconcileCh:          make(chan struct{}, 1),
	}

	ctx, cancel := context.WithCancel(context.Background())
	c.ctx = ctx
	c.cancel = cancel

	if lobby != nil {
		c.lobbyCbID = lobby.AddLobbyChangedCallback(func(lobbyID uint64) {
			c.mu.Lock()
			match := c.activeLobbyID != 0 && c.activeLobbyID == lobbyID
			c.mu.Unlock()
			if match {
				c.wakeRunLoop(false)
				c.notifyUI(true)
			}
		})
		c.lobbyDeletedCbID = lobby.AddLobbyDeletedCallback(c.onLobbyDeleted)
		if bp, ok := lobby.(BlockListProvider); ok {
			c.blockListCbID = bp.AddBlockListChangedCallback(func() {
				c.mu.Lock()
				if c.activeLobbyID != 0 {
					c.memberMetaDirtyAt = time.Now().Add(-memberMetaDebounce)
				}
				c.mu.Unlock()
				c.wakeRunLoop(false)
				c.notifyUI(true)
			})
		}
	}
	if voice != nil {
		c.voiceCbID = voice.AddCallStateChangedCallback(func() {
			c.notifyUI(true)
		})
	}

	c.wg.Add(1)
	go c.runLoop(ctx)

	return c
}

// Close stops the evaluation loop and unregisters backend callbacks.
func (c *Controller) Close() {
	c.mu.Lock()
	c.sessionGen++
	c.roomStateGen++
	leaveGen := c.sessionGen
	c.joiningSecret = ""
	c.joiningStartedAt = time.Time{}
	orphanID := c.orphanLobbyID
	c.orphanLobbyID = 0
	oldRoomKey, oldToken, cancelSSE := c.detachRoomSessionLocked()
	c.mu.Unlock()

	if cancelSSE != nil {
		cancelSSE()
	}
	c.finishDetachRoomSession(oldRoomKey, oldToken, nil)
	if orphanID != 0 {
		c.leaveLobbyWithRetry(orphanID, leaveGen, 0)
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
	if c.lobby != nil && c.lobbyCbID != 0 {
		c.lobby.RemoveLobbyChangedCallback(c.lobbyCbID)
	}
	if c.lobby != nil && c.lobbyDeletedCbID != 0 {
		c.lobby.RemoveLobbyDeletedCallback(c.lobbyDeletedCbID)
	}
	if bp, ok := c.lobby.(BlockListProvider); ok && c.blockListCbID != 0 {
		bp.RemoveBlockListChangedCallback(c.blockListCbID)
	}
	if c.voice != nil && c.voiceCbID != 0 {
		c.voice.RemoveCallStateChangedCallback(c.voiceCbID)
	}
}

// AddViewStateListener subscribes to ViewState updates and returns the listener ID.
func (c *Controller) AddViewStateListener(cb func(ViewState)) int {
	if cb == nil {
		return 0
	}
	c.listenersMu.Lock()
	c.nextListenerID++
	id := c.nextListenerID
	c.listeners[id] = cb
	c.listenersMu.Unlock()

	cb(c.SnapshotViewState())
	return id
}

// RemoveViewStateListener unregisters a ViewState listener.
func (c *Controller) RemoveViewStateListener(id int) {
	if id == 0 {
		return
	}
	c.listenersMu.Lock()
	delete(c.listeners, id)
	c.listenersMu.Unlock()
}

// SetRoomVoiceBackend sets the server-backed room voice signaling backend.
func (c *Controller) SetRoomVoiceBackend(backend RoomVoiceBackend) {
	c.mu.Lock()
	oldBackend := c.roomVoice
	oldRoomKey, oldToken, cancelSSE := c.detachRoomSessionLocked()
	c.roomVoice = backend
	c.roomVoiceGen++
	clear(c.pendingStaleLeaves)
	c.roomSessionUnavailable = false
	c.mu.Unlock()

	if cancelSSE != nil {
		cancelSSE()
	}
	if oldBackend != nil && oldRoomKey != "" && oldToken != "" {
		go func() {
			_ = oldBackend.LeaveRoomVoiceSession(oldRoomKey, oldToken)
		}()
	}
	c.wakeRunLoop(false)
}

func generateRoomJoinNonce() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func (c *Controller) hasRoomSessionIDsSourceLocked() bool {
	return c.v2SessionSeen || c.lastSnapshot != nil
}

func (c *Controller) legacyIPCBlockedLocked() bool {
	return c.roomVoice != nil && !c.roomSessionUnavailable && !c.hasRoomSessionIDsSourceLocked()
}

func (c *Controller) startVoiceCall(lobbyID, epoch uint64) error {
	if c.voice == nil {
		return nil
	}
	if ev, ok := c.voice.(CallEpochVoiceBackend); ok {
		return ev.StartCallWithEpoch(lobbyID, epoch)
	}
	return c.voice.StartCall(lobbyID)
}

func (c *Controller) endVoiceCall(lobbyID, epoch uint64) error {
	if c.voice == nil {
		return nil
	}
	if ev, ok := c.voice.(CallEpochVoiceBackend); ok {
		return ev.EndCallWithEpoch(lobbyID, epoch)
	}
	return c.voice.EndCall(lobbyID)
}

func (c *Controller) detachRoomSessionLocked() (oldRoomKey, oldToken string, cancelSSE context.CancelFunc) {
	oldRoomKey = c.roomKey
	oldToken = c.roomSessionToken
	cancelSSE = c.roomSSECancel
	c.roomSessionToken = ""
	c.roomJoinNonce = ""
	c.roomJoinNonceClientID = 0
	c.roomSessionClientID = 0
	c.roomSessionHostClientID = 0
	c.roomSessionVersion = 0
	c.roomSessionEffectiveHost = 0
	c.roomSessionAuthorizedHost = false
	c.roomSessionServerEnabled = false
	c.roomSessionFeatureBlocked = false
	c.roomSessionJoinInFlight = false
	c.roomSessionJoinSeq++
	c.roomSessionJoiningClientID = 0
	c.roomSessionUpdateInFlight = false
	c.roomSessionUpdateSeq++
	c.roomSessionNextAttemptAt = time.Time{}
	c.roomSessionLastHeartbeatAt = time.Time{}
	c.roomSSECancel = nil
	c.roomSSEConnected = false
	c.roomSSERetryAt = time.Time{}
	c.roomSSEFailCount = 0
	c.pendingHostVCIntent = nil
	c.pendingHostVCRequestedAt = time.Time{}
	c.roomVCSyncInFlight = false
	c.roomVCSyncSeq++
	c.lastRoomVCSyncAttemptAt = time.Time{}
	c.lastRoomVCSyncErr = false
	return oldRoomKey, oldToken, cancelSSE
}

func (c *Controller) finishDetachRoomSession(oldRoomKey, oldToken string, cancelSSE context.CancelFunc) {
	if cancelSSE != nil {
		cancelSSE()
	}
	if oldRoomKey == "" || oldToken == "" {
		return
	}
	c.mu.Lock()
	backend := c.roomVoice
	c.mu.Unlock()
	if backend != nil {
		go func() {
			_ = backend.LeaveRoomVoiceSession(oldRoomKey, oldToken)
		}()
	}
}

func (c *Controller) resetPerRoomStateLocked(newRoomKey string, isHost bool) (oldRoomKey, oldToken string, cancelSSE context.CancelFunc) {
	oldRoomKey, oldToken, cancelSSE = c.detachRoomSessionLocked()
	c.roomStateGen++
	c.roomKey = newRoomKey
	c.roomVCEnabled = false
	c.userOptedIn = false
	c.hostPromptState = RoomDecisionUndecided
	c.guestDecision = RoomDecisionUndecided
	c.wasHostInRoom = isHost
	c.wasNonHostInRoom = false
	c.manualDisconnected = false
	c.manualDisconnectedSecret = ""
	c.manualJoinSecret = ""
	c.manualJoinPending = false
	if newRoomKey != "" && !isHost {
		if preset, ok := c.presetGuestDecisions[newRoomKey]; ok {
			delete(c.presetGuestDecisions, newRoomKey)
			if time.Since(preset.setAt) <= presetGuestDecisionTTL {
				switch preset.decision {
				case RoomDecisionAccepted:
					c.guestDecision = RoomDecisionAccepted
					c.userOptedIn = true
				case RoomDecisionDeclined:
					c.guestDecision = RoomDecisionDeclined
					c.manualDisconnected = true
				}
			}
		}
	}
	c.lastSentMemberMeta = nil
	c.lastSentHostCfg = nil
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.roomCallEpochFloor = c.callEpoch
	c.joinAttemptID++
	return oldRoomKey, oldToken, cancelSSE
}

// SetStereoEnabled enables or disables left/right stereo panning without restarting the call.
// Distance attenuation and muffling filters remain active when disabled.
func (c *Controller) SetStereoEnabled(enabled bool) {
	c.mu.Lock()
	if c.stereoEnabled == enabled {
		c.mu.Unlock()
		return
	}
	c.stereoEnabled = enabled
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetLauncherVersion sets the local launcher version reported in lobby/member metadata
// and used to warn when connected to a host running a different launcher version.
func (c *Controller) SetLauncherVersion(version string) {
	norm := versioning.NormalizeLauncherVersion(version)
	c.mu.Lock()
	if c.launcherVersion == norm {
		c.mu.Unlock()
		return
	}
	c.launcherVersion = norm
	active := c.activeLobbyID != 0
	if active {
		c.memberMetaDirtyAt = time.Now().Add(-memberMetaDebounce)
	}
	c.mu.Unlock()
	if active {
		c.wakeRunLoop(false)
	}
	c.notifyUI(true)
}

func (c *Controller) hasFreshV2Locked(now time.Time) bool {
	return c.ipcConnected && c.lastSnapshot != nil && now.Sub(c.lastSnapshotAt) <= ipcStaleThreshold
}

func (c *Controller) inGameRoomLocked(now time.Time) bool {
	if c.hasFreshV2Locked(now) {
		return c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != ""
	}
	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		return true
	}
	if !c.v2SessionSeen && c.legacyRoom != nil && c.legacyRoom.Connected && strings.TrimSpace(c.legacyRoom.LobbyCode) != "" {
		return true
	}
	return false
}

func (c *Controller) isLocalHostLocked(now time.Time) bool {
	if c.hasFreshV2Locked(now) {
		if !c.lastSnapshot.Connected || strings.TrimSpace(c.lastSnapshot.LobbyCode) == "" {
			return false
		}
		s := c.lastSnapshot
		return s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
	}
	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		s := c.lastSnapshot
		return s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
	}
	if !c.v2SessionSeen && c.legacyRoom != nil && c.legacyRoom.Connected && strings.TrimSpace(c.legacyRoom.LobbyCode) != "" {
		return c.legacyRoom.IsHost
	}
	return false
}

// SetDefaultHostConfig updates the local user's preferred RoomConfig used when hosting.
func (c *Controller) SetDefaultHostConfig(cfg RoomConfig) {
	now := time.Now()
	clean := cfg.Sanitize()
	c.mu.Lock()
	c.defaultCfg = clean
	if c.activeLobbyID == 0 {
		if !c.inGameRoomLocked(now) || c.isLocalHostLocked(now) {
			c.activeConfig = clean
		} else {
			c.activeConfig = DefaultRoomConfig()
		}
	} else if c.isLocalHost {
		c.activeConfig = clean
		cfgCopy := clean
		c.hostCfgGen++
		c.pendingHostCfg = &cfgCopy
		c.hostConfigDirtyAt = now
	}
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetUserPrefs replaces user volume / local mute preferences (e.g., on startup load).
func (c *Controller) SetUserPrefs(prefs UserAudioPrefs) {
	c.mu.Lock()
	c.userPrefs = UserAudioPrefs{
		ParticipantVolumes: make(map[uint64]float32, len(prefs.ParticipantVolumes)),
		LocalMuted:         make(map[uint64]bool, len(prefs.LocalMuted)),
	}
	maps.Copy(c.userPrefs.ParticipantVolumes, prefs.ParticipantVolumes)
	maps.Copy(c.userPrefs.LocalMuted, prefs.LocalMuted)
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetUserVolume sets an individual participant's volume percentage [0, 200].
func (c *Controller) SetUserVolume(uid uint64, pct float32) {
	pct = clampFloat32(pct, 0, 200)
	c.mu.Lock()
	if c.userPrefs.ParticipantVolumes == nil {
		c.userPrefs.ParticipantVolumes = make(map[uint64]float32)
	}
	c.userPrefs.ParticipantVolumes[uid] = pct
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetUserLocalMute sets an individual participant's local mute flag.
func (c *Controller) SetUserLocalMute(uid uint64, muted bool) {
	c.mu.Lock()
	if c.userPrefs.LocalMuted == nil {
		c.userPrefs.LocalMuted = make(map[uint64]bool)
	}
	if muted {
		c.userPrefs.LocalMuted[uid] = true
	} else {
		delete(c.userPrefs.LocalMuted, uid)
	}
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetManualPlayerLink overrides Discord UID <-> Among Us ClientID mapping.
func (c *Controller) SetManualPlayerLink(uid uint64, clientID int) {
	c.mapper.SetManualOverride(uid, clientID)
	c.notifyUI(true)
}

// SetNoAudioInputWarning updates the UI warning state from Discord SDK no-audio-input callback.
func (c *Controller) SetNoAudioInputWarning(noInput bool) {
	c.mu.Lock()
	changed := c.noAudioInputWarning != noInput
	c.noAudioInputWarning = noInput
	c.mu.Unlock()
	if changed {
		c.notifyUI(true)
	}
}

// SetPTTActive tracks PTT press/release state for voice backend and UI indicator.
func (c *Controller) SetPTTActive(active bool) {
	c.mu.Lock()
	changed := c.pttActive != active
	c.pttActive = active
	c.mu.Unlock()
	if c.voice != nil {
		c.voice.SetPTTActive(active)
	}
	if changed {
		c.notifyUI(true)
	}
}

// UpdateHostRoomConfig stages an updated RoomConfig as the room host and syncs it with debounce.
func (c *Controller) UpdateHostRoomConfig(cfg RoomConfig) {
	clean := cfg.Sanitize()
	c.mu.Lock()
	c.defaultCfg = clean
	c.activeConfig = clean
	cfgCopy := clean
	c.hostCfgGen++
	c.pendingHostCfg = &cfgCopy
	c.hostConfigDirtyAt = time.Now()
	c.mu.Unlock()
	c.notifyUI(true)
}

// OnIPCConnectionChanged records whether IPC v2 pipe is actively streaming.
func (c *Controller) OnIPCConnectionChanged(connected bool) {
	c.mu.Lock()
	changed := c.ipcConnected != connected
	c.ipcConnected = connected
	if connected {
		c.v2SessionSeen = true
	} else {
		c.lastSnapshot = nil
		c.resetGhostVisibilityLocked()
	}
	c.mu.Unlock()
	if changed {
		c.notifyUI(true)
	}
}

// OnGameSnapshot processes a 20Hz IPC v2 snapshot from LobbyUtils.
func (c *Controller) OnGameSnapshot(snap *GameSnapshot) {
	now := time.Now()
	c.mu.Lock()
	c.ipcConnected = true
	c.v2SessionSeen = true
	c.legacyRoom = nil
	c.legacyRoomSince = time.Time{}
	if snap != nil {
		cp := *snap
		cp.Players = append([]PlayerState(nil), snap.Players...)
		cp.ActiveCameras = append([]Vec2(nil), snap.ActiveCameras...)
		c.lastSnapshot = &cp
		c.lastSnapshotAt = now
		c.updateGhostVisibilityLocked(&cp)

		if cp.Connected && strings.TrimSpace(cp.LobbyCode) != "" {
			c.disconnectedAt = time.Time{}
			if c.roomDetectedAt.IsZero() {
				c.roomDetectedAt = now
			}
			// Check if local player identity metadata changed.
			desiredMeta := encodeLocalMemberMeta(&cp)
			if c.activeLobbyID != 0 && !memberIdentityMetaEqual(c.lastSentMemberMeta, desiredMeta) && c.memberMetaDirtyAt.IsZero() {
				c.memberMetaDirtyAt = now
			}
		} else if c.disconnectedAt.IsZero() {
			c.disconnectedAt = now
			c.roomDetectedAt = time.Time{}
		}
	}
	c.mu.Unlock()
}

// OnLegacyLobbyInfo provides fallback room information from the existing 2s getLobbyInfo poll
// when the installed LobbyUtils plugin does not support IPC v2 yet.
func (c *Controller) OnLegacyLobbyInfo(connected bool, lobbyCode, serverIP string, serverPort int, matchMakerIP string, matchMakerPort int, gameState string, isHost bool) {
	now := time.Now()
	c.mu.Lock()
	if c.v2SessionSeen {
		c.mu.Unlock()
		return
	}
	prevLegacy := c.legacyRoom
	c.legacyRoom = &legacyRoomInfo{
		Connected:      connected,
		LobbyCode:      lobbyCode,
		ServerIP:       serverIP,
		ServerPort:     serverPort,
		MatchMakerIP:   matchMakerIP,
		MatchMakerPort: matchMakerPort,
		GameState:      gameState,
		IsHost:         isHost,
	}
	if connected && strings.TrimSpace(lobbyCode) != "" {
		c.disconnectedAt = time.Time{}
		if c.roomDetectedAt.IsZero() {
			c.roomDetectedAt = now
		}
		if prevLegacy == nil || !prevLegacy.Connected ||
			prevLegacy.LobbyCode != lobbyCode ||
			prevLegacy.ServerIP != serverIP ||
			prevLegacy.ServerPort != serverPort ||
			prevLegacy.MatchMakerIP != matchMakerIP ||
			prevLegacy.MatchMakerPort != matchMakerPort ||
			c.legacyRoomSince.IsZero() {
			c.legacyRoomSince = now
		}
	} else {
		c.legacyRoomSince = time.Time{}
		if c.disconnectedAt.IsZero() {
			c.disconnectedAt = now
			c.roomDetectedAt = time.Time{}
		}
	}
	c.mu.Unlock()
}

// OnGameExited immediately leaves the active voice call, Discord lobby, and room voice session when Among Us closes.
// It intentionally does not disable room VC so host migration does not drop remaining participants.
func (c *Controller) OnGameExited() {
	c.mu.Lock()
	c.ipcConnected = false
	c.v2SessionSeen = false
	c.lastSnapshot = nil
	c.legacyRoom = nil
	c.legacyRoomSince = time.Time{}
	oldRoomKey, oldToken, cancelSSE := c.resetPerRoomStateLocked("", false)
	c.pendingHostEnable = false
	c.pendingHostCfg = nil
	c.hostConfigDirtyAt = time.Time{}
	c.hostUpdateInFlight = false
	c.roomDetectedAt = time.Time{}
	c.disconnectedAt = time.Time{}
	c.hostLauncherVersion = ""
	c.launcherVersionMismatch = false
	c.resetGhostVisibilityLocked()
	c.mu.Unlock()

	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
	c.mapper.ResetResolved()
	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
}

// OnDiscordLoggedOut tears down any active Discord lobby/call immediately upon account unlink.
func (c *Controller) OnDiscordLoggedOut() {
	c.mu.Lock()
	c.userOptedIn = false
	c.manualDisconnected = false
	c.manualDisconnectedSecret = ""
	c.manualJoinSecret = ""
	c.manualJoinPending = false
	c.blockedByLocal = nil
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.mu.Unlock()
	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
}

func (c *Controller) wakeRunLoop(force bool) {
	if force {
		c.mu.Lock()
		c.forceReconcile = true
		c.mu.Unlock()
	}
	select {
	case c.reconcileCh <- struct{}{}:
	default:
	}
}

func (c *Controller) onLobbyDeleted(lobbyID uint64) {
	c.mu.Lock()
	if c.activeLobbyID == 0 || c.activeLobbyID != lobbyID {
		c.mu.Unlock()
		return
	}
	c.callEpoch++
	endCallEpoch := c.activeCallEpoch
	if endCallEpoch == 0 {
		endCallEpoch = c.callEpoch
	}
	c.activeCallEpoch = 0
	c.sessionGen++
	c.joinAttemptID++
	c.activeLobbyID = 0
	c.callStartedLobbyID = 0
	c.callStartedAt = time.Time{}
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.missingSnapSince = time.Time{}
	c.cachedSnapshot = nil
	c.lastSentMemberMeta = nil
	c.lastSentHostCfg = nil
	c.hostLauncherVersion = ""
	c.launcherVersionMismatch = false
	c.prevTargets = make(map[uint64]ParticipantAudioTarget)
	c.mu.Unlock()

	c.mapper.ResetResolved()
	if c.voice != nil {
		go func() {
			_ = c.endVoiceCall(lobbyID, endCallEpoch)
		}()
	}
	c.wakeRunLoop(false)
	c.notifyUI(true)
}

// ManualJoin manually joins (or rejoins) the Discord proximity lobby/call for the current room.
func (c *Controller) ManualJoin() {
	c.AcceptRoomVoice()
}

// ManualLeave manually disconnects from the Discord voice call and lobby until ManualJoin is pressed
// or the player joins a new Among Us room.
func (c *Controller) ManualLeave() {
	c.DeclineRoomVoice()
}

func (c *Controller) runLoop(ctx context.Context) {
	defer c.wg.Done()
	ticker := time.NewTicker(evalInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			c.reconcileMembership(now, false)
			c.evaluateStep(now)
			c.notifyUI(false)
		case <-c.reconcileCh:
			c.mu.Lock()
			force := c.forceReconcile
			c.forceReconcile = false
			c.mu.Unlock()
			now := time.Now()
			c.reconcileMembership(now, force)
			c.evaluateStep(now)
			c.notifyUI(true)
		}
	}
}
