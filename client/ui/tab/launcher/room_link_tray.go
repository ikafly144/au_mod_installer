//go:build windows

package launcher

import (
	"context"
	"errors"
	_ "image/gif"
	_ "image/jpeg"
	"log/slog"
	"math"
	"strings"
	"time"

	"fyne.io/fyne/v2"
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

func (l *Launcher) setRoomVisibilitySelectorMode(mode string) {
	if l.roomVisibilitySelector == nil {
		return
	}
	norm := core.NormalizeRoomShareMode(mode)
	idx := 0
	switch norm {
	case core.RoomShareModeInviteOnly:
		idx = 1
	case core.RoomShareModePrivate:
		idx = 2
	}
	l.updatingRoomVisibility = true
	l.roomVisibilitySelector.SetSelectedIndex(idx)
	l.updatingRoomVisibility = false
}

func formatTempLinkRemaining(remaining time.Duration) string {
	if remaining <= 0 {
		return ""
	}
	if remaining >= time.Minute {
		mins := int(math.Ceil(remaining.Minutes()))
		return lang.LocalizeKey("launcher.join_link.remaining_minutes", "{{.Minutes}}m left", map[string]any{"Minutes": mins})
	}
	secs := max(int(math.Ceil(remaining.Seconds())), 1)
	return lang.LocalizeKey("launcher.join_link.remaining_seconds", "{{.Seconds}}s left", map[string]any{"Seconds": secs})
}

func (l *Launcher) showCopyLinkButtonFeedback() {
	l.copyFeedbackMu.Lock()
	l.copyFeedbackGen++
	gen := l.copyFeedbackGen
	l.copyFeedbackMu.Unlock()

	l.copyRoomLinkButton.SetText(lang.LocalizeKey("common.copied", "Copied"))
	time.AfterFunc(2*time.Second, func() {
		l.copyFeedbackMu.Lock()
		stillCurrent := l.copyFeedbackGen == gen
		l.copyFeedbackMu.Unlock()
		if !stillCurrent {
			return
		}
		fyne.Do(func() {
			l.copyFeedbackMu.Lock()
			ok := l.copyFeedbackGen == gen
			l.copyFeedbackMu.Unlock()
			if ok {
				l.copyRoomLinkButton.SetText(lang.LocalizeKey("launcher.join_link.copy", "Copy"))
			}
		})
	})
}

func (l *Launcher) resetCopyLinkButtonFeedback() {
	l.copyFeedbackMu.Lock()
	l.copyFeedbackGen++
	l.copyFeedbackMu.Unlock()
	l.copyRoomLinkButton.SetText(lang.LocalizeKey("launcher.join_link.copy", "Copy"))
}

func (l *Launcher) setupRoomLinkUI() {
	l.roomLinkStatusLabel.SetText("")
	l.roomLinkStatusLabel.Hide()
	l.copyRoomLinkButton.Disable()
	l.copyRoomLinkButton.Hide()
	l.regenerateRoomLinkButton.Disable()
	l.regenerateRoomLinkButton.Hide()
	l.revokeRoomLinkButton.Disable()
	l.revokeRoomLinkButton.Hide()
	l.shareRoomButton.Hide()
	panelBackground := uitheme.NewThemedInputRadiusRect(theme.ColorNameInputBackground)
	l.roomLinkRow = container.NewBorder(
		nil, nil,
		l.roomVisibilitySelector,
		container.NewHBox(
			l.roomLinkStatusLabel,
			l.shareRoomButton,
			l.copyRoomLinkButton,
			l.regenerateRoomLinkButton,
			l.revokeRoomLinkButton,
		),
	)
	l.roomLinkRow.Hide()
	l.roomVoiceToggleCheck = widget.NewCheck(lang.LocalizeKey("voice.host_toggle.label", "Enable proximity VC"), func(checked bool) {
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
			l.roomLinkRow,
			l.roomVoiceToggleCheck,
		)),
	)
	l.roomLinkTray.Hide()
}

