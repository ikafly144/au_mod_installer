package auth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

type fakeDiscordClient struct {
	issueProvFn    func(ctx context.Context, externalUserID string) (*discordapi.ProvisionalTokenResponse, error)
	exchangeCodeFn func(ctx context.Context, req discordapi.ExchangeCodeRequest) (*discordapi.OAuthTokenResponse, error)
	refreshFn      func(ctx context.Context, refreshToken string) (*discordapi.OAuthTokenResponse, error)
	revokeFn       func(ctx context.Context, token string) error
	getUserFn      func(ctx context.Context, bearerAccessToken string) (*discordapi.User, error)
}

func (f *fakeDiscordClient) IssueProvisionalToken(ctx context.Context, externalUserID string) (*discordapi.ProvisionalTokenResponse, error) {
	if f.issueProvFn != nil {
		return f.issueProvFn(ctx, externalUserID)
	}
	return nil, errors.New("unexpected IssueProvisionalToken")
}

func (f *fakeDiscordClient) ExchangeAuthorizationCode(ctx context.Context, req discordapi.ExchangeCodeRequest) (*discordapi.OAuthTokenResponse, error) {
	if f.exchangeCodeFn != nil {
		return f.exchangeCodeFn(ctx, req)
	}
	return nil, errors.New("unexpected ExchangeAuthorizationCode")
}

func (f *fakeDiscordClient) RefreshOAuthToken(ctx context.Context, refreshToken string) (*discordapi.OAuthTokenResponse, error) {
	if f.refreshFn != nil {
		return f.refreshFn(ctx, refreshToken)
	}
	return nil, errors.New("unexpected RefreshOAuthToken")
}

func (f *fakeDiscordClient) RevokeOAuthToken(ctx context.Context, token string) error {
	if f.revokeFn != nil {
		return f.revokeFn(ctx, token)
	}
	return nil
}

func (f *fakeDiscordClient) GetCurrentUser(ctx context.Context, bearerAccessToken string) (*discordapi.User, error) {
	if f.getUserFn != nil {
		return f.getUserFn(ctx, bearerAccessToken)
	}
	return nil, errors.New("unexpected GetCurrentUser")
}

func (f *fakeDiscordClient) CreateLobby(context.Context, discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
	return nil, errors.New("unexpected CreateLobby")
}

func (f *fakeDiscordClient) UpdateLobby(context.Context, string, discordapi.UpdateLobbyRequest) (*discordapi.Lobby, error) {
	return nil, errors.New("unexpected UpdateLobby")
}

func (f *fakeDiscordClient) AddLobbyMember(context.Context, string, string, map[string]string, int) (*discordapi.LobbyMember, error) {
	return nil, errors.New("unexpected AddLobbyMember")
}

func (f *fakeDiscordClient) RemoveLobbyMember(context.Context, string, string) error {
	return errors.New("unexpected RemoveLobbyMember")
}

func (f *fakeDiscordClient) DeleteLobby(context.Context, string) error {
	return errors.New("unexpected DeleteLobby")
}

func newTestDiscordAuthService(t *testing.T, dc discordapi.Client, redirectURI string) (*Service, *MemoryStore, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStoreWithAudit(audit.NewMemoryStore())
	tokens, err := NewTokenManager(bytes.Repeat([]byte{0x44}, 32), 20*time.Minute)
	require.NoError(t, err)
	svc, err := NewService(ServiceOptions{
		Store:              store,
		Tokens:             tokens,
		Limiter:            ratelimit.New(valkey.NewMemoryStore()),
		IPHashSalt:         "test-salt",
		Now:                func() time.Time { return now },
		Discord:            dc,
		DiscordAppID:       1472154358291501171,
		DiscordRedirectURI: redirectURI,
	})
	require.NoError(t, err)
	return svc, store, now
}

