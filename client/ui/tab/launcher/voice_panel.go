//go:build windows

package launcher

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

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
	"github.com/ikafly144/au_mod_installer/client/ui/uitheme"
)

const (
	voiceGridCardWidth    = float32(94)
	voiceGridCardHeight   = float32(128)
	voiceGridIconAreaSize = float32(74)
	voiceGridIconInset    = float32(3)
	voiceGridBadgeSize    = float32(20)
	voiceGridBadgeInset   = float32(2)
	voiceGridScrollHeight = float32(268)
	voiceSubLabelMaxRunes = 14
)

var (
	voiceSpeakingStrokeColor     = color.NRGBA{R: 43, G: 138, B: 74, A: 255}
	voiceBadgeLocalMuteColor     = color.NRGBA{R: 210, G: 65, B: 65, A: 255}
	voiceBadgeRemoteDeafColor    = color.NRGBA{R: 150, G: 35, B: 35, A: 255}
	voiceBadgeRemoteMuteColor    = color.NRGBA{R: 110, G: 115, B: 125, A: 255}
	voiceBadgeUnlinkedBgColor    = color.NRGBA{R: 180, G: 105, B: 14, A: 255}
	voiceBadgeUnconnectedBgColor = color.NRGBA{R: 90, G: 96, B: 108, A: 245}
	voiceStatusIdleColor         = color.NRGBA{R: 130, G: 130, B: 130, A: 255}
	voiceStatusWarnColor         = color.NRGBA{R: 180, G: 120, B: 40, A: 255}
	voiceStatusErrorColor        = color.NRGBA{R: 210, G: 70, B: 70, A: 255}
	voiceStatusConnectedColor    = color.NRGBA{R: 43, G: 138, B: 74, A: 255}
	voiceStatusConnectingColor   = color.NRGBA{R: 184, G: 120, B: 10, A: 255}
	voiceStatusReadyColor        = color.NRGBA{R: 74, G: 120, B: 208, A: 255}
)

const (
	voiceViewHidden = iota
	voiceViewReconnect
	voiceViewControls
)

type participantCardKey struct {
	userID   uint64
	clientID int
	playerID int
}

func cardKeyForParticipant(p proximity.ParticipantView) participantCardKey {
	if p.UserID != 0 {
		return participantCardKey{userID: p.UserID}
	}
	return participantCardKey{clientID: p.ClientID, playerID: p.PlayerID}
}

type voiceBarSnapshot struct {
	initialized     bool
	viewMode        int
	reconnectLogged bool
	reconnectInit   bool
	dotColor        color.NRGBA
	statusText      string
	pttVisible      bool
	warningText     string
	loginInit       bool
	loginBtnVisible bool
	joinVisible     bool
	joinText        string
	joinImportance  widget.Importance
	joinEnabled     bool
	muteText        string
	muteIcon        fyne.Resource
	muteImportance  widget.Importance
	deafText        string
	deafIcon        fyne.Resource
	deafImportance  widget.Importance
	debugInit       bool
	debugVisible    bool
	roomConfigText  string
}

type participantCard struct {
	root               *fyne.Container
	key                participantCardKey
	cardBg             *canvas.Rectangle
	iconImg            *canvas.Image
	unconnectedOverlay *fyne.Container
	localMuteBadge     *fyne.Container
	remoteDeafBadge    *fyne.Container
	remoteMuteBadge    *fyne.Container
	unlinkedBadge      *fyne.Container
	nameLabel          *widget.Label
	subLabel           *uitheme.SecondaryText

	spriteKey       crewSpriteKey
	hasSprite       bool
	lastSpeaking    bool
	hasSpeaking     bool
	lastName        string
	lastSub         string
	lastLocalMute   bool
	lastRemoteDeaf  bool
	lastRemoteMute  bool
	lastUnlinked    bool
	lastUnconnected bool
	hasBadges       bool
	lastPart        proximity.ParticipantView
}

type voiceParticipantGridLayout struct {
	cardSize      fyne.Size
	spacing       float32
	lastCols      int
	onColsChanged func()
}

func (l *voiceParticipantGridLayout) columnCount(width float32) int {
	if l.cardSize.Width <= 0 {
		return 1
	}
	cols := int((width + l.spacing) / (l.cardSize.Width + l.spacing))
	if cols < 1 {
		return 1
	}
	return cols
}

func (l *voiceParticipantGridLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) == 0 {
		return
	}
	cols := l.columnCount(size.Width)
	if cols != l.lastCols {
		l.lastCols = cols
		if l.onColsChanged != nil {
			cb := l.onColsChanged
			fyne.Do(cb)
		}
	}

	gridWidth := float32(cols)*l.cardSize.Width + float32(cols-1)*l.spacing
	offsetX := (size.Width - gridWidth) / 2
	if offsetX < 0 {
		offsetX = 0
	}

	idx := 0
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		row := idx / cols
		col := idx % cols
		x := offsetX + float32(col)*(l.cardSize.Width+l.spacing)
		y := float32(row) * (l.cardSize.Height + l.spacing)
		obj.Move(fyne.NewPos(x, y))
		obj.Resize(l.cardSize)
		idx++
	}
}

func (l *voiceParticipantGridLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if l.cardSize.Width <= 0 || l.cardSize.Height <= 0 {
		return fyne.NewSize(0, 0)
	}
	visibleCount := 0
	for _, obj := range objects {
		if obj.Visible() {
			visibleCount++
		}
	}
	if visibleCount == 0 {
		return fyne.NewSize(l.cardSize.Width, 0)
	}
	cols := max(1, l.lastCols)
	rows := (visibleCount + cols - 1) / cols
	height := float32(rows)*l.cardSize.Height + float32(max(rows-1, 0))*l.spacing
	return fyne.NewSize(l.cardSize.Width, height)
}

type voicePanel struct {
	launcher *Launcher

	root               *fyne.Container
	reconnectBar       *fyne.Container
	reconnectJoinBtn   *widget.Button
	reconnectLoginBtn  *uicommon.DiscordBlurpleButton
	controlsBox        *fyne.Container
	statusDot          *canvas.Circle
	statusLabel        *widget.Label
	warningLabel       *widget.Label
	pttBadge           *widget.Label
	discordLoginBtn    *uicommon.DiscordBlurpleButton
	joinLeaveBtn       *widget.Button
	muteBtn            *widget.Button
	deafBtn            *widget.Button
	expandBtn          *widget.Button
	drawerBox          *fyne.Container
	debugBtn           *widget.Button
	roomConfigBtn      *widget.Button
	emptyLabel         *widget.Label
	participantsGrid   *fyne.Container
	participantsScroll *container.Scroll
	simBox             *fyne.Container

	barState    voiceBarSnapshot
	cards       map[participantCardKey]*participantCard
	cardOrder   []participantCardKey
	spriteCache *crewSpriteCache

	activePromptKind   string
	activePromptRoom   string
	activePromptDialog dialog.Dialog
	activePromptCancel func()
	lastHiddenErrRoom  string
	lastHiddenErrText  string

	mu              sync.Mutex
	expanded        bool
	hasVisibleGhost bool
	ghostAnimFrame  int
	latestState     proximity.ViewState
	ghostAnimCancel context.CancelFunc
	listenerID      int
}

func newVoicePanel(l *Launcher) *voicePanel {
	vp := &voicePanel{
		launcher:    l,
		cards:       make(map[participantCardKey]*participantCard),
		spriteCache: newCrewSpriteCache(),
	}
	vp.build()
	vp.startGhostAnimationLoop()
	if l.state != nil && l.state.Core != nil && l.state.Core.Proximity != nil {
		vp.listenerID = l.state.Core.Proximity.AddViewStateListener(func(vs proximity.ViewState) {
			vp.mu.Lock()
			vp.latestState = vs
			vp.mu.Unlock()
			fyne.Do(func() {
				vp.render(vs)
			})
		})
	}
	if l.state != nil {
		l.state.RegisterVoiceCleanup(func() {
			if vp.ghostAnimCancel != nil {
				vp.ghostAnimCancel()
				vp.ghostAnimCancel = nil
			}
			if vp.listenerID != 0 && l.state.Core != nil && l.state.Core.Proximity != nil {
				l.state.Core.Proximity.RemoveViewStateListener(vp.listenerID)
				vp.listenerID = 0
			}
		})
	}
	return vp
}

