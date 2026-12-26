package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
)

const (
	publisherRateLimitCount  = 20
	publisherRateLimitWindow = 10 * time.Minute
)

var privilegedModFeatures = map[string]struct{}{
	modmgr.FeatureDirectJoin:     {},
	modmgr.FeatureProximityVoice: {},
}

// PublisherRouteDeps holds dependencies for GitHub Actions OIDC Publisher API endpoints.
type PublisherRouteDeps struct {
	Catalog    *catalog.Service
	Verifier   catalog.FileVerifier
	OIDC       auth.OIDCVerifier
	Limiter    *ratelimit.Limiter
	IPHashSalt string
}

func findPrivilegedFeature(features map[string]any) (string, bool) {
	for rawKey := range features {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if _, restricted := privilegedModFeatures[key]; restricted {
			return key, true
		}
	}
	return "", false
}

func extractBearerToken(ctx *gin.Context) (string, bool) {
	authz := strings.TrimSpace(ctx.GetHeader("Authorization"))
	if authz == "" {
		return "", false
	}
	scheme, token, ok := strings.Cut(authz, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

type publisherForbiddenError struct {
	msg string
}

func (e publisherForbiddenError) Error() string { return e.msg }

func checkPublisherModAuth(mod *model.ModDetails, normClaimRepo, claimRef string) (string, error) {
	status := mod.Status
	if status == "" {
		status = model.StatusPublished
	}
	if status != model.StatusPublished {
		return "", publisherForbiddenError{msg: "mod is not approved for publishing"}
	}
	if mod.SourceRepo == nil || strings.TrimSpace(*mod.SourceRepo) == "" {
		return "", publisherForbiddenError{msg: "mod does not have a configured source_repo"}
	}
	normModRepo, ok := auth.NormalizeSourceRepo(*mod.SourceRepo)
	if !ok || normModRepo != normClaimRepo {
		return "", publisherForbiddenError{msg: "oidc repository does not match mod source_repo"}
	}
	refPattern := ""
	if mod.AllowedOIDCRefPattern != nil {
		refPattern = *mod.AllowedOIDCRefPattern
	}
	if !auth.MatchOIDCRef(claimRef, refPattern) {
		return "", publisherForbiddenError{msg: "oidc ref is not permitted for this mod"}
	}
	return normModRepo, nil
}

func writePublisherRepoError(ctx *gin.Context, err error, notFoundMsg, conflictMsg, fallbackMsg string) {
	var forbErr publisherForbiddenError
	if errors.As(err, &forbErr) {
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, forbErr.msg)
		return
	}
	writeRepoError(ctx, err, notFoundMsg, conflictMsg, fallbackMsg)
}

func authorizePublisherRequest(ctx *gin.Context, deps PublisherRouteDeps, modID string) (*auth.OIDCClaims, string, string, bool) {
	if deps.OIDC == nil {
		httputil.WriteError(ctx, http.StatusServiceUnavailable, "", "publisher oidc authentication is not configured")
		return nil, "", "", false
	}
	token, ok := extractBearerToken(ctx)
	if !ok {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "missing bearer oidc token")
		return nil, "", "", false
	}
	claims, err := deps.OIDC.Verify(ctx.Request.Context(), token)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrOIDCNotConfigured):
			httputil.WriteError(ctx, http.StatusServiceUnavailable, "", "publisher oidc authentication is not configured")
		case errors.Is(err, auth.ErrOIDCJWKSFetchFail):
			slog.WarnContext(ctx.Request.Context(), "Failed to fetch GitHub OIDC JWKS", "error", err)
			httputil.WriteError(ctx, http.StatusServiceUnavailable, "", "failed to verify oidc token")
		default:
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "invalid oidc token")
		}
		return nil, "", "", false
	}

	normClaimRepo, ok := auth.NormalizeSourceRepo(claims.Repository)
	if !ok {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "invalid oidc repository claim")
		return nil, "", "", false
	}

	if deps.Limiter != nil {
		allowed, err := deps.Limiter.Allow(ctx.Request.Context(), "publisher", normClaimRepo, publisherRateLimitCount, publisherRateLimitWindow)
		if err != nil {
			slog.WarnContext(ctx.Request.Context(), "Publisher rate limiter failed", "error", err)
		} else if !allowed {
			httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, "rate limit exceeded")
			return nil, "", "", false
		}
		ipHash := httputil.HashIP(ctx.ClientIP(), deps.IPHashSalt)
		allowedIP, err := deps.Limiter.Allow(ctx.Request.Context(), "publisher_ip", ipHash, publisherRateLimitCount, publisherRateLimitWindow)
		if err != nil {
			slog.WarnContext(ctx.Request.Context(), "Publisher IP rate limiter failed", "error", err)
		} else if !allowedIP {
			httputil.WriteError(ctx, http.StatusTooManyRequests, rest.ErrorCodeRateLimited, "rate limit exceeded")
			return nil, "", "", false
		}
	}

	mod, err := deps.Catalog.GetModDetails(modID)
	if err != nil {
		writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to load mod")
		return nil, "", "", false
	}
	normModRepo, err := checkPublisherModAuth(mod, normClaimRepo, claims.Ref)
	if err != nil {
		writePublisherRepoError(ctx, err, "mod not found", "mod conflict", "failed to load mod")
		return nil, "", "", false
	}

	return claims, normClaimRepo, normModRepo, true
}

