//go:build windows

package launcher

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/client/proximity"
	"github.com/ikafly144/au_mod_installer/client/ui/uicommon"
)

type voicePanel struct {
	launcher *Launcher

	root            *fyne.Container
	statusDot       *canvas.Circle
	statusLabel     *widget.Label
	warningLabel    *widget.Label
	pttBadge        *widget.Label
	joinLeaveBtn    *widget.Button
	muteBtn         *widget.Button
	deafBtn         *widget.Button
	expandBtn       *widget.Button
	drawerBox       *fyne.Container
	debugBtn        *widget.Button
	roomConfigBtn   *widget.Button
	unlinkedLabel   *widget.Label
	participantsBox *fyne.Container
	simBox          *fyne.Container

	expanded      bool
	mu            sync.Mutex
	latestState   proximity.ViewState
	draggingUsers map[uint64]bool
	listenerID    int
}

func newVoicePanel(l *Launcher) *voicePanel {
	vp := &voicePanel{
		launcher:      l,
		draggingUsers: make(map[uint64]bool),
	}
	vp.build()
	if l.state.Core != nil && l.state.Core.Proximity != nil {
		vp.listenerID = l.state.Core.Proximity.AddViewStateListener(func(vs proximity.ViewState) {
			vp.mu.Lock()
			vp.latestState = vs
			vp.mu.Unlock()
			fyne.Do(func() {
				vp.render(vs)
			})
		})
	}
	return vp
}

