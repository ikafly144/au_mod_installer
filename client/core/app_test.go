package core

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json/v2"
	"testing"
	"time"

	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/client/rest"
	"github.com/ikafly144/au_mod_installer/common/rest/model"
	"github.com/ikafly144/au_mod_installer/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/pkg/profile"
)

func TestApp_ParseJoinGameURI(t *testing.T) {
	app := &App{}

	t.Run("valid join game URI without error_type", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.NoError(t, err)
		assert.Equal(t, JoinGameVersionV1, link.Version)
		assert.Equal(t, "test-session-123", link.SessionID)
		assert.Equal(t, "http://localhost:8080", link.ServerBase)
		assert.Empty(t, link.ErrorType)
	})

	t.Run("valid v2 join game URI", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v2/test-session-456?server=http%3A%2F%2Flocalhost%3A8080%2Fapi%2Fv2")
		require.NoError(t, err)
		assert.Equal(t, JoinGameVersionV2, link.Version)
		assert.Equal(t, "test-session-456", link.SessionID)
		assert.Equal(t, "http://localhost:8080/api/v2", link.ServerBase)
		assert.Empty(t, link.ErrorType)
	})

	t.Run("valid join game URI with error_type", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123?error_type=invalid_session&server=http%3A%2F%2Flocalhost%3A8080")
		require.NoError(t, err)
		assert.Equal(t, "test-session-123", link.SessionID)
		assert.Equal(t, "http://localhost:8080", link.ServerBase)
		assert.Equal(t, "invalid_session", link.ErrorType)
	})

	t.Run("ignores legacy or arbitrary error query parameter", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123?error=arbitrary_text&server=http%3A%2F%2Flocalhost%3A8080")
		require.NoError(t, err)
		assert.Equal(t, "test-session-123", link.SessionID)
		assert.Equal(t, "http://localhost:8080", link.ServerBase)
		assert.Empty(t, link.ErrorType)
	})

	t.Run("invalid scheme", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("http://join_game/v1/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid join game URI")
	})

	t.Run("invalid host", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://other_host/v1/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid join game URI")
	})

	t.Run("unsupported version", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v3/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported join game URI version")
	})

	t.Run("missing server", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "join game URI missing server")
	})

	t.Run("invalid server URL", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123?server=not-a-valid-url")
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
