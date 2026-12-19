package proximity

import "math"

// UserDSPState keeps per-participant filter & smoothing history across consecutive PCM frames.
// It is owned by the real-time audio callback thread for each remote user.
type UserDSPState struct {
	Initialized bool
	LPActive    bool
	PrevGain    float32
	PrevPan     float32
	LPL         float32
	LPR         float32
}

// ProcessPCM16InPlace applies smooth distance attenuation, optional low-pass muffling,
// and constant-power stereo panning directly to interleaved 16-bit PCM samples.
// Returns true if Discord should mute playback (zero output).
func ProcessPCM16InPlace(samples []int16, channels int, sampleRate int, target ParticipantAudioTarget, state *UserDSPState) bool {
	if len(samples) == 0 || channels <= 0 {
		return target.Muted || target.Gain <= 0.0005
	}
	if state == nil {
		var tmp UserDSPState
		state = &tmp
	}
	if target.Muted && (!state.Initialized || state.PrevGain <= 0.0005) {
		state.PrevGain = 0
		state.LPActive = false
		state.Initialized = true
		return true
	}

	frames := len(samples) / channels
	if frames == 0 {
		return false
	}

	targetGain := target.Gain
	if target.Muted {
		targetGain = 0
	}
	targetGain = clampFloat32(targetGain, 0, 2.0)
	targetPan := clampFloat32(target.Pan, -1.0, 1.0)
	muffle := clampFloat32(target.MuffleFactor, 0, 1.0)

	if !state.Initialized {
		state.PrevGain = targetGain
		state.PrevPan = targetPan
		state.Initialized = true
	}

	startGain := state.PrevGain
	startPan := state.PrevPan
	invFrames := float32(1.0) / float32(frames)

	// One-pole low-pass coefficient when muffled (interpolated 16kHz -> 700Hz).
	useLP := muffle > 0.01 && sampleRate > 0
	var alpha float32 = 1.0
	if useLP {
		cutoffHz := 16000.0 * math.Pow(700.0/16000.0, float64(muffle))
		rc := 1.0 / (2.0 * math.Pi * cutoffHz)
		dt := 1.0 / float64(sampleRate)
		alpha = float32(dt / (rc + dt))
	} else {
		state.LPActive = false
	}

	switch channels {
	case 1:
		for f := 0; f < frames; f++ {
			t := float32(f+1) * invFrames
			g := startGain + (targetGain-startGain)*t
			s := float32(samples[f])
			if useLP {
				if !state.LPActive {
					state.LPL = s
					state.LPActive = true
				} else {
					state.LPL += alpha * (s - state.LPL)
					s = state.LPL
				}
			}
			samples[f] = clampInt16(s * g)
		}
	case 2:
		for f := 0; f < frames; f++ {
			t := float32(f+1) * invFrames
			g := startGain + (targetGain-startGain)*t
			p := startPan + (targetPan-startPan)*t
			angle := (float64(p) + 1.0) * (math.Pi / 4.0)
			gainL := g * float32(math.Cos(angle)*math.Sqrt2)
			gainR := g * float32(math.Sin(angle)*math.Sqrt2)

			idx := f * 2
			sL := float32(samples[idx])
			sR := float32(samples[idx+1])
			if useLP {
				if !state.LPActive {
					state.LPL = sL
					state.LPR = sR
					state.LPActive = true
				} else {
					state.LPL += alpha * (sL - state.LPL)
					state.LPR += alpha * (sR - state.LPR)
					sL = state.LPL
					sR = state.LPR
				}
			}
			samples[idx] = clampInt16(sL * gainL)
			samples[idx+1] = clampInt16(sR * gainR)
		}
	default:
		for f := 0; f < frames; f++ {
			t := float32(f+1) * invFrames
			g := startGain + (targetGain-startGain)*t
			base := f * channels
			for c := 0; c < channels; c++ {
				samples[base+c] = clampInt16(float32(samples[base+c]) * g)
			}
		}
	}

	state.PrevGain = targetGain
	state.PrevPan = targetPan
	// Return false so any fade-out samples written into this block are played;
	// subsequent muted blocks hit the early return above and return true.
	return false
}

func clampInt16(v float32) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}
