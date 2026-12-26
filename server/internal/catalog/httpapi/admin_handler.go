package httpapi

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

const (
	maxAdminJSONBytes   = 1 << 20 // 1 MiB
	maxDownloadsPerFile = 5
	maxFilesPerVersion  = 32
)

func toAdminMod(m model.ModDetails) rest.AdminMod {
	status := m.Status
	if status == "" {
		status = model.StatusPublished
	}
	return rest.AdminMod{
		ID:                    m.ID,
		Name:                  m.Name,
		Description:           m.Description,
		Author:                m.Author,
		ThumbnailURI:          m.ThumbnailURI,
		LatestVersionID:       m.LatestVersionExternal,
		Status:                status,
		SourceRepo:            m.SourceRepo,
		AllowedOIDCRefPattern: m.AllowedOIDCRefPattern,
		ApprovedAt:            m.ApprovedAt,
		ApprovedByAccountID:   m.ApprovedByAccountID,
		SuspendedAt:           m.SuspendedAt,
		SuspendedReason:       m.SuspendedReason,
		CreatedAt:             m.CreatedAt,
		UpdatedAt:             m.UpdatedAt,
	}
}

func toAdminModVersion(v model.ModVersionDetails) rest.AdminModVersion {
	status := v.Status
	if status == "" {
		status = model.StatusPublished
	}
	files := make([]restmodel.ModVersionFile, len(v.Files))
	for i, f := range v.Files {
		extractPath := ""
		if f.ExtractPath != nil {
			extractPath = *f.ExtractPath
		}
		files[i] = restmodel.ModVersionFile{
			ID:             f.ID,
			Filename:       f.Filename,
			ContentType:    restmodel.ContentType(f.ContentType),
			Size:           f.Size,
			ExtractPath:    extractPath,
			TargetPlatform: restmodel.TargetPlatform(f.TargetPlatform),
			Hashes:         map[string]string(f.Hashes),
			Downloads:      []string(f.Downloads),
			CreatedAt:      f.CreatedAt,
		}
	}
	deps := make([]restmodel.ModVersionDependency, len(v.Dependencies))
	for i, d := range v.Dependencies {
		deps[i] = restmodel.ModVersionDependency{
			ModID:          d.ModID,
			VersionID:      d.VersionID,
			DependencyType: restmodel.DependencyType(d.DependencyType),
		}
	}
	return rest.AdminModVersion{
		ID:                   v.ID,
		VersionID:            v.VersionID,
		ModID:                v.ModID,
		Status:               status,
		YankedAt:             v.YankedAt,
		PublishedByAccountID: v.PublishedByAccountID,
		Files:                files,
		Dependencies:         deps,
		Features:             map[string]any(v.Features),
		CreatedAt:            v.CreatedAt,
		UpdatedAt:            v.UpdatedAt,
	}
}

func checkModScope(ctx *gin.Context, modID string) (*auth.Principal, bool) {
	p, ok := authhttp.PrincipalFromContext(ctx)
	if !ok {
		httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
		return nil, false
	}
	if p.ModIDScope != nil && *p.ModIDScope != "" && *p.ModIDScope != modID {
		httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "api key is not scoped to this mod")
		return nil, false
	}
	return p, true
}

func newAuditEntry(ctx *gin.Context, p *auth.Principal, ipHashSalt, action, targetType, targetID string, diff map[string]any) *audit.Entry {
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

func writeRepoError(ctx *gin.Context, err error, notFoundMsg, conflictMsg, fallbackMsg string) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		httputil.WriteError(ctx, http.StatusNotFound, rest.ErrorCodeNotFound, notFoundMsg)
	case errors.Is(err, repository.ErrConflict):
		httputil.WriteError(ctx, http.StatusConflict, rest.ErrorCodeConflict, conflictMsg)
	case errors.Is(err, repository.ErrInvalidState):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "cannot set a yanked version as latest")
	default:
		slog.ErrorContext(ctx.Request.Context(), fallbackMsg, "error", err)
		httputil.WriteError(ctx, http.StatusInternalServerError, "", fallbackMsg)
	}
}

