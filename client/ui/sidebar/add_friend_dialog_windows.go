//go:build windows

package sidebar

import (
	"context"
	"errors"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core/friends"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (s *FriendsSidebar) showAddFriendDialog() {
	if s.state == nil || s.state.Window == nil {
		return
	}
	fs := s.friendsService()
	ds := s.discordService()
	if fs == nil && (ds == nil || !ds.IsLoggedIn()) {
		return
	}

	sections := container.NewVBox()

	// 1. Mod of Us Friend Code section
	if fs != nil {
		prof := fs.Profile()
		if prof != nil && prof.FriendCode != "" {
			codeTitle := uitheme.NewSecondaryLabelWithStyle(
				lang.LocalizeKey("add_friend.your_code_label", "Your Friend Code"),
				fyne.TextAlignLeading,
				fyne.TextStyle{Bold: true},
			)
			codeLabel := widget.NewLabelWithStyle(prof.FriendCode, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true, Bold: true})
			var copyBtn *widget.Button
			copyBtn = widget.NewButtonWithIcon(
				lang.LocalizeKey("settings.modofus_account.copy_id", "Copy"),
				theme.ContentCopyIcon(),
				func() {
					fyne.CurrentApp().Clipboard().SetContent(prof.FriendCode)
					copyBtn.SetText(lang.LocalizeKey("settings.modofus_account.copied", "Copied"))
				},
			)
			copyBtn.Importance = widget.LowImportance
			sections.Add(codeTitle)
			sections.Add(container.NewBorder(nil, nil, nil, copyBtn, codeLabel))
			sections.Add(widget.NewSeparator())
		}

		fcTitle := widget.NewLabelWithStyle(
			lang.LocalizeKey("add_friend.by_code_title", "Add by Friend Code"),
			fyne.TextAlignLeading,
			fyne.TextStyle{Bold: true},
		)
		codeEntry := widget.NewEntry()
		codeEntry.SetPlaceHolder(lang.LocalizeKey("add_friend.code_placeholder", "Enter 8-character friend code..."))
		sendCodeBtn := widget.NewButton(lang.LocalizeKey("launcher.discord_friends.action.add", "Send Request"), func() {
			code := strings.ToUpper(strings.TrimSpace(codeEntry.Text))
			if code == "" {
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				res, err := fs.SendFriendRequest(ctx, commonrest.CreateFriendRequest{FriendCode: code})
				fyne.Do(func() {
					if err != nil {
						s.state.ShowErrorDialog(errors.New(nativeFriendRequestErrorMessage(err)))
						return
					}
					codeEntry.SetText("")
					if res != nil && res.Status == commonrest.FriendRequestAccepted {
						s.state.ShowInfoDialog(
							lang.LocalizeKey("add_friend.mutual_title", "Friend Added"),
							lang.LocalizeKey("add_friend.mutual_message", "You are now friends."),
						)
					} else {
						s.state.ShowInfoDialog(
							lang.LocalizeKey("launcher.discord_friends.request_sent_title", "Friend Request Sent"),
							lang.LocalizeKey("launcher.discord_friends.request_sent_message", "Sent a friend request to {{.Name}}.", map[string]any{"Name": code}),
						)
					}
					s.Refresh()
				})
			}()
		})
		sendCodeBtn.Importance = widget.HighImportance
		sections.Add(fcTitle)
		sections.Add(container.NewBorder(nil, nil, nil, sendCodeBtn, codeEntry))

		// 2. Recent Co-Players section
		sections.Add(widget.NewSeparator())
		recentTitle := widget.NewLabelWithStyle(
			lang.LocalizeKey("add_friend.recent_title", "Recent Co-Players"),
			fyne.TextAlignLeading,
			fyne.TextStyle{Bold: true},
		)
		recentBox := container.NewVBox(
			uitheme.NewSecondaryLabel(lang.LocalizeKey("add_friend.recent_loading", "Loading recent players...")),
		)
		sections.Add(recentTitle)
		sections.Add(recentBox)

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			players, err := fs.RefreshRecentPlayers(ctx)
			fyne.Do(func() {
				recentBox.Objects = nil
				if err != nil || len(players) == 0 {
					msg := lang.LocalizeKey("add_friend.recent_empty", "No recent co-players yet.")
					if err != nil {
						msg = lang.LocalizeKey("add_friend.recent_failed", "Could not load recent players.")
					}
					recentBox.Add(uitheme.NewSecondaryLabel(msg))
					recentBox.Refresh()
					return
				}
				for _, rp := range players {
					player := rp
					did := friends.ParseDiscordUserID(player.DiscordUserID)
					avatar := uicommon.NewUnifiedAvatarWidget(s.avatars, did, "", player.AvatarPreset, commonrest.PresenceStatusOffline, 28, 8)
					name := widget.NewLabelWithStyle(player.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
					name.Truncation = fyne.TextTruncateEllipsis
					var trailing fyne.CanvasObject
					switch {
					case player.IsFriend:
						trailing = uitheme.NewSecondaryLabel(lang.LocalizeKey("add_friend.status_friend", "Friends"))
					case player.PendingRequest:
						trailing = uitheme.NewSecondaryLabel(lang.LocalizeKey("add_friend.status_pending", "Pending"))
					default:
						var addBtn *widget.Button
						addBtn = widget.NewButton(lang.LocalizeKey("add_friend.recent_add_btn", "Add"), func() {
							addBtn.Disable()
							go func() {
								reqCtx, reqCancel := context.WithTimeout(context.Background(), 10*time.Second)
								defer reqCancel()
								_, sendErr := fs.SendFriendRequest(reqCtx, commonrest.CreateFriendRequest{AccountID: player.AccountID})
								fyne.Do(func() {
									if sendErr != nil {
										addBtn.Enable()
										s.state.ShowErrorDialog(errors.New(nativeFriendRequestErrorMessage(sendErr)))
										return
									}
									addBtn.SetText(lang.LocalizeKey("add_friend.status_pending", "Pending"))
									s.Refresh()
								})
							}()
						})
						trailing = addBtn
					}
					recentBox.Add(wrapFriendCard(container.NewBorder(nil, nil, avatar, trailing, name)))
				}
				recentBox.Refresh()
			})
		}()
	}

	// 3. Discord username section (only when signed into Discord)
	if ds != nil && ds.IsLoggedIn() {
		if len(sections.Objects) > 0 {
			sections.Add(widget.NewSeparator())
		}
		discTitle := widget.NewLabelWithStyle(
			lang.LocalizeKey("add_friend.discord_title", "Add by Discord Username"),
			fyne.TextAlignLeading,
			fyne.TextStyle{Bold: true},
		)
		usernameEntry := widget.NewEntry()
		usernameEntry.SetPlaceHolder(lang.LocalizeKey("launcher.discord_friends.add_placeholder", "Enter Discord username..."))
		sendDiscBtn := widget.NewButton(lang.LocalizeKey("launcher.discord_friends.action.add", "Send Request"), func() {
			username := strings.TrimSpace(usernameEntry.Text)
			if username == "" {
				return
			}
			ds.SendFriendRequest(username, func(code int32, err error) {
				fyne.Do(func() {
					if err != nil {
						s.state.ShowErrorDialog(errors.New(discordFriendRequestErrorMessage(code)))
						return
					}
					usernameEntry.SetText("")
					s.state.ShowInfoDialog(
						lang.LocalizeKey("launcher.discord_friends.request_sent_title", "Friend Request Sent"),
						lang.LocalizeKey("launcher.discord_friends.request_sent_message", "Sent a friend request to {{.Name}}.", map[string]any{"Name": username}),
					)
					s.Refresh()
				})
			})
		})
		sections.Add(discTitle)
		sections.Add(container.NewBorder(nil, nil, nil, sendDiscBtn, usernameEntry))
	}

	d := uicommon.NewClosableDialog(
		lang.LocalizeKey("sidebar.action.add_friend_title", "Add Friend"),
		container.NewVScroll(container.NewPadded(sections)),
		s.state.Window,
	)
	d.Resize(fyne.NewSize(420, 480))
	d.Show()
}

