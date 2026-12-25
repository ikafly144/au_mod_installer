package discord

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

var _ proximity.BlockListProvider = (*DiscordService)(nil)

// UserProfileSnapshot is a leak-free Go snapshot of a Discord user profile.
type UserProfileSnapshot struct {
	UserID      uint64
	DisplayName string
	Username    string
	AvatarURL   string
	Status      discord.StatusType
}

// CurrentUserProfile returns the signed-in Discord user's profile snapshot without leaking UserHandle.
func (s *DiscordService) CurrentUserProfile() (UserProfileSnapshot, bool) {
	if s == nil || !s.IsLoggedIn() || !s.IsClientReady() || s.client == nil {
		return UserProfileSnapshot{}, false
	}
	user, ok := s.client.GetCurrentUserV2()
	if !ok {
		return UserProfileSnapshot{}, false
	}
	defer user.Drop()
	return UserProfileSnapshot{
		UserID:      user.Id(),
		DisplayName: displayNameForUser(&user),
		Username:    strings.TrimSpace(user.Username()),
		AvatarURL:   avatarURLForUser(&user),
		Status:      user.Status(),
	}, true
}

// GetUserDisplayName resolves a Discord user's display name while releasing the underlying UserHandle.
func (s *DiscordService) GetUserDisplayName(userID uint64) string {
	fallback := fmt.Sprintf("User %d", userID)
	if s == nil || s.client == nil || userID == 0 {
		return fallback
	}
	u, ok := s.client.GetUser(userID)
	if !ok {
		return fallback
	}
	defer u.Drop()
	if name := displayNameForUser(&u); name != "" {
		return name
	}
	return fallback
}

// RelationshipEntry is a leak-free Go snapshot of a Discord relationship and its user profile.
type RelationshipEntry struct {
	UserID          uint64
	DisplayName     string
	Username        string
	AvatarURL       string
	Status          discord.StatusType
	PlayingModOfUs  bool
	ActivityDetails string
	PartyID         string
	CanJoin         bool
	InSameSession   bool
	IsDiscordFriend bool
	DiscordType     discord.RelationshipType
	GameType        discord.RelationshipType
	IsSpam          bool
}

// RelationshipsSnapshot groups Discord relationships by type for the Unified Friends List UI.
type RelationshipsSnapshot struct {
	Friends  []RelationshipEntry
	Incoming []RelationshipEntry
	Outgoing []RelationshipEntry
	Blocked  []RelationshipEntry
}

func displayNameForUser(u *discord.UserHandle) string {
	if u == nil {
		return ""
	}
	if name := strings.TrimSpace(u.DisplayName()); name != "" {
		return name
	}
	if globalName, ok := u.GlobalName(); ok {
		if name := strings.TrimSpace(globalName); name != "" {
			return name
		}
	}
	if name := strings.TrimSpace(u.Username()); name != "" {
		return name
	}
	return fmt.Sprintf("User %d", u.Id())
}

func avatarURLForUser(u *discord.UserHandle) string {
	if u == nil {
		return ""
	}
	if avatarHash, ok := u.Avatar(); ok && strings.TrimSpace(avatarHash) != "" {
		return u.AvatarUrl(discord.UserHandleAvatarTypeGif, discord.UserHandleAvatarTypePng)
	}
	return fmt.Sprintf("https://cdn.discordapp.com/embed/avatars/%d.png", (u.Id()>>22)%6)
}

