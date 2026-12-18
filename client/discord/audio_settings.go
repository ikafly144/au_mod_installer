package discord

import (
	"log/slog"

	discord "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/client/proximity"
)

type AudioDeviceInfo struct {
	ID        string
	Name      string
	IsDefault bool
}

type NoiseReductionMode string

const (
	NoiseModeKrisp  NoiseReductionMode = "krisp"
	NoiseModeWebRTC NoiseReductionMode = "webrtc"
	NoiseModeNone   NoiseReductionMode = "none"
)

type ClientVoiceSettings struct {
	SelfMute         bool
	SelfDeaf         bool
	InputMode        proximity.AudioInputMode
	PTTKey           string
	InputVolume      float32
	OutputVolume     float32
	AGC              bool
	EchoCancellation bool
	NoiseSuppression bool
	NoiseCancelKrisp bool
}

func convertAndDropAudioDevices(raw []discord.AudioDevice) []AudioDeviceInfo {
	out := make([]AudioDeviceInfo, 0, len(raw))
	for i := range raw {
		dev := &raw[i]
		out = append(out, AudioDeviceInfo{
			ID:        dev.Id(),
			Name:      dev.Name(),
			IsDefault: dev.IsDefault(),
		})
		dev.Drop()
	}
	return out
}

func convertVoiceSettings(s *discord.VoiceSettings) ClientVoiceSettings {
	mode := proximity.InputModeVAD
	if s.InputMode() == discord.VoiceInputModeTypePushToTalk {
		mode = proximity.InputModePTT
	}
	return ClientVoiceSettings{
		SelfMute:         s.SelfMute(),
		SelfDeaf:         s.SelfDeaf(),
		InputMode:        mode,
		PTTKey:           s.PttKey(),
		InputVolume:      s.InputVolume(),
		OutputVolume:     s.OutputVolume(),
		AGC:              s.AutomaticGainControl(),
		EchoCancellation: s.EchoCancellation(),
		NoiseSuppression: s.NoiseSuppression(),
		NoiseCancelKrisp: s.NoiseCancellation(),
	}
}

func (s *DiscordService) GetInputDevices(cb func([]AudioDeviceInfo)) {
	if s.client == nil {
		if cb != nil {
			cb(nil)
		}
		return
	}
	s.client.GetInputDevices(func(devices []discord.AudioDevice) {
		out := convertAndDropAudioDevices(devices)
		if cb != nil {
			cb(out)
		}
	})
}

func (s *DiscordService) GetOutputDevices(cb func([]AudioDeviceInfo)) {
	if s.client == nil {
		if cb != nil {
			cb(nil)
		}
		return
	}
	s.client.GetOutputDevices(func(devices []discord.AudioDevice) {
		out := convertAndDropAudioDevices(devices)
		if cb != nil {
			cb(out)
		}
	})
}

func (s *DiscordService) GetCurrentInputDevice(cb func(AudioDeviceInfo)) {
	if s.client == nil {
		return
	}
	s.client.GetCurrentInputDevice(func(dev *discord.AudioDevice) {
		if dev == nil {
			return
		}
		defer dev.Drop()
		info := AudioDeviceInfo{
			ID:        dev.Id(),
			Name:      dev.Name(),
			IsDefault: dev.IsDefault(),
		}
		if cb != nil {
			cb(info)
		}
	})
}

func (s *DiscordService) GetCurrentOutputDevice(cb func(AudioDeviceInfo)) {
	if s.client == nil {
		return
	}
	s.client.GetCurrentOutputDevice(func(dev *discord.AudioDevice) {
		if dev == nil {
			return
		}
		defer dev.Drop()
		info := AudioDeviceInfo{
			ID:        dev.Id(),
			Name:      dev.Name(),
			IsDefault: dev.IsDefault(),
		}
		if cb != nil {
			cb(info)
		}
	})
}

func (s *DiscordService) DefaultAudioDeviceID() string {
	id := discord.ClientGetDefaultAudioDeviceId()
	if id == "" {
		return "default"
	}
	return id
}

func (s *DiscordService) GetInputVolume() float32 {
	if s.client == nil {
		return 0
	}
	return s.client.GetInputVolume()
}

func (s *DiscordService) GetOutputVolume() float32 {
	if s.client == nil {
		return 0
	}
	return s.client.GetOutputVolume()
}

