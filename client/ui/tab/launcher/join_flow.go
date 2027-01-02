//go:build windows

package launcher

import (
	"errors"
	_ "image/gif"
	_ "image/jpeg"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/core/profiles"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/clipboard"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/notify"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	clientrest "github.com/ikafly144/au_mod_installer/v2/client/rest"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

// SetOnRoomShareStateChanged registers a callback notified when active room sharing starts or stops.
func (l *Launcher) SetOnRoomShareStateChanged(fn func(hasActiveShare bool)) {
	l.callbackMu.Lock()
	l.onRoomShareStateChanged = fn
	l.callbackMu.Unlock()
}

func (l *Launcher) notifyRoomShareStateChanged() {
	l.callbackMu.RLock()
	fn := l.onRoomShareStateChanged
	l.callbackMu.RUnlock()
	if fn != nil {
		fn(l.state != nil && l.state.Core != nil && l.state.Core.HasActiveJoinableShare())
	}
}

func (l *Launcher) HandleJoinLink(s string) {
	l.handleJoinLinkWithVoiceDecision(s, proximity.RoomDecisionUndecided, true)
}

func (l *Launcher) handleJoinLinkWithVoiceDecision(s string, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	if strings.HasPrefix(s, "mod-of-us://") {
		l.handleJoinGameURIWithVoiceDecision(s, presetDecision, allowDiscordFallback)
		return
	}
	uri, err := url.Parse(s)
	if err != nil {
		slog.Error("Failed to parse join URI", "error", err, "uri", s)
		return
	}
	serverBase := l.state.Rest.ServerBaseURL()
	joinToken := ""
	path := strings.TrimPrefix(uri.Path, "/")
	if idx := strings.LastIndex(path, "/join/"); idx >= 0 {
		restPath := path[idx+len("/join/"):]
		if tok, _, _ := strings.Cut(restPath, "/"); tok != "" {
			joinToken = tok
			if uri.Scheme != "" && uri.Host != "" {
				prefix := strings.TrimSuffix(path[:idx], "/")
				if prefix != "" {
					serverBase = uri.Scheme + "://" + uri.Host + "/" + prefix
				} else {
					serverBase = uri.Scheme + "://" + uri.Host
				}
			}
		}
	} else if after, ok := strings.CutPrefix(path, "join/"); ok {
		if tok, _, _ := strings.Cut(after, "/"); tok != "" {
			joinToken = tok
			if uri.Scheme != "" && uri.Host != "" {
				serverBase = uri.Scheme + "://" + uri.Host
			}
		}
	} else if after, ok := strings.CutPrefix(path, "v3/"); ok {
		joinToken = after
	} else if !strings.Contains(path, "/") && path != "" {
		joinToken = path
	}
	if joinToken == "" && s != "" && !strings.Contains(s, "/") && !strings.Contains(s, ":") && !strings.Contains(s, "?") {
		joinToken = s
	}
	gameLink := &core.JoinGameLink{
		JoinToken:  joinToken,
		ServerBase: serverBase,
	}
	l.handleGameLinkWithVoiceDecision(gameLink, presetDecision, allowDiscordFallback)
}

func (l *Launcher) shareProfile(prof profile.Profile) {
	var d *uicommon.ClosableDialog
	shareCodeBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.copy_code", "Copy Share Code"),
		theme.ContentCopyIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsCode(prof, true)
		},
	)
	shareArchiveCopyBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.copy_archive", "Copy Archive"),
		theme.ContentCopyIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsArchive(prof, true)
		},
	)
	shareArchiveSaveBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.save_archive", "Save Archive"),
		theme.DocumentSaveIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsArchive(prof, false)
		},
	)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.share.options_hint", "Choose share action.")),
		shareCodeBtn,
		shareArchiveCopyBtn,
		shareArchiveSaveBtn,
	)

	d = uicommon.NewClosableDialog(
		lang.LocalizeKey("profile.share.options_title", "Share Profile"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(420, 240))
	d.Show()
}

