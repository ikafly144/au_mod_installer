package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	sdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/core/friends"
	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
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

type nativeInvitePayload struct {
	joinURL string
}

func (p *nativeInvitePayload) Drop() {}

type nativeJoinRequestPayload struct {
	roomID             string
	requesterAccountID string
}

func (p *nativeJoinRequestPayload) Drop() {}

type compositeInviteTransport struct {
	ds      *discord.DiscordService
	friends *friends.Service
}

var (
	_ invites.Transport           = compositeInviteTransport{}
	_ invites.JoinRequestRejector = compositeInviteTransport{}
)

func (t compositeInviteTransport) AcceptInvite(payload invites.Payload, cb func(secret string, err error)) {
	switch p := payload.(type) {
	case *nativeInvitePayload:
		if p == nil || p.joinURL == "" {
			if cb != nil {
				cb("", fmt.Errorf("missing invite join url"))
			}
			return
		}
		if cb != nil {
			cb(p.joinURL, nil)
		}
	case *sdkInvitePayload:
		if p == nil || p.invite == nil || t.ds == nil {
			if cb != nil {
				cb("", discord.ErrNotLoggedIn)
			}
			return
		}
		t.ds.AcceptActivityInvite(p.invite, cb)
	default:
		if cb != nil {
			cb("", discord.ErrNotLoggedIn)
		}
	}
}

func (t compositeInviteTransport) AcceptJoinRequest(payload invites.Payload, cb func(err error)) {
	t.replyJoinRequest(payload, true, cb)
}

func (t compositeInviteTransport) RejectJoinRequest(payload invites.Payload, cb func(err error)) {
	switch p := payload.(type) {
	case *nativeJoinRequestPayload:
		t.replyJoinRequest(p, false, cb)
	default:
		if cb != nil {
			cb(nil)
		}
	}
}

func (t compositeInviteTransport) replyJoinRequest(payload invites.Payload, approve bool, cb func(err error)) {
	switch p := payload.(type) {
	case *nativeJoinRequestPayload:
		if p == nil || t.friends == nil {
			if cb != nil {
				cb(fmt.Errorf("native friends service unavailable"))
			}
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := t.friends.ReplyRoomJoinRequest(ctx, p.roomID, p.requesterAccountID, approve)
			if cb != nil {
				cb(err)
			}
		}()
	case *sdkInvitePayload:
		if p == nil || p.invite == nil || t.ds == nil {
			if cb != nil {
				cb(discord.ErrNotLoggedIn)
			}
			return
		}
		if approve {
			t.ds.SendActivityJoinRequestReply(p.invite, cb)
		} else if cb != nil {
			cb(nil)
		}
	default:
		if cb != nil {
			cb(discord.ErrNotLoggedIn)
		}
	}
}

// BindNativeFriendsHandlers wires SSE room invite / join-request events from App.Friends
// into App.Invites and the launcher's join-link handler.
func (a *App) BindNativeFriendsHandlers(onJoinLink func(secret string), handlers InviteEventHandlers) {
	if a == nil || a.Friends == nil {
		return
	}
	a.Friends.SetCallbacks(friends.EventCallbacks{
		OnRoomInviteReceived: func(p commonrest.RoomInvitePayload) {
			senderName := strings.TrimSpace(p.FromDisplayName)
			if a.Invites.Enqueue(invites.IncomingInvite{
				ID:              "native-inv-" + p.InviteID,
				Kind:            invites.KindInvite,
				Source:          "native",
				SenderAccountID: p.FromAccountID,
				SenderName:      senderName,
				RoomID:          p.RoomID,
				Payload:         &nativeInvitePayload{joinURL: p.JoinURL},
			}) && handlers.OnInviteReceived != nil {
				handlers.OnInviteReceived(senderName)
			}
		},
		OnRoomJoinRequestReceived: func(p commonrest.RoomJoinRequestPayload) {
			senderName := strings.TrimSpace(p.RequesterDisplayName)
			if a.Invites.Enqueue(invites.IncomingInvite{
				Kind:            invites.KindJoinRequest,
				Source:          "native",
				SenderAccountID: p.RequesterAccountID,
				SenderName:      senderName,
				RoomID:          p.RoomID,
				Payload: &nativeJoinRequestPayload{
					roomID:             p.RoomID,
					requesterAccountID: p.RequesterAccountID,
				},
			}) && handlers.OnJoinRequestReceived != nil {
				handlers.OnJoinRequestReceived(senderName)
			}
		},
		OnRoomJoinApproved: func(p commonrest.RoomJoinRequestPayload) {
			if p.JoinURL != "" && onJoinLink != nil {
				onJoinLink(p.JoinURL)
			}
		},
	})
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
