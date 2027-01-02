package core

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func TestApp_ParseJoinGameURI(t *testing.T) {
	app := &App{}

	t.Run("valid v3 join game URI without error_type", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-token-123?server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv3")
		require.NoError(t, err)
		assert.Equal(t, JoinGameVersionV3, link.Version)
		assert.Equal(t, "test-token-123", link.JoinToken)
		assert.Equal(t, "http://localhost:8080/api/v3", link.ServerBase)
		assert.Empty(t, link.ErrorType)
	})

	t.Run("valid v3 join game URI with error_type", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-token-123?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv3")
		require.NoError(t, err)
		assert.Equal(t, "test-token-123", link.JoinToken)
		assert.Equal(t, "http://localhost:8080/api/v3", link.ServerBase)
		assert.Equal(t, "invalid_session", link.ErrorType)
	})

	t.Run("ignores legacy or arbitrary error query parameter", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-token-123?error=arbitrary_text&server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv3")
		require.NoError(t, err)
		assert.Equal(t, "test-token-123", link.JoinToken)
		assert.Equal(t, "http://localhost:8080/api/v3", link.ServerBase)
		assert.Empty(t, link.ErrorType)
	})

	t.Run("invalid scheme", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("http://join_game/v3/test-room-123?server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid join game URI")
	})

	t.Run("invalid host", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://other_host/v3/test-room-123?server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid join game URI")
	})

	t.Run("unsupported legacy and future versions", func(t *testing.T) {
		for _, ver := range []string{"v1", "v2", "v4"} {
			_, err := app.ParseJoinGameURI("mod-of-us://join_game/" + ver + "/test-room-123?server=http%3A%2F%2Flocalhost%3A8080")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unsupported join game URI version")
		}
	})

	t.Run("missing server", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-room-123")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "join game URI missing server")
	})

	t.Run("invalid server URL", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-room-123?server=not-a-valid-url")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid join game URI server")
	})
}

type mockModVersionRestClient struct {
	rest.Client
	versions map[string]*modmgr.ModVersion
}

func (m *mockModVersionRestClient) GetModVersion(modID, versionID string) (*modmgr.ModVersion, error) {
	if v, ok := m.versions[modID+":"+versionID]; ok {
		return v, nil
	}
	return &modmgr.ModVersion{
		ModVersionDetails: model.ModVersionDetails{
			ModID:     modID,
			VersionID: versionID,
		},
	}, nil
}

func encodeTestProfileURI(t *testing.T, version string, payload any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	var buf bytes.Buffer
	b64 := base64.NewEncoder(base64.RawURLEncoding, &buf)
	zw := zlib.NewWriter(b64)
	_, err = zw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, b64.Close())
	return "mod-of-us://profile/" + version + "/" + buf.String()
}

