package uicommon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core/updater"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
)

func (s *State) updaterService() *updater.Service {
	if s.Core != nil && s.Core.Updater != nil {
		return s.Core.Updater
	}
	var prefs fyne.Preferences
	if app := fyne.CurrentApp(); app != nil {
		prefs = app.Preferences()
	}
	return updater.New(s.Rest, NewFynePreferencesStore(prefs), s.Version, nil)
}

// CheckForUpdates checks for an available update and shows dialogs according to interactive mode.
func (s *State) CheckForUpdates(_ context.Context, interactive bool) {
	if s.Rest == nil {
		if interactive {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("update.error.offline", "Cannot check for updates in offline mode.")))
		}
		return
	}

	tag, isMandatory, err := s.updaterService().CheckAvailable()
	if err != nil {
		slog.Error("Failed to check for updates via server", "error", err)
		if interactive {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("update.check_failed", "Failed to check for updates: {{.Error}}", map[string]any{"Error": err.Error()})))
		}
		return
	}

	if tag != "" {
		slog.Info("Update available", "version", tag, "current", s.Version)
		s.ShowUpdateDialog(tag, isMandatory)
	} else {
		slog.Info("No updates available", "current", s.Version)
		if interactive {
			s.ShowInfoDialog(
				lang.LocalizeKey("update.title", "Update"),
				lang.LocalizeKey("update.latest", "You are using the latest version ({{.Version}}).", map[string]any{"Version": s.Version}),
			)
		}
	}
}

func (s *State) ShowUpdateDialog(tag string, isMandatory bool) {
	if s.Window == nil {
		return
	}

	fyne.Do(func() {
		s.dialogLock.Lock()
		if s.activeDialog != nil {
			s.dialogLock.Unlock()
			return
		}
		s.dialogLock.Unlock()

		confirmMsg := lang.LocalizeKey("update.available", "New version \"{{.Version}}\" is available. Do you want to update now?", map[string]any{"Version": tag})

		confirmDialog := dialog.NewConfirm(
			lang.LocalizeKey("update.title", "Update Available"),
			confirmMsg,
			func(yes bool) {
				if yes {
					s.PerformUpdate(tag)
				} else if isMandatory {
					s.showMandatoryUpdateRequiredDialog()
				}
			},
			s.Window,
		)
		confirmDialog.SetDismissText(lang.LocalizeKey("update.later", "Later"))
		confirmDialog.SetConfirmText(lang.LocalizeKey("update.now", "Update Now"))

		var d dialog.Dialog = confirmDialog

		s.dialogLock.Lock()
		s.activeDialog = d
		s.dialogLock.Unlock()

		d.SetOnClosed(func() {
			s.dialogLock.Lock()
			if s.activeDialog == d {
				s.activeDialog = nil
			}
			s.dialogLock.Unlock()
		})

		d.Show()
	})
}

func (s *State) PerformUpdate(tag string) {
	if s.Window == nil {
		return
	}

	statusLabel := widget.NewLabel(lang.LocalizeKey("update.downloading", "Downloading and applying update..."))
	progressBar := widget.NewProgressBar()
	progressBar.SetValue(0)
	content := container.NewVBox(statusLabel, progressBar)

	progressDialog := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("update.title", "Update"),
		content,
		s.Window,
	)
	progressDialog.Resize(fyne.NewSize(380, 100))
	progressDialog.Show()

	go func() {
		installerLaunched, err := s.updaterService().Apply(context.Background(), tag, func(p updater.Progress) {
			fyne.Do(func() {
				progressBar.SetValue(p.Ratio)
				statusLabel.SetText(fmt.Sprintf("%s (%s / %s)",
					lang.LocalizeKey("update.downloading", "Downloading and applying update..."),
					updater.FormatBytes(p.Downloaded),
					updater.FormatBytes(p.Total),
				))
			})
		})
		if err != nil {
			slog.Error("Failed to update", "error", err)
			fyne.Do(func() {
				progressDialog.Hide()
				s.ShowErrorDialog(errors.New(lang.LocalizeKey("update.failed", "Update failed: {{.Error}}", map[string]any{"Error": err.Error()})))
			})
			return
		}

		fyne.Do(func() {
			progressDialog.Hide()
			if installerLaunched {
				slog.Info("Installer launched, exiting to allow update")
				if app := fyne.CurrentApp(); app != nil {
					app.Quit()
				}
				return
			}
			if err := updater.RestartSelf(); err != nil {
				slog.Error("Failed to restart application", "error", err)
			}
			if app := fyne.CurrentApp(); app != nil {
				app.Quit()
			}
		})
	}()
}

func (s *State) showMandatoryUpdateRequiredDialog() {
	if s.Window == nil {
		if app := fyne.CurrentApp(); app != nil {
			app.Quit()
		}
		return
	}
	errDialog := dialog.NewError(
		errors.New(lang.LocalizeKey("update.required", "Update is required to continue. Please update to the latest version and restart the application.")),
		s.Window,
	)
	errDialog.SetOnClosed(func() {
		if app := fyne.CurrentApp(); app != nil {
			app.Quit()
		}
	})
	errDialog.Show()
}

