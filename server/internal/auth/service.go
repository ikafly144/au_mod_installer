package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/iphash"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	anonRateNamespace    = "auth_anon"
	anonRateLimit        = int64(5)
	anonRateWindow       = 10 * time.Minute
	refreshRateNamespace = "auth_refresh"
	refreshRateLimit     = int64(30)
	refreshRateWindow    = 5 * time.Minute
	defaultRefreshTTL    = 90 * 24 * time.Hour
)

// ServiceOptions configures an auth Service.
type ServiceOptions struct {
	Store              Store
	Tokens             *TokenManager
	Limiter            *ratelimit.Limiter
	Valkey             valkey.Store
	IPHashSalt         string
	RefreshTTL         time.Duration
	Now                func() time.Time
	Discord            discordapi.Client
	DiscordAppID       uint64
	DiscordRedirectURI string
}

// Service implements anonymous account issuance, rotating refresh sessions, and bearer authentication.
type Service struct {
	store              Store
	tokens             *TokenManager
	limiter            *ratelimit.Limiter
	valkey             valkey.Store
	ipHashSalt         string
	refreshTTL         time.Duration
	now                func() time.Time
	discord            discordapi.Client
	discordAppID       uint64
	discordRedirectURI string
}

// NewService constructs a Service.
func NewService(opts ServiceOptions) (*Service, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("auth store is required")
	}
	if opts.Tokens == nil {
		return nil, fmt.Errorf("auth token manager is required")
	}
	refreshTTL := opts.RefreshTTL
	if refreshTTL <= 0 {
		refreshTTL = defaultRefreshTTL
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		store:              opts.Store,
		tokens:             opts.Tokens,
		limiter:            opts.Limiter,
		valkey:             opts.Valkey,
		ipHashSalt:         opts.IPHashSalt,
		refreshTTL:         refreshTTL,
		now:                nowFn,
		discord:            opts.Discord,
		discordAppID:       opts.DiscordAppID,
		discordRedirectURI: strings.TrimSpace(opts.DiscordRedirectURI),
	}, nil
}

// CreateAnonymous creates a new anonymous account and returns an initial JWT + refresh token pair.
func (s *Service) CreateAnonymous(ctx context.Context, clientVersion, ip string) (*rest.AuthTokenResponse, error) {
	if s.limiter != nil {
		allowed, err := s.limiter.Allow(ctx, anonRateNamespace, ip, anonRateLimit, anonRateWindow)
		if err != nil {
			return nil, fmt.Errorf("rate limit check failed: %w", err)
		}
		if !allowed {
			return nil, ErrRateLimited
		}
	}

	now := s.now().UTC()
	accountID := uuid.NewV7().String()
	bucketSeed, err := GenerateBucketSeed()
	if err != nil {
		return nil, err
	}
	refreshPlain, refreshHash, err := GenerateRefreshToken()
	if err != nil {
		return nil, err
	}

	refreshExp := now.Add(s.refreshTTL)
	acc := Account{
		ID:           accountID,
		Role:         RoleUser,
		Status:       StatusActive,
		BucketSeed:   bucketSeed,
		TokenVersion: 1,
		CreatedAt:    now,
		LastSeenAt:   now,
	}
	sess := Session{
		ID:               uuid.NewV7().String(),
		AccountID:        accountID,
		RefreshTokenHash: refreshHash,
		ClientVersion:    strings.TrimSpace(clientVersion),
		IPHash:           iphash.Hash(ip, s.ipHashSalt),
		ExpiresAt:        refreshExp,
		CreatedAt:        now,
	}
	if err := s.store.CreateAnonymousAccount(ctx, acc, sess); err != nil {
		return nil, err
	}

	accessToken, accessExp, err := s.tokens.SignAccessToken(acc.ID, acc.Role, acc.TokenVersion, now)
	if err != nil {
		return nil, err
	}

	return &rest.AuthTokenResponse{
		AccountID:        acc.ID,
		Role:             acc.Role,
		AccessToken:      accessToken,
		AccessExpiresAt:  accessExp,
		RefreshToken:     refreshPlain,
		RefreshExpiresAt: refreshExp,
	}, nil
}

func validateRotationID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) < 16 || len(trimmed) > 128 {
		return "", ErrInvalidRotationID
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", ErrInvalidRotationID
		}
	}
	return trimmed, nil
}