func buildRelationshipEntry(rel *discord.RelationshipHandle, user *discord.UserHandle, clientAppID uint64, myLobbyHash, myShareURL string) RelationshipEntry {
	entry := RelationshipEntry{
		UserID:          user.Id(),
		DisplayName:     displayNameForUser(user),
		Username:        strings.TrimSpace(user.Username()),
		AvatarURL:       avatarURLForUser(user),
		Status:          user.Status(),
		DiscordType:     rel.DiscordRelationshipType(),
		GameType:        rel.GameRelationshipType(),
		IsDiscordFriend: rel.DiscordRelationshipType() == discord.RelationshipTypeFriend,
		IsSpam:          rel.IsSpamRequest(),
	}
	if act, ok := user.GameActivity(); ok {
		defer act.Drop()
		if appID, hasAppID := act.ApplicationId(); hasAppID {
			if appID == ApplicationID || (clientAppID != 0 && appID == clientAppID) {
				entry.PlayingModOfUs = true
				if details, ok := act.Details(); ok {
					entry.ActivityDetails = strings.TrimSpace(details)
				}
				var friendLobbyHash string
				var friendPartyID string
				var partyMax, partyCur int32
				var hasParty bool
				if party, ok := act.Party(); ok {
					hasParty = true
					friendPartyID = strings.TrimSpace(party.Id())
					entry.PartyID = friendPartyID
					partyMax = party.MaxSize()
					partyCur = party.CurrentSize()
					party.Drop()
					friendLobbyHash = ExtractLobbyHashFromPartyID(friendPartyID)
				}
				var friendJoinSecret string
				if secrets, hasSec := act.Secrets(); hasSec {
					friendJoinSecret = strings.TrimSpace(secrets.Join())
					secrets.Drop()
				}
				if myLobbyHash != "" && friendLobbyHash != "" && strings.EqualFold(myLobbyHash, friendLobbyHash) {
					entry.InSameSession = true
				} else if myShareURL != "" && friendJoinSecret != "" && myShareURL == friendJoinSecret {
					entry.InSameSession = true
				}
				entry.CanJoin = canJoinFriendActivity(entry.InSameSession, hasParty, friendPartyID, friendJoinSecret, partyCur, partyMax)
			}
		}
	}
	return entry
}

const PartyIDPrefixJoinable = "joinable/"

// FormatPartyID builds the Rich Presence party ID for a room.
// When joinable is true (hosting an actively shared lobby), the "joinable/" prefix
// signals to other Mod of Us clients that SendActivityJoinRequest can succeed, while
// keeping the trailing lobby hash for InSameSession matching.
func FormatPartyID(gameState, lobbyHash string, joinable bool) string {
	hash := strings.ToLower(strings.TrimSpace(lobbyHash))
	if hash == "" {
		return ""
	}
	if joinable {
		return PartyIDPrefixJoinable + hash
	}
	prefix := strings.ToLower(strings.TrimSpace(gameState))
	if prefix == "" || prefix == "joinable" {
		prefix = "lobby"
	}
	return prefix + "/" + hash
}

// IsJoinablePartyID reports whether partyID advertises an actively shared, joinable lobby.
func IsJoinablePartyID(partyID string) bool {
	trimmed := strings.TrimSpace(partyID)
	if len(trimmed) <= len(PartyIDPrefixJoinable) {
		return false
	}
	return strings.EqualFold(trimmed[:len(PartyIDPrefixJoinable)], PartyIDPrefixJoinable) &&
		ExtractLobbyHashFromPartyID(trimmed) != ""
}

func canJoinFriendActivity(inSameSession, hasParty bool, partyID, joinSecret string, partyCur, partyMax int32) bool {
	if inSameSession {
		return false
	}
	hasOpenSlot := partyMax <= 0 || partyCur < partyMax
	if !hasOpenSlot {
		return false
	}
	if strings.TrimSpace(joinSecret) != "" {
		return true
	}
	return hasParty && IsJoinablePartyID(partyID)
}

// ComputeLobbyHashHex builds the canonical lobby hash used in Rich Presence party IDs
// and friend-list InSameSession / join-request matching.
func ComputeLobbyHashHex(matchMakerIP string, matchMakerPort int, serverIP string, serverPort int, lobbyCode string) string {
	tag := commonrest.FormatLobbyEndpointTag(matchMakerIP, matchMakerPort, serverIP, serverPort, lobbyCode)
	if tag == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(tag))
	return hex.EncodeToString(sum[:])
}

// ExtractLobbyHashFromPartyID extracts the trailing lobby hash segment from a Rich Presence party ID
// formatted as "<gamestate>/<sha256hex>".
func ExtractLobbyHashFromPartyID(partyID string) string {
	trimmed := strings.TrimSpace(partyID)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	return strings.ToLower(strings.TrimSpace(parts[len(parts)-1]))
}

