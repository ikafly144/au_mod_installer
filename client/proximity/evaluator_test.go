package proximity

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputeLobbySecret(t *testing.T) {
	s1 := ComputeLobbySecret("na.mm.among.us", 443, "1.2.3.4", 22023, "abcdef")
	s2 := ComputeLobbySecret("NA.MM.AMONG.US", 443, "9.9.9.9", 22023, "ABCDEF")
	assert.Len(t, s1, 64)
	assert.Equal(t, s1, s2, "same matchmaker + code should produce identical deterministic secret")

	// Scheme, trailing slash, embedded port, and default port normalization
	assert.Equal(t, s1, ComputeLobbySecret("https://na.mm.among.us", 0, "1.2.3.4", 22023, "ABCDEF"))
	assert.Equal(t, s1, ComputeLobbySecret("https://na.mm.among.us/", 443, "1.2.3.4", 22023, "ABCDEF"))
	assert.Equal(t, s1, ComputeLobbySecret("https://na.mm.among.us:443/some/path", 443, "1.2.3.4", 22023, "ABCDEF"))
	assert.Equal(t, s1, ComputeLobbySecret("http://na.mm.among.us:443", 0, "1.2.3.4", 22023, "ABCDEF"))
	assert.Equal(t, "na.mm.among.us:443@ABCDEF", FormatLobbyEndpointTag("https://NA.MM.AMONG.US:443/", 443, "", 0, "abcdef"))
	assert.Equal(t, "example.com:80@ABCDEF", FormatLobbyEndpointTag("http://example.com/", 0, "", 0, "abcdef"))
	assert.Equal(t, "[2001:db8::1]:443@ABCDEF", FormatLobbyEndpointTag("2001:db8::1", 443, "", 0, "abcdef"))
	assert.Equal(t, "[2001:db8::1]:443@ABCDEF", FormatLobbyEndpointTag("[2001:db8::1]:443", 0, "", 0, "abcdef"))
	assert.Equal(t, "[::1]:443@ABCDEF", FormatLobbyEndpointTag("https://[::1]", 0, "", 0, "abcdef"))

	s3 := ComputeLobbySecret("eu.mm.among.us", 443, "1.2.3.4", 22023, "ABCDEF")
	assert.NotEqual(t, s1, s3)

	// Fallback to ServerIP:Port when MatchMakerIP is empty
	s4 := ComputeLobbySecret("", 0, "10.0.0.1", 22023, "XYZ123")
	assert.Len(t, s4, 64)
	assert.Equal(t, "10.0.0.1:22023@XYZ123", FormatLobbyEndpointTag("", 0, "10.0.0.1", 22023, "xyz123"))
	assert.Empty(t, ComputeLobbySecret("na.mm", 443, "", 0, "   "))
}

