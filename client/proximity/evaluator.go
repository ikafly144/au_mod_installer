package proximity

import "math"

const (
	hysteresisMargin float32 = 0.25
	ventHearGain     float32 = 0.35
	ventHearMuffle   float32 = 0.70
	cameraMuffle     float32 = 0.30
)

// Evaluate computes per-participant audio targets given the current Among Us snapshot,
// Discord lobby voice participants, player linkage, host room rules, and local preferences.
// When snapshot is nil or disconnected, it falls back to lobby-wide voice (legacy LobbyUtils compatibility).
func Evaluate(
	snapshot *GameSnapshot,
	localDiscordID uint64,
	voiceParticipants []uint64,
	mapper *PlayerMapper,
	cfg RoomConfig,
	prefs UserAudioPrefs,
	prev map[uint64]ParticipantAudioTarget,
) map[uint64]ParticipantAudioTarget {
	return evaluate(snapshot, localDiscordID, voiceParticipants, mapper, cfg, prefs, prev, true, nil, nil)
}

func evaluate(
	snapshot *GameSnapshot,
	localDiscordID uint64,
	voiceParticipants []uint64,
	mapper *PlayerMapper,
	cfg RoomConfig,
	prefs UserAudioPrefs,
	prev map[uint64]ParticipantAudioTarget,
	allowLegacyFallback bool,
	blockedByLocal map[uint64]bool,
	blockedByRemote map[uint64]bool,
) map[uint64]ParticipantAudioTarget {
	cfg = cfg.Sanitize()
	targets := make(map[uint64]ParticipantAudioTarget, len(voiceParticipants))

	var linked map[uint64]*PlayerState
	var localPlayer *PlayerState
	if snapshot != nil && mapper != nil {
		linked, _ = mapper.Resolve(snapshot.Players)
		localPlayer = findLocalPlayer(snapshot, localDiscordID, linked)
	}

	for _, uid := range voiceParticipants {
		if uid == 0 || uid == localDiscordID {
			continue
		}

		// 0. Bi-directional block mute always takes highest precedence.
		if blockedByLocal[uid] {
			targets[uid] = ParticipantAudioTarget{
				UserID:   uid,
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "blocked",
			}
			continue
		}
		if blockedByRemote[uid] {
			targets[uid] = ParticipantAudioTarget{
				UserID:   uid,
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "blocked_remote",
			}
			continue
		}

		// 1. Manual local mute always takes precedence.
		if prefs.LocalMuted != nil && prefs.LocalMuted[uid] {
			targets[uid] = ParticipantAudioTarget{
				UserID:   uid,
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "manual_mute",
			}
			continue
		}

		userScale := userVolumeScale(prefs, uid)

		// 2. No active IPC v2 snapshot: allow lobby-wide fallback only for confirmed legacy LobbyUtils.
		if snapshot == nil || !snapshot.Connected {
			if allowLegacyFallback {
				targets[uid] = applyUserScale(ParticipantAudioTarget{
					UserID:   uid,
					Gain:     1.0,
					Muted:    false,
					Distance: -1,
					Reason:   "fallback",
				}, userScale)
			} else {
				targets[uid] = ParticipantAudioTarget{
					UserID:   uid,
					Gain:     0,
					Muted:    true,
					Distance: -1,
					Reason:   "ipc_stale",
				}
			}
			continue
		}

		// 3. Phase-level global rules before player linkage checks.
		switch snapshot.Phase {
		case PhaseMenu, PhaseLobby, "":
			targets[uid] = applyUserScale(ParticipantAudioTarget{
				UserID:   uid,
				Gain:     1.0,
				Muted:    false,
				Distance: -1,
				Reason:   "lobby",
			}, userScale)
			continue
		case PhaseIntro:
			if cfg.MuteDuringIntro {
				targets[uid] = ParticipantAudioTarget{
					UserID:   uid,
					Gain:     0,
					Muted:    true,
					Distance: -1,
					Reason:   "intro",
				}
			} else {
				targets[uid] = applyUserScale(ParticipantAudioTarget{
					UserID:   uid,
					Gain:     1.0,
					Muted:    false,
					Distance: -1,
					Reason:   "lobby",
				}, userScale)
			}
			continue
		}

		speaker := linked[uid]
		if speaker == nil || localPlayer == nil {
			// In meetings, allow unlinked participants so nobody is accidentally silenced during discussion.
			if snapshot.Phase == PhaseMeeting || snapshot.Phase == PhaseExile {
				targets[uid] = applyUserScale(ParticipantAudioTarget{
					UserID:   uid,
					Gain:     1.0,
					Muted:    false,
					Distance: -1,
					Reason:   "unlinked",
				}, userScale)
			} else {
				targets[uid] = ParticipantAudioTarget{
					UserID:   uid,
					Gain:     0,
					Muted:    true,
					Distance: -1,
					Reason:   "unlinked",
				}
			}
			continue
		}

		if speaker.Disconnected {
			targets[uid] = ParticipantAudioTarget{
				UserID:   uid,
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "dead",
			}
			continue
		}

		// 4. Meeting & Exile phases.
		if snapshot.Phase == PhaseMeeting || snapshot.Phase == PhaseExile {
			t := applyUserScale(evaluateMeeting(localPlayer, speaker, cfg), userScale)
			t.UserID = uid
			targets[uid] = t
			continue
		}

		// 5. Tasks phase (full proximity + advanced Among Us rules).
		var prevTarget *ParticipantAudioTarget
		if prev != nil {
			if pt, ok := prev[uid]; ok {
				prevTarget = &pt
			}
		}
		t := applyUserScale(evaluateTasks(snapshot, localPlayer, speaker, cfg, prevTarget), userScale)
		t.UserID = uid
		targets[uid] = t
	}

	return targets
}

