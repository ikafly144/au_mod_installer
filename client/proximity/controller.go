package proximity

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	evalInterval         = 50 * time.Millisecond // 20Hz audio spatial update
	uiNotifyInterval     = 100 * time.Millisecond
	ipcStaleThreshold    = 3 * time.Second
	joinSettleDelay      = 350 * time.Millisecond
	joinMaxWaitDelay     = 1500 * time.Millisecond
	memberMetaDebounce   = 1500 * time.Millisecond
	hostConfigDebounce   = 2000 * time.Millisecond
	disconnectGraceDelay = 3000 * time.Millisecond
	rateLimitBackoff     = 2 * time.Minute
)

// Controller coordinates Among Us game state, Discord lobby synchronization,
// 20Hz spatial audio evaluation, and read-only UI ViewState notifications.
type Controller struct {
	lobby  LobbyBackend
	voice  VoiceBackend
	mapper *PlayerMapper

	mu sync.Mutex

	enabled     bool
	autoJoin    bool
	spatialMode SpatialMode
	userPrefs   UserAudioPrefs
	defaultCfg  RoomConfig

	// Game / IPC state
	ipcConnected   bool
	lastSnapshot   *GameSnapshot
	lastSnapshotAt time.Time
	legacyRoom     *legacyRoomInfo

	// Active Discord lobby / call state
	currentSecret      string
	joiningSecret      string
	activeLobbyID      uint64
	manualDisconnected bool
	callStartedLobbyID uint64
	lastSentMemberMeta map[string]string
	lastSentHostCfg    *RoomConfig

	// Timers / debouncing (timestamps evaluated in ticker or via scheduled timers)
	roomDetectedAt      time.Time
	disconnectedAt      time.Time
	memberMetaDirtyAt   time.Time
	hostConfigDirtyAt   time.Time
	pendingHostCfg      *RoomConfig
	rateLimitUntil      time.Time
	lastError           string
	noAudioInputWarning bool
	pttActive           bool

	// Rule evaluation history
	prevTargets    map[uint64]ParticipantAudioTarget
	activeConfig   RoomConfig
	hostVerified   bool
	isLocalHost    bool
	cachedSnapshot *LobbyStateSnapshot

	// Listener subscriptions
	listenersMu      sync.RWMutex
	listeners        map[int]func(ViewState)
	nextListenerID   int
	lastUINotifyTime time.Time

	lobbyCbID int
	voiceCbID int
	cancel    context.CancelFunc
	wg        sync.WaitGroup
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
		lobby:        lobby,
		voice:        voice,
		mapper:       NewPlayerMapper(),
		enabled:      true,
		autoJoin:     true,
		spatialMode:  SpatialModeVolumeOnly,
		defaultCfg:   DefaultRoomConfig(),
		activeConfig: DefaultRoomConfig(),
		userPrefs: UserAudioPrefs{
			ParticipantVolumes: make(map[uint64]float32),
			LocalMuted:         make(map[uint64]bool),
		},
		prevTargets: make(map[uint64]ParticipantAudioTarget),
		listeners:   make(map[int]func(ViewState)),
	}

	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel

	if lobby != nil {
		c.lobbyCbID = lobby.AddLobbyChangedCallback(func(lobbyID uint64) {
			c.mu.Lock()
			match := c.activeLobbyID != 0 && c.activeLobbyID == lobbyID
			c.mu.Unlock()
			if match {
				c.notifyUI(true)
			}
		})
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
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
	if c.lobby != nil && c.lobbyCbID != 0 {
		c.lobby.RemoveLobbyChangedCallback(c.lobbyCbID)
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

// SetEnabled enables or disables proximity voice globally.
func (c *Controller) SetEnabled(enabled bool) {
	c.mu.Lock()
	if c.enabled == enabled {
		c.mu.Unlock()
		return
	}
	c.enabled = enabled
	c.mu.Unlock()

	if !enabled {
		c.leaveActiveLobbyAndCall()
	}
	c.notifyUI(true)
}

// SetAutoJoin toggles automatic Discord lobby joining upon entering an Among Us room.
func (c *Controller) SetAutoJoin(autoJoin bool) {
	c.mu.Lock()
	c.autoJoin = autoJoin
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetSpatialMode updates the active spatialization backend mode.
// If currently in a voice call, it smoothly restarts the call with the new mode.
func (c *Controller) SetSpatialMode(mode SpatialMode) {
	if mode != SpatialModeStereoDSP {
		mode = SpatialModeVolumeOnly
	}
	c.mu.Lock()
	if c.spatialMode == mode {
		c.mu.Unlock()
		return
	}
	c.spatialMode = mode
	activeLobby := c.activeLobbyID
	callLobby := c.callStartedLobbyID
	if callLobby != 0 {
		c.callStartedLobbyID = 0
	}
	c.mu.Unlock()

	if c.voice != nil && callLobby != 0 && activeLobby == callLobby {
		_ = c.voice.EndCall(callLobby)
		if err := c.voice.StartCall(activeLobby, mode); err != nil {
			c.mu.Lock()
			c.lastError = err.Error()
			c.mu.Unlock()
		} else {
			c.mu.Lock()
			c.callStartedLobbyID = activeLobby
			c.mu.Unlock()
		}
	}
	c.notifyUI(true)
}

// SetDefaultHostConfig updates the local user's preferred RoomConfig used when hosting.
func (c *Controller) SetDefaultHostConfig(cfg RoomConfig) {
	clean := cfg.Sanitize()
	c.mu.Lock()
	c.defaultCfg = clean
	if c.activeLobbyID == 0 || !c.isLocalHost {
		c.activeConfig = clean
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
	c.pendingHostCfg = &clean
	c.hostConfigDirtyAt = time.Now()
	c.mu.Unlock()
	c.notifyUI(true)
}

// OnIPCConnectionChanged records whether IPC v2 pipe is actively streaming.
func (c *Controller) OnIPCConnectionChanged(connected bool) {
	c.mu.Lock()
	changed := c.ipcConnected != connected
	c.ipcConnected = connected
	if !connected {
		c.lastSnapshot = nil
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
	if snap != nil {
		cp := *snap
		cp.Players = append([]PlayerState(nil), snap.Players...)
		cp.ActiveCameras = append([]Vec2(nil), snap.ActiveCameras...)
		c.lastSnapshot = &cp
		c.lastSnapshotAt = now

		if cp.Connected && strings.TrimSpace(cp.LobbyCode) != "" {
			c.disconnectedAt = time.Time{}
			if c.roomDetectedAt.IsZero() {
				c.roomDetectedAt = now
			}
			// Check if local player identity metadata changed.
			desiredMeta := encodeLocalMemberMeta(&cp)
			if c.activeLobbyID != 0 && !maps.Equal(c.lastSentMemberMeta, desiredMeta) && c.memberMetaDirtyAt.IsZero() {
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
	if c.ipcConnected && c.lastSnapshot != nil && now.Sub(c.lastSnapshotAt) < ipcStaleThreshold {
		c.mu.Unlock()
		return
	}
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
	} else if c.disconnectedAt.IsZero() {
		c.disconnectedAt = now
		c.roomDetectedAt = time.Time{}
	}
	c.mu.Unlock()
}

// OnGameExited immediately leaves the active voice call and Discord lobby when Among Us closes.
func (c *Controller) OnGameExited() {
	c.mu.Lock()
	c.ipcConnected = false
	c.lastSnapshot = nil
	c.legacyRoom = nil
	c.manualDisconnected = false
	c.roomDetectedAt = time.Time{}
	c.disconnectedAt = time.Time{}
	c.mu.Unlock()

	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
}

// ManualJoin manually joins (or rejoins) the Discord proximity lobby/call for the current room.
func (c *Controller) ManualJoin() {
	c.mu.Lock()
	c.manualDisconnected = false
	c.rateLimitUntil = time.Time{}
	c.lastError = ""
	c.mu.Unlock()
	c.reconcileMembership(time.Now(), true)
	c.notifyUI(true)
}

// ManualLeave manually disconnects from the Discord voice call and lobby until ManualJoin is pressed
// or the player joins a new Among Us room.
func (c *Controller) ManualLeave() {
	c.mu.Lock()
	c.manualDisconnected = true
	c.mu.Unlock()
	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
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
		}
	}
}

func (c *Controller) reconcileMembership(now time.Time, force bool) {
	if c.lobby == nil {
		return
	}

	c.mu.Lock()
	enabled := c.enabled
	autoJoin := c.autoJoin
	manualDisc := c.manualDisconnected
	loggedIn := c.lobby.IsLoggedIn()
	clientReady := c.lobby.IsClientReady()
	secret, lobbyMeta, memberMeta, isHost, hasReadyIDs := c.desiredRoomSessionLocked()
	activeLobbyID := c.activeLobbyID
	currentSecret := c.currentSecret
	joiningSecret := c.joiningSecret
	roomDetectedAt := c.roomDetectedAt
	disconnectedAt := c.disconnectedAt
	rateLimitUntil := c.rateLimitUntil
	memberMetaDirtyAt := c.memberMetaDirtyAt
	hostConfigDirtyAt := c.hostConfigDirtyAt
	pendingHostCfg := c.pendingHostCfg
	c.mu.Unlock()

	if !enabled || !loggedIn {
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
		}
		return
	}
	if !clientReady {
		return
	}

	// Room disconnected for >= grace period (or no room active).
	if secret == "" {
		if activeLobbyID != 0 && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			c.leaveActiveLobbyAndCall()
		}
		return
	}

	// Switched to a different Among Us lobby: reset manualDisconnected and leave previous lobby.
	if currentSecret != "" && currentSecret != secret {
		c.mu.Lock()
		c.manualDisconnected = false
		c.lastSentMemberMeta = nil
		c.lastSentHostCfg = nil
		c.mu.Unlock()
		c.leaveActiveLobbyAndCall()
		manualDisc = false
		activeLobbyID = 0
	}

	if manualDisc && !force {
		return
	}

	if !force && !rateLimitUntil.IsZero() && now.Before(rateLimitUntil) {
		return
	}

	// Need to join a lobby.
	if activeLobbyID == 0 {
		if !autoJoin && !force {
			return
		}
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
		c.joiningSecret = secret
		c.currentSecret = secret
		c.lastError = ""
		mode := c.spatialMode
		c.mu.Unlock()

		var sentLobbyMeta map[string]string
		if isHost {
			sentLobbyMeta = lobbyMeta
		}

		c.lobby.CreateOrJoinProximityLobby(secret, sentLobbyMeta, memberMeta, func(lobbyID uint64, err error) {
			c.mu.Lock()
			if c.joiningSecret == secret {
				c.joiningSecret = ""
			}
			if err != nil {
				c.lastError = err.Error()
				if errors.Is(err, ErrRateLimited) {
					c.rateLimitUntil = time.Now().Add(rateLimitBackoff)
				}
				c.mu.Unlock()
				c.notifyUI(true)
				return
			}
			c.activeLobbyID = lobbyID
			c.currentSecret = secret
			c.lastSentMemberMeta = maps.Clone(memberMeta)
			c.memberMetaDirtyAt = time.Time{}
			if isHost && len(sentLobbyMeta) > 0 {
				cfg := c.defaultCfg
				c.lastSentHostCfg = &cfg
			}
			shouldStartCall := c.enabled && !c.manualDisconnected
			c.mu.Unlock()

			if shouldStartCall && c.voice != nil {
				if callErr := c.voice.StartCall(lobbyID, mode); callErr != nil {
					c.mu.Lock()
					c.lastError = callErr.Error()
					c.mu.Unlock()
				} else {
					c.mu.Lock()
					c.callStartedLobbyID = lobbyID
					c.mu.Unlock()
				}
			}
			c.notifyUI(true)
		})
		return
	}

	// Ensure voice call is running if we are in the lobby.
	c.mu.Lock()
	callStarted := c.callStartedLobbyID
	mode := c.spatialMode
	c.mu.Unlock()
	if callStarted != activeLobbyID && c.voice != nil && !manualDisc {
		if err := c.voice.StartCall(activeLobbyID, mode); err == nil {
			c.mu.Lock()
			c.callStartedLobbyID = activeLobbyID
			c.mu.Unlock()
		}
	}

	// Debounced metadata sync if local player identity settled or host changed room rules.
	needMemberUpdate := !memberMetaDirtyAt.IsZero() && now.Sub(memberMetaDirtyAt) >= memberMetaDebounce && !maps.Equal(c.lastSentMemberMeta, memberMeta)
	needHostUpdate := isHost && pendingHostCfg != nil && !hostConfigDirtyAt.IsZero() && now.Sub(hostConfigDirtyAt) >= hostConfigDebounce

	if needMemberUpdate || needHostUpdate {
		var updLobbyMeta map[string]string
		var updMemberMeta map[string]string
		if needMemberUpdate {
			updMemberMeta = memberMeta
		}
		if needHostUpdate {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				updLobbyMeta = EncodeLobbyMetadata(*pendingHostCfg, uid)
			}
		}
		c.mu.Lock()
		c.memberMetaDirtyAt = time.Time{}
		c.hostConfigDirtyAt = time.Time{}
		c.pendingHostCfg = nil
		c.mu.Unlock()

		c.lobby.UpdateProximityLobbyMetadata(activeLobbyID, secret, updLobbyMeta, updMemberMeta, func(err error) {
			c.mu.Lock()
			if err != nil {
				c.lastError = err.Error()
				if errors.Is(err, ErrRateLimited) {
					c.rateLimitUntil = time.Now().Add(rateLimitBackoff)
				}
			} else {
				if updMemberMeta != nil {
					c.lastSentMemberMeta = maps.Clone(updMemberMeta)
				}
				if pendingHostCfg != nil {
					cfgCopy := *pendingHostCfg
					c.lastSentHostCfg = &cfgCopy
				}
			}
			c.mu.Unlock()
			c.notifyUI(true)
		})
	}
}

func (c *Controller) desiredRoomSessionLocked() (secret string, lobbyMeta, memberMeta map[string]string, isHost bool, hasReadyIDs bool) {
	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		s := c.lastSnapshot
		secret = ComputeLobbySecret(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		isHost = s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
		memberMeta = encodeLocalMemberMeta(s)
		hasReadyIDs = s.LocalClientID > 0 && s.LocalPlayerID >= 0
		if isHost && c.lobby.IsClientReady() {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = EncodeLobbyMetadata(c.defaultCfg, uid)
			}
		}
		return secret, lobbyMeta, memberMeta, isHost, hasReadyIDs
	}

	if c.legacyRoom != nil && c.legacyRoom.Connected && strings.TrimSpace(c.legacyRoom.LobbyCode) != "" {
		r := c.legacyRoom
		secret = ComputeLobbySecret(r.MatchMakerIP, r.MatchMakerPort, r.ServerIP, r.ServerPort, r.LobbyCode)
		isHost = r.IsHost
		hasReadyIDs = true
		if isHost && c.lobby.IsClientReady() {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = EncodeLobbyMetadata(c.defaultCfg, uid)
			}
		}
		return secret, lobbyMeta, memberMeta, isHost, hasReadyIDs
	}
	return "", nil, nil, false, false
}