func TestConfigEncodeDecodeAndTamperRejection(t *testing.T) {
	mapper := NewPlayerMapper()
	mapper.SyncMembers([]LobbyMemberInfo{
		{
			UserID:   1001,
			Metadata: map[string]string{MemberMetaClientID: "10"},
		},
		{
			UserID:   2002,
			Metadata: map[string]string{MemberMetaClientID: "20"},
		},
	})
	_, _ = mapper.Resolve([]PlayerState{
		{ClientID: 10, PlayerID: 0, Name: "Host"},
		{ClientID: 20, PlayerID: 1, Name: "Client"},
	})

	cfg := DefaultRoomConfig()
	cfg.MaxDistance = 8.5
	cfg.WallsBlockAudio = false

	// DecodeHostConfigFromMember verifies host member metadata and rejects non-host metadata
	nonHostMembers := []LobbyMemberInfo{
		{UserID: 1001, Metadata: map[string]string{MemberMetaClientID: "10"}},
		{UserID: 2002, Metadata: EncodeLobbyMetadata(cfg, 2002)},
	}
	nonHostMembers[1].Metadata[MemberMetaClientID] = "20"
	decMemNoHost, resolvedMemHost, okMemNoHost := DecodeHostConfigFromMember(nonHostMembers, 10, mapper)
	assert.False(t, okMemNoHost)
	assert.Equal(t, uint64(1001), resolvedMemHost)
	assert.Equal(t, DefaultRoomConfig(), decMemNoHost)

	// Unmapped host or invalid hostClientID must return defaults and verified=false
	decodedNoHost, hostUIDZero, okNoHost := DecodeHostConfigFromMember(nonHostMembers, 0, mapper)
	assert.False(t, okNoHost)
	assert.Equal(t, uint64(0), hostUIDZero)
	assert.Equal(t, DefaultRoomConfig(), decodedNoHost)

	decodedUnmapped, hostUIDUnmapped, okUnmapped := DecodeHostConfigFromMember(nonHostMembers, 999, mapper)
	assert.False(t, okUnmapped)
	assert.Equal(t, uint64(0), hostUIDUnmapped)
	assert.Equal(t, DefaultRoomConfig(), decodedUnmapped)

	hostMembers := []LobbyMemberInfo{
		{UserID: 1001, Metadata: EncodeLobbyMetadata(cfg, 1001)},
		{UserID: 2002, Metadata: map[string]string{MemberMetaClientID: "20"}},
	}
	hostMembers[0].Metadata[MemberMetaClientID] = "10"
	decMemHost, resolvedMemHostOK, okMemHost := DecodeHostConfigFromMember(hostMembers, 10, mapper)
	assert.True(t, okMemHost)
	assert.Equal(t, uint64(1001), resolvedMemHostOK)
	assert.InDelta(t, 8.5, decMemHost.MaxDistance, 0.001)
	assert.False(t, decMemHost.WallsBlockAudio)

	// Duplicate self-reported ClientID claims must be rejected as ambiguous.
	spoofMembers := []LobbyMemberInfo{
		{UserID: 1001, Metadata: map[string]string{MemberMetaClientID: "10"}},
		{UserID: 2002, Metadata: EncodeLobbyMetadata(cfg, 2002)},
	}
	spoofMembers[1].Metadata[MemberMetaClientID] = "10"
	mapper.ResetResolved()
	mapper.SyncMembers(spoofMembers)
	decSpoof, resolvedSpoof, okSpoof := DecodeHostConfigFromMember(spoofMembers, 10, mapper)
	assert.False(t, okSpoof)
	assert.Equal(t, uint64(0), resolvedSpoof)
	assert.Equal(t, DefaultRoomConfig(), decSpoof)

	// NaN / +/-Inf sanitization falls back to DefaultRoomConfig values
	nanDef := DefaultRoomConfig()
	nanSanitized := RoomConfig{
		MinDistance:            float32(math.NaN()),
		MaxDistance:            float32(math.Inf(1)),
		RolloffFactor:          float32(math.Inf(-1)),
		WallAttenuation:        float32(math.NaN()),
		CameraVolumeScale:      float32(math.Inf(1)),
		GhostsHearLivingVolume: float32(math.Inf(-1)),
	}.Sanitize()
	assert.InDelta(t, nanDef.MinDistance, nanSanitized.MinDistance, 0.001)
	assert.InDelta(t, nanDef.MaxDistance, nanSanitized.MaxDistance, 0.001)
	assert.InDelta(t, nanDef.RolloffFactor, nanSanitized.RolloffFactor, 0.001)
	assert.InDelta(t, nanDef.WallAttenuation, nanSanitized.WallAttenuation, 0.001)
	assert.InDelta(t, nanDef.CameraVolumeScale, nanSanitized.CameraVolumeScale, 0.001)
	assert.InDelta(t, nanDef.GhostsHearLivingVolume, nanSanitized.GhostsHearLivingVolume, 0.001)

	// Clamping sanity
	raw := RoomConfig{
		MinDistance:            99,
		MaxDistance:            1,
		FalloffCurve:           FalloffCurve("invalid"),
		RolloffFactor:          100,
		WallAttenuation:        5,
		CameraVolumeScale:      -2,
		GhostsHearLivingVolume: 9,
	}.Sanitize()
	require.Equal(t, FalloffExponential, raw.FalloffCurve)
	assert.Greater(t, raw.MaxDistance, raw.MinDistance)
	assert.InDelta(t, 5.0, raw.RolloffFactor, 0.001)
	assert.InDelta(t, 1.0, raw.WallAttenuation, 0.001)
	assert.InDelta(t, 0.0, raw.CameraVolumeScale, 0.001)
	assert.InDelta(t, 1.5, raw.GhostsHearLivingVolume, 0.001)
}

