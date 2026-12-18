package proximity

import "errors"

var (
	// ErrRateLimited indicates Discord Social SDK returned a rate limit error.
	ErrRateLimited = errors.New("discord rate limited")
	// ErrNotLoggedIn indicates Discord user is not logged in.
	ErrNotLoggedIn = errors.New("discord not logged in")
)

// LobbyMemberInfo represents a member inside a Discord Lobby.
type LobbyMemberInfo struct {
	UserID      uint64
	DisplayName string
	AvatarURL   string
	Metadata    map[string]string
}

// VoiceParticipantState represents a remote participant's self voice state.
type VoiceParticipantState struct {
	SelfMute bool
	SelfDeaf bool
}

// LobbyStateSnapshot is a snapshot of the active Discord Lobby and its voice call participants.
type LobbyStateSnapshot struct {
	LobbyID           uint64
	Secret            string
	Metadata          map[string]string
	Members           []LobbyMemberInfo
	VoiceParticipants []uint64
	VoiceStates       map[uint64]VoiceParticipantState
}

// LobbyBackend abstracts Discord Lobby management so proximity.Controller can be unit-tested without the SDK.
type LobbyBackend interface {
	IsLoggedIn() bool
	IsClientReady() bool
	CurrentUserID() (uint64, bool)
	CreateOrJoinProximityLobby(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error))
	UpdateProximityLobbyMetadata(lobbyID uint64, secret string, lobbyMeta, memberMeta map[string]string, cb func(err error))
	LeaveProximityLobby(lobbyID uint64, cb func(err error))
	GetProximityLobbySnapshot(lobbyID uint64) (*LobbyStateSnapshot, bool)
	AddLobbyChangedCallback(cb func(lobbyID uint64)) int
	RemoveLobbyChangedCallback(id int)
}

// VoiceBackend abstracts Discord Voice call control and spatialization output.
type VoiceBackend interface {
	StartCall(lobbyID uint64, mode SpatialMode) error
	EndCall(lobbyID uint64) error
	GetCallStatus() VoiceCallStatus
	ApplyTargets(targets map[uint64]ParticipantAudioTarget)
	SetSelfMute(muted bool)
	SetSelfDeaf(deafened bool)
	GetSelfMute() bool
	GetSelfDeaf() bool
	SetAudioMode(mode AudioInputMode)
	SetPTTActive(active bool)
	SetPTTReleaseDelay(ms uint32)
	SetVADThreshold(auto bool, thresholdDB float32)
	GetSpeakingUsers() map[uint64]bool
	AddCallStateChangedCallback(cb func()) int
	RemoveCallStateChangedCallback(id int)
}
