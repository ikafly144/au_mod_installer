package proximity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ikafly144/au_mod_installer/common/versioning"
)

const (
	evalInterval               = 50 * time.Millisecond // 20Hz audio spatial update
	uiNotifyInterval           = 100 * time.Millisecond
	ipcStaleThreshold          = 3 * time.Second
	joinSettleDelay            = 350 * time.Millisecond
	joinMaxWaitDelay           = 1500 * time.Millisecond
	memberMetaDebounce         = 1500 * time.Millisecond
	hostConfigDebounce         = 2000 * time.Millisecond
	disconnectGraceDelay       = 3000 * time.Millisecond
	rateLimitBackoff           = 2 * time.Minute
	joiningTimeout             = 15 * time.Second
	callRetryInitialBackoff    = 2 * time.Second
	callRetryMaxBackoff        = 15 * time.Second
	callStartGraceDelay        = 3 * time.Second
	maxConsecutiveCallFails    = 3
	missingLobbySnapTimeout    = 3 * time.Second
	legacyFallbackGrace        = 3 * time.Second
	roomPromptSettleDelay      = 500 * time.Millisecond
	roomVCPollInactiveInterval = 4 * time.Second
	roomVCPollActiveInterval   = 10 * time.Second
	roomVCHeartbeatInterval    = 5 * time.Minute
	roomVCSyncRetryInterval    = 5 * time.Second
)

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
	roomStateGen            uint64
	roomKey                 string
	roomVCEnabled           bool
	userOptedIn             bool
	hostPromptState         RoomDecision
	guestDecision           RoomDecision
	pendingHostEnable       bool
	wasHostInRoom           bool
	hostKeys                map[string]string
	roomVCPollInFlight      bool
	lastRoomVCPollAt        time.Time
	roomVCSyncInFlight      bool
	roomVCSyncConfirmedKey  string
	lastRoomVCHeartbeatAt   time.Time
	lastRoomVCSyncAttemptAt time.Time
	lastRoomVCSyncErr       bool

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
	manualDisconnected       bool
	manualDisconnectedSecret string
	manualJoinSecret         string
	manualJoinPending        bool
	callStartedLobbyID       uint64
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
		lobby:         lobby,
		voice:         voice,
		mapper:        NewPlayerMapper(),
		stereoEnabled: true,
		defaultCfg:    DefaultRoomConfig(),
		activeConfig:  DefaultRoomConfig(),
		hostKeys:      make(map[string]string),
		userPrefs: UserAudioPrefs{
			ParticipantVolumes: make(map[uint64]float32),
			LocalMuted:         make(map[uint64]bool),
		},
		prevTargets:         make(map[uint64]ParticipantAudioTarget),
		revealedDeadPlayers: make(map[int]bool),
		listeners:           make(map[int]func(ViewState)),
		reconcileCh:         make(chan struct{}, 1),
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
	c.joiningSecret = ""
	c.joiningStartedAt = time.Time{}
	c.mu.Unlock()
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
	c.roomVoice = backend
	c.roomVCSyncConfirmedKey = ""
	c.lastRoomVCPollAt = time.Time{}
	c.lastRoomVCSyncAttemptAt = time.Time{}
	c.mu.Unlock()
	c.wakeRunLoop(false)
}

func (c *Controller) resetPerRoomStateLocked(newRoomKey string, isHost bool) {
	c.roomStateGen++
	c.roomKey = newRoomKey
	c.roomVCEnabled = false
	c.userOptedIn = false
	c.hostPromptState = RoomDecisionUndecided
	c.guestDecision = RoomDecisionUndecided
	c.wasHostInRoom = isHost
	c.roomVCSyncConfirmedKey = ""
	c.lastRoomVCPollAt = time.Time{}
	c.lastRoomVCHeartbeatAt = time.Time{}
	c.lastRoomVCSyncAttemptAt = time.Time{}
	c.manualDisconnected = false
	c.manualDisconnectedSecret = ""
	c.manualJoinSecret = ""
	c.manualJoinPending = false
	c.lastSentMemberMeta = nil
	c.lastSentHostCfg = nil
	c.joinAttemptID++
}

func generateRoomVoiceHostKey() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(buf[:])
}

func (c *Controller) ensureHostKeyLocked(roomKey string) string {
	if roomKey == "" {
		return ""
	}
	if hk := c.hostKeys[roomKey]; hk != "" {
		return hk
	}
	hk := generateRoomVoiceHostKey()
	if hk != "" {
		c.hostKeys[roomKey] = hk
	}
	return hk
}

// SetHostRoomVoiceEnabled enables or disables proximity VC for the current room as host.
// If not currently in a room, enabling is remembered as pendingHostEnable for the next room hosted.
func (c *Controller) SetHostRoomVoiceEnabled(enabled bool) {
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey == "" {
		c.pendingHostEnable = enabled
		c.mu.Unlock()
		c.notifyUI(true)
		return
	}
	shouldLeave := c.applyHostRoomVoiceLocked(roomKey, secret, isHost, enabled)
	c.mu.Unlock()

	if shouldLeave {
		c.leaveActiveLobbyAndCall()
	}
	c.wakeRunLoop(true)
	c.notifyUI(true)
}

// SetHostRoomVoiceEnabledForRoom enables or disables proximity VC only if the player
// is still the host of expectedRoomKey. It never queues pendingHostEnable when out of room.
func (c *Controller) SetHostRoomVoiceEnabledForRoom(expectedRoomKey string, enabled bool) bool {
	if expectedRoomKey == "" {
		return false
	}
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != expectedRoomKey || !isHost {
		c.mu.Unlock()
		return false
	}
	shouldLeave := c.applyHostRoomVoiceLocked(roomKey, secret, isHost, enabled)
	c.mu.Unlock()

	if shouldLeave {
		c.leaveActiveLobbyAndCall()
	}
	c.wakeRunLoop(true)
	c.notifyUI(true)
	return true
}