func (vp *voicePanel) build() {
	vp.statusDot = canvas.NewCircle(color.NRGBA{R: 130, G: 130, B: 130, A: 255})
	dotSizer := canvas.NewRectangle(color.Transparent)
	dotSizer.SetMinSize(fyne.NewSize(10, 10))
	dotContainer := container.NewCenter(container.NewStack(dotSizer, vp.statusDot))

	vp.statusLabel = widget.NewLabel(lang.LocalizeKey("voice.status.idle", "Proximity VC: Idle"))
	vp.statusLabel.Wrapping = fyne.TextWrapOff
	vp.statusLabel.Truncation = fyne.TextTruncateEllipsis

	vp.pttBadge = widget.NewLabel("PTT")
	vp.pttBadge.TextStyle = fyne.TextStyle{Bold: true}
	vp.pttBadge.Hide()

	vp.warningLabel = widget.NewLabel("")
	vp.warningLabel.Wrapping = fyne.TextWrapWord
	vp.warningLabel.Hide()

	vp.joinLeaveBtn = widget.NewButton(lang.LocalizeKey("voice.action.join", "Join VC"), vp.onJoinLeave)
	vp.joinLeaveBtn.Importance = widget.MediumImportance

	vp.muteBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.mute", "Mute"), theme.VolumeUpIcon(), vp.onToggleMute)
	vp.deafBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.deafen", "Deafen"), theme.MediaMusicIcon(), vp.onToggleDeafen)
	vp.expandBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.details", "Details"), theme.MoveUpIcon(), func() {
		vp.setExpanded(!vp.expanded)
	})
	vp.expandBtn.Importance = widget.LowImportance

	rightBar := container.NewHBox(vp.pttBadge, vp.joinLeaveBtn, vp.muteBtn, vp.deafBtn, vp.expandBtn)
	compactBar := container.NewBorder(nil, nil, dotContainer, rightBar, vp.statusLabel)

	vp.debugBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.debug.button", "Debug"), theme.InfoIcon(), func() {
		uicommon.ShowVoiceDebugDialog(vp.launcher.state)
	})
	vp.debugBtn.Importance = widget.LowImportance

	vp.roomConfigBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.room_config.button", "Room Rules"), theme.SettingsIcon(), vp.showRoomConfigDialog)
	vp.roomConfigBtn.Importance = widget.LowImportance

	vp.unlinkedLabel = widget.NewLabel("")
	vp.unlinkedLabel.Wrapping = fyne.TextWrapWord
	vp.unlinkedLabel.Hide()

	vp.participantsBox = container.NewVBox()
	partScroll := container.NewVScroll(vp.participantsBox)
	partScroll.SetMinSize(fyne.NewSize(0, 140))

	vp.simBox = vp.buildSimulatorBox()

	drawerHeader := container.NewBorder(nil, nil,
		widget.NewLabelWithStyle(lang.LocalizeKey("voice.participants.title", "Voice Participants"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewHBox(vp.debugBtn, vp.roomConfigBtn),
	)

	vp.drawerBox = container.NewVBox(
		widget.NewSeparator(),
		drawerHeader,
		vp.unlinkedLabel,
		partScroll,
		vp.simBox,
	)
	vp.drawerBox.Hide()

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	bg.CornerRadius = theme.InputRadiusSize()

	vp.root = container.NewStack(
		bg,
		container.NewPadded(container.NewVBox(
			compactBar,
			vp.warningLabel,
			vp.drawerBox,
		)),
	)
}

func (vp *voicePanel) widget() fyne.CanvasObject {
	return vp.root
}

func (vp *voicePanel) setExpanded(exp bool) {
	vp.expanded = exp
	if exp {
		vp.drawerBox.Show()
		vp.expandBtn.SetIcon(theme.MoveDownIcon())
	} else {
		vp.drawerBox.Hide()
		vp.expandBtn.SetIcon(theme.MoveUpIcon())
	}
	vp.root.Refresh()
}

func (vp *voicePanel) render(vs proximity.ViewState) {
	if !vs.Enabled {
		vp.root.Hide()
		return
	}
	vp.root.Show()

	// Status dot & text
	dotColor := color.NRGBA{R: 130, G: 130, B: 130, A: 255}
	statusText := lang.LocalizeKey("voice.status.idle", "Proximity VC: Idle")
	switch {
	case !vs.DiscordLoggedIn:
		statusText = lang.LocalizeKey("voice.status.not_logged_in", "Proximity VC: Log in to Discord in Settings")
		dotColor = color.NRGBA{R: 180, G: 120, B: 40, A: 255}
	case vs.RateLimited:
		statusText = lang.LocalizeKey("voice.status.rate_limited", "Proximity VC: Rate limited, retrying later")
		dotColor = color.NRGBA{R: 210, G: 70, B: 70, A: 255}
	case vs.CallStatus == proximity.CallStatusConnected:
		dotColor = color.NRGBA{R: 56, G: 170, B: 92, A: 255}
		phaseLabel := localizePhase(vs.Phase, vs.CommsSabotaged, vs.IPCConnected)
		if vs.LobbyCode != "" {
			statusText = fmt.Sprintf("%s (%s)", phaseLabel, vs.LobbyCode)
		} else {
			statusText = phaseLabel
		}
	case vs.CallStatus == proximity.CallStatusJoining || vs.CallStatus == proximity.CallStatusConnecting || vs.CallStatus == proximity.CallStatusReconnecting:
		dotColor = color.NRGBA{R: 220, G: 170, B: 50, A: 255}
		statusText = lang.LocalizeKey("voice.status.connecting", "Proximity VC: Connecting...")
	case vs.InGameRoom:
		dotColor = color.NRGBA{R: 100, G: 140, B: 220, A: 255}
		statusText = lang.LocalizeKey("voice.status.in_room_ready", "Proximity VC: Ready ({{.Code}})", map[string]any{"Code": vs.LobbyCode})
	}
	vp.statusDot.FillColor = dotColor
	vp.statusDot.Refresh()
	vp.statusLabel.SetText(statusText)

	// PTT badge
	if vs.PTTActive {
		vp.pttBadge.Show()
	} else {
		vp.pttBadge.Hide()
	}

	// Warnings
	var warns []string
	if vs.CallStatus == proximity.CallStatusConnected && vs.NoAudioInput {
		warns = append(warns, lang.LocalizeKey("voice.warning.no_audio_input", "Microphone input not detected. Check device settings."))
	}
	if vs.CallStatus == proximity.CallStatusConnected && vs.InGameRoom && !vs.IPCConnected {
		warns = append(warns, lang.LocalizeKey("voice.warning.legacy_ipc", "Proximity data unavailable (running lobby-wide voice fallback; update LobbyUtils for distance audio)."))
	}
	if vs.LastError != "" && !vs.RateLimited {
		warns = append(warns, vs.LastError)
	}
	if len(warns) > 0 {
		vp.warningLabel.SetText(strings.Join(warns, " / "))
		vp.warningLabel.Show()
	} else {
		vp.warningLabel.Hide()
	}

	// Buttons
	if vs.LobbyID != 0 || vs.CallStatus != proximity.CallStatusDisconnected {
		vp.joinLeaveBtn.SetText(lang.LocalizeKey("voice.action.leave", "Leave VC"))
		vp.joinLeaveBtn.Importance = widget.DangerImportance
		vp.joinLeaveBtn.Enable()
	} else if vs.InGameRoom && vs.DiscordLoggedIn {
		vp.joinLeaveBtn.SetText(lang.LocalizeKey("voice.action.join", "Join VC"))
		vp.joinLeaveBtn.Importance = widget.MediumImportance
		vp.joinLeaveBtn.Enable()
	} else {
		vp.joinLeaveBtn.SetText(lang.LocalizeKey("voice.action.join", "Join VC"))
		vp.joinLeaveBtn.Importance = widget.LowImportance
		vp.joinLeaveBtn.Disable()
	}

	if vs.SelfMuted {
		vp.muteBtn.SetText(lang.LocalizeKey("voice.action.unmute", "Muted"))
		vp.muteBtn.SetIcon(theme.VolumeMuteIcon())
		vp.muteBtn.Importance = widget.DangerImportance
	} else {
		vp.muteBtn.SetText(lang.LocalizeKey("voice.action.mute", "Mute"))
		vp.muteBtn.SetIcon(theme.VolumeUpIcon())
		vp.muteBtn.Importance = widget.MediumImportance
	}

	if vs.SelfDeafened {
		vp.deafBtn.SetText(lang.LocalizeKey("voice.action.undeafen", "Deafened"))
		vp.deafBtn.Importance = widget.DangerImportance
	} else {
		vp.deafBtn.SetText(lang.LocalizeKey("voice.action.deafen", "Deafen"))
		vp.deafBtn.Importance = widget.MediumImportance
	}

	if vs.IsHost {
		vp.roomConfigBtn.SetText(lang.LocalizeKey("voice.room_config.button_host", "Room Rules (Host)"))
	} else {
		vp.roomConfigBtn.SetText(lang.LocalizeKey("voice.room_config.button_view", "Room Rules"))
	}

	if len(vs.UnlinkedPlayers) > 0 && vs.InGameRoom && vs.IPCConnected && vs.LobbyID != 0 {
		names := make([]string, 0, len(vs.UnlinkedPlayers))
		for _, p := range vs.UnlinkedPlayers {
			if p.Name != "" {
				names = append(names, p.Name)
			}
		}
		if len(names) > 0 {
			vp.unlinkedLabel.SetText(lang.LocalizeKey("voice.unlinked_players", "Unlinked players: {{.Names}}", map[string]any{"Names": strings.Join(names, ", ")}))
			vp.unlinkedLabel.Show()
		} else {
			vp.unlinkedLabel.Hide()
		}
	} else {
		vp.unlinkedLabel.Hide()
	}

	vp.renderParticipants(vs)
}

func (vp *voicePanel) renderParticipants(vs proximity.ViewState) {
	vp.mu.Lock()
	draggingAny := len(vp.draggingUsers) > 0
	vp.mu.Unlock()
	if draggingAny {
		// Avoid rebuilding the slider widgets mid-drag.
		return
	}

	items := make([]fyne.CanvasObject, 0, len(vs.Participants))
	if len(vs.Participants) == 0 {
		lbl := widget.NewLabel(lang.LocalizeKey("voice.participants.empty", "No voice participants"))
		lbl.Alignment = fyne.TextAlignCenter
		items = append(items, lbl)
	} else {
		for _, part := range vs.Participants {
			p := part
			items = append(items, vp.buildParticipantRow(p, vs.UnlinkedPlayers))
		}
	}
	vp.participantsBox.Objects = items
	vp.participantsBox.Refresh()
}

func (vp *voicePanel) buildParticipantRow(p proximity.ParticipantView, unlinked []proximity.PlayerState) fyne.CanvasObject {
	nameText := p.DisplayName
	if p.IsSelf {
		nameText = fmt.Sprintf("%s (%s)", nameText, lang.LocalizeKey("voice.participant.self", "You"))
	}
	if p.IsSpeaking {
		nameText = "● " + nameText
	}
	nameSeg := &widget.TextSegment{
		Text: nameText,
		Style: widget.RichTextStyle{
			TextStyle: fyne.TextStyle{Bold: p.IsSpeaking},
		},
	}
	if p.IsSpeaking {
		nameSeg.Style.ColorName = theme.ColorNameSuccess
	}
	nameRich := widget.NewRichText(nameSeg)

	metaParts := []string{}
	if p.LinkedPlayer != nil {
		stateTag := lang.LocalizeKey("voice.player.alive", "Alive")
		if p.LinkedPlayer.IsDead {
			stateTag = lang.LocalizeKey("voice.player.dead", "Ghost")
		} else if p.LinkedPlayer.InVent {
			stateTag = lang.LocalizeKey("voice.player.vent", "Vent")
		}
		metaParts = append(metaParts, fmt.Sprintf("%s (%s)", p.LinkedPlayer.Name, stateTag))
	} else {
		metaParts = append(metaParts, lang.LocalizeKey("voice.player.unlinked", "Unlinked"))
	}
	if p.IsSelf {
		if p.IsRemoteDeaf {
			metaParts = append(metaParts, lang.LocalizeKey("voice.self_deaf", "Deaf"))
		} else if p.IsRemoteMuted {
			metaParts = append(metaParts, lang.LocalizeKey("voice.self_mute", "Mic Off"))
		}
		metaLabel := widget.NewLabel(strings.Join(metaParts, " • "))
		metaLabel.TextStyle = fyne.TextStyle{Italic: true}
		return container.NewBorder(nil, nil, nameRich, metaLabel)
	}
	if p.Distance >= 0 {
		metaParts = append(metaParts, fmt.Sprintf("%.1fm", p.Distance))
	}
	if p.EffectiveMuted {
		metaParts = append(metaParts, lang.LocalizeKey("voice.reason."+p.Reason, p.Reason))
	} else {
		metaParts = append(metaParts, fmt.Sprintf("%.0f%%", p.EffectiveGain*100))
	}
	if p.IsRemoteDeaf {
		metaParts = append(metaParts, lang.LocalizeKey("voice.remote_deaf", "Deaf"))
	} else if p.IsRemoteMuted {
		metaParts = append(metaParts, lang.LocalizeKey("voice.remote_mute", "Mic Off"))
	}
	metaLabel := widget.NewLabel(strings.Join(metaParts, " • "))
	metaLabel.TextStyle = fyne.TextStyle{Italic: true}

	volLabel := widget.NewLabel(fmt.Sprintf("%.0f%%", p.UserVolumePct))
	volSlider := widget.NewSlider(0, 200)
	volSlider.Step = 5
	volSlider.Value = float64(p.UserVolumePct)
	volSlider.OnChanged = func(val float64) {
		vp.mu.Lock()
		vp.draggingUsers[p.UserID] = true
		vp.mu.Unlock()
		volLabel.SetText(fmt.Sprintf("%.0f%%", val))
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.SetUserVolume(p.UserID, float32(val))
		}
	}
	volSlider.OnChangeEnded = func(val float64) {
		vp.mu.Lock()
		delete(vp.draggingUsers, p.UserID)
		vp.mu.Unlock()
		uicommon.SaveUserVolume(p.UserID, float32(val))
	}

	muteLabel := lang.LocalizeKey("voice.action.local_mute", "Mute")
	if p.IsLocalMuted {
		muteLabel = lang.LocalizeKey("voice.action.local_unmute", "Unmute")
	}
	localMuteBtn := widget.NewButton(muteLabel, func() {
		next := !p.IsLocalMuted
		uicommon.SaveUserLocalMute(p.UserID, next)
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.SetUserLocalMute(p.UserID, next)
		}
	})
	if p.IsLocalMuted {
		localMuteBtn.Importance = widget.DangerImportance
	}

	controls := container.NewHBox(localMuteBtn)
	if len(unlinked) > 0 && p.LinkedPlayer == nil {
		linkBtn := widget.NewButton(lang.LocalizeKey("voice.action.link_player", "Link"), func() {
			vp.showManualLinkDialog(p, unlinked)
		})
		linkBtn.Importance = widget.LowImportance
		controls.Add(linkBtn)
	}

	sliderRow := container.NewBorder(nil, nil, nil, container.NewHBox(volLabel, controls), volSlider)
	return container.NewVBox(
		container.NewBorder(nil, nil, nameRich, metaLabel),
		sliderRow,
	)
}

