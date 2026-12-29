package discordapi

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPClient_ProvisionalTokenAndErrorCodes(t *testing.T) {
	var lastAuth string
	var lastBody map[string]any
	statusCode := http.StatusOK
	respBody := `{"access_token":"prov-tok","token_type":"Bearer","expires_in":604800,"scope":"sdk.social_layer","id_token":"id-1"}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/partner-sdk/token/bot", r.URL.Path)
		lastAuth = r.Header.Get("Authorization")
		_ = json.UnmarshalRead(r.Body, &lastBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{
		AppID:    1234567890,
		BotToken: "bot-secret",
		BaseURL:  srv.URL,
	})

	tok, err := client.IssueProvisionalToken(context.Background(), "acc-uuid-1")
	require.NoError(t, err)
	assert.Equal(t, "Bot bot-secret", lastAuth)
	assert.Equal(t, "1234567890", lastBody["application_id"])
	assert.Equal(t, "acc-uuid-1", lastBody["external_user_id"])
	assert.Equal(t, "prov-tok", tok.AccessToken)
	assert.Equal(t, 604800, tok.ExpiresIn)

	// Error 530010 maps to ErrUserNonProvisional.
	statusCode = http.StatusBadRequest
	respBody = `{"code":530010,"message":"User is not provisional"}`
	_, err = client.IssueProvisionalToken(context.Background(), "acc-uuid-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUserNonProvisional)

	// 429 maps to ErrRateLimited.
	statusCode = http.StatusTooManyRequests
	respBody = `{"message":"You are being rate limited.","retry_after":1.5}`
	_, err = client.IssueProvisionalToken(context.Background(), "acc-uuid-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrRateLimited)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 1.5, apiErr.RetryAfter)

	// Unconfigured client returns ErrNotConfigured.
	unconfigured := NewHTTPClient(Config{BaseURL: srv.URL})
	_, err = unconfigured.IssueProvisionalToken(context.Background(), "acc-uuid-1")
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestHTTPClient_OAuthExchangeMergeRefreshRevokeAndUsersMe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "987654321", r.Form.Get("client_id"))
			assert.Equal(t, "oauth-secret", r.Form.Get("client_secret"))
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				assert.Equal(t, "auth-code", r.Form.Get("code"))
				assert.Equal(t, "pkce-verifier", r.Form.Get("code_verifier"))
				assert.Equal(t, "http://127.0.0.1/callback", r.Form.Get("redirect_uri"))
				if r.Form.Get("external_auth_token") != "" {
					assert.Equal(t, ExternalAuthTypeDiscordBotIssuedAccessToken, r.Form.Get("external_auth_type"))
					assert.Equal(t, "prov-access", r.Form.Get("external_auth_token"))
				}
				_, _ = w.Write([]byte(`{"access_token":"real-access","refresh_token":"real-refresh","token_type":"Bearer","expires_in":3600,"scope":"identify"}`))
			case "refresh_token":
				assert.Equal(t, "real-refresh", r.Form.Get("refresh_token"))
				_, _ = w.Write([]byte(`{"access_token":"real-access-2","refresh_token":"real-refresh-2","token_type":"Bearer","expires_in":3600,"scope":"identify"}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/oauth2/token/revoke":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "987654321", r.Form.Get("client_id"))
			assert.Equal(t, "oauth-secret", r.Form.Get("client_secret"))
			assert.Equal(t, "real-access", r.Form.Get("token"))
			w.WriteHeader(http.StatusOK)
		case "/users/@me":
			assert.Equal(t, "Bearer real-access", r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"id":"112233445566778899","username":"crewmate","global_name":"Crewmate"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{
		AppID:        987654321,
		ClientSecret: "oauth-secret",
		BaseURL:      srv.URL,
	})

	tok, err := client.ExchangeAuthorizationCode(context.Background(), ExchangeCodeRequest{
		Code:              "auth-code",
		CodeVerifier:      "pkce-verifier",
		RedirectURI:       "http://127.0.0.1/callback",
		ExternalAuthToken: "prov-access",
	})
	require.NoError(t, err)
	assert.Equal(t, "real-access", tok.AccessToken)
	assert.Equal(t, "real-refresh", tok.RefreshToken)

	user, err := client.GetCurrentUser(context.Background(), tok.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, "112233445566778899", user.ID)
	assert.Equal(t, "crewmate", user.Username)

	refreshed, err := client.RefreshOAuthToken(context.Background(), tok.RefreshToken)
	require.NoError(t, err)
	assert.Equal(t, "real-access-2", refreshed.AccessToken)
	assert.Equal(t, "real-refresh-2", refreshed.RefreshToken)

	require.NoError(t, client.RevokeOAuthToken(context.Background(), tok.AccessToken))
}

func TestHTTPClient_LobbyLifecycle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bot bot-secret", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/lobbies":
			var raw map[string]any
			require.NoError(t, json.UnmarshalRead(r.Body, &raw))
			_, hasSecret := raw["secret"]
			assert.False(t, hasSecret, "POST /lobbies must not send secret")
			assert.Equal(t, float64(600), raw["idle_timeout_seconds"])
			_, _ = w.Write([]byte(`{"id":"555000111","members":[{"id":"1001"}]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/lobbies/555000111":
			var req UpdateLobbyRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "Lobby", req.Metadata["phase"])
			assert.Equal(t, 600, req.IdleTimeoutSeconds)
			_, _ = w.Write([]byte(`{"id":"555000111","metadata":{"phase":"Lobby"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/lobbies/555000111/members/1002":
			_, _ = w.Write([]byte(`{"id":"1002","flags":1}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/lobbies/555000111/members/1002":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/lobbies/555000111":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{
		AppID:    123456,
		BotToken: "bot-secret",
		BaseURL:  srv.URL,
	})

	lobby, err := client.CreateLobby(context.Background(), CreateLobbyRequest{
		Members:            []LobbyMember{{ID: "1001"}},
		IdleTimeoutSeconds: 600,
	})
	require.NoError(t, err)
	assert.Equal(t, "555000111", lobby.ID)

	updated, err := client.UpdateLobby(context.Background(), lobby.ID, UpdateLobbyRequest{
		Metadata:           map[string]string{"phase": "Lobby"},
		IdleTimeoutSeconds: 600,
	})
	require.NoError(t, err)
	assert.Equal(t, "Lobby", updated.Metadata["phase"])

	member, err := client.AddLobbyMember(context.Background(), lobby.ID, "1002", map[string]string{"role": "guest"}, 1)
	require.NoError(t, err)
	assert.Equal(t, "1002", member.ID)

	require.NoError(t, client.RemoveLobbyMember(context.Background(), lobby.ID, "1002"))
	require.NoError(t, client.DeleteLobby(context.Background(), lobby.ID))
}