func (c *Controller) applyHostRoomVoiceLocked(roomKey, secret string, isHost, enabled bool) bool {
	if c.roomKey != roomKey {
		c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.roomStateGen++
	c.pendingHostEnable = false
	if enabled {
		c.ensureHostKeyLocked(roomKey)
		c.roomVCEnabled = true
		c.userOptedIn = true
		c.hostPromptState = RoomDecisionAccepted
		c.guestDecision = RoomDecisionAccepted
		c.manualDisconnected = false
		c.manualDisconnectedSecret = ""
		c.manualJoinSecret = secret
		c.manualJoinPending = secret == ""
		c.rateLimitUntil = time.Time{}
		c.callRetryAt = time.Time{}
		c.callFailCount = 0
		c.lastError = ""
		c.lastRoomVCSyncErr = false
		c.lastLeaveErrLobbyID = 0
		c.missingSnapSince = time.Time{}
		c.roomVCSyncConfirmedKey = ""
		c.lastRoomVCSyncAttemptAt = time.Time{}
		return false
	}
	c.roomVCEnabled = false
	c.userOptedIn = false
	c.hostPromptState = RoomDecisionDeclined
	c.roomVCSyncConfirmedKey = ""
	c.lastRoomVCSyncAttemptAt = time.Time{}
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	return true
}

// DismissHostEnablePrompt dismisses the host room-creation VC prompt without enabling VC.
func (c *Controller) DismissHostEnablePrompt() {
	now := time.Now()
	c.mu.Lock()
	roomKey, _, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != "" && c.roomKey != roomKey {
		c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.hostPromptState = RoomDecisionDeclined
	c.mu.Unlock()
	c.notifyUI(true)
}

// AcceptRoomVoice opts into the current VC-enabled room and joins the Discord lobby/call.
func (c *Controller) AcceptRoomVoice() {
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != "" && c.roomKey != roomKey {
		c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.applyAcceptRoomVoiceLocked(secret)
	c.mu.Unlock()
	c.wakeRunLoop(true)
	c.notifyUI(true)
}

// AcceptRoomVoiceForRoom opts into expectedRoomKey only if the player is still in that
// same room and room VC is enabled.
func (c *Controller) AcceptRoomVoiceForRoom(expectedRoomKey string) bool {
	if expectedRoomKey == "" {
		return false
	}
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, _, _ := c.desiredRoomSessionLocked(now)
	if roomKey != expectedRoomKey || c.roomKey != roomKey || !c.roomVCEnabled {
		c.mu.Unlock()
		return false
	}
	c.applyAcceptRoomVoiceLocked(secret)
	c.mu.Unlock()
	c.wakeRunLoop(true)
	c.notifyUI(true)
	return true
}

func (c *Controller) applyAcceptRoomVoiceLocked(secret string) {
	c.guestDecision = RoomDecisionAccepted
	c.userOptedIn = true
	c.manualDisconnected = false
	c.manualDisconnectedSecret = ""
	c.manualJoinSecret = secret
	c.manualJoinPending = secret == ""
	c.rateLimitUntil = time.Time{}
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.missingSnapSince = time.Time{}
}

// DeclineRoomVoice declines VC for the current room and disconnects if already connected.
func (c *Controller) DeclineRoomVoice() {
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != "" && c.roomKey != roomKey {
		c.resetPerRoomStateLocked(roomKey, isHost)
	}
	if secret == "" {
		secret = c.currentSecret
	}
	c.guestDecision = RoomDecisionDeclined
	c.userOptedIn = false
	c.manualDisconnected = true
	c.manualDisconnectedSecret = secret
	c.manualJoinSecret = ""
	c.manualJoinPending = false
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.mu.Unlock()

	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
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

// OnGameExited immediately leaves the active voice call and Discord lobby when Among Us closes.
// It intentionally does not notify the server to disable room VC so host migration does not drop
// remaining participants; the server TTL handles natural room expiration.
func (c *Controller) OnGameExited() {
	c.mu.Lock()
	c.ipcConnected = false
	c.v2SessionSeen = false
	c.lastSnapshot = nil
	c.legacyRoom = nil
	c.legacyRoomSince = time.Time{}
	c.resetPerRoomStateLocked("", false)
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
			_ = c.voice.EndCall(lobbyID)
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

func callRetryBackoff(failCount int) time.Duration {
	if failCount <= 1 {
		return callRetryInitialBackoff
	}
	shift := min(failCount-1, 3)
	delay := callRetryInitialBackoff << shift
	return min(delay, callRetryMaxBackoff)
}

func (c *Controller) pollRoomVoiceAsync(roomKey string, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomVCPollInFlight || roomKey == "" {
		c.mu.Unlock()
		return
	}
	c.roomVCPollInFlight = true
	c.lastRoomVCPollAt = time.Now()
	c.mu.Unlock()

	go func() {
		state, err := backend.GetRoomVoiceState(roomKey)
		var shouldLeave bool
		var changed bool

		c.mu.Lock()
		c.roomVCPollInFlight = false
		if c.roomStateGen != gen || c.roomKey != roomKey {
			c.mu.Unlock()
			return
		}
		if err != nil {
			c.mu.Unlock()
			return
		}
		wasEnabled := c.roomVCEnabled
		if c.wasHostInRoom {
			// If a host (e.g., after migration or rejoining) sees VC already enabled on server
			// and hasn't explicitly declined it locally, adopt it without prompting to enable.
			_, hasHostKey := c.hostKeys[roomKey]
			if !hasHostKey && c.hostPromptState != RoomDecisionDeclined && state.Enabled && !wasEnabled {
				c.roomVCEnabled = true
				c.hostPromptState = RoomDecisionAccepted
				changed = true
			}
			c.mu.Unlock()
			if changed {
				c.notifyUI(true)
			}
			return
		}
		c.roomVCEnabled = state.Enabled
		if state.Enabled != wasEnabled {
			changed = true
			if !state.Enabled {
				c.userOptedIn = false
				c.guestDecision = RoomDecisionUndecided
				c.manualDisconnected = false
				c.manualDisconnectedSecret = ""
				shouldLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
			}
		}
		c.mu.Unlock()

		if shouldLeave {
			c.leaveActiveLobbyAndCallIfRoomGen(gen)
		}
		if changed {
			c.notifyUI(true)
		}
	}()
}

func (c *Controller) syncRoomVoiceAsync(roomKey, hostKey string, enabled bool, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomVCSyncInFlight || roomKey == "" {
		c.mu.Unlock()
		return
	}
	c.roomVCSyncInFlight = true
	c.lastRoomVCSyncAttemptAt = time.Now()
	c.mu.Unlock()

	go func() {
		state, err := backend.SetRoomVoiceState(roomKey, hostKey, enabled)
		var wake bool
		var notify bool

		c.mu.Lock()
		c.roomVCSyncInFlight = false
		if err != nil {
			if errors.Is(err, ErrRoomVoiceUnavailable) {
				if enabled {
					if c.roomKey == roomKey && c.roomVCEnabled {
						c.roomVCSyncConfirmedKey = roomKey + ":on"
					}
				} else {
					delete(c.hostKeys, roomKey)
					if c.roomKey == roomKey && !c.roomVCEnabled {
						c.roomVCSyncConfirmedKey = roomKey + ":off"
					}
				}
				if c.roomKey == roomKey && c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					notify = true
				}
			} else if c.roomStateGen == gen && c.roomKey == roomKey {
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = true
				c.lastLeaveErrLobbyID = 0
				notify = true
			}
			c.mu.Unlock()
			if notify {
				c.notifyUI(true)
			}
			return
		}
		if enabled {
			if state.HostKey != "" {
				c.hostKeys[roomKey] = state.HostKey
			}
			if c.roomKey == roomKey {
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					notify = true
				}
				if c.roomVCEnabled {
					c.roomVCSyncConfirmedKey = roomKey + ":on"
					c.lastRoomVCHeartbeatAt = time.Now()
				} else {
					// Host turned VC back off while enable request was in flight; send disable next.
					c.roomVCSyncConfirmedKey = ""
					c.lastRoomVCSyncAttemptAt = time.Time{}
					wake = true
				}
			}
		} else {
			delete(c.hostKeys, roomKey)
			if c.roomKey == roomKey {
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					notify = true
				}
				if !c.roomVCEnabled {
					c.roomVCSyncConfirmedKey = roomKey + ":off"
				} else {
					c.roomVCSyncConfirmedKey = ""
					c.lastRoomVCSyncAttemptAt = time.Time{}
					wake = true
				}
			}
		}
		c.mu.Unlock()
		if wake {
			c.wakeRunLoop(true)
		}
		if notify {
			c.notifyUI(true)
		}
	}()
}

func (c *Controller) reconcileMembership(now time.Time, force bool) {
	c.mu.Lock()
	if c.joiningSecret != "" && !c.joiningStartedAt.IsZero() && now.Sub(c.joiningStartedAt) >= joiningTimeout {
		c.joinAttemptID++
		c.joiningSecret = ""
		c.joiningStartedAt = time.Time{}
		c.lastError = "lobby join timed out"
		c.lastRoomVCSyncErr = false
		c.lastLeaveErrLobbyID = 0
	}
	roomKey, secret, lobbyMeta, memberMeta, isHost, hasReadyIDs := c.desiredRoomSessionLocked(now)
	prevRoomKey := c.roomKey
	disconnectedAt := c.disconnectedAt
	activeLobbyID := c.activeLobbyID
	currentSecret := c.currentSecret
	var switchedRoom bool
	var leftRoom bool

	if roomKey == "" {
		if prevRoomKey != "" && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			c.resetPerRoomStateLocked("", false)
			leftRoom = true
		}
	} else if prevRoomKey != roomKey {
		c.resetPerRoomStateLocked(roomKey, isHost)
		if isHost && c.pendingHostEnable {
			c.pendingHostEnable = false
			c.ensureHostKeyLocked(roomKey)
			c.roomVCEnabled = true
			c.userOptedIn = true
			c.hostPromptState = RoomDecisionAccepted
			c.guestDecision = RoomDecisionAccepted
		}
		switchedRoom = true
	} else {
		wasHost := c.wasHostInRoom
		if isHost {
			c.wasHostInRoom = true
			if !wasHost && c.roomVCEnabled {
				c.hostPromptState = RoomDecisionAccepted
			}
			if c.pendingHostEnable {
				c.pendingHostEnable = false
				c.ensureHostKeyLocked(roomKey)
				c.roomVCEnabled = true
				c.userOptedIn = true
				c.hostPromptState = RoomDecisionAccepted
				c.guestDecision = RoomDecisionAccepted
			}
		} else if hasReadyIDs {
			c.wasHostInRoom = false
		}
	}

	roomStateGen := c.roomStateGen
	roomVCEnabled := c.roomVCEnabled
	userOptedIn := c.userOptedIn
	hostPromptState := c.hostPromptState
	hostKey, hasHostKey := c.hostKeys[roomKey]
	hasRoomVoice := c.roomVoice != nil
	roomVCSyncConfirmed := c.roomVCSyncConfirmedKey
	lastHeartbeatAt := c.lastRoomVCHeartbeatAt
	lastSyncAttemptAt := c.lastRoomVCSyncAttemptAt
	lastPollAt := c.lastRoomVCPollAt

	manualDisc := c.manualDisconnected
	if c.manualJoinPending && secret != "" {
		c.manualJoinSecret = secret
		c.manualJoinPending = false
	}
	joiningSecret := c.joiningSecret
	roomDetectedAt := c.roomDetectedAt
	rateLimitUntil := c.rateLimitUntil
	memberMetaDirtyAt := c.memberMetaDirtyAt
	hostConfigDirtyAt := c.hostConfigDirtyAt
	pendingHostCfg := c.pendingHostCfg
	hostCfgGen := c.hostCfgGen
	hostUpdateInFlight := c.hostUpdateInFlight
	lastSentMemberMeta := maps.Clone(c.lastSentMemberMeta)
	defaultCfg := c.defaultCfg
	launcherVer := c.launcherVersion
	var cachedLobbyMeta map[string]string
	cachedSnap := c.cachedSnapshot
	if c.cachedSnapshot != nil && len(c.cachedSnapshot.Metadata) > 0 {
		cachedLobbyMeta = maps.Clone(c.cachedSnapshot.Metadata)
	}
	c.mu.Unlock()

	if leftRoom {
		c.mapper.ResetResolved()
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
		}
		c.notifyUI(true)
		return
	}
	if switchedRoom {
		c.mapper.ResetResolved()
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
			activeLobbyID = 0
		}
		manualDisc = false
		c.notifyUI(true)
	}

	// Room disconnected for >= grace period (or no room active).
	if roomKey == "" {
		if activeLobbyID != 0 && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			c.leaveActiveLobbyAndCall()
		}
		return
	}

	// Server-backed room VC signaling runs even when Discord is logged out so guests
	// still detect VC-enabled rooms and receive the prompt/login bar.
	if hasRoomVoice {
		if isHost {
			if roomVCEnabled {
				needSync := roomVCSyncConfirmed != roomKey+":on" || lastHeartbeatAt.IsZero() || now.Sub(lastHeartbeatAt) >= roomVCHeartbeatInterval
				if needSync && (force || lastSyncAttemptAt.IsZero() || now.Sub(lastSyncAttemptAt) >= roomVCSyncRetryInterval) {
					c.syncRoomVoiceAsync(roomKey, hostKey, true, roomStateGen)
				}
			} else if hasHostKey {
				needSync := roomVCSyncConfirmed != roomKey+":off"
				if needSync && (force || lastSyncAttemptAt.IsZero() || now.Sub(lastSyncAttemptAt) >= roomVCSyncRetryInterval) {
					c.syncRoomVoiceAsync(roomKey, hostKey, false, roomStateGen)
				}
			} else if hostPromptState != RoomDecisionDeclined {
				if force || lastPollAt.IsZero() || now.Sub(lastPollAt) >= roomVCPollInactiveInterval {
					c.pollRoomVoiceAsync(roomKey, roomStateGen)
				}
			}
		} else {
			pollInterval := roomVCPollInactiveInterval
			if roomVCEnabled {
				pollInterval = roomVCPollActiveInterval
			}
			if force || lastPollAt.IsZero() || now.Sub(lastPollAt) >= pollInterval {
				c.pollRoomVoiceAsync(roomKey, roomStateGen)
			}
		}
	}

	if c.lobby == nil {
		return
	}

	loggedIn := c.lobby.IsLoggedIn()
	clientReady := c.lobby.IsClientReady()

	muteSnap := cachedSnap
	if activeLobbyID != 0 {
		if liveSnap, ok := c.lobby.GetProximityLobbySnapshot(activeLobbyID); ok && liveSnap != nil {
			muteSnap = liveSnap
		}
	}
	if muteListVal := c.localMuteListValue(muteSnap); muteListVal != "" {
		if memberMeta == nil {
			memberMeta = make(map[string]string, 1)
		}
		memberMeta[MemberMetaMuteList] = muteListVal
	}

	if !roomVCEnabled || !userOptedIn || !loggedIn {
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
		}
		return
	}
	if !clientReady {
		return
	}
	if secret == "" {
		return
	}

	// Switched Discord secret within the same room key (defensive fallback).
	if currentSecret != "" && currentSecret != secret {
		c.mu.Lock()
		c.joinAttemptID++
		c.lastSentMemberMeta = nil
		c.lastSentHostCfg = nil
		c.mu.Unlock()
		c.mapper.ResetResolved()
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
			activeLobbyID = 0
		}
	}

	if manualDisc {
		return
	}

	if !force && !rateLimitUntil.IsZero() && now.Before(rateLimitUntil) {
		return
	}

	// Need to join a lobby.
	if activeLobbyID == 0 {
		if joiningSecret == secret {
			return
		}
		if !force && !roomDetectedAt.IsZero() {
			wait := now.Sub(roomDetectedAt)
			if hasReadyIDs && wait < joinSettleDelay {
				return
			}
			if !hasReadyIDs && wait < joinMaxWaitDelay {
				return
			}
		}

		c.mu.Lock()
		if c.joiningSecret == secret || c.activeLobbyID != 0 {
			c.mu.Unlock()
			return
		}
		if !c.roomVCEnabled || !c.userOptedIn || c.manualDisconnected {
			c.mu.Unlock()
			return
		}
		c.joinAttemptID++
		attemptID := c.joinAttemptID
		c.joiningSecret = secret
		c.joiningStartedAt = now
		c.currentSecret = secret
		c.lastError = ""
		c.lastRoomVCSyncErr = false
		c.lastLeaveErrLobbyID = 0
		joinGen := c.sessionGen
		c.mu.Unlock()

		var sentLobbyMeta map[string]string
		if isHost {
			sentLobbyMeta = lobbyMeta
		}

		c.lobby.CreateOrJoinProximityLobby(secret, sentLobbyMeta, memberMeta, func(lobbyID uint64, err error) {
			c.mu.Lock()
			if c.joinAttemptID != attemptID {
				shouldLeave := err == nil && lobbyID != 0 && c.activeLobbyID != lobbyID && c.joiningSecret == ""
				leaveGen := c.sessionGen
				c.mu.Unlock()
				if shouldLeave {
					c.leaveLobbyWithRetry(lobbyID, leaveGen, 2)
				}
				return
			}
			if c.joiningSecret == secret {
				c.joiningSecret = ""
				c.joiningStartedAt = time.Time{}
			}
			if err != nil {
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = false
				c.lastLeaveErrLobbyID = 0
				if errors.Is(err, ErrRateLimited) {
					c.rateLimitUntil = time.Now().Add(rateLimitBackoff)
				}
				c.mu.Unlock()
				c.notifyUI(true)
				return
			}
			if c.sessionGen != joinGen || !c.roomVCEnabled || !c.userOptedIn || c.manualDisconnected {
				shouldLeave := c.activeLobbyID != lobbyID && c.joiningSecret == ""
				leaveGen := c.sessionGen
				c.mu.Unlock()
				if shouldLeave {
					c.leaveLobbyWithRetry(lobbyID, leaveGen, 2)
				}
				c.notifyUI(true)
				return
			}
			c.activeLobbyID = lobbyID
			c.callStartedLobbyID = 0
			c.callStartedAt = time.Time{}
			c.callFailCount = 0
			c.callRetryAt = time.Time{}
			c.missingSnapSince = time.Time{}
			c.currentSecret = secret
			c.lastSentMemberMeta = maps.Clone(memberMeta)
			if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
				latestMeta := encodeLocalMemberMetaWithVersion(c.lastSnapshot, c.launcherVersion)
				if !memberIdentityMetaEqual(c.lastSentMemberMeta, latestMeta) {
					c.memberMetaDirtyAt = time.Now().Add(-memberMetaDebounce)
				} else {
					c.memberMetaDirtyAt = time.Time{}
				}
			} else {
				c.memberMetaDirtyAt = time.Time{}
			}
			if isHost && len(sentLobbyMeta) > 0 {
				cfg := c.defaultCfg
				c.lastSentHostCfg = &cfg
			} else if !isHost {
				c.activeConfig = DefaultRoomConfig()
			}
			c.mu.Unlock()

			// Wake runLoop so voice.StartCall never executes on the SDK callback thread.
			c.wakeRunLoop(true)
			c.notifyUI(true)
		})
		return
	}

	// Verify the active Discord lobby still exists.
	if _, snapOK := c.lobby.GetProximityLobbySnapshot(activeLobbyID); snapOK {
		c.mu.Lock()
		c.missingSnapSince = time.Time{}
		c.mu.Unlock()
	} else {
		c.mu.Lock()
		if c.missingSnapSince.IsZero() {
			c.missingSnapSince = now
			c.mu.Unlock()
		} else if now.Sub(c.missingSnapSince) >= missingLobbySnapTimeout {
			c.mu.Unlock()
			c.leaveActiveLobbyAndCall()
			return
		} else {
			c.mu.Unlock()
		}
	}

	// Ensure voice call is running and recover from disconnected/errored calls.
	c.mu.Lock()
	callStarted := c.callStartedLobbyID
	callStartedAt := c.callStartedAt
	callRetryAt := c.callRetryAt
	c.mu.Unlock()

	if c.voice != nil && !manualDisc {
		callStatus := c.voice.GetCallStatus()
		if callStatus == CallStatusConnected {
			c.mu.Lock()
			c.callFailCount = 0
			c.callRetryAt = time.Time{}
			c.mu.Unlock()
		} else if callStarted == activeLobbyID && callStatus == CallStatusDisconnected {
			detached := false
			if dp, ok := c.voice.(VoiceDiagnosticsProvider); ok {
				diag := dp.DiagnosticInfo()
				detached = diag.ActiveLobbyID != activeLobbyID
			}
			if detached || (!callStartedAt.IsZero() && now.Sub(callStartedAt) >= callStartGraceDelay) {
				c.mu.Lock()
				c.callStartedLobbyID = 0
				c.callStartedAt = time.Time{}
				c.callFailCount++
				failCount := c.callFailCount
				delay := callRetryBackoff(failCount)
				c.callRetryAt = now.Add(delay)
				c.mu.Unlock()
				if failCount >= maxConsecutiveCallFails {
					c.leaveActiveLobbyAndCall()
					c.mu.Lock()
					c.callRetryAt = now.Add(callRetryInitialBackoff)
					c.mu.Unlock()
					return
				}
				callStarted = 0
				callRetryAt = now.Add(delay)
			}
		}

		if callStarted != activeLobbyID && (force || callRetryAt.IsZero() || !now.Before(callRetryAt)) {
			c.mu.Lock()
			callGen := c.sessionGen
			c.mu.Unlock()
			if err := c.voice.StartCall(activeLobbyID); err != nil {
				c.mu.Lock()
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = false
				c.lastLeaveErrLobbyID = 0
				c.callFailCount++
				failCount := c.callFailCount
				c.callRetryAt = now.Add(callRetryBackoff(failCount))
				c.mu.Unlock()
				if failCount >= maxConsecutiveCallFails {
					c.leaveActiveLobbyAndCall()
					c.mu.Lock()
					c.callRetryAt = now.Add(callRetryInitialBackoff)
					c.mu.Unlock()
					return
				}
			} else {
				c.mu.Lock()
				stillValid := c.sessionGen == callGen && c.activeLobbyID == activeLobbyID && !c.manualDisconnected && c.roomVCEnabled && c.userOptedIn
				if stillValid {
					c.callStartedLobbyID = activeLobbyID
					c.callStartedAt = time.Now()
					c.callRetryAt = time.Time{}
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					c.lastLeaveErrLobbyID = 0
				}
				c.mu.Unlock()
				if !stillValid {
					_ = c.voice.EndCall(activeLobbyID)
					return
				}
			}
		}
	}

	// Ensure member metadata dirty timer is armed if local identity or block list changed after join.
	if !memberSyncMetaEqual(lastSentMemberMeta, memberMeta) && memberMetaDirtyAt.IsZero() {
		if lastSentMemberMeta[MemberMetaClientID] == "" && memberMeta[MemberMetaClientID] != "" {
			memberMetaDirtyAt = now.Add(-memberMetaDebounce)
		} else {
			memberMetaDirtyAt = now
		}
		c.mu.Lock()
		if c.memberMetaDirtyAt.IsZero() {
			c.memberMetaDirtyAt = memberMetaDirtyAt
		}
		c.mu.Unlock()
	}

	// Debounced metadata sync if local player identity settled or host changed room rules.
	// Host RoomConfig is written to BOTH lobbyMeta and the host's memberMeta so non-host
	// CreateOrJoinLobbyWithMetadata calls can never clear or roll back the host's rules.
	needMemberUpdate := !memberMetaDirtyAt.IsZero() && now.Sub(memberMetaDirtyAt) >= memberMetaDebounce && !memberSyncMetaEqual(lastSentMemberMeta, memberMeta)
	needHostUpdate := isHost && !hostUpdateInFlight && pendingHostCfg != nil && !hostConfigDirtyAt.IsZero() && now.Sub(hostConfigDirtyAt) >= hostConfigDebounce

	if needMemberUpdate || needHostUpdate {
		updMemberMeta := maps.Clone(memberMeta)
		var updLobbyMeta map[string]string
		var updatedHostCfg *RoomConfig
		var sendHostGen uint64
		if isHost {
			cfgToSend := defaultCfg
			if pendingHostCfg != nil {
				cfgToSend = *pendingHostCfg
			}
			if uid, ok := c.lobby.CurrentUserID(); ok {
				updLobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(cfgToSend, uid), launcherVer)
				if roomKey != "" {
					updLobbyMeta = attachLobbyRoomVoiceHostKey(updLobbyMeta, hostKey)
				}
				updMemberMeta = mergeHostMetaIntoMemberMeta(updMemberMeta, updLobbyMeta)
				cfgCopy := cfgToSend
				updatedHostCfg = &cfgCopy
			}
		} else if len(cachedLobbyMeta) > 0 {
			updLobbyMeta = cachedLobbyMeta
		}
		c.mu.Lock()
		metaGen := c.sessionGen
		if c.activeLobbyID != activeLobbyID || c.currentSecret != secret || c.manualDisconnected || !c.roomVCEnabled || !c.userOptedIn {
			c.mu.Unlock()
			return
		}
		if needMemberUpdate {
			c.memberMetaDirtyAt = time.Time{}
		}
		if needHostUpdate {
			if c.hostUpdateInFlight {
				c.mu.Unlock()
				return
			}
			c.hostUpdateInFlight = true
			c.hostUpdateGen = metaGen
			sendHostGen = hostCfgGen
		}
		c.mu.Unlock()

		c.lobby.UpdateProximityLobbyMetadata(activeLobbyID, secret, updLobbyMeta, updMemberMeta, func(err error) {
			c.mu.Lock()
			if needHostUpdate && c.hostUpdateGen == metaGen {
				c.hostUpdateInFlight = false
			}
			if c.sessionGen != metaGen || c.activeLobbyID != activeLobbyID || c.manualDisconnected {
				c.mu.Unlock()
				return
			}
			if err != nil {
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = false
				c.lastLeaveErrLobbyID = 0
				if errors.Is(err, ErrRateLimited) {
					c.rateLimitUntil = time.Now().Add(rateLimitBackoff)
				}
				if needMemberUpdate && c.memberMetaDirtyAt.IsZero() {
					c.memberMetaDirtyAt = time.Now()
				}
				if needHostUpdate && c.pendingHostCfg != nil {
					c.hostConfigDirtyAt = time.Now()
				}
			} else {
				if updMemberMeta != nil {
					c.lastSentMemberMeta = maps.Clone(updMemberMeta)
				}
				if needHostUpdate && updatedHostCfg != nil {
					cfgCopy := *updatedHostCfg
					c.lastSentHostCfg = &cfgCopy
					if c.hostCfgGen == sendHostGen {
						c.pendingHostCfg = nil
						c.hostConfigDirtyAt = time.Time{}
					}
				}
			}
			c.mu.Unlock()
			c.notifyUI(true)
		})
	}
}