// StartPeriodicUpdateChecker starts background update checks via Core.Updater.
func (s *State) StartPeriodicUpdateChecker(ctx context.Context) {
	s.updaterService().StartPeriodicCheck(ctx, s.IsInitial, func(tag string, isMandatory bool) {
		s.ShowUpdateDialog(tag, isMandatory)
	})
}

// RunDeprecatedVersionUpdateWindow displays a standalone update-only window when the server
// rejects the client's API schema version as deprecated (HTTP 410, code=api_version_deprecated).
func RunDeprecatedVersionUpdateWindow(a fyne.App, restClient rest.Client, currentVersion string) {
	slog.Info("Showing deprecated API version update window", "current_version", currentVersion)
	var prefs fyne.Preferences
	if a != nil {
		prefs = a.Preferences()
	}
	svc := updater.New(restClient, NewFynePreferencesStore(prefs), currentVersion, nil)

	w := a.NewWindow(lang.LocalizeKey("update.required_title", "Update Required"))
	w.SetCloseIntercept(func() {
		a.Quit()
	})

	openReleasePage := func() {
		parsed, err := url.Parse(updater.LatestReleasePageURL)
		if err != nil {
			slog.Warn("Failed to parse release page URL", "error", err)
			return
		}
		if err := a.OpenURL(parsed); err != nil {
			slog.Warn("Failed to open release page URL", "error", err)
		}
	}

	messageLabel := widget.NewLabel(lang.LocalizeKey(
		"update.api_deprecated_message",
		"This version of Mod of Us is no longer supported by the server.\nPlease update to the latest version to continue.",
	))
	messageLabel.Wrapping = fyne.TextWrapWord

	statusLabel := widget.NewLabel("")
	statusLabel.Wrapping = fyne.TextWrapWord
	statusLabel.Hide()

	progressBar := widget.NewProgressBar()
	progressBar.SetValue(0)
	progressBar.Hide()

	var updateBtn *widget.Button
	var releaseBtn *widget.Button
	var exitBtn *widget.Button

	releaseBtn = widget.NewButton(lang.LocalizeKey("update.open_release_page", "Open Release Page"), func() {
		openReleasePage()
	})
	releaseBtn.Hide()

	exitBtn = widget.NewButton(lang.LocalizeKey("common.exit", "Exit"), func() {
		a.Quit()
	})

	updateBtn = widget.NewButton(lang.LocalizeKey("update.now", "Update Now"), func() {
		updateBtn.Disable()
		exitBtn.Disable()
		releaseBtn.Hide()
		progressBar.SetValue(0)
		progressBar.Show()
		statusLabel.SetText(lang.LocalizeKey("update.checking", "Checking for updates..."))
		statusLabel.Show()

		go func() {
			tag, err := svc.ResolveDeprecatedClientTag()
			if err != nil {
				if errors.Is(err, updater.ErrNoNewerVersionAvailable) {
					slog.Warn("No newer release tag available for deprecated client", "current_version", currentVersion)
					fyne.Do(func() {
						progressBar.Hide()
						statusLabel.SetText(lang.LocalizeKey(
							"update.api_deprecated_no_newer_release",
							"A newer version has not been published on the server yet. Please try again later or check the releases page.",
						))
						releaseBtn.Show()
						updateBtn.Enable()
						exitBtn.Enable()
					})
					return
				}
				slog.Error("Failed to fetch update info for deprecated client", "error", err)
				openReleasePage()
				fyne.Do(func() {
					progressBar.Hide()
					statusLabel.SetText(lang.LocalizeKey(
						"update.api_deprecated_open_release",
						"Could not fetch update information automatically. The releases page has been opened in your browser. Please download and install the latest version.",
					))
					releaseBtn.Show()
					updateBtn.Enable()
					exitBtn.Enable()
				})
				return
			}

			installerLaunched, updateErr := updater.ApplyTag(context.Background(), tag, func(p updater.Progress) {
				fyne.Do(func() {
					progressBar.SetValue(p.Ratio)
					statusLabel.SetText(fmt.Sprintf("%s (%s / %s)",
						lang.LocalizeKey("update.downloading", "Downloading and applying update..."),
						updater.FormatBytes(p.Downloaded),
						updater.FormatBytes(p.Total),
					))
				})
			})
			if updateErr != nil {
				slog.Error("Failed to update deprecated client", "tag", tag, "error", updateErr)
				fyne.Do(func() {
					progressBar.Hide()
					statusLabel.SetText(lang.LocalizeKey("update.failed", "Update failed: {{.Error}}", map[string]any{"Error": updateErr.Error()}))
					releaseBtn.Show()
					updateBtn.Enable()
					exitBtn.Enable()
				})
				return
			}

			fyne.Do(func() {
				progressBar.Hide()
				if installerLaunched {
					slog.Info("Installer launched for deprecated client update; exiting")
					a.Quit()
					return
				}
				if err := updater.RestartSelf(); err != nil {
					slog.Error("Failed to restart application after update", "error", err)
				}
				a.Quit()
			})
		}()
	})
	updateBtn.Importance = widget.HighImportance

	buttons := container.NewHBox(releaseBtn, exitBtn, updateBtn)
	content := container.NewPadded(container.NewVBox(
		messageLabel,
		statusLabel,
		progressBar,
		container.NewCenter(buttons),
	))
	w.SetContent(content)
	w.Resize(fyne.NewSize(460, 220))
	w.CenterOnScreen()
	w.ShowAndRun()
}
