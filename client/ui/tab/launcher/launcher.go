//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/core/profiles"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/notify"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

type Launcher struct {
	state                    *uicommon.State
	launchButton             *widget.Button
	shareRoomButton          *widget.Button
	copyRoomLinkButton       *widget.Button
	regenerateRoomLinkButton *widget.Button
	revokeRoomLinkButton     *widget.Button
	roomLinkStatusLabel      *widget.Label
	roomVisibilitySelector   *widget.Select
	roomLinkEntry            *widget.Label
	roomLinkContainer        *fyne.Container
	roomLinkHeaderBar        *fyne.Container
	roomLinkActionBar        *fyne.Container
	roomLinkTray             *fyne.Container
	roomLinkTrayToggle       *widget.Button
	roomVoiceToggleCheck     *widget.Check
	updatingRoomVoiceToggle  bool
	updatingRoomVisibility   bool
	hostHasRoomLinkInfo      bool
	hostInRoomForVC          bool
	roomLinkTrayExpanded     bool
	roomLinkExpiredNotice    bool
	currentLobbyRoomKey      string
	currentRoomShareMode     string
	roomShareOpMu            sync.Mutex
	tempLinkTickerMu         sync.Mutex
	tempLinkTickerStop       chan struct{}
	voicePanel               *voicePanel
	createProfileButton      *widget.Button
	importProfileButton      *widget.Button

	profileList       *widget.List
	profileGrid       *fyne.Container
	profileGridScroll *container.Scroll
	profileViews      *fyne.Container
	toggleViewButton  *widget.Button
	sortOrderButton   *widget.Button
	sortSelect        *widget.Select
	profiles          []profile.Profile
	selectedProfileID uuid.UUID
	isGridView        bool
	sortMode          string
	sortDescending    bool

	joinGuard *profiles.JoinGuard

	modThumbMu             sync.Mutex
	modThumbnailImageCache map[string]image.Image
	modThumbnailFetched    map[string]bool
	modThumbnailLoading    map[string]bool

	profileIconMu      sync.Mutex
	profileIconCache   map[uuid.UUID]image.Image
	profileIconFetched map[uuid.UUID]bool

	callbackMu              sync.RWMutex
	onRoomShareStateChanged func(hasActiveShare bool)

	canLaunchListener binding.DataListener

	content *fyne.Container
}

var _ uicommon.Tab = (*Launcher)(nil)

const (
	prefLauncherViewMode       = "launcher.view_mode"
	prefLauncherSortMode       = "launcher.sort_mode"
	prefLauncherSortDescending = "launcher.sort_descending"

	viewModeList = "list"
	viewModeGrid = "grid"

	launcherListThumbMinSize = float32(88)
	launcherGridCardWidth    = float32(124) // Icon area + inner gaps
	launcherGridCardHeight   = float32(172)
	launcherGridIconAreaSize = float32(116)
	launcherGridIconInset    = float32(2)
	launcherGridMenuSize     = float32(22)
	launcherGridMenuInset    = float32(4)
	launcherRunningBadgeSize = float32(24)
	launcherRunningBadgeGap  = float32(4)

	restoredProcessWatchInterval = 2 * time.Second
)

var launcherRunningProfileStrokeColor = color.NRGBA{R: 43, G: 138, B: 74, A: 255}

