package uicommon

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"strconv"

	"fyne.io/fyne/v2"

	"github.com/ikafly144/au_mod_installer/client/discord"
	"github.com/ikafly144/au_mod_installer/client/hotkey"
	"github.com/ikafly144/au_mod_installer/client/proximity"
)

const (
	prefVoiceSeededFromDiscord = "voice.seeded_from_discord"
	prefVoiceEnabled           = "voice.enabled"
	prefVoiceAutoJoin          = "voice.auto_join"
	prefVoiceSpatialMode       = "voice.spatial_mode"
	prefVoiceInputDevice       = "voice.input_device"
	prefVoiceOutputDevice      = "voice.output_device"
	prefVoiceInputVolume       = "voice.input_volume"
	prefVoiceOutputVolume      = "voice.output_volume"
	prefVoiceInputMode         = "voice.input_mode"
	prefVoiceVADAuto           = "voice.vad_auto"
	prefVoiceVADThreshold      = "voice.vad_threshold"
	prefVoicePTTDelayMs        = "voice.ptt_delay_ms"
	prefVoiceNoiseMode         = "voice.noise_mode"
	prefVoiceEchoCancel        = "voice.echo_cancel"
	prefVoiceAGC               = "voice.agc"
	prefVoiceNoAudioAlert      = "voice.no_audio_alert"
	prefVoiceHotkeyMute        = "voice.hotkey.mute"
	prefVoiceHotkeyDeaf        = "voice.hotkey.deafen"
	prefVoiceHotkeyPTT         = "voice.hotkey.ptt"
	prefVoiceDefaultRoomCfg    = "voice.default_room_config"
	prefVoiceUserVolumes       = "voice.user_volumes"
	prefVoiceUserMutes         = "voice.user_mutes"
)

// VoicePreferences holds persisted voice & proximity chat settings.
type VoicePreferences struct {
	Enabled           bool
	AutoJoin          bool
	SpatialMode       proximity.SpatialMode
	InputDeviceID     string
	OutputDeviceID    string
	InputVolume       float32
	OutputVolume      float32
	InputMode         proximity.AudioInputMode
	VADAuto           bool
	VADThreshold      float32
	PTTReleaseDelayMs uint32
	NoiseMode         discord.NoiseReductionMode
	EchoCancellation  bool
	AGC               bool
	NoAudioAlert      bool
	HotkeyMute        string
	HotkeyDeafen      string
	HotkeyPTT         string
	DefaultRoomConfig proximity.RoomConfig
	UserPrefs         proximity.UserAudioPrefs
}

// LoadVoicePreferences reads voice preferences from Fyne app preferences with safe defaults.
func LoadVoicePreferences() VoicePreferences {
	prefs := fyne.CurrentApp().Preferences()

	spatial := proximity.SpatialMode(prefs.StringWithFallback(prefVoiceSpatialMode, string(proximity.SpatialModeVolumeOnly)))
	if spatial != proximity.SpatialModeStereoDSP {
		spatial = proximity.SpatialModeVolumeOnly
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
	if raw := prefs.String(prefVoiceDefaultRoomCfg); raw != "" {
		var parsed proximity.RoomConfig
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			roomCfg = parsed.Sanitize()
		}
	}

	userVols := make(map[uint64]float32)
	if raw := prefs.String(prefVoiceUserVolumes); raw != "" {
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
	if raw := prefs.String(prefVoiceUserMutes); raw != "" {
		var m map[string]bool
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			for k, v := range m {
				if uid, err := strconv.ParseUint(k, 10, 64); err == nil && v {
					userMutes[uid] = true
				}
			}
		}
	}

	return VoicePreferences{
		Enabled:           prefs.BoolWithFallback(prefVoiceEnabled, true),
		AutoJoin:          prefs.BoolWithFallback(prefVoiceAutoJoin, true),
		SpatialMode:       spatial,
		InputDeviceID:     prefs.String(prefVoiceInputDevice),
		OutputDeviceID:    prefs.String(prefVoiceOutputDevice),
		InputVolume:       float32(prefs.FloatWithFallback(prefVoiceInputVolume, 100)),
		OutputVolume:      float32(prefs.FloatWithFallback(prefVoiceOutputVolume, 100)),
		InputMode:         inputMode,
		VADAuto:           prefs.BoolWithFallback(prefVoiceVADAuto, true),
		VADThreshold:      float32(prefs.FloatWithFallback(prefVoiceVADThreshold, -50)),
		PTTReleaseDelayMs: uint32(max(0, prefs.IntWithFallback(prefVoicePTTDelayMs, 100))),
		NoiseMode:         noiseMode,
		EchoCancellation:  prefs.BoolWithFallback(prefVoiceEchoCancel, true),
		AGC:               prefs.BoolWithFallback(prefVoiceAGC, true),
		NoAudioAlert:      prefs.BoolWithFallback(prefVoiceNoAudioAlert, true),
		HotkeyMute:        prefs.StringWithFallback(prefVoiceHotkeyMute, "Ctrl+Shift+M"),
		HotkeyDeafen:      prefs.StringWithFallback(prefVoiceHotkeyDeaf, "Ctrl+Shift+D"),
		HotkeyPTT:         prefs.StringWithFallback(prefVoiceHotkeyPTT, "V"),
		DefaultRoomConfig: roomCfg,
		UserPrefs: proximity.UserAudioPrefs{
			ParticipantVolumes: userVols,
			LocalMuted:         userMutes,
		},
	}
}

