//go:build windows

package launcher

import (
	"context"
	"errors"
	_ "image/gif"
	_ "image/jpeg"
	"log/slog"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/notify"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func (l *Launcher) setupRoomLinkUI() {
	l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
	l.copyRoomLinkButton.Disable()
	l.unpublishRoomButton.Disable()
	l.unpublishRoomButton.Hide()
	l.shareRoomButton.Hide()
	panelBackground := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	panelBackground.CornerRadius = theme.InputRadiusSize()
	linkBackground := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	linkBackground.CornerRadius = theme.InputRadiusSize()
	l.roomLinkContainer = container.NewBorder(
		nil, nil, nil,
		l.unpublishRoomButton,
		container.NewStack(
			linkBackground,
			container.NewHScroll(l.roomLinkEntry),
		),
	)
	l.roomLinkTrayToggle = widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.tray_title", "Show URL"), theme.MoveUpIcon(), func() {
		l.setRoomLinkTrayExpanded(!l.roomLinkTrayExpanded)
	})
	l.roomLinkTrayToggle.Importance = widget.LowImportance
	l.roomLinkCompactBar = container.NewBorder(
		nil, nil,
		container.NewHBox(l.shareRoomButton, l.copyRoomLinkButton, l.roomVisibilitySelector),
		l.roomLinkTrayToggle,
	)
	l.roomLinkCompactBar.Hide()
	l.roomVoiceToggleCheck = widget.NewCheck(lang.LocalizeKey("voice.host_toggle.label", "Enable proximity VC for this room"), func(checked bool) {
		if l.updatingRoomVoiceToggle || l.state.Core == nil || l.state.Core.Proximity == nil {
			return
		}
		if !checked {
			l.state.Core.Proximity.SetHostRoomVoiceEnabled(false)
			return
		}
		ds := l.state.Core.DiscordService
		if ds != nil && ds.IsSessionActive() {
			l.state.Core.Proximity.SetHostRoomVoiceEnabled(true)
			return
		}
		targetRoom := l.state.Core.Proximity.SnapshotViewState().RoomKey
		l.updatingRoomVoiceToggle = true
		l.roomVoiceToggleCheck.SetChecked(false)
		l.updatingRoomVoiceToggle = false
		uicommon.StartDiscordAccountLinking(l.state, func() {
			fyne.Do(func() {
				if l.state.Core != nil && l.state.Core.Proximity != nil {
					l.state.Core.Proximity.SetHostRoomVoiceEnabledForRoom(targetRoom, true)
				}
			})
		})
	})
	l.roomVoiceToggleCheck.Hide()
	l.roomLinkTray = container.NewStack(
		panelBackground,
		container.NewPadded(container.NewVBox(
			l.roomLinkContainer,
			l.roomLinkCompactBar,
			l.roomVoiceToggleCheck,
		)),
	)
	l.setRoomLinkTrayExpanded(false)
	l.roomLinkTray.Hide()
}

func (l *Launcher) syncRoomLinkActionButtons(hasActiveLink bool) {
	autoSharing := fyne.CurrentApp().Preferences().BoolWithFallback("auto_sharing", true)
	if !autoSharing && !hasActiveLink {
		l.shareRoomButton.Show()
		if l.hostHasRoomLinkInfo {
			l.shareRoomButton.Enable()
		} else {
			l.shareRoomButton.Disable()
		}
		l.copyRoomLinkButton.Disable()
		l.copyRoomLinkButton.Hide()
	} else {
		l.shareRoomButton.Hide()
		l.copyRoomLinkButton.Show()
		if hasActiveLink {
			l.copyRoomLinkButton.Enable()
		} else {
			l.copyRoomLinkButton.Disable()
		}
	}
	if !autoSharing && hasActiveLink {
		l.unpublishRoomButton.Enable()
		l.unpublishRoomButton.Show()
	} else {
		l.unpublishRoomButton.Disable()
		l.unpublishRoomButton.Hide()
	}
	if l.roomLinkCompactBar != nil {
		l.roomLinkCompactBar.Refresh()
	}
	if l.roomLinkContainer != nil {
		l.roomLinkContainer.Refresh()
	}
}