// Refresh rotates a valid refresh token and detects reuse of previously rotated tokens.
// When rotationID matches a previously rotated session whose successor has never been used,
// the server idempotently re-issues a fresh session and bumps token_version.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken, rawRotationID, clientVersion, ip string) (*rest.AuthTokenResponse, error) {
	if s.limiter != nil {
		allowed, err := s.limiter.Allow(ctx, refreshRateNamespace, ip, refreshRateLimit, refreshRateWindow)
		if err != nil {
			return nil, fmt.Errorf("rate limit check failed: %w", err)
		}
		if !allowed {
			return nil, ErrRateLimited
		}
	}

	rawRefreshToken = strings.TrimSpace(rawRefreshToken)
	if !strings.HasPrefix(rawRefreshToken, RefreshTokenPrefix) {
		return nil, ErrInvalidToken
	}

	rotationID, err := validateRotationID(rawRotationID)
	if err != nil {
		return nil, err
	}
	var rotationIDHash []byte
	if rotationID != "" {
		rotationIDHash = HashToken(rotationID)
	}

	now := s.now().UTC()
	oldHash := HashToken(rawRefreshToken)
	newRefreshPlain, newRefreshHash, err := GenerateRefreshToken()
	if err != nil {
		return nil, err
	}
	refreshExp := now.Add(s.refreshTTL)
	ipHash := iphash.Hash(ip, s.ipHashSalt)

	newSess := Session{
		ID:               uuid.NewV7().String(),
		RefreshTokenHash: newRefreshHash,
		ClientVersion:    strings.TrimSpace(clientVersion),
		IPHash:           ipHash,
		ExpiresAt:        refreshExp,
		CreatedAt:        now,
	}

	acc, err := s.store.RotateSession(ctx, oldHash, rotationIDHash, newSess, now)
	if err != nil {
		return nil, err
	}

	accessToken, accessExp, err := s.tokens.SignAccessToken(acc.ID, acc.Role, acc.TokenVersion, now)
	if err != nil {
		return nil, err
	}

	return &rest.AuthTokenResponse{
		AccountID:        acc.ID,
		Role:             acc.Role,
		AccessToken:      accessToken,
		AccessExpiresAt:  accessExp,
		RefreshToken:     newRefreshPlain,
		RefreshExpiresAt: refreshExp,
	}, nil
}

// GetAccount loads an active account record by ID.
func (s *Service) GetAccount(ctx context.Context, accountID string) (*Account, error) {
	acc, err := s.store.GetAccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if acc.Status != StatusActive {
		return nil, ErrAccountSuspended
	}
	return acc, nil
}

// GetMe returns public profile metadata for accountID.
func (s *Service) GetMe(ctx context.Context, accountID string) (*rest.AuthMeResponse, error) {
	acc, err := s.store.GetAccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if acc.Status != StatusActive {
		return nil, ErrAccountSuspended
	}
	providers, err := s.store.GetAccountProviders(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if providers == nil {
		providers = []string{}
	}
	discordUserID, _, err := s.store.GetCredentialSubject(ctx, accountID, ProviderDiscord)
	if err != nil {
		return nil, err
	}
	return &rest.AuthMeResponse{
		AccountID:     acc.ID,
		Role:          acc.Role,
		Status:        acc.Status,
		Providers:     providers,
		DiscordUserID: discordUserID,
		CreatedAt:     acc.CreatedAt,
	}, nil
}

// AuthenticateBearer resolves either a PAT (mus_pat_*) or a signed HS256 JWT into a Principal.
func (s *Service) AuthenticateBearer(ctx context.Context, rawToken string) (*Principal, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrInvalidToken
	}

	now := s.now().UTC()
	if strings.HasPrefix(rawToken, PATPrefix) {
		keyHash := HashToken(rawToken)
		apiKey, acc, err := s.store.LookupAPIKeyByHash(ctx, keyHash, now)
		if err != nil {
			return nil, err
		}
		if err := s.store.TouchAPIKeyLastUsed(ctx, apiKey.ID, now); err != nil {
			slog.WarnContext(ctx, "Failed to update api key last_used_at", "error", err)
		}
		return &Principal{
			AccountID:  acc.ID,
			Role:       acc.Role,
			Status:     acc.Status,
			Scopes:     apiKey.Scopes,
			AuthType:   AuthTypeAPIKey,
			APIKeyID:   apiKey.ID,
			ModIDScope: apiKey.ModIDScope,
		}, nil
	}

	accountID, _, tokenVersion, err := s.tokens.VerifyAccessToken(rawToken, now)
	if err != nil {
		return nil, err
	}
	acc, err := s.store.GetAccountByID(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	if acc.Status != StatusActive {
		return nil, ErrAccountSuspended
	}
	if acc.TokenVersion != tokenVersion {
		return nil, ErrInvalidToken
	}
	var scopes []string
	if acc.Role == RoleAdmin {
		scopes = []string{"admin:*"}
	}
	return &Principal{
		AccountID: acc.ID,
		Role:      acc.Role,
		Status:    acc.Status,
		Scopes:    scopes,
		AuthType:  AuthTypeJWT,
	}, nil
}

// ListAPIKeys returns all API key metadata records (never plaintext tokens).
func (s *Service) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	return s.store.ListAPIKeys(ctx)
}