// Save persists VoicePreferences to Fyne app preferences.
func (vp VoicePreferences) Save() {
	prefs := fyne.CurrentApp().Preferences()
	prefs.SetBool(prefVoiceEnabled, vp.Enabled)
	prefs.SetBool(prefVoiceAutoJoin, vp.AutoJoin)
	prefs.SetString(prefVoiceSpatialMode, string(vp.SpatialMode))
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

// SaveUserVolume persists a single participant volume override.
func SaveUserVolume(uid uint64, pct float32) {
	vp := LoadVoicePreferences()
	if vp.UserPrefs.ParticipantVolumes == nil {
		vp.UserPrefs.ParticipantVolumes = make(map[uint64]float32)
	}
	vp.UserPrefs.ParticipantVolumes[uid] = pct
	vp.Save()
}

// SaveUserLocalMute persists a single participant local mute flag.
func SaveUserLocalMute(uid uint64, muted bool) {
	vp := LoadVoicePreferences()
	if vp.UserPrefs.LocalMuted == nil {
		vp.UserPrefs.LocalMuted = make(map[uint64]bool)
	}
	if muted {
		vp.UserPrefs.LocalMuted[uid] = true
	} else {
		delete(vp.UserPrefs.LocalMuted, uid)
	}
	vp.Save()
}

// ApplyVoicePreferences pushes current settings to Proximity controller, DiscordService, and Hotkey manager.
func (s *State) ApplyVoicePreferences(vp VoicePreferences) {
	if s.Core != nil {
		if s.Core.Proximity != nil {
			s.Core.Proximity.SetEnabled(vp.Enabled)
			s.Core.Proximity.SetAutoJoin(vp.AutoJoin)
			s.Core.Proximity.SetSpatialMode(vp.SpatialMode)
			s.Core.Proximity.SetDefaultHostConfig(vp.DefaultRoomConfig)
			s.Core.Proximity.SetUserPrefs(vp.UserPrefs)
		}
		if ds := s.Core.DiscordService; ds != nil {
			if vm := ds.Voice(); vm != nil {
				vm.SetAudioMode(vp.InputMode)
				vm.SetVADThreshold(vp.VADAuto, vp.VADThreshold)
				vm.SetPTTReleaseDelay(vp.PTTReleaseDelayMs)
			}
			if ds.IsClientReady() && ds.IsLoggedIn() {
				ds.SetInputVolume(vp.InputVolume)
				ds.SetOutputVolume(vp.OutputVolume)
				ds.ApplyAudioProcessing(vp.NoiseMode, vp.EchoCancellation, vp.AGC)
				ds.SetNoAudioInputMonitoring(vp.NoAudioAlert, -60.0)
				inID := vp.InputDeviceID
				if inID == "" {
					inID = ds.DefaultAudioDeviceID()
				}
				ds.SetInputDevice(inID, nil)
				outID := vp.OutputDeviceID
				if outID == "" {
					outID = ds.DefaultAudioDeviceID()
				}
				ds.SetOutputDevice(outID, nil)
			}
		}
	}

	if s.HotkeyManager != nil {
		s.HotkeyManager.UpdateConfig(s.buildHotkeyConfig(vp))
	}
}

func (s *State) buildHotkeyConfig(vp VoicePreferences) hotkey.Config {
	muteBind, err := hotkey.ParseBinding(vp.HotkeyMute)
	if err != nil {
		slog.Warn("Invalid mute hotkey binding", "binding", vp.HotkeyMute, "error", err)
	}
	deafBind, err := hotkey.ParseBinding(vp.HotkeyDeafen)
	if err != nil {
		slog.Warn("Invalid deafen hotkey binding", "binding", vp.HotkeyDeafen, "error", err)
	}
	pttBind, err := hotkey.ParseBinding(vp.HotkeyPTT)
	if err != nil {
		slog.Warn("Invalid PTT hotkey binding", "binding", vp.HotkeyPTT, "error", err)
	}

	return hotkey.Config{
		ToggleMute:   muteBind,
		ToggleDeafen: deafBind,
		PushToTalk:   pttBind,
		OnToggleMute: func() {
			if s.Core != nil && s.Core.DiscordService != nil && s.Core.DiscordService.Voice() != nil {
				vm := s.Core.DiscordService.Voice()
				vm.SetSelfMute(!vm.GetSelfMute())
			}
		},
		OnToggleDeafen: func() {
			if s.Core != nil && s.Core.DiscordService != nil && s.Core.DiscordService.Voice() != nil {
				vm := s.Core.DiscordService.Voice()
				vm.SetSelfDeaf(!vm.GetSelfDeaf())
			}
		},
		OnPTTChanged: func(active bool) {
			if s.Core != nil && s.Core.Proximity != nil {
				s.Core.Proximity.SetPTTActive(active)
			} else if s.Core != nil && s.Core.DiscordService != nil && s.Core.DiscordService.Voice() != nil {
				s.Core.DiscordService.Voice().SetPTTActive(active)
			}
		},
	}
}

// InitVoiceSubsystem initializes proximity voice preferences, global hotkeys, optional simulator,
// and applies audio settings once Discord client becomes ready.
func (s *State) InitVoiceSubsystem(ctx context.Context) {
	vp := LoadVoicePreferences()
	s.HotkeyManager = hotkey.NewManager(s.buildHotkeyConfig(vp))
	s.ApplyVoicePreferences(vp)

	if s.ProximitySimEnabled && s.Core != nil && s.Core.Proximity != nil {
		s.VoiceSim = proximity.NewSimulator("SIMVC1")
		s.VoiceSim.Start(ctx, s.Core.Proximity)
	}

	if s.Core != nil && s.Core.DiscordService != nil {
		ds := s.Core.DiscordService
		cbID := ds.AddClientReadyCallback(func() {
			fyne.Do(func() {
				s.ApplyVoicePreferences(LoadVoicePreferences())
			})
		})
		s.RegisterVoiceCleanup(func() {
			ds.RemoveClientReadyCallback(cbID)
		})
		go func() {
			ds.WaitReady()
			if !ds.IsLoggedIn() || !ds.IsClientReady() {
				return
			}
			prefs := fyne.CurrentApp().Preferences()
			if !prefs.Bool(prefVoiceSeededFromDiscord) {
				ds.FetchDiscordClientVoiceSettings(func(cs *discord.ClientVoiceSettings, err error) {
					if err == nil && cs != nil {
						fyne.Do(func() {
							cur := LoadVoicePreferences()
							cur.InputVolume = cs.InputVolume
							cur.OutputVolume = cs.OutputVolume
							cur.InputMode = cs.InputMode
							cur.EchoCancellation = cs.EchoCancellation
							cur.AGC = cs.AGC
							if cs.NoiseCancelKrisp {
								cur.NoiseMode = discord.NoiseModeKrisp
							} else if cs.NoiseSuppression {
								cur.NoiseMode = discord.NoiseModeWebRTC
							} else {
								cur.NoiseMode = discord.NoiseModeNone
							}
							if cs.PTTKey != "" {
								if _, parseErr := hotkey.ParseBinding(cs.PTTKey); parseErr == nil {
									cur.HotkeyPTT = cs.PTTKey
								}
							}
							cur.Save()
							prefs.SetBool(prefVoiceSeededFromDiscord, true)
							s.ApplyVoicePreferences(cur)
						})
					} else {
						fyne.Do(func() {
							prefs.SetBool(prefVoiceSeededFromDiscord, true)
						})
					}
				})
			}
			s.ApplyVoicePreferences(LoadVoicePreferences())
		}()
	}
}

// ShutdownVoiceSubsystem stops hotkeys, simulator, and disconnects active Discord calls cleanly.
func (s *State) ShutdownVoiceSubsystem() {
	s.voiceCleanupMu.Lock()
	cleanups := append([]func(){}, s.voiceCleanups...)
	s.voiceCleanups = nil
	s.voiceCleanupMu.Unlock()
	for _, fn := range cleanups {
		fn()
	}
	if s.HotkeyManager != nil {
		s.HotkeyManager.Close()
		s.HotkeyManager = nil
	}
	if s.VoiceSim != nil {
		s.VoiceSim.Stop()
		s.VoiceSim = nil
	}
	if s.Core != nil {
		s.Core.Close()
		if ds := s.Core.DiscordService; ds != nil {
			if vm := ds.Voice(); vm != nil {
				vm.EndAllCalls()
			}
			ds.LeaveProximityLobby(0, nil)
		}
	}
}