func (l *Launcher) syncRoomLinkActionButtons(hasActiveTempLink bool, remaining time.Duration) {
	generating := l.state != nil && l.state.Core != nil && l.state.Core.IsRoomShareGenerating()
	if hasActiveTempLink {
		l.shareRoomButton.Hide()
		l.copyRoomLinkButton.Show()
		l.copyRoomLinkButton.Enable()
		l.regenerateRoomLinkButton.Show()
		l.revokeRoomLinkButton.Show()
		if generating {
			l.regenerateRoomLinkButton.Disable()
			l.revokeRoomLinkButton.Disable()
		} else {
			l.regenerateRoomLinkButton.Enable()
			l.revokeRoomLinkButton.Enable()
		}
		l.roomLinkStatusLabel.SetText(formatTempLinkRemaining(remaining))
		l.roomLinkStatusLabel.Show()
	} else {
		l.shareRoomButton.Show()
		if generating {
			l.shareRoomButton.SetText(lang.LocalizeKey("launcher.join_link.creating", "Creating..."))
			l.shareRoomButton.Disable()
		} else {
			l.shareRoomButton.SetText(lang.LocalizeKey("launcher.join_link.create", "Create Link"))
			if l.hostHasRoomLinkInfo {
				l.shareRoomButton.Enable()
			} else {
				l.shareRoomButton.Disable()
			}
		}
		l.resetCopyLinkButtonFeedback()
		l.copyRoomLinkButton.Disable()
		l.copyRoomLinkButton.Hide()
		l.regenerateRoomLinkButton.Disable()
		l.regenerateRoomLinkButton.Hide()
		l.revokeRoomLinkButton.Disable()
		l.revokeRoomLinkButton.Hide()
		l.roomLinkStatusLabel.SetText("")
		l.roomLinkStatusLabel.Hide()
	}
	if l.roomLinkRow != nil {
		l.roomLinkRow.Refresh()
	}
}