func (vp *voicePanel) showManualLinkDialog(part proximity.ParticipantView, unlinked []proximity.PlayerState) {
	options := make([]string, 0, len(unlinked))
	clientIDs := make(map[string]int, len(unlinked))
	for _, u := range unlinked {
		label := fmt.Sprintf("%s (ClientID: %d)", u.Name, u.ClientID)
		options = append(options, label)
		clientIDs[label] = u.ClientID
	}
	sel := widget.NewSelect(options, nil)
	if len(options) > 0 {
		sel.SetSelectedIndex(0)
	}
	dialog.ShowCustomConfirm(
		lang.LocalizeKey("voice.link_dialog.title", "Link Discord User to Player"),
		lang.LocalizeKey("common.save", "Save"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		container.NewVBox(
			widget.NewLabel(part.DisplayName),
			sel,
		),
		func(ok bool) {
			if !ok || sel.Selected == "" {
				return
			}
			if cid := clientIDs[sel.Selected]; cid > 0 && vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
				vp.launcher.state.Core.Proximity.SetManualPlayerLink(part.UserID, cid)
			}
		},
		vp.launcher.state.Window,
	)
}

func (vp *voicePanel) showRoomConfigDialog() {
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()

	cfg := vs.ActiveConfig
	isHost := vs.IsHost || vs.LobbyID == 0

	maxDistEntry := widget.NewEntry()
	maxDistEntry.SetText(fmt.Sprintf("%.2f", cfg.MaxDistance))
	minDistEntry := widget.NewEntry()
	minDistEntry.SetText(fmt.Sprintf("%.2f", cfg.MinDistance))
	rolloffEntry := widget.NewEntry()
	rolloffEntry.SetText(fmt.Sprintf("%.2f", cfg.RolloffFactor))

	curveSelect := widget.NewSelect([]string{string(proximity.FalloffExponential), string(proximity.FalloffLinear)}, nil)
	curveSelect.SetSelected(string(cfg.FalloffCurve))

	wallsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.walls_block", "Walls Block Audio"), nil)
	wallsCheck.SetChecked(cfg.WallsBlockAudio)
	wallAttenEntry := widget.NewEntry()
	wallAttenEntry.SetText(fmt.Sprintf("%.2f", cfg.WallAttenuation))

	commsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.comms_mute", "Disable Voice During Comms Sabotage"), nil)
	commsCheck.SetChecked(cfg.DisableVoiceOnComms)

	muteVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_in_vent", "Mute Players Inside Vents"), nil)
	muteVentCheck.SetChecked(cfg.MuteInVent)

	hearVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_in_vent", "Players in Vents Hear Outside (Muffled)"), nil)
	hearVentCheck.SetChecked(cfg.HearInVent)

	camsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_cameras", "Hear Through Security Cameras"), nil)
	camsCheck.SetChecked(cfg.HearThroughCameras)
	camVolEntry := widget.NewEntry()
	camVolEntry.SetText(fmt.Sprintf("%.2f", cfg.CameraVolumeScale))

	ghostsHearCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_hear_living", "Ghosts Can Hear Living Players"), nil)
	ghostsHearCheck.SetChecked(cfg.GhostsHearLiving)
	ghostsProxCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_proximity", "Ghosts Hear Living with Proximity Distance"), nil)
	ghostsProxCheck.SetChecked(cfg.GhostsHearLivingProximity)
	ghostsVolEntry := widget.NewEntry()
	ghostsVolEntry.SetText(fmt.Sprintf("%.2f", cfg.GhostsHearLivingVolume))

	introMuteCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_intro", "Mute During Role Intro"), nil)
	introMuteCheck.SetChecked(cfg.MuteDuringIntro)

	if !isHost {
		for _, e := range []*widget.Entry{maxDistEntry, minDistEntry, rolloffEntry, wallAttenEntry, camVolEntry, ghostsVolEntry} {
			e.Disable()
		}
		curveSelect.Disable()
		for _, c := range []*widget.Check{wallsCheck, commsCheck, muteVentCheck, hearVentCheck, camsCheck, ghostsHearCheck, ghostsProxCheck, introMuteCheck} {
			c.Disable()
		}
	}

	form := container.NewVScroll(container.NewVBox(
		widget.NewForm(
			widget.NewFormItem(lang.LocalizeKey("voice.rule.max_distance", "Max Hearing Distance"), maxDistEntry),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.min_distance", "Full Volume Distance"), minDistEntry),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.falloff_curve", "Falloff Curve"), curveSelect),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.rolloff", "Rolloff Exponent"), rolloffEntry),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.wall_atten", "Wall Attenuation (0-1)"), wallAttenEntry),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.cam_vol", "Camera Volume Scale"), camVolEntry),
			widget.NewFormItem(lang.LocalizeKey("voice.rule.ghost_vol", "Ghost Hearing Scale"), ghostsVolEntry),
		),
		wallsCheck,
		commsCheck,
		muteVentCheck,
		hearVentCheck,
		camsCheck,
		ghostsHearCheck,
		ghostsProxCheck,
		introMuteCheck,
	))
	form.SetMinSize(fyne.NewSize(460, 420))

	if !isHost {
		d := dialog.NewCustom(
			lang.LocalizeKey("voice.room_config.title_readonly", "Active Room Rules (Host Controlled)"),
			lang.LocalizeKey("common.close", "Close"),
			form,
			vp.launcher.state.Window,
		)
		d.Show()
		return
	}

	d := dialog.NewCustomConfirm(
		lang.LocalizeKey("voice.room_config.title_host", "Edit Room Proximity Rules"),
		lang.LocalizeKey("common.save", "Save"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		form,
		func(save bool) {
			if !save {
				return
			}
			next := cfg
			next.MaxDistance = parseFloat32Or(maxDistEntry.Text, cfg.MaxDistance)
			next.MinDistance = parseFloat32Or(minDistEntry.Text, cfg.MinDistance)
			next.FalloffCurve = proximity.FalloffCurve(curveSelect.Selected)
			next.RolloffFactor = parseFloat32Or(rolloffEntry.Text, cfg.RolloffFactor)
			next.WallsBlockAudio = wallsCheck.Checked
			next.WallAttenuation = parseFloat32Or(wallAttenEntry.Text, cfg.WallAttenuation)
			next.DisableVoiceOnComms = commsCheck.Checked
			next.MuteInVent = muteVentCheck.Checked
			next.HearInVent = hearVentCheck.Checked
			next.HearThroughCameras = camsCheck.Checked
			next.CameraVolumeScale = parseFloat32Or(camVolEntry.Text, cfg.CameraVolumeScale)
			next.GhostsHearLiving = ghostsHearCheck.Checked
			next.GhostsHearLivingProximity = ghostsProxCheck.Checked
			next.GhostsHearLivingVolume = parseFloat32Or(ghostsVolEntry.Text, cfg.GhostsHearLivingVolume)
			next.MuteDuringIntro = introMuteCheck.Checked
			next = next.Sanitize()

			if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
				vp.launcher.state.Core.Proximity.UpdateHostRoomConfig(next)
			}
			prefs := uicommon.LoadVoicePreferences()
			prefs.DefaultRoomConfig = next
			prefs.Save()
		},
		vp.launcher.state.Window,
	)
	d.Show()
}

