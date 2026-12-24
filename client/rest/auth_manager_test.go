package rest

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

type failingCredentialStore struct {
	mu      sync.Mutex
	inner   *MemoryCredentialStore
	failErr error
}

func newFailingCredentialStore() *failingCredentialStore {
	return &failingCredentialStore{inner: NewMemoryCredentialStore()}
}

func (f *failingCredentialStore) setFail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failErr = err
}

func (f *failingCredentialStore) Load() (*AccountCredentials, bool) {
	return f.inner.Load()
}

func (f *failingCredentialStore) Save(creds *AccountCredentials) error {
	f.mu.Lock()
	err := f.failErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.inner.Save(creds)
}

func (f *failingCredentialStore) Clear() error {
	return f.inner.Clear()
}

func TestCredentialStoreKeyNormalization(t *testing.T) {
	assert.Equal(t, "https://example.com/api/v2", NormalizeServerURL("HTTPS://Example.COM:443/api/v2/?foo=1#bar"))
	assert.Equal(t, "http://localhost/api/v2", NormalizeServerURL("HTTP://LOCALHOST:80/api/v2/"))
	assert.Equal(t, "http://127.0.0.1:8080/api/v2", NormalizeServerURL("http://127.0.0.1:8080/api/v2/"))
	assert.Equal(t, "http://[::1]:8080/api/v2", NormalizeServerURL("http://[::1]:8080/api/v2/"))

	assert.Equal(t, CredentialStoreKey("https://example.com/api/v2"), CredentialStoreKey("HTTPS://Example.COM:443/api/v2/"))
	assert.NotEqual(t, CredentialStoreKey("https://example.com/api/v2"), CredentialStoreKey("https://staging.example.com/api/v2"))
	assert.True(t, strings.HasPrefix(CredentialStoreKey("https://example.com/api/v2"), "au_mod_installer_account_"))
	assert.Len(t, CredentialStoreKey("https://example.com/api/v2"), len("au_mod_installer_account_")+16)
}

func TestAuthManager_RejectsInsecureHTTPAndRedirects(t *testing.T) {
	store := NewMemoryCredentialStore()
	insecure := NewClient("http://example.com/api/v2", WithAccountAuth(store, "v2.0.0"))
	_, err := insecure.EnsureAccount(context.Background())
	assert.ErrorIs(t, err, ErrAuthInsecureTransport)
	_, err = insecure.GetAuthMe(context.Background())
	assert.ErrorIs(t, err, ErrAuthInsecureTransport)

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirector.Close()

	redirClient := NewClient(redirector.URL+"/api/v2", WithAccountAuth(NewMemoryCredentialStore(), "v2.0.0"))
	_, err = redirClient.EnsureAccount(context.Background())
	assert.ErrorIs(t, err, ErrAuthInsecureTransport)
	assert.Zero(t, targetHits.Load())

	// Seed a valid cached token and verify doAuthenticated also blocks redirects.
	seededClient := NewClient(redirector.URL+"/api/v2", WithAccountAuth(NewMemoryCredentialStore(), "v2.0.0"))
	seededClient.auth.mu.Lock()
	seededClient.auth.loaded = true
	seededClient.auth.accountID = "acc-1"
	seededClient.auth.setAccessTokenLocked("jwt-1", time.Now().Add(10*time.Minute))
	seededClient.auth.mu.Unlock()
	_, err = seededClient.GetAuthMe(context.Background())
	assert.ErrorIs(t, err, ErrAuthInsecureTransport)
	assert.Zero(t, targetHits.Load())
}

func TestAuthManager_OneMinuteTTLReusedWithoutReRotation(t *testing.T) {
	var now atomic.Int64
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	now.Store(base.UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()).UTC() }

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
			AccountID:        "acc-1",
			Role:             "user",
			AccessToken:      "jwt-" + string(rune('0'+n)),
			AccessExpiresAt:  clock().Add(time.Minute),
			RefreshToken:     "mus_rt_" + string(rune('0'+n)),
			RefreshExpiresAt: clock().Add(90 * 24 * time.Hour),
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(NewMemoryCredentialStore(), "v2.0.0"))
	c.auth.now = clock

	tok1, err := c.auth.EnsureAccessToken(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load())

	// With 1m TTL, dynamic lead is min(30s, 60s/4)=15s, so token remains valid at +44s.
	now.Store(base.Add(44 * time.Second).UnixNano())
	tok2, err := c.auth.EnsureAccessToken(context.Background())
	require.NoError(t, err)
	assert.Equal(t, tok1, tok2)
	assert.Equal(t, int32(1), calls.Load())

	// At +46s, token triggers refresh.
	now.Store(base.Add(46 * time.Second).UnixNano())
	tok3, err := c.auth.EnsureAccessToken(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, tok1, tok3)
	assert.Equal(t, int32(2), calls.Load())
}