func NewLauncherTab(s *uicommon.State) *Launcher {
	var l Launcher
	viewMode := fyne.CurrentApp().Preferences().StringWithFallback(prefLauncherViewMode, viewModeList)
	sortMode := profiles.NormalizeSortMode(fyne.CurrentApp().Preferences().StringWithFallback(prefLauncherSortMode, profiles.SortModeName))
	sortDescending := fyne.CurrentApp().Preferences().BoolWithFallback(prefLauncherSortDescending, profiles.DefaultSortDescending(sortMode))
	publicVisibilityLabel := lang.LocalizeKey("launcher.party.visibility.public", "Anyone")
	inviteOnlyVisibilityLabel := lang.LocalizeKey("launcher.party.visibility.invite_only", "Invite Only")
	closedVisibilityLabel := lang.LocalizeKey("launcher.party.visibility.closed", "Private")
	defaultShareMode := core.RoomShareModePublic
	if s != nil && s.Core != nil {
		defaultShareMode = s.Core.DefaultRoomShareMode()
	}
	l = Launcher{
		state:                    s,
		launchButton:             widget.NewButtonWithIcon(lang.LocalizeKey("launcher.launch", "Launch"), theme.MediaPlayIcon(), l.runLaunch),
		shareRoomButton:          widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.create", "Create Join Link"), theme.MailForwardIcon(), func() { l.createOrRegenerateTempJoinLink(false) }),
		copyRoomLinkButton:       widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.copy", "Copy Link"), theme.ContentCopyIcon(), l.copyRoomLinkToClipboard),
		regenerateRoomLinkButton: widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.regenerate", "Regenerate"), theme.ViewRefreshIcon(), func() { l.createOrRegenerateTempJoinLink(true) }),
		revokeRoomLinkButton:     widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.revoke", "Revoke"), theme.CancelIcon(), l.revokeCurrentTempJoinLink),
		roomLinkStatusLabel:      widget.NewLabel(""),
		roomVisibilitySelector: widget.NewSelect([]string{publicVisibilityLabel, inviteOnlyVisibilityLabel, closedVisibilityLabel}, func(selected string) {
			if l.updatingRoomVisibility {
				return
			}
			mode := core.RoomShareModePublic
			switch selected {
			case inviteOnlyVisibilityLabel:
				mode = core.RoomShareModeInviteOnly
			case closedVisibilityLabel:
				mode = core.RoomShareModePrivate
			}
			l.onRoomVisibilitySelected(mode)
		}),
		roomLinkEntry:          widget.NewLabel(""),
		currentRoomShareMode:   defaultShareMode,
		createProfileButton:    widget.NewButtonWithIcon(lang.LocalizeKey("profile.create", "Create Profile"), theme.ContentAddIcon(), l.createProfile),
		importProfileButton:    widget.NewButtonWithIcon(lang.LocalizeKey("profile.import", "Import"), theme.ContentPasteIcon(), l.showImportDialog),
		sortMode:               sortMode,
		sortDescending:         sortDescending,
		isGridView:             viewMode == viewModeGrid,
		joinGuard:              profiles.NewJoinGuard(nil),
		modThumbnailImageCache: map[string]image.Image{},
		modThumbnailFetched:    map[string]bool{},
		modThumbnailLoading:    map[string]bool{},
		profileIconCache:       map[uuid.UUID]image.Image{},
		profileIconFetched:     map[uuid.UUID]bool{},
	}
	l.createProfileButton.Importance = widget.HighImportance
	l.shareRoomButton.Importance = widget.MediumImportance
	l.shareRoomButton.Disable()
	l.copyRoomLinkButton.Importance = widget.MediumImportance
	l.copyRoomLinkButton.Disable()
	l.regenerateRoomLinkButton.Importance = widget.LowImportance
	l.regenerateRoomLinkButton.Disable()
	l.revokeRoomLinkButton.Importance = widget.LowImportance
	l.revokeRoomLinkButton.Disable()
	l.roomLinkEntry.Selectable = true
	l.roomLinkEntry.Wrapping = fyne.TextWrapOff
	l.setRoomVisibilitySelectorMode(defaultShareMode)

	l.init()
	if s != nil && s.Core != nil {
		s.Core.AddFlagsListener(func(core.FlagSnapshot) {
			fyne.Do(func() {
				l.updateRoomLinkTrayVisibility()
			})
		})
	}

	return &l
}

