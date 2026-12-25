package httpapi

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func newTestAuthEnv(t *testing.T) (*auth.Service, *auth.MemoryStore, *audit.MemoryStore, *auth.TokenManager, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	auditStore := audit.NewMemoryStore()
	store := auth.NewMemoryStoreWithAudit(auditStore)
	vkStore := valkey.NewMemoryStore()
	vkStore.SetClock(func() time.Time { return now })

	tokens, err := auth.NewTokenManager(bytes.Repeat([]byte{0x7a}, 32), 20*time.Minute)
	require.NoError(t, err)

	svc, err := auth.NewService(auth.ServiceOptions{
		Store:      store,
		Tokens:     tokens,
		Limiter:    ratelimit.New(vkStore),
		IPHashSalt: "test-salt",
		RefreshTTL: 90 * 24 * time.Hour,
		Now:        func() time.Time { return now },
	})
	require.NoError(t, err)
	return svc, store, auditStore, tokens, &now
}

func newTestAuthRouter(svc *auth.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v2 := r.Group("/v2")
	RegisterPublicRoutes(v2, svc)
	v2.GET("/opt", OptionalAuth(svc), func(ctx *gin.Context) {
		p, ok := PrincipalFromContext(ctx)
		if !ok {
			ctx.JSON(http.StatusOK, gin.H{"authenticated": false})
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"authenticated": true, "account_id": p.AccountID})
	})
	v2.GET("/admin-only", RequireAuth(svc), RequireScope("mods:write"), func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return r
}

func TestAuth_AnonymousAndGetMe(t *testing.T) {
	svc, _, _, _, _ := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	req := httptest.NewRequest(http.MethodPost, "/v2/auth/anonymous", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var tok rest.AuthTokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tok))
	assert.NotEmpty(t, tok.AccountID)
	assert.Equal(t, auth.RoleUser, tok.Role)
	assert.NotEmpty(t, tok.AccessToken)
	assert.Contains(t, tok.RefreshToken, auth.RefreshTokenPrefix)

	meReq := httptest.NewRequest(http.MethodGet, "/v2/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	meRec := httptest.NewRecorder()
	router.ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)

	var me rest.AuthMeResponse
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &me))
	assert.Equal(t, tok.AccountID, me.AccountID)
	assert.Equal(t, auth.StatusActive, me.Status)
	assert.Empty(t, me.Providers)

	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/v2/auth/me", nil))
	assert.Equal(t, http.StatusUnauthorized, unauthRec.Code)
}

func TestAuth_RefreshReuseDetectionHTTP(t *testing.T) {
	svc, store, auditStore, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	initial, err := svc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.10")
	require.NoError(t, err)
	assert.Equal(t, 1, store.ActiveSessionCount(initial.AccountID))

	*now = now.Add(time.Minute)
	rotated, err := svc.Refresh(context.Background(), initial.RefreshToken, "", "v2.0.0", "203.0.113.10")
	require.NoError(t, err)
	assert.NotEqual(t, initial.RefreshToken, rotated.RefreshToken)
	assert.Equal(t, initial.AccountID, rotated.AccountID)
	assert.Equal(t, 1, store.ActiveSessionCount(initial.AccountID))

	reuseBody, err := json.Marshal(rest.AuthRefreshRequest{RefreshToken: initial.RefreshToken})
	require.NoError(t, err)
	reuseReq := httptest.NewRequest(http.MethodPost, "/v2/auth/refresh", bytes.NewReader(reuseBody))
	reuseRec := httptest.NewRecorder()
	router.ServeHTTP(reuseRec, reuseReq)
	assert.Equal(t, http.StatusUnauthorized, reuseRec.Code)

	var apiErr rest.APIErrorResponse
	require.NoError(t, json.Unmarshal(reuseRec.Body.Bytes(), &apiErr))
	assert.Equal(t, rest.ErrorCodeTokenReuseDetected, apiErr.Code)
	assert.Equal(t, 0, store.ActiveSessionCount(initial.AccountID))

	logs, err := auditStore.List(context.Background(), audit.ListFilter{Action: "auth.token_reuse_detected"})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	assert.Equal(t, initial.AccountID, logs[0].TargetID)
}

