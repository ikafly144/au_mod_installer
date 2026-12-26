package rest

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func TestClientImpl_FriendsV3_AllEndpoints(t *testing.T) {
	var refreshCount atomic.Int32
	var forceExpiredOnce atomic.Bool
	forceExpiredOnce.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /auth/refresh":
			refreshCount.Add(1)
			require.NoError(t, json.MarshalWrite(w, restcommon.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-2",
				AccessExpiresAt:  time.Now().Add(time.Hour),
				RefreshToken:     "ref-2",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			}))
		case http.MethodGet + " /me/profile":
			if forceExpiredOnce.CompareAndSwap(true, false) {
				assert.Equal(t, "Bearer jwt-1", r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":"unauthorized","error":"expired"}`))
				return
			}
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			require.NoError(t, json.MarshalWrite(w, restcommon.UserProfileView{
				AccountID:   "acc-1",
				DisplayName: "Crewmate",
				FriendCode:  "ABCD1234",
			}))
		case http.MethodPatch + " /me/profile":
			var req restcommon.UpdateProfileRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			require.NotNil(t, req.DisplayName)
			assert.Equal(t, "Updated", *req.DisplayName)
			require.NoError(t, json.MarshalWrite(w, restcommon.UserProfileView{
				AccountID:   "acc-1",
				DisplayName: *req.DisplayName,
			}))
		case http.MethodPost + " /friends/code/rotate":
			require.NoError(t, json.MarshalWrite(w, restcommon.RotateFriendCodeResponse{
				FriendCode: "WXYZ5678",
			}))
		case http.MethodPut + " /me/presence":
			var req restcommon.UpdatePresenceRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, restcommon.PresenceStatusInLobby, req.Status)
			require.NoError(t, json.MarshalWrite(w, restcommon.PresenceState{
				Status: req.Status,
				RoomID: req.RoomID,
			}))
		case http.MethodGet + " /me/recent-players":
			require.NoError(t, json.MarshalWrite(w, restcommon.RecentPlayersResponse{
				Players: []restcommon.RecentPlayerView{{AccountID: "acc-9", DisplayName: "Recent"}},
			}))
		case http.MethodGet + " /friends":
			require.NoError(t, json.MarshalWrite(w, restcommon.FriendsListResponse{
				Friends: []restcommon.FriendView{{AccountID: "acc-2", DisplayName: "Ally"}},
			}))
		case http.MethodDelete + " /friends/acc-2":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet + " /friends/requests":
			require.NoError(t, json.MarshalWrite(w, restcommon.FriendRequestsListResponse{
				Incoming: []restcommon.FriendRequestView{{ID: "req-1", FromAccountID: "acc-3"}},
				Outgoing: []restcommon.FriendRequestView{{ID: "req-2", ToAccountID: "acc-4"}},
			}))
		case http.MethodPost + " /friends/requests":
			var req restcommon.CreateFriendRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "ABCD1234", req.FriendCode)
			require.NoError(t, json.MarshalWrite(w, restcommon.FriendRequestView{
				ID:          "req-3",
				ToAccountID: "acc-5",
				Status:      restcommon.FriendRequestPending,
			}))
		case http.MethodPost + " /friends/requests/req-1/accept":
			require.NoError(t, json.MarshalWrite(w, restcommon.FriendView{
				AccountID:   "acc-3",
				DisplayName: "NewFriend",
			}))
		case http.MethodPost + " /friends/requests/req-1/decline":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete + " /friends/requests/req-2":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet + " /blocks":
			require.NoError(t, json.MarshalWrite(w, restcommon.BlocksListResponse{
				Blocks: []restcommon.BlockedUserView{{AccountID: "acc-8", DiscordUserID: "999"}},
			}))
		case http.MethodPut + " /blocks/acc-8":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete + " /blocks/acc-8":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost + " /rooms/r-1/invites":
			var req restcommon.RoomInviteRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.Equal(t, "acc-2", req.TargetAccountID)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost + " /rooms/r-1/join-requests":
			require.NoError(t, json.MarshalWrite(w, restcommon.RoomJoinRequestResponse{
				Status:  "approved",
				JoinURL: "mod-of-us://join_game/v3/r-1?server=https%3A%2F%2Fexample.com",
			}))
		case http.MethodPost + " /rooms/r-1/join-requests/acc-3/reply":
			var req restcommon.RoomJoinRequestReplyRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &req))
			assert.True(t, req.Approve)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c := newTestRoomsV3Client(t, srv.URL)

	prof, err := c.GetMyProfile(ctx)
	require.NoError(t, err)
	assert.Equal(t, "ABCD1234", prof.FriendCode)
	assert.Equal(t, int32(1), refreshCount.Load())

	name := "Updated"
	prof, err = c.UpdateMyProfile(ctx, restcommon.UpdateProfileRequest{DisplayName: &name})
	require.NoError(t, err)
	assert.Equal(t, "Updated", prof.DisplayName)

	rot, err := c.RotateFriendCode(ctx)
	require.NoError(t, err)
	assert.Equal(t, "WXYZ5678", rot.FriendCode)

	pres, err := c.UpdateMyPresence(ctx, restcommon.UpdatePresenceRequest{Status: restcommon.PresenceStatusInLobby, RoomID: "r-1"})
	require.NoError(t, err)
	assert.Equal(t, "r-1", pres.RoomID)

	recent, err := c.ListRecentPlayers(ctx)
	require.NoError(t, err)
	require.Len(t, recent.Players, 1)

	friends, err := c.ListFriends(ctx)
	require.NoError(t, err)
	require.Len(t, friends.Friends, 1)
	require.NoError(t, c.RemoveFriend(ctx, "acc-2"))

	reqs, err := c.ListFriendRequests(ctx)
	require.NoError(t, err)
	require.Len(t, reqs.Incoming, 1)
	require.Len(t, reqs.Outgoing, 1)

	created, err := c.SendFriendRequest(ctx, restcommon.CreateFriendRequest{FriendCode: "ABCD1234"})
	require.NoError(t, err)
	assert.Equal(t, "req-3", created.ID)

	accepted, err := c.AcceptFriendRequest(ctx, "req-1")
	require.NoError(t, err)
	assert.Equal(t, "acc-3", accepted.AccountID)

	require.NoError(t, c.DeclineFriendRequest(ctx, "req-1"))
	require.NoError(t, c.CancelFriendRequest(ctx, "req-2"))

	blocks, err := c.ListBlocks(ctx)
	require.NoError(t, err)
	require.Len(t, blocks.Blocks, 1)
	require.NoError(t, c.AddBlock(ctx, "acc-8"))
	require.NoError(t, c.RemoveBlock(ctx, "acc-8"))

	require.NoError(t, c.SendRoomInvite(ctx, "r-1", "acc-2"))
	jr, err := c.SendRoomJoinRequest(ctx, "r-1")
	require.NoError(t, err)
	assert.Equal(t, "approved", jr.Status)
	require.NoError(t, c.ReplyRoomJoinRequest(ctx, "r-1", "acc-3", true))
}

