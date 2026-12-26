package httpapi

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
)

type fakeOIDCVerifier struct {
	claims *auth.OIDCClaims
	err    error
}

func (f *fakeOIDCVerifier) Verify(context.Context, string) (*auth.OIDCClaims, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.claims, nil
}

type fakeFileVerifier struct {
	sha  string
	size int64
	err  error
}

func (f *fakeFileVerifier) VerifyExternalFile(_ context.Context, rawURL, expectedSHA string) (*catalog.VerifiedFile, error) {
	if f.err != nil {
		return nil, f.err
	}
	if expectedSHA != "" && expectedSHA != f.sha {
		return nil, catalog.ErrSHA256Mismatch
	}
	return &catalog.VerifiedFile{
		URL:      rawURL,
		Filename: "mod.dll",
		Size:     f.size,
		SHA256:   f.sha,
	}, nil
}

func (f *fakeFileVerifier) ValidateThumbnailURL(string) error { return nil }

func newTestPublisherRouter(t *testing.T, oidc auth.OIDCVerifier) (*gin.Engine, *catalog.MemoryRepository, *audit.MemoryStore) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	audits := audit.NewMemoryStore()
	repo := catalog.NewMemoryRepositoryWithAudit(audits)
	cat := catalog.NewService(repo)
	r := gin.New()
	api := r.Group("/v2")
	RegisterPublisherRoutes(api, PublisherRouteDeps{
		Catalog: cat,
		Verifier: &fakeFileVerifier{
			sha:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			size: 1234,
		},
		OIDC:       oidc,
		IPHashSalt: "test-salt",
	})
	return r, repo, audits
}

