package main

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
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

	r.GET(rest.EndpointHealth.Route, func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	if deps.Auth != nil {
		admin := r.Group("/"+rest.APIVersionV2+"/admin", auth.RequireAuth(deps.Auth))
		if deps.Catalog != nil {
			catalog.RegisterAdminRoutes(admin, deps.Catalog, deps.Verifier, deps.Audit, deps.IPHashSalt)
		}
		if deps.Flags != nil {
			flags.RegisterAdminRoutes(admin, deps.Flags, deps.Audit, deps.IPHashSalt)
		}
		auth.RegisterAdminRoutes(admin, deps.Auth, deps.Audit, deps.IPHashSalt)
		if deps.Audit != nil {
			auditGroup := admin.Group("", auth.RequireScope("audit:read"))
			audit.RegisterAdminRoutes(auditGroup, deps.Audit)
		}
	}

	prefix := strings.TrimRight(strings.TrimSpace(cfg.PathPrefix), "/")
	if prefix != "" && prefix != "/" {
		return http.StripPrefix(prefix, r.Handler())
	}
	return r.Handler()
}
