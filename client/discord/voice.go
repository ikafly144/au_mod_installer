package discord

import (
	"fmt"
	"log/slog"
	"maps"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/client/proximity"
)

const (
	volumeDeadbandPercent = float32(1.5)
	endCallWaitTimeout    = 2 * time.Second
)

var (
	_ proximity.VoiceBackend             = (*VoiceManager)(nil)
	_ proximity.VoiceDiagnosticsProvider = (*VoiceManager)(nil)
)

type appliedTargetState struct {
	volumePct float32
	muted     bool
}

// VoiceManager implements proximity.VoiceBackend over Discord Social SDK Call APIs.
// It supports both Phase 1 (Call.SetParticipantVolume / SetLocalMute) and
// Phase 2 (StartCallWithAudioCallbacks with in-place stereo panning & DSP filters).
type VoiceManager struct {
	client *discord.Client

	mu                  sync.Mutex
	activeCall          *discord.Call
	activeLobbyID       uint64
	activeMode          proximity.SpatialMode
	status              proximity.VoiceCallStatus
	rawStatus           discord.CallStatus
	lastCallError       discord.CallError
	lastCallErrorStr    string
	lastCallErrorDetail int32
	lastErrorText       string
	selfMute            bool
	selfDeaf            bool
	inputMode           proximity.AudioInputMode
	pttActive           bool
	pttReleaseDelayMs   uint32
	vadAuto             bool
	vadThresholdDB      float32
	speakingUsers       map[uint64]bool
	appliedTargets      map[uint64]appliedTargetState
	stateChangedCbs     map[int]func()
	nextStateChangedID  int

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
		done := make(chan struct{}, 1)
		v.client.EndCall(oldLobby, func() {
			oldCall.Drop()
			select {
			case done <- struct{}{}:
			default:
			}
		})
		select {
		case <-done:
		case <-time.After(endCallWaitTimeout):
			slog.Warn("Timed out waiting for previous voice call to end before starting new call", "oldLobbyID", oldLobby, "newLobbyID", lobbyID)
		}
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
		err := fmt.Errorf("%w: failed to start call for lobby %d", ErrVoiceCallFailed, lobbyID)
		v.mu.Lock()
		v.lastErrorText = err.Error()
		v.mu.Unlock()
		return err
	}

	call.SetStatusChangedCallback(func(status discord.CallStatus, callErr discord.CallError, detail int32) {
		errStr := ""
		if callErr != discord.CallErrorNone {
			errStr = discord.CallErrorToString(callErr)
		}
		if callErr != discord.CallErrorNone || status == discord.CallStatusDisconnected {
			slog.Warn("Voice call status changed", "lobbyID", lobbyID, "status", status, "error", callErr, "errorStr", errStr, "detail", detail)
		} else {
			slog.Info("Voice call status changed", "lobbyID", lobbyID, "status", status, "error", callErr, "detail", detail)
		}
		v.mu.Lock()
		v.rawStatus = status
		v.status = mapCallStatus(status)
		v.lastCallError = callErr
		v.lastCallErrorStr = errStr
		v.lastCallErrorDetail = detail
		if callErr != discord.CallErrorNone {
			v.lastErrorText = fmt.Sprintf("call error: %s (detail=%d)", errStr, detail)
		}
		if status == discord.CallStatusConnected {
			v.lastCallError = discord.CallErrorNone
			v.lastCallErrorStr = ""
			v.lastCallErrorDetail = 0
			v.lastErrorText = ""
			v.appliedTargets = make(map[uint64]appliedTargetState)
			if v.activeCall != nil && v.activeLobbyID == lobbyID {
				applyCallAudioStateLocked(v.activeCall, v.selfMute, v.selfDeaf, v.inputMode, v.pttActive, v.pttReleaseDelayMs, v.vadAuto, v.vadThresholdDB)
			}
		}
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
	v.rawStatus = callPtr.GetStatus()
	v.status = mapCallStatus(v.rawStatus)
	v.lastCallError = discord.CallErrorNone
	v.lastCallErrorStr = ""
	v.lastCallErrorDetail = 0
	v.lastErrorText = ""
	// Apply saved input/mute state to the new call while holding v.mu so it cannot race with EndCall/Drop.
	applyCallAudioStateLocked(callPtr, v.selfMute, v.selfDeaf, v.inputMode, v.pttActive, v.pttReleaseDelayMs, v.vadAuto, v.vadThresholdDB)
	v.mu.Unlock()

	v.notifyStateChanged()
	return nil
}

func applyCallAudioStateLocked(call *discord.Call, selfMute, selfDeaf bool, inputMode proximity.AudioInputMode, pttActive bool, pttDelay uint32, vadAuto bool, vadThresh float32) {
	if call == nil {
		return
	}
	call.SetSelfMute(selfMute)
	call.SetSelfDeaf(selfDeaf)
	if inputMode == proximity.InputModePTT {
		call.SetAudioMode(discord.AudioModeTypeMODEPTT)
		call.SetPTTReleaseDelay(pttDelay)
		call.SetPTTActive(pttActive)
	} else {
		call.SetAudioMode(discord.AudioModeTypeMODEVAD)
		call.SetVADThreshold(vadAuto, vadThresh)
	}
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
		v.rawStatus = discord.CallStatusDisconnected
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
	v.rawStatus = discord.CallStatusDisconnected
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
	if v.activeCall != nil {
		v.activeCall.SetSelfMute(muted)
	}
	v.mu.Unlock()

	if v.client != nil {
		v.client.SetSelfMuteAll(muted)
	}
	v.notifyStateChanged()
}

func (v *VoiceManager) SetSelfDeaf(deafened bool) {
	v.mu.Lock()
	v.selfDeaf = deafened
	if v.activeCall != nil {
		v.activeCall.SetSelfDeaf(deafened)
	}
	v.mu.Unlock()

	if v.client != nil {
		v.client.SetSelfDeafAll(deafened)
	}
	v.notifyStateChanged()
}

func (v *VoiceManager) GetSelfMute() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeCall != nil {
		return v.activeCall.GetSelfMute()
	}
	return v.selfMute
}