func (l *Launcher) init() {
	inviteHandlers := core.InviteEventHandlers{
		OnInviteReceived: func(senderName string) {
			notify.Notify(
				lang.LocalizeKey("notification.invite.title", "Game Invite Received"),
				lang.LocalizeKey("notification.invite.message_from_user", "{{.Name}} has invited you to join their game.", map[string]any{"Name": senderName}),
			)
		},
		OnJoinRequestReceived: func(senderName string) {
			notify.Notify(
				lang.LocalizeKey("notification.join_request.title", "Join Request Received"),
				lang.LocalizeKey("notification.join_request.message", "{{.Name}} has requested to join your game.", map[string]any{"Name": senderName}),
			)
		},
		OnJoinRequestAutoAccepted: func(senderName string) {
			notify.Notify(
				lang.LocalizeKey("notification.join_request_auto_accepted.title", "Join Request Auto-Accepted"),
				lang.LocalizeKey("notification.join_request_auto_accepted.message", "Automatically accepted {{.Name}}'s join request.", map[string]any{"Name": senderName}),
			)
		},
	}
	l.state.Core.BindDiscordActivityHandlers(l.HandleJoinLink, inviteHandlers)
	l.state.Core.BindNativeFriendsHandlers(l.HandleJoinLink, inviteHandlers)

	l.state.SetOnSharedURIReceived(func(uri string) {
		fyne.Do(func() {
			l.state.SharedURI = uri
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
			l.checkSharedURI()
		})
	})
	l.state.SetOnSharedArchiveReceived(func(path string) {
		fyne.Do(func() {
			l.state.SharedArchive = path
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
			l.checkSharedArchive()
		})
	})
	l.state.SetOnActivateReceived(func() {
		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
		})
	})
	l.state.OnDroppedURIs = func(uris []fyne.URI) {
		fyne.Do(func() {
			l.handleDroppedURIs(uris)
		})
	}
	l.state.OnGameStarted = func(profileID uuid.UUID, pid int) {
		fyne.Do(func() {
			l.refreshProfileHighlights()
			l.checkLaunchState()
		})
	}
	l.state.OnGameExited = func(profileID uuid.UUID) {
		l.stopTempLinkCountdown()
		l.state.Core.InvalidateCachedRoomShareAsync()
		l.notifyRoomShareStateChanged()
		fyne.Do(func() {
			l.refreshProfileHighlights()
			l.refreshRoomLinkUI(nil, false)
			l.checkLaunchState()
		})
	}
	l.state.OnLobbyInfoUpdated = func(info *core.IPCLobbyInfo) {
		slog.Info("Received lobby info", "info", fmt.Sprintf("%+v", info))
		fyne.Do(func() {
			l.refreshRoomLinkUI(info, true)
		})
	}
	l.state.OnProfileMetricsUpdated = func(profileID uuid.UUID) {
		fyne.Do(func() {
			l.refreshProfiles()
		})
	}
	l.setupRoomLinkUI()
	if l.canLaunchListener == nil {
		l.canLaunchListener = binding.NewDataListener(l.checkLaunchState)
		l.state.CanLaunch.AddListener(l.canLaunchListener)
	}
	l.launchButton.Importance = widget.HighImportance

	l.setupProfileList()
	l.setupProfileGrid()
	l.setupToolbar()
	l.refreshProfiles()
	l.checkLaunchState()
	l.checkSharedURI()
	l.checkSharedArchive()
	l.restoreRunningProfiles()
}

