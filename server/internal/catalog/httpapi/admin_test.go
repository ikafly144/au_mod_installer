package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	authhttp "github.com/ikafly144/au_mod_installer/v2/server/internal/auth/httpapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
)

type stubVerifier struct {
	files map[string][]byte
}

func (s *stubVerifier) VerifyExternalFile(_ context.Context, rawURL, expectedSHA256 string) (*catalog.VerifiedFile, error) {
	data, ok := s.files[rawURL]
	if !ok {
		return nil, catalog.ErrDisallowedHost
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && expectedSHA256 != hash {
		return nil, catalog.ErrSHA256Mismatch
	}
	return &catalog.VerifiedFile{URL: rawURL, Filename: "mod.zip", Size: int64(len(data)), SHA256: hash}, nil
}

func (s *stubVerifier) ValidateThumbnailURL(rawURL string) error {
	return nil
}

func TestCatalogAdminRoutes_CRUDYankAndScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auditStore := audit.NewMemoryStore()
	repo := catalog.NewMemoryRepositoryWithAudit(auditStore)
	svc := catalog.NewService(repo)

	authStore := auth.NewMemoryStore()
	tokens, err := auth.NewTokenManager(make([]byte, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{Store: authStore, Tokens: tokens})
	require.NoError(t, err)

	adminTok, err := authSvc.CreateAnonymous(context.Background(), "cli", "127.0.0.1")
	require.NoError(t, err)
	adminPAT, prefix, hash, err := auth.GeneratePAT()
	require.NoError(t, err)
	authStore.AddAPIKey(auth.APIKey{
		ID:        "key-admin",
		AccountID: adminTok.AccountID,
		Name:      "admin",
		KeyPrefix: prefix,
		KeyHash:   hash,
		Scopes:    []string{"admin:*"},
	})

	scopedPAT, sPrefix, sHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	scopedMod := "mod-a"
	authStore.AddAPIKey(auth.APIKey{
		ID:         "key-scoped",
		AccountID:  adminTok.AccountID,
		Name:       "scoped",
		KeyPrefix:  sPrefix,
		KeyHash:    sHash,
		Scopes:     []string{"mods:read", "mods:write"},
		ModIDScope: &scopedMod,
	})

	payload1 := []byte("v1-bytes")
	payload2 := []byte("v2-bytes")
	verifier := &stubVerifier{
		files: map[string][]byte{
			"https://github.com/org/mod-a/releases/v1/mod.zip": payload1,
			"https://github.com/org/mod-a/releases/v2/mod.zip": payload2,
			"https://github.com/org/mod-a/releases/v1/bad.zip": payload2,
		},
	}

	r := gin.New()
	admin := r.Group("/admin", authhttp.RequireAuth(authSvc))
	RegisterAdminRoutes(admin, svc, verifier, auditStore, "salt")

	doJSON := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.MarshalWrite(&buf, body))
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Create mod-a.
	rec := doJSON(http.MethodPost, "/admin/mods", adminPAT, rest.AdminCreateModRequest{
		ID:     "mod-a",
		Name:   "Mod A",
		Author: "Author A",
	})
	require.Equal(t, http.StatusCreated, rec.Code)

	// Scoped key cannot access mod-b.
	rec = doJSON(http.MethodPost, "/admin/mods", scopedPAT, rest.AdminCreateModRequest{
		ID:     "mod-b",
		Name:   "Mod B",
		Author: "Author B",
	})
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Create v1.0.0 with set_latest.
	rec = doJSON(http.MethodPost, "/admin/mods/mod-a/versions", scopedPAT, rest.AdminCreateModVersionRequest{
		VersionID: "1.0.0",
		SetLatest: true,
		Files: []rest.AdminModVersionFileInput{{
			ContentType: restmodel.ContentTypeArchive,
			Downloads:   []string{"https://github.com/org/mod-a/releases/v1/mod.zip"},
		}},
	})
	require.Equal(t, http.StatusCreated, rec.Code)

	// Mismatched mirrors are rejected.
	rec = doJSON(http.MethodPost, "/admin/mods/mod-a/versions", adminPAT, rest.AdminCreateModVersionRequest{
		VersionID: "1.0.1",
		Files: []rest.AdminModVersionFileInput{{
			ContentType: restmodel.ContentTypeArchive,
			Downloads: []string{
				"https://github.com/org/mod-a/releases/v1/mod.zip",
				"https://github.com/org/mod-a/releases/v1/bad.zip",
			},
		}},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Create v2.0.0 as latest.
	rec = doJSON(http.MethodPost, "/admin/mods/mod-a/versions", adminPAT, rest.AdminCreateModVersionRequest{
		VersionID: "2.0.0",
		SetLatest: true,
		Files: []rest.AdminModVersionFileInput{{
			ContentType: restmodel.ContentTypeArchive,
			Downloads:   []string{"https://github.com/org/mod-a/releases/v2/mod.zip"},
		}},
	})
	require.Equal(t, http.StatusCreated, rec.Code)

	// Yank v2.0.0 -> latest reverts to v1.0.0 and public version list excludes v2.0.0.
	rec = doJSON(http.MethodPost, "/admin/mods/mod-a/versions/2.0.0/yank", adminPAT, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	mod, err := svc.GetModDetails("mod-a")
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", mod.LatestVersionExternal)

	pubIDs, err := svc.GetModVersionIds("mod-a")
	require.NoError(t, err)
	assert.Equal(t, []string{"1.0.0"}, pubIDs)

	// Audit log recorded all mutations.
	logs, err := auditStore.List(context.Background(), audit.ListFilter{Limit: 20})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(logs), 4)

	// Invalid IDs, traversal extract_path/filename, and contradictory PATCH fields are rejected.
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPost, "/admin/mods", adminPAT, rest.AdminCreateModRequest{
		ID:     "../evil",
		Name:   "Evil",
		Author: "X",
	}).Code)

	badExtract := "../plugins/evil.dll"
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPost, "/admin/mods/mod-a/versions", adminPAT, rest.AdminCreateModVersionRequest{
		VersionID: "3.0.0",
		Files: []rest.AdminModVersionFileInput{{
			Filename:    "mod.zip",
			ContentType: restmodel.ContentTypeArchive,
			ExtractPath: &badExtract,
			Downloads:   []string{"https://github.com/org/mod-a/releases/v1/mod.zip"},
		}},
	}).Code)

	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPost, "/admin/mods/mod-a/versions", adminPAT, rest.AdminCreateModVersionRequest{
		VersionID: "3.0.0",
		Files: []rest.AdminModVersionFileInput{{
			Filename:    "../evil.dll",
			ContentType: restmodel.ContentTypeArchive,
			Downloads:   []string{"https://github.com/org/mod-a/releases/v1/mod.zip"},
		}},
	}).Code)

	thumb := "https://example.com/icon.png"
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPatch, "/admin/mods/mod-a", adminPAT, rest.AdminUpdateModRequest{
		ThumbnailURI:   &thumb,
		ClearThumbnail: true,
	}).Code)

	emptyThumb := "   "
	assert.Equal(t, http.StatusOK, doJSON(http.MethodPatch, "/admin/mods/mod-a", adminPAT, rest.AdminUpdateModRequest{
		ThumbnailURI: &emptyThumb,
	}).Code)
	mod, err = svc.GetModDetails("mod-a")
	require.NoError(t, err)
	assert.Nil(t, mod.ThumbnailURI)

	// Invalid dependency_type is rejected on POST and PATCH.
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPost, "/admin/mods/mod-a/versions", adminPAT, rest.AdminCreateModVersionRequest{
		VersionID: "4.0.0",
		Dependencies: []restmodel.ModVersionDependency{{
			ModID: "dep", VersionID: "1.0.0", DependencyType: "requiredd",
		}},
	}).Code)
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPatch, "/admin/mods/mod-a/versions/1.0.0", adminPAT, rest.AdminUpdateModVersionRequest{
		Dependencies: &[]restmodel.ModVersionDependency{{
			ModID: "dep", VersionID: "1.0.0", DependencyType: "unknown",
		}},
	}).Code)

	// PATCH on yanked version with both metadata and set_latest=true must reject WITHOUT modifying metadata.
	features := map[string]any{"should_not_persist": true}
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPatch, "/admin/mods/mod-a/versions/2.0.0", adminPAT, rest.AdminUpdateModVersionRequest{
		Features:  &features,
		SetLatest: true,
	}).Code)
	yankedVer, err := svc.GetModVersionDetails("mod-a", "2.0.0")
	require.NoError(t, err)
	assert.Nil(t, yankedVer.Features)
	require.NotNil(t, yankedVer.YankedAt)
	assert.Equal(t, *yankedVer.YankedAt, yankedVer.UpdatedAt)
}

