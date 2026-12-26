package rest

import (
	"context"
	"errors"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

var (
	ErrAPIVersionDeprecated       = errors.New("api version deprecated")
	ErrRoomVoiceUnavailable       = errors.New("room voice api unavailable")
	ErrRoomVoiceInsecureTransport = errors.New("room voice requires https for non-loopback servers")
	ErrAuthInsecureTransport      = errors.New("account auth requires https for non-loopback servers")
	ErrRoomVoiceUnauthorized      = errors.New("room voice session unauthorized")
	ErrRoomVoiceForbidden         = errors.New("caller is not authorized room host")
	ErrRoomVoiceConflict          = errors.New("room voice client_id already registered")
	ErrRoomVoiceRateLimited       = errors.New("room voice rate limited")
	ErrRoomVoiceFeatureNotEnabled = errors.New("feature not enabled")
	ErrRoomVoiceVCCapacityReached = errors.New("active vc room capacity reached")
	ErrDiscordNotConfigured       = errors.New("discord integration not configured")
	ErrDiscordUserNonProvisional  = errors.New("discord user is already merged into a non-provisional account")
	ErrDiscordAlreadyLinked       = errors.New("discord account already linked to another account")
)

type Client interface {
	ServerBaseURL() string
	EnsureAccount(ctx context.Context) (string, error)
	AccountID() string
	GetAuthMe(ctx context.Context) (*rest.AuthMeResponse, error)
	IssueDiscordProvisionalToken(ctx context.Context) (*rest.AuthDiscordProvisionalTokenResponse, error)
	ExchangeDiscordCode(ctx context.Context, req rest.AuthDiscordTokenRequest) (*rest.AuthDiscordTokenResponse, error)
	RefreshDiscordToken(ctx context.Context, refreshToken string) (*rest.AuthDiscordTokenResponse, error)
	RevokeDiscordToken(ctx context.Context, token string) error
	GetFlags(ctx context.Context, etag string) (*rest.FlagsResponse, string, bool, error)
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
	JoinRoomVoiceSession(req rest.RoomVoiceSessionRequest) (*rest.RoomVoiceSessionResponse, error)
	UpdateRoomVoiceSession(token string, req rest.RoomVoiceSessionRequest) (*rest.RoomVoiceSessionResponse, error)
	LeaveRoomVoiceSession(roomKey, token string) error
	SetRoomVoiceState(token string, req rest.SetRoomVoiceStateRequest) (*rest.RoomVoiceSessionResponse, error)
	SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(rest.RoomVoiceEvent)) error
}
