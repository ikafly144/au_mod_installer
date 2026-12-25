package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

type stubFlagsClient struct {
	rest.Client
	resp        *commonrest.FlagsResponse
	etag        string
	notModified bool
	err         error
	lastETag    string
}

func (s *stubFlagsClient) GetFlags(_ context.Context, etag string) (*commonrest.FlagsResponse, string, bool, error) {
	s.lastETag = etag
	return s.resp, s.etag, s.notModified, s.err
}

func TestAppFlags_FailClosedDefaultAndRefresh(t *testing.T) {
	stub := &stubFlagsClient{
		resp: &commonrest.FlagsResponse{
			AccountID: "acc-1",
			Flags: map[string]commonrest.EvaluatedFlag{
				commonrest.FlagProximityVoiceHostEnabled:      {Enabled: true, Variant: "on"},
				commonrest.FlagProximityVoiceGuestJoinEnabled: {Enabled: false, Variant: "off"},
			},
		},
		etag: `W/"e1"`,
	}
	ctrl := proximity.NewController(nil, nil)
	defer ctrl.Close()
	app := &App{Rest: stub, Proximity: ctrl}
	app.initFlagsState()

	// Default before first fetch is fail-closed for hosting, open for guest join.
	snap := app.FlagSnapshot()
	assert.False(t, snap.HostVCEnabled)
	assert.True(t, snap.GuestVCJoinEnabled)
	assert.False(t, snap.Loaded)
	assert.False(t, app.IsHostVCAllowed())
	assert.True(t, app.IsGuestVCJoinAllowed())

	var updates []FlagSnapshot
	app.AddFlagsListener(func(fs FlagSnapshot) {
		updates = append(updates, fs)
	})
	require.Len(t, updates, 1)

	require.NoError(t, app.RefreshFlags(context.Background()))
	assert.True(t, app.IsHostVCAllowed())
	assert.False(t, app.IsGuestVCJoinAllowed())
	assert.True(t, app.FlagSnapshot().Loaded)
	require.Len(t, updates, 2)

	// Simulate transient rejection flipping controller off; 304 must re-apply cached flags to controller.
	ctrl.SetHostVCFlagAllowed(false)
	ctrl.SetGuestVCJoinFlagAllowed(true)
	stub.notModified = true
	require.NoError(t, app.RefreshFlags(context.Background()))
	assert.Equal(t, `W/"e1"`, stub.lastETag)
	assert.True(t, app.IsHostVCAllowed())
	assert.Len(t, updates, 2)

	// Host snapshot: re-applied HostVCEnabled=true allows enabling room VC.
	ctrl.OnGameSnapshot(&proximity.GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "ABCD",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         proximity.PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
	})
	ctrl.SetHostRoomVoiceEnabled(true)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)

	// Guest snapshot in a room with VC enabled: re-applied GuestVCJoinEnabled=false blocks accept/reconnect.
	guestRoomKey := proximity.ComputeRoomVoiceKey("", 0, "10.0.0.1", 22023, "GSTS")
	ctrl.OnGameSnapshot(&proximity.GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "GSTS",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         proximity.PhaseLobby,
		HostClientID:  2,
		LocalClientID: 2,
		LocalPlayerID: 1,
	})
	ctrl.SetHostRoomVoiceEnabled(true)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
	ctrl.DeclineRoomVoice()
	ctrl.OnGameSnapshot(&proximity.GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "GSTS",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         proximity.PhaseLobby,
		HostClientID:  1,
		LocalClientID: 2,
		LocalPlayerID: 1,
	})
	assert.False(t, ctrl.SnapshotViewState().CanReconnectVC)
	assert.False(t, ctrl.AcceptRoomVoiceForRoom(guestRoomKey))

	// Simulator mode keeps host/guest flags allowed even when server returns disabled flags.
	app.SetSimulatorMode(true)
	stub.notModified = false
	stub.resp.Flags[commonrest.FlagProximityVoiceHostEnabled] = commonrest.EvaluatedFlag{Enabled: false, Variant: "off"}
	require.NoError(t, app.RefreshFlags(context.Background()))
	ctrl.OnGameSnapshot(&proximity.GameSnapshot{
		Version:       2,
		Connected:     true,
		LobbyCode:     "SIM1",
		ServerIP:      "10.0.0.1",
		ServerPort:    22023,
		Phase:         proximity.PhaseLobby,
		HostClientID:  1,
		LocalClientID: 1,
		LocalPlayerID: 0,
	})
	ctrl.SetHostRoomVoiceEnabled(true)
	assert.True(t, ctrl.SnapshotViewState().RoomVCEnabled)
}
