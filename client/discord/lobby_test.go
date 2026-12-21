package discord

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLeaveOrphanLobbyWithRetry_SucceedsAfterTransientFailures(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts []uint64
	)
	ds := &DiscordService{
		loggedIn:              true,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		orphanLeaveRetryDelay: 5 * time.Millisecond,
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			mu.Lock()
			attempts = append(attempts, lobbyID)
			n := len(attempts)
			mu.Unlock()
			if n < 3 {
				cb(errors.New("transient leave error"))
				return
			}
			cb(nil)
		},
	}

	ds.leaveOrphanLobbyWithRetry(777, "secret-a", 3)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(attempts) == 3
	}, time.Second, 5*time.Millisecond)

	ds.lobbyMu.RLock()
	_, stillPending := ds.pendingCleanupLobbies[777]
	ds.lobbyMu.RUnlock()
	assert.False(t, stillPending)
}

func TestLeaveOrphanLobbyWithRetry_CancelsWhenOwnershipReacquired(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
	)
	ds := &DiscordService{
		loggedIn:              true,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		orphanLeaveRetryDelay: 25 * time.Millisecond,
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			mu.Lock()
			attempts++
			mu.Unlock()
			cb(errors.New("transient leave error"))
		},
	}

	ds.leaveOrphanLobbyWithRetry(888, "secret-b", 3)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts == 1
	}, time.Second, 5*time.Millisecond)

	// Simulate a new join taking ownership of lobby 888 before retry fires.
	ds.lobbyMu.Lock()
	ds.lobbyGen++
	ds.activeLobbyID = 888
	delete(ds.pendingCleanupLobbies, 888)
	ds.lobbyMu.Unlock()

	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, 1, attempts, "retry must stop once lobby ownership is reacquired")
	mu.Unlock()
}
