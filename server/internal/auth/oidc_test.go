package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/v2"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rsaToJWK(t *testing.T, kid string, pub *rsa.PublicKey) jwkKey {
	t.Helper()
	return jwkKey{
		Kty: "RSA",
		Kid: kid,
		Use: "sig",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

func ecToJWK(t *testing.T, kid string, pub *ecdsa.PublicKey) jwkKey {
	t.Helper()
	raw, err := pub.Bytes()
	require.NoError(t, err)
	require.Equal(t, byte(0x04), raw[0])
	coordSize := (len(raw) - 1) / 2
	return jwkKey{
		Kty: "EC",
		Kid: kid,
		Use: "sig",
		Alg: "ES256",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(raw[1 : 1+coordSize]),
		Y:   base64.RawURLEncoding.EncodeToString(raw[1+coordSize:]),
	}
}

func signOIDCToken(t *testing.T, method jwt.SigningMethod, key any, kid string, claims OIDCClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	signed, err := tok.SignedString(key)
	require.NoError(t, err)
	return signed
}

func newTestOIDCServer(t *testing.T, initialKeys []jwkKey) (*httptest.Server, func([]jwkKey), *atomic.Int32) {
	t.Helper()
	var mu sync.Mutex
	keys := append([]jwkKey(nil), initialKeys...)
	var jwksFetches atomic.Int32

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.MarshalWrite(w, oidcDiscoveryDoc{
				Issuer:  srv.URL,
				JWKSURI: srv.URL + "/.well-known/jwks",
			})
		case "/.well-known/jwks":
			jwksFetches.Add(1)
			mu.Lock()
			cur := append([]jwkKey(nil), keys...)
			mu.Unlock()
			_ = json.MarshalWrite(w, jwkDocument{Keys: cur})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	setKeys := func(next []jwkKey) {
		mu.Lock()
		keys = append([]jwkKey(nil), next...)
		mu.Unlock()
	}
	return srv, setKeys, &jwksFetches
}

func TestGitHubOIDCVerifier_RS256_ES256_AndRotation(t *testing.T) {
	rsaKey1, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	rsaKey2, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	srv, setKeys, fetches := newTestOIDCServer(t, []jwkKey{
		rsaToJWK(t, "rsa-1", &rsaKey1.PublicKey),
		ecToJWK(t, "ec-1", &ecKey.PublicKey),
	})

	var clockMu sync.Mutex
	now := time.Now().UTC()
	verifier := NewGitHubOIDCVerifier(GitHubOIDCConfig{
		Issuer:             srv.URL,
		Audience:           "mod-of-us-publisher",
		CacheTTL:           time.Hour,
		MinRefreshInterval: time.Minute,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})

	baseClaims := OIDCClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Audience:  jwt.ClaimStrings{"mod-of-us-publisher"},
			IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
			ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
		},
		Repository: "ikafly144/example-mod",
		Ref:        "refs/tags/v1.2.3",
		SHA:        "deadbeef",
		Actor:      "octocat",
	}

	// Valid RS256
	rsTok := signOIDCToken(t, jwt.SigningMethodRS256, rsaKey1, "rsa-1", baseClaims)
	got, err := verifier.Verify(context.Background(), rsTok)
	require.NoError(t, err)
	assert.Equal(t, "ikafly144/example-mod", got.Repository)
	assert.Equal(t, "refs/tags/v1.2.3", got.Ref)
	assert.Equal(t, int32(1), fetches.Load())

	// Valid ES256 (served from cache)
	esTok := signOIDCToken(t, jwt.SigningMethodES256, ecKey, "ec-1", baseClaims)
	_, err = verifier.Verify(context.Background(), esTok)
	require.NoError(t, err)
	assert.Equal(t, int32(1), fetches.Load())

	// Unknown kid within MinRefreshInterval does NOT hammer JWKS
	setKeys([]jwkKey{rsaToJWK(t, "rsa-2", &rsaKey2.PublicKey)})
	rotTok := signOIDCToken(t, jwt.SigningMethodRS256, rsaKey2, "rsa-2", baseClaims)
	_, err = verifier.Verify(context.Background(), rotTok)
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)
	assert.Equal(t, int32(1), fetches.Load())

	// Advance past MinRefreshInterval -> unknown kid refreshes JWKS and succeeds
	clockMu.Lock()
	now = now.Add(2 * time.Minute)
	clockMu.Unlock()
	_, err = verifier.Verify(context.Background(), rotTok)
	require.NoError(t, err)
	assert.Equal(t, int32(2), fetches.Load())
}

