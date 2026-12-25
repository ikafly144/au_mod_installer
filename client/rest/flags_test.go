package rest

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestClientImpl_GetFlags_ETagAndAuthRetry(t *testing.T) {
	var refreshCalls atomic.Int32
	var sawVersion atomic.Value
	sawVersion.Store("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/refresh":
			refreshCalls.Add(1)
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-v2",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_v2",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		case "/api/v2/flags":
			sawVersion.Store(r.Header.Get(commonrest.HeaderClientVersion))
			if r.Header.Get("Authorization") != "Bearer jwt-v2" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.MarshalWrite(w, commonrest.APIErrorResponse{Code: commonrest.ErrorCodeUnauthorized})
				return
			}
			if r.Header.Get("If-None-Match") == `W/"etag-1"` {
				w.Header().Set("ETag", `W/"etag-1"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `W/"etag-1"`)
			_ = json.MarshalWrite(w, commonrest.FlagsResponse{
				AccountID: "acc-1",
				Flags: map[string]commonrest.EvaluatedFlag{
					commonrest.FlagProximityVoiceHostEnabled:      {Enabled: true, Variant: "on"},
					commonrest.FlagProximityVoiceGuestJoinEnabled: {Enabled: true, Variant: "on"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-1", RefreshToken: "mus_rt_v1"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))
	c.auth.mu.Lock()
	c.auth.loaded = true
	c.auth.accountID = "acc-1"
	c.auth.refreshToken = "mus_rt_v1"
	c.auth.setAccessTokenLocked("jwt-v1", time.Now().Add(10*time.Minute))
	c.auth.mu.Unlock()

	resp, etag, notModified, err := c.GetFlags(context.Background(), "")
	require.NoError(t, err)
	assert.False(t, notModified)
	assert.Equal(t, `W/"etag-1"`, etag)
	assert.Equal(t, "v2.0.0", sawVersion.Load().(string))
	assert.Equal(t, int32(1), refreshCalls.Load())
	require.NotNil(t, resp)
	assert.True(t, resp.Flags[commonrest.FlagProximityVoiceHostEnabled].Enabled)

	// Matching ETag returns notModified == true with nil response.
	resp2, etag2, notModified2, err := c.GetFlags(context.Background(), etag)
	require.NoError(t, err)
	assert.True(t, notModified2)
	assert.Equal(t, `W/"etag-1"`, etag2)
	assert.Nil(t, resp2)
}

func TestClientImpl_RoomVoiceMapsFeatureFlagAndCapacityErrors(t *testing.T) {
	roomKey := strings.Repeat("a", 64)
	var status atomic.Int32
	var code atomic.Value
	code.Store("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(status.Load()))
		_ = json.MarshalWrite(w, commonrest.APIErrorResponse{
			Error: "blocked",
			Code:  code.Load().(string),
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL + "/api/v2")

	status.Store(http.StatusForbidden)
	code.Store(commonrest.ErrorCodeFeatureNotEnabled)
	_, err := c.SetRoomVoiceState("tok-1", commonrest.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceFeatureNotEnabled)

	status.Store(http.StatusServiceUnavailable)
	code.Store(commonrest.ErrorCodeVCCapacityReached)
	_, err = c.SetRoomVoiceState("tok-1", commonrest.SetRoomVoiceStateRequest{RoomKey: roomKey, Enabled: true})
	assert.ErrorIs(t, err, ErrRoomVoiceVCCapacityReached)
}