func (c *Controller) desiredRoomSessionLocked(now time.Time) (roomKey, secret string, lobbyMeta, memberMeta map[string]string, isHost bool, hasReadyIDs bool) {
	lobbyReady := c.lobby != nil && c.lobby.IsClientReady()
	if c.hasFreshV2Locked(now) {
		if !c.lastSnapshot.Connected || strings.TrimSpace(c.lastSnapshot.LobbyCode) == "" {
			return "", "", nil, nil, false, false
		}
		s := c.lastSnapshot
		roomKey = ComputeRoomVoiceKey(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		secret = ComputeLobbySecret(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		isHost = s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
		memberMeta = encodeLocalMemberMetaWithVersion(s, c.launcherVersion)
		hasReadyIDs = s.LocalClientID > 0 && s.LocalPlayerID >= 0
		if isHost && lobbyReady {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
				if roomKey != "" {
					lobbyMeta = attachLobbyRoomVoiceHostKey(lobbyMeta, c.hostKeys[roomKey])
				}
				memberMeta = mergeHostMetaIntoMemberMeta(memberMeta, lobbyMeta)
			}
		}
		return roomKey, secret, lobbyMeta, memberMeta, isHost, hasReadyIDs
	}

	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		s := c.lastSnapshot
		roomKey = ComputeRoomVoiceKey(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		secret = ComputeLobbySecret(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		isHost = s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
		memberMeta = encodeLocalMemberMetaWithVersion(s, c.launcherVersion)
		hasReadyIDs = s.LocalClientID > 0 && s.LocalPlayerID >= 0
		if isHost && lobbyReady {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
				if roomKey != "" {
					lobbyMeta = attachLobbyRoomVoiceHostKey(lobbyMeta, c.hostKeys[roomKey])
				}
				memberMeta = mergeHostMetaIntoMemberMeta(memberMeta, lobbyMeta)
			}
		}
		return roomKey, secret, lobbyMeta, memberMeta, isHost, hasReadyIDs
	}

	if !c.v2SessionSeen && c.legacyRoom != nil && c.legacyRoom.Connected && strings.TrimSpace(c.legacyRoom.LobbyCode) != "" {
		r := c.legacyRoom
		roomKey = ComputeRoomVoiceKey(r.MatchMakerIP, r.MatchMakerPort, r.ServerIP, r.ServerPort, r.LobbyCode)
		secret = ComputeLobbySecret(r.MatchMakerIP, r.MatchMakerPort, r.ServerIP, r.ServerPort, r.LobbyCode)
		isHost = r.IsHost
		hasReadyIDs = true
		if c.launcherVersion != "" {
			memberMeta = map[string]string{MemberMetaLauncherVersion: c.launcherVersion}
		}
		if isHost && lobbyReady {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
				if roomKey != "" {
					lobbyMeta = attachLobbyRoomVoiceHostKey(lobbyMeta, c.hostKeys[roomKey])
				}
				memberMeta = mergeHostMetaIntoMemberMeta(memberMeta, lobbyMeta)
			}
		}
		return roomKey, secret, lobbyMeta, memberMeta, isHost, hasReadyIDs
	}
	return "", "", nil, nil, false, false
}

