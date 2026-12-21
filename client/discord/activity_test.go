package discord

import (
	"testing"
	"time"

	discord "github.com/ikafly144/discord_social_sdk"
	"github.com/stretchr/testify/assert"
)

func TestIdleActivityToggle(t *testing.T) {
	client := discord.NewClient()
	service := NewDiscordService(client)

	assert.False(t, service.IsIdleActivityEnabled())

	idleCreated := false
	service.SetIdleActivity(func() *discord.Activity {
		idleCreated = true
		act := discord.NewActivity()
		act.SetName("Mod of Us")
		act.SetState("Idle")
		return act
	}, nil)

	// Since idleActivityEnabled is false by default, idle activity shouldn't be active yet
	act, hasActivity := service.CurrentActivity()
	assert.Nil(t, act)
	assert.False(t, hasActivity)

	// Enable idle activity (window shown)
	service.SetIdleActivityEnabled(true)
	assert.True(t, service.IsIdleActivityEnabled())
	assert.True(t, idleCreated)
	act, hasActivity = service.CurrentActivity()
	assert.NotNil(t, act)
	assert.True(t, hasActivity)
	state, ok := act.State()
	assert.True(t, ok)
	assert.Equal(t, "Idle", state)

	// Disable idle activity (window closed to tray)
	service.SetIdleActivityEnabled(false)
	assert.False(t, service.IsIdleActivityEnabled())
	act, hasActivity = service.CurrentActivity()
	assert.Nil(t, act)
	assert.False(t, hasActivity)

	// Start a game while window is closed (e.g. game launched)
	gameAct := discord.NewActivity()
	gameAct.SetName("Mod of Us")
	gameAct.SetState("In Game")
	service.SetActivity(gameAct, nil)

	act, hasActivity = service.CurrentActivity()
	assert.True(t, hasActivity)
	state, ok = act.State()
	assert.True(t, ok)
	assert.Equal(t, "In Game", state)

	// Disabling idle activity again while game is running should NOT clear the game activity
	service.SetIdleActivityEnabled(false)
	act, hasActivity = service.CurrentActivity()
	assert.True(t, hasActivity)
	state, ok = act.State()
	assert.True(t, ok)
	assert.Equal(t, "In Game", state)

	// Game exits while window is still closed -> should clear activity completely (not revert to idle)
	service.ClearActivity()
	act, hasActivity = service.CurrentActivity()
	assert.Nil(t, act)
	assert.False(t, hasActivity)

	// Window is reopened -> idle activity should be restored
	service.SetIdleActivityEnabled(true)
	act, hasActivity = service.CurrentActivity()
	assert.NotNil(t, act)
	assert.True(t, hasActivity)
	state, ok = act.State()
	assert.True(t, ok)
	assert.Equal(t, "Idle", state)
}

func TestSentJoinRequestTracking(t *testing.T) {
	client := discord.NewClient()
	service := NewDiscordService(client)

	userID := uint64(123456789)

	// Initially, no sent join request
	assert.False(t, service.ConsumeSentJoinRequest(userID))

	// Record sent join request
	service.RecordSentJoinRequest(userID)

	// First consume should succeed and remove it
	assert.True(t, service.ConsumeSentJoinRequest(userID))

	// Second consume should fail because it was already consumed
	assert.False(t, service.ConsumeSentJoinRequest(userID))

	// Record and then explicitly remove
	service.RecordSentJoinRequest(userID)
	service.RemoveSentJoinRequest(userID)
	assert.False(t, service.ConsumeSentJoinRequest(userID))

	// Record with voice opt-in flag
	service.RecordSentJoinRequestWithVoice(userID, true)
	found, joinVC := service.ConsumeSentJoinRequestWithVoice(userID)
	assert.True(t, found)
	assert.True(t, joinVC)

	// Match by senderID first, then by partyID when senderID differs
	service.RecordSentJoinRequestWithVoiceAndParty(userID, "party-abc", true)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(999999, "party-other")
	assert.False(t, found)
	assert.False(t, joinVC)

	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(999999, "party-abc")
	assert.True(t, found)
	assert.True(t, joinVC)

	// Already consumed
	found, _ = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "party-abc")
	assert.False(t, found)

	// Prefer senderID match over partyID when party matches or is empty
	service.RecordSentJoinRequestWithVoiceAndParty(userID, "party-shared", false)
	service.RecordSentJoinRequestWithVoiceAndParty(userID+1, "party-shared", true)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "party-shared")
	assert.True(t, found)
	assert.False(t, joinVC)

	// Do NOT consume senderID record when both saved and invite partyID are non-empty and differ
	service.RecordSentJoinRequestWithVoiceAndParty(userID, "party-p", true)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "party-q")
	assert.False(t, found)
	assert.False(t, joinVC)
	// Original record remains intact and matches when party-p arrives
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "party-p")
	assert.True(t, found)
	assert.True(t, joinVC)

	// Empty saved or invite partyID still matches by senderID
	service.RecordSentJoinRequestWithVoiceAndParty(userID, "party-p", true)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "")
	assert.True(t, found)
	assert.True(t, joinVC)
	service.RecordSentJoinRequestWithVoiceAndParty(userID, "", false)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceForInvite(userID, "party-q")
	assert.True(t, found)
	assert.False(t, joinVC)

	// Match strictly by lobby hash (case-insensitive) and leave other entries untouched
	service.sentJoinRequestsMu.Lock()
	service.sentJoinRequests = map[uint64]sentJoinRequestRecord{
		1: {sentAt: time.Now().Add(-5 * time.Second), joinVC: false, partyID: "joined/AbCdEf12"},
		2: {sentAt: time.Now().Add(-1 * time.Second), joinVC: true, partyID: "joined/99998888"},
	}
	service.sentJoinRequestsMu.Unlock()
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("")
	assert.False(t, found)
	assert.False(t, joinVC)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("nonexistent")
	assert.False(t, found)
	assert.False(t, joinVC)
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("abcdef12")
	assert.True(t, found)
	assert.False(t, joinVC)
	// Other entry remains untouched
	found, joinVC = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("99998888")
	assert.True(t, found)
	assert.True(t, joinVC)
	found, _ = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("99998888")
	assert.False(t, found)

	// Expired records are ignored and purged by both methods
	service.sentJoinRequestsMu.Lock()
	service.sentJoinRequests = map[uint64]sentJoinRequestRecord{
		10: {sentAt: time.Now().Add(-joinRequestTTL - time.Second), joinVC: true, partyID: "expired-p"},
	}
	service.sentJoinRequestsMu.Unlock()
	found, _ = service.ConsumeSentJoinRequestWithVoiceForInvite(10, "expired-p")
	assert.False(t, found)
	service.sentJoinRequestsMu.Lock()
	assert.Empty(t, service.sentJoinRequests)
	service.sentJoinRequests = map[uint64]sentJoinRequestRecord{
		11: {sentAt: time.Now().Add(-joinRequestTTL - time.Second), joinVC: true, partyID: "joined/expiredhash"},
	}
	service.sentJoinRequestsMu.Unlock()
	found, _ = service.ConsumeSentJoinRequestWithVoiceByLobbyHash("expiredhash")
	assert.False(t, found)
	service.sentJoinRequestsMu.Lock()
	assert.Empty(t, service.sentJoinRequests)
	service.sentJoinRequestsMu.Unlock()
}