func (vp *voicePanel) startGhostAnimationLoop() {
	ctx, cancel := context.WithCancel(context.Background())
	vp.ghostAnimCancel = cancel
	go func() {
		ticker := time.NewTicker(ghostAnimInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				vp.mu.Lock()
				shouldTick := vp.expanded && vp.hasVisibleGhost
				if shouldTick {
					vp.ghostAnimFrame = (vp.ghostAnimFrame + 1) % ghostAnimFrameCount
				}
				frame := vp.ghostAnimFrame
				vp.mu.Unlock()
				if !shouldTick {
					continue
				}
				fyne.Do(func() {
					vp.advanceGhostFrames(frame)
				})
			}
		}
	}()
}

func (vp *voicePanel) advanceGhostFrames(frame int) {
	vp.mu.Lock()
	expanded := vp.expanded
	vp.mu.Unlock()
	if !expanded {
		return
	}
	for _, card := range vp.cards {
		if !card.hasSprite || !card.spriteKey.ghost {
			continue
		}
		if img := vp.spriteCache.Frame(card.spriteKey, frame); img != nil {
			card.iconImg.Image = img
			card.iconImg.Refresh()
		}
	}
}

func (vp *voicePanel) build() {
	vp.statusDot = canvas.NewCircle(voiceStatusIdleColor)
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

	vp.discordLoginBtn = uicommon.NewDiscordBlurpleButton(lang.LocalizeKey("settings.discord_login", "Sign in with Discord"), func() {
		uicommon.StartDiscordAccountLinking(vp.launcher.state, nil)
	})
	vp.discordLoginBtn.Hide()

	vp.joinLeaveBtn = widget.NewButton(lang.LocalizeKey("voice.action.join", "Join VC"), vp.onJoinLeave)
	vp.joinLeaveBtn.Importance = widget.MediumImportance

	vp.muteBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.mute", "Mute"), voiceMicIcon, vp.onToggleMute)
	vp.deafBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.deafen", "Deafen"), voiceHeadphonesIcon, vp.onToggleDeafen)
	vp.expandBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.details", "Details"), theme.MoveUpIcon(), func() {
		vp.mu.Lock()
		next := !vp.expanded
		vp.mu.Unlock()
		vp.setExpanded(next)
	})
	vp.expandBtn.Importance = widget.LowImportance

	rightBar := container.NewHBox(vp.pttBadge, vp.discordLoginBtn, vp.joinLeaveBtn, vp.muteBtn, vp.deafBtn, vp.expandBtn)
	compactBar := container.NewBorder(nil, nil, dotContainer, rightBar, vp.statusLabel)

	vp.debugBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.debug.button", "Debug"), theme.InfoIcon(), func() {
		uicommon.ShowVoiceDebugDialog(vp.launcher.state)
	})
	vp.debugBtn.Importance = widget.LowImportance
	vp.debugBtn.Hide()

	vp.roomConfigBtn = widget.NewButtonWithIcon(lang.LocalizeKey("voice.room_config.button", "Room Rules"), theme.SettingsIcon(), vp.showRoomConfigDialog)
	vp.roomConfigBtn.Importance = widget.LowImportance

	vp.emptyLabel = widget.NewLabel(lang.LocalizeKey("voice.participants.empty", "No voice participants"))
	vp.emptyLabel.Alignment = fyne.TextAlignCenter

	gridLayout := &voiceParticipantGridLayout{
		cardSize: fyne.NewSize(voiceGridCardWidth, voiceGridCardHeight),
		spacing:  theme.Padding(),
		lastCols: 4,
		onColsChanged: func() {
			if vp.participantsGrid != nil {
				vp.participantsGrid.Refresh()
			}
			if vp.participantsScroll != nil {
				vp.participantsScroll.Refresh()
			}
		},
	}
	vp.participantsGrid = container.New(gridLayout)
	gridStack := container.NewStack(container.NewCenter(vp.emptyLabel), vp.participantsGrid)
	vp.participantsScroll = container.NewVScroll(gridStack)
	vp.participantsScroll.SetMinSize(fyne.NewSize(0, voiceGridScrollHeight))

	vp.simBox = vp.buildSimulatorBox()

	drawerHeader := container.NewBorder(nil, nil,
		widget.NewLabelWithStyle(lang.LocalizeKey("voice.participants.title", "Voice Participants"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewHBox(vp.debugBtn, vp.roomConfigBtn),
	)

	vp.drawerBox = container.NewVBox(
		widget.NewSeparator(),
		drawerHeader,
		vp.participantsScroll,
		vp.simBox,
	)
	vp.drawerBox.Hide()

	reconnectLabel := widget.NewLabel(lang.LocalizeKey("voice.reconnect_bar.label", "Proximity VC is enabled for this room"))
	reconnectLabel.Wrapping = fyne.TextWrapWord
	vp.reconnectJoinBtn = widget.NewButton(lang.LocalizeKey("voice.action.join", "Join VC"), func() {
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.AcceptRoomVoice()
		}
	})
	vp.reconnectJoinBtn.Importance = widget.MediumImportance
	vp.reconnectLoginBtn = uicommon.NewDiscordBlurpleButton(lang.LocalizeKey("settings.discord_login", "Sign in with Discord"), func() {
		vp.mu.Lock()
		targetRoom := vp.latestState.RoomKey
		vp.mu.Unlock()
		uicommon.StartDiscordAccountLinking(vp.launcher.state, func() {
			fyne.Do(func() {
				if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
					vp.launcher.state.Core.Proximity.AcceptRoomVoiceForRoom(targetRoom)
				}
			})
		})
	})
	vp.reconnectLoginBtn.Hide()
	vp.reconnectBar = container.NewBorder(
		nil, nil, nil,
		container.NewHBox(vp.reconnectJoinBtn, vp.reconnectLoginBtn),
		reconnectLabel,
	)
	vp.reconnectBar.Hide()

	vp.controlsBox = container.NewVBox(
		compactBar,
		vp.warningLabel,
		vp.drawerBox,
	)
	vp.controlsBox.Hide()

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	bg.CornerRadius = theme.InputRadiusSize()

	vp.root = container.NewStack(
		bg,
		container.NewPadded(container.NewVBox(
			vp.reconnectBar,
			vp.controlsBox,
		)),
	)
	vp.root.Hide()
}

func (vp *voicePanel) widget() fyne.CanvasObject {
	return vp.root
}

func (vp *voicePanel) setExpanded(exp bool) {
	vp.mu.Lock()
	vp.expanded = exp
	frame := vp.ghostAnimFrame
	vp.mu.Unlock()
	if exp {
		vp.drawerBox.Show()
		vp.expandBtn.SetIcon(theme.MoveDownIcon())
		vp.advanceGhostFrames(frame)
	} else {
		vp.drawerBox.Hide()
		vp.expandBtn.SetIcon(theme.MoveUpIcon())
	}
	vp.root.Refresh()
}

func (vp *voicePanel) closeActivePrompt() {
	if vp.activePromptCancel != nil {
		cancel := vp.activePromptCancel
		vp.activePromptCancel = nil
		vp.activePromptDialog = nil
		vp.activePromptKind = ""
		vp.activePromptRoom = ""
		cancel()
	}
}

