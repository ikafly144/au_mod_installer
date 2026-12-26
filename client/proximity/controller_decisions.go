package proximity

import (
	"context"
	"strings"
	"time"
)

// SetHostVCFlagAllowed controls whether this account is allowed by server feature flags
// to enable proximity VC as host. Disabling suppresses host VC prompts, auto-enable, and pending reservations.
// Re-applying allowed=true after a successful flag refresh also clears a prior roomSessionFeatureBlocked state.
func (c *Controller) SetHostVCFlagAllowed(allowed bool) {
	c.mu.Lock()
	changed := c.hostVCFlagAllowed != allowed
	clearBlock := allowed && c.roomSessionFeatureBlocked
	becameAllowed := !c.hostVCFlagAllowed && allowed
	c.hostVCFlagAllowed = allowed
	if !allowed && c.pendingHostEnable {
		c.pendingHostEnable = false
		changed = true
	}
	if becameAllowed || clearBlock {
		c.roomSessionFeatureBlocked = false
		c.roomSessionNextAttemptAt = time.Time{}
	}
	c.mu.Unlock()
	if becameAllowed || clearBlock {
		c.wakeRunLoop(true)
	}
	if changed {
		c.notifyUI(true)
	}
}

// SetGuestVCJoinFlagAllowed controls whether non-host guests are allowed by the global server flag
// to start new VC lobby/call joins. Existing active calls are unaffected.
// Re-applying allowed=true after a successful flag refresh also clears a prior roomSessionFeatureBlocked state.
func (c *Controller) SetGuestVCJoinFlagAllowed(allowed bool) {
	c.mu.Lock()
	changed := c.guestVCJoinFlagAllowed != allowed
	clearBlock := allowed && c.roomSessionFeatureBlocked
	if !changed && !clearBlock {
		c.mu.Unlock()
		return
	}
	becameAllowed := !c.guestVCJoinFlagAllowed && allowed
	c.guestVCJoinFlagAllowed = allowed
	if becameAllowed || clearBlock {
		c.roomSessionFeatureBlocked = false
		c.roomSessionNextAttemptAt = time.Time{}
	}
	c.mu.Unlock()
	if becameAllowed || clearBlock {
		c.wakeRunLoop(true)
	}
	if changed {
		c.notifyUI(true)
	}
}

// SetHostDefaultConfig sets the persisted host default proximity VC preference and whether
// the first-time host confirmation dialog has already been answered.
func (c *Controller) SetHostDefaultConfig(defaultEnabled, prompted bool) {
	c.mu.Lock()
	c.hostDefaultEnabled = defaultEnabled
	c.hostDefaultPrompted = prompted
	c.mu.Unlock()
	c.notifyUI(true)
}

// SetPresetGuestVoiceDecision stores a guest's proximity VC choice made during a join action
// (invite link, Discord invite acceptance, or friend join request) for roomKey.
func (c *Controller) SetPresetGuestVoiceDecision(roomKey string, decision RoomDecision) {
	roomKey = strings.TrimSpace(roomKey)
	if roomKey == "" || decision == RoomDecisionUndecided {
		return
	}
	now := time.Now()
	var shouldLeave, shouldWake bool
	c.mu.Lock()
	if c.presetGuestDecisions == nil {
		c.presetGuestDecisions = make(map[string]presetGuestDecision)
	}
	for k, v := range c.presetGuestDecisions {
		if now.Sub(v.setAt) > presetGuestDecisionTTL {
			delete(c.presetGuestDecisions, k)
		}
	}
	for len(c.presetGuestDecisions) >= maxPresetGuestDecisions {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range c.presetGuestDecisions {
			if oldestKey == "" || v.setAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = v.setAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.presetGuestDecisions, oldestKey)
	}
	if c.roomKey == roomKey && !c.isLocalHostLocked(now) {
		secret := c.currentSecret
		switch decision {
		case RoomDecisionAccepted:
			c.applyAcceptRoomVoiceLocked(secret)
			shouldWake = true
		case RoomDecisionDeclined:
			c.guestDecision = RoomDecisionDeclined
			c.userOptedIn = false
			c.manualDisconnected = true
			c.manualDisconnectedSecret = secret
			c.manualJoinSecret = ""
			c.manualJoinPending = false
			c.roomCallEpochFloor = c.callEpoch
			c.lastError = ""
			c.lastRoomVCSyncErr = false
			c.lastLeaveErrLobbyID = 0
			c.callRetryAt = time.Time{}
			c.callFailCount = 0
			shouldLeave = c.activeLobbyID != 0 || c.joiningSecret != ""
		}
		c.mu.Unlock()
		if shouldLeave {
			c.leaveActiveLobbyAndCall()
		}
		if shouldWake {
			c.wakeRunLoop(true)
		}
		c.notifyUI(true)
		return
	}
	c.presetGuestDecisions[roomKey] = presetGuestDecision{
		decision: decision,
		setAt:    now,
	}
	c.mu.Unlock()
}

