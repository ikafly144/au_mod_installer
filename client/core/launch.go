package core

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/bundled/lobbyutils"
	"github.com/ikafly144/au_mod_installer/v2/client/bundled/profileisolation"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
	"github.com/ikafly144/au_mod_installer/v2/pkg/progress"
)

var (
	// ErrBundledLobbyUtilsMissing indicates the bundled LobbyUtils.dll asset is unavailable.
	ErrBundledLobbyUtilsMissing = errors.New("bundled LobbyUtils.dll not found")
	// ErrBundledProfileIsolationMissing indicates the bundled ProfileIsolationPatcher.dll asset is unavailable.
	ErrBundledProfileIsolationMissing = errors.New("bundled ProfileIsolationPatcher.dll not found")
)

// GameVersionMismatchError reports a mismatch between the room's and installed Among Us versions.
type GameVersionMismatchError struct {
	RoomVersion string
	GameVersion string
}

func (e *GameVersionMismatchError) Error() string {
	return fmt.Sprintf("game version mismatch: room=%s installed=%s", e.RoomVersion, e.GameVersion)
}

// LauncherVersionMismatchError reports a mismatch between the room's and local launcher versions.
type LauncherVersionMismatchError struct {
	RoomVersion     string
	LauncherVersion string
}

func (e *LauncherVersionMismatchError) Error() string {
	return fmt.Sprintf("launcher version mismatch: room=%s local=%s", e.RoomVersion, e.LauncherVersion)
}

// IsKnownLauncherName reports whether name matches a recognized game launcher.
func (a *App) IsKnownLauncherName(name string) bool {
	return aumgr.LauncherFromString(name) != aumgr.LauncherUnknown
}

// NeedsEpicLogin reports whether launching gamePath requires authenticating with Epic Games.
func (a *App) NeedsEpicLogin(gamePath string) bool {
	if a.DetectLauncherType(gamePath) != aumgr.LauncherEpicGames {
		return false
	}
	return a.Epic == nil || !a.Epic.HasValidSession()
}

// ValidateJoinLaunch checks installed game and launcher versions against joinInfo.
func (a *App) ValidateJoinLaunch(gamePath string, joinInfo *LaunchJoinInfo) error {
	if joinInfo == nil {
		return nil
	}
	if joinInfo.GameVersion != "" {
		gameVersion, err := aumgr.GetVersion(gamePath)
		if err == nil && gameVersion != "" && joinInfo.GameVersion != gameVersion {
			return &GameVersionMismatchError{
				RoomVersion: joinInfo.GameVersion,
				GameVersion: gameVersion,
			}
		}
	}
	if matched, normRoom, normLocal := versioning.CheckLauncherVersionMatch(joinInfo.LauncherVersion, a.Version); !matched {
		return &LauncherVersionMismatchError{
			RoomVersion:     normRoom,
			LauncherVersion: normLocal,
		}
	}
	return nil
}

// UpdateProfileLaunchMetrics records play duration and last launch timestamp for profileID.
func (a *App) UpdateProfileLaunchMetrics(profileID uuid.UUID, startedAt, finishedAt time.Time) error {
	prof, found := a.ProfileManager.Get(profileID)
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
	if err := a.ProfileManager.Add(prof); err != nil {
		return fmt.Errorf("failed to save profile launch metrics: %w", err)
	}
	if a.OnProfileMetricsUpdated != nil {
		a.OnProfileMetricsUpdated(profileID)
	}
	return nil
}

type LaunchJoinInfo struct {
	LobbyCode       string
	ServerIP        string
	ServerPort      uint16
	MatchMakerIp    string
	MatchMakerPort  uint16
	GameVersion     string
	LauncherVersion string
	VoiceEnabled    bool
}

// ResolveProfileDependencies resolves all required dependencies for the given profile.
func (a *App) ResolveProfileDependencies(profileID uuid.UUID) ([]modmgr.ModVersion, error) {
	prof, found := a.ProfileManager.Get(profileID)
	if !found {
		return nil, fmt.Errorf("profile not found: %s", profileID)
	}
	return a.ResolveDependenciesForProfile(prof)
}

// ResolveDependenciesForProfile resolves dependencies for prof, excluding legacy
// server-distributed lobby-utils and adding bepinex when bundled LobbyUtils is enabled.
func (a *App) ResolveDependenciesForProfile(prof profile.Profile) ([]modmgr.ModVersion, error) {
	rawVersions := prof.Versions()
	filtered := make([]modmgr.ModVersion, 0, len(rawVersions))
	for _, v := range rawVersions {
		if v.ModID == modmgr.ModIDLobbyUtils {
			continue
		}
		filtered = append(filtered, v)
	}

	var extraRequired []model.ModVersionDependency
	if prof.IsLobbyUtilsEnabled() {
		extraRequired = append(extraRequired, model.ModVersionDependency{
			ModID:          modmgr.ModIDBepInEx,
			VersionID:      "any",
			DependencyType: modmgr.ModDependencyTypeRequired,
		})
	}

	resolvedMap, err := modmgr.ResolveDependenciesWithExtraRequired(filtered, extraRequired, a.Rest)
	if err != nil {
		return nil, err
	}

	result := make(map[string]modmgr.ModVersion, len(resolvedMap))
	for _, v := range resolvedMap {
		if v.ModID == modmgr.ModIDLobbyUtils {
			continue
		}
		result[v.ModID+"@"+v.VersionID] = v
	}
	return slices.Collect(maps.Values(result)), nil
}