func TestPlayerMapperPriorities(t *testing.T) {
	m := NewPlayerMapper()
	m.SyncMembers([]LobbyMemberInfo{
		{
			UserID:      101,
			DisplayName: "Alice",
			Metadata: map[string]string{
				MemberMetaClientID:   "11",
				MemberMetaPlayerID:   "1",
				MemberMetaPlayerName: "Alice",
			},
		},
		{
			UserID:      102,
			DisplayName: "Bob",
			Metadata: map[string]string{
				MemberMetaPlayerID:   "2",
				MemberMetaPlayerName: "Bob",
			},
		},
		{
			UserID:      103,
			DisplayName: "Charlie",
			Metadata:    map[string]string{},
		},
		{
			UserID:      104,
			DisplayName: "DupName",
			Metadata:    map[string]string{},
		},
	})

	players := []PlayerState{
		{ClientID: 11, PlayerID: 0, Name: "RenamedAlice"},
		{ClientID: 22, PlayerID: 2, Name: "BobRenamed"},
		{ClientID: 33, PlayerID: 3, Name: "charlie"},
		{ClientID: 44, PlayerID: 4, Name: "DupName"},
		{ClientID: 55, PlayerID: 5, Name: "DupName"},
	}

	linked, unlinked := m.Resolve(players)
	require.NotNil(t, linked[101])
	assert.Equal(t, 11, linked[101].ClientID, "ClientID priority should win even if PlayerID/Name changed")
	require.NotNil(t, linked[102])
	assert.Equal(t, 22, linked[102].ClientID, "PlayerID priority should link when ClientID absent")
	require.NotNil(t, linked[103])
	assert.Equal(t, 33, linked[103].ClientID, "Unique case-insensitive name should link")
	assert.Nil(t, linked[104], "Ambiguous duplicate names must NOT auto-link")
	assert.Len(t, unlinked, 2)

	// Manual override takes top priority
	m.SetManualOverride(104, 55)
	linked, unlinked = m.Resolve(players)
	require.NotNil(t, linked[104])
	assert.Equal(t, 55, linked[104].ClientID)
	assert.Len(t, unlinked, 1)

	uid, ok := m.DiscordUserByClientID(11)
	assert.True(t, ok)
	assert.Equal(t, uint64(101), uid)
}

func TestPlayerMapperRejectsAmbiguousPlayerIDAndSpoofedHost(t *testing.T) {
	m := NewPlayerMapper()
	m.SyncMembers([]LobbyMemberInfo{
		{
			UserID:      101,
			DisplayName: "RealHost",
			Metadata: map[string]string{
				MemberMetaClientID:   "1",
				MemberMetaPlayerID:   "0",
				MemberMetaPlayerName: "Host",
			},
		},
		{
			UserID:      202,
			DisplayName: "Spoofer",
			Metadata: map[string]string{
				MemberMetaClientID:   "1",
				MemberMetaPlayerID:   "0",
				MemberMetaPlayerName: "Host",
			},
		},
	})
	players := []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Host"},
		{ClientID: 2, PlayerID: 1, Name: "Guest"},
	}
	linked, unlinked := m.Resolve(players)
	assert.Nil(t, linked[101])
	assert.Nil(t, linked[202])
	assert.Len(t, unlinked, 2)
	_, ok := m.DiscordUserByClientID(1)
	assert.False(t, ok)

	// A member linked only by PlayerID/Name (without au_client_id) must NOT verify as host.
	m2 := NewPlayerMapper()
	m2.SyncMembers([]LobbyMemberInfo{
		{
			UserID:      303,
			DisplayName: "Host",
			Metadata: map[string]string{
				MemberMetaPlayerID:   "0",
				MemberMetaPlayerName: "Host",
			},
		},
	})
	linked2, _ := m2.Resolve(players)
	require.NotNil(t, linked2[303])
	_, ok = m2.DiscordUserByClientID(1)
	assert.False(t, ok)
}

