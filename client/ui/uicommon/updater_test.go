package uicommon

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

func TestFindBranchVersion(t *testing.T) {
	info := &restcommon.VersionInfo{
		Branches: []restcommon.BranchInfo{
			{Name: "stable", Version: "v1.2.0"},
			{Name: "preview", Version: "v1.3.0-rc.1"},
			{Name: "dev", Version: "v1.4.0-alpha.1"},
		},
	}

	assert.Equal(t, "v1.2.0", FindBranchVersion(info, "stable"))
	assert.Equal(t, "v1.2.0", FindBranchVersion(info, "STABLE"))
	assert.Equal(t, "v1.3.0-rc.1", FindBranchVersion(info, "preview"))
	assert.Equal(t, "v1.4.0-alpha.1", FindBranchVersion(info, "dev"))
	assert.Equal(t, "", FindBranchVersion(info, "canary"))
	assert.Equal(t, "", FindBranchVersion(nil, "stable"))
}

type mockRestClient struct {
	versionInfo *restcommon.VersionInfo
	err         error
}

func (m *mockRestClient) ServerBaseURL() string {
	return "http://localhost"
}

func (m *mockRestClient) EnsureAccount(context.Context) (string, error) {
	return "", nil
}

func (m *mockRestClient) AccountID() string {
	return ""
}

func (m *mockRestClient) GetAuthMe(context.Context) (*restcommon.AuthMeResponse, error) {
	return nil, nil
}

func (m *mockRestClient) GetFlags(context.Context, string) (*restcommon.FlagsResponse, string, bool, error) {
	return nil, "", false, nil
}

func (m *mockRestClient) GetHealthStatus() (*restcommon.HealthStatus, error) {
	return &restcommon.HealthStatus{Status: "ok"}, nil
}

func (m *mockRestClient) GetVersionInfo() (*restcommon.VersionInfo, error) {
	return m.versionInfo, m.err
}

func (m *mockRestClient) GetModIDs(limit int, after string, before string) ([]string, error) {
	return nil, nil
}

func (m *mockRestClient) GetMod(modID string) (*modmgr.Mod, error) {
	return nil, nil
}

func (m *mockRestClient) GetModVersionIDs(modID string, limit int, after string) ([]string, error) {
	return nil, nil
}

func (m *mockRestClient) GetModVersion(modID string, versionID string) (*modmgr.ModVersion, error) {
	return nil, nil
}

func (m *mockRestClient) GetLatestModVersion(modID string) (*modmgr.ModVersion, error) {
	return nil, nil
}

func (m *mockRestClient) GetModThumbnail(modID string) ([]byte, error) {
	return nil, nil
}

func (m *mockRestClient) CheckForUpdates(installedVersions map[string]string) (map[string]*modmgr.ModVersion, error) {
	return nil, nil
}

func (m *mockRestClient) ShareGame(aupack []byte, room restcommon.RoomInfo) (*restcommon.ShareGameResponse, error) {
	return nil, nil
}

func (m *mockRestClient) UpdateSharedGameExpiration(sessionID, hostKey string) (*restcommon.ShareGameResponse, error) {
	return nil, nil
}

func (m *mockRestClient) DeleteSharedGame(sessionID, hostKey string) error {
	return nil
}

func (m *mockRestClient) GetJoinGameDownload(sessionID string) (*restcommon.JoinGameDownloadResponse, error) {
	return nil, nil
}

func (m *mockRestClient) JoinRoomVoiceSession(req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return &restcommon.RoomVoiceSessionResponse{RoomKey: req.RoomKey}, nil
}

func (m *mockRestClient) UpdateRoomVoiceSession(token string, req restcommon.RoomVoiceSessionRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return &restcommon.RoomVoiceSessionResponse{RoomKey: req.RoomKey}, nil
}

func (m *mockRestClient) LeaveRoomVoiceSession(roomKey, token string) error {
	return nil
}

func (m *mockRestClient) SetRoomVoiceState(token string, req restcommon.SetRoomVoiceStateRequest) (*restcommon.RoomVoiceSessionResponse, error) {
	return &restcommon.RoomVoiceSessionResponse{RoomKey: req.RoomKey, Enabled: req.Enabled}, nil
}

func (m *mockRestClient) SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(restcommon.RoomVoiceEvent)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestCheckForUpdatesNoUpdate(t *testing.T) {
	mock := &mockRestClient{
		versionInfo: &restcommon.VersionInfo{
			Branches: []restcommon.BranchInfo{
				{Name: "stable", Version: "v1.0.0"},
			},
		},
	}

	state := &State{
		Version: "v1.0.0",
		Rest:    mock,
	}

	state.CheckForUpdates(context.Background(), false)
}

func TestFormatBytes(t *testing.T) {
	assert.Equal(t, "500 B", formatBytes(500))
	assert.Equal(t, "1.0 KB", formatBytes(1024))
	assert.Equal(t, "1.5 MB", formatBytes(1572864))
	assert.Equal(t, "10.0 MB", formatBytes(10485760))
}