func TestApp_SharedProfileURI_V1AndV2(t *testing.T) {
	pm, err := profile.NewManager(t.TempDir())
	require.NoError(t, err)
	app := &App{
		Version:        "1.2.3",
		ProfileManager: pm,
		Rest:           &mockModVersionRestClient{},
	}

	t.Run("export and import v2 round-trip preserves explicit off and on", func(t *testing.T) {
		offProf := profile.Profile{
			ID:   uuid.New(),
			Name: "ModdedOff",
			ModVersions: map[string]modmgr.ModVersion{
				"mod-a": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-a", VersionID: "1.0.0"}},
			},
			UpdatedAt: time.Now().UTC().Truncate(time.Second),
		}
		offProf.SetLobbyUtilsEnabled(false)

		uriOff, err := app.ExportProfile(offProf)
		require.NoError(t, err)
		assert.Contains(t, uriOff, "mod-of-us://profile/v2/")

		decodedOff, err := app.HandleSharedProfile(uriOff)
		require.NoError(t, err)
		assert.Equal(t, profile.SharedProfileSchemaV2, decodedOff.SchemaVersion)
		assert.False(t, decodedOff.IsLobbyUtilsEnabled())
		assert.Equal(t, "1.2.3", decodedOff.LauncherVersion)

		importedOff, err := app.ImportSharedProfile(decodedOff, nil)
		require.NoError(t, err)
		assert.NotNil(t, importedOff.Features)
		assert.Empty(t, importedOff.Features)
		assert.False(t, importedOff.IsLobbyUtilsEnabled())

		onProf := offProf.Clone()
		onProf.ID = uuid.New()
		onProf.SetLobbyUtilsEnabled(true)
		uriOn, err := app.ExportProfile(onProf)
		require.NoError(t, err)
		decodedOn, err := app.HandleSharedProfile(uriOn)
		require.NoError(t, err)
		assert.True(t, decodedOn.IsLobbyUtilsEnabled())
		importedOn, err := app.ImportSharedProfile(decodedOn, nil)
		require.NoError(t, err)
		assert.True(t, importedOn.IsLobbyUtilsEnabled())
	})

	t.Run("decodes legacy v1 URI with and without lobby-utils", func(t *testing.T) {
		idOn := uuid.New()
		v1On := encodeTestProfileURI(t, "v1", map[string]any{
			"id":           idOn,
			"name":         "LegacyOn",
			"mod_versions": map[string]string{"mod-a": "1.0.0", "lobby-utils": "v1.5.2"},
		})
		decodedOn, err := app.HandleSharedProfile(v1On)
		require.NoError(t, err)
		assert.Equal(t, profile.SharedProfileSchemaV1, decodedOn.SchemaVersion)
		assert.True(t, decodedOn.IsLobbyUtilsEnabled())
		assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, decodedOn.ModVersions)

		idOff := uuid.New()
		v1Off := encodeTestProfileURI(t, "v1", map[string]any{
			"id":           idOff,
			"name":         "LegacyOff",
			"mod_versions": map[string]string{"mod-a": "1.0.0"},
		})
		decodedOff, err := app.HandleSharedProfile(v1Off)
		require.NoError(t, err)
		assert.Equal(t, profile.SharedProfileSchemaV1, decodedOff.SchemaVersion)
		assert.False(t, decodedOff.IsLobbyUtilsEnabled())

		importedOff, err := app.ImportSharedProfile(decodedOff, nil)
		require.NoError(t, err)
		assert.NotNil(t, importedOff.Features)
		assert.Empty(t, importedOff.Features)
		assert.False(t, importedOff.IsLobbyUtilsEnabled())
	})

	t.Run("rejects unsupported v3 URI", func(t *testing.T) {
		v3 := encodeTestProfileURI(t, "v3", map[string]any{"id": uuid.New(), "name": "Future"})
		_, err := app.HandleSharedProfile(v3)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported profile version: v3")
	})
}

