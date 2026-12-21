package discord

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"

	discord "github.com/ikafly144/discord_social_sdk"

	commonrest "github.com/ikafly144/au_mod_installer/common/rest"
)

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

// CanJoinFriendActivity reports whether a join request/button should be enabled for a friend's activity.
func CanJoinFriendActivity(inSameSession, hasParty bool, partyID, joinSecret string, partyCur, partyMax int32) bool {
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
			continue
		}
		u.Drop()
	}

	// 2. Also inspect GetRelationships to ensure any friends not returned by search are included
	for _, rel := range s.client.GetRelationships() {
		if u, ok := rel.User(); ok {
			id := u.Id()
			if id != 0 && !seen[id] {
				dType := rel.DiscordRelationshipType()
				gType := rel.GameRelationshipType()
				if dType != discord.RelationshipTypeBlocked && gType != discord.RelationshipTypeBlocked {
					seen[id] = true
					userList = append(userList, u)
					rel.Drop()
					continue
				}
			}
			u.Drop()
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

func (s *DiscordService) notifyRelationshipsChanged() {
	s.relationshipsMu.Lock()
	cbs := make([]func([]discord.UserHandle), 0, len(s.relationShipChangedCallbacks))
	for _, cb := range s.relationShipChangedCallbacks {
		cbs = append(cbs, cb)
	}
	s.relationshipsMu.Unlock()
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
	cbs := make([]func([]discord.UserHandle), 0, len(s.relationShipChangedCallbacks))
	for _, cb := range s.relationShipChangedCallbacks {
		cbs = append(cbs, cb)
	}
	s.relationshipsMu.Unlock()
	for _, cb := range cbs {
		cb(nil)
	}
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
