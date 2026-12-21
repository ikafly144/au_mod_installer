package discord

import (
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

const endCallWaitTimeout = 2 * time.Second

var (
	_ proximity.VoiceBackend             = (*VoiceManager)(nil)
	_ proximity.CallEpochVoiceBackend    = (*VoiceManager)(nil)
	_ proximity.VoiceDiagnosticsProvider = (*VoiceManager)(nil)
)

type appliedTargetState struct {
	volumePct float32
	muted     bool
}

// VoiceManager implements proximity.VoiceBackend over Discord Social SDK Call APIs.
// It uses StartCallWithAudioCallbacks with in-place stereo panning & DSP filters.
type VoiceManager struct {
	client *discord.Client

	mu                  sync.Mutex
	activeCall          *discord.Call
	activeLobbyID       uint64
	activeEpoch         uint64
	startingLobbyID     uint64
	startingEpoch       uint64
	callGen             uint64
	endingDone          chan struct{}
	status              proximity.VoiceCallStatus
	rawStatus           discord.CallStatus
	lastCallError       discord.CallError
	lastCallErrorStr    string
	lastCallErrorDetail int32
	lastErrorText       string
	lastErrorLobbyID    uint64
	lastErrorEpoch      uint64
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

func (v *VoiceManager) endSDKCallAsync(lobbyID uint64, call *discord.Call, done chan struct{}) {
	if v.client != nil && lobbyID != 0 {
		v.client.EndCall(lobbyID, func() {
			if call != nil {
				call.Drop()
			}
			if done != nil {
				close(done)
			}
			v.notifyStateChanged()
		})
		return
	}
	if call != nil {
		call.Drop()
	}
	if done != nil {
		close(done)
	}
}

func (v *VoiceManager) StartCall(lobbyID uint64) error {
	return v.StartCallWithEpoch(lobbyID, 0)
}

func (v *VoiceManager) StartCallWithEpoch(lobbyID, epoch uint64) error {
	if v.client == nil {
		return ErrVoiceCallFailed
	}

	v.mu.Lock()
	if epoch != 0 && ((v.activeEpoch != 0 && epoch < v.activeEpoch) || (v.startingEpoch != 0 && epoch < v.startingEpoch)) {
		v.mu.Unlock()
		return nil
	}
	if v.activeCall != nil && v.activeLobbyID == lobbyID {
		st := v.activeCall.GetStatus()
		if st != discord.CallStatusDisconnected && st != discord.CallStatusDisconnecting {
			if epoch != 0 && epoch > v.activeEpoch {
				v.activeEpoch = epoch
			}
			v.mu.Unlock()
			return nil
		}
	}
	oldCall := v.activeCall
	oldLobby := v.activeLobbyID
	prevEnding := v.endingDone
	v.callGen++
	startGen := v.callGen
	v.activeCall = nil
	v.activeLobbyID = 0
	v.activeEpoch = 0
	v.startingLobbyID = lobbyID
	v.startingEpoch = epoch
	v.speakingUsers = make(map[uint64]bool)
	v.appliedTargets = make(map[uint64]appliedTargetState)
	var oldDone chan struct{}
	if oldCall != nil && oldLobby != 0 {
		oldDone = make(chan struct{})
		v.endingDone = oldDone
	}
	v.mu.Unlock()

	if prevEnding != nil {
		select {
		case <-prevEnding:
		case <-time.After(endCallWaitTimeout):
			slog.Warn("Timed out waiting for in-flight voice call termination before starting new call", "lobbyID", lobbyID)
		}
	}

	if oldCall != nil && oldLobby != 0 {
		v.endSDKCallAsync(oldLobby, oldCall, oldDone)
		select {
		case <-oldDone:
		case <-time.After(endCallWaitTimeout):
			slog.Warn("Timed out waiting for previous voice call to end before starting new call", "oldLobbyID", oldLobby, "newLobbyID", lobbyID)
		}
	}

	if orphan, exists := v.client.GetCall(lobbyID); exists {
		orphan.Drop()
		orphanDone := make(chan struct{})
		v.mu.Lock()
		v.endingDone = orphanDone
		v.mu.Unlock()
		v.client.EndCall(lobbyID, func() {
			close(orphanDone)
		})
		select {
		case <-orphanDone:
		case <-time.After(endCallWaitTimeout):
			slog.Warn("Timed out ending orphan SDK voice call before StartCall", "lobbyID", lobbyID)
		}
	}

	v.mu.Lock()
	if v.callGen != startGen {
		v.mu.Unlock()
		return nil
	}
	v.mu.Unlock()

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	const (
		maxAudioChannels     = 8
		maxSamplesPerChannel = 48000
	)
	receivedCb := func(userId uint64, data *int16, samplesPerChannel uint64, sampleRate int32, channels uint64, outShouldMute *bool) {
		if data == nil || samplesPerChannel == 0 || channels == 0 || channels > maxAudioChannels || samplesPerChannel > maxSamplesPerChannel {
			return
		}
		totalSamples := int(samplesPerChannel * channels)
		samples := unsafe.Slice(data, totalSamples)
		targetsPtr := v.dspTargets.Load()
		if targetsPtr == nil {
			clear(samples)
			if outShouldMute != nil {
				*outShouldMute = true
			}
			return
		}
		target, found := (*targetsPtr)[userId]
		if !found {
			clear(samples)
			if outShouldMute != nil {
				*outShouldMute = true
			}
			return
		}
		stateAny, ok := v.dspStates.Load(userId)
		if !ok {
			stateAny, _ = v.dspStates.LoadOrStore(userId, &proximity.UserDSPState{})
		}
		shouldMute := proximity.ProcessPCM16InPlace(samples, int(channels), int(sampleRate), target, stateAny.(*proximity.UserDSPState))
		if shouldMute && outShouldMute != nil {
			*outShouldMute = true
		}
	}
	call, ok := v.client.StartCallWithAudioCallbacks(lobbyID, receivedCb, nil)
	if !ok {
		err := fmt.Errorf("%w: failed to start call for lobby %d", ErrVoiceCallFailed, lobbyID)
		v.mu.Lock()
		if v.callGen == startGen {
			v.startingLobbyID = 0
			v.startingEpoch = 0
			v.lastErrorText = err.Error()
			v.lastErrorLobbyID = lobbyID
			v.lastErrorEpoch = epoch
		}
		v.mu.Unlock()
		return err
	}

	myGen := startGen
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
		var deadCall *discord.Call
		var termDone chan struct{}
		v.mu.Lock()
		if v.callGen != myGen {
			v.mu.Unlock()
			return
		}
		v.rawStatus = status
		v.status = mapCallStatus(status)
		v.lastCallError = callErr
		v.lastCallErrorStr = errStr
		v.lastCallErrorDetail = detail
		if callErr != discord.CallErrorNone {
			v.lastErrorText = fmt.Sprintf("call error: %s (detail=%d)", errStr, detail)
			v.lastErrorLobbyID = lobbyID
			v.lastErrorEpoch = epoch
		}
		switch status {
		case discord.CallStatusConnected:
			v.lastCallError = discord.CallErrorNone
			v.lastCallErrorStr = ""
			v.lastCallErrorDetail = 0
			v.lastErrorText = ""
			v.lastErrorLobbyID = 0
			v.lastErrorEpoch = 0
			v.appliedTargets = make(map[uint64]appliedTargetState)
			if v.activeCall != nil && v.activeLobbyID == lobbyID {
				applyCallAudioStateLocked(v.activeCall, v.selfMute, v.selfDeaf, v.inputMode, v.pttActive, v.pttReleaseDelayMs, v.vadAuto, v.vadThresholdDB)
			}
		case discord.CallStatusDisconnected:
			deadCall = v.activeCall
			v.callGen++
			v.activeCall = nil
			v.activeLobbyID = 0
			v.activeEpoch = 0
			v.startingLobbyID = 0
			v.startingEpoch = 0
			v.speakingUsers = make(map[uint64]bool)
			v.appliedTargets = make(map[uint64]appliedTargetState)
			termDone = make(chan struct{})
			v.endingDone = termDone
		}
		v.mu.Unlock()

		if status == discord.CallStatusDisconnected {
			emptyTargets := make(map[uint64]proximity.ParticipantAudioTarget)
			v.dspTargets.Store(&emptyTargets)
			v.dspStates.Clear()
			v.endSDKCallAsync(lobbyID, deadCall, termDone)
		}
		v.notifyStateChanged()
	})
	call.SetSpeakingStatusChangedCallback(func(userID uint64, speaking bool) {
		v.mu.Lock()
		if v.callGen != myGen {
			v.mu.Unlock()
			return
		}
		if speaking {
			v.speakingUsers[userID] = true
		} else {
			delete(v.speakingUsers, userID)
		}
		v.mu.Unlock()
		v.notifyStateChanged()
	})
	call.SetParticipantChangedCallback(func(_ uint64, _ bool) {
		v.mu.Lock()
		stale := v.callGen != myGen
		v.mu.Unlock()
		if stale {
			return
		}
		v.notifyStateChanged()
	})
	call.SetOnVoiceStateChangedCallback(func(_ uint64) {
		v.mu.Lock()
		stale := v.callGen != myGen
		v.mu.Unlock()
		if stale {
			return
		}
		v.notifyStateChanged()
	})

	v.mu.Lock()
	if v.callGen != myGen {
		sameLobbyActive := v.activeLobbyID == lobbyID
		v.mu.Unlock()
		callPtr := new(discord.Call)
		*callPtr = call
		if !sameLobbyActive {
			v.endSDKCallAsync(lobbyID, callPtr, nil)
		} else {
			callPtr.Drop()
		}
		return nil
	}
	callPtr := new(discord.Call)
	*callPtr = call
	v.activeCall = callPtr
	v.activeLobbyID = lobbyID
	v.activeEpoch = epoch
	v.startingLobbyID = 0
	v.startingEpoch = 0
	v.rawStatus = callPtr.GetStatus()
	v.status = mapCallStatus(v.rawStatus)
	v.lastCallError = discord.CallErrorNone
	v.lastCallErrorStr = ""
	v.lastCallErrorDetail = 0
	v.lastErrorText = ""
	v.lastErrorLobbyID = 0
	v.lastErrorEpoch = 0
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
	return v.EndCallWithEpoch(lobbyID, 0)
}

