package roomlegacy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func recvEvent(t *testing.T, ch <-chan restcommon.RoomVoiceEvent) restcommon.RoomVoiceEvent {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE event")
		return restcommon.RoomVoiceEvent{}
	}
}

func TestRoomVoiceManager_LifecycleAndValidation(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("a", 64)

	// Invalid room keys rejected.
	for _, bad := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		_, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: bad, ClientID: 1, HostClientID: 1})
		assert.ErrorIs(t, err, ErrRoomVoiceInvalidKey)
		err = mgr.leaveSession(bad, "tok")
		assert.ErrorIs(t, err, ErrRoomVoiceInvalidKey)
	}

	// Invalid client_id / host_client_id rejected.
	_, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 0, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceInvalidInput)
	_, err = mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 0})
	assert.ErrorIs(t, err, ErrRoomVoiceInvalidInput)

	// Host joins.
	host, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, host.SessionToken)
	assert.False(t, host.Enabled)
	assert.Equal(t, 1, host.EffectiveHostID)
	assert.True(t, host.IsAuthorizedHost)
	assert.Equal(t, uint64(1), host.Version)
	assert.Equal(t, now.Add(roomVoiceSessionTTL), host.ExpiresAt)

	// Duplicate live client_id rejected.
	_, err = mgr.joinSession(context.Background(), "10.0.0.2", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	assert.ErrorIs(t, err, ErrRoomVoiceDuplicateClient)

	// Guest joins.
	guest, err := mgr.joinSession(context.Background(), "10.0.0.2", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     2,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, guest.SessionToken)
	assert.False(t, guest.Enabled)
	assert.Equal(t, 1, guest.EffectiveHostID)
	assert.False(t, guest.IsAuthorizedHost)

	// Missing/invalid token rejected.
	_, err = mgr.setState(context.Background(), "10.0.0.1", "", "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceInvalidSession)
	_, err = mgr.setState(context.Background(), "10.0.0.1", "unknown-token", "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceInvalidSession)

	// Guest cannot change room state.
	_, err = mgr.setState(context.Background(), "10.0.0.2", guest.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceNotHost)

	// Subscribe both to SSE.
	hostSub, err := mgr.subscribeEvents(roomKey, host.SessionToken)
	require.NoError(t, err)
	defer hostSub.Unsubscribe()
	guestSub, err := mgr.subscribeEvents(roomKey, guest.SessionToken)
	require.NoError(t, err)
	defer guestSub.Unsubscribe()

	assert.True(t, hostSub.Initial.IsAuthorizedHost)
	assert.False(t, guestSub.Initial.IsAuthorizedHost)

	// Host enables VC -> both receive SSE event.
	updated, err := mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	assert.True(t, updated.Enabled)
	assert.Empty(t, updated.SessionToken)
	assert.Greater(t, updated.Version, host.Version)

	hostEv := recvEvent(t, hostSub.Events)
	guestEv := recvEvent(t, guestSub.Events)
	assert.True(t, hostEv.Enabled)
	assert.True(t, hostEv.IsAuthorizedHost)
	assert.True(t, guestEv.Enabled)
	assert.False(t, guestEv.IsAuthorizedHost)

	// Leaving last member deletes room immediately.
	require.NoError(t, mgr.leaveSession(roomKey, host.SessionToken))
	require.NoError(t, mgr.leaveSession(roomKey, guest.SessionToken))
	assert.Empty(t, mgr.rooms)

	// Idempotent leave on absent room succeeds.
	assert.NoError(t, mgr.leaveSession(roomKey, host.SessionToken))

	// Re-creating room starts with Enabled=false.
	fresh, err := mgr.joinSession(context.Background(), "10.0.0.3", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     3,
		HostClientID: 3,
	})
	require.NoError(t, err)
	assert.False(t, fresh.Enabled)
	assert.True(t, fresh.IsAuthorizedHost)
}

func TestRoomVoiceManager_SybilProtectionSameIP(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("b", 64)
	host, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.True(t, host.IsAuthorizedHost)

	// One IP registers 4 sessions all claiming client_id=99 as host -> counts as only 1 vote,
	// tying with the established EffectiveHostID=1 so host 1 keeps control.
	for i := 0; i < 4; i++ {
		now = now.Add(time.Second)
		att, err := mgr.joinSession(context.Background(), "10.0.0.99", "", "", restcommon.RoomVoiceSessionRequest{
			RoomKey:      roomKey,
			ClientID:     99 + i,
			HostClientID: 99,
		})
		require.NoError(t, err)
		assert.Equal(t, 1, att.EffectiveHostID)
		assert.False(t, att.IsAuthorizedHost)
	}

	_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
}

func TestRoomVoiceManager_ThreePlayerHostMigration(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("c", 64)
	p1, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	p2, err := mgr.joinSession(context.Background(), "10.0.0.2", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 1})
	require.NoError(t, err)
	p3, err := mgr.joinSession(context.Background(), "10.0.0.3", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 3, HostClientID: 1})
	require.NoError(t, err)

	_, err = mgr.setState(context.Background(), "10.0.0.1", p1.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)

	p2Sub, err := mgr.subscribeEvents(roomKey, p2.SessionToken)
	require.NoError(t, err)
	defer p2Sub.Unsubscribe()

	// Majority (p2 and p3 from distinct IPs) reports client 2 as new host -> instant handover.
	_, err = mgr.updateSession(context.Background(), "10.0.0.2", p2.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 2})
	require.NoError(t, err)
	_, err = mgr.updateSession(context.Background(), "10.0.0.3", p3.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 3, HostClientID: 2})
	require.NoError(t, err)

	ev := recvEvent(t, p2Sub.Events)
	assert.True(t, ev.Enabled)
	assert.Equal(t, 2, ev.EffectiveHostID)
	assert.True(t, ev.IsAuthorizedHost)

	// Old host loses authority; new host can disable VC.
	_, err = mgr.setState(context.Background(), "10.0.0.1", p1.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	assert.ErrorIs(t, err, ErrRoomVoiceNotHost)
	off, err := mgr.setState(context.Background(), "10.0.0.2", p2.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	require.NoError(t, err)
	assert.False(t, off.Enabled)
}

func TestRoomVoiceManager_TwoPlayerCrashGraceAndHandover(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("d", 64)
	p1, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	p2, err := mgr.joinSession(context.Background(), "10.0.0.2", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 1})
	require.NoError(t, err)
	_, err = mgr.setState(context.Background(), "10.0.0.1", p1.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)

	p1Sub, err := mgr.subscribeEvents(roomKey, p1.SessionToken)
	require.NoError(t, err)
	p2Sub, err := mgr.subscribeEvents(roomKey, p2.SessionToken)
	require.NoError(t, err)
	defer p2Sub.Unsubscribe()

	// Host crashes -> SSE disconnects.
	p1Sub.Unsubscribe()
	_, err = mgr.updateSession(context.Background(), "10.0.0.2", p2.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 2})
	require.NoError(t, err)

	// Within 5s grace period, p1 is retained and p2 is not yet authorized.
	now = now.Add(roomVoiceSSEDisconnectGrace - time.Second)
	mgr.reapNow()
	_, err = mgr.setState(context.Background(), "10.0.0.2", p2.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	assert.ErrorIs(t, err, ErrRoomVoiceNotHost)

	// Once 5s grace expires, reaper evicts p1 and pushes IsAuthorizedHost=true to p2.
	now = now.Add(time.Second)
	mgr.reapNow()

	ev := recvEvent(t, p2Sub.Events)
	assert.True(t, ev.Enabled)
	assert.Equal(t, 2, ev.EffectiveHostID)
	assert.True(t, ev.IsAuthorizedHost)
}