func postJSON(r *gin.Engine, path, token string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPublisherRoutes_PublishAndYankSuccess(t *testing.T) {
	sourceRepo := "https://github.com/Ikafly144/ExampleMod.git"
	oidc := &fakeOIDCVerifier{
		claims: &auth.OIDCClaims{
			Repository:     "ikafly144/examplemod",
			Ref:            "refs/tags/v1.0.0",
			SHA:            "abc123",
			Actor:          "bot",
			JobWorkflowRef: "ikafly144/examplemod/.github/workflows/release.yml@refs/tags/v1.0.0",
			RunID:          "99",
		},
	}
	r, repo, audits := newTestPublisherRouter(t, oidc)
	_, err := repo.CreateMod(&model.ModDetails{
		ID:          "example-mod",
		Name:        "Example",
		Description: "Desc",
		Author:      "Author",
		Status:      model.StatusPublished,
		SourceRepo:  &sourceRepo,
	})
	require.NoError(t, err)

	req := rest.AdminCreateModVersionRequest{
		VersionID: "v1.0.0",
		SetLatest: true,
		Files: []rest.AdminModVersionFileInput{{
			Filename:       "Example.dll",
			ContentType:    restmodel.ContentTypePluginDll,
			ExpectedSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Downloads:      []string{"https://github.com/ikafly144/examplemod/releases/download/v1.0.0/Example.dll"},
		}},
		Features: map[string]any{"custom_flag": true},
	}
	w := postJSON(r, "/v2/publisher/mods/example-mod/versions", "oidc-jwt", req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var created rest.AdminModVersion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, "v1.0.0", created.VersionID)
	assert.Equal(t, model.StatusPublished, created.Status)

	// Duplicate version returns 409
	wDup := postJSON(r, "/v2/publisher/mods/example-mod/versions", "oidc-jwt", req)
	assert.Equal(t, http.StatusConflict, wDup.Code)

	// Yank succeeds
	wYank := postJSON(r, "/v2/publisher/mods/example-mod/versions/v1.0.0/yank", "oidc-jwt", nil)
	require.Equal(t, http.StatusOK, wYank.Code, wYank.Body.String())
	var yanked rest.AdminModVersion
	require.NoError(t, json.Unmarshal(wYank.Body.Bytes(), &yanked))
	assert.Equal(t, model.StatusYanked, yanked.Status)

	logs, err := audits.List(context.Background(), audit.ListFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, logs, 2)
	assert.Equal(t, "github_oidc", logs[0].ActorType)
	assert.Equal(t, "github_oidc", logs[1].ActorType)
}

func TestPublisherRoutes_SecurityRejections(t *testing.T) {
	// 503 when OIDC unconfigured
	rNil, _, _ := newTestPublisherRouter(t, nil)
	assert.Equal(t, http.StatusServiceUnavailable, postJSON(rNil, "/v2/publisher/mods/m1/versions", "tok", nil).Code)

	sourceRepo := "owner/repo"
	pattern := "refs/tags/v*"
	oidc := &fakeOIDCVerifier{
		claims: &auth.OIDCClaims{
			Repository: "owner/repo",
			Ref:        "refs/tags/v1.0.0",
		},
	}
	r, repo, _ := newTestPublisherRouter(t, oidc)
	_, err := repo.CreateMod(&model.ModDetails{
		ID:                    "m-ok",
		Name:                  "OK",
		Author:                "A",
		Status:                model.StatusPublished,
		SourceRepo:            &sourceRepo,
		AllowedOIDCRefPattern: &pattern,
	})
	require.NoError(t, err)
	_, err = repo.CreateMod(&model.ModDetails{
		ID:         "m-pending",
		Name:       "Pending",
		Author:     "A",
		Status:     model.StatusPendingReview,
		SourceRepo: &sourceRepo,
	})
	require.NoError(t, err)
	_, err = repo.CreateMod(&model.ModDetails{
		ID:         "m-suspended",
		Name:       "Suspended",
		Author:     "A",
		Status:     model.StatusSuspended,
		SourceRepo: &sourceRepo,
	})
	require.NoError(t, err)
	_, err = repo.CreateMod(&model.ModDetails{
		ID:     "m-norepo",
		Name:   "NoRepo",
		Author: "A",
		Status: model.StatusPublished,
	})
	require.NoError(t, err)

	// Missing Bearer token -> 401
	assert.Equal(t, http.StatusUnauthorized, postJSON(r, "/v2/publisher/mods/m-ok/versions", "", nil).Code)

	// Invalid token -> 401
	oidc.err = auth.ErrOIDCInvalidToken
	assert.Equal(t, http.StatusUnauthorized, postJSON(r, "/v2/publisher/mods/m-ok/versions", "bad", nil).Code)
	oidc.err = nil

	// Pending / suspended / missing source_repo -> 403
	assert.Equal(t, http.StatusForbidden, postJSON(r, "/v2/publisher/mods/m-pending/versions", "ok", nil).Code)
	assert.Equal(t, http.StatusForbidden, postJSON(r, "/v2/publisher/mods/m-suspended/versions", "ok", nil).Code)
	assert.Equal(t, http.StatusForbidden, postJSON(r, "/v2/publisher/mods/m-norepo/versions", "ok", nil).Code)

	// Wrong repository -> 403
	oidc.claims.Repository = "attacker/repo"
	assert.Equal(t, http.StatusForbidden, postJSON(r, "/v2/publisher/mods/m-ok/versions", "ok", nil).Code)
	oidc.claims.Repository = "owner/repo"

	// Wrong ref -> 403
	oidc.claims.Ref = "refs/heads/main"
	assert.Equal(t, http.StatusForbidden, postJSON(r, "/v2/publisher/mods/m-ok/versions", "ok", nil).Code)
	oidc.claims.Ref = "refs/tags/v1.0.0"

	// Privileged features blocked (even false) -> 403
	for _, feat := range []string{"direct_join", "proximity_voice", " DIRECT_JOIN "} {
		w := postJSON(r, "/v2/publisher/mods/m-ok/versions", "ok", rest.AdminCreateModVersionRequest{
			VersionID: "v1.0.0",
			Features:  map[string]any{feat: false},
		})
		assert.Equal(t, http.StatusForbidden, w.Code, "feature=%q body=%s", feat, w.Body.String())
	}

	// Cross-repo GitHub download URL -> 400
	wCross := postJSON(r, "/v2/publisher/mods/m-ok/versions", "ok", rest.AdminCreateModVersionRequest{
		VersionID: "v1.0.0",
		Files: []rest.AdminModVersionFileInput{{
			Filename:    "evil.dll",
			ContentType: restmodel.ContentTypePluginDll,
			Downloads:   []string{"https://github.com/other/repo/releases/download/v1.0.0/evil.dll"},
		}},
	})
	assert.Equal(t, http.StatusBadRequest, wCross.Code, wCross.Body.String())

	// Hosts where repository ownership cannot be verified -> 400
	for _, u := range []string{
		"https://gist.githubusercontent.com/attacker/123/raw/evil.dll",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
	} {
		wHost := postJSON(r, "/v2/publisher/mods/m-ok/versions", "ok", rest.AdminCreateModVersionRequest{
			VersionID: "v1.0.0",
			Files: []rest.AdminModVersionFileInput{{
				Filename:    "evil.dll",
				ContentType: restmodel.ContentTypePluginDll,
				Downloads:   []string{u},
			}},
		})
		assert.Equal(t, http.StatusBadRequest, wHost.Code, "url=%s body=%s", u, wHost.Body.String())
	}
}

func TestPublisherRoutes_YankMatchesExternalVersionIDOnly(t *testing.T) {
	sourceRepo := "owner/repo"
	oidc := &fakeOIDCVerifier{
		claims: &auth.OIDCClaims{
			Repository: "owner/repo",
			Ref:        "refs/tags/v1.0.0",
		},
	}
	r, repo, _ := newTestPublisherRouter(t, oidc)
	_, err := repo.CreateMod(&model.ModDetails{
		ID:         "m-yank",
		Name:       "Yank",
		Author:     "A",
		Status:     model.StatusPublished,
		SourceRepo: &sourceRepo,
	})
	require.NoError(t, err)

	// First version has internal ID "internal-id-1" and external VersionID "v1.0.0".
	_, err = repo.CreateModVersion("m-yank", &model.ModVersionDetails{
		ID:        "internal-id-1",
		VersionID: "v1.0.0",
	})
	require.NoError(t, err)
	// Second version intentionally sets external VersionID equal to the first version's internal ID.
	_, err = repo.CreateModVersion("m-yank", &model.ModVersionDetails{
		ID:        "internal-id-2",
		VersionID: "internal-id-1",
	})
	require.NoError(t, err)

	// Yanking "internal-id-1" must yank ONLY the version whose external VersionID == "internal-id-1".
	w := postJSON(r, "/v2/publisher/mods/m-yank/versions/internal-id-1/yank", "ok", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	v1, err := repo.GetModVersionDetails("m-yank", "v1.0.0")
	require.NoError(t, err)
	v2, err := repo.GetModVersionDetails("m-yank", "internal-id-1")
	require.NoError(t, err)
	assert.Equal(t, model.StatusPublished, v1.Status)
	assert.Equal(t, model.StatusYanked, v2.Status)

	// Publisher yank by internal ID (when no external version_id matches) must return 404.
	assert.Equal(t, http.StatusNotFound, postJSON(r, "/v2/publisher/mods/m-yank/versions/internal-id-2/yank", "ok", nil).Code)
}

func TestPublisherRoutes_ReauthorizesInsideTransaction(t *testing.T) {
	sourceRepo := "owner/repo"
	oidc := &fakeOIDCVerifier{
		claims: &auth.OIDCClaims{
			Repository: "owner/repo",
			Ref:        "refs/tags/v1.0.0",
		},
	}
	r, repo, _ := newTestPublisherRouter(t, oidc)
	_, err := repo.CreateMod(&model.ModDetails{
		ID:         "m-race",
		Name:       "Race",
		Author:     "A",
		Status:     model.StatusPublished,
		SourceRepo: &sourceRepo,
	})
	require.NoError(t, err)

	// Simulate source_repo being changed right inside the write authorization window.
	other := "new-owner/new-repo"
	require.NoError(t, repo.UpdateModFields("m-race", map[string]any{"source_repo": other}))
	w := postJSON(r, "/v2/publisher/mods/m-race/versions", "ok", rest.AdminCreateModVersionRequest{
		VersionID: "v1.0.0",
	})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// Also verify CreateModVersionAuthorized rejects directly when called after status flip.
	cat := catalog.NewService(repo)
	_, err = cat.CreateModVersionAuthorized(
		context.Background(),
		"m-race",
		&model.ModVersionDetails{ID: "ver-race", VersionID: "v2.0.0"},
		false,
		nil,
		func(mod *model.ModDetails) error {
			_, authErr := checkPublisherModAuth(mod, "owner/repo", "refs/tags/v2.0.0")
			return authErr
		},
	)
	var forbErr publisherForbiddenError
	assert.ErrorAs(t, err, &forbErr)
}
