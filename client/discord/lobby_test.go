package discord

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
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
		count := len(attempts)
		mu.Unlock()
		ds.lobbyMu.RLock()
		_, stillPending := ds.pendingCleanupLobbies[777]
		ds.lobbyMu.RUnlock()
		return count == 3 && !stillPending
	}, time.Second, 5*time.Millisecond)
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

func TestOrphanCleanupResumesWhenSubsequentJoinFails(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
		fail     = true
	)
	joinStarted := make(chan func(lobbyID uint64, err error), 1)
	firstLeaveCb := make(chan func(error), 1)
	ds := &DiscordService{
		loggedIn:              true,
		clientReady:           true,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		joiningSecrets:        make(map[joiningSecretKey]int),
		orphanLeaveRetryDelay: 30 * time.Millisecond,
		createOrJoinLobbyFn: func(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
			joinStarted <- cb
		},
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			mu.Lock()
			attempts++
			n := attempts
			shouldFail := fail
			mu.Unlock()
			if n == 1 {
				firstLeaveCb <- cb
				return
			}
			if shouldFail {
				cb(errors.New("transient leave error"))
				return
			}
			cb(nil)
		},
	}

	ds.leaveOrphanLobbyWithRetry(777, "secret-a", 3)
	completeFirstLeave := <-firstLeaveCb

	// Start a subsequent join for the same secret BEFORE triggering retry backoff so
	// joiningSecrets["secret-a"] is guaranteed active when retry executes.
	joinErrCh := make(chan error, 1)
	ds.CreateOrJoinProximityLobby("secret-a", nil, nil, func(_ uint64, err error) {
		joinErrCh <- err
	})
	completeJoin := <-joinStarted
	completeFirstLeave(errors.New("transient leave error"))

	// While join is in flight, retry must pause instead of leaving the lobby.
	time.Sleep(70 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, 1, attempts, "orphan cleanup must pause while a join for the same secret is in flight")
	fail = false
	mu.Unlock()

	// Failing the join must resume cleanup and clear pendingCleanupLobbies.
	completeJoin(0, errors.New("join failed"))
	require.Error(t, <-joinErrCh)

	require.Eventually(t, func() bool {
		mu.Lock()
		count := attempts
		mu.Unlock()
		ds.lobbyMu.RLock()
		_, stillPending := ds.pendingCleanupLobbies[777]
		ds.lobbyMu.RUnlock()
		return count == 2 && !stillPending
	}, time.Second, 5*time.Millisecond)
}

func TestOrphanCleanupDeferredDuringInFlightJoinAndClearedOnSuccess(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
	)
	joinStarted := make(chan func(lobbyID uint64, err error), 1)
	ds := &DiscordService{
		loggedIn:              true,
		clientReady:           true,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		joiningSecrets:        make(map[joiningSecretKey]int),
		orphanLeaveRetryDelay: 5 * time.Millisecond,
		createOrJoinLobbyFn: func(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
			joinStarted <- cb
		},
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			mu.Lock()
			attempts++
			mu.Unlock()
			cb(nil)
		},
	}

	joinedCh := make(chan uint64, 1)
	ds.CreateOrJoinProximityLobby("secret-b", nil, nil, func(lobbyID uint64, err error) {
		if err == nil {
			joinedCh <- lobbyID
		}
	})
	completeJoin := <-joinStarted

	// Register orphan cleanup for the same secret while join is still in flight.
	ds.leaveOrphanLobbyWithRetry(888, "secret-b", 3)
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	assert.Zero(t, attempts, "orphan cleanup must not leave while join for the same secret is in flight")
	mu.Unlock()

	ds.lobbyMu.RLock()
	_, recorded := ds.pendingCleanupLobbies[888]
	ds.lobbyMu.RUnlock()
	assert.True(t, recorded)

	// Completing the join clears pendingCleanupLobbies without ever invoking leave.
	completeJoin(888, nil)
	assert.Equal(t, uint64(888), <-joinedCh)

	ds.lobbyMu.RLock()
	_, stillPending := ds.pendingCleanupLobbies[888]
	active := ds.activeLobbyID
	ds.lobbyMu.RUnlock()
	assert.False(t, stillPending)
	assert.Equal(t, uint64(888), active)

	mu.Lock()
	assert.Zero(t, attempts)
	mu.Unlock()
}