func (l *Launcher) shareProfileAsCode(prof profile.Profile, copyToClipboard bool) {
	uri, err := l.state.Core.ExportProfile(prof)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if copyToClipboard {
		fyne.CurrentApp().Clipboard().SetContent(uri)
		dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.shared_clipboard", "Copied share code to clipboard."), l.state.Window)
		return
	}
	l.saveProfileShareCodeToFile(prof, uri)
}

func (l *Launcher) saveProfileShareCodeToFile(prof profile.Profile, uri string) {
	path, err := l.state.ExplorerSaveFile(
		lang.LocalizeKey("profile.share.code_file_type", "Share Code"),
		"*.txt",
		profileShareFileBaseName(prof)+".txt",
	)
	if err != nil {
		slog.Info("Save share code cancelled or failed", "error", err)
		return
	}
	if err := os.WriteFile(path, []byte(uri), 0600); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_save_share_code", "Failed to save share code: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.saved", "Saved profile output."), l.state.Window)
}

func (l *Launcher) shareProfileAsArchive(prof profile.Profile, copyToClipboard bool) {
	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	archive, err := l.state.Core.ExportProfileArchive(prof, iconPNG)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if copyToClipboard {
		tempFilePath := filepath.Join(os.TempDir(), profileShareFileBaseName(prof)+".aupack")
		if err := os.WriteFile(tempFilePath, archive, 0600); err != nil {
			dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_create_temp_archive", "Failed to create temporary archive file: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
			return
		}
		if err := clipboard.SetFile(tempFilePath); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.archive_clipboard", "Copied archive to clipboard."), l.state.Window)
		return
	}

	path, err := l.state.ExplorerSaveFile(
		lang.LocalizeKey("profile.share.archive_file_type", "Archive"),
		"*.aupack",
		profileShareFileBaseName(prof)+".aupack",
	)
	if err != nil {
		slog.Info("Save archive cancelled or failed", "error", err)
		return
	}
	if err := os.WriteFile(path, archive, 0600); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_save_archive", "Failed to save profile archive: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.saved", "Saved profile output."), l.state.Window)
}

func profileShareFileBaseName(prof profile.Profile) string {
	name := strings.TrimSpace(prof.Name)
	if name == "" {
		return "mod-of-us-profile"
	}
	invalidChars := []string{"\\", "/", ":", "*", "?", "\"", "<", ">", "|"}
	for _, ch := range invalidChars {
		name = strings.ReplaceAll(name, ch, "_")
	}
	return name
}

func (l *Launcher) showImportDialog() {
	var d *uicommon.ClosableDialog
	importCodeBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.import_clipboard", "Import from Clipboard"),
		theme.ContentPasteIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.showImportCodeDialog()
		},
	)
	importArchiveBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.import_file", "Import from Archive"),
		theme.FolderOpenIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.importProfileFromArchiveFileDialog()
		},
	)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.import_source_hint", "Choose how to import profile data.")),
		importCodeBtn,
		importArchiveBtn,
		widget.NewSeparator(),
		widget.NewLabel(lang.LocalizeKey("profile.import_drop_hint", "Or drop an archive (.aupack) onto this window to import.")),
	)
	d = uicommon.NewClosableDialog(
		lang.LocalizeKey("profile.import_source_title", "Import Profile"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(500, 220))
	d.Show()
}

func (l *Launcher) showImportCodeDialog() {
	entry := widget.NewMultiLineEntry()
	entry.PlaceHolder = "mod-of-us://profile/..."
	entry.SetMinRowsVisible(3)

	dialog.ShowCustomConfirm(lang.LocalizeKey("profile.import_title", "Import Profile"), lang.LocalizeKey("common.add", "Import"), lang.LocalizeKey("common.cancel", "Cancel"), entry, func(confirm bool) {
		if !confirm {
			return
		}
		l.state.SharedURI = strings.TrimSpace(entry.Text)
		l.checkSharedURI()
	}, l.state.Window)
}

