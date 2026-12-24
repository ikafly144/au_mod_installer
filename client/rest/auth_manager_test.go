package rest

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestAuthManager_AnonymousBootstrapAndPersistence(t *testing.T) {
	var anonCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/anonymous":
			anonCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-1",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_1",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		case "/api/v2/auth/me":
			assert.Equal(t, "Bearer jwt-1", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, commonrest.AuthMeResponse{
				AccountID: "acc-1",
				Role:      "user",
				Status:    "active",
				Providers: []string{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	accID, err := c.EnsureAccount(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-1", accID)
	assert.Equal(t, "acc-1", c.AccountID())
	assert.Equal(t, int32(1), anonCalls.Load())

	saved, ok := store.Load()
	require.True(t, ok)
	assert.Equal(t, "acc-1", saved.AccountID)
	assert.Equal(t, "mus_rt_1", saved.RefreshToken)

	me, err := c.GetAuthMe(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-1", me.AccountID)
	assert.Equal(t, int32(1), anonCalls.Load())
}

func TestAuthManager_RefreshRotationAndReuseRecovery(t *testing.T) {
	var mode atomic.Value
	mode.Store("rotate")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/refresh":
			if mode.Load().(string) == "reuse" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.MarshalWrite(w, commonrest.APIErrorResponse{
					Error: "refresh token reuse detected",
					Code:  commonrest.ErrorCodeTokenReuseDetected,
				})
				return
			}
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-existing",
				Role:             "user",
				AccessToken:      "jwt-rotated",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_rotated",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		case "/api/v2/auth/anonymous":
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-fresh",
				Role:             "user",
				AccessToken:      "jwt-fresh",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_fresh",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Normal rotation updates stored refresh token.
	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-existing", RefreshToken: "mus_rt_old"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	id, err := c.EnsureAccount(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-existing", id)
	saved, ok := store.Load()
	require.True(t, ok)
	assert.Equal(t, "mus_rt_rotated", saved.RefreshToken)

	// 401 token_reuse_detected clears invalidated store and re-bootstraps anonymous account.
	mode.Store("reuse")
	store2 := NewMemoryCredentialStore()
	require.NoError(t, store2.Save(&AccountCredentials{AccountID: "acc-existing", RefreshToken: "mus_rt_stolen"}))
	c2 := NewClient(srv.URL+"/api/v2", WithAccountAuth(store2, "v2.0.0"))

	id2, err := c2.EnsureAccount(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-fresh", id2)
	saved2, ok := store2.Load()
	require.True(t, ok)
	assert.Equal(t, "acc-fresh", saved2.AccountID)
	assert.Equal(t, "mus_rt_fresh", saved2.RefreshToken)
}

func TestAuthManager_Concurrent401TriggersSingleRefresh(t *testing.T) {
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/refresh":
			n := refreshCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			tok := "jwt-v1"
			if n >= 2 {
				tok = "jwt-v2"
			}
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      tok,
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_v2",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		case "/api/v2/auth/me":
			if r.Header.Get("Authorization") != "Bearer jwt-v2" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.MarshalWrite(w, commonrest.APIErrorResponse{
					Error: "token expired",
					Code:  commonrest.ErrorCodeUnauthorized,
				})
				return
			}
			_ = json.MarshalWrite(w, commonrest.AuthMeResponse{
				AccountID: "acc-1",
				Role:      "user",
				Status:    "active",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-1", RefreshToken: "mus_rt_v1"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	// Seed jwt-v1 initially (1st refresh call).
	_, err := c.EnsureAccount(context.Background())
	require.NoError(t, err)
	require.Equal(t, int32(1), refreshCalls.Load())

	// 10 concurrent GET /auth/me calls all get 401 on jwt-v1 and must trigger EXACTLY 1 refresh (total = 2).
	const workers = 10
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = c.GetAuthMe(context.Background())
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		assert.NoError(t, err, "worker %d", i)
	}
	assert.Equal(t, int32(2), refreshCalls.Load(), "expected exactly one refresh across 10 concurrent 401s")
}

func TestAuthManager_500PreservesStoredCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-keep", RefreshToken: "mus_rt_keep"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	_, err := c.EnsureAccount(context.Background())
	require.Error(t, err)

	saved, ok := store.Load()
	require.True(t, ok, "stored credentials must be preserved on transient 5xx")
	assert.Equal(t, "acc-keep", saved.AccountID)
	assert.Equal(t, "mus_rt_keep", saved.RefreshToken)
}
