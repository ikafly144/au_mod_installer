package proximity

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

func callRetryBackoff(failCount int) time.Duration {
	if failCount <= 1 {
		return callRetryInitialBackoff
	}
	shift := min(failCount-1, 3)
	delay := callRetryInitialBackoff << shift
	return min(delay, callRetryMaxBackoff)
}

func sseRetryBackoff(failCount int) time.Duration {
	if failCount <= 1 {
		return roomSSEReconnectInitial
	}
	shift := min(failCount-1, 4)
	delay := roomSSEReconnectInitial << shift
	return min(delay, roomSSEReconnectMax)
}

func (c *Controller) extractRoomSessionIDsLocked(now time.Time) (localClientID, hostClientID int) {
	if c.hasFreshV2Locked(now) {
		if c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
			return c.lastSnapshot.LocalClientID, c.lastSnapshot.HostClientID
		}
		return 0, 0
	}
	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		return c.lastSnapshot.LocalClientID, c.lastSnapshot.HostClientID
	}
	return 0, 0
}

func (c *Controller) extractGameStateLocked(now time.Time) string {
	var phase GamePhase
	var raw string
	if c.hasFreshV2Locked(now) {
		phase = c.lastSnapshot.Phase
		raw = c.lastSnapshot.GameState
	} else if c.lastSnapshot != nil {
		phase = c.lastSnapshot.Phase
		raw = c.lastSnapshot.GameState
	} else if !c.v2SessionSeen && c.legacyRoom != nil {
		raw = c.legacyRoom.GameState
	}
	if strings.EqualFold(raw, "Started") || (phase != "" && phase != PhaseMenu && phase != PhaseLobby) {
		return roomStateInMatch
	}
	return roomStateLobby
}

func (c *Controller) encodeHostVoiceConfigLocked() map[string]string {
	var uid uint64
	if c.lobby != nil {
		uid, _ = c.lobby.CurrentUserID()
	}
	return attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
}

func isRoomGoneError(err error) bool {
	return errors.Is(err, ErrRoomNotFound) || errors.Is(err, ErrRoomClosed) || errors.Is(err, ErrRoomVoiceUnauthorized)
}

func voiceSyncRetryBackoff(failCount int) time.Duration {
	if failCount <= 1 {
		return 5 * time.Second
	}
	return min(5*time.Second<<min(failCount-1, 4), 60*time.Second)
}

