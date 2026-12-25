package core

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	sdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
)

type sdkInvitePayload struct {
	once   sync.Once
	invite *sdk.ActivityInvite
}

func newSDKInvitePayload(invite *sdk.ActivityInvite) *sdkInvitePayload {
	return &sdkInvitePayload{invite: invite}
}

func (p *sdkInvitePayload) Drop() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if p.invite != nil {
			p.invite.Drop()
			p.invite = nil
		}
	})
}

type discordInviteTransport struct {
	ds *discord.DiscordService
}

func (t discordInviteTransport) AcceptInvite(payload invites.Payload, cb func(secret string, err error)) {
	sdkPayload, ok := payload.(*sdkInvitePayload)
	if !ok || sdkPayload == nil || sdkPayload.invite == nil || t.ds == nil {
		if cb != nil {
			cb("", discord.ErrNotLoggedIn)
		}
		return
	}
	t.ds.AcceptActivityInvite(sdkPayload.invite, cb)
}

func (t discordInviteTransport) AcceptJoinRequest(payload invites.Payload, cb func(err error)) {
	sdkPayload, ok := payload.(*sdkInvitePayload)
	if !ok || sdkPayload == nil || sdkPayload.invite == nil || t.ds == nil {
		if cb != nil {
			cb(discord.ErrNotLoggedIn)
		}
		return
	}
	t.ds.SendActivityJoinRequestReply(sdkPayload.invite, cb)
}

// InviteEventHandlers receives UI-facing notifications when Discord delivers invites or join requests.
type InviteEventHandlers struct {
	OnInviteReceived          func(senderName string)
	OnJoinRequestReceived     func(senderName string)
	OnJoinRequestAutoAccepted func(senderName string)
}

func (a *App) discordUserDisplayName(userID uint64) string {
	if a != nil && a.DiscordService != nil {
		return a.DiscordService.GetUserDisplayName(userID)
	}
	return fmt.Sprintf("User %d", userID)
}

// BindDiscordActivityHandlers registers join-link and activity-invite callbacks on DiscordService.
// Incoming invites are cloned, wrapped with drop-once lifecycle guards, and routed into a.Invites.
func (a *App) BindDiscordActivityHandlers(onJoinLink func(secret string), handlers InviteEventHandlers) func() {
	if a == nil || a.DiscordService == nil {
		return func() {}
	}
	a.DiscordService.SetActivityJoinCallback(onJoinLink)
	cbID := a.DiscordService.AddActivityInviteCallback(func(invite *sdk.ActivityInvite) {
		if invite == nil {
			return
		}
		cloned := new(sdk.ActivityInvite)
		cloned.Clone(invite)
		wrapped := newSDKInvitePayload(cloned)

		switch cloned.Type() {
		case sdk.ActivityActionTypesJoinRequest:
			senderID := cloned.SenderId()
			senderName := a.discordUserDisplayName(senderID)

			if a.Preferences().BoolWithFallback("public_party", true) {
				a.DiscordService.SendActivityJoinRequestReply(cloned, func(err error) {
					defer wrapped.Drop()
					if err != nil {
						slog.Warn("Failed to auto-accept Discord join request", "error", err, "senderID", senderID)
						return
					}
					if handlers.OnJoinRequestAutoAccepted != nil {
						handlers.OnJoinRequestAutoAccepted(senderName)
					}
				})
				return
			}

			if a.Invites.Enqueue(invites.IncomingInvite{
				Kind:       invites.KindJoinRequest,
				MessageID:  cloned.MessageId(),
				SenderID:   senderID,
				SenderName: strings.TrimSpace(senderName),
				PartyID:    strings.TrimSpace(cloned.PartyId()),
				Payload:    wrapped,
			}) && handlers.OnJoinRequestReceived != nil {
				handlers.OnJoinRequestReceived(senderName)
			}

		case sdk.ActivityActionTypesJoin:
			if a.Invites.MarkInviteMessageHandled(cloned.MessageId()) {
				wrapped.Drop()
				return
			}
			senderID := cloned.SenderId()
			senderName := a.discordUserDisplayName(senderID)

			if a.Invites.Enqueue(invites.IncomingInvite{
				Kind:       invites.KindInvite,
				MessageID:  cloned.MessageId(),
				SenderID:   senderID,
				SenderName: strings.TrimSpace(senderName),
				PartyID:    strings.TrimSpace(cloned.PartyId()),
				Payload:    wrapped,
			}) && handlers.OnInviteReceived != nil {
				handlers.OnInviteReceived(senderName)
			}

		default:
			wrapped.Drop()
		}
	})
	return func() {
		a.DiscordService.RemoveActivityInviteCallback(cbID)
	}
}
