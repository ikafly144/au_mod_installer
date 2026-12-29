package discordapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

const (
	DefaultBaseURL = "https://discord.com/api/v10"
	// ExternalAuthTypeDiscordBotIssuedAccessToken is Discord's external_auth_type
	// for provisional tokens minted via POST /partner-sdk/token/bot.
	ExternalAuthTypeDiscordBotIssuedAccessToken = "DISCORD_BOT_ISSUED_ACCESS_TOKEN"

	// CodeUserNonProvisional is returned by Discord when POST /partner-sdk/token/bot
	// is called for an external_user_id that was already merged into a full Discord account.
	CodeUserNonProvisional = 530010
)

var (
	ErrNotConfigured      = errors.New("discord api client not configured")
	ErrUserNonProvisional = errors.New("discord external user is already merged into a non-provisional account")
	ErrUnauthorized       = errors.New("discord api unauthorized")
	ErrRateLimited        = errors.New("discord api rate limited")
	ErrNotFound           = errors.New("discord api resource not found")
	ErrBadRequest         = errors.New("discord api bad request")
	ErrUpstream           = errors.New("discord api upstream error")
)

// Config configures a Discord REST API v10 HTTPClient.
type Config struct {
	AppID        uint64
	BotToken     string
	ClientSecret string
	BaseURL      string
	HTTPClient   *http.Client
}

// APIError captures structured error details returned by Discord REST endpoints.
type APIError struct {
	StatusCode int
	Code       int
	Message    string
	RetryAfter float64
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("discord api error (status=%d code=%d): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("discord api error (status=%d): %s", e.StatusCode, e.Message)
}

func (e *APIError) Unwrap() error {
	if e.Code == CodeUserNonProvisional {
		return ErrUserNonProvisional
	}
	switch e.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusBadRequest:
		return ErrBadRequest
	default:
		return ErrUpstream
	}
}

// ProvisionalTokenResponse is returned by POST /partner-sdk/token/bot.
type ProvisionalTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope,omitempty"`
	IDToken     string `json:"id_token,omitempty"`
}

// ExchangeCodeRequest holds parameters for Confidential OAuth2 authorization code exchange.
type ExchangeCodeRequest struct {
	Code              string
	CodeVerifier      string
	RedirectURI       string
	ExternalAuthType  string
	ExternalAuthToken string
}

// OAuthTokenResponse is returned by POST /oauth2/token.
type OAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope,omitempty"`
}

// User represents the subset of GET /users/@me fields verified by the server.
type User struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
}

// LobbyMember describes a member inside a Bot-managed Discord Lobby.
type LobbyMember struct {
	ID       string            `json:"id"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Flags    int               `json:"flags,omitempty"`
}

// LinkedChannel represents an optional guild channel linked to a Lobby.
type LinkedChannel struct {
	ID      string `json:"id"`
	GuildID string `json:"guild_id"`
	Name    string `json:"name,omitempty"`
}

// Lobby represents a Discord Social SDK Lobby managed via Bot Token endpoints.
type Lobby struct {
	ID            string            `json:"id"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Members       []LobbyMember     `json:"members,omitempty"`
	LinkedChannel *LinkedChannel    `json:"linked_channel,omitempty"`
}

// CreateLobbyRequest holds parameters for POST /lobbies (Bot Token).
type CreateLobbyRequest struct {
	Metadata           map[string]string `json:"metadata,omitempty"`
	Members            []LobbyMember     `json:"members,omitempty"`
	IdleTimeoutSeconds int               `json:"idle_timeout_seconds,omitempty"`
	Flags              int               `json:"flags,omitempty"`
}

// UpdateLobbyRequest holds parameters for PATCH /lobbies/{lobby_id} (Bot Token).
type UpdateLobbyRequest struct {
	Metadata           map[string]string `json:"metadata,omitempty"`
	Members            []LobbyMember     `json:"members,omitempty"`
	IdleTimeoutSeconds int               `json:"idle_timeout_seconds,omitempty"`
	Flags              *int              `json:"flags,omitempty"`
}

// Client defines the Discord REST API v10 operations used by server domain services.
type Client interface {
	IssueProvisionalToken(ctx context.Context, externalUserID string) (*ProvisionalTokenResponse, error)
	ExchangeAuthorizationCode(ctx context.Context, req ExchangeCodeRequest) (*OAuthTokenResponse, error)
	RefreshOAuthToken(ctx context.Context, refreshToken string) (*OAuthTokenResponse, error)
	RevokeOAuthToken(ctx context.Context, token string) error
	GetCurrentUser(ctx context.Context, bearerAccessToken string) (*User, error)
	CreateLobby(ctx context.Context, req CreateLobbyRequest) (*Lobby, error)
	UpdateLobby(ctx context.Context, lobbyID string, req UpdateLobbyRequest) (*Lobby, error)
	AddLobbyMember(ctx context.Context, lobbyID, userID string, metadata map[string]string, flags int) (*LobbyMember, error)
	RemoveLobbyMember(ctx context.Context, lobbyID, userID string) error
	DeleteLobby(ctx context.Context, lobbyID string) error
}