func (l *Launcher) importProfileFromArchiveFileDialog() {
	path, err := l.state.ExplorerOpenFile(
		lang.LocalizeKey("profile.import_file_dialog_type", "Archive"),
		"*.aupack",
	)
	if err != nil {
		slog.Info("Archive selection cancelled or failed", "error", err)
		return
	}
	l.importProfileFromArchiveFile(path)
}

func (l *Launcher) importProfileFromArchiveFile(path string) {
	shared, iconPNG, err := l.state.Core.HandleSharedProfileArchiveFile(path)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.confirmAndImportProfile(shared, iconPNG)
}

func (l *Launcher) importProfileFromArchiveURI(uri fyne.URI) {
	if uri == nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.import_drop_unsupported", "Dropped item is not supported.")), l.state.Window)
		return
	}

	reader, err := storage.Reader(uri)
	if err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_read_dropped_archive", "Failed to read dropped archive: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	defer reader.Close()

	shared, iconPNG, err := l.state.Core.HandleImportReader(reader, uri.Extension())
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.confirmAndImportProfile(shared, iconPNG)
}

func (l *Launcher) handleDroppedURIs(uris []fyne.URI) {
	for _, uri := range uris {
		if uri != nil && strings.EqualFold(uri.Extension(), ".aupack") {
			l.importProfileFromArchiveURI(uri)
			return
		}
	}
	dialog.ShowError(errors.New(lang.LocalizeKey("profile.import_drop_no_zip", "No archive (.aupack) found in dropped items.")), l.state.Window)
}

func (l *Launcher) checkSharedURI() {
	if l.state.SharedURI == "" {
		return
	}
	sharedURI := strings.TrimSpace(l.state.SharedURI)
	l.state.SharedURI = ""
	if sharedURI == "" {
		return
	}
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})

	if parsed, err := url.Parse(sharedURI); err == nil {
		switch {
		case strings.EqualFold(parsed.Scheme, "http"), strings.EqualFold(parsed.Scheme, "https"):
			l.importProfileFromArchiveURL(parsed.String())
			return
		case strings.EqualFold(parsed.Scheme, "mod-of-us"):
			switch strings.ToLower(parsed.Host) {
			case "join_game":
				l.handleJoinGameURI(sharedURI)
				return
			case "profile":
				prof, err := l.state.Core.HandleSharedProfile(sharedURI)
				if err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.confirmAndImportProfile(prof, nil)
			default:
				slog.Info("Unknown mod-of-us URI host", "host", parsed.Host)
			}
			return
		}
	}

}

func (l *Launcher) joinGameErrorMessage(errorType string) string {
	switch errorType {
	case rest.JoinGameErrorSessionExpired:
		return lang.LocalizeKey("launcher.join_link.error.session_expired", "The join link has expired.")
	case rest.JoinGameErrorSessionNotFound:
		return lang.LocalizeKey("launcher.join_link.error.session_not_found", "The join link was not found.")
	case rest.JoinGameErrorInvalidSession:
		return lang.LocalizeKey("launcher.join_link.error.invalid_session", "The join link is invalid.")
	default:
		return lang.LocalizeKey("launcher.join_link.error.invalid_session", "The join link is invalid.")
	}
}

func (l *Launcher) handleJoinGameURI(sharedURI string) {
	l.handleJoinGameURIWithVoiceDecision(sharedURI, proximity.RoomDecisionUndecided, false)
}

func (l *Launcher) handleJoinGameURIWithVoiceDecision(sharedURI string, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	joinURI, err := l.state.Core.ParseJoinGameURI(sharedURI)
	if err != nil {
		notify.Alert(
			lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
			lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
		)
		dialog.ShowError(err, l.state.Window)
		return
	}
	if joinURI.ErrorType != "" {
		errMsg := l.joinGameErrorMessage(joinURI.ErrorType)
		notify.Alert(
			lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
			lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
		)
		l.state.ShowErrorDialog(errors.New(errMsg))
		return
	}
	l.handleGameLinkWithVoiceDecision(joinURI, presetDecision, allowDiscordFallback)
}