func TestEvaluatorRulesAndDistances(t *testing.T) {
	mapper := NewPlayerMapper()
	mapper.SyncMembers([]LobbyMemberInfo{
		{UserID: 1, Metadata: map[string]string{MemberMetaClientID: "1"}},
		{UserID: 2, Metadata: map[string]string{MemberMetaClientID: "2"}},
		{UserID: 3, Metadata: map[string]string{MemberMetaClientID: "3"}},
		{UserID: 4, Metadata: map[string]string{MemberMetaClientID: "4"}},
	})

	cfg := DefaultRoomConfig()
	cfg.MinDistance = 1.0
	cfg.MaxDistance = 5.0
	cfg.FalloffCurve = FalloffLinear
	cfg.WallsBlockAudio = true
	cfg.WallAttenuation = 0.75
	cfg.DisableVoiceOnComms = true
	cfg.MuteInVent = true
	cfg.HearInVent = false
	cfg.HearThroughCameras = true
	cfg.CameraVolumeScale = 0.8
	cfg.GhostsHearLiving = true
	cfg.GhostsHearLivingProximity = true
	cfg.GhostsHearLivingVolume = 0.8
	cfg.MuteDuringIntro = true

	basePlayers := []PlayerState{
		{ClientID: 1, PlayerID: 0, Name: "Local", X: 0, Y: 0, IsLocal: true},
		{ClientID: 2, PlayerID: 1, Name: "Near", X: 0.5, Y: 0},
		{ClientID: 3, PlayerID: 2, Name: "Mid", X: 3.0, Y: 0},
		{ClientID: 4, PlayerID: 3, Name: "Far", X: 6.0, Y: 0},
	}
	parts := []uint64{1, 2, 3, 4}

	t.Run("legacy nil snapshot fallback", func(t *testing.T) {
		res := Evaluate(nil, 1, parts, mapper, cfg, UserAudioPrefs{}, nil)
		assert.Len(t, res, 3, "local user excluded")
		assert.InDelta(t, 1.0, res[2].Gain, 0.001)
		assert.False(t, res[2].Muted)
		assert.Equal(t, "fallback", res[2].Reason)
	})

	t.Run("lobby phase all 100%", func(t *testing.T) {
		snap := &GameSnapshot{Connected: true, Phase: PhaseLobby, LocalClientID: 1, Players: basePlayers}
		res := Evaluate(snap, 1, parts, mapper, cfg, UserAudioPrefs{}, nil)
		for _, uid := range []uint64{2, 3, 4} {
			assert.False(t, res[uid].Muted)
			assert.InDelta(t, 1.0, res[uid].Gain, 0.001)
			assert.Equal(t, "lobby", res[uid].Reason)
		}
	})

	t.Run("intro mute", func(t *testing.T) {
		snap := &GameSnapshot{Connected: true, Phase: PhaseIntro, LocalClientID: 1, Players: basePlayers}
		res := Evaluate(snap, 1, parts, mapper, cfg, UserAudioPrefs{}, nil)
		assert.True(t, res[2].Muted)
		assert.Equal(t, "intro", res[2].Reason)
	})

	t.Run("tasks linear distance falloff, pan, and hysteresis", func(t *testing.T) {
		snap := &GameSnapshot{Connected: true, Phase: PhaseTasks, LocalClientID: 1, Players: basePlayers}
		res := Evaluate(snap, 1, parts, mapper, cfg, UserAudioPrefs{}, nil)
		// Near: 0.5 <= MinDistance(1.0) -> 1.0
		assert.False(t, res[2].Muted)
		assert.InDelta(t, 1.0, res[2].Gain, 0.001)
		assert.InDelta(t, 0.1, res[2].Pan, 0.001)

		// Mid: (3 - 1) / (5 - 1) = 0.5 -> gain 0.5, pan 3/5 = 0.6
		assert.Equal(t, uint64(3), res[3].UserID)
		assert.False(t, res[3].Muted)
		assert.InDelta(t, 0.5, res[3].Gain, 0.001)
		assert.InDelta(t, 0.6, res[3].Pan, 0.001)

		// Far: 6.0 >= 5.0 -> muted
		assert.Equal(t, uint64(4), res[4].UserID)
		assert.True(t, res[4].Muted)
		assert.Equal(t, "out_of_range", res[4].Reason)

		// Hysteresis: player 3 moves to 5.1 (within 5.0 + 0.25) while previously unmuted -> stays unmuted with positive gain!
		snapMove := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			Players: []PlayerState{
				basePlayers[0],
				basePlayers[1],
				{ClientID: 3, PlayerID: 2, Name: "Mid", X: 5.1, Y: 0},
				{ClientID: 4, PlayerID: 3, Name: "Far", X: 5.1, Y: 0}, // previously muted -> stays muted at 5.1
			},
		}
		resHyst := Evaluate(snapMove, 1, parts, mapper, cfg, UserAudioPrefs{}, res)
		assert.False(t, resHyst[3].Muted)
		assert.Greater(t, resHyst[3].Gain, float32(0))
		assert.True(t, resHyst[4].Muted)
	})

	t.Run("wall occlusion reduces gain and sets muffle", func(t *testing.T) {
		snap := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			Players: []PlayerState{
				basePlayers[0],
				{ClientID: 2, PlayerID: 1, Name: "WallBlocked", X: 0.5, Y: 0, Occluded: true, OcclusionFactor: 1.0},
			},
		}
		res := Evaluate(snap, 1, []uint64{1, 2}, mapper, cfg, UserAudioPrefs{}, nil)
		assert.False(t, res[2].Muted)
		assert.InDelta(t, 0.25, res[2].Gain, 0.001)
		assert.InDelta(t, 1.0, res[2].MuffleFactor, 0.001)
	})

	t.Run("comms sabotage mutes living players", func(t *testing.T) {
		snap := &GameSnapshot{Connected: true, Phase: PhaseTasks, LocalClientID: 1, CommsSabotaged: true, Players: basePlayers}
		res := Evaluate(snap, 1, parts, mapper, cfg, UserAudioPrefs{}, nil)
		assert.True(t, res[2].Muted)
		assert.Equal(t, "comms", res[2].Reason)
	})

	t.Run("vent mute and hear-in-vent", func(t *testing.T) {
		snapSpeakerVent := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			Players: []PlayerState{
				basePlayers[0],
				{ClientID: 2, PlayerID: 1, Name: "InVent", X: 0.5, Y: 0, InVent: true},
			},
		}
		res := Evaluate(snapSpeakerVent, 1, []uint64{1, 2}, mapper, cfg, UserAudioPrefs{}, nil)
		assert.True(t, res[2].Muted)
		assert.Equal(t, "vent", res[2].Reason)

		snapLocalVent := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			Players: []PlayerState{
				{ClientID: 1, PlayerID: 0, Name: "Local", X: 0, Y: 0, IsLocal: true, InVent: true},
				basePlayers[1],
			},
		}
		res2 := Evaluate(snapLocalVent, 1, []uint64{1, 2}, mapper, cfg, UserAudioPrefs{}, nil)
		assert.True(t, res2[2].Muted)

		cfgHear := cfg
		cfgHear.HearInVent = true
		res3 := Evaluate(snapLocalVent, 1, []uint64{1, 2}, mapper, cfgHear, UserAudioPrefs{}, nil)
		assert.False(t, res3[2].Muted)
		assert.InDelta(t, ventHearGain, res3[2].Gain, 0.001)
		assert.InDelta(t, ventHearMuffle, res3[2].MuffleFactor, 0.001)
	})

	t.Run("security camera asymmetric listening", func(t *testing.T) {
		snap := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			IsWatchingCameras: true,
			ActiveCameras:     []Vec2{{X: 20, Y: 0}},
			Players: []PlayerState{
				{ClientID: 1, PlayerID: 0, Name: "Local", X: 0, Y: 0, IsLocal: true},
				{ClientID: 4, PlayerID: 3, Name: "OnCam", X: 20.5, Y: 0},
			},
		}
		res := Evaluate(snap, 1, []uint64{1, 4}, mapper, cfg, UserAudioPrefs{}, nil)
		assert.False(t, res[4].Muted)
		assert.Equal(t, "camera", res[4].Reason)
		assert.InDelta(t, 0.8, res[4].Gain, 0.001)
		assert.GreaterOrEqual(t, res[4].MuffleFactor, float32(0.3))
	})

	t.Run("ghost and meeting rules + manual mute + individual volume", func(t *testing.T) {
		// Living listener cannot hear dead speaker in Meeting
		snapMeeting := &GameSnapshot{
			Connected: true, Phase: PhaseMeeting, LocalClientID: 1,
			Players: []PlayerState{
				{ClientID: 1, PlayerID: 0, Name: "Local", IsLocal: true, IsDead: false},
				{ClientID: 2, PlayerID: 1, Name: "Alive", IsDead: false},
				{ClientID: 3, PlayerID: 2, Name: "Dead", IsDead: true},
			},
		}
		res := Evaluate(snapMeeting, 1, []uint64{1, 2, 3}, mapper, cfg, UserAudioPrefs{
			ParticipantVolumes: map[uint64]float32{2: 150},
		}, nil)
		assert.Equal(t, uint64(2), res[2].UserID)
		assert.False(t, res[2].Muted)
		assert.InDelta(t, 1.5, res[2].Gain, 0.001)
		assert.Equal(t, uint64(3), res[3].UserID)
		assert.True(t, res[3].Muted)
		assert.Equal(t, "dead", res[3].Reason)

		// Ghost listener hears ghost globally + living at GhostsHearLivingVolume, manual mute overrides
		snapGhostTasks := &GameSnapshot{
			Connected: true, Phase: PhaseTasks, LocalClientID: 1,
			Players: []PlayerState{
				{ClientID: 1, PlayerID: 0, Name: "LocalGhost", X: 0, Y: 0, IsLocal: true, IsDead: true},
				{ClientID: 2, PlayerID: 1, Name: "LivingNear", X: 0.5, Y: 0, IsDead: false},
				{ClientID: 3, PlayerID: 2, Name: "OtherGhost", X: 50, Y: 50, IsDead: true},
				{ClientID: 4, PlayerID: 3, Name: "MutedGhost", X: 0, Y: 0, IsDead: true},
			},
		}
		resGhost := Evaluate(snapGhostTasks, 1, parts, mapper, cfg, UserAudioPrefs{
			LocalMuted: map[uint64]bool{4: true},
		}, nil)
		assert.False(t, resGhost[2].Muted)
		assert.InDelta(t, 0.8, resGhost[2].Gain, 0.001)
		assert.False(t, resGhost[3].Muted)
		assert.True(t, resGhost[3].GhostEffect)
		assert.InDelta(t, 1.0, resGhost[3].Gain, 0.001)
		assert.True(t, resGhost[4].Muted)
		assert.Equal(t, "manual_mute", resGhost[4].Reason)
	})
}