// IsUserInSameSession checks the friend's current Discord GameActivity against the local
// lobby hash or share URL.
func (s *DiscordService) IsUserInSameSession(userID uint64, myLobbyHash, myShareURL string) bool {
	if !s.IsLoggedIn() || s.client == nil || userID == 0 {
		return false
	}
	myLobbyHash = strings.TrimSpace(myLobbyHash)
	myShareURL = strings.TrimSpace(myShareURL)
	if myLobbyHash == "" && myShareURL == "" {
		return false
	}
	user, ok := s.client.GetUser(userID)
	if !ok {
		return false
	}
	defer user.Drop()
	act, ok := user.GameActivity()
	if !ok {
		return false
	}
	defer act.Drop()
	appID, hasAppID := act.ApplicationId()
	clientAppID := s.client.GetApplicationId()
	if !hasAppID || (appID != ApplicationID && (clientAppID == 0 || appID != clientAppID)) {
		return false
	}
	if myLobbyHash != "" {
		if party, ok := act.Party(); ok {
			friendHash := ExtractLobbyHashFromPartyID(party.Id())
			party.Drop()
			if friendHash != "" && strings.EqualFold(myLobbyHash, friendHash) {
				return true
			}
		}
	}
	if myShareURL != "" {
		if secrets, ok := act.Secrets(); ok {
			secretJoin := strings.TrimSpace(secrets.Join())
			secrets.Drop()
			if secretJoin != "" && secretJoin == myShareURL {
				return true
			}
		}
	}
	return false
}

func (s *DiscordService) GetRelationshipsSnapshot(myLobbyHash, myShareURL string) (RelationshipsSnapshot, error) {
	var snap RelationshipsSnapshot
	if !s.IsLoggedIn() || s.client == nil {
		return snap, ErrNotLoggedIn
	}
	clientAppID := s.client.GetApplicationId()
	rels := s.client.GetRelationships()
	seenFriend := make(map[uint64]bool)
	seenIncoming := make(map[uint64]bool)
	seenOutgoing := make(map[uint64]bool)
	seenBlocked := make(map[uint64]bool)

	for i := range rels {
		rel := &rels[i]
		dType := rel.DiscordRelationshipType()
		gType := rel.GameRelationshipType()
		user, hasUser := rel.User()
		if !hasUser {
			rel.Drop()
			continue
		}
		id := user.Id()
		if id == 0 {
			user.Drop()
			rel.Drop()
			continue
		}
		entry := buildRelationshipEntry(rel, &user, clientAppID, myLobbyHash, myShareURL)
		user.Drop()
		rel.Drop()

		switch {
		case dType == discord.RelationshipTypeBlocked:
			if !seenBlocked[id] {
				seenBlocked[id] = true
				snap.Blocked = append(snap.Blocked, entry)
			}
		case dType == discord.RelationshipTypeFriend || gType == discord.RelationshipTypeFriend:
			if !seenFriend[id] {
				seenFriend[id] = true
				snap.Friends = append(snap.Friends, entry)
			}
		case dType == discord.RelationshipTypePendingIncoming || gType == discord.RelationshipTypePendingIncoming:
			if !seenIncoming[id] {
				seenIncoming[id] = true
				snap.Incoming = append(snap.Incoming, entry)
			}
		case dType == discord.RelationshipTypePendingOutgoing || gType == discord.RelationshipTypePendingOutgoing:
			if !seenOutgoing[id] {
				seenOutgoing[id] = true
				snap.Outgoing = append(snap.Outgoing, entry)
			}
		}
	}
	return snap, nil
}

func (s *DiscordService) BlockedUserIDs() []uint64 {
	if !s.IsLoggedIn() || s.client == nil {
		return nil
	}
	rels := s.client.GetRelationships()
	var blocked []uint64
	seen := make(map[uint64]bool)
	for i := range rels {
		rel := &rels[i]
		if rel.DiscordRelationshipType() == discord.RelationshipTypeBlocked {
			if id := rel.Id(); id != 0 && !seen[id] {
				seen[id] = true
				blocked = append(blocked, id)
			}
		}
		rel.Drop()
	}
	return blocked
}