func (l *Launcher) restoreRunningProfiles() {
	runningProfiles, err := l.state.Core.LoadRunningProfilesFromLocks()
	if err != nil {
		slog.Warn("Failed to load running profiles from lock files", "error", err)
		return
	}

	restored := false
	for _, info := range runningProfiles {
		if restored {
			slog.Warn("Skipping extra running profile lock because launcher supports one active profile", "profile_id", info.ProfileID, "game_pid", info.GamePID)
			continue
		}
		prof, ok := l.state.Core.ProfileManager.Get(info.ProfileID)
		if !ok {
			slog.Warn("Skipping running profile lock because profile was not found", "profile_id", info.ProfileID, "game_pid", info.GamePID)
			continue
		}
		directJoinEnabled := info.DirectJoinEnabled
		proximityEnabled := info.ProximityVoiceEnabled
		if !info.CapabilitiesRecorded {
			if l.state.Core.HasLegacyLobbyUtilsInstalled(prof) {
				directJoinEnabled = true
				proximityEnabled = true
			}
		}
		slog.Info("Restoring running profile from lock file", "profile_id", info.ProfileID, "game_pid", info.GamePID, "direct_join", directJoinEnabled, "proximity_voice", proximityEnabled, "play_started_at", info.PlayStartedAt)
		l.state.Core.SetRunningDirectJoin(directJoinEnabled)
		l.state.Core.SetRunningProximityVoice(proximityEnabled)
		l.state.Core.SetRunningPlayStartedAt(info.PlayStartedAt)
		l.state.Core.SetRunningProfile(info.ProfileID)
		restored = true
		l.state.Core.OnGameStartedInternal(info.ProfileID, info.GamePID)
		l.state.Core.WatchRestoredRunningProfile(info.ProfileID, info.GamePID, info.PlayStartedAt, restoredProcessWatchInterval, func() {
			fyne.Do(l.checkLaunchState)
			if err := l.state.Core.UpdateProfileLaunchMetrics(info.ProfileID, info.PlayStartedAt, time.Now()); err != nil {
				l.state.SetError(err)
			}
		})
		fyne.Do(l.checkLaunchState)
	}
}

func (l *Launcher) Tab() (*container.TabItem, error) {
	header := container.NewVBox(
		container.NewPadded(container.NewBorder(
			nil,
			nil,
			container.NewHBox(l.toggleViewButton, l.sortOrderButton, l.sortSelect),
			container.NewHBox(l.createProfileButton, l.importProfileButton),
		)),
	)

	l.voicePanel = newVoicePanel(l)

	footer := container.NewVBox(
		l.voicePanel.widget(),
		l.roomLinkTray,
		l.launchButton,
		l.state.ErrorText,
	)
	l.profileViews = container.NewStack(l.profileList, l.profileGridScroll)
	l.switchProfileView()

	l.content = container.NewBorder(
		header,
		footer,
		nil,
		nil,
		l.profileViews,
	)
	return container.NewTabItem(lang.LocalizeKey("launcher.tab_name", "Launcher"), l.content), nil
}

