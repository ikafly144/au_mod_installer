//go:build windows

package settings

import (
	"context"
	"fmt"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/client/audiotest"
	"github.com/ikafly144/au_mod_installer/client/discord"
	"github.com/ikafly144/au_mod_installer/client/hotkey"
	"github.com/ikafly144/au_mod_installer/client/proximity"
	"github.com/ikafly144/au_mod_installer/client/ui/uicommon"
)

type voiceDeviceEntry struct {
	id    string
	label string
}

func (s *Settings) newVoiceSettingsPage() (fyne.CanvasObject, func()) {
	cur := uicommon.LoadVoicePreferences()
	cur.DefaultRoomConfig = cur.DefaultRoomConfig.Sanitize()

	tester := audiotest.NewTester()
	s.state.RegisterVoiceCleanup(tester.Close)

	var updating bool
	var saveMu sync.Mutex
	var saveTimer *time.Timer

	persistAndApply := func() {
		saveMu.Lock()
		if saveTimer != nil {
			saveTimer.Stop()
			saveTimer = nil
		}
		saveMu.Unlock()

		cur.DefaultRoomConfig = cur.DefaultRoomConfig.Sanitize()
		cur.Save()
		s.state.ApplyVoicePreferences(cur)
	}

	schedulePersistAndApply := func() {
		saveMu.Lock()
		if saveTimer != nil {
			saveTimer.Stop()
		}
		saveTimer = time.AfterFunc(150*time.Millisecond, func() {
			fyne.Do(func() {
				persistAndApply()
			})
		})
		saveMu.Unlock()
	}

	// --- Section 1: General ---
	enabledCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.enabled", "Enable Proximity Voice Chat"), nil)
	autoJoinCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.auto_join", "Auto-join Voice Chat when entering a room"), nil)

	optSpatialVolume := lang.LocalizeKey("settings.voice.spatial.volume_only", "Volume Attenuation Only (Stable)")
	optSpatialStereo := lang.LocalizeKey("settings.voice.spatial.stereo_dsp", "Stereo Panning & Wall Filter (DSP)")
	spatialSelect := widget.NewSelect([]string{optSpatialVolume, optSpatialStereo}, nil)

	importDiscordBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("settings.voice.import_discord", "Import Audio Settings from Discord Client"),
		theme.DownloadIcon(),
		nil,
	)
	debugSessionBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("settings.voice.debug_button", "Voice Session Debug Info"),
		theme.InfoIcon(),
		func() {
			uicommon.ShowVoiceDebugDialog(s.state)
		},
	)

	// --- Section 2: Audio Devices & Volume ---
	defaultDevLabel := lang.LocalizeKey("settings.voice.device.system_default", "System Default")
	defaultBadge := lang.LocalizeKey("settings.voice.device.default_badge", "Default")

	inputEntries := []voiceDeviceEntry{{id: "", label: defaultDevLabel}}
	outputEntries := []voiceDeviceEntry{{id: "", label: defaultDevLabel}}
	var activeSystemInputID, activeSystemOutputID string

	inputSelect := widget.NewSelect([]string{defaultDevLabel}, nil)
	outputSelect := widget.NewSelect([]string{defaultDevLabel}, nil)
	deviceStatusLabel := newHintLabel("")
	refreshDevicesBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("settings.voice.refresh_devices", "Refresh Devices"),
		theme.ViewRefreshIcon(),
		nil,
	)

	inputVolSlider := newLabeledSlider(0, 100, 1, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v)
	})
	outputVolSlider := newLabeledSlider(0, 200, 1, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v)
	})
	noAudioAlertCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.no_audio_alert", "Warn if no microphone input is detected"), nil)

	// Device test controls
	micStartLabel := lang.LocalizeKey("settings.voice.test.mic_start", "Start Mic Test")
	micStopLabel := lang.LocalizeKey("settings.voice.test.mic_stop", "Stop Mic Test")
	outputPlayLabel := lang.LocalizeKey("settings.voice.test.output_play", "Play Test Sound")
	outputPlayingLabel := lang.LocalizeKey("settings.voice.test.output_playing", "Playing...")

	micTestBtn := widget.NewButtonWithIcon(micStartLabel, theme.MediaRecordIcon(), nil)
	micLoopbackCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.test.loopback", "Play back my voice (loopback)"), nil)
	micLoopbackCheck.SetChecked(true)
	micLevelBar := widget.NewProgressBar()
	micLevelBar.Min = 0
	micLevelBar.Max = 1
	micLevelBar.TextFormatter = func() string { return "" }
	micDBLabel := widget.NewLabel("-∞ dB")
	micDBLabel.TextStyle = fyne.TextStyle{Monospace: true}
	micDBLabel.Alignment = fyne.TextAlignTrailing
	outputTestBtn := widget.NewButtonWithIcon(outputPlayLabel, theme.VolumeUpIcon(), nil)
	testStatusLabel := newHintLabel("")

	resolveTestInputID := func() string {
		if cur.InputDeviceID != "" {
			return cur.InputDeviceID
		}
		return activeSystemInputID
	}
	resolveTestOutputID := func() string {
		if cur.OutputDeviceID != "" {
			return cur.OutputDeviceID
		}
		return activeSystemOutputID
	}
	resetMicMeterUI := func() {
		micTestBtn.SetText(micStartLabel)
		micTestBtn.SetIcon(theme.MediaRecordIcon())
		micTestBtn.Importance = widget.MediumImportance
		micLevelBar.SetValue(0)
		micDBLabel.SetText("-∞ dB")
	}
	stopMicTest := func() {
		if tester.IsMicTesting() {
			tester.StopMicTest()
		}
		resetMicMeterUI()
	}
	startMicTest := func() {
		testStatusLabel.SetText("")
		err := tester.StartMicTest(
			resolveTestInputID(),
			resolveTestOutputID(),
			micLoopbackCheck.Checked,
			cur.InputVolume,
			cur.OutputVolume,
			func(level01 float64, dBFS float64) {
				fyne.Do(func() {
					if !tester.IsMicTesting() {
						return
					}
					micLevelBar.SetValue(level01)
					if dBFS <= -99.5 {
						micDBLabel.SetText("-∞ dB")
					} else {
						micDBLabel.SetText(fmt.Sprintf("%.0f dB", dBFS))
					}
				})
			},
			func(err error) {
				fyne.Do(func() {
					resetMicMeterUI()
					testStatusLabel.SetText(lang.LocalizeKey(
						"settings.voice.test.error",
						"Device test error: {{.Error}}",
						map[string]any{"Error": err.Error()},
					))
				})
			},
		)
		if err != nil {
			resetMicMeterUI()
			testStatusLabel.SetText(lang.LocalizeKey(
				"settings.voice.test.error",
				"Device test error: {{.Error}}",
				map[string]any{"Error": err.Error()},
			))
			return
		}
		micTestBtn.SetText(micStopLabel)
		micTestBtn.SetIcon(theme.MediaStopIcon())
		micTestBtn.Importance = widget.DangerImportance
	}
	stopVoiceTest := func() {
		tester.Close()
		resetMicMeterUI()
	}

	micTestBtn.OnTapped = func() {
		if tester.IsMicTesting() {
			stopMicTest()
		} else {
			startMicTest()
		}
	}
	micLoopbackCheck.OnChanged = func(_ bool) {
		if tester.IsMicTesting() {
			startMicTest()
		}
	}
	outputTestBtn.OnTapped = func() {
		testStatusLabel.SetText("")
		outputTestBtn.Disable()
		outputTestBtn.SetText(outputPlayingLabel)
		outID := resolveTestOutputID()
		outVol := cur.OutputVolume
		go func() {
			err := tester.PlayTestTone(outID, outVol)
			if err != nil {
				fyne.Do(func() {
					outputTestBtn.SetText(outputPlayLabel)
					outputTestBtn.Enable()
					testStatusLabel.SetText(lang.LocalizeKey(
						"settings.voice.test.error",
						"Device test error: {{.Error}}",
						map[string]any{"Error": err.Error()},
					))
				})
				return
			}
			time.AfterFunc(850*time.Millisecond, func() {
				fyne.Do(func() {
					outputTestBtn.SetText(outputPlayLabel)
					outputTestBtn.Enable()
				})
			})
		}()
	}

	// --- Section 3: Input Mode & Processing ---
	optModeVAD := lang.LocalizeKey("settings.voice.input_mode.vad", "Voice Activity")
	optModePTT := lang.LocalizeKey("settings.voice.input_mode.ptt", "Push-to-Talk")
	inputModeSelect := widget.NewSelect([]string{optModeVAD, optModePTT}, nil)

	vadAutoCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.vad_auto", "Automatic Voice Activity Sensitivity"), nil)
	vadThreshSlider := newLabeledSlider(-100, 0, 1, func(v float64) string {
		return fmt.Sprintf("%.0f dB", v)
	})
	pttDelaySlider := newLabeledSlider(0, 1000, 10, func(v float64) string {
		return fmt.Sprintf("%.0f ms", v)
	})

	optNoiseKrisp := lang.LocalizeKey("settings.voice.noise.krisp", "Krisp AI Noise Cancellation")
	optNoiseWebRTC := lang.LocalizeKey("settings.voice.noise.webrtc", "Standard Noise Suppression (WebRTC)")
	optNoiseNone := lang.LocalizeKey("settings.voice.noise.none", "Off")
	noiseSelect := widget.NewSelect([]string{optNoiseKrisp, optNoiseWebRTC, optNoiseNone}, nil)

	echoCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.echo_cancel", "Echo Cancellation"), nil)
	agcCheck := widget.NewCheck(lang.LocalizeKey("settings.voice.agc", "Automatic Gain Control (AGC)"), nil)

	// --- Section 4: Global Hotkeys ---
	var captureCancel context.CancelFunc
	setCapturingCancel := func(cancel context.CancelFunc) {
		if captureCancel != nil {
			captureCancel()
		}
		captureCancel = cancel
	}

	makeHotkeyRow := func(title string, get func() string, set func(string)) (fyne.CanvasObject, func()) {
		unsetLabel := lang.LocalizeKey("settings.voice.hotkey.unset", "(Unset)")
		bindLabel := lang.LocalizeKey("settings.voice.hotkey.bind", "Bind")
		clearLabel := lang.LocalizeKey("settings.voice.hotkey.clear", "Clear")
		capturingLabel := lang.LocalizeKey("settings.voice.hotkey.capturing", "Press key (Esc to cancel)...")

		valueLabel := widget.NewLabel(unsetLabel)
		valueLabel.TextStyle = fyne.TextStyle{Monospace: true}

		syncLabel := func() {
			v := get()
			if v == "" {
				valueLabel.SetText(unsetLabel)
			} else {
				valueLabel.SetText(v)
			}
		}

		var bindBtn *widget.Button
		bindBtn = widget.NewButton(bindLabel, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			setCapturingCancel(cancel)
			bindBtn.Disable()
			bindBtn.SetText(capturingLabel)

			go func() {
				defer cancel()
				b, err := hotkey.CaptureNextBinding(ctx)
				fyne.Do(func() {
					bindBtn.Enable()
					bindBtn.SetText(bindLabel)
					if err == nil && !b.IsEmpty() {
						set(b.String())
						syncLabel()
						persistAndApply()
					}
				})
			}()
		})

		clearBtn := widget.NewButton(clearLabel, func() {
			set("")
			syncLabel()
			persistAndApply()
		})

		row := container.NewBorder(
			nil, nil,
			nil,
			container.NewHBox(bindBtn, clearBtn),
			container.NewHBox(valueLabel, layout.NewSpacer()),
		)
		return settingsEntry(title, row), syncLabel
	}

	muteHotkeyRow, syncMuteHotkey := makeHotkeyRow(
		lang.LocalizeKey("settings.voice.hotkey.mute", "Toggle Mute"),
		func() string { return cur.HotkeyMute },
		func(v string) { cur.HotkeyMute = v },
	)
	deafHotkeyRow, syncDeafHotkey := makeHotkeyRow(
		lang.LocalizeKey("settings.voice.hotkey.deafen", "Toggle Deafen"),
		func() string { return cur.HotkeyDeafen },
		func(v string) { cur.HotkeyDeafen = v },
	)
	pttHotkeyRow, syncPTTHotkey := makeHotkeyRow(
		lang.LocalizeKey("settings.voice.hotkey.ptt", "Push-to-Talk Hold Key"),
		func() string { return cur.HotkeyPTT },
		func(v string) { cur.HotkeyPTT = v },
	)

	// --- Section 5: Default Room Rules (Host) ---
	maxDistSlider := newLabeledSlider(1, 25, 0.25, func(v float64) string {
		return fmt.Sprintf("%.2f", v)
	})
	minDistSlider := newLabeledSlider(0, 10, 0.25, func(v float64) string {
		return fmt.Sprintf("%.2f", v)
	})
	optFalloffExp := lang.LocalizeKey("settings.voice.falloff.exponential", "Exponential (exponential)")
	optFalloffLin := lang.LocalizeKey("settings.voice.falloff.linear", "Linear (linear)")
	curveSelect := widget.NewSelect([]string{optFalloffExp, optFalloffLin}, nil)

	rolloffSlider := newLabeledSlider(0.5, 5.0, 0.1, func(v float64) string {
		return fmt.Sprintf("%.2f", v)
	})
	wallsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.walls_block", "Walls Block Audio"), nil)
	wallAttenSlider := newLabeledSlider(0, 1, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	commsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.comms_mute", "Disable Voice During Comms Sabotage"), nil)
	muteVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_in_vent", "Mute Players Inside Vents"), nil)
	hearVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_in_vent", "Players in Vents Hear Outside (Muffled)"), nil)
	camsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_cameras", "Hear Through Security Cameras"), nil)
	camVolSlider := newLabeledSlider(0, 1.5, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	ghostsHearCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_hear_living", "Ghosts Can Hear Living Players"), nil)
	ghostsProxCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_proximity", "Ghosts Hear Living with Proximity Distance"), nil)
	ghostsVolSlider := newLabeledSlider(0, 1.5, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	introMuteCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_intro", "Mute During Role Intro"), nil)
	resetRulesBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("settings.voice.room_rules.reset", "Reset Room Rules to Defaults"),
		theme.HistoryIcon(),
		nil,
	)

	updateInputControlStates := func() {
		if cur.InputMode == proximity.InputModePTT {
			vadAutoCheck.Disable()
			vadThreshSlider.slider.Disable()
			pttDelaySlider.slider.Enable()
		} else {
			vadAutoCheck.Enable()
			if cur.VADAuto {
				vadThreshSlider.slider.Disable()
			} else {
				vadThreshSlider.slider.Enable()
			}
			pttDelaySlider.slider.Disable()
		}
	}

	syncDeviceSelections := func() {
		updating = true
		defer func() { updating = false }()

		selIn := findDeviceLabel(inputEntries, cur.InputDeviceID)
		inputSelect.SetSelected(selIn)
		selOut := findDeviceLabel(outputEntries, cur.OutputDeviceID)
		outputSelect.SetSelected(selOut)
	}

	unavailableSuffix := lang.LocalizeKey("settings.voice.device.unavailable", "Unavailable")
	applyDeviceLists := func(inputs, outputs []discord.AudioDeviceInfo) {
		inputEntries, activeSystemInputID = buildDeviceEntries(inputs, defaultDevLabel, defaultBadge, cur.InputDeviceID, unavailableSuffix)
		outputEntries, activeSystemOutputID = buildDeviceEntries(outputs, defaultDevLabel, defaultBadge, cur.OutputDeviceID, unavailableSuffix)

		inOpts := make([]string, len(inputEntries))
		for i, e := range inputEntries {
			inOpts[i] = e.label
		}
		outOpts := make([]string, len(outputEntries))
		for i, e := range outputEntries {
			outOpts[i] = e.label
		}

		updating = true
		inputSelect.Options = inOpts
		inputSelect.Refresh()
		outputSelect.Options = outOpts
		outputSelect.Refresh()
		updating = false

		syncDeviceSelections()
		deviceStatusLabel.SetText(lang.LocalizeKey(
			"settings.voice.devices_loaded",
			"Detected {{.Inputs}} input and {{.Outputs}} output devices",
			map[string]any{"Inputs": len(inputs), "Outputs": len(outputs)},
		))
	}

	refreshDevices := func() {
		if s.state.Core == nil || s.state.Core.DiscordService == nil {
			deviceStatusLabel.SetText(lang.LocalizeKey("settings.voice.devices_unavailable", "Discord service unavailable"))
			return
		}
		ds := s.state.Core.DiscordService
		if !ds.IsReady() {
			deviceStatusLabel.SetText(lang.LocalizeKey("settings.voice.devices_waiting", "Waiting for Discord SDK initialization..."))
			return
		}

		var gotIn, gotOut []discord.AudioDeviceInfo
		var inDone, outDone bool
		tryApply := func() {
			if inDone && outDone {
				applyDeviceLists(gotIn, gotOut)
			}
		}

		ds.GetInputDevices(func(devs []discord.AudioDeviceInfo) {
			fyne.Do(func() {
				gotIn = devs
				inDone = true
				tryApply()
			})
		})
		ds.GetOutputDevices(func(devs []discord.AudioDeviceInfo) {
			fyne.Do(func() {
				gotOut = devs
				outDone = true
				tryApply()
			})
		})
		if cur.InputDeviceID == "" {
			ds.GetCurrentInputDevice(func(dev discord.AudioDeviceInfo) {
				if dev.ID == "" {
					return
				}
				fyne.Do(func() {
					if activeSystemInputID == "" {
						activeSystemInputID = dev.ID
					}
				})
			})
		}
		if cur.OutputDeviceID == "" {
			ds.GetCurrentOutputDevice(func(dev discord.AudioDeviceInfo) {
				if dev.ID == "" {
					return
				}
				fyne.Do(func() {
					if activeSystemOutputID == "" {
						activeSystemOutputID = dev.ID
					}
				})
			})
		}
	}

	syncWidgetsToUI := func() {
		updating = true

		enabledCheck.SetChecked(cur.Enabled)
		autoJoinCheck.SetChecked(cur.AutoJoin)
		if cur.SpatialMode == proximity.SpatialModeStereoDSP {
			spatialSelect.SetSelected(optSpatialStereo)
		} else {
			spatialSelect.SetSelected(optSpatialVolume)
		}

		inputVolSlider.SetValue(float64(cur.InputVolume))
		outputVolSlider.SetValue(float64(cur.OutputVolume))
		noAudioAlertCheck.SetChecked(cur.NoAudioAlert)

		if cur.InputMode == proximity.InputModePTT {
			inputModeSelect.SetSelected(optModePTT)
		} else {
			inputModeSelect.SetSelected(optModeVAD)
		}
		vadAutoCheck.SetChecked(cur.VADAuto)
		vadThreshSlider.SetValue(float64(cur.VADThreshold))
		pttDelaySlider.SetValue(float64(cur.PTTReleaseDelayMs))

		switch cur.NoiseMode {
		case discord.NoiseModeKrisp:
			noiseSelect.SetSelected(optNoiseKrisp)
		case discord.NoiseModeNone:
			noiseSelect.SetSelected(optNoiseNone)
		default:
			noiseSelect.SetSelected(optNoiseWebRTC)
		}
		echoCheck.SetChecked(cur.EchoCancellation)
		agcCheck.SetChecked(cur.AGC)

		rc := cur.DefaultRoomConfig.Sanitize()
		maxDistSlider.SetValue(float64(rc.MaxDistance))
		minDistSlider.SetValue(float64(rc.MinDistance))
		if rc.FalloffCurve == proximity.FalloffLinear {
			curveSelect.SetSelected(optFalloffLin)
		} else {
			curveSelect.SetSelected(optFalloffExp)
		}
		rolloffSlider.SetValue(float64(rc.RolloffFactor))
		wallsCheck.SetChecked(rc.WallsBlockAudio)
		wallAttenSlider.SetValue(float64(rc.WallAttenuation))
		commsCheck.SetChecked(rc.DisableVoiceOnComms)
		muteVentCheck.SetChecked(rc.MuteInVent)
		hearVentCheck.SetChecked(rc.HearInVent)
		camsCheck.SetChecked(rc.HearThroughCameras)
		camVolSlider.SetValue(float64(rc.CameraVolumeScale))
		ghostsHearCheck.SetChecked(rc.GhostsHearLiving)
		ghostsProxCheck.SetChecked(rc.GhostsHearLivingProximity)
		ghostsVolSlider.SetValue(float64(rc.GhostsHearLivingVolume))
		introMuteCheck.SetChecked(rc.MuteDuringIntro)

		updating = false

		syncDeviceSelections()
		syncMuteHotkey()
		syncDeafHotkey()
		syncPTTHotkey()
		updateInputControlStates()
	}

	syncWidgetsToUI()

	// Wire widget callbacks after initial sync.
	enabledCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.Enabled = b
		persistAndApply()
	}
	autoJoinCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.AutoJoin = b
		persistAndApply()
	}
	spatialSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		if sel == optSpatialStereo {
			cur.SpatialMode = proximity.SpatialModeStereoDSP
		} else {
			cur.SpatialMode = proximity.SpatialModeVolumeOnly
		}
		persistAndApply()
	}

	importDiscordBtn.OnTapped = func() {
		if s.state.Core == nil || s.state.Core.DiscordService == nil {
			s.state.ShowInfoDialog(
				lang.LocalizeKey("settings.voice.import_discord.title", "Import from Discord"),
				lang.LocalizeKey("settings.voice.import_discord.not_ready", "Please connect and log in to Discord in Account settings first."),
			)
			return
		}
		ds := s.state.Core.DiscordService
		if !ds.IsReady() || !ds.IsLoggedIn() {
			s.state.ShowInfoDialog(
				lang.LocalizeKey("settings.voice.import_discord.title", "Import from Discord"),
				lang.LocalizeKey("settings.voice.import_discord.not_ready", "Please connect and log in to Discord in Account settings first."),
			)
			return
		}

		importDiscordBtn.Disable()
		ds.FetchDiscordClientVoiceSettings(func(cs *discord.ClientVoiceSettings, err error) {
			fyne.Do(func() {
				importDiscordBtn.Enable()
				if err != nil || cs == nil {
					s.state.ShowErrorDialog(fmt.Errorf("%s: %w", lang.LocalizeKey("settings.voice.import_discord.failed", "Failed to fetch Discord voice settings"), err))
					return
				}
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
				syncWidgetsToUI()
				persistAndApply()
				s.state.ShowInfoDialog(
					lang.LocalizeKey("settings.voice.import_discord.title", "Import from Discord"),
					lang.LocalizeKey("settings.voice.import_discord.success", "Imported voice settings from the Discord client."),
				)
			})
		})
	}

	inputSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		id := findDeviceID(inputEntries, sel)
		cur.InputDeviceID = id
		persistAndApply()
		if id == "" && s.state.Core != nil && s.state.Core.DiscordService != nil {
			ds := s.state.Core.DiscordService
			ds.SetInputDevice(ds.DefaultAudioDeviceID(), nil)
		}
		if tester.IsMicTesting() {
			startMicTest()
		}
	}
	outputSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		id := findDeviceID(outputEntries, sel)
		cur.OutputDeviceID = id
		persistAndApply()
		if id == "" && s.state.Core != nil && s.state.Core.DiscordService != nil {
			ds := s.state.Core.DiscordService
			ds.SetOutputDevice(ds.DefaultAudioDeviceID(), nil)
		}
		if tester.IsMicTesting() {
			startMicTest()
		}
	}
	refreshDevicesBtn.OnTapped = refreshDevices

	inputVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.InputVolume = float32(v)
		tester.SetVolumes(cur.InputVolume, cur.OutputVolume)
		schedulePersistAndApply()
	}
	outputVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.OutputVolume = float32(v)
		tester.SetVolumes(cur.InputVolume, cur.OutputVolume)
		schedulePersistAndApply()
	}
	noAudioAlertCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.NoAudioAlert = b
		persistAndApply()
	}

	inputModeSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		if sel == optModePTT {
			cur.InputMode = proximity.InputModePTT
		} else {
			cur.InputMode = proximity.InputModeVAD
		}
		updateInputControlStates()
		persistAndApply()
	}
	vadAutoCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.VADAuto = b
		updateInputControlStates()
		persistAndApply()
	}
	vadThreshSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.VADThreshold = float32(v)
		schedulePersistAndApply()
	}
	pttDelaySlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.PTTReleaseDelayMs = uint32(v)
		schedulePersistAndApply()
	}
	noiseSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		switch sel {
		case optNoiseKrisp:
			cur.NoiseMode = discord.NoiseModeKrisp
		case optNoiseNone:
			cur.NoiseMode = discord.NoiseModeNone
		default:
			cur.NoiseMode = discord.NoiseModeWebRTC
		}
		persistAndApply()
	}
	echoCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.EchoCancellation = b
		persistAndApply()
	}
	agcCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.AGC = b
		persistAndApply()
	}

	maxDistSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MaxDistance = float32(v)
		schedulePersistAndApply()
	}
	minDistSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MinDistance = float32(v)
		schedulePersistAndApply()
	}
	curveSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		if sel == optFalloffLin {
			cur.DefaultRoomConfig.FalloffCurve = proximity.FalloffLinear
		} else {
			cur.DefaultRoomConfig.FalloffCurve = proximity.FalloffExponential
		}
		persistAndApply()
	}
	rolloffSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.RolloffFactor = float32(v)
		schedulePersistAndApply()
	}
	wallsCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.WallsBlockAudio = b
		persistAndApply()
	}
	wallAttenSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.WallAttenuation = float32(v)
		schedulePersistAndApply()
	}
	commsCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.DisableVoiceOnComms = b
		persistAndApply()
	}
	muteVentCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MuteInVent = b
		persistAndApply()
	}
	hearVentCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.HearInVent = b
		persistAndApply()
	}
	camsCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.HearThroughCameras = b
		persistAndApply()
	}
	camVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.CameraVolumeScale = float32(v)
		schedulePersistAndApply()
	}
	ghostsHearCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLiving = b
		persistAndApply()
	}
	ghostsProxCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLivingProximity = b
		persistAndApply()
	}
	ghostsVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLivingVolume = float32(v)
		schedulePersistAndApply()
	}
	introMuteCheck.OnChanged = func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MuteDuringIntro = b
		persistAndApply()
	}
	resetRulesBtn.OnTapped = func() {
		cur.DefaultRoomConfig = proximity.DefaultRoomConfig()
		syncWidgetsToUI()
		persistAndApply()
	}

	// Listen for device changes and initial Discord SDK readiness.
	if s.state.Core != nil && s.state.Core.DiscordService != nil {
		ds := s.state.Core.DiscordService
		ds.AddDeviceChangeCallback(func(inputs, outputs []discord.AudioDeviceInfo) {
			fyne.Do(func() {
				applyDeviceLists(inputs, outputs)
			})
		})
		if ds.IsReady() {
			refreshDevices()
		} else {
			deviceStatusLabel.SetText(lang.LocalizeKey("settings.voice.devices_waiting", "Waiting for Discord SDK initialization..."))
			go func() {
				ds.WaitReady()
				fyne.Do(func() {
					refreshDevices()
				})
			}()
		}
	}

	generalCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.general", "Proximity Voice General"),
		"",
		container.NewVBox(
			enabledCheck,
			autoJoinCheck,
			settingsEntry(lang.LocalizeKey("settings.voice.spatial_mode", "Spatialization Mode"), spatialSelect),
			newHintLabel(lang.LocalizeKey("settings.voice.spatial_mode.hint", "Stereo Panning & Wall Filter uses real-time PCM processing. Switch back to Volume Only if you experience audio glitches.")),
			container.NewHBox(importDiscordBtn, debugSessionBtn, layout.NewSpacer()),
		),
	)

	devicesCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.devices", "Audio Devices & Volume"),
		"",
		container.NewVBox(
			settingsEntry(lang.LocalizeKey("settings.voice.input_device", "Input Device"), inputSelect),
			settingsEntry(lang.LocalizeKey("settings.voice.output_device", "Output Device"), outputSelect),
			container.NewBorder(nil, nil, refreshDevicesBtn, nil, deviceStatusLabel),
			settingsEntry(lang.LocalizeKey("settings.voice.input_volume", "Microphone Volume"), inputVolSlider.row),
			settingsEntry(lang.LocalizeKey("settings.voice.output_volume", "Output Volume"), outputVolSlider.row),
			noAudioAlertCheck,
			widget.NewSeparator(),
			widget.NewLabelWithStyle(lang.LocalizeKey("settings.voice.test.title", "Device Test"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			newHintLabel(lang.LocalizeKey("settings.voice.test.hint", "Verify microphone input levels and speaker test sound output.")),
			container.NewHBox(micTestBtn, outputTestBtn, layout.NewSpacer()),
			micLoopbackCheck,
			container.NewBorder(nil, nil, nil, micDBLabel, micLevelBar),
			testStatusLabel,
		),
	)

	processingCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.input_processing", "Input Mode & Audio Processing"),
		"",
		container.NewVBox(
			settingsEntry(lang.LocalizeKey("settings.voice.input_mode", "Input Mode"), inputModeSelect),
			vadAutoCheck,
			settingsEntry(lang.LocalizeKey("settings.voice.vad_threshold", "Voice Activity Threshold"), vadThreshSlider.row),
			settingsEntry(lang.LocalizeKey("settings.voice.ptt_delay", "Push-to-Talk Release Delay"), pttDelaySlider.row),
			widget.NewSeparator(),
			settingsEntry(lang.LocalizeKey("settings.voice.noise_mode", "Noise Reduction"), noiseSelect),
			echoCheck,
			agcCheck,
		),
	)

	hotkeysCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.hotkeys", "Global Hotkeys"),
		"",
		container.NewVBox(
			newHintLabel(lang.LocalizeKey("settings.voice.hotkeys.hint", "Works even while Among Us is focused. Mouse4/Mouse5 and modifier combinations (Ctrl/Alt/Shift) are supported.")),
			muteHotkeyRow,
			deafHotkeyRow,
			pttHotkeyRow,
		),
	)

	roomRulesCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.room_rules", "Default Room Proximity Rules (Host)"),
		"",
		container.NewVBox(
			newHintLabel(lang.LocalizeKey("settings.voice.room_rules.hint", "Applied automatically when you are the host of an Among Us room and synced to all voice participants.")),
			settingsEntry(lang.LocalizeKey("voice.rule.max_distance", "Max Hearing Distance"), maxDistSlider.row),
			settingsEntry(lang.LocalizeKey("voice.rule.min_distance", "Full Volume Distance"), minDistSlider.row),
			settingsEntry(lang.LocalizeKey("voice.rule.falloff_curve", "Falloff Curve"), curveSelect),
			settingsEntry(lang.LocalizeKey("voice.rule.rolloff", "Rolloff Exponent"), rolloffSlider.row),
			wallsCheck,
			settingsEntry(lang.LocalizeKey("voice.rule.wall_atten", "Wall Attenuation (0-1)"), wallAttenSlider.row),
			commsCheck,
			muteVentCheck,
			hearVentCheck,
			camsCheck,
			settingsEntry(lang.LocalizeKey("voice.rule.cam_vol", "Camera Volume Scale"), camVolSlider.row),
			ghostsHearCheck,
			ghostsProxCheck,
			settingsEntry(lang.LocalizeKey("voice.rule.ghost_vol", "Ghost Hearing Scale"), ghostsVolSlider.row),
			introMuteCheck,
			container.NewHBox(resetRulesBtn, layout.NewSpacer()),
		),
	)

	content := container.NewVBox(
		generalCard,
		devicesCard,
		processingCard,
		hotkeysCard,
		roomRulesCard,
	)
	return container.NewVScroll(container.NewPadded(content)), stopVoiceTest
}

