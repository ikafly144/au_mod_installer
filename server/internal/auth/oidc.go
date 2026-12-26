package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// DefaultGitHubOIDCIssuer is the GitHub Actions OIDC token issuer URL.
	DefaultGitHubOIDCIssuer = "https://token.actions.githubusercontent.com"
	defaultOIDCHTTPTimeout  = 10 * time.Second
	defaultOIDCCacheTTL     = time.Hour
	defaultOIDCMinRefresh   = time.Minute
	defaultOIDCMaxStale     = 5 * time.Minute
	maxOIDCResponseBytes    = 1 << 20 // 1 MiB
	defaultOIDCRefPattern   = "refs/tags/*"
)

var (
	ErrOIDCNotConfigured = errors.New("github oidc verifier not configured")
	ErrOIDCInvalidToken  = errors.New("invalid github oidc token")
	ErrOIDCJWKSFetchFail = errors.New("failed to fetch github oidc jwks")

	allowedOIDCAlgs = []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512"}
)

// OIDCClaims holds verified GitHub Actions OIDC JWT claims.
type OIDCClaims struct {
	jwt.RegisteredClaims
	Repository      string `json:"repository"`
	RepositoryOwner string `json:"repository_owner"`
	RepositoryID    string `json:"repository_id"`
	Ref             string `json:"ref"`
	RefType         string `json:"ref_type"`
	SHA             string `json:"sha"`
	Actor           string `json:"actor"`
	JobWorkflowRef  string `json:"job_workflow_ref"`
	RunID           string `json:"run_id"`
	EventName       string `json:"event_name"`
}

// OIDCVerifier verifies a GitHub Actions OIDC bearer token.
type OIDCVerifier interface {
	Verify(ctx context.Context, rawToken string) (*OIDCClaims, error)
}

// GitHubOIDCConfig configures GitHubOIDCVerifier.
type GitHubOIDCConfig struct {
	Issuer             string
	Audience           string
	HTTPClient         *http.Client
	CacheTTL           time.Duration
	MinRefreshInterval time.Duration
	MaxStale           time.Duration
	Now                func() time.Time
}

// GitHubOIDCVerifier fetches and caches GitHub Actions OIDC JWKS and validates JWTs.
type GitHubOIDCVerifier struct {
	issuer     string
	issuerURL  *url.URL
	audience   string
	httpClient *http.Client
	cacheTTL   time.Duration
	minRefresh time.Duration
	maxStale   time.Duration
	now        func() time.Time

	mu          sync.RWMutex
	keys        map[string]crypto.PublicKey
	lastFetch   time.Time
	lastAttempt time.Time
	expiresAt   time.Time
	refreshMu   sync.Mutex
}

// NewGitHubOIDCVerifier constructs a GitHubOIDCVerifier.
// If Audience is empty, Verify fails closed with ErrOIDCNotConfigured.
func NewGitHubOIDCVerifier(cfg GitHubOIDCConfig) *GitHubOIDCVerifier {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = DefaultGitHubOIDCIssuer
	}
	issuerURL, _ := url.Parse(issuer)

	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultOIDCCacheTTL
	}
	minRefresh := cfg.MinRefreshInterval
	if minRefresh < 0 {
		minRefresh = 0
	} else if minRefresh == 0 {
		minRefresh = defaultOIDCMinRefresh
	}
	maxStale := cfg.MaxStale
	if maxStale < 0 {
		maxStale = 0
	} else if maxStale == 0 {
		maxStale = defaultOIDCMaxStale
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: defaultOIDCHTTPTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				if issuerURL != nil && strings.EqualFold(issuerURL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
					return errors.New("refusing redirect downgrade to non-https")
				}
				return nil
			},
		}
	}

	return &GitHubOIDCVerifier{
		issuer:     issuer,
		issuerURL:  issuerURL,
		audience:   strings.TrimSpace(cfg.Audience),
		httpClient: httpClient,
		cacheTTL:   cacheTTL,
		minRefresh: minRefresh,
		maxStale:   maxStale,
		now:        nowFn,
		keys:       make(map[string]crypto.PublicKey),
	}
}

type oidcDiscoveryDoc struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}

type jwkDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (v *GitHubOIDCVerifier) validateJWKSURI(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: invalid jwks_uri", ErrOIDCJWKSFetchFail)
	}
	if v.issuerURL != nil && strings.EqualFold(v.issuerURL.Scheme, "https") && !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: jwks_uri must use https", ErrOIDCJWKSFetchFail)
	}
	host := strings.ToLower(u.Hostname())
	issuerHost := ""
	if v.issuerURL != nil {
		issuerHost = strings.ToLower(v.issuerURL.Hostname())
	}
	sameHost := issuerHost != "" && host == issuerHost && strings.EqualFold(u.Scheme, v.issuerURL.Scheme) && u.Port() == v.issuerURL.Port()
	trustedGitHub := strings.EqualFold(u.Scheme, "https") &&
		(strings.HasSuffix(host, ".githubusercontent.com") || host == "github.com")
	if !sameHost && !trustedGitHub {
		return "", fmt.Errorf("%w: untrusted jwks_uri host %q", ErrOIDCJWKSFetchFail, host)
	}
	return u.String(), nil
}

func parseJWK(k jwkKey) (crypto.PublicKey, error) {
	if k.Use != "" && k.Use != "sig" {
		return nil, errors.New("jwk is not for signing")
	}
	switch k.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nBytes) == 0 {
			return nil, errors.New("invalid rsa modulus")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eBytes) == 0 {
			return nil, errors.New("invalid rsa exponent")
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		if e <= 1 || e%2 == 0 {
			return nil, errors.New("invalid rsa public exponent")
		}
		return &rsa.PublicKey{N: n, E: e}, nil
	case "EC":
		var (
			curve     elliptic.Curve
			coordSize int
		)
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
			coordSize = 32
		case "P-384":
			curve = elliptic.P384()
			coordSize = 48
		case "P-521":
			curve = elliptic.P521()
			coordSize = 66
		default:
			return nil, fmt.Errorf("unsupported ec curve %q", k.Crv)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xBytes) == 0 || len(xBytes) > coordSize {
			return nil, errors.New("invalid ec x coordinate")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yBytes) == 0 || len(yBytes) > coordSize {
			return nil, errors.New("invalid ec y coordinate")
		}
		uncompressed := make([]byte, 1+2*coordSize)
		uncompressed[0] = 0x04
		copy(uncompressed[1+coordSize-len(xBytes):1+coordSize], xBytes)
		copy(uncompressed[1+2*coordSize-len(yBytes):], yBytes)
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, uncompressed)
		if err != nil {
			return nil, fmt.Errorf("invalid ec public key: %w", err)
		}
		return pub, nil
	default:
		return nil, fmt.Errorf("unsupported kty %q", k.Kty)
	}
}

func (v *GitHubOIDCVerifier) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponseBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func (v *GitHubOIDCVerifier) fetchJWKS(ctx context.Context) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	now := v.now()
	v.mu.Lock()
	stillFresh := len(v.keys) > 0 && now.Before(v.expiresAt)
	tooSoon := !v.lastAttempt.IsZero() && now.Sub(v.lastAttempt) < v.minRefresh
	if tooSoon {
		v.mu.Unlock()
		if stillFresh {
			return nil
		}
		return fmt.Errorf("%w: refresh throttled", ErrOIDCJWKSFetchFail)
	}
	v.lastAttempt = now
	v.mu.Unlock()

	var disc oidcDiscoveryDoc
	if err := v.getJSON(ctx, v.issuer+"/.well-known/openid-configuration", &disc); err != nil {
		return fmt.Errorf("%w: discovery: %w", ErrOIDCJWKSFetchFail, err)
	}
	if strings.TrimRight(strings.TrimSpace(disc.Issuer), "/") != v.issuer {
		return fmt.Errorf("%w: discovery issuer mismatch", ErrOIDCJWKSFetchFail)
	}
	jwksURI, err := v.validateJWKSURI(disc.JWKSURI)
	if err != nil {
		return err
	}

	var doc jwkDocument
	if err := v.getJSON(ctx, jwksURI, &doc); err != nil {
		return fmt.Errorf("%w: jwks: %w", ErrOIDCJWKSFetchFail, err)
	}

	parsed := make(map[string]crypto.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kid == "" {
			continue
		}
		pub, err := parseJWK(k)
		if err != nil {
			continue
		}
		parsed[k.Kid] = pub
	}
	if len(parsed) == 0 {
		return fmt.Errorf("%w: no usable signing keys found", ErrOIDCJWKSFetchFail)
	}

	v.mu.Lock()
	v.keys = parsed
	v.lastFetch = now
	v.expiresAt = now.Add(v.cacheTTL)
	v.mu.Unlock()
	return nil
}

