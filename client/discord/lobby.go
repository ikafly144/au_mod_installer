package discord

import (
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

const (
	leaveLobbyWaitTimeout     = 2 * time.Second
	orphanLeaveRetryBaseDelay = 2 * time.Second
	orphanLeaveMaxRetries     = 3
)

var _ proximity.LobbyBackend = (*DiscordService)(nil)

func (s *DiscordService) CurrentUserID() (uint64, bool) {
	s.signInMu.Lock()
	loggedIn := s.loggedIn
	ready := s.clientReady
	cached := s.cachedUserID
	gen := s.authGen
	s.signInMu.Unlock()
	if !loggedIn {
		return 0, false
	}
	if cached != 0 {
		return cached, true
	}
	if !ready || s.client == nil {
		return 0, false
	}
	user, ok := s.client.GetCurrentUserV2()
	if !ok {
		return 0, false
	}
	id := user.Id()
	user.Drop()
	if id != 0 {
		s.signInMu.Lock()
		if s.authGen != gen || !s.loggedIn {
			s.signInMu.Unlock()
			return 0, false
		}
		s.cachedUserID = id
		s.signInMu.Unlock()
	}
	return id, id != 0
}

func (s *DiscordService) CreateOrJoinProximityLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
	if !s.IsSessionActive() || !s.IsClientReady() {
		if cb != nil {
			cb(0, proximity.ErrNotLoggedIn)
		}
		return
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		if cb != nil {
			cb(0, fmt.Errorf("lobby secret cannot be empty"))
		}
		return
	}

	doJoin := func() {
		s.lobbyOpMu.Lock()
		defer s.lobbyOpMu.Unlock()
		s.signInMu.Lock()
		joinAuthGen := s.authGen
		stillLoggedIn := s.loggedIn && s.clientReady
		s.signInMu.Unlock()
		if !stillLoggedIn {
			if cb != nil {
				cb(0, proximity.ErrNotLoggedIn)
			}
			return
		}
		s.lobbyMu.Lock()
		if s.joiningSecrets == nil {
			s.joiningSecrets = make(map[joiningSecretKey]int)
		}
		s.joiningSecrets[joiningSecretKey{authGen: joinAuthGen, secret: secret}]++
		s.lobbyMu.Unlock()

		s.createOrJoinSDKOrInjectedLobby(secret, lobbyMeta, memberMeta, func(lobbyID uint64, err error) {
			type resumeEntry struct {
				lobbyID     uint64
				secret      string
				retriesLeft int
			}
			s.signInMu.Lock()
			sameAuth := s.authGen == joinAuthGen
			s.signInMu.Unlock()
			if !sameAuth {
				var toResume []resumeEntry
				s.lobbyMu.Lock()
				s.decrementJoiningSecretLocked(joinAuthGen, secret)
				if !s.hasJoiningSecretLocked(secret) {
					for id, entry := range s.pendingCleanupLobbies {
						if entry.secret == secret && s.activeLobbyID != id {
							toResume = append(toResume, resumeEntry{
								lobbyID:     id,
								secret:      entry.secret,
								retriesLeft: entry.retriesLeft,
							})
						}
					}
				}
				s.lobbyMu.Unlock()
				for _, entry := range toResume {
					go s.leaveOrphanLobbyWithRetry(entry.lobbyID, entry.secret, entry.retriesLeft)
				}
				if err == nil && lobbyID != 0 && s.IsSessionActive() {
					go s.leaveOrphanLobbyWithRetry(lobbyID, secret, orphanLeaveMaxRetries)
				}
				if err != nil {
					if cb != nil {
						cb(0, err)
					}
					return
				}
				if cb != nil {
					cb(0, proximity.ErrNotLoggedIn)
				}
				return
			}
			if err != nil {
				slog.Warn("Failed to create/join proximity Discord lobby", "error", err)
				var toResume []resumeEntry
				s.lobbyMu.Lock()
				s.decrementJoiningSecretLocked(joinAuthGen, secret)
				if !s.hasJoiningSecretLocked(secret) {
					for id, entry := range s.pendingCleanupLobbies {
						if entry.secret == secret && s.activeLobbyID != id {
							toResume = append(toResume, resumeEntry{
								lobbyID:     id,
								secret:      entry.secret,
								retriesLeft: entry.retriesLeft,
							})
						}
					}
				}
				s.lobbyMu.Unlock()
				for _, entry := range toResume {
					go s.leaveOrphanLobbyWithRetry(entry.lobbyID, entry.secret, entry.retriesLeft)
				}
				if cb != nil {
					cb(0, err)
				}
				return
			}
			s.lobbyMu.Lock()
			s.decrementJoiningSecretLocked(joinAuthGen, secret)
			s.lobbyGen++
			delete(s.pendingCleanupLobbies, lobbyID)
			for id, entry := range s.pendingCleanupLobbies {
				if entry.secret == secret {
					delete(s.pendingCleanupLobbies, id)
				}
			}
			s.activeLobbyID = lobbyID
			s.activeLobbySecret = secret
			s.lobbyMu.Unlock()

			slog.Info("Joined proximity Discord lobby", "lobbyID", lobbyID)
			if cb != nil {
				cb(lobbyID, nil)
			}
		})
	}

	s.lobbyMu.RLock()
	prevLeave := s.leavingLobbyDone
	s.lobbyMu.RUnlock()
	if prevLeave != nil {
		lobbyMeta = maps.Clone(lobbyMeta)
		memberMeta = maps.Clone(memberMeta)
		go func() {
			select {
			case <-prevLeave:
			case <-time.After(leaveLobbyWaitTimeout):
				slog.Warn("Timed out waiting for LeaveLobby before CreateOrJoinLobby")
			}
			doJoin()
		}()
		return
	}
	doJoin()
}

