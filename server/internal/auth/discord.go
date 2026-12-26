package auth

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
)

const (
	discordProvRateNamespace    = "auth_discord_prov"
	discordProvRateLimit        = int64(20)
	discordProvRateWindow       = 5 * time.Minute
	discordTokenRateNamespace   = "auth_discord_token"
	discordTokenRateLimit       = int64(20)
	discordTokenRateWindow      = 5 * time.Minute
	discordRefreshRateNamespace = "auth_discord_refresh"
	discordRefreshRateLimit     = int64(30)
	discordRefreshRateWindow    = 5 * time.Minute
	discordRevokeRateNamespace  = "auth_discord_revoke"
	discordRevokeRateLimit      = int64(30)
	discordRevokeRateWindow     = 5 * time.Minute
	discordBestEffortTimeout    = 3 * time.Second
	discordTransientMaxAttempts = 3
	discordRetryBaseDelay       = 150 * time.Millisecond
	discordRetryMaxDelay        = 2 * time.Second
	provDiscordUIDKeyPrefix     = "auth:prov_discord_uid:"
)

func isNumericSnowflake(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractJWTSubject(idToken string) string {
	parts := strings.Split(strings.TrimSpace(idToken), ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	sub := strings.TrimSpace(claims.Sub)
	if !isNumericSnowflake(sub) {
		return ""
	}
	return sub
}

func (s *Service) cacheProvisionalDiscordUID(ctx context.Context, accountID, discordUserID string, expiresIn int) {
	if s.valkey == nil || accountID == "" || !isNumericSnowflake(discordUserID) {
		return
	}
	ttl := max(time.Duration(expiresIn)*time.Second, time.Hour)
	if err := s.valkey.Set(ctx, provDiscordUIDKeyPrefix+accountID, discordUserID, ttl); err != nil {
		slog.WarnContext(ctx, "Failed to cache provisional Discord user ID", "error", err)
	}
}

func (s *Service) resolveProvisionalTokenUID(ctx context.Context, tok *discordapi.ProvisionalTokenResponse) (string, error) {
	if tok == nil {
		return "", fmt.Errorf("%w: empty provisional token response", ErrDiscordUpstream)
	}
	if sub := extractJWTSubject(tok.IDToken); sub != "" {
		return sub, nil
	}
	user, err := s.getCurrentDiscordUserWithRetry(ctx, tok.AccessToken)
	if err != nil {
		return "", mapDiscordError(err)
	}
	if !isNumericSnowflake(user.ID) {
		return "", fmt.Errorf("%w: invalid provisional discord user id", ErrDiscordUpstream)
	}
	return user.ID, nil
}

// ResolveDiscordSDKUserID returns the server-verified Discord SDK user ID (snowflake)
// for accountID, preferring a linked full Discord account and falling back to a cached
// or freshly resolved Bot-issued provisional account ID.
func (s *Service) ResolveDiscordSDKUserID(ctx context.Context, accountID string) (string, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", ErrAccountNotFound
	}
	if linkedID, ok, err := s.store.GetCredentialSubject(ctx, accountID, ProviderDiscord); err != nil {
		return "", err
	} else if ok && isNumericSnowflake(linkedID) {
		return linkedID, nil
	}
	if s.valkey != nil {
		if cached, hit, err := s.valkey.Get(ctx, provDiscordUIDKeyPrefix+accountID); err != nil {
			slog.WarnContext(ctx, "Failed to read cached provisional Discord user ID", "error", err)
		} else if hit && isNumericSnowflake(cached) {
			return cached, nil
		}
	}
	if s.discord == nil {
		return "", ErrDiscordNotConfigured
	}
	tok, err := s.discord.IssueProvisionalToken(ctx, accountID)
	if err != nil {
		return "", mapDiscordError(err)
	}
	uid, err := s.resolveProvisionalTokenUID(ctx, tok)
	if err != nil {
		return "", err
	}
	s.cacheProvisionalDiscordUID(ctx, accountID, uid, tok.ExpiresIn)
	return uid, nil
}

// GetDiscordUserID returns the server-verified Discord snowflake linked to accountID, if any.
func (s *Service) GetDiscordUserID(ctx context.Context, accountID string) (string, bool, error) {
	if strings.TrimSpace(accountID) == "" {
		return "", false, nil
	}
	return s.store.GetCredentialSubject(ctx, accountID, ProviderDiscord)
}

func (s *Service) allowDiscordRate(ctx context.Context, namespace, accountID, ip string, limit int64, window time.Duration) error {
	if s.limiter == nil {
		return nil
	}
	key := accountID + ":" + ip
	allowed, err := s.limiter.Allow(ctx, namespace, key, limit, window)
	if err != nil {
		return fmt.Errorf("rate limit check failed: %w", err)
	}
	if !allowed {
		return ErrRateLimited
	}
	return nil
}

func mapDiscordError(err error) error {
	switch {
	case errors.Is(err, discordapi.ErrNotConfigured):
		return ErrDiscordNotConfigured
	case errors.Is(err, discordapi.ErrUserNonProvisional):
		return ErrDiscordUserNonProvisional
	case errors.Is(err, discordapi.ErrRateLimited):
		return ErrRateLimited
	case errors.Is(err, discordapi.ErrBadRequest):
		return fmt.Errorf("%w: discord rejected request", ErrInvalidRequest)
	case errors.Is(err, discordapi.ErrUnauthorized):
		return fmt.Errorf("%w: discord rejected credentials", ErrDiscordUpstream)
	default:
		return fmt.Errorf("%w: %v", ErrDiscordUpstream, err)
	}
}

func isLoopbackHostname(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "127.0.0.1", "::1", "localhost":
		return true
	default:
		return false
	}
}