func (c *Controller) applyServerRoomVoiceStateLocked(state RoomVoiceState, gen uint64, roomID string, confirmedIntentGen uint64) (shouldLeave, changed, wake bool) {
	if c.roomStateGen != gen || (c.roomID != "" && c.roomID != roomID) {
		return false, false, false
	}
	if state.RoomKey != "" && c.roomKey != state.RoomKey {
		return false, false, false
	}
	if state.State == roomStateClosed {
		c.roomID = ""
		c.roomDiscordLobbyID = 0
		c.roomVoiceConfig = nil
		c.roomMembers = nil
		c.roomSessionVersion = 0
		c.roomSessionAuthorizedHost = false
		c.roomSessionServerEnabled = false
		c.roomLobbyStatus = ""
		c.roomLobbyErrorCode = ""
		c.roomLobbyErrorPermanent = false
		c.roomLobbyRetryAfter = time.Time{}
		c.roomSelfVoiceStatus = ""
		c.roomSelfDiscordUserID = 0
		c.lastAppliedFailedVersion = 0
		c.roomVCSyncFailCount = 0
		c.roomVCSyncNextAttemptAt = time.Time{}
		c.roomSSEConnected = false
		c.roomSessionNextAttemptAt = time.Time{}
		if c.roomSSECancel != nil {
			cancel := c.roomSSECancel
			c.roomSSECancel = nil
			cancel()
		}
		wasEnabled := c.roomVCEnabled
		c.roomVCEnabled = false
		c.userOptedIn = false
		c.lobbyWaitStartedAt = time.Time{}
		shouldLeave = c.activeLobbyID != 0
		return shouldLeave, wasEnabled || shouldLeave, true
	}
	if state.Version < c.roomSessionVersion {
		return false, false, false
	}
	c.roomSessionVersion = state.Version
	c.roomSessionEffectiveHost = state.EffectiveHostID
	c.roomSessionAuthorizedHost = state.IsAuthorizedHost
	c.roomSessionServerEnabled = state.Enabled
	prevLobbyStatus := c.roomLobbyStatus
	prevLobbyErr := c.roomLobbyErrorCode
	c.roomLobbyStatus = state.LobbyStatus
	c.roomLobbyErrorCode = state.LobbyErrorCode
	c.roomLobbyErrorPermanent = state.LobbyErrorPermanent
	c.roomLobbyRetryAfter = state.LobbyRetryAfter
	c.roomSelfVoiceStatus = state.SelfVoiceStatus
	c.roomSelfDiscordUserID = state.SelfDiscordUserID
	if prevLobbyStatus != state.LobbyStatus || prevLobbyErr != state.LobbyErrorCode {
		changed = true
	}
	prevLobbyID := c.roomDiscordLobbyID
	c.roomDiscordLobbyID = state.DiscordLobbyID
	if state.VoiceConfig != nil {
		c.roomVoiceConfig = maps.Clone(state.VoiceConfig)
	}
	if state.Members != nil {
		c.roomMembers = slices.Clone(state.Members)
	}
	if c.activeLobbyID != 0 && state.DiscordLobbyID != 0 && c.activeLobbyID != state.DiscordLobbyID {
		shouldLeave = true
		wake = true
	}
	if prevLobbyID != state.DiscordLobbyID && state.DiscordLobbyID != 0 {
		c.lobbyWaitStartedAt = time.Time{}
		wake = true
	}

	if state.LobbyStatus == "active" && state.Enabled {
		c.roomVCSyncFailCount = 0
		c.roomVCSyncNextAttemptAt = time.Time{}
		c.lastAppliedFailedVersion = 0
	}

	// Suppress duplicate POST /lobbies requests while server reports creating.
	if state.LobbyStatus == "creating" && c.pendingHostVCIntent != nil && *c.pendingHostVCIntent {
		return shouldLeave, changed, false
	}

	// Handle structured server lobby failure: stop auto-retry on permanent errors, honor retry_after on transient errors.
	if state.LobbyStatus == "failed" {
		if state.LobbyErrorCode != "" {
			c.lastError = state.LobbyErrorCode
			c.lastRoomVCSyncErr = true
		}
		if c.pendingHostVCIntent != nil && *c.pendingHostVCIntent {
			// Ignore stale HTTP failure responses from an earlier intent generation.
			if confirmedIntentGen != 0 && confirmedIntentGen != c.pendingHostVCGen {
				return shouldLeave, changed, false
			}
			if state.LobbyErrorPermanent {
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				c.roomVCEnabled = false
				c.userOptedIn = false
				shouldLeave = c.activeLobbyID != 0
				return shouldLeave, true, false
			}
			if c.lastAppliedFailedVersion != state.Version || c.roomVCSyncNextAttemptAt.IsZero() {
				c.lastAppliedFailedVersion = state.Version
				c.roomVCSyncFailCount++
				now := time.Now()
				nextAt := state.LobbyRetryAfter
				if nextAt.IsZero() || !nextAt.After(now) {
					nextAt = now.Add(voiceSyncRetryBackoff(c.roomVCSyncFailCount))
				}
				c.roomVCSyncNextAttemptAt = nextAt
			}
			return shouldLeave, true, false
		}
		// No pending host enable intent (e.g. an active lobby failed during 404 recreate,
		// or caller is a guest): fall through so server Enabled=false triggers normal disconnect.
		changed = true
	}

	if c.pendingHostVCIntent != nil {
		if confirmedIntentGen != 0 {
			if confirmedIntentGen == c.pendingHostVCGen && state.IsAuthorizedHost && state.Enabled == *c.pendingHostVCIntent {
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
				}
				return shouldLeave, true, wake || state.Enabled
			}
			c.lastRoomVCSyncAttemptAt = time.Time{}
			return shouldLeave, false, true
		}
		if !c.roomVCSyncInFlight && state.IsAuthorizedHost && state.Enabled == *c.pendingHostVCIntent {
			c.pendingHostVCIntent = nil
			c.pendingHostVCRequestedAt = time.Time{}
			if c.lastRoomVCSyncErr {
				c.lastError = ""
				c.lastRoomVCSyncErr = false
			}
			return shouldLeave, true, wake || state.Enabled
		}
		if !c.roomVCSyncInFlight && state.IsAuthorizedHost {
			return shouldLeave, false, true
		}
		return shouldLeave, changed, wake
	}

	wasEnabled := c.roomVCEnabled
	c.roomVCEnabled = state.Enabled
	if state.Enabled != wasEnabled {
		changed = true
		if state.Enabled {
			if c.wasHostInRoom && c.hostPromptState != RoomDecisionDeclined {
				c.hostPromptState = RoomDecisionAccepted
			}
		} else {
			c.userOptedIn = false
			c.guestDecision = RoomDecisionUndecided
			c.manualDisconnected = false
			c.lobbyWaitStartedAt = time.Time{}
			shouldLeave = c.activeLobbyID != 0
		}
	}
	return shouldLeave, changed, wake
}

