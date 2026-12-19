package proximity

import (
	"encoding/json/v2"
	"math"
	"strconv"
	"strings"
)

const (
	MetaKeyVersion         = "prox_ver"
	MetaKeyHostUID         = "prox_host_uid"
	MetaKeyRoomConfig      = "prox_cfg"
	MetaKeyLauncherVersion = "prox_launcher_ver"
	MetaSchemaVersion      = "1"

	MemberMetaClientID        = "au_client_id"
	MemberMetaPlayerID        = "au_player_id"
	MemberMetaPlayerName      = "au_name"
	MemberMetaLauncherVersion = "launcher_ver"
)

// DefaultRoomConfig returns balanced defaults matching standard Among Us proximity voice expectations.
func DefaultRoomConfig() RoomConfig {
	return RoomConfig{
		MaxDistance:               5.32,
		MinDistance:               0.75,
		FalloffCurve:              FalloffExponential,
		RolloffFactor:             1.8,
		WallsBlockAudio:           true,
		WallAttenuation:           0.75,
		DisableVoiceOnComms:       true,
		MuteInVent:                true,
		HearInVent:                false,
		HearThroughCameras:        true,
		CameraVolumeScale:         0.85,
		GhostsHearLiving:          true,
		GhostsHearLivingProximity: true,
		GhostsHearLivingVolume:    0.8,
		MuteDuringIntro:           true,
		DebugMode:                 false,
	}
}

// Sanitize clamps all RoomConfig fields into safe operational bounds.
// NaN and Inf values are replaced with DefaultRoomConfig values before clamping.
func (c RoomConfig) Sanitize() RoomConfig {
	def := DefaultRoomConfig()
	c.MinDistance = sanitizeFloat32(c.MinDistance, def.MinDistance, 0.0, 10.0)
	c.MaxDistance = sanitizeFloat32(c.MaxDistance, def.MaxDistance, 1.0, 25.0)
	if c.MaxDistance <= c.MinDistance+0.25 {
		c.MaxDistance = c.MinDistance + 0.5
	}
	if c.FalloffCurve != FalloffLinear && c.FalloffCurve != FalloffExponential {
		c.FalloffCurve = FalloffExponential
	}
	c.RolloffFactor = sanitizeFloat32(c.RolloffFactor, def.RolloffFactor, 0.5, 5.0)
	c.WallAttenuation = sanitizeFloat32(c.WallAttenuation, def.WallAttenuation, 0.0, 1.0)
	c.CameraVolumeScale = sanitizeFloat32(c.CameraVolumeScale, def.CameraVolumeScale, 0.0, 1.5)
	c.GhostsHearLivingVolume = sanitizeFloat32(c.GhostsHearLivingVolume, def.GhostsHearLivingVolume, 0.0, 1.5)
	return c
}

// EncodeLobbyMetadata serializes RoomConfig and host Discord ID into Discord Lobby Metadata properties.
func EncodeLobbyMetadata(cfg RoomConfig, hostDiscordUID uint64) map[string]string {
	clean := cfg.Sanitize()
	raw, err := json.Marshal(clean)
	if err != nil {
		raw, _ = json.Marshal(DefaultRoomConfig())
	}
	return map[string]string{
		MetaKeyVersion:    MetaSchemaVersion,
		MetaKeyHostUID:    strconv.FormatUint(hostDiscordUID, 10),
		MetaKeyRoomConfig: string(raw),
	}
}

// EncodeMemberMetadata builds Discord Lobby member metadata for linking Discord UID to an Among Us player.
func EncodeMemberMetadata(clientID, playerID int, playerName string) map[string]string {
	m := make(map[string]string, 3)
	if clientID > 0 {
		m[MemberMetaClientID] = strconv.Itoa(clientID)
	}
	if playerID >= 0 {
		m[MemberMetaPlayerID] = strconv.Itoa(playerID)
	}
	if name := strings.TrimSpace(playerName); name != "" {
		m[MemberMetaPlayerName] = name
	}
	return m
}

// DecodeHostConfigFromMember reads RoomConfig from the verified Among Us host's member metadata.
// Member metadata is owned per user in Discord Social SDK, preventing non-host overwrites or rollbacks.
func DecodeHostConfigFromMember(members []LobbyMemberInfo, hostClientID int, mapper *PlayerMapper) (RoomConfig, uint64, bool) {
	if hostClientID <= 0 || mapper == nil {
		return DefaultRoomConfig(), 0, false
	}
	mappedHostUID, ok := mapper.DiscordUserByClientID(hostClientID)
	if !ok || mappedHostUID == 0 {
		return DefaultRoomConfig(), 0, false
	}
	for _, mem := range members {
		if mem.UserID != mappedHostUID {
			continue
		}
		rawCfg := strings.TrimSpace(mem.Metadata[MetaKeyRoomConfig])
		if rawCfg == "" {
			break
		}
		var parsed RoomConfig
		if err := json.Unmarshal([]byte(rawCfg), &parsed); err != nil {
			break
		}
		return parsed.Sanitize(), mappedHostUID, true
	}
	return DefaultRoomConfig(), mappedHostUID, false
}

// DecodeAndVerifyHostConfig parses lobby metadata and verifies that prox_host_uid matches the
// Among Us room host. Returns (DefaultRoomConfig(), hostUID, false) whenever host identity cannot be verified.
func DecodeAndVerifyHostConfig(meta map[string]string, hostClientID int, mapper *PlayerMapper) (RoomConfig, uint64, bool) {
	if len(meta) == 0 || hostClientID <= 0 || mapper == nil {
		return DefaultRoomConfig(), 0, false
	}
	rawCfg := strings.TrimSpace(meta[MetaKeyRoomConfig])
	if rawCfg == "" {
		return DefaultRoomConfig(), 0, false
	}
	var parsed RoomConfig
	if err := json.Unmarshal([]byte(rawCfg), &parsed); err != nil {
		return DefaultRoomConfig(), 0, false
	}
	parsed = parsed.Sanitize()

	hostUID, err := strconv.ParseUint(strings.TrimSpace(meta[MetaKeyHostUID]), 10, 64)
	if err != nil || hostUID == 0 {
		return DefaultRoomConfig(), 0, false
	}

	mappedHostUID, ok := mapper.DiscordUserByClientID(hostClientID)
	if !ok {
		return DefaultRoomConfig(), 0, false
	}
	if mappedHostUID != hostUID {
		// Untrusted metadata written by non-host; reject it.
		return DefaultRoomConfig(), mappedHostUID, false
	}
	return parsed, hostUID, true
}

func sanitizeFloat32(v, fallback, minVal, maxVal float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		v = fallback
	}
	return clampFloat32(v, minVal, maxVal)
}

func clampFloat32(v, minVal, maxVal float32) float32 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
