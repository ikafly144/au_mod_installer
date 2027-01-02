//go:build windows

package ui

import (
	"context"
	"log/slog"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"image/color"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/win32ext"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/sidebar"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/tab/launcher"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/tab/repo"
	servertab "github.com/ikafly144/au_mod_installer/v2/client/ui/tab/server"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/tab/settings"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/topbar"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"
)

type resizeAwareStackLayout struct {
	lastSize fyne.Size
	onLayout func(fyne.Size)
}

func (l *resizeAwareStackLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var minSize fyne.Size
	for _, obj := range objects {
		if obj == nil || !obj.Visible() {
			continue
		}
		minSize = minSize.Max(obj.MinSize())
	}
	return minSize
}

func (l *resizeAwareStackLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	pos := fyne.NewPos(0, 0)
	for _, obj := range objects {
		if obj == nil {
			continue
		}
		obj.Move(pos)
		obj.Resize(size)
	}
	if l.onLayout != nil && size != l.lastSize {
		l.lastSize = size
		l.onLayout(size)
	}
}

type Config struct {
	stateOptions []uicommon.Option
	stateInits   []func(*uicommon.State)
	silent       bool
}

func WithSilent(silent bool) func(*Config) {
	return func(cfg *Config) {
		cfg.silent = silent
	}
}

func WithStateOptions(options ...uicommon.Option) func(*Config) {
	return func(cfg *Config) {
		cfg.stateOptions = options
	}
}

func WithStateInit(init func(*uicommon.State)) func(*Config) {
	return func(cfg *Config) {
		cfg.stateInits = append(cfg.stateInits, init)
	}
}

