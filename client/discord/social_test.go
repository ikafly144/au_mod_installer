package discord

import (
	"testing"

	discord "github.com/ikafly144/discord_social_sdk"
	"github.com/stretchr/testify/assert"
)

func TestPartyIDHelpers(t *testing.T) {
	hash := ComputeLobbyHashHex("https://MATCH.example.com/", 0, "10.0.0.1", 22023, "abcd")
	assert.NotEmpty(t, hash)
	assert.Equal(t, hash, ComputeLobbyHashHex("match.example.com", 443, "10.0.0.2", 22023, "ABCD"))
	assert.Equal(t,
		ComputeLobbyHashHex("", 0, "10.0.0.1", 22023, "abcd"),
		ComputeLobbyHashHex("", 0, "10.0.0.1", 22023, "ABCD"),
	)
	assert.Empty(t, ComputeLobbyHashHex("", 0, "", 0, ""))

	joinableID := FormatPartyID("Joined", hash, true)
	assert.Equal(t, PartyIDPrefixJoinable+hash, joinableID)
	assert.True(t, IsJoinablePartyID(joinableID))
	assert.True(t, IsJoinablePartyID("JOINABLE/"+hash))
	assert.Equal(t, hash, ExtractLobbyHashFromPartyID(joinableID))

	unsharedID := FormatPartyID("Joined", hash, false)
	assert.Equal(t, "joined/"+hash, unsharedID)
	assert.False(t, IsJoinablePartyID(unsharedID))
	assert.Equal(t, hash, ExtractLobbyHashFromPartyID(unsharedID))

	startedID := FormatPartyID("Started", hash, false)
	assert.Equal(t, "started/"+hash, startedID)
	assert.False(t, IsJoinablePartyID(startedID))
	assert.Equal(t, hash, ExtractLobbyHashFromPartyID(startedID))

	assert.Equal(t, "lobby/"+hash, FormatPartyID("", hash, false))
	assert.Equal(t, "lobby/"+hash, FormatPartyID("joinable", hash, false))
	assert.Empty(t, FormatPartyID("Joined", "   ", true))

	assert.False(t, IsJoinablePartyID("joinable/"))
	assert.False(t, IsJoinablePartyID(""))
}

func TestCanJoinFriendActivity(t *testing.T) {
	hash := "0123456789abcdef"
	joinable := FormatPartyID("Joined", hash, true)
	unshared := FormatPartyID("Joined", hash, false)
	started := FormatPartyID("Started", hash, false)

	assert.False(t, canJoinFriendActivity(true, true, joinable, "https://example.com/j", 1, 15))
	assert.False(t, canJoinFriendActivity(false, true, unshared, "", 1, 15))
	assert.False(t, canJoinFriendActivity(false, true, started, "", 1, 15))
	assert.False(t, canJoinFriendActivity(false, false, joinable, "", 1, 15))
	assert.False(t, canJoinFriendActivity(false, true, joinable, "", 15, 15))
	assert.False(t, canJoinFriendActivity(false, true, joinable, "https://example.com/j", 15, 15))

	assert.True(t, canJoinFriendActivity(false, true, joinable, "", 1, 15))
	assert.True(t, canJoinFriendActivity(false, true, joinable, "", 1, 0))
	assert.True(t, canJoinFriendActivity(false, false, "", "https://example.com/j", 1, 15))
}

func TestPresenceStatusMappingAndIsOnline(t *testing.T) {
	assert.Equal(t, PresenceOnline, presenceStatusFromSDK(discord.StatusTypeOnline))
	assert.Equal(t, PresenceIdle, presenceStatusFromSDK(discord.StatusTypeIdle))
	assert.Equal(t, PresenceStreaming, presenceStatusFromSDK(discord.StatusTypeStreaming))
	assert.Equal(t, PresenceDnd, presenceStatusFromSDK(discord.StatusTypeDnd))
	assert.Equal(t, PresenceInvisible, presenceStatusFromSDK(discord.StatusTypeInvisible))
	assert.Equal(t, PresenceOffline, presenceStatusFromSDK(discord.StatusTypeOffline))
	assert.Equal(t, PresenceOffline, presenceStatusFromSDK(discord.StatusType(999)))

	assert.True(t, PresenceOnline.IsOnline())
	assert.True(t, PresenceIdle.IsOnline())
	assert.True(t, PresenceStreaming.IsOnline())
	assert.True(t, PresenceDnd.IsOnline())
	assert.False(t, PresenceOffline.IsOnline())
	assert.False(t, PresenceInvisible.IsOnline())
}