func (s *DiscordService) GetFriends() ([]discord.UserHandle, error) {
	if !s.IsLoggedIn() {
		return nil, ErrNotLoggedIn
	}
	var userList []discord.UserHandle
	seen := make(map[uint64]bool)

	// 1. SearchFriendsByUsername("") returns friends list from Discord Social SDK
	for _, u := range s.client.SearchFriendsByUsername("") {
		id := u.Id()
		if id != 0 && !seen[id] {
			seen[id] = true
			userList = append(userList, u)
		} else {
			u.Drop()
		}
	}

	// 2. Also inspect GetRelationships strictly for actual friendships (exclude pending & blocked)
	rels := s.client.GetRelationships()
	for i := range rels {
		rel := &rels[i]
		dType := rel.DiscordRelationshipType()
		gType := rel.GameRelationshipType()
		isFriend := dType == discord.RelationshipTypeFriend || gType == discord.RelationshipTypeFriend
		if isFriend && dType != discord.RelationshipTypeBlocked {
			if u, ok := rel.User(); ok {
				id := u.Id()
				if id != 0 && !seen[id] {
					seen[id] = true
					userList = append(userList, u)
				} else {
					u.Drop()
				}
			}
		}
		rel.Drop()
	}

	return userList, nil
}

func (s *DiscordService) SearchFriends(query string) ([]discord.UserHandle, error) {
	if !s.IsLoggedIn() {
		return nil, ErrNotLoggedIn
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return s.GetFriends()
	}

	friends := s.client.SearchFriendsByUsername(query)
	if len(friends) > 0 {
		return friends, nil
	}

	all, err := s.GetFriends()
	if err != nil {
		return nil, err
	}
	queryLower := strings.ToLower(query)
	var filtered []discord.UserHandle
	for _, u := range all {
		name := strings.ToLower(u.DisplayName())
		if globalName, ok := u.GlobalName(); ok && strings.Contains(strings.ToLower(globalName), queryLower) {
			filtered = append(filtered, u)
			continue
		}
		if strings.Contains(name, queryLower) || strings.Contains(strings.ToLower(u.Username()), queryLower) {
			filtered = append(filtered, u)
			continue
		}
		u.Drop()
	}
	return filtered, nil
}

func (s *DiscordService) SendFriendRequest(username string, cb func(code int32, err error)) {
	if !s.IsLoggedIn() || s.client == nil {
		if cb != nil {
			cb(0, ErrNotLoggedIn)
		}
		return
	}
	username = strings.TrimSpace(username)
	s.client.SendDiscordFriendRequest(username, func(res *discord.ClientResult) {
		if res == nil || !res.Successful() {
			var code int32
			if res != nil {
				code = res.ErrorCode()
			}
			err := clientResultError("send friend request", res)
			slog.Warn("Failed to send Discord friend request", "code", code, "error", err)
			if cb != nil {
				cb(code, err)
			}
			return
		}
		s.notifyRelationshipsChanged()
		if cb != nil {
			cb(0, nil)
		}
	})
}

func (s *DiscordService) AcceptFriendRequest(userID uint64, cb func(error)) {
	s.runRelationshipOp("accept friend request", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.AcceptDiscordFriendRequest(userID, done)
	}, cb)
}

func (s *DiscordService) RejectFriendRequest(userID uint64, cb func(error)) {
	s.runRelationshipOp("reject friend request", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.RejectDiscordFriendRequest(userID, done)
	}, cb)
}

func (s *DiscordService) CancelFriendRequest(userID uint64, cb func(error)) {
	s.runRelationshipOp("cancel friend request", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.CancelDiscordFriendRequest(userID, done)
	}, cb)
}

func (s *DiscordService) RemoveFriend(userID uint64, cb func(error)) {
	s.runRelationshipOp("remove friend", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.RemoveDiscordAndGameFriend(userID, done)
	}, cb)
}

func (s *DiscordService) BlockUser(userID uint64, cb func(error)) {
	s.runRelationshipOp("block user", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.BlockUser(userID, done)
	}, cb)
}

func (s *DiscordService) UnblockUser(userID uint64, cb func(error)) {
	s.runRelationshipOp("unblock user", func(done discord.ClientUpdateRelationshipCallback) {
		s.client.UnblockUser(userID, done)
	}, cb)
}