func TestAuth_RateLimitAndInvalidRotationIDHTTP(t *testing.T) {
	svc, _, _, _, _ := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	for i := range 5 {
		req := httptest.NewRequest(http.MethodPost, "/v2/auth/anonymous", nil)
		req.RemoteAddr = "198.51.100.7:1234"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "attempt %d", i+1)
	}
	req := httptest.NewRequest(http.MethodPost, "/v2/auth/anonymous", nil)
	req.RemoteAddr = "198.51.100.7:1234"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)

	initial, err := svc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.10")
	require.NoError(t, err)
	badBody, err := json.Marshal(rest.AuthRefreshRequest{RefreshToken: initial.RefreshToken, RotationID: "short"})
	require.NoError(t, err)
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/v2/auth/refresh", bytes.NewReader(badBody)))
	assert.Equal(t, http.StatusBadRequest, badRec.Code)
}

func TestAuth_PATScopesAndMiddleware(t *testing.T) {
	svc, store, _, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	store.AddAccount(auth.Account{ID: "admin-1", Role: auth.RoleAdmin, Status: auth.StatusActive, CreatedAt: *now})
	adminPlain, adminPrefix, adminHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{ID: "k-admin", AccountID: "admin-1", KeyPrefix: adminPrefix, KeyHash: adminHash, Scopes: []string{"admin:*"}, CreatedAt: *now})

	limitedPlain, limitedPrefix, limitedHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{ID: "k-limited", AccountID: "admin-1", KeyPrefix: limitedPrefix, KeyHash: limitedHash, Scopes: []string{"flags:read"}, CreatedAt: *now})

	expiredAt := now.Add(-time.Minute)
	expPlain, expPrefix, expHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{ID: "k-exp", AccountID: "admin-1", KeyPrefix: expPrefix, KeyHash: expHash, Scopes: []string{"admin:*"}, ExpiresAt: &expiredAt, CreatedAt: *now})

	revokedAt := *now
	revPlain, revPrefix, revHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{ID: "k-rev", AccountID: "admin-1", KeyPrefix: revPrefix, KeyHash: revHash, Scopes: []string{"admin:*"}, RevokedAt: &revokedAt, CreatedAt: *now})

	req := httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+adminPlain)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+limitedPlain)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	for _, tok := range []string{expPlain, revPlain} {
		req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}

	optRec := httptest.NewRecorder()
	router.ServeHTTP(optRec, httptest.NewRequest(http.MethodGet, "/v2/opt", nil))
	assert.Equal(t, http.StatusOK, optRec.Code)
	assert.Contains(t, optRec.Body.String(), `"authenticated":false`)

	badOptReq := httptest.NewRequest(http.MethodGet, "/v2/opt", nil)
	badOptReq.Header.Set("Authorization", "Basic abc")
	badOptRec := httptest.NewRecorder()
	router.ServeHTTP(badOptRec, badOptReq)
	assert.Equal(t, http.StatusUnauthorized, badOptRec.Code)

	goodOptReq := httptest.NewRequest(http.MethodGet, "/v2/opt", nil)
	goodOptReq.Header.Set("Authorization", "Bearer "+adminPlain)
	goodOptRec := httptest.NewRecorder()
	router.ServeHTTP(goodOptRec, goodOptReq)
	assert.Equal(t, http.StatusOK, goodOptRec.Code)
	assert.Contains(t, goodOptRec.Body.String(), `"authenticated":true`)
}