func TestResolveLatestUpdateTag(t *testing.T) {
	mock := &mockRestClient{
		versionInfo: &restcommon.VersionInfo{
			Branches: []restcommon.BranchInfo{
				{Name: "stable", Version: "v1.2.0"},
			},
		},
	}

	state := &State{
		Version: "v1.0.0",
		Rest:    mock,
	}

	// When newer version exists on server, returns the newer version
	assert.Equal(t, "v1.2.0", state.ResolveLatestUpdateTag("v1.1.0"))

	// When tag passed is already newer than or equal to server, preserves tag
	assert.Equal(t, "v1.3.0", state.ResolveLatestUpdateTag("v1.3.0"))
	assert.Equal(t, "v1.2.0", state.ResolveLatestUpdateTag("v1.2.0"))

	// When initial tag is empty, resolves to server version
	assert.Equal(t, "v1.2.0", state.ResolveLatestUpdateTag(""))

	// When Rest is nil, returns original tag
	stateNoRest := &State{
		Version: "v1.0.0",
		Rest:    nil,
	}
	assert.Equal(t, "v1.1.0", stateNoRest.ResolveLatestUpdateTag("v1.1.0"))
}

func TestCheckAvailableUpdate(t *testing.T) {
	mock := &mockRestClient{
		versionInfo: &restcommon.VersionInfo{
			Branches: []restcommon.BranchInfo{
				{Name: "stable", Version: "v1.2.0"},
			},
		},
	}

	state := &State{
		Version: "v1.0.0",
		Rest:    mock,
	}

	tag, isMandatory, err := state.CheckAvailableUpdate()
	assert.NoError(t, err)
	assert.Equal(t, "v1.2.0", tag)
	assert.True(t, isMandatory)

	// Up to date
	stateUpToDate := &State{
		Version: "v1.2.0",
		Rest:    mock,
	}
	tagUpToDate, isMandatoryUpToDate, errUpToDate := stateUpToDate.CheckAvailableUpdate()
	assert.NoError(t, errUpToDate)
	assert.Equal(t, "", tagUpToDate)
	assert.False(t, isMandatoryUpToDate)

	// Offline / no rest
	stateOffline := &State{
		Version: "v1.0.0",
		Rest:    nil,
	}
	_, _, errOffline := stateOffline.CheckAvailableUpdate()
	assert.Error(t, errOffline)
}

func TestResolveUpdateTagForDeprecatedClient(t *testing.T) {
	t.Run("accepts newer tag", func(t *testing.T) {
		mock := &mockRestClient{
			versionInfo: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v2.0.0"}},
			},
		}
		tag, err := resolveUpdateTagForDeprecatedClient(mock, nil, "v1.5.0")
		assert.NoError(t, err)
		assert.Equal(t, "v2.0.0", tag)
	})

	t.Run("rejects same or older tag", func(t *testing.T) {
		mock := &mockRestClient{
			versionInfo: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v1.5.0"}},
			},
		}
		for _, cur := range []string{"v1.5.0", "v1.6.0"} {
			tag, err := resolveUpdateTagForDeprecatedClient(mock, nil, cur)
			assert.Empty(t, tag, cur)
			assert.ErrorIs(t, err, errNoNewerVersionAvailable, cur)
		}
	})

	t.Run("falls back to stable when branch tag is older or equal", func(t *testing.T) {
		prevApp := fyne.CurrentApp()
		app := test.NewApp()
		t.Cleanup(func() { fyne.SetCurrentApp(prevApp) })
		defer app.Quit()
		app.Preferences().SetString("core.update_branch", "preview")
		mock := &mockRestClient{
			versionInfo: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{
					{Name: "preview", Version: "v1.5.0"},
					{Name: "stable", Version: "v2.0.0"},
				},
			},
		}
		tag, err := resolveUpdateTagForDeprecatedClient(mock, app, "v1.5.0")
		assert.NoError(t, err)
		assert.Equal(t, "v2.0.0", tag)
	})

	t.Run("accepts valid tag for devel or empty version", func(t *testing.T) {
		mock := &mockRestClient{
			versionInfo: &restcommon.VersionInfo{
				Branches: []restcommon.BranchInfo{{Name: "stable", Version: "v1.5.0"}},
			},
		}
		for _, cur := range []string{"(devel)", ""} {
			tag, err := resolveUpdateTagForDeprecatedClient(mock, nil, cur)
			assert.NoError(t, err, cur)
			assert.Equal(t, "v1.5.0", tag, cur)
		}
	})

	t.Run("propagates fetch error and empty release info", func(t *testing.T) {
		fetchErr := errors.New("boom")
		_, err := resolveUpdateTagForDeprecatedClient(&mockRestClient{err: fetchErr}, nil, "v1.0.0")
		assert.ErrorIs(t, err, fetchErr)

		_, err = resolveUpdateTagForDeprecatedClient(&mockRestClient{versionInfo: &restcommon.VersionInfo{}}, nil, "v1.0.0")
		assert.Error(t, err)
		assert.NotErrorIs(t, err, errNoNewerVersionAvailable)
	})
}