func newPublisherAuditEntry(ctx *gin.Context, ipHashSalt, action, targetID string, claims *auth.OIDCClaims, extra map[string]any) *audit.Entry {
	diff := map[string]any{
		"repository":   claims.Repository,
		"ref":          claims.Ref,
		"sha":          claims.SHA,
		"actor":        claims.Actor,
		"workflow_ref": claims.JobWorkflowRef,
		"run_id":       claims.RunID,
	}
	for k, v := range extra {
		diff[k] = v
	}
	return &audit.Entry{
		ActorType:  "github_oidc",
		Action:     action,
		TargetType: "mod_version",
		TargetID:   targetID,
		Diff:       diff,
		IPHash:     httputil.HashIP(ctx.ClientIP(), ipHashSalt),
	}
}

// RegisterPublisherRoutes mounts GitHub Actions OIDC-authenticated publisher endpoints.
func RegisterPublisherRoutes(api *gin.RouterGroup, deps PublisherRouteDeps) {
	if deps.Catalog == nil {
		return
	}

	api.POST(rest.EndpointPublisherCreateModVersion.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		claims, normClaimRepo, normRepo, ok := authorizePublisherRequest(ctx, deps, modID)
		if !ok {
			return
		}

		var req rest.AdminCreateModVersionRequest
		if !httputil.ReadJSONLimited(ctx, maxAdminJSONBytes, &req) {
			return
		}
		if feat, blocked := findPrivilegedFeature(req.Features); blocked {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, fmt.Sprintf("feature %q requires admin approval and cannot be set by publisher", feat))
			return
		}

		req.VersionID = strings.TrimSpace(req.VersionID)
		if !validateIdentifier(req.VersionID) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid version_id")
			return
		}
		if len(req.Files) > maxFilesPerVersion {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "too many files in version")
			return
		}
		if deps.Verifier == nil && len(req.Files) > 0 {
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "external file verifier not configured")
			return
		}

		verID := uuid.NewV7().String()
		verFiles, ok := verifyAndBuildVersionFiles(ctx, deps.Verifier, modID, verID, req.Files, normRepo)
		if !ok {
			return
		}
		if err := validateDependencies(req.Dependencies); err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
			return
		}
		depsArr := make(model.DependencyArray, len(req.Dependencies))
		for i, d := range req.Dependencies {
			depsArr[i] = model.ModVersionDependency{
				ModID:          strings.TrimSpace(d.ModID),
				VersionID:      strings.TrimSpace(d.VersionID),
				DependencyType: model.DependencyType(d.DependencyType),
			}
		}

		ver := &model.ModVersionDetails{
			ID:           verID,
			VersionID:    req.VersionID,
			ModID:        modID,
			Status:       model.StatusPublished,
			Files:        verFiles,
			Dependencies: depsArr,
			Features:     model.Features(req.Features),
		}
		auditEntry := newPublisherAuditEntry(ctx, deps.IPHashSalt, "publisher.mod_version.create", modID+":"+ver.VersionID, claims, map[string]any{
			"mod_id":     modID,
			"version_id": ver.VersionID,
			"set_latest": req.SetLatest,
			"file_count": len(ver.Files),
		})
		reauthorize := func(mod *model.ModDetails) error {
			_, err := checkPublisherModAuth(mod, normClaimRepo, claims.Ref)
			return err
		}
		if _, err := deps.Catalog.CreateModVersionAuthorized(ctx.Request.Context(), modID, ver, req.SetLatest, auditEntry, reauthorize); err != nil {
			writePublisherRepoError(ctx, err, "mod not found", "version already exists", "failed to create mod version")
			return
		}
		ctx.JSON(http.StatusCreated, toAdminModVersion(*ver))
	})

	api.POST(rest.EndpointPublisherYankModVersion.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		claims, normClaimRepo, _, ok := authorizePublisherRequest(ctx, deps, modID)
		if !ok {
			return
		}

		auditEntry := newPublisherAuditEntry(ctx, deps.IPHashSalt, "publisher.mod_version.yank", modID+":"+versionID, claims, map[string]any{
			"mod_id":     modID,
			"version_id": versionID,
		})
		reauthorize := func(mod *model.ModDetails) error {
			_, err := checkPublisherModAuth(mod, normClaimRepo, claims.Ref)
			return err
		}
		yanked, err := deps.Catalog.YankModVersionAuthorized(ctx.Request.Context(), modID, versionID, time.Now().UTC(), auditEntry, reauthorize)
		if err != nil {
			writePublisherRepoError(ctx, err, "version not found", "version conflict", "failed to yank version")
			return
		}
		ctx.JSON(http.StatusOK, toAdminModVersion(*yanked))
	})
}