func TestProcessPCM16InPlace(t *testing.T) {
	t.Run("muted returns shouldMute true", func(t *testing.T) {
		samples := []int16{1000, -1000, 1000, -1000}
		state := &UserDSPState{}
		muted := ProcessPCM16InPlace(samples, 2, 48000, ParticipantAudioTarget{Muted: true, Gain: 0}, state)
		assert.True(t, muted)
	})

	t.Run("constant power pan center preserves amplitude", func(t *testing.T) {
		samples := make([]int16, 200)
		for i := 0; i < len(samples); i += 2 {
			samples[i] = 10000
			samples[i+1] = 10000
		}
		state := &UserDSPState{}
		muted := ProcessPCM16InPlace(samples, 2, 48000, ParticipantAudioTarget{Gain: 1.0, Pan: 0.0}, state)
		assert.False(t, muted)
		assert.InDelta(t, 10000, samples[len(samples)-2], 5)
		assert.InDelta(t, 10000, samples[len(samples)-1], 5)
	})

	t.Run("hard right pan silences left channel and boosts right", func(t *testing.T) {
		samples := make([]int16, 200)
		for i := 0; i < len(samples); i += 2 {
			samples[i] = 10000
			samples[i+1] = 10000
		}
		state := &UserDSPState{}
		muted := ProcessPCM16InPlace(samples, 2, 48000, ParticipantAudioTarget{Gain: 1.0, Pan: 1.0}, state)
		assert.False(t, muted)
		assert.InDelta(t, 0, samples[len(samples)-2], 2)
		assert.InDelta(t, int(math.Round(10000*math.Sqrt2)), samples[len(samples)-1], 5)
	})

	t.Run("low-pass filter attenuates high frequency when muffled", func(t *testing.T) {
		samples := make([]int16, 960) // alternating Nyquist-ish high frequency
		for i := 0; i < len(samples); i += 2 {
			val := int16(12000)
			if (i/2)%2 == 1 {
				val = -12000
			}
			samples[i] = val
			samples[i+1] = val
		}
		state := &UserDSPState{}
		ProcessPCM16InPlace(samples, 2, 48000, ParticipantAudioTarget{Gain: 1.0, MuffleFactor: 1.0}, state)
		// High frequency energy should be strongly attenuated
		peak := int16(0)
		for _, s := range samples[len(samples)-100:] {
			if s < 0 {
				s = -s
			}
			if s > peak {
				peak = s
			}
		}
		assert.Less(t, peak, int16(3000))
	})

	t.Run("fade-out block plays before returning mute", func(t *testing.T) {
		state := &UserDSPState{}
		audible := []int16{10000, 10000, 10000, 10000}
		muted := ProcessPCM16InPlace(audible, 2, 48000, ParticipantAudioTarget{Gain: 1.0}, state)
		assert.False(t, muted)

		fadeOut := []int16{10000, 10000, 10000, 10000, 10000, 10000, 10000, 10000}
		muted = ProcessPCM16InPlace(fadeOut, 2, 48000, ParticipantAudioTarget{Muted: true, Gain: 0}, state)
		assert.False(t, muted, "fade-out block must return false so ramp-to-zero samples are played")
		assert.Greater(t, fadeOut[0], int16(0))
		assert.Equal(t, int16(0), fadeOut[len(fadeOut)-1])

		nextMuted := []int16{10000, 10000, 10000, 10000}
		muted = ProcessPCM16InPlace(nextMuted, 2, 48000, ParticipantAudioTarget{Muted: true, Gain: 0}, state)
		assert.True(t, muted, "subsequent block after fade-out must return true")
	})

	t.Run("re-muffling after unmuffled silence has no stale LP state", func(t *testing.T) {
		state := &UserDSPState{}
		loudMuffled := []int16{20000, 20000, 20000, 20000, 20000, 20000, 20000, 20000}
		ProcessPCM16InPlace(loudMuffled, 2, 48000, ParticipantAudioTarget{Gain: 1.0, MuffleFactor: 1.0}, state)

		unmuffled := []int16{10000, 10000, 10000, 10000}
		ProcessPCM16InPlace(unmuffled, 2, 48000, ParticipantAudioTarget{Gain: 1.0, MuffleFactor: 0.0}, state)

		silence := make([]int16, 8)
		ProcessPCM16InPlace(silence, 2, 48000, ParticipantAudioTarget{Gain: 1.0, MuffleFactor: 1.0}, state)
		for i, s := range silence {
			assert.Equal(t, int16(0), s, "sample %d must be zero with no stale LP residue", i)
		}
	})
}

