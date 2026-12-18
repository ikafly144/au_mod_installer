package discord

import (
	"fmt"
	"log/slog"
	"maps"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/client/proximity"
)

const volumeDeadbandPercent = float32(1.5)

var _ proximity.VoiceBackend = (*VoiceManager)(nil)

type appliedTargetState struct {
	volumePct float32
	muted     bool
}

// VoiceManager implements proximity.VoiceBackend over Discord Social SDK Call APIs.
// It supports both Phase 1 (Call.SetParticipantVolume / SetLocalMute) and
// Phase 2 (StartCallWithAudioCallbacks with in-place stereo panning & DSP filters).
type VoiceManager struct {
	client *discord.Client

	mu                 sync.Mutex
	activeCall         *discord.Call
	activeLobbyID      uint64
	activeMode         proximity.SpatialMode
	status             proximity.VoiceCallStatus
	selfMute           bool
	selfDeaf           bool
	inputMode          proximity.AudioInputMode
	pttActive          bool
	pttReleaseDelayMs  uint32
	vadAuto            bool
	vadThresholdDB     float32
	speakingUsers      map[uint64]bool
	appliedTargets     map[uint64]appliedTargetState
	stateChangedCbs    map[int]func()
	nextStateChangedID int

	// Lock-free Phase 2 audio thread state
	dspTargets atomic.Pointer[map[uint64]proximity.ParticipantAudioTarget]
	dspStates  sync.Map // uint64 -> *proximity.UserDSPState
}

func newVoiceManager(client *discord.Client) *VoiceManager {
	emptyTargets := make(map[uint64]proximity.ParticipantAudioTarget)
	vm := &VoiceManager{
		client:            client,
		status:            proximity.CallStatusDisconnected,
		inputMode:         proximity.InputModeVAD,
		pttReleaseDelayMs: 100,
		vadAuto:           true,
		vadThresholdDB:    -50,
		speakingUsers:     make(map[uint64]bool),
		appliedTargets:    make(map[uint64]appliedTargetState),
		stateChangedCbs:   make(map[int]func()),
	}
	vm.dspTargets.Store(&emptyTargets)
	return vm
}

func (v *VoiceManager) StartCall(lobbyID uint64, mode proximity.SpatialMode) error {
	if v.client == nil {
		return ErrVoiceCallFailed
	}
	if mode != proximity.SpatialModeStereoDSP {
		mode = proximity.SpatialModeVolumeOnly
	}

	v.mu.Lock()
	if v.activeCall != nil && v.activeLobbyID == lobbyID && v.activeMode == mode {
		v.mu.Unlock()
		return nil
	}
	oldCall := v.activeCall
	oldLobby := v.activeLobbyID
	v.activeCall = nil
	v.activeLobbyID = 0
	v.speakingUsers = make(map[uint64]bool)
	v.appliedTargets = make(map[uint64]appliedTargetState)
	v.mu.Unlock()

	if oldCall != nil && oldLobby != 0 {
		v.client.EndCall(oldLobby, func() {
			oldCall.Drop()
		})
	}

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	var call discord.Call
	var ok bool
	if mode == proximity.SpatialModeStereoDSP {
		receivedCb := func(userId uint64, data *int16, samplesPerChannel uint64, sampleRate int32, channels uint64, outShouldMute *bool) {
			if data == nil || samplesPerChannel == 0 || channels == 0 {
				return
			}
			targetsPtr := v.dspTargets.Load()
			if targetsPtr == nil {
				return
			}
			target, found := (*targetsPtr)[userId]
			if !found {
				return
			}
			stateAny, ok := v.dspStates.Load(userId)
			if !ok {
				stateAny, _ = v.dspStates.LoadOrStore(userId, &proximity.UserDSPState{})
			}
			totalSamples := int(samplesPerChannel * channels)
			samples := unsafe.Slice(data, totalSamples)
			shouldMute := proximity.ProcessPCM16InPlace(samples, int(channels), int(sampleRate), target, stateAny.(*proximity.UserDSPState))
			if shouldMute && outShouldMute != nil {
				*outShouldMute = true
			}
		}
		call, ok = v.client.StartCallWithAudioCallbacks(lobbyID, receivedCb, nil)
	} else {
		call, ok = v.client.StartCall(lobbyID)
	}

	if !ok {
		return fmt.Errorf("%w: failed to start call for lobby %d", ErrVoiceCallFailed, lobbyID)
	}

	call.SetStatusChangedCallback(func(status discord.CallStatus, callErr discord.CallError, detail int32) {
		slog.Info("Voice call status changed", "lobbyID", lobbyID, "status", status, "error", callErr, "detail", detail)
		v.mu.Lock()
		v.status = mapCallStatus(status)
		v.mu.Unlock()
		v.notifyStateChanged()
	})
	call.SetSpeakingStatusChangedCallback(func(userID uint64, speaking bool) {
		v.mu.Lock()
		if speaking {
			v.speakingUsers[userID] = true
		} else {
			delete(v.speakingUsers, userID)
		}
		v.mu.Unlock()
		v.notifyStateChanged()
	})
	call.SetParticipantChangedCallback(func(_ uint64, _ bool) {
		v.notifyStateChanged()
	})
	call.SetOnVoiceStateChangedCallback(func(_ uint64) {
		v.notifyStateChanged()
	})

	v.mu.Lock()
	callPtr := new(discord.Call)
	*callPtr = call
	v.activeCall = callPtr
	v.activeLobbyID = lobbyID
	v.activeMode = mode
	v.status = mapCallStatus(callPtr.GetStatus())
	selfMute := v.selfMute
	selfDeaf := v.selfDeaf
	inputMode := v.inputMode
	pttActive := v.pttActive
	pttDelay := v.pttReleaseDelayMs
	vadAuto := v.vadAuto
	vadThresh := v.vadThresholdDB
	v.mu.Unlock()

	// Apply saved input/mute state to the new call.
	callPtr.SetSelfMute(selfMute)
	callPtr.SetSelfDeaf(selfDeaf)
	if inputMode == proximity.InputModePTT {
		callPtr.SetAudioMode(discord.AudioModeTypeMODEPTT)
		callPtr.SetPTTReleaseDelay(pttDelay)
		callPtr.SetPTTActive(pttActive)
	} else {
		callPtr.SetAudioMode(discord.AudioModeTypeMODEVAD)
		callPtr.SetVADThreshold(vadAuto, vadThresh)
	}

	v.notifyStateChanged()
	return nil
}

