package core

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func (a *App) GetGameVersion(gamePath string) (string, error) {
	return aumgr.GetVersion(gamePath)
}

func (a *App) IsDirectJoinEnabledForRunningProfile() bool {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.runningDirectJoin
}

func (a *App) SetRunningDirectJoin(enabled bool) {
	a.runningProfileMu.Lock()
	a.runningDirectJoin = enabled
	a.runningProfileMu.Unlock()
}

func (a *App) SetRunningProximityVoice(enabled bool) {
	a.runningProfileMu.Lock()
	a.runningProximity = enabled
	a.runningProfileMu.Unlock()
}

func (a *App) SetRunningPlayStartedAt(t time.Time) {
	a.runningProfileMu.Lock()
	a.runningStartedAt = t
	a.runningProfileMu.Unlock()
}

func (a *App) OnGameStartedInternal(profileID uuid.UUID, pid int) {
	a.runningProfileMu.Lock()
	wasRunning := a.runningProfileID == profileID && a.runningGamePID > 0
	a.runningProfileID = profileID
	a.runningGamePID = pid
	directJoin := a.runningDirectJoin
	proxVoice := a.runningProximity
	isRunning := a.runningProfileID == profileID && a.runningGamePID > 0
	a.runningProfileMu.Unlock()

	if wasRunning != isRunning && a.OnGameStarted != nil {
		a.OnGameStarted(profileID, pid)
	}

	if pid <= 0 || !a.IsLobbyInfoAvailable() {
		return
	}
	if directJoin || proxVoice {
		a.StartLobbyPolling(pid)
	}
	if a.Proximity != nil && (proxVoice || directJoin) {
		a.StartProximityIPCStream(pid)
	}
}

func (a *App) OnGameExitedInternal(profileID uuid.UUID) {
	a.StopLobbyPolling()
	a.StopProximityIPC()
	a.ipcDispatchMu.Lock()
	if a.Proximity != nil {
		a.Proximity.OnGameExited()
	}
	a.ipcDispatchMu.Unlock()
	a.runningProfileMu.Lock()
	wasRunning := a.runningProfileID == profileID && a.runningGamePID > 0
	a.runningProfileID = uuid.Nil()
	a.runningGamePID = 0
	a.runningDirectJoin = false
	a.runningProximity = false
	a.runningStartedAt = time.Time{}
	isRunning := a.runningProfileID == profileID && a.runningGamePID > 0
	a.runningProfileMu.Unlock()

	if wasRunning != isRunning && a.OnGameExited != nil {
		a.OnGameExited(profileID)
	}
}

func (a *App) IsCurrentRunningProcess(profileID uuid.UUID, pid int) bool {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.runningProfileID == profileID && a.runningGamePID == pid
}

func (a *App) WatchRestoredRunningProfile(profileID uuid.UUID, pid int, startedAt time.Time, pollInterval time.Duration, onExited func()) {
	if profileID == uuid.Nil() || pid <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for range ticker.C {
			if !a.IsCurrentRunningProcess(profileID, pid) {
				return
			}
			running, err := aumgr.IsProcessRunning(pid)
			if err != nil {
				slog.Debug("Failed to check restored game process state", "profile_id", profileID, "pid", pid, "error", err)
				continue
			}
			if running {
				continue
			}
			if !a.IsCurrentRunningProcess(profileID, pid) {
				return
			}
			if onExited != nil {
				onExited()
			}
			a.OnGameExitedInternal(profileID)
			a.ClearRunningProfile(profileID)
			return
		}
	}()
}