func TestEncodeAndParseMuteList(t *testing.T) {
	// Emits only the intersection with lobby members, deduplicates, sorts deterministically, and respects byte limit.
	encoded := EncodeMuteList([]uint64{300, 100, 200, 100, 400, 500}, []uint64{500, 400, 200}, 7)
	assert.Equal(t, "200,400", encoded)
	parsed := ParseMuteList(encoded)
	assert.True(t, parsed[200])
	assert.True(t, parsed[400])
	assert.False(t, parsed[500])
	assert.False(t, parsed[100])
	assert.False(t, parsed[300])
	assert.Empty(t, EncodeMuteList([]uint64{100, 300}, []uint64{999}, 100))
	assert.Empty(t, EncodeMuteList([]uint64{100}, nil, 100))
	assert.Empty(t, EncodeMuteList(nil, []uint64{1}, 100))
	assert.Nil(t, ParseMuteList("  , bad, 0 "))
}

func TestEvaluateBiDirectionalBlockMuting(t *testing.T) {
	snap := &GameSnapshot{
		Version:   2,
		Connected: true,
		LobbyCode: "BLK001",
		Phase:     PhaseLobby,
	}
	targets := evaluate(
		snap,
		100,
		[]uint64{100, 200, 300, 400},
		NewPlayerMapper(),
		DefaultRoomConfig(),
		UserAudioPrefs{},
		nil,
		true,
		map[uint64]bool{200: true},
		map[uint64]bool{300: true},
	)
	assert.True(t, targets[200].Muted)
	assert.Equal(t, "blocked", targets[200].Reason)
	assert.True(t, targets[300].Muted)
	assert.Equal(t, "blocked_remote", targets[300].Reason)
	assert.False(t, targets[400].Muted)
}
