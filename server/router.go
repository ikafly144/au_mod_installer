package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	cataloghttp "github.com/ikafly144/au_mod_installer/v2/server/internal/catalog/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	flagshttp "github.com/ikafly144/au_mod_installer/v2/server/internal/flags/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/friends"
	friendshttp "github.com/ikafly144/au_mod_installer/v2/server/internal/friends/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/rooms"
	roomshttp "github.com/ikafly144/au_mod_installer/v2/server/internal/rooms/httpapi"
)

type RouterDeps struct {
	Catalog     *catalog.Service
	Verifier    catalog.FileVerifier
	OIDC        auth.OIDCVerifier
	Limiter     *ratelimit.Limiter
	IPHashSalt  string
	Rooms       *roomlegacy.Service
	RoomsV3     *rooms.Service
	Friends     *friends.Service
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

	api := r.Group(mountBasePath)
	mountCatalogRoutes(api, deps.Catalog)
	api.GET(rest.EndpointHealth.Route, func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	api.GET(rest.EndpointGetVersionInfo.Route, versionInfoHandler)

	switch resolvedVer {
	case rest.APIVersionV1:
		mountLegacyShareGameRoutes(api, deps.Rooms, roomlegacy.RoomPoolV1, resolvedVer, pathPrefix, mountBasePath, trustProxyHeaders)
	case rest.APIVersionV2:
		mountLegacyShareGameRoutes(api, deps.Rooms, roomlegacy.RoomPoolV2, resolvedVer, pathPrefix, mountBasePath, trustProxyHeaders)
		if deps.Auth != nil {
			authhttp.RegisterPublicRoutes(api, deps.Auth)
			if deps.Flags != nil {
				flagshttp.RegisterPublicRoutes(api, deps.Auth, deps.Flags)
			}
		}
		if deps.Catalog != nil {
			cataloghttp.RegisterPublisherRoutes(api, cataloghttp.PublisherRouteDeps{
				Catalog:    deps.Catalog,
				Verifier:   deps.Verifier,
				OIDC:       deps.OIDC,
				Limiter:    deps.Limiter,
				IPHashSalt: deps.IPHashSalt,
			})
		}
		mountRoomVoiceRoutes(api, deps.Rooms, deps.Auth)
	case rest.APIVersionV3:
		if deps.Catalog != nil {
			cataloghttp.RegisterPublisherRoutes(api, cataloghttp.PublisherRouteDeps{
				Catalog:    deps.Catalog,
				Verifier:   deps.Verifier,
				OIDC:       deps.OIDC,
				Limiter:    deps.Limiter,
				IPHashSalt: deps.IPHashSalt,
			})
		}
		if deps.Auth != nil {
			authhttp.RegisterPublicRoutes(api, deps.Auth)
			authhttp.RegisterDiscordV3Routes(api, deps.Auth)
			if deps.Flags != nil {
				flagshttp.RegisterPublicRoutes(api, deps.Auth, deps.Flags)
			}
			if deps.RoomsV3 != nil {
				roomshttp.RegisterV3Routes(api, deps.Auth, deps.RoomsV3, roomshttp.RouteOptions{
					BuildURL: func(ctx *gin.Context, routePath string) string {
						return absoluteURL(ctx, combinePath(pathPrefix, mountBasePath, routePath), trustProxyHeaders)
					},
					JoinHTML: joinGameHTML,
					BuildDeepLink: func(ctx *gin.Context, roomID, errorType string) string {
						serverBase := absoluteURL(ctx, combinePath(pathPrefix, mountBasePath, ""), trustProxyHeaders)
						return buildJoinGameDeepLink(rest.APIVersionV3, serverBase, roomID, errorType)
					},
				})
			}
			if deps.Friends != nil {
				friendshttp.RegisterV3Routes(api, deps.Auth, deps.Friends, friendshttp.RouteOptions{
					BuildRoomJoinURL: func(ctx *gin.Context, roomID string) string {
						return absoluteURL(ctx, combinePath(pathPrefix, mountBasePath, "/rooms/"+url.PathEscape(roomID)+"/join"), trustProxyHeaders)
					},
				})
			}
		}
	}
}
