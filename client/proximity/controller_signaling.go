package proximity

import (
	"context"
	"errors"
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

func (c *Controller) applyServerRoomVoiceStateLocked(state RoomVoiceState, gen uint64, token string, confirmedIntentGen uint64) (shouldLeave, changed, wake bool) {
	if c.roomStateGen != gen || c.roomKey != state.RoomKey || c.roomSessionToken != token {
		return false, false, false
	}
	if state.Version < c.roomSessionVersion {
		return false, false, false
	}
	c.roomSessionVersion = state.Version
	c.roomSessionEffectiveHost = state.EffectiveHostID
	c.roomSessionAuthorizedHost = state.IsAuthorizedHost
	c.roomSessionServerEnabled = state.Enabled

	if c.pendingHostVCIntent != nil {
		if confirmedIntentGen != 0 {
			if confirmedIntentGen == c.pendingHostVCGen && state.IsAuthorizedHost && state.Enabled == *c.pendingHostVCIntent {
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if c.lastRoomVCSyncErr {
					c.lastError = ""
					c.lastRoomVCSyncErr = false
				}
				return false, true, state.Enabled
			}
			c.lastRoomVCSyncAttemptAt = time.Time{}
			return false, false, true
		}
		if !c.roomVCSyncInFlight && state.IsAuthorizedHost && state.Enabled == *c.pendingHostVCIntent {
			c.pendingHostVCIntent = nil
			c.pendingHostVCRequestedAt = time.Time{}
			if c.lastRoomVCSyncErr {
				c.lastError = ""
				c.lastRoomVCSyncErr = false
			}
			return false, true, state.Enabled
		}
		if !c.roomVCSyncInFlight && state.IsAuthorizedHost {
			return false, false, true
		}
		return false, false, false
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
			c.manualDisconnectedSecret = ""
			shouldLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
		}
	}
	return shouldLeave, changed, false
}