// GetAPIKeyByID returns API key metadata for keyID (never plaintext tokens).
func (s *Service) GetAPIKeyByID(ctx context.Context, keyID string) (*APIKey, error) {
	return s.store.GetAPIKeyByID(ctx, strings.TrimSpace(keyID))
}

// CreateAPIKey validates the target account and scopes, persists a hashed PAT, and returns
// the record alongside the one-time plaintext token.
func (s *Service) CreateAPIKey(ctx context.Context, accountID, name string, scopes []string, modIDScope *string, expiresAt *time.Time) (*APIKey, string, error) {
	return s.CreateAPIKeyWithAudit(ctx, accountID, name, scopes, modIDScope, expiresAt, nil)
}

// CreateAPIKeyWithAudit validates, atomically persists a hashed PAT and auditEntry (never storing plaintext),
// and returns the record alongside the one-time plaintext token.
func (s *Service) CreateAPIKeyWithAudit(ctx context.Context, accountID, name string, scopes []string, modIDScope *string, expiresAt *time.Time, auditEntry *audit.Entry) (*APIKey, string, error) {
	accountID = strings.TrimSpace(accountID)
	name = strings.TrimSpace(name)
	if accountID == "" || name == "" || len(scopes) == 0 {
		return nil, "", fmt.Errorf("%w: account_id, name, and scopes are required", ErrInvalidAPIKey)
	}
	cleanScopes := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		trimmed := strings.TrimSpace(sc)
		if !slices.Contains(KnownAPIKeyScopes, trimmed) {
			return nil, "", fmt.Errorf("%w: unknown scope %q", ErrInvalidAPIKey, trimmed)
		}
		if !slices.Contains(cleanScopes, trimmed) {
			cleanScopes = append(cleanScopes, trimmed)
		}
	}
	acc, err := s.store.GetAccountByID(ctx, accountID)
	if err != nil {
		return nil, "", err
	}
	if acc.Status != StatusActive {
		return nil, "", ErrAccountSuspended
	}
	now := s.now().UTC()
	if expiresAt != nil && !expiresAt.After(now) {
		return nil, "", fmt.Errorf("%w: expires_at must be in the future", ErrInvalidAPIKey)
	}
	var cleanModScope *string
	if modIDScope != nil && strings.TrimSpace(*modIDScope) != "" {
		v := strings.TrimSpace(*modIDScope)
		cleanModScope = &v
	}

	plain, prefix, hash, err := GeneratePAT()
	if err != nil {
		return nil, "", err
	}
	key := APIKey{
		ID:         uuid.NewV7().String(),
		AccountID:  accountID,
		Name:       name,
		KeyPrefix:  prefix,
		KeyHash:    hash,
		Scopes:     cleanScopes,
		ModIDScope: cleanModScope,
		ExpiresAt:  expiresAt,
		CreatedAt:  now,
	}
	var entry *audit.Entry
	if auditEntry != nil {
		e := *auditEntry
		e.TargetID = key.ID
		diff := map[string]any{
			"account_id": key.AccountID,
			"name":       key.Name,
			"key_prefix": key.KeyPrefix,
			"scopes":     key.Scopes,
		}
		e.Diff = diff
		entry = &e
	}
	if err := s.store.CreateAPIKeyWithAudit(ctx, key, entry); err != nil {
		return nil, "", err
	}
	key.KeyHash = nil
	return &key, plain, nil
}

// RevokeAPIKey marks an API key revoked immediately.
func (s *Service) RevokeAPIKey(ctx context.Context, keyID string) error {
	return s.RevokeAPIKeyWithAudit(ctx, keyID, nil)
}

// RevokeAPIKeyWithAudit atomically revokes an API key alongside auditEntry.
func (s *Service) RevokeAPIKeyWithAudit(ctx context.Context, keyID string, auditEntry *audit.Entry) error {
	return s.store.RevokeAPIKeyWithAudit(ctx, strings.TrimSpace(keyID), s.now().UTC(), auditEntry)
}
