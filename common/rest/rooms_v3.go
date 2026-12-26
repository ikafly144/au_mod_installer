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
)

type RoomMemberView struct {
	AccountID     string    `json:"account_id"`
	DiscordUserID string    `json:"discord_user_id,omitempty"`
	ClientID      int       `json:"client_id"`
	Role          string    `json:"role"`
	InVoice       bool      `json:"in_voice"`
	Attested      bool      `json:"attested"`
	JoinedAt      time.Time `json:"joined_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
}

type RoomVoiceView struct {
	Enabled        bool              `json:"enabled"`
	Entitled       bool              `json:"entitled"`
	DiscordLobbyID string            `json:"discord_lobby_id,omitempty"`
	Config         map[string]string `json:"config,omitempty"`
}

type RoomShareView struct {
	Available bool      `json:"available"`
	URL       string    `json:"url,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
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
	ClientID     int       `json:"client_id"`
	HostClientID int       `json:"host_client_id"`
	State        string    `json:"state,omitempty"`
	Visibility   string    `json:"visibility,omitempty"`
	Room         *RoomInfo `json:"room,omitempty"`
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
	RoomID    string    `json:"room_id"`
	URL       string    `json:"url"`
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
