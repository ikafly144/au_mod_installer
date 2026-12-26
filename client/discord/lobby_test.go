package discord

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSetActiveProximityLobby(t *testing.T) {
	ds := &DiscordService{}
	ds.SetActiveProximityLobby(12345)
	ds.lobbyMu.RLock()
	assert.Equal(t, uint64(12345), ds.activeLobbyID)
	ds.lobbyMu.RUnlock()

	ds.SetActiveProximityLobby(0)
	ds.lobbyMu.RLock()
	assert.Zero(t, ds.activeLobbyID)
	ds.lobbyMu.RUnlock()
}

func TestCurrentUserID_FullAndProvisionalSessions(t *testing.T) {
	ds := &DiscordService{}
	_, ok := ds.CurrentUserID()
	assert.False(t, ok)

	// Full account cached user ID.
	ds.loggedIn = true
	ds.provisional = false
	ds.cachedUserID = 1001
	uid, ok := ds.CurrentUserID()
	assert.True(t, ok)
	assert.Equal(t, uint64(1001), uid)

	// Provisional session cached user ID.
	ds.provisional = true
	ds.cachedUserID = 2002
	uid, ok = ds.CurrentUserID()
	assert.True(t, ok)
	assert.Equal(t, uint64(2002), uid)

	// Cleared when disconnected.
	ds.loggedIn = false
	_, ok = ds.CurrentUserID()
	assert.False(t, ok)
}

func TestLobbyCallbacks_AddAndRemove(t *testing.T) {
	ds := &DiscordService{
		lobbyChangedCallbacks: make(map[int]func(uint64)),
		lobbyDeletedCallbacks: make(map[int]func(uint64)),
	}

	assert.Zero(t, ds.AddLobbyChangedCallback(nil))
	assert.Zero(t, ds.AddLobbyDeletedCallback(nil))

	changedID := ds.AddLobbyChangedCallback(func(uint64) {})
	deletedID := ds.AddLobbyDeletedCallback(func(uint64) {})
	assert.NotZero(t, changedID)
	assert.NotZero(t, deletedID)

	ds.lobbyMu.RLock()
	assert.Len(t, ds.lobbyChangedCallbacks, 1)
	assert.Len(t, ds.lobbyDeletedCallbacks, 1)
	ds.lobbyMu.RUnlock()

	ds.RemoveLobbyChangedCallback(changedID)
	ds.RemoveLobbyDeletedCallback(deletedID)

	ds.lobbyMu.RLock()
	assert.Empty(t, ds.lobbyChangedCallbacks)
	assert.Empty(t, ds.lobbyDeletedCallbacks)
	ds.lobbyMu.RUnlock()
}
