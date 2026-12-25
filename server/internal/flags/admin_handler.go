package flags

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxFlagAdminJSONBytes = 1 << 20 // 1 MiB

func toAdminFlag(f FeatureFlag) rest.AdminFeatureFlag {
	variants := make(map[string]rest.AdminFlagVariant, len(f.Variants))
	for k, v := range f.Variants {
		variants[k] = rest.AdminFlagVariant{Enabled: v.Enabled, Payload: v.Payload}
	}
	rules := make([]rest.AdminFlagRule, len(f.Rules))
	for i, r := range f.Rules {
		rules[i] = rest.AdminFlagRule{
			RolloutBPS:       r.RolloutBPS,
			Variant:          r.Variant,
			VariantWeights:   r.VariantWeights,
			MinClientVersion: r.MinClientVersion,
			Payload:          r.Payload,
		}
	}
	return rest.AdminFeatureFlag{
		Key:            f.Key,
		Enabled:        f.Enabled,
		Salt:           f.Salt,
		DefaultVariant: f.DefaultVariant,
		Variants:       variants,
		Rules:          rules,
		UpdatedAt:      f.UpdatedAt,
	}
}

func toAdminOverride(ov Override) rest.AdminFlagOverride {
	return rest.AdminFlagOverride{
		ID:         ov.ID,
		FlagKey:    ov.FlagKey,
		TargetType: ov.TargetType,
		TargetID:   ov.TargetID,
		Variant:    ov.Variant,
		ExpiresAt:  ov.ExpiresAt,
		Reason:     ov.Reason,
		CreatedAt:  ov.CreatedAt,
	}
}

func recordFlagAudit(ctx *gin.Context, store audit.Store, p *auth.Principal, ipHashSalt, action, targetType, targetID string, diff map[string]any) {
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
		TargetType:     targetType,
		TargetID:       targetID,
		Diff:           diff,
		IPHash:         httputil.HashIP(ctx.ClientIP(), ipHashSalt),
	}); err != nil {
		slog.WarnContext(ctx.Request.Context(), "Failed to record flag audit log", "action", action, "target_id", targetID, "error", err)
	}
}

func writeFlagError(ctx *gin.Context, err error, fallbackMsg string) {
	switch {
	case errors.Is(err, ErrFlagNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "feature flag not found")
	case errors.Is(err, ErrOverrideNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "feature flag override not found")
	case errors.Is(err, ErrInvalidFlag):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	default:
		slog.ErrorContext(ctx.Request.Context(), fallbackMsg, "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", fallbackMsg)
	}
}