func validateDependencies(deps []restmodel.ModVersionDependency) error {
	for _, d := range deps {
		if strings.TrimSpace(d.ModID) == "" || strings.TrimSpace(d.VersionID) == "" {
			return errors.New("dependency mod_id and version_id are required")
		}
		switch d.DependencyType {
		case restmodel.DependencyTypeRequired,
			restmodel.DependencyTypeOptional,
			restmodel.DependencyTypeConflict,
			restmodel.DependencyTypeEmbedded:
		default:
			return errors.New("invalid dependency_type")
		}
	}
	return nil
}

func writeVerifierError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, catalog.ErrInvalidURL),
		errors.Is(err, catalog.ErrDisallowedHost),
		errors.Is(err, catalog.ErrBlockedAddress),
		errors.Is(err, catalog.ErrTooManyRedirect),
		errors.Is(err, catalog.ErrFileTooLarge),
		errors.Is(err, catalog.ErrSHA256Mismatch),
		errors.Is(err, catalog.ErrInvalidSHA256):
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
	default:
		httputil.WriteError(ctx, http.StatusBadGateway, rest.ErrorCodeInvalidRequest, err.Error())
	}
}

func isValidContentType(ct restmodel.ContentType) bool {
	switch ct {
	case restmodel.ContentTypeArchive, restmodel.ContentTypePluginDll, restmodel.ContentTypeBinary:
		return true
	default:
		return false
	}
}

