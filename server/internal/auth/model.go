package auth

import (
	"errors"
	"strings"
	"time"
)

const (
	RoleUser      = "user"
	RoleDeveloper = "developer"
	RoleModerator = "moderator"
	RoleAdmin     = "admin"

	StatusActive    = "active"
	StatusSuspended = "suspended"
	StatusMerged    = "merged"

	AuthTypeJWT    = "jwt"
	AuthTypeAPIKey = "api_key"

	ProviderDiscord = "discord"
)

var (
	ErrInvalidToken              = errors.New("invalid token")
	ErrTokenExpired              = errors.New("token expired")
	ErrTokenReuseDetected        = errors.New("refresh token reuse detected")
	ErrAccountNotFound           = errors.New("account not found")
	ErrAccountSuspended          = errors.New("account suspended")
	ErrInsufficientScope         = errors.New("insufficient scope")
	ErrRateLimited               = errors.New("rate limited")
	ErrInvalidRotationID         = errors.New("invalid rotation id")
	ErrAPIKeyNotFound            = errors.New("api key not found")
	ErrInvalidAPIKey             = errors.New("invalid api key request")
	ErrCredentialConflict        = errors.New("credential already linked")
	ErrDiscordNotConfigured      = errors.New("discord integration not configured")
	ErrDiscordUserNonProvisional = errors.New("discord user is already merged into a non-provisional account")
	ErrDiscordUpstream           = errors.New("discord upstream error")
	ErrInvalidRequest            = errors.New("invalid request")
)

// KnownAPIKeyScopes lists all valid scopes assignable to Personal Access Tokens.
var KnownAPIKeyScopes = []string{
	"admin:*",
	"mods:*",
	"mods:read",
	"mods:write",
	"flags:*",
	"flags:read",
	"flags:write",
	"apikeys:*",
	"apikeys:read",
	"apikeys:write",
	"audit:read",
}

// Account represents a row in the accounts table.
type Account struct {
	ID           string
	Role         string
	Status       string
	MergedIntoID *string
	BucketSeed   string
	TokenVersion int
	CreatedAt    time.Time
	LastSeenAt   time.Time
}

// Session represents a rotating refresh token session.
type Session struct {
	ID                  string
	AccountID           string
	RefreshTokenHash    []byte
	ClientVersion       string
	IPHash              string
	ExpiresAt           time.Time
	CreatedAt           time.Time
	RevokedAt           *time.Time
	ReplacedBySessionID *string
	RotationIDHash      []byte
}

// APIKey represents a scoped personal access token record.
type APIKey struct {
	ID         string
	AccountID  string
	Name       string
	KeyPrefix  string
	KeyHash    []byte
	Scopes     []string
	ModIDScope *string
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
	RevokedAt  *time.Time
}

// Principal describes the authenticated caller stored in the Gin context.
type Principal struct {
	AccountID  string
	Role       string
	Status     string
	Scopes     []string
	AuthType   string
	APIKeyID   string
	ModIDScope *string
}

// HasScope checks whether the principal grants required scope.
// Wildcards "admin:*" and "<prefix>:*" match matching colon-separated scopes.
func (p *Principal) HasScope(required string) bool {
	if p == nil || required == "" {
		return false
	}
	reqPrefix, _, hasColon := strings.Cut(required, ":")
	for _, s := range p.Scopes {
		if s == required || s == "admin:*" {
			return true
		}
		if hasColon && s == reqPrefix+":*" {
			return true
		}
	}
	return false
}