func evaluateMeeting(localPlayer, speaker *PlayerState, cfg RoomConfig) ParticipantAudioTarget {
	if !localPlayer.IsDead {
		if speaker.IsDead {
			return ParticipantAudioTarget{
				UserID:   0,
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "dead",
			}
		}
		return ParticipantAudioTarget{
			Gain:     1.0,
			Muted:    false,
			Distance: -1,
			Reason:   "meeting",
		}
	}

	// Local listener is a ghost.
	if speaker.IsDead {
		return ParticipantAudioTarget{
			Gain:        1.0,
			Muted:       false,
			GhostEffect: true,
			Distance:    -1,
			Reason:      "ghost",
		}
	}
	if !cfg.GhostsHearLiving {
		return ParticipantAudioTarget{
			Gain:     0,
			Muted:    true,
			Distance: -1,
			Reason:   "dead",
		}
	}
	return ParticipantAudioTarget{
		Gain:     cfg.GhostsHearLivingVolume,
		Muted:    cfg.GhostsHearLivingVolume <= 0,
		Distance: -1,
		Reason:   "meeting",
	}
}

func evaluateTasks(
	snapshot *GameSnapshot,
	localPlayer *PlayerState,
	speaker *PlayerState,
	cfg RoomConfig,
	prev *ParticipantAudioTarget,
) ParticipantAudioTarget {
	// Living listener never hears ghosts.
	if !localPlayer.IsDead && speaker.IsDead {
		return ParticipantAudioTarget{
			Gain:     0,
			Muted:    true,
			Distance: -1,
			Reason:   "dead",
		}
	}

	// Ghost-to-ghost: always global ghost chat.
	if localPlayer.IsDead && speaker.IsDead {
		return ParticipantAudioTarget{
			Gain:        1.0,
			Muted:       false,
			GhostEffect: true,
			Distance:    -1,
			Reason:      "ghost",
		}
	}

	// Ghost listening to living speaker.
	if localPlayer.IsDead && !speaker.IsDead {
		if !cfg.GhostsHearLiving {
			return ParticipantAudioTarget{
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "dead",
			}
		}
		if !cfg.GhostsHearLivingProximity {
			return ParticipantAudioTarget{
				Gain:     cfg.GhostsHearLivingVolume,
				Muted:    cfg.GhostsHearLivingVolume <= 0,
				Distance: -1,
				Reason:   "ghost",
			}
		}
		dist := distance2D(localPlayer.X, localPlayer.Y, speaker.X, speaker.Y)
		cutoff := cfg.MaxDistance
		if prev != nil && !prev.Muted {
			cutoff += hysteresisMargin
		}
		gain := distanceGain(dist, cfg, cutoff)
		if gain <= 0 {
			return ParticipantAudioTarget{
				Gain:     0,
				Muted:    true,
				Distance: dist,
				Reason:   "out_of_range",
			}
		}
		return ParticipantAudioTarget{
			Gain:     gain * cfg.GhostsHearLivingVolume,
			Pan:      computePan(localPlayer.X, speaker.X, cfg.MaxDistance),
			Muted:    false,
			Distance: dist,
			Reason:   "proximity",
		}
	}

	// Living listener <-> Living speaker.
	if snapshot.CommsSabotaged && cfg.DisableVoiceOnComms {
		return ParticipantAudioTarget{
			Gain:     0,
			Muted:    true,
			Distance: -1,
			Reason:   "comms",
		}
	}

	// Vent rules.
	ventMuffle := float32(0)
	ventScale := float32(1.0)
	if speaker.InVent && cfg.MuteInVent {
		return ParticipantAudioTarget{
			Gain:     0,
			Muted:    true,
			Distance: -1,
			Reason:   "vent",
		}
	}
	if localPlayer.InVent && !speaker.InVent {
		if !cfg.HearInVent {
			return ParticipantAudioTarget{
				Gain:     0,
				Muted:    true,
				Distance: -1,
				Reason:   "vent",
			}
		}
		ventScale = ventHearGain
		ventMuffle = ventHearMuffle
	}

	// Direct proximity calculation with hysteresis.
	directDist := distance2D(localPlayer.X, localPlayer.Y, speaker.X, speaker.Y)
	cutoff := cfg.MaxDistance
	if prev != nil && !prev.Muted {
		cutoff += hysteresisMargin
	}
	directGain := distanceGain(directDist, cfg, cutoff)
	directMuffle := ventMuffle
	if directGain > 0 && cfg.WallsBlockAudio && speaker.Occluded {
		occ := clampFloat32(speaker.OcclusionFactor, 0, 1)
		if occ == 0 {
			occ = 1.0
		}
		directGain *= 1.0 - occ*cfg.WallAttenuation
		if occ > directMuffle {
			directMuffle = occ
		}
	}
	directGain *= ventScale

	bestGain := directGain
	bestPan := computePan(localPlayer.X, speaker.X, cfg.MaxDistance)
	bestMuffle := directMuffle
	bestDist := directDist
	bestReason := "proximity"
	if bestGain <= 0 {
		bestReason = "out_of_range"
	}

	// Asymmetric security camera listening (only for living listener actively watching cameras).
	if cfg.HearThroughCameras && snapshot.IsWatchingCameras && !localPlayer.InVent && (!speaker.InVent || !cfg.MuteInVent) && len(snapshot.ActiveCameras) > 0 {
		for _, cam := range snapshot.ActiveCameras {
			camDist := distance2D(cam.X, cam.Y, speaker.X, speaker.Y)
			camGain := distanceGain(camDist, cfg, cfg.MaxDistance) * cfg.CameraVolumeScale
			if camGain > bestGain {
				bestGain = camGain
				bestPan = computePan(cam.X, speaker.X, cfg.MaxDistance)
				bestMuffle = maxFloat32(ventMuffle, cameraMuffle)
				bestDist = camDist
				bestReason = "camera"
			}
		}
	}

	if bestGain <= 0.0005 {
		return ParticipantAudioTarget{
			Gain:     0,
			Muted:    true,
			Distance: bestDist,
			Reason:   bestReason,
		}
	}

	return ParticipantAudioTarget{
		Gain:         bestGain,
		Pan:          bestPan,
		Muted:        false,
		MuffleFactor: bestMuffle,
		Distance:     bestDist,
		Reason:       bestReason,
	}
}