func (v *GitHubOIDCVerifier) lookupKey(ctx context.Context, kid string) (crypto.PublicKey, error) {
	now := v.now()
	v.mu.RLock()
	key, found := v.keys[kid]
	expiresAt := v.expiresAt
	expired := len(v.keys) == 0 || !now.Before(expiresAt)
	v.mu.RUnlock()

	if found && !expired {
		return key, nil
	}
	if err := v.fetchJWKS(ctx); err != nil {
		if found && v.now().Before(expiresAt.Add(v.maxStale)) {
			return key, nil
		}
		return nil, err
	}
	v.mu.RLock()
	key, found = v.keys[kid]
	expiresAt = v.expiresAt
	v.mu.RUnlock()
	if !found {
		return nil, fmt.Errorf("%w: unknown key id %q", ErrOIDCInvalidToken, kid)
	}
	if !v.now().Before(expiresAt.Add(v.maxStale)) {
		return nil, fmt.Errorf("%w: cached jwks expired", ErrOIDCJWKSFetchFail)
	}
	return key, nil
}

// Verify validates a raw GitHub Actions OIDC JWT and returns its verified claims.
func (v *GitHubOIDCVerifier) Verify(ctx context.Context, rawToken string) (*OIDCClaims, error) {
	if v == nil || v.audience == "" {
		return nil, ErrOIDCNotConfigured
	}
	tokenStr := strings.TrimSpace(rawToken)
	if tokenStr == "" {
		return nil, ErrOIDCInvalidToken
	}

	var fetchErr error
	claims := &OIDCClaims{}
	parsed, err := jwt.ParseWithClaims(
		tokenStr,
		claims,
		func(token *jwt.Token) (any, error) {
			kid, _ := token.Header["kid"].(string)
			if strings.TrimSpace(kid) == "" {
				return nil, fmt.Errorf("%w: missing kid header", ErrOIDCInvalidToken)
			}
			key, err := v.lookupKey(ctx, kid)
			if err != nil {
				if errors.Is(err, ErrOIDCJWKSFetchFail) {
					fetchErr = err
				}
				return nil, err
			}
			return key, nil
		},
		jwt.WithValidMethods(allowedOIDCAlgs),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		if fetchErr != nil {
			return nil, fetchErr
		}
		return nil, fmt.Errorf("%w: %w", ErrOIDCInvalidToken, err)
	}
	if !parsed.Valid {
		return nil, ErrOIDCInvalidToken
	}
	if strings.TrimSpace(claims.Repository) == "" || strings.TrimSpace(claims.Ref) == "" {
		return nil, fmt.Errorf("%w: missing repository or ref claim", ErrOIDCInvalidToken)
	}
	return claims, nil
}

// NormalizeSourceRepo normalizes a GitHub repository reference ("owner/repo" or
// "https://github.com/owner/repo[.git]") to lowercased "owner/repo".
func NormalizeSourceRepo(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "github.com") {
			return "", false
		}
		trimmed = u.Path
	}
	trimmed = strings.Trim(trimmed, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		return "", false
	}
	owner := strings.ToLower(strings.TrimSpace(parts[0]))
	repo := strings.ToLower(strings.TrimSpace(parts[1]))
	if owner == "" || repo == "" || strings.ContainsAny(owner+repo, " \t\r\n\\?#@:") || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return "", false
	}
	return owner + "/" + repo, true
}

// MatchOIDCRef checks whether a GitHub Actions ref matches pattern.
// When pattern is blank, it defaults to "refs/tags/*".
func MatchOIDCRef(ref, pattern string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		pattern = defaultOIDCRefPattern
	}
	if ref == pattern {
		return true
	}
	if matched, err := path.Match(pattern, ref); err == nil && matched {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, "/*"); ok && strings.HasPrefix(ref, prefix+"/") && len(ref) > len(prefix)+1 {
		return true
	}
	return false
}
