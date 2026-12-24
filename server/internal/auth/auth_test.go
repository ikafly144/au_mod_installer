package auth

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func newTestAuthEnv(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore, *valkey.MemoryStore, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	auditStore := audit.NewMemoryStore()
	store := NewMemoryStoreWithAudit(auditStore)
	vkStore := valkey.NewMemoryStore()
	vkStore.SetClock(func() time.Time { return now })

	tokens, err := NewTokenManager(bytes.Repeat([]byte{0x7a}, 32), 20*time.Minute)
	require.NoError(t, err)

	svc, err := NewService(ServiceOptions{
		Store:      store,
		Tokens:     tokens,
		Limiter:    ratelimit.New(vkStore),
		IPHashSalt: "test-salt",
		RefreshTTL: 90 * 24 * time.Hour,
		Now:        func() time.Time { return now },
	})
	require.NoError(t, err)
	return svc, store, auditStore, vkStore, &now
}

func newTestAuthRouter(svc *Service) *gin.Engine {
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

	// Empty body works for POST /auth/anonymous.
	req := httptest.NewRequest(http.MethodPost, "/v2/auth/anonymous", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var tok rest.AuthTokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tok))
	assert.NotEmpty(t, tok.AccountID)
	assert.Equal(t, RoleUser, tok.Role)
	assert.NotEmpty(t, tok.AccessToken)
	assert.Contains(t, tok.RefreshToken, RefreshTokenPrefix)

	// GET /auth/me succeeds with Bearer JWT.
	meReq := httptest.NewRequest(http.MethodGet, "/v2/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	meRec := httptest.NewRecorder()
	router.ServeHTTP(meRec, meReq)
	require.Equal(t, http.StatusOK, meRec.Code)

	var me rest.AuthMeResponse
	require.NoError(t, json.Unmarshal(meRec.Body.Bytes(), &me))
	assert.Equal(t, tok.AccountID, me.AccountID)
	assert.Equal(t, StatusActive, me.Status)
	assert.Empty(t, me.Providers)

	// GET /auth/me without auth returns 401.
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/v2/auth/me", nil))
	assert.Equal(t, http.StatusUnauthorized, unauthRec.Code)
}

func TestAuth_RefreshRotationAndReuseDetection(t *testing.T) {
	svc, store, auditStore, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	initial, err := svc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.10")
	require.NoError(t, err)
	assert.Equal(t, 1, store.ActiveSessionCount(initial.AccountID))

	// Valid rotation issues a new token pair and revokes the old session.
	*now = now.Add(time.Minute)
	rotated, err := svc.Refresh(context.Background(), initial.RefreshToken, "v2.0.0", "203.0.113.10")
	require.NoError(t, err)
	assert.NotEqual(t, initial.RefreshToken, rotated.RefreshToken)
	assert.Equal(t, initial.AccountID, rotated.AccountID)
	assert.Equal(t, 1, store.ActiveSessionCount(initial.AccountID))

	// Reusing the already-rotated token revokes ALL active sessions, returns 401 token_reuse_detected, and writes an audit log.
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

	// Even the rotated token is now revoked because reuse revoked the whole session family.
	_, err = svc.Refresh(context.Background(), rotated.RefreshToken, "v2.0.0", "203.0.113.10")
	assert.ErrorIs(t, err, ErrTokenReuseDetected)
}

func TestAuth_ExpirySuspendedAndRateLimit(t *testing.T) {
	svc, store, _, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	tok, err := svc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.1")
	require.NoError(t, err)

	// Expired refresh token is rejected.
	*now = now.Add(91 * 24 * time.Hour)
	_, err = svc.Refresh(context.Background(), tok.RefreshToken, "v2.0.0", "203.0.113.1")
	assert.ErrorIs(t, err, ErrTokenExpired)

	// Suspended account rejected across JWT and refresh.
	*now = now.Add(-90 * 24 * time.Hour)
	tok2, err := svc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.2")
	require.NoError(t, err)
	store.SetAccountStatus(tok2.AccountID, StatusSuspended)

	_, err = svc.AuthenticateBearer(context.Background(), tok2.AccessToken)
	assert.ErrorIs(t, err, ErrAccountSuspended)
	_, err = svc.Refresh(context.Background(), tok2.RefreshToken, "v2.0.0", "203.0.113.2")
	assert.ErrorIs(t, err, ErrAccountSuspended)

	// IP rate limit on POST /auth/anonymous returns 429 after 5 attempts.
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
}