func (l *Launcher) handleGameLinkWithVoiceDecision(joinURI *core.JoinGameLink, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	if joinURI == nil || strings.TrimSpace(joinURI.JoinToken) == "" {
		return
	}

	if !l.joinGuard.TryStartSession(joinURI.JoinToken) {
		slog.Warn("Join session skipped (in flight or recently processed)", "requested", joinURI.JoinToken)
		return
	}
	attemptGen := l.joinGuard.AttemptGen()

	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	go func() {
		defer l.joinGuard.FinishSession(joinURI.JoinToken)

		shared, iconPNG, joinInfo, err := l.state.Core.HandleJoinGameDownload(joinURI.JoinToken, joinURI.ServerBase)
		fyne.DoAndWait(func() {
			if err != nil {
				displayErr := err
				switch {
				case errors.Is(err, clientrest.ErrJoinLinkExpired):
					displayErr = errors.New(l.joinGameErrorMessage(rest.JoinGameErrorSessionExpired))
				case errors.Is(err, clientrest.ErrJoinLinkNotFound):
					displayErr = errors.New(l.joinGameErrorMessage(rest.JoinGameErrorSessionNotFound))
				}
				notify.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": displayErr.Error()}),
				)
				dialog.ShowError(displayErr, l.state.Window)
				return
			}

			if joinInfo != nil && joinInfo.GameVersion != "" {
				gamePath := l.state.ModInstallDir()
				if gamePath == "" {
					gamePath, _ = l.state.Core.DetectGamePath()
				}
				if gamePath != "" {
					gameVersion, err := l.state.Core.GameVersion(gamePath)
					if err == nil && gameVersion != "" && joinInfo.GameVersion != gameVersion {
						errMsg := lang.LocalizeKey(
							"launcher.error.game_version_mismatch",
							"The room's Among Us version ({{.RoomVersion}}) does not match your installed game version ({{.GameVersion}}).",
							map[string]any{
								"RoomVersion": joinInfo.GameVersion,
								"GameVersion": gameVersion,
							},
						)
						notify.Alert(
							lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
							lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
						)
						l.state.ShowErrorDialog(errors.New(errMsg))
						return
					}
				}
			}

			var roomLauncherVer string
			if joinInfo != nil {
				roomLauncherVer = joinInfo.LauncherVersion
			}
			if roomLauncherVer == "" && shared != nil {
				roomLauncherVer = shared.LauncherVersion
			}
			if matched, normRoom, normLocal := versioning.CheckLauncherVersionMatch(roomLauncherVer, l.state.Version); !matched {
				var errMsg string
				if normRoom != "" {
					errMsg = lang.LocalizeKey(
						"launcher.error.launcher_version_mismatch",
						"The room's launcher version ({{.RoomVersion}}) does not match your launcher version ({{.LauncherVersion}}). Please update your launcher to the same version.",
						map[string]any{
							"RoomVersion":     normRoom,
							"LauncherVersion": normLocal,
						},
					)
				} else {
					errMsg = lang.LocalizeKey(
						"launcher.error.launcher_version_legacy_host",
						"Cannot join because the host is using an older launcher version (your version: {{.LauncherVersion}}). Please ask the host to update their launcher.",
						map[string]any{
							"LauncherVersion": normLocal,
						},
					)
				}
				notify.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
				)
				l.state.ShowErrorDialog(errors.New(errMsg))
				return
			}

			proceedJoin := func(decision proximity.RoomDecision) {
				if decision != proximity.RoomDecisionUndecided && joinInfo != nil && l.state.Core != nil && l.state.Core.Proximity != nil {
					rk := proximity.ComputeRoomVoiceKey(
						joinInfo.MatchMakerIp,
						int(joinInfo.MatchMakerPort),
						joinInfo.ServerIP,
						int(joinInfo.ServerPort),
						joinInfo.LobbyCode,
					)
					l.state.Core.Proximity.SetPresetGuestVoiceDecision(rk, decision)
				}

				runningProfileID, runningPID := l.state.Core.CurrentRunningProfileAndPID()
				if runningProfile, ok := l.state.Core.ProfileManager.Get(runningProfileID); ok && runningPID > 0 && runningProfile.MatchesShared(*shared) && l.state.Core.IsDirectJoinEnabledForRunningProfile() {
					if !l.joinGuard.TryDirectJoin(runningPID, joinInfo.LobbyCode, joinInfo.MatchMakerIp, joinInfo.MatchMakerPort) {
						slog.Warn("Skipping duplicate direct join request to game process", "pid", runningPID, "lobby", joinInfo.LobbyCode)
						return
					}
					if errCh := l.state.Core.SendLobbyJoinByPID(runningPID, *joinInfo); errCh != nil {
						go func() {
							if err := <-errCh; err != nil {
								notify.Alert(
									lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
									lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
								)
								fyne.Do(func() {
									dialog.ShowError(errors.New(lang.LocalizeKey("launcher.error.failed_to_send_join_request", "Could not send the join request to Among Us: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
								})
							}
						}()
					}
					notify.Notify(
						lang.LocalizeKey("notification.game_launch_success.title", "Game Launched"),
						lang.LocalizeKey("launcher.join_link.join_sent", "Joining the room in Among Us..."),
					)
					l.state.ShowInfoDialog(
						lang.LocalizeKey("common.success", "Success"),
						lang.LocalizeKey("launcher.join_link.join_sent", "Joining the room in Among Us..."),
					)
					return
				}
				if err := l.importProfileWithJoinInfo(shared, iconPNG, joinInfo); err != nil {
					notify.Alert(
						lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
						lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
					)
					dialog.ShowError(err, l.state.Window)
					return
				}
			}

			if presetDecision != proximity.RoomDecisionUndecided {
				proceedJoin(presetDecision)
				return
			}
			sameVoiceServer := l.state != nil && l.state.Rest != nil && profiles.SameAPIServerBase(joinURI.ServerBase, l.state.Rest.ServerBaseURL())
			if joinInfo != nil && joinInfo.VoiceEnabled && sameVoiceServer {
				loggedIn := l.state.Core != nil && l.state.Core.DiscordService != nil && l.state.Core.DiscordService.IsSessionActive()
				msgText := lang.LocalizeKey("voice.join_prompt.message", "Proximity voice chat is enabled in this room. Join voice chat when entering?")
				if !loggedIn {
					msgText = lang.LocalizeKey("voice.join_prompt.message_login_required", "Proximity voice chat is enabled in this room. Sign in with Discord to join voice chat.")
				}
				msgLabel := widget.NewLabel(msgText)
				msgLabel.Wrapping = fyne.TextWrapWord

				var modal *dialog.CustomDialog
				cancelBtn := widget.NewButton(lang.LocalizeKey("common.cancel", "Cancel"), func() {
					if modal != nil {
						modal.Hide()
					}
				})
				withoutVCBtn := widget.NewButton(lang.LocalizeKey("voice.join_prompt.without_vc", "Join Without VC"), func() {
					if modal != nil {
						modal.Hide()
					}
					if l.joinGuard.AttemptGen() != attemptGen {
						return
					}
					proceedJoin(proximity.RoomDecisionDeclined)
				})
				var primaryBtn fyne.CanvasObject
				if loggedIn {
					btn := widget.NewButton(lang.LocalizeKey("voice.join_prompt.with_vc", "Join with VC"), func() {
						if modal != nil {
							modal.Hide()
						}
						if l.joinGuard.AttemptGen() != attemptGen {
							return
						}
						proceedJoin(proximity.RoomDecisionAccepted)
					})
					btn.Importance = widget.HighImportance
					primaryBtn = btn
				} else {
					primaryBtn = uicommon.NewDiscordBlurpleButton(lang.LocalizeKey("voice.join_prompt.login_and_join", "Sign in & Join VC"), func() {
						if modal != nil {
							modal.Hide()
						}
						if l.joinGuard.AttemptGen() != attemptGen {
							return
						}
						uicommon.StartDiscordAccountLinking(l.state, func() {
							fyne.Do(func() {
								if l.joinGuard.AttemptGen() != attemptGen {
									return
								}
								proceedJoin(proximity.RoomDecisionAccepted)
							})
						})
					})
				}

				modal = dialog.NewCustomWithoutButtons(
					lang.LocalizeKey("voice.join_prompt.title", "Proximity Voice Chat"),
					container.NewPadded(msgLabel),
					l.state.Window,
				)
				modal.SetButtons([]fyne.CanvasObject{cancelBtn, withoutVCBtn, primaryBtn})
				modal.Resize(fyne.NewSize(460, 200))
				modal.Show()
				return
			}

			proceedJoin(proximity.RoomDecisionUndecided)
		})
	}()
}

func (l *Launcher) checkSharedArchive() {
	if l.state.SharedArchive == "" {
		return
	}
	path := l.state.SharedArchive
	l.state.SharedArchive = ""
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	l.importProfileFromArchiveFile(path)
}

func (l *Launcher) importProfileFromArchiveURL(archiveURL string) {
	if archiveURL == "" {
		return
	}

	bar := widget.NewProgressBar()
	bar.SetValue(0)
	loadingProgress := uicommon.NewFyneProgress(bar)

	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.import_url_loading", "Downloading archive...")),
		bar,
	)
	loadingDialog := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("profile.import_title", "Import Profile"),
		content,
		l.state.Window,
	)
	loadingDialog.Resize(fyne.NewSize(420, 130))
	loadingDialog.Show()

	go func() {
		path, err := l.state.Core.DownloadArchiveURLToTempFile(archiveURL, loadingProgress)
		fyne.Do(func() {
			if loadingDialog != nil {
				loadingDialog.Hide()
			}
			if err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			defer os.Remove(path)
			l.importProfileFromArchiveFile(path)
		})
	}()
}

