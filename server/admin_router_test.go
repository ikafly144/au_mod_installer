package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/roomlegacy"
)

func TestAdminRouter_IsolationRBACAndAudit(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	auditStore := audit.NewMemoryStore()
	authStore := auth.NewMemoryStoreWithAudit(auditStore)
	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x11}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:  authStore,
		Tokens: tokens,
		Now:    func() time.Time { return now },
	})
	require.NoError(t, err)

	flagsStore := flags.NewMemoryStoreWithAudit(auditStore)
	flagsStore.SeedDefaults()
	vk := valkey.NewMemoryStore()
	flagsSvc := flags.NewService(flagsStore, vk)
	catSvc := catalog.NewService(catalog.NewMemoryRepositoryWithAudit(auditStore))

	rooms := roomlegacy.NewService()
	defer rooms.Close()

	// Public router must NOT expose /api/v2/admin/*.
	mounts, err := ParseAPISchemas("v1,v2")
	require.NoError(t, err)
	publicHandler, err := newRouter(RouterDeps{
		Catalog:     catSvc,
		Rooms:       rooms,
		VersionInfo: staticVersionInfoProvider{},
		Auth:        authSvc,
		Flags:       flagsSvc,
	}, RouterConfig{PathPrefix: "/api", Mounts: mounts})
	require.NoError(t, err)

	adminHandler := newAdminRouter(AdminRouterDeps{
		Auth:       authSvc,
		Catalog:    catSvc,
		Flags:      flagsSvc,
		Audit:      auditStore,
		IPHashSalt: "test-salt",
	}, AdminRouterConfig{PathPrefix: "/api"})

	pubRec := httptest.NewRecorder()
	publicHandler.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, "/api/v2/admin/flags", nil))
	assert.Equal(t, http.StatusNotFound, pubRec.Code)

	// Unauthenticated request to Admin router -> 401.
	rec := httptest.NewRecorder()
	adminHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/admin/flags", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// Anonymous user JWT -> 403.
	anon, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "198.51.100.1")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/v2/admin/flags", nil)
	req.Header.Set("Authorization", "Bearer "+anon.AccessToken)
	rec = httptest.NewRecorder()
	adminHandler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Seed admin PAT and read-only mods PAT.
	adminAcc := auth.Account{ID: "acc-admin", Role: auth.RoleAdmin, Status: auth.StatusActive, BucketSeed: "seed-a", CreatedAt: now, LastSeenAt: now}
	authStore.AddAccount(adminAcc)
	adminPAT, aPrefix, aHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	authStore.AddAPIKey(auth.APIKey{
		ID:        "key-admin",
		AccountID: adminAcc.ID,
		Name:      "bootstrap-admin",
		KeyPrefix: aPrefix,
		KeyHash:   aHash,
		Scopes:    []string{"admin:*"},
		CreatedAt: now,
	})

	roPAT, rPrefix, rHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	authStore.AddAPIKey(auth.APIKey{
		ID:        "key-ro",
		AccountID: adminAcc.ID,
		Name:      "readonly-mods",
		KeyPrefix: rPrefix,
		KeyHash:   rHash,
		Scopes:    []string{"mods:read"},
		CreatedAt: now,
	})

	doJSON := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.MarshalWrite(&buf, body))
		}
		rq := httptest.NewRequest(method, path, &buf)
		rq.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			rq.Header.Set("Content-Type", "application/json")
		}
		rs := httptest.NewRecorder()
		adminHandler.ServeHTTP(rs, rq)
		return rs
	}

	// Read-only mods PAT cannot read flags or mint admin keys.
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodGet, "/api/v2/admin/flags", roPAT, nil).Code)
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodPost, "/api/v2/admin/api-keys", roPAT, restcommon.AdminCreateAPIKeyRequest{
		AccountID: adminAcc.ID,
		Name:      "esc",
		Scopes:    []string{"admin:*"},
	}).Code)

	// Non-admin apikeys:write PAT cannot mint keys for another account or escape its ModIDScope.
	scopedMod := "mod-a"
	keyMgrPAT, kmPrefix, kmHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	authStore.AddAPIKey(auth.APIKey{
		ID:         "key-mgr",
		AccountID:  adminAcc.ID,
		Name:       "scoped-key-mgr",
		KeyPrefix:  kmPrefix,
		KeyHash:    kmHash,
		Scopes:     []string{"apikeys:write", "mods:read"},
		ModIDScope: &scopedMod,
		CreatedAt:  now,
	})
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodPost, "/api/v2/admin/api-keys", keyMgrPAT, restcommon.AdminCreateAPIKeyRequest{
		AccountID: anon.AccountID,
		Name:      "cross-acc",
		Scopes:    []string{"mods:read"},
	}).Code)
	assert.Equal(t, http.StatusForbidden, doJSON(http.MethodPost, "/api/v2/admin/api-keys", keyMgrPAT, restcommon.AdminCreateAPIKeyRequest{
		AccountID: adminAcc.ID,
		Name:      "unscoped-esc",
		Scopes:    []string{"mods:read"},
	}).Code)

	// Admin PAT updates a flag and adds an override; Valkey cache is invalidated immediately.
	_, _, err = flagsSvc.EvaluateAll(context.Background(), &adminAcc, "v2.0.0")
	require.NoError(t, err)

	putRec := doJSON(http.MethodPut, "/api/v2/admin/flags/"+restcommon.FlagProximityVoiceHostEnabled, adminPAT, restcommon.AdminUpsertFlagRequest{
		Enabled:        true,
		Salt:           "pv-host-v1",
		DefaultVariant: "off",
		Variants: map[string]restcommon.AdminFlagVariant{
			"off": {Enabled: false},
			"on":  {Enabled: true, Payload: map[string]any{"max_active_vc_rooms": float64(25)}},
		},
		Rules: []restcommon.AdminFlagRule{{RolloutBPS: 10000, Variant: "on"}},
	})
	require.Equal(t, http.StatusOK, putRec.Code)

	ev, err := flagsSvc.EvaluateOne(context.Background(), &adminAcc, restcommon.FlagProximityVoiceHostEnabled, "v2.0.0")
	require.NoError(t, err)
	assert.True(t, ev.Enabled)

	ovRec := doJSON(http.MethodPost, "/api/v2/admin/flags/"+restcommon.FlagProximityVoiceHostEnabled+"/overrides", adminPAT, restcommon.AdminUpsertFlagOverrideRequest{
		TargetType: "account_id",
		TargetID:   anon.AccountID,
		Variant:    "off",
		Reason:     "test override",
	})
	require.Equal(t, http.StatusCreated, ovRec.Code)

	// Mint and revoke a scoped API key; plaintext token must not appear in list or audit logs.
	keyRec := doJSON(http.MethodPost, "/api/v2/admin/api-keys", adminPAT, restcommon.AdminCreateAPIKeyRequest{
		AccountID: adminAcc.ID,
		Name:      "sync-bot",
		Scopes:    []string{"mods:read", "mods:write"},
	})
	require.Equal(t, http.StatusCreated, keyRec.Code)
	var createdKey restcommon.AdminCreateAPIKeyResponse
	require.NoError(t, json.Unmarshal(keyRec.Body.Bytes(), &createdKey))
	assert.NotEmpty(t, createdKey.Token)
	assert.Equal(t, createdKey.Token[:12], createdKey.APIKey.KeyPrefix)

	listKeysRec := doJSON(http.MethodGet, "/api/v2/admin/api-keys", adminPAT, nil)
	require.Equal(t, http.StatusOK, listKeysRec.Code)
	assert.NotContains(t, listKeysRec.Body.String(), createdKey.Token)

	// Invalid non-UUID key_id on DELETE returns 400 (not 500).
	assert.Equal(t, http.StatusBadRequest, doJSON(http.MethodDelete, "/api/v2/admin/api-keys/not-a-uuid", adminPAT, nil).Code)

	// Revoke key -> subsequent request with that PAT returns 401.
	assert.Equal(t, http.StatusNoContent, doJSON(http.MethodDelete, "/api/v2/admin/api-keys/"+createdKey.APIKey.ID, adminPAT, nil).Code)
	assert.Equal(t, http.StatusUnauthorized, doJSON(http.MethodGet, "/api/v2/admin/mods", createdKey.Token, nil).Code)

	// Audit log contains mutation entries and never contains the plaintext PAT.
	auditRec := doJSON(http.MethodGet, "/api/v2/admin/audit-logs?limit=20", adminPAT, nil)
	require.Equal(t, http.StatusOK, auditRec.Code)
	assert.NotContains(t, auditRec.Body.String(), createdKey.Token)
	var auditResp restcommon.AdminAuditLogsResponse
	require.NoError(t, json.Unmarshal(auditRec.Body.Bytes(), &auditResp))
	assert.GreaterOrEqual(t, len(auditResp.Entries), 4)
}

func TestAdminRouter_PathPrefixTrailingSlashRedirect(t *testing.T) {
	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x12}, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:  auth.NewMemoryStore(),
		Tokens: tokens,
	})
	require.NoError(t, err)

	handler := newAdminRouter(AdminRouterDeps{
		Auth:    authSvc,
		Catalog: catalog.NewService(catalog.NewMemoryRepository()),
	}, AdminRouterConfig{PathPrefix: "/api"})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/admin/mods/", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/v2/admin/mods", rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health/", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/health", rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/admin/mods", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api2/health", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/admin/mods/", nil)
	req.Header.Set("X-Forwarded-Prefix", "/evil")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/api/v2/admin/mods", rec.Header().Get("Location"))
}