func validateDiscordRedirectURI(raw, configured string, appID uint64) error {
	if raw == "" || strings.Contains(raw, "#") {
		return fmt.Errorf("%w: invalid redirect_uri", ErrInvalidRequest)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.User != nil {
		return fmt.Errorf("%w: invalid redirect_uri", ErrInvalidRequest)
	}
	scheme := strings.ToLower(parsed.Scheme)

	if configured != "" {
		if raw == configured {
			return nil
		}
		cfgURL, err := url.Parse(configured)
		if err != nil {
			return fmt.Errorf("%w: redirect_uri does not match configured URI", ErrInvalidRequest)
		}
		// Per RFC 8252 section 7.3, allow ephemeral ports on loopback HTTP redirect URIs.
		if scheme == "http" && strings.EqualFold(cfgURL.Scheme, "http") &&
			isLoopbackHostname(parsed.Hostname()) && isLoopbackHostname(cfgURL.Hostname()) &&
			strings.EqualFold(parsed.Hostname(), cfgURL.Hostname()) &&
			parsed.Path == cfgURL.Path && parsed.RawQuery == cfgURL.RawQuery {
			return nil
		}
		return fmt.Errorf("%w: redirect_uri does not match configured URI", ErrInvalidRequest)
	}

	if scheme == "http" && isLoopbackHostname(parsed.Hostname()) {
		return nil
	}
	if appID > 0 {
		if scheme == fmt.Sprintf("discord-%d", appID) {
			return nil
		}
	} else if strings.HasPrefix(scheme, "discord-") {
		return nil
	}
	return fmt.Errorf("%w: redirect_uri must be http loopback or discord-<app_id> scheme", ErrInvalidRequest)
}

func (s *Service) bestEffortRevokeDiscordToken(ctx context.Context, token string) {
	if s.discord == nil || token == "" {
		return
	}
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discordBestEffortTimeout)
	defer cancel()
	if err := s.discord.RevokeOAuthToken(revokeCtx, token); err != nil {
		slog.WarnContext(ctx, "Best-effort revoke of conflicting Discord OAuth token failed", "error", err)
	}
}

