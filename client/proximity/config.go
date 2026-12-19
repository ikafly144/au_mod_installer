package proximity

import (
	"encoding/json/v2"
	"math"
	"sort"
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
	MemberMetaMuteList        = "mute_list"

	maxMuteListBytes = 400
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

// EncodeMuteList formats blocked Discord user IDs as a compact comma-separated
// metadata string, prioritizing IDs present in lobbyMemberIDs and capping at maxBytes.
func EncodeMuteList(blocked, lobbyMemberIDs []uint64, maxBytes int) string {
	if len(blocked) == 0 || maxBytes <= 0 {
		return ""
	}
	inLobby := make(map[uint64]bool, len(lobbyMemberIDs))
	for _, id := range lobbyMemberIDs {
		if id != 0 {
			inLobby[id] = true
		}
	}
	seen := make(map[uint64]bool, len(blocked))
	prioritized := make([]uint64, 0, len(blocked))
	others := make([]uint64, 0)
	for _, id := range blocked {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		if inLobby[id] {
			prioritized = append(prioritized, id)
		} else {
			others = append(others, id)
		}
	}
	sort.Slice(prioritized, func(i, j int) bool { return prioritized[i] < prioritized[j] })
	sort.Slice(others, func(i, j int) bool { return others[i] < others[j] })

	var b strings.Builder
	appendID := func(id uint64) bool {
		s := strconv.FormatUint(id, 10)
		extra := len(s)
		if b.Len() > 0 {
			extra++
		}
		if b.Len()+extra > maxBytes {
			return false
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s)
		return true
	}
	for _, id := range prioritized {
		if !appendID(id) {
			return b.String()
		}
	}
	for _, id := range others {
		if !appendID(id) {
			return b.String()
		}
	}
	return b.String()
}

// ParseMuteList parses a comma-separated mute_list metadata string into a lookup set.
func ParseMuteList(raw string) map[uint64]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make(map[uint64]bool, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := strconv.ParseUint(p, 10, 64)
		if err == nil && id != 0 {
			out[id] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
