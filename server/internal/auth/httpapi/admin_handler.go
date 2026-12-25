package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxAPIKeyAdminJSONBytes = 64 << 10 // 64 KiB

func toAdminAPIKey(k auth.APIKey) rest.AdminAPIKey {
	return rest.AdminAPIKey{
		ID:         k.ID,
		AccountID:  k.AccountID,
		Name:       k.Name,
		KeyPrefix:  k.KeyPrefix,
		Scopes:     k.Scopes,
		ModIDScope: k.ModIDScope,
		ExpiresAt:  k.ExpiresAt,
		LastUsedAt: k.LastUsedAt,
		CreatedAt:  k.CreatedAt,
		RevokedAt:  k.RevokedAt,
	}
}

func newAPIKeyAuditEntry(ctx *gin.Context, p *auth.Principal, ipHashSalt, action, keyID string) *audit.Entry {
	actorType := "system"
	var actorID *string
	if p != nil {
		actorType = p.AuthType
		id := p.AccountID
		actorID = &id
	}
	return &audit.Entry{
		ActorAccountID: actorID,
		ActorType:      actorType,
		Action:         action,
		TargetType:     "api_key",
		TargetID:       keyID,
		IPHash:         httputil.HashIP(ctx.ClientIP(), ipHashSalt),
	}
}

func canManageAPIKey(p *auth.Principal, k auth.APIKey) bool {
	if p == nil {
		return false
	}
	if p.HasScope("admin:*") {
		return true
	}
	if k.AccountID != p.AccountID {
		return false
	}
	if p.ModIDScope != nil && *p.ModIDScope != "" {
		return k.ModIDScope != nil && strings.TrimSpace(*k.ModIDScope) == *p.ModIDScope
	}
	return true
}

// RegisterAdminRoutes mounts Admin Plane API key routes under admin (which must already require authentication).
func RegisterAdminRoutes(admin *gin.RouterGroup, svc *auth.Service, auditStore audit.Store, ipHashSalt string) {
	admin.GET("/api-keys", RequireScope("apikeys:read"), func(ctx *gin.Context) {
		p, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		keys, err := svc.ListAPIKeys(ctx.Request.Context())
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to list api keys", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to list api keys")
			return
		}
		out := make([]rest.AdminAPIKey, 0, len(keys))
		for _, k := range keys {
			if canManageAPIKey(p, k) {
				out = append(out, toAdminAPIKey(k))
			}
		}
		ctx.JSON(http.StatusOK, rest.AdminAPIKeysListResponse{APIKeys: out})
	})

	admin.POST("/api-keys", RequireScope("apikeys:write"), func(ctx *gin.Context) {
		p, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		var req rest.AdminCreateAPIKeyRequest
		if !httputil.ReadJSONLimited(ctx, maxAPIKeyAdminJSONBytes, &req) {
			return
		}
		// Prevent privilege escalation: callers cannot mint keys with scopes they do not possess.
		for _, sc := range req.Scopes {
			trimmed := strings.TrimSpace(sc)
			if trimmed != "" && !p.HasScope(trimmed) {
				httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "cannot grant scope not held by caller")
				return
			}
		}
		targetAccountID := strings.TrimSpace(req.AccountID)
		if targetAccountID == "" {
			targetAccountID = p.AccountID
		}
		if targetAccountID != p.AccountID && !p.HasScope("admin:*") {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "cannot create api keys for another account")
			return
		}
		// Prevent mod-scope escalation: a mod-scoped caller can only mint keys restricted to the same mod.
		if p.ModIDScope != nil && *p.ModIDScope != "" {
			if req.ModIDScope == nil || strings.TrimSpace(*req.ModIDScope) != *p.ModIDScope {
				httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "cannot mint api key outside caller mod_id_scope")
				return
			}
		}
		auditEntry := newAPIKeyAuditEntry(ctx, p, ipHashSalt, "api_key.create", "")
		created, plainToken, err := svc.CreateAPIKeyWithAudit(ctx.Request.Context(), targetAccountID, req.Name, req.Scopes, req.ModIDScope, req.ExpiresAt, auditEntry)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrInvalidAPIKey):
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
			case errors.Is(err, auth.ErrAccountNotFound):
				httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "target account not found")
			case errors.Is(err, auth.ErrAccountSuspended):
				httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "target account suspended")
			default:
				slog.ErrorContext(ctx.Request.Context(), "Failed to create api key", "error", err)
				httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to create api key")
			}
			return
		}
		ctx.JSON(http.StatusCreated, rest.AdminCreateAPIKeyResponse{
			APIKey: toAdminAPIKey(*created),
			Token:  plainToken,
		})
	})

	admin.DELETE("/api-keys/:key_id", RequireScope("apikeys:write"), func(ctx *gin.Context) {
		p, ok := PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		keyID := strings.TrimSpace(ctx.Param("key_id"))
		if _, err := uuid.Parse(keyID); err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "key_id must be a valid UUID")
			return
		}
		keys, err := svc.ListAPIKeys(ctx.Request.Context())
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to load api keys", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to revoke api key")
			return
		}
		var target *auth.APIKey
		for i := range keys {
			if keys[i].ID == keyID {
				target = &keys[i]
				break
			}
		}
		if target == nil {
			httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "api key not found")
			return
		}
		if !canManageAPIKey(p, *target) {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "cannot revoke api key owned by another account or outside mod_id_scope")
			return
		}
		auditEntry := newAPIKeyAuditEntry(ctx, p, ipHashSalt, "api_key.revoke", keyID)
		if err := svc.RevokeAPIKeyWithAudit(ctx.Request.Context(), keyID, auditEntry); err != nil {
			if errors.Is(err, auth.ErrAPIKeyNotFound) {
				httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "api key not found")
				return
			}
			slog.ErrorContext(ctx.Request.Context(), "Failed to revoke api key", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to revoke api key")
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