func TestApp_ActiveJoinableShareForLobby(t *testing.T) {
	now := time.Now()
	profileID := uuid.New()
	isHostTrue := true
	isHostFalse := false
	baseLobby := &IPCLobbyInfo{
		IsConnected:    true,
		GameState:      "Joined",
		LobbyCode:      "ABCDEF",
		ServerIP:       "10.0.0.1",
		ServerPort:     22023,
		MatchMakerIp:   "match.example.com",
		MatchMakerPort: 443,
		IsHost:         &isHostTrue,
		JoinedPlayers:  2,
		MaxPlayers:     15,
	}
	roomKey := RoomKeyForCache(commonrest.RoomInfo{
		LobbyCode:       baseLobby.LobbyCode,
		ServerIP:        baseLobby.ServerIP,
		ServerPort:      uint16(baseLobby.ServerPort),
		MatchMakerIp:    baseLobby.MatchMakerIp,
		MatchMakerPort:  uint16(baseLobby.MatchMakerPort),
		GameVersion:     "2026.9.29",
		LauncherVersion: "v2.0.0",
	}, profileID)
	validShare := SharedRoomLink{
		RoomKey:        roomKey,
		RoomID:         "room-123",
		ShareMode:      RoomShareModePublic,
		FriendsOpen:    true,
		DiscordJoinURL: "https://example.com/api/v3/join/AbCdEfGhIjKlMnOpQrStUvWx",
		ShareExpiresAt: now.Add(time.Hour),
	}

	app := &App{}
	app.SetSharedRoom(validShare)
	got, ok := app.activeJoinableShareForLobby(profileID, baseLobby, now)
	assert.True(t, ok)
	assert.Equal(t, validShare.DiscordJoinURL, got.DiscordJoinURL)

	// Private room (FriendsOpen=false) is not joinable via Discord/friends even with an external temp link.
	privateShare := validShare
	privateShare.ShareMode = RoomShareModePrivate
	privateShare.FriendsOpen = false
	privateShare.ShareLinkURL = "https://example.com/api/v3/join/TempLink1234567890123456"
	privateShare.ShareLinkExpiresAt = now.Add(15 * time.Minute)
	app.SetSharedRoom(privateShare)
	_, ok = app.activeJoinableShareForLobby(profileID, baseLobby, now)
	assert.False(t, ok)
	expiredTemp, shouldDelete := app.ClearExpiredTempJoinLink(now.Add(16 * time.Minute))
	assert.True(t, expiredTemp)
	assert.True(t, shouldDelete)

	// Restore validShare and check guest / started / empty / stale / expired / length guards.
	app.SetSharedRoom(validShare)
	guestLobby := *baseLobby
	guestLobby.IsHost = &isHostFalse
	_, ok = app.activeJoinableShareForLobby(profileID, &guestLobby, now)
	assert.False(t, ok)

	// Started game is not joinable.
	startedLobby := *baseLobby
	startedLobby.GameState = "Started"
	_, ok = app.activeJoinableShareForLobby(profileID, &startedLobby, now)
	assert.False(t, ok)

	// Missing player counts is not joinable.
	emptyLobby := *baseLobby
	emptyLobby.MaxPlayers = 0
	_, ok = app.activeJoinableShareForLobby(profileID, &emptyLobby, now)
	assert.False(t, ok)

	// Stale share cache from another room or profile is rejected.
	otherRoomLobby := *baseLobby
	otherRoomLobby.LobbyCode = "ZZZZZZ"
	_, ok = app.activeJoinableShareForLobby(profileID, &otherRoomLobby, now)
	assert.False(t, ok)
	_, ok = app.activeJoinableShareForLobby(uuid.New(), baseLobby, now)
	assert.False(t, ok)

	// Expired, empty, or overly long URL (>128 bytes) is rejected.
	expired := validShare
	expired.ShareExpiresAt = now.Add(-time.Second)
	app.SetSharedRoom(expired)
	_, ok = app.activeJoinableShareForLobby(profileID, baseLobby, now)
	assert.False(t, ok)

	emptyURL := validShare
	emptyURL.DiscordJoinURL = ""
	app.SetSharedRoom(emptyURL)
	_, ok = app.activeJoinableShareForLobby(profileID, baseLobby, now)
	assert.False(t, ok)

	tooLong := validShare
	tooLong.DiscordJoinURL = "https://example.com/" + strings.Repeat("a", 120)
	app.SetSharedRoom(tooLong)
	_, ok = app.activeJoinableShareForLobby(profileID, baseLobby, now)
	assert.False(t, ok)
}

type stubRoomShareRestClient struct {
	rest.Client
	mu          sync.Mutex
	baseURL     string
	hbReq       commonrest.RoomHeartbeatRequest
	hbCh        chan struct{}
	hbReleaseCh chan struct{}
	hbResp      *commonrest.RoomSnapshotResponse
	deleteCalls []string
}

func (s *stubRoomShareRestClient) ServerBaseURL() string {
	return s.baseURL
}

func (s *stubRoomShareRestClient) DeleteRoomShare(_ context.Context, roomID string) error {
	s.mu.Lock()
	s.deleteCalls = append(s.deleteCalls, roomID)
	s.mu.Unlock()
	return nil
}

func (s *stubRoomShareRestClient) HeartbeatRoom(_ context.Context, _ string, req commonrest.RoomHeartbeatRequest) (*commonrest.RoomSnapshotResponse, error) {
	s.mu.Lock()
	s.hbReq = req
	s.mu.Unlock()
	if s.hbCh != nil {
		close(s.hbCh)
	}
	if s.hbReleaseCh != nil {
		<-s.hbReleaseCh
	}
	return s.hbResp, nil
}