func (c *Controller) createOrJoinRoomAsync(roomKey string, clientID, hostClientID int, voiceConfig map[string]string, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	backendGen := c.roomVoiceGen
	if backend == nil || c.roomSessionJoinInFlight || c.roomSessionUnavailable || roomKey == "" {
		c.mu.Unlock()
		return
	}
	c.roomSessionJoinSeq++
	joinSeq := c.roomSessionJoinSeq
	c.roomSessionJoinInFlight = true
	c.roomSessionJoiningClientID = clientID
	c.roomSessionNextAttemptAt = time.Now().Add(roomSessionRetryInterval)
	onDone := c.onRoomVoiceJoinDone
	ctx := c.ctx
	c.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		defer func() {
			if onDone != nil {
				onDone()
			}
		}()
		state, err := backend.CreateOrJoinRoom(ctx, roomKey, clientID, hostClientID, voiceConfig)
		var shouldLeave, notify, wake bool
		var staleRoomID string

		c.mu.Lock()
		isCurrentBackend := c.roomVoiceGen == backendGen
		isCurrentJoin := c.roomSessionJoinSeq == joinSeq
		if isCurrentBackend && isCurrentJoin {
			c.roomSessionJoinInFlight = false
			c.roomSessionJoiningClientID = 0
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrRoomVoiceUnavailable):
				if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
					c.roomSessionUnavailable = true
					c.roomSessionFeatureBlocked = false
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					if c.lastRoomVCSyncErr {
						c.lastError = ""
						c.lastRoomVCSyncErr = false
						notify = true
					}
				}
			case errors.Is(err, ErrRoomVoiceFeatureNotEnabled):
				if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
					c.roomSessionFeatureBlocked = true
					c.roomSessionNextAttemptAt = time.Time{}
				}
			default:
				if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
					c.roomSessionNextAttemptAt = time.Now().Add(roomSessionRetryInterval)
				}
			}
			c.mu.Unlock()
			if notify {
				c.notifyUI(true)
			}
			return
		}
		curLocalClientID, _ := c.extractRoomSessionIDsLocked(time.Now())
		if !isCurrentBackend || c.roomStateGen != gen || c.roomKey != roomKey || c.roomID != "" || state.RoomID == "" || curLocalClientID != clientID {
			if state.RoomID != "" && (!isCurrentBackend || c.roomKey != roomKey || c.roomID != state.RoomID) {
				staleRoomID = state.RoomID
			}
			sameRoomClientChanged := isCurrentBackend && c.roomStateGen == gen && c.roomKey == roomKey && c.roomID == "" && curLocalClientID > 0 && curLocalClientID != clientID
			if sameRoomClientChanged {
				c.roomSessionNextAttemptAt = time.Time{}
				wake = true
			}
			c.mu.Unlock()
			if staleRoomID != "" {
				go func() {
					leaveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = backend.LeaveRoom(leaveCtx, staleRoomID)
				}()
			}
			if wake {
				c.wakeRunLoop(true)
			}
			return
		}
		c.roomID = state.RoomID
		c.roomSessionClientID = clientID
		c.roomSessionHostClientID = hostClientID
		c.roomSessionGameState = c.extractGameStateLocked(time.Now())
		c.roomSessionLastHeartbeatAt = time.Now()
		c.roomSessionNextAttemptAt = time.Time{}
		c.roomSSERetryAt = time.Time{}
		c.roomSSEFailCount = 0
		shouldLeave, notify, _ = c.applyServerRoomVoiceStateLocked(state, gen, state.RoomID, 0)
		wake = true // Wake runLoop to start SSE stream safely under c.wg.
		c.mu.Unlock()

		if shouldLeave {
			c.leaveActiveLobbyAndCallIfRoomGen(gen)
		}
		if wake {
			c.wakeRunLoop(true)
		}
		if notify {
			c.notifyUI(true)
		}
	}()
}