func attachLobbyLauncherVersion(lobbyMeta map[string]string, launcherVersion string) map[string]string {
	if launcherVersion == "" {
		return lobbyMeta
	}
	out := maps.Clone(lobbyMeta)
	if out == nil {
		out = make(map[string]string, 1)
	}
	out[MetaKeyLauncherVersion] = launcherVersion
	return out
}

func attachLobbyRoomVoiceHostKey(lobbyMeta map[string]string, hostKey string) map[string]string {
	if hostKey == "" {
		return lobbyMeta
	}
	out := maps.Clone(lobbyMeta)
	if out == nil {
		out = make(map[string]string, 1)
	}
	out[MetaKeyRoomVoiceHostKey] = hostKey
	return out
}

func mergeHostMetaIntoMemberMeta(memberMeta, hostMeta map[string]string) map[string]string {
	if len(hostMeta) == 0 {
		return memberMeta
	}
	out := maps.Clone(memberMeta)
	if out == nil {
		out = make(map[string]string, 5)
	}
	for _, k := range []string{MetaKeyVersion, MetaKeyHostUID, MetaKeyRoomConfig, MetaKeyLauncherVersion, MetaKeyRoomVoiceHostKey} {
		if v, ok := hostMeta[k]; ok && v != "" {
			out[k] = v
		}
	}
	return out
}

func memberIdentityMetaEqual(a, b map[string]string) bool {
	return a[MemberMetaClientID] == b[MemberMetaClientID] &&
		a[MemberMetaPlayerID] == b[MemberMetaPlayerID] &&
		a[MemberMetaPlayerName] == b[MemberMetaPlayerName] &&
		a[MemberMetaLauncherVersion] == b[MemberMetaLauncherVersion]
}