func (c *Controller) leaveStaleRoomSessionWithRetry(backend RoomVoiceBackend, backendGen uint64, roomKey string, clientID int, token string) {
	if backend == nil || roomKey == "" || token == "" {
		return
	}
	c.mu.Lock()
	delay := c.staleLeaveRetryDelay
	if delay <= 0 {
		delay = staleRoomLeaveRetryBaseDelay
	}
	ctx := c.ctx
	c.mu.Unlock()

	key := staleRoomSessionKey{roomKey: roomKey, clientID: clientID}
	go func() {
		defer func() {
			var wake bool
			c.mu.Lock()
			if c.roomVoiceGen == backendGen {
				if n := c.pendingStaleLeaves[key]; n <= 1 {
					delete(c.pendingStaleLeaves, key)
				} else {
					c.pendingStaleLeaves[key] = n - 1
				}
				if c.pendingStaleLeaves[key] == 0 && c.roomKey == roomKey && c.roomSessionToken == "" && !c.roomSessionUnavailable {
					c.roomSessionNextAttemptAt = time.Time{}
					wake = true
				}
			}
			c.mu.Unlock()
			if wake {
				c.wakeRunLoop(true)
			}
		}()

		backoff := delay
		for attempt := 0; attempt <= staleRoomLeaveMaxRetries; attempt++ {
			err := backend.LeaveRoomVoiceSession(roomKey, token)
			if err == nil || errors.Is(err, ErrRoomVoiceUnauthorized) || errors.Is(err, ErrRoomVoiceUnavailable) || attempt == staleRoomLeaveMaxRetries {
				return
			}
			if ctx == nil {
				time.Sleep(backoff)
			} else {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			backoff *= 2
		}
	}()
}

func (c *Controller) joinRoomVoiceSessionAsync(roomKey string, clientID, hostClientID int, joinNonce string, gen uint64) {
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
	c.mu.Unlock()

	go func() {
		defer func() {
			if onDone != nil {
				onDone()
			}
		}()
		state, err := backend.JoinRoomVoiceSession(roomKey, clientID, hostClientID, joinNonce)
		var shouldLeave, notify, wake bool
		var staleToken string

		c.mu.Lock()
		isCurrentBackend := c.roomVoiceGen == backendGen
		isCurrentJoin := c.roomSessionJoinSeq == joinSeq
		if isCurrentBackend && isCurrentJoin {
			c.roomSessionJoinInFlight = false
			c.roomSessionJoiningClientID = 0
		}
		if err != nil {
			if errors.Is(err, ErrRoomVoiceUnavailable) {
				if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
					c.roomSessionUnavailable = true
					c.roomSessionFeatureBlocked = false
					c.roomJoinNonce = ""
					c.roomJoinNonceClientID = 0
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					if c.lastRoomVCSyncErr {
						c.lastError = ""
						c.lastRoomVCSyncErr = false
						notify = true
					}
				}
			} else if errors.Is(err, ErrRoomVoiceFeatureNotEnabled) {
				if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
					c.roomSessionFeatureBlocked = true
					c.roomJoinNonce = ""
					c.roomJoinNonceClientID = 0
					c.roomSessionNextAttemptAt = time.Time{}
				}
			} else if isCurrentBackend && isCurrentJoin && c.roomStateGen == gen && c.roomKey == roomKey {
				c.roomSessionNextAttemptAt = time.Now().Add(roomSessionRetryInterval)
			}
			c.mu.Unlock()
			if notify {
				c.notifyUI(true)
			}
			return
		}
		curLocalClientID, _ := c.extractRoomSessionIDsLocked(time.Now())
		if !isCurrentBackend || c.roomStateGen != gen || c.roomKey != roomKey || c.roomSessionToken != "" || state.SessionToken == "" || curLocalClientID != clientID {
			if state.SessionToken != "" && (!isCurrentBackend || c.roomKey != roomKey || c.roomSessionToken != state.SessionToken) {
				staleToken = state.SessionToken
			}
			sameRoomClientChanged := isCurrentBackend && c.roomStateGen == gen && c.roomKey == roomKey && c.roomSessionToken == "" && curLocalClientID > 0 && curLocalClientID != clientID
			if isCurrentBackend && (staleToken != "" || sameRoomClientChanged) && c.roomJoinNonce == joinNonce {
				c.roomJoinNonce = ""
				c.roomJoinNonceClientID = 0
			}
			if sameRoomClientChanged {
				c.roomSessionNextAttemptAt = time.Time{}
				wake = true
			}
			if staleToken != "" && isCurrentBackend {
				if c.pendingStaleLeaves == nil {
					c.pendingStaleLeaves = make(map[staleRoomSessionKey]int)
				}
				c.pendingStaleLeaves[staleRoomSessionKey{roomKey: roomKey, clientID: clientID}]++
			}
			c.mu.Unlock()
			if staleToken != "" {
				c.leaveStaleRoomSessionWithRetry(backend, backendGen, roomKey, clientID, staleToken)
			}
			if wake {
				c.wakeRunLoop(true)
			}
			return
		}
		c.roomSessionToken = state.SessionToken
		c.roomJoinNonce = ""
		c.roomJoinNonceClientID = 0
		c.roomSessionClientID = clientID
		c.roomSessionHostClientID = hostClientID
		c.roomSessionLastHeartbeatAt = time.Now()
		c.roomSessionNextAttemptAt = time.Time{}
		c.roomSSERetryAt = time.Time{}
		c.roomSSEFailCount = 0
		shouldLeave, notify, wake = c.applyServerRoomVoiceStateLocked(state, gen, state.SessionToken, 0)
		if !wake {
			wake = true // Wake runLoop to start SSE stream safely under c.wg.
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

func (c *Controller) updateRoomVoiceSessionAsync(roomKey, token string, clientID, hostClientID int, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomSessionUpdateInFlight || c.roomSessionUnavailable || roomKey == "" || token == "" {
		c.mu.Unlock()
		return
	}
	c.roomSessionUpdateSeq++
	updateSeq := c.roomSessionUpdateSeq
	c.roomSessionUpdateInFlight = true
	c.roomSessionLastHeartbeatAt = time.Now()
	c.mu.Unlock()

	go func() {
		state, err := backend.UpdateRoomVoiceSession(roomKey, token, clientID, hostClientID)
		var shouldLeave, notify, wake bool
		var cancelSSE context.CancelFunc

		c.mu.Lock()
		if c.roomSessionUpdateSeq == updateSeq {
			c.roomSessionUpdateInFlight = false
		}
		if c.roomStateGen != gen || c.roomKey != roomKey || c.roomSessionToken != token {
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
			case errors.Is(err, ErrRoomVoiceUnauthorized):
				cancelSSE = c.roomSSECancel
				c.roomSSECancel = nil
				c.roomSSEConnected = false
				c.roomSessionToken = ""
				c.roomSessionVersion = 0
				c.roomSessionAuthorizedHost = false
				c.roomSessionNextAttemptAt = time.Time{}
				wake = true
			}
			c.mu.Unlock()
			if cancelSSE != nil {
				cancelSSE()
			}
			if wake {
				c.wakeRunLoop(true)
			}
			if notify {
				c.notifyUI(true)
			}
			return
		}
		c.roomSessionHostClientID = hostClientID
		c.roomSessionLastHeartbeatAt = time.Now()
		shouldLeave, notify, wake = c.applyServerRoomVoiceStateLocked(state, gen, token, 0)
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

// startRoomVoiceSSELocked MUST be called from runLoop (or before c.wg.Wait()) while holding c.mu.
func (c *Controller) startRoomVoiceSSELocked(roomKey, token string, gen uint64) {
	backend := c.roomVoice
	if backend == nil || c.roomSSECancel != nil || c.roomSessionUnavailable || roomKey == "" || token == "" {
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

		err := backend.SubscribeRoomVoiceEvents(sseCtx, roomKey, token, func(ev RoomVoiceState) {
			c.mu.Lock()
			if c.roomStateGen != gen || c.roomKey != roomKey || c.roomSessionToken != token {
				c.mu.Unlock()
				return
			}
			c.roomSSEConnected = true
			c.roomSSEFailCount = 0
			shouldLeave, notify, wake := c.applyServerRoomVoiceStateLocked(ev, gen, token, 0)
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

		var wake, notify bool
		c.mu.Lock()
		if c.roomStateGen == gen && c.roomKey == roomKey && c.roomSessionToken == token {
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
				case errors.Is(err, ErrRoomVoiceUnauthorized):
					c.roomSessionToken = ""
					c.roomSessionVersion = 0
					c.roomSessionAuthorizedHost = false
					c.roomSessionNextAttemptAt = time.Time{}
					wake = true
				default:
					c.roomSSEFailCount++
					c.roomSSERetryAt = time.Now().Add(sseRetryBackoff(c.roomSSEFailCount))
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

func (c *Controller) syncRoomVoiceStateAsync(roomKey, token string, enabled bool, intentGen, gen uint64) {
	c.mu.Lock()
	backend := c.roomVoice
	if backend == nil || c.roomVCSyncInFlight || c.roomSessionUnavailable || roomKey == "" || token == "" {
		c.mu.Unlock()
		return
	}
	c.roomVCSyncSeq++
	syncSeq := c.roomVCSyncSeq
	c.roomVCSyncInFlight = true
	c.lastRoomVCSyncAttemptAt = time.Now()
	c.mu.Unlock()

	go func() {
		state, err := backend.SetRoomVoiceState(roomKey, token, enabled)
		var shouldLeave, wake, notify bool
		var cancelSSE context.CancelFunc

		c.mu.Lock()
		if c.roomVCSyncSeq == syncSeq {
			c.roomVCSyncInFlight = false
		}
		if c.roomStateGen != gen || c.roomKey != roomKey || c.roomSessionToken != token {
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
			case errors.Is(err, ErrRoomVoiceUnauthorized):
				cancelSSE = c.roomSSECancel
				c.roomSSECancel = nil
				c.roomSSEConnected = false
				c.roomSessionToken = ""
				c.roomJoinNonce = ""
				c.roomSessionVersion = 0
				c.roomSessionAuthorizedHost = false
				c.roomSessionNextAttemptAt = time.Time{}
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
					c.lastLeaveErrLobbyID = 0
					shouldLeave = prevEnabled && (c.activeLobbyID != 0 || c.joiningSecret != "")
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
					c.lastLeaveErrLobbyID = 0
					shouldLeave = prevEnabled && !c.roomVCEnabled && (c.activeLobbyID != 0 || c.joiningSecret != "")
				} else {
					c.lastRoomVCSyncAttemptAt = time.Time{}
					wake = true
				}
				notify = true
			case errors.Is(err, ErrRoomVoiceForbidden):
				c.roomSessionAuthorizedHost = false
				if c.pendingHostVCIntent != nil && c.pendingHostVCGen == intentGen && !c.pendingHostVCRequestedAt.IsZero() && time.Since(c.pendingHostVCRequestedAt) >= roomVCHandoverTimeout {
					prevEnabled := c.roomVCEnabled
					c.roomVCEnabled = c.roomSessionServerEnabled
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					c.lastError = ErrRoomVoiceForbidden.Error()
					c.lastRoomVCSyncErr = true
					c.lastLeaveErrLobbyID = 0
					if prevEnabled && !c.roomVCEnabled {
						c.userOptedIn = false
						shouldLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
					}
					notify = true
				} else {
					c.roomSessionLastHeartbeatAt = time.Time{}
					wake = true
				}
			default:
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = true
				c.lastLeaveErrLobbyID = 0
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
		if c.pendingHostVCIntent != nil && c.pendingHostVCGen != intentGen {
			c.lastRoomVCSyncAttemptAt = time.Time{}
			wake = true
		}
		sLeave, sNotify, sWake := c.applyServerRoomVoiceStateLocked(state, gen, token, intentGen)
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
