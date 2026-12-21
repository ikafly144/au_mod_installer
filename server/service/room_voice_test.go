package service

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/common/rest"
)

func TestRoomVoiceManager_LifecycleAndValidation(t *testing.T) {
	mgr := newRoomVoiceManager()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	validKey := strings.Repeat("a", 64)

	// Invalid keys rejected.
	for _, bad := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		_, err := mgr.get(bad)
		assert.ErrorIs(t, err, ErrRoomVoiceInvalidKey)
		_, err = mgr.set("127.0.0.1", restcommon.SetRoomVoiceStateRequest{RoomKey: bad, Enabled: true})
		assert.ErrorIs(t, err, ErrRoomVoiceInvalidKey)
	}

	// Default is false.
	got, err := mgr.get(validKey)
	require.NoError(t, err)
	assert.Equal(t, validKey, got.RoomKey)
	assert.False(t, got.Enabled)
	assert.Empty(t, got.HostKey)
	assert.True(t, got.ExpiresAt.IsZero())

	// Enable issues host key and sets TTL.
	enabled, err := mgr.set("127.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		Enabled: true,
	})
	require.NoError(t, err)
	assert.True(t, enabled.Enabled)
	assert.NotEmpty(t, enabled.HostKey)
	assert.Equal(t, now.Add(roomVoiceTTL), enabled.ExpiresAt)

	// GET never leaks host key.
	got, err = mgr.get(validKey)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Empty(t, got.HostKey)
	assert.Equal(t, enabled.ExpiresAt, got.ExpiresAt)

	// Missing or mismatched host key rejected for both enable refresh and disable.
	_, err = mgr.set("127.0.0.2", restcommon.SetRoomVoiceStateRequest{RoomKey: validKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceUnauthorized)
	_, err = mgr.set("127.0.0.2", restcommon.SetRoomVoiceStateRequest{RoomKey: validKey, HostKey: "wrong", Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceUnauthorized)
	_, err = mgr.set("127.0.0.2", restcommon.SetRoomVoiceStateRequest{RoomKey: validKey, HostKey: "wrong", Enabled: false})
	assert.ErrorIs(t, err, ErrRoomVoiceUnauthorized)

	// Matching host key refreshes TTL.
	now = now.Add(20 * time.Minute)
	refreshed, err := mgr.set("127.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		HostKey: enabled.HostKey,
		Enabled: true,
	})
	require.NoError(t, err)
	assert.True(t, refreshed.Enabled)
	assert.Equal(t, enabled.HostKey, refreshed.HostKey)
	assert.Equal(t, now.Add(roomVoiceTTL), refreshed.ExpiresAt)

	// Disable with matching host key frees room key.
	disabled, err := mgr.set("127.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		HostKey: enabled.HostKey,
		Enabled: false,
	})
	require.NoError(t, err)
	assert.False(t, disabled.Enabled)

	// Disabling an already absent room succeeds as false.
	disabledAgain, err := mgr.set("127.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		Enabled: false,
	})
	require.NoError(t, err)
	assert.False(t, disabledAgain.Enabled)

	// A new host can claim the freed room key.
	reEnabled, err := mgr.set("127.0.0.3", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		Enabled: true,
	})
	require.NoError(t, err)
	assert.True(t, reEnabled.Enabled)
	assert.NotEqual(t, enabled.HostKey, reEnabled.HostKey)

	// Expiry clears room state and allows new host claim.
	now = now.Add(roomVoiceTTL)
	got, err = mgr.get(validKey)
	require.NoError(t, err)
	assert.False(t, got.Enabled)

	afterExpiry, err := mgr.set("127.0.0.4", restcommon.SetRoomVoiceStateRequest{
		RoomKey: validKey,
		Enabled: true,
	})
	require.NoError(t, err)
	assert.True(t, afterExpiry.Enabled)
	assert.NotEmpty(t, afterExpiry.HostKey)
}

func TestRoomVoiceManager_RateLimit(t *testing.T) {
	mgr := newRoomVoiceManager()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }

	key := strings.Repeat("b", 64)
	for i := 0; i < roomVoiceMaxPerWindow; i++ {
		_, err := mgr.set("10.0.0.1", restcommon.SetRoomVoiceStateRequest{
			RoomKey: key,
			Enabled: false,
		})
		require.NoError(t, err)
	}
	_, err := mgr.set("10.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: key,
		Enabled: false,
	})
	assert.ErrorIs(t, err, ErrRoomVoiceRateLimited)

	// Window reset permits writes again.
	now = now.Add(roomVoiceRateWindow)
	_, err = mgr.set("10.0.0.1", restcommon.SetRoomVoiceStateRequest{
		RoomKey: key,
		Enabled: false,
	})
	require.NoError(t, err)
}
