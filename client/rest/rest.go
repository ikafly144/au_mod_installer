package rest

import (
	"errors"

	"github.com/ikafly144/au_mod_installer/common/rest"
	"github.com/ikafly144/au_mod_installer/pkg/modmgr"
)

var ErrRoomVoiceUnavailable = errors.New("room voice api unavailable")

type Client interface {
	ServerBaseURL() string
	GetHealthStatus() (*rest.HealthStatus, error)
	GetVersionInfo() (*rest.VersionInfo, error)
	GetModIDs(limit int, after string, before string) ([]string, error)
	GetMod(modID string) (*modmgr.Mod, error)
	GetModVersionIDs(modID string, limit int, after string) ([]string, error)
	GetModVersion(modID string, versionID string) (*modmgr.ModVersion, error)
	GetLatestModVersion(modID string) (*modmgr.ModVersion, error)
	GetModThumbnail(modID string) ([]byte, error)
	CheckForUpdates(installedVersions map[string]string) (map[string]*modmgr.ModVersion, error)
	ShareGame(aupack []byte, room rest.RoomInfo) (*rest.ShareGameResponse, error)
	UpdateSharedGameExpiration(sessionID, hostKey string) (*rest.ShareGameResponse, error)
	DeleteSharedGame(sessionID, hostKey string) error
	GetJoinGameDownload(sessionID string) (*rest.JoinGameDownloadResponse, error)
	GetRoomVoiceState(roomKey string) (*rest.RoomVoiceStateResponse, error)
	SetRoomVoiceState(req rest.SetRoomVoiceStateRequest) (*rest.RoomVoiceStateResponse, error)
}
