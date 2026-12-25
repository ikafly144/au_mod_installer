package main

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
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
)

const (
	maxShareGameAupackBytes  = 10 << 20 // 10 MiB
	roomVoiceSSEWriteTimeout = 10 * time.Second
)

func mountLegacyShareGameRoutes(
	api *gin.RouterGroup,
	rooms *roomlegacy.Service,
	pool roomlegacy.RoomPool,
	resolvedVer string,
	pathPrefix string,
	mountBasePath string,
	trustProxyHeaders bool,
) {
	api.POST(rest.EndpointShareGame.Route, func(ctx *gin.Context) {
		ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxShareGameAupackBytes+(1<<20))
		fileHeader, err := ctx.FormFile("aupack")
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				ctx.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "aupack too large"})
				return
			}
			if errors.Is(err, http.ErrMissingFile) {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "aupack is required"})
				return
			}
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid multipart body"})
			return
		}
		file, err := fileHeader.Open()
		if err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid aupack file"})
			return
		}
		defer file.Close()

		aupack, err := io.ReadAll(io.LimitReader(file, maxShareGameAupackBytes+1))
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				ctx.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "aupack too large"})
				return
			}
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "failed to read aupack file"})
			return
		}
		if len(aupack) > maxShareGameAupackBytes {
			ctx.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "aupack too large"})
			return
		}
		serverPort := uint16(0)
		serverPortStr := strings.TrimSpace(ctx.PostForm("server_port"))
		if serverPortStr != "" {
			parsed, err := strconv.ParseUint(serverPortStr, 10, 16)
			if err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid server_port"})
				return
			}
			serverPort = uint16(parsed)
		}
		matchMakerPort := uint16(0)
		matchMakerPortStr := strings.TrimSpace(ctx.PostForm("match_maker_port"))
		if matchMakerPortStr != "" {
			parsed, err := strconv.ParseUint(matchMakerPortStr, 10, 16)
			if err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid match_maker_port"})
				return
			}
			matchMakerPort = uint16(parsed)
		}
		room := rest.RoomInfo{
			LobbyCode:      strings.TrimSpace(ctx.PostForm("lobby_code")),
			ServerIP:       strings.TrimSpace(ctx.PostForm("server_ip")),
			ServerPort:     serverPort,
			MatchMakerIp:   strings.TrimSpace(ctx.PostForm("match_maker_ip")),
			MatchMakerPort: matchMakerPort,
			GameVersion:    strings.TrimSpace(ctx.PostForm("game_version")),
		}
		if resolvedVer == rest.APIVersionV2 {
			room.LauncherVersion = strings.TrimSpace(ctx.PostForm("launcher_version"))
		}
		req := rest.ShareGameRequest{
			Aupack: aupack,
			Room:   room,
		}
		if len(req.Aupack) == 0 {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "aupack is required"})
			return
		}
		ip := clientIP(ctx)
		rs, err := rooms.CreateSharedGame(pool, ip, req)
		if err != nil {
			if err == roomlegacy.ErrShareGameRateLimited {
				ctx.JSON(http.StatusTooManyRequests, gin.H{"error": "rate limited"})
				return
			}
			slog.ErrorContext(ctx, "Failed to create shared game", "error", err, "ip", ip, "pool", pool)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create shared game"})
			return
		}
		joinPath := combinePath(pathPrefix, mountBasePath, rest.EndpointJoinGame.Route)
		rs.URL = absoluteURL(ctx, joinPath+"?session_id="+url.QueryEscape(rs.SessionID), trustProxyHeaders)
		ctx.JSON(http.StatusOK, rs)
	})
	api.DELETE(rest.EndpointDeleteShareGame.Route, func(ctx *gin.Context) {
		sessionID := strings.TrimSpace(ctx.Query("session_id"))
		hostKey := strings.TrimSpace(ctx.Query("host_key"))
		if sessionID == "" || hostKey == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "session_id and host_key are required"})
			return
		}
		if err := rooms.DeleteSharedGame(pool, sessionID, hostKey); err != nil {
			switch err {
			case roomlegacy.ErrShareGameNotFound:
				ctx.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			case roomlegacy.ErrShareGameUnauthorized:
				ctx.JSON(http.StatusForbidden, gin.H{"error": "invalid host key"})
			default:
				slog.ErrorContext(ctx, "Failed to delete shared game", "error", err, "session_id", sessionID, "pool", pool)
				ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete shared game"})
			}
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	api.PUT(rest.EndpointUpdateShareGame.Route, func(ctx *gin.Context) {
		sessionID := strings.TrimSpace(ctx.Query("session_id"))
		hostKey := strings.TrimSpace(ctx.Query("host_key"))
		if sessionID == "" || hostKey == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "session_id and host_key are required"})
			return
		}
		rs, err := rooms.UpdateSharedGameExpiration(pool, sessionID, hostKey)
		if err != nil {
			switch err {
			case roomlegacy.ErrShareGameNotFound:
				ctx.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			case roomlegacy.ErrShareGameUnauthorized:
				ctx.JSON(http.StatusForbidden, gin.H{"error": "invalid host key"})
			default:
				slog.ErrorContext(ctx, "Failed to update shared game expiration", "error", err, "session_id", sessionID, "pool", pool)
				ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update shared game expiration"})
			}
			return
		}
		joinPath := combinePath(pathPrefix, mountBasePath, rest.EndpointJoinGame.Route)
		rs.URL = absoluteURL(ctx, joinPath+"?session_id="+url.QueryEscape(rs.SessionID), trustProxyHeaders)
		ctx.JSON(http.StatusOK, rs)
	})
	api.GET(rest.EndpointJoinGame.Route, func(ctx *gin.Context) {
		sessionID := strings.TrimSpace(ctx.Query("session_id"))
		if sessionID == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "session_id is required"})
			return
		}
		if ctx.Query("download") != "" {
			data, err := rooms.GetJoinGameDownload(pool, sessionID)
			if err != nil {
				switch err {
				case roomlegacy.ErrShareGameNotFound:
					ctx.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
				case roomlegacy.ErrShareGameExpired:
					ctx.JSON(http.StatusGone, gin.H{"error": "session expired"})
				default:
					slog.ErrorContext(ctx, "Failed to get join game download", "error", err, "session_id", sessionID, "pool", pool)
					ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get join game data"})
				}
				return
			}
			ctx.JSON(http.StatusOK, data)
			return
		}

		serverBase := absoluteURL(ctx, combinePath(pathPrefix, mountBasePath, ""), trustProxyHeaders)
		_, err := rooms.GetJoinGameMeta(pool, sessionID)
		if err != nil {
			message := "この参加リンクは無効です。時間切れの可能性があります。"
			errorType := rest.JoinGameErrorInvalidSession
			switch err {
			case roomlegacy.ErrShareGameExpired:
				message = "この参加リンクは有効期限切れです。"
				errorType = rest.JoinGameErrorSessionExpired
			case roomlegacy.ErrShareGameNotFound:
				message = "この参加リンクは見つかりません。"
				errorType = rest.JoinGameErrorSessionNotFound
			}
			deepLink := buildJoinGameDeepLink(resolvedVer, serverBase, sessionID, errorType)
			ctx.Header("Content-Type", "text/html; charset=utf-8")
			ctx.String(http.StatusNotFound, joinGameHTML(message, deepLink, false))
			return
		}
		deepLink := buildJoinGameDeepLink(resolvedVer, serverBase, sessionID, "")
		ctx.Header("Content-Type", "text/html; charset=utf-8")
		ctx.String(http.StatusOK, joinGameHTML("", deepLink, true))
	})
}