func (l *Launcher) runLaunch() {
	l.state.ClearError()
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_path", "Game path is not specified.")))
		return
	}

	if l.selectedProfileID == uuid.Nil() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_profile", "Please select a profile to launch.")))
		return
	}

	if err := l.state.Core.ValidateGameBinary(path); err != nil {
		_ = l.state.TakePendingJoinInfo()
		dialog.ShowError(err, l.state.Window)
		return
	}

	// Find selected profile
	var targetProfile profile.Profile
	for _, prof := range l.profiles {
		if prof.ID == l.selectedProfileID {
			targetProfile = prof
			break
		}
	}
	if targetProfile.ID == uuid.Nil() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_profile", "Please select a profile to launch.")))
		return
	}
	if l.state.Core.IsAnyProfileBusy() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("error.game_already_running", "Already running.")))
		return
	}
	l.state.Core.SetRunningDirectJoin(false)
	l.state.Core.SetRunningProximityVoice(false)

	launchDialog, launchProgress := l.newLaunchProgressDialog()
	l.state.Core.SetLaunchingProfile(targetProfile.ID, true)
	l.checkLaunchState()
	l.launchButton.Disable()
	if err := l.state.CanInstall.Set(false); err != nil {
		slog.Warn("Failed to set canInstall", "error", err)
	}
	if err := l.state.CanLaunch.Set(false); err != nil {
		slog.Warn("Failed to set canLaunch", "error", err)
	} // Disable launch while downloading
	fyne.Do(launchDialog.Show)

	go func() {
		var launchErr error
		progressShown := true
		defer func() {
			l.state.Core.SetLaunchingProfile(targetProfile.ID, false)
			fyne.DoAndWait(func() {
				if progressShown {
					launchDialog.Hide()
				}
				l.checkLaunchState()
			})
			if launchErr != nil {
				_ = l.state.TakePendingJoinInfo()
				l.state.SetError(launchErr)
				notify.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": launchErr.Error()}),
				)
			}
		}()

		// Resolve dependencies, verify bundled assets, and download mods to cache.
		resolvedVersions, err := l.state.Core.PrepareProfileModsForLaunch(path, targetProfile, launchProgress)
		if err != nil {
			switch {
			case errors.Is(err, core.ErrResolveDependencies):
				detail := err.Error()
				if unwrapped := errors.Unwrap(err); unwrapped != nil {
					detail = unwrapped.Error()
				}
				launchErr = errors.New(lang.LocalizeKey("launcher.error.failed_to_resolve_dependencies", "Failed to resolve dependencies: {{.Error}}", map[string]any{"Error": detail}))
			case errors.Is(err, core.ErrBundledLobbyUtilsMissing):
				slog.Error("Failed to resolve bundled LobbyUtils.dll", "error", err)
				launchErr = errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found."))
			case errors.Is(err, core.ErrBundledProfileIsolationMissing):
				slog.Error("Failed to resolve bundled ProfileIsolationPatcher.dll", "error", err)
				launchErr = errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found."))
			default:
				launchErr = err
			}
			return
		}

		// Set active profile
		if err := l.state.ActiveProfile.Set(targetProfile.ID.String()); err != nil {
			launchErr = err
			return
		}

		l.state.ClearError()
		fyne.DoAndWait(func() {
			launchDialog.Hide()
			progressShown = false
		})
		directJoinEnabled := l.state.Core.ProfileHasDirectJoin(targetProfile, resolvedVersions)
		proximityVoiceEnabled := l.state.Core.ProfileHasProximityVoice(targetProfile, resolvedVersions)
		l.state.Core.SetRunningDirectJoin(directJoinEnabled)
		l.state.Core.SetRunningProximityVoice(proximityVoiceEnabled)
		l.state.Core.SetLaunchingProfile(targetProfile.ID, false)
		l.state.Core.SetRunningProfile(targetProfile.ID)
		fyne.DoAndWait(l.checkLaunchState)

		// Proceed to Launch (cleanup runs once launch completes or Epic re-auth is cancelled).
		l.state.Launch(path, directJoinEnabled, proximityVoiceEnabled, func() {
			l.state.Core.StopLobbyPolling()
			l.state.Core.SetRunningDirectJoin(false)
			l.state.Core.SetRunningProximityVoice(false)
			l.state.Core.SetRunningPlayStartedAt(time.Time{})
			l.state.Core.ClearRunningProfile(targetProfile.ID)
			_ = l.state.CanLaunch.Set(true)
			_ = l.state.CanInstall.Set(true)
			fyne.Do(l.checkLaunchState)
		})
	}()
}

func (l *Launcher) newLaunchProgressDialog() (*dialog.CustomDialog, *uicommon.FyneProgress) {
	return l.newProgressDialog(
		"launcher.launch.title",
		"Launching",
		"launcher.launch.in_progress",
		"Preparing launch. Please wait...",
	)
}