func (vp *voicePanel) buildSimulatorBox() *fyne.Container {
	sim := vp.launcher.state.VoiceSim
	if sim == nil {
		box := container.NewVBox()
		box.Hide()
		return box
	}

	distLabel := widget.NewLabel("1.5m")
	distSlider := widget.NewSlider(0, 10)
	distSlider.Step = 0.25
	distSlider.Value = 1.5
	distSlider.OnChanged = func(val float64) {
		distLabel.SetText(fmt.Sprintf("%.2fm", val))
		sim.SetRemoteDistance(float32(val))
	}

	phaseSelect := widget.NewSelect([]string{
		string(proximity.PhaseLobby),
		string(proximity.PhaseIntro),
		string(proximity.PhaseTasks),
		string(proximity.PhaseMeeting),
	}, func(s string) {
		sim.SetPhase(proximity.GamePhase(s))
	})
	phaseSelect.SetSelected(string(proximity.PhaseTasks))

	var remoteDead, remoteVent, remoteWall, localDead, localVent, comms, cams bool
	updateFlags := func() {
		sim.SetRemoteFlags(remoteDead, remoteVent, remoteWall)
		sim.SetLocalFlags(localDead, localVent, comms, cams)
	}

	cRemoteDead := widget.NewCheck("Remote Dead", func(b bool) { remoteDead = b; updateFlags() })
	cRemoteVent := widget.NewCheck("Remote Vent", func(b bool) { remoteVent = b; updateFlags() })
	cRemoteWall := widget.NewCheck("Wall Occluded", func(b bool) { remoteWall = b; updateFlags() })
	cLocalDead := widget.NewCheck("Local Dead", func(b bool) { localDead = b; updateFlags() })
	cComms := widget.NewCheck("Comms Sabotage", func(b bool) { comms = b; updateFlags() })
	cCams := widget.NewCheck("Watching Cams", func(b bool) { cams = b; updateFlags() })

	return container.NewVBox(
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Simulator Controls (-proximity-sim)", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewBorder(nil, nil, phaseSelect, distLabel, distSlider),
		container.New(layout.NewGridLayout(3), cRemoteDead, cRemoteVent, cRemoteWall, cLocalDead, cComms, cCams),
	)
}