func (l *Launcher) updateRoomLinkTrayVisibility() {
	if l.roomLinkTray == nil {
		return
	}
	if l.roomLinkCompactBar != nil {
		if l.hostHasRoomLinkInfo {
			l.roomLinkCompactBar.Show()
		} else {
			l.roomLinkCompactBar.Hide()
			l.setRoomLinkTrayExpanded(false)
		}
	}
	if l.roomVoiceToggleCheck != nil {
		hostVCAllowed := l.state != nil && l.state.Core != nil && l.state.Core.IsHostVCAllowed()
		if l.hostInRoomForVC && hostVCAllowed {
			l.roomVoiceToggleCheck.Show()
		} else {
			l.roomVoiceToggleCheck.Hide()
		}
	}
	hostVCAllowed := l.state != nil && l.state.Core != nil && l.state.Core.IsHostVCAllowed()
	shouldShow := l.hostHasRoomLinkInfo || (l.hostInRoomForVC && hostVCAllowed)
	wasVisible := l.roomLinkTray.Visible()
	if shouldShow {
		l.roomLinkTray.Show()
	} else {
		l.roomLinkTray.Hide()
	}
	l.roomLinkTray.Refresh()
	if wasVisible != shouldShow && l.content != nil {
		l.content.Refresh()
	}
}

func (l *Launcher) syncHostRoomVoiceToggle(inHostRoom, vcEnabled bool) {
	if l.roomVoiceToggleCheck == nil {
		return
	}
	changed := l.hostInRoomForVC != inHostRoom
	l.hostInRoomForVC = inHostRoom
	if l.roomVoiceToggleCheck.Checked != vcEnabled {
		l.updatingRoomVoiceToggle = true
		l.roomVoiceToggleCheck.SetChecked(vcEnabled)
		l.updatingRoomVoiceToggle = false
	}
	if changed {
		l.updateRoomLinkTrayVisibility()
	}
}

func (l *Launcher) setRoomLinkTrayExpanded(expanded bool) {
	l.roomLinkTrayExpanded = expanded
	if l.roomLinkContainer == nil || l.roomLinkTrayToggle == nil {
		return
	}
	if expanded {
		l.roomLinkContainer.Show()
		l.roomLinkTrayToggle.SetIcon(theme.MoveDownIcon())
	} else {
		l.roomLinkContainer.Hide()
		l.roomLinkTrayToggle.SetIcon(theme.MoveUpIcon())
	}
	if l.roomLinkTray != nil {
		l.roomLinkTray.Refresh()
	}
}

func (l *Launcher) refreshProfileHighlights() {
	l.profileList.Refresh()
	l.refreshProfileGrid()
}

func (l *Launcher) newRunningProfileBadge() *fyne.Container {
	badge := uitheme.NewIndicatorBadge(launcherRunningProfileStrokeColor, theme.MediaPlayIcon(), launcherRunningBadgeSize)
	badge.Resize(fyne.NewSquareSize(launcherRunningBadgeSize))
	badge.Move(fyne.NewPos(launcherRunningBadgeGap, launcherRunningBadgeGap))
	return container.NewWithoutLayout(badge)
}

func (l *Launcher) applyProfileBorderStyle(bg *canvas.Rectangle, profileID uuid.UUID) {
	bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	bg.StrokeWidth = 1
	if l.state.Core.IsProfileRunning(profileID) {
		bg.StrokeColor = launcherRunningProfileStrokeColor
		bg.StrokeWidth = 2
		return
	}
	if profileID == l.selectedProfileID {
		bg.StrokeColor = theme.Color(theme.ColorNamePrimary)
		bg.StrokeWidth = 2
	}
}