func (l *Launcher) updateRoomLinkTrayVisibility() {
	if l.roomLinkTray == nil {
		return
	}
	if l.roomLinkRow != nil {
		if l.hostHasRoomLinkInfo {
			l.roomLinkRow.Show()
		} else {
			l.roomLinkRow.Hide()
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

func (l *Launcher) startTempLinkCountdown() {
	l.tempLinkTickerMu.Lock()
	if l.tempLinkTickerStop != nil {
		l.tempLinkTickerMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	l.tempLinkTickerStop = stopCh
	l.tempLinkTickerMu.Unlock()

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case now := <-ticker.C:
				if l.state == nil || l.state.Core == nil {
					l.stopTempLinkCountdown()
					return
				}
				expired, shouldDeleteShare := l.state.Core.ClearExpiredTempJoinLink(now)
				if expired {
					l.stopTempLinkCountdown()
					if shouldDeleteShare {
						l.roomShareOpMu.Lock()
						l.state.Core.InvalidateCachedRoomShareSync()
						l.roomShareOpMu.Unlock()
					}
					fyne.Do(func() {
						l.syncRoomLinkActionButtons(false, 0)
						l.updateRoomLinkTrayVisibility()
					})
					return
				}
				cache := l.state.Core.GetSharedRoom()
				if !cache.HasActiveTempJoinLink(now) {
					l.stopTempLinkCountdown()
					return
				}
				rem := cache.ShareLinkExpiresAt.Sub(now)
				fyne.Do(func() {
					l.roomLinkStatusLabel.SetText(formatTempLinkRemaining(rem))
				})
			}
		}
	}()
}

func (l *Launcher) stopTempLinkCountdown() {
	l.tempLinkTickerMu.Lock()
	stopCh := l.tempLinkTickerStop
	l.tempLinkTickerStop = nil
	l.tempLinkTickerMu.Unlock()
	if stopCh != nil {
		close(stopCh)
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

func (l *Launcher) applyProfileBorderStyle(bg *uitheme.ThemedRect, profileID uuid.UUID) {
	bg.StrokeName = theme.ColorNameInputBorder
	bg.StrokeColor = nil
	bg.StrokeWidth = 1
	if l.state.Core.IsProfileRunning(profileID) {
		bg.StrokeName = ""
		bg.StrokeColor = launcherRunningProfileStrokeColor
		bg.StrokeWidth = 2
		bg.Refresh()
		return
	}
	if profileID == l.selectedProfileID {
		bg.StrokeName = theme.ColorNamePrimary
		bg.StrokeColor = nil
		bg.StrokeWidth = 2
	}
	bg.Refresh()
}

func (l *Launcher) resetAutoShareRetry() {
	l.autoShareRetryMu.Lock()
	l.autoShareNextRetryAt = time.Time{}
	l.autoShareFailCount = 0
	l.autoShareRetryMu.Unlock()
}

func autoShareBackoff(failCount int) time.Duration {
	switch failCount {
	case 0, 1:
		return 5 * time.Second
	case 2:
		return 10 * time.Second
	case 3:
		return 20 * time.Second
	default:
		return 30 * time.Second
	}
}

func (l *Launcher) triggerAutoShareIfNeeded(roomKey, shareMode string, gen uint64, now time.Time) {
	if shareMode == core.RoomShareModePrivate || roomKey == "" {
		return
	}
	l.autoShareRetryMu.Lock()
	if l.autoShareInFlight || (!l.autoShareNextRetryAt.IsZero() && now.Before(l.autoShareNextRetryAt)) {
		l.autoShareRetryMu.Unlock()
		return
	}
	l.autoShareInFlight = true
	l.autoShareRetryMu.Unlock()
	go l.ensureRoomShareForCurrentLobby(roomKey, shareMode, gen)
}

func (l *Launcher) refreshRoomLinkUI(info *core.IPCLobbyInfo, running bool) {
	if !running || !l.state.Core.IsDirectJoinEnabledForRunningProfile() {
		l.roomVisibilityOpGen.Add(1)
		l.resetAutoShareRetry()
		l.stopTempLinkCountdown()
		l.hostHasRoomLinkInfo = false
		l.currentLobbyRoomKey = ""
		l.state.Core.ClearCurrentRoomShareMode()
		l.syncRoomLinkActionButtons(false, 0)
		l.updateRoomLinkTrayVisibility()
		l.notifyRoomShareStateChanged()
		return
	}
	room, ok := l.state.Core.CurrentRoomInfo(info)
	if !ok {
		l.roomVisibilityOpGen.Add(1)
		l.resetAutoShareRetry()
		l.stopTempLinkCountdown()
		l.hostHasRoomLinkInfo = false
		l.currentLobbyRoomKey = ""
		l.state.Core.ClearCurrentRoomShareMode()
		l.syncRoomLinkActionButtons(false, 0)
		l.updateRoomLinkTrayVisibility()
		hadShare := l.state.Core.GetSharedRoom().RoomID != ""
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
	now := time.Now()

	if l.currentLobbyRoomKey != key {
		gen := l.roomVisibilityOpGen.Add(1)
		l.resetAutoShareRetry()
		l.stopTempLinkCountdown()
		l.currentLobbyRoomKey = key
		defaultMode := l.state.Core.DefaultRoomShareMode()
		l.currentRoomShareMode = defaultMode
		l.state.Core.SetCurrentRoomShareMode(key, defaultMode)
		l.setRoomVisibilitySelectorMode(defaultMode)

		cache := l.state.Core.GetSharedRoom()
		if cache.RoomKey != key && cache.RoomID != "" {
			l.state.Core.InvalidateCachedRoomShareAsync()
			l.state.Core.RefreshRichPresence()
		}
		l.syncRoomLinkActionButtons(false, 0)
		l.updateRoomLinkTrayVisibility()
		l.notifyRoomShareStateChanged()

		if defaultMode != core.RoomShareModePrivate {
			l.triggerAutoShareIfNeeded(key, defaultMode, gen, now)
		}
		return
	}

	if expired, shouldDeleteShare := l.state.Core.ClearExpiredTempJoinLink(now); expired {
		l.stopTempLinkCountdown()
		if shouldDeleteShare {
			go func() {
				l.roomShareOpMu.Lock()
				defer l.roomShareOpMu.Unlock()
				l.state.Core.InvalidateCachedRoomShareSync()
			}()
		}
	}

	cache := l.state.Core.GetSharedRoom()
	if l.currentRoomShareMode != core.RoomShareModePrivate &&
		(cache.RoomKey != key || cache.RoomID == "" || !cache.ShareExpiresAt.After(now)) {
		l.triggerAutoShareIfNeeded(key, l.currentRoomShareMode, l.roomVisibilityOpGen.Load(), now)
	}
	if cache.RoomKey == key && cache.HasActiveTempJoinLink(now) {
		l.syncRoomLinkActionButtons(true, cache.ShareLinkExpiresAt.Sub(now))
		l.startTempLinkCountdown()
	} else {
		l.syncRoomLinkActionButtons(false, 0)
	}
	l.updateRoomLinkTrayVisibility()
}

func (l *Launcher) onRoomVisibilitySelected(mode string) {
	norm := core.NormalizeRoomShareMode(mode)
	l.currentRoomShareMode = norm
	gen := l.roomVisibilityOpGen.Add(1)
	l.resetAutoShareRetry()
	roomKey := l.currentLobbyRoomKey
	if roomKey == "" || l.state == nil || l.state.Core == nil {
		return
	}
	l.state.Core.SetCurrentRoomShareMode(roomKey, norm)

	go func() {
		l.roomShareOpMu.Lock()
		defer l.roomShareOpMu.Unlock()

		if l.roomVisibilityOpGen.Load() != gen {
			return
		}

		hasRoom, shouldDeleteShare := l.state.Core.UpdateSharedRoomMode(roomKey, norm)
		if norm == core.RoomShareModePrivate {
			if hasRoom {
				if shouldDeleteShare {
					l.state.Core.InvalidateCachedRoomShareSync()
				} else {
					l.state.Core.SyncRoomShareVisibilityAsync()
				}
			}
			l.state.Core.RefreshRichPresence()
			l.notifyRoomShareStateChanged()
			return
		}
		if hasRoom {
			l.state.Core.SyncRoomShareVisibilityAsync()
			l.state.Core.RefreshRichPresence()
			l.notifyRoomShareStateChanged()
			return
		}
		if _, err := l.ensureRoomShareLocked(roomKey, norm, gen); err != nil {
			slog.Warn("Failed to open room for friends/Discord", "error", err)
			fyne.Do(func() {
				l.state.ShowErrorDialog(err)
			})
		}
	}()
}

func (l *Launcher) copyRoomLinkToClipboard() {
	link := strings.TrimSpace(l.state.Core.GetSharedRoom().ShareLinkURL)
	if link == "" {
		return
	}
	fyne.CurrentApp().Clipboard().SetContent(link)
	l.showCopyLinkButtonFeedback()
}

func (l *Launcher) revokeCurrentTempJoinLink() {
	cache := l.state.Core.GetSharedRoom()
	if cache.RoomID == "" || cache.ShareLinkURL == "" {
		return
	}
	roomID := cache.RoomID
	go func() {
		l.roomShareOpMu.Lock()
		defer l.roomShareOpMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := l.state.Rest.RevokeRoomJoinLink(ctx, roomID); err != nil {
			slog.Warn("Failed to revoke temporary join link", "error", err, "room_id", roomID)
			fyne.Do(func() {
				l.state.ShowErrorDialog(err)
			})
			return
		}

		l.stopTempLinkCountdown()
		shouldDeleteShare := l.state.Core.ClearTempJoinLink(roomID)
		if shouldDeleteShare {
			l.state.Core.InvalidateCachedRoomShareSync()
		}
		l.state.Core.RefreshRichPresence()
		l.notifyRoomShareStateChanged()

		fyne.Do(func() {
			l.syncRoomLinkActionButtons(false, 0)
			l.updateRoomLinkTrayVisibility()
		})
	}()
}

func (l *Launcher) ensureRoomShareForCurrentLobby(expectedRoomKey, shareMode string, expectedGen uint64) {
	defer func() {
		l.autoShareRetryMu.Lock()
		l.autoShareInFlight = false
		l.autoShareRetryMu.Unlock()
	}()
	l.roomShareOpMu.Lock()
	defer l.roomShareOpMu.Unlock()
	if l.roomVisibilityOpGen.Load() != expectedGen {
		return
	}
	roomID, err := l.ensureRoomShareLocked(expectedRoomKey, shareMode, expectedGen)
	l.autoShareRetryMu.Lock()
	if err != nil {
		l.autoShareFailCount++
		l.autoShareNextRetryAt = time.Now().Add(autoShareBackoff(l.autoShareFailCount))
	} else if roomID != "" {
		l.autoShareFailCount = 0
		l.autoShareNextRetryAt = time.Time{}
	}
	l.autoShareRetryMu.Unlock()
	if err != nil {
		slog.Warn("Failed to auto-open room for friends/Discord", "error", err)
	}
}

func (l *Launcher) ensureRoomShareLocked(expectedRoomKey, shareMode string, expectedGen uint64) (string, error) {
	if expectedGen != 0 && l.roomVisibilityOpGen.Load() != expectedGen {
		return "", nil
	}
	prof, _, ok := l.state.Core.CurrentRunningProfile()
	if !ok {
		return "", errors.New(lang.LocalizeKey("launcher.join_link.no_running_profile", "No running profile found."))
	}
	room, ok := l.state.Core.CurrentRoomInfo(l.state.Core.GetLobbyInfo())
	if !ok {
		return "", errors.New(lang.LocalizeKey("launcher.join_link.no_room", "Could not get room info. Please join a room and try again."))
	}
	roomKey := core.RoomKeyForCache(room, prof.ID)
	if expectedRoomKey != "" && roomKey != expectedRoomKey {
		return "", nil
	}

	normMode := core.NormalizeRoomShareMode(shareMode)
	friendsOpen := normMode != core.RoomShareModePrivate
	visibility := commonrest.RoomVisibilityInviteOnly
	if normMode == core.RoomShareModePublic {
		visibility = commonrest.RoomVisibilityPublic
	}

	cache := l.state.Core.GetSharedRoom()
	if cache.RoomKey == roomKey && cache.RoomID != "" && cache.ShareExpiresAt.After(time.Now()) {
		return cache.RoomID, nil
	}

	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(l.state.Rest.ServerBaseURL())
	if base == "" {
		return "", errors.New(lang.LocalizeKey("launcher.join_link.server_unavailable", "Cannot generate join link in this mode."))
	}
	aupack, err := l.state.Core.ExportProfileArchive(prof, iconPNG)
	if err != nil {
		return "", err
	}

	voiceRoomKey := proximity.ComputeRoomVoiceKey(room.MatchMakerIp, int(room.MatchMakerPort), room.ServerIP, int(room.ServerPort), room.LobbyCode)
	var roomID string
	var clientID, hostClientID int
	if l.state.Core.Proximity != nil {
		var found bool
		roomID, clientID, hostClientID, found = l.state.Core.Proximity.CurrentRoomIDForKey(voiceRoomKey)
		if !found {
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
			return "", createErr
		}
		roomID = snap.Room.RoomID
	}

	rs, err := l.state.Rest.PutRoomShare(ctx, roomID, aupack, visibility, friendsOpen, &room)
	if err != nil {
		return "", err
	}
	discordURL := strings.TrimSpace(rs.DiscordJoinURL)
	if strings.HasPrefix(discordURL, "/") {
		discordURL = strings.TrimRight(base, "/") + discordURL
	}
	var tempURL string
	var tempExp time.Time
	if rs.JoinLink != nil && rs.JoinLink.URL != "" {
		tempURL = strings.TrimSpace(rs.JoinLink.URL)
		if strings.HasPrefix(tempURL, "/") {
			tempURL = strings.TrimRight(base, "/") + tempURL
		}
		tempExp = rs.JoinLink.ExpiresAt
	}

	// Guard against lobby or visibility change while upload was in flight.
	if expectedGen != 0 && l.roomVisibilityOpGen.Load() != expectedGen {
		return "", nil
	}
	curRoom, curOK := l.state.Core.CurrentRoomInfo(l.state.Core.GetLobbyInfo())
	curProfID, _ := l.state.Core.CurrentRunningProfileAndPID()
	if !curOK || core.RoomKeyForCache(curRoom, curProfID) != roomKey {
		return "", nil
	}

	l.state.Core.SetSharedRoom(core.SharedRoomLink{
		RoomKey:            roomKey,
		RoomID:             roomID,
		ShareMode:          normMode,
		ShareGeneration:    rs.ShareGeneration,
		FriendsOpen:        rs.FriendsOpen,
		ShareExpiresAt:     rs.ExpiresAt,
		DiscordJoinURL:     discordURL,
		ShareLinkURL:       tempURL,
		ShareLinkExpiresAt: tempExp,
		LastHeartbeatAt:    time.Now(),
	})
	l.state.Core.RefreshRichPresence()
	l.notifyRoomShareStateChanged()
	return roomID, nil
}

func (l *Launcher) createOrRegenerateTempJoinLink() {
	if l.state.Core.IsRoomShareGenerating() {
		return
	}
	l.state.Core.SetRoomShareGenerating(true)
	fyne.Do(func() {
		cache := l.state.Core.GetSharedRoom()
		now := time.Now()
		l.syncRoomLinkActionButtons(cache.HasActiveTempJoinLink(now), cache.ShareLinkExpiresAt.Sub(now))
	})

	expectedRoomKey := l.currentLobbyRoomKey

	go func() {
		l.roomShareOpMu.Lock()
		defer func() {
			l.state.Core.SetRoomShareGenerating(false)
			l.roomShareOpMu.Unlock()
			fyne.Do(func() {
				cache := l.state.Core.GetSharedRoom()
				now := time.Now()
				if cache.HasActiveTempJoinLink(now) {
					l.syncRoomLinkActionButtons(true, cache.ShareLinkExpiresAt.Sub(now))
				} else {
					l.syncRoomLinkActionButtons(false, 0)
				}
				l.updateRoomLinkTrayVisibility()
			})
		}()

		shareMode := l.state.Core.CurrentRoomShareModeForKey(expectedRoomKey)
		roomID, err := l.ensureRoomShareLocked(expectedRoomKey, shareMode, 0)
		if err != nil {
			l.state.ShowErrorDialog(err)
			return
		}
		if roomID == "" {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := l.state.Rest.CreateRoomJoinLink(ctx, roomID)
		if err != nil {
			l.state.ShowErrorDialog(err)
			return
		}
		linkURL := strings.TrimSpace(res.URL)
		if strings.HasPrefix(linkURL, "/") {
			base := strings.TrimRight(strings.TrimSpace(l.state.Rest.ServerBaseURL()), "/")
			if base != "" {
				linkURL = base + linkURL
			}
		}

		curRoom, curOK := l.state.Core.CurrentRoomInfo(l.state.Core.GetLobbyInfo())
		curProfID, _ := l.state.Core.CurrentRunningProfileAndPID()
		if !curOK || (expectedRoomKey != "" && core.RoomKeyForCache(curRoom, curProfID) != expectedRoomKey) {
			return
		}
		if !l.state.Core.SetTempJoinLink(roomID, linkURL, res.ExpiresAt) {
			return
		}
		l.startTempLinkCountdown()
		fyne.Do(func() {
			if l.currentLobbyRoomKey != expectedRoomKey {
				return
			}
			l.hostHasRoomLinkInfo = true
			l.syncRoomLinkActionButtons(true, time.Until(res.ExpiresAt))
			l.updateRoomLinkTrayVisibility()
			fyne.CurrentApp().Clipboard().SetContent(linkURL)
			l.showCopyLinkButtonFeedback()
		})
	}()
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
	myShareURL := strings.TrimSpace(l.state.Core.GetSharedRoom().DiscordJoinURL)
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
	shareURL = strings.TrimSpace(l.state.Core.GetSharedRoom().DiscordJoinURL)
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
	ds.SendInviteWithCallback(userID, l.state.Core.GetSharedRoom().DiscordJoinURL, func(err error) {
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
