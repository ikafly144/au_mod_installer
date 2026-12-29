package rest

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func newTestRoomsV3Client(t *testing.T, baseURL string) *clientImpl {
	t.Helper()
	store := NewMemoryCredentialStore()
	require.NoError(t, store.Save(&AccountCredentials{
		AccountID:    "acc-1",
		RefreshToken: "ref-1",
	}))
	c := NewClient(baseURL, WithAccountAuth(store, "v2.1.0"))
	c.auth.mu.Lock()
	c.auth.loaded = true
	c.auth.accountID = "acc-1"
	c.auth.refreshToken = "ref-1"
	c.auth.setAccessTokenLocked("jwt-1", time.Now().Add(time.Hour))
	c.auth.mu.Unlock()
	return c
}

func TestClientImpl_RoomsV3_AllEndpointsAndRefresh(t *testing.T) {
	roomKey := strings.Repeat("a", 64)
	var refreshCount atomic.Int32
	var forceExpiredOnce atomic.Bool
	forceExpiredOnce.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /auth/refresh":
			refreshCount.Add(1)
			var req restcommon.AuthRefreshRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "ref-1", req.RefreshToken)
			require.NoError(t, json.MarshalWrite(w, restcommon.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-2",
				AccessExpiresAt:  time.Now().Add(time.Hour),
				RefreshToken:     "ref-2",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			}))
		case http.MethodPost + " /rooms":
			assert.Equal(t, "v2.1.0", r.Header.Get(restcommon.HeaderClientVersion))
			if forceExpiredOnce.CompareAndSwap(true, false) {
				assert.Equal(t, "Bearer jwt-1", r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":"unauthorized","error":"expired"}`))
				return
			}
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			var req restcommon.RoomCreateRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, roomKey, req.RoomKey)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room:             restcommon.RoomView{RoomID: "r-1", RoomKey: roomKey, State: restcommon.RoomStateLobby, Version: 1},
				SelfRole:         restcommon.RoomRoleHost,
				IsAuthorizedHost: true,
			}))
		case http.MethodGet + " /rooms/r-1":
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", State: restcommon.RoomStateLobby, Version: 1},
			}))
		case http.MethodPost + " /rooms/r-1/join":
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			var req restcommon.RoomJoinRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, 2, req.ClientID)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", Version: 2},
			}))
		case http.MethodPut + " /rooms/r-1/heartbeat":
			var req restcommon.RoomHeartbeatRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, restcommon.RoomStateInMatch, req.State)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", State: restcommon.RoomStateInMatch, Version: 3},
			}))
		case http.MethodPatch + " /rooms/r-1/host":
			var req restcommon.RoomTransferHostRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "acc-2", req.TargetAccountID)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", HostAccountID: "acc-2", Version: 4},
			}))
		case http.MethodPost + " /rooms/r-1/kick":
			var req restcommon.RoomKickRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "acc-3", req.TargetAccountID)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", Version: 5},
			}))
		case http.MethodPut + " /rooms/r-1/voice":
			var req restcommon.RoomVoiceUpdateRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			require.NotNil(t, req.Enabled)
			assert.True(t, *req.Enabled)
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomSnapshotResponse{
				Room: restcommon.RoomView{RoomID: "r-1", Version: 6, Voice: restcommon.RoomVoiceView{Enabled: true, Lobby: &restcommon.RoomVoiceLobbyView{ID: "123456", Status: restcommon.VoiceLobbyStatusActive}}},
			}))
		case http.MethodPut + " /rooms/r-1/share":
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			require.True(t, strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;"))
			require.NoError(t, r.ParseMultipartForm(1<<20))
			f, _, err := r.FormFile("aupack")
			require.NoError(t, err)
			defer f.Close()
			got, err := io.ReadAll(f)
			require.NoError(t, err)
			assert.Equal(t, []byte("pack-bytes"), got)
			assert.Equal(t, restcommon.RoomVisibilityPublic, r.FormValue("visibility"))
			assert.Equal(t, "true", r.FormValue("friends_open"))
			assert.Equal(t, "ABCD", r.FormValue("lobby_code"))
			assert.Equal(t, "22023", r.FormValue("server_port"))
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomShareResponse{
				RoomID:         "r-1",
				FriendsOpen:    true,
				DiscordJoinURL: "/join/disc-tok-1",
				ExpiresAt:      time.Now().Add(30 * time.Minute),
			}))
		case http.MethodPost + " /rooms/r-1/join-link":
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomJoinLinkResponse{
				RoomID:    "r-1",
				URL:       "/join/share-tok-1",
				CreatedAt: time.Now(),
				ExpiresAt: time.Now().Add(15 * time.Minute),
			}))
		case http.MethodDelete + " /rooms/r-1/join-link":
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet + " /join/share-tok-1":
			assert.Equal(t, "1", r.URL.Query().Get("download"))
			assert.Empty(t, r.Header.Get("Authorization"))
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomJoinDownloadResponse{
				RoomID:       "r-1",
				Aupack:       []byte("pack-bytes"),
				VoiceEnabled: true,
			}))
		case http.MethodGet + " /join/missing-tok":
			w.WriteHeader(http.StatusNotFound)
		case http.MethodGet + " /join/expired-tok":
			w.WriteHeader(http.StatusGone)
		case http.MethodDelete + " /rooms/r-1/share", http.MethodPost + " /rooms/r-1/leave", http.MethodDelete + " /rooms/r-1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := newTestRoomsV3Client(t, srv.URL)

	snap, err := c.CreateOrJoinRoom(ctx, restcommon.RoomCreateRequest{RoomKey: roomKey, ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	assert.Equal(t, "r-1", snap.Room.RoomID)
	assert.Equal(t, int32(1), refreshCount.Load())

	_, err = c.GetRoom(ctx, "r-1")
	require.NoError(t, err)

	_, err = c.JoinRoom(ctx, "r-1", restcommon.RoomJoinRequest{ClientID: 2, HostClientID: 1})
	require.NoError(t, err)

	hb, err := c.HeartbeatRoom(ctx, "r-1", restcommon.RoomHeartbeatRequest{ClientID: 1, HostClientID: 1, State: restcommon.RoomStateInMatch})
	require.NoError(t, err)
	assert.Equal(t, restcommon.RoomStateInMatch, hb.Room.State)

	tr, err := c.TransferRoomHost(ctx, "r-1", "acc-2")
	require.NoError(t, err)
	assert.Equal(t, "acc-2", tr.Room.HostAccountID)

	_, err = c.KickRoomMember(ctx, "r-1", "acc-3")
	require.NoError(t, err)

	en := true
	vc, err := c.UpdateRoomVoice(ctx, "r-1", restcommon.RoomVoiceUpdateRequest{Enabled: &en})
	require.NoError(t, err)
	require.NotNil(t, vc.Room.Voice.Lobby)
	assert.Equal(t, "123456", vc.Room.Voice.Lobby.ID)

	sh, err := c.PutRoomShare(ctx, "r-1", []byte("pack-bytes"), restcommon.RoomVisibilityPublic, true, &restcommon.RoomInfo{
		LobbyCode:  "ABCD",
		ServerIP:   "10.0.0.1",
		ServerPort: 22023,
	})
	require.NoError(t, err)
	assert.True(t, sh.FriendsOpen)
	assert.Equal(t, "/join/disc-tok-1", sh.DiscordJoinURL)

	jl, err := c.CreateRoomJoinLink(ctx, "r-1")
	require.NoError(t, err)
	assert.Equal(t, "/join/share-tok-1", jl.URL)

	dl, err := c.GetRoomJoinDownload(ctx, "share-tok-1")
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-bytes"), dl.Aupack)
	assert.True(t, dl.VoiceEnabled)

	_, err = c.GetRoomJoinDownload(ctx, "missing-tok")
	assert.ErrorIs(t, err, ErrJoinLinkNotFound)
	_, err = c.GetRoomJoinDownload(ctx, "expired-tok")
	assert.ErrorIs(t, err, ErrJoinLinkExpired)

	require.NoError(t, c.RevokeRoomJoinLink(ctx, "r-1"))
	require.NoError(t, c.DeleteRoomShare(ctx, "r-1"))
	require.NoError(t, c.LeaveRoom(ctx, "r-1"))
	require.NoError(t, c.CloseRoom(ctx, "r-1"))
}

func TestClientImpl_RoomsV3_ErrorMappings(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		collection bool
		want       error
		notWant    error
	}{
		{"401 unauthorized", http.StatusUnauthorized, `{"code":"unauthorized"}`, false, ErrRoomVoiceUnauthorized, nil},
		{"403 feature disabled", http.StatusForbidden, `{"code":"feature_not_enabled"}`, false, ErrRoomVoiceFeatureNotEnabled, nil},
		{"403 forbidden", http.StatusForbidden, `{"code":"forbidden"}`, false, ErrRoomVoiceForbidden, nil},
		{"404 collection unavailable", http.StatusNotFound, `{}`, true, ErrRoomVoiceUnavailable, nil},
		{"404 room not found", http.StatusNotFound, `{}`, false, ErrRoomNotFound, nil},
		{"410 room closed", http.StatusGone, `{"error":"closed"}`, false, ErrRoomClosed, ErrAPIVersionDeprecated},
		{"410 deprecated", http.StatusGone, `{"code":"api_version_deprecated"}`, false, ErrAPIVersionDeprecated, ErrRoomClosed},
		{"409 conflict", http.StatusConflict, `{}`, false, ErrRoomVoiceConflict, nil},
		{"429 rate limited", http.StatusTooManyRequests, `{}`, false, ErrRoomVoiceRateLimited, nil},
		{"503 capacity", http.StatusServiceUnavailable, `{"code":"vc_capacity_reached"}`, false, ErrRoomVoiceVCCapacityReached, nil},
		{"503 discord not configured", http.StatusServiceUnavailable, `{"code":"discord_not_configured"}`, false, ErrDiscordNotConfigured, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := newTestRoomsV3Client(t, srv.URL)
			var err error
			if tc.collection {
				_, err = c.CreateOrJoinRoom(context.Background(), restcommon.RoomCreateRequest{})
			} else {
				_, err = c.GetRoom(context.Background(), "r-1")
			}
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.want)
			if tc.notWant != nil {
				assert.NotErrorIs(t, err, tc.notWant)
			}
		})
	}
}

