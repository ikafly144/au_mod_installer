package httpapi

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/rooms"
)

const maxRoomJSONBytes int64 = 16 * 1024

// RouteOptions configures URL and HTML rendering callbacks supplied by the host router.
type RouteOptions struct {
	BuildURL      func(ctx *gin.Context, routePath string) string
	JoinHTML      func(message, deepLink string, success bool) string
	BuildDeepLink func(ctx *gin.Context, token, errorType string) string
}

func joinTokenRoute(token string) string {
	return "/join/" + url.PathEscape(token)
}

func resolveShareRouteURL(ctx *gin.Context, opts RouteOptions, raw string) string {
	if raw == "" || opts.BuildURL == nil {
		return raw
	}
	if strings.HasPrefix(raw, "/") {
		return opts.BuildURL(ctx, raw)
	}
	return raw
}

func attachShareURL(ctx *gin.Context, opts RouteOptions, view *rest.RoomView) {
	if view == nil || view.Share == nil || opts.BuildURL == nil {
		return
	}
	if view.Share.DiscordJoinURL != "" {
		view.Share.DiscordJoinURL = resolveShareRouteURL(ctx, opts, view.Share.DiscordJoinURL)
	}
	if view.Share.JoinLink != nil && view.Share.JoinLink.URL != "" {
		view.Share.JoinLink.URL = resolveShareRouteURL(ctx, opts, view.Share.JoinLink.URL)
	}
}

func writeRoomError(ctx *gin.Context, action string, err error) {
	switch {
	case errors.Is(err, rooms.ErrInvalidInput):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	case errors.Is(err, rooms.ErrNotMember), errors.Is(err, rooms.ErrNotHost), errors.Is(err, rooms.ErrForbidden):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, err.Error())
	case errors.Is(err, rooms.ErrFeatureNotEnabled):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeFeatureNotEnabled, "feature not enabled")
	case errors.Is(err, rooms.ErrRoomNotFound), errors.Is(err, rooms.ErrShareNotFound), errors.Is(err, rooms.ErrJoinTokenNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, err.Error())
	case errors.Is(err, rooms.ErrRoomClosed), errors.Is(err, rooms.ErrShareExpired), errors.Is(err, rooms.ErrJoinTokenExpired):
		httputil.WriteError(ctx, http.StatusGone, "", err.Error())
	case errors.Is(err, rooms.ErrRoomFull), errors.Is(err, rooms.ErrRateLimited):
		httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, err.Error())
	case errors.Is(err, rooms.ErrDiscordNotConfigured):
		httputil.WriteError(ctx, http.StatusServiceUnavailable, rest.ErrorCodeDiscordNotConfigured, "discord integration not configured")
	case errors.Is(err, rooms.ErrVCCapacityReached):
		httputil.WriteError(ctx, http.StatusServiceUnavailable, rest.ErrorCodeVCCapacityReached, "active vc room capacity reached")
	case errors.Is(err, rooms.ErrDiscordUpstream):
		slog.ErrorContext(ctx.Request.Context(), "Room Discord upstream error", "action", action, "error", err)
		httputil.WriteError(ctx, http.StatusBadGateway, rest.ErrorCodeDiscordUpstreamError, "discord upstream error")
	default:
		slog.ErrorContext(ctx.Request.Context(), "Room operation failed", "action", action, "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to "+action)
	}
}

func callerInfo(ctx *gin.Context) (accountID, clientVersion string, ok bool) {
	p, found := authhttp.PrincipalFromContext(ctx)
	if !found {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
		return "", "", false
	}
	return p.AccountID, strings.TrimSpace(ctx.GetHeader(rest.HeaderClientVersion)), true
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
		slog.Error("Failed to marshal v3 room SSE payload", "event", eventName, "error", err)
		return false
	}
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(rooms.RoomSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}

