package discord

import (
	"fmt"
	"strings"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

var (
	ErrNotLoggedIn         = &DiscordError{"not logged in"}
	ErrNotConnectedToLobby = &DiscordError{"not connected to a lobby"}
	ErrVoiceCallFailed     = &DiscordError{"voice call failed"}
)

type DiscordError struct {
	Message string
}

func (e *DiscordError) Error() string {
	return e.Message
}

func clientResultError(op string, res *discord.ClientResult) error {
	if res == nil {
		return fmt.Errorf("%s: unknown discord error", op)
	}
	status := res.Status()
	code := res.ErrorCode()
	msg := strings.TrimSpace(res.Error())
	lower := strings.ToLower(msg)
	if status == 429 || code == 429 || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many") {
		return fmt.Errorf("%s: %w (status=%d code=%d msg=%s)", op, proximity.ErrRateLimited, status, code, msg)
	}
	if msg != "" {
		return fmt.Errorf("%s: %s (status=%d code=%d)", op, msg, status, code)
	}
	return fmt.Errorf("%s: status=%d code=%d", op, status, code)
}