func (s *DiscordService) UpdateProximityLobbyMetadata(lobbyID uint64, secret string, lobbyMeta, memberMeta map[string]string, cb func(err error)) {
	if !s.IsSessionActive() {
		if cb != nil {
			cb(proximity.ErrNotLoggedIn)
		}
		return
	}
	s.lobbyMu.RLock()
	activeID := s.activeLobbyID
	if secret == "" {
		secret = s.activeLobbySecret
	}
	s.lobbyMu.RUnlock()
	if lobbyID != 0 && activeID != lobbyID {
		if cb != nil {
			cb(ErrNotConnectedToLobby)
		}
		return
	}
	if secret == "" {
		if cb != nil {
			cb(ErrNotConnectedToLobby)
		}
		return
	}

	lobbyProps, cleanupLobby := discord.PropertiesFromMap(lobbyMeta)
	defer cleanupLobby()
	memberProps, cleanupMember := discord.PropertiesFromMap(memberMeta)
	defer cleanupMember()

	s.client.CreateOrJoinLobbyWithMetadata(secret, lobbyProps, memberProps, func(result *discord.ClientResult, returnedLobbyID uint64) {
		if result == nil || !result.Successful() {
			err := clientResultError("update lobby metadata", result)
			slog.Warn("Failed to update proximity lobby metadata", "lobbyID", lobbyID, "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		if returnedLobbyID != 0 {
			s.lobbyMu.RLock()
			stillActive := s.activeLobbyID == returnedLobbyID
			s.lobbyMu.RUnlock()
			if !stillActive {
				slog.Warn("Metadata update raced with LeaveLobby; leaving re-joined lobby", "lobbyID", returnedLobbyID)
				s.leaveOrphanLobbyWithRetry(returnedLobbyID, secret, orphanLeaveMaxRetries)
				if cb != nil {
					cb(ErrNotConnectedToLobby)
				}
				return
			}
		}
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) createOrJoinSDKOrInjectedLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
	if s.createOrJoinLobbyFn != nil {
		s.createOrJoinLobbyFn(secret, lobbyMeta, memberMeta, cb)
		return
	}
	if s.client == nil {
		if cb != nil {
			cb(0, ErrNotConnectedToLobby)
		}
		return
	}
	lobbyProps, cleanupLobby := discord.PropertiesFromMap(lobbyMeta)
	defer cleanupLobby()
	memberProps, cleanupMember := discord.PropertiesFromMap(memberMeta)
	defer cleanupMember()

	s.client.CreateOrJoinLobbyWithMetadata(secret, lobbyProps, memberProps, func(result *discord.ClientResult, lobbyID uint64) {
		if result == nil || !result.Successful() {
			if cb != nil {
				cb(0, clientResultError("create/join lobby", result))
			}
			return
		}
		if cb != nil {
			cb(lobbyID, nil)
		}
	})
}

func (s *DiscordService) leaveSDKOrInjectedLobby(lobbyID uint64, cb func(err error)) {
	if s.leaveLobbyFn != nil {
		s.leaveLobbyFn(lobbyID, cb)
		return
	}
	if s.client == nil {
		if cb != nil {
			cb(ErrNotConnectedToLobby)
		}
		return
	}
	s.client.LeaveLobby(lobbyID, func(leaveRes *discord.ClientResult) {
		if leaveRes == nil || !leaveRes.Successful() {
			if cb != nil {
				cb(clientResultError("leave lobby", leaveRes))
			}
			return
		}
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) orphanRetryDelay() time.Duration {
	if s.orphanLeaveRetryDelay > 0 {
		return s.orphanLeaveRetryDelay
	}
	return orphanLeaveRetryBaseDelay
}

func (s *DiscordService) hasJoiningSecretLocked(secret string) bool {
	if secret == "" {
		return false
	}
	for k, n := range s.joiningSecrets {
		if k.secret == secret && n > 0 {
			return true
		}
	}
	return false
}

func (s *DiscordService) decrementJoiningSecretLocked(authGen uint64, secret string) {
	key := joiningSecretKey{authGen: authGen, secret: secret}
	if n := s.joiningSecrets[key]; n <= 1 {
		delete(s.joiningSecrets, key)
	} else {
		s.joiningSecrets[key] = n - 1
	}
}

func (s *DiscordService) leaveOrphanLobbyWithRetry(lobbyID uint64, secret string, retriesLeft int) {
	if lobbyID == 0 || !s.IsSessionActive() {
		return
	}
	s.lobbyMu.Lock()
	if s.activeLobbyID == lobbyID {
		s.lobbyMu.Unlock()
		return
	}
	s.lobbyGen++
	cleanupGen := s.lobbyGen
	if s.pendingCleanupLobbies == nil {
		s.pendingCleanupLobbies = make(map[uint64]pendingOrphanLobbyCleanup)
	}
	s.pendingCleanupLobbies[lobbyID] = pendingOrphanLobbyCleanup{
		gen:         cleanupGen,
		secret:      secret,
		retriesLeft: retriesLeft,
	}
	if s.hasJoiningSecretLocked(secret) {
		s.lobbyMu.Unlock()
		return
	}
	s.lobbyMu.Unlock()

	var attempt func(remaining int, backoff time.Duration)
	attempt = func(remaining int, backoff time.Duration) {
		s.lobbyOpMu.Lock()
		defer s.lobbyOpMu.Unlock()
		s.lobbyMu.Lock()
		cur, ok := s.pendingCleanupLobbies[lobbyID]
		owned := ok && cur.gen == cleanupGen && s.activeLobbyID != lobbyID
		if owned && s.hasJoiningSecretLocked(cur.secret) {
			cur.retriesLeft = remaining
			s.pendingCleanupLobbies[lobbyID] = cur
			s.lobbyMu.Unlock()
			return
		}
		s.lobbyMu.Unlock()
		if !owned || !s.IsSessionActive() {
			return
		}
		s.leaveSDKOrInjectedLobby(lobbyID, func(err error) {
			if err == nil {
				s.lobbyMu.Lock()
				if cur, ok := s.pendingCleanupLobbies[lobbyID]; ok && cur.gen == cleanupGen {
					delete(s.pendingCleanupLobbies, lobbyID)
				}
				s.lobbyMu.Unlock()
				slog.Info("Left re-joined lobby after metadata update race", "lobbyID", lobbyID)
				return
			}
			slog.Warn("Failed to leave re-joined lobby after metadata update race", "lobbyID", lobbyID, "retriesLeft", remaining, "error", err)
			if remaining <= 0 {
				s.lobbyMu.Lock()
				if cur, ok := s.pendingCleanupLobbies[lobbyID]; ok && cur.gen == cleanupGen {
					delete(s.pendingCleanupLobbies, lobbyID)
				}
				s.lobbyMu.Unlock()
				return
			}
			s.lobbyMu.Lock()
			if cur, ok := s.pendingCleanupLobbies[lobbyID]; ok && cur.gen == cleanupGen {
				cur.retriesLeft = remaining - 1
				s.pendingCleanupLobbies[lobbyID] = cur
			}
			s.lobbyMu.Unlock()
			time.AfterFunc(backoff, func() {
				attempt(remaining-1, backoff*2)
			})
		})
	}
	attempt(retriesLeft, s.orphanRetryDelay())
}

func (s *DiscordService) LeaveProximityLobby(lobbyID uint64, cb func(err error)) {
	s.lobbyOpMu.Lock()
	s.lobbyMu.Lock()
	if lobbyID == 0 {
		lobbyID = s.activeLobbyID
	}
	if s.activeLobbyID == lobbyID {
		s.activeLobbyID = 0
		s.activeLobbySecret = ""
	}
	if lobbyID == 0 {
		s.lobbyMu.Unlock()
		s.lobbyOpMu.Unlock()
		if cb != nil {
			cb(nil)
		}
		return
	}
	done := make(chan struct{})
	s.leavingLobbyDone = done
	s.lobbyMu.Unlock()

	s.client.LeaveLobby(lobbyID, func(result *discord.ClientResult) {
		defer close(done)
		if result == nil || !result.Successful() {
			err := clientResultError("leave lobby", result)
			slog.Warn("Failed to leave proximity Discord lobby", "lobbyID", lobbyID, "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		slog.Info("Left proximity Discord lobby", "lobbyID", lobbyID)
		if cb != nil {
			cb(nil)
		}
	})
	s.lobbyOpMu.Unlock()
}

func (s *DiscordService) ActiveLobbyIDs() []uint64 {
	if s.client == nil {
		return nil
	}
	return s.client.GetLobbyIds()
}

func lobbyMemberInfoFromHandle(m *discord.LobbyMemberHandle) proximity.LobbyMemberInfo {
	mID := m.Id()
	mConnected := m.Connected()
	mMeta := m.Metadata().ToMapAndFree()
	var displayName, avatarURL string
	if user, ok := m.User(); ok {
		displayName, avatarURL = userDisplayInfo(&user)
		user.Drop()
	}
	if displayName == "" {
		displayName = fmt.Sprintf("User %d", mID)
	}
	return proximity.LobbyMemberInfo{
		UserID:      mID,
		DisplayName: displayName,
		AvatarURL:   avatarURL,
		Connected:   mConnected,
		Metadata:    mMeta,
	}
}

func userDisplayInfo(user *discord.UserHandle) (displayName, avatarURL string) {
	if user == nil {
		return "", ""
	}
	if dName := strings.TrimSpace(user.DisplayName()); dName != "" {
		displayName = dName
	} else if gName, ok := user.GlobalName(); ok && strings.TrimSpace(gName) != "" {
		displayName = strings.TrimSpace(gName)
	} else {
		displayName = user.Username()
	}
	avatarURL = user.AvatarUrl(discord.UserHandleAvatarTypeGif, discord.UserHandleAvatarTypePng)
	return displayName, avatarURL
}

func (s *DiscordService) GetProximityLobbySnapshot(lobbyID uint64) (*proximity.LobbyStateSnapshot, bool) {
	if s.client == nil || lobbyID == 0 {
		return nil, false
	}
	handle, ok := s.client.GetLobbyHandle(lobbyID)
	if !ok {
		return nil, false
	}
	defer handle.Drop()

	s.lobbyMu.RLock()
	secret := s.activeLobbySecret
	s.lobbyMu.RUnlock()

	meta := handle.Metadata().ToMapAndFree()

	var callInfoParticipants []uint64
	voiceStates := make(map[uint64]proximity.VoiceParticipantState)
	if callInfo, ok := handle.GetCallInfoHandle(); ok {
		callInfoParticipants = callInfo.GetParticipants()
		for _, pid := range callInfoParticipants {
			if vs, ok := callInfo.GetVoiceStateHandle(pid); ok {
				voiceStates[pid] = proximity.VoiceParticipantState{
					SelfMute: vs.SelfMute(),
					SelfDeaf: vs.SelfDeaf(),
				}
				vs.Drop()
			}
		}
		callInfo.Drop()
	}

	seen := make(map[uint64]bool, len(callInfoParticipants))
	voiceParticipants := make([]uint64, 0, len(callInfoParticipants))
	for _, pid := range callInfoParticipants {
		if !seen[pid] {
			seen[pid] = true
			voiceParticipants = append(voiceParticipants, pid)
		}
	}
	if s.voice != nil {
		for _, pid := range s.voice.GetCallParticipants(lobbyID) {
			if !seen[pid] {
				seen[pid] = true
				voiceParticipants = append(voiceParticipants, pid)
			}
		}
	}

	rawMembers := handle.LobbyMembers()
	members := make([]proximity.LobbyMemberInfo, 0, len(rawMembers))
	seenMembers := make(map[uint64]bool, len(rawMembers))
	for i := range rawMembers {
		m := &rawMembers[i]
		info := lobbyMemberInfoFromHandle(m)
		if info.UserID != 0 {
			seenMembers[info.UserID] = true
		}
		members = append(members, info)
		m.Drop()
	}

	// Backfill any member IDs omitted by LobbyMembers().
	for _, mid := range handle.LobbyMemberIds() {
		if mid == 0 || seenMembers[mid] {
			continue
		}
		if mh, ok := handle.GetLobbyMemberHandle(mid); ok {
			info := lobbyMemberInfoFromHandle(&mh)
			mh.Drop()
			seenMembers[mid] = true
			members = append(members, info)
			continue
		}
		var displayName, avatarURL string
		if user, ok := s.client.GetUser(mid); ok {
			displayName, avatarURL = userDisplayInfo(&user)
			user.Drop()
		}
		if displayName == "" {
			displayName = fmt.Sprintf("User %d", mid)
		}
		seenMembers[mid] = true
		members = append(members, proximity.LobbyMemberInfo{
			UserID:      mid,
			DisplayName: displayName,
			AvatarURL:   avatarURL,
			Connected:   true,
		})
	}

	return &proximity.LobbyStateSnapshot{
		LobbyID:              lobbyID,
		Secret:               secret,
		Metadata:             meta,
		Members:              members,
		VoiceParticipants:    voiceParticipants,
		CallInfoParticipants: callInfoParticipants,
		VoiceStates:          voiceStates,
	}, true
}

func (s *DiscordService) AddLobbyChangedCallback(cb func(lobbyID uint64)) int {
	if cb == nil {
		return 0
	}
	s.lobbyMu.Lock()
	defer s.lobbyMu.Unlock()
	s.nextLobbyCallbackID++
	id := s.nextLobbyCallbackID
	s.lobbyChangedCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveLobbyChangedCallback(id int) {
	if id == 0 {
		return
	}
	s.lobbyMu.Lock()
	defer s.lobbyMu.Unlock()
	delete(s.lobbyChangedCallbacks, id)
}

func (s *DiscordService) AddLobbyDeletedCallback(cb func(lobbyID uint64)) int {
	if cb == nil {
		return 0
	}
	s.lobbyMu.Lock()
	defer s.lobbyMu.Unlock()
	s.nextLobbyDeletedCallbackID++
	id := s.nextLobbyDeletedCallbackID
	s.lobbyDeletedCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveLobbyDeletedCallback(id int) {
	if id == 0 {
		return
	}
	s.lobbyMu.Lock()
	defer s.lobbyMu.Unlock()
	delete(s.lobbyDeletedCallbacks, id)
}