func (l *Launcher) confirmAndImportProfile(prof *profile.SharedProfile, iconPNG []byte) {
	dialog.ShowConfirm(lang.LocalizeKey("profile.import_title", "Import Profile"), lang.LocalizeKey("profile.import_message", "Do you want to import the shared profile '{{.Name}}'?", map[string]any{"Name": prof.Name}), func(confirm bool) {
		if !confirm {
			return
		}

		if existing, found := l.state.ProfileManager.Get(prof.ID); found {
			if existing.UpdatedAt.After(prof.UpdatedAt) {
				dialog.ShowConfirm(lang.LocalizeKey("profile.overwrite_title", "Overwrite Profile"), lang.LocalizeKey("profile.overwrite_message", "The existing profile is newer than the imported one. Do you want to overwrite it?"), func(confirm bool) {
					if !confirm {
						return
					}
					l.importProfile(prof, iconPNG)
				}, l.state.Window)
				return
			}
		}

		l.importProfile(prof, iconPNG)
	}, l.state.Window)
}

func (l *Launcher) importProfile(shared *profile.SharedProfile, iconPNG []byte) {
	prof, err := l.state.Core.ImportSharedProfile(shared, iconPNG)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if prof != nil {
		l.invalidateProfileIconCache(prof.ID)
	}
	l.refreshProfiles()
}

func (l *Launcher) importProfileWithJoinInfo(shared *profile.SharedProfile, iconPNG []byte, joinInfo *core.LaunchJoinInfo) error {
	prof, err := l.state.Core.ImportSharedProfile(shared, iconPNG)
	if err != nil {
		return err
	}

	if prof != nil {
		l.invalidateProfileIconCache(prof.ID)
	}

	l.refreshProfiles()
	for i, p := range l.profiles {
		if p.ID == prof.ID {
			l.profileList.Select(i)
			break
		}
	}
	if joinInfo != nil {
		l.state.SetPendingJoinInfo(joinInfo)
		l.runLaunch()
	}
	return nil
}