func TestApp_RoomShareModePersistenceAndStaleHeartbeatGuard(t *testing.T) {
	now := time.Now()
	profileID := uuid.New()
	isHost := true
	lobby := &IPCLobbyInfo{
		IsConnected:    true,
		GameState:      "Joined",
		LobbyCode:      "XYZ123",
		ServerIP:       "10.0.0.2",
		ServerPort:     22023,
		MatchMakerIp:   "match.example.com",
		MatchMakerPort: 443,
		IsHost:         &isHost,
		JoinedPlayers:  1,
		MaxPlayers:     10,
	}
	roomInfo := commonrest.RoomInfo{
		LobbyCode:       lobby.LobbyCode,
		ServerIP:        lobby.ServerIP,
		ServerPort:      uint16(lobby.ServerPort),
		MatchMakerIp:    lobby.MatchMakerIp,
		MatchMakerPort:  uint16(lobby.MatchMakerPort),
		GameVersion:     "2026.9.29",
		LauncherVersion: "v2.0.0",
	}
	roomKey := RoomKeyForCache(roomInfo, profileID)

	stub := &stubRoomShareRestClient{
		baseURL:     "https://example.com/api/v3",
		hbCh:        make(chan struct{}),
		hbReleaseCh: make(chan struct{}),
		hbResp: &commonrest.RoomSnapshotResponse{
			Room: commonrest.RoomView{
				RoomID: "room-hb",
				Share: &commonrest.RoomShareView{
					Available:       true,
					FriendsOpen:     true,
					ShareGeneration: 2,
					ExpiresAt:       now.Add(30 * time.Minute),
					JoinLink: &commonrest.RoomJoinLinkView{
						URL:       "/join/OldLinkToken123456789012",
						ExpiresAt: now.Add(15 * time.Minute),
					},
				},
			},
		},
	}

	app := &App{
		Rest:             stub,
		runningProfileID: profileID,
		lobbyInfo:        lobby,
	}

	// Default mode is public; switching to private persists across sync cache invalidation.
	app.SetSharedRoom(SharedRoomLink{
		RoomKey:         roomKey,
		RoomID:          "room-hb",
		ShareMode:       RoomShareModePublic,
		ShareGeneration: 2,
		FriendsOpen:     true,
		ShareExpiresAt:  now.Add(30 * time.Minute),
	})
	hasRoom, shouldDelete := app.UpdateSharedRoomMode(roomKey, RoomShareModePrivate)
	assert.True(t, hasRoom)
	assert.True(t, shouldDelete)
	app.InvalidateCachedRoomShareSync()
	assert.Equal(t, RoomShareModePrivate, app.CurrentRoomShareMode())
	assert.False(t, app.IsCurrentRoomPublic())
	assert.Equal(t, commonrest.RoomVisibilityInviteOnly, app.currentRoomVisibility())
	assert.Equal(t, []string{"room-hb"}, stub.deleteCalls)

	// Clearing mode resets back to default (public).
	app.ClearCurrentRoomShareMode()
	assert.Equal(t, RoomShareModePublic, app.CurrentRoomShareMode())

	// SetTempJoinLink returns false when RoomID does not match and true when it matches.
	app.SetSharedRoom(SharedRoomLink{
		RoomKey:         roomKey,
		RoomID:          "room-hb",
		ShareMode:       RoomShareModePublic,
		ShareGeneration: 2,
		FriendsOpen:     true,
		ShareExpiresAt:  now.Add(30 * time.Minute),
		ShareLinkURL:    "https://example.com/api/v3/join/OldLinkToken123456789012",
	})
	assert.False(t, app.SetTempJoinLink("other-room", "https://example.com/api/v3/join/New", now.Add(15*time.Minute)))

	// Start heartbeat, then rotate the temp link before the heartbeat response arrives.
	app.heartbeatRoomShareAsync(true)
	<-stub.hbCh

	stub.mu.Lock()
	require.NotNil(t, stub.hbReq.ShareGeneration)
	assert.Equal(t, uint64(2), *stub.hbReq.ShareGeneration)
	stub.mu.Unlock()

	newURL := "https://example.com/api/v3/join/NewLinkToken123456789012"
	assert.True(t, app.SetTempJoinLink("room-hb", newURL, now.Add(15*time.Minute)))
	close(stub.hbReleaseCh)

	require.Eventually(t, func() bool {
		return !app.GetSharedRoom().InFlight
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, newURL, app.GetSharedRoom().ShareLinkURL, "stale heartbeat response must not overwrite newer temp link")
}
