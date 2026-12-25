package flags

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for part := range strings.SplitSeq(ifNoneMatch, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" {
			return true
		}
		if strings.TrimPrefix(candidate, "W/") == target {
			return true
		}
	}
	return false
}

// RegisterPublicRoutes mounts GET /flags on api (v2 only).
func RegisterPublicRoutes(api *gin.RouterGroup, authSvc *auth.Service, flagsSvc *Service) {
	api.GET(rest.EndpointGetFlags.Route, auth.RequireAuth(authSvc), func(ctx *gin.Context) {
		principal, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		acc, err := authSvc.GetAccount(ctx.Request.Context(), principal.AccountID)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrAccountSuspended):
				httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "account suspended")
			case errors.Is(err, auth.ErrAccountNotFound):
				httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "invalid credentials")
			default:
				slog.ErrorContext(ctx.Request.Context(), "Failed to load account for flag evaluation", "error", err)
				httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to evaluate flags")
			}
			return
		}

		clientVersion := strings.TrimSpace(ctx.GetHeader(rest.HeaderClientVersion))
		if clientVersion == "" {
			clientVersion = strings.TrimSpace(ctx.Query("client_version"))
		}

		resp, etag, err := flagsSvc.EvaluateAll(ctx.Request.Context(), acc, clientVersion)
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to evaluate feature flags", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to evaluate flags")
			return
		}

		ctx.Header("Cache-Control", "private, no-cache")
		if etag != "" {
			ctx.Header("ETag", etag)
			for _, candidate := range ctx.Request.Header.Values("If-None-Match") {
				if etagMatches(candidate, etag) {
					ctx.Status(http.StatusNotModified)
					return
				}
			}
		}
		ctx.JSON(http.StatusOK, resp)
	})
}