// SetHostRoomVoiceEnabled enables or disables proximity VC for the current room as host.
// If not currently in a room, enabling is remembered as pendingHostEnable for the next room hosted.
func (c *Controller) SetHostRoomVoiceEnabled(enabled bool) {
	now := time.Now()
	c.mu.Lock()
	if enabled && !c.hostVCFlagAllowed {
		c.mu.Unlock()
		return
	}
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey == "" {
		c.pendingHostEnable = enabled
		c.mu.Unlock()
		c.notifyUI(true)
		return
	}
	if enabled && c.legacyIPCBlockedLocked() {
		c.mu.Unlock()
		return
	}
	shouldLeave, oldRoomKey, oldToken, cancelSSE := c.applyHostRoomVoiceLocked(roomKey, secret, isHost, enabled, now)
	c.mu.Unlock()

	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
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
	if enabled && (!c.hostVCFlagAllowed || c.legacyIPCBlockedLocked()) {
		c.mu.Unlock()
		return false
	}
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != expectedRoomKey || !isHost {
		c.mu.Unlock()
		return false
	}
	shouldLeave, oldRoomKey, oldToken, cancelSSE := c.applyHostRoomVoiceLocked(roomKey, secret, isHost, enabled, now)
	c.mu.Unlock()

	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
	if shouldLeave {
		c.leaveActiveLobbyAndCall()
	}
	c.wakeRunLoop(true)
	c.notifyUI(true)
	return true
}

func (c *Controller) applyHostRoomVoiceLocked(roomKey, secret string, isHost, enabled bool, now time.Time) (shouldLeave bool, oldRoomKey, oldToken string, cancelSSE context.CancelFunc) {
	if c.roomKey != roomKey {
		oldRoomKey, oldToken, cancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.pendingHostEnable = false
	if c.roomVoice != nil && !c.roomSessionUnavailable && c.hasRoomSessionIDsSourceLocked() {
		v := enabled
		c.pendingHostVCIntent = &v
		c.pendingHostVCGen++
		c.pendingHostVCRequestedAt = now
		c.lastRoomVCSyncAttemptAt = time.Time{}
	}
	if enabled {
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
		return false, oldRoomKey, oldToken, cancelSSE
	}
	c.roomVCEnabled = false
	c.userOptedIn = false
	c.hostPromptState = RoomDecisionDeclined
	c.roomCallEpochFloor = c.callEpoch
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	return true, oldRoomKey, oldToken, cancelSSE
}

// DismissHostEnablePrompt dismisses the host room-creation VC prompt without enabling VC.
func (c *Controller) DismissHostEnablePrompt() {
	now := time.Now()
	c.mu.Lock()
	roomKey, _, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	var oldRoomKey, oldToken string
	var cancelSSE context.CancelFunc
	if roomKey != "" && c.roomKey != roomKey {
		oldRoomKey, oldToken, cancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.hostPromptState = RoomDecisionDeclined
	c.mu.Unlock()
	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
	c.notifyUI(true)
}

// AcceptRoomVoice opts into the current VC-enabled room and joins the Discord lobby/call.
func (c *Controller) AcceptRoomVoice() {
	now := time.Now()
	c.mu.Lock()
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if !isHost && !c.guestVCJoinFlagAllowed {
		c.mu.Unlock()
		return
	}
	if roomKey != "" && c.legacyIPCBlockedLocked() {
		c.mu.Unlock()
		return
	}
	var oldRoomKey, oldToken string
	var cancelSSE context.CancelFunc
	if roomKey != "" && c.roomKey != roomKey {
		oldRoomKey, oldToken, cancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
	}
	c.applyAcceptRoomVoiceLocked(secret)
	c.mu.Unlock()
	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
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
	roomKey, secret, _, _, isHost, _ := c.desiredRoomSessionLocked(now)
	if roomKey != expectedRoomKey || c.roomKey != roomKey || !c.roomVCEnabled {
		c.mu.Unlock()
		return false
	}
	if !isHost && !c.guestVCJoinFlagAllowed {
		c.mu.Unlock()
		return false
	}
	if c.legacyIPCBlockedLocked() {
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
	var oldRoomKey, oldToken string
	var cancelSSE context.CancelFunc
	if roomKey != "" && c.roomKey != roomKey {
		oldRoomKey, oldToken, cancelSSE = c.resetPerRoomStateLocked(roomKey, isHost)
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
	c.roomCallEpochFloor = c.callEpoch
	c.lastError = ""
	c.lastRoomVCSyncErr = false
	c.lastLeaveErrLobbyID = 0
	c.callRetryAt = time.Time{}
	c.callFailCount = 0
	c.mu.Unlock()

	c.finishDetachRoomSession(oldRoomKey, oldToken, cancelSSE)
	c.leaveActiveLobbyAndCall()
	c.notifyUI(true)
}
