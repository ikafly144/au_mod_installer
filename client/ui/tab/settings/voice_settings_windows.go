//go:build windows

package settings

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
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

	voiceRefresh := &settingsPageRefresher{}
	row := func(title string, ctrl fyne.CanvasObject) fyne.CanvasObject {
		return settingsEntryWithRefresh(title, ctrl, voiceRefresh.Request)
	}

	var updating bool
	var saveMu sync.Mutex
	var saveTimer *time.Timer
	var pendingRoomRules bool
	var syncDistanceSliders func(proximity.RoomConfig)
	var syncRoomConfigWidgets func(proximity.RoomConfig)

	persistAndApply := func(roomRulesChanged bool) {
		saveMu.Lock()
		if saveTimer != nil {
			saveTimer.Stop()
			saveTimer = nil
		}
		flushRules := pendingRoomRules || roomRulesChanged
		pendingRoomRules = false
		saveMu.Unlock()

		latest := uicommon.LoadVoicePreferences()
		cur.UserPrefs = latest.UserPrefs
		if flushRules {
			sanitized := cur.DefaultRoomConfig.Sanitize()
			if sanitized.MaxDistance != cur.DefaultRoomConfig.MaxDistance || sanitized.MinDistance != cur.DefaultRoomConfig.MinDistance {
				cur.DefaultRoomConfig = sanitized
				if syncDistanceSliders != nil {
					syncDistanceSliders(sanitized)
				}
			} else {
				cur.DefaultRoomConfig = sanitized
			}
		} else {
			cur.DefaultRoomConfig = latest.DefaultRoomConfig
			if syncRoomConfigWidgets != nil {
				syncRoomConfigWidgets(latest.DefaultRoomConfig)
			}
		}
		cur.Save()
		s.state.ApplyVoicePreferences(cur)
	}

	schedulePersistAndApply := func(roomRulesChanged bool) {
		saveMu.Lock()
		pendingRoomRules = pendingRoomRules || roomRulesChanged
		if saveTimer != nil {
			saveTimer.Stop()
		}
		saveTimer = time.AfterFunc(150*time.Millisecond, func() {
			fyne.Do(func() {
				persistAndApply(false)
			})
		})
		saveMu.Unlock()
	}

	// --- Section 1: General ---
	enabledCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.enabled", "Enable Proximity Voice Chat"), nil, voiceRefresh.Request)
	autoJoinCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.auto_join", "Auto-join VC when entering a room"), nil, voiceRefresh.Request)

	stereoEnabledCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.stereo_enabled", "Enable Stereo Spatial Audio (Left/Right Panning)"), nil, voiceRefresh.Request)

	debugSessionBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("settings.voice.debug_button", "Voice Diagnostics"),
		theme.InfoIcon(),
		func() {
			uicommon.ShowVoiceDebugDialog(s.state)
		},
	)
	debugBtnRow := newWrapRow(voiceRefresh.Request, debugSessionBtn)
	initialDebugVisible := cur.DefaultRoomConfig.DebugMode
	if s.state.Core != nil && s.state.Core.Proximity != nil {
		initialDebugVisible = s.state.Core.Proximity.SnapshotViewState().ActiveConfig.DebugMode
	}
	if !initialDebugVisible {
		debugBtnRow.Hide()
	}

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
	noAudioAlertCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.no_audio_alert", "Warn if no microphone input is detected"), nil, voiceRefresh.Request)

	// Device test controls
	micStartLabel := lang.LocalizeKey("settings.voice.test.mic_start", "Start Mic Test")
	micStopLabel := lang.LocalizeKey("settings.voice.test.mic_stop", "Stop Mic Test")
	outputPlayLabel := lang.LocalizeKey("settings.voice.test.output_play", "Play Test Sound")
	outputPlayingLabel := lang.LocalizeKey("settings.voice.test.output_playing", "Playing...")

	micTestBtn := widget.NewButtonWithIcon(micStartLabel, theme.MediaRecordIcon(), nil)
	micLoopbackCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.test.loopback", "Play back my voice (loopback)"), nil, voiceRefresh.Request)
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
	var micTestGen uint64
	var toneMu sync.Mutex
	var toneCancel context.CancelFunc
	var toneGen uint64
	cancelToneTest := func() {
		toneMu.Lock()
		toneGen++
		cancel := toneCancel
		toneCancel = nil
		toneMu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	stopMicTest := func() {
		micTestGen++
		if tester.IsMicTesting() {
			tester.StopMicTest()
		}
		resetMicMeterUI()
	}
	startMicTest := func() {
		micTestGen++
		gen := micTestGen
		testStatusLabel.SetText("")
		err := tester.StartMicTest(
			resolveTestInputID(),
			resolveTestOutputID(),
			micLoopbackCheck.Checked(),
			cur.InputVolume,
			cur.OutputVolume,
			func(level01 float64, dBFS float64) {
				fyne.Do(func() {
					if gen != micTestGen || !tester.IsMicTesting() {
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
					if gen != micTestGen {
						return
					}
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
		cancelToneTest()
		micTestGen++
		tester.Close()
		resetMicMeterUI()
		outputTestBtn.SetText(outputPlayLabel)
		outputTestBtn.Enable()
	}

	micTestBtn.OnTapped = func() {
		if tester.IsMicTesting() {
			stopMicTest()
		} else {
			startMicTest()
		}
	}
	micLoopbackCheck.SetOnChanged(func(_ bool) {
		if tester.IsMicTesting() {
			startMicTest()
		}
	})
	outputTestBtn.OnTapped = func() {
		testStatusLabel.SetText("")
		outputTestBtn.Disable()
		outputTestBtn.SetText(outputPlayingLabel)
		outID := resolveTestOutputID()
		outVol := cur.OutputVolume
		toneCtx, cancel := context.WithCancel(context.Background())
		toneMu.Lock()
		prev := toneCancel
		toneGen++
		gen := toneGen
		toneCancel = cancel
		toneMu.Unlock()
		if prev != nil {
			prev()
		}
		go func() {
			defer cancel()
			err := tester.PlayTestTone(toneCtx, outID, outVol)
			toneMu.Lock()
			isCurrent := toneGen == gen
			if isCurrent {
				toneCancel = nil
			}
			toneMu.Unlock()
			if !isCurrent {
				return
			}
			fyne.Do(func() {
				toneMu.Lock()
				stillCurrent := toneGen == gen
				toneMu.Unlock()
				if !stillCurrent {
					return
				}
				outputTestBtn.SetText(outputPlayLabel)
				outputTestBtn.Enable()
				if err != nil && !errors.Is(err, context.Canceled) {
					testStatusLabel.SetText(lang.LocalizeKey(
						"settings.voice.test.error",
						"Device test error: {{.Error}}",
						map[string]any{"Error": err.Error()},
					))
				}
			})
		}()
	}

	// --- Section 3: Input Mode & Processing ---
	optModeVAD := lang.LocalizeKey("settings.voice.input_mode.vad", "Voice Activity")
	optModePTT := lang.LocalizeKey("settings.voice.input_mode.ptt", "Push-to-Talk")
	inputModeSelect := widget.NewSelect([]string{optModeVAD, optModePTT}, nil)

	vadAutoCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.vad_auto", "Automatic Voice Activity Sensitivity"), nil, voiceRefresh.Request)
	vadThreshSlider := newLabeledSlider(-100, 0, 1, func(v float64) string {
		return fmt.Sprintf("%.0f dB", v)
	})
	pttDelaySlider := newLabeledSlider(0, 1000, 10, func(v float64) string {
		return fmt.Sprintf("%.0f ms", v)
	})

	optNoiseKrisp := lang.LocalizeKey("settings.voice.noise.krisp", "Krisp (AI Noise Suppression)")
	optNoiseWebRTC := lang.LocalizeKey("settings.voice.noise.webrtc", "Standard (WebRTC)")
	optNoiseNone := lang.LocalizeKey("settings.voice.noise.none", "Off")
	noiseSelect := widget.NewSelect([]string{optNoiseKrisp, optNoiseWebRTC, optNoiseNone}, nil)

	echoCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.echo_cancel", "Enable Echo Cancellation"), nil, voiceRefresh.Request)
	agcCheck := newWrappedCheck(lang.LocalizeKey("settings.voice.agc", "Enable Automatic Gain Control (AGC)"), nil, voiceRefresh.Request)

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
		bindLabel := lang.LocalizeKey("settings.voice.hotkey.bind", "Set")
		clearLabel := lang.LocalizeKey("settings.voice.hotkey.clear", "Clear")
		capturingLabel := lang.LocalizeKey("settings.voice.hotkey.capturing", "Waiting...")

		valueLabel := widget.NewLabel(unsetLabel)
		valueLabel.TextStyle = fyne.TextStyle{Monospace: true}
		valueLabel.Wrapping = fyne.TextWrapOff
		valueLabel.Truncation = fyne.TextTruncateEllipsis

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
						persistAndApply(false)
					}
				})
			}()
		})

		clearBtn := widget.NewButton(clearLabel, func() {
			set("")
			syncLabel()
			persistAndApply(false)
		})
		clearBtn.Importance = widget.LowImportance

		ctrl := container.NewBorder(
			nil, nil,
			nil,
			container.NewHBox(bindBtn, clearBtn),
			valueLabel,
		)
		return row(title, ctrl), syncLabel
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
	syncDistanceSliders = func(rc proximity.RoomConfig) {
		updating = true
		maxDistSlider.SetValue(float64(rc.MaxDistance))
		minDistSlider.SetValue(float64(rc.MinDistance))
		updating = false
	}
	optFalloffExp := lang.LocalizeKey("settings.voice.falloff.exponential", "Exponential")
	optFalloffLin := lang.LocalizeKey("settings.voice.falloff.linear", "Linear")
	curveSelect := widget.NewSelect([]string{optFalloffExp, optFalloffLin}, nil)

	rolloffSlider := newLabeledSlider(0.5, 5.0, 0.1, func(v float64) string {
		return fmt.Sprintf("%.2f", v)
	})
	wallsCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.walls_block", "Walls Block Audio"), nil, voiceRefresh.Request)
	wallAttenSlider := newLabeledSlider(0, 1, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	commsCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.comms_mute", "Mute During Comms Sabotage"), nil, voiceRefresh.Request)
	muteVentCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.mute_in_vent", "Mute Players Inside Vents"), nil, voiceRefresh.Request)
	hearVentCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.hear_in_vent", "Players in Vents Can Hear Outside"), nil, voiceRefresh.Request)
	camsCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.hear_cameras", "Hear Through Security Cameras"), nil, voiceRefresh.Request)
	camVolSlider := newLabeledSlider(0, 1.5, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	ghostsHearCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.ghosts_hear_living", "Ghosts Can Hear Living Players"), nil, voiceRefresh.Request)
	ghostsProxCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.ghosts_proximity", "Apply Proximity to Ghosts Hearing Living"), nil, voiceRefresh.Request)
	ghostsVolSlider := newLabeledSlider(0, 1.5, 0.05, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v*100)
	})
	introMuteCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.mute_intro", "Mute During Role Intro"), nil, voiceRefresh.Request)
	debugModeCheck := newWrappedCheck(lang.LocalizeKey("voice.rule.debug_mode", "Enable Debug Features"), nil, voiceRefresh.Request)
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

	syncRoomConfigWidgets = func(rc proximity.RoomConfig) {
		prevUpdating := updating
		updating = true
		rc = rc.Sanitize()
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
		debugModeCheck.SetChecked(rc.DebugMode)
		updating = prevUpdating
	}

	syncWidgetsToUI := func() {
		updating = true

		enabledCheck.SetChecked(cur.Enabled)
		autoJoinCheck.SetChecked(cur.AutoJoin)
		stereoEnabledCheck.SetChecked(cur.StereoEnabled)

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

		syncRoomConfigWidgets(cur.DefaultRoomConfig)

		updating = false

		syncDeviceSelections()
		syncMuteHotkey()
		syncDeafHotkey()
		syncPTTHotkey()
		updateInputControlStates()
	}

	syncWidgetsToUI()

	// Wire widget callbacks after initial sync.
	enabledCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.Enabled = b
		persistAndApply(false)
	})
	autoJoinCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.AutoJoin = b
		persistAndApply(false)
	})
	stereoEnabledCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.StereoEnabled = b
		persistAndApply(false)
	})

	inputSelect.OnChanged = func(sel string) {
		if updating {
			return
		}
		id := findDeviceID(inputEntries, sel)
		cur.InputDeviceID = id
		persistAndApply(false)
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
		persistAndApply(false)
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
		schedulePersistAndApply(false)
	}
	outputVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.OutputVolume = float32(v)
		tester.SetVolumes(cur.InputVolume, cur.OutputVolume)
		schedulePersistAndApply(false)
	}
	noAudioAlertCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.NoAudioAlert = b
		persistAndApply(false)
	})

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
		persistAndApply(false)
	}
	vadAutoCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.VADAuto = b
		updateInputControlStates()
		persistAndApply(false)
	})
	vadThreshSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.VADThreshold = float32(v)
		schedulePersistAndApply(false)
	}
	pttDelaySlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.PTTReleaseDelayMs = uint32(v)
		schedulePersistAndApply(false)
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
		persistAndApply(false)
	}
	echoCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.EchoCancellation = b
		persistAndApply(false)
	})
	agcCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.AGC = b
		persistAndApply(false)
	})

	maxDistSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MaxDistance = float32(v)
		schedulePersistAndApply(true)
	}
	minDistSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MinDistance = float32(v)
		schedulePersistAndApply(true)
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
		persistAndApply(true)
	}
	rolloffSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.RolloffFactor = float32(v)
		schedulePersistAndApply(true)
	}
	wallsCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.WallsBlockAudio = b
		persistAndApply(true)
	})
	wallAttenSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.WallAttenuation = float32(v)
		schedulePersistAndApply(true)
	}
	commsCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.DisableVoiceOnComms = b
		persistAndApply(true)
	})
	muteVentCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MuteInVent = b
		persistAndApply(true)
	})
	hearVentCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.HearInVent = b
		persistAndApply(true)
	})
	camsCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.HearThroughCameras = b
		persistAndApply(true)
	})
	camVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.CameraVolumeScale = float32(v)
		schedulePersistAndApply(true)
	}
	ghostsHearCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLiving = b
		persistAndApply(true)
	})
	ghostsProxCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLivingProximity = b
		persistAndApply(true)
	})
	ghostsVolSlider.cb = func(v float64) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.GhostsHearLivingVolume = float32(v)
		schedulePersistAndApply(true)
	}
	introMuteCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.MuteDuringIntro = b
		persistAndApply(true)
	})
	debugModeCheck.SetOnChanged(func(b bool) {
		if updating {
			return
		}
		cur.DefaultRoomConfig.DebugMode = b
		persistAndApply(true)
	})
	resetRulesBtn.OnTapped = func() {
		cur.DefaultRoomConfig = proximity.DefaultRoomConfig()
		syncWidgetsToUI()
		persistAndApply(true)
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

	if s.state.Core != nil && s.state.Core.Proximity != nil {
		prox := s.state.Core.Proximity
		lastDebugVis := initialDebugVisible
		listenerID := prox.AddViewStateListener(func(vs proximity.ViewState) {
			show := vs.ActiveConfig.DebugMode
			fyne.Do(func() {
				if show == lastDebugVis {
					return
				}
				lastDebugVis = show
				if show {
					debugBtnRow.Show()
				} else {
					debugBtnRow.Hide()
				}
				voiceRefresh.Request()
			})
		})
		s.state.RegisterVoiceCleanup(func() {
			prox.RemoveViewStateListener(listenerID)
		})
	}

	generalCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.general", "Proximity Voice General"),
		"",
		container.NewVBox(
			enabledCheck,
			autoJoinCheck,
			stereoEnabledCheck,
			newHintLabel(lang.LocalizeKey("settings.voice.stereo_enabled.hint", "Pans voice left and right based on player position. Distance attenuation and wall muffling remain active even when disabled.")),
			debugBtnRow,
		),
	)

	devicesCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.devices", "Audio Devices & Volume"),
		"",
		container.NewVBox(
			row(lang.LocalizeKey("settings.voice.input_device", "Input Device"), inputSelect),
			row(lang.LocalizeKey("settings.voice.output_device", "Output Device"), outputSelect),
			container.NewVBox(
				newWrapRow(voiceRefresh.Request, refreshDevicesBtn),
				deviceStatusLabel,
			),
			row(lang.LocalizeKey("settings.voice.input_volume", "Input Volume"), inputVolSlider.row),
			row(lang.LocalizeKey("settings.voice.output_volume", "Output Volume"), outputVolSlider.row),
			noAudioAlertCheck,
			widget.NewSeparator(),
			widget.NewLabelWithStyle(lang.LocalizeKey("settings.voice.test.title", "Device Test"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
			newHintLabel(lang.LocalizeKey("settings.voice.test.hint", "Verify microphone input levels and speaker test sound output.")),
			newWrapRow(voiceRefresh.Request, micTestBtn, outputTestBtn),
			micLoopbackCheck,
			container.NewBorder(nil, nil, nil, fixedWidthBox(settingsSliderValueWidth, micDBLabel), micLevelBar),
			testStatusLabel,
		),
	)

	processingCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.input_processing", "Input Mode & Audio Processing"),
		"",
		container.NewVBox(
			row(lang.LocalizeKey("settings.voice.input_mode", "Input Mode"), inputModeSelect),
			vadAutoCheck,
			row(lang.LocalizeKey("settings.voice.vad_threshold", "Voice Activity Threshold"), vadThreshSlider.row),
			row(lang.LocalizeKey("settings.voice.ptt_delay", "PTT Release Delay"), pttDelaySlider.row),
			widget.NewSeparator(),
			row(lang.LocalizeKey("settings.voice.noise_mode", "Noise Reduction"), noiseSelect),
			echoCheck,
			agcCheck,
		),
	)

	hotkeysCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.hotkeys", "Global Hotkeys"),
		"",
		container.NewVBox(
			newHintLabel(lang.LocalizeKey("settings.voice.hotkeys.hint", "Works even while Among Us is focused. Supports Mouse4/Mouse5 and modifier keys (Ctrl/Alt/Shift). Press Esc to cancel.")),
			muteHotkeyRow,
			deafHotkeyRow,
			pttHotkeyRow,
		),
	)

	roomRulesCard := widget.NewCard(
		lang.LocalizeKey("settings.voice.card.room_rules", "Default Room Rules (Host)"),
		"",
		container.NewVBox(
			newHintLabel(lang.LocalizeKey("settings.voice.room_rules.hint", "Applied automatically when you are the host of an Among Us room and synced to all voice participants.")),
			row(lang.LocalizeKey("voice.rule.max_distance", "Max Hearing Distance"), maxDistSlider.row),
			row(lang.LocalizeKey("voice.rule.min_distance", "Full Volume Distance"), minDistSlider.row),
			row(lang.LocalizeKey("voice.rule.falloff_curve", "Falloff Curve"), curveSelect),
			row(lang.LocalizeKey("voice.rule.rolloff", "Rolloff Exponent"), rolloffSlider.row),
			wallsCheck,
			row(lang.LocalizeKey("voice.rule.wall_atten", "Wall Attenuation"), wallAttenSlider.row),
			commsCheck,
			muteVentCheck,
			hearVentCheck,
			camsCheck,
			row(lang.LocalizeKey("voice.rule.cam_vol", "Camera Volume"), camVolSlider.row),
			ghostsHearCheck,
			ghostsProxCheck,
			row(lang.LocalizeKey("voice.rule.ghost_vol", "Ghost Hearing Volume"), ghostsVolSlider.row),
			introMuteCheck,
			debugModeCheck,
			newWrapRow(voiceRefresh.Request, resetRulesBtn),
		),
	)

	content := container.NewVBox(
		generalCard,
		devicesCard,
		processingCard,
		hotkeysCard,
		roomRulesCard,
	)
	scroll := container.NewVScroll(container.NewPadded(content))
	voiceRefresh.scroll = scroll
	voiceRefresh.content = content
	return scroll, stopVoiceTest
}

func buildDeviceEntries(devs []discord.AudioDeviceInfo, defaultLabel, defaultBadge, savedID, unavailableSuffix string) ([]voiceDeviceEntry, string) {
	entries := make([]voiceDeviceEntry, 0, len(devs)+2)
	entries = append(entries, voiceDeviceEntry{id: "", label: defaultLabel})

	usedLabels := map[string]bool{defaultLabel: true}
	uniqueLabel := func(base string) string {
		if !usedLabels[base] {
			usedLabels[base] = true
			return base
		}
		for n := 2; ; n++ {
			candidate := fmt.Sprintf("%s (#%d)", base, n)
			if !usedLabels[candidate] {
				usedLabels[candidate] = true
				return candidate
			}
		}
	}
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
		entries = append(entries, voiceDeviceEntry{id: dev.ID, label: uniqueLabel(base)})
	}

	if savedID != "" && !foundSaved {
		base := fmt.Sprintf("%s (%s)", savedID, unavailableSuffix)
		entries = append(entries, voiceDeviceEntry{id: savedID, label: uniqueLabel(base)})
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