func TestRoomVoiceManager_VanillaHostMigrationAndRecovery(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("e", 64)
	p1, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	p2, err := mgr.joinSession(context.Background(), "10.0.0.2", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 1})
	require.NoError(t, err)
	_, err = mgr.setState(context.Background(), "10.0.0.1", p1.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	p2Sub, err := mgr.subscribeEvents(roomKey, p2.SessionToken)
	require.NoError(t, err)
	defer p2Sub.Unsubscribe()

	// Host migrates to vanilla player 99 (no session registered).
	_, err = mgr.updateSession(context.Background(), "10.0.0.1", p1.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 99})
	require.NoError(t, err)
	_, err = mgr.updateSession(context.Background(), "10.0.0.2", p2.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 99})
	require.NoError(t, err)

	ev := recvEvent(t, p2Sub.Events)
	assert.True(t, ev.Enabled)
	assert.Equal(t, 99, ev.EffectiveHostID)
	assert.False(t, ev.IsAuthorizedHost)

	_, err = mgr.setState(context.Background(), "10.0.0.2", p2.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	assert.ErrorIs(t, err, ErrRoomVoiceNotHost)

	// Host migrates back to Mod of Us player 2 -> control resumes automatically.
	_, err = mgr.updateSession(context.Background(), "10.0.0.1", p1.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 2})
	require.NoError(t, err)
	_, err = mgr.updateSession(context.Background(), "10.0.0.2", p2.SessionToken, "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 2, HostClientID: 2})
	require.NoError(t, err)

	ev = recvEvent(t, p2Sub.Events)
	assert.True(t, ev.Enabled)
	assert.Equal(t, 2, ev.EffectiveHostID)
	assert.True(t, ev.IsAuthorizedHost)
}