func (v *VoiceManager) EndCall(lobbyID uint64) error {
	v.mu.Lock()
	if lobbyID == 0 {
		lobbyID = v.activeLobbyID
	}
	var call *discord.Call
	if v.activeLobbyID == lobbyID || lobbyID == 0 {
		call = v.activeCall
		v.activeCall = nil
		v.activeLobbyID = 0
		v.status = proximity.CallStatusDisconnected
		v.speakingUsers = make(map[uint64]bool)
		v.appliedTargets = make(map[uint64]appliedTargetState)
	}
	v.mu.Unlock()

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	if v.client != nil && lobbyID != 0 {
		v.client.EndCall(lobbyID, func() {
			if call != nil {
				call.Drop()
			}
			v.notifyStateChanged()
		})
	} else if call != nil {
		call.Drop()
	}
	v.notifyStateChanged()
	return nil
}

// EndAllCalls terminates any active calls cleanly (used on app shutdown).
func (v *VoiceManager) EndAllCalls() {
	v.mu.Lock()
	call := v.activeCall
	v.activeCall = nil
	v.activeLobbyID = 0
	v.status = proximity.CallStatusDisconnected
	v.speakingUsers = make(map[uint64]bool)
	v.appliedTargets = make(map[uint64]appliedTargetState)
	v.mu.Unlock()

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	if v.client != nil {
		v.client.EndCalls(func() {
			if call != nil {
				call.Drop()
			}
		})
	} else if call != nil {
		call.Drop()
	}
}

func (v *VoiceManager) GetCallStatus() proximity.VoiceCallStatus {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeCall != nil {
		return mapCallStatus(v.activeCall.GetStatus())
	}
	return v.status
}

func (v *VoiceManager) ApplyTargets(targets map[uint64]proximity.ParticipantAudioTarget) {
	v.mu.Lock()
	call := v.activeCall
	mode := v.activeMode
	if call == nil {
		v.mu.Unlock()
		return
	}

	if mode == proximity.SpatialModeStereoDSP {
		snapshot := make(map[uint64]proximity.ParticipantAudioTarget, len(targets))
		maps.Copy(snapshot, targets)
		v.dspTargets.Store(&snapshot)

		// Sync only hard mute changes to SDK; gain & panning run inside audio callback.
		for uid, target := range targets {
			prev, hasPrev := v.appliedTargets[uid]
			if !hasPrev || prev.muted != target.Muted {
				call.SetLocalMute(uid, target.Muted)
				v.appliedTargets[uid] = appliedTargetState{volumePct: 100, muted: target.Muted}
			}
		}
		v.mu.Unlock()
		return
	}

	// Phase 1: SetParticipantVolume + SetLocalMute with deadband diffing.
	for uid, target := range targets {
		volPct := target.Gain * 100.0
		if volPct < 0 {
			volPct = 0
		} else if volPct > 200 {
			volPct = 200
		}
		if target.Muted {
			volPct = 0
		}

		prev, hasPrev := v.appliedTargets[uid]
		if !hasPrev || prev.muted != target.Muted {
			call.SetLocalMute(uid, target.Muted)
		}
		if !hasPrev ||
			math.Abs(float64(prev.volumePct-volPct)) >= float64(volumeDeadbandPercent) ||
			(volPct == 0 && prev.volumePct != 0) ||
			(volPct > 0 && prev.volumePct == 0) {
			call.SetParticipantVolume(uid, volPct)
			v.appliedTargets[uid] = appliedTargetState{volumePct: volPct, muted: target.Muted}
		} else if prev.muted != target.Muted {
			prev.muted = target.Muted
			v.appliedTargets[uid] = prev
		}
	}
	v.mu.Unlock()
}