func memberSyncMetaEqual(a, b map[string]string) bool {
	return memberIdentityMetaEqual(a, b) &&
		a[MemberMetaMuteList] == b[MemberMetaMuteList]
}

func (c *Controller) localMuteListValue(lobbySnap *LobbyStateSnapshot) string {
	bp, ok := c.lobby.(BlockListProvider)
	if !ok {
		return ""
	}
	var memberIDs []uint64
	if lobbySnap != nil {
		memberIDs = make([]uint64, 0, len(lobbySnap.Members))
		for _, mem := range lobbySnap.Members {
			memberIDs = append(memberIDs, mem.UserID)
		}
	}
	return EncodeMuteList(bp.BlockedUserIDs(), memberIDs, maxMuteListBytes)
}

func localHintFromSnapshot(snap *GameSnapshot) (clientID, playerID int, name string) {
	if snap == nil {
		return 0, -1, ""
	}
	clientID = snap.LocalClientID
	playerID = snap.LocalPlayerID
	for _, p := range snap.Players {
		if p.IsLocal || (clientID > 0 && p.ClientID == clientID) {
			if p.ClientID > 0 {
				clientID = p.ClientID
			}
			if p.PlayerID >= 0 {
				playerID = p.PlayerID
			}
			name = p.Name
			break
		}
	}
	return clientID, playerID, name
}

func encodeLocalMemberMeta(snap *GameSnapshot) map[string]string {
	if snap == nil {
		return nil
	}
	cid, pid, name := localHintFromSnapshot(snap)
	return EncodeMemberMetadata(cid, pid, name)
}

func encodeLocalMemberMetaWithVersion(snap *GameSnapshot, launcherVersion string) map[string]string {
	meta := encodeLocalMemberMeta(snap)
	if launcherVersion != "" {
		if meta == nil {
			meta = make(map[string]string, 1)
		}
		meta[MemberMetaLauncherVersion] = launcherVersion
	}
	return meta
}

func (c *Controller) leaveLobbyWithRetry(lobbyID uint64, leaveGen uint64, retriesLeft int) {
	if c.lobby == nil || lobbyID == 0 {
		return
	}
	c.lobby.LeaveProximityLobby(lobbyID, func(err error) {
		if err == nil {
			c.mu.Lock()
			cleared := false
			if c.lastLeaveErrLobbyID == lobbyID {
				c.lastError = ""
				c.lastRoomVCSyncErr = false
				c.lastLeaveErrLobbyID = 0
				cleared = true
			}
			c.mu.Unlock()
			if cleared {
				c.notifyUI(true)
			}
			return
		}
		c.mu.Lock()
		stillValid := c.sessionGen == leaveGen && c.activeLobbyID != lobbyID && c.joiningSecret == ""
		if stillValid {
			c.lastError = err.Error()
			c.lastRoomVCSyncErr = false
			c.lastLeaveErrLobbyID = lobbyID
		}
		ctx := c.ctx
		c.mu.Unlock()
		if stillValid && retriesLeft > 0 && (ctx == nil || ctx.Err() == nil) {
			time.AfterFunc(2*time.Second, func() {
				c.mu.Lock()
				shouldRetry := c.sessionGen == leaveGen && c.activeLobbyID != lobbyID && c.joiningSecret == "" && (c.ctx == nil || c.ctx.Err() == nil)
				c.mu.Unlock()
				if shouldRetry {
					c.leaveLobbyWithRetry(lobbyID, leaveGen, retriesLeft-1)
				}
			})
		}
		c.notifyUI(true)
	})
}

func (c *Controller) leaveActiveLobbyAndCallLocked() (lobbyID, endCallLobbyID, leaveGen uint64) {
	lobbyID = c.activeLobbyID
	callLobbyID := c.callStartedLobbyID
	c.sessionGen++
	leaveGen = c.sessionGen
	c.joinAttemptID++
	c.activeLobbyID = 0
	c.callStartedLobbyID = 0
	c.callStartedAt = time.Time{}
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.missingSnapSince = time.Time{}
	c.currentSecret = ""
	c.joiningSecret = ""
	c.joiningStartedAt = time.Time{}
	c.lastSentMemberMeta = nil
	c.lastSentHostCfg = nil
	c.hostUpdateInFlight = false
	c.cachedSnapshot = nil
	c.hostLauncherVersion = ""
	c.launcherVersionMismatch = false
	c.prevTargets = make(map[uint64]ParticipantAudioTarget)
	endCallLobbyID = callLobbyID
	if endCallLobbyID == 0 {
		endCallLobbyID = lobbyID
	}
	return lobbyID, endCallLobbyID, leaveGen
}

func (c *Controller) finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, leaveGen uint64) {
	c.mapper.ResetResolved()
	if c.voice != nil {
		_ = c.voice.EndCall(endCallLobbyID)
	}
	if c.lobby != nil && lobbyID != 0 {
		c.leaveLobbyWithRetry(lobbyID, leaveGen, 2)
	}
}

func (c *Controller) leaveActiveLobbyAndCall() {
	c.mu.Lock()
	lobbyID, endCallLobbyID, leaveGen := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, leaveGen)
}

func (c *Controller) leaveActiveLobbyAndCallIfRoomGen(expectedRoomGen uint64) {
	c.mu.Lock()
	if c.roomStateGen != expectedRoomGen {
		c.mu.Unlock()
		return
	}
	lobbyID, endCallLobbyID, leaveGen := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, leaveGen)
}

func playerTrackKey(p PlayerState) (int, bool) {
	if p.PlayerID >= 0 {
		return p.PlayerID, true
	}
	if p.ClientID > 0 {
		return -p.ClientID, true
	}
	return 0, false
}

func (c *Controller) resetGhostVisibilityLocked() {
	c.ghostTrackLobbyCode = ""
	c.lastObservedPhase = PhaseMenu
	c.revealedDeadPlayers = make(map[int]bool)
}

func (c *Controller) syncRevealedDeadLocked(players []PlayerState) {
	next := make(map[int]bool, len(players))
	for _, p := range players {
		if !p.IsDead {
			continue
		}
		if key, ok := playerTrackKey(p); ok {
			next[key] = true
		}
	}
	c.revealedDeadPlayers = next
}

func (c *Controller) updateGhostVisibilityLocked(snap *GameSnapshot) {
	if snap == nil || !snap.Connected || strings.TrimSpace(snap.LobbyCode) == "" {
		c.resetGhostVisibilityLocked()
		return
	}
	code := strings.ToUpper(strings.TrimSpace(snap.LobbyCode))
	if code != c.ghostTrackLobbyCode {
		c.revealedDeadPlayers = make(map[int]bool)
		c.ghostTrackLobbyCode = code
		c.lastObservedPhase = ""
	}
	prev, curr := c.lastObservedPhase, snap.Phase
	if curr == PhaseMenu || curr == PhaseLobby || curr == PhaseIntro || curr == "" {
		c.revealedDeadPlayers = make(map[int]bool)
		c.lastObservedPhase = curr
		return
	}
	if curr == PhaseMeeting {
		c.syncRevealedDeadLocked(snap.Players)
	} else if curr == PhaseTasks && (prev == PhaseMeeting || prev == PhaseExile) {
		c.syncRevealedDeadLocked(snap.Players)
	}
	c.lastObservedPhase = curr
}