func (vp *voicePanel) syncPrompts(vs proximity.ViewState) {
	if vp.launcher == nil || vp.launcher.state == nil || vp.launcher.state.Window == nil {
		return
	}
	wantKind := ""
	switch {
	case vs.NeedsHostEnablePrompt:
		wantKind = "host"
	case vs.NeedsGuestJoinPrompt:
		wantKind = "guest"
	}
	if vp.activePromptDialog != nil {
		if wantKind == "" || vp.activePromptKind != wantKind || vp.activePromptRoom != vs.RoomKey {
			vp.closeActivePrompt()
		} else {
			return
		}
	}
	if wantKind == "" {
		return
	}

	roomKey := vs.RoomKey
	handled := false
	var d dialog.Dialog

	clearPrompt := func() {
		if vp.activePromptDialog == d {
			vp.activePromptDialog = nil
			vp.activePromptKind = ""
			vp.activePromptRoom = ""
			vp.activePromptCancel = nil
		}
	}

	switch wantKind {
	case "host":
		confirm := dialog.NewConfirm(
			lang.LocalizeKey("voice.host_prompt.title", "Proximity Voice Chat"),
			lang.LocalizeKey("voice.host_prompt.message", "Enable proximity voice chat for this room? (Disabled by default)"),
			func(enable bool) {
				if handled {
					return
				}
				handled = true
				clearPrompt()
				if vp.launcher.state.Core == nil || vp.launcher.state.Core.Proximity == nil {
					return
				}
				if !enable {
					vp.launcher.state.Core.Proximity.DismissHostEnablePrompt()
					return
				}
				ds := vp.launcher.state.Core.DiscordService
				if ds != nil && ds.IsLoggedIn() {
					vp.launcher.state.Core.Proximity.SetHostRoomVoiceEnabled(true)
					return
				}
				// Mark dismissed first so the prompt does not re-open over the Discord login flow.
				targetRoom := roomKey
				vp.launcher.state.Core.Proximity.DismissHostEnablePrompt()
				uicommon.StartDiscordAccountLinking(vp.launcher.state, func() {
					fyne.Do(func() {
						if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
							vp.launcher.state.Core.Proximity.SetHostRoomVoiceEnabledForRoom(targetRoom, true)
						}
					})
				})
			},
			vp.launcher.state.Window,
		)
		confirm.SetConfirmText(lang.LocalizeKey("voice.host_prompt.enable", "Enable"))
		confirm.SetDismissText(lang.LocalizeKey("voice.host_prompt.keep_off", "Keep Off"))
		confirm.SetOnClosed(func() {
			if handled {
				return
			}
			handled = true
			clearPrompt()
			if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
				vp.launcher.state.Core.Proximity.DismissHostEnablePrompt()
			}
		})
		d = confirm

	case "guest":
		loggedIn := vs.DiscordLoggedIn
		msg := lang.LocalizeKey("voice.guest_prompt.message", "Proximity voice chat is enabled in this room. Connect now?")
		confirmText := lang.LocalizeKey("voice.guest_prompt.connect", "Connect")
		if !loggedIn {
			msg = lang.LocalizeKey("voice.guest_prompt.message_login_required", "Proximity voice chat is enabled in this room. Sign in with Discord to connect.")
			confirmText = lang.LocalizeKey("voice.guest_prompt.login_and_connect", "Sign in & Connect")
		}
		confirm := dialog.NewConfirm(
			lang.LocalizeKey("voice.guest_prompt.title", "Proximity Voice Chat"),
			msg,
			func(connect bool) {
				if handled {
					return
				}
				handled = true
				clearPrompt()
				if vp.launcher.state.Core == nil || vp.launcher.state.Core.Proximity == nil {
					return
				}
				if !connect {
					vp.launcher.state.Core.Proximity.DeclineRoomVoice()
					return
				}
				if loggedIn {
					vp.launcher.state.Core.Proximity.AcceptRoomVoice()
					return
				}
				// Mark declined first so the prompt does not re-open over the Discord login flow.
				targetRoom := roomKey
				vp.launcher.state.Core.Proximity.DeclineRoomVoice()
				uicommon.StartDiscordAccountLinking(vp.launcher.state, func() {
					fyne.Do(func() {
						if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
							vp.launcher.state.Core.Proximity.AcceptRoomVoiceForRoom(targetRoom)
						}
					})
				})
			},
			vp.launcher.state.Window,
		)
		confirm.SetConfirmText(confirmText)
		confirm.SetDismissText(lang.LocalizeKey("voice.guest_prompt.decline", "Don't Connect"))
		confirm.SetOnClosed(func() {
			if handled {
				return
			}
			handled = true
			clearPrompt()
			if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
				vp.launcher.state.Core.Proximity.DeclineRoomVoice()
			}
		})
		d = confirm
	}

	vp.activePromptKind = wantKind
	vp.activePromptRoom = roomKey
	vp.activePromptDialog = d
	vp.activePromptCancel = func() {
		handled = true
		d.Hide()
	}
	d.Show()
}