func (l *Launcher) refreshRoomLinkUI(info *core.IPCLobbyInfo, running bool) {
	if !running || !l.state.Core.IsDirectJoinEnabledForRunningProfile() {
		l.hostHasRoomLinkInfo = false
		l.setRoomLinkTrayExpanded(false)
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		l.notifyRoomShareStateChanged()
		return
	}
	room, ok := l.state.Core.CurrentRoomInfo(info)
	if !ok {
		l.hostHasRoomLinkInfo = false
		l.setRoomLinkTrayExpanded(false)
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		hadShare := l.state.Core.GetSharedRoom().RoomID != "" || l.state.Core.GetSharedRoom().URL != ""
		l.state.Core.InvalidateCachedRoomShareAsync()
		if hadShare {
			l.state.Core.RefreshRichPresence()
		}
		l.notifyRoomShareStateChanged()
		return
	}

	l.hostHasRoomLinkInfo = true
	runningProfileID, _ := l.state.Core.CurrentRunningProfileAndPID()
	key := core.RoomKeyForCache(room, runningProfileID)
	cache := l.state.Core.GetSharedRoom()
	if cache.RoomKey != key {
		if fyne.CurrentApp().Preferences().BoolWithFallback("auto_sharing", true) {
			l.syncRoomLinkActionButtons(false)
			l.updateRoomLinkTrayVisibility()
			l.state.Core.InvalidateCachedRoomShareAsync()
			if cache.RoomID != "" || cache.URL != "" {
				l.state.Core.RefreshRichPresence()
			}
			l.shareCurrentRoom(false)
			return
		}
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		if cache.RoomID != "" || cache.URL != "" {
			l.state.Core.InvalidateCachedRoomShareAsync()
			l.state.Core.RefreshRichPresence()
		}
		return
	}
	if cache.URL != "" && cache.ExpiresAt.After(time.Now()) {
		l.roomLinkEntry.SetText(cache.URL)
		l.syncRoomLinkActionButtons(true)
	} else {
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
	}
	l.updateRoomLinkTrayVisibility()
}

func (l *Launcher) copyRoomLinkToClipboard() {
	link := strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
	if link == "" {
		return
	}
	fyne.CurrentApp().Clipboard().SetContent(link)
	l.state.ShowInfoDialog(
		lang.LocalizeKey("common.success", "Success"),
		lang.LocalizeKey("launcher.join_link.copied", "Copied join link to clipboard."),
	)
}

func (l *Launcher) unpublishCurrentRoom() {
	cache := l.state.Core.GetSharedRoom()
	if cache.RoomID == "" {
		return
	}
	l.state.Core.SetSharedRoom(core.SharedRoomLink{})
	l.state.Core.RefreshRichPresence()
	l.notifyRoomShareStateChanged()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := l.state.Rest.DeleteRoomShare(ctx, cache.RoomID); err != nil {
		slog.Warn("Failed to unpublish room link", "error", err, "room_id", cache.RoomID)
	}

	fyne.Do(func() {
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
	})
	l.state.ShowInfoDialog(
		lang.LocalizeKey("common.success", "Success"),
		lang.LocalizeKey("launcher.join_link.unpublished", "Unpublished join link."),
	)
}