func (c *Controller) heartbeatRoomAsync(roomID string, clientID, hostClientID int, gameState string, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomSessionUpdateInFlight || c.roomSessionUnavailable || roomID == "" {
		c.mu.Unlock()
		return
	}
	c.roomSessionUpdateSeq++
	updateSeq := c.roomSessionUpdateSeq
	c.roomSessionUpdateInFlight = true
	c.roomSessionLastHeartbeatAt = time.Now()
	ctx := c.ctx
	c.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		state, err := backend.HeartbeatRoom(ctx, roomID, clientID, hostClientID, gameState)
		var shouldLeave, notify, wake bool
		var cancelSSE context.CancelFunc

		c.mu.Lock()
		if c.roomSessionUpdateSeq == updateSeq {
			c.roomSessionUpdateInFlight = false
		}
		if c.roomStateGen != gen || c.roomID != roomID {
			c.mu.Unlock()
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrRoomVoiceUnavailable):
				c.roomSessionUnavailable = true
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					notify = true
				}
			case isRoomGoneError(err):
				_, cancelSSE = c.detachRoomSessionLocked()
				c.roomSessionNextAttemptAt = time.Time{}
				shouldLeave = c.activeLobbyID != 0
				wake = true
			}
			c.mu.Unlock()
			if cancelSSE != nil {
				cancelSSE()
			}
			if shouldLeave {
				c.leaveActiveLobbyAndCallIfRoomGen(gen)
			}
			if wake {
				c.wakeRunLoop(true)
			}
			if notify {
				c.notifyUI(true)
			}
			return
		}
		c.roomSessionClientID = clientID
		c.roomSessionHostClientID = hostClientID
		c.roomSessionGameState = gameState
		c.roomSessionLastHeartbeatAt = time.Now()
		shouldLeave, notify, wake = c.applyServerRoomVoiceStateLocked(state, gen, roomID, 0)
		c.mu.Unlock()

		if shouldLeave {
			c.leaveActiveLobbyAndCallIfRoomGen(gen)
		}
		if wake {
			c.wakeRunLoop(true)
		}
		if notify {
			c.notifyUI(true)
		}
	}()
}

