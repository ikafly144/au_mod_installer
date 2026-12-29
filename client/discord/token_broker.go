package discord

import (
	"context"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

// TokenBroker mediates Discord OAuth2 and Bot-issued provisional tokens via the Mod of Us server.
type TokenBroker interface {
	GetAuthMe(ctx context.Context) (*commonrest.AuthMeResponse, error)
	IssueDiscordProvisionalToken(ctx context.Context) (*commonrest.AuthDiscordProvisionalTokenResponse, error)
	ExchangeDiscordCode(ctx context.Context, req commonrest.AuthDiscordTokenRequest) (*commonrest.AuthDiscordTokenResponse, error)
	RefreshDiscordToken(ctx context.Context, refreshToken string) (*commonrest.AuthDiscordTokenResponse, error)
	RevokeDiscordToken(ctx context.Context, token string) error
}
