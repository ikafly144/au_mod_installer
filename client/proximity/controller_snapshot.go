package proximity

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
)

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
	voiceCfg := maps.Clone(c.roomVoiceConfig)
	roomMembers := slices.Clone(c.roomMembers)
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

	mergedMembers := mergeRoomMembersIntoLobbyMembers(lobbySnap.Members, roomMembers)
	c.mapper.SyncMembers(mergedMembers)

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
	} else if parsedCfg, ok := decodeRoomConfigFromMap(voiceCfg); ok {
		activeCfg = parsedCfg
		hostVerified = true
		if mappedUID, found := c.mapper.DiscordUserByClientID(hostClientID); found {
			hostUID = mappedUID
		}
	} else if parsedCfg, resolvedUID, verified := DecodeHostConfigFromMember(mergedMembers, hostClientID, c.mapper); verified {
		activeCfg = parsedCfg
		hostUID = resolvedUID
		hostVerified = true
	}

	var hostLauncherVer string
	var launcherVerMismatch bool
	if isLocalHost {
		hostLauncherVer = localLauncherVer
	} else if hostVerified {
		rawHostVer := strings.TrimSpace(voiceCfg[MetaKeyLauncherVersion])
		if rawHostVer == "" {
			rawHostVer = extractHostLauncherVersion(lobbySnap, hostUID)
		}
		matched, normHost, _ := versioning.CheckLauncherVersionMatch(rawHostVer, localLauncherVer)
		hostLauncherVer = normHost
		launcherVerMismatch = !matched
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
	c.mu.Unlock()

	c.voice.ApplyTargets(targets)
}

func decodeRoomConfigFromMap(cfgMap map[string]string) (RoomConfig, bool) {
	rawCfg := strings.TrimSpace(cfgMap[MetaKeyRoomConfig])
	if rawCfg == "" {
		return DefaultRoomConfig(), false
	}
	var parsed RoomConfig
	if err := json.Unmarshal([]byte(rawCfg), &parsed); err != nil {
		return DefaultRoomConfig(), false
	}
	return parsed.Sanitize(), true
}