type failingAuditStore struct {
	audit.Store
	err error
}

func (f failingAuditStore) Record(context.Context, audit.Entry) error { return f.err }

func TestCatalogAdminRoutes_AuditFailureRollsBack(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := catalog.NewMemoryRepositoryWithAudit(failingAuditStore{err: assert.AnError})
	svc := catalog.NewService(repo)
	_, err := svc.CreateModAudited(context.Background(), &model.ModDetails{
		ID: "rollback-mod", Name: "R", Author: "A",
	}, &audit.Entry{ActorType: "api_key", Action: "mod.create", TargetType: "mod", TargetID: "rollback-mod"})
	require.Error(t, err)
	_, err = svc.GetModDetails("rollback-mod")
	assert.Error(t, err)
}

func TestCatalogAdminRoutes_ApproveAndSuspendAndPublicFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auditStore := audit.NewMemoryStore()
	repo := catalog.NewMemoryRepositoryWithAudit(auditStore)
	svc := catalog.NewService(repo)

	authStore := auth.NewMemoryStore()
	tokens, err := auth.NewTokenManager(make([]byte, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{Store: authStore, Tokens: tokens})
	require.NoError(t, err)

	adminTok, err := authSvc.CreateAnonymous(context.Background(), "cli", "127.0.0.1")
	require.NoError(t, err)
	adminPAT, prefix, hash, err := auth.GeneratePAT()
	require.NoError(t, err)
	authStore.AddAPIKey(auth.APIKey{
		ID:        "key-admin",
		AccountID: adminTok.AccountID,
		Name:      "admin",
		KeyPrefix: prefix,
		KeyHash:   hash,
		Scopes:    []string{"admin:*"},
	})
	scopedPAT, sPrefix, sHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	scopedMod := "other-mod"
	authStore.AddAPIKey(auth.APIKey{
		ID:         "key-scoped",
		AccountID:  adminTok.AccountID,
		Name:       "scoped",
		KeyPrefix:  sPrefix,
		KeyHash:    sHash,
		Scopes:     []string{"mods:write"},
		ModIDScope: &scopedMod,
	})

	_, err = repo.CreateMod(&model.ModDetails{
		ID:     "pending-mod",
		Name:   "Pending Mod",
		Author: "Dev",
		Status: model.StatusPendingReview,
	})
	require.NoError(t, err)

	// Pending mod is excluded from public GetModIds, visible in admin ListMods.
	pubIDs, _, err := svc.GetModIds("", 20)
	require.NoError(t, err)
	assert.Empty(t, pubIDs)
	adminMods, _, err := svc.ListMods("", 20)
	require.NoError(t, err)
	assert.Len(t, adminMods, 1)

	r := gin.New()
	admin := r.Group("/admin", authhttp.RequireAuth(authSvc))
	RegisterAdminRoutes(admin, svc, nil, auditStore, "salt")

	doJSON := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.MarshalWrite(&buf, body))
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Scoped key cannot approve/suspend another mod.
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodPost, "/admin/mods/pending-mod/approve", scopedPAT, nil).Code)
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodPost, "/admin/mods/pending-mod/suspend", scopedPAT, nil).Code)

	// Invalid source_repo rejected.
	badRepo := "not-a-repo"
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodPost, "/admin/mods/pending-mod/approve", adminPAT, rest.AdminApproveModRequest{
		SourceRepo: &badRepo,
	}).Code)

	// Approve pending-mod with normalized source_repo and ref pattern.
	srcRepo := "https://github.com/Owner/Repo.git"
	refPat := "refs/tags/v*"
	rec := doJSON(http.MethodPost, "/admin/mods/pending-mod/approve", adminPAT, rest.AdminApproveModRequest{
		SourceRepo:            &srcRepo,
		AllowedOIDCRefPattern: &refPat,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var approved rest.AdminMod
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &approved))
	assert.Equal(t, model.StatusPublished, approved.Status)
	require.NotNil(t, approved.SourceRepo)
	assert.Equal(t, "owner/repo", *approved.SourceRepo)
	require.NotNil(t, approved.AllowedOIDCRefPattern)
	assert.Equal(t, "refs/tags/v*", *approved.AllowedOIDCRefPattern)
	require.NotNil(t, approved.ApprovedAt)
	require.NotNil(t, approved.ApprovedByAccountID)
	assert.Equal(t, adminTok.AccountID, *approved.ApprovedByAccountID)

	// Approved mod now appears in public GetModIds.
	pubIDs, _, err = svc.GetModIds("", 20)
	require.NoError(t, err)
	assert.Equal(t, []string{"pending-mod"}, pubIDs)

	// Suspend mod with reason.
	rec = doJSON(http.MethodPost, "/admin/mods/pending-mod/suspend", adminPAT, rest.AdminSuspendModRequest{
		Reason: "security incident",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var suspended rest.AdminMod
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &suspended))
	assert.Equal(t, model.StatusSuspended, suspended.Status)
	require.NotNil(t, suspended.SuspendedAt)
	require.NotNil(t, suspended.SuspendedReason)
	assert.Equal(t, "security incident", *suspended.SuspendedReason)

	// Suspended mod is excluded from public GetModIds again.
	pubIDs, _, err = svc.GetModIds("", 20)
	require.NoError(t, err)
	assert.Empty(t, pubIDs)

	// Re-approve clears suspended fields.
	rec = doJSON(http.MethodPost, "/admin/mods/pending-mod/approve", adminPAT, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reapproved rest.AdminMod
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reapproved))
	assert.Equal(t, model.StatusPublished, reapproved.Status)
	assert.Nil(t, reapproved.SuspendedAt)
	assert.Nil(t, reapproved.SuspendedReason)

	// Verify audit logs recorded.
	logs, err := auditStore.List(context.Background(), audit.ListFilter{Limit: 10})
	require.NoError(t, err)
	assert.Len(t, logs, 3)
}