func (l *Launcher) shareCurrentRoom(copyToClipboard bool) {
	if l.state.Core.IsRoomShareGenerating() {
		return
	}
	l.state.Core.SetRoomShareGenerating(true)
	defer func() {
		l.state.Core.SetRoomShareGenerating(false)
	}()

	prof, _, ok := l.state.Core.CurrentRunningProfile()
	if !ok {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.no_running_profile", "No running profile found.")))
		return
	}
	room, ok := l.state.Core.CurrentRoomInfo(l.state.Core.GetLobbyInfo())
	if !ok {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.no_room", "Could not get room info. Please join a room and try again.")))
		return
	}
	roomKey := core.RoomKeyForCache(room, prof.ID)

	cache := l.state.Core.GetSharedRoom()
	if cache.RoomKey == roomKey && cache.URL != "" && cache.ExpiresAt.After(time.Now()) {
		fyne.Do(func() {
			l.hostHasRoomLinkInfo = true
			l.roomLinkEntry.SetText(cache.URL)
			l.syncRoomLinkActionButtons(true)
			l.updateRoomLinkTrayVisibility()
		})
		if copyToClipboard {
			l.copyRoomLinkToClipboard()
		}
		return
	}

	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	base := strings.TrimSpace(l.state.Rest.ServerBaseURL())
	if base == "" {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.server_unavailable", "Cannot generate join link in this mode.")))
		return
	}
	aupack, err := l.state.Core.ExportProfileArchive(prof, iconPNG)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	visibility := commonrest.RoomVisibilityInviteOnly
	if fyne.CurrentApp().Preferences().BoolWithFallback("public_party", true) {
		visibility = commonrest.RoomVisibilityPublic
	}
	voiceRoomKey := proximity.ComputeRoomVoiceKey(room.MatchMakerIp, int(room.MatchMakerPort), room.ServerIP, int(room.ServerPort), room.LobbyCode)
	var roomID string
	var clientID, hostClientID int
	if l.state.Core.Proximity != nil {
		var ok bool
		roomID, clientID, hostClientID, ok = l.state.Core.Proximity.CurrentRoomIDForKey(voiceRoomKey)
		if !ok {
			roomID = ""
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if roomID == "" {
		snap, createErr := l.state.Rest.CreateOrJoinRoom(ctx, commonrest.RoomCreateRequest{
			RoomKey:      voiceRoomKey,
			ClientID:     clientID,
			HostClientID: hostClientID,
			Visibility:   visibility,
			Room:         room,
		})
		if createErr != nil {
			l.state.ShowErrorDialog(createErr)
			return
		}
		roomID = snap.Room.RoomID
	}

	rs, err := l.state.Rest.PutRoomShare(ctx, roomID, aupack, visibility, &room)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	if strings.HasPrefix(rs.URL, "/") {
		rs.URL = strings.TrimRight(base, "/") + rs.URL
	}
	l.state.Core.SetSharedRoom(core.SharedRoomLink{
		RoomKey:         roomKey,
		RoomID:          roomID,
		URL:             rs.URL,
		ExpiresAt:       rs.ExpiresAt,
		LastHeartbeatAt: time.Now(),
	})
	l.state.Core.RefreshRichPresence()
	l.notifyRoomShareStateChanged()
	fyne.Do(func() {
		l.hostHasRoomLinkInfo = true
		l.roomLinkEntry.SetText(rs.URL)
		l.syncRoomLinkActionButtons(true)
		l.updateRoomLinkTrayVisibility()
	})
	if copyToClipboard {
		fyne.Do(l.copyRoomLinkToClipboard)
	}
}

func (l *Launcher) canSendDiscordInvite() bool {
	if l.state == nil || l.state.Core == nil || l.state.Core.DiscordService == nil {
		return false
	}
	if !l.state.Core.DiscordService.IsLoggedIn() {
		return false
	}
	if !l.state.Core.HasActiveJoinableShare() {
		return false
	}
	_, active := l.state.Core.DiscordService.CurrentActivity()
	return active
}

func (l *Launcher) inSameRoomProximityUserIDs() map[uint64]bool {
	if l.state == nil || l.state.Core == nil || l.state.Core.Proximity == nil {
		return nil
	}
	vs := l.state.Core.Proximity.SnapshotViewState()
	if !vs.InGameRoom || !vs.ConnectedToVCRoom {
		return nil
	}
	users := make(map[uint64]bool, len(vs.Participants))
	for _, p := range vs.Participants {
		if !p.IsSelf && p.UserID != 0 {
			users[p.UserID] = true
		}
	}
	return users
}

func (l *Launcher) isFriendInSameSession(friendID uint64) bool {
	if friendID == 0 || l.state == nil || l.state.Core == nil {
		return false
	}
	if proxUsers := l.inSameRoomProximityUserIDs(); proxUsers[friendID] {
		return true
	}
	if l.state.Core.DiscordService == nil {
		return false
	}
	myLobby := l.state.Core.GetLobbyInfo()
	var myLobbyHash string
	if myLobby != nil && myLobby.IsConnected && myLobby.LobbyCode != "" {
		myLobbyHash = discord.ComputeLobbyHashHex(myLobby.MatchMakerIp, myLobby.MatchMakerPort, myLobby.ServerIP, myLobby.ServerPort, myLobby.LobbyCode)
	}
	myShareURL := strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
	return l.state.Core.DiscordService.IsUserInSameSession(friendID, myLobbyHash, myShareURL)
}

// CanSendDiscordInvite reports whether the user can currently send Discord room invites.
func (l *Launcher) CanSendDiscordInvite() bool {
	return l.canSendDiscordInvite()
}

// IsFriendInSameSession reports whether friendID is already in the current room.
func (l *Launcher) IsFriendInSameSession(friendID uint64) bool {
	return l.isFriendInSameSession(friendID)
}

// InSameRoomProximityUserIDs returns Discord user IDs currently sharing the proximity VC room.
func (l *Launcher) InSameRoomProximityUserIDs() map[uint64]bool {
	return l.inSameRoomProximityUserIDs()
}

// GetMyLobbyContext returns the current lobby hash and room share URL for relationship matching.
func (l *Launcher) GetMyLobbyContext() (lobbyHash string, shareURL string) {
	if l.state == nil || l.state.Core == nil {
		return "", ""
	}
	if myLobby := l.state.Core.GetLobbyInfo(); myLobby != nil && myLobby.IsConnected && myLobby.LobbyCode != "" {
		lobbyHash = discord.ComputeLobbyHashHex(myLobby.MatchMakerIp, myLobby.MatchMakerPort, myLobby.ServerIP, myLobby.ServerPort, myLobby.LobbyCode)
	}
	shareURL = strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
	return lobbyHash, shareURL
}

// AcceptPendingActivityInvite accepts the pending invite via Core.Invites
// and forwards the resolved join secret to the standard join/VC prompt flow.
func (l *Launcher) AcceptPendingActivityInvite(inviteID string) {
	if l.state == nil || l.state.Core == nil || l.state.Core.Invites == nil {
		return
	}
	l.state.Core.Invites.AcceptInvite(inviteID, func(secret string, err error) {
		if err != nil || secret == "" {
			return
		}
		l.handleJoinLinkWithVoiceDecision(secret, proximity.RoomDecisionUndecided, false)
	})
}

// AcceptPendingJoinRequest sends approval for the pending join request via Core.Invites.
func (l *Launcher) AcceptPendingJoinRequest(inviteID string) {
	if l.state == nil || l.state.Core == nil || l.state.Core.Invites == nil {
		return
	}
	l.state.Core.Invites.AcceptJoinRequest(inviteID, func(err error) {
		if err != nil {
			fyne.Do(func() {
				l.state.ShowErrorDialog(err)
			})
		}
	})
}

// SendRoomInviteToFriend invites a friend to the currently shared room over Discord.
func (l *Launcher) SendRoomInviteToFriend(userID uint64, displayName string, onDone func(error)) {
	if !l.canSendDiscordInvite() {
		l.state.ShowInfoDialog(
			lang.LocalizeKey("launcher.discord_friends.invite_unavailable_title", "Invite Unavailable"),
			lang.LocalizeKey("launcher.discord_friends.invite_unavailable_message", "Invites are available only while sharing a room."),
		)
		if onDone != nil {
			onDone(errors.New("invite unavailable"))
		}
		return
	}
	if l.isFriendInSameSession(userID) {
		if onDone != nil {
			onDone(errors.New("already in same room"))
		}
		return
	}
	ds := l.state.Core.DiscordService
	ds.SendInviteWithCallback(userID, l.state.Core.GetSharedRoom().URL, func(err error) {
		fyne.Do(func() {
			if err != nil {
				l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.invite_failed", "Failed to send invite.")))
			} else {
				notify.Notify(
					lang.LocalizeKey("launcher.discord_friends.invite_sent_title", "Invite Sent"),
					lang.LocalizeKey("launcher.discord_friends.invite_sent_message", "Sent room invite to {{.Name}}.", map[string]any{"Name": displayName}),
				)
			}
			if onDone != nil {
				onDone(err)
			}
		})
	})
}

// SendJoinRequestToFriend sends a Discord activity join request to a friend.
func (l *Launcher) SendJoinRequestToFriend(userID uint64, displayName string, onDone func(error)) {
	if l.state == nil || l.state.Core == nil || l.state.Core.DiscordService == nil {
		if onDone != nil {
			onDone(discord.ErrNotLoggedIn)
		}
		return
	}
	ds := l.state.Core.DiscordService
	ds.SendActivityJoinRequest(userID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.join_request_failed_title", "Failed to Send Join Request")))
			} else {
				notify.Notify(
					lang.LocalizeKey("launcher.discord_friends.join_request_sent_title", "Join Request Sent"),
					lang.LocalizeKey("launcher.discord_friends.join_request_sent_message", "Sent join request to {{.Name}}.", map[string]any{"Name": displayName}),
				)
			}
			if onDone != nil {
				onDone(err)
			}
		})
	})
}