func TestValidateDiscordRedirectURI(t *testing.T) {
	const appID uint64 = 1234567890
	// Configured loopback URI allows exact match and ephemeral port change.
	require.NoError(t, validateDiscordRedirectURI("http://127.0.0.1/callback", "http://127.0.0.1/callback", appID))
	require.NoError(t, validateDiscordRedirectURI("http://127.0.0.1:54321/callback", "http://127.0.0.1/callback", appID))
	assert.Error(t, validateDiscordRedirectURI("http://127.0.0.1:54321/other", "http://127.0.0.1/callback", appID))
	assert.Error(t, validateDiscordRedirectURI("http://127.0.0.1/callback?a=1", "http://127.0.0.1/callback", appID))
	assert.Error(t, validateDiscordRedirectURI("https://evil.example/callback", "http://127.0.0.1/callback", appID))
	assert.Error(t, validateDiscordRedirectURI("http://127.0.0.1/callback#frag", "http://127.0.0.1/callback", appID))

	// Unconfigured allows loopback http and discord-<appID> scheme only.
	require.NoError(t, validateDiscordRedirectURI("http://localhost:12345/cb", "", appID))
	require.NoError(t, validateDiscordRedirectURI("http://[::1]:12345/cb", "", appID))
	require.NoError(t, validateDiscordRedirectURI("discord-1234567890:/authorize/callback", "", appID))
	assert.Error(t, validateDiscordRedirectURI("discord-9999999999:/authorize/callback", "", appID))
	assert.Error(t, validateDiscordRedirectURI("https://example.com/cb", "", appID))
	assert.Error(t, validateDiscordRedirectURI("http://u:p@127.0.0.1/cb", "", appID))
}

func TestService_IssueDiscordProvisionalToken(t *testing.T) {
	ctx := context.Background()
	var mode string
	dc := &fakeDiscordClient{
		issueProvFn: func(_ context.Context, extID string) (*discordapi.ProvisionalTokenResponse, error) {
			switch mode {
			case "non_provisional":
				return nil, &discordapi.APIError{StatusCode: 400, Code: discordapi.CodeUserNonProvisional, Message: "non-provisional"}
			case "rate_limited":
				return nil, &discordapi.APIError{StatusCode: 429, Message: "slow down"}
			default:
				return &discordapi.ProvisionalTokenResponse{
					AccessToken: "prov-" + extID,
					TokenType:   "Bearer",
					ExpiresIn:   604800,
					Scope:       "sdk.social_layer",
				}, nil
			}
		},
	}

	svc, _, now := newTestDiscordAuthService(t, dc, "http://127.0.0.1/callback")
	acc, err := svc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.1")
	require.NoError(t, err)

	res, err := svc.IssueDiscordProvisionalToken(ctx, acc.AccountID, "198.51.100.1")
	require.NoError(t, err)
	assert.Equal(t, "prov-"+acc.AccountID, res.AccessToken)
	assert.Equal(t, acc.AccountID, res.ExternalUserID)
	assert.Equal(t, now.Add(604800*time.Second), res.ExpiresAt)

	mode = "non_provisional"
	_, err = svc.IssueDiscordProvisionalToken(ctx, acc.AccountID, "198.51.100.1")
	assert.ErrorIs(t, err, ErrDiscordUserNonProvisional)

	mode = "rate_limited"
	_, err = svc.IssueDiscordProvisionalToken(ctx, acc.AccountID, "198.51.100.1")
	assert.ErrorIs(t, err, ErrRateLimited)

	// Unconfigured client returns ErrDiscordNotConfigured.
	unconfigured, _, _ := newTestDiscordAuthService(t, nil, "")
	acc2, err := unconfigured.CreateAnonymous(ctx, "v2.1.0", "198.51.100.2")
	require.NoError(t, err)
	_, err = unconfigured.IssueDiscordProvisionalToken(ctx, acc2.AccountID, "198.51.100.2")
	assert.ErrorIs(t, err, ErrDiscordNotConfigured)
}