// IssueDiscordProvisionalToken mints a Discord provisional access token via the server's Bot Token
// using the caller's Mod of Us accountID as external_user_id.
func (s *Service) IssueDiscordProvisionalToken(ctx context.Context, accountID, ip string) (*rest.AuthDiscordProvisionalTokenResponse, error) {
	if err := s.allowDiscordRate(ctx, discordProvRateNamespace, accountID, ip, discordProvRateLimit, discordProvRateWindow); err != nil {
		return nil, err
	}
	if s.discord == nil {
		return nil, ErrDiscordNotConfigured
	}
	acc, err := s.GetAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	tok, err := s.discord.IssueProvisionalToken(ctx, acc.ID)
	if err != nil {
		return nil, mapDiscordError(err)
	}
	uid, uidErr := s.resolveProvisionalTokenUID(ctx, tok)
	if uidErr != nil {
		slog.WarnContext(ctx, "Could not resolve Discord snowflake for provisional token", "error", uidErr)
	} else {
		s.cacheProvisionalDiscordUID(ctx, acc.ID, uid, tok.ExpiresIn)
	}
	now := s.now().UTC()
	return &rest.AuthDiscordProvisionalTokenResponse{
		AccessToken:    tok.AccessToken,
		TokenType:      tok.TokenType,
		ExpiresIn:      tok.ExpiresIn,
		ExpiresAt:      now.Add(time.Duration(tok.ExpiresIn) * time.Second),
		ExternalUserID: acc.ID,
		DiscordUserID:  uid,
		Scopes:         tok.Scope,
	}, nil
}

func isTransientDiscordError(err error) bool {
	if errors.Is(err, discordapi.ErrRateLimited) {
		return true
	}
	var apiErr *discordapi.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500
	}
	return errors.Is(err, discordapi.ErrUpstream)
}

func discordRetryDelay(err error, attempt int) time.Duration {
	delay := discordRetryBaseDelay << attempt
	var apiErr *discordapi.APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		delay = time.Duration(apiErr.RetryAfter * float64(time.Second))
	}
	if delay > discordRetryMaxDelay {
		return discordRetryMaxDelay
	}
	if delay <= 0 {
		return discordRetryBaseDelay
	}
	return delay
}