func (v *VoiceManager) EndCallWithEpoch(lobbyID, epoch uint64) error {
	v.mu.Lock()
	if epoch != 0 && ((v.activeEpoch != 0 && epoch < v.activeEpoch) || (v.startingEpoch != 0 && epoch < v.startingEpoch)) {
		v.mu.Unlock()
		return nil
	}
	if lobbyID == 0 {
		lobbyID = v.activeLobbyID
		if lobbyID == 0 {
			lobbyID = v.startingLobbyID
		}
	}
	matchesActive := lobbyID == 0 || v.activeLobbyID == lobbyID || v.startingLobbyID == lobbyID
	var call *discord.Call
	var done chan struct{}
	if matchesActive {
		v.callGen++
		call = v.activeCall
		v.activeCall = nil
		v.activeLobbyID = 0
		v.activeEpoch = 0
		v.startingLobbyID = 0
		v.startingEpoch = 0
		v.rawStatus = discord.CallStatusDisconnected
		v.status = proximity.CallStatusDisconnected
		v.speakingUsers = make(map[uint64]bool)
		v.appliedTargets = make(map[uint64]appliedTargetState)
		if v.client != nil && lobbyID != 0 {
			done = make(chan struct{})
			v.endingDone = done
		}
	}
	v.mu.Unlock()

	if !matchesActive {
		if lobbyID != 0 {
			v.endSDKCallAsync(lobbyID, nil, nil)
		}
		return nil
	}

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	v.endSDKCallAsync(lobbyID, call, done)
	v.notifyStateChanged()
	return nil
}