// HasBepInExDependency reports whether resolvedVersions includes BepInEx directly or embedded.
func HasBepInExDependency(resolvedVersions []modmgr.ModVersion) bool {
	for _, v := range resolvedVersions {
		if v.ModID == modmgr.ModIDBepInEx {
			return true
		}
		for _, dep := range v.Dependencies {
			if dep.ModID != modmgr.ModIDBepInEx {
				continue
			}
			if depType, err := modmgr.NormalizeDependencyType(dep.DependencyType); err == nil && depType == modmgr.ModDependencyTypeEmbedded {
				return true
			}
		}
	}
	return false
}

// ResolveBundledLobbyUtils locates the bundled (or env-overridden) LobbyUtils.dll asset.
func (a *App) ResolveBundledLobbyUtils() (*lobbyutils.Asset, error) {
	return lobbyutils.Resolve()
}

// ResolveBundledProfileIsolation locates the bundled (or env-overridden) ProfileIsolationPatcher.dll asset.
func (a *App) ResolveBundledProfileIsolation() (*profileisolation.Asset, error) {
	return profileisolation.Resolve()
}

func (a *App) bundledFilesForProfile(prof profile.Profile, resolvedVersions []modmgr.ModVersion) ([]modmgr.BundledFile, error) {
	var files []modmgr.BundledFile
	if prof.IsLobbyUtilsEnabled() {
		asset, err := a.ResolveBundledLobbyUtils()
		if err != nil {
			if errors.Is(err, lobbyutils.ErrNotAvailable) {
				return nil, fmt.Errorf("%w: %w", ErrBundledLobbyUtilsMissing, err)
			}
			return nil, err
		}
		files = append(files, modmgr.BundledFile{
			RelPath: lobbyutils.PluginRelPath,
			Data:    asset.Data,
			SHA256:  asset.SHA256,
		})
	} else {
		files = append(files, modmgr.BundledFile{
			RelPath:  lobbyutils.PluginRelPath,
			Disabled: true,
		})
	}
	if HasBepInExDependency(resolvedVersions) {
		asset, err := a.ResolveBundledProfileIsolation()
		if err != nil {
			if errors.Is(err, profileisolation.ErrNotAvailable) {
				return nil, fmt.Errorf("%w: %w", ErrBundledProfileIsolationMissing, err)
			}
			return nil, err
		}
		files = append(files, modmgr.BundledFile{
			RelPath: profileisolation.PatcherRelPath,
			Data:    asset.Data,
			SHA256:  asset.SHA256,
		})
	} else {
		files = append(files, modmgr.BundledFile{
			RelPath:  profileisolation.PatcherRelPath,
			Disabled: true,
		})
	}
	return files, nil
}

func (a *App) ResolveDependencies(initialMods []modmgr.ModVersion) ([]modmgr.ModVersion, error) {
	resolvedMap, err := modmgr.ResolveDependencies(initialMods, a.Rest)
	if err != nil {
		return nil, err
	}

	result := make(map[string]modmgr.ModVersion, len(resolvedMap))
	for _, v := range resolvedMap {
		result[v.ModID+"@"+v.VersionID] = v
	}
	return slices.Collect(maps.Values(result)), nil
}