func (vp *voicePanel) render(vs proximity.ViewState) {
	if vp.launcher != nil {
		vp.launcher.syncHostRoomVoiceToggle(vs.InGameRoom && vs.IsHost, vs.RoomVCEnabled)
	}
	vp.syncPrompts(vs)

	mode := voiceViewHidden
	switch {
	case !vs.InGameRoom || !vs.RoomVCEnabled:
		mode = voiceViewHidden
	case vs.ConnectedToVCRoom:
		mode = voiceViewControls
	case vs.CanReconnectVC:
		mode = voiceViewReconnect
	}

	if !vp.barState.initialized || vp.barState.viewMode != mode {
		switch mode {
		case voiceViewHidden:
			vp.root.Hide()
			vp.controlsBox.Hide()
			vp.reconnectBar.Hide()
			if vp.expanded {
				vp.setExpanded(false)
			}
		case voiceViewReconnect:
			vp.controlsBox.Hide()
			if vp.expanded {
				vp.setExpanded(false)
			}
			vp.reconnectBar.Show()
			vp.root.Show()
		case voiceViewControls:
			vp.reconnectBar.Hide()
			vp.controlsBox.Show()
			vp.root.Show()
		}
		vp.barState.viewMode = mode
		vp.barState.initialized = true
		vp.root.Refresh()
	}

	if mode != voiceViewControls {
		if vs.InGameRoom && vs.IsHost && vs.LastError != "" {
			if vp.lastHiddenErrRoom != vs.RoomKey || vp.lastHiddenErrText != vs.LastError {
				vp.lastHiddenErrRoom = vs.RoomKey
				vp.lastHiddenErrText = vs.LastError
				if vp.launcher != nil && vp.launcher.state != nil {
					vp.launcher.state.ShowErrorDialog(errors.New(localizeVoiceError(vs.LastError)))
				}
			}
		} else if vs.LastError == "" || vp.lastHiddenErrRoom != vs.RoomKey {
			vp.lastHiddenErrRoom = ""
			vp.lastHiddenErrText = ""
		}
	} else {
		vp.lastHiddenErrRoom = ""
		vp.lastHiddenErrText = ""
	}

	if mode == voiceViewHidden {
		return
	}
	if mode == voiceViewReconnect {
		if !vp.barState.reconnectInit || vp.barState.reconnectLogged != vs.DiscordLoggedIn {
			if vs.DiscordLoggedIn {
				vp.reconnectLoginBtn.Hide()
				vp.reconnectJoinBtn.Show()
			} else {
				vp.reconnectJoinBtn.Hide()
				vp.reconnectLoginBtn.Show()
			}
			vp.barState.reconnectInit = true
			vp.barState.reconnectLogged = vs.DiscordLoggedIn
			vp.reconnectBar.Refresh()
		}
		return
	}

	// Status dot & text
	dotColor := voiceStatusIdleColor
	statusText := lang.LocalizeKey("voice.status.idle", "Proximity VC: Idle")
	switch {
	case !vs.DiscordLoggedIn:
		statusText = lang.LocalizeKey("voice.status.not_logged_in", "Proximity VC: Log in to Discord in Settings")
		dotColor = voiceStatusWarnColor
	case vs.RateLimited:
		statusText = lang.LocalizeKey("voice.status.rate_limited", "Proximity VC: Rate limited, retrying later")
		dotColor = voiceStatusErrorColor
	case vs.CallStatus == proximity.CallStatusConnected:
		dotColor = voiceStatusConnectedColor
		phaseLabel := localizePhase(vs.Phase, vs.CommsSabotaged, vs.IPCConnected)
		if vs.LobbyCode != "" {
			statusText = fmt.Sprintf("%s (%s)", phaseLabel, vs.LobbyCode)
		} else {
			statusText = phaseLabel
		}
	case vs.Joining || vs.CallStatus == proximity.CallStatusJoining || vs.CallStatus == proximity.CallStatusConnecting || vs.CallStatus == proximity.CallStatusReconnecting:
		dotColor = voiceStatusConnectingColor
		statusText = lang.LocalizeKey("voice.status.connecting", "Proximity VC: Connecting...")
	case vs.InGameRoom:
		dotColor = voiceStatusReadyColor
		statusText = lang.LocalizeKey("voice.status.in_room_ready", "Proximity VC: Ready ({{.Code}})", map[string]any{"Code": vs.LobbyCode})
	}
	if vp.barState.dotColor != dotColor {
		vp.statusDot.FillColor = dotColor
		vp.statusDot.Refresh()
		vp.barState.dotColor = dotColor
	}
	if vp.barState.statusText != statusText {
		vp.statusLabel.SetText(statusText)
		vp.barState.statusText = statusText
	}

	// PTT badge
	if vp.barState.pttVisible != vs.PTTActive {
		if vs.PTTActive {
			vp.pttBadge.Show()
		} else {
			vp.pttBadge.Hide()
		}
		vp.barState.pttVisible = vs.PTTActive
	}

	// Warnings
	var warns []string
	if vs.CallStatus == proximity.CallStatusConnected && vs.NoAudioInput {
		warns = append(warns, lang.LocalizeKey("voice.warning.no_audio_input", "Microphone input not detected. Check device settings."))
	}
	if vs.CallStatus == proximity.CallStatusConnected && vs.InGameRoom && !vs.IPCConnected {
		warns = append(warns, lang.LocalizeKey("voice.warning.legacy_ipc", "Proximity data unavailable (running lobby-wide voice fallback; update LobbyUtils for distance audio)."))
	}
	if vs.CallStatus == proximity.CallStatusConnected && vs.LauncherVersionMismatch {
		if vs.HostLauncherVersion != "" {
			warns = append(warns, lang.LocalizeKey(
				"voice.warning.launcher_version_mismatch",
				"Host launcher version ({{.HostVersion}}) differs from yours ({{.LocalVersion}}). Update your launcher if issues occur.",
				map[string]any{
					"HostVersion":  vs.HostLauncherVersion,
					"LocalVersion": vs.LocalLauncherVersion,
				},
			))
		} else {
			warns = append(warns, lang.LocalizeKey(
				"voice.warning.host_legacy_launcher",
				"Host is using an older launcher version (yours: {{.LocalVersion}}). Some features may not work properly.",
				map[string]any{
					"LocalVersion": vs.LocalLauncherVersion,
				},
			))
		}
	}
	if vs.LastError != "" && !vs.RateLimited {
		warns = append(warns, localizeVoiceError(vs.LastError))
	}
	warningText := strings.Join(warns, " / ")
	if vp.barState.warningText != warningText {
		vp.warningLabel.SetText(warningText)
		if warningText != "" {
			vp.warningLabel.Show()
		} else {
			vp.warningLabel.Hide()
		}
		vp.barState.warningText = warningText
	}

	// Buttons
	showLoginBtn := !vs.DiscordLoggedIn
	showJoinBtn := vs.DiscordLoggedIn
	if !vp.barState.loginInit || vp.barState.loginBtnVisible != showLoginBtn || vp.barState.joinVisible != showJoinBtn {
		if showLoginBtn {
			vp.discordLoginBtn.Show()
		} else {
			vp.discordLoginBtn.Hide()
		}
		if showJoinBtn {
			vp.joinLeaveBtn.Show()
		} else {
			vp.joinLeaveBtn.Hide()
		}
		vp.barState.loginInit = true
		vp.barState.loginBtnVisible = showLoginBtn
		vp.barState.joinVisible = showJoinBtn
	}

	var joinText string
	var joinImportance widget.Importance
	var joinEnabled bool
	if vs.LobbyID != 0 || vs.Joining || vs.CallStatus != proximity.CallStatusDisconnected {
		joinText = lang.LocalizeKey("voice.action.leave", "Leave VC")
		joinImportance = widget.DangerImportance
		joinEnabled = true
	} else if vs.InGameRoom && vs.DiscordLoggedIn && vs.LastError != "" {
		joinText = lang.LocalizeKey("voice.action.retry", "Retry")
		joinImportance = widget.HighImportance
		joinEnabled = true
	} else if vs.InGameRoom && vs.DiscordLoggedIn {
		joinText = lang.LocalizeKey("voice.action.join", "Join VC")
		joinImportance = widget.MediumImportance
		joinEnabled = true
	} else {
		joinText = lang.LocalizeKey("voice.action.join", "Join VC")
		joinImportance = widget.LowImportance
		joinEnabled = false
	}
	if vp.barState.joinText != joinText || vp.barState.joinImportance != joinImportance || vp.barState.joinEnabled != joinEnabled {
		vp.joinLeaveBtn.SetText(joinText)
		vp.joinLeaveBtn.Importance = joinImportance
		if joinEnabled {
			vp.joinLeaveBtn.Enable()
		} else {
			vp.joinLeaveBtn.Disable()
		}
		vp.joinLeaveBtn.Refresh()
		vp.barState.joinText = joinText
		vp.barState.joinImportance = joinImportance
		vp.barState.joinEnabled = joinEnabled
	}

	var muteText string
	var muteIcon fyne.Resource
	var muteImportance widget.Importance
	if vs.SelfMuted {
		muteText = lang.LocalizeKey("voice.action.unmute", "Unmute")
		muteIcon = voiceMicOffIcon
		muteImportance = widget.DangerImportance
	} else {
		muteText = lang.LocalizeKey("voice.action.mute", "Mute")
		muteIcon = voiceMicIcon
		muteImportance = widget.MediumImportance
	}
	if vp.barState.muteText != muteText || vp.barState.muteIcon != muteIcon || vp.barState.muteImportance != muteImportance {
		vp.muteBtn.SetText(muteText)
		vp.muteBtn.SetIcon(muteIcon)
		vp.muteBtn.Importance = muteImportance
		vp.muteBtn.Refresh()
		vp.barState.muteText = muteText
		vp.barState.muteIcon = muteIcon
		vp.barState.muteImportance = muteImportance
	}

	var deafText string
	var deafIcon fyne.Resource
	var deafImportance widget.Importance
	if vs.SelfDeafened {
		deafText = lang.LocalizeKey("voice.action.undeafen", "Undeafen")
		deafIcon = voiceHeadphonesOffIcon
		deafImportance = widget.DangerImportance
	} else {
		deafText = lang.LocalizeKey("voice.action.deafen", "Deafen")
		deafIcon = voiceHeadphonesIcon
		deafImportance = widget.MediumImportance
	}
	if vp.barState.deafText != deafText || vp.barState.deafIcon != deafIcon || vp.barState.deafImportance != deafImportance {
		vp.deafBtn.SetText(deafText)
		vp.deafBtn.SetIcon(deafIcon)
		vp.deafBtn.Importance = deafImportance
		vp.deafBtn.Refresh()
		vp.barState.deafText = deafText
		vp.barState.deafIcon = deafIcon
		vp.barState.deafImportance = deafImportance
	}

	showDebug := vs.ActiveConfig.DebugMode
	if !vp.barState.debugInit || vp.barState.debugVisible != showDebug {
		if showDebug {
			vp.debugBtn.Show()
		} else {
			vp.debugBtn.Hide()
		}
		if vp.drawerBox != nil {
			vp.drawerBox.Refresh()
		}
		vp.barState.debugInit = true
		vp.barState.debugVisible = showDebug
	}

	roomConfigText := lang.LocalizeKey("voice.room_config.button_view", "View Room Rules")
	if vs.IsHost {
		roomConfigText = lang.LocalizeKey("voice.room_config.button_host", "Edit Room Rules")
	}
	if vp.barState.roomConfigText != roomConfigText {
		vp.roomConfigBtn.SetText(roomConfigText)
		vp.barState.roomConfigText = roomConfigText
	}

	vp.renderParticipants(vs)
}