func TestAuth_JWTScopesAdminVsUserVsLimitedPAT(t *testing.T) {
	svc, store, _, tokens, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	store.AddAccount(auth.Account{ID: "admin-jwt", Role: auth.RoleAdmin, Status: auth.StatusActive, CreatedAt: *now})
	store.AddAccount(auth.Account{ID: "user-jwt", Role: auth.RoleUser, Status: auth.StatusActive, CreatedAt: *now})

	adminJWT, _, err := tokens.SignAccessToken("admin-jwt", auth.RoleAdmin, 1, *now)
	require.NoError(t, err)
	userJWT, _, err := tokens.SignAccessToken("user-jwt", auth.RoleUser, 1, *now)
	require.NoError(t, err)

	limitedPlain, limitedPrefix, limitedHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:        "k-admin-limited",
		AccountID: "admin-jwt",
		KeyPrefix: limitedPrefix,
		KeyHash:   limitedHash,
		Scopes:    []string{"flags:read"},
		CreatedAt: *now,
	})

	req := httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+adminJWT)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+userJWT)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+limitedPlain)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestAdminAPIKeys_AuthorizationOwnershipAndModScope(t *testing.T) {
	svc, store, auditStore, tokens, now := newTestAuthEnv(t)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	admin := router.Group("/v2/admin", RequireAuth(svc))
	RegisterAdminRoutes(admin, svc, auditStore, "test-salt")

	store.AddAccount(auth.Account{ID: "acc-admin", Role: auth.RoleAdmin, Status: auth.StatusActive, CreatedAt: *now})
	store.AddAccount(auth.Account{ID: "acc-alice", Role: auth.RoleUser, Status: auth.StatusActive, CreatedAt: *now})
	store.AddAccount(auth.Account{ID: "acc-bob", Role: auth.RoleUser, Status: auth.StatusActive, CreatedAt: *now})

	modA := "mod-a"
	modB := "mod-b"

	aliceModAPlain, aliceModAPrefix, aliceModAHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:         "01950000-0000-7000-8000-000000000001",
		AccountID:  "acc-alice",
		Name:       "alice-mod-a",
		KeyPrefix:  aliceModAPrefix,
		KeyHash:    aliceModAHash,
		Scopes:     []string{"apikeys:read", "apikeys:write"},
		ModIDScope: &modA,
		CreatedAt:  *now,
	})
	_, aliceModBPrefix, aliceModBHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:         "01950000-0000-7000-8000-000000000002",
		AccountID:  "acc-alice",
		Name:       "alice-mod-b",
		KeyPrefix:  aliceModBPrefix,
		KeyHash:    aliceModBHash,
		Scopes:     []string{"apikeys:read"},
		ModIDScope: &modB,
		CreatedAt:  *now,
	})
	_, bobPrefix, bobHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:        "01950000-0000-7000-8000-000000000003",
		AccountID: "acc-bob",
		Name:      "bob-key",
		KeyPrefix: bobPrefix,
		KeyHash:   bobHash,
		Scopes:    []string{"apikeys:read"},
		CreatedAt: *now,
	})
	_, bobModAPrefix, bobModAHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:         "01950000-0000-7000-8000-000000000004",
		AccountID:  "acc-bob",
		Name:       "bob-mod-a",
		KeyPrefix:  bobModAPrefix,
		KeyHash:    bobModAHash,
		Scopes:     []string{"apikeys:read"},
		ModIDScope: &modA,
		CreatedAt:  *now,
	})
	scopedAdminPlain, scopedAdminPrefix, scopedAdminHash, err := auth.GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(auth.APIKey{
		ID:         "01950000-0000-7000-8000-000000000005",
		AccountID:  "acc-admin",
		Name:       "admin-mod-a",
		KeyPrefix:  scopedAdminPrefix,
		KeyHash:    scopedAdminHash,
		Scopes:     []string{"admin:*"},
		ModIDScope: &modA,
		CreatedAt:  *now,
	})

	// Mod-scoped Alice only sees her own mod-a key (not Bob's mod-a key, proving AccountID check independently).
	listReq := httptest.NewRequest(http.MethodGet, "/v2/admin/api-keys", nil)
	listReq.Header.Set("Authorization", "Bearer "+aliceModAPlain)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code)
	var listResp rest.AdminAPIKeysListResponse
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &listResp))
	require.Len(t, listResp.APIKeys, 1)
	assert.Equal(t, "01950000-0000-7000-8000-000000000001", listResp.APIKeys[0].ID)

	// Alice cannot revoke her own mod-b key, Bob's unscoped key, or Bob's same-scope mod-a key.
	for _, forbiddenID := range []string{
		"01950000-0000-7000-8000-000000000002",
		"01950000-0000-7000-8000-000000000003",
		"01950000-0000-7000-8000-000000000004",
	} {
		delReq := httptest.NewRequest(http.MethodDelete, "/v2/admin/api-keys/"+forbiddenID, nil)
		delReq.Header.Set("Authorization", "Bearer "+aliceModAPlain)
		delRec := httptest.NewRecorder()
		router.ServeHTTP(delRec, delReq)
		assert.Equal(t, http.StatusForbidden, delRec.Code)
	}

	// Mod-scoped admin:* PAT stays strictly restricted to mod-a across GET and DELETE.
	scopedAdminListReq := httptest.NewRequest(http.MethodGet, "/v2/admin/api-keys", nil)
	scopedAdminListReq.Header.Set("Authorization", "Bearer "+scopedAdminPlain)
	scopedAdminListRec := httptest.NewRecorder()
	router.ServeHTTP(scopedAdminListRec, scopedAdminListReq)
	require.Equal(t, http.StatusOK, scopedAdminListRec.Code)
	var scopedAdminListResp rest.AdminAPIKeysListResponse
	require.NoError(t, json.Unmarshal(scopedAdminListRec.Body.Bytes(), &scopedAdminListResp))
	assert.Len(t, scopedAdminListResp.APIKeys, 3)
	for _, k := range scopedAdminListResp.APIKeys {
		require.NotNil(t, k.ModIDScope)
		assert.Equal(t, modA, *k.ModIDScope)
	}
	for _, forbiddenID := range []string{
		"01950000-0000-7000-8000-000000000002",
		"01950000-0000-7000-8000-000000000003",
	} {
		delReq := httptest.NewRequest(http.MethodDelete, "/v2/admin/api-keys/"+forbiddenID, nil)
		delReq.Header.Set("Authorization", "Bearer "+scopedAdminPlain)
		delRec := httptest.NewRecorder()
		router.ServeHTTP(delRec, delReq)
		assert.Equal(t, http.StatusForbidden, delRec.Code)
	}
	scopedAdminPostBody := `{"name":"escape","scopes":["mods:read"],"mod_id_scope":"mod-b"}`
	scopedAdminPostReq := httptest.NewRequest(http.MethodPost, "/v2/admin/api-keys", bytes.NewBufferString(scopedAdminPostBody))
	scopedAdminPostReq.Header.Set("Authorization", "Bearer "+scopedAdminPlain)
	scopedAdminPostReq.Header.Set("Content-Type", "application/json")
	scopedAdminPostRec := httptest.NewRecorder()
	router.ServeHTTP(scopedAdminPostRec, scopedAdminPostReq)
	assert.Equal(t, http.StatusForbidden, scopedAdminPostRec.Code)

	// Unrestricted admin sees all keys and can revoke using an uppercase UUID.
	adminJWT, _, err := tokens.SignAccessToken("acc-admin", auth.RoleAdmin, 1, *now)
	require.NoError(t, err)
	adminListReq := httptest.NewRequest(http.MethodGet, "/v2/admin/api-keys", nil)
	adminListReq.Header.Set("Authorization", "Bearer "+adminJWT)
	adminListRec := httptest.NewRecorder()
	router.ServeHTTP(adminListRec, adminListReq)
	require.Equal(t, http.StatusOK, adminListRec.Code)
	var adminListResp rest.AdminAPIKeysListResponse
	require.NoError(t, json.Unmarshal(adminListRec.Body.Bytes(), &adminListResp))
	assert.Len(t, adminListResp.APIKeys, 5)

	adminDelReq := httptest.NewRequest(http.MethodDelete, "/v2/admin/api-keys/01950000-0000-7000-8000-000000000003", nil)
	adminDelReq.Header.Set("Authorization", "Bearer "+adminJWT)
	adminDelRec := httptest.NewRecorder()
	router.ServeHTTP(adminDelRec, adminDelReq)
	assert.Equal(t, http.StatusNoContent, adminDelRec.Code)

	// Uppercase hex characters in UUID still match canonical lowercase stored key IDs.
	store.AddAPIKey(auth.APIKey{
		ID:        "01950000-0000-7000-8000-abcdef000001",
		AccountID: "acc-bob",
		Name:      "bob-upper-test",
		KeyPrefix: "mus_uppe",
		KeyHash:   []byte("upper-hash"),
		Scopes:    []string{"apikeys:read"},
		CreatedAt: *now,
	})
	hexUpperDelReq := httptest.NewRequest(http.MethodDelete, "/v2/admin/api-keys/01950000-0000-7000-8000-ABCDEF000001", nil)
	hexUpperDelReq.Header.Set("Authorization", "Bearer "+adminJWT)
	hexUpperDelRec := httptest.NewRecorder()
	router.ServeHTTP(hexUpperDelRec, hexUpperDelReq)
	assert.Equal(t, http.StatusNoContent, hexUpperDelRec.Code)
}