// startRoomEventsSSELocked MUST be called from runLoop (or before c.wg.Wait()) while holding c.mu.
func (c *Controller) startRoomEventsSSELocked(roomID string, gen uint64) {
	backend := c.roomVoice
	if backend == nil || c.roomSSECancel != nil || c.roomSessionUnavailable || roomID == "" {
		return
	}
	if c.ctx == nil || c.ctx.Err() != nil {
		return
	}
	sseCtx, cancel := context.WithCancel(c.ctx)
	c.roomSSECancel = cancel
	c.roomSSEConnected = false
	c.wg.Add(1)

	go func() {
		defer c.wg.Done()
		defer cancel()

		err := backend.SubscribeRoomEvents(sseCtx, roomID, func(ev RoomVoiceState) {
			c.mu.Lock()
			if c.roomStateGen != gen || c.roomID != roomID {
				c.mu.Unlock()
				return
			}
			c.roomSSEConnected = true
			c.roomSSEFailCount = 0
			shouldLeave, notify, wake := c.applyServerRoomVoiceStateLocked(ev, gen, roomID, 0)
			c.mu.Unlock()

			if shouldLeave {
				c.leaveActiveLobbyAndCallIfRoomGen(gen)
			}
			if wake {
				c.wakeRunLoop(true)
			}
			if notify {
				c.notifyUI(true)
			}
		})

		var wake, notify, shouldLeave bool
		c.mu.Lock()
		if c.roomStateGen == gen && c.roomID == roomID {
			c.roomSSECancel = nil
			c.roomSSEConnected = false
			if sseCtx.Err() == nil {
				switch {
				case errors.Is(err, ErrRoomVoiceUnavailable):
					c.roomSessionUnavailable = true
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					if c.lastRoomVCSyncErr {
						c.lastError = ""
						c.lastRoomVCSyncErr = false
						notify = true
					}
				case isRoomGoneError(err):
					_, _ = c.detachRoomSessionLocked()
					c.roomSessionNextAttemptAt = time.Time{}
					shouldLeave = c.activeLobbyID != 0
					wake = true
				default:
					c.roomSSEFailCount++
					c.roomSSERetryAt = time.Now().Add(sseRetryBackoff(c.roomSSEFailCount))
				}
			}
		}
		c.mu.Unlock()
		if shouldLeave {
			c.leaveActiveLobbyAndCallIfRoomGen(gen)
		}
		if wake {
			c.wakeRunLoop(true)
		}
		if notify {
			c.notifyUI(true)
		}
	}()
}