func (a *App) StartLobbyPolling(pid int) {
	a.StopLobbyPolling()
	a.runningProfileMu.Lock()
	a.lobbyPollGen++
	gen := a.lobbyPollGen
	a.runningProfileMu.Unlock()

	stop := a.StartLobbyInfoPolling(pid, 2*time.Second, func(info *IPCLobbyInfo) {
		a.ipcDispatchMu.Lock()
		a.runningProfileMu.Lock()
		if a.lobbyPollGen != gen {
			a.runningProfileMu.Unlock()
			a.ipcDispatchMu.Unlock()
			return
		}
		a.lobbyInfo = info
		onLobbyInfoUpdated := a.OnLobbyInfoUpdated
		a.runningProfileMu.Unlock()
		if a.Proximity != nil && info != nil {
			a.Proximity.OnLegacyLobbyInfo(
				info.IsConnected,
				info.LobbyCode,
				info.ServerIP,
				info.ServerPort,
				info.MatchMakerIp,
				info.MatchMakerPort,
				info.GameState,
				info.IsHost != nil && *info.IsHost,
			)
		}
		a.ipcDispatchMu.Unlock()
		if onLobbyInfoUpdated != nil {
			onLobbyInfoUpdated(info)
		}
	}, func(err error) {
		slog.Debug("Lobby polling failed", "error", err)
	})
	a.runningProfileMu.Lock()
	if a.lobbyPollGen != gen {
		a.runningProfileMu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	a.lobbyPollStop = stop
	a.runningProfileMu.Unlock()
}

func (a *App) StopLobbyPolling() {
	a.ipcDispatchMu.Lock()
	a.runningProfileMu.Lock()
	a.lobbyPollGen++
	stop := a.lobbyPollStop
	a.lobbyPollStop = nil
	a.lobbyInfo = nil
	onLobbyInfoUpdated := a.OnLobbyInfoUpdated
	a.runningProfileMu.Unlock()
	if a.Proximity != nil {
		a.Proximity.OnLegacyLobbyInfo(false, "", "", 0, "", 0, "", false)
	}
	a.ipcDispatchMu.Unlock()
	if stop != nil {
		stop()
	}
	if onLobbyInfoUpdated != nil {
		onLobbyInfoUpdated(nil)
	}
}

func (a *App) isCurrentProximityIPCGen(gen uint64) bool {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.proximityIPCGen == gen
}

func (a *App) StartProximityIPCStream(pid int) {
	a.StopProximityIPC()
	if a.Proximity == nil || pid <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.runningProfileMu.Lock()
	a.proximityIPCGen++
	gen := a.proximityIPCGen
	a.proximityIPCStop = cancel
	a.runningProfileMu.Unlock()

	a.StartProximityIPC(ctx, pid, func(snap *proximity.GameSnapshot) {
		a.ipcDispatchMu.Lock()
		if !a.isCurrentProximityIPCGen(gen) {
			a.ipcDispatchMu.Unlock()
			return
		}
		if a.Proximity != nil {
			a.Proximity.OnGameSnapshot(snap)
		}
		a.ipcDispatchMu.Unlock()
	}, func(connected bool) {
		a.ipcDispatchMu.Lock()
		if !a.isCurrentProximityIPCGen(gen) {
			a.ipcDispatchMu.Unlock()
			return
		}
		if a.Proximity != nil {
			a.Proximity.OnIPCConnectionChanged(connected)
		}
		a.ipcDispatchMu.Unlock()
	})
}

func (a *App) StopProximityIPC() {
	a.ipcDispatchMu.Lock()
	a.runningProfileMu.Lock()
	a.proximityIPCGen++
	cancel := a.proximityIPCStop
	a.proximityIPCStop = nil
	a.runningProfileMu.Unlock()
	a.ipcDispatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) CurrentRoomInfo(info *IPCLobbyInfo) (commonrest.RoomInfo, bool) {
	if info == nil {
		return commonrest.RoomInfo{}, false
	}
	if !info.IsConnected || (info.IsHost != nil && !*info.IsHost) {
		return commonrest.RoomInfo{}, false
	}
	if strings.TrimSpace(info.LobbyCode) == "" {
		return commonrest.RoomInfo{}, false
	}
	if info.ServerIP == "" || info.ServerPort <= 0 {
		return commonrest.RoomInfo{}, false
	}

	gameVersion := ""
	a.runningProfileMu.Lock()
	profileID := a.runningProfileID
	a.runningProfileMu.Unlock()
	if profileID != uuid.Nil() {
		profileDir := filepath.Join(a.ConfigDir, "profiles", profileID.String())
		if meta, err := modmgr.GetProfileMetadata(profileDir); err == nil && meta != nil {
			gameVersion = meta.GameVersion
		}
	}
	if gameVersion == "" {
		if gamePath, err := a.DetectGamePath(); err == nil && gamePath != "" {
			if v, err := aumgr.GetVersion(gamePath); err == nil {
				gameVersion = v
			}
		}
	}

	room := commonrest.RoomInfo{
		LobbyCode:       strings.TrimSpace(info.LobbyCode),
		ServerIP:        strings.TrimSpace(info.ServerIP),
		ServerPort:      uint16(info.ServerPort),
		MatchMakerIp:    strings.TrimSpace(info.MatchMakerIp),
		MatchMakerPort:  uint16(info.MatchMakerPort),
		GameVersion:     strings.TrimSpace(gameVersion),
		LauncherVersion: versioning.NormalizeLauncherVersion(a.Version),
	}
	return room, true
}

func (a *App) CurrentRunningProfileAndPID() (uuid.UUID, int) {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.runningProfileID, a.runningGamePID
}

func (a *App) CurrentRunningProfile() (profile.Profile, int, bool) {
	profileID, runningPID := a.CurrentRunningProfileAndPID()
	if profileID == uuid.Nil() {
		return profile.Profile{}, 0, false
	}
	prof, ok := a.ProfileManager.Get(profileID)
	if !ok {
		return profile.Profile{}, 0, false
	}
	return prof, runningPID, true
}

func (a *App) SetRunningProfile(profileID uuid.UUID) {
	if profileID == uuid.Nil() {
		return
	}
	a.runningProfileMu.Lock()
	a.runningProfileID = profileID
	a.runningProfileMu.Unlock()
}

func (a *App) ClearRunningProfile(profileID uuid.UUID) {
	a.runningProfileMu.Lock()
	if a.runningProfileID == profileID {
		a.runningProfileID = uuid.Nil()
	}
	a.runningProfileMu.Unlock()
}

func (a *App) SetLaunchingProfile(profileID uuid.UUID, launching bool) {
	a.runningProfileMu.Lock()
	a.launchingProfile = launching
	if launching {
		a.launchingProfileID = profileID
	} else if a.launchingProfileID == profileID {
		a.launchingProfileID = uuid.Nil()
	}
	a.runningProfileMu.Unlock()
}

func (a *App) CurrentBusyProfile() (uuid.UUID, bool) {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	if a.launchingProfile {
		return a.launchingProfileID, true
	}
	return a.runningProfileID, false
}

func (a *App) IsAnyProfileBusy() bool {
	runningProfileID, launching := a.CurrentBusyProfile()
	return launching || runningProfileID != uuid.Nil()
}

func (a *App) IsProfileBusy(profileID uuid.UUID) bool {
	if profileID == uuid.Nil() {
		return false
	}
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	if a.launchingProfile && a.launchingProfileID == profileID {
		return true
	}
	return a.runningProfileID == profileID
}

func (a *App) IsProfileRunning(profileID uuid.UUID) bool {
	if profileID == uuid.Nil() {
		return false
	}
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.runningProfileID == profileID && a.runningGamePID > 0
}

func (a *App) HasDirectJoinFeature(versions []modmgr.ModVersion) bool {
	for _, v := range versions {
		if v.HasFeature(modmgr.FeatureDirectJoin) {
			return true
		}
	}
	return false
}

func (a *App) HasProximityVoiceFeature(versions []modmgr.ModVersion) bool {
	for _, v := range versions {
		if v.HasFeature(modmgr.FeatureProximityVoice) {
			return true
		}
	}
	return false
}

func (a *App) ProfileHasDirectJoin(prof profile.Profile, versions []modmgr.ModVersion) bool {
	return prof.IsLobbyUtilsEnabled() || a.HasDirectJoinFeature(versions)
}

func (a *App) ProfileHasProximityVoice(prof profile.Profile, versions []modmgr.ModVersion) bool {
	return prof.IsLobbyUtilsEnabled() || a.HasProximityVoiceFeature(versions)
}
