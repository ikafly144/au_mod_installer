package proximity

import "time"

// GamePhase represents the current high-level phase of an Among Us match.
type GamePhase string

const (
	PhaseMenu    GamePhase = "Menu"
	PhaseLobby   GamePhase = "Lobby"
	PhaseIntro   GamePhase = "Intro"
	PhaseTasks   GamePhase = "Tasks"
	PhaseMeeting GamePhase = "Meeting"
	PhaseExile   GamePhase = "Exile"
)

// FalloffCurve determines how volume attenuates with distance.
type FalloffCurve string

const (
	FalloffExponential FalloffCurve = "exponential"
	FalloffLinear      FalloffCurve = "linear"
)

// AudioInputMode specifies voice activation vs push-to-talk.
type AudioInputMode string

const (
	InputModeVAD AudioInputMode = "vad"
	InputModePTT AudioInputMode = "ptt"
)

// VoiceCallStatus reflects the underlying Discord voice connection state.
type VoiceCallStatus string

const (
	CallStatusDisconnected VoiceCallStatus = "disconnected"
	CallStatusJoining      VoiceCallStatus = "joining"
	CallStatusConnecting   VoiceCallStatus = "connecting"
	CallStatusConnected    VoiceCallStatus = "connected"
	CallStatusReconnecting VoiceCallStatus = "reconnecting"
)

// RoomDecision records the user's per-room VC prompt choice.
type RoomDecision int

const (
	RoomDecisionUndecided RoomDecision = iota
	RoomDecisionAccepted
	RoomDecisionDeclined
)

// Vec2 represents a 2D coordinate in Among Us world space.
type Vec2 struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
}

// PlayerState holds the real-time state of a player received from Among Us IPC v2.
type PlayerState struct {
	ClientID        int     `json:"clientId"`
	PlayerID        int     `json:"playerId"`
	Name            string  `json:"name"`
	ColorID         int     `json:"colorId"`
	BodyColor       string  `json:"bodyColor,omitempty"`
	ShadowColor     string  `json:"shadowColor,omitempty"`
	X               float32 `json:"x"`
	Y               float32 `json:"y"`
	IsDead          bool    `json:"isDead"`
	Disconnected    bool    `json:"disconnected"`
	InVent          bool    `json:"inVent"`
	IsImpostor      bool    `json:"isImpostor"`
	IsLocal         bool    `json:"isLocal"`
	Occluded        bool    `json:"occluded"`
	OcclusionFactor float32 `json:"occlusionFactor"`
}

// GameSnapshot represents a single 20Hz snapshot streamed from LobbyUtils IPC v2.
type GameSnapshot struct {
	Version           int           `json:"v"`
	TimestampMs       int64         `json:"ts"`
	Connected         bool          `json:"connected"`
	LobbyCode         string        `json:"lobbyCode"`
	ServerIP          string        `json:"serverIp"`
	ServerPort        int           `json:"serverPort"`
	MatchMakerIP      string        `json:"matchMakerIp"`
	MatchMakerPort    int           `json:"matchMakerPort"`
	GameState         string        `json:"gameState"`
	Phase             GamePhase     `json:"phase"`
	MapID             int           `json:"mapId"`
	HostClientID      int           `json:"hostClientId"`
	LocalClientID     int           `json:"localClientId"`
	LocalPlayerID     int           `json:"localPlayerId"`
	CommsSabotaged    bool          `json:"commsSabotaged"`
	LightsSabotaged   bool          `json:"lightsSabotaged"`
	IsWatchingCameras bool          `json:"isWatchingCameras"`
	ActiveCameras     []Vec2        `json:"activeCameras,omitempty"`
	Players           []PlayerState `json:"players"`
}

