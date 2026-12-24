package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"
)

const (
	RefreshTokenPrefix = "mus_rt_"
	PATPrefix          = "mus_pat_"
	JWTIssuer          = "modofus"
	JWTAudience        = "modofus-api"
	minSigningKeyBytes = 32
)

type accessClaims struct {
	Role         string `json:"role"`
	TokenVersion int    `json:"ver"`
	jwt.RegisteredClaims
}

// TokenManager signs and verifies short-lived HS256 JWT access tokens.
type TokenManager struct {
	signingKey []byte
	accessTTL  time.Duration
}

// NewTokenManager constructs a TokenManager after validating the signing key length.
func NewTokenManager(signingKey []byte, accessTTL time.Duration) (*TokenManager, error) {
	if len(signingKey) < minSigningKeyBytes {
		return nil, fmt.Errorf("jwt signing key must be at least %d bytes", minSigningKeyBytes)
	}
	if accessTTL <= 0 {
		return nil, fmt.Errorf("jwt access TTL must be positive")
	}
	keyCopy := make([]byte, len(signingKey))
	copy(keyCopy, signingKey)
	return &TokenManager{
		signingKey: keyCopy,
		accessTTL:  accessTTL,
	}, nil
}

// AccessTTL returns the configured access token lifetime.
func (m *TokenManager) AccessTTL() time.Duration {
	return m.accessTTL
}

// SignAccessToken issues a signed HS256 JWT access token for accountID, role, and tokenVersion.
func (m *TokenManager) SignAccessToken(accountID, role string, tokenVersion int, now time.Time) (string, time.Time, error) {
	if tokenVersion <= 0 {
		return "", time.Time{}, fmt.Errorf("token version must be positive")
	}
	nowUTC := now.UTC()
	exp := nowUTC.Add(m.accessTTL)
	claims := accessClaims{
		Role:         role,
		TokenVersion: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    JWTIssuer,
			Audience:  jwt.ClaimStrings{JWTAudience},
			Subject:   accountID,
			ID:        uuid.NewV7().String(),
			IssuedAt:  jwt.NewNumericDate(nowUTC),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(m.signingKey)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign access token: %w", err)
	}
	return signed, exp, nil
}

// VerifyAccessToken validates an HS256 JWT access token against issuer, audience, and expiry at now.
func (m *TokenManager) VerifyAccessToken(raw string, now time.Time) (string, string, int, error) {
	if raw == "" {
		return "", "", 0, ErrInvalidToken
	}
	claims := &accessClaims{}
	parsed, err := jwt.ParseWithClaims(
		raw,
		claims,
		func(*jwt.Token) (any, error) { return m.signingKey, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(JWTIssuer),
		jwt.WithAudience(JWTAudience),
		jwt.WithTimeFunc(func() time.Time { return now.UTC() }),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return "", "", 0, ErrTokenExpired
		}
		return "", "", 0, ErrInvalidToken
	}
	if !parsed.Valid || claims.Subject == "" || claims.TokenVersion <= 0 {
		return "", "", 0, ErrInvalidToken
	}
	return claims.Subject, claims.Role, claims.TokenVersion, nil
}

// GenerateRefreshToken creates a CSPRNG opaque refresh token and its SHA-256 digest.
func GenerateRefreshToken() (plain string, hash []byte, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate refresh token: %w", err)
	}
	plain = RefreshTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	return plain, HashToken(plain), nil
}

// GeneratePAT creates a CSPRNG personal access token, its 12-char prefix, and its SHA-256 digest.
func GeneratePAT() (plain string, prefix string, hash []byte, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", nil, fmt.Errorf("generate PAT: %w", err)
	}
	plain = PATPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plain[:min(12, len(plain))]
	return plain, prefix, HashToken(plain), nil
}

// GenerateBucketSeed creates a 16-byte random hex seed for deterministic flag bucketing.
func GenerateBucketSeed() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate bucket seed: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// HashToken returns the SHA-256 digest of a raw opaque token.
func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}
