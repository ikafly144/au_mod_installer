package discord

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFormatAndIsJoinablePartyID(t *testing.T) {
	hash := ComputeLobbyHashHex("https://match.example.com", 0, "10.0.0.1", 22023, "abcd")
	assert.Len(t, hash, 64)
	assert.Equal(t, hash, ComputeLobbyHashHex("match.example.com:443", 0, "10.0.0.2", 22023, "ABCD"))

	joinable := FormatPartyID("Joined", hash, true)
	assert.Equal(t, PartyIDPrefixJoinable+hash, joinable)
	assert.True(t, IsJoinablePartyID(joinable))
	assert.Equal(t, hash, ExtractLobbyHashFromPartyID(joinable))

	unshared := FormatPartyID("Joined", hash, false)
	assert.Equal(t, "joined/"+hash, unshared)
	assert.False(t, IsJoinablePartyID(unshared))
	assert.Equal(t, hash, ExtractLobbyHashFromPartyID(unshared))

	assert.Equal(t, "lobby/"+hash, FormatPartyID("joinable", hash, false))
	assert.False(t, IsJoinablePartyID("joinable/"))
	assert.Equal(t, "", FormatPartyID("Joined", "", true))
}

func TestCanJoinFriendActivity(t *testing.T) {
	hash := ComputeLobbyHashHex("", 0, "10.0.0.1", 22023, "ABCD")

	assert.False(t, CanJoinFriendActivity(true, true, PartyIDPrefixJoinable+hash, "https://example.com/join", 2, 10))
	assert.False(t, CanJoinFriendActivity(false, true, PartyIDPrefixJoinable+hash, "https://example.com/join", 10, 10))
	assert.True(t, CanJoinFriendActivity(false, false, "", "https://example.com/join", 2, 10))
	assert.True(t, CanJoinFriendActivity(false, true, PartyIDPrefixJoinable+hash, "", 2, 10))
	assert.False(t, CanJoinFriendActivity(false, true, "joined/"+hash, "", 2, 10))
	assert.False(t, CanJoinFriendActivity(false, true, "started/"+hash, "", 2, 10))
	assert.False(t, CanJoinFriendActivity(false, false, "", "", 0, 0))
}