func (c *Controller) evaluateStep(now time.Time) {
	if c.lobby == nil || c.voice == nil {
		return
	}

	c.mu.Lock()
	evalGen := c.sessionGen
	lobbyID := c.activeLobbyID
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	ipcConn := c.ipcConnected
	v2Seen := c.v2SessionSeen
	legacySince := c.legacyRoomSince
	defaultCfg := c.defaultCfg
	stereoEnabled := c.stereoEnabled
	localLauncherVer := c.launcherVersion
	prefs := UserAudioPrefs{
		ParticipantVolumes: maps.Clone(c.userPrefs.ParticipantVolumes),
		LocalMuted:         maps.Clone(c.userPrefs.LocalMuted),
	}
	prev := maps.Clone(c.prevTargets)
	c.mu.Unlock()

	if lobbyID == 0 {
		return
	}

	lobbySnap, ok := c.lobby.GetProximityLobbySnapshot(lobbyID)
	if !ok || lobbySnap == nil {
		return
	}

	c.mapper.SyncMembers(lobbySnap.Members)

	var evalSnap *GameSnapshot
	if ipcConn && snap != nil && now.Sub(snapAt) <= ipcStaleThreshold {
		evalSnap = snap
	}

	hostClientID := 0
	isLocalHost := false
	if evalSnap != nil {
		hostClientID = evalSnap.HostClientID
		isLocalHost = evalSnap.HostClientID > 0 && evalSnap.LocalClientID > 0 && evalSnap.HostClientID == evalSnap.LocalClientID
	} else if !v2Seen {
		c.mu.Lock()
		if c.legacyRoom != nil {
			isLocalHost = c.legacyRoom.IsHost
		}
		c.mu.Unlock()
	}

	activeCfg := DefaultRoomConfig()
	hostVerified := false
	var hostUID uint64
	if isLocalHost {
		activeCfg = defaultCfg
		hostVerified = true
	} else if parsedCfg, resolvedUID, verified := DecodeHostConfigFromMember(lobbySnap.Members, hostClientID, c.mapper); verified {
		activeCfg = parsedCfg
		hostUID = resolvedUID
		hostVerified = true
	}

	var hostLauncherVer string
	var launcherVerMismatch bool
	inheritedHostKey := ""
	if isLocalHost {
		hostLauncherVer = localLauncherVer
	} else {
		if hostVerified {
			rawHostVer := extractHostLauncherVersion(lobbySnap, hostUID)
			matched, normHost, _ := versioning.CheckLauncherVersionMatch(rawHostVer, localLauncherVer)
			hostLauncherVer = normHost
			launcherVerMismatch = !matched
		}
		inheritedHostKey = extractHostRoomVoiceKey(lobbySnap, hostUID)
	}

	localUID, _ := c.lobby.CurrentUserID()
	if localUID != 0 && evalSnap != nil {
		cid, pid, name := localHintFromSnapshot(evalSnap)
		c.mapper.SetLocalHint(localUID, cid, pid, name)
	} else {
		c.mapper.SetLocalHint(0, 0, -1, "")
	}

	voiceParticipants := lobbySnap.VoiceParticipants
	if dp, ok := c.voice.(VoiceDiagnosticsProvider); ok {
		diag := dp.DiagnosticInfo()
		if diag.ActiveLobbyID == lobbyID && len(diag.CallParticipants) > 0 {
			seen := make(map[uint64]bool, len(voiceParticipants)+len(diag.CallParticipants))
			union := make([]uint64, 0, len(voiceParticipants)+len(diag.CallParticipants))
			for _, uid := range voiceParticipants {
				if uid != 0 && !seen[uid] {
					seen[uid] = true
					union = append(union, uid)
				}
			}
			for _, uid := range diag.CallParticipants {
				if uid != 0 && !seen[uid] {
					seen[uid] = true
					union = append(union, uid)
				}
			}
			voiceParticipants = union
		}
	}

	var blockedByLocal map[uint64]bool
	if bp, ok := c.lobby.(BlockListProvider); ok {
		if ids := bp.BlockedUserIDs(); len(ids) > 0 {
			blockedByLocal = make(map[uint64]bool, len(ids))
			for _, id := range ids {
				if id != 0 {
					blockedByLocal[id] = true
				}
			}
		}
	}
	var blockedByRemote map[uint64]bool
	if localUID != 0 {
		for _, mem := range lobbySnap.Members {
			if mem.UserID == 0 || mem.UserID == localUID {
				continue
			}
			if list := ParseMuteList(mem.Metadata[MemberMetaMuteList]); list[localUID] {
				if blockedByRemote == nil {
					blockedByRemote = make(map[uint64]bool)
				}
				blockedByRemote[mem.UserID] = true
			}
		}
	}

	allowLegacyFallback := !v2Seen && !legacySince.IsZero() && now.Sub(legacySince) >= legacyFallbackGrace
	targets := evaluate(evalSnap, localUID, voiceParticipants, c.mapper, activeCfg, prefs, prev, allowLegacyFallback, blockedByLocal, blockedByRemote)
	if !stereoEnabled {
		for uid, target := range targets {
			if target.Pan != 0 {
				target.Pan = 0
				targets[uid] = target
			}
		}
	}

	c.mu.Lock()
	if c.sessionGen != evalGen || c.activeLobbyID != lobbyID {
		c.mu.Unlock()
		return
	}
	c.prevTargets = targets
	c.activeConfig = activeCfg
	c.hostVerified = hostVerified
	c.isLocalHost = isLocalHost
	c.hostLauncherVersion = hostLauncherVer
	c.launcherVersionMismatch = launcherVerMismatch
	c.blockedByLocal = blockedByLocal
	c.cachedSnapshot = lobbySnap
	if inheritedHostKey != "" && c.roomKey != "" && c.hostKeys[c.roomKey] == "" {
		c.hostKeys[c.roomKey] = inheritedHostKey
	}
	c.mu.Unlock()

	c.voice.ApplyTargets(targets)
}

func extractHostRoomVoiceKey(lobbySnap *LobbyStateSnapshot, hostUID uint64) string {
	if lobbySnap == nil {
		return ""
	}
	if hostUID != 0 {
		for _, mem := range lobbySnap.Members {
			if mem.UserID != hostUID {
				continue
			}
			if v := strings.TrimSpace(mem.Metadata[MetaKeyRoomVoiceHostKey]); v != "" {
				return v
			}
			break
		}
	}
	return strings.TrimSpace(lobbySnap.Metadata[MetaKeyRoomVoiceHostKey])
}

func redactDiagnosticsMeta(src map[string]string) map[string]string {
	cp := maps.Clone(src)
	if cp != nil {
		if _, ok := cp[MetaKeyRoomVoiceHostKey]; ok {
			cp[MetaKeyRoomVoiceHostKey] = "<redacted>"
		}
	}
	return cp
}

func extractHostLauncherVersion(lobbySnap *LobbyStateSnapshot, hostUID uint64) string {
	if lobbySnap == nil {
		return ""
	}
	if hostUID != 0 {
		for _, mem := range lobbySnap.Members {
			if mem.UserID != hostUID {
				continue
			}
			if v := strings.TrimSpace(mem.Metadata[MemberMetaLauncherVersion]); v != "" {
				return v
			}
			if v := strings.TrimSpace(mem.Metadata[MetaKeyLauncherVersion]); v != "" {
				return v
			}
			break
		}
	}
	return strings.TrimSpace(lobbySnap.Metadata[MetaKeyLauncherVersion])
}

