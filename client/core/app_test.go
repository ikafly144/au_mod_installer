package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApp_ParseJoinGameURI(t *testing.T) {
	app := &App{}

	t.Run("valid join game URI without error_type", func(t *testing.T) {
		link, err := app.ParseJoinGameURI("mod-of-us://join_game/v1/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.NoError(t, err)
		assert.Equal(t, "test-session-123", link.SessionID)
		assert.Equal(t, "http://localhost:8080", link.ServerBase)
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

	t.Run("unsupported version v2 requires update", func(t *testing.T) {
		_, err := app.ParseJoinGameURI("mod-of-us://join_game/v2/test-session-123?server=http%3A%2F%2Flocalhost%3A8080")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrJoinGameRequiresUpdate)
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

func TestApp_IsJoinLinkRequiringUpdate(t *testing.T) {
	assert.True(t, IsJoinLinkRequiringUpdate("mod-of-us://join_game/v2/abc?server=https%3A%2F%2Fmodofus.sabafly.net%2Fapi%2Fv2"))
	assert.True(t, IsJoinLinkRequiringUpdate("mod-of-us://join_game/v3/abc?server=https%3A%2F%2Fexample.com%2Fapi%2Fv3"))
	assert.True(t, IsJoinLinkRequiringUpdate("https://modofus.sabafly.net/api/v2/join_game?session_id=abc"))
	assert.True(t, IsJoinLinkRequiringUpdate("v2/abc"))
	assert.False(t, IsJoinLinkRequiringUpdate("mod-of-us://join_game/v1/abc?server=https%3A%2F%2Fmodofus.sabafly.net%2Fapi%2Fv1"))
	assert.False(t, IsJoinLinkRequiringUpdate("https://modofus.sabafly.net/api/v1/join_game?session_id=abc"))
	assert.False(t, IsJoinLinkRequiringUpdate("v1/abc"))
	assert.False(t, IsJoinLinkRequiringUpdate("abc"))
	assert.False(t, IsJoinLinkRequiringUpdate(""))
}

func TestApp_HandleSharedProfile_RejectsV2(t *testing.T) {
	app := &App{}
	_, err := app.HandleSharedProfile("mod-of-us://profile/v2/eJwDAAAAAAE")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrProfileRequiresUpdate)

	_, err = app.HandleSharedProfile("mod-of-us://profile/v9/eJwDAAAAAAE")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrProfileRequiresUpdate)

	_, err = app.HandleSharedProfile("mod-of-us://profile/vx/eJwDAAAAAAE")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrProfileRequiresUpdate)
}