func TestService_ExchangeDiscordCode_MergeConflictsAndRefresh(t *testing.T) {
	ctx := context.Background()
	var (
		lastExchangeReq discordapi.ExchangeCodeRequest
		provErr         error
		userByToken     = map[string]string{
			"access-u1": "100000000000000001",
			"access-u2": "100000000000000002",
			"access-r1": "100000000000000001",
		}
		revokedTokens []string
	)
	dc := &fakeDiscordClient{
		issueProvFn: func(_ context.Context, extID string) (*discordapi.ProvisionalTokenResponse, error) {
			if provErr != nil {
				return nil, provErr
			}
			return &discordapi.ProvisionalTokenResponse{
				AccessToken: "server-prov-" + extID,
				TokenType:   "Bearer",
				ExpiresIn:   604800,
			}, nil
		},
		exchangeCodeFn: func(_ context.Context, req discordapi.ExchangeCodeRequest) (*discordapi.OAuthTokenResponse, error) {
			lastExchangeReq = req
			tok := "access-u1"
			if req.Code == "code-u2" {
				tok = "access-u2"
			}
			return &discordapi.OAuthTokenResponse{
				AccessToken:  tok,
				RefreshToken: "refresh-" + tok,
				TokenType:    "Bearer",
				ExpiresIn:    3600,
				Scope:        "identify",
			}, nil
		},
		refreshFn: func(_ context.Context, refreshToken string) (*discordapi.OAuthTokenResponse, error) {
			if refreshToken == "refresh-u2" {
				return &discordapi.OAuthTokenResponse{
					AccessToken:  "access-u2",
					RefreshToken: "refresh-u2-new",
					TokenType:    "Bearer",
					ExpiresIn:    3600,
				}, nil
			}
			return &discordapi.OAuthTokenResponse{
				AccessToken:  "access-r1",
				RefreshToken: "refresh-r1-new",
				TokenType:    "Bearer",
				ExpiresIn:    3600,
			}, nil
		},
		getUserFn: func(_ context.Context, bearer string) (*discordapi.User, error) {
			id, ok := userByToken[bearer]
			if !ok {
				return nil, discordapi.ErrUnauthorized
			}
			return &discordapi.User{ID: id, Username: "user-" + id}, nil
		},
		revokeFn: func(_ context.Context, token string) error {
			revokedTokens = append(revokedTokens, token)
			return nil
		},
	}

	svc, _, _ := newTestDiscordAuthService(t, dc, "http://127.0.0.1/callback")
	acc1, err := svc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.1")
	require.NoError(t, err)
	acc2, err := svc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.2")
	require.NoError(t, err)

	// 1. Provisional merge uses server-minted Bot provisional token.
	exRes, err := svc.ExchangeDiscordCode(ctx, acc1.AccountID, rest.AuthDiscordTokenRequest{
		Code:             "code-u1",
		CodeVerifier:     "verifier-1",
		RedirectURI:      "http://127.0.0.1:49152/callback",
		MergeProvisional: true,
	}, "198.51.100.1")
	require.NoError(t, err)
	assert.True(t, exRes.Merged)
	assert.Equal(t, "100000000000000001", exRes.DiscordUserID)
	assert.Equal(t, discordapi.ExternalAuthTypeDiscordBotIssuedAccessToken, lastExchangeReq.ExternalAuthType)
	assert.Equal(t, "server-prov-"+acc1.AccountID, lastExchangeReq.ExternalAuthToken)

	// GetMe reflects linked provider and verified discord_user_id.
	me, err := svc.GetMe(ctx, acc1.AccountID)
	require.NoError(t, err)
	assert.Equal(t, []string{ProviderDiscord}, me.Providers)
	assert.Equal(t, "100000000000000001", me.DiscordUserID)

	// 2. When account is already linked to U1, MergeProvisional=true must NOT mint a provisional
	// token or send external_auth_token (prevents starting a merge against a conflicting account).
	provCalled := false
	dc.issueProvFn = func(_ context.Context, _ string) (*discordapi.ProvisionalTokenResponse, error) {
		provCalled = true
		return nil, errors.New("should not mint provisional token when already linked")
	}
	lastExchangeReq = discordapi.ExchangeCodeRequest{}
	revokedTokens = nil
	_, err = svc.ExchangeDiscordCode(ctx, acc1.AccountID, rest.AuthDiscordTokenRequest{
		Code:             "code-u2",
		CodeVerifier:     "verifier-1",
		RedirectURI:      "http://127.0.0.1/callback",
		MergeProvisional: true,
	}, "198.51.100.1")
	assert.ErrorIs(t, err, ErrCredentialConflict)
	assert.False(t, provCalled, "must not call IssueProvisionalToken when account already has a Discord link")
	assert.Empty(t, lastExchangeReq.ExternalAuthToken, "must not send external_auth_token when account already has a Discord link")
	assert.Equal(t, []string{"access-u2"}, revokedTokens)

	// 2b. For an unlinked account that is already non-provisional (530010), merge falls back to regular exchange.
	dc.issueProvFn = func(_ context.Context, extID string) (*discordapi.ProvisionalTokenResponse, error) {
		if provErr != nil {
			return nil, provErr
		}
		return &discordapi.ProvisionalTokenResponse{
			AccessToken: "server-prov-" + extID,
			TokenType:   "Bearer",
			ExpiresIn:   604800,
		}, nil
	}
	provErr = &discordapi.APIError{StatusCode: 400, Code: discordapi.CodeUserNonProvisional, Message: "already merged"}
	exRes, err = svc.ExchangeDiscordCode(ctx, acc2.AccountID, rest.AuthDiscordTokenRequest{
		Code:             "code-u2",
		CodeVerifier:     "verifier-1",
		RedirectURI:      "http://127.0.0.1/callback",
		MergeProvisional: true,
	}, "198.51.100.2")
	require.NoError(t, err)
	assert.False(t, exRes.Merged)
	assert.Empty(t, lastExchangeReq.ExternalAuthToken)
	provErr = nil

	// Use a fresh unlinked account for the remaining conflict checks against acc1.
	acc3, err := svc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.3")
	require.NoError(t, err)

	// 3. Linking same Discord ID to another account returns ErrCredentialConflict and best-effort revokes.
	revokedTokens = nil
	_, err = svc.ExchangeDiscordCode(ctx, acc3.AccountID, rest.AuthDiscordTokenRequest{
		Code:         "code-u1",
		CodeVerifier: "verifier-2",
		RedirectURI:  "http://127.0.0.1/callback",
	}, "198.51.100.3")
	assert.ErrorIs(t, err, ErrCredentialConflict)
	assert.Equal(t, []string{"access-u1"}, revokedTokens)

	// 4. Replacing an already linked Discord ID on the same account returns ErrCredentialConflict and best-effort revokes.
	revokedTokens = nil
	_, err = svc.ExchangeDiscordCode(ctx, acc1.AccountID, rest.AuthDiscordTokenRequest{
		Code:         "code-u2",
		CodeVerifier: "verifier-3",
		RedirectURI:  "http://127.0.0.1/callback",
	}, "198.51.100.1")
	assert.ErrorIs(t, err, ErrCredentialConflict)
	assert.Equal(t, []string{"access-u2"}, revokedTokens)

	// 5. Invalid redirect URI fails with ErrInvalidRequest.
	_, err = svc.ExchangeDiscordCode(ctx, acc3.AccountID, rest.AuthDiscordTokenRequest{
		Code:         "code-u2",
		CodeVerifier: "verifier-4",
		RedirectURI:  "https://attacker.example/callback",
	}, "198.51.100.3")
	assert.ErrorIs(t, err, ErrInvalidRequest)

	// 6. Refresh retries transient /users/@me errors (429 with RetryAfter) and succeeds.
	getUserAttempts := 0
	dc.getUserFn = func(_ context.Context, bearer string) (*discordapi.User, error) {
		if bearer == "access-r1" && getUserAttempts == 0 {
			getUserAttempts++
			return nil, &discordapi.APIError{StatusCode: 429, Message: "rate limited", RetryAfter: 0.01}
		}
		id, ok := userByToken[bearer]
		if !ok {
			return nil, discordapi.ErrUnauthorized
		}
		return &discordapi.User{ID: id, Username: "user-" + id}, nil
	}
	refRes, err := svc.RefreshDiscordToken(ctx, acc1.AccountID, "refresh-access-u1", "198.51.100.1")
	require.NoError(t, err)
	assert.Equal(t, "100000000000000001", refRes.DiscordUserID)
	assert.Equal(t, 1, getUserAttempts)

	revokedTokens = nil
	_, err = svc.RefreshDiscordToken(ctx, acc1.AccountID, "refresh-u2", "198.51.100.1")
	assert.ErrorIs(t, err, ErrCredentialConflict)
	assert.Equal(t, []string{"access-u2"}, revokedTokens)

	// 7. Revoke succeeds.
	revokedTokens = nil
	require.NoError(t, svc.RevokeDiscordToken(ctx, acc1.AccountID, "access-r1", "198.51.100.1"))
	assert.Equal(t, []string{"access-r1"}, revokedTokens)
}