func TestRoomVoiceManager_SSEReconnectSubIDGuard(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("f", 64)
	sess, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)

	sub1, err := mgr.subscribeEvents(roomKey, sess.SessionToken)
	require.NoError(t, err)
	sub2, err := mgr.subscribeEvents(roomKey, sess.SessionToken)
	require.NoError(t, err)
	defer sub2.Unsubscribe()

	// Old sub's done channel is closed immediately.
	select {
	case <-sub1.Done:
	default:
		t.Fatal("expected superseded subscription to close")
	}

	// Calling old Unsubscribe must NOT mark the new subscription disconnected.
	sub1.Unsubscribe()
	assert.False(t, sub1.Touch())
	assert.True(t, sub2.Touch())

	now = now.Add(roomVoiceSSEDisconnectGrace + time.Second)
	mgr.reapNow()
	assert.Len(t, mgr.rooms, 1)
}

func TestRoomVoiceManager_CapacityAndRateLimits(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("1", 64)
	for i := 0; i < roomVoiceMaxSessionsPerIPRoom; i++ {
		_, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: i + 1, HostClientID: 1})
		require.NoError(t, err)
	}
	_, err := mgr.joinSession(context.Background(), "10.0.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 100, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceRoomFull)

	// Join rate limit per IP across rooms.
	ip := "10.0.0.2"
	for i := 0; i < roomVoiceMaxJoinsPerWindow; i++ {
		rk := fmt.Sprintf("%064x", i+1)
		_, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: 10, HostClientID: 10})
		require.NoError(t, err)
	}
	_, err = mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 999), ClientID: 10, HostClientID: 10})
	assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)

	now = now.Add(roomVoiceRateWindow)
	_, err = mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 999), ClientID: 10, HostClientID: 10})
	require.NoError(t, err)

	// Room capacity limit.
	mgr2 := newRoomVoiceManager()
	defer mgr2.close()
	mgr2.now = func() time.Time { return now }
	for i := 0; i < roomVoiceMaxRooms; i++ {
		rk := fmt.Sprintf("%064x", i+1000)
		_, err := mgr2.joinSession(context.Background(), fmt.Sprintf("10.1.%d.%d", i/250, i%250), "", "", restcommon.RoomVoiceSessionRequest{RoomKey: rk, ClientID: 1, HostClientID: 1})
		require.NoError(t, err)
	}
	_, err = mgr2.joinSession(context.Background(), "10.2.0.1", "", "", restcommon.RoomVoiceSessionRequest{RoomKey: fmt.Sprintf("%064x", 99999), ClientID: 1, HostClientID: 1})
	assert.ErrorIs(t, err, ErrRoomVoiceCapacity)
}