func (l *Launcher) checkLaunchState() {
	runningProfileID, launching := l.state.Core.CurrentBusyProfile()
	if runningProfileID != uuid.Nil() && launching {
		l.launchButton.SetText(lang.LocalizeKey("launcher.launch.preparing", "Preparing launch..."))
		l.launchButton.SetIcon(theme.MediaStopIcon())
		l.launchButton.Disable()
		return
	}
	if runningProfileID != uuid.Nil() {
		l.launchButton.SetText(lang.LocalizeKey("launcher.launch.running", "Running..."))
		l.launchButton.SetIcon(theme.MediaStopIcon())
		l.launchButton.Disable()
		return
	}
	l.launchButton.SetText(lang.LocalizeKey("launcher.launch", "Launch"))
	l.launchButton.SetIcon(theme.MediaPlayIcon())

	// Enable launch if profile selected and game path exists
	// We might also check if game is running (handled in state.Launch but button state is good to have)

	// Check Game Path
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		l.launchButton.Disable()
		return
	}
	if _, err := os.Stat(filepath.Join(path, "Among Us.exe")); os.IsNotExist(err) {
		l.launchButton.Disable()
		return
	}

	// Check Profile Selected
	if l.selectedProfileID == uuid.Nil() {
		l.launchButton.Disable()
		return
	}

	l.launchButton.Enable()
}

func (l *Launcher) syncProfile(prof profile.Profile) {
	if l.state.Core.IsProfileBusy(prof.ID) {
		dialog.ShowError(errors.New(lang.LocalizeKey("error.game_already_running", "Already running.")), l.state.Window)
		return
	}
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		dialog.ShowError(errors.New(lang.LocalizeKey("launcher.error.no_path", "Game path is not specified.")), l.state.Window)
		return
	}

	if err := l.state.Core.ValidateGameBinary(path); err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}

	if _, err := l.state.Core.GameVersion(path); err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}

	syncDialog, syncProgress := l.newSyncProgressDialog()
	l.launchButton.Disable()
	if err := l.state.CanInstall.Set(false); err != nil {
		slog.Warn("Failed to set canInstall", "error", err)
	}
	if err := l.state.CanLaunch.Set(false); err != nil {
		slog.Warn("Failed to set canLaunch", "error", err)
	}
	fyne.Do(syncDialog.Show)

	go func() {
		var syncErr error
		defer func() {
			fyne.DoAndWait(func() {
				syncDialog.Hide()
				l.checkLaunchState()
			})
			if syncErr != nil {
				l.state.SetError(syncErr)
				return
			}
			l.state.ClearError()
			l.state.ShowInfoDialog(
				lang.LocalizeKey("common.success", "Success"),
				lang.LocalizeKey("launcher.sync.success", "Profile has been re-synced and mods re-downloaded."),
			)
		}()

		// Resolve dependencies, verify bundled assets, re-download mods, and sync profile directory.
		if err := l.state.Core.ResyncProfile(path, prof, syncProgress); err != nil {
			switch {
			case errors.Is(err, core.ErrResolveDependencies):
				detail := err.Error()
				if unwrapped := errors.Unwrap(err); unwrapped != nil {
					detail = unwrapped.Error()
				}
				syncErr = errors.New(lang.LocalizeKey("launcher.error.failed_to_resolve_dependencies", "Failed to resolve dependencies: {{.Error}}", map[string]any{"Error": detail}))
			case errors.Is(err, core.ErrBundledLobbyUtilsMissing):
				slog.Error("Failed to resolve bundled LobbyUtils.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found."))
			case errors.Is(err, core.ErrBundledProfileIsolationMissing):
				slog.Error("Failed to resolve bundled ProfileIsolationPatcher.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found."))
			default:
				syncErr = err
			}
			return
		}
	}()
}

func (l *Launcher) newSyncProgressDialog() (*dialog.CustomDialog, *uicommon.FyneProgress) {
	return l.newProgressDialog(
		"launcher.sync.title",
		"Syncing Profile",
		"launcher.sync.in_progress",
		"Syncing profile. Please wait...",
	)
}

func (l *Launcher) newProgressDialog(titleKey, titleDefault, messageKey, messageDefault string) (*dialog.CustomDialog, *uicommon.FyneProgress) {
	bar := widget.NewProgressBar()
	bar.SetValue(0)
	progressBar := uicommon.NewFyneProgress(bar)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey(messageKey, messageDefault)),
		bar,
	)
	d := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey(titleKey, titleDefault),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(420, 140))
	return d, progressBar
}
