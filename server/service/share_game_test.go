package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/common/rest"
)

func TestShareGameDedupeKeyPreventsPipeCollision(t *testing.T) {
	mgr := newShareGameManager()
	aupack := []byte("test-pack")

	rs1, err := mgr.create("127.0.0.1", restcommon.ShareGameRequest{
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

	rs2, err := mgr.create("127.0.0.1", restcommon.ShareGameRequest{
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

	dl, err := mgr.getDownload(rs2.SessionID)
	require.NoError(t, err)
	assert.Equal(t, "2026.9", dl.Room.GameVersion)
	assert.Equal(t, "v1|6.0", dl.Room.LauncherVersion)
}
