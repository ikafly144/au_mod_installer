package rest

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestDiscordBrokerMethods(t *testing.T) {
	var (
		anonCount  atomic.Int32
		refCount   atomic.Int32
		provStatus = http.StatusOK
		provBody   = `{"access_token":"prov-tok","token_type":"Bearer","expires_in":604800,"external_user_id":"acc-1"}`
		tokStatus  = http.StatusOK
		tokBody    = `{"access_token":"real-tok","refresh_token":"ref-tok","token_type":"Bearer","expires_in":3600,"discord_user_id":"123456","merged":true}`
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/anonymous":
			n := anonCount.Add(1)
			tok := "jwt-1"
			if n > 1 {
				tok = "jwt-2"
			}
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      tok,
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_1",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			})
		case "/auth/refresh":
			refCount.Add(1)
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-2",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_2",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			})
		case "/auth/discord/provisional-token":
			assert.Equal(t, http.MethodPost, r.Method)
			if r.Header.Get("Authorization") == "Bearer jwt-1" && refCount.Load() == 0 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"expired","code":"unauthorized"}`))
				return
			}
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			w.WriteHeader(provStatus)
			_, _ = w.Write([]byte(provBody))
		case "/auth/discord/token":
			assert.Equal(t, http.MethodPost, r.Method)
			var req commonrest.AuthDiscordTokenRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "auth-code", req.Code)
			assert.True(t, req.MergeProvisional)
			w.WriteHeader(tokStatus)
			_, _ = w.Write([]byte(tokBody))
		case "/auth/discord/refresh":
			assert.Equal(t, http.MethodPost, r.Method)
			var req commonrest.AuthDiscordRefreshRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "ref-tok", req.RefreshToken)
			_, _ = w.Write([]byte(`{"access_token":"real-tok-2","refresh_token":"ref-tok-2","token_type":"Bearer","expires_in":3600,"discord_user_id":"123456"}`))
		case "/auth/discord/revoke":
			assert.Equal(t, http.MethodPost, r.Method)
			var req commonrest.AuthDiscordRevokeRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "ref-tok-2", req.Token)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, WithAccountAuth(NewMemoryCredentialStore(), "v2.1.0"))
	ctx := context.Background()

	// Provisional token automatically triggers 401 refresh-and-retry.
	prov, err := c.IssueDiscordProvisionalToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "prov-tok", prov.AccessToken)
	assert.Equal(t, int32(1), refCount.Load())

	// 409 non-provisional error mapping.
	provStatus = http.StatusConflict
	provBody = `{"error":"non-provisional","code":"discord_user_non_provisional"}`
	_, err = c.IssueDiscordProvisionalToken(ctx)
	assert.ErrorIs(t, err, ErrDiscordUserNonProvisional)

	// 503 not configured error mapping.
	provStatus = http.StatusServiceUnavailable
	provBody = `{"error":"not configured","code":"discord_not_configured"}`
	_, err = c.IssueDiscordProvisionalToken(ctx)
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)

	// Exchange code success.
	ex, err := c.ExchangeDiscordCode(ctx, commonrest.AuthDiscordTokenRequest{
		Code:             "auth-code",
		CodeVerifier:     "verifier",
		RedirectURI:      "http://127.0.0.1/callback",
		MergeProvisional: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "real-tok", ex.AccessToken)
	assert.True(t, ex.Merged)

	// Exchange code 409 conflict mapping.
	tokStatus = http.StatusConflict
	tokBody = `{"error":"already linked","code":"discord_already_linked"}`
	_, err = c.ExchangeDiscordCode(ctx, commonrest.AuthDiscordTokenRequest{
		Code:             "auth-code",
		CodeVerifier:     "verifier",
		RedirectURI:      "http://127.0.0.1/callback",
		MergeProvisional: true,
	})
	assert.ErrorIs(t, err, ErrDiscordAlreadyLinked)

	// Refresh and revoke.
	ref, err := c.RefreshDiscordToken(ctx, "ref-tok")
	require.NoError(t, err)
	assert.Equal(t, "real-tok-2", ref.AccessToken)
	require.NoError(t, c.RevokeDiscordToken(ctx, "ref-tok-2"))

	// Local FileClient returns ErrDiscordNotConfigured for all broker methods.
	fc, err := NewFileClient("unused.json")
	require.NoError(t, err)
	_, err = fc.IssueDiscordProvisionalToken(ctx)
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)
	_, err = fc.ExchangeDiscordCode(ctx, commonrest.AuthDiscordTokenRequest{})
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)
	_, err = fc.RefreshDiscordToken(ctx, "x")
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)
	err = fc.RevokeDiscordToken(ctx, "x")
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)
}