func writeSSEPing(w io.Writer, rc *http.ResponseController, flusher http.Flusher) bool {
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(rooms.RoomSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}

// RegisterV3Routes mounts the v3 Server-Authoritative Room endpoints onto api.
// All mutating/member routes require a user session JWT (PATs are rejected).
// Only GET /join/:token is public for temporary join-link HTML and .aupack downloads.
func RegisterV3Routes(api *gin.RouterGroup, authSvc *auth.Service, svc *rooms.Service, opts RouteOptions) {
	requireJWT := authhttp.RequireJWTAuth(authSvc)

	api.POST(rest.EndpointV3RoomsCreate.Route, requireJWT, func(ctx *gin.Context) {
		accountID, clientVersion, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomCreateRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.CreateOrJoinRoom(ctx.Request.Context(), accountID, clientVersion, ctx.ClientIP(), req)
		if err != nil {
			writeRoomError(ctx, "create room", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.GET(rest.EndpointV3RoomGet.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		snap, err := svc.GetRoom(ctx.Request.Context(), accountID, ctx.Param("room_id"))
		if err != nil {
			writeRoomError(ctx, "get room", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.DELETE(rest.EndpointV3RoomDelete.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		if err := svc.CloseRoom(ctx.Request.Context(), accountID, ctx.Param("room_id")); err != nil {
			writeRoomError(ctx, "close room", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.POST(rest.EndpointV3RoomJoin.Route, requireJWT, func(ctx *gin.Context) {
		accountID, clientVersion, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomJoinRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.JoinRoom(ctx.Request.Context(), accountID, clientVersion, ctx.ClientIP(), ctx.Param("room_id"), req)
		if err != nil {
			writeRoomError(ctx, "join room", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.PUT(rest.EndpointV3RoomHeartbeat.Route, requireJWT, func(ctx *gin.Context) {
		accountID, clientVersion, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomHeartbeatRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.Heartbeat(ctx.Request.Context(), accountID, clientVersion, ctx.ClientIP(), ctx.Param("room_id"), req)
		if err != nil {
			writeRoomError(ctx, "heartbeat room", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.POST(rest.EndpointV3RoomLeave.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		if err := svc.LeaveRoom(ctx.Request.Context(), accountID, ctx.Param("room_id")); err != nil {
			writeRoomError(ctx, "leave room", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.PATCH(rest.EndpointV3RoomTransferHost.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomTransferHostRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.TransferHost(ctx.Request.Context(), accountID, ctx.Param("room_id"), req.TargetAccountID)
		if err != nil {
			writeRoomError(ctx, "transfer host", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.POST(rest.EndpointV3RoomKick.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomKickRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.KickMember(ctx.Request.Context(), accountID, ctx.Param("room_id"), req.TargetAccountID)
		if err != nil {
			writeRoomError(ctx, "kick member", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.PUT(rest.EndpointV3RoomVoiceUpdate.Route, requireJWT, func(ctx *gin.Context) {
		accountID, clientVersion, ok := callerInfo(ctx)
		if !ok {
			return
		}
		var req rest.RoomVoiceUpdateRequest
		if !httputil.ReadJSONLimited(ctx, maxRoomJSONBytes, &req) {
			return
		}
		snap, err := svc.UpdateVoice(ctx.Request.Context(), accountID, clientVersion, ctx.ClientIP(), ctx.Param("room_id"), req)
		if err != nil {
			writeRoomError(ctx, "update room voice", err)
			return
		}
		attachShareURL(ctx, opts, &snap.Room)
		ctx.JSON(http.StatusOK, snap)
	})

	api.PUT(rest.EndpointV3RoomSharePut.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, rooms.MaxShareAupackBytes+(1<<20))
		fileHeader, err := ctx.FormFile("aupack")
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				httputil.WriteError(ctx, http.StatusRequestEntityTooLarge, rest.ErrorCodeInvalidRequest, "aupack too large")
				return
			}
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "aupack is required")
			return
		}
		f, err := fileHeader.Open()
		if err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid aupack file")
			return
		}
		defer f.Close()

		aupack, err := io.ReadAll(io.LimitReader(f, rooms.MaxShareAupackBytes+1))
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				httputil.WriteError(ctx, http.StatusRequestEntityTooLarge, rest.ErrorCodeInvalidRequest, "aupack too large")
				return
			}
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "failed to read aupack file")
			return
		}
		if len(aupack) > rooms.MaxShareAupackBytes {
			httputil.WriteError(ctx, http.StatusRequestEntityTooLarge, rest.ErrorCodeInvalidRequest, "aupack too large")
			return
		}

		var roomInfo *rest.RoomInfo
		if strings.TrimSpace(ctx.PostForm("lobby_code")) != "" ||
			strings.TrimSpace(ctx.PostForm("server_ip")) != "" ||
			strings.TrimSpace(ctx.PostForm("match_maker_ip")) != "" ||
			strings.TrimSpace(ctx.PostForm("game_version")) != "" ||
			strings.TrimSpace(ctx.PostForm("launcher_version")) != "" {
			serverPort := uint16(0)
			if s := strings.TrimSpace(ctx.PostForm("server_port")); s != "" {
				p, err := strconv.ParseUint(s, 10, 16)
				if err != nil {
					httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid server_port")
					return
				}
				serverPort = uint16(p)
			}
			mmPort := uint16(0)
			if s := strings.TrimSpace(ctx.PostForm("match_maker_port")); s != "" {
				p, err := strconv.ParseUint(s, 10, 16)
				if err != nil {
					httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid match_maker_port")
					return
				}
				mmPort = uint16(p)
			}
			roomInfo = &rest.RoomInfo{
				LobbyCode:       strings.TrimSpace(ctx.PostForm("lobby_code")),
				ServerIP:        strings.TrimSpace(ctx.PostForm("server_ip")),
				ServerPort:      serverPort,
				MatchMakerIp:    strings.TrimSpace(ctx.PostForm("match_maker_ip")),
				MatchMakerPort:  mmPort,
				GameVersion:     strings.TrimSpace(ctx.PostForm("game_version")),
				LauncherVersion: strings.TrimSpace(ctx.PostForm("launcher_version")),
			}
		}

		friendsOpen := true
		if rawFO := strings.TrimSpace(ctx.PostForm("friends_open")); rawFO != "" {
			parsed, parseErr := strconv.ParseBool(rawFO)
			if parseErr != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid friends_open")
				return
			}
			friendsOpen = parsed
		}

		roomID := ctx.Param("room_id")
		share, err := svc.PutShare(ctx.Request.Context(), accountID, ctx.ClientIP(), roomID, aupack, ctx.PostForm("visibility"), friendsOpen, roomInfo)
		if err != nil {
			writeRoomError(ctx, "put room share", err)
			return
		}
		resp := rest.RoomShareResponse{
			RoomID:          roomID,
			FriendsOpen:     share.FriendsOpen,
			ShareGeneration: share.Generation,
			ExpiresAt:       share.ExpiresAt,
		}
		if share.FriendsOpen && share.DiscordToken != "" {
			resp.DiscordJoinURL = resolveShareRouteURL(ctx, opts, joinTokenRoute(share.DiscordToken))
		}
		if share.ActiveLink != nil && share.ActiveLink.Token != "" {
			resp.JoinLink = &rest.RoomJoinLinkView{
				URL:       resolveShareRouteURL(ctx, opts, joinTokenRoute(share.ActiveLink.Token)),
				CreatedAt: share.ActiveLink.CreatedAt,
				ExpiresAt: share.ActiveLink.ExpiresAt,
			}
		}
		ctx.JSON(http.StatusOK, resp)
	})

	api.DELETE(rest.EndpointV3RoomShareDelete.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		if err := svc.DeleteShare(ctx.Request.Context(), accountID, ctx.Param("room_id")); err != nil {
			writeRoomError(ctx, "delete room share", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.POST(rest.EndpointV3RoomJoinLinkCreate.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		roomID := ctx.Param("room_id")
		link, err := svc.CreateJoinLink(ctx.Request.Context(), accountID, ctx.ClientIP(), roomID)
		if err != nil {
			writeRoomError(ctx, "create room join link", err)
			return
		}
		ctx.JSON(http.StatusOK, rest.RoomJoinLinkResponse{
			RoomID:    roomID,
			URL:       resolveShareRouteURL(ctx, opts, joinTokenRoute(link.Token)),
			CreatedAt: link.CreatedAt,
			ExpiresAt: link.ExpiresAt,
		})
	})

	api.DELETE(rest.EndpointV3RoomJoinLinkDelete.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		if err := svc.RevokeJoinLink(ctx.Request.Context(), accountID, ctx.Param("room_id")); err != nil {
			writeRoomError(ctx, "revoke room join link", err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	api.GET(rest.EndpointV3JoinByToken.Route, func(ctx *gin.Context) {
		token := strings.TrimSpace(ctx.Param("token"))
		if token == "" {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "join token is required")
			return
		}
		if ctx.Query("download") != "" {
			data, err := svc.GetJoinDownloadByToken(ctx.Request.Context(), ctx.ClientIP(), token)
			if err != nil {
				writeRoomError(ctx, "download room share", err)
				return
			}
			ctx.JSON(http.StatusOK, data)
			return
		}

		_, _, err := svc.GetJoinMetaByToken(ctx.Request.Context(), ctx.ClientIP(), token)
		if err != nil {
			message := "この参加リンクは無効です。時間切れの可能性があります。"
			errorType := rest.JoinGameErrorInvalidSession
			status := http.StatusNotFound
			switch {
			case errors.Is(err, rooms.ErrRateLimited):
				httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, err.Error())
				return
			case errors.Is(err, rooms.ErrJoinTokenExpired), errors.Is(err, rooms.ErrShareExpired), errors.Is(err, rooms.ErrRoomClosed):
				message = "この参加リンクは有効期限切れです。"
				errorType = rest.JoinGameErrorSessionExpired
				status = http.StatusGone
			case errors.Is(err, rooms.ErrJoinTokenNotFound), errors.Is(err, rooms.ErrRoomNotFound), errors.Is(err, rooms.ErrShareNotFound):
				message = "この参加リンクは見つかりません。"
				errorType = rest.JoinGameErrorSessionNotFound
			}
			deepLink := ""
			if opts.BuildDeepLink != nil {
				deepLink = opts.BuildDeepLink(ctx, token, errorType)
			}
			html := ""
			if opts.JoinHTML != nil {
				html = opts.JoinHTML(message, deepLink, false)
			}
			ctx.Header("Content-Type", "text/html; charset=utf-8")
			ctx.String(status, html)
			return
		}
		deepLink := ""
		if opts.BuildDeepLink != nil {
			deepLink = opts.BuildDeepLink(ctx, token, "")
		}
		html := ""
		if opts.JoinHTML != nil {
			html = opts.JoinHTML("", deepLink, true)
		}
		ctx.Header("Content-Type", "text/html; charset=utf-8")
		ctx.String(http.StatusOK, html)
	})

	api.GET(rest.EndpointV3RoomEvents.Route, requireJWT, func(ctx *gin.Context) {
		accountID, _, ok := callerInfo(ctx)
		if !ok {
			return
		}
		flusher, ok := ctx.Writer.(http.Flusher)
		if !ok {
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "streaming unsupported")
			return
		}
		initial, events, unsub, err := svc.SubscribeEvents(ctx.Request.Context(), accountID, ctx.Param("room_id"))
		if err != nil {
			writeRoomError(ctx, "subscribe room events", err)
			return
		}
		defer unsub()

		ctx.Header("Content-Type", "text/event-stream; charset=utf-8")
		ctx.Header("Cache-Control", "no-cache, no-transform")
		ctx.Header("Connection", "keep-alive")
		ctx.Header("X-Accel-Buffering", "no")
		ctx.Status(http.StatusOK)

		rc := http.NewResponseController(ctx.Writer)
		attachShareURL(ctx, opts, &initial.Room)
		if !writeSSEEvent(ctx.Writer, rc, flusher, rest.RoomEventSnapshot, initial) {
			return
		}

		keepalive := time.NewTicker(rooms.RoomSSEKeepaliveInterval)
		defer keepalive.Stop()

		for {
			select {
			case <-ctx.Request.Context().Done():
				return
			case ev, open := <-events:
				if !open {
					return
				}
				attachShareURL(ctx, opts, &ev.Room)
				if !writeSSEEvent(ctx.Writer, rc, flusher, ev.Type, ev) {
					return
				}
				if ev.Type == rest.RoomEventClosed {
					return
				}
			case <-keepalive.C:
				if !writeSSEPing(ctx.Writer, rc, flusher) {
					return
				}
			}
		}
	})
}