func findLocalPlayer(snapshot *GameSnapshot, localDiscordID uint64, linked map[uint64]*PlayerState) *PlayerState {
	if p := linked[localDiscordID]; p != nil {
		return p
	}
	for i := range snapshot.Players {
		p := &snapshot.Players[i]
		if p.IsLocal {
			return p
		}
		if snapshot.LocalClientID > 0 && p.ClientID == snapshot.LocalClientID {
			return p
		}
		if snapshot.LocalPlayerID >= 0 && p.PlayerID == snapshot.LocalPlayerID && snapshot.LocalPlayerID != 0 {
			return p
		}
	}
	return nil
}

func distance2D(ax, ay, bx, by float32) float32 {
	dx := float64(ax - bx)
	dy := float64(ay - by)
	return float32(math.Hypot(dx, dy))
}

func distanceGain(dist float32, cfg RoomConfig, cutoff float32) float32 {
	if dist >= cutoff {
		return 0
	}
	if dist <= cfg.MinDistance {
		return 1.0
	}
	effectiveMax := cutoff
	if effectiveMax < cfg.MaxDistance {
		effectiveMax = cfg.MaxDistance
	}
	denom := effectiveMax - cfg.MinDistance
	if denom <= 0.001 {
		return 0
	}
	t := clampFloat32((dist-cfg.MinDistance)/denom, 0, 1)
	if cfg.FalloffCurve == FalloffLinear {
		return 1.0 - t
	}
	return float32(math.Pow(float64(1.0-t), float64(cfg.RolloffFactor)))
}

func computePan(listenerX, speakerX, maxDist float32) float32 {
	if maxDist <= 0.001 {
		return 0
	}
	return clampFloat32((speakerX-listenerX)/maxDist, -1.0, 1.0)
}

func userVolumeScale(prefs UserAudioPrefs, uid uint64) float32 {
	if prefs.ParticipantVolumes == nil {
		return 1.0
	}
	pct, ok := prefs.ParticipantVolumes[uid]
	if !ok {
		return 1.0
	}
	return clampFloat32(pct/100.0, 0, 2.0)
}

func applyUserScale(target ParticipantAudioTarget, scale float32) ParticipantAudioTarget {
	if target.Muted {
		return target
	}
	target.Gain = clampFloat32(target.Gain*scale, 0, 2.0)
	if target.Gain <= 0.0005 {
		target.Gain = 0
		target.Muted = true
	}
	return target
}

func maxFloat32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
