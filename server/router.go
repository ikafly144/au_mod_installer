package main

import (
	"bytes"
	"embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	flagshttp "github.com/ikafly144/au_mod_installer/v2/server/internal/flags/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
)

const (
	maxShareGameAupackBytes = 10 << 20 // 10 MiB
	DefaultAPISchemasSpec   = "v1,v2"
)

type APISchemaTarget string

const (
	APISchemaTargetV1         APISchemaTarget = rest.APIVersionV1
	APISchemaTargetV2         APISchemaTarget = rest.APIVersionV2
	APISchemaTargetLatest     APISchemaTarget = "latest"
	APISchemaTargetDeprecated APISchemaTarget = "deprecated"
)

type APISchemaMount struct {
	MountPath string
	Target    APISchemaTarget
}

func (m APISchemaMount) ResolvedVersion() string {
	switch m.Target {
	case APISchemaTargetV1:
		return rest.APIVersionV1
	case APISchemaTargetV2:
		return rest.APIVersionV2
	case APISchemaTargetLatest:
		return rest.APIVersionLatest
	default:
		return ""
	}
}

type RouterConfig struct {
	PathPrefix     string
	Mounts         []APISchemaMount
	TrustedProxies []string
}

func isValidMountSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, "health") {
		return false
	}
	for _, r := range seg {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func isValidSchemaTarget(target APISchemaTarget) bool {
	switch target {
	case APISchemaTargetV1, APISchemaTargetV2, APISchemaTargetLatest, APISchemaTargetDeprecated:
		return true
	default:
		return false
	}
}

func ParseAPISchemas(spec string) ([]APISchemaMount, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, fmt.Errorf("API_SCHEMAS must specify at least one schema mount")
	}
	parts := strings.Split(spec, ",")
	mounts := make([]APISchemaMount, 0, len(parts))
	seen := make(map[string]bool, len(parts))

	for _, raw := range parts {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return nil, fmt.Errorf("invalid API_SCHEMAS entry: empty item in %q", spec)
		}
		var mountPath string
		var target APISchemaTarget
		if !strings.Contains(entry, ":") {
			name := strings.ToLower(strings.Trim(entry, "/"))
			switch name {
			case rest.APIVersionV1:
				mountPath = rest.APIVersionV1
				target = APISchemaTargetV1
			case rest.APIVersionV2:
				mountPath = rest.APIVersionV2
				target = APISchemaTargetV2
			case "latest":
				mountPath = "latest"
				target = APISchemaTargetLatest
			default:
				return nil, fmt.Errorf("invalid API_SCHEMAS entry %q: unknown schema (use <mount>:<target> for aliases)", entry)
			}
		} else {
			rawMount, rawTarget, _ := strings.Cut(entry, ":")
			if strings.Contains(rawTarget, ":") {
				return nil, fmt.Errorf("invalid API_SCHEMAS entry %q: expected <mount>:<target>", entry)
			}
			mountPath = strings.Trim(strings.TrimSpace(rawMount), "/")
			if !isValidMountSegment(mountPath) {
				return nil, fmt.Errorf("invalid API_SCHEMAS mount path %q", rawMount)
			}
			target = APISchemaTarget(strings.ToLower(strings.TrimSpace(rawTarget)))
			if !isValidSchemaTarget(target) {
				return nil, fmt.Errorf("invalid API_SCHEMAS target %q for mount %q", rawTarget, mountPath)
			}
		}
		lowerMount := strings.ToLower(mountPath)
		if seen[lowerMount] {
			return nil, fmt.Errorf("duplicate API_SCHEMAS mount path %q", mountPath)
		}
		seen[lowerMount] = true
		mounts = append(mounts, APISchemaMount{
			MountPath: mountPath,
			Target:    target,
		})
	}
	if len(mounts) == 0 {
		return nil, fmt.Errorf("API_SCHEMAS must specify at least one schema mount")
	}
	return mounts, nil
}

func (cfg RouterConfig) Validate() error {
	if err := validatePathPrefix(cfg.PathPrefix); err != nil {
		return err
	}
	if len(cfg.Mounts) == 0 {
		return fmt.Errorf("at least one API schema mount is required")
	}
	seen := make(map[string]bool, len(cfg.Mounts))
	for _, m := range cfg.Mounts {
		if !isValidMountSegment(m.MountPath) {
			return fmt.Errorf("invalid API schema mount path %q", m.MountPath)
		}
		if !isValidSchemaTarget(m.Target) {
			return fmt.Errorf("invalid API schema target %q for mount %q", m.Target, m.MountPath)
		}
		lower := strings.ToLower(m.MountPath)
		if seen[lower] {
			return fmt.Errorf("duplicate API schema mount path %q", m.MountPath)
		}
		seen[lower] = true
	}
	return nil
}

