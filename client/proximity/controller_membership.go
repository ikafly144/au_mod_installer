package proximity

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"
)

func (c *Controller) reconcileMembership(now time.Time, force bool) {
	c.mu.Lock()
	roomKey, _, isHost, hasReadyIDs := c.desiredRoomSessionLocked(now)
	localClientID, hostClientID := c.extractRoomSessionIDsLocked(now)
	gameState := c.extractGameStateLocked(now)
	prevRoomKey := c.roomKey
	disconnectedAt := c.disconnectedAt
	activeLobbyID := c.activeLobbyID
	var switchedRoom bool
	var leftRoom bool
	var detachRoomID string
	var detachCancelSSE context.CancelFunc

	if roomKey == "" {
		if prevRoomKey != "" && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			detachRoomID, detachCancelSSE = c.resetPerRoomStateLocked("", false)
			leftRoom = true
		}
	} else if prevRoomKey != roomKey {
		detachRoomID, detachCancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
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
	var needRoomCreate bool
	var createVoiceConfig map[string]string
	var needHeartbeat bool
	var needVoiceUpdate bool
	var voiceUpdateEnabled *bool
	var voiceUpdateConfig map[string]string
	var voiceUpdateIntentGen uint64
	var voiceUpdateHostCfgGen uint64

	roomStateGen := c.roomStateGen
	hasRoomVoice := c.roomVoice != nil && !c.roomSessionUnavailable
	roomID := c.roomID

	if roomKey != "" && hasRoomVoice && !leftRoom {
		if c.pendingHostVCIntent != nil {
			if !isHost && hasReadyIDs {
				prevEnabled := c.roomVCEnabled
				c.roomVCEnabled = c.roomSessionServerEnabled
				c.pendingHostVCIntent = nil
				c.pendingHostVCRequestedAt = time.Time{}
				if prevEnabled && !c.roomVCEnabled {
					c.userOptedIn = false
					rollbackLeave = c.activeLobbyID != 0
				}
				rollbackNotify = true
			} else {
				waitingForCreate := isHost && c.roomSessionAuthorizedHost && *c.pendingHostVCIntent && c.roomLobbyStatus == "creating"
				handoverStart := c.pendingHostVCRequestedAt
				if isHost && c.roomSessionAuthorizedHost && *c.pendingHostVCIntent && !c.roomVCSyncNextAttemptAt.IsZero() && c.roomVCSyncNextAttemptAt.After(handoverStart) {
					handoverStart = c.roomVCSyncNextAttemptAt
				}
				if !waitingForCreate && !handoverStart.IsZero() && now.Sub(handoverStart) >= roomVCHandoverTimeout {
					prevEnabled := c.roomVCEnabled
					c.roomVCEnabled = c.roomSessionServerEnabled
					c.pendingHostVCIntent = nil
					c.pendingHostVCRequestedAt = time.Time{}
					if !c.roomSessionAuthorizedHost || c.lastError == "" {
						c.lastError = ErrRoomVoiceForbidden.Error()
					}
					c.lastRoomVCSyncErr = true
					if prevEnabled && !c.roomVCEnabled {
						c.userOptedIn = false
						rollbackLeave = c.activeLobbyID != 0
					}
					rollbackNotify = true
				}
			}
		}

		if localClientID > 0 && hostClientID > 0 {
			if roomID == "" && isHost && c.roomVCEnabled && c.hostPromptState == RoomDecisionAccepted && c.pendingHostVCIntent == nil {
				v := true
				c.pendingHostVCIntent = &v
				c.pendingHostVCGen++
				c.pendingHostVCRequestedAt = now
				c.lastRoomVCSyncAttemptAt = time.Time{}
			}
			if roomID == "" {
				if c.roomSessionJoinInFlight && c.roomSessionJoiningClientID != localClientID {
					c.roomSessionJoinSeq++
					c.roomSessionJoinInFlight = false
					c.roomSessionJoiningClientID = 0
				}
				allowSessionJoin := !c.roomSessionFeatureBlocked && (c.guestVCJoinFlagAllowed || (isHost && c.hostVCFlagAllowed))
				if allowSessionJoin && !c.roomSessionJoinInFlight && (force || c.roomSessionNextAttemptAt.IsZero() || !now.Before(c.roomSessionNextAttemptAt)) {
					if isHost {
						createVoiceConfig = c.encodeHostVoiceConfigLocked()
					}
					needRoomCreate = true
				}
			} else {
				if c.roomSSECancel == nil && (force || c.roomSSERetryAt.IsZero() || !now.Before(c.roomSSERetryAt)) {
					c.startRoomEventsSSELocked(roomID, roomStateGen)
				}
				if !c.roomSessionUpdateInFlight && (localClientID != c.roomSessionClientID ||
					hostClientID != c.roomSessionHostClientID ||
					gameState != c.roomSessionGameState ||
					c.roomSessionLastHeartbeatAt.IsZero() ||
					now.Sub(c.roomSessionLastHeartbeatAt) >= roomSessionHeartbeatInterval) {
					needHeartbeat = true
				}
				if c.pendingHostVCIntent != nil && isHost && c.roomSessionAuthorizedHost && !c.roomVCSyncInFlight {
					wantEnable := *c.pendingHostVCIntent
					blockedByCreating := wantEnable && c.roomLobbyStatus == "creating"
					backoffElapsed := !wantEnable || c.roomVCSyncNextAttemptAt.IsZero() || !now.Before(c.roomVCSyncNextAttemptAt)
					if !blockedByCreating && backoffElapsed && (force || c.lastRoomVCSyncAttemptAt.IsZero() || now.Sub(c.lastRoomVCSyncAttemptAt) >= roomVCSyncRetryInterval) {
						v := wantEnable
						voiceUpdateEnabled = &v
						voiceUpdateIntentGen = c.pendingHostVCGen
						if v {
							voiceUpdateConfig = c.encodeHostVoiceConfigLocked()
						}
						needVoiceUpdate = true
					}
				} else if isHost && c.roomSessionAuthorizedHost && !c.roomVCSyncInFlight && !c.hostUpdateInFlight && c.pendingHostCfg != nil && !c.hostConfigDirtyAt.IsZero() && now.Sub(c.hostConfigDirtyAt) >= hostConfigDebounce {
					voiceUpdateConfig = c.encodeHostVoiceConfigLocked()
					voiceUpdateHostCfgGen = c.hostCfgGen
					needVoiceUpdate = true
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
				_, _, _ = c.applyHostRoomVoiceLocked(roomKey, true, true, now)
				autoEnabledNotify = true
			} else {
				c.hostPromptState = RoomDecisionDeclined
			}
		}
	}

	roomVCEnabled := c.roomVCEnabled
	userOptedIn := c.userOptedIn
	manualDisc := c.manualDisconnected
	serverLobbyID := c.roomDiscordLobbyID
	guestJoinAllowed := c.guestVCJoinFlagAllowed
	c.mu.Unlock()

	c.finishDetachRoomSession(detachRoomID, detachCancelSSE)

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

	if roomKey == "" {
		if activeLobbyID != 0 && !disconnectedAt.IsZero() && now.Sub(disconnectedAt) >= disconnectGraceDelay {
			c.leaveActiveLobbyAndCall()
		}
		return
	}

	// Server-authoritative v3 room signaling runs even before Discord SDK is ready so guests
	// detect VC-enabled rooms and receive the server-assigned Discord lobby ID promptly.
	if needRoomCreate {
		c.createOrJoinRoomAsync(roomKey, localClientID, hostClientID, createVoiceConfig, roomStateGen)
	} else {
		if needHeartbeat {
			c.heartbeatRoomAsync(roomID, localClientID, hostClientID, gameState, roomStateGen)
		}
		if needVoiceUpdate {
			c.updateRoomVoiceAsync(roomID, voiceUpdateEnabled, voiceUpdateConfig, voiceUpdateIntentGen, voiceUpdateHostCfgGen, roomStateGen)
		}
	}

	if c.lobby == nil {
		return
	}

	loggedIn := c.lobby.IsLoggedIn()
	clientReady := c.lobby.IsClientReady()

	if !roomVCEnabled || !userOptedIn || !loggedIn || manualDisc || serverLobbyID == 0 {
		if activeLobbyID != 0 {
			c.leaveActiveLobbyAndCall()
		}
		return
	}
	if !clientReady {
		return
	}

	// If server rotated the Bot-managed lobby ID, detach from the stale lobby first.
	if activeLobbyID != 0 && activeLobbyID != serverLobbyID {
		c.leaveActiveLobbyAndCall()
		activeLobbyID = 0
	}

	// Attach to the server-managed Discord Lobby once the SDK syncs its handle.
	if activeLobbyID == 0 {
		if !isHost && !guestJoinAllowed {
			return
		}
		if _, snapOK := c.lobby.GetProximityLobbySnapshot(serverLobbyID); !snapOK {
			var notifyErr bool
			localUID, hasLocalUID := c.lobby.CurrentUserID()
			c.mu.Lock()
			serverSelfUID := c.roomSelfDiscordUserID
			if hasLocalUID && localUID != 0 && serverSelfUID != 0 && localUID != serverSelfUID {
				mismatchMsg := fmt.Sprintf("Discord account mismatch (local=%d, server=%d); please re-link Discord in Settings", localUID, serverSelfUID)
				if c.lastError != mismatchMsg {
					c.lastError = mismatchMsg
					c.lastRoomVCSyncErr = false
					notifyErr = true
				}
			} else if c.lobbyWaitStartedAt.IsZero() {
				c.lobbyWaitStartedAt = now
			} else if now.Sub(c.lobbyWaitStartedAt) >= joiningTimeout {
				c.lastError = "waiting for Discord voice lobby timed out"
				c.lastRoomVCSyncErr = false
				c.roomSessionLastHeartbeatAt = time.Time{}
				c.lobbyWaitStartedAt = now
				notifyErr = true
			}
			c.mu.Unlock()
			if notifyErr {
				c.notifyUI(true)
			}
			return
		}

		c.mu.Lock()
		if c.roomStateGen != roomStateGen || !c.roomVCEnabled || !c.userOptedIn || c.manualDisconnected || c.roomDiscordLobbyID != serverLobbyID {
			c.mu.Unlock()
			return
		}
		c.activeLobbyID = serverLobbyID
		c.lobbyWaitStartedAt = time.Time{}
		c.callStartedLobbyID = 0
		c.callStartedAt = time.Time{}
		c.callFailCount = 0
		c.callRetryAt = time.Time{}
		c.missingSnapSince = time.Time{}
		c.lastError = ""
		c.lastRoomVCSyncErr = false
		c.mu.Unlock()

		c.lobby.SetActiveProximityLobby(serverLobbyID)
		activeLobbyID = serverLobbyID
		c.notifyUI(true)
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
}

func (c *Controller) desiredRoomSessionLocked(now time.Time) (roomKey string, memberMeta map[string]string, isHost bool, hasReadyIDs bool) {
	if c.hasFreshV2Locked(now) {
		if !c.lastSnapshot.Connected || strings.TrimSpace(c.lastSnapshot.LobbyCode) == "" {
			return "", nil, false, false
		}
		s := c.lastSnapshot
		roomKey = ComputeRoomVoiceKey(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		isHost = s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
		memberMeta = encodeLocalMemberMetaWithVersion(s, c.launcherVersion)
		hasReadyIDs = s.LocalClientID > 0 && s.HostClientID > 0 && s.LocalPlayerID >= 0
		return roomKey, memberMeta, isHost, hasReadyIDs
	}

	if c.lastSnapshot != nil && c.lastSnapshot.Connected && strings.TrimSpace(c.lastSnapshot.LobbyCode) != "" {
		s := c.lastSnapshot
		roomKey = ComputeRoomVoiceKey(s.MatchMakerIP, s.MatchMakerPort, s.ServerIP, s.ServerPort, s.LobbyCode)
		isHost = s.HostClientID > 0 && s.LocalClientID > 0 && s.HostClientID == s.LocalClientID
		memberMeta = encodeLocalMemberMetaWithVersion(s, c.launcherVersion)
		hasReadyIDs = s.LocalClientID > 0 && s.HostClientID > 0 && s.LocalPlayerID >= 0
		return roomKey, memberMeta, isHost, hasReadyIDs
	}

	if !c.v2SessionSeen && c.legacyRoom != nil && c.legacyRoom.Connected && strings.TrimSpace(c.legacyRoom.LobbyCode) != "" {
		r := c.legacyRoom
		roomKey = ComputeRoomVoiceKey(r.MatchMakerIP, r.MatchMakerPort, r.ServerIP, r.ServerPort, r.LobbyCode)
		isHost = r.IsHost
		hasReadyIDs = true
		if c.launcherVersion != "" {
			memberMeta = map[string]string{MemberMetaLauncherVersion: c.launcherVersion}
		}
		return roomKey, memberMeta, isHost, hasReadyIDs
	}
	return "", nil, false, false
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

func (c *Controller) leaveActiveLobbyAndCallLocked() (endCallLobbyID, endCallEpoch uint64) {
	lobbyID := c.activeLobbyID
	callLobbyID := c.callStartedLobbyID
	c.callEpoch++
	endCallEpoch = c.activeCallEpoch
	if endCallEpoch == 0 {
		endCallEpoch = c.callEpoch
	}
	c.activeCallEpoch = 0
	c.sessionGen++
	c.activeLobbyID = 0
	c.lobbyWaitStartedAt = time.Time{}
	c.callStartedLobbyID = 0
	c.callStartedAt = time.Time{}
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.missingSnapSince = time.Time{}
	c.cachedSnapshot = nil
	c.hostLauncherVersion = ""
	c.launcherVersionMismatch = false
	c.prevTargets = make(map[uint64]ParticipantAudioTarget)
	endCallLobbyID = callLobbyID
	if endCallLobbyID == 0 {
		endCallLobbyID = lobbyID
	}
	return endCallLobbyID, endCallEpoch
}

func (c *Controller) finishLeaveActiveLobbyAndCall(endCallLobbyID, endCallEpoch uint64) {
	c.mapper.ResetResolved()
	if c.voice != nil {
		_ = c.endVoiceCall(endCallLobbyID, endCallEpoch)
	}
	if c.lobby != nil {
		c.lobby.SetActiveProximityLobby(0)
	}
}

func (c *Controller) leaveActiveLobbyAndCall() {
	c.mu.Lock()
	endCallLobbyID, endCallEpoch := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(endCallLobbyID, endCallEpoch)
}

func (c *Controller) leaveActiveLobbyAndCallIfRoomGen(expectedRoomGen uint64) {
	c.mu.Lock()
	if c.roomStateGen != expectedRoomGen {
		c.mu.Unlock()
		return
	}
	endCallLobbyID, endCallEpoch := c.leaveActiveLobbyAndCallLocked()
	c.mu.Unlock()
	c.finishLeaveActiveLobbyAndCall(endCallLobbyID, endCallEpoch)
}
