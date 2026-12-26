package httpapi

import (
	"encoding/json/v2"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxAuthBodyBytes int64 = 4096

// RegisterPublicRoutes mounts /auth/anonymous, /auth/refresh, and /auth/me onto api (v2 only).
func RegisterPublicRoutes(api *gin.RouterGroup, svc *auth.Service) {
	api.POST(rest.EndpointAuthAnonymous.Route, func(ctx *gin.Context) {
		var req rest.AuthAnonymousRequest
		if ctx.Request.Body != nil {
			bodyBytes, err := io.ReadAll(io.LimitReader(ctx.Request.Body, maxAuthBodyBytes+1))
			if err != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, "", "failed to read request body")
				return
			}
			if int64(len(bodyBytes)) > maxAuthBodyBytes {
				httputil.WriteError(ctx, http.StatusBadRequest, "", "request body too large")
				return
			}
			if len(bodyBytes) > 0 {
				if err := json.Unmarshal(bodyBytes, &req); err != nil {
					httputil.WriteError(ctx, http.StatusBadRequest, "", "invalid json body")
					return
				}
			}
		}

		res, err := svc.CreateAnonymous(ctx.Request.Context(), req.ClientVersion, ctx.ClientIP())
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointAuthRefresh.Route, func(ctx *gin.Context) {
		var req rest.AuthRefreshRequest
		if !httputil.ReadJSONLimited(ctx, maxAuthBodyBytes, &req) {
			return
		}
		if req.RefreshToken == "" {
			httputil.WriteError(ctx, http.StatusBadRequest, "", "refresh_token is required")
			return
		}

		res, err := svc.Refresh(ctx.Request.Context(), req.RefreshToken, req.RotationID, req.ClientVersion, ctx.ClientIP())
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.GET(rest.EndpointAuthMe.Route, RequireAuth(svc), func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		res, err := svc.GetMe(ctx.Request.Context(), principal.AccountID)
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})
}

// RegisterDiscordV3Routes mounts the v3 Bot-mediated Discord auth endpoints onto api.
// Only user session JWTs are permitted so API keys (PATs) cannot mint provisional tokens
// or link/refresh/revoke Discord credentials on behalf of the key owner.
func RegisterDiscordV3Routes(api *gin.RouterGroup, svc *auth.Service) {
	requireAuth := RequireJWTAuth(svc)

	api.POST(rest.EndpointAuthDiscordProvisionalToken.Route, requireAuth, func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		res, err := svc.IssueDiscordProvisionalToken(ctx.Request.Context(), principal.AccountID, ctx.ClientIP())
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointAuthDiscordToken.Route, requireAuth, func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		var req rest.AuthDiscordTokenRequest
		if !httputil.ReadJSONLimited(ctx, maxAuthBodyBytes, &req) {
			return
		}
		res, err := svc.ExchangeDiscordCode(ctx.Request.Context(), principal.AccountID, req, ctx.ClientIP())
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointAuthDiscordRefresh.Route, requireAuth, func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		var req rest.AuthDiscordRefreshRequest
		if !httputil.ReadJSONLimited(ctx, maxAuthBodyBytes, &req) {
			return
		}
		res, err := svc.RefreshDiscordToken(ctx.Request.Context(), principal.AccountID, req.RefreshToken, ctx.ClientIP())
		if err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.JSON(http.StatusOK, res)
	})

	api.POST(rest.EndpointAuthDiscordRevoke.Route, requireAuth, func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		var req rest.AuthDiscordRevokeRequest
		if !httputil.ReadJSONLimited(ctx, maxAuthBodyBytes, &req) {
			return
		}
		if err := svc.RevokeDiscordToken(ctx.Request.Context(), principal.AccountID, req.Token, ctx.ClientIP()); err != nil {
			writeAuthError(ctx, err)
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
