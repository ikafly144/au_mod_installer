package httpapi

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

const principalContextKey = "auth.principal"

// PrincipalFromContext extracts the authenticated Principal stored by auth middleware.
func PrincipalFromContext(ctx *gin.Context) (*auth.Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	val, ok := ctx.Get(principalContextKey)
	if !ok {
		return nil, false
	}
	p, ok := val.(*auth.Principal)
	return p, ok && p != nil
}

func extractBearerToken(header string) (string, bool) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return "", false
	}
	scheme, token, ok := strings.Cut(trimmed, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

func writeAuthError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, auth.ErrAccountSuspended):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "account suspended")
	case errors.Is(err, auth.ErrTokenReuseDetected):
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeTokenReuseDetected, "refresh token reuse detected")
	case errors.Is(err, auth.ErrTokenExpired):
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "token expired")
	case errors.Is(err, auth.ErrInvalidToken):
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "invalid credentials")
	case errors.Is(err, auth.ErrInsufficientScope):
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "insufficient scope")
	case errors.Is(err, auth.ErrInvalidRotationID):
		httputil.WriteError(ctx, http.StatusBadRequest, "", "invalid rotation_id")
	case errors.Is(err, auth.ErrRateLimited):
		httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, "rate limited")
	case errors.Is(err, auth.ErrInvalidRequest):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	case errors.Is(err, auth.ErrDiscordNotConfigured):
		httputil.WriteError(ctx, http.StatusServiceUnavailable, rest.ErrorCodeDiscordNotConfigured, "discord integration not configured")
	case errors.Is(err, auth.ErrDiscordUserNonProvisional):
		httputil.WriteError(ctx, http.StatusConflict, rest.ErrorCodeDiscordUserNonProvisional, "discord user is already merged into a non-provisional account")
	case errors.Is(err, auth.ErrCredentialConflict):
		httputil.WriteError(ctx, http.StatusConflict, rest.ErrorCodeDiscordAlreadyLinked, "discord credential conflict")
	case errors.Is(err, auth.ErrDiscordUpstream):
		slog.ErrorContext(ctx.Request.Context(), "Discord upstream operation failed", "error", err)
		httputil.WriteError(ctx, http.StatusBadGateway, rest.ErrorCodeDiscordUpstreamError, "discord upstream error")
	default:
		slog.ErrorContext(ctx.Request.Context(), "Auth operation failed", "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", "internal authentication error")
	}
}

// OptionalAuth validates the Authorization Bearer token when present and attaches
// the resulting Principal to the context. Missing Authorization headers pass through.
func OptionalAuth(svc *auth.Service) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		rawHeader := strings.TrimSpace(ctx.GetHeader("Authorization"))
		if rawHeader == "" {
			ctx.Next()
			return
		}
		token, ok := extractBearerToken(rawHeader)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "invalid authorization header")
			ctx.Abort()
			return
		}
		principal, err := svc.AuthenticateBearer(ctx.Request.Context(), token)
		if err != nil {
			writeAuthError(ctx, err)
			ctx.Abort()
			return
		}
		ctx.Set(principalContextKey, principal)
		ctx.Next()
	}
}

func authenticateBearer(ctx *gin.Context, svc *auth.Service) (*auth.Principal, bool) {
	token, ok := extractBearerToken(ctx.GetHeader("Authorization"))
	if !ok {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "missing or invalid authorization header")
		ctx.Abort()
		return nil, false
	}
	principal, err := svc.AuthenticateBearer(ctx.Request.Context(), token)
	if err != nil {
		writeAuthError(ctx, err)
		ctx.Abort()
		return nil, false
	}
	ctx.Set(principalContextKey, principal)
	return principal, true
}

// RequireAuth requires a valid Bearer JWT or PAT token.
func RequireAuth(svc *auth.Service) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if _, ok := authenticateBearer(ctx, svc); !ok {
			return
		}
		ctx.Next()
	}
}

// RequireJWTAuth requires a valid user Bearer JWT and rejects API key (PAT) principals.
func RequireJWTAuth(svc *auth.Service) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		principal, ok := authenticateBearer(ctx, svc)
		if !ok {
			return
		}
		if principal.AuthType != auth.AuthTypeJWT {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "user session JWT required")
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}

// RequireScope requires that the authenticated Principal holds scope (or matching wildcard).
func RequireScope(scope string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		principal, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			ctx.Abort()
			return
		}
		if !principal.HasScope(scope) {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "insufficient scope")
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}
