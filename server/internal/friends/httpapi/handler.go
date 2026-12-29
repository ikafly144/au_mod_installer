package httpapi

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/friends"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxFriendsJSONBytes int64 = 16 * 1024

// RouteOptions configures URL generation callbacks supplied by the host router.
type RouteOptions struct {
	BuildJoinTokenURL func(ctx *gin.Context, token string) string
}

func callerAccountID(ctx *gin.Context) (string, bool) {
	p, found := authhttp.PrincipalFromContext(ctx)
	if !found {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
		return "", false
	}
	return p.AccountID, true
}

func writeFriendsError(ctx *gin.Context, action string, err error) {
	switch {
	case errors.Is(err, friends.ErrInvalidInput), errors.Is(err, friends.ErrSelfAction), errors.Is(err, friends.ErrRoomNotJoinable):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	case errors.Is(err, friends.ErrBlocked):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeBlocked, err.Error())
	case errors.Is(err, friends.ErrForbidden):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, err.Error())
	case errors.Is(err, friends.ErrNotFound), errors.Is(err, friends.ErrRoomNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, err.Error())
	case errors.Is(err, friends.ErrAlreadyFriends):
		httputil.WriteError(ctx, http.StatusConflict, rest.ErrorCodeAlreadyFriends, err.Error())
	case errors.Is(err, friends.ErrRequestAlreadyExists):
		httputil.WriteError(ctx, http.StatusConflict, rest.ErrorCodeConflict, err.Error())
	case errors.Is(err, friends.ErrRateLimited):
		httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, err.Error())
	default:
		slog.ErrorContext(ctx.Request.Context(), "Friends operation failed", "action", action, "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to "+action)
	}
}

func flushSSE(rc *http.ResponseController, flusher http.Flusher) bool {
	if rc != nil {
		if err := rc.Flush(); err != nil {
			if !errors.Is(err, http.ErrNotSupported) {
				return false
			}
		} else {
			return true
		}
	}
	flusher.Flush()
	return true
}

func writeSSEEvent(w io.Writer, rc *http.ResponseController, flusher http.Flusher, eventName string, payload any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Error("Failed to marshal user SSE payload", "event", eventName, "error", err)
		return false
	}
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(friends.UserSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}

