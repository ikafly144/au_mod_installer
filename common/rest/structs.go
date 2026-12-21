package rest

import "time"

const (
	JoinGameErrorInvalidSession  = "invalid_session"
	JoinGameErrorSessionNotFound = "session_not_found"
	JoinGameErrorSessionExpired  = "session_expired"
)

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
	SessionID string    `json:"session_id"`
	Aupack    []byte    `json:"aupack"`
	Room      RoomInfo  `json:"room"`
	ExpiresAt time.Time `json:"expires_at"`
}

type SetRoomVoiceStateRequest struct {
	RoomKey string `json:"room_key"`
	HostKey string `json:"host_key,omitempty"`
	Enabled bool   `json:"enabled"`
}

type RoomVoiceStateResponse struct {
	RoomKey   string    `json:"room_key"`
	Enabled   bool      `json:"enabled"`
	HostKey   string    `json:"host_key,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}
