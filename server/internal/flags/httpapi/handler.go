package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

// splitEntityTags splits an RFC 9110 If-None-Match header value on commas outside double quotes.
// Per RFC 9110 section 8.8.3, entity-tag etagc characters do not support backslash escaping.
func splitEntityTags(header string) []string {
	var tags []string
	var cur strings.Builder
	inQuotes := false
	for i := 0; i < len(header); i++ {
		ch := header[i]
		if inQuotes {
			cur.WriteByte(ch)
			if ch == '"' {
				inQuotes = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuotes = true
			cur.WriteByte(ch)
		case ',':
			tags = append(tags, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	tags = append(tags, cur.String())
	return tags
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range splitEntityTags(ifNoneMatch) {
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
func RegisterPublicRoutes(api *gin.RouterGroup, authSvc *auth.Service, flagsSvc *flags.Service) {
	api.GET(rest.EndpointGetFlags.Route, authhttp.RequireAuth(authSvc), func(ctx *gin.Context) {
		principal, ok := authhttp.PrincipalFromContext(ctx)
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