// CanSendNativeInvite reports whether the user can currently send Mod of Us room invites.
func (l *Launcher) CanSendNativeInvite() bool {
	if l.state == nil || l.state.Core == nil || l.state.Core.Friends == nil {
		return false
	}
	return l.state.Core.HasActiveJoinableShare() && strings.TrimSpace(l.state.Core.GetSharedRoom().RoomID) != ""
}

// GetMyRoomID returns the active shared room ID when the user is hosting a joinable share.
func (l *Launcher) GetMyRoomID() string {
	if l.state == nil || l.state.Core == nil || !l.state.Core.HasActiveJoinableShare() {
		return ""
	}
	return strings.TrimSpace(l.state.Core.GetSharedRoom().RoomID)
}

// RejectPendingJoinRequest dismisses a pending join request and notifies the sender when native.
func (l *Launcher) RejectPendingJoinRequest(inviteID string) {
	if l.state == nil || l.state.Core == nil || l.state.Core.Invites == nil {
		return
	}
	l.state.Core.Invites.RejectJoinRequest(inviteID, func(err error) {
		if err != nil {
			slog.Warn("Failed to reject join request", "error", err, "inviteID", inviteID)
		}
	})
}

// SendNativeRoomInvite sends a Mod of Us room invite to the given account ID.
func (l *Launcher) SendNativeRoomInvite(accountID, displayName string, onDone func(error)) {
	roomID := l.GetMyRoomID()
	if l.state == nil || l.state.Core == nil || l.state.Core.Friends == nil || roomID == "" {
		l.state.ShowInfoDialog(
			lang.LocalizeKey("launcher.discord_friends.invite_unavailable_title", "Invite Unavailable"),
			lang.LocalizeKey("launcher.discord_friends.invite_unavailable_message", "Invites are available only while sharing a room."),
		)
		if onDone != nil {
			onDone(errors.New("invite unavailable"))
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := l.state.Core.Friends.SendRoomInvite(ctx, roomID, accountID)
		fyne.Do(func() {
			if err != nil {
				l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.invite_failed", "Failed to send invite.")))
			} else {
				notify.Notify(
					lang.LocalizeKey("launcher.discord_friends.invite_sent_title", "Invite Sent"),
					lang.LocalizeKey("launcher.discord_friends.invite_sent_message", "Sent room invite to {{.Name}}.", map[string]any{"Name": displayName}),
				)
			}
			if onDone != nil {
				onDone(err)
			}
		})
	}()
}

// SendNativeJoinRequest requests to join a Mod of Us room, launching immediately if auto-approved.
func (l *Launcher) SendNativeJoinRequest(roomID, displayName string, onDone func(error)) {
	if l.state == nil || l.state.Core == nil || l.state.Core.Friends == nil || strings.TrimSpace(roomID) == "" {
		if onDone != nil {
			onDone(errors.New("room unavailable"))
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := l.state.Core.Friends.SendRoomJoinRequest(ctx, roomID)
		if err == nil && res != nil && res.Status == "approved" && res.JoinURL != "" {
			l.HandleJoinLink(res.JoinURL)
			if onDone != nil {
				fyne.Do(func() { onDone(nil) })
			}
			return
		}
		fyne.Do(func() {
			if err != nil {
				l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.join_request_failed_title", "Failed to Send Join Request")))
			} else {
				notify.Notify(
					lang.LocalizeKey("launcher.discord_friends.join_request_sent_title", "Join Request Sent"),
					lang.LocalizeKey("launcher.discord_friends.join_request_sent_message", "Sent join request to {{.Name}}.", map[string]any{"Name": displayName}),
				)
			}
			if onDone != nil {
				onDone(err)
			}
		})
	}()
}