func writeSSEPing(w io.Writer, rc *http.ResponseController, flusher http.Flusher) bool {
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(friends.UserSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}

// RegisterV3Routes mounts the v3 Mod of Us native friends, profile, blocks, presence,
// recent players, room invite/join-request, and unified user SSE endpoints onto api.
// All routes require a user session JWT (PATs are rejected).
func RegisterV3Routes(api *gin.RouterGroup, authSvc *auth.Service, svc *friends.Service, opts RouteOptions) {
	requireJWT := authhttp.RequireJWTAuth(authSvc)

	buildJoinURL := func(ctx *gin.Context) func(token string) string {
		return func(token string) string {
			if opts.BuildJoinTokenURL == nil || token == "" {
				return ""
			}
			return opts.BuildJoinTokenURL(ctx, token)
		}
	}

	api.GET(rest.EndpointV3MeProfileGet.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		view, err := svc.GetMyProfile(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "get profile", err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	api.PATCH(rest.EndpointV3MeProfilePatch.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		var req rest.UpdateProfileRequest
		if !httputil.ReadJSONLimited(ctx, maxFriendsJSONBytes, &req) {
			return
		}
		view, err := svc.UpdateMyProfile(ctx.Request.Context(), accountID, req)
		if err != nil {
			writeFriendsError(ctx, "update profile", err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	api.PUT(rest.EndpointV3MePresencePut.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		var req rest.UpdatePresenceRequest
		if !httputil.ReadJSONLimited(ctx, maxFriendsJSONBytes, &req) {
			return
		}
		state, err := svc.UpdatePresence(ctx.Request.Context(), accountID, req)
		if err != nil {
			writeFriendsError(ctx, "update presence", err)
			return
		}
		ctx.JSON(http.StatusOK, state)
	})

	api.GET(rest.EndpointV3MeRecentPlayers.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		res, err := svc.ListRecentPlayers(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "list recent players", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.GET(rest.EndpointV3MeEvents.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		flusher, ok := ctx.Writer.(http.Flusher)
		if !ok {
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "streaming unsupported")
			return
		}
		events, unsub, err := svc.SubscribeUserEvents(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "subscribe user events", err)
			return
		}
		defer unsub()

		ctx.Header("Content-Type", "text/event-stream; charset=utf-8")
		ctx.Header("Cache-Control", "no-cache, no-transform")
		ctx.Header("Connection", "keep-alive")
		ctx.Header("X-Accel-Buffering", "no")
		ctx.Status(http.StatusOK)

		rc := http.NewResponseController(ctx.Writer)
		if !writeSSEEvent(ctx.Writer, rc, flusher, rest.UserEventConnected, rest.UserEvent{
			Type:      rest.UserEventConnected,
			AccountID: accountID,
			Timestamp: time.Now().UTC(),
		}) {
			return
		}

		keepalive := time.NewTicker(friends.UserSSEKeepaliveInterval)
		defer keepalive.Stop()

		for {
			select {
			case <-ctx.Request.Context().Done():
				return
			case ev, open := <-events:
				if !open {
					return
				}
				if !writeSSEEvent(ctx.Writer, rc, flusher, ev.Type, ev) {
					return
				}
			case <-keepalive.C:
				if !writeSSEPing(ctx.Writer, rc, flusher) {
					return
				}
			}
		}
	})

	api.GET(rest.EndpointV3FriendsList.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		res, err := svc.ListFriends(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "list friends", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.DELETE(rest.EndpointV3FriendDelete.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		if err := svc.RemoveFriend(ctx.Request.Context(), accountID, ctx.Param("account_id")); err != nil {
			writeFriendsError(ctx, "remove friend", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.POST(rest.EndpointV3FriendCodeRotate.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		res, err := svc.RotateFriendCode(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "rotate friend code", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.GET(rest.EndpointV3FriendRequestsList.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		res, err := svc.ListFriendRequests(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "list friend requests", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointV3FriendRequestCreate.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		var req rest.CreateFriendRequest
		if !httputil.ReadJSONLimited(ctx, maxFriendsJSONBytes, &req) {
			return
		}
		view, err := svc.SendFriendRequest(ctx.Request.Context(), accountID, ctx.ClientIP(), req)
		if err != nil {
			writeFriendsError(ctx, "send friend request", err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	api.POST(rest.EndpointV3FriendRequestAccept.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		view, err := svc.AcceptFriendRequest(ctx.Request.Context(), accountID, strings.TrimSpace(ctx.Param("id")))
		if err != nil {
			writeFriendsError(ctx, "accept friend request", err)
			return
		}
		ctx.JSON(http.StatusOK, view)
	})

	api.POST(rest.EndpointV3FriendRequestDecline.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		if err := svc.DeclineFriendRequest(ctx.Request.Context(), accountID, strings.TrimSpace(ctx.Param("id"))); err != nil {
			writeFriendsError(ctx, "decline friend request", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.DELETE(rest.EndpointV3FriendRequestCancel.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		if err := svc.CancelFriendRequest(ctx.Request.Context(), accountID, strings.TrimSpace(ctx.Param("id"))); err != nil {
			writeFriendsError(ctx, "cancel friend request", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.GET(rest.EndpointV3BlocksList.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		res, err := svc.ListBlocks(ctx.Request.Context(), accountID)
		if err != nil {
			writeFriendsError(ctx, "list blocks", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.PUT(rest.EndpointV3BlockAdd.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		if err := svc.AddBlock(ctx.Request.Context(), accountID, ctx.Param("account_id")); err != nil {
			writeFriendsError(ctx, "add block", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.DELETE(rest.EndpointV3BlockRemove.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		if err := svc.RemoveBlock(ctx.Request.Context(), accountID, ctx.Param("account_id")); err != nil {
			writeFriendsError(ctx, "remove block", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.POST(rest.EndpointV3RoomInviteSend.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		roomID := strings.TrimSpace(ctx.Param("room_id"))
		var req rest.RoomInviteRequest
		if !httputil.ReadJSONLimited(ctx, maxFriendsJSONBytes, &req) {
			return
		}
		if err := svc.SendRoomInvite(ctx.Request.Context(), accountID, roomID, req.TargetAccountID, buildJoinURL(ctx), ctx.ClientIP()); err != nil {
			writeFriendsError(ctx, "send room invite", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.POST(rest.EndpointV3RoomJoinRequestSend.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		roomID := strings.TrimSpace(ctx.Param("room_id"))
		res, err := svc.SendRoomJoinRequest(ctx.Request.Context(), accountID, roomID, buildJoinURL(ctx), ctx.ClientIP())
		if err != nil {
			writeFriendsError(ctx, "send room join request", err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointV3RoomJoinRequestReply.Route, requireJWT, func(ctx *gin.Context) {
		accountID, ok := callerAccountID(ctx)
		if !ok {
			return
		}
		roomID := strings.TrimSpace(ctx.Param("room_id"))
		requesterID := strings.TrimSpace(ctx.Param("account_id"))
		var req rest.RoomJoinRequestReplyRequest
		if !httputil.ReadJSONLimited(ctx, maxFriendsJSONBytes, &req) {
			return
		}
		if err := svc.ReplyRoomJoinRequest(ctx.Request.Context(), accountID, roomID, requesterID, req.Approve, buildJoinURL(ctx)); err != nil {
			writeFriendsError(ctx, "reply room join request", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
