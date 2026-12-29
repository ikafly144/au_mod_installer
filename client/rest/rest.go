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
	ErrRoomNotFound               = errors.New("room not found")
	ErrRoomClosed                 = errors.New("room closed")
	ErrJoinLinkNotFound           = errors.New("join link not found")
	ErrJoinLinkExpired            = errors.New("join link expired")
	ErrDiscordNotConfigured       = errors.New("discord integration not configured")
	ErrDiscordUserNonProvisional  = errors.New("discord user is already merged into a non-provisional account")
	ErrDiscordAlreadyLinked       = errors.New("discord account already linked to another account")
	ErrBlocked                    = errors.New("user is blocked")
	ErrAlreadyFriends             = errors.New("users are already friends")
	ErrFriendRequestExists        = errors.New("friend request already exists")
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
	CreateOrJoinRoom(ctx context.Context, req rest.RoomCreateRequest) (*rest.RoomSnapshotResponse, error)
	GetRoom(ctx context.Context, roomID string) (*rest.RoomSnapshotResponse, error)
	CloseRoom(ctx context.Context, roomID string) error
	JoinRoom(ctx context.Context, roomID string, req rest.RoomJoinRequest) (*rest.RoomSnapshotResponse, error)
	HeartbeatRoom(ctx context.Context, roomID string, req rest.RoomHeartbeatRequest) (*rest.RoomSnapshotResponse, error)
	LeaveRoom(ctx context.Context, roomID string) error
	TransferRoomHost(ctx context.Context, roomID string, targetAccountID string) (*rest.RoomSnapshotResponse, error)
	KickRoomMember(ctx context.Context, roomID string, targetAccountID string) (*rest.RoomSnapshotResponse, error)
	UpdateRoomVoice(ctx context.Context, roomID string, req rest.RoomVoiceUpdateRequest) (*rest.RoomSnapshotResponse, error)
	PutRoomShare(ctx context.Context, roomID string, aupack []byte, visibility string, friendsOpen bool, room *rest.RoomInfo) (*rest.RoomShareResponse, error)
	DeleteRoomShare(ctx context.Context, roomID string) error
	CreateRoomJoinLink(ctx context.Context, roomID string) (*rest.RoomJoinLinkResponse, error)
	RevokeRoomJoinLink(ctx context.Context, roomID string) error
	GetRoomJoinDownload(ctx context.Context, joinToken string) (*rest.RoomJoinDownloadResponse, error)
	SubscribeRoomEvents(ctx context.Context, roomID string, onSnapshot func(rest.RoomSnapshotResponse), onEvent func(rest.RoomEvent)) error
	GetMyProfile(ctx context.Context) (*rest.UserProfileView, error)
	UpdateMyProfile(ctx context.Context, req rest.UpdateProfileRequest) (*rest.UserProfileView, error)
	RotateFriendCode(ctx context.Context) (*rest.RotateFriendCodeResponse, error)
	UpdateMyPresence(ctx context.Context, req rest.UpdatePresenceRequest) (*rest.PresenceState, error)
	ListRecentPlayers(ctx context.Context) (*rest.RecentPlayersResponse, error)
	ListFriends(ctx context.Context) (*rest.FriendsListResponse, error)
	RemoveFriend(ctx context.Context, accountID string) error
	ListFriendRequests(ctx context.Context) (*rest.FriendRequestsListResponse, error)
	SendFriendRequest(ctx context.Context, req rest.CreateFriendRequest) (*rest.FriendRequestView, error)
	AcceptFriendRequest(ctx context.Context, requestID string) (*rest.FriendView, error)
	DeclineFriendRequest(ctx context.Context, requestID string) error
	CancelFriendRequest(ctx context.Context, requestID string) error
	ListBlocks(ctx context.Context) (*rest.BlocksListResponse, error)
	AddBlock(ctx context.Context, accountID string) error
	RemoveBlock(ctx context.Context, accountID string) error
	SendRoomInvite(ctx context.Context, roomID string, targetAccountID string) error
	SendRoomJoinRequest(ctx context.Context, roomID string) (*rest.RoomJoinRequestResponse, error)
	ReplyRoomJoinRequest(ctx context.Context, roomID string, requesterAccountID string, approve bool) error
	SubscribeUserEvents(ctx context.Context, onEvent func(rest.UserEvent)) error
}