func TestClientImpl_RoomsV3_SSEAndRefreshAndTimeout(t *testing.T) {
	var attempts atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/refresh":
			require.NoError(t, json.MarshalWrite(w, restcommon.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-refreshed",
				AccessExpiresAt:  time.Now().Add(time.Hour),
				RefreshToken:     "ref-2",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			}))
		case "/rooms/r-1/events":
			if attempts.Add(1) == 1 {
				assert.Equal(t, "Bearer jwt-1", r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			assert.Equal(t, "Bearer jwt-refreshed", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte(": ping\n\nevent: snapshot\ndata: {\"room\":{\"room_id\":\"r-1\",\"version\":1},\"self_role\":\"host\",\"is_authorized_host\":true}\n\n"))
			flusher.Flush()
			_, _ = w.Write([]byte("event: room.voice_updated\ndata: {\"type\":\"room.voice_updated\",\"room\":{\"room_id\":\"r-1\",\"version\":2,\"voice\":{\"enabled\":true,\"lobby\":{\"id\":\"987654\",\"status\":\"active\"}}}}\n\n"))
			flusher.Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	c := newTestRoomsV3Client(t, srv.URL)
	c.sseIdleTimeout = 150 * time.Millisecond

	var snaps []restcommon.RoomSnapshotResponse
	var events []restcommon.RoomEvent
	err := c.SubscribeRoomEvents(context.Background(), "r-1",
		func(s restcommon.RoomSnapshotResponse) { snaps = append(snaps, s) },
		func(e restcommon.RoomEvent) { events = append(events, e) },
	)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, snaps, 1)
	assert.True(t, snaps[0].IsAuthorizedHost)
	require.Len(t, events, 1)
	assert.Equal(t, restcommon.RoomEventVoiceUpdated, events[0].Type)
	require.NotNil(t, events[0].Room.Voice.Lobby)
	assert.Equal(t, "987654", events[0].Room.Voice.Lobby.ID)
}

func TestClientImpl_RoomsV3_RejectsInsecureHTTPAndRedirects(t *testing.T) {
	insecure := newTestRoomsV3Client(t, "http://example.com/api/v3")
	_, err := insecure.CreateOrJoinRoom(context.Background(), restcommon.RoomCreateRequest{})
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	err = insecure.SubscribeRoomEvents(context.Background(), "r-1", nil, nil)
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)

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

	c := newTestRoomsV3Client(t, redirector.URL)
	_, err = c.GetRoom(context.Background(), "r-1")
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	err = c.SubscribeRoomEvents(context.Background(), "r-1", nil, nil)
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)
	assert.Zero(t, targetHits.Load())

	fc, err := NewFileClient("unused.json")
	require.NoError(t, err)
	_, err = fc.CreateOrJoinRoom(context.Background(), restcommon.RoomCreateRequest{})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	err = fc.SubscribeRoomEvents(context.Background(), "r-1", nil, nil)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
}