// EndAllCalls terminates any active calls cleanly (used on app shutdown).
func (v *VoiceManager) EndAllCalls() {
	v.mu.Lock()
	v.callGen++
	call := v.activeCall
	v.activeCall = nil
	v.activeLobbyID = 0
	v.activeEpoch = 0
	v.startingLobbyID = 0
	v.startingEpoch = 0
	v.rawStatus = discord.CallStatusDisconnected
	v.status = proximity.CallStatusDisconnected
	v.speakingUsers = make(map[uint64]bool)
	v.appliedTargets = make(map[uint64]appliedTargetState)
	var done chan struct{}
	if v.client != nil {
		done = make(chan struct{})
		v.endingDone = done
	}
	v.mu.Unlock()

	empty := make(map[uint64]proximity.ParticipantAudioTarget)
	v.dspTargets.Store(&empty)
	v.dspStates.Clear()

	if v.client != nil {
		v.client.EndCalls(func() {
			if call != nil {
				call.Drop()
			}
			close(done)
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
	if call == nil {
		v.mu.Unlock()
		return
	}

	snapshot := make(map[uint64]proximity.ParticipantAudioTarget, len(targets))
	maps.Copy(snapshot, targets)
	v.dspTargets.Store(&snapshot)

	// Sync only hard mute changes to SDK; gain, muffling & stereo panning run inside the audio callback.
	for uid, target := range targets {
		prev, hasPrev := v.appliedTargets[uid]
		if !hasPrev || prev.muted != target.Muted {
			call.SetLocalMute(uid, target.Muted)
			v.appliedTargets[uid] = appliedTargetState{volumePct: 100, muted: target.Muted}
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
		LastErrorLobbyID:  v.lastErrorLobbyID,
		LastErrorEpoch:    v.lastErrorEpoch,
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