func TestService_ResolveDiscordSDKUserID(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	store := NewMemoryStoreWithAudit(audit.NewMemoryStore())
	tokens, err := NewTokenManager(bytes.Repeat([]byte{0x45}, 32), 20*time.Minute)
	require.NoError(t, err)

	issueCalls := 0
	dc := &fakeDiscordClient{
		issueProvFn: func(_ context.Context, extID string) (*discordapi.ProvisionalTokenResponse, error) {
			issueCalls++
			// JWT payload {"sub":"900000000000000001"} base64url-encoded:
			return &discordapi.ProvisionalTokenResponse{
				AccessToken: "prov-" + extID,
				TokenType:   "Bearer",
				ExpiresIn:   604800,
				IDToken:     "hdr.eyJzdWIiOiI5MDAwMDAwMDAwMDAwMDAwMDEifQ.sig",
			}, nil
		},
	}

	svc, err := NewService(ServiceOptions{
		Store:        store,
		Tokens:       tokens,
		Valkey:       vk,
		IPHashSalt:   "test-salt",
		Now:          func() time.Time { return now },
		Discord:      dc,
		DiscordAppID: 12345,
	})
	require.NoError(t, err)

	acc, err := svc.CreateAnonymous(ctx, "v2.1.0", "198.51.100.1")
	require.NoError(t, err)

	// First resolve mints provisional token, extracts JWT sub, and caches in Valkey.
	uid, err := svc.ResolveDiscordSDKUserID(ctx, acc.AccountID)
	require.NoError(t, err)
	assert.Equal(t, "900000000000000001", uid)
	assert.Equal(t, 1, issueCalls)

	// Second resolve hits Valkey cache without calling Discord again.
	uid2, err := svc.ResolveDiscordSDKUserID(ctx, acc.AccountID)
	require.NoError(t, err)
	assert.Equal(t, "900000000000000001", uid2)
	assert.Equal(t, 1, issueCalls)

	// Linked full Discord credential always takes precedence over cached provisional ID.
	require.NoError(t, store.UpsertAccountCredential(ctx, acc.AccountID, ProviderDiscord, "111222333444555666", now))
	uid3, err := svc.ResolveDiscordSDKUserID(ctx, acc.AccountID)
	require.NoError(t, err)
	assert.Equal(t, "111222333444555666", uid3)
	assert.Equal(t, 1, issueCalls)
}