func (vp *voicePanel) renderParticipants(vs proximity.ViewState) {
	vp.mu.Lock()
	animFrame := vp.ghostAnimFrame
	vp.mu.Unlock()

	if len(vs.Participants) == 0 {
		if !vp.emptyLabel.Visible() {
			vp.emptyLabel.Show()
		}
	} else if vp.emptyLabel.Visible() {
		vp.emptyLabel.Hide()
	}

	newOrder := make([]participantCardKey, 0, len(vs.Participants))
	activeSet := make(map[participantCardKey]bool, len(vs.Participants))
	hasGhost := false

	for _, p := range vs.Participants {
		key := cardKeyForParticipant(p)
		newOrder = append(newOrder, key)
		activeSet[key] = true
		if p.DisplayAsGhost {
			hasGhost = true
		}
		card, ok := vp.cards[key]
		if !ok {
			card = vp.newParticipantCard(key)
			vp.cards[key] = card
		}
		vp.updateParticipantCard(card, p, vs, animFrame)
	}

	vp.mu.Lock()
	vp.hasVisibleGhost = hasGhost
	vp.mu.Unlock()

	for key := range vp.cards {
		if !activeSet[key] {
			delete(vp.cards, key)
		}
	}

	if !slices.Equal(vp.cardOrder, newOrder) {
		vp.cardOrder = newOrder
		objs := make([]fyne.CanvasObject, 0, len(newOrder))
		for _, key := range newOrder {
			objs = append(objs, vp.cards[key].root)
		}
		vp.participantsGrid.Objects = objs
		vp.participantsGrid.Refresh()
		if vp.participantsScroll != nil {
			vp.participantsScroll.Refresh()
		}
	}
}

func newCrewCornerBadge(bgColor color.NRGBA, iconRes fyne.Resource, x, y float32) *fyne.Container {
	badge := uitheme.NewIndicatorBadge(bgColor, iconRes, voiceGridBadgeSize)
	badge.Resize(fyne.NewSquareSize(voiceGridBadgeSize))
	badge.Move(fyne.NewPos(x, y))
	return container.NewWithoutLayout(badge)
}

