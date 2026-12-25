package discord

import (
	discord "github.com/ikafly144/discord_social_sdk"
)

// PresenceStatus represents a Discord user's presence without leaking SDK enum types.
type PresenceStatus int

const (
	PresenceOffline PresenceStatus = iota
	PresenceOnline
	PresenceIdle
	PresenceStreaming
	PresenceDnd
	PresenceInvisible
)

// IsOnline reports whether the status represents an online/visible presence.
func (s PresenceStatus) IsOnline() bool {
	return s != PresenceOffline && s != PresenceInvisible
}

func presenceStatusFromSDK(st discord.StatusType) PresenceStatus {
	switch st {
	case discord.StatusTypeOnline:
		return PresenceOnline
	case discord.StatusTypeIdle:
		return PresenceIdle
	case discord.StatusTypeStreaming:
		return PresenceStreaming
	case discord.StatusTypeDnd:
		return PresenceDnd
	case discord.StatusTypeInvisible:
		return PresenceInvisible
	case discord.StatusTypeOffline:
		return PresenceOffline
	default:
		return PresenceOffline
	}
}