func nativeFriendRequestErrorMessage(err error) string {
	switch {
	case errors.Is(err, rest.ErrBlocked):
		return lang.LocalizeKey("friends.error.blocked", "Cannot send a friend request because one of you has blocked the other.")
	case errors.Is(err, rest.ErrAlreadyFriends):
		return lang.LocalizeKey("launcher.discord_friends.error.already_friends", "You are already friends with this user.")
	case errors.Is(err, rest.ErrFriendRequestExists):
		return lang.LocalizeKey("friends.error.request_exists", "A friend request already exists.")
	case errors.Is(err, rest.ErrRoomNotFound):
		return lang.LocalizeKey("friends.error.user_not_found", "No user found with that friend code.")
	case errors.Is(err, rest.ErrRoomVoiceRateLimited):
		return lang.LocalizeKey("friends.error.rate_limited", "Too many requests. Please try again later.")
	default:
		return lang.LocalizeKey("launcher.discord_friends.error.request_failed", "Failed to send friend request.")
	}
}

func discordFriendRequestErrorMessage(code int32) string {
	switch code {
	case 80004:
		return lang.LocalizeKey("launcher.discord_friends.error.user_not_found", "No Discord user found with that username.")
	case 80003:
		return lang.LocalizeKey("launcher.discord_friends.error.self_request", "You cannot send a friend request to yourself.")
	case 80007:
		return lang.LocalizeKey("launcher.discord_friends.error.already_friends", "You are already friends with this user.")
	case 30002:
		return lang.LocalizeKey("launcher.discord_friends.error.limit_reached", "Maximum number of friends reached.")
	case 80002:
		return lang.LocalizeKey("launcher.discord_friends.error.cannot_add", "Cannot send a friend request to this account.")
	default:
		return lang.LocalizeKey("launcher.discord_friends.error.request_failed", "Failed to send friend request.")
	}
}
