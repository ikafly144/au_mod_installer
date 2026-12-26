package discord

import (
	"fmt"
	"strings"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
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

// SetActiveProximityLobby records the server-managed Discord Lobby currently attached for proximity VC.
// Passing 0 clears the active lobby tracking without calling LeaveLobby on the SDK (membership is server-managed).
func (s *DiscordService) SetActiveProximityLobby(lobbyID uint64) {
	s.lobbyMu.Lock()
	s.activeLobbyID = lobbyID
	s.lobbyMu.Unlock()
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