func (v *VoiceManager) GetSelfDeaf() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeCall != nil {
		return v.activeCall.GetSelfDeaf()
	}
	return v.selfDeaf
}

func (v *VoiceManager) SetAudioMode(mode proximity.AudioInputMode) {
	if mode != proximity.InputModePTT {
		mode = proximity.InputModeVAD
	}
	v.mu.Lock()
	v.inputMode = mode
	if v.activeCall != nil {
		if mode == proximity.InputModePTT {
			v.activeCall.SetAudioMode(discord.AudioModeTypeMODEPTT)
			v.activeCall.SetPTTReleaseDelay(v.pttReleaseDelayMs)
		} else {
			v.activeCall.SetAudioMode(discord.AudioModeTypeMODEVAD)
			v.activeCall.SetVADThreshold(v.vadAuto, v.vadThresholdDB)
		}
	}
	v.mu.Unlock()
}

func (v *VoiceManager) SetPTTActive(active bool) {
	v.mu.Lock()
	v.pttActive = active
	if v.activeCall != nil && v.inputMode == proximity.InputModePTT {
		v.activeCall.SetPTTActive(active)
	}
	v.mu.Unlock()
}

func (v *VoiceManager) SetPTTReleaseDelay(ms uint32) {
	v.mu.Lock()
	v.pttReleaseDelayMs = ms
	if v.activeCall != nil && v.inputMode == proximity.InputModePTT {
		v.activeCall.SetPTTReleaseDelay(ms)
	}
	v.mu.Unlock()
}

func (v *VoiceManager) SetVADThreshold(auto bool, thresholdDB float32) {
	v.mu.Lock()
	v.vadAuto = auto
	v.vadThresholdDB = thresholdDB
	if v.activeCall != nil && v.inputMode == proximity.InputModeVAD {
		v.activeCall.SetVADThreshold(auto, thresholdDB)
	}
	v.mu.Unlock()
}

func (v *VoiceManager) GetCallParticipants(lobbyID uint64) []uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeCall == nil || (lobbyID != 0 && v.activeLobbyID != lobbyID) {
		return nil
	}
	return v.activeCall.GetParticipants()
}

func (v *VoiceManager) DiagnosticInfo() proximity.VoiceDiagnostics {
	v.mu.Lock()
	defer v.mu.Unlock()
	rawStatus := v.rawStatus
	var channelID uint64
	var participants []uint64
	if v.activeCall != nil {
		rawStatus = v.activeCall.GetStatus()
		channelID = v.activeCall.GetChannelId()
		participants = v.activeCall.GetParticipants()
	}
	speaking := make([]uint64, 0, len(v.speakingUsers))
	for uid, ok := range v.speakingUsers {
		if ok {
			speaking = append(speaking, uid)
		}
	}
	applied := make(map[uint64]proximity.AppliedAudioState, len(v.appliedTargets))
	for uid, st := range v.appliedTargets {
		applied[uid] = proximity.AppliedAudioState{
			VolumePct: st.volumePct,
			Muted:     st.muted,
		}
	}
	statusName := string(mapCallStatus(rawStatus))
	if v.client != nil {
		statusName = discord.CallStatusToString(rawStatus)
	}
	return proximity.VoiceDiagnostics{
		RawStatus:         int(rawStatus),
		StatusName:        statusName,
		LastCallError:     int(v.lastCallError),
		LastCallErrorStr:  v.lastCallErrorStr,
		LastCallErrorCode: v.lastCallErrorDetail,
		LastError:         v.lastErrorText,
		SpatialMode:       v.activeMode,
		InputMode:         v.inputMode,
		VADAuto:           v.vadAuto,
		VADThresholdDB:    v.vadThresholdDB,
		PTTReleaseDelayMs: v.pttReleaseDelayMs,
		PTTActive:         v.pttActive,
		SelfMute:          v.selfMute,
		SelfDeaf:          v.selfDeaf,
		ActiveLobbyID:     v.activeLobbyID,
		ChannelID:         channelID,
		CallParticipants:  participants,
		SpeakingUsers:     speaking,
		AppliedTargets:    applied,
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
