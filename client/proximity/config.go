package proximity

import (
	"encoding/json/v2"
	"strconv"
	"strings"
)

const (
	MetaKeyVersion    = "prox_ver"
	MetaKeyHostUID    = "prox_host_uid"
	MetaKeyRoomConfig = "prox_cfg"
	MetaSchemaVersion = "1"

	MemberMetaClientID   = "au_client_id"
	MemberMetaPlayerID   = "au_player_id"
	MemberMetaPlayerName = "au_name"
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
func (c RoomConfig) Sanitize() RoomConfig {
	c.MinDistance = clampFloat32(c.MinDistance, 0.0, 10.0)
	c.MaxDistance = clampFloat32(c.MaxDistance, 1.0, 25.0)
	if c.MaxDistance <= c.MinDistance+0.25 {
		c.MaxDistance = c.MinDistance + 0.5
	}
	if c.FalloffCurve != FalloffLinear && c.FalloffCurve != FalloffExponential {
		c.FalloffCurve = FalloffExponential
	}
	c.RolloffFactor = clampFloat32(c.RolloffFactor, 0.5, 5.0)
	c.WallAttenuation = clampFloat32(c.WallAttenuation, 0.0, 1.0)
	c.CameraVolumeScale = clampFloat32(c.CameraVolumeScale, 0.0, 1.5)
	c.GhostsHearLivingVolume = clampFloat32(c.GhostsHearLivingVolume, 0.0, 1.5)
	return c
}

// EncodeLobbyMetadata serializes RoomConfig and host Discord ID into Discord Lobby Metadata properties.
func EncodeLobbyMetadata(cfg RoomConfig, hostDiscordUID uint64) map[string]string {
	clean := cfg.Sanitize()
	raw, err := json.Marshal(clean)
	if err != nil {
		raw = []byte("{}")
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

// DecodeAndVerifyHostConfig parses lobby metadata and verifies that prox_host_uid matches the
// Among Us room host (when hostClientID > 0 and mapped). Returns (cfg, hostUID, verified).
func DecodeAndVerifyHostConfig(meta map[string]string, hostClientID int, mapper *PlayerMapper) (RoomConfig, uint64, bool) {
	if len(meta) == 0 {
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

	if hostClientID > 0 && mapper != nil {
		mappedHostUID, ok := mapper.DiscordUserByClientID(hostClientID)
		if ok && mappedHostUID != hostUID {
			// Untrusted metadata written by non-host; reject it.
			return DefaultRoomConfig(), mappedHostUID, false
		}
		if ok && mappedHostUID == hostUID {
			return parsed, hostUID, true
		}
		// Host not linked yet; allow fallback until linkage settles, marked unverified.
		return parsed, hostUID, false
	}

	return parsed, hostUID, true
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