type RouterDeps struct {
	Catalog     *catalog.Service
	Rooms       *roomlegacy.Service
	VersionInfo catalog.VersionInfoProvider
	Auth        *auth.Service
	Flags       *flags.Service
}

func normalizePathPrefix(raw string) string {
	cleaned := path.Clean("/" + strings.TrimSpace(raw))
	if cleaned == "/" || cleaned == "." {
		return ""
	}
	return cleaned
}

func validatePathPrefix(raw string) error {
	prefix := normalizePathPrefix(raw)
	if strings.ContainsAny(prefix, ":*") {
		return fmt.Errorf("invalid path prefix %q: ':' and '*' are not allowed", raw)
	}
	return nil
}

func parseTrustedProxyPrefixes(raw []string) []netip.Prefix {
	if len(raw) == 0 {
		return nil
	}
	prefixes := make([]netip.Prefix, 0, len(raw))
	for _, entry := range raw {
		s := strings.TrimSpace(entry)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			prefixes = append(prefixes, p)
			continue
		}
		if addr, err := netip.ParseAddr(s); err == nil {
			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return prefixes
}

func isTrustedRemoteAddr(remoteAddr string, trusted []netip.Prefix) bool {
	if len(trusted) == 0 {
		return false
	}
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// stripUntrustedForwardedPrefix removes X-Forwarded-Prefix before Gin's
// RedirectTrailingSlash runs so untrusted clients cannot inject a redirect prefix.
func stripUntrustedForwardedPrefix(next http.Handler, trustedProxies []string) http.Handler {
	trusted := parseTrustedProxyPrefixes(trustedProxies)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Forwarded-Prefix") != "" && !isTrustedRemoteAddr(req.RemoteAddr, trusted) {
			r2 := req.Clone(req.Context())
			r2.Header.Del("X-Forwarded-Prefix")
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(w, req)
	})
}

func newRouter(deps RouterDeps, cfg RouterConfig) (http.Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	prefix := normalizePathPrefix(cfg.PathPrefix)
	r := gin.Default()
	var proxyList []string
	if len(cfg.TrustedProxies) > 0 {
		proxyList = cfg.TrustedProxies
	}
	if err := r.SetTrustedProxies(proxyList); err != nil {
		slog.Warn("Failed to configure trusted proxies", "error", err)
	}
	if len(proxyList) == 0 {
		var warnedForwardedHeader atomic.Bool
		r.Use(func(ctx *gin.Context) {
			if !warnedForwardedHeader.Load() &&
				(ctx.GetHeader("X-Forwarded-For") != "" ||
					ctx.GetHeader("X-Real-IP") != "" ||
					ctx.GetHeader("CF-Connecting-IP") != "") {
				if warnedForwardedHeader.CompareAndSwap(false, true) {
					slog.Warn("Ignoring forwarded IP headers because TRUSTED_PROXIES is not configured; set TRUSTED_PROXIES if running behind a reverse proxy")
				}
			}
			ctx.Next()
		})
	}

	versionInfoHandler := func(ctx *gin.Context) {
		if deps.VersionInfo == nil {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "version info not available"})
			return
		}
		info, err := deps.VersionInfo.GetVersionInfo(ctx.Request.Context())
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to get version info", "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get version info"})
			return
		}
		ctx.JSON(http.StatusOK, info)
	}

	deprecatedMounts := make(map[string]APISchemaMount)
	for _, m := range cfg.Mounts {
		if m.Target == APISchemaTargetDeprecated {
			deprecatedMounts[m.MountPath] = m
		}
	}
	if len(deprecatedMounts) > 0 {
		r.Use(func(ctx *gin.Context) {
			reqPath := ctx.Request.URL.Path
			if prefix != "" {
				if reqPath != prefix && !strings.HasPrefix(reqPath, prefix+"/") {
					ctx.Next()
					return
				}
				reqPath = strings.TrimPrefix(reqPath, prefix)
			}
			trimmed := strings.TrimPrefix(reqPath, "/")
			seg, restPath, hasSlash := strings.Cut(trimmed, "/")
			dep, ok := deprecatedMounts[seg]
			if !ok {
				ctx.Next()
				return
			}
			subPath := ""
			if hasSlash {
				subPath = "/" + restPath
			}
			// Keep GET /<deprecated>/version_info alive so legacy launchers and updater.exe can auto-update.
			if ctx.Request.Method == http.MethodGet && subPath == rest.EndpointGetVersionInfo.Route {
				versionInfoHandler(ctx)
				ctx.Abort()
				return
			}
			ctx.Header(rest.HeaderDeprecation, "true")
			ctx.Header(rest.HeaderAPILatestVersion, rest.APIVersionLatest)
			if ctx.Request.Method == http.MethodGet && subPath == rest.EndpointJoinGame.Route && ctx.Query("download") == "" {
				ctx.Header("Content-Type", "text/html; charset=utf-8")
				ctx.String(http.StatusGone, joinGameHTML("このバージョンのAPIはサポートが終了しました。最新版のランチャーへアップデートしてください。", "", false))
				ctx.Abort()
				return
			}
			ctx.JSON(http.StatusGone, rest.APIErrorResponse{
				Error:             fmt.Sprintf("API version %s is no longer supported; please update the launcher", dep.MountPath),
				Code:              rest.ErrorCodeAPIVersionDeprecated,
				DeprecatedVersion: dep.MountPath,
				LatestVersion:     rest.APIVersionLatest,
			})
			ctx.Abort()
		})
	}

	base := r.Group(prefix)
	// Version-independent instance health check under PATH_PREFIX (e.g. /api/health).
	base.GET(rest.EndpointHealth.Route, func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	trustProxyHeaders := len(proxyList) > 0
	for _, m := range cfg.Mounts {
		if m.Target == APISchemaTargetDeprecated {
			continue
		}
		mountSchemaRoutes(base, deps, versionInfoHandler, prefix, m, trustProxyHeaders)
	}

	return stripUntrustedForwardedPrefix(r.Handler(), proxyList), nil
}

