//go:build windows

package sidebar

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	discordsdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

// EnqueueInvite takes ownership of invite and displays it in the top pending section.
// The invite is automatically dropped on duplicate, dismiss, expiry (5 min), or Close().
func (s *FriendsSidebar) EnqueueInvite(invite *discordsdk.ActivityInvite, senderName string) {
	if invite == nil {
		return
	}
	added := s.pendingStore.Add(PendingEntry[*discordsdk.ActivityInvite]{
		Kind:       PendingKindInvite,
		MessageID:  invite.MessageId(),
		SenderID:   invite.SenderId(),
		SenderName: strings.TrimSpace(senderName),
		PartyID:    strings.TrimSpace(invite.PartyId()),
		Payload:    invite,
	})
	if added {
		fyne.Do(s.renderPending)
	}
}

// EnqueueJoinRequest takes ownership of invite and displays it in the top pending section.
// The invite is automatically dropped on duplicate/replacement, dismiss, room leave, expiry (5 min), or Close().
func (s *FriendsSidebar) EnqueueJoinRequest(invite *discordsdk.ActivityInvite, senderName string) {
	if invite == nil {
		return
	}
	added := s.pendingStore.Add(PendingEntry[*discordsdk.ActivityInvite]{
		Kind:       PendingKindJoinRequest,
		MessageID:  invite.MessageId(),
		SenderID:   invite.SenderId(),
		SenderName: strings.TrimSpace(senderName),
		PartyID:    strings.TrimSpace(invite.PartyId()),
		Payload:    invite,
	})
	if added {
		fyne.Do(s.renderPending)
	}
}

// ClearPendingJoinRequests removes and drops all unanswered incoming join requests
// (for example, when the host leaves or unpublishes a room).
func (s *FriendsSidebar) ClearPendingJoinRequests() {
	if s.pendingStore.ClearByKind(PendingKindJoinRequest) > 0 {
		fyne.Do(s.renderPending)
	}
}

func (s *FriendsSidebar) renderPending() {
	if s.pendingContainer == nil || s.pendingListBox == nil {
		return
	}
	entries := s.pendingStore.Snapshot()
	if len(entries) == 0 {
		s.pendingListBox.Objects = nil
		s.pendingListBox.Refresh()
		s.pendingContainer.Hide()
		return
	}

	cards := make([]fyne.CanvasObject, 0, len(entries))
	for _, snap := range entries {
		cards = append(cards, s.buildPendingCard(snap))
	}
	s.pendingListBox.Objects = cards
	s.pendingListBox.Refresh()
	s.pendingContainer.Show()
}

func (s *FriendsSidebar) buildPendingCard(snap PendingEntrySnapshot) fyne.CanvasObject {
	nameText := snap.SenderName
	if nameText == "" {
		nameText = lang.LocalizeKey("topbar.you.guest", "Guest")
	}
	nameLabel := widget.NewLabelWithStyle(nameText, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLabel.Wrapping = fyne.TextWrapOff
	nameLabel.Truncation = fyne.TextTruncateEllipsis

	kindText := lang.LocalizeKey("sidebar.pending.kind_invite", "Room Invite")
	if snap.Kind == PendingKindJoinRequest {
		kindText = lang.LocalizeKey("sidebar.pending.kind_join_request", "Join Request")
	}
	kindLabel := uitheme.NewSecondaryLabel(kindText)
	kindLabel.Wrapping = fyne.TextWrapOff
	kindLabel.Truncation = fyne.TextTruncateEllipsis

	id := snap.ID
	kind := snap.Kind

	acceptBtn := widget.NewButtonWithIcon("", theme.ConfirmIcon(), func() {
		entry, ok := s.pendingStore.Take(id)
		if !ok {
			s.renderPending()
			return
		}
		s.renderPending()
		switch kind {
		case PendingKindInvite:
			if s.cb.OnAcceptInvite != nil {
				s.cb.OnAcceptInvite(entry.Payload)
			} else if entry.Payload != nil {
				entry.Payload.Drop()
			}
		case PendingKindJoinRequest:
			if s.cb.OnAcceptJoinRequest != nil {
				s.cb.OnAcceptJoinRequest(entry.Payload)
			} else if entry.Payload != nil {
				entry.Payload.Drop()
			}
		default:
			if entry.Payload != nil {
				entry.Payload.Drop()
			}
		}
	})
	acceptBtn.Importance = widget.HighImportance

	rejectBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() {
		s.pendingStore.Dismiss(id)
		s.renderPending()
	})
	rejectBtn.Importance = widget.LowImportance

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	bg.CornerRadius = theme.InputRadiusSize()
	bg.StrokeColor = theme.Color(theme.ColorNamePrimary)
	bg.StrokeWidth = 1

	row := container.NewBorder(
		nil,
		nil,
		uicommon.NewDiscordBadgeIcon(16),
		container.NewHBox(acceptBtn, rejectBtn),
		container.NewVBox(nameLabel, kindLabel),
	)
	return container.NewPadded(container.NewStack(bg, container.NewPadded(row)))
}
