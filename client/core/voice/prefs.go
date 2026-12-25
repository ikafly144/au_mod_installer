package voice

import (
	"encoding/json/v2"
	"strconv"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

const (
	prefVoiceStereoEnabled       = "voice.stereo_enabled"
	prefVoiceHostDefaultEnabled  = "voice.host_default_enabled"
	prefVoiceHostDefaultPrompted = "voice.host_default_prompted"
	prefVoiceInputDevice         = "voice.input_device"
	prefVoiceOutputDevice        = "voice.output_device"
	prefVoiceInputVolume         = "voice.input_volume"
	prefVoiceOutputVolume        = "voice.output_volume"
	prefVoiceInputMode           = "voice.input_mode"
	prefVoiceVADAuto             = "voice.vad_auto"
	prefVoiceVADThreshold        = "voice.vad_threshold"
	prefVoicePTTDelayMs          = "voice.ptt_delay_ms"
	prefVoiceNoiseMode           = "voice.noise_mode"
	prefVoiceEchoCancel          = "voice.echo_cancel"
	prefVoiceAGC                 = "voice.agc"
	prefVoiceNoAudioAlert        = "voice.no_audio_alert"
	prefVoiceHotkeyMute          = "voice.hotkey.mute"
	prefVoiceHotkeyDeaf          = "voice.hotkey.deafen"
	prefVoiceHotkeyPTT           = "voice.hotkey.ptt"
	prefVoiceDefaultRoomCfg      = "voice.default_room_config"
	prefVoiceUserVolumes         = "voice.user_volumes"
	prefVoiceUserMutes           = "voice.user_mutes"
)

// Preferences holds persisted voice & proximity chat settings.
type Preferences struct {
	HostDefaultEnabled  bool
	HostDefaultPrompted bool
	StereoEnabled       bool
	InputDeviceID       string
	OutputDeviceID      string
	InputVolume         float32
	OutputVolume        float32
	InputMode           proximity.AudioInputMode
	VADAuto             bool
	VADThreshold        float32
	PTTReleaseDelayMs   uint32
	NoiseMode           discord.NoiseReductionMode
	EchoCancellation    bool
	AGC                 bool
	NoAudioAlert        bool
	HotkeyMute          string
	HotkeyDeafen        string
	HotkeyPTT           string
	DefaultRoomConfig   proximity.RoomConfig
	UserPrefs           proximity.UserAudioPrefs
}

// LoadPreferences reads voice preferences from store with safe defaults.
func LoadPreferences(prefs ports.PreferencesStore) Preferences {
	if prefs == nil {
		prefs = ports.NopPreferencesStore{}
	}

	inputMode := proximity.AudioInputMode(prefs.StringWithFallback(prefVoiceInputMode, string(proximity.InputModeVAD)))
	if inputMode != proximity.InputModePTT {
		inputMode = proximity.InputModeVAD
	}

	noiseMode := discord.NoiseReductionMode(prefs.StringWithFallback(prefVoiceNoiseMode, string(discord.NoiseModeWebRTC)))
	switch noiseMode {
	case discord.NoiseModeKrisp, discord.NoiseModeWebRTC, discord.NoiseModeNone:
	default:
		noiseMode = discord.NoiseModeWebRTC
	}

	roomCfg := proximity.DefaultRoomConfig()
	if raw := prefs.StringWithFallback(prefVoiceDefaultRoomCfg, ""); raw != "" {
		var parsed proximity.RoomConfig
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			roomCfg = parsed.Sanitize()
		}
	}

	userVols := make(map[uint64]float32)
	if raw := prefs.StringWithFallback(prefVoiceUserVolumes, ""); raw != "" {
		var m map[string]float32
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			for k, v := range m {
				if uid, err := strconv.ParseUint(k, 10, 64); err == nil {
					userVols[uid] = v
				}
			}
		}
	}

	userMutes := make(map[uint64]bool)
	if raw := prefs.StringWithFallback(prefVoiceUserMutes, ""); raw != "" {
		var m map[string]bool
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			for k, v := range m {
				if uid, err := strconv.ParseUint(k, 10, 64); err == nil && v {
					userMutes[uid] = true
				}
			}
		}
	}

	return Preferences{
		HostDefaultEnabled:  prefs.BoolWithFallback(prefVoiceHostDefaultEnabled, false),
		HostDefaultPrompted: prefs.BoolWithFallback(prefVoiceHostDefaultPrompted, false),
		StereoEnabled:       prefs.BoolWithFallback(prefVoiceStereoEnabled, true),
		InputDeviceID:       prefs.StringWithFallback(prefVoiceInputDevice, ""),
		OutputDeviceID:      prefs.StringWithFallback(prefVoiceOutputDevice, ""),
		InputVolume:         float32(prefs.FloatWithFallback(prefVoiceInputVolume, 100)),
		OutputVolume:        float32(prefs.FloatWithFallback(prefVoiceOutputVolume, 100)),
		InputMode:           inputMode,
		VADAuto:             prefs.BoolWithFallback(prefVoiceVADAuto, true),
		VADThreshold:        float32(prefs.FloatWithFallback(prefVoiceVADThreshold, -50)),
		PTTReleaseDelayMs:   uint32(max(0, prefs.IntWithFallback(prefVoicePTTDelayMs, 100))),
		NoiseMode:           noiseMode,
		EchoCancellation:    prefs.BoolWithFallback(prefVoiceEchoCancel, true),
		AGC:                 prefs.BoolWithFallback(prefVoiceAGC, true),
		NoAudioAlert:        prefs.BoolWithFallback(prefVoiceNoAudioAlert, true),
		HotkeyMute:          prefs.StringWithFallback(prefVoiceHotkeyMute, "Ctrl+Shift+M"),
		HotkeyDeafen:        prefs.StringWithFallback(prefVoiceHotkeyDeaf, "Ctrl+Shift+D"),
		HotkeyPTT:           prefs.StringWithFallback(prefVoiceHotkeyPTT, "V"),
		DefaultRoomConfig:   roomCfg,
		UserPrefs: proximity.UserAudioPrefs{
			ParticipantVolumes: userVols,
			LocalMuted:         userMutes,
		},
	}
}