func TestAuth_PATScopesAndMiddleware(t *testing.T) {
	svc, store, _, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	store.AddAccount(Account{ID: "admin-1", Role: RoleAdmin, Status: StatusActive, CreatedAt: *now})
	adminPlain, adminPrefix, adminHash, err := GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(APIKey{ID: "k-admin", AccountID: "admin-1", KeyPrefix: adminPrefix, KeyHash: adminHash, Scopes: []string{"admin:*"}, CreatedAt: *now})

	limitedPlain, limitedPrefix, limitedHash, err := GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(APIKey{ID: "k-limited", AccountID: "admin-1", KeyPrefix: limitedPrefix, KeyHash: limitedHash, Scopes: []string{"flags:read"}, CreatedAt: *now})

	expiredAt := now.Add(-time.Minute)
	expPlain, expPrefix, expHash, err := GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(APIKey{ID: "k-exp", AccountID: "admin-1", KeyPrefix: expPrefix, KeyHash: expHash, Scopes: []string{"admin:*"}, ExpiresAt: &expiredAt, CreatedAt: *now})

	revokedAt := *now
	revPlain, revPrefix, revHash, err := GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(APIKey{ID: "k-rev", AccountID: "admin-1", KeyPrefix: revPrefix, KeyHash: revHash, Scopes: []string{"admin:*"}, RevokedAt: &revokedAt, CreatedAt: *now})

	// admin:* grants mods:write.
	req := httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+adminPlain)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Insufficient scope returns 403.
	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+limitedPlain)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Expired and revoked PATs return 401.
	for _, tok := range []string{expPlain, revPlain} {
		req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	}

	// OptionalAuth passes through unauthenticated and rejects malformed header.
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
	svc, store, _, _, now := newTestAuthEnv(t)
	router := newTestAuthRouter(svc)

	store.AddAccount(Account{ID: "admin-jwt", Role: RoleAdmin, Status: StatusActive, CreatedAt: *now})
	store.AddAccount(Account{ID: "user-jwt", Role: RoleUser, Status: StatusActive, CreatedAt: *now})

	adminJWT, _, err := svc.tokens.SignAccessToken("admin-jwt", RoleAdmin, *now)
	require.NoError(t, err)
	userJWT, _, err := svc.tokens.SignAccessToken("user-jwt", RoleUser, *now)
	require.NoError(t, err)

	limitedPlain, limitedPrefix, limitedHash, err := GeneratePAT()
	require.NoError(t, err)
	store.AddAPIKey(APIKey{
		ID:        "k-admin-limited",
		AccountID: "admin-jwt",
		KeyPrefix: limitedPrefix,
		KeyHash:   limitedHash,
		Scopes:    []string{"flags:read"},
		CreatedAt: *now,
	})

	// Admin JWT receives implicit admin:* scope and passes RequireScope("mods:write").
	req := httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+adminJWT)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// User JWT keeps empty scopes and is rejected with 403.
	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+userJWT)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Admin-owned PAT strictly honors api_keys.scopes and is rejected with 403.
	req = httptest.NewRequest(http.MethodGet, "/v2/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+limitedPlain)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

type rotateStubState struct {
	queries         []string
	failAuditInsert bool
	committed       bool
	rolledBack      bool
	now             time.Time
}

type rotateStubConnector struct {
	state *rotateStubState
}

func (c *rotateStubConnector) Connect(context.Context) (driver.Conn, error) {
	return &rotateStubConn{state: c.state}, nil
}

func (c *rotateStubConnector) Driver() driver.Driver { return nil }

type rotateStubConn struct {
	state *rotateStubState
}

func (c *rotateStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}
func (c *rotateStubConn) Close() error { return nil }
func (c *rotateStubConn) Begin() (driver.Tx, error) {
	return &rotateStubTx{state: c.state}, nil
}
func (c *rotateStubConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &rotateStubTx{state: c.state}, nil
}
func (c *rotateStubConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.queries = append(c.state.queries, query)
	switch {
	case strings.Contains(query, "FROM account_sessions") && !strings.Contains(query, "FOR UPDATE"):
		return &rotateStubRows{
			cols: []string{"account_id"},
			rows: [][]driver.Value{{"acc-sql-1"}},
		}, nil
	case strings.Contains(query, "FROM accounts") && strings.Contains(query, "FOR UPDATE"):
		return &rotateStubRows{
			cols: []string{"id", "role", "status", "merged_into_id", "bucket_seed", "created_at", "last_seen_at"},
			rows: [][]driver.Value{{"acc-sql-1", RoleUser, StatusActive, nil, "seed", c.state.now, c.state.now}},
		}, nil
	case strings.Contains(query, "FROM account_sessions") && strings.Contains(query, "FOR UPDATE"):
		return &rotateStubRows{
			cols: []string{"id", "account_id", "expires_at", "revoked_at"},
			rows: [][]driver.Value{{"sess-old", "acc-sql-1", c.state.now.Add(time.Hour), c.state.now.Add(-time.Minute)}},
		}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}
func (c *rotateStubConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.state.queries = append(c.state.queries, query)
	if strings.Contains(query, "INSERT INTO audit_logs") {
		if c.state.failAuditInsert {
			return nil, errors.New("audit insert failed")
		}
		if len(args) != 9 {
			return nil, errors.New("expected 9 audit args")
		}
	}
	return driver.RowsAffected(1), nil
}

type rotateStubTx struct {
	state *rotateStubState
}

func (tx *rotateStubTx) Commit() error {
	tx.state.committed = true
	return nil
}

func (tx *rotateStubTx) Rollback() error {
	tx.state.rolledBack = true
	return nil
}

type rotateStubRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *rotateStubRows) Columns() []string { return r.cols }
func (r *rotateStubRows) Close() error      { return nil }
func (r *rotateStubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestSQLStore_RotateSession_AccountLockOrderAndAtomicAudit(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	t.Run("locks account before re-reading session and commits audit in same tx", func(t *testing.T) {
		st := &rotateStubState{now: now}
		db := sql.OpenDB(&rotateStubConnector{state: st})
		defer db.Close()

		acc, err := NewSQLStore(db).RotateSession(context.Background(), []byte("old-hash"), Session{IPHash: "iphash"}, now)
		require.ErrorIs(t, err, ErrTokenReuseDetected)
		require.NotNil(t, acc)
		assert.Equal(t, "acc-sql-1", acc.ID)
		assert.True(t, st.committed)
		assert.False(t, st.rolledBack)

		require.Len(t, st.queries, 5)
		assert.Contains(t, st.queries[0], "FROM account_sessions")
		assert.NotContains(t, st.queries[0], "FOR UPDATE")
		assert.Contains(t, st.queries[1], "FROM accounts")
		assert.Contains(t, st.queries[1], "FOR UPDATE")
		assert.Contains(t, st.queries[2], "FROM account_sessions")
		assert.Contains(t, st.queries[2], "FOR UPDATE")
		assert.Contains(t, st.queries[3], "UPDATE account_sessions")
		assert.Contains(t, st.queries[4], "INSERT INTO audit_logs")
	})

	t.Run("rolls back revocation if audit insert fails", func(t *testing.T) {
		st := &rotateStubState{now: now, failAuditInsert: true}
		db := sql.OpenDB(&rotateStubConnector{state: st})
		defer db.Close()

		acc, err := NewSQLStore(db).RotateSession(context.Background(), []byte("old-hash"), Session{IPHash: "iphash"}, now)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrTokenReuseDetected)
		assert.Nil(t, acc)
		assert.False(t, st.committed)
		assert.True(t, st.rolledBack)
	})
}