func encodeLocalMemberMeta(snap *GameSnapshot) map[string]string {
	if snap == nil {
		return nil
	}
	name := ""
	cid := snap.LocalClientID
	pid := snap.LocalPlayerID
	for _, p := range snap.Players {
		if p.IsLocal || (cid > 0 && p.ClientID == cid) {
			if p.ClientID > 0 {
				cid = p.ClientID
			}
			if p.PlayerID >= 0 {
				pid = p.PlayerID
			}
			name = p.Name
			break
		}
	}
	return EncodeMemberMetadata(cid, pid, name)
}

func (c *Controller) leaveActiveLobbyAndCall() {
	c.mu.Lock()
	lobbyID := c.activeLobbyID
	callLobbyID := c.callStartedLobbyID
	c.activeLobbyID = 0
	c.callStartedLobbyID = 0
	c.currentSecret = ""
	c.joiningSecret = ""
	c.lastSentMemberMeta = nil
	c.lastSentHostCfg = nil
	c.cachedSnapshot = nil
	c.prevTargets = make(map[uint64]ParticipantAudioTarget)
	c.mu.Unlock()

	if c.voice != nil && callLobbyID != 0 {
		_ = c.voice.EndCall(callLobbyID)
	}
	if c.lobby != nil && lobbyID != 0 {
		c.lobby.LeaveProximityLobby(lobbyID, nil)
	}
}