func (v *VoiceManager) SetSelfMute(muted bool) {
	v.mu.Lock()
	v.selfMute = muted
	call := v.activeCall
	v.mu.Unlock()

	if call != nil {
		call.SetSelfMute(muted)
	}
	if v.client != nil {
		v.client.SetSelfMuteAll(muted)
	}
	v.notifyStateChanged()
}

func (v *VoiceManager) SetSelfDeaf(deafened bool) {
	v.mu.Lock()
	v.selfDeaf = deafened
	call := v.activeCall
	v.mu.Unlock()

	if call != nil {
		call.SetSelfDeaf(deafened)
	}
	if v.client != nil {
		v.client.SetSelfDeafAll(deafened)
	}
	v.notifyStateChanged()
}

func (v *VoiceManager) GetSelfMute() bool {
	v.mu.Lock()
	call := v.activeCall
	fallback := v.selfMute
	v.mu.Unlock()
	if call != nil {
		return call.GetSelfMute()
	}
	return fallback
}

func (v *VoiceManager) GetSelfDeaf() bool {
	v.mu.Lock()
	call := v.activeCall
	fallback := v.selfDeaf
	v.mu.Unlock()
	if call != nil {
		return call.GetSelfDeaf()
	}
	return fallback
}

func (v *VoiceManager) SetAudioMode(mode proximity.AudioInputMode) {
	if mode != proximity.InputModePTT {
		mode = proximity.InputModeVAD
	}
	v.mu.Lock()
	v.inputMode = mode
	call := v.activeCall
	pttDelay := v.pttReleaseDelayMs
	vadAuto := v.vadAuto
	vadThresh := v.vadThresholdDB
	v.mu.Unlock()

	if call != nil {
		if mode == proximity.InputModePTT {
			call.SetAudioMode(discord.AudioModeTypeMODEPTT)
			call.SetPTTReleaseDelay(pttDelay)
		} else {
			call.SetAudioMode(discord.AudioModeTypeMODEVAD)
			call.SetVADThreshold(vadAuto, vadThresh)
		}
	}
}

func (v *VoiceManager) SetPTTActive(active bool) {
	v.mu.Lock()
	v.pttActive = active
	call := v.activeCall
	mode := v.inputMode
	v.mu.Unlock()

	if call != nil && mode == proximity.InputModePTT {
		call.SetPTTActive(active)
	}
}

func (v *VoiceManager) SetPTTReleaseDelay(ms uint32) {
	v.mu.Lock()
	v.pttReleaseDelayMs = ms
	call := v.activeCall
	mode := v.inputMode
	v.mu.Unlock()

	if call != nil && mode == proximity.InputModePTT {
		call.SetPTTReleaseDelay(ms)
	}
}

func (v *VoiceManager) SetVADThreshold(auto bool, thresholdDB float32) {
	v.mu.Lock()
	v.vadAuto = auto
	v.vadThresholdDB = thresholdDB
	call := v.activeCall
	mode := v.inputMode
	v.mu.Unlock()

	if call != nil && mode == proximity.InputModeVAD {
		call.SetVADThreshold(auto, thresholdDB)
	}
}

func (v *VoiceManager) GetSpeakingUsers() map[uint64]bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[uint64]bool, len(v.speakingUsers))
	maps.Copy(out, v.speakingUsers)
	return out
}

func (v *VoiceManager) AddCallStateChangedCallback(cb func()) int {
	if cb == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.nextStateChangedID++
	id := v.nextStateChangedID
	v.stateChangedCbs[id] = cb
	return id
}

func (v *VoiceManager) RemoveCallStateChangedCallback(id int) {
	if id == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.stateChangedCbs, id)
}

func (v *VoiceManager) notifyStateChanged() {
	v.mu.Lock()
	cbs := make([]func(), 0, len(v.stateChangedCbs))
	for _, cb := range v.stateChangedCbs {
		cbs = append(cbs, cb)
	}
	v.mu.Unlock()
	for _, cb := range cbs {
		cb()
	}
}

func mapCallStatus(s discord.CallStatus) proximity.VoiceCallStatus {
	switch s {
	case discord.CallStatusJoining:
		return proximity.CallStatusJoining
	case discord.CallStatusConnecting, discord.CallStatusSignalingConnected:
		return proximity.CallStatusConnecting
	case discord.CallStatusConnected:
		return proximity.CallStatusConnected
	case discord.CallStatusReconnecting:
		return proximity.CallStatusReconnecting
	default:
		return proximity.CallStatusDisconnected
	}
}