func TestStalePreLogoutJoinCallbackDoesNotDecrementNewJoiningSecret(t *testing.T) {
	joinStarted := make(chan func(lobbyID uint64, err error), 1)
	ds := &DiscordService{
		loggedIn:              true,
		clientReady:           true,
		authGen:               1,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		joiningSecrets:        make(map[joiningSecretKey]int),
		createOrJoinLobbyFn: func(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
			joinStarted <- cb
		},
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			cb(nil)
		},
	}

	errCh := make(chan error, 1)
	ds.CreateOrJoinProximityLobby("secret-x", nil, nil, func(_ uint64, err error) {
		errCh <- err
	})
	staleComplete := <-joinStarted

	// Simulate logout clearing joiningSecrets and advancing authGen, followed by a new login + join.
	ds.signInMu.Lock()
	ds.authGen++
	ds.signInMu.Unlock()
	ds.lobbyMu.Lock()
	clear(ds.joiningSecrets)
	ds.joiningSecrets[joiningSecretKey{authGen: 2, secret: "secret-x"}] = 1
	ds.lobbyMu.Unlock()

	staleComplete(999, nil)
	require.ErrorIs(t, <-errCh, proximity.ErrNotLoggedIn)

	ds.lobbyMu.RLock()
	newCount := ds.joiningSecrets[joiningSecretKey{authGen: 2, secret: "secret-x"}]
	oldCount := ds.joiningSecrets[joiningSecretKey{authGen: 1, secret: "secret-x"}]
	active := ds.activeLobbyID
	ds.lobbyMu.RUnlock()
	assert.Equal(t, 1, newCount, "stale pre-logout join callback must not decrement new session joiningSecrets")
	assert.Zero(t, oldCount)
	assert.Zero(t, active, "stale pre-logout join callback must not overwrite activeLobbyID")
}

func TestStaleAuthGenJoinFailureFinishesOldCountAndResumesCleanup(t *testing.T) {
	var (
		mu         sync.Mutex
		leftLobby  uint64
		leaveCount int
	)
	joinStarted := make(chan func(lobbyID uint64, err error), 1)
	ds := &DiscordService{
		loggedIn:              true,
		clientReady:           true,
		authGen:               1,
		pendingCleanupLobbies: make(map[uint64]pendingOrphanLobbyCleanup),
		joiningSecrets:        make(map[joiningSecretKey]int),
		orphanLeaveRetryDelay: 5 * time.Millisecond,
		createOrJoinLobbyFn: func(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error)) {
			joinStarted <- cb
		},
		leaveLobbyFn: func(lobbyID uint64, cb func(err error)) {
			mu.Lock()
			leftLobby = lobbyID
			leaveCount++
			mu.Unlock()
			cb(nil)
		},
	}

	// Start a join under authGen=1.
	errCh := make(chan error, 1)
	ds.CreateOrJoinProximityLobby("secret-d", nil, nil, func(_ uint64, err error) {
		errCh <- err
	})
	staleComplete := <-joinStarted

	// Simulate disconnect advancing authGen WITHOUT clearing joiningSecrets, and a paused orphan cleanup.
	ds.signInMu.Lock()
	ds.authGen = 2
	ds.signInMu.Unlock()
	ds.leaveOrphanLobbyWithRetry(555, "secret-d", 2)

	mu.Lock()
	assert.Zero(t, leaveCount, "orphan cleanup must stay paused while authGen=1 join is still tracked")
	mu.Unlock()

	// Failing the stale authGen=1 join must finish its count and resume pending cleanup.
	staleComplete(0, errors.New("disconnected"))
	require.Error(t, <-errCh)

	ds.lobbyMu.RLock()
	oldCount := ds.joiningSecrets[joiningSecretKey{authGen: 1, secret: "secret-d"}]
	ds.lobbyMu.RUnlock()
	assert.Zero(t, oldCount, "stale authGen=1 failure must decrement its own joiningSecrets count")

	require.Eventually(t, func() bool {
		mu.Lock()
		gotLobby := leftLobby
		gotCount := leaveCount
		mu.Unlock()
		ds.lobbyMu.RLock()
		_, stillPending := ds.pendingCleanupLobbies[555]
		ds.lobbyMu.RUnlock()
		return gotCount == 1 && gotLobby == 555 && !stillPending
	}, time.Second, 5*time.Millisecond)
}