func TestGitHubOIDCVerifier_RejectsInvalidTokens(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	srv, _, _ := newTestOIDCServer(t, []jwkKey{rsaToJWK(t, "rsa-1", &rsaKey.PublicKey)})

	unconfigured := NewGitHubOIDCVerifier(GitHubOIDCConfig{Issuer: srv.URL})
	_, err = unconfigured.Verify(context.Background(), "anything")
	assert.ErrorIs(t, err, ErrOIDCNotConfigured)

	verifier := NewGitHubOIDCVerifier(GitHubOIDCConfig{
		Issuer:   srv.URL,
		Audience: "mod-of-us-publisher",
	})
	now := time.Now().UTC()
	validClaims := func() OIDCClaims {
		return OIDCClaims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    srv.URL,
				Audience:  jwt.ClaimStrings{"mod-of-us-publisher"},
				IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
				ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			},
			Repository: "owner/repo",
			Ref:        "refs/tags/v1.0.0",
		}
	}

	// Wrong issuer
	c := validClaims()
	c.Issuer = "https://evil.example"
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", c))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)

	// Wrong audience
	c = validClaims()
	c.Audience = jwt.ClaimStrings{"wrong-aud"}
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", c))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)

	// Expired token
	c = validClaims()
	c.ExpiresAt = jwt.NewNumericDate(now.Add(-5 * time.Minute))
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", c))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)

	// Disallowed HS256 alg
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodHS256, []byte("secret-key-at-least-32-bytes-long"), "rsa-1", validClaims()))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)

	// Missing repository
	c = validClaims()
	c.Repository = ""
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", c))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)

	// Missing ref
	c = validClaims()
	c.Ref = ""
	_, err = verifier.Verify(context.Background(), signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", c))
	assert.ErrorIs(t, err, ErrOIDCInvalidToken)
}

func TestGitHubOIDCVerifier_FailureThrottlingAndMaxStale(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	var failUpstream atomic.Bool
	var fetches atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream.Load() {
			fetches.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.MarshalWrite(w, oidcDiscoveryDoc{
				Issuer:  srv.URL,
				JWKSURI: srv.URL + "/.well-known/jwks",
			})
		case "/.well-known/jwks":
			fetches.Add(1)
			_ = json.MarshalWrite(w, jwkDocument{Keys: []jwkKey{rsaToJWK(t, "rsa-1", &rsaKey.PublicKey)}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	now := time.Now().UTC()
	verifier := NewGitHubOIDCVerifier(GitHubOIDCConfig{
		Issuer:             srv.URL,
		Audience:           "mod-of-us-publisher",
		CacheTTL:           2 * time.Minute,
		MinRefreshInterval: time.Minute,
		MaxStale:           3 * time.Minute,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})

	tok := signOIDCToken(t, jwt.SigningMethodRS256, rsaKey, "rsa-1", OIDCClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    srv.URL,
			Audience:  jwt.ClaimStrings{"mod-of-us-publisher"},
			IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
		Repository: "owner/repo",
		Ref:        "refs/tags/v1.0.0",
	})

	// Initial fetch succeeds
	_, err = verifier.Verify(context.Background(), tok)
	require.NoError(t, err)
	assert.Equal(t, int32(1), fetches.Load())

	// Expire cache (2m) and fail upstream: within MaxStale (3m), stale key still succeeds
	failUpstream.Store(true)
	clockMu.Lock()
	now = now.Add(3 * time.Minute)
	clockMu.Unlock()
	_, err = verifier.Verify(context.Background(), tok)
	require.NoError(t, err)
	assert.Equal(t, int32(2), fetches.Load())

	// Second call within MinRefreshInterval does NOT hit upstream again
	_, err = verifier.Verify(context.Background(), tok)
	require.NoError(t, err)
	assert.Equal(t, int32(2), fetches.Load())

	// Advance past CacheTTL + MaxStale (2m + 3m = 5m): stale key must be rejected
	clockMu.Lock()
	now = now.Add(3 * time.Minute) // total +6m
	clockMu.Unlock()
	_, err = verifier.Verify(context.Background(), tok)
	assert.ErrorIs(t, err, ErrOIDCJWKSFetchFail)
	assert.Equal(t, int32(3), fetches.Load())

	// Immediately retrying must remain throttled by MinRefreshInterval
	_, err = verifier.Verify(context.Background(), tok)
	assert.ErrorIs(t, err, ErrOIDCJWKSFetchFail)
	assert.Equal(t, int32(3), fetches.Load())
}

func TestNormalizeSourceRepo(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Owner/Repo", "owner/repo", true},
		{"https://github.com/Owner/Repo", "owner/repo", true},
		{"https://github.com/Owner/Repo.git", "owner/repo", true},
		{"https://github.com/Owner/Repo/", "owner/repo", true},
		{"", "", false},
		{"only-one", "", false},
		{"a/b/c", "", false},
		{"https://gitlab.com/owner/repo", "", false},
		{"http://github.com/owner/repo", "", false},
		{"../repo", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeSourceRepo(tc.in)
		assert.Equal(t, tc.ok, ok, "input=%q", tc.in)
		assert.Equal(t, tc.want, got, "input=%q", tc.in)
	}
}

func TestMatchOIDCRef(t *testing.T) {
	cases := []struct {
		ref     string
		pattern string
		want    bool
	}{
		{"refs/tags/v1.0.0", "", true},
		{"refs/tags/pkg/v1.0.0", "", true},
		{"refs/heads/main", "", false},
		{"refs/pull/1/merge", "", false},
		{"refs/heads/release/v2", "refs/heads/release/*", true},
		{"refs/heads/main", "refs/heads/release/*", false},
		{"refs/tags/v2.0.0", "refs/tags/v2.0.0", true},
		{"refs/tags/v2.0.1", "refs/tags/v2.0.0", false},
		{"", "refs/tags/*", false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, MatchOIDCRef(tc.ref, tc.pattern), "ref=%q pattern=%q", tc.ref, tc.pattern)
	}
}
