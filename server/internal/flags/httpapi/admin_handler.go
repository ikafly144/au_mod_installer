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
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

const maxFlagAdminJSONBytes = 1 << 20 // 1 MiB

func toAdminFlag(f flags.FeatureFlag) rest.AdminFeatureFlag {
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

func toAdminOverride(ov flags.Override) rest.AdminFlagOverride {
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

func newFlagAuditEntry(ctx *gin.Context, p *auth.Principal, ipHashSalt, action, targetType, targetID string, diff map[string]any) *audit.Entry {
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
		TargetType:     targetType,
		TargetID:       targetID,
		Diff:           diff,
		IPHash:         httputil.HashIP(ctx.ClientIP(), ipHashSalt),
	}
}

func writeFlagError(ctx *gin.Context, err error, fallbackMsg string) {
	switch {
	case errors.Is(err, flags.ErrFlagNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "feature flag not found")
	case errors.Is(err, flags.ErrOverrideNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, "feature flag override not found")
	case errors.Is(err, flags.ErrInvalidFlag):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	default:
		slog.ErrorContext(ctx.Request.Context(), fallbackMsg, "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", fallbackMsg)
	}
}

// RegisterAdminRoutes mounts Admin Plane feature flag routes under admin (which must already require authentication).
func RegisterAdminRoutes(admin *gin.RouterGroup, svc *flags.Service, auditStore audit.Store, ipHashSalt string) {
	admin.GET("/flags", authhttp.RequireScope("flags:read"), func(ctx *gin.Context) {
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

	admin.GET("/flags/:key", authhttp.RequireScope("flags:read"), func(ctx *gin.Context) {
		f, err := svc.GetFlag(ctx.Request.Context(), ctx.Param("key"))
		if err != nil {
			writeFlagError(ctx, err, "failed to get flag")
			return
		}
		ctx.JSON(http.StatusOK, toAdminFlag(*f))
	})

	admin.PUT("/flags/:key", authhttp.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := authhttp.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		var req rest.AdminUpsertFlagRequest
		if !httputil.ReadJSONLimited(ctx, maxFlagAdminJSONBytes, &req) {
			return
		}
		variants := make(map[string]flags.VariantDefinition, len(req.Variants))
		for k, v := range req.Variants {
			variants[k] = flags.VariantDefinition{Enabled: v.Enabled, Payload: v.Payload}
		}
		rules := make([]flags.FlagRule, len(req.Rules))
		for i, r := range req.Rules {
			rules[i] = flags.FlagRule{
				RolloutBPS:       r.RolloutBPS,
				Variant:          r.Variant,
				VariantWeights:   r.VariantWeights,
				MinClientVersion: r.MinClientVersion,
				Payload:          r.Payload,
			}
		}
		auditEntry := newFlagAuditEntry(ctx, p, ipHashSalt, "flag.upsert", "feature_flag", key, map[string]any{
			"enabled":         req.Enabled,
			"default_variant": req.DefaultVariant,
			"rule_count":      len(req.Rules),
		})
		saved, err := svc.UpsertFlagWithAudit(ctx.Request.Context(), flags.FeatureFlag{
			Key:            key,
			Enabled:        req.Enabled,
			Salt:           req.Salt,
			DefaultVariant: req.DefaultVariant,
			Variants:       variants,
			Rules:          rules,
		}, auditEntry)
		if err != nil {
			writeFlagError(ctx, err, "failed to upsert flag")
			return
		}
		ctx.JSON(http.StatusOK, toAdminFlag(*saved))
	})

	admin.DELETE("/flags/:key", authhttp.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := authhttp.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		auditEntry := newFlagAuditEntry(ctx, p, ipHashSalt, "flag.delete", "feature_flag", key, nil)
		if err := svc.DeleteFlagWithAudit(ctx.Request.Context(), key, auditEntry); err != nil {
			writeFlagError(ctx, err, "failed to delete flag")
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	admin.GET("/flags/:key/overrides", authhttp.RequireScope("flags:read"), func(ctx *gin.Context) {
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

	admin.POST("/flags/:key/overrides", authhttp.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := authhttp.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		var req rest.AdminUpsertFlagOverrideRequest
		if !httputil.ReadJSONLimited(ctx, maxFlagAdminJSONBytes, &req) {
			return
		}
		targetType := strings.TrimSpace(req.TargetType)
		if targetType == "" {
			targetType = flags.TargetTypeAccountID
		}
		auditEntry := newFlagAuditEntry(ctx, p, ipHashSalt, "flag_override.upsert", "feature_flag_override", "", map[string]any{
			"flag_key":    key,
			"target_type": targetType,
			"target_id":   strings.TrimSpace(req.TargetID),
			"variant":     req.Variant,
		})
		saved, err := svc.UpsertOverrideWithAudit(ctx.Request.Context(), flags.Override{
			FlagKey:    key,
			TargetType: targetType,
			TargetID:   req.TargetID,
			Variant:    req.Variant,
			ExpiresAt:  req.ExpiresAt,
			Reason:     req.Reason,
		}, auditEntry)
		if err != nil {
			writeFlagError(ctx, err, "failed to upsert flag override")
			return
		}
		ctx.JSON(http.StatusCreated, toAdminOverride(*saved))
	})

	admin.DELETE("/flags/:key/overrides/:override_id", authhttp.RequireScope("flags:write"), func(ctx *gin.Context) {
		p, _ := authhttp.PrincipalFromContext(ctx)
		key := strings.TrimSpace(ctx.Param("key"))
		overrideID := strings.TrimSpace(ctx.Param("override_id"))
		if _, err := uuid.Parse(overrideID); err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "override_id must be a valid UUID")
			return
		}
		auditEntry := newFlagAuditEntry(ctx, p, ipHashSalt, "flag_override.delete", "feature_flag_override", overrideID, map[string]any{
			"flag_key": key,
		})
		if err := svc.DeleteOverrideWithAudit(ctx.Request.Context(), key, overrideID, auditEntry); err != nil {
			writeFlagError(ctx, err, "failed to delete flag override")
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
