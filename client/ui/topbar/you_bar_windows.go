//go:build windows

package topbar

import (
	"image/color"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core/friends"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	youBarAvatarSize    = float32(28)
	youBarStatusDotSize = float32(9)
	youPopupMinWidth    = float32(260)
)

// YouBar displays the current user profile (aligned to the 280px right sidebar)
// and the settings modal trigger button.
type YouBar struct {
	state          *uicommon.State
	avatars        *uicommon.DiscordAvatarCache
	onOpenSettings func()

	root       fyne.CanvasObject
	avatarSlot *fyne.Container
	nameLabel  *widget.Label
	profileTap *uicommon.TappableContainer

	activePopup *widget.PopUp

	mu               sync.Mutex
	closed           bool
	waitingReady     bool
	readyCbID        int
	logoutCbID       int
	friendsSubID     int
	lastRendered     bool
	lastConnecting   bool
	lastConnected    bool
	lastUserID       uint64
	lastAvatarURL    string
	lastAvatarPreset string
	lastStatus       string
	lastDisplayName  string
}

// NewYouBar creates the right-aligned user profile and settings control bar.
func NewYouBar(state *uicommon.State, avatars *uicommon.DiscordAvatarCache, onOpenSettings func()) *YouBar {
	y := &YouBar{
		state:          state,
		avatars:        avatars,
		onOpenSettings: onOpenSettings,
	}

	y.avatarSlot = container.NewStack()
	y.nameLabel = widget.NewLabelWithStyle(
		lang.LocalizeKey("topbar.you.guest", "Guest"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	y.nameLabel.Wrapping = fyne.TextWrapOff
	y.nameLabel.Truncation = fyne.TextTruncateEllipsis

	profileRow := container.NewBorder(nil, nil, y.avatarSlot, nil, y.nameLabel)
	y.profileTap = uicommon.NewTappableContainer(container.NewPadded(profileRow), y.showMiniProfilePopup)

	settingsBtn := widget.NewButtonWithIcon("", theme.SettingsIcon(), func() {
		y.dismissActivePopup()
		if y.onOpenSettings != nil {
			y.onOpenSettings()
		}
	})
	settingsBtn.Importance = widget.LowImportance

	barContent := container.NewBorder(nil, nil, nil, settingsBtn, y.profileTap)
	y.root = uicommon.NewFixedWidthContainer(uicommon.FriendsSidebarWidth, barContent)

	y.registerCallbacks()
	y.Refresh()

	return y
}

// Object returns the YouBar canvas object.
func (y *YouBar) Object() fyne.CanvasObject {
	return y.root
}

func (y *YouBar) registerCallbacks() {
	if y.state == nil || y.state.Core == nil {
		return
	}
	if ds := y.state.Core.DiscordService; ds != nil {
		y.readyCbID = ds.AddClientReadyCallback(func() {
			fyne.Do(y.Refresh)
		})
		y.logoutCbID = ds.AddLogoutCallback(func() {
			fyne.Do(func() {
				y.dismissActivePopup()
				y.Refresh()
			})
		})
	}
	if fs := y.state.Core.Friends; fs != nil {
		y.friendsSubID = fs.AddStateChangedListener(func() {
			y.mu.Lock()
			closed := y.closed
			y.mu.Unlock()
			if !closed {
				fyne.Do(y.Refresh)
			}
		})
	}
}

// DismissPopups hides any open mini-profile popup.
func (y *YouBar) DismissPopups() {
	y.dismissActivePopup()
}

// Close unregisters Discord/friends callbacks and closes any open popup.
func (y *YouBar) Close() {
	y.mu.Lock()
	if y.closed {
		y.mu.Unlock()
		return
	}
	y.closed = true
	readyCbID := y.readyCbID
	logoutCbID := y.logoutCbID
	friendsSubID := y.friendsSubID
	y.readyCbID = 0
	y.logoutCbID = 0
	y.friendsSubID = 0
	y.mu.Unlock()

	if y.state != nil && y.state.Core != nil {
		if ds := y.state.Core.DiscordService; ds != nil {
			ds.RemoveClientReadyCallback(readyCbID)
			ds.RemoveLogoutCallback(logoutCbID)
		}
		if fs := y.state.Core.Friends; fs != nil {
			fs.RemoveStateChangedListener(friendsSubID)
		}
	}
	y.dismissActivePopup()
}

type resolvedYouProfile struct {
	DisplayName      string
	DiscordUserID    uint64
	AvatarURL        string
	AvatarPreset     string
	FriendCode       string
	Status           string
	DiscordConnected bool
	NativeProfile    *commonrest.UserProfileView
}

func (y *YouBar) resolveProfile() resolvedYouProfile {
	res := resolvedYouProfile{
		DisplayName:  lang.LocalizeKey("topbar.you.guest", "Guest"),
		AvatarPreset: commonrest.DefaultAvatarPreset,
		Status:       commonrest.PresenceStatusOffline,
	}

	var discSnap discord.UserProfileSnapshot
	if ds := y.discordService(); ds != nil {
		if snap, ok := ds.CurrentUserProfile(); ok {
			discSnap = snap
			res.DiscordConnected = true
			res.DiscordUserID = snap.UserID
			res.AvatarURL = snap.AvatarURL
			if name := strings.TrimSpace(snap.DisplayName); name != "" {
				res.DisplayName = name
			}
			switch snap.Status {
			case discord.PresenceOnline:
				res.Status = commonrest.PresenceStatusOnline
			case discord.PresenceIdle, discord.PresenceStreaming:
				res.Status = "idle"
			case discord.PresenceDnd:
				res.Status = "dnd"
			default:
				res.Status = commonrest.PresenceStatusOffline
			}
		}
	}

	if fs := y.friendsService(); fs != nil {
		if prof := fs.Profile(); prof != nil {
			res.NativeProfile = prof
			res.FriendCode = prof.FriendCode
			if prof.AvatarPreset != "" {
				res.AvatarPreset = prof.AvatarPreset
			}
			if name := strings.TrimSpace(prof.DisplayName); name != "" {
				res.DisplayName = name
			}
			switch {
			case prof.PresenceVisibility == commonrest.PresenceVisibilityInvisible:
				res.Status = commonrest.PresenceStatusOffline
			case !res.DiscordConnected && fs.IsConnected():
				res.Status = commonrest.PresenceStatusOnline
			case res.DiscordConnected && res.Status == commonrest.PresenceStatusOffline && discSnap.Status == discord.PresenceOnline:
				res.Status = commonrest.PresenceStatusOnline
			}
		} else if !res.DiscordConnected && fs.IsConnected() {
			res.Status = commonrest.PresenceStatusOnline
		}
	}

	return res
}

func (y *YouBar) discordService() *discord.DiscordService {
	if y.state == nil || y.state.Core == nil {
		return nil
	}
	return y.state.Core.DiscordService
}

func (y *YouBar) friendsService() *friends.Service {
	if y.state == nil || y.state.Core == nil {
		return nil
	}
	return y.state.Core.Friends
}

func (y *YouBar) isDiscordConnecting() bool {
	ds := y.discordService()
	return ds != nil && ds.IsConnecting()
}

func (y *YouBar) watchDiscordReady(ds *discord.DiscordService) {
	if ds == nil {
		return
	}
	y.mu.Lock()
	if y.closed || y.waitingReady {
		y.mu.Unlock()
		return
	}
	y.waitingReady = true
	y.mu.Unlock()

	go func() {
		ds.WaitReady()
		y.mu.Lock()
		y.waitingReady = false
		closed := y.closed
		y.mu.Unlock()
		if !closed {
			fyne.Do(y.Refresh)
		}
	}()
}

// Refresh updates the avatar, online indicator, and display name.
func (y *YouBar) Refresh() {
	y.mu.Lock()
	closed := y.closed
	y.mu.Unlock()
	if closed {
		return
	}

	if ds := y.discordService(); ds != nil && ds.IsConnecting() && (y.friendsService() == nil || y.friendsService().Profile() == nil) {
		y.mu.Lock()
		unchanged := y.lastRendered && y.lastConnecting
		y.lastRendered = true
		y.lastConnecting = true
		y.mu.Unlock()
		if !unchanged {
			avatarObj := uicommon.NewDiscordAvatarWidget(y.avatars, 0, "", discord.PresenceOffline, youBarAvatarSize, youBarStatusDotSize)
			y.avatarSlot.Objects = []fyne.CanvasObject{avatarObj}
			y.avatarSlot.Refresh()
			y.nameLabel.SetText(lang.LocalizeKey("topbar.you.connecting", "Connecting..."))
		}
		y.watchDiscordReady(ds)
		return
	}

	if ds := y.discordService(); ds != nil && ds.IsConnecting() {
		y.watchDiscordReady(ds)
	}

	prof := y.resolveProfile()
	y.mu.Lock()
	unchanged := y.lastRendered &&
		!y.lastConnecting &&
		y.lastConnected == prof.DiscordConnected &&
		y.lastUserID == prof.DiscordUserID &&
		y.lastAvatarURL == prof.AvatarURL &&
		y.lastAvatarPreset == prof.AvatarPreset &&
		y.lastStatus == prof.Status &&
		y.lastDisplayName == prof.DisplayName
	y.lastRendered = true
	y.lastConnecting = false
	y.lastConnected = prof.DiscordConnected
	y.lastUserID = prof.DiscordUserID
	y.lastAvatarURL = prof.AvatarURL
	y.lastAvatarPreset = prof.AvatarPreset
	y.lastStatus = prof.Status
	y.lastDisplayName = prof.DisplayName
	y.mu.Unlock()
	if unchanged {
		return
	}
	avatarObj := uicommon.NewUnifiedAvatarWidget(
		y.avatars,
		prof.DiscordUserID,
		prof.AvatarURL,
		prof.AvatarPreset,
		prof.Status,
		youBarAvatarSize,
		youBarStatusDotSize,
	)
	y.avatarSlot.Objects = []fyne.CanvasObject{avatarObj}
	y.avatarSlot.Refresh()
	y.nameLabel.SetText(prof.DisplayName)
}

func (y *YouBar) dismissActivePopup() {
	if y.activePopup != nil {
		y.activePopup.Hide()
		y.activePopup = nil
	}
}

func (y *YouBar) showMiniProfilePopup() {
	if y.state == nil || y.state.Window == nil {
		return
	}
	y.dismissActivePopup()

	prof := y.resolveProfile()
	avatarObj := uicommon.NewUnifiedAvatarWidget(
		y.avatars,
		prof.DiscordUserID,
		prof.AvatarURL,
		prof.AvatarPreset,
		prof.Status,
		44,
		13,
	)

	nameLbl := widget.NewLabelWithStyle(prof.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLbl.Wrapping = fyne.TextWrapOff
	nameLbl.Truncation = fyne.TextTruncateEllipsis

	connecting := y.isDiscordConnecting()
	connText := lang.LocalizeKey("topbar.you.status_guest", "Guest")
	if prof.DiscordConnected {
		connText = lang.LocalizeKey("topbar.you.status_discord", "Connected to Discord")
	} else if connecting {
		connText = lang.LocalizeKey("settings.discord_connecting", "Connecting to Discord...")
	}
	connLbl := uitheme.NewSecondaryLabel(connText)
	header := container.NewBorder(nil, nil, avatarObj, nil, container.NewVBox(nameLbl, connLbl))

	body := container.NewVBox(header, widget.NewSeparator())

	if prof.FriendCode != "" {
		fcTitle := uitheme.NewSecondaryLabelWithStyle(
			lang.LocalizeKey("topbar.you.friend_code", "Friend Code"),
			fyne.TextAlignLeading,
			fyne.TextStyle{Bold: true},
		)
		fcVal := widget.NewLabelWithStyle(prof.FriendCode, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true, Bold: true})
		var copyCodeBtn *widget.Button
		copyCodeBtn = widget.NewButtonWithIcon(
			lang.LocalizeKey("settings.modofus_account.copy_id", "Copy"),
			theme.ContentCopyIcon(),
			func() {
				fyne.CurrentApp().Clipboard().SetContent(prof.FriendCode)
				copyCodeBtn.SetText(lang.LocalizeKey("settings.modofus_account.copied", "Copied"))
			},
		)
		copyCodeBtn.Importance = widget.LowImportance
		body.Add(fcTitle)
		body.Add(container.NewBorder(nil, nil, nil, copyCodeBtn, fcVal))
		body.Add(widget.NewSeparator())
	}

	if y.friendsService() != nil {
		editBtn := widget.NewButtonWithIcon(
			lang.LocalizeKey("topbar.you.edit_profile", "Edit Profile"),
			theme.DocumentCreateIcon(),
			func() {
				y.dismissActivePopup()
				y.showProfileEditDialog()
			},
		)
		body.Add(editBtn)
		body.Add(widget.NewSeparator())
	}

	var accountID string
	if y.state.Rest != nil {
		accountID = y.state.Rest.AccountID()
	}
	idTitle := uitheme.NewSecondaryLabelWithStyle(
		lang.LocalizeKey("topbar.you.account_id", "Account ID"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	body.Add(idTitle)

	if accountID != "" {
		shortLabel := widget.NewLabel(uicommon.ShortAccountID(accountID))
		shortLabel.Truncation = fyne.TextTruncateEllipsis
		var copyBtn *widget.Button
		copyBtn = widget.NewButtonWithIcon(
			lang.LocalizeKey("settings.modofus_account.copy_id", "Copy ID"),
			theme.ContentCopyIcon(),
			func() {
				fyne.CurrentApp().Clipboard().SetContent(accountID)
				copyBtn.SetText(lang.LocalizeKey("settings.modofus_account.copied", "Copied"))
			},
		)
		copyBtn.Importance = widget.LowImportance
		body.Add(container.NewBorder(nil, nil, nil, copyBtn, shortLabel))
	} else {
		body.Add(uitheme.NewSecondaryLabel(lang.LocalizeKey("settings.modofus_account.unavailable", "Unavailable")))
	}

	if !prof.DiscordConnected && !connecting {
		body.Add(widget.NewSeparator())
		loginBtn := uicommon.NewDiscordBlurpleButton(
			lang.LocalizeKey("settings.discord_login", "Sign in with Discord"),
			func() {
				y.dismissActivePopup()
				uicommon.StartDiscordAccountLinking(y.state, y.Refresh)
			},
		)
		body.Add(loginBtn)
	}

	minSizer := canvas.NewRectangle(color.Transparent)
	minSizer.SetMinSize(fyne.NewSize(youPopupMinWidth, 0))
	content := container.NewStack(minSizer, container.NewPadded(body))

	c := y.state.Window.Canvas()
	popup := widget.NewPopUp(content, c)
	anchor := fyne.CurrentApp().Driver().AbsolutePositionForObject(y.profileTap)
	anchor.Y += y.profileTap.Size().Height + 4
	clamped := uicommon.ClampPopupPosition(anchor, content.MinSize(), c.Size())
	y.activePopup = popup
	popup.ShowAtPosition(clamped)
}