// SnapshotViewState returns a consistent read-only ViewState for UI rendering.
func (c *Controller) SnapshotViewState() ViewState {
	now := time.Now()
	c.mu.Lock()
	stereoEnabled := c.stereoEnabled
	ipcConnected := c.ipcConnected
	v2Seen := c.v2SessionSeen
	hasFreshV2 := c.hasFreshV2Locked(now)
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	legacy := c.legacyRoom
	roomKey, _, _, _, _, hasReadyIDs := c.desiredRoomSessionLocked(now)
	sameRoom := roomKey != "" && c.roomKey == roomKey
	roomVCEnabled := sameRoom && c.roomVCEnabled
	userOptedIn := sameRoom && c.userOptedIn
	hostPromptState := RoomDecisionUndecided
	guestDecision := RoomDecisionUndecided
	if sameRoom {
		hostPromptState = c.hostPromptState
		guestDecision = c.guestDecision
	}
	roomDetectedAt := c.roomDetectedAt
	lobbyID := c.activeLobbyID
	joiningSecret := c.joiningSecret
	callStartedLobbyID := c.callStartedLobbyID
	manualDisconnected := c.manualDisconnected
	isHost := c.isLocalHost
	hostVerified := c.hostVerified
	hostLauncherVer := c.hostLauncherVersion
	localLauncherVer := c.launcherVersion
	launcherVerMismatch := c.launcherVersionMismatch
	defaultCfg := c.defaultCfg
	activeCfg := c.activeConfig
	rateLimitUntil := c.rateLimitUntil
	lastErr := c.lastError
	noAudioInput := c.noAudioInputWarning
	pttActive := c.pttActive
	lobbySnap := c.cachedSnapshot
	targets := maps.Clone(c.prevTargets)
	blockedByLocal := maps.Clone(c.blockedByLocal)
	revealedDead := maps.Clone(c.revealedDeadPlayers)
	inGameHost := c.isLocalHostLocked(now)
	prefs := UserAudioPrefs{
		ParticipantVolumes: maps.Clone(c.userPrefs.ParticipantVolumes),
		LocalMuted:         maps.Clone(c.userPrefs.LocalMuted),
	}
	c.mu.Unlock()

	vs := ViewState{
		RoomKey:                 roomKey,
		RoomVCEnabled:           roomVCEnabled,
		UserOptedIn:             userOptedIn,
		StereoEnabled:           stereoEnabled,
		IPCConnected:            ipcConnected,
		IPCStale:                ipcConnected && snap != nil && now.Sub(snapAt) > ipcStaleThreshold,
		LobbyID:                 lobbyID,
		IsHost:                  isHost,
		HostVerified:            hostVerified,
		HostLauncherVersion:     hostLauncherVer,
		LocalLauncherVersion:    localLauncherVer,
		LauncherVersionMismatch: launcherVerMismatch,
		ActiveConfig:            activeCfg,
		RateLimited:             !rateLimitUntil.IsZero() && now.Before(rateLimitUntil),
		RateLimitUntil:          rateLimitUntil,
		LastError:               lastErr,
		NoAudioInput:            noAudioInput,
		PTTActive:               pttActive,
		Phase:                   PhaseMenu,
	}

	if c.lobby != nil {
		vs.DiscordLoggedIn = c.lobby.IsLoggedIn()
	}
	if hasFreshV2 {
		if snap.Connected && strings.TrimSpace(snap.LobbyCode) != "" {
			vs.InGameRoom = true
			vs.LobbyCode = snap.LobbyCode
			vs.Phase = snap.Phase
			vs.CommsSabotaged = snap.CommsSabotaged
		}
	} else if snap != nil && snap.Connected && strings.TrimSpace(snap.LobbyCode) != "" {
		vs.InGameRoom = true
		vs.LobbyCode = snap.LobbyCode
		vs.Phase = snap.Phase
		vs.CommsSabotaged = snap.CommsSabotaged
	} else if !v2Seen && legacy != nil && legacy.Connected && strings.TrimSpace(legacy.LobbyCode) != "" {
		vs.InGameRoom = true
		vs.LobbyCode = legacy.LobbyCode
		if strings.EqualFold(legacy.GameState, "Started") {
			vs.Phase = PhaseTasks
		} else {
			vs.Phase = PhaseLobby
		}
	}
	if lobbyID == 0 {
		if vs.InGameRoom {
			vs.IsHost = inGameHost
			if inGameHost {
				vs.ActiveConfig = defaultCfg
			} else {
				vs.ActiveConfig = DefaultRoomConfig()
			}
		} else {
			vs.ActiveConfig = defaultCfg
		}
	}

	var speaking map[uint64]bool
	var callParticipants []uint64
	if c.voice != nil {
		vs.CallStatus = c.voice.GetCallStatus()
		vs.SelfMuted = c.voice.GetSelfMute()
		vs.SelfDeafened = c.voice.GetSelfDeaf()
		speaking = c.voice.GetSpeakingUsers()
		if dp, ok := c.voice.(VoiceDiagnosticsProvider); ok {
			diag := dp.DiagnosticInfo()
			if lobbyID != 0 && diag.ActiveLobbyID == lobbyID {
				callParticipants = diag.CallParticipants
			}
			if vs.LastError == "" && diag.LastError != "" {
				vs.LastError = diag.LastError
			}
		}
	} else {
		vs.CallStatus = CallStatusDisconnected
	}
	vs.Joining = (joiningSecret != "") || (lobbyID != 0 && callStartedLobbyID == 0 && !manualDisconnected && roomVCEnabled && userOptedIn && vs.CallStatus == CallStatusDisconnected && !vs.RateLimited)
	vs.ConnectedToVCRoom = vs.InGameRoom && roomVCEnabled && userOptedIn && vs.DiscordLoggedIn && !manualDisconnected
	vs.NeedsHostEnablePrompt = vs.InGameRoom && inGameHost && !roomVCEnabled && hostPromptState == RoomDecisionUndecided && hasReadyIDs && !roomDetectedAt.IsZero() && now.Sub(roomDetectedAt) >= roomPromptSettleDelay
	vs.NeedsGuestJoinPrompt = vs.InGameRoom && roomVCEnabled && !vs.ConnectedToVCRoom && guestDecision == RoomDecisionUndecided && (!inGameHost || hostPromptState != RoomDecisionAccepted)
	vs.CanReconnectVC = vs.InGameRoom && roomVCEnabled && !vs.ConnectedToVCRoom && !vs.NeedsGuestJoinPrompt

	var localUID uint64
	if c.lobby != nil && c.lobby.IsLoggedIn() {
		localUID, _ = c.lobby.CurrentUserID()
	}
	var linked map[uint64]*PlayerState
	var unlinked []PlayerState
	var localPlayer *PlayerState
	if snap != nil && c.mapper != nil {
		var cid, pid int
		var name string
		if localUID != 0 {
			cid, pid, name = localHintFromSnapshot(snap)
		} else {
			pid = -1
		}
		linked, unlinked = c.mapper.ResolveReadOnly(snap.Players, localUID, cid, pid, name)
		localPlayer = findLocalPlayer(snap, localUID, linked)
	}
	if lobbyID != 0 {
		vs.UnlinkedPlayers = unlinked
	}
	inActiveMatch := snap != nil && snap.Connected &&
		snap.Phase != PhaseMenu &&
		snap.Phase != PhaseLobby &&
		snap.Phase != PhaseIntro &&
		snap.Phase != ""
	localIsGhost := inActiveMatch && localPlayer != nil && localPlayer.IsDead

	voiceSet := make(map[uint64]bool, len(callParticipants))
	for _, pid := range callParticipants {
		voiceSet[pid] = true
	}
	if lobbySnap != nil {
		for _, pid := range lobbySnap.VoiceParticipants {
			voiceSet[pid] = true
		}
	}

	added := make(map[uint64]bool)
	appendMember := func(uid uint64, displayName, avatarURL string, vState VoiceParticipantState) {
		if uid == 0 || added[uid] {
			return
		}
		added[uid] = true
		isSelf := localUID != 0 && uid == localUID
		volPct := float32(100)
		if prefs.ParticipantVolumes != nil {
			if v, ok := prefs.ParticipantVolumes[uid]; ok {
				volPct = v
			}
		}
		t, hasTarget := targets[uid]
		lp := linked[uid]
		name := strings.TrimSpace(displayName)
		if name == "" {
			if lp != nil && strings.TrimSpace(lp.Name) != "" {
				name = strings.TrimSpace(lp.Name)
			} else if isSelf {
				name = "You"
			} else {
				name = fmt.Sprintf("User %d", uid)
			}
		}
		isLinked := lp != nil
		clientID := 0
		playerID := -1
		inGameName := ""
		colorID := -1
		bodyColorHex := ""
		shadowColorHex := ""
		displayAsGhost := false
		if lp != nil {
			clientID = lp.ClientID
			playerID = lp.PlayerID
			inGameName = strings.TrimSpace(lp.Name)
			colorID = lp.ColorID
			bodyColorHex = lp.BodyColor
			shadowColorHex = lp.ShadowColor
			if inActiveMatch {
				if localIsGhost {
					displayAsGhost = lp.IsDead
				} else if key, ok := playerTrackKey(*lp); ok {
					displayAsGhost = revealedDead[key]
				}
			}
		}
		isVoiceActive := voiceSet[uid]
		isRemoteMuted := vState.SelfMute
		isRemoteDeaf := vState.SelfDeaf
		if isSelf {
			isVoiceActive = isVoiceActive || vs.CallStatus == CallStatusConnected
			isRemoteMuted = vs.SelfMuted
			isRemoteDeaf = vs.SelfDeafened
		}
		isLocalMuted := !isSelf && prefs.LocalMuted[uid]
		isBlockedByLocal := !isSelf && blockedByLocal[uid]
		isSpeaking := false
		if speaking[uid] {
			if isSelf {
				isSpeaking = !vs.SelfMuted && !vs.SelfDeafened
			} else {
				isSpeaking = !vs.SelfDeafened && !isLocalMuted && !isBlockedByLocal && hasTarget && !t.Muted && t.Gain > 0.0005
			}
		}
		vs.Participants = append(vs.Participants, ParticipantView{
			UserID:           uid,
			ClientID:         clientID,
			PlayerID:         playerID,
			DisplayName:      name,
			AvatarURL:        avatarURL,
			IsSelf:           isSelf,
			IsLinked:         isLinked,
			IsConnectedToVC:  true,
			InGameName:       inGameName,
			ColorID:          colorID,
			BodyColorHex:     bodyColorHex,
			ShadowColorHex:   shadowColorHex,
			DisplayAsGhost:   displayAsGhost,
			IsSpeaking:       isSpeaking,
			IsVoiceActive:    isVoiceActive,
			IsRemoteMuted:    isRemoteMuted,
			IsRemoteDeaf:     isRemoteDeaf,
			IsLocalMuted:     isLocalMuted,
			IsBlockedByLocal: isBlockedByLocal,
			UserVolumePct:    volPct,
		})
	}

	if lobbySnap != nil {
		for _, mem := range lobbySnap.Members {
			appendMember(mem.UserID, mem.DisplayName, mem.AvatarURL, lobbySnap.VoiceStates[mem.UserID])
		}
		for _, uid := range lobbySnap.VoiceParticipants {
			appendMember(uid, "", "", lobbySnap.VoiceStates[uid])
		}
	}
	for _, uid := range callParticipants {
		var vState VoiceParticipantState
		if lobbySnap != nil {
			vState = lobbySnap.VoiceStates[uid]
		}
		appendMember(uid, "", "", vState)
	}
	if localUID != 0 && (lobbyID != 0 || vs.CallStatus != CallStatusDisconnected) {
		appendMember(localUID, "", "", VoiceParticipantState{})
	}
	if vs.ConnectedToVCRoom && snap != nil {
		for _, up := range unlinked {
			if up.Disconnected {
				continue
			}
			inGameName := strings.TrimSpace(up.Name)
			displayName := inGameName
			if displayName == "" {
				if up.PlayerID >= 0 {
					displayName = fmt.Sprintf("Player %d", up.PlayerID)
				} else {
					displayName = fmt.Sprintf("Client %d", up.ClientID)
				}
			}
			displayAsGhost := false
			if inActiveMatch {
				if localIsGhost {
					displayAsGhost = up.IsDead
				} else if key, ok := playerTrackKey(up); ok {
					displayAsGhost = revealedDead[key]
				}
			}
			vs.Participants = append(vs.Participants, ParticipantView{
				UserID:          0,
				ClientID:        up.ClientID,
				PlayerID:        up.PlayerID,
				DisplayName:     displayName,
				IsSelf:          false,
				IsLinked:        true,
				IsConnectedToVC: false,
				InGameName:      inGameName,
				ColorID:         up.ColorID,
				BodyColorHex:    up.BodyColor,
				ShadowColorHex:  up.ShadowColor,
				DisplayAsGhost:  displayAsGhost,
				UserVolumePct:   100,
			})
		}
	}
	sort.Slice(vs.Participants, func(i, j int) bool {
		if vs.Participants[i].IsSelf != vs.Participants[j].IsSelf {
			return vs.Participants[i].IsSelf
		}
		if vs.Participants[i].IsConnectedToVC != vs.Participants[j].IsConnectedToVC {
			return vs.Participants[i].IsConnectedToVC
		}
		ni := vs.Participants[i].InGameName
		if ni == "" {
			ni = vs.Participants[i].DisplayName
		}
		nj := vs.Participants[j].InGameName
		if nj == "" {
			nj = vs.Participants[j].DisplayName
		}
		li, lj := strings.ToLower(ni), strings.ToLower(nj)
		if li != lj {
			return li < lj
		}
		if vs.Participants[i].UserID != vs.Participants[j].UserID {
			return vs.Participants[i].UserID < vs.Participants[j].UserID
		}
		if vs.Participants[i].ClientID != vs.Participants[j].ClientID {
			return vs.Participants[i].ClientID < vs.Participants[j].ClientID
		}
		return vs.Participants[i].PlayerID < vs.Participants[j].PlayerID
	})

	return vs
}

