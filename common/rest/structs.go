package rest

import "time"

const (
	JoinGameErrorInvalidSession        = "invalid_session"
	JoinGameErrorSessionNotFound       = "session_not_found"
	JoinGameErrorSessionExpired        = "session_expired"
	ErrorCodeAPIVersionDeprecated      = "api_version_deprecated"
	ErrorCodeUnauthorized              = "unauthorized"
	ErrorCodeForbidden                 = "forbidden"
	ErrorCodeRateLimited               = "rate_limited"
	ErrorCodeTokenReuseDetected        = "token_reuse_detected"
	ErrorCodeFeatureNotEnabled         = "feature_not_enabled"
	ErrorCodeVCCapacityReached         = "vc_capacity_reached"
	ErrorCodeNotFound                  = "not_found"
	ErrorCodeConflict                  = "conflict"
	ErrorCodeInvalidRequest            = "invalid_request"
	ErrorCodeDiscordNotConfigured      = "discord_not_configured"
	ErrorCodeDiscordUserNonProvisional = "discord_user_non_provisional"
	ErrorCodeDiscordAlreadyLinked      = "discord_already_linked"
	ErrorCodeDiscordUpstreamError      = "discord_upstream_error"
	ErrorCodeBlocked                   = "blocked"
	ErrorCodeAlreadyFriends            = "already_friends"

	FlagProximityVoiceHostEnabled      = "proximity_voice.host_enabled"
	FlagProximityVoiceGuestJoinEnabled = "proximity_voice.guest_join_enabled"
)

type APIErrorResponse struct {
	Error             string `json:"error"`
	Code              string `json:"code,omitempty"`
	DeprecatedVersion string `json:"deprecated_version,omitempty"`
	LatestVersion     string `json:"latest_version,omitempty"`
}

type HealthStatus struct {
	Status string `json:"status"`
}

type VersionInfo struct {
	Branches []BranchInfo `json:"branches"`
}

type BranchInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type RoomInfo struct {
	LobbyCode       string `json:"lobby_code,omitempty"`
	ServerIP        string `json:"server_ip,omitempty"`
	ServerPort      uint16 `json:"server_port,omitzero"`
	MatchMakerIp    string `json:"match_maker_ip,omitempty"`
	MatchMakerPort  uint16 `json:"match_maker_port,omitzero"`
	GameVersion     string `json:"game_version,omitempty"`
	LauncherVersion string `json:"launcher_version,omitempty"`
}

type ShareGameRequest struct {
	Aupack []byte   `json:"aupack"`
	Room   RoomInfo `json:"room"`
}

type ShareGameResponse struct {
	URL       string    `json:"url"`
	SessionID string    `json:"session_id"`
	HostKey   string    `json:"host_key"`
	ExpiresAt time.Time `json:"expires_at"`
}

type JoinGameDownloadResponse struct {
	SessionID    string    `json:"session_id"`
	Aupack       []byte    `json:"aupack"`
	Room         RoomInfo  `json:"room"`
	VoiceEnabled bool      `json:"voice_enabled,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type RoomVoiceSessionRequest struct {
	RoomKey      string `json:"room_key"`
	ClientID     int    `json:"client_id"`
	HostClientID int    `json:"host_client_id"`
	JoinNonce    string `json:"join_nonce,omitempty"`
}

type RoomVoiceSessionResponse struct {
	RoomKey          string    `json:"room_key"`
	SessionToken     string    `json:"session_token,omitempty"`
	Enabled          bool      `json:"enabled"`
	EffectiveHostID  int       `json:"effective_host_id"`
	IsAuthorizedHost bool      `json:"is_authorized_host"`
	Version          uint64    `json:"version"`
	ExpiresAt        time.Time `json:"expires_at,omitzero"`
}

type SetRoomVoiceStateRequest struct {
	RoomKey string `json:"room_key"`
	Enabled bool   `json:"enabled"`
}

type RoomVoiceEvent struct {
	RoomKey          string    `json:"room_key"`
	Enabled          bool      `json:"enabled"`
	EffectiveHostID  int       `json:"effective_host_id"`
	IsAuthorizedHost bool      `json:"is_authorized_host"`
	Version          uint64    `json:"version"`
	ExpiresAt        time.Time `json:"expires_at,omitzero"`
}

type AuthAnonymousRequest struct {
	ClientVersion string `json:"client_version,omitempty"`
}

type AuthRefreshRequest struct {
	RefreshToken  string `json:"refresh_token"`
	RotationID    string `json:"rotation_id,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
}

type AuthTokenResponse struct {
	AccountID        string    `json:"account_id"`
	Role             string    `json:"role"`
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

type AuthMeResponse struct {
	AccountID     string    `json:"account_id"`
	Role          string    `json:"role"`
	Status        string    `json:"status"`
	Providers     []string  `json:"providers"`
	DiscordUserID string    `json:"discord_user_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type AuthDiscordProvisionalTokenResponse struct {
	AccessToken    string    `json:"access_token"`
	TokenType      string    `json:"token_type"`
	ExpiresIn      int       `json:"expires_in"`
	ExpiresAt      time.Time `json:"expires_at"`
	ExternalUserID string    `json:"external_user_id"`
	DiscordUserID  string    `json:"discord_user_id,omitempty"`
	Scopes         string    `json:"scopes,omitempty"`
}

type AuthDiscordTokenRequest struct {
	Code             string `json:"code"`
	CodeVerifier     string `json:"code_verifier"`
	RedirectURI      string `json:"redirect_uri"`
	MergeProvisional bool   `json:"merge_provisional,omitempty"`
}

type AuthDiscordTokenResponse struct {
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token"`
	TokenType     string    `json:"token_type"`
	ExpiresIn     int       `json:"expires_in"`
	ExpiresAt     time.Time `json:"expires_at"`
	Scopes        string    `json:"scopes,omitempty"`
	DiscordUserID string    `json:"discord_user_id"`
	Merged        bool      `json:"merged,omitempty"`
}

type AuthDiscordRefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type AuthDiscordRevokeRequest struct {
	Token string `json:"token"`
}

type EvaluatedFlag struct {
	Enabled bool           `json:"enabled"`
	Variant string         `json:"variant"`
	Payload map[string]any `json:"payload,omitempty"`
}

type FlagsResponse struct {
	AccountID   string                   `json:"account_id"`
	EvaluatedAt time.Time                `json:"evaluated_at"`
	Flags       map[string]EvaluatedFlag `json:"flags"`
}