func validateIdentifier(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." || strings.Contains(id, "..") {
		return false
	}
	if strings.ContainsAny(id, `/\`) {
		return false
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateSafeFilename(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateSafeExtractPath(p string) bool {
	if len(p) > 512 || strings.HasPrefix(p, "/") || strings.ContainsAny(p, `\:`) {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func validatePublisherDownloadRepo(rawURL, repoConstraint string) error {
	if repoConstraint == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return catalog.ErrInvalidURL
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "github.com" && host != "raw.githubusercontent.com" {
		return errors.New("publisher download url must be hosted on github.com or raw.githubusercontent.com under source_repo")
	}
	prefix := "/" + strings.ToLower(repoConstraint) + "/"
	if !strings.HasPrefix(strings.ToLower(u.EscapedPath()), prefix) {
		return errors.New("github download url must belong to the mod's source_repo")
	}
	return nil
}

func verifyAndBuildVersionFiles(
	ctx *gin.Context,
	verifier catalog.FileVerifier,
	modID string,
	verID string,
	files []rest.AdminModVersionFileInput,
	repoConstraint string,
) ([]model.ModVersionFile, bool) {
	verFiles := make([]model.ModVersionFile, 0, len(files))
	for _, f := range files {
		if !isValidContentType(f.ContentType) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid content_type")
			return nil, false
		}
		if !isValidTargetPlatform(f.TargetPlatform) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid target_platform")
			return nil, false
		}
		if len(f.Downloads) == 0 || len(f.Downloads) > maxDownloadsPerFile {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "downloads must contain between 1 and 5 urls")
			return nil, false
		}

		var (
			verifiedSHA  string
			verifiedSize int64
			verifiedName string
			cleanURLs    []string
		)
		for idx, rawURL := range f.Downloads {
			if err := validatePublisherDownloadRepo(rawURL, repoConstraint); err != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
				return nil, false
			}
			expected := f.ExpectedSHA256
			if idx > 0 {
				expected = verifiedSHA
			}
			vf, err := verifier.VerifyExternalFile(ctx.Request.Context(), rawURL, expected)
			if err != nil {
				writeVerifierError(ctx, err)
				return nil, false
			}
			if idx == 0 {
				verifiedSHA = vf.SHA256
				verifiedSize = vf.Size
				verifiedName = vf.Filename
			} else if vf.Size != verifiedSize || vf.SHA256 != verifiedSHA {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "mirror download urls do not match in size or sha256")
				return nil, false
			}
			cleanURLs = append(cleanURLs, vf.URL)
		}

		filename := strings.TrimSpace(f.Filename)
		if filename == "" {
			filename = verifiedName
		}
		if !validateSafeFilename(filename) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid filename")
			return nil, false
		}
		if f.ExtractPath != nil && *f.ExtractPath != "" && !validateSafeExtractPath(*f.ExtractPath) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid extract_path")
			return nil, false
		}
		tp := f.TargetPlatform
		if tp == "" {
			tp = restmodel.TargetPlatformAny
		}
		mID := modID
		vID := verID
		verFiles = append(verFiles, model.ModVersionFile{
			ID:             uuid.NewV7().String(),
			ModID:          &mID,
			VersionID:      &vID,
			Filename:       filename,
			ContentType:    model.FileType(f.ContentType),
			Size:           verifiedSize,
			ExtractPath:    f.ExtractPath,
			TargetPlatform: model.TargetPlatform(tp),
			Hashes:         model.StringMap{"sha256": verifiedSHA},
			Downloads:      model.StringArray(cleanURLs),
		})
	}
	return verFiles, true
}

func readOptionalJSON(ctx *gin.Context, maxBytes int64, dst any) bool {
	if ctx.Request.Body == nil {
		return true
	}
	raw, err := io.ReadAll(io.LimitReader(ctx.Request.Body, maxBytes+1))
	if err != nil {
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "failed to read request body")
		return false
	}
	if int64(len(raw)) > maxBytes {
		httputil.WriteError(ctx, http.StatusRequestEntityTooLarge, rest.ErrorCodeInvalidRequest, "request body too large")
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid json body")
		return false
	}
	return true
}

func readModRepoFilter(req *rest.AdminApproveModRequest, updates map[string]any, diff map[string]any) error {
	if req.SourceRepo != nil {
		trimmed := strings.TrimSpace(*req.SourceRepo)
		if trimmed == "" {
			updates["source_repo"] = nil
			diff["source_repo"] = nil
		} else {
			norm, valid := auth.NormalizeSourceRepo(trimmed)
			if !valid {
				return errors.New("invalid source_repo")
			}
			updates["source_repo"] = norm
			diff["source_repo"] = norm
		}
	}
	if req.AllowedOIDCRefPattern != nil {
		trimmed := strings.TrimSpace(*req.AllowedOIDCRefPattern)
		if trimmed == "" {
			updates["allowed_oidc_ref_pattern"] = nil
			diff["allowed_oidc_ref_pattern"] = nil
		} else {
			updates["allowed_oidc_ref_pattern"] = trimmed
			diff["allowed_oidc_ref_pattern"] = trimmed
		}
	}
	return nil
}

func isValidTargetPlatform(tp restmodel.TargetPlatform) bool {
	switch tp {
	case "", restmodel.TargetPlatformAny, restmodel.TargetPlatformX64, restmodel.TargetPlatformX86, restmodel.TargetPlatformAArch64:
		return true
	default:
		return false
	}
}

// RegisterAdminRoutes mounts Admin Plane catalog endpoints under admin (which must already require authentication).
func RegisterAdminRoutes(admin *gin.RouterGroup, svc *catalog.Service, verifier catalog.FileVerifier, auditStore audit.Store, ipHashSalt string) {
	admin.GET("/mods", authhttp.RequireScope("mods:read"), func(ctx *gin.Context) {
		p, ok := authhttp.PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		after := strings.TrimSpace(ctx.Query("after"))
		limit := 50
		if raw := strings.TrimSpace(ctx.Query("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 100 {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid limit parameter")
				return
			}
			limit = parsed
		}
		if p.ModIDScope != nil && *p.ModIDScope != "" {
			mod, err := svc.GetModDetails(*p.ModIDScope)
			if err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					ctx.JSON(http.StatusOK, rest.AdminModListResponse{Mods: []rest.AdminMod{}})
					return
				}
				writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to list mods")
				return
			}
			ctx.JSON(http.StatusOK, rest.AdminModListResponse{Mods: []rest.AdminMod{toAdminMod(*mod)}})
			return
		}

		mods, nextID, err := svc.ListMods(after, limit)
		if err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to list mods")
			return
		}
		out := make([]rest.AdminMod, len(mods))
		for i, m := range mods {
			out[i] = toAdminMod(m)
		}
		ctx.JSON(http.StatusOK, rest.AdminModListResponse{Mods: out, NextID: nextID})
	})

	admin.POST("/mods", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		p, ok := authhttp.PrincipalFromContext(ctx)
		if !ok {
			httputil.WriteError(ctx, http.StatusUnauthorized, rest.ErrorCodeUnauthorized, "authentication required")
			return
		}
		var req rest.AdminCreateModRequest
		if !httputil.ReadJSONLimited(ctx, maxAdminJSONBytes, &req) {
			return
		}
		req.ID = strings.TrimSpace(req.ID)
		req.Name = strings.TrimSpace(req.Name)
		req.Author = strings.TrimSpace(req.Author)
		if req.Name == "" || req.Author == "" {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "name and author are required")
			return
		}
		if req.ID == "" {
			req.ID = uuid.NewV7().String()
		} else if !validateIdentifier(req.ID) {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "invalid mod id")
			return
		}
		if p.ModIDScope != nil && *p.ModIDScope != "" && *p.ModIDScope != req.ID {
			httputil.WriteError(ctx, http.StatusForbidden, rest.ErrorCodeForbidden, "api key is not scoped to this mod")
			return
		}
		if req.ThumbnailURI != nil && strings.TrimSpace(*req.ThumbnailURI) != "" {
			trimmed := strings.TrimSpace(*req.ThumbnailURI)
			if verifier != nil {
				if err := verifier.ValidateThumbnailURL(trimmed); err != nil {
					writeVerifierError(ctx, err)
					return
				}
			}
			req.ThumbnailURI = &trimmed
		} else {
			req.ThumbnailURI = nil
		}

		mod := &model.ModDetails{
			ID:           req.ID,
			Name:         req.Name,
			Description:  req.Description,
			Author:       req.Author,
			ThumbnailURI: req.ThumbnailURI,
			SourceRepo:   req.SourceRepo,
			Status:       model.StatusPublished,
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod.create", "mod", mod.ID, map[string]any{
			"name":   mod.Name,
			"author": mod.Author,
		})
		if _, err := svc.CreateModAudited(ctx.Request.Context(), mod, auditEntry); err != nil {
			writeRepoError(ctx, err, "mod not found", "mod already exists", "failed to create mod")
			return
		}
		ctx.JSON(http.StatusCreated, toAdminMod(*mod))
	})

	admin.GET("/mods/:mod_id", authhttp.RequireScope("mods:read"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		if _, ok := checkModScope(ctx, modID); !ok {
			return
		}
		mod, err := svc.GetModDetails(modID)
		if err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to get mod")
			return
		}
		ctx.JSON(http.StatusOK, toAdminMod(*mod))
	})

	admin.PATCH("/mods/:mod_id", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		var req rest.AdminUpdateModRequest
		if !httputil.ReadJSONLimited(ctx, maxAdminJSONBytes, &req) {
			return
		}
		updates := make(map[string]any)
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "name cannot be empty")
				return
			}
			updates["name"] = name
		}
		if req.Author != nil {
			author := strings.TrimSpace(*req.Author)
			if author == "" {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "author cannot be empty")
				return
			}
			updates["author"] = author
		}
		if req.Description != nil {
			updates["description"] = *req.Description
		}
		if req.ClearThumbnail && req.ThumbnailURI != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "clear_thumbnail and thumbnail_uri cannot be used together")
			return
		}
		if req.ClearSourceRepo && req.SourceRepo != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "clear_source_repo and source_repo cannot be used together")
			return
		}
		if req.ClearLatestVersion && req.LatestVersionID != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "clear_latest_version and latest_version_id cannot be used together")
			return
		}
		if req.ClearThumbnail {
			updates["thumbnail_uri"] = nil
		} else if req.ThumbnailURI != nil {
			trimmed := strings.TrimSpace(*req.ThumbnailURI)
			if trimmed == "" {
				updates["thumbnail_uri"] = nil
			} else {
				if verifier != nil {
					if err := verifier.ValidateThumbnailURL(trimmed); err != nil {
						writeVerifierError(ctx, err)
						return
					}
				}
				updates["thumbnail_uri"] = trimmed
			}
		}
		if req.ClearSourceRepo {
			updates["source_repo"] = nil
		} else if req.SourceRepo != nil {
			updates["source_repo"] = strings.TrimSpace(*req.SourceRepo)
		}
		var setLatestRef *string
		if req.LatestVersionID != nil {
			v := strings.TrimSpace(*req.LatestVersionID)
			setLatestRef = &v
		}
		if len(updates) == 0 && !req.ClearLatestVersion && setLatestRef == nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "no update fields provided")
			return
		}
		diff := make(map[string]any, len(updates)+2)
		for k, v := range updates {
			diff[k] = v
		}
		if req.ClearLatestVersion {
			diff["latest_version_id"] = nil
		} else if setLatestRef != nil {
			diff["latest_version_ref"] = *setLatestRef
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod.update", "mod", modID, diff)
		mod, err := svc.UpdateModAdmin(ctx.Request.Context(), modID, updates, setLatestRef, req.ClearLatestVersion, auditEntry)
		if err != nil {
			writeRepoError(ctx, err, "mod or version not found", "mod conflict", "failed to update mod")
			return
		}
		ctx.JSON(http.StatusOK, toAdminMod(*mod))
	})

	admin.DELETE("/mods/:mod_id", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod.delete", "mod", modID, nil)
		if err := svc.DeleteModAudited(ctx.Request.Context(), modID, auditEntry); err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to delete mod")
			return
		}
		ctx.Status(http.StatusNoContent)
	})

	admin.POST("/mods/:mod_id/approve", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		var req rest.AdminApproveModRequest
		if !readOptionalJSON(ctx, maxAdminJSONBytes, &req) {
			return
		}
		now := time.Now().UTC()
		updates := map[string]any{
			"status":                 model.StatusPublished,
			"approved_at":            now,
			"approved_by_account_id": p.AccountID,
			"suspended_at":           nil,
			"suspended_reason":       nil,
		}
		diff := map[string]any{
			"status": model.StatusPublished,
		}
		if err := readModRepoFilter(&req, updates, diff); err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
			return
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod.approve", "mod", modID, diff)
		mod, err := svc.UpdateModAdmin(ctx.Request.Context(), modID, updates, nil, false, auditEntry)
		if err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to approve mod")
			return
		}
		ctx.JSON(http.StatusOK, toAdminMod(*mod))
	})

	admin.POST("/mods/:mod_id/suspend", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		var req rest.AdminSuspendModRequest
		if !readOptionalJSON(ctx, maxAdminJSONBytes, &req) {
			return
		}
		now := time.Now().UTC()
		reason := strings.TrimSpace(req.Reason)
		var reasonVal any
		if reason != "" {
			reasonVal = reason
		}
		updates := map[string]any{
			"status":           model.StatusSuspended,
			"suspended_at":     now,
			"suspended_reason": reasonVal,
		}
		diff := map[string]any{
			"status": model.StatusSuspended,
			"reason": reason,
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod.suspend", "mod", modID, diff)
		mod, err := svc.UpdateModAdmin(ctx.Request.Context(), modID, updates, nil, false, auditEntry)
		if err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to suspend mod")
			return
		}
		ctx.JSON(http.StatusOK, toAdminMod(*mod))
	})

	admin.GET("/mods/:mod_id/versions", authhttp.RequireScope("mods:read"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		if _, ok := checkModScope(ctx, modID); !ok {
			return
		}
		versions, err := svc.GetModVersionsAdmin(modID)
		if err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to list versions")
			return
		}
		out := make([]rest.AdminModVersion, len(versions))
		for i, v := range versions {
			out[i] = toAdminModVersion(v)
		}
		ctx.JSON(http.StatusOK, rest.AdminModVersionListResponse{Versions: out})
	})

	admin.POST("/mods/:mod_id/versions", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		var req rest.AdminCreateModVersionRequest
		if !httputil.ReadJSONLimited(ctx, maxAdminJSONBytes, &req) {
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
		if verifier == nil && len(req.Files) > 0 {
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "external file verifier not configured")
			return
		}

		// Verify mod exists before downloading external files.
		if _, err := svc.GetModDetails(modID); err != nil {
			writeRepoError(ctx, err, "mod not found", "mod conflict", "failed to load mod")
			return
		}

		verID := uuid.NewV7().String()
		publisherID := p.AccountID
		verFiles, ok := verifyAndBuildVersionFiles(ctx, verifier, modID, verID, req.Files, "")
		if !ok {
			return
		}

		if err := validateDependencies(req.Dependencies); err != nil {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
			return
		}
		deps := make(model.DependencyArray, len(req.Dependencies))
		for i, d := range req.Dependencies {
			deps[i] = model.ModVersionDependency{
				ModID:          strings.TrimSpace(d.ModID),
				VersionID:      strings.TrimSpace(d.VersionID),
				DependencyType: model.DependencyType(d.DependencyType),
			}
		}

		var pubPtr *string
		if publisherID != "" {
			pubPtr = &publisherID
		}
		ver := &model.ModVersionDetails{
			ID:                   verID,
			VersionID:            req.VersionID,
			ModID:                modID,
			Status:               model.StatusPublished,
			PublishedByAccountID: pubPtr,
			Files:                verFiles,
			Dependencies:         deps,
			Features:             model.Features(req.Features),
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod_version.create", "mod_version", modID+":"+ver.VersionID, map[string]any{
			"mod_id":     modID,
			"version_id": ver.VersionID,
			"set_latest": req.SetLatest,
			"file_count": len(ver.Files),
		})
		if _, err := svc.CreateModVersionAudited(ctx.Request.Context(), modID, ver, req.SetLatest, auditEntry); err != nil {
			writeRepoError(ctx, err, "mod not found", "version already exists", "failed to create mod version")
			return
		}
		ctx.JSON(http.StatusCreated, toAdminModVersion(*ver))
	})

	admin.GET("/mods/:mod_id/versions/:version_id", authhttp.RequireScope("mods:read"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		if _, ok := checkModScope(ctx, modID); !ok {
			return
		}
		ver, err := svc.GetModVersionDetails(modID, versionID)
		if err != nil {
			writeRepoError(ctx, err, "version not found", "version conflict", "failed to get version")
			return
		}
		ctx.JSON(http.StatusOK, toAdminModVersion(*ver))
	})

	admin.PATCH("/mods/:mod_id/versions/:version_id", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		var req rest.AdminUpdateModVersionRequest
		if !httputil.ReadJSONLimited(ctx, maxAdminJSONBytes, &req) {
			return
		}
		if req.SetLatest && req.ClearLatestVersion {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "set_latest and clear_latest_version cannot be used together")
			return
		}
		diff := map[string]any{"mod_id": modID, "version_id": versionID}
		updates := make(map[string]any)
		if req.Dependencies != nil {
			if err := validateDependencies(*req.Dependencies); err != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, err.Error())
				return
			}
			deps := make(model.DependencyArray, len(*req.Dependencies))
			for i, d := range *req.Dependencies {
				deps[i] = model.ModVersionDependency{
					ModID:          strings.TrimSpace(d.ModID),
					VersionID:      strings.TrimSpace(d.VersionID),
					DependencyType: model.DependencyType(d.DependencyType),
				}
			}
			updates["dependencies"] = deps
			diff["dependencies_updated"] = true
		}
		if req.Features != nil {
			updates["features"] = model.Features(*req.Features)
			diff["features_updated"] = true
		}
		if req.SetLatest {
			diff["set_latest"] = true
		} else if req.ClearLatestVersion {
			diff["clear_latest_version"] = true
		}
		if len(updates) == 0 && !req.SetLatest && !req.ClearLatestVersion {
			httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "no update fields provided")
			return
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod_version.update", "mod_version", modID+":"+versionID, diff)
		updated, err := svc.UpdateModVersionAdmin(ctx.Request.Context(), modID, versionID, updates, req.SetLatest, req.ClearLatestVersion, auditEntry)
		if err != nil {
			writeRepoError(ctx, err, "version not found", "version conflict", "failed to update version")
			return
		}
		ctx.JSON(http.StatusOK, toAdminModVersion(*updated))
	})

	admin.POST("/mods/:mod_id/versions/:version_id/yank", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod_version.yank", "mod_version", modID+":"+versionID, map[string]any{
			"mod_id":     modID,
			"version_id": versionID,
		})
		yanked, err := svc.YankModVersionAudited(ctx.Request.Context(), modID, versionID, time.Now().UTC(), auditEntry)
		if err != nil {
			writeRepoError(ctx, err, "version not found", "version conflict", "failed to yank version")
			return
		}
		ctx.JSON(http.StatusOK, toAdminModVersion(*yanked))
	})

	admin.DELETE("/mods/:mod_id/versions/:version_id", authhttp.RequireScope("mods:write"), func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		p, ok := checkModScope(ctx, modID)
		if !ok {
			return
		}
		auditEntry := newAuditEntry(ctx, p, ipHashSalt, "mod_version.delete", "mod_version", modID+":"+versionID, nil)
		if err := svc.DeleteModVersionAudited(ctx.Request.Context(), modID, versionID, auditEntry); err != nil {
			writeRepoError(ctx, err, "version not found", "version conflict", "failed to delete version")
			return
		}
		ctx.Status(http.StatusNoContent)
	})
}