// SavePreferences persists vp to store.
func SavePreferences(prefs ports.PreferencesStore, vp Preferences) {
	if prefs == nil {
		return
	}
	prefs.SetBool(prefVoiceHostDefaultEnabled, vp.HostDefaultEnabled)
	prefs.SetBool(prefVoiceHostDefaultPrompted, vp.HostDefaultPrompted)
	prefs.SetBool(prefVoiceStereoEnabled, vp.StereoEnabled)
	prefs.SetString(prefVoiceInputDevice, vp.InputDeviceID)
	prefs.SetString(prefVoiceOutputDevice, vp.OutputDeviceID)
	prefs.SetFloat(prefVoiceInputVolume, float64(vp.InputVolume))
	prefs.SetFloat(prefVoiceOutputVolume, float64(vp.OutputVolume))
	prefs.SetString(prefVoiceInputMode, string(vp.InputMode))
	prefs.SetBool(prefVoiceVADAuto, vp.VADAuto)
	prefs.SetFloat(prefVoiceVADThreshold, float64(vp.VADThreshold))
	prefs.SetInt(prefVoicePTTDelayMs, int(vp.PTTReleaseDelayMs))
	prefs.SetString(prefVoiceNoiseMode, string(vp.NoiseMode))
	prefs.SetBool(prefVoiceEchoCancel, vp.EchoCancellation)
	prefs.SetBool(prefVoiceAGC, vp.AGC)
	prefs.SetBool(prefVoiceNoAudioAlert, vp.NoAudioAlert)
	prefs.SetString(prefVoiceHotkeyMute, vp.HotkeyMute)
	prefs.SetString(prefVoiceHotkeyDeaf, vp.HotkeyDeafen)
	prefs.SetString(prefVoiceHotkeyPTT, vp.HotkeyPTT)

	if raw, err := json.Marshal(vp.DefaultRoomConfig.Sanitize()); err == nil {
		prefs.SetString(prefVoiceDefaultRoomCfg, string(raw))
	}
	volMap := make(map[string]float32, len(vp.UserPrefs.ParticipantVolumes))
	for k, v := range vp.UserPrefs.ParticipantVolumes {
		volMap[strconv.FormatUint(k, 10)] = v
	}
	if raw, err := json.Marshal(volMap); err == nil {
		prefs.SetString(prefVoiceUserVolumes, string(raw))
	}
	muteMap := make(map[string]bool, len(vp.UserPrefs.LocalMuted))
	for k, v := range vp.UserPrefs.LocalMuted {
		if v {
			muteMap[strconv.FormatUint(k, 10)] = true
		}
	}
	if raw, err := json.Marshal(muteMap); err == nil {
		prefs.SetString(prefVoiceUserMutes, string(raw))
	}
}