func (s *DiscordService) runRelationshipOp(op string, invoke func(discord.ClientUpdateRelationshipCallback), cb func(error)) {
	if !s.IsLoggedIn() || s.client == nil {
		if cb != nil {
			cb(ErrNotLoggedIn)
		}
		return
	}
	invoke(func(res *discord.ClientResult) {
		if res == nil || !res.Successful() {
			err := clientResultError(op, res)
			slog.Warn("Discord relationship operation failed", "op", op, "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		s.notifyRelationshipsChanged()
		s.notifyBlockListChanged()
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) notifyRelationshipsChanged() {
	s.relationshipsMu.Lock()
	updatedCbs := make([]func(), 0, len(s.relationshipsUpdatedCallbacks))
	for _, cb := range s.relationshipsUpdatedCallbacks {
		updatedCbs = append(updatedCbs, cb)
	}
	cbs := make([]func([]discord.UserHandle), 0, len(s.relationShipChangedCallbacks))
	for _, cb := range s.relationShipChangedCallbacks {
		cbs = append(cbs, cb)
	}
	s.relationshipsMu.Unlock()
	for _, cb := range updatedCbs {
		cb()
	}
	if len(cbs) == 0 {
		return
	}
	friends, err := s.GetFriends()
	if err != nil {
		if err != ErrNotLoggedIn {
			slog.Warn("Failed to get friends during relationship update", "error", err)
		}
		return
	}
	for _, cb := range cbs {
		cb(friends)
	}
}

func (s *DiscordService) clearRelationshipsUI() {
	s.relationshipsMu.Lock()
	updatedCbs := make([]func(), 0, len(s.relationshipsUpdatedCallbacks))
	for _, cb := range s.relationshipsUpdatedCallbacks {
		updatedCbs = append(updatedCbs, cb)
	}
	cbs := make([]func([]discord.UserHandle), 0, len(s.relationShipChangedCallbacks))
	for _, cb := range s.relationShipChangedCallbacks {
		cbs = append(cbs, cb)
	}
	s.relationshipsMu.Unlock()
	for _, cb := range updatedCbs {
		cb()
	}
	for _, cb := range cbs {
		cb(nil)
	}
}

func (s *DiscordService) notifyBlockListChanged() {
	s.blockListMu.RLock()
	cbs := make([]func(), 0, len(s.blockListChangedCallbacks))
	for _, cb := range s.blockListChangedCallbacks {
		cbs = append(cbs, cb)
	}
	s.blockListMu.RUnlock()
	for _, cb := range cbs {
		cb()
	}
}

func (s *DiscordService) AddBlockListChangedCallback(cb func()) int {
	if cb == nil {
		return 0
	}
	s.blockListMu.Lock()
	defer s.blockListMu.Unlock()
	s.nextBlockListCbID++
	id := s.nextBlockListCbID
	s.blockListChangedCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveBlockListChangedCallback(id int) {
	if id == 0 {
		return
	}
	s.blockListMu.Lock()
	defer s.blockListMu.Unlock()
	delete(s.blockListChangedCallbacks, id)
}

// AddRelationshipsUpdatedCallback registers a leak-free callback invoked when relationships change.
func (s *DiscordService) AddRelationshipsUpdatedCallback(cb func()) int {
	if cb == nil {
		return 0
	}
	s.relationshipsMu.Lock()
	defer s.relationshipsMu.Unlock()
	s.nextRelationshipsUpdatedCbID++
	id := s.nextRelationshipsUpdatedCbID
	s.relationshipsUpdatedCallbacks[id] = cb
	return id
}

// RemoveRelationshipsUpdatedCallback removes a previously registered relationship update callback.
func (s *DiscordService) RemoveRelationshipsUpdatedCallback(id int) {
	if id == 0 {
		return
	}
	s.relationshipsMu.Lock()
	defer s.relationshipsMu.Unlock()
	delete(s.relationshipsUpdatedCallbacks, id)
}

func (s *DiscordService) AddRelationshipChangedCallback(callback func([]discord.UserHandle)) int {
	s.relationshipsMu.Lock()
	defer s.relationshipsMu.Unlock()
	id := s.nextRelationshipCallbackID
	s.relationShipChangedCallbacks[id] = callback
	s.nextRelationshipCallbackID++
	return id
}

func (s *DiscordService) RemoveRelationshipChangedCallback(id int) {
	s.relationshipsMu.Lock()
	defer s.relationshipsMu.Unlock()
	delete(s.relationShipChangedCallbacks, id)
}