func TestAuthManager_PersistFailureSetsDirtyAndRecoversWithoutReRotation(t *testing.T) {
	saveErr := errors.New("wincred write failed")
	var anonCalls, refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/anonymous":
			anonCalls.Add(1)
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-init",
				Role:             "user",
				AccessToken:      "jwt-init",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_init",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		case "/api/v2/auth/refresh":
			refreshCalls.Add(1)
			_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
				AccountID:        "acc-ref",
				Role:             "user",
				AccessToken:      "jwt-ref",
				AccessExpiresAt:  time.Now().Add(20 * time.Minute),
				RefreshToken:     "mus_rt_ref",
				RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
			})
		}
	}))
	defer srv.Close()

	// Initial anonymous bootstrap: Save fails, next call retries Save without re-calling server.
	store1 := newFailingCredentialStore()
	store1.setFail(saveErr)
	c1 := NewClient(srv.URL+"/api/v2", WithAccountAuth(store1, "v2.0.0"))

	_, err := c1.EnsureAccount(context.Background())
	require.ErrorIs(t, err, saveErr)
	assert.Equal(t, int32(1), anonCalls.Load())
	_, ok := store1.Load()
	assert.False(t, ok)

	store1.setFail(nil)
	id1, err := c1.EnsureAccount(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-init", id1)
	assert.Equal(t, int32(1), anonCalls.Load())
	saved1, ok := store1.Load()
	require.True(t, ok)
	assert.Equal(t, "mus_rt_init", saved1.RefreshToken)

	// Refresh rotation: Save fails, next call retries Save without re-rotating.
	store2 := newFailingCredentialStore()
	require.NoError(t, store2.inner.Save(&AccountCredentials{AccountID: "acc-ref", RefreshToken: "mus_rt_old"}))
	store2.setFail(saveErr)
	c2 := NewClient(srv.URL+"/api/v2", WithAccountAuth(store2, "v2.0.0"))

	_, err = c2.EnsureAccount(context.Background())
	require.ErrorIs(t, err, saveErr)
	assert.Equal(t, int32(1), refreshCalls.Load())

	store2.setFail(nil)
	id2, err := c2.EnsureAccount(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "acc-ref", id2)
	assert.Equal(t, int32(1), refreshCalls.Load())
	saved2, ok := store2.Load()
	require.True(t, ok)
	assert.Equal(t, "mus_rt_ref", saved2.RefreshToken)
}

func TestAuthManager_ConcurrentFailureSharesErrorWithoutStampede(t *testing.T) {
	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshCalls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-1", RefreshToken: "mus_rt_1"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	const workers = 10
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = c.auth.EnsureAccessToken(context.Background())
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		var statusErr *HTTPStatusError
		require.ErrorAs(t, err, &statusErr, "worker %d", i)
		assert.Equal(t, http.StatusInternalServerError, statusErr.StatusCode)
	}
	assert.Equal(t, int32(1), refreshCalls.Load())
}

func TestAuthManager_LeaderCancelDoesNotCancelWaiter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		_ = json.MarshalWrite(w, commonrest.AuthTokenResponse{
			AccountID:        "acc-1",
			Role:             "user",
			AccessToken:      "jwt-shared",
			AccessExpiresAt:  time.Now().Add(20 * time.Minute),
			RefreshToken:     "mus_rt_shared",
			RefreshExpiresAt: time.Now().Add(90 * 24 * time.Hour),
		})
	}))
	defer srv.Close()

	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{AccountID: "acc-1", RefreshToken: "mus_rt_old"}))
	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(store, "v2.0.0"))

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := c.auth.EnsureAccessToken(leaderCtx)
		leaderDone <- err
	}()

	<-started
	waiterDone := make(chan struct {
		token string
		err   error
	}, 1)
	go func() {
		tok, err := c.auth.EnsureAccessToken(context.Background())
		waiterDone <- struct {
			token string
			err   error
		}{token: tok, err: err}
	}()

	time.Sleep(20 * time.Millisecond)
	cancelLeader()
	assert.ErrorIs(t, <-leaderDone, context.Canceled)

	close(release)
	res := <-waiterDone
	require.NoError(t, res.err)
	assert.Equal(t, "jwt-shared", res.token)
}

func TestAuthManager_ZeroTimeoutClientUsesBoundedTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	c := NewClient(srv.URL+"/api/v2", WithHTTPClient(&http.Client{Timeout: 0}), WithAccountAuth(NewMemoryCredentialStore(), "v2.0.0"))
	c.auth.defaultTimeout = 100 * time.Millisecond

	start := time.Now()
	_, err := c.EnsureAccount(context.Background())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestClientImpl_RoomVoiceFallsBackUnauthenticatedWhenAuthHangs(t *testing.T) {
	roomKey := strings.Repeat("a", 64)
	releaseAuth := make(chan struct{})
	var sawAuthHeader atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/anonymous":
			select {
			case <-releaseAuth:
			case <-r.Context().Done():
			}
		case "/api/v2/room_voice/sessions":
			if r.Header.Get("Authorization") != "" {
				sawAuthHeader.Store(true)
			}
			_ = json.MarshalWrite(w, commonrest.RoomVoiceSessionResponse{
				RoomKey:          roomKey,
				SessionToken:     "tok-unauth",
				EffectiveHostID:  1,
				IsAuthorizedHost: true,
				Version:          1,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() {
		close(releaseAuth)
		srv.Close()
	}()

	c := NewClient(srv.URL+"/api/v2", WithAccountAuth(NewMemoryCredentialStore(), "v2.0.0"))
	c.roomVoiceTimeout = 500 * time.Millisecond
	c.roomVoiceAuthTimeout = 80 * time.Millisecond

	start := time.Now()
	rs, err := c.JoinRoomVoiceSession(commonrest.RoomVoiceSessionRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	assert.Equal(t, "tok-unauth", rs.SessionToken)
	assert.False(t, sawAuthHeader.Load())
	assert.Less(t, time.Since(start), 400*time.Millisecond)
}
