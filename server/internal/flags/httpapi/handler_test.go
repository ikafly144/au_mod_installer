package httpapi

import (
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
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/flags"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func TestHandler_GetFlags_AuthAndNotModified(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	authStore := auth.NewMemoryStore()
	tokens, err := auth.NewTokenManager(make([]byte, 32), 20*time.Minute)
	require.NoError(t, err)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		Store:  authStore,
		Tokens: tokens,
		Now:    func() time.Time { return now },
	})
	require.NoError(t, err)

	flagsStore := flags.NewMemoryStore()
	flagsStore.SeedDefaults()
	flagsSvc := flags.NewService(flagsStore, valkey.NewMemoryStore())

	tok, err := authSvc.CreateAnonymous(context.Background(), "v2.0.0", "203.0.113.5")
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicRoutes(r.Group("/v2"), authSvc, flagsSvc)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/flags", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	req := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set(rest.HeaderClientVersion, "v2.0.0")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	etag := rec.Header().Get("ETag")
	require.NotEmpty(t, etag)

	var body rest.FlagsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, tok.AccountID, body.AccountID)
	assert.False(t, body.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)

	req304 := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	req304.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	r.ServeHTTP(rec304, req304)
	assert.Equal(t, http.StatusNotModified, rec304.Code)
	assert.Empty(t, rec304.Body.Bytes())

	reqMulti := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	reqMulti.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	reqMulti.Header.Add("If-None-Match", `W/"stale-etag"`)
	reqMulti.Header.Add("If-None-Match", etag)
	recMulti := httptest.NewRecorder()
	r.ServeHTTP(recMulti, reqMulti)
	assert.Equal(t, http.StatusNotModified, recMulti.Code)
	assert.Empty(t, recMulti.Body.Bytes())

	reqQuotedStar := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	reqQuotedStar.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	reqQuotedStar.Header.Set("If-None-Match", `"a,*,b"`)
	recQuotedStar := httptest.NewRecorder()
	r.ServeHTTP(recQuotedStar, reqQuotedStar)
	assert.Equal(t, http.StatusOK, recQuotedStar.Code)

	reqBackslash := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	reqBackslash.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	reqBackslash.Header.Set("If-None-Match", `"old\", `+etag)
	recBackslash := httptest.NewRecorder()
	r.ServeHTTP(recBackslash, reqBackslash)
	assert.Equal(t, http.StatusNotModified, recBackslash.Code)

	reqWild := httptest.NewRequest(http.MethodGet, "/v2/flags", nil)
	reqWild.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	reqWild.Header.Set("If-None-Match", "*")
	recWild := httptest.NewRecorder()
	r.ServeHTTP(recWild, reqWild)
	assert.Equal(t, http.StatusNotModified, recWild.Code)
}

func TestSplitEntityTagsAndMatch(t *testing.T) {
	assert.Equal(t, []string{`"a,*,b"`, ` "old\"`, ` W/"c,d"`}, splitEntityTags(`"a,*,b", "old\", W/"c,d"`))
	assert.False(t, etagMatches(`"a,*,b"`, `W/"abc"`))
	assert.False(t, etagMatches(`"foo", "bar,*,baz"`, `W/"abc"`))
	assert.True(t, etagMatches(`"foo", *`, `W/"abc"`))
	assert.True(t, etagMatches(`"old\", "abc"`, `W/"abc"`))
	assert.True(t, etagMatches(`"abc"`, `W/"abc"`))
	assert.False(t, etagMatches(`""`, `W/"abc"`))
}
