package rest

import "time"

const (
	PresenceVisibilityFriends   = "friends"
	PresenceVisibilityInvisible = "invisible"

	PresenceStatusOffline = "offline"
	PresenceStatusOnline  = "online"
	PresenceStatusInMenu  = "in_menu"
	PresenceStatusInLobby = "in_lobby"
	PresenceStatusInGame  = "in_game"

	FriendRequestPending  = "pending"
	FriendRequestAccepted = "accepted"
	FriendRequestDeclined = "declined"
	FriendRequestCanceled = "canceled"

	DefaultAvatarPreset = "crewmate_red"

	UserEventConnected               = "connected"
	UserEventFriendPresence          = "friend.presence"
	UserEventFriendRequestReceived   = "friend.request_received"
	UserEventFriendRequestAccepted   = "friend.request_accepted"
	UserEventFriendRemoved           = "friend.removed"
	UserEventRoomInviteReceived      = "room.invite_received"
	UserEventRoomJoinRequestReceived = "room.join_request_received"
	UserEventRoomJoinApproved        = "room.join_approved"
)

var ValidAvatarPresets = []string{
	"crewmate_red",
	"crewmate_blue",
	"crewmate_green",
	"crewmate_pink",
	"crewmate_orange",
	"crewmate_yellow",
	"crewmate_black",
	"crewmate_white",
	"crewmate_purple",
	"crewmate_brown",
	"crewmate_cyan",
	"crewmate_lime",
	"crewmate_maroon",
	"crewmate_rose",
	"crewmate_banana",
	"crewmate_gray",
	"crewmate_tan",
	"crewmate_coral",
}

type UserProfileView struct {
	AccountID          string    `json:"account_id"`
	DisplayName        string    `json:"display_name"`
	FriendCode         string    `json:"friend_code"`
	AvatarPreset       string    `json:"avatar_preset"`
	PresenceVisibility string    `json:"presence_visibility"`
	DiscordUserID      string    `json:"discord_user_id,omitempty"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type UpdateProfileRequest struct {
	DisplayName        *string `json:"display_name,omitempty"`
	AvatarPreset       *string `json:"avatar_preset,omitempty"`
	PresenceVisibility *string `json:"presence_visibility,omitempty"`
}

type RotateFriendCodeResponse struct {
	FriendCode string    `json:"friend_code"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type PresenceState struct {
	Status      string    `json:"status"`
	ProfileName string    `json:"profile_name,omitempty"`
	RoomID      string    `json:"room_id,omitempty"`
	Joinable    bool      `json:"joinable,omitempty"`
	RoomPrivacy string    `json:"room_privacy,omitempty"`
	PlayerCount int       `json:"player_count,omitempty"`
	MaxPlayers  int       `json:"max_players,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type UpdatePresenceRequest struct {
	Status      string `json:"status"`
	ProfileName string `json:"profile_name,omitempty"`
	RoomID      string `json:"room_id,omitempty"`
	Joinable    bool   `json:"joinable,omitempty"`
	RoomPrivacy string `json:"room_privacy,omitempty"`
	PlayerCount int    `json:"player_count,omitempty"`
	MaxPlayers  int    `json:"max_players,omitempty"`
}

type FriendView struct {
	AccountID     string         `json:"account_id"`
	DisplayName   string         `json:"display_name"`
	AvatarPreset  string         `json:"avatar_preset"`
	DiscordUserID string         `json:"discord_user_id,omitempty"`
	Presence      *PresenceState `json:"presence,omitempty"`
	FriendsSince  time.Time      `json:"friends_since"`
}

type FriendsListResponse struct {
	Friends []FriendView `json:"friends"`
}

type FriendRequestView struct {
	ID            string    `json:"id"`
	FromAccountID string    `json:"from_account_id"`
	ToAccountID   string    `json:"to_account_id"`
	DisplayName   string    `json:"display_name"`
	AvatarPreset  string    `json:"avatar_preset"`
	Direction     string    `json:"direction"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type FriendRequestsListResponse struct {
	Incoming []FriendRequestView `json:"incoming"`
	Outgoing []FriendRequestView `json:"outgoing"`
}

type CreateFriendRequest struct {
	FriendCode string `json:"friend_code,omitempty"`
	AccountID  string `json:"account_id,omitempty"`
}

type BlockedUserView struct {
	AccountID     string    `json:"account_id"`
	DisplayName   string    `json:"display_name"`
	AvatarPreset  string    `json:"avatar_preset"`
	DiscordUserID string    `json:"discord_user_id,omitempty"`
	BlockedAt     time.Time `json:"blocked_at"`
}

type BlocksListResponse struct {
	Blocks []BlockedUserView `json:"blocks"`
}

type RecentPlayerView struct {
	AccountID      string    `json:"account_id"`
	DisplayName    string    `json:"display_name"`
	AvatarPreset   string    `json:"avatar_preset"`
	DiscordUserID  string    `json:"discord_user_id,omitempty"`
	LastPlayedAt   time.Time `json:"last_played_at"`
	IsFriend       bool      `json:"is_friend"`
	PendingRequest bool      `json:"pending_request"`
}

type RecentPlayersResponse struct {
	Players []RecentPlayerView `json:"players"`
}

type RoomInviteRequest struct {
	TargetAccountID string `json:"target_account_id"`
}

type RoomInvitePayload struct {
	InviteID        string    `json:"invite_id"`
	RoomID          string    `json:"room_id"`
	JoinURL         string    `json:"join_url,omitempty"`
	FromAccountID   string    `json:"from_account_id"`
	FromDisplayName string    `json:"from_display_name"`
	FromAvatar      string    `json:"from_avatar_preset"`
	VoiceEnabled    bool      `json:"voice_enabled,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type RoomJoinRequestPayload struct {
	RoomID               string    `json:"room_id"`
	RequesterAccountID   string    `json:"requester_account_id"`
	RequesterDisplayName string    `json:"requester_display_name"`
	RequesterAvatar      string    `json:"requester_avatar_preset"`
	JoinURL              string    `json:"join_url,omitempty"`
	VoiceEnabled         bool      `json:"voice_enabled,omitempty"`
	ExpiresAt            time.Time `json:"expires_at"`
}

type RoomJoinRequestResponse struct {
	Status  string `json:"status"`
	JoinURL string `json:"join_url,omitempty"`
}

type RoomJoinRequestReplyRequest struct {
	Approve bool `json:"approve"`
}

type FriendPresenceEvent struct {
	AccountID string        `json:"account_id"`
	Presence  PresenceState `json:"presence"`
}

type UserEvent struct {
	Type          string                  `json:"type"`
	Presence      *FriendPresenceEvent    `json:"presence,omitempty"`
	FriendRequest *FriendRequestView      `json:"friend_request,omitempty"`
	Friend        *FriendView             `json:"friend,omitempty"`
	AccountID     string                  `json:"account_id,omitempty"`
	RoomInvite    *RoomInvitePayload      `json:"room_invite,omitempty"`
	RoomJoinReq   *RoomJoinRequestPayload `json:"room_join_request,omitempty"`
	Timestamp     time.Time               `json:"timestamp"`
}
