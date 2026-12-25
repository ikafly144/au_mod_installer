package uicommon

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"fyne.io/fyne/v2/lang"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/bundled/lobbyutils"
	"github.com/ikafly144/au_mod_installer/v2/client/bundled/profileisolation"
	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/platform/notify"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

func (s *State) Launch(path string, directJoinEnabled bool, proximityVoiceEnabled bool, onFinished func()) {
	s.launchLock.Lock()
	defer s.launchLock.Unlock()

	if s.Core.DetectLauncherType(path) == aumgr.LauncherEpicGames {
		if _, err := s.Core.EpicSessionManager.GetValidSession(s.Core.EpicApi); err != nil {
			s.ShowEpicLoginWindow(func() {
				go s.Launch(path, directJoinEnabled, proximityVoiceEnabled, onFinished)
			}, func() {
				if onFinished != nil {
					onFinished()
				}
			})
			return
		}
	}
	defer func() {
		if onFinished != nil {
			onFinished()
		}
	}()
	s.Core.SetRunningDirectJoin(directJoinEnabled)
	s.Core.SetRunningProximityVoice(proximityVoiceEnabled)

	activeProfileIDStr, _ := s.ActiveProfile.Get()
	activeProfileID, err := uuid.Parse(activeProfileIDStr)
	if err != nil {
		slog.Warn("Failed to parse active profile ID", "error", err)
		activeProfileID = uuid.Nil()
	}
	if activeProfileID == uuid.Nil() {
		s.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_profile", "Please select a profile to launch.")))
		return
	}
	profileLock, err := s.Core.AcquireProfileLaunchLock(activeProfileID)
	if err != nil {
		if errors.Is(err, core.ErrProfileLaunchBusy) {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("error.game_already_running", "Already running.")))
			return
		}
		s.ShowErrorDialog(err)
		return
	}
	defer func() {
		if err := profileLock.Release(); err != nil {
			slog.Warn("Failed to release profile launch lock", "error", err)
		}
	}()

	profileDir, cleanup, err := s.Core.PrepareLaunch(path, activeProfileID)
	if err != nil {
		slog.Error("Failed to prepare launch", "error", err)
		if errors.Is(err, lobbyutils.ErrNotAvailable) {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found.")))
			return
		}
		if errors.Is(err, profileisolation.ErrNotAvailable) {
			s.ShowErrorDialog(errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found.")))
			return
		}
		s.SetError(err)
		return
	}

	defer func() {
		// Cleanup if needed (currently no-op for profile directory preservation)
		if err := cleanup(); err != nil {
			slog.Error("Failed to cleanup", "error", err)
			s.SetError(err)
		}
	}()

	startedAt := time.Now()
	joinInfo := s.TakePendingJoinInfo()
	isJoinLaunch := joinInfo != nil
	if joinInfo != nil && joinInfo.GameVersion != "" {
		gameVersion, err := aumgr.GetVersion(path)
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
			_ = s.CanLaunch.Set(true)
			_ = s.CanInstall.Set(true)
			return
		}
	}
	if joinInfo != nil {
		if matched, normRoom, normLocal := versioning.CheckLauncherVersionMatch(joinInfo.LauncherVersion, s.Version); !matched {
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
			_ = s.CanLaunch.Set(true)
			_ = s.CanInstall.Set(true)
			return
		}
	}
	var launchSucceeded bool
	if err := s.Core.ExecuteLaunch(path, profileDir, joinInfo, func(pid int) error {
		if err := profileLock.SetGamePID(pid, startedAt, directJoinEnabled, proximityVoiceEnabled); err != nil {
			return err
		}
		s.Core.SetRunningPlayStartedAt(startedAt)
		s.Core.OnGameStartedInternal(activeProfileID, pid)
		launchSucceeded = true
		if isJoinLaunch {
			notify.Notify(
				lang.LocalizeKey("notification.game_launch_success.title", "Game Launched"),
				lang.LocalizeKey("notification.game_launch_success.message", "Among Us has launched."),
			)
		}
		return nil
	}); err != nil {
		s.ShowErrorDialog(errors.New(lang.LocalizeKey("launch.error.launch_failed", "Failed to launch Among Us: ") + err.Error()))
		slog.Warn("Failed to launch Among Us", "error", err)
		if isJoinLaunch {
			notify.Alert(
				lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
				lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch Among Us: {{.Error}}", map[string]any{"Error": err.Error()}),
			)
		}
	}

	if launchSucceeded {
		finishedAt := time.Now()
		if activeProfileID != uuid.Nil() {
			if err := s.UpdateProfileLaunchMetrics(activeProfileID, startedAt, finishedAt); err != nil {
				s.SetError(err)
			}
		}
	}

	s.Core.OnGameExitedInternal(activeProfileID)
	_ = s.CanLaunch.Set(true)
	_ = s.CanInstall.Set(true)

	if s.IsWindowVisible() && s.OnActivateReceived != nil {
		s.OnActivateReceived()
	}
}

func (s *State) UpdateProfileLaunchMetrics(profileID uuid.UUID, startedAt, finishedAt time.Time) error {
	prof, found := s.ProfileManager.Get(profileID)
	if !found {
		return nil
	}
	if startedAt.IsZero() {
		startedAt = finishedAt
	}

	if finishedAt.After(startedAt) {
		prof.AddPlayDuration(finishedAt.Sub(startedAt))
	}
	prof.LastLaunchedAt = finishedAt
	prof.UpdatedAt = finishedAt
	if err := s.ProfileManager.Add(prof); err != nil {
		return fmt.Errorf("failed to save profile launch metrics: %w", err)
	}
	if s.OnProfileMetricsUpdated != nil {
		s.OnProfileMetricsUpdated(profileID)
	}
	return nil
}