func mountRoomVoiceRoutes(api *gin.RouterGroup, rooms *roomlegacy.Service, authSvc *auth.Service) {
	optionalAuth := func(ctx *gin.Context) { ctx.Next() }
	if authSvc != nil {
		optionalAuth = authhttp.OptionalAuth(authSvc)
	}
	callerIdentity := func(ctx *gin.Context) (accountID, clientVersion string) {
		if p, ok := authhttp.PrincipalFromContext(ctx); ok {
			accountID = p.AccountID
		}
		clientVersion = strings.TrimSpace(ctx.GetHeader(rest.HeaderClientVersion))
		return accountID, clientVersion
	}

	api.POST(rest.EndpointJoinRoomVoiceSession.Route, optionalAuth, func(ctx *gin.Context) {
		var req rest.RoomVoiceSessionRequest
		if !httputil.ReadJSONLimited(ctx, 4096, &req) {
			return
		}
		accountID, clientVersion := callerIdentity(ctx)
		rs, err := rooms.JoinRoomVoiceSessionWithContext(ctx.Request.Context(), clientIP(ctx), accountID, clientVersion, req)
		if err != nil {
			writeRoomVoiceError(ctx, "join room voice session", err)
			return
		}
		ctx.JSON(http.StatusOK, rs)
	})

	api.PUT(rest.EndpointUpdateRoomVoiceSession.Route, optionalAuth, func(ctx *gin.Context) {
		token := strings.TrimSpace(ctx.GetHeader(rest.HeaderRoomVoiceToken))
		if token == "" {
			ctx.JSON(http.StatusUnauthorized, gin.H{"error": "missing room voice session token"})
			return
		}
		var req rest.RoomVoiceSessionRequest
		if !httputil.ReadJSONLimited(ctx, 4096, &req) {
			return
		}
		accountID, _ := callerIdentity(ctx)
		rs, err := rooms.UpdateRoomVoiceSessionWithContext(ctx.Request.Context(), clientIP(ctx), token, accountID, req)
		if err != nil {
			writeRoomVoiceError(ctx, "update room voice session", err)
			return
		}
		ctx.JSON(http.StatusOK, rs)
	})

	api.DELETE(rest.EndpointLeaveRoomVoiceSession.Route, func(ctx *gin.Context) {
		roomKey := strings.TrimSpace(ctx.Query("room_key"))
		if roomKey == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "room_key is required"})
			return
		}
		token := strings.TrimSpace(ctx.GetHeader(rest.HeaderRoomVoiceToken))
		if token == "" {
			ctx.JSON(http.StatusUnauthorized, gin.H{"error": "missing room voice session token"})
			return
		}
		if err := rooms.LeaveRoomVoiceSession(roomKey, token); err != nil {
			writeRoomVoiceError(ctx, "leave room voice session", err)
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	api.PUT(rest.EndpointSetRoomVoiceState.Route, optionalAuth, func(ctx *gin.Context) {
		token := strings.TrimSpace(ctx.GetHeader(rest.HeaderRoomVoiceToken))
		if token == "" {
			ctx.JSON(http.StatusUnauthorized, gin.H{"error": "missing room voice session token"})
			return
		}
		var req rest.SetRoomVoiceStateRequest
		if !httputil.ReadJSONLimited(ctx, 4096, &req) {
			return
		}
		accountID, clientVersion := callerIdentity(ctx)
		rs, err := rooms.SetRoomVoiceStateWithContext(ctx.Request.Context(), clientIP(ctx), token, accountID, clientVersion, req)
		if err != nil {
			writeRoomVoiceError(ctx, "set room voice state", err)
			return
		}
		ctx.JSON(http.StatusOK, rs)
	})

	api.GET(rest.EndpointRoomVoiceEvents.Route, func(ctx *gin.Context) {
		roomKey := strings.TrimSpace(ctx.Query("room_key"))
		if roomKey == "" {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": "room_key is required"})
			return
		}
		token := strings.TrimSpace(ctx.GetHeader(rest.HeaderRoomVoiceToken))
		if token == "" {
			ctx.JSON(http.StatusUnauthorized, gin.H{"error": "missing room voice session token"})
			return
		}
		flusher, ok := ctx.Writer.(http.Flusher)
		if !ok {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "streaming unsupported"})
			return
		}
		sub, err := rooms.SubscribeRoomVoiceEvents(roomKey, token)
		if err != nil {
			writeRoomVoiceError(ctx, "subscribe room voice events", err)
			return
		}
		defer sub.Unsubscribe()

		ctx.Header("Content-Type", "text/event-stream; charset=utf-8")
		ctx.Header("Cache-Control", "no-cache, no-transform")
		ctx.Header("Connection", "keep-alive")
		ctx.Header("X-Accel-Buffering", "no")
		ctx.Status(http.StatusOK)

		rc := http.NewResponseController(ctx.Writer)
		if !writeSSEStateEvent(ctx.Writer, rc, flusher, sub.Initial) {
			return
		}

		keepalive := time.NewTicker(roomlegacy.RoomVoiceSSEKeepaliveInterval)
		defer keepalive.Stop()

		for {
			select {
			case <-ctx.Request.Context().Done():
				return
			case <-sub.Done:
				return
			case ev := <-sub.Events:
				if !writeSSEStateEvent(ctx.Writer, rc, flusher, ev) {
					return
				}
			case <-keepalive.C:
				if !sub.Touch() {
					return
				}
				if !writeSSEPing(ctx.Writer, rc, flusher) {
					return
				}
			}
		}
	})
}