type labeledSlider struct {
	slider *widget.Slider
	label  *widget.Label
	row    *fyne.Container
	format func(float64) string
	cb     func(float64)
}

func newLabeledSlider(min, max, step float64, format func(float64) string) *labeledSlider {
	ls := &labeledSlider{
		slider: widget.NewSlider(min, max),
		label:  widget.NewLabel(format(min)),
		format: format,
	}
	ls.slider.Step = step
	ls.label.Alignment = fyne.TextAlignTrailing
	ls.row = container.NewBorder(nil, nil, nil, ls.label, ls.slider)
	ls.slider.OnChanged = func(v float64) {
		ls.label.SetText(ls.format(v))
		if ls.cb != nil {
			ls.cb(v)
		}
	}
	return ls
}

func (ls *labeledSlider) SetValue(v float64) {
	ls.slider.SetValue(v)
	ls.label.SetText(ls.format(v))
}

func buildDeviceEntries(devs []discord.AudioDeviceInfo, defaultLabel, defaultBadge, savedID, unavailableSuffix string) ([]voiceDeviceEntry, string) {
	entries := make([]voiceDeviceEntry, 0, len(devs)+2)
	entries = append(entries, voiceDeviceEntry{id: "", label: defaultLabel})

	usedLabels := map[string]int{defaultLabel: 1}
	var systemDefaultID string
	var foundSaved bool

	for _, dev := range devs {
		if dev.ID == "" {
			continue
		}
		if dev.ID == savedID {
			foundSaved = true
		}
		if dev.IsDefault && systemDefaultID == "" {
			systemDefaultID = dev.ID
		}
		base := dev.Name
		if base == "" {
			base = dev.ID
		}
		if dev.IsDefault {
			base = fmt.Sprintf("%s (%s)", base, defaultBadge)
		}
		label := base
		if cnt := usedLabels[label]; cnt > 0 {
			label = fmt.Sprintf("%s (#%d)", base, cnt+1)
		}
		usedLabels[base]++
		usedLabels[label] = 1
		entries = append(entries, voiceDeviceEntry{id: dev.ID, label: label})
	}

	if savedID != "" && !foundSaved {
		label := fmt.Sprintf("%s (%s)", savedID, unavailableSuffix)
		entries = append(entries, voiceDeviceEntry{id: savedID, label: label})
	}

	return entries, systemDefaultID
}

func findDeviceLabel(entries []voiceDeviceEntry, id string) string {
	for _, e := range entries {
		if e.id == id {
			return e.label
		}
	}
	if len(entries) > 0 {
		return entries[0].label
	}
	return ""
}

func findDeviceID(entries []voiceDeviceEntry, label string) string {
	for _, e := range entries {
		if e.label == label {
			return e.id
		}
	}
	return ""
}