func newInternalRouter(readyCheck func(ctx *gin.Context) error) http.Handler {
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/internal/health", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/internal/ready", func(ctx *gin.Context) {
		if readyCheck != nil {
			if err := readyCheck(ctx); err != nil {
				slog.ErrorContext(ctx.Request.Context(), "Readiness check failed", "error", err)
				ctx.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
				return
			}
		}
		ctx.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	return r.Handler()
}

func mountSchemaRoutes(r gin.IRouter, deps RouterDeps, versionInfoHandler gin.HandlerFunc, pathPrefix string, mount APISchemaMount, trustProxyHeaders bool) {
	mountBasePath := "/" + mount.MountPath
	resolvedVer := mount.ResolvedVersion()
	pool := roomlegacy.RoomPoolV1
	if resolvedVer == rest.APIVersionV2 {
		pool = roomlegacy.RoomPoolV2
	}

	api := r.Group(mountBasePath)
	api.GET(rest.EndpointGetModList.Route, func(ctx *gin.Context) {
		after := ctx.Query("after")
		limitStr := ctx.Query("limit")
		limit := 0
		if limitStr != "" {
			var err error
			limit, err = strconv.Atoi(limitStr)
			if err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "Invalid limit parameter"})
				return
			}
		}

		modIDs, nextID, err := deps.Catalog.GetModIds(after, limit)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod IDs", "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod IDs"})
			return
		}

		ctx.JSON(http.StatusOK, restmodel.ModListResult{
			IDs:    modIDs,
			NextID: nextID,
		})
	})
	api.GET(rest.EndpointGetModDetail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")

		details, err := deps.Catalog.GetModDetails(modID)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod details", "mod_id", modID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod details"})
			return
		}

		ctx.JSON(http.StatusOK, details)
	})
	api.GET(rest.EndpointGetModVersionList.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")

		versionIDs, err := deps.Catalog.GetModVersionIds(modID)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod version IDs", "mod_id", modID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod version IDs"})
			return
		}

		ctx.JSON(http.StatusOK, restmodel.ModVersionListResult{
			IDs: versionIDs,
		})
	})
	api.GET(rest.EndpointGetModVersionDetail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")

		details, err := deps.Catalog.GetModVersionDetails(modID, versionID)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod version details", "mod_id", modID, "version_id", versionID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod version details"})
			return
		}

		ctx.JSON(http.StatusOK, details)
	})
	api.GET(rest.EndpointGetModThumbnail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")

		modDetails, err := deps.Catalog.GetModDetails(modID)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod details", "mod_id", modID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod details"})
			return
		}

		thumbnailURI := modDetails.ThumbnailURI

		if thumbnailURI == nil {
			ctx.JSON(http.StatusNotFound, gin.H{"error": "Thumbnail not found"})
			return
		}

		ctx.Redirect(http.StatusFound, *thumbnailURI)
	})
	api.GET(rest.EndpointHealth.Route, func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	api.GET(rest.EndpointGetVersionInfo.Route, versionInfoHandler)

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
		rs, err := deps.Rooms.CreateSharedGame(pool, ip, req)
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
		if err := deps.Rooms.DeleteSharedGame(pool, sessionID, hostKey); err != nil {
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
		rs, err := deps.Rooms.UpdateSharedGameExpiration(pool, sessionID, hostKey)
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
			data, err := deps.Rooms.GetJoinGameDownload(pool, sessionID)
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
		_, err := deps.Rooms.GetJoinGameMeta(pool, sessionID)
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

	if resolvedVer == rest.APIVersionV2 {
		if deps.Auth != nil {
			authhttp.RegisterPublicRoutes(api, deps.Auth)
			if deps.Flags != nil {
				flagshttp.RegisterPublicRoutes(api, deps.Auth, deps.Flags)
			}
		}
		mountRoomVoiceRoutes(api, deps.Rooms, deps.Auth)
	}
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

		if !writeSSEStateEvent(ctx.Writer, flusher, sub.Initial) {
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
				if !writeSSEStateEvent(ctx.Writer, flusher, ev) {
					return
				}
			case <-keepalive.C:
				if !sub.Touch() {
					return
				}
				if _, err := io.WriteString(ctx.Writer, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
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

func writeSSEStateEvent(w io.Writer, flusher http.Flusher, ev rest.RoomVoiceEvent) bool {
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.Error("Failed to marshal room voice SSE event", "error", err)
		return false
	}
	if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", payload); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func combinePath(parts ...string) string {
	buf := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "/" {
			continue
		}
		buf = append(buf, strings.Trim(p, "/"))
	}
	if len(buf) == 0 {
		return "/"
	}
	return "/" + strings.Join(buf, "/")
}

func absoluteURL(ctx *gin.Context, path string, trustProxyHeaders bool) string {
	scheme := "http"
	if trustProxyHeaders {
		if proto := strings.ToLower(strings.TrimSpace(ctx.GetHeader("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
			scheme = proto
		} else if ctx.Request.TLS != nil {
			scheme = "https"
		}
	} else if ctx.Request.TLS != nil {
		scheme = "https"
	}
	host := ctx.Request.Host
	return fmt.Sprintf("%s://%s%s", scheme, host, path)
}

func buildJoinGameDeepLink(schemaVersion, serverBase, sessionID, errorType string) string {
	if schemaVersion == "" {
		schemaVersion = rest.APIVersionLatest
	}
	values := make(url.Values)
	values.Set("server", serverBase)
	if errorType != "" {
		values.Set("error_type", errorType)
	}
	return "mod-of-us://join_game/" + schemaVersion + "/" + url.PathEscape(sessionID) + "?" + values.Encode()
}

//go:embed templates/join_game.tmpl
var joinGameTemplateFS embed.FS

var joinGameTemplate = template.Must(template.ParseFS(joinGameTemplateFS, "templates/join_game.tmpl"))

const launcherReleaseURL = "https://github.com/ikafly144/au_mod_installer/releases/latest"

type joinGameData struct {
	Status     string
	Message    string
	DeepLink   template.URL
	ReleaseURL template.URL
}

func joinGameHTML(message, deepLink string, success bool) string {
	status := "参加リンクを開いています..."
	if !success {
		status = "参加リンクを開けませんでした。"
	}
	data := joinGameData{
		Status:     status,
		Message:    message,
		DeepLink:   template.URL(deepLink),
		ReleaseURL: template.URL(launcherReleaseURL),
	}
	var buf bytes.Buffer
	if err := joinGameTemplate.Execute(&buf, data); err != nil {
		slog.Error("failed to execute join game template", "error", err)
		return ""
	}
	return buf.String()
}
