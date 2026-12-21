package uicommon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/mod/semver"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
)

func FindBranchVersion(info *restcommon.VersionInfo, branch string) string {
	return versioning.FindBranchVersion(info, branch)
}

// CheckAvailableUpdate queries the server to check if an update is available for the current branch and version.
// It returns the target branch release tag (empty if up to date), whether the update is mandatory, and any error.
func (s *State) CheckAvailableUpdate() (tag string, isMandatory bool, err error) {
	if s.Rest == nil {
		return "", false, errors.New("cannot check for updates in offline mode")
	}

	branchName := "stable"
	if app := fyne.CurrentApp(); app != nil && app.Preferences() != nil {
		branchName = app.Preferences().StringWithFallback("core.update_branch", "stable")
	}
	branch := versioning.BranchFromString(branchName)

	info, err := s.Rest.GetVersionInfo()
	if err != nil {
		return "", false, err
	}

	branchTag := FindBranchVersion(info, branch.String())
	stableTag := FindBranchVersion(info, versioning.BranchStable.String())
	if branchTag != "" && semver.Compare(branchTag, s.Version) > 0 {
		tag = branchTag
		isMandatory = s.Version != "(devel)" && semver.Prerelease(tag) == "" && semver.Build(tag) == "" && stableTag != "" && semver.Compare(stableTag, s.Version) > 0
	}
	return tag, isMandatory, nil
}

func (s *State) CheckForUpdates(ctx context.Context, interactive bool) {
	if s.Rest == nil {
		if interactive {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("update.error.offline", "Cannot check for updates in offline mode.")))
		}
		return
	}

	tag, isMandatory, err := s.CheckAvailableUpdate()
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

func (s *State) ResolveLatestUpdateTag(tag string) string {
	latestTag, _, err := s.CheckAvailableUpdate()
	if err != nil {
		slog.Warn("Failed to fetch latest version info before update download; using previous tag", "error", err, "tag", tag)
		return tag
	}
	if latestTag != "" && (tag == "" || semver.Compare(latestTag, tag) > 0) {
		slog.Info("Newer version available at download time, upgrading target tag", "original", tag, "latest", latestTag)
		return latestTag
	}
	return tag
}

func (s *State) PerformUpdate(tag string) {
	if s.Window == nil {
		return
	}

	statusLabel := widget.NewLabel(lang.LocalizeKey("update.downloading", "Downloading and applying update..."))
	progressBar := widget.NewProgressBar()
	progressBar.SetValue(0)
	content := container.NewVBox(
		statusLabel,
		progressBar,
	)

	progressDialog := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("update.title", "Update"),
		content,
		s.Window,
	)
	progressDialog.Resize(fyne.NewSize(380, 100))
	progressDialog.Show()

	go func() {
		targetTag := s.ResolveLatestUpdateTag(tag)
		installerLaunched, err := versioning.UpdateWithProgress(context.Background(), targetTag, func(downloaded, total int64) {
			if total > 0 {
				ratio := float64(downloaded) / float64(total)
				if ratio > 1.0 {
					ratio = 1.0
				}
				fyne.Do(func() {
					progressBar.SetValue(ratio)
					statusLabel.SetText(fmt.Sprintf("%s (%s / %s)",
						lang.LocalizeKey("update.downloading", "Downloading and applying update..."),
						formatBytes(downloaded),
						formatBytes(total),
					))
				})
			}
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
			execCmd := exec.Command(os.Args[0], os.Args[1:]...)
			execCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if err := execCmd.Start(); err != nil {
				slog.Error("Failed to restart application", "error", err)
			}
			if app := fyne.CurrentApp(); app != nil {
				app.Quit()
			}
		})
	}()
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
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

func (s *State) StartPeriodicUpdateChecker(ctx context.Context) {
	go func() {
		// Initial check after 3 seconds (skip if updater already performed initial check)
		if !s.IsInitial {
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
				s.CheckForUpdates(ctx, false)
			}
		}

		// Periodic check every 1 hour
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.Core != nil && s.Core.IsAnyProfileBusy() {
					continue
				}
				s.CheckForUpdates(ctx, false)
			}
		}
	}()
}

const latestReleasePageURL = "https://github.com/ikafly144/au_mod_installer/v2/releases/latest"

var errNoNewerVersionAvailable = errors.New("no newer version available")

func resolveUpdateTagForDeprecatedClient(restClient rest.Client, a fyne.App, currentVersion string) (string, error) {
	if restClient == nil {
		return "", errors.New("server client is unavailable")
	}
	branchName := "stable"
	if a != nil && a.Preferences() != nil {
		branchName = a.Preferences().StringWithFallback("core.update_branch", "stable")
	}
	branch := versioning.BranchFromString(branchName)
	info, err := restClient.GetVersionInfo()
	if err != nil {
		return "", err
	}
	compareCurrent := currentVersion != "" && currentVersion != "(devel)" && semver.IsValid(currentVersion)
	isAcceptable := func(tag string) bool {
		if tag == "" || !semver.IsValid(tag) {
			return false
		}
		if !compareCurrent {
			return true
		}
		return semver.Compare(tag, currentVersion) > 0
	}
	branchTag := FindBranchVersion(info, branch.String())
	if isAcceptable(branchTag) {
		return branchTag, nil
	}
	stableTag := FindBranchVersion(info, versioning.BranchStable.String())
	if isAcceptable(stableTag) {
		return stableTag, nil
	}
	if compareCurrent && (semver.IsValid(branchTag) || semver.IsValid(stableTag)) {
		return "", errNoNewerVersionAvailable
	}
	return "", errors.New("no release tag available for update")
}

// RunDeprecatedVersionUpdateWindow displays a standalone update-only window when the server
// rejects the client's API schema version as deprecated (HTTP 410, code=api_version_deprecated).
func RunDeprecatedVersionUpdateWindow(a fyne.App, restClient rest.Client, currentVersion string) {
	slog.Info("Showing deprecated API version update window", "current_version", currentVersion)
	w := a.NewWindow(lang.LocalizeKey("update.required_title", "Update Required"))
	w.SetCloseIntercept(func() {
		a.Quit()
	})

	openReleasePage := func() {
		parsed, err := url.Parse(latestReleasePageURL)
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
			tag, err := resolveUpdateTagForDeprecatedClient(restClient, a, currentVersion)
			if err != nil {
				if errors.Is(err, errNoNewerVersionAvailable) {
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

			installerLaunched, updateErr := versioning.UpdateWithProgress(context.Background(), tag, func(downloaded, total int64) {
				if total <= 0 {
					return
				}
				ratio := float64(downloaded) / float64(total)
				if ratio > 1.0 {
					ratio = 1.0
				}
				fyne.Do(func() {
					progressBar.SetValue(ratio)
					statusLabel.SetText(fmt.Sprintf("%s (%s / %s)",
						lang.LocalizeKey("update.downloading", "Downloading and applying update..."),
						formatBytes(downloaded),
						formatBytes(total),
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
				execCmd := exec.Command(os.Args[0], os.Args[1:]...)
				execCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
				if err := execCmd.Start(); err != nil {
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