// RegisterAdminRoutes mounts Admin Plane feature flag routes under admin (which must already require authentication).
func RegisterAdminRoutes(admin *gin.RouterGroup, svc *Service, auditStore audit.Store, ipHashSalt string) {
	admin.GET("/flags", auth.RequireScope("flags:read"), func(ctx *gin.Context) {
		list, err := svc.ListFlags(ctx.Request.Context())
		if err != nil {
			writeFlagError(ctx, err, "failed to list flags")
			return
		}
		out := make([]rest.AdminFeatureFlag, len(list))
		for i, f := range list {
			out[i] = toAdminFlag(f)
		}
		ctx.JSON(http.StatusOK, rest.AdminFlagsListResponse{Flags: out})
	})

	admin.GET("/flags/:key", auth.RequireScope("flags:read"), func(ctx *gin.Context) {
		f, err := svc.GetFlag(ctx.Request.Context(), ctx.Param("key"))
		if err != nil {
			writeFlagError(ctx, err, "failed to get flag")
			return
		}
		ctx.JSON(http.StatusOK, toAdminFlag(*f))
	})

	admin.PUT("/flags/:key", auth.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := auth.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		var req rest.AdminUpsertFlagRequest
		if !httputil.ReadJSONLimited(ctx, maxFlagAdminJSONBytes, &req) {
			return
		}
		variants := make(map[string]VariantDefinition, len(req.Variants))
		for k, v := range req.Variants {
			variants[k] = VariantDefinition{Enabled: v.Enabled, Payload: v.Payload}
		}
		rules := make([]FlagRule, len(req.Rules))
		for i, r := range req.Rules {
			rules[i] = FlagRule{
				RolloutBPS:       r.RolloutBPS,
				Variant:          r.Variant,
				VariantWeights:   r.VariantWeights,
				MinClientVersion: r.MinClientVersion,
				Payload:          r.Payload,
			}
		}
		saved, err := svc.UpsertFlag(ctx.Request.Context(), FeatureFlag{
			Key:            key,
			Enabled:        req.Enabled,
			Salt:           req.Salt,
			DefaultVariant: req.DefaultVariant,
			Variants:       variants,
			Rules:          rules,
		})
		if err != nil {
			writeFlagError(ctx, err, "failed to upsert flag")
			return
		}
		recordFlagAudit(ctx, auditStore, p, ipHashSalt, "flag.upsert", "feature_flag", saved.Key, map[string]any{
			"enabled":         saved.Enabled,
			"default_variant": saved.DefaultVariant,
			"rule_count":      len(saved.Rules),
		})
		ctx.JSON(http.StatusOK, toAdminFlag(*saved))
	})

	admin.DELETE("/flags/:key", auth.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := auth.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		if err := svc.DeleteFlag(ctx.Request.Context(), key); err != nil {
			writeFlagError(ctx, err, "failed to delete flag")
			return
		}
		recordFlagAudit(ctx, auditStore, p, ipHashSalt, "flag.delete", "feature_flag", key, nil)
		ctx.Status(http.StatusNoContent)
	})

	admin.GET("/flags/:key/overrides", auth.RequireScope("flags:read"), func(ctx *gin.Context) {
		overrides, err := svc.ListFlagOverrides(ctx.Request.Context(), ctx.Param("key"))
		if err != nil {
			writeFlagError(ctx, err, "failed to list flag overrides")
			return
		}
		out := make([]rest.AdminFlagOverride, len(overrides))
		for i, ov := range overrides {
			out[i] = toAdminOverride(ov)
		}
		ctx.JSON(http.StatusOK, rest.AdminFlagOverridesListResponse{Overrides: out})
	})

	admin.POST("/flags/:key/overrides", auth.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := auth.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		var req rest.AdminUpsertFlagOverrideRequest
		if !httputil.ReadJSONLimited(ctx, maxFlagAdminJSONBytes, &req) {
			return
		}
		targetType := strings.TrimSpace(req.TargetType)
		if targetType == "" {
			targetType = TargetTypeAccountID
		}
		saved, err := svc.UpsertOverride(ctx.Request.Context(), Override{
			FlagKey:    key,
			TargetType: targetType,
			TargetID:   req.TargetID,
			Variant:    req.Variant,
			ExpiresAt:  req.ExpiresAt,
			Reason:     req.Reason,
		})
		if err != nil {
			writeFlagError(ctx, err, "failed to upsert flag override")
			return
		}
		recordFlagAudit(ctx, auditStore, p, ipHashSalt, "flag_override.upsert", "feature_flag_override", saved.ID, map[string]any{
			"flag_key":    saved.FlagKey,
			"target_type": saved.TargetType,
			"target_id":   saved.TargetID,
			"variant":     saved.Variant,
		})
		ctx.JSON(http.StatusCreated, toAdminOverride(*saved))
	})

	admin.DELETE("/flags/:key/overrides/:override_id", auth.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := auth.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		overrideID := strings.TrimSpace(ctx.Param("override_id"))
		if err := svc.DeleteOverride(ctx.Request.Context(), key, overrideID); err != nil {
			writeFlagError(ctx, err, "failed to delete flag override")
			return
		}
		recordFlagAudit(ctx, auditStore, p, ipHashSalt, "flag_override.delete", "feature_flag_override", overrideID, map[string]any{
			"flag_key": key,
		})
		ctx.Status(http.StatusNoContent)
	})
}
