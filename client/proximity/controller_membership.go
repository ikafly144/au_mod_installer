package proximity

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"
)

func (c *Controller) reconcileMembership(now time.Time, force bool) {
	c.mu.Lock()
	var timeoutOrphanID, timeoutLeaveGen uint64
	if c.joiningSecret != "" && !c.joiningStartedAt.IsZero() && now.Sub(c.joiningStartedAt) >= joiningTimeout {
		c.joinAttemptID++
		c.joiningSecret = ""
		c.joiningStartedAt = time.Time{}
		c.lastError = "lobby join timed out"
		c.lastRoomVCSyncErr = false
		c.lastLeaveErrLobbyID = 0
		if c.orphanLobbyID != 0 && c.orphanLobbyID != c.activeLobbyID {
			timeoutOrphanID = c.orphanLobbyID
			timeoutLeaveGen = c.sessionGen
		}
		c.orphanLobbyID = 0
	}
	roomKey, secret, lobbyMeta, memberMeta, isHost, hasReadyIDs := c.desiredRoomSessionLocked(now)
	localClientID, hostClientID := c.extractRoomSessionIDsLocked(now)
	prevRoomKey := c.roomKey
	disconnectedAt := c.disconnectedAt
	activeLobbyID := c.activeLobbyID
	currentSecret := c.currentSecret
	var switchedRoom bool
	var leftRoom bool
	var detachRoomKey, detachToken string
	var detachCancelSSE context.CancelFunc

	if roomKey == "" {
		if prevRoomKey != "" && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			detachRoomKey, detachToken, detachCancelSSE = c.resetPerRoomStateLocked("", false)
			leftRoom = true
		}
	} else if prevRoomKey != roomKey {
		detachRoomKey, detachToken, detachCancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
		if isHost && c.pendingHostEnable {
			c.pendingHostEnable = false
			if c.hostVCFlagAllowed && !c.legacyIPCBlockedLocked() {
				c.roomVCEnabled = true
				c.userOptedIn = true
				c.hostPromptState = RoomDecisionAccepted
				c.guestDecision = RoomDecisionAccepted
				if c.roomVoice != nil && !c.roomSessionUnavailable && c.hasRoomSessionIDsSourceLocked() {
					v := true
					c.pendingHostVCIntent = &v
					c.pendingHostVCGen++
					c.pendingHostVCRequestedAt = now
					c.lastRoomVCSyncAttemptAt = time.Time{}
				}
			}
		}
		switchedRoom = true
	} else {
		wasHost := c.wasHostInRoom
		if isHost {
			c.wasHostInRoom = true
			if !wasHost {
				c.roomSessionFeatureBlocked = false
				c.roomSessionNextAttemptAt = time.Time{}
				if c.roomVCEnabled {
					c.hostPromptState = RoomDecisionAccepted
				}
			}
			if c.pendingHostEnable {
				c.pendingHostEnable = false
				if c.hostVCFlagAllowed && !c.legacyIPCBlockedLocked() {
					c.roomVCEnabled = true
					c.userOptedIn = true
					c.hostPromptState = RoomDecisionAccepted
					c.guestDecision = RoomDecisionAccepted
					if c.roomVoice != nil && !c.roomSessionUnavailable && c.hasRoomSessionIDsSourceLocked() {
						v := true
						c.pendingHostVCIntent = &v
						c.pendingHostVCGen++
						c.pendingHostVCRequestedAt = now
						c.lastRoomVCSyncAttemptAt = time.Time{}
					}
				}
			}
		} else if hasReadyIDs {
			c.wasHostInRoom = false
		}
	}

	var rollbackLeave bool
	var rollbackNotify bool
	var needSessionJoin bool
	var joinNonce string
	var needSessionUpdate bool
	var needStateSync bool
	var stateSyncEnabled bool
	var stateSyncIntentGen uint64
	var reJoinDetachKey, reJoinDetachToken string
	var reJoinDetachCancel context.CancelFunc

	roomStateGen := c.roomStateGen
	hasRoomVoice := c.roomVoice != nil && !c.roomSessionUnavailable
	sessionToken := c.roomSessionToken

	if roomKey != "" && hasRoomVoice && !leftRoom {
		if c.pendingHostVCIntent != nil {
			if !isHost && hasReadyIDs {
				prevEnabled := c.roomVCEnabled
				c.roomVCEnabled = c.roomSessionServerEnabled
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if prevEnabled && !c.roomVCEnabled {
					c.userOptedIn = false
					rollbackLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
				}
				rollbackNotify = true
			} else if !c.pendingHostVCRequestedAt.IsZero() && now.Sub(c.pendingHostVCRequestedAt) >= roomVCHandoverTimeout {
				prevEnabled := c.roomVCEnabled
				c.roomVCEnabled = c.roomSessionServerEnabled
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if !c.roomSessionAuthorizedHost || c.lastError == "" {
					c.lastError = ErrRoomVoiceForbidden.Error()
				}
				c.lastRoomVCSyncErr = true
				c.lastLeaveErrLobbyID = 0
				if prevEnabled && !c.roomVCEnabled {
					c.userOptedIn = false
					rollbackLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
				}
				rollbackNotify = true
			}
		}

		if localClientID > 0 && hostClientID > 0 {
			if sessionToken == "" && isHost && c.roomVCEnabled && c.hostPromptState == RoomDecisionAccepted && c.pendingHostVCIntent == nil {
				v := true
				c.pendingHostVCIntent = &v
				c.pendingHostVCGen++
				c.pendingHostVCRequestedAt = now
				c.lastRoomVCSyncAttemptAt = time.Time{}
			}
			if sessionToken != "" && c.roomSessionClientID != localClientID {
				reJoinDetachKey, reJoinDetachToken, reJoinDetachCancel = c.detachRoomSessionLocked()
				sessionToken = ""
			}
			if sessionToken == "" {
				if c.roomSessionJoinInFlight && c.roomSessionJoiningClientID != localClientID {
					c.roomSessionJoinSeq++
					c.roomSessionJoinInFlight = false
					c.roomSessionJoiningClientID = 0
				}
				staleLeavePending := c.pendingStaleLeaves[staleRoomSessionKey{roomKey: roomKey, clientID: localClientID}] > 0
				allowSessionJoin := !c.roomSessionFeatureBlocked && (c.guestVCJoinFlagAllowed || (isHost && c.hostVCFlagAllowed))
				if allowSessionJoin && !c.roomSessionJoinInFlight && !staleLeavePending && (force || c.roomSessionNextAttemptAt.IsZero() || !now.Before(c.roomSessionNextAttemptAt)) {
					if c.roomJoinNonce == "" || c.roomJoinNonceClientID != localClientID {
						c.roomJoinNonce = generateRoomJoinNonce()
						c.roomJoinNonceClientID = localClientID
					}
					joinNonce = c.roomJoinNonce
					needSessionJoin = true
				}
			} else {
				if c.roomSSECancel == nil && (force || c.roomSSERetryAt.IsZero() || !now.Before(c.roomSSERetryAt)) {
					c.startRoomVoiceSSELocked(roomKey, sessionToken, roomStateGen)
				}
				if !c.roomSessionUpdateInFlight && (hostClientID != c.roomSessionHostClientID || c.roomSessionLastHeartbeatAt.IsZero() || now.Sub(c.roomSessionLastHeartbeatAt) >= roomSessionHeartbeatInterval) {
					needSessionUpdate = true
				}
				if c.pendingHostVCIntent != nil && isHost && c.roomSessionAuthorizedHost && !c.roomVCSyncInFlight {
					if force || c.lastRoomVCSyncAttemptAt.IsZero() || now.Sub(c.lastRoomVCSyncAttemptAt) >= roomVCSyncRetryInterval {
						needStateSync = true
						stateSyncEnabled = *c.pendingHostVCIntent
						stateSyncIntentGen = c.pendingHostVCGen
					}
				}
			}
		}
	}

	var autoEnabledNotify bool
	if roomKey != "" && hasReadyIDs {
		if !isHost {
			c.wasNonHostInRoom = true
		} else if c.hostVCFlagAllowed && !c.legacyIPCBlockedLocked() && !c.wasNonHostInRoom && !c.roomVCEnabled && c.hostPromptState == RoomDecisionUndecided && c.hostDefaultPrompted {
			if c.hostDefaultEnabled && c.lobby != nil && c.lobby.IsLoggedIn() {
				_, _, _, _ = c.applyHostRoomVoiceLocked(roomKey, secret, true, true, now)
				autoEnabledNotify = true
			} else {
				c.hostPromptState = RoomDecisionDeclined
			}
		}
	}

	roomVCEnabled := c.roomVCEnabled
	userOptedIn := c.userOptedIn
	manualDisc := c.manualDisconnected
	awaitingServerApproval := c.roomVoice != nil && !c.roomSessionUnavailable && hasReadyIDs && !c.roomSessionServerEnabled
	guestJoinAllowed := c.guestVCJoinFlagAllowed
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

	if timeoutOrphanID != 0 {
		c.leaveLobbyWithRetry(timeoutOrphanID, timeoutLeaveGen, 2)
	}
	c.finishDetachRoomSession(detachRoomKey, detachToken, detachCancelSSE)
	c.finishDetachRoomSession(reJoinDetachKey, reJoinDetachToken, reJoinDetachCancel)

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
	if rollbackLeave {
		c.leaveActiveLobbyAndCallIfRoomGen(roomStateGen)
		activeLobbyID = 0
	}
	if rollbackNotify {
		c.notifyUI(true)
	}
	if autoEnabledNotify {
		c.notifyUI(true)
		c.wakeRunLoop(true)
	}

	// Room disconnected for >= grace period (or no room active).
	if roomKey == "" {
		if activeLobbyID != 0 && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			c.leaveActiveLobbyAndCall()
		}
		return
	}

	// Server-backed room VC session signaling runs even when Discord is logged out so guests
	// still detect VC-enabled rooms and receive the prompt/login bar.
	if needSessionJoin {
		c.joinRoomVoiceSessionAsync(roomKey, localClientID, hostClientID, joinNonce, roomStateGen)
	} else {
		if needSessionUpdate {
			c.updateRoomVoiceSessionAsync(roomKey, sessionToken, localClientID, hostClientID, roomStateGen)
		}
		if needStateSync {
			c.syncRoomVoiceStateAsync(roomKey, sessionToken, stateSyncEnabled, stateSyncIntentGen, roomStateGen)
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
		if awaitingServerApproval {
			return
		}
		if !isHost && !guestJoinAllowed {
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
				var leaveID uint64
				if err == nil && lobbyID != 0 && c.activeLobbyID != lobbyID {
					if c.joiningSecret == "" || c.joiningSecret != secret {
						leaveID = lobbyID
					} else {
						if c.orphanLobbyID != 0 && c.orphanLobbyID != lobbyID {
							leaveID = c.orphanLobbyID
						}
						c.orphanLobbyID = lobbyID
					}
				}
				leaveGen := c.sessionGen
				c.mu.Unlock()
				if leaveID != 0 {
					c.leaveLobbyWithRetry(leaveID, leaveGen, 2)
				}
				return
			}
			if c.joiningSecret == secret {
				c.joiningSecret = ""
				c.joiningStartedAt = time.Time{}
			}
			if err != nil {
				var orphanID uint64
				if c.orphanLobbyID != 0 && c.orphanLobbyID != c.activeLobbyID {
					orphanID = c.orphanLobbyID
				}
				c.orphanLobbyID = 0
				leaveGen := c.sessionGen
				c.lastError = err.Error()
				c.lastRoomVCSyncErr = false
				c.lastLeaveErrLobbyID = 0
				if errors.Is(err, ErrRateLimited) {
					c.rateLimitUntil = time.Now().Add(rateLimitBackoff)
				}
				c.mu.Unlock()
				if orphanID != 0 {
					c.leaveLobbyWithRetry(orphanID, leaveGen, 2)
				}
				c.notifyUI(true)
				return
			}
			if c.sessionGen != joinGen || !c.roomVCEnabled || !c.userOptedIn || c.manualDisconnected {
				var orphanID uint64
				if c.orphanLobbyID != 0 && c.orphanLobbyID != c.activeLobbyID && c.orphanLobbyID != lobbyID {
					orphanID = c.orphanLobbyID
				}
				c.orphanLobbyID = 0
				shouldLeave := c.activeLobbyID != lobbyID && c.joiningSecret == ""
				leaveGen := c.sessionGen
				c.mu.Unlock()
				if shouldLeave {
					c.leaveLobbyWithRetry(lobbyID, leaveGen, 2)
				}
				if orphanID != 0 {
					c.leaveLobbyWithRetry(orphanID, leaveGen, 2)
				}
				c.notifyUI(true)
				return
			}
			var orphanID uint64
			if c.orphanLobbyID != 0 && c.orphanLobbyID != lobbyID {
				orphanID = c.orphanLobbyID
			}
			c.orphanLobbyID = 0
			leaveGen := c.sessionGen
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

			if orphanID != 0 {
				c.leaveLobbyWithRetry(orphanID, leaveGen, 2)
			}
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
			c.callEpoch++
			callEpoch := c.callEpoch
			c.activeCallEpoch = callEpoch
			c.mu.Unlock()
			if err := c.startVoiceCall(activeLobbyID, callEpoch); err != nil {
				c.mu.Lock()
				if c.activeCallEpoch == callEpoch {
					c.activeCallEpoch = 0
				}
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
				} else if c.activeCallEpoch == callEpoch {
					c.activeCallEpoch = 0
				}
				c.mu.Unlock()
				if !stillValid {
					_ = c.endVoiceCall(activeLobbyID, callEpoch)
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
		hasReadyIDs = s.LocalClientID > 0 && s.HostClientID > 0 && s.LocalPlayerID >= 0
		if isHost && lobbyReady {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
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
		hasReadyIDs = s.LocalClientID > 0 && s.HostClientID > 0 && s.LocalPlayerID >= 0
		if isHost && lobbyReady {
			if uid, ok := c.lobby.CurrentUserID(); ok {
				lobbyMeta = attachLobbyLauncherVersion(EncodeLobbyMetadata(c.defaultCfg, uid), c.launcherVersion)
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

func mergeHostMetaIntoMemberMeta(memberMeta, hostMeta map[string]string) map[string]string {
	if len(hostMeta) == 0 {
		return memberMeta
	}
	out := maps.Clone(memberMeta)
	if out == nil {
		out = make(map[string]string, 4)
	}
	for _, k := range []string{MetaKeyVersion, MetaKeyHostUID, MetaKeyRoomConfig, MetaKeyLauncherVersion} {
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

func (c *Controller) leaveActiveLobbyAndCallLocked() (lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen uint64) {
	lobbyID = c.activeLobbyID
	callLobbyID := c.callStartedLobbyID
	c.callEpoch++
	endCallEpoch = c.activeCallEpoch
	if endCallEpoch == 0 {
		endCallEpoch = c.callEpoch
	}
	c.activeCallEpoch = 0
	orphanLobbyID = c.orphanLobbyID
	c.orphanLobbyID = 0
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
	return lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen
}

func (c *Controller) finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen uint64) {
	c.mapper.ResetResolved()
	if c.voice != nil {
		_ = c.endVoiceCall(endCallLobbyID, endCallEpoch)
	}
	if c.lobby != nil {
		if lobbyID != 0 {
			c.leaveLobbyWithRetry(lobbyID, leaveGen, 2)
		}
		if orphanLobbyID != 0 && orphanLobbyID != lobbyID {
			c.leaveLobbyWithRetry(orphanLobbyID, leaveGen, 2)
		}
	}
}

func (c *Controller) leaveActiveLobbyAndCall() {
	c.mu.Lock()
	lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen)
}

func (c *Controller) leaveActiveLobbyAndCallIfRoomGen(expectedRoomGen uint64) {
	c.mu.Lock()
	if c.roomStateGen != expectedRoomGen {
		c.mu.Unlock()
		return
	}
	lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(lobbyID, endCallLobbyID, endCallEpoch, orphanLobbyID, leaveGen)
}
