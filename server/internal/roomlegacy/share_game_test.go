package roomlegacy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestShareGameDedupeKeyPreventsPipeCollision(t *testing.T) {
	mgr := newShareGameManager()
	aupack := []byte("test-pack")

	rs1, err := mgr.create(RoomPoolV2, "127.0.0.1", restcommon.ShareGameRequest{
		Aupack: aupack,
		Room: restcommon.RoomInfo{
			LobbyCode:       "ABCDEF",
			MatchMakerIp:    "mm.example.com",
			MatchMakerPort:  443,
			GameVersion:     "2026.9|v1",
			LauncherVersion: "6.0",
		},
	})
	require.NoError(t, err)

	rs2, err := mgr.create(RoomPoolV2, "127.0.0.1", restcommon.ShareGameRequest{
		Aupack: aupack,
		Room: restcommon.RoomInfo{
			LobbyCode:       "ABCDEF",
			MatchMakerIp:    "mm.example.com",
			MatchMakerPort:  443,
			GameVersion:     "2026.9",
			LauncherVersion: "v1|6.0",
		},
	})
	require.NoError(t, err)
	assert.NotEqual(t, rs1.SessionID, rs2.SessionID)

	dl, err := mgr.getDownload(RoomPoolV2, rs2.SessionID)
	require.NoError(t, err)
	assert.Equal(t, "2026.9", dl.Room.GameVersion)
	assert.Equal(t, "v1|6.0", dl.Room.LauncherVersion)
}

func TestShareGameCleanupPrunesRateByIPAndRejectsBadHostKey(t *testing.T) {
	mgr := newShareGameManager()
	rs, err := mgr.create(RoomPoolV2, "127.0.0.1", restcommon.ShareGameRequest{
		Aupack: []byte("pack"),
		Room:   restcommon.RoomInfo{LobbyCode: "ABCDEF"},
	})
	require.NoError(t, err)
	assert.ErrorIs(t, mgr.delete(RoomPoolV2, rs.SessionID, "wrong-key"), ErrShareGameUnauthorized)
	_, err = mgr.updateExpiration(RoomPoolV2, rs.SessionID, "wrong-key")
	assert.ErrorIs(t, err, ErrShareGameUnauthorized)

	mgr.mu.Lock()
	require.Contains(t, mgr.rateByIP, "127.0.0.1")
	mgr.cleanupLocked(time.Now().Add(shareGameRateWindow + time.Second))
	assert.NotContains(t, mgr.rateByIP, "127.0.0.1")
	mgr.mu.Unlock()
}