func (c *Controller) evaluateStep(now time.Time) {
	if c.lobby == nil || c.voice == nil {
		return
	}

	c.mu.Lock()
	lobbyID := c.activeLobbyID
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	ipcConn := c.ipcConnected
	defaultCfg := c.defaultCfg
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
	} else {
		c.mu.Lock()
		if c.legacyRoom != nil {
			isLocalHost = c.legacyRoom.IsHost
		}
		c.mu.Unlock()
	}

	activeCfg := defaultCfg
	hostVerified := false
	if isLocalHost {
		activeCfg = defaultCfg
		hostVerified = true
	} else if parsedCfg, _, verified := DecodeAndVerifyHostConfig(lobbySnap.Metadata, hostClientID, c.mapper); len(lobbySnap.Metadata) > 0 && lobbySnap.Metadata[MetaKeyRoomConfig] != "" {
		activeCfg = parsedCfg
		hostVerified = verified
	}

	localUID, _ := c.lobby.CurrentUserID()
	targets := Evaluate(evalSnap, localUID, lobbySnap.VoiceParticipants, c.mapper, activeCfg, prefs, prev)
	c.voice.ApplyTargets(targets)

	c.mu.Lock()
	c.prevTargets = targets
	c.activeConfig = activeCfg
	c.hostVerified = hostVerified
	c.isLocalHost = isLocalHost
	c.cachedSnapshot = lobbySnap
	c.mu.Unlock()
}