func Main(w fyne.Window, version string, sharedURI string, sharedArchive string, cfg ...func(*Config)) error {
	var config Config

	for _, c := range cfg {
		c(&config)
	}

	state, err := uicommon.NewState(w, version, config.stateOptions...)
	if err != nil {
		return err
	}
	state.SharedURI = sharedURI
	state.SharedArchive = sharedArchive

	var (
		initOnce                sync.Once
		windowInitialized       bool
		lastNormalWindowSize    fyne.Size
		textDropCleanup         func()
		launcherTabInst         *launcher.Launcher
		dropOverlayInst         *dropOverlay
		friendsSidebar          *sidebar.FriendsSidebar
		topBar                  *topbar.TopBar
		settingsInst            *settings.Settings
		settingsContent         fyne.CanvasObject
		settingsModalOpen       bool
		activeSettingsModal     *uicommon.ClosableDialog
		settingsListenerOnce    sync.Once
		pendingDisplayScale     float32
		lastSettingsModalTarget fyne.Size
	)

	// Set fallback handlers for IPC before stateInits (which starts the IPC listener)
	state.SetOnActivateReceived(func() {
		fyne.Do(func() {
			if state.ShowWindow != nil {
				state.ShowWindow()
			}
		})
	})
	state.SetOnSharedURIReceived(func(uri string) {
		fyne.Do(func() {
			state.SharedURI = uri
			if state.ShowWindow != nil {
				state.ShowWindow()
			}
		})
	})
	state.SetOnSharedArchiveReceived(func(path string) {
		fyne.Do(func() {
			state.SharedArchive = path
			if state.ShowWindow != nil {
				state.ShowWindow()
			}
		})
	})

	for _, init := range config.stateInits {
		init(state)
	}

	buildFullUI := func() {
		l := launcher.NewLauncherTab(state)
		launcherTabInst = l
		launcherTab, err := l.Tab()
		if err != nil {
			slog.Error("Failed to create launcher tab", "error", err)
			return
		}

		avatarCache := uicommon.NewDiscordAvatarCache()

		friendsSidebar = sidebar.NewFriendsSidebar(state, avatarCache, sidebar.Callbacks{
			CanSendInvite:           l.CanSendDiscordInvite,
			CanSendNativeInvite:     l.CanSendNativeInvite,
			IsFriendInSameRoom:      l.IsFriendInSameSession,
			InSameRoomUserIDs:       l.InSameRoomProximityUserIDs,
			GetMyLobbyContext:       l.GetMyLobbyContext,
			GetMyRoomID:             l.GetMyRoomID,
			OnAcceptInvite:          l.AcceptPendingActivityInvite,
			OnAcceptJoinRequest:     l.AcceptPendingJoinRequest,
			OnRejectJoinRequest:     l.RejectPendingJoinRequest,
			OnSendInvite:            l.SendRoomInviteToFriend,
			OnSendJoinRequest:       l.SendJoinRequestToFriend,
			OnSendNativeInvite:      l.SendNativeRoomInvite,
			OnSendNativeJoinRequest: l.SendNativeJoinRequest,
		})

		l.SetOnRoomShareStateChanged(func(hasActiveShare bool) {
			if !hasActiveShare && state.Core != nil && state.Core.Invites != nil {
				state.Core.Invites.ClearJoinRequests()
			}
			fyne.Do(friendsSidebar.RefreshInviteAvailability)
		})

		repoPlaceholder := container.NewStack()
		var loadRepoOnce sync.Once

		serverPlaceholder := container.NewStack()
		var loadServerOnce sync.Once

		mainContentStack := container.NewStack(launcherTab.Content)

		onSelectTab := func(tabID topbar.TabID) {
			switch tabID {
			case topbar.TabLauncher:
				mainContentStack.Objects = []fyne.CanvasObject{launcherTab.Content}
			case topbar.TabRepository:
				loadRepoOnce.Do(func() {
					r := repo.NewRepository(state)
					t, err := r.Tab()
					if err == nil {
						repoPlaceholder.Objects = []fyne.CanvasObject{t.Content}
						repoPlaceholder.Refresh()
					} else {
						slog.Error("Failed to create repo tab", "error", err)
					}
				})
				mainContentStack.Objects = []fyne.CanvasObject{repoPlaceholder}
			case topbar.TabServer:
				loadServerOnce.Do(func() {
					st := servertab.NewServerTab(state)
					t, err := st.Tab()
					if err == nil {
						serverPlaceholder.Objects = []fyne.CanvasObject{t.Content}
						serverPlaceholder.Refresh()
					} else {
						slog.Error("Failed to create server tab", "error", err)
					}
				})
				mainContentStack.Objects = []fyne.CanvasObject{serverPlaceholder}
			}
			mainContentStack.Refresh()
		}

		syncSettingsModalSize := func() {
			if activeSettingsModal == nil || w.Canvas() == nil {
				return
			}
			avail := w.Canvas().Size()
			if _, hasWin32Ext := w.(win32ext.Win32Window); hasWin32Ext && !w.FullScreen() && topBar != nil {
				avail.Height = max(avail.Height-topBar.TitleBarHeight(), float32(1))
			}
			target := uicommon.SettingsModalSize(avail)
			if target == lastSettingsModalTarget {
				return
			}
			lastSettingsModalTarget = target
			activeSettingsModal.Resize(target)
		}

		openSettingsModal := func() {
			if settingsModalOpen {
				return
			}
			if settingsInst == nil {
				settingsInst = settings.NewSettings(state)
				settingsInst.SetOnDisplayScaleApplied(func(scale float32) {
					cur := fyne.CurrentApp().Settings().Scale()
					if cur <= 0 {
						cur = 1
					}
					if math.Abs(float64(cur-scale)) < 0.001 {
						pendingDisplayScale = 0
						uicommon.ApplyScaledMainWindowSize(w, scale)
						fyne.Do(func() {
							lastSettingsModalTarget = fyne.Size{}
							syncSettingsModalSize()
						})
						return
					}
					pendingDisplayScale = scale
				})
				settingsListenerOnce.Do(func() {
					fyne.CurrentApp().Settings().AddListener(func(s fyne.Settings) {
						appliedScale := s.Scale()
						if appliedScale <= 0 {
							appliedScale = 1
						}
						fyne.Do(func() {
							if pendingDisplayScale > 0 && math.Abs(float64(appliedScale-pendingDisplayScale)) < 0.001 {
								pendingDisplayScale = 0
								uicommon.ApplyScaledMainWindowSize(w, appliedScale)
								fyne.Do(func() {
									lastSettingsModalTarget = fyne.Size{}
									syncSettingsModalSize()
								})
								return
							}
							lastSettingsModalTarget = fyne.Size{}
							syncSettingsModalSize()
						})
					})
				})
				content, err := settingsInst.Content()
				if err != nil {
					slog.Error("Failed to create settings content", "error", err)
					return
				}
				settingsContent = content
			}
			settingsInst.RefreshAccountInfo()

			settingsModalOpen = true
			d := uicommon.NewClosableDialog(
				lang.LocalizeKey("settings.title", "Settings"),
				settingsContent,
				w,
			)
			activeSettingsModal = d
			d.SetOnClosed(func() {
				settingsModalOpen = false
				activeSettingsModal = nil
				lastSettingsModalTarget = fyne.Size{}
				state.StopVoiceTests()
			})
			lastSettingsModalTarget = fyne.Size{}
			syncSettingsModalSize()
			d.Show()
		}

		extWin, hasWin32Ext := w.(win32ext.Win32Window)
		topBar = topbar.NewTopBarWithOptions(state, avatarCache, onSelectTab, openSettingsModal, topbar.Options{
			CustomTitleBar:      hasWin32Ext,
			CaptionButtonsWidth: 3 * 46,
		})

		w.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
			if state.OnDroppedURIs != nil {
				state.OnDroppedURIs(uris)
			}
		})

		minSizeSpacer := canvas.NewRectangle(color.Transparent)
		minSizeSpacer.SetMinSize(fyne.NewSize(uicommon.MinWindowWidth, uicommon.MinWindowHeight))
		var layoutRoot fyne.CanvasObject
		if hasWin32Ext {
			w.SetPadded(false)
			body := container.NewPadded(container.NewBorder(nil, nil, nil, friendsSidebar.Object(), mainContentStack))
			layoutRoot = container.NewBorder(topBar.Object(), nil, nil, nil, body)
			extWin.SetCustomTitleBar(win32ext.TitleBarConfig{
				Enabled:               true,
				HeightDIP:             46,
				CaptionButtonWidthDIP: 46,
				HeightProvider:        topBar.TitleBarHeight,
			})
		} else {
			layoutRoot = container.NewBorder(topBar.Object(), nil, nil, friendsSidebar.Object(), mainContentStack)
		}
		w.SetContent(container.New(&resizeAwareStackLayout{
			onLayout: func(size fyne.Size) {
				if windowInitialized && size.Width > 0 && size.Height > 0 && uicommon.IsMainWindowNormal(w) {
					if c := w.Canvas(); c != nil {
						if cs := c.Size(); cs.Width > 0 && cs.Height > 0 {
							lastNormalWindowSize = cs
						}
					}
				}
				syncSettingsModalSize()
			},
		}, minSizeSpacer, layoutRoot))
		w.SetFixedSize(false)

		dropOverlayInst = newDropOverlay(w)
		state.SetOnDragStateChanged(func(preview uicommon.DropPreview) {
			fyne.Do(func() {
				if dropOverlayInst == nil {
					return
				}
				if !state.IsWindowVisible() {
					dropOverlayInst.Hide()
					return
				}
				dropOverlayInst.Update(preview)
			})
		})

		for s, ok := state.Core.DiscordService.PopQueue(); ok; s, ok = state.Core.DiscordService.PopQueue() {
			l.HandleJoinLink(s)
		}
	}

	state.ShowWindow = func() {
		justInitialized := false
		initOnce.Do(func() {
			justInitialized = true
			buildFullUI()
			w.Show()
			state.SetWindowVisible(true)
			if _, err := state.EnableNativeCustomWindowFrame(); err != nil {
				slog.Warn("Failed to enable native custom window frame", "error", err)
			}
			if cleanup, err := state.EnableNativeTextDrop(); err != nil {
				slog.Warn("Failed to enable native OLE text drop", "error", err)
			} else {
				textDropCleanup = cleanup
			}
			restoredNormal, _ := uicommon.RestoreMainWindowState(w)
			lastNormalWindowSize = restoredNormal
			windowInitialized = true
		})

		if !justInitialized {
			w.Show()
			state.SetWindowVisible(true)
		}
		w.RequestFocus()
		if state.Core != nil && state.Core.DiscordService != nil {
			state.Core.DiscordService.SetIdleActivityEnabled(true)
		}
		uicommon.BringMainWindowToFront(w)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if state.Core != nil && state.Core.Voice != nil {
		state.Core.Voice.InitSubsystem(ctx, state.ProximitySimEnabled)
	}
	var closeOnce sync.Once
	onClosed := func() {
		closeOnce.Do(func() {
			wasVisible := state.IsWindowVisible()
			state.SetWindowVisible(false)
			if windowInitialized && wasVisible {
				uicommon.SaveMainWindowState(w, lastNormalWindowSize)
			}
			if state.Core != nil && state.Core.Voice != nil {
				state.Core.Voice.ShutdownSubsystem()
			}
			if state.Core != nil && state.Core.Invites != nil {
				state.Core.Invites.Close()
			}
			if friendsSidebar != nil {
				friendsSidebar.Close()
			}
			if topBar != nil {
				topBar.Close()
			}
			state.InvokeCloseIPC()
			if state.Core != nil && state.Core.DiscordService != nil {
				state.Core.DiscordService.SetIdleActivityEnabled(false)
			}
			if dropOverlayInst != nil {
				dropOverlayInst.Hide()
			}
			if textDropCleanup != nil {
				textDropCleanup()
			}
			cancel()
		})
	}

	setupSystemTray(w, state, onClosed)

	w.SetCloseIntercept(func() {
		resident := fyne.CurrentApp().Preferences().BoolWithFallback("tray_resident", true)
		gameRunning := state.Core != nil && state.Core.IsAnyProfileBusy()
		if resident || gameRunning {
			state.StopVoiceTests()
			if friendsSidebar != nil {
				friendsSidebar.DismissPopups()
			}
			if topBar != nil {
				topBar.DismissPopups()
			}
			if dropOverlayInst != nil {
				dropOverlayInst.Hide()
			}
			if windowInitialized {
				uicommon.SaveMainWindowState(w, lastNormalWindowSize)
			}
			w.Hide()
			state.SetWindowVisible(false)
			if state.Core != nil && state.Core.DiscordService != nil {
				state.Core.DiscordService.SetIdleActivityEnabled(false)
			}
			slog.Info("Main window hidden to system tray", "tray_resident", resident, "game_running", gameRunning)
			go func() {
				time.Sleep(300 * time.Millisecond)
				runtime.GC()
				debug.FreeOSMemory()
			}()
		} else {
			if onClosed != nil {
				onClosed()
			}
			w.SetCloseIntercept(nil)
			w.Close()
			fyne.CurrentApp().Quit()
		}
	})

	state.AddOnGameExitedListener(func(profileID uuid.UUID) {
		fyne.Do(func() {
			resident := fyne.CurrentApp().Preferences().BoolWithFallback("tray_resident", true)
			if !resident && !state.IsWindowVisible() && (state.Core == nil || !state.Core.IsAnyProfileBusy()) {
				slog.Info("Game exited and tray residency is disabled while window is hidden; quitting application")
				if onClosed != nil {
					onClosed()
				}
				w.SetCloseIntercept(nil)
				w.Close()
				fyne.CurrentApp().Quit()
			}
		})
	})

	if !config.silent || sharedURI != "" || sharedArchive != "" {
		state.ShowWindow()
	} else {
		// In silent mode, perform a prompt GC/FreeOSMemory after setting up tray
		go func() {
			time.Sleep(300 * time.Millisecond)
			runtime.GC()
			debug.FreeOSMemory()
		}()
	}

	if state.Core.DiscordService != nil {
		ds := state.Core.DiscordService
		ds.Connect()
		if !config.silent && !fyne.CurrentApp().Preferences().Bool("tried_discord_login") {
			go func() {
				ds.WaitReady()
				if !ds.IsLoggedIn() {
					fyne.Do(func() {
						var loginDialog *dialog.CustomDialog
						if ds.StartSignIn(func(success bool) {
							fyne.Do(func() {
								if loginDialog != nil {
									loginDialog.Hide()
								}
								if success {
									fyne.CurrentApp().Preferences().SetBool("tried_discord_login", true)
								}
							})
						}) {
							progress := widget.NewProgressBarInfinite()
							content := container.NewVBox(
								widget.NewLabel(lang.LocalizeKey("settings.discord_login_waiting", "Please complete the Discord login in your browser.")),
								progress,
							)
							loginDialog = dialog.NewCustom(
								lang.LocalizeKey("settings.discord_login_in_progress_title", "Login in progress"),
								lang.LocalizeKey("common.cancel", "Cancel"),
								content,
								w,
							)
							loginDialog.SetOnClosed(func() {
								if ds.IsSigningIn() {
									ds.AbortSignIn()
								}
							})
							loginDialog.Resize(fyne.NewSize(420, 160))
							loginDialog.Show()
						}
					})
				}
			}()
		}
	}
	state.Core.StartActivityPolling(ctx)
	state.Core.StartFlagsPolling(ctx)
	state.Core.StartFriendsSync(ctx)
	state.StartPeriodicUpdateChecker(ctx)
	w.SetOnClosed(onClosed)
	fyne.Do(func() {
		slog.Info("Application started", "silent", config.silent)
		if launcherTabInst != nil {
			for s, ok := state.Core.DiscordService.PopQueue(); ok; s, ok = state.Core.DiscordService.PopQueue() {
				launcherTabInst.HandleJoinLink(s)
			}
		}
	})
	runtime.LockOSThread()
	fyne.CurrentApp().Run()
	return nil
}