func (c *Controller) updateRoomVoiceAsync(roomID string, enabled *bool, voiceConfig map[string]string, intentGen, hostCfgGen, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomVCSyncInFlight || c.roomSessionUnavailable || roomID == "" {
		c.mu.Unlock()
		return
	}
	c.roomVCSyncSeq++
	syncSeq := c.roomVCSyncSeq
	c.roomVCSyncInFlight = true
	if enabled != nil {
		c.lastRoomVCSyncAttemptAt = time.Now()
	}
	if hostCfgGen != 0 {
		c.hostUpdateInFlight = true
		c.hostUpdateGen = gen
	}
	ctx := c.ctx
	c.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		state, err := backend.UpdateRoomVoice(ctx, roomID, enabled, voiceConfig)
		var shouldLeave, wake, notify bool
		var cancelSSE context.CancelFunc

		c.mu.Lock()
		if c.roomVCSyncSeq == syncSeq {
			c.roomVCSyncInFlight = false
		}
		if hostCfgGen != 0 && c.hostUpdateGen == gen {
			c.hostUpdateInFlight = false
		}
		if c.roomStateGen != gen || c.roomID != roomID {
			c.mu.Unlock()
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrRoomVoiceUnavailable):
				c.roomSessionUnavailable = true
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					notify = true
				}
			case isRoomGoneError(err):
				_, cancelSSE = c.detachRoomSessionLocked()
				c.roomSessionNextAttemptAt = time.Time{}
				shouldLeave = c.activeLobbyID != 0
				wake = true
			case errors.Is(err, ErrRoomVoiceFeatureNotEnabled):
				c.hostVCFlagAllowed = false
				c.pendingHostEnable = false
				if c.pendingHostVCIntent == nil || c.pendingHostVCGen == intentGen {
					prevEnabled := c.roomVCEnabled
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					c.roomVCEnabled = false
					c.userOptedIn = false
					c.lastError = ""
					c.lastRoomVCSyncErr = false
					shouldLeave = prevEnabled && c.activeLobbyID != 0
				} else {
					c.lastRoomVCSyncAttemptAt = time.Time{}
					wake = true
				}
				notify = true
			case errors.Is(err, ErrRoomVoiceVCCapacityReached):
				if c.pendingHostVCIntent == nil || c.pendingHostVCGen == intentGen {
					prevEnabled := c.roomVCEnabled
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					c.roomVCEnabled = c.roomSessionServerEnabled
					c.userOptedIn = false
					c.lastError = ErrRoomVoiceVCCapacityReached.Error()
					c.lastRoomVCSyncErr = true
					shouldLeave = prevEnabled && !c.roomVCEnabled && c.activeLobbyID != 0
				} else {
					c.lastRoomVCSyncAttemptAt = time.Time{}
					wake = true
				}
				notify = true
			case errors.Is(err, ErrRoomVoiceForbidden):
				c.roomSessionAuthorizedHost = false
				if enabled != nil && c.pendingHostVCIntent != nil && c.pendingHostVCGen == intentGen && !c.pendingHostVCRequestedAt.IsZero() && time.Since(c.pendingHostVCRequestedAt) >= roomVCHandoverTimeout {
					prevEnabled := c.roomVCEnabled
					c.roomVCEnabled = c.roomSessionServerEnabled
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					c.lastError = ErrRoomVoiceForbidden.Error()
					c.lastRoomVCSyncErr = true
					if prevEnabled && !c.roomVCEnabled {
						c.userOptedIn = false
						shouldLeave = c.activeLobbyID != 0
					}
					notify = true
				} else if enabled != nil {
					c.roomSessionLastHeartbeatAt = time.Time{}
					wake = true
				}
			default:
				c.roomVCSyncFailCount++
				c.roomVCSyncNextAttemptAt = time.Now().Add(voiceSyncRetryBackoff(c.roomVCSyncFailCount))
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = true
				if hostCfgGen != 0 && c.pendingHostCfg != nil {
					c.hostConfigDirtyAt = time.Now()
				}
				notify = true
			}
			c.mu.Unlock()
			if cancelSSE != nil {
				cancelSSE()
			}
			if shouldLeave {
				c.leaveActiveLobbyAndCallIfRoomGen(gen)
			}
			if wake {
				c.wakeRunLoop(true)
			}
			if notify {
				c.notifyUI(true)
			}
			return
		}

		if c.lastRoomVCSyncErr {
			c.lastError = ""
			c.lastRoomVCSyncErr = false
			notify = true
		}
		if hostCfgGen != 0 && c.hostCfgGen == hostCfgGen {
			c.pendingHostCfg = nil
			c.hostConfigDirtyAt = time.Time{}
		}
		if enabled != nil && c.pendingHostVCIntent != nil && c.pendingHostVCGen != intentGen {
			c.lastRoomVCSyncAttemptAt = time.Time{}
			wake = true
		}
		sLeave, sNotify, sWake := c.applyServerRoomVoiceStateLocked(state, gen, roomID, intentGen)
		shouldLeave = shouldLeave || sLeave
		notify = notify || sNotify
		wake = wake || sWake
		c.mu.Unlock()

		if shouldLeave {
			c.leaveActiveLobbyAndCallIfRoomGen(gen)
		}
		if wake {
			c.wakeRunLoop(true)
		}
		if notify {
			c.notifyUI(true)
		}
	}()
}