// RoomConfig holds proximity chat rules synchronized from the room host via Discord Lobby Metadata.
type RoomConfig struct {
	MaxDistance               float32      `json:"maxDist"`
	MinDistance               float32      `json:"minDist"`
	FalloffCurve              FalloffCurve `json:"curve"`
	RolloffFactor             float32      `json:"rolloff"`
	WallsBlockAudio           bool         `json:"walls"`
	WallAttenuation           float32      `json:"wallAtten"`
	DisableVoiceOnComms       bool         `json:"comms"`
	MuteInVent                bool         `json:"muteVent"`
	HearInVent                bool         `json:"hearVent"`
	HearThroughCameras        bool         `json:"cams"`
	CameraVolumeScale         float32      `json:"camVol"`
	GhostsHearLiving          bool         `json:"ghostsHear"`
	GhostsHearLivingProximity bool         `json:"ghostsHearProx"`
	GhostsHearLivingVolume    float32      `json:"ghostsHearVol"`
	MuteDuringIntro           bool         `json:"muteIntro"`
	DebugMode                 bool         `json:"debug,omitempty"`
}

// UserAudioPrefs stores local per-participant adjustments made by the listener.
type UserAudioPrefs struct {
	// ParticipantVolumes maps Discord user ID to volume percentage [0, 200]. Missing defaults to 100.
	ParticipantVolumes map[uint64]float32
	// LocalMuted maps Discord user ID to local mute state.
	LocalMuted map[uint64]bool
}

// ParticipantAudioTarget is the computed spatial audio output for a remote Discord participant.
type ParticipantAudioTarget struct {
	UserID       uint64
	Gain         float32 // 0.0 .. 2.0 (after individual user volume override)
	Pan          float32 // -1.0 (left) .. +1.0 (right)
	Muted        bool
	MuffleFactor float32 // 0.0 (clear) .. 1.0 (occluded/vent/camera)
	GhostEffect  bool
	Distance     float32 // world units; < 0 when distance attenuation is not applicable
	Reason       string  // "lobby" | "meeting" | "proximity" | "camera" | "ghost" | "comms" | "vent" | "dead" | "out_of_range" | "unlinked" | "manual_mute" | "intro" | "fallback"
}

// ParticipantView is a spoiler-free read-only representation of a lobby voice participant for UI rendering.
type ParticipantView struct {
	UserID           uint64
	ClientID         int
	PlayerID         int
	DisplayName      string
	AvatarURL        string
	IsSelf           bool
	IsLinked         bool
	IsConnectedToVC  bool
	InGameName       string
	ColorID          int
	BodyColorHex     string
	ShadowColorHex   string
	DisplayAsGhost   bool
	IsSpeaking       bool
	IsVoiceActive    bool
	IsRemoteMuted    bool
	IsRemoteDeaf     bool
	IsLocalMuted     bool
	IsBlockedByLocal bool
	UserVolumePct    float32
}

// ViewState is a read-only snapshot emitted by Controller to UI listeners.
type ViewState struct {
	RoomKey                 string
	RoomVCEnabled           bool
	UserOptedIn             bool
	ConnectedToVCRoom       bool
	NeedsHostEnablePrompt   bool
	NeedsGuestJoinPrompt    bool
	CanReconnectVC          bool
	InGameRoom              bool
	LobbyCode               string
	Phase                   GamePhase
	IPCConnected            bool
	IPCStale                bool
	DiscordLoggedIn         bool
	LobbyID                 uint64
	Joining                 bool
	CallStatus              VoiceCallStatus
	StereoEnabled           bool
	SelfMuted               bool
	SelfDeafened            bool
	PTTActive               bool
	NoAudioInput            bool
	IsHost                  bool
	HostVerified            bool
	HostLauncherVersion     string
	LocalLauncherVersion    string
	LauncherVersionMismatch bool
	RateLimited             bool
	RateLimitUntil          time.Time
	LastError               string
	LobbyStatus             string
	LobbyErrorCode          string
	LobbyErrorPermanent     bool
	LobbyRetryAfter         time.Time
	CommsSabotaged          bool
	ActiveConfig            RoomConfig
	Participants            []ParticipantView
	UnlinkedPlayers         []PlayerState
}
