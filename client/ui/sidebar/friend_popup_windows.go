//go:build windows

package sidebar

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

const friendPopupMinWidth = float32(250)

func (s *FriendsSidebar) dismissActivePopup() {
	if s.activePopup != nil {
		s.activePopup.Hide()
		s.activePopup = nil
	}
}

func (s *FriendsSidebar) showFriendPopup(entry discord.RelationshipEntry, kind friendRowKind, anchorPos fyne.Position) {
	if s.state == nil || s.state.Window == nil {
		return
	}
	s.dismissActivePopup()

	avatar := uicommon.NewDiscordAvatarWidget(s.avatars, entry.UserID, entry.AvatarURL, entry.Status, 48, 14)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis

	headerTexts := []fyne.CanvasObject{name}
	if entry.Username != "" {
		userLbl := uitheme.NewSecondaryLabel("@" + entry.Username)
		userLbl.Truncation = fyne.TextTruncateEllipsis
		headerTexts = append(headerTexts, userLbl)
	}
	statusLbl := uitheme.NewSecondaryLabel(statusSubtitleForEntry(entry))
	statusLbl.Wrapping = fyne.TextWrapWord
	headerTexts = append(headerTexts, statusLbl)

	header := container.NewBorder(nil, nil, avatar, nil, container.NewVBox(headerTexts...))

	var actions []fyne.CanvasObject
	switch kind {
	case friendRowKindFriend:
		if entry.CanJoin && !entry.InSameSession {
			joinBtn := widget.NewButtonWithIcon(
				lang.LocalizeKey("sidebar.action.request_join", "Request to Join"),
				uicommon.DiscordClydeWhiteResource(),
				func() {
					s.dismissActivePopup()
					s.triggerJoinRequest(entry)
				},
			)
			joinBtn.Importance = widget.HighImportance
			actions = append(actions, joinBtn)
		}
		if !entry.InSameSession {
			inviteBtn := widget.NewButtonWithIcon(
				lang.LocalizeKey("sidebar.action.invite_discord", "Invite on Discord"),
				uicommon.DiscordClydeBlurpleResource(),
				func() {
					s.dismissActivePopup()
					s.triggerSendInvite(entry)
				},
			)
			if !s.canSendInvite() {
				inviteBtn.Disable()
			}
			actions = append(actions, inviteBtn)
		}
		removeBtn := widget.NewButtonWithIcon(
			lang.LocalizeKey("launcher.discord_friends.action.remove", "Remove Friend"),
			theme.DeleteIcon(),
			func() {
				s.dismissActivePopup()
				s.confirmRemoveFriend(entry)
			},
		)
		removeBtn.Importance = widget.LowImportance
		blockBtn := widget.NewButtonWithIcon(
			lang.LocalizeKey("launcher.discord_friends.action.block", "Block"),
			theme.CancelIcon(),
			func() {
				s.dismissActivePopup()
				s.confirmBlockUser(entry)
			},
		)
		blockBtn.Importance = widget.LowImportance
		actions = append(actions, widget.NewSeparator(), container.NewGridWithColumns(2, removeBtn, blockBtn))

	case friendRowKindIncoming:
		acceptBtn := widget.NewButtonWithIcon(
			lang.LocalizeKey("launcher.discord_friends.action.accept", "Accept"),
			theme.ConfirmIcon(),
			func() {
				s.dismissActivePopup()
				s.acceptFriendRequest(entry.UserID)
			},
		)
		acceptBtn.Importance = widget.HighImportance
		rejectBtn := widget.NewButtonWithIcon(
			lang.LocalizeKey("launcher.discord_friends.action.reject", "Reject"),
			theme.CancelIcon(),
			func() {
				s.dismissActivePopup()
				s.rejectFriendRequest(entry.UserID)
			},
		)
		actions = append(actions, acceptBtn, rejectBtn)

	case friendRowKindOutgoing:
		cancelBtn := widget.NewButton(
			lang.LocalizeKey("sidebar.action.cancel_request", "Cancel Request"),
			func() {
				s.dismissActivePopup()
				s.cancelFriendRequest(entry.UserID)
			},
		)
		actions = append(actions, cancelBtn)
	}

	minSizer := canvas.NewRectangle(color.Transparent)
	minSizer.SetMinSize(fyne.NewSize(friendPopupMinWidth, 0))

	body := container.NewVBox(header)
	if len(actions) > 0 {
		body.Add(widget.NewSeparator())
		for _, a := range actions {
			body.Add(a)
		}
	}

	content := container.NewStack(minSizer, container.NewPadded(body))
	c := s.state.Window.Canvas()
	popup := widget.NewPopUp(content, c)
	popupSize := content.MinSize()
	// Prefer opening slightly to the left of the sidebar row.
	preferred := fyne.NewPos(anchorPos.X-popupSize.Width-8, anchorPos.Y)
	clamped := uicommon.ClampPopupPosition(preferred, popupSize, c.Size())
	s.activePopup = popup
	popup.ShowAtPosition(clamped)
}
