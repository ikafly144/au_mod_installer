package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxAPIKeyAdminJSONBytes = 64 << 10 // 64 KiB

func toAdminAPIKey(k APIKey) rest.AdminAPIKey {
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

func recordAPIKeyAudit(ctx *gin.Context, store audit.Store, p *Principal, ipHashSalt, action, keyID string, diff map[string]any) {
	if store == nil {
		return
	}
	actorType := "system"
	var actorID *string
	if p != nil {
		actorType = p.AuthType
		id := p.AccountID
		actorID = &id
	}
	if err := store.Record(ctx.Request.Context(), audit.Entry{
		ActorAccountID: actorID,
		ActorType:      actorType,
		Action:         action,
		TargetType:     "api_key",
		TargetID:       keyID,
		Diff:           diff,
		IPHash:         httputil.HashIP(ctx.ClientIP(), ipHashSalt),
	}); err != nil {
		slog.WarnContext(ctx.Request.Context(), "Failed to record api key audit log", "action", action, "key_id", keyID, "error", err)
	}
}

// RegisterAdminRoutes mounts Admin Plane API key routes under admin (which must already require authentication).
func RegisterAdminRoutes(admin *gin.RouterGroup, svc *Service, auditStore audit.Store, ipHashSalt string) {
	admin.GET("/api-keys", RequireScope("apikeys:read"), func(ctx *gin.Context) {
		keys, err := svc.ListAPIKeys(ctx.Request.Context())
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to list api keys", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to list api keys")
			return
		}
		out := make([]rest.AdminAPIKey, len(keys))
		for i, k := range keys {
			out[i] = toAdminAPIKey(k)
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
		created, plainToken, err := svc.CreateAPIKey(ctx.Request.Context(), targetAccountID, req.Name, req.Scopes, req.ModIDScope, req.ExpiresAt)
		if err != nil {
			switch {
			case errors.Is(err, ErrInvalidAPIKey):
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
			case errors.Is(err, ErrAccountNotFound):
				httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "target account not found")
			case errors.Is(err, ErrAccountSuspended):
				httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "target account suspended")
			default:
				slog.ErrorContext(ctx.Request.Context(), "Failed to create api key", "error", err)
				httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to create api key")
			}
			return
		}
		// Never log or record the plaintext token in audit logs.
		recordAPIKeyAudit(ctx, auditStore, p, ipHashSalt, "api_key.create", created.ID, map[string]any{
			"account_id": created.AccountID,
			"name":       created.Name,
			"key_prefix": created.KeyPrefix,
			"scopes":     created.Scopes,
		})
		ctx.JSON(http.StatusCreated, rest.AdminCreateAPIKeyResponse{
			APIKey: toAdminAPIKey(*created),
			Token:  plainToken,
		})
	})

	admin.DELETE("/api-keys/:key_id", RequireScope("apikeys:write"), func(ctx *gin.Context) {
		p, _ := PrincipalFromContext(ctx)
		keyID := strings.TrimSpace(ctx.Param("key_id"))
		if err := svc.RevokeAPIKey(ctx.Request.Context(), keyID); err != nil {
			if errors.Is(err, ErrAPIKeyNotFound) {
				httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "api key not found")
				return
			}
			slog.ErrorContext(ctx.Request.Context(), "Failed to revoke api key", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to revoke api key")
			return
		}
		recordAPIKeyAudit(ctx, auditStore, p, ipHashSalt, "api_key.revoke", keyID, nil)
		ctx.Status(http.StatusNoContent)
	})
}