func (c *Controller) notifyUI(force bool) {
	now := time.Now()
	c.listenersMu.Lock()
	if !force && now.Sub(c.lastUINotifyTime) < uiNotifyInterval {
		c.listenersMu.Unlock()
		return
	}
	if len(c.listeners) == 0 {
		c.listenersMu.Unlock()
		return
	}
	c.lastUINotifyTime = now
	cbs := make([]func(ViewState), 0, len(c.listeners))
	for _, cb := range c.listeners {
		cbs = append(cbs, cb)
	}
	c.listenersMu.Unlock()

	vs := c.SnapshotViewState()
	for _, cb := range cbs {
		cb(vs)
	}
}

// SnapshotDiagnostics returns a comprehensive read-only diagnostic view for the debug UI.
func (c *Controller) SnapshotDiagnostics() DiagnosticSnapshot {
	now := time.Now()
	c.mu.Lock()
	roomKey := c.roomKey
	roomVCEnabled := c.roomVCEnabled
	userOptedIn := c.userOptedIn
	stereoEnabled := c.stereoEnabled
	ipcConnected := c.ipcConnected
	v2Seen := c.v2SessionSeen
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	legacy := c.legacyRoom
	lobbyID := c.activeLobbyID
	currentSecret := c.currentSecret
	isHost := c.isLocalHost
	hostVerified := c.hostVerified
	rateLimitUntil := c.rateLimitUntil
	lastErr := c.lastError
	noAudioInput := c.noAudioInputWarning
	pttActive := c.pttActive
	lobbySnap := c.cachedSnapshot
	targets := maps.Clone(c.prevTargets)
	c.mu.Unlock()

	ds := DiagnosticSnapshot{
		GeneratedAt:    now,
		RoomKey:        roomKey,
		RoomVCEnabled:  roomVCEnabled,
		UserOptedIn:    userOptedIn,
		StereoEnabled:  stereoEnabled,
		ActiveLobbyID:  lobbyID,
		HostVerified:   hostVerified,
		IsHost:         isHost,
		RateLimited:    !rateLimitUntil.IsZero() && now.Before(rateLimitUntil),
		RateLimitUntil: rateLimitUntil,
		LastError:      lastErr,
		NoAudioInput:   noAudioInput,
		IPCConnected:   ipcConnected,
		IPCStale:       ipcConnected && snap != nil && now.Sub(snapAt) > ipcStaleThreshold,
		Phase:          PhaseMenu,
		MapID:          -1,
		LocalPlayerID:  -1,
		Voice: VoiceDiagnostics{
			PTTActive: pttActive,
		},
	}

	if currentSecret != "" {
		if len(currentSecret) > 12 {
			ds.LobbySecretPrefix = currentSecret[:12] + "..."
		} else {
			ds.LobbySecretPrefix = currentSecret
		}
	}
	if !snapAt.IsZero() {
		ds.LastSnapshotAgeMs = now.Sub(snapAt).Milliseconds()
	}

	if c.lobby != nil {
		ds.DiscordLoggedIn = c.lobby.IsLoggedIn()
		ds.DiscordClientReady = c.lobby.IsClientReady()
		if ds.DiscordLoggedIn {
			ds.LocalDiscordUID, _ = c.lobby.CurrentUserID()
		}
	}

	if snap != nil {
		ds.LobbySecretKey = FormatLobbyEndpointTag(snap.MatchMakerIP, snap.MatchMakerPort, snap.ServerIP, snap.ServerPort, snap.LobbyCode)
		ds.LobbyCode = snap.LobbyCode
		ds.Phase = snap.Phase
		ds.MapID = snap.MapID
		ds.HostClientID = snap.HostClientID
		ds.LocalClientID = snap.LocalClientID
		ds.LocalPlayerID = snap.LocalPlayerID
		ds.PlayerCount = len(snap.Players)
		if snap.MatchMakerIP != "" {
			if snap.MatchMakerPort > 0 {
				ds.MatchMakerEndpoint = fmt.Sprintf("%s:%d", snap.MatchMakerIP, snap.MatchMakerPort)
			} else {
				ds.MatchMakerEndpoint = snap.MatchMakerIP
			}
		}
		if snap.ServerIP != "" {
			if snap.ServerPort > 0 {
				ds.ServerEndpoint = fmt.Sprintf("%s:%d", snap.ServerIP, snap.ServerPort)
			} else {
				ds.ServerEndpoint = snap.ServerIP
			}
		}
		if snap.Connected && strings.TrimSpace(snap.LobbyCode) != "" {
			ds.InGameRoom = true
		}
	} else if !v2Seen && legacy != nil && legacy.Connected && strings.TrimSpace(legacy.LobbyCode) != "" {
		ds.LobbySecretKey = FormatLobbyEndpointTag(legacy.MatchMakerIP, legacy.MatchMakerPort, legacy.ServerIP, legacy.ServerPort, legacy.LobbyCode)
		ds.InGameRoom = true
		ds.LobbyCode = legacy.LobbyCode
		if strings.EqualFold(legacy.GameState, "Started") {
			ds.Phase = PhaseTasks
		} else {
			ds.Phase = PhaseLobby
		}
		if legacy.MatchMakerIP != "" {
			ds.MatchMakerEndpoint = fmt.Sprintf("%s:%d", legacy.MatchMakerIP, legacy.MatchMakerPort)
		}
		if legacy.ServerIP != "" {
			ds.ServerEndpoint = fmt.Sprintf("%s:%d", legacy.ServerIP, legacy.ServerPort)
		}
	}

	var speaking map[uint64]bool
	if c.voice != nil {
		speaking = c.voice.GetSpeakingUsers()
		if dp, ok := c.voice.(VoiceDiagnosticsProvider); ok {
			ds.Voice = dp.DiagnosticInfo()
		} else {
			ds.Voice.StatusName = string(c.voice.GetCallStatus())
			ds.Voice.SelfMute = c.voice.GetSelfMute()
			ds.Voice.SelfDeaf = c.voice.GetSelfDeaf()
		}
		if ds.LastError == "" && ds.Voice.LastError != "" {
			ds.LastError = ds.Voice.LastError
		}
	}

	var linked map[uint64]*PlayerState
	if snap != nil && c.mapper != nil {
		var diagLocalUID uint64
		var cid, pid int
		var name string
		if ds.DiscordLoggedIn && ds.LocalDiscordUID != 0 {
			diagLocalUID = ds.LocalDiscordUID
			cid, pid, name = localHintFromSnapshot(snap)
		} else {
			pid = -1
		}
		linked, ds.UnlinkedPlayers = c.mapper.ResolveReadOnly(snap.Players, diagLocalUID, cid, pid, name)
	}

	var matchingCallParticipants []uint64
	if lobbyID != 0 && ds.Voice.ActiveLobbyID == lobbyID {
		matchingCallParticipants = ds.Voice.CallParticipants
	}
	callSet := make(map[uint64]bool, len(matchingCallParticipants))
	for _, uid := range matchingCallParticipants {
		callSet[uid] = true
	}
	callInfoSet := make(map[uint64]bool)
	seenDiag := make(map[uint64]bool)
	addDiagMember := func(uid uint64, displayName string, connected bool, rawMeta map[string]string, vState VoiceParticipantState) {
		if uid == 0 || seenDiag[uid] {
			return
		}
		seenDiag[uid] = true
		if strings.TrimSpace(displayName) == "" {
			displayName = fmt.Sprintf("User %d", uid)
		}
		mv := DiagnosticMemberView{
			UserID:        uid,
			DisplayName:   displayName,
			Connected:     connected,
			RawMetadata:   redactDiagnosticsMeta(rawMeta),
			InCall:        callSet[uid],
			InCallInfo:    callInfoSet[uid],
			IsSpeaking:    speaking[uid],
			IsRemoteMuted: vState.SelfMute,
			IsRemoteDeaf:  vState.SelfDeaf,
		}
		if lp := linked[uid]; lp != nil {
			cp := *lp
			mv.LinkedPlayer = &cp
		}
		if t, ok := targets[uid]; ok {
			tc := t
			mv.Target = &tc
		}
		if ap, ok := ds.Voice.AppliedTargets[uid]; ok {
			ac := ap
			mv.Applied = &ac
		}
		ds.Members = append(ds.Members, mv)
	}
	if lobbySnap != nil {
		ds.LobbyMetadata = redactDiagnosticsMeta(lobbySnap.Metadata)
		for _, uid := range lobbySnap.CallInfoParticipants {
			callInfoSet[uid] = true
		}
		for _, mem := range lobbySnap.Members {
			addDiagMember(mem.UserID, mem.DisplayName, mem.Connected, mem.Metadata, lobbySnap.VoiceStates[mem.UserID])
		}
		for _, uid := range lobbySnap.VoiceParticipants {
			addDiagMember(uid, "", false, nil, lobbySnap.VoiceStates[uid])
		}
	}
	for _, uid := range matchingCallParticipants {
		var vState VoiceParticipantState
		if lobbySnap != nil {
			vState = lobbySnap.VoiceStates[uid]
		}
		addDiagMember(uid, "", false, nil, vState)
	}
	sort.Slice(ds.Members, func(i, j int) bool {
		return ds.Members[i].UserID < ds.Members[j].UserID
	})

	return ds
}