// PrepareLaunch prepares the game for launch by preparing the profile directory.
func (a *App) PrepareLaunch(gamePath string, profileID uuid.UUID) (string, func() error, error) {
	if _, err := os.Stat(filepath.Join(gamePath, "Among Us.exe")); os.IsNotExist(err) {
		return "", nil, fmt.Errorf("among Us executable not found: %w", err)
	}

	if profileID == uuid.Nil() {
		return "", func() error { return nil }, nil
	}

	prof, found := a.ProfileManager.Get(profileID)
	if !found {
		return "", nil, fmt.Errorf("profile not found: %s", profileID)
	}

	resolvedVersions, err := a.ResolveDependenciesForProfile(prof)
	if err != nil {
		return "", nil, fmt.Errorf("failed to resolve dependencies: %w", err)
	}
	bundledFiles, err := a.bundledFilesForProfile(prof, resolvedVersions)
	if err != nil {
		if errors.Is(err, profileisolation.ErrNotAvailable) {
			return "", nil, fmt.Errorf("failed to resolve bundled ProfileIsolationPatcher: %w", err)
		}
		return "", nil, fmt.Errorf("failed to resolve bundled LobbyUtils: %w", err)
	}

	cacheDir := filepath.Join(a.ConfigDir, "mods")
	profileDir := filepath.Join(a.ConfigDir, "profiles", profileID.String())
	binaryType, err := aumgr.GetBinaryType(gamePath)
	if err != nil {
		return "", nil, err
	}

	gameVersion, err := aumgr.GetVersion(gamePath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to get game version: %w", err)
	}

	needSync := false

	// Check profile compatibility
	if meta, err := modmgr.GetProfileMetadata(profileDir); err == nil && meta != nil {
		if meta.GameVersion != "" && meta.GameVersion != gameVersion {
			needSync = true
		}
		if meta.BinaryType != "" && meta.BinaryType != binaryType {
			needSync = true
		}
	} else if err != nil {
		// If metadata is not found, we can assume it's an old profile and try to prepare it anyway
		return "", nil, fmt.Errorf("profile metadata not found. the profile might be created with an older version of the installer. please sync profile to update it to the latest format: %w", err)
	}

	if needSync {
		if err := a.SyncProfile(profileID, binaryType, gameVersion, nil); err != nil {
			return "", nil, fmt.Errorf("failed to sync profile: %w", err)
		}
	}

	if err := modmgr.PrepareProfileDirectory(profileDir, gamePath, cacheDir, resolvedVersions, binaryType, gameVersion, false, nil, bundledFiles); err != nil {
		return "", nil, err
	}

	cleanup := func() error {
		return cleanupMicrosoftLoaderFiles(gamePath)
	}
	if _, err := os.Stat(filepath.Join(profileDir, "winhttp.dll")); os.IsNotExist(err) {
		if err := cleanupMicrosoftLoaderFiles(gamePath); err != nil {
			return "", nil, err
		}
		return "", cleanup, nil
	}

	return profileDir, cleanup, nil
}

func cleanupMicrosoftLoaderFiles(gamePath string) error {
	if aumgr.DetectLauncherType(gamePath) != aumgr.LauncherMicrosoft {
		return nil
	}
	winHttpPath := filepath.Join(gamePath, "winhttp.dll")
	if err := os.Remove(winHttpPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove winhttp.dll: %w", err)
	}
	configPath := filepath.Join(gamePath, "doorstop_config.ini")
	if err := os.Remove(configPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove doorstop_config.ini: %w", err)
	}
	return nil
}

// SyncProfile forces a re-sync of the profile directory by clearing it and re-installing mods.
func (a *App) SyncProfile(profileID uuid.UUID, binaryType aumgr.BinaryType, gameVersion string, progressListener progress.Progress) error {
	prof, found := a.ProfileManager.Get(profileID)
	if !found {
		return fmt.Errorf("profile not found: %s", profileID)
	}

	resolvedVersions, err := a.ResolveDependenciesForProfile(prof)
	if err != nil {
		return fmt.Errorf("failed to resolve dependencies: %w", err)
	}
	bundledFiles, err := a.bundledFilesForProfile(prof, resolvedVersions)
	if err != nil {
		if errors.Is(err, profileisolation.ErrNotAvailable) {
			return fmt.Errorf("failed to resolve bundled ProfileIsolationPatcher: %w", err)
		}
		return fmt.Errorf("failed to resolve bundled LobbyUtils: %w", err)
	}

	cacheDir := filepath.Join(a.ConfigDir, "mods")
	profileDir := filepath.Join(a.ConfigDir, "profiles", profileID.String())

	return modmgr.PrepareProfileDirectory(profileDir, "", cacheDir, resolvedVersions, binaryType, gameVersion, true, progressListener, bundledFiles)
}

// ExecuteLaunch launches the game and blocks until it exits.
func (a *App) ExecuteLaunch(gamePath string, dllDir string, joinInfo *LaunchJoinInfo, onStarted func(pid int) error) error {
	launcherType := aumgr.DetectLauncherType(gamePath)
	var exchangeCode string
	if launcherType == aumgr.LauncherEpicGames {
		session, err := a.EpicSessionManager.GetValidSession(a.EpicApi)
		if err == nil {
			ec, err := a.EpicApi.GetExchangeCode(session.AccessToken)
			if err == nil {
				exchangeCode = ec
			}
		}
	}
	var directJoinInfo aumgr.DirectJoinInfo
	if joinInfo != nil && launcherType != aumgr.LauncherMicrosoft {
		directJoinInfo = aumgr.DirectJoinInfo{
			LobbyCode:      joinInfo.LobbyCode,
			ServerIP:       joinInfo.ServerIP,
			ServerPort:     joinInfo.ServerPort,
			MatchMakerIp:   joinInfo.MatchMakerIp,
			MatchMakerPort: joinInfo.MatchMakerPort,
		}
	} else if joinInfo != nil && launcherType == aumgr.LauncherMicrosoft {
		onStartedOld := onStarted
		onStarted = func(pid int) error {
			if errCh := a.SendLobbyJoinByPID(pid, *joinInfo); errCh != nil {
				go func() {
					if err := <-errCh; err != nil {
						slog.Error("Failed to send lobby join info to game process", "error", err)
					}
				}()
			}
			if err := onStartedOld(pid); err != nil {
				return err
			}
			return nil
		}
	}
	return aumgr.LaunchAmongUs(launcherType, gamePath, dllDir, exchangeCode, directJoinInfo, onStarted)
}
