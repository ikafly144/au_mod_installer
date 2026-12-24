package proximity

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrRateLimited indicates Discord Social SDK returned a rate limit error.
	ErrRateLimited = errors.New("discord rate limited")
	// ErrNotLoggedIn indicates Discord user is not logged in.
	ErrNotLoggedIn = errors.New("discord not logged in")
	// ErrRoomVoiceUnavailable indicates the server room voice signaling API is unavailable.
	ErrRoomVoiceUnavailable = errors.New("room voice api unavailable")
	// ErrRoomVoiceUnauthorized indicates the room voice session token is invalid or expired.
	ErrRoomVoiceUnauthorized = errors.New("room voice session unauthorized")
	// ErrRoomVoiceForbidden indicates host authority could not be confirmed for room voice control.
	ErrRoomVoiceForbidden = errors.New("host authority could not be confirmed")
	// ErrRoomVoiceConflict indicates the client_id is already registered in the room.
	ErrRoomVoiceConflict = errors.New("room voice client_id already registered")
	// ErrRoomVoiceRateLimited indicates the room voice API rate limit was exceeded.
	ErrRoomVoiceRateLimited = errors.New("room voice rate limited")
	// ErrRoomVoiceFeatureNotEnabled indicates the caller or server kill switch disabled the requested VC feature.
	ErrRoomVoiceFeatureNotEnabled = errors.New("feature not enabled")
	// ErrRoomVoiceVCCapacityReached indicates the server has reached its global concurrent active VC room limit.
	ErrRoomVoiceVCCapacityReached = errors.New("active vc room capacity reached")
)

// RoomVoiceState represents server-backed per-room VC session and enablement state.
type RoomVoiceState struct {
	RoomKey          string
	SessionToken     string
	Enabled          bool
	EffectiveHostID  int
	IsAuthorizedHost bool
	Version          uint64
	ExpiresAt        time.Time
}

// RoomVoiceBackend abstracts server-backed per-room VC session signaling and SSE events.
type RoomVoiceBackend interface {
	JoinRoomVoiceSession(roomKey string, clientID, hostClientID int, joinNonce string) (RoomVoiceState, error)
	UpdateRoomVoiceSession(roomKey, token string, clientID, hostClientID int) (RoomVoiceState, error)
	LeaveRoomVoiceSession(roomKey, token string) error
	SetRoomVoiceState(roomKey, token string, enabled bool) (RoomVoiceState, error)
	SubscribeRoomVoiceEvents(ctx context.Context, roomKey, token string, onEvent func(RoomVoiceState)) error
}

// CallEpochVoiceBackend is optionally implemented by VoiceBackend implementations
// to prevent stale EndCall invocations from stopping a newer call that reused the same lobbyID.
type CallEpochVoiceBackend interface {
	StartCallWithEpoch(lobbyID, epoch uint64) error
	EndCallWithEpoch(lobbyID, epoch uint64) error
}

// LobbyMemberInfo represents a member inside a Discord Lobby.
type LobbyMemberInfo struct {
	UserID      uint64
	DisplayName string
	AvatarURL   string
	Connected   bool
	Metadata    map[string]string
}

// VoiceParticipantState represents a remote participant's self voice state.
type VoiceParticipantState struct {
	SelfMute bool
	SelfDeaf bool
}

// LobbyStateSnapshot is a snapshot of the active Discord Lobby and its voice call participants.
type LobbyStateSnapshot struct {
	LobbyID              uint64
	Secret               string
	Metadata             map[string]string
	Members              []LobbyMemberInfo
	VoiceParticipants    []uint64
	CallInfoParticipants []uint64
	VoiceStates          map[uint64]VoiceParticipantState
}

// AppliedAudioState records the last volume/mute values sent to the Discord Call SDK.
type AppliedAudioState struct {
	VolumePct float32
	Muted     bool
}

// VoiceDiagnostics exposes low-level voice call state for troubleshooting.
type VoiceDiagnostics struct {
	RawStatus         int
	StatusName        string
	LastCallError     int
	LastCallErrorStr  string
	LastCallErrorCode int32
	LastError         string
	LastErrorLobbyID  uint64
	LastErrorEpoch    uint64
	InputMode         AudioInputMode
	VADAuto           bool
	VADThresholdDB    float32
	PTTReleaseDelayMs uint32
	PTTActive         bool
	SelfMute          bool
	SelfDeaf          bool
	ActiveLobbyID     uint64
	ChannelID         uint64
	CallParticipants  []uint64
	SpeakingUsers     []uint64
	AppliedTargets    map[uint64]AppliedAudioState
}

// VoiceDiagnosticsProvider is an optional interface implemented by VoiceBackend
// implementations that expose detailed runtime diagnostics.
type VoiceDiagnosticsProvider interface {
	DiagnosticInfo() VoiceDiagnostics
}

// DiagnosticMemberView captures per-member linkage and audio target details.
type DiagnosticMemberView struct {
	UserID        uint64
	DisplayName   string
	Connected     bool
	RawMetadata   map[string]string
	InCall        bool
	InCallInfo    bool
	IsSpeaking    bool
	IsRemoteMuted bool
	IsRemoteDeaf  bool
	LinkedPlayer  *PlayerState
	Target        *ParticipantAudioTarget
	Applied       *AppliedAudioState
}

// DiagnosticSnapshot is a point-in-time diagnostic view emitted by Controller.
type DiagnosticSnapshot struct {
	GeneratedAt              time.Time
	RoomKey                  string
	RoomVCEnabled            bool
	RoomVoiceSessionActive   bool
	RoomVoiceSSEConnected    bool
	RoomVoiceEffectiveHostID int
	RoomVoiceAuthorizedHost  bool
	RoomVoiceVersion         uint64
	UserOptedIn              bool
	StereoEnabled            bool
	DiscordLoggedIn          bool
	DiscordClientReady       bool
	LocalDiscordUID          uint64
	ActiveLobbyID            uint64
	SDKActiveLobbyIDs        []uint64
	LobbySecretKey           string
	LobbySecretPrefix        string
	LobbyMetadata            map[string]string
	HostVerified             bool
	IsHost                   bool
	RateLimited              bool
	RateLimitUntil           time.Time
	LastError                string
	NoAudioInput             bool
	IPCConnected             bool
	IPCStale                 bool
	LastSnapshotAgeMs        int64
	InGameRoom               bool
	LobbyCode                string
	MatchMakerEndpoint       string
	ServerEndpoint           string
	Phase                    GamePhase
	MapID                    int
	HostClientID             int
	LocalClientID            int
	LocalPlayerID            int
	PlayerCount              int
	UnlinkedPlayers          []PlayerState
	Voice                    VoiceDiagnostics
	Members                  []DiagnosticMemberView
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
	AddLobbyDeletedCallback(cb func(lobbyID uint64)) int
	RemoveLobbyDeletedCallback(id int)
}

// VoiceBackend abstracts Discord Voice call control and spatialization output.
type VoiceBackend interface {
	StartCall(lobbyID uint64) error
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

// BlockListProvider is an optional interface implemented by LobbyBackend
// implementations that expose the local user's Discord block list for
// bi-directional voice muting.
type BlockListProvider interface {
	BlockedUserIDs() []uint64
	AddBlockListChangedCallback(cb func()) int
	RemoveBlockListChangedCallback(id int)
}