func (s *Service) getCurrentDiscordUserWithRetry(ctx context.Context, accessToken string) (*discordapi.User, error) {
	var lastErr error
	for attempt := range discordTransientMaxAttempts {
		user, err := s.discord.GetCurrentUser(ctx, accessToken)
		if err == nil {
			return user, nil
		}
		lastErr = err
		if !isTransientDiscordError(err) || attempt == discordTransientMaxAttempts-1 {
			return nil, err
		}
		timer := time.NewTimer(discordRetryDelay(err, attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

// ExchangeDiscordCode exchanges a PKCE OAuth2 authorization code via Confidential OAuth2.
// When req.MergeProvisional is true and the account has no existing Discord link,
// the server mints its own Bot-issued provisional token and submits it during the token exchange
// (never accepting a client-supplied token).
func (s *Service) ExchangeDiscordCode(ctx context.Context, accountID string, req rest.AuthDiscordTokenRequest, ip string) (*rest.AuthDiscordTokenResponse, error) {
	if err := s.allowDiscordRate(ctx, discordTokenRateNamespace, accountID, ip, discordTokenRateLimit, discordTokenRateWindow); err != nil {
		return nil, err
	}
	if s.discord == nil {
		return nil, ErrDiscordNotConfigured
	}
	code := strings.TrimSpace(req.Code)
	verifier := strings.TrimSpace(req.CodeVerifier)
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if code == "" || verifier == "" || redirectURI == "" {
		return nil, fmt.Errorf("%w: code, code_verifier, and redirect_uri are required", ErrInvalidRequest)
	}
	if err := validateDiscordRedirectURI(redirectURI, s.discordRedirectURI, s.discordAppID); err != nil {
		return nil, err
	}

	acc, err := s.GetAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}

	exchangeReq := discordapi.ExchangeCodeRequest{
		Code:         code,
		CodeVerifier: verifier,
		RedirectURI:  redirectURI,
	}
	merged := false
	if req.MergeProvisional {
		// Never start a provisional account merge if this account already has an active Discord link;
		// we cannot verify whether the incoming OAuth code belongs to the same Discord user until after exchange.
		existingSubject, linked, err := s.store.GetCredentialSubject(ctx, acc.ID, ProviderDiscord)
		if err != nil {
			return nil, err
		}
		if !linked || existingSubject == "" {
			prov, err := s.discord.IssueProvisionalToken(ctx, acc.ID)
			switch {
			case err == nil:
				exchangeReq.ExternalAuthType = discordapi.ExternalAuthTypeDiscordBotIssuedAccessToken
				exchangeReq.ExternalAuthToken = prov.AccessToken
				merged = true
			case errors.Is(err, discordapi.ErrUserNonProvisional):
				// Already merged into a full Discord account; proceed with regular exchange.
				merged = false
			default:
				return nil, mapDiscordError(err)
			}
		}
	}

	tok, err := s.discord.ExchangeAuthorizationCode(ctx, exchangeReq)
	if err != nil {
		return nil, mapDiscordError(err)
	}

	user, err := s.getCurrentDiscordUserWithRetry(ctx, tok.AccessToken)
	if err != nil {
		return nil, mapDiscordError(err)
	}

	now := s.now().UTC()
	if err := s.store.UpsertAccountCredential(ctx, acc.ID, ProviderDiscord, user.ID, now); err != nil {
		if errors.Is(err, ErrCredentialConflict) {
			s.bestEffortRevokeDiscordToken(ctx, tok.AccessToken)
		}
		return nil, err
	}

	return &rest.AuthDiscordTokenResponse{
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		TokenType:     tok.TokenType,
		ExpiresIn:     tok.ExpiresIn,
		ExpiresAt:     now.Add(time.Duration(tok.ExpiresIn) * time.Second),
		Scopes:        tok.Scope,
		DiscordUserID: user.ID,
		Merged:        merged,
	}, nil
}

// RefreshDiscordToken refreshes a Discord OAuth2 token via Confidential client credentials,
// re-verifies the resolved Discord user via /users/@me, and enforces credential ownership.
func (s *Service) RefreshDiscordToken(ctx context.Context, accountID, refreshToken, ip string) (*rest.AuthDiscordTokenResponse, error) {
	if err := s.allowDiscordRate(ctx, discordRefreshRateNamespace, accountID, ip, discordRefreshRateLimit, discordRefreshRateWindow); err != nil {
		return nil, err
	}
	if s.discord == nil {
		return nil, ErrDiscordNotConfigured
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, fmt.Errorf("%w: refresh_token is required", ErrInvalidRequest)
	}
	acc, err := s.GetAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}

	tok, err := s.discord.RefreshOAuthToken(ctx, refreshToken)
	if err != nil {
		return nil, mapDiscordError(err)
	}

	user, err := s.getCurrentDiscordUserWithRetry(ctx, tok.AccessToken)
	if err != nil {
		return nil, mapDiscordError(err)
	}

	now := s.now().UTC()
	if err := s.store.UpsertAccountCredential(ctx, acc.ID, ProviderDiscord, user.ID, now); err != nil {
		if errors.Is(err, ErrCredentialConflict) {
			s.bestEffortRevokeDiscordToken(ctx, tok.AccessToken)
		}
		return nil, err
	}

	return &rest.AuthDiscordTokenResponse{
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		TokenType:     tok.TokenType,
		ExpiresIn:     tok.ExpiresIn,
		ExpiresAt:     now.Add(time.Duration(tok.ExpiresIn) * time.Second),
		Scopes:        tok.Scope,
		DiscordUserID: user.ID,
	}, nil
}

// RevokeDiscordToken revokes a Discord OAuth2 token using Confidential client credentials.
func (s *Service) RevokeDiscordToken(ctx context.Context, accountID, token, ip string) error {
	if err := s.allowDiscordRate(ctx, discordRevokeRateNamespace, accountID, ip, discordRevokeRateLimit, discordRevokeRateWindow); err != nil {
		return err
	}
	if s.discord == nil {
		return ErrDiscordNotConfigured
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: token is required", ErrInvalidRequest)
	}
	if _, err := s.GetAccount(ctx, accountID); err != nil {
		return err
	}
	if err := s.discord.RevokeOAuthToken(ctx, token); err != nil {
		return mapDiscordError(err)
	}
	return nil
}