func mergeRoomMembersIntoLobbyMembers(lobbyMembers []LobbyMemberInfo, roomMembers []RoomVoiceMember) []LobbyMemberInfo {
	if len(roomMembers) == 0 {
		return lobbyMembers
	}
	byUID := make(map[uint64]int, len(lobbyMembers))
	out := make([]LobbyMemberInfo, len(lobbyMembers), len(lobbyMembers)+len(roomMembers))
	for i, m := range lobbyMembers {
		cp := m
		cp.Metadata = maps.Clone(m.Metadata)
		byUID[m.UserID] = i
		out[i] = cp
	}
	for _, rm := range roomMembers {
		if rm.DiscordUserID == 0 || rm.ClientID <= 0 {
			continue
		}
		if idx, ok := byUID[rm.DiscordUserID]; ok {
			if out[idx].Metadata == nil {
				out[idx].Metadata = make(map[string]string, 1)
			}
			out[idx].Metadata[MemberMetaClientID] = strconv.Itoa(rm.ClientID)
			continue
		}
		byUID[rm.DiscordUserID] = len(out)
		out = append(out, LobbyMemberInfo{
			UserID:   rm.DiscordUserID,
			Metadata: map[string]string{MemberMetaClientID: strconv.Itoa(rm.ClientID)},
		})
	}
	return out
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
	roomKey, _, _, hasReadyIDs := c.desiredRoomSessionLocked(now)
	sameRoom := roomKey != "" && c.roomKey == roomKey
	roomVCEnabled := sameRoom && c.roomVCEnabled
	userOptedIn := sameRoom && c.userOptedIn
	wasNonHostInRoom := sameRoom && c.wasNonHostInRoom
	hostDefaultPrompted := c.hostDefaultPrompted
	hostVCFlagAllowed := c.hostVCFlagAllowed
	guestVCJoinFlagAllowed := c.guestVCJoinFlagAllowed
	legacyIPCBlocked := c.legacyIPCBlockedLocked()
	hostPromptState := RoomDecisionUndecided
	if sameRoom {
		hostPromptState = c.hostPromptState
	}
	roomDetectedAt := c.roomDetectedAt
	lobbyID := c.activeLobbyID
	serverLobbyID := c.roomDiscordLobbyID
	lobbyStatus := c.roomLobbyStatus
	lobbyErrCode := c.roomLobbyErrorCode
	lobbyErrPermanent := c.roomLobbyErrorPermanent
	lobbyRetryAfter := c.roomLobbyRetryAfter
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
	roomCallEpochFloor := c.roomCallEpochFloor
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
		LobbyStatus:             lobbyStatus,
		LobbyErrorCode:          lobbyErrCode,
		LobbyErrorPermanent:     lobbyErrPermanent,
		LobbyRetryAfter:         lobbyRetryAfter,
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
				if diag.LastErrorEpoch != 0 {
					if diag.LastErrorEpoch > roomCallEpochFloor &&
						((lobbyID != 0 && diag.LastErrorLobbyID == lobbyID) || (roomVCEnabled && userOptedIn && !manualDisconnected)) {
						vs.LastError = diag.LastError
					}
				} else if lobbyID != 0 && diag.ActiveLobbyID == lobbyID {
					vs.LastError = diag.LastError
				}
			}
		}
	} else {
		vs.CallStatus = CallStatusDisconnected
	}
	vs.Joining = (roomVCEnabled && userOptedIn && vs.DiscordLoggedIn && !manualDisconnected) &&
		((lobbyID == 0 && serverLobbyID != 0) || (lobbyID != 0 && callStartedLobbyID == 0 && vs.CallStatus == CallStatusDisconnected)) &&
		!vs.RateLimited
	vs.ConnectedToVCRoom = vs.InGameRoom && roomVCEnabled && userOptedIn && vs.DiscordLoggedIn && !manualDisconnected
	vs.NeedsHostEnablePrompt = vs.InGameRoom && inGameHost && hostVCFlagAllowed && !legacyIPCBlocked && !wasNonHostInRoom && !roomVCEnabled && !hostDefaultPrompted && hostPromptState == RoomDecisionUndecided && hasReadyIDs && !roomDetectedAt.IsZero() && now.Sub(roomDetectedAt) >= roomPromptSettleDelay
	vs.NeedsGuestJoinPrompt = false
	vs.CanReconnectVC = vs.InGameRoom && roomVCEnabled && !legacyIPCBlocked && !vs.ConnectedToVCRoom && (inGameHost || guestVCJoinFlagAllowed)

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

	appendNonVCPlayer := func(up PlayerState) {
		if up.Disconnected {
			return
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

	var nonVCLinkedPlayers []PlayerState
	if lobbySnap != nil {
		for _, mem := range lobbySnap.Members {
			isSelf := localUID != 0 && mem.UserID == localUID
			if !isSelf && !voiceSet[mem.UserID] {
				// Bot-managed lobbies list all room members even before they join the voice call.
				// Keep unconnected members out of the VC-connected list; show in-game players as non-VC.
				if lp := linked[mem.UserID]; lp != nil {
					nonVCLinkedPlayers = append(nonVCLinkedPlayers, *lp)
				}
				continue
			}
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
		seenNonVC := make(map[int]bool, len(nonVCLinkedPlayers)+len(unlinked))
		for _, lp := range nonVCLinkedPlayers {
			if lp.ClientID > 0 {
				if seenNonVC[lp.ClientID] {
					continue
				}
				seenNonVC[lp.ClientID] = true
			}
			appendNonVCPlayer(lp)
		}
		for _, up := range unlinked {
			if up.ClientID > 0 && seenNonVC[up.ClientID] {
				continue
			}
			appendNonVCPlayer(up)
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
	roomID := c.roomID
	roomKey := c.roomKey
	serverLobbyID := c.roomDiscordLobbyID
	serverLobbyStatus := c.roomLobbyStatus
	serverLobbyErrCode := c.roomLobbyErrorCode
	serverLobbyErrPerm := c.roomLobbyErrorPermanent
	serverLobbyRetryAfter := c.roomLobbyRetryAfter
	selfVoiceStatus := c.roomSelfVoiceStatus
	roomVCEnabled := c.roomVCEnabled
	roomSessionActive := c.roomID != ""
	roomSSEConnected := c.roomSSEConnected
	roomEffectiveHostID := c.roomSessionEffectiveHost
	roomAuthorizedHost := c.roomSessionAuthorizedHost
	roomVersion := c.roomSessionVersion
	userOptedIn := c.userOptedIn
	stereoEnabled := c.stereoEnabled
	ipcConnected := c.ipcConnected
	v2Seen := c.v2SessionSeen
	snap := c.lastSnapshot
	snapAt := c.lastSnapshotAt
	legacy := c.legacyRoom
	lobbyID := c.activeLobbyID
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
		GeneratedAt:               now,
		RoomID:                    roomID,
		RoomKey:                   roomKey,
		ServerDiscordLobbyID:      serverLobbyID,
		ServerLobbyStatus:         serverLobbyStatus,
		ServerLobbyErrorCode:      serverLobbyErrCode,
		ServerLobbyErrorPermanent: serverLobbyErrPerm,
		ServerLobbyRetryAfter:     serverLobbyRetryAfter,
		SelfVoiceStatus:           selfVoiceStatus,
		RoomVCEnabled:             roomVCEnabled,
		RoomVoiceSessionActive:    roomSessionActive,
		RoomVoiceSSEConnected:     roomSSEConnected,
		RoomVoiceEffectiveHostID:  roomEffectiveHostID,
		RoomVoiceAuthorizedHost:   roomAuthorizedHost,
		RoomVoiceVersion:          roomVersion,
		UserOptedIn:               userOptedIn,
		StereoEnabled:             stereoEnabled,
		ActiveLobbyID:             lobbyID,
		HostVerified:              hostVerified,
		IsHost:                    isHost,
		RateLimited:               !rateLimitUntil.IsZero() && now.Before(rateLimitUntil),
		RateLimitUntil:            rateLimitUntil,
		LastError:                 lastErr,
		NoAudioInput:              noAudioInput,
		IPCConnected:              ipcConnected,
		IPCStale:                  ipcConnected && snap != nil && now.Sub(snapAt) > ipcStaleThreshold,
		Phase:                     PhaseMenu,
		MapID:                     -1,
		LocalPlayerID:             -1,
		Voice: VoiceDiagnostics{
			PTTActive: pttActive,
		},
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
			RawMetadata:   maps.Clone(rawMeta),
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
		ds.LobbyMetadata = maps.Clone(lobbySnap.Metadata)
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