func (s *DiscordService) SetInputDevice(deviceID string, cb func(error)) {
	if s.client == nil {
		return
	}
	s.client.SetInputDevice(deviceID, func(res *discord.ClientResult) {
		if res == nil || !res.Successful() {
			err := clientResultError("set input device", res)
			slog.Warn("Failed to set input device", "deviceID", deviceID, "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) SetOutputDevice(deviceID string, cb func(error)) {
	if s.client == nil {
		return
	}
	s.client.SetOutputDevice(deviceID, func(res *discord.ClientResult) {
		if res == nil || !res.Successful() {
			err := clientResultError("set output device", res)
			slog.Warn("Failed to set output device", "deviceID", deviceID, "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) SetInputVolume(vol float32) {
	if s.client == nil {
		return
	}
	if vol < 0 {
		vol = 0
	} else if vol > 100 {
		vol = 100
	}
	s.client.SetInputVolume(vol)
}

func (s *DiscordService) SetOutputVolume(vol float32) {
	if s.client == nil {
		return
	}
	if vol < 0 {
		vol = 0
	} else if vol > 200 {
		vol = 200
	}
	s.client.SetOutputVolume(vol)
}

// ApplyAudioProcessing configures noise cancellation/suppression, echo cancellation, and AGC.
// Krisp and WebRTC noise suppression are mutually exclusive in the SDK.
func (s *DiscordService) ApplyAudioProcessing(noiseMode NoiseReductionMode, echoCancel, agc bool) {
	if s.client == nil {
		return
	}
	switch noiseMode {
	case NoiseModeKrisp:
		s.client.SetNoiseCancellation(true)
	case NoiseModeNone:
		s.client.SetNoiseCancellation(false)
		s.client.SetNoiseSuppression(false)
	default:
		s.client.SetNoiseCancellation(false)
		s.client.SetNoiseSuppression(true)
	}
	s.client.SetEchoCancellation(echoCancel)
	s.client.SetAutomaticGainControl(agc)
}

func (s *DiscordService) SetNoAudioInputMonitoring(enabled bool, thresholdDB float32) {
	if s.client == nil {
		return
	}
	if !enabled {
		s.client.SetNoAudioInputThreshold(-100.0)
		return
	}
	if thresholdDB <= -100.0 || thresholdDB > 0 {
		thresholdDB = -60.0
	}
	s.client.SetNoAudioInputThreshold(thresholdDB)
}

func (s *DiscordService) FetchDiscordClientVoiceSettings(cb func(*ClientVoiceSettings, error)) {
	if s.client == nil {
		if cb != nil {
			cb(nil, ErrNotLoggedIn)
		}
		return
	}
	s.client.GetVoiceSettings(func(res *discord.ClientResult, settings *discord.VoiceSettings) {
		if res == nil || !res.Successful() || settings == nil {
			err := clientResultError("get voice settings", res)
			if cb != nil {
				cb(nil, err)
			}
			return
		}
		snap := convertVoiceSettings(settings)
		if cb != nil {
			cb(&snap, nil)
		}
	})
}

func (s *DiscordService) AddDeviceChangeCallback(cb func(inputs, outputs []AudioDeviceInfo)) int {
	if cb == nil {
		return 0
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	s.nextDeviceChangeCbID++
	id := s.nextDeviceChangeCbID
	s.deviceChangeCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveDeviceChangeCallback(id int) {
	if id == 0 {
		return
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	delete(s.deviceChangeCallbacks, id)
}

func (s *DiscordService) AddNoAudioInputCallback(cb func(inputDetected bool)) int {
	if cb == nil {
		return 0
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	s.nextNoAudioInputCbID++
	id := s.nextNoAudioInputCbID
	s.noAudioInputCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveNoAudioInputCallback(id int) {
	if id == 0 {
		return
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	delete(s.noAudioInputCallbacks, id)
}

func (s *DiscordService) AddVoiceSettingsCallback(cb func(ClientVoiceSettings)) int {
	if cb == nil {
		return 0
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	s.nextVoiceSettingsCbID++
	id := s.nextVoiceSettingsCbID
	s.voiceSettingsCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveVoiceSettingsCallback(id int) {
	if id == 0 {
		return
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	delete(s.voiceSettingsCallbacks, id)
}