func (vp *voicePanel) newParticipantCard(key participantCardKey) *participantCard {
	card := &participantCard{
		key: key,
	}

	iconAreaBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	iconAreaBg.CornerRadius = 6
	iconAreaBg.Resize(fyne.NewSquareSize(voiceGridIconAreaSize))
	iconAreaBg.Move(fyne.NewPos(0, 0))

	iconSize := voiceGridIconAreaSize - voiceGridIconInset*2
	card.iconImg = canvas.NewImageFromImage(nil)
	card.iconImg.FillMode = canvas.ImageFillContain
	card.iconImg.Move(fyne.NewPos(voiceGridIconInset, voiceGridIconInset))
	card.iconImg.Resize(fyne.NewSquareSize(iconSize))

	unconnScrim := canvas.NewRectangle(color.NRGBA{R: 0, G: 0, B: 0, A: 115})
	unconnScrim.CornerRadius = 6
	unconnScrim.Resize(fyne.NewSquareSize(voiceGridIconAreaSize))
	unconnScrim.Move(fyne.NewPos(0, 0))
	unconnBadgeSize := float32(28)
	unconnBadge := uitheme.NewIndicatorBadge(voiceBadgeUnconnectedBgColor, voiceUnconnectedIcon, unconnBadgeSize)
	unconnBadge.Resize(fyne.NewSquareSize(unconnBadgeSize))
	unconnBadge.Move(fyne.NewPos((voiceGridIconAreaSize-unconnBadgeSize)/2, (voiceGridIconAreaSize-unconnBadgeSize)/2))
	card.unconnectedOverlay = container.NewWithoutLayout(unconnScrim, unconnBadge)
	card.unconnectedOverlay.Hide()

	card.localMuteBadge = newCrewCornerBadge(
		voiceBadgeLocalMuteColor,
		theme.VolumeMuteIcon(),
		voiceGridIconAreaSize-voiceGridBadgeSize-voiceGridBadgeInset,
		voiceGridBadgeInset,
	)
	card.localMuteBadge.Hide()

	card.remoteDeafBadge = newCrewCornerBadge(
		voiceBadgeRemoteDeafColor,
		voiceHeadphonesOffIcon,
		voiceGridBadgeInset,
		voiceGridBadgeInset,
	)
	card.remoteDeafBadge.Hide()

	card.remoteMuteBadge = newCrewCornerBadge(
		voiceBadgeRemoteMuteColor,
		voiceMicOffIcon,
		voiceGridBadgeInset,
		voiceGridBadgeInset,
	)
	card.remoteMuteBadge.Hide()

	card.unlinkedBadge = newCrewCornerBadge(
		voiceBadgeUnlinkedBgColor,
		theme.QuestionIcon(),
		voiceGridIconAreaSize-voiceGridBadgeSize-voiceGridBadgeInset,
		voiceGridIconAreaSize-voiceGridBadgeSize-voiceGridBadgeInset,
	)
	card.unlinkedBadge.Hide()

	iconAreaSizer := canvas.NewRectangle(color.Transparent)
	iconAreaSizer.SetMinSize(fyne.NewSquareSize(voiceGridIconAreaSize))
	iconArea := container.NewStack(
		iconAreaSizer,
		container.NewWithoutLayout(
			iconAreaBg,
			card.iconImg,
			card.unconnectedOverlay,
			card.localMuteBadge,
			card.remoteDeafBadge,
			card.remoteMuteBadge,
			card.unlinkedBadge,
		),
	)

	card.nameLabel = widget.NewLabelWithStyle("", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	card.nameLabel.Wrapping = fyne.TextWrapOff
	card.nameLabel.Truncation = fyne.TextTruncateEllipsis

	card.subLabel = uitheme.NewSecondaryText("", fyne.TextAlignCenter, 0.74)

	cardContent := container.NewVBox(
		container.NewCenter(iconArea),
		card.nameLabel,
		card.subLabel,
	)

	tappable := uicommon.NewTappableContainerWithSecondary(cardContent, func() {
		if !card.lastPart.IsConnectedToVC {
			vp.showUnconnectedPlayerDialog(card.lastPart)
			return
		}
		if card.lastPart.IsSelf {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(card.root)
			vp.showSelfMenuAt(pos)
			return
		}
		vp.showParticipantControlDialog(card.lastPart.UserID)
	}, func(ev *fyne.PointEvent) {
		if !card.lastPart.IsConnectedToVC {
			vp.showUnconnectedPlayerDialog(card.lastPart)
			return
		}
		if card.lastPart.IsSelf {
			vp.showSelfMenuAt(ev.AbsolutePosition)
			return
		}
		vp.showParticipantControlDialog(card.lastPart.UserID)
	})

	card.cardBg = canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	card.cardBg.CornerRadius = theme.InputRadiusSize()
	card.cardBg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	card.cardBg.StrokeWidth = 1

	card.root = container.NewStack(card.cardBg, container.NewPadded(tappable))
	return card
}

func (vp *voicePanel) updateParticipantCard(card *participantCard, p proximity.ParticipantView, vs proximity.ViewState, animFrame int) {
	card.lastPart = p
	isUnconnected := !p.IsConnectedToVC

	// Speaking border highlight
	showSpeaking := !isUnconnected && p.IsSpeaking
	if !card.hasSpeaking || card.lastSpeaking != showSpeaking {
		if showSpeaking {
			card.cardBg.StrokeColor = voiceSpeakingStrokeColor
			card.cardBg.StrokeWidth = 2.5
		} else {
			card.cardBg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
			card.cardBg.StrokeWidth = 1
		}
		card.cardBg.Refresh()
		card.lastSpeaking = showSpeaking
		card.hasSpeaking = true
	}

	// Crew/Ghost sprite
	key := crewSpriteKey{
		linked:    p.IsLinked,
		colorID:   p.ColorID,
		bodyHex:   p.BodyColorHex,
		shadowHex: p.ShadowColorHex,
		ghost:     p.DisplayAsGhost,
	}
	if !card.hasSprite || card.spriteKey != key {
		card.spriteKey = key
		card.hasSprite = true
		frame := 0
		if key.ghost {
			frame = animFrame
		}
		if img := vp.spriteCache.Frame(key, frame); img != nil {
			card.iconImg.Image = img
			card.iconImg.Refresh()
		}
	}

	// Primary display name (In-game name preferred, otherwise Discord name)
	nameText := primaryParticipantName(p)
	if card.lastName != nameText {
		card.nameLabel.SetText(nameText)
		card.lastName = nameText
	}

	// Secondary line (Not connected, Self label, or Discord name / non-100% individual volume)
	subText := formatParticipantSubLabel(p)
	if card.lastSub != subText {
		card.subLabel.SetText(subText)
		card.lastSub = subText
	}

	// Status corner badges & unconnected overlay (spoiler-free)
	showLocalMute := !isUnconnected && p.IsLocalMuted
	showRemoteDeaf := !isUnconnected && p.IsRemoteDeaf
	showRemoteMute := !isUnconnected && !p.IsRemoteDeaf && p.IsRemoteMuted
	showUnlinked := !isUnconnected && !p.IsLinked && vs.InGameRoom && vs.IPCConnected
	if !card.hasBadges || card.lastUnconnected != isUnconnected {
		if isUnconnected {
			card.unconnectedOverlay.Show()
		} else {
			card.unconnectedOverlay.Hide()
		}
		card.lastUnconnected = isUnconnected
	}
	if !card.hasBadges || card.lastLocalMute != showLocalMute {
		if showLocalMute {
			card.localMuteBadge.Show()
		} else {
			card.localMuteBadge.Hide()
		}
		card.lastLocalMute = showLocalMute
	}
	if !card.hasBadges || card.lastRemoteDeaf != showRemoteDeaf {
		if showRemoteDeaf {
			card.remoteDeafBadge.Show()
		} else {
			card.remoteDeafBadge.Hide()
		}
		card.lastRemoteDeaf = showRemoteDeaf
	}
	if !card.hasBadges || card.lastRemoteMute != showRemoteMute {
		if showRemoteMute {
			card.remoteMuteBadge.Show()
		} else {
			card.remoteMuteBadge.Hide()
		}
		card.lastRemoteMute = showRemoteMute
	}
	if !card.hasBadges || card.lastUnlinked != showUnlinked {
		if showUnlinked {
			card.unlinkedBadge.Show()
		} else {
			card.unlinkedBadge.Hide()
		}
		card.lastUnlinked = showUnlinked
	}
	card.hasBadges = true
}

func primaryParticipantName(p proximity.ParticipantView) string {
	if p.IsLinked && strings.TrimSpace(p.InGameName) != "" {
		return strings.TrimSpace(p.InGameName)
	}
	return strings.TrimSpace(p.DisplayName)
}

func formatParticipantSubLabel(p proximity.ParticipantView) string {
	if !p.IsConnectedToVC {
		return lang.LocalizeKey("voice.participant.not_connected", "VC Not Connected")
	}
	if p.IsSelf {
		return lang.LocalizeKey("voice.participant.self", "You")
	}
	parts := make([]string, 0, 2)
	if p.IsLinked && strings.TrimSpace(p.InGameName) != "" &&
		!strings.EqualFold(strings.TrimSpace(p.DisplayName), strings.TrimSpace(p.InGameName)) {
		parts = append(parts, strings.TrimSpace(p.DisplayName))
	}
	volRounded := int(math.Round(float64(p.UserVolumePct)))
	if volRounded != 100 {
		parts = append(parts, fmt.Sprintf("%d%%", volRounded))
	}
	return truncateRunes(strings.Join(parts, " · "), voiceSubLabelMaxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func (vp *voicePanel) showSelfMenuAt(pos fyne.Position) {
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()

	var selfPart *proximity.ParticipantView
	for i := range vs.Participants {
		if vs.Participants[i].IsSelf {
			cp := vs.Participants[i]
			selfPart = &cp
			break
		}
	}

	muteLabel := lang.LocalizeKey("voice.action.mute", "Mute")
	if vs.SelfMuted {
		muteLabel = lang.LocalizeKey("voice.action.unmute", "Unmute")
	}
	deafLabel := lang.LocalizeKey("voice.action.deafen", "Deafen")
	if vs.SelfDeafened {
		deafLabel = lang.LocalizeKey("voice.action.undeafen", "Undeafen")
	}

	items := []*fyne.MenuItem{
		fyne.NewMenuItem(muteLabel, vp.onToggleMute),
		fyne.NewMenuItem(deafLabel, vp.onToggleDeafen),
	}
	if selfPart != nil && !selfPart.IsLinked && len(vs.UnlinkedPlayers) > 0 {
		part := *selfPart
		unlinked := append([]proximity.PlayerState(nil), vs.UnlinkedPlayers...)
		items = append(items, fyne.NewMenuItem(lang.LocalizeKey("voice.action.link_player", "Link"), func() {
			vp.showManualLinkDialog(part, unlinked)
		}))
	}
	menu := fyne.NewMenu("", items...)
	widget.ShowPopUpMenuAtPosition(menu, vp.launcher.state.Window.Canvas(), pos)
}

func (vp *voicePanel) showUnconnectedPlayerDialog(part proximity.ParticipantView) {
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()

	key := crewSpriteKey{
		linked:    part.IsLinked,
		colorID:   part.ColorID,
		bodyHex:   part.BodyColorHex,
		shadowHex: part.ShadowColorHex,
		ghost:     part.DisplayAsGhost,
	}
	iconImg := canvas.NewImageFromImage(vp.spriteCache.Frame(key, 0))
	iconImg.FillMode = canvas.ImageFillContain
	iconImg.SetMinSize(fyne.NewSquareSize(56))

	nameLbl := widget.NewLabelWithStyle(primaryParticipantName(part), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLbl.Wrapping = fyne.TextWrapWord
	header := container.NewBorder(nil, nil, container.NewCenter(iconImg), nil, container.NewCenter(nameLbl))

	msgLbl := widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.not_connected_message", "Not connected to proximity voice chat yet."))
	msgLbl.Wrapping = fyne.TextWrapWord

	bodyItems := []fyne.CanvasObject{
		header,
		widget.NewSeparator(),
		msgLbl,
	}

	var d *dialog.CustomDialog
	if part.ClientID > 0 {
		var unlinkedMembers []proximity.ParticipantView
		for _, p := range vs.Participants {
			if p.IsConnectedToVC && !p.IsLinked && p.UserID != 0 {
				unlinkedMembers = append(unlinkedMembers, p)
			}
		}
		if len(unlinkedMembers) > 0 {
			options := make([]string, 0, len(unlinkedMembers))
			uidByLabel := make(map[string]uint64, len(unlinkedMembers))
			for _, m := range unlinkedMembers {
				lbl := fmt.Sprintf("%s (ID: %d)", m.DisplayName, m.UserID)
				options = append(options, lbl)
				uidByLabel[lbl] = m.UserID
			}
			sel := widget.NewSelect(options, nil)
			sel.SetSelectedIndex(0)
			hint := widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.link_discord_hint", "If this player is already in VC under an unlinked Discord account, you can link them here."))
			hint.Wrapping = fyne.TextWrapWord
			linkBtn := widget.NewButtonWithIcon(lang.LocalizeKey("voice.participant_dialog.link_discord_button", "Link Discord Account"), theme.QuestionIcon(), func() {
				if sel.Selected == "" {
					return
				}
				if uid := uidByLabel[sel.Selected]; uid != 0 && vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
					vp.launcher.state.Core.Proximity.SetManualPlayerLink(uid, part.ClientID)
				}
				if d != nil {
					d.Hide()
				}
			})
			linkBtn.Importance = widget.LowImportance
			bodyItems = append(bodyItems, widget.NewSeparator(), hint, sel, linkBtn)
		}
	}

	sizer := canvas.NewRectangle(color.Transparent)
	sizer.SetMinSize(fyne.NewSize(340, 0))
	body := container.NewStack(sizer, container.NewVBox(bodyItems...))

	d = dialog.NewCustom(
		lang.LocalizeKey("voice.participant_dialog.title", "Participant Settings"),
		lang.LocalizeKey("common.close", "Close"),
		body,
		vp.launcher.state.Window,
	)
	d.Show()
}

func (vp *voicePanel) showParticipantControlDialog(uid uint64) {
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()

	var part proximity.ParticipantView
	found := false
	for _, p := range vs.Participants {
		if p.UserID == uid {
			part = p
			found = true
			break
		}
	}
	if !found {
		return
	}

	key := crewSpriteKey{
		linked:    part.IsLinked,
		colorID:   part.ColorID,
		bodyHex:   part.BodyColorHex,
		shadowHex: part.ShadowColorHex,
		ghost:     part.DisplayAsGhost,
	}
	iconImg := canvas.NewImageFromImage(vp.spriteCache.Frame(key, 0))
	iconImg.FillMode = canvas.ImageFillContain
	iconImg.SetMinSize(fyne.NewSquareSize(56))

	primaryName := primaryParticipantName(part)
	nameLbl := widget.NewLabelWithStyle(primaryName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLbl.Wrapping = fyne.TextWrapWord

	headerText := container.NewVBox(nameLbl)
	if part.IsLinked && strings.TrimSpace(part.InGameName) != "" &&
		!strings.EqualFold(strings.TrimSpace(part.DisplayName), strings.TrimSpace(part.InGameName)) {
		discordLbl := widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.discord_name", "Discord: {{.Name}}", map[string]any{"Name": part.DisplayName}))
		discordLbl.Wrapping = fyne.TextWrapWord
		headerText.Add(discordLbl)
	}
	header := container.NewBorder(nil, nil, container.NewCenter(iconImg), nil, container.NewCenter(headerText))

	volValLabel := widget.NewLabel(fmt.Sprintf("%.0f%%", part.UserVolumePct))
	volSlider := widget.NewSlider(0, 200)
	volSlider.Step = 5
	volSlider.Value = float64(part.UserVolumePct)
	volSlider.OnChanged = func(val float64) {
		volValLabel.SetText(fmt.Sprintf("%.0f%%", val))
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.SetUserVolume(uid, float32(val))
		}
	}
	volSlider.OnChangeEnded = func(val float64) {
		uicommon.SaveUserVolume(uid, float32(val))
	}

	resetBtn := widget.NewButton(lang.LocalizeKey("voice.participant_dialog.reset_volume", "Reset to 100%"), func() {
		volSlider.SetValue(100)
		uicommon.SaveUserVolume(uid, 100)
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.SetUserVolume(uid, 100)
		}
	})
	resetBtn.Importance = widget.LowImportance

	volHeader := container.NewBorder(nil, nil,
		widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.volume", "Volume")),
		container.NewHBox(volValLabel, resetBtn),
	)

	localMuted := part.IsLocalMuted
	var localMuteBtn *widget.Button
	applyMuteBtn := func() {
		if localMuted {
			localMuteBtn.SetText(lang.LocalizeKey("voice.action.local_unmute", "Unmute"))
			localMuteBtn.SetIcon(theme.VolumeMuteIcon())
			localMuteBtn.Importance = widget.DangerImportance
		} else {
			localMuteBtn.SetText(lang.LocalizeKey("voice.action.local_mute", "Mute"))
			localMuteBtn.SetIcon(theme.VolumeUpIcon())
			localMuteBtn.Importance = widget.MediumImportance
		}
		localMuteBtn.Refresh()
	}
	localMuteBtn = widget.NewButtonWithIcon("", theme.VolumeUpIcon(), func() {
		localMuted = !localMuted
		uicommon.SaveUserLocalMute(uid, localMuted)
		if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
			vp.launcher.state.Core.Proximity.SetUserLocalMute(uid, localMuted)
		}
		applyMuteBtn()
	})
	applyMuteBtn()

	blockedHint := widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.blocked_hint", "Muted because this user is blocked on Discord."))
	blockedHint.Wrapping = fyne.TextWrapWord
	blockedHint.Importance = widget.WarningImportance
	applyBlockedState := func(blocked bool) {
		if blocked {
			volSlider.Disable()
			resetBtn.Disable()
			localMuteBtn.Disable()
			blockedHint.Show()
		} else {
			volSlider.Enable()
			resetBtn.Enable()
			localMuteBtn.Enable()
			blockedHint.Hide()
		}
	}
	lastBlocked := part.IsBlockedByLocal
	applyBlockedState(lastBlocked)

	bodyItems := []fyne.CanvasObject{
		header,
		widget.NewSeparator(),
		volHeader,
		volSlider,
		localMuteBtn,
		blockedHint,
	}

	var d *dialog.CustomDialog
	if !part.IsLinked && len(vs.UnlinkedPlayers) > 0 {
		unlinked := append([]proximity.PlayerState(nil), vs.UnlinkedPlayers...)
		hint := widget.NewLabel(lang.LocalizeKey("voice.participant_dialog.unlinked_hint", "Not yet linked to an in-game player"))
		hint.Wrapping = fyne.TextWrapWord
		linkBtn := widget.NewButtonWithIcon(lang.LocalizeKey("voice.action.link_player", "Link"), theme.QuestionIcon(), func() {
			if d != nil {
				d.Hide()
			}
			vp.showManualLinkDialog(part, unlinked)
		})
		linkBtn.Importance = widget.LowImportance
		bodyItems = append(bodyItems, widget.NewSeparator(), hint, linkBtn)
	}

	sizer := canvas.NewRectangle(color.Transparent)
	sizer.SetMinSize(fyne.NewSize(340, 0))
	body := container.NewStack(sizer, container.NewVBox(bodyItems...))

	d = dialog.NewCustom(
		lang.LocalizeKey("voice.participant_dialog.title", "Participant Settings"),
		lang.LocalizeKey("common.close", "Close"),
		body,
		vp.launcher.state.Window,
	)
	if vp.launcher.state.Core != nil && vp.launcher.state.Core.Proximity != nil {
		prox := vp.launcher.state.Core.Proximity
		listenerID := prox.AddViewStateListener(func(nextVS proximity.ViewState) {
			blocked := false
			foundNext := false
			for _, p := range nextVS.Participants {
				if p.UserID == uid {
					blocked = p.IsBlockedByLocal
					foundNext = true
					break
				}
			}
			if !foundNext {
				return
			}
			fyne.Do(func() {
				if blocked == lastBlocked {
					return
				}
				lastBlocked = blocked
				applyBlockedState(blocked)
			})
		})
		d.SetOnClosed(func() {
			prox.RemoveViewStateListener(listenerID)
		})
	}
	d.Show()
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

type voiceDialogSlider struct {
	slider *widget.Slider
	row    *fyne.Container
	dirty  bool
}

func newVoiceDialogSlider(minVal, maxVal, step, value float64, format func(float64) string) *voiceDialogSlider {
	sl := widget.NewSlider(minVal, maxVal)
	sl.Step = step
	sl.Value = value
	valLbl := widget.NewLabel(format(value))
	valLbl.Alignment = fyne.TextAlignTrailing
	valLbl.TextStyle = fyne.TextStyle{Monospace: true}
	ds := &voiceDialogSlider{slider: sl}
	sl.OnChanged = func(v float64) {
		ds.dirty = true
		valLbl.SetText(format(v))
	}
	sizer := canvas.NewRectangle(color.Transparent)
	sizer.SetMinSize(fyne.NewSize(84, 0))
	ds.row = container.NewBorder(nil, nil, nil, container.NewStack(sizer, valLbl), sl)
	return ds
}

func newVoiceDialogField(title string, ctrl fyne.CanvasObject) fyne.CanvasObject {
	lbl := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	lbl.Wrapping = fyne.TextWrapWord
	return container.NewVBox(lbl, ctrl)
}

func (vp *voicePanel) showRoomConfigDialog() {
	vp.mu.Lock()
	vs := vp.latestState
	vp.mu.Unlock()

	cfg := vs.ActiveConfig.Sanitize()
	isHost := vs.IsHost || vs.LobbyID == 0

	maxDistSlider := newVoiceDialogSlider(1, 25, 0.25, float64(cfg.MaxDistance), func(v float64) string { return fmt.Sprintf("%.2f", v) })
	minDistSlider := newVoiceDialogSlider(0, 10, 0.25, float64(cfg.MinDistance), func(v float64) string { return fmt.Sprintf("%.2f", v) })
	rolloffSlider := newVoiceDialogSlider(0.5, 5.0, 0.1, float64(cfg.RolloffFactor), func(v float64) string { return fmt.Sprintf("%.2f", v) })
	wallAttenSlider := newVoiceDialogSlider(0, 1, 0.05, float64(cfg.WallAttenuation), func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) })
	camVolSlider := newVoiceDialogSlider(0, 1.5, 0.05, float64(cfg.CameraVolumeScale), func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) })
	ghostsVolSlider := newVoiceDialogSlider(0, 1.5, 0.05, float64(cfg.GhostsHearLivingVolume), func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) })

	optFalloffExp := lang.LocalizeKey("settings.voice.falloff.exponential", "Exponential")
	optFalloffLin := lang.LocalizeKey("settings.voice.falloff.linear", "Linear")
	curveSelect := widget.NewSelect([]string{optFalloffExp, optFalloffLin}, nil)
	if cfg.FalloffCurve == proximity.FalloffLinear {
		curveSelect.SetSelected(optFalloffLin)
	} else {
		curveSelect.SetSelected(optFalloffExp)
	}

	wallsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.walls_block", "Walls Block Audio"), nil)
	wallsCheck.SetChecked(cfg.WallsBlockAudio)

	commsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.comms_mute", "Mute During Comms Sabotage"), nil)
	commsCheck.SetChecked(cfg.DisableVoiceOnComms)

	muteVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_in_vent", "Mute Players Inside Vents"), nil)
	muteVentCheck.SetChecked(cfg.MuteInVent)

	hearVentCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_in_vent", "Players in Vents Can Hear Outside"), nil)
	hearVentCheck.SetChecked(cfg.HearInVent)

	camsCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.hear_cameras", "Hear Through Security Cameras"), nil)
	camsCheck.SetChecked(cfg.HearThroughCameras)

	ghostsHearCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_hear_living", "Ghosts Can Hear Living Players"), nil)
	ghostsHearCheck.SetChecked(cfg.GhostsHearLiving)
	ghostsProxCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.ghosts_proximity", "Apply Proximity to Ghosts Hearing Living"), nil)
	ghostsProxCheck.SetChecked(cfg.GhostsHearLivingProximity)

	introMuteCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.mute_intro", "Mute During Role Intro"), nil)
	introMuteCheck.SetChecked(cfg.MuteDuringIntro)

	debugModeCheck := widget.NewCheck(lang.LocalizeKey("voice.rule.debug_mode", "Enable Debug Features"), nil)
	debugModeCheck.SetChecked(cfg.DebugMode)

	if !isHost {
		for _, s := range []*voiceDialogSlider{maxDistSlider, minDistSlider, rolloffSlider, wallAttenSlider, camVolSlider, ghostsVolSlider} {
			s.slider.Disable()
		}
		curveSelect.Disable()
		for _, c := range []*widget.Check{wallsCheck, commsCheck, muteVentCheck, hearVentCheck, camsCheck, ghostsHearCheck, ghostsProxCheck, introMuteCheck, debugModeCheck} {
			c.Disable()
		}
	}

	form := container.NewVScroll(container.NewVBox(
		newVoiceDialogField(lang.LocalizeKey("voice.rule.max_distance", "Max Hearing Distance"), maxDistSlider.row),
		newVoiceDialogField(lang.LocalizeKey("voice.rule.min_distance", "Full Volume Distance"), minDistSlider.row),
		newVoiceDialogField(lang.LocalizeKey("voice.rule.falloff_curve", "Falloff Curve"), curveSelect),
		newVoiceDialogField(lang.LocalizeKey("voice.rule.rolloff", "Rolloff Exponent"), rolloffSlider.row),
		wallsCheck,
		newVoiceDialogField(lang.LocalizeKey("voice.rule.wall_atten", "Wall Attenuation"), wallAttenSlider.row),
		commsCheck,
		muteVentCheck,
		hearVentCheck,
		camsCheck,
		newVoiceDialogField(lang.LocalizeKey("voice.rule.cam_vol", "Camera Volume"), camVolSlider.row),
		ghostsHearCheck,
		ghostsProxCheck,
		newVoiceDialogField(lang.LocalizeKey("voice.rule.ghost_vol", "Ghost Hearing Volume"), ghostsVolSlider.row),
		introMuteCheck,
		debugModeCheck,
	))
	form.SetMinSize(fyne.NewSize(380, 420))

	if !isHost {
		d := dialog.NewCustom(
			lang.LocalizeKey("voice.room_config.title_readonly", "Room Proximity Rules (Host)"),
			lang.LocalizeKey("common.close", "Close"),
			form,
			vp.launcher.state.Window,
		)
		d.Show()
		return
	}

	d := dialog.NewCustomConfirm(
		lang.LocalizeKey("voice.room_config.title_host", "Room Proximity Rules"),
		lang.LocalizeKey("common.save", "Save"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		form,
		func(save bool) {
			if !save {
				return
			}
			next := cfg
			if maxDistSlider.dirty {
				next.MaxDistance = float32(maxDistSlider.slider.Value)
			}
			if minDistSlider.dirty {
				next.MinDistance = float32(minDistSlider.slider.Value)
			}
			if curveSelect.Selected == optFalloffLin {
				next.FalloffCurve = proximity.FalloffLinear
			} else {
				next.FalloffCurve = proximity.FalloffExponential
			}
			if rolloffSlider.dirty {
				next.RolloffFactor = float32(rolloffSlider.slider.Value)
			}
			next.WallsBlockAudio = wallsCheck.Checked
			if wallAttenSlider.dirty {
				next.WallAttenuation = float32(wallAttenSlider.slider.Value)
			}
			next.DisableVoiceOnComms = commsCheck.Checked
			next.MuteInVent = muteVentCheck.Checked
			next.HearInVent = hearVentCheck.Checked
			next.HearThroughCameras = camsCheck.Checked
			if camVolSlider.dirty {
				next.CameraVolumeScale = float32(camVolSlider.slider.Value)
			}
			next.GhostsHearLiving = ghostsHearCheck.Checked
			next.GhostsHearLivingProximity = ghostsProxCheck.Checked
			if ghostsVolSlider.dirty {
				next.GhostsHearLivingVolume = float32(ghostsVolSlider.slider.Value)
			}
			next.MuteDuringIntro = introMuteCheck.Checked
			next.DebugMode = debugModeCheck.Checked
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

func localizeVoiceError(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		return lang.LocalizeKey("voice.error.timeout", "Voice connection timed out. Please retry.")
	case strings.Contains(lower, "host authority"):
		return lang.LocalizeKey("voice.error.host_authority", "Host authority could not be confirmed. Please retry.")
	case strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many"):
		return lang.LocalizeKey("voice.status.rate_limited", "Proximity VC: Rate limited, retrying later")
	case strings.Contains(lower, "not logged in"):
		return lang.LocalizeKey("voice.status.not_logged_in", "Proximity VC: Log in to Discord in Settings")
	default:
		return lang.LocalizeKey("voice.error.generic", "Voice connection error occurred. Please retry.")
	}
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
	if vs.LobbyID != 0 || vs.Joining || vs.CallStatus != proximity.CallStatusDisconnected {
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