func (vp *voicePanel) onJoinLeave() {
	if vp.launcher.state.Core == nil || vp.launcher.state.Core.Proximity == nil {
		return
	}
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()
	if vs.LobbyID != 0 || vs.CallStatus != proximity.CallStatusDisconnected {
		vp.launcher.state.Core.Proximity.ManualLeave()
	} else {
		vp.launcher.state.Core.Proximity.ManualJoin()
	}
}

func (vp *voicePanel) onToggleMute() {
	if vp.launcher.state.Core == nil || vp.launcher.state.Core.DiscordService == nil {
		return
	}
	vm := vp.launcher.state.Core.DiscordService.Voice()
	if vm != nil {
		vm.SetSelfMute(!vm.GetSelfMute())
	}
}

func (vp *voicePanel) onToggleDeafen() {
	if vp.launcher.state.Core == nil || vp.launcher.state.Core.DiscordService == nil {
		return
	}
	vm := vp.launcher.state.Core.DiscordService.Voice()
	if vm != nil {
		vm.SetSelfDeaf(!vm.GetSelfDeaf())
	}
}

func localizePhase(phase proximity.GamePhase, comms bool, ipcConnected bool) string {
	if !ipcConnected {
		return lang.LocalizeKey("voice.status.connected_fallback", "VC Active (Lobby Mode)")
	}
	if comms && phase == proximity.PhaseTasks {
		return lang.LocalizeKey("voice.status.connected_comms", "VC Active (Comms Sabotaged)")
	}
	switch phase {
	case proximity.PhaseLobby:
		return lang.LocalizeKey("voice.status.connected_lobby", "VC Active (Lobby)")
	case proximity.PhaseIntro:
		return lang.LocalizeKey("voice.status.connected_intro", "VC Active (Intro)")
	case proximity.PhaseMeeting, proximity.PhaseExile:
		return lang.LocalizeKey("voice.status.connected_meeting", "VC Active (Meeting)")
	case proximity.PhaseTasks:
		return lang.LocalizeKey("voice.status.connected_proximity", "Proximity VC Active")
	default:
		return lang.LocalizeKey("voice.status.connected", "VC Active")
	}
}

func parseFloat32Or(s string, fallback float32) float32 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 32)
	if err != nil {
		return fallback
	}
	return float32(v)
}
