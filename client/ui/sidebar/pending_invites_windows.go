//go:build windows

package sidebar

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

func (s *FriendsSidebar) renderPending() {
	if s.pendingContainer == nil || s.pendingListBox == nil {
		return
	}
	var entries []invites.PendingInvite
	if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
		entries = s.state.Core.Invites.Snapshot()
	}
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

func (s *FriendsSidebar) buildPendingCard(snap invites.PendingInvite) fyne.CanvasObject {
	nameText := snap.SenderName
	if nameText == "" {
		nameText = lang.LocalizeKey("topbar.you.guest", "Guest")
	}
	nameLabel := widget.NewLabelWithStyle(nameText, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLabel.Wrapping = fyne.TextWrapOff
	nameLabel.Truncation = fyne.TextTruncateEllipsis

	kindText := lang.LocalizeKey("sidebar.pending.kind_invite", "Room Invite")
	if snap.Kind == invites.KindJoinRequest {
		kindText = lang.LocalizeKey("sidebar.pending.kind_join_request", "Join Request")
	}
	kindLabel := uitheme.NewSecondaryLabel(kindText)
	kindLabel.Wrapping = fyne.TextWrapOff
	kindLabel.Truncation = fyne.TextTruncateEllipsis

	id := snap.ID
	kind := snap.Kind

	acceptBtn := widget.NewButtonWithIcon("", theme.ConfirmIcon(), func() {
		switch kind {
		case invites.KindInvite:
			if s.cb.OnAcceptInvite != nil {
				s.cb.OnAcceptInvite(id)
			} else if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
				s.state.Core.Invites.Dismiss(id)
			}
		case invites.KindJoinRequest:
			if s.cb.OnAcceptJoinRequest != nil {
				s.cb.OnAcceptJoinRequest(id)
			} else if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
				s.state.Core.Invites.Dismiss(id)
			}
		default:
			if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
				s.state.Core.Invites.Dismiss(id)
			}
		}
	})
	acceptBtn.Importance = widget.HighImportance

	rejectBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() {
		if kind == invites.KindJoinRequest && s.cb.OnRejectJoinRequest != nil {
			s.cb.OnRejectJoinRequest(id)
			return
		}
		if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
			s.state.Core.Invites.Dismiss(id)
		}
	})
	rejectBtn.Importance = widget.LowImportance

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	bg.CornerRadius = theme.InputRadiusSize()
	bg.StrokeColor = theme.Color(theme.ColorNamePrimary)
	bg.StrokeWidth = 1

	var icon fyne.CanvasObject
	if snap.Source == "native" {
		icon = widget.NewIcon(theme.MailSendIcon())
	} else {
		icon = uicommon.NewDiscordBadgeIcon(16)
	}

	row := container.NewBorder(
		nil,
		nil,
		icon,
		container.NewHBox(acceptBtn, rejectBtn),
		container.NewVBox(nameLabel, kindLabel),
	)
	return container.NewPadded(container.NewStack(bg, container.NewPadded(row)))
}
