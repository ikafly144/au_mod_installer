package rest

import "time"

const (
	RoomStateLobby   = "lobby"
	RoomStateInMatch = "in_match"
	RoomStateClosed  = "closed"

	RoomRoleHost   = "host"
	RoomRoleMember = "member"

	RoomVisibilityPublic     = "public"
	RoomVisibilityInviteOnly = "invite_only"

	RoomEventSnapshot     = "snapshot"
	RoomEventUpdated      = "room.updated"
	RoomEventVoiceUpdated = "room.voice_updated"
	RoomEventMemberJoined = "room.member_joined"
	RoomEventMemberLeft   = "room.member_left"
	RoomEventHostChanged  = "room.host_changed"
	RoomEventClosed       = "room.closed"

	VoiceLobbyStatusNone     = "none"
	VoiceLobbyStatusCreating = "creating"
	VoiceLobbyStatusActive   = "active"
	VoiceLobbyStatusFailed   = "failed"
	VoiceLobbyStatusDeleting = "deleting"

	MemberVoiceStatusNone    = "none"
	MemberVoiceStatusPending = "pending"
	MemberVoiceStatusJoined  = "joined"
	MemberVoiceStatusFailed  = "failed"

	VoiceLobbyErrorNotConfigured      = "discord_not_configured"
	VoiceLobbyErrorUnauthorized       = "discord_unauthorized"
	VoiceLobbyErrorBadRequest         = "discord_bad_request"
	VoiceLobbyErrorIdentityUnresolved = "discord_identity_unresolved"
	VoiceLobbyErrorRateLimited        = "discord_rate_limited"
	VoiceLobbyErrorLobbyNotFound      = "discord_lobby_not_found"
	VoiceLobbyErrorUpstream           = "discord_upstream_error"
)

type RoomMemberView struct {
	AccountID     string    `json:"account_id"`
	DiscordUserID string    `json:"discord_user_id,omitempty"`
	ClientID      int       `json:"client_id"`
	Role          string    `json:"role"`
	VoiceStatus   string    `json:"voice_status"`
	VoiceError    string    `json:"voice_error,omitempty"`
	Attested      bool      `json:"attested"`
	JoinedAt      time.Time `json:"joined_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
}

type RoomVoiceLobbyView struct {
	ID             string    `json:"id,omitempty"`
	Status         string    `json:"status"`
	AttemptCount   int       `json:"attempt_count,omitempty"`
	ErrorCode      string    `json:"error_code,omitempty"`
	ErrorPermanent bool      `json:"error_permanent,omitempty"`
	RetryAfter     time.Time `json:"retry_after,omitzero"`
	CreatedAt      time.Time `json:"created_at,omitzero"`
	UpdatedAt      time.Time `json:"updated_at,omitzero"`
	LastSyncedAt   time.Time `json:"last_synced_at,omitzero"`
}

type RoomVoiceView struct {
	Enabled  bool                `json:"enabled"`
	Entitled bool                `json:"entitled"`
	Lobby    *RoomVoiceLobbyView `json:"lobby,omitempty"`
	Config   map[string]string   `json:"config,omitempty"`
}

type RoomJoinLinkView struct {
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RoomShareView struct {
	Available       bool              `json:"available"`
	FriendsOpen     bool              `json:"friends_open"`
	ShareGeneration uint64            `json:"share_generation,omitempty"`
	ExpiresAt       time.Time         `json:"expires_at,omitzero"`
	DiscordJoinURL  string            `json:"discord_join_url,omitempty"`
	JoinLink        *RoomJoinLinkView `json:"join_link,omitempty"`
}

type RoomView struct {
	RoomID                string           `json:"room_id"`
	RoomKey               string           `json:"room_key,omitempty"`
	State                 string           `json:"state"`
	Version               uint64           `json:"version"`
	Visibility            string           `json:"visibility"`
	HostAccountID         string           `json:"host_account_id"`
	EffectiveHostClientID int              `json:"effective_host_client_id"`
	Room                  RoomInfo         `json:"room"`
	Voice                 RoomVoiceView    `json:"voice"`
	Share                 *RoomShareView   `json:"share,omitempty"`
	Members               []RoomMemberView `json:"members"`
	CreatedAt             time.Time        `json:"created_at"`
	UpdatedAt             time.Time        `json:"updated_at"`
	ExpiresAt             time.Time        `json:"expires_at"`
}

type RoomSnapshotResponse struct {
	Room             RoomView `json:"room"`
	SelfRole         string   `json:"self_role"`
	IsAuthorizedHost bool     `json:"is_authorized_host"`
}

type RoomCreateRequest struct {
	RoomKey      string            `json:"room_key,omitempty"`
	ClientID     int               `json:"client_id"`
	HostClientID int               `json:"host_client_id"`
	Visibility   string            `json:"visibility,omitempty"`
	Room         RoomInfo          `json:"room"`
	VoiceConfig  map[string]string `json:"voice_config,omitempty"`
}

type RoomJoinRequest struct {
	ClientID     int `json:"client_id"`
	HostClientID int `json:"host_client_id"`
}

type RoomHeartbeatRequest struct {
	ClientID        int       `json:"client_id"`
	HostClientID    int       `json:"host_client_id"`
	State           string    `json:"state,omitempty"`
	Visibility      string    `json:"visibility,omitempty"`
	FriendsOpen     *bool     `json:"friends_open,omitempty"`
	ShareGeneration *uint64   `json:"share_generation,omitempty"`
	Room            *RoomInfo `json:"room,omitempty"`
}

type RoomTransferHostRequest struct {
	TargetAccountID string `json:"target_account_id"`
}

type RoomKickRequest struct {
	TargetAccountID string `json:"target_account_id"`
}

type RoomVoiceUpdateRequest struct {
	Enabled *bool             `json:"enabled,omitempty"`
	Config  map[string]string `json:"config,omitempty"`
}

type RoomShareResponse struct {
	RoomID          string            `json:"room_id"`
	FriendsOpen     bool              `json:"friends_open"`
	ShareGeneration uint64            `json:"share_generation,omitempty"`
	ExpiresAt       time.Time         `json:"expires_at"`
	DiscordJoinURL  string            `json:"discord_join_url,omitempty"`
	JoinLink        *RoomJoinLinkView `json:"join_link,omitempty"`
}

type RoomJoinLinkResponse struct {
	RoomID    string    `json:"room_id"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RoomJoinDownloadResponse struct {
	RoomID       string    `json:"room_id"`
	Aupack       []byte    `json:"aupack"`
	Room         RoomInfo  `json:"room"`
	VoiceEnabled bool      `json:"voice_enabled,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type RoomEvent struct {
	Type            string    `json:"type"`
	Room            RoomView  `json:"room"`
	ActorAccountID  string    `json:"actor_account_id,omitempty"`
	TargetAccountID string    `json:"target_account_id,omitempty"`
	Timestamp       time.Time `json:"timestamp"`
}
