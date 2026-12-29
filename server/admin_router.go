package main

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	audithttp "github.com/ikafly144/au_mod_installer/v2/server/internal/audit/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	cataloghttp "github.com/ikafly144/au_mod_installer/v2/server/internal/catalog/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	flagshttp "github.com/ikafly144/au_mod_installer/v2/server/internal/flags/httpapi"
)

// AdminRouterDeps holds dependencies for the isolated Admin Plane HTTP router.
type AdminRouterDeps struct {
	Auth       *auth.Service
	Catalog    *catalog.Service
	Verifier   catalog.FileVerifier
	Flags      *flags.Service
	Audit      audit.Store
	IPHashSalt string
}

// AdminRouterConfig configures path prefix and proxy trust for the Admin Plane router.
type AdminRouterConfig struct {
	PathPrefix     string
	TrustedProxies []string
}

func newAdminRouter(deps AdminRouterDeps, cfg AdminRouterConfig) http.Handler {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	var proxyList []string
	if len(cfg.TrustedProxies) > 0 {
		proxyList = cfg.TrustedProxies
	}
	if err := r.SetTrustedProxies(proxyList); err != nil {
		slog.Warn("Failed to configure trusted proxies on admin router", "error", err)
	}

	if err := validatePathPrefix(cfg.PathPrefix); err != nil {
		panic(err)
	}
	prefix := normalizePathPrefix(cfg.PathPrefix)
	base := r.Group(prefix)
	base.GET(rest.EndpointHealth.Route, func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	if deps.Auth != nil {
		admin := base.Group("/"+rest.APIVersionV2+"/admin", authhttp.RequireAuth(deps.Auth))
		if deps.Catalog != nil {
			cataloghttp.RegisterAdminRoutes(admin, deps.Catalog, deps.Verifier, deps.Audit, deps.IPHashSalt)
		}
		if deps.Flags != nil {
			flagshttp.RegisterAdminRoutes(admin, deps.Flags, deps.Audit, deps.IPHashSalt)
		}
		authhttp.RegisterAdminRoutes(admin, deps.Auth, deps.Audit, deps.IPHashSalt)
		if deps.Audit != nil {
			auditGroup := admin.Group("", authhttp.RequireScope("audit:read"))
			audithttp.RegisterAdminRoutes(auditGroup, deps.Audit)
		}
	}

	return stripUntrustedForwardedPrefix(r.Handler(), proxyList)
}