func clientIP(ctx *gin.Context) string {
	return ctx.ClientIP()
}

func writeRoomVoiceError(ctx *gin.Context, action string, err error) {
	switch {
	case errors.Is(err, roomlegacy.ErrRoomVoiceInvalidKey):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid room_key"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceInvalidInput):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid room voice input"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceInvalidSession):
		ctx.JSON(http.StatusUnauthorized, gin.H{"error": "invalid room voice session"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceNotHost):
		ctx.JSON(http.StatusForbidden, gin.H{"error": "caller is not authorized room host"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceDuplicateClient):
		ctx.JSON(http.StatusConflict, gin.H{"error": "client_id already registered"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceRoomFull):
		ctx.JSON(http.StatusTooManyRequests, gin.H{"error": "room voice session limit reached"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceRateLimited):
		ctx.JSON(http.StatusTooManyRequests, gin.H{"error": "rate limited"})
	case errors.Is(err, roomlegacy.ErrRoomVoiceAuthRequired):
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
	case errors.Is(err, roomlegacy.ErrRoomVoiceFeatureNotEnabled):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeFeatureNotEnabled, "feature not enabled")
	case errors.Is(err, roomlegacy.ErrRoomVoiceVCCapacityReached):
		httputil.WriteError(ctx, http.StatusServiceUnavailable, rest.ErrorCodeVCCapacityReached, "active vc room capacity reached")
	case errors.Is(err, roomlegacy.ErrRoomVoiceCapacity):
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "room voice capacity reached"})
	default:
		slog.ErrorContext(ctx, "Failed to "+action, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to " + action})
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

func writeSSEStateEvent(w io.Writer, rc *http.ResponseController, flusher http.Flusher, ev rest.RoomVoiceEvent) bool {
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.Error("Failed to marshal room voice SSE event", "error", err)
		return false
	}
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(roomVoiceSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", payload); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}

func writeSSEPing(w io.Writer, rc *http.ResponseController, flusher http.Flusher) bool {
	if rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(roomVoiceSSEWriteTimeout))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
		return false
	}
	return flushSSE(rc, flusher)
}