func TestRoomVoiceManager_SeparatedRateLimitsForHeartbeatsAndState(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("2", 64)
	ip := "10.0.0.50"
	tokens := make([]string, 0, roomVoiceMaxSessionsPerIPRoom)
	for i := 0; i < roomVoiceMaxSessionsPerIPRoom; i++ {
		rs, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
			RoomKey:      roomKey,
			ClientID:     i + 1,
			HostClientID: 1,
		})
		require.NoError(t, err)
		tokens = append(tokens, rs.SessionToken)
	}

	// 8 sessions sending 20 heartbeats each (160 total < 10 min) must NOT starve setState.
	for round := 0; round < 20; round++ {
		now = now.Add(20 * time.Second)
		for i, tok := range tokens {
			_, err := mgr.updateSession(context.Background(), ip, tok, "", restcommon.RoomVoiceSessionRequest{
				RoomKey:      roomKey,
				ClientID:     i + 1,
				HostClientID: 1,
			})
			require.NoError(t, err)
		}
	}
	st, err := mgr.setState(context.Background(), ip, tokens[0], "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	assert.True(t, st.Enabled)

	// State write rate limit is still enforced independently.
	for i := 1; i < roomVoiceMaxStateWritesPerWindow; i++ {
		_, err = mgr.setState(context.Background(), ip, tokens[0], "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
		require.NoError(t, err)
	}
	_, err = mgr.setState(context.Background(), ip, tokens[0], "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)

	// Heartbeat rate limit is enforced per session at roomVoiceMaxHeartbeatsPerWindow.
	now = now.Add(roomVoiceRateWindow)
	fresh, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	for i := 0; i < roomVoiceMaxHeartbeatsPerWindow; i++ {
		_, err = mgr.updateSession(context.Background(), ip, fresh.SessionToken, "", restcommon.RoomVoiceSessionRequest{
			RoomKey:      roomKey,
			ClientID:     1,
			HostClientID: 1,
		})
		require.NoError(t, err)
	}
	_, err = mgr.updateSession(context.Background(), ip, fresh.SessionToken, "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)
}

func TestRoomVoiceManager_SameIPUnauthorizedSpamDoesNotStarveAuthorizedHost(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("4", 64)
	ip := "10.0.0.77"
	host, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	guest, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     2,
		HostClientID: 1,
	})
	require.NoError(t, err)

	st, err := mgr.setState(context.Background(), ip, host.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	require.NoError(t, err)
	assert.True(t, st.Enabled)

	// Exhaust rejected-auth IP budget using invalid tokens and guest host-only state writes.
	var sawRateLimited bool
	for i := 0; i < roomVoiceMaxRejectedAuthPerWindow+10; i++ {
		if i%2 == 0 {
			_, err = mgr.setState(context.Background(), ip, "invalid-token", "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
		} else {
			_, err = mgr.setState(context.Background(), ip, guest.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
		}
		if errors.Is(err, ErrRoomVoiceRateLimited) {
			sawRateLimited = true
		} else {
			require.Error(t, err)
		}
	}
	assert.True(t, sawRateLimited, "unauthorized spam from same IP should hit rejected-auth rate limit")

	// Legitimate host from the same IP must still be able to disable VC and send heartbeats.
	st, err = mgr.setState(context.Background(), ip, host.SessionToken, "", "", restcommon.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: false})
	require.NoError(t, err)
	assert.False(t, st.Enabled)

	hb, err := mgr.updateSession(context.Background(), ip, host.SessionToken, "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.False(t, hb.Enabled)
}

func TestRoomVoiceManager_JoinNonceIdempotentRetry(t *testing.T) {
	mgr := newRoomVoiceManager()
	defer mgr.close()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	roomKey := strings.Repeat("3", 64)
	ip := "10.0.0.60"

	// Invalid nonces are rejected.
	for _, bad := range []string{"short", "contains spaces 123456", strings.Repeat("z", 129)} {
		_, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
			RoomKey:      roomKey,
			ClientID:     1,
			HostClientID: 1,
			JoinNonce:    bad,
		})
		assert.ErrorIs(t, err, ErrRoomVoiceInvalidInput)
	}

	// Fill up all 8 slots for this IP; the 8th slot uses a nonce.
	for i := 0; i < roomVoiceMaxSessionsPerIPRoom-1; i++ {
		_, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
			RoomKey:      roomKey,
			ClientID:     i + 1,
			HostClientID: 1,
		})
		require.NoError(t, err)
	}
	nonce := "nonce_0123456789abcdef_ABCDEFGH"
	first, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     8,
		HostClientID: 1,
		JoinNonce:    nonce,
	})
	require.NoError(t, err)
	require.NotEmpty(t, first.SessionToken)

	// Idempotent retry with matching (RoomKey, ClientID, IP, JoinNonce) succeeds even when IP room cap is full.
	now = now.Add(5 * time.Second)
	retry, err := mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     8,
		HostClientID: 1,
		JoinNonce:    nonce,
	})
	require.NoError(t, err)
	assert.Equal(t, first.SessionToken, retry.SessionToken)

	// Missing nonce, mismatched nonce, or different IP MUST fail with ErrRoomVoiceDuplicateClient.
	_, err = mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     8,
		HostClientID: 1,
	})
	assert.ErrorIs(t, err, ErrRoomVoiceDuplicateClient)

	_, err = mgr.joinSession(context.Background(), ip, "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     8,
		HostClientID: 1,
		JoinNonce:    "other_0123456789abcdef_ABCDEFGH",
	})
	assert.ErrorIs(t, err, ErrRoomVoiceDuplicateClient)

	_, err = mgr.joinSession(context.Background(), "10.0.0.61", "", "", restcommon.RoomVoiceSessionRequest{
		RoomKey:      roomKey,
		ClientID:     8,
		HostClientID: 1,
		JoinNonce:    nonce,
	})
	assert.ErrorIs(t, err, ErrRoomVoiceDuplicateClient)
}

