package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/friends"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func setupFriendsHTTPTest(t *testing.T) (*gin.Engine, *auth.Service, *friends.Service, *valkey.MemoryStore) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	vk := valkey.NewMemoryStore()
	t.Cleanup(vk.Close)

	authStore := auth.NewMemoryStore()
	tokMgr, err := auth.NewTokenManager(bytes.Repeat([]byte{0x42}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:  authStore,
		Tokens: tokMgr,
		Valkey: vk,
	})
	require.NoError(t, err)

	friendsSvc, err := friends.NewService(friends.ServiceOptions{
		Store:           friends.NewMemoryStore(),
		Valkey:          vk,
		DiscordIdentity: authStore,
	})
	require.NoError(t, err)

	r := gin.New()
	api := r.Group("/api/v3")
	RegisterV3Routes(api, authSvc, friendsSvc, RouteOptions{
		BuildRoomJoinURL: func(_ *gin.Context, roomID string) string {
			return "https://example.com/api/v3/rooms/" + roomID + "/join"
		},
	})
	return r, authSvc, friendsSvc, vk
}

func doJSONReq(t *testing.T, h http.Handler, method, path, bearer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.MarshalWrite(&buf, body))
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFriendsHTTP_AuthCRUDAndPATRejection(t *testing.T) {
	ctx := context.Background()
	r, authSvc, _, _ := setupFriendsHTTPTest(t)

	// Anonymous accounts (JWT).
	aliceTok, err := authSvc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.1")
	require.NoError(t, err)
	bobTok, err := authSvc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.2")
	require.NoError(t, err)

	// Create a PAT and verify it is rejected on friends routes (RequireJWTAuth).
	_, patRaw, err := authSvc.CreateAPIKey(ctx, aliceTok.AccountID, "test-pat", []string{"mods:read"}, nil, nil)
	require.NoError(t, err)
	rec := doJSONReq(t, r, http.MethodGet, "/api/v3/me/profile", patRaw, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Missing auth rejected with 401.
	rec = doJSONReq(t, r, http.MethodGet, "/api/v3/me/profile", "", nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// Profile GET/PATCH & friend code rotate.
	rec = doJSONReq(t, r, http.MethodGet, "/api/v3/me/profile", aliceTok.AccessToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var aliceProf rest.UserProfileView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &aliceProf))
	assert.Equal(t, aliceTok.AccountID, aliceProf.AccountID)

	name := "Alice"
	rec = doJSONReq(t, r, http.MethodPatch, "/api/v3/me/profile", aliceTok.AccessToken, rest.UpdateProfileRequest{DisplayName: &name})
	require.Equal(t, http.StatusOK, rec.Code)

	rec = doJSONReq(t, r, http.MethodGet, "/api/v3/me/profile", bobTok.AccessToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var bobProf rest.UserProfileView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &bobProf))

	// Friend request by friend code -> accept -> list -> remove.
	rec = doJSONReq(t, r, http.MethodPost, "/api/v3/friends/requests", aliceTok.AccessToken, rest.CreateFriendRequest{FriendCode: bobProf.FriendCode})
	require.Equal(t, http.StatusOK, rec.Code)
	var reqView rest.FriendRequestView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reqView))

	rec = doJSONReq(t, r, http.MethodPost, "/api/v3/friends/requests/"+reqView.ID+"/accept", bobTok.AccessToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = doJSONReq(t, r, http.MethodGet, "/api/v3/friends", aliceTok.AccessToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var fl rest.FriendsListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &fl))
	require.Len(t, fl.Friends, 1)
	assert.Equal(t, bobTok.AccountID, fl.Friends[0].AccountID)

	// Presence PUT.
	rec = doJSONReq(t, r, http.MethodPut, "/api/v3/me/presence", aliceTok.AccessToken, rest.UpdatePresenceRequest{Status: rest.PresenceStatusInMenu})
	require.Equal(t, http.StatusOK, rec.Code)

	// Block & verify 403 blocked error code on subsequent friend request.
	rec = doJSONReq(t, r, http.MethodPut, "/api/v3/blocks/"+bobTok.AccountID, aliceTok.AccessToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = doJSONReq(t, r, http.MethodPost, "/api/v3/friends/requests", bobTok.AccessToken, rest.CreateFriendRequest{AccountID: aliceTok.AccountID})
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), rest.ErrorCodeBlocked)

	// Unknown friend request returns 404.
	rec = doJSONReq(t, r, http.MethodPost, "/api/v3/friends/requests/"+uuid.NewV7().String()+"/decline", bobTok.AccessToken, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestFriendsHTTP_MeEventsSSE(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, authSvc, friendsSvc, _ := setupFriendsHTTPTest(t)
	srv := httptest.NewServer(r)
	defer srv.Close()

	aliceTok, err := authSvc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.1")
	require.NoError(t, err)
	bobTok, err := authSvc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.2")
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v3/me/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+bobTok.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")

	scanner := bufio.NewScanner(resp.Body)
	readEvent := func() (eventName, data string) {
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if eventName != "" || data != "" {
					return eventName, data
				}
				continue
			}
			if after, ok := strings.CutPrefix(line, "event:"); ok {
				eventName = strings.TrimSpace(after)
			}
			if after, ok := strings.CutPrefix(line, "data:"); ok {
				data = strings.TrimSpace(after)
			}
		}
		return eventName, data
	}

	ev, _ := readEvent()
	assert.Equal(t, rest.UserEventConnected, ev)

	// Trigger a friend request event from Alice to Bob and assert it arrives over SSE.
	go func() {
		_, _ = friendsSvc.SendFriendRequest(context.Background(), aliceTok.AccountID, "127.0.0.1", rest.CreateFriendRequest{AccountID: bobTok.AccountID})
	}()
	ev, data := readEvent()
	assert.Equal(t, rest.UserEventFriendRequestReceived, ev)
	assert.Contains(t, data, aliceTok.AccountID)
	cancel()
}