// SnapshotViewState returns a consistent read-only ViewState for UI rendering.
func (c *Controller) SnapshotViewState() ViewState {
	now := time.Now()
	c.mu.Lock()
	enabled := c.enabled
	autoJoin := c.autoJoin
	spatialMode := c.spatialMode
	ipcConnected := c.ipcConnected
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	legacy := c.legacyRoom
	lobbyID := c.activeLobbyID
	isHost := c.isLocalHost
	hostVerified := c.hostVerified
	activeCfg := c.activeConfig
	rateLimitUntil := c.rateLimitUntil
	lastErr := c.lastError
	noAudioInput := c.noAudioInputWarning
	pttActive := c.pttActive
	lobbySnap := c.cachedSnapshot
	targets := maps.Clone(c.prevTargets)
	prefs := UserAudioPrefs{
		ParticipantVolumes: maps.Clone(c.userPrefs.ParticipantVolumes),
		LocalMuted:         maps.Clone(c.userPrefs.LocalMuted),
	}
	c.mu.Unlock()

	vs := ViewState{
		Enabled:        enabled,
		AutoJoin:       autoJoin,
		SpatialMode:    spatialMode,
		IPCConnected:   ipcConnected,
		IPCStale:       ipcConnected && snap != nil && now.Sub(snapAt) > ipcStaleThreshold,
		LobbyID:        lobbyID,
		IsHost:         isHost,
		HostVerified:   hostVerified,
		ActiveConfig:   activeCfg,
		RateLimited:    !rateLimitUntil.IsZero() && now.Before(rateLimitUntil),
		RateLimitUntil: rateLimitUntil,
		LastError:      lastErr,
		NoAudioInput:   noAudioInput,
		PTTActive:      pttActive,
		Phase:          PhaseMenu,
	}

	if c.lobby != nil {
		vs.DiscordLoggedIn = c.lobby.IsLoggedIn()
	}
	if snap != nil && snap.Connected && strings.TrimSpace(snap.LobbyCode) != "" {
		vs.InGameRoom = true
		vs.LobbyCode = snap.LobbyCode
		vs.Phase = snap.Phase
		vs.CommsSabotaged = snap.CommsSabotaged
	} else if legacy != nil && legacy.Connected && strings.TrimSpace(legacy.LobbyCode) != "" {
		vs.InGameRoom = true
		vs.LobbyCode = legacy.LobbyCode
		if strings.EqualFold(legacy.GameState, "Started") {
			vs.Phase = PhaseTasks
		} else {
			vs.Phase = PhaseLobby
		}
	}

	var speaking map[uint64]bool
	if c.voice != nil {
		vs.CallStatus = c.voice.GetCallStatus()
		vs.SelfMuted = c.voice.GetSelfMute()
		vs.SelfDeafened = c.voice.GetSelfDeaf()
		speaking = c.voice.GetSpeakingUsers()
	} else {
		vs.CallStatus = CallStatusDisconnected
	}

	var linked map[uint64]*PlayerState
	var unlinked []PlayerState
	if snap != nil && c.mapper != nil {
		linked, unlinked = c.mapper.Resolve(snap.Players)
	}
	vs.UnlinkedPlayers = unlinked

	if lobbySnap != nil {
		voiceSet := make(map[uint64]bool, len(lobbySnap.VoiceParticipants))
		for _, pid := range lobbySnap.VoiceParticipants {
			voiceSet[pid] = true
		}
		var localUID uint64
		if c.lobby != nil {
			localUID, _ = c.lobby.CurrentUserID()
		}

		for _, mem := range lobbySnap.Members {
			if mem.UserID == localUID {
				continue
			}
			volPct := float32(100)
			if prefs.ParticipantVolumes != nil {
				if v, ok := prefs.ParticipantVolumes[mem.UserID]; ok {
					volPct = v
				}
			}
			t := targets[mem.UserID]
			vState := lobbySnap.VoiceStates[mem.UserID]
			name := strings.TrimSpace(mem.DisplayName)
			if name == "" {
				name = fmt.Sprintf("User %d", mem.UserID)
			}
			var linkedCopy *PlayerState
			if lp := linked[mem.UserID]; lp != nil {
				cp := *lp
				linkedCopy = &cp
			}
			vs.Participants = append(vs.Participants, ParticipantView{
				UserID:         mem.UserID,
				DisplayName:    name,
				AvatarURL:      mem.AvatarURL,
				LinkedPlayer:   linkedCopy,
				IsSpeaking:     speaking[mem.UserID],
				IsVoiceActive:  voiceSet[mem.UserID],
				IsRemoteMuted:  vState.SelfMute,
				IsRemoteDeaf:   vState.SelfDeaf,
				IsLocalMuted:   prefs.LocalMuted[mem.UserID],
				UserVolumePct:  volPct,
				EffectiveGain:  t.Gain,
				EffectiveMuted: t.Muted,
				Distance:       t.Distance,
				Reason:         t.Reason,
				GhostEffect:    t.GhostEffect,
			})
		}
		sort.Slice(vs.Participants, func(i, j int) bool {
			return strings.ToLower(vs.Participants[i].DisplayName) < strings.ToLower(vs.Participants[j].DisplayName)
		})
	}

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