func TestClientImpl_FriendsV3_ErrorMappings(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"blocked", http.StatusForbidden, `{"code":"blocked"}`, ErrBlocked},
		{"already friends", http.StatusConflict, `{"code":"already_friends"}`, ErrAlreadyFriends},
		{"request exists", http.StatusConflict, `{"code":"conflict"}`, ErrFriendRequestExists},
		{"unauthorized", http.StatusUnauthorized, `{"code":"unauthorized"}`, ErrRoomVoiceUnauthorized},
		{"rate limited", http.StatusTooManyRequests, `{"code":"rate_limited"}`, ErrRoomVoiceRateLimited},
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
			_, err := c.SendFriendRequest(context.Background(), restcommon.CreateFriendRequest{FriendCode: "ABCD1234"})
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestClientImpl_FriendsV3_SSEAndRefreshAndTimeout(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/refresh":
			require.NoError(t, json.MarshalWrite(w, restcommon.AuthTokenResponse{
				AccountID:        "acc-1",
				Role:             "user",
				AccessToken:      "jwt-2",
				AccessExpiresAt:  time.Now().Add(time.Hour),
				RefreshToken:     "ref-2",
				RefreshExpiresAt: time.Now().Add(24 * time.Hour),
			}))
		case "/me/events":
			n := attempts.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			assert.Equal(t, "Bearer jwt-2", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, ok := w.(http.Flusher)
			require.True(t, ok)

			_, _ = fmt.Fprint(w, "event: connected\ndata: {\"type\":\"connected\",\"account_id\":\"acc-1\"}\n\n")
			_, _ = fmt.Fprint(w, "event: friend.removed\ndata: {\"account_id\":\"acc-2\"}\n\n")
			flusher.Flush()
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := newTestRoomsV3Client(t, srv.URL)
	c.sseIdleTimeout = 150 * time.Millisecond

	var events []restcommon.UserEvent
	err := c.SubscribeUserEvents(context.Background(), func(ev restcommon.UserEvent) {
		events = append(events, ev)
	})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, events, 2)
	assert.Equal(t, restcommon.UserEventConnected, events[0].Type)
	assert.Equal(t, restcommon.UserEventFriendRemoved, events[1].Type)
	assert.Equal(t, "acc-2", events[1].AccountID)
}

func TestClientImpl_FriendsV3_HTTPSEnforcementAndFileClient(t *testing.T) {
	c := newTestRoomsV3Client(t, "http://example.com")
	err := c.SubscribeUserEvents(context.Background(), nil)
	assert.ErrorIs(t, err, ErrRoomVoiceInsecureTransport)

	fc, err := NewFileClient("dummy.json")
	require.NoError(t, err)
	ctx := context.Background()
	_, err = fc.GetMyProfile(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.UpdateMyProfile(ctx, restcommon.UpdateProfileRequest{})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.RotateFriendCode(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.UpdateMyPresence(ctx, restcommon.UpdatePresenceRequest{})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.ListRecentPlayers(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.ListFriends(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.RemoveFriend(ctx, "a"), ErrRoomVoiceUnavailable)
	_, err = fc.ListFriendRequests(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.SendFriendRequest(ctx, restcommon.CreateFriendRequest{})
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	_, err = fc.AcceptFriendRequest(ctx, "r")
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.DeclineFriendRequest(ctx, "r"), ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.CancelFriendRequest(ctx, "r"), ErrRoomVoiceUnavailable)
	_, err = fc.ListBlocks(ctx)
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.AddBlock(ctx, "a"), ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.RemoveBlock(ctx, "a"), ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.SendRoomInvite(ctx, "r", "a"), ErrRoomVoiceUnavailable)
	_, err = fc.SendRoomJoinRequest(ctx, "r")
	assert.ErrorIs(t, err, ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.ReplyRoomJoinRequest(ctx, "r", "a", true), ErrRoomVoiceUnavailable)
	assert.ErrorIs(t, fc.SubscribeUserEvents(ctx, nil), ErrRoomVoiceUnavailable)
}