type fakeVoicePolicy struct {
	mu             sync.Mutex
	activeSlots    map[string]bool
	checkHostAllow bool
	maxRooms       int64
	globalMaxErr   error
	acquireErr     error
	onAcquire      func(roomKey string)
	onRelease      func(roomKey string)
	releaseCalls   []string
}

func newFakeVoicePolicy(maxRooms int64) *fakeVoicePolicy {
	return &fakeVoicePolicy{
		activeSlots:    make(map[string]bool),
		checkHostAllow: true,
		maxRooms:       maxRooms,
	}
}

func (f *fakeVoicePolicy) CheckHostEnable(context.Context, string, string) (bool, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkHostAllow, f.maxRooms, nil
}

func (f *fakeVoicePolicy) CheckGuestJoin(context.Context, string, string) (bool, error) {
	return true, nil
}

func (f *fakeVoicePolicy) GlobalMaxActiveVCRooms(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.globalMaxErr != nil {
		return 0, f.globalMaxErr
	}
	return f.maxRooms, nil
}

func (f *fakeVoicePolicy) AcquireActiveVCRoom(_ context.Context, roomKey string, maxRooms int64) (bool, error) {
	f.mu.Lock()
	cb := f.onAcquire
	acqErr := f.acquireErr
	f.mu.Unlock()
	if cb != nil {
		cb(roomKey)
	}
	if acqErr != nil {
		return false, acqErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeSlots[roomKey] {
		return true, nil
	}
	if int64(len(f.activeSlots)) >= maxRooms {
		return false, nil
	}
	f.activeSlots[roomKey] = true
	return true, nil
}

func (f *fakeVoicePolicy) TouchActiveVCRoom(_ context.Context, roomKey string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeSlots[roomKey], nil
}

func (f *fakeVoicePolicy) ReleaseActiveVCRoom(_ context.Context, roomKey string) error {
	f.mu.Lock()
	cb := f.onRelease
	f.releaseCalls = append(f.releaseCalls, roomKey)
	delete(f.activeSlots, roomKey)
	f.mu.Unlock()
	if cb != nil {
		cb(roomKey)
	}
	return nil
}

func TestRoomVoiceManager_SlotSerializationAndRollbackSafety(t *testing.T) {
	t.Run("rate-limited enable releases own slot when disabled and never deletes active slot", func(t *testing.T) {
		mgr := newRoomVoiceManager()
		defer mgr.close()
		policy := newFakeVoicePolicy(1)
		mgr.setPolicy(policy)
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		mgr.now = func() time.Time { return now }

		roomKey := strings.Repeat("7", 64)
		host, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-host", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: roomKey, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)

		// Exhaust 60 state writes with room disabled at the end (59 on/off toggles leave room enabled at 59 -> turn off at 60).
		mgr.mu.Lock()
		r := mgr.rooms[roomKey]
		s := r.SessionsByToken[host.SessionToken]
		s.StateRate = ipRateState{WindowStart: now, Count: roomVoiceMaxStateWritesPerWindow}
		mgr.mu.Unlock()

		// Attempted enable while disabled hits rate limit after AcquireActiveVCRoom -> slot MUST be released (not leaked).
		_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomKey, Enabled: true,
		})
		assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)
		policy.mu.Lock()
		assert.Empty(t, policy.activeSlots, "failed enable on disabled room must release its acquired slot")
		policy.mu.Unlock()

		// Now reset state rate window cleanly (without expiring the 90s session TTL), enable,
		// then simulate a rate-limited re-enable -> slot MUST stay held.
		mgr.mu.Lock()
		s.StateRate = ipRateState{}
		mgr.mu.Unlock()
		_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomKey, Enabled: true,
		})
		require.NoError(t, err)
		mgr.mu.Lock()
		s.StateRate = ipRateState{WindowStart: now, Count: roomVoiceMaxStateWritesPerWindow}
		mgr.mu.Unlock()
		_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomKey, Enabled: true,
		})
		assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)
		policy.mu.Lock()
		assert.True(t, policy.activeSlots[roomKey], "failed enable on already-enabled room must keep active slot")
		policy.mu.Unlock()
	})

	t.Run("stale release skips re-activated room slot", func(t *testing.T) {
		mgr := newRoomVoiceManager()
		defer mgr.close()
		policy := newFakeVoicePolicy(1)
		mgr.setPolicy(policy)
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		mgr.now = func() time.Time { return now }

		roomKey := strings.Repeat("8", 64)
		host, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-host", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: roomKey, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomKey, Enabled: true,
		})
		require.NoError(t, err)

		// Even if an old reaper passes roomKey to releaseRoomsBestEffort, the active room's slot is preserved.
		mgr.releaseRoomsBestEffort([]string{roomKey})
		policy.mu.Lock()
		assert.True(t, policy.activeSlots[roomKey])
		assert.Empty(t, policy.releaseCalls)
		policy.mu.Unlock()
	})

	t.Run("setState releases other expired room after releasing own room lock", func(t *testing.T) {
		mgr := newRoomVoiceManager()
		defer mgr.close()
		policy := newFakeVoicePolicy(10)
		mgr.setPolicy(policy)
		base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		now := base
		mgr.now = func() time.Time { return now }

		roomA := strings.Repeat("a", 64)
		expA := strings.Repeat("c", 64)
		hostA, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-a", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: roomA, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		expHostA, err := mgr.joinSession(context.Background(), "10.0.0.3", "acc-ea", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: expA, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		_, err = mgr.setState(context.Background(), "10.0.0.3", expHostA.SessionToken, "acc-ea", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: expA, Enabled: true,
		})
		require.NoError(t, err)

		// Expire expA while keeping hostA alive.
		now = base.Add(roomVoiceSessionTTL + time.Second)
		mgr.mu.Lock()
		mgr.rooms[roomA].SessionsByToken[hostA.SessionToken].ExpiresAt = now.Add(roomVoiceSessionTTL)
		mgr.mu.Unlock()

		// Verify lockRoom(roomA) is NOT held while releasing expA (nested lock order would time out).
		lockAcquired := make(chan bool, 1)
		policy.mu.Lock()
		policy.onRelease = func(roomKey string) {
			if roomKey != expA {
				return
			}
			done := make(chan struct{})
			go func() {
				unlock := mgr.lockRoom(roomA)
				unlock()
				close(done)
			}()
			select {
			case <-done:
				lockAcquired <- true
			case <-time.After(time.Second):
				lockAcquired <- false
			}
		}
		policy.mu.Unlock()

		_, err = mgr.setState(context.Background(), "10.0.0.1", hostA.SessionToken, "acc-a", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomA, Enabled: false,
		})
		require.NoError(t, err)
		select {
		case ok := <-lockAcquired:
			assert.True(t, ok, "lockRoom(roomA) must be acquirable while releasing other expired room expA")
		case <-time.After(2 * time.Second):
			t.Fatal("onRelease hook was not called for expired room expA")
		}
		policy.mu.Lock()
		assert.False(t, policy.activeSlots[expA])
		policy.mu.Unlock()
	})

	t.Run("setState enable releases expired other room before capacity check", func(t *testing.T) {
		mgr := newRoomVoiceManager()
		defer mgr.close()
		policy := newFakeVoicePolicy(1)
		mgr.setPolicy(policy)
		base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		now := base
		mgr.now = func() time.Time { return now }

		expA := strings.Repeat("c", 64)
		roomB := strings.Repeat("b", 64)
		expHostA, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-ea", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: expA, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		_, err = mgr.setState(context.Background(), "10.0.0.1", expHostA.SessionToken, "acc-ea", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: expA, Enabled: true,
		})
		require.NoError(t, err)

		// Join roomB first, then advance past expA session TTL (90s) while keeping roomB alive
		// so expA is still present when setState(Enabled: true) runs.
		hostB, err := mgr.joinSession(context.Background(), "10.0.0.2", "acc-b", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: roomB, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		now = base.Add(roomVoiceSessionTTL + time.Second)
		mgr.mu.Lock()
		mgr.rooms[roomB].SessionsByToken[hostB.SessionToken].ExpiresAt = now.Add(roomVoiceSessionTTL)
		mgr.mu.Unlock()

		resp, err := mgr.setState(context.Background(), "10.0.0.2", hostB.SessionToken, "acc-b", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomB, Enabled: true,
		})
		require.NoError(t, err)
		assert.True(t, resp.Enabled)

		policy.mu.Lock()
		assert.False(t, policy.activeSlots[expA])
		assert.True(t, policy.activeSlots[roomB])
		assert.Contains(t, policy.releaseCalls, expA)
		policy.mu.Unlock()
	})

	t.Run("close releases all active VC room slots", func(t *testing.T) {
		mgr := newRoomVoiceManager()
		policy := newFakeVoicePolicy(10)
		mgr.setPolicy(policy)
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		mgr.now = func() time.Time { return now }

		roomKey := strings.Repeat("9", 64)
		host, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-host", "v2.0.0", restcommon.RoomVoiceSessionRequest{
			RoomKey: roomKey, ClientID: 1, HostClientID: 1,
		})
		require.NoError(t, err)
		_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
			RoomKey: roomKey, Enabled: true,
		})
		require.NoError(t, err)

		mgr.close()
		policy.mu.Lock()
		assert.Empty(t, policy.activeSlots)
		assert.Contains(t, policy.releaseCalls, roomKey)
		policy.mu.Unlock()
	})

	t.Run("recoverLostSlot fails closed on GlobalMaxActiveVCRooms and AcquireActiveVCRoom errors", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			globalMaxErr error
			acquireErr   error
		}{
			{name: "GlobalMaxActiveVCRooms error", globalMaxErr: errors.New("valkey down")},
			{name: "AcquireActiveVCRoom error", acquireErr: errors.New("valkey timeout")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mgr := newRoomVoiceManager()
				defer mgr.close()
				policy := newFakeVoicePolicy(10)
				mgr.setPolicy(policy)
				now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
				mgr.now = func() time.Time { return now }

				roomKey := strings.Repeat("e", 64)
				host, err := mgr.joinSession(context.Background(), "10.0.0.1", "acc-host", "v2.0.0", restcommon.RoomVoiceSessionRequest{
					RoomKey: roomKey, ClientID: 1, HostClientID: 1,
				})
				require.NoError(t, err)
				sub, err := mgr.subscribeEvents(roomKey, host.SessionToken)
				require.NoError(t, err)
				defer sub.Unsubscribe()

				_, err = mgr.setState(context.Background(), "10.0.0.1", host.SessionToken, "acc-host", "v2.0.0", restcommon.SetRoomVoiceStateRequest{
					RoomKey: roomKey, Enabled: true,
				})
				require.NoError(t, err)
				evOn := recvEvent(t, sub.Events)
				assert.True(t, evOn.Enabled)

				policy.mu.Lock()
				policy.globalMaxErr = tc.globalMaxErr
				policy.acquireErr = tc.acquireErr
				policy.releaseCalls = nil
				policy.mu.Unlock()

				mgr.recoverLostSlot(context.Background(), roomKey)

				evOff := recvEvent(t, sub.Events)
				assert.False(t, evOff.Enabled)
				assert.Greater(t, evOff.Version, evOn.Version)

				policy.mu.Lock()
				assert.Contains(t, policy.releaseCalls, roomKey)
				assert.False(t, policy.activeSlots[roomKey])
				policy.mu.Unlock()
			})
		}
	})
}
