package friends

import (
	"context"
	"time"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

// Source identifies where a friend or request entry originates.
type Source string

const (
	SourceModOfUs Source = "mod_of_us"
	SourceDiscord Source = "discord"
	SourceBoth    Source = "both"
)

// ActionRoute identifies which backend handles invites/join requests/removal for a friend.
type ActionRoute string

const (
	RouteNative  ActionRoute = "native"
	RouteDiscord ActionRoute = "discord"
)

// DiscordFriendInput is a pure-Go mirror of discord.RelationshipEntry so client/core/friends
// stays free of discord_social_sdk imports.
type DiscordFriendInput struct {
	UserID          uint64
	DisplayName     string
	Username        string
	AvatarURL       string
	Status          string
	PlayingModOfUs  bool
	ActivityDetails string
	PartyID         string
	CanJoin         bool
	InSameSession   bool
	IsDiscordFriend bool
	IsSpam          bool
}

// UnifiedFriend combines Mod of Us and Discord friend state into a single UI-ready view.
type UnifiedFriend struct {
	Key             string
	Source          Source
	ActionRoute     ActionRoute
	AccountID       string
	DiscordUserID   uint64
	DisplayName     string
	Username        string
	AvatarPreset    string
	AvatarURL       string
	PresenceStatus  string
	ActivityDetails string
	RoomID          string
	RoomPrivacy     string
	PlayerCount     int
	MaxPlayers      int
	PlayingModOfUs  bool
	CanJoin         bool
	InSameSession   bool
	IsDiscordFriend bool
	FriendsSince    time.Time
}

// UnifiedRequest combines Mod of Us and Discord incoming/outgoing friend requests.
type UnifiedRequest struct {
	Key           string
	Source        Source
	Direction     string
	RequestID     string
	AccountID     string
	DiscordUserID uint64
	DisplayName   string
	Username      string
	AvatarPreset  string
	AvatarURL     string
	IsSpam        bool
	CreatedAt     time.Time
}

// UnifiedSnapshot holds a defensive copy of the cached native social state.
type UnifiedSnapshot struct {
	Profile       *commonrest.UserProfileView
	Friends       []commonrest.FriendView
	Incoming      []commonrest.FriendRequestView
	Outgoing      []commonrest.FriendRequestView
	Blocks        []commonrest.BlockedUserView
	RecentPlayers []commonrest.RecentPlayerView
	Connected     bool
}

// EventCallbacks receives live notifications from the /api/v3/me/events SSE stream and state updates.
type EventCallbacks struct {
	OnStateChanged            func()
	OnRoomInviteReceived      func(commonrest.RoomInvitePayload)
	OnRoomJoinRequestReceived func(commonrest.RoomJoinRequestPayload)
	OnRoomJoinApproved        func(commonrest.RoomJoinRequestPayload)
	OnBlocksUpdated           func([]commonrest.BlockedUserView)
}

// Backend abstracts the API v3 friends/profile/presence/events REST client methods.
type Backend interface {
	GetMyProfile(ctx context.Context) (*commonrest.UserProfileView, error)
	UpdateMyProfile(ctx context.Context, req commonrest.UpdateProfileRequest) (*commonrest.UserProfileView, error)
	RotateFriendCode(ctx context.Context) (*commonrest.RotateFriendCodeResponse, error)
	UpdateMyPresence(ctx context.Context, req commonrest.UpdatePresenceRequest) (*commonrest.PresenceState, error)
	ListRecentPlayers(ctx context.Context) (*commonrest.RecentPlayersResponse, error)
	ListFriends(ctx context.Context) (*commonrest.FriendsListResponse, error)
	RemoveFriend(ctx context.Context, accountID string) error
	ListFriendRequests(ctx context.Context) (*commonrest.FriendRequestsListResponse, error)
	SendFriendRequest(ctx context.Context, req commonrest.CreateFriendRequest) (*commonrest.FriendRequestView, error)
	AcceptFriendRequest(ctx context.Context, requestID string) (*commonrest.FriendView, error)
	DeclineFriendRequest(ctx context.Context, requestID string) error
	CancelFriendRequest(ctx context.Context, requestID string) error
	ListBlocks(ctx context.Context) (*commonrest.BlocksListResponse, error)
	AddBlock(ctx context.Context, accountID string) error
	RemoveBlock(ctx context.Context, accountID string) error
	SendRoomInvite(ctx context.Context, roomID string, targetAccountID string) error
	SendRoomJoinRequest(ctx context.Context, roomID string) (*commonrest.RoomJoinRequestResponse, error)
	ReplyRoomJoinRequest(ctx context.Context, roomID string, requesterAccountID string, approve bool) error
	SubscribeUserEvents(ctx context.Context, onEvent func(commonrest.UserEvent)) error
}
