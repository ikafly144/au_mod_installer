//go:build windows

package launcher

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	imagedraw "image/draw"
	"image/png"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"uuid"

	discordsdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/bundled/lobbyutils"
	"github.com/ikafly144/au_mod_installer/v2/client/bundled/profileisolation"
	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
	"github.com/ikafly144/au_mod_installer/v2/pkg/progress"

	_ "image/gif"
	_ "image/jpeg"
)

type Launcher struct {
	state                   *uicommon.State
	launchButton            *widget.Button
	shareRoomButton         *widget.Button
	copyRoomLinkButton      *widget.Button
	inviteFriendsButton     *widget.Button
	roomVisibilitySelector  *widget.Select
	unpublishRoomButton     *widget.Button
	roomLinkEntry           *widget.Label
	roomLinkContainer       *fyne.Container
	roomLinkCompactBar      *fyne.Container
	roomLinkTray            *fyne.Container
	roomLinkTrayToggle      *widget.Button
	roomVoiceToggleCheck    *widget.Check
	updatingRoomVoiceToggle bool
	hostHasRoomLinkInfo     bool
	hostInRoomForVC         bool
	roomLinkTrayExpanded    bool
	voicePanel              *voicePanel
	createProfileButton     *widget.Button
	importProfileButton     *widget.Button

	profileList       *widget.List
	profileGrid       *fyne.Container
	profileGridScroll *container.Scroll
	profileViews      *fyne.Container
	toggleViewButton  *widget.Button
	sortOrderButton   *widget.Button
	sortSelect        *widget.Select
	profiles          []profile.Profile
	selectedProfileID uuid.UUID
	isGridView        bool
	sortMode          string
	sortDescending    bool

	joinMu               sync.Mutex
	joinAttemptGen       uint64
	inFlightJoinSession  string
	recentJoinSessions   map[string]time.Time
	lastDirectJoinKey    string
	lastDirectJoinTime   time.Time
	pendingAcceptVoice   map[string]pendingAcceptVoiceEntry
	recentInviteMessages map[uint64]time.Time

	modThumbMu             sync.Mutex
	modThumbnailImageCache map[string]image.Image
	modThumbnailFetched    map[string]bool
	modThumbnailLoading    map[string]bool

	friendAvatarMu      sync.Mutex
	friendAvatarCache   map[uint64]image.Image
	friendAvatarFetched map[uint64]bool
	friendAvatarLoading map[uint64]bool

	profileIconMu      sync.Mutex
	profileIconCache   map[uuid.UUID]image.Image
	profileIconFetched map[uuid.UUID]bool

	canLaunchListener binding.DataListener

	content *fyne.Container
}

var _ uicommon.Tab = (*Launcher)(nil)

const (
	prefLauncherViewMode       = "launcher.view_mode"
	prefLauncherSortMode       = "launcher.sort_mode"
	prefLauncherSortDescending = "launcher.sort_descending"

	viewModeList = "list"
	viewModeGrid = "grid"

	sortModeName     = "name"
	sortModePlaytime = "playtime"
	sortModeRecent   = "recent"

	launcherListThumbMinSize = float32(88)
	launcherGridCardWidth    = float32(124) // Icon area + inner gaps
	launcherGridCardHeight   = float32(172)
	launcherGridIconAreaSize = float32(116)
	launcherGridIconInset    = float32(2)
	launcherGridMenuSize     = float32(22)
	launcherGridMenuInset    = float32(4)
	launcherRunningBadgeSize = float32(24)
	launcherRunningBadgeGap  = float32(4)

	restoredProcessWatchInterval = 2 * time.Second
)

var launcherRunningProfileStrokeColor = color.NRGBA{R: 43, G: 138, B: 74, A: 255}

func NewLauncherTab(s *uicommon.State) *Launcher {
	var l Launcher
	viewMode := fyne.CurrentApp().Preferences().StringWithFallback(prefLauncherViewMode, viewModeList)
	sortMode := normalizeSortMode(fyne.CurrentApp().Preferences().StringWithFallback(prefLauncherSortMode, sortModeName))
	sortDescending := fyne.CurrentApp().Preferences().BoolWithFallback(prefLauncherSortDescending, defaultSortDescendingForMode(sortMode))
	publicVisibilityLabel := lang.LocalizeKey("launcher.party.visibility.public", "Anyone")
	privateVisibilityLabel := lang.LocalizeKey("launcher.party.visibility.private", "Invite Only")
	l = Launcher{
		state:               s,
		launchButton:        widget.NewButtonWithIcon(lang.LocalizeKey("launcher.launch", "Launch"), theme.MediaPlayIcon(), l.runLaunch),
		shareRoomButton:     widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.create", "Create Join Link"), theme.MailForwardIcon(), func() { l.shareCurrentRoom(true) }),
		copyRoomLinkButton:  widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.copy", "Copy Link"), theme.ContentCopyIcon(), l.copyRoomLinkToClipboard),
		inviteFriendsButton: widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.button", "Friend List"), theme.MailComposeIcon(), l.showDiscordFriendsDialog),
		unpublishRoomButton: widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.unpublish", "Stop Sharing"), theme.MediaStopIcon(), l.unpublishCurrentRoom),
		roomVisibilitySelector: widget.NewSelect([]string{publicVisibilityLabel, privateVisibilityLabel}, func(s string) {
			public := s == publicVisibilityLabel
			fyne.CurrentApp().Preferences().SetBool("public_party", public)
			if l.roomLinkTray != nil && l.state != nil && l.state.Core != nil {
				l.state.Core.RefreshRichPresence()
			}
		}),
		roomLinkEntry:          widget.NewLabel(""),
		createProfileButton:    widget.NewButtonWithIcon(lang.LocalizeKey("profile.create", "Create Profile"), theme.ContentAddIcon(), l.createProfile),
		importProfileButton:    widget.NewButtonWithIcon(lang.LocalizeKey("profile.import", "Import"), theme.ContentPasteIcon(), l.showImportDialog),
		sortMode:               sortMode,
		sortDescending:         sortDescending,
		isGridView:             viewMode == viewModeGrid,
		recentJoinSessions:     map[string]time.Time{},
		pendingAcceptVoice:     map[string]pendingAcceptVoiceEntry{},
		recentInviteMessages:   map[uint64]time.Time{},
		modThumbnailImageCache: map[string]image.Image{},
		modThumbnailFetched:    map[string]bool{},
		modThumbnailLoading:    map[string]bool{},
		friendAvatarCache:      map[uint64]image.Image{},
		friendAvatarFetched:    map[uint64]bool{},
		friendAvatarLoading:    map[uint64]bool{},
		profileIconCache:       map[uuid.UUID]image.Image{},
		profileIconFetched:     map[uuid.UUID]bool{},
	}
	l.createProfileButton.Importance = widget.HighImportance
	l.shareRoomButton.Importance = widget.MediumImportance
	l.inviteFriendsButton.Importance = widget.LowImportance
	l.shareRoomButton.Disable()
	l.copyRoomLinkButton.Importance = widget.LowImportance
	l.copyRoomLinkButton.Disable()
	l.unpublishRoomButton.Importance = widget.LowImportance
	l.unpublishRoomButton.Disable()
	l.roomLinkEntry.Selectable = true
	l.roomLinkEntry.Wrapping = fyne.TextWrapOff
	l.roomVisibilitySelector.SetSelectedIndex(func() int {
		if fyne.CurrentApp().Preferences().BoolWithFallback("public_party", true) {
			return 0
		} else {
			return 1
		}
	}())

	l.init()
	if s != nil && s.Core != nil {
		s.Core.AddFlagsListener(func(core.FlagSnapshot) {
			fyne.Do(func() {
				l.updateRoomLinkTrayVisibility()
			})
		})
	}

	return &l
}

const recentJoinTTL = 5 * time.Second

func (l *Launcher) tryStartJoinSession(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	l.joinMu.Lock()
	defer l.joinMu.Unlock()

	if l.inFlightJoinSession != "" {
		slog.Warn("Join session is already in flight", "inFlight", l.inFlightJoinSession, "requested", sessionID)
		return false
	}

	if l.recentJoinSessions == nil {
		l.recentJoinSessions = make(map[string]time.Time)
	}
	now := time.Now()
	for k, t := range l.recentJoinSessions {
		if now.Sub(t) > recentJoinTTL {
			delete(l.recentJoinSessions, k)
		}
	}
	if t, ok := l.recentJoinSessions[sessionID]; ok && now.Sub(t) < recentJoinTTL {
		slog.Warn("Join session was recently processed, skipping duplicate", "sessionID", sessionID)
		return false
	}

	l.joinAttemptGen++
	l.inFlightJoinSession = sessionID
	l.recentJoinSessions[sessionID] = now
	return true
}

func (l *Launcher) currentJoinAttemptGen() uint64 {
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	return l.joinAttemptGen
}

func (l *Launcher) finishJoinSession(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	if l.inFlightJoinSession == sessionID {
		l.inFlightJoinSession = ""
	}
}

type pendingAcceptVoiceEntry struct {
	decision proximity.RoomDecision
	setAt    time.Time
}

const (
	directJoinDebounceTTL = 5 * time.Second
	pendingAcceptVoiceTTL = 30 * time.Second
	recentInviteMsgTTL    = 60 * time.Second
)

func (l *Launcher) setPendingAcceptVoiceDecision(partyID string, decision proximity.RoomDecision) {
	hash := discord.ExtractLobbyHashFromPartyID(partyID)
	if hash == "" || decision == proximity.RoomDecisionUndecided {
		return
	}
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	now := time.Now()
	if l.pendingAcceptVoice == nil {
		l.pendingAcceptVoice = make(map[string]pendingAcceptVoiceEntry)
	}
	for k, v := range l.pendingAcceptVoice {
		if now.Sub(v.setAt) > pendingAcceptVoiceTTL {
			delete(l.pendingAcceptVoice, k)
		}
	}
	l.pendingAcceptVoice[hash] = pendingAcceptVoiceEntry{
		decision: decision,
		setAt:    now,
	}
}

func (l *Launcher) clearPendingAcceptVoiceDecision(partyID string) {
	hash := discord.ExtractLobbyHashFromPartyID(partyID)
	if hash == "" {
		return
	}
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	delete(l.pendingAcceptVoice, hash)
}

func (l *Launcher) consumePendingAcceptVoiceDecision(lobbyHash string) proximity.RoomDecision {
	hash := strings.ToLower(strings.TrimSpace(lobbyHash))
	if hash == "" {
		return proximity.RoomDecisionUndecided
	}
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	now := time.Now()
	for k, v := range l.pendingAcceptVoice {
		if now.Sub(v.setAt) > pendingAcceptVoiceTTL {
			delete(l.pendingAcceptVoice, k)
		}
	}
	entry, ok := l.pendingAcceptVoice[hash]
	if !ok {
		return proximity.RoomDecisionUndecided
	}
	delete(l.pendingAcceptVoice, hash)
	return entry.decision
}

func sameAPIServerBase(a, b string) bool {
	pa, errA := url.Parse(strings.TrimSpace(a))
	pb, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || pa.Scheme == "" || pa.Host == "" || pb.Scheme == "" || pb.Host == "" {
		return false
	}
	return strings.EqualFold(pa.Scheme, pb.Scheme) &&
		strings.EqualFold(pa.Host, pb.Host) &&
		strings.TrimRight(pa.Path, "/") == strings.TrimRight(pb.Path, "/")
}

func (l *Launcher) markInviteMessageHandled(msgID uint64) bool {
	if msgID == 0 {
		return false
	}
	l.joinMu.Lock()
	defer l.joinMu.Unlock()
	now := time.Now()
	if l.recentInviteMessages == nil {
		l.recentInviteMessages = make(map[uint64]time.Time)
	}
	for id, t := range l.recentInviteMessages {
		if now.Sub(t) > recentInviteMsgTTL {
			delete(l.recentInviteMessages, id)
		}
	}
	if t, ok := l.recentInviteMessages[msgID]; ok && now.Sub(t) <= recentInviteMsgTTL {
		return true
	}
	l.recentInviteMessages[msgID] = now
	return false
}

func (l *Launcher) trySendDirectJoin(pid int, joinInfo core.LaunchJoinInfo) bool {
	joinKey := fmt.Sprintf("%d:%s:%s:%d", pid, joinInfo.LobbyCode, joinInfo.MatchMakerIp, joinInfo.MatchMakerPort)
	l.joinMu.Lock()
	defer l.joinMu.Unlock()

	now := time.Now()
	if l.lastDirectJoinKey == joinKey && now.Sub(l.lastDirectJoinTime) < directJoinDebounceTTL {
		slog.Warn("Skipping duplicate direct join request to game process", "key", joinKey)
		return false
	}
	l.lastDirectJoinKey = joinKey
	l.lastDirectJoinTime = now
	return true
}

func (l *Launcher) HandleJoinLink(s string) {
	l.handleJoinLinkWithVoiceDecision(s, proximity.RoomDecisionUndecided, true)
}

func (l *Launcher) handleJoinLinkWithVoiceDecision(s string, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	if strings.HasPrefix(s, "mod-of-us://") {
		l.handleJoinGameURIWithVoiceDecision(s, presetDecision, allowDiscordFallback)
		return
	}
	uri, err := url.Parse(s)
	if err != nil {
		slog.Error("Failed to parse join URI", "error", err, "uri", s)
		return
	}
	sessionID := uri.Query().Get("session_id")
	if sessionID == "" {
		path := strings.TrimPrefix(uri.Path, "/")
		if after, ok := strings.CutPrefix(path, "v2/"); ok {
			sessionID = after
		} else if after, ok := strings.CutPrefix(path, "v1/"); ok {
			sessionID = after
		} else if !strings.Contains(path, "/") && path != "" {
			sessionID = path
		}
	}
	if sessionID == "" && s != "" && !strings.Contains(s, "/") && !strings.Contains(s, ":") && !strings.Contains(s, "?") {
		sessionID = s
	}
	gameLink := &core.JoinGameLink{
		SessionID:  sessionID,
		ServerBase: l.state.Rest.ServerBaseURL(),
	}
	l.handleGameLinkWithVoiceDecision(gameLink, presetDecision, allowDiscordFallback)
}

func (l *Launcher) getDiscordUserName(userID uint64) string {
	senderName := fmt.Sprintf("User %d", userID)
	if u, ok := l.state.Core.DiscordService.Client().GetUser(userID); ok {
		if name := strings.TrimSpace(u.DisplayName()); name != "" {
			senderName = name
		} else if name := strings.TrimSpace(u.Username()); name != "" {
			senderName = name
		}
	}
	return senderName
}

func (l *Launcher) handleActivityInvite(invite *discordsdk.ActivityInvite) {
	if invite == nil {
		return
	}
	var clonedInvite discordsdk.ActivityInvite
	clonedInvite.Clone(invite)

	switch clonedInvite.Type() {
	case discordsdk.ActivityActionTypesJoinRequest:
		senderID := clonedInvite.SenderId()
		senderName := l.getDiscordUserName(senderID)

		if fyne.CurrentApp().Preferences().BoolWithFallback("public_party", true) {
			l.state.Core.DiscordService.SendActivityJoinRequestReply(&clonedInvite, func(err error) {
				defer clonedInvite.Drop()
				if err != nil {
					slog.Warn("Failed to auto-accept Discord join request", "error", err, "senderID", senderID)
					return
				}
				uicommon.Notify(
					lang.LocalizeKey("notification.join_request_auto_accepted.title", "Join Request Auto-Accepted"),
					lang.LocalizeKey("notification.join_request_auto_accepted.message", "Automatically accepted {{.Name}}'s join request.", map[string]any{"Name": senderName}),
				)
			})
			return
		}

		uicommon.Notify(
			lang.LocalizeKey("notification.join_request.title", "Join Request Received"),
			lang.LocalizeKey("notification.join_request.message", "{{.Name}} has requested to join your game.", map[string]any{"Name": senderName}),
		)

		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else if l.state.Window != nil {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}

			title := lang.LocalizeKey("launcher.discord_friends.join_request_received_title", "Join Request Received")
			msg := lang.LocalizeKey(
				"launcher.discord_friends.join_request_received_message",
				"{{.Name}} has requested to join your game. Accept?",
				map[string]any{"Name": senderName},
			)

			d := dialog.NewConfirm(
				title,
				msg,
				func(accept bool) {
					if !accept {
						clonedInvite.Drop()
						return
					}
					l.state.Core.DiscordService.SendActivityJoinRequestReply(&clonedInvite, func(err error) {
						defer clonedInvite.Drop()
						if err != nil {
							fyne.Do(func() {
								l.state.ShowErrorDialog(err)
							})
						}
					})
				},
				l.state.Window,
			)
			d.SetDismissText(lang.LocalizeKey("launcher.discord_friends.join_request_reject", "Decline"))
			d.SetConfirmText(lang.LocalizeKey("launcher.discord_friends.join_request_accept", "Accept"))
			d.Show()
		})

	case discordsdk.ActivityActionTypesJoin:
		if l.markInviteMessageHandled(clonedInvite.MessageId()) {
			clonedInvite.Drop()
			return
		}
		senderID := clonedInvite.SenderId()
		senderName := l.getDiscordUserName(senderID)
		partyID := strings.TrimSpace(clonedInvite.PartyId())

		if found, joinVC := l.state.Core.DiscordService.ConsumeSentJoinRequestWithVoiceForInvite(senderID, partyID); found {
			decision := proximity.RoomDecisionDeclined
			if joinVC {
				decision = proximity.RoomDecisionAccepted
			}
			uicommon.Notify(
				lang.LocalizeKey("notification.invite.title", "Game Invite Received"),
				lang.LocalizeKey("notification.invite.message", "Received game invite."),
			)

			client := l.state.Core.DiscordService.Client()
			if client != nil {
				l.setPendingAcceptVoiceDecision(partyID, decision)
				client.AcceptActivityInvite(&clonedInvite, func(result *discordsdk.ClientResult, secret string) {
					defer clonedInvite.Drop()
					if !result.Successful() || secret == "" {
						l.clearPendingAcceptVoiceDecision(partyID)
						return
					}
					l.handleJoinLinkWithVoiceDecision(secret, decision, false)
				})
			} else {
				clonedInvite.Drop()
			}
			return
		}

		uicommon.Notify(
			lang.LocalizeKey("notification.invite.title", "Game Invite Received"),
			lang.LocalizeKey("notification.invite.message_from_user", "{{.Name}} has invited you to join their game.", map[string]any{"Name": senderName}),
		)

		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else if l.state.Window != nil {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}

			title := lang.LocalizeKey("launcher.discord_friends.invite_received_title", "Game Invite Received")
			msgLabel := widget.NewLabel(lang.LocalizeKey(
				"launcher.discord_friends.invite_received_message",
				"{{.Name}} has invited you to join their game. Join?",
				map[string]any{"Name": senderName},
			))
			msgLabel.Wrapping = fyne.TextWrapWord
			joinVCCheck := widget.NewCheck(
				lang.LocalizeKey("voice.join_prompt.checkbox", "Join proximity voice chat if enabled in this room"),
				nil,
			)
			content := container.NewVBox(msgLabel, joinVCCheck)

			d := dialog.NewCustomConfirm(
				title,
				lang.LocalizeKey("launcher.discord_friends.invite_accept", "Join"),
				lang.LocalizeKey("launcher.discord_friends.invite_reject", "Decline"),
				content,
				func(accept bool) {
					if !accept {
						clonedInvite.Drop()
						return
					}
					decision := proximity.RoomDecisionDeclined
					if joinVCCheck.Checked {
						decision = proximity.RoomDecisionAccepted
					}
					client := l.state.Core.DiscordService.Client()
					if client != nil {
						l.setPendingAcceptVoiceDecision(partyID, decision)
						client.AcceptActivityInvite(&clonedInvite, func(result *discordsdk.ClientResult, secret string) {
							defer clonedInvite.Drop()
							if !result.Successful() || secret == "" {
								l.clearPendingAcceptVoiceDecision(partyID)
								return
							}
							l.handleJoinLinkWithVoiceDecision(secret, decision, false)
						})
					} else {
						clonedInvite.Drop()
					}
				},
				l.state.Window,
			)
			d.Show()
		})
	default:
		clonedInvite.Drop()
	}
}

func (l *Launcher) init() {
	client := l.state.Core.DiscordService.Client()
	client.SetActivityJoinCallback(l.HandleJoinLink)
	l.state.Core.DiscordService.AddActivityInviteCallback(l.handleActivityInvite)

	l.state.OnSharedURIReceived = func(uri string) {
		l.state.SharedURI = uri
		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
			l.checkSharedURI()
		})
	}
	l.state.OnSharedArchiveReceived = func(path string) {
		l.state.SharedArchive = path
		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
			l.checkSharedArchive()
		})
	}
	l.state.OnActivateReceived = func() {
		fyne.Do(func() {
			if l.state.ShowWindow != nil {
				l.state.ShowWindow()
			} else {
				l.state.Window.Show()
				l.state.Window.RequestFocus()
			}
		})
	}
	l.state.OnDroppedURIs = func(uris []fyne.URI) {
		fyne.Do(func() {
			l.handleDroppedURIs(uris)
		})
	}
	l.state.OnGameStarted = func(profileID uuid.UUID, pid int) {
		fyne.Do(func() {
			l.refreshProfileHighlights()
			l.checkLaunchState()
		})
	}
	l.state.OnGameExited = func(profileID uuid.UUID) {
		l.state.Core.InvalidateCachedRoomShareAsync()
		fyne.Do(func() {
			l.refreshProfileHighlights()
			l.refreshRoomLinkUI(nil, false)
			l.checkLaunchState()
		})
	}
	l.state.OnLobbyInfoUpdated = func(info *core.IPCLobbyInfo) {
		slog.Info("Received lobby info", "info", fmt.Sprintf("%+v", info))
		fyne.Do(func() {
			l.refreshRoomLinkUI(info, true)
		})
	}
	l.state.OnProfileMetricsUpdated = func(profileID uuid.UUID) {
		fyne.Do(func() {
			l.refreshProfiles()
		})
	}
	l.setupRoomLinkUI()
	bind := binding.NewString()
	bind.AddListener(binding.NewDataListener(func() {
		l.copyRoomLinkButton.SetText(lang.LocalizeKey("launcher.join_link.copy", "Copy Link"))
		if link, err := bind.Get(); err != nil || strings.TrimSpace(link) == "" {
			l.copyRoomLinkButton.Disable()
			return
		}
		l.copyRoomLinkButton.Enable()
	}))
	if l.canLaunchListener == nil {
		l.canLaunchListener = binding.NewDataListener(l.checkLaunchState)
		l.state.CanLaunch.AddListener(l.canLaunchListener)
	}
	l.launchButton.Importance = widget.HighImportance

	l.setupProfileList()
	l.setupProfileGrid()
	l.setupToolbar()
	l.refreshProfiles()
	l.checkLaunchState()
	l.checkSharedURI()
	l.checkSharedArchive()
	l.restoreRunningProfiles()
}

func (l *Launcher) restoreRunningProfiles() {
	runningProfiles, err := l.state.Core.LoadRunningProfilesFromLocks()
	if err != nil {
		slog.Warn("Failed to load running profiles from lock files", "error", err)
		return
	}

	restored := false
	for _, info := range runningProfiles {
		if restored {
			slog.Warn("Skipping extra running profile lock because launcher supports one active profile", "profile_id", info.ProfileID, "game_pid", info.GamePID)
			continue
		}
		prof, ok := l.state.Core.ProfileManager.Get(info.ProfileID)
		if !ok {
			slog.Warn("Skipping running profile lock because profile was not found", "profile_id", info.ProfileID, "game_pid", info.GamePID)
			continue
		}
		directJoinEnabled := info.DirectJoinEnabled
		proximityEnabled := info.ProximityVoiceEnabled
		if !info.CapabilitiesRecorded {
			hasLegacyLobbyUtils := false
			for _, v := range prof.Versions() {
				if v.ModID == modmgr.ModIDLobbyUtils {
					hasLegacyLobbyUtils = true
					break
				}
			}
			if !hasLegacyLobbyUtils && l.state.Core.ConfigDir != "" {
				pluginPath := filepath.Join(l.state.Core.ConfigDir, "profiles", info.ProfileID.String(), filepath.FromSlash(lobbyutils.PluginRelPath))
				if stat, statErr := os.Stat(pluginPath); statErr == nil && !stat.IsDir() {
					hasLegacyLobbyUtils = true
				}
			}
			if hasLegacyLobbyUtils {
				directJoinEnabled = true
				proximityEnabled = true
			}
		}
		slog.Info("Restoring running profile from lock file", "profile_id", info.ProfileID, "game_pid", info.GamePID, "direct_join", directJoinEnabled, "proximity_voice", proximityEnabled, "play_started_at", info.PlayStartedAt)
		l.state.Core.SetRunningDirectJoin(directJoinEnabled)
		l.state.Core.SetRunningProximityVoice(proximityEnabled)
		l.state.Core.SetRunningPlayStartedAt(info.PlayStartedAt)
		l.state.Core.SetRunningProfile(info.ProfileID)
		restored = true
		l.state.Core.OnGameStartedInternal(info.ProfileID, info.GamePID)
		l.state.Core.WatchRestoredRunningProfile(info.ProfileID, info.GamePID, info.PlayStartedAt, restoredProcessWatchInterval, func() {
			fyne.Do(l.checkLaunchState)
			if err := l.state.UpdateProfileLaunchMetrics(info.ProfileID, info.PlayStartedAt, time.Now()); err != nil {
				l.state.SetError(err)
			}
		})
		fyne.Do(l.checkLaunchState)
	}
}

func (l *Launcher) setupRoomLinkUI() {
	l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
	l.copyRoomLinkButton.Disable()
	l.unpublishRoomButton.Disable()
	l.unpublishRoomButton.Hide()
	l.shareRoomButton.Hide()
	panelBackground := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	panelBackground.CornerRadius = theme.InputRadiusSize()
	linkBackground := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	linkBackground.CornerRadius = theme.InputRadiusSize()
	l.roomLinkContainer = container.NewBorder(
		nil, nil, nil,
		l.unpublishRoomButton,
		container.NewStack(
			linkBackground,
			container.NewHScroll(l.roomLinkEntry),
		),
	)
	l.roomLinkTrayToggle = widget.NewButtonWithIcon(lang.LocalizeKey("launcher.join_link.tray_title", "Show URL"), theme.MoveUpIcon(), func() {
		l.setRoomLinkTrayExpanded(!l.roomLinkTrayExpanded)
	})
	l.roomLinkTrayToggle.Importance = widget.LowImportance
	l.roomLinkCompactBar = container.NewBorder(
		nil, nil,
		container.NewHBox(l.shareRoomButton, l.copyRoomLinkButton, l.roomVisibilitySelector),
		l.roomLinkTrayToggle,
	)
	l.roomLinkCompactBar.Hide()
	l.roomVoiceToggleCheck = widget.NewCheck(lang.LocalizeKey("voice.host_toggle.label", "Enable proximity VC for this room"), func(checked bool) {
		if l.updatingRoomVoiceToggle || l.state.Core == nil || l.state.Core.Proximity == nil {
			return
		}
		if !checked {
			l.state.Core.Proximity.SetHostRoomVoiceEnabled(false)
			return
		}
		ds := l.state.Core.DiscordService
		if ds != nil && ds.IsLoggedIn() {
			l.state.Core.Proximity.SetHostRoomVoiceEnabled(true)
			return
		}
		targetRoom := l.state.Core.Proximity.SnapshotViewState().RoomKey
		l.updatingRoomVoiceToggle = true
		l.roomVoiceToggleCheck.SetChecked(false)
		l.updatingRoomVoiceToggle = false
		uicommon.StartDiscordAccountLinking(l.state, func() {
			fyne.Do(func() {
				if l.state.Core != nil && l.state.Core.Proximity != nil {
					l.state.Core.Proximity.SetHostRoomVoiceEnabledForRoom(targetRoom, true)
				}
			})
		})
	})
	l.roomVoiceToggleCheck.Hide()
	l.roomLinkTray = container.NewStack(
		panelBackground,
		container.NewPadded(container.NewVBox(
			l.roomLinkContainer,
			l.roomLinkCompactBar,
			l.roomVoiceToggleCheck,
		)),
	)
	l.setRoomLinkTrayExpanded(false)
	l.roomLinkTray.Hide()
}

func (l *Launcher) syncRoomLinkActionButtons(hasActiveLink bool) {
	autoSharing := fyne.CurrentApp().Preferences().BoolWithFallback("auto_sharing", true)
	if !autoSharing && !hasActiveLink {
		l.shareRoomButton.Show()
		if l.hostHasRoomLinkInfo {
			l.shareRoomButton.Enable()
		} else {
			l.shareRoomButton.Disable()
		}
		l.copyRoomLinkButton.Disable()
		l.copyRoomLinkButton.Hide()
	} else {
		l.shareRoomButton.Hide()
		l.copyRoomLinkButton.Show()
		if hasActiveLink {
			l.copyRoomLinkButton.Enable()
		} else {
			l.copyRoomLinkButton.Disable()
		}
	}
	if !autoSharing && hasActiveLink {
		l.unpublishRoomButton.Enable()
		l.unpublishRoomButton.Show()
	} else {
		l.unpublishRoomButton.Disable()
		l.unpublishRoomButton.Hide()
	}
	if l.roomLinkCompactBar != nil {
		l.roomLinkCompactBar.Refresh()
	}
	if l.roomLinkContainer != nil {
		l.roomLinkContainer.Refresh()
	}
}

func (l *Launcher) updateRoomLinkTrayVisibility() {
	if l.roomLinkTray == nil {
		return
	}
	if l.roomLinkCompactBar != nil {
		if l.hostHasRoomLinkInfo {
			l.roomLinkCompactBar.Show()
		} else {
			l.roomLinkCompactBar.Hide()
			l.setRoomLinkTrayExpanded(false)
		}
	}
	if l.roomVoiceToggleCheck != nil {
		hostVCAllowed := l.state != nil && l.state.Core != nil && l.state.Core.IsHostVCAllowed()
		if l.hostInRoomForVC && hostVCAllowed {
			l.roomVoiceToggleCheck.Show()
		} else {
			l.roomVoiceToggleCheck.Hide()
		}
	}
	hostVCAllowed := l.state != nil && l.state.Core != nil && l.state.Core.IsHostVCAllowed()
	shouldShow := l.hostHasRoomLinkInfo || (l.hostInRoomForVC && hostVCAllowed)
	wasVisible := l.roomLinkTray.Visible()
	if shouldShow {
		l.roomLinkTray.Show()
	} else {
		l.roomLinkTray.Hide()
	}
	l.roomLinkTray.Refresh()
	if wasVisible != shouldShow && l.content != nil {
		l.content.Refresh()
	}
}

func (l *Launcher) syncHostRoomVoiceToggle(inHostRoom, vcEnabled bool) {
	if l.roomVoiceToggleCheck == nil {
		return
	}
	changed := l.hostInRoomForVC != inHostRoom
	l.hostInRoomForVC = inHostRoom
	if l.roomVoiceToggleCheck.Checked != vcEnabled {
		l.updatingRoomVoiceToggle = true
		l.roomVoiceToggleCheck.SetChecked(vcEnabled)
		l.updatingRoomVoiceToggle = false
	}
	if changed {
		l.updateRoomLinkTrayVisibility()
	}
}

func (l *Launcher) setRoomLinkTrayExpanded(expanded bool) {
	l.roomLinkTrayExpanded = expanded
	if l.roomLinkContainer == nil || l.roomLinkTrayToggle == nil {
		return
	}
	if expanded {
		l.roomLinkContainer.Show()
		l.roomLinkTrayToggle.SetIcon(theme.MoveDownIcon())
	} else {
		l.roomLinkContainer.Hide()
		l.roomLinkTrayToggle.SetIcon(theme.MoveUpIcon())
	}
	if l.roomLinkTray != nil {
		l.roomLinkTray.Refresh()
	}
}

func (l *Launcher) refreshProfileHighlights() {
	l.profileList.Refresh()
	l.refreshProfileGrid()
}

func (l *Launcher) newRunningProfileBadge() *fyne.Container {
	badge := uitheme.NewIndicatorBadge(launcherRunningProfileStrokeColor, theme.MediaPlayIcon(), launcherRunningBadgeSize)
	badge.Resize(fyne.NewSquareSize(launcherRunningBadgeSize))
	badge.Move(fyne.NewPos(launcherRunningBadgeGap, launcherRunningBadgeGap))
	return container.NewWithoutLayout(badge)
}

func (l *Launcher) applyProfileBorderStyle(bg *canvas.Rectangle, profileID uuid.UUID) {
	bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	bg.StrokeWidth = 1
	if l.state.Core.IsProfileRunning(profileID) {
		bg.StrokeColor = launcherRunningProfileStrokeColor
		bg.StrokeWidth = 2
		return
	}
	if profileID == l.selectedProfileID {
		bg.StrokeColor = theme.Color(theme.ColorNamePrimary)
		bg.StrokeWidth = 2
	}
}

func (l *Launcher) refreshRoomLinkUI(info *core.IPCLobbyInfo, running bool) {
	if !running || !l.state.Core.IsDirectJoinEnabledForRunningProfile() {
		l.hostHasRoomLinkInfo = false
		l.setRoomLinkTrayExpanded(false)
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		return
	}
	room, ok := l.state.Core.CurrentRoomInfo(info)
	if !ok {
		l.hostHasRoomLinkInfo = false
		l.setRoomLinkTrayExpanded(false)
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		hadShare := l.state.Core.GetSharedRoom().SessionID != "" || l.state.Core.GetSharedRoom().URL != ""
		l.state.Core.InvalidateCachedRoomShareAsync()
		if hadShare {
			l.state.Core.RefreshRichPresence()
		}
		return
	}

	l.hostHasRoomLinkInfo = true
	runningProfileID, _ := l.state.Core.CurrentRunningProfileAndPID()
	key := core.RoomKeyForCache(room, runningProfileID)
	cache := l.state.Core.GetSharedRoom()
	if cache.RoomKey != key {
		if fyne.CurrentApp().Preferences().BoolWithFallback("auto_sharing", true) {
			l.syncRoomLinkActionButtons(false)
			l.updateRoomLinkTrayVisibility()
			l.state.Core.InvalidateCachedRoomShareAsync()
			if cache.SessionID != "" || cache.URL != "" {
				l.state.Core.RefreshRichPresence()
			}
			l.shareCurrentRoom(false)
			return
		}
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
		l.updateRoomLinkTrayVisibility()
		if cache.SessionID != "" || cache.URL != "" {
			l.state.Core.InvalidateCachedRoomShareAsync()
			l.state.Core.RefreshRichPresence()
		}
		return
	}
	if cache.URL != "" && cache.ExpiresAt.After(time.Now()) {
		l.roomLinkEntry.SetText(cache.URL)
		l.syncRoomLinkActionButtons(true)
	} else {
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
	}
	l.updateRoomLinkTrayVisibility()
}

func (l *Launcher) copyRoomLinkToClipboard() {
	link := strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
	if link == "" {
		return
	}
	fyne.CurrentApp().Clipboard().SetContent(link)
	l.state.ShowInfoDialog(
		lang.LocalizeKey("common.success", "Success"),
		lang.LocalizeKey("launcher.join_link.copied", "Copied join link to clipboard."),
	)
}

func (l *Launcher) unpublishCurrentRoom() {
	cache := l.state.Core.GetSharedRoom()
	if cache.SessionID == "" || cache.HostKey == "" {
		return
	}
	l.state.Core.SetSharedRoom(core.SharedRoomLink{})
	l.state.Core.RefreshRichPresence()

	if err := l.state.Rest.DeleteSharedGame(cache.SessionID, cache.HostKey); err != nil {
		slog.Warn("Failed to unpublish room link", "error", err, "session_id", cache.SessionID)
	}

	fyne.Do(func() {
		l.roomLinkEntry.SetText(lang.LocalizeKey("launcher.join_link.placeholder", "No room shared now"))
		l.syncRoomLinkActionButtons(false)
	})
	l.state.ShowInfoDialog(
		lang.LocalizeKey("common.success", "Success"),
		lang.LocalizeKey("launcher.join_link.unpublished", "Unpublished join link."),
	)
}

func (l *Launcher) shareCurrentRoom(copyToClipboard bool) {
	if l.state.Core.IsRoomShareGenerating() {
		return
	}
	l.state.Core.SetRoomShareGenerating(true)
	defer func() {
		l.state.Core.SetRoomShareGenerating(false)
	}()

	prof, _, ok := l.state.Core.CurrentRunningProfile()
	if !ok {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.no_running_profile", "No running profile found.")))
		return
	}
	room, ok := l.state.Core.CurrentRoomInfo(l.state.Core.GetLobbyInfo())
	if !ok {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.no_room", "Could not get room info. Please join a room and try again.")))
		return
	}
	roomKey := core.RoomKeyForCache(room, prof.ID)

	cache := l.state.Core.GetSharedRoom()
	if cache.RoomKey == roomKey && cache.URL != "" && cache.ExpiresAt.After(time.Now()) {
		fyne.Do(func() {
			l.hostHasRoomLinkInfo = true
			l.roomLinkEntry.SetText(cache.URL)
			l.syncRoomLinkActionButtons(true)
			l.updateRoomLinkTrayVisibility()
		})
		if copyToClipboard {
			l.copyRoomLinkToClipboard()
		}
		return
	}

	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	base := strings.TrimSpace(l.state.Rest.ServerBaseURL())
	if base == "" {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.join_link.server_unavailable", "Cannot generate join link in this mode.")))
		return
	}
	aupack, err := l.state.Core.ExportProfileArchive(prof, iconPNG)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	rs, err := l.state.Rest.ShareGame(aupack, room)
	if err != nil {
		l.state.ShowErrorDialog(err)
		return
	}
	if strings.HasPrefix(rs.URL, "/") {
		rs.URL = strings.TrimRight(base, "/") + rs.URL
	}
	l.state.Core.SetSharedRoom(core.SharedRoomLink{
		RoomKey:   roomKey,
		URL:       rs.URL,
		SessionID: rs.SessionID,
		HostKey:   rs.HostKey,
		ExpiresAt: rs.ExpiresAt,
	})
	l.state.Core.RefreshRichPresence()
	fyne.Do(func() {
		l.hostHasRoomLinkInfo = true
		l.roomLinkEntry.SetText(rs.URL)
		l.syncRoomLinkActionButtons(true)
		l.updateRoomLinkTrayVisibility()
	})
	if copyToClipboard {
		fyne.Do(l.copyRoomLinkToClipboard)
	}
}

func (l *Launcher) canSendDiscordInvite() bool {
	if l.state == nil || l.state.Core == nil || l.state.Core.DiscordService == nil {
		return false
	}
	if !l.state.Core.DiscordService.IsLoggedIn() {
		return false
	}
	if !l.state.Core.HasActiveJoinableShare() {
		return false
	}
	_, active := l.state.Core.DiscordService.CurrentActivity()
	return active
}

func (l *Launcher) inSameRoomProximityUserIDs() map[uint64]bool {
	if l.state == nil || l.state.Core == nil || l.state.Core.Proximity == nil {
		return nil
	}
	vs := l.state.Core.Proximity.SnapshotViewState()
	if !vs.InGameRoom || !vs.ConnectedToVCRoom {
		return nil
	}
	users := make(map[uint64]bool, len(vs.Participants))
	for _, p := range vs.Participants {
		if !p.IsSelf && p.UserID != 0 {
			users[p.UserID] = true
		}
	}
	return users
}

func (l *Launcher) isFriendInSameSession(friendID uint64) bool {
	if friendID == 0 || l.state == nil || l.state.Core == nil {
		return false
	}
	if proxUsers := l.inSameRoomProximityUserIDs(); proxUsers[friendID] {
		return true
	}
	if l.state.Core.DiscordService == nil {
		return false
	}
	myLobby := l.state.Core.GetLobbyInfo()
	var myLobbyHash string
	if myLobby != nil && myLobby.IsConnected && myLobby.LobbyCode != "" {
		myLobbyHash = discord.ComputeLobbyHashHex(myLobby.MatchMakerIp, myLobby.MatchMakerPort, myLobby.ServerIP, myLobby.ServerPort, myLobby.LobbyCode)
	}
	myShareURL := strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
	return l.state.Core.DiscordService.IsUserInSameSession(friendID, myLobbyHash, myShareURL)
}

var (
	discordStatusOnlineColor  = color.NRGBA{R: 0x23, G: 0xA5, B: 0x5A, A: 0xFF}
	discordStatusIdleColor    = color.NRGBA{R: 0xF0, G: 0xB2, B: 0x32, A: 0xFF}
	discordStatusDndColor     = color.NRGBA{R: 0xF2, G: 0x3F, B: 0x43, A: 0xFF}
	discordStatusOfflineColor = color.NRGBA{R: 0x80, G: 0x84, B: 0x8E, A: 0xFF}
)

func discordStatusColor(status discordsdk.StatusType) color.Color {
	switch status {
	case discordsdk.StatusTypeOnline:
		return discordStatusOnlineColor
	case discordsdk.StatusTypeIdle, discordsdk.StatusTypeStreaming:
		return discordStatusIdleColor
	case discordsdk.StatusTypeDnd:
		return discordStatusDndColor
	case discordsdk.StatusTypeOffline, discordsdk.StatusTypeInvisible:
		return discordStatusOfflineColor
	default:
		return discordStatusOfflineColor
	}
}

func discordStatusPriority(status discordsdk.StatusType, isPlayingModOfUs bool, canJoin bool, inSameSession bool) int {
	if isPlayingModOfUs {
		if inSameSession {
			return 0
		}
		if canJoin {
			return 1
		}
		return 2
	}
	switch status {
	case discordsdk.StatusTypeOnline:
		return 3
	case discordsdk.StatusTypeIdle, discordsdk.StatusTypeStreaming:
		return 4
	case discordsdk.StatusTypeDnd:
		return 5
	case discordsdk.StatusTypeOffline, discordsdk.StatusTypeInvisible:
		return 6
	default:
		return 7
	}
}

func (l *Launcher) showDiscordFriendsDialog() {
	if l.state == nil || l.state.Core == nil || l.state.Core.DiscordService == nil {
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("settings.discord_unavailable", "Discord is unavailable.")))
		return
	}
	ds := l.state.Core.DiscordService
	if ds.IsSigningIn() {
		l.state.ShowInfoDialog(
			lang.LocalizeKey("settings.discord_login_in_progress_title", "Login In Progress"),
			lang.LocalizeKey("settings.discord_login_in_progress_message", "Discord login is already in progress."),
		)
		return
	}
	if !ds.IsLoggedIn() {
		uicommon.StartDiscordAccountLinking(l.state, l.showDiscordFriendsDialog)
		return
	}

	if !ds.IsReady() {
		progress := widget.NewProgressBarInfinite()
		d := dialog.NewCustomWithoutButtons(
			lang.LocalizeKey("settings.discord_login_in_progress_title", "Login in progress"),
			container.NewVBox(widget.NewLabel(lang.LocalizeKey("settings.discord_login_in_progress_message", "Login in progress...")), progress),
			l.state.Window,
		)
		d.Show()
		go func() {
			ds.WaitReady()
			fyne.Do(func() {
				d.Hide()
				l.showDiscordFriendsDialog()
			})
		}()
		return
	}

	const friendAvatarSize = float32(44)
	const friendStatusSize = float32(13)

	var d *dialog.CustomDialog
	var refreshSeq uint64
	var dialogClosed bool

	friendsBox := container.NewVBox()
	friendsScroll := container.NewVScroll(friendsBox)
	friendsEmpty := widget.NewLabel(lang.LocalizeKey("launcher.discord_friends.empty", "No friends found."))
	friendsEmpty.Alignment = fyne.TextAlignCenter
	friendsEmpty.Hide()
	loading := widget.NewProgressBarInfinite()
	loading.Hide()

	requestsBox := container.NewVBox()
	requestsScroll := container.NewVScroll(requestsBox)
	requestsEmpty := widget.NewLabel(lang.LocalizeKey("launcher.discord_friends.requests_empty", "No pending friend requests."))
	requestsEmpty.Alignment = fyne.TextAlignCenter
	requestsEmpty.Hide()

	blockedBox := container.NewVBox()
	blockedScroll := container.NewVScroll(blockedBox)
	blockedEmpty := widget.NewLabel(lang.LocalizeKey("launcher.discord_friends.blocked_empty", "No blocked users."))
	blockedEmpty.Alignment = fyne.TextAlignCenter
	blockedEmpty.Hide()

	searchBar := widget.NewEntry()
	searchBar.SetPlaceHolder(lang.LocalizeKey("launcher.discord_friends.search_placeholder", "Search by name..."))

	buildAvatar := func(entry discord.RelationshipEntry) fyne.CanvasObject {
		avatarBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
		avatarBg.CornerRadius = 6
		avatarBg.SetMinSize(fyne.NewSquareSize(friendAvatarSize))
		avatar := canvas.NewImageFromImage(placeholderProfileIcon(int(friendAvatarSize)))
		avatar.CornerRadius = 8
		avatar.SetMinSize(fyne.NewSquareSize(friendAvatarSize))
		avatar.FillMode = canvas.ImageFillContain
		status := canvas.NewCircle(discordStatusColor(entry.Status))
		status.StrokeColor = theme.Color(theme.ColorNameBackground)
		status.StrokeWidth = 2
		l.refreshDiscordFriendAvatarCanvas(avatar, entry.UserID, int(friendAvatarSize))
		l.ensureDiscordFriendAvatarLoaded(entry.UserID, entry.AvatarURL, func() {
			l.refreshDiscordFriendAvatarCanvas(avatar, entry.UserID, int(friendAvatarSize))
		})
		return container.New(&discordFriendAvatarLayout{
			statusSize: friendStatusSize,
			inset:      2,
		}, avatarBg, avatar, status)
	}

	buildSectionHeader := func(title string, count int) fyne.CanvasObject {
		lbl := uitheme.NewSecondaryLabelWithStyle(fmt.Sprintf("%s (%d)", title, count), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		return container.NewVBox(widget.NewSeparator(), lbl)
	}

	wrapCard := func(content fyne.CanvasObject) fyne.CanvasObject {
		bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
		bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
		bg.StrokeWidth = 1
		bg.CornerRadius = theme.InputRadiusSize()
		return container.NewStack(bg, container.NewPadded(content))
	}

	var refreshAll func()
	var inviteHint *widget.Label

	buildFriendItem := func(entry discord.RelationshipEntry, showDiscordBadge bool) fyne.CanvasObject {
		avatarContainer := buildAvatar(entry)
		name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		name.Wrapping = fyne.TextWrapOff
		name.Truncation = fyne.TextTruncateEllipsis
		var nameRow fyne.CanvasObject = name
		if showDiscordBadge {
			nameRow = container.NewBorder(nil, nil, nil, uicommon.NewDiscordBadgeIcon(16), name)
		}
		textItems := []fyne.CanvasObject{nameRow}
		if entry.PlayingModOfUs && entry.ActivityDetails != "" {
			details := uitheme.NewSecondaryLabel(entry.ActivityDetails)
			details.Wrapping = fyne.TextWrapOff
			details.Truncation = fyne.TextTruncateEllipsis
			textItems = append(textItems, details)
		}

		var actionButtons []fyne.CanvasObject
		if entry.InSameSession {
			inSameSessionButton := widget.NewButtonWithIcon(
				lang.LocalizeKey("launcher.discord_friends.in_same_session", "In Same Room"),
				theme.ConfirmIcon(),
				nil,
			)
			inSameSessionButton.Disable()
			actionButtons = append(actionButtons, inSameSessionButton)
		} else {
			if entry.CanJoin {
				joinButton := widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.join", "Join"), theme.LoginIcon(), nil)
				joinButton.Importance = widget.HighImportance
				friendID := entry.UserID
				friendName := entry.DisplayName
				friendPartyID := entry.PartyID
				joinButton.OnTapped = func() {
					msgLabel := widget.NewLabel(lang.LocalizeKey(
						"launcher.discord_friends.join_request_confirm_message",
						"Send a request to join {{.Name}}'s room?",
						map[string]any{"Name": friendName},
					))
					msgLabel.Wrapping = fyne.TextWrapWord
					joinVCCheck := widget.NewCheck(
						lang.LocalizeKey("voice.join_prompt.checkbox", "Join proximity voice chat if enabled in this room"),
						nil,
					)
					content := container.NewVBox(msgLabel, joinVCCheck)
					d := dialog.NewCustomConfirm(
						lang.LocalizeKey("launcher.discord_friends.join_request_confirm_title", "Send Join Request"),
						lang.LocalizeKey("launcher.discord_friends.join_request_send", "Send Request"),
						lang.LocalizeKey("common.cancel", "Cancel"),
						content,
						func(send bool) {
							if !send {
								return
							}
							ds.SendActivityJoinRequestWithVoiceAndParty(friendID, friendPartyID, joinVCCheck.Checked, func(err error) {
								fyne.Do(func() {
									if err != nil {
										l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.join_request_failed_title", "Failed to Send Join Request")))
										if !dialogClosed {
											refreshAll()
										}
									} else {
										l.state.ShowInfoDialog(
											lang.LocalizeKey("launcher.discord_friends.join_request_sent_title", "Join Request Sent"),
											lang.LocalizeKey("launcher.discord_friends.join_request_sent_message", "Sent join request to {{.Name}}.", map[string]any{"Name": friendName}),
										)
									}
								})
							})
						},
						l.state.Window,
					)
					d.Show()
				}
				actionButtons = append(actionButtons, joinButton)
			}

			inviteButton := widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.invite", "Invite"), theme.MailSendIcon(), nil)
			inviteButton.Importance = widget.LowImportance
			if l.canSendDiscordInvite() {
				inviteButton.Enable()
			} else {
				inviteButton.Disable()
			}
			friendID := entry.UserID
			friendName := entry.DisplayName
			inviteButton.OnTapped = func() {
				if !l.canSendDiscordInvite() {
					l.state.ShowInfoDialog(
						lang.LocalizeKey("launcher.discord_friends.invite_unavailable_title", "Invite Unavailable"),
						lang.LocalizeKey("launcher.discord_friends.invite_unavailable_message", "Invites are available only while sharing a room."),
					)
					if !dialogClosed {
						refreshAll()
					}
					return
				}
				if l.isFriendInSameSession(friendID) {
					if !dialogClosed {
						refreshAll()
					}
					return
				}
				ds.SendInviteWithCallback(friendID, l.state.Core.GetSharedRoom().URL, func(err error) {
					fyne.Do(func() {
						if err != nil {
							l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.invite_failed", "Failed to send invite.")))
						} else {
							uicommon.Notify(
								lang.LocalizeKey("launcher.discord_friends.invite_sent_title", "Invite Sent"),
								lang.LocalizeKey("launcher.discord_friends.invite_sent_message", "Sent room invite to {{.Name}}.", map[string]any{"Name": friendName}),
							)
						}
					})
				})
			}
			actionButtons = append(actionButtons, inviteButton)
		}

		var moreBtn *widget.Button
		moreBtn = widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), func() {
			friendID := entry.UserID
			friendName := entry.DisplayName
			removeItem := fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.remove", "Remove Friend"), func() {
				dialog.ShowConfirm(
					lang.LocalizeKey("launcher.discord_friends.remove_confirm_title", "Remove Friend"),
					lang.LocalizeKey("launcher.discord_friends.remove_confirm_message", "Remove {{.Name}} from your friends list?", map[string]any{"Name": friendName}),
					func(confirm bool) {
						if !confirm {
							return
						}
						ds.RemoveFriend(friendID, func(err error) {
							fyne.Do(func() {
								if err != nil {
									l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.remove_failed", "Failed to remove friend.")))
									return
								}
								refreshAll()
							})
						})
					},
					l.state.Window,
				)
			})
			blockItem := fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.block", "Block"), func() {
				dialog.ShowConfirm(
					lang.LocalizeKey("launcher.discord_friends.block_confirm_title", "Block User"),
					lang.LocalizeKey("launcher.discord_friends.block_confirm_message", "Block {{.Name}}? This removes any friendship and mutes each other in voice chat.", map[string]any{"Name": friendName}),
					func(confirm bool) {
						if !confirm {
							return
						}
						ds.BlockUser(friendID, func(err error) {
							fyne.Do(func() {
								if err != nil {
									l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.block_failed", "Failed to block user.")))
									return
								}
								refreshAll()
							})
						})
					},
					l.state.Window,
				)
			})
			menu := fyne.NewMenu("", removeItem, blockItem)
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(moreBtn)
			pos.Y += moreBtn.Size().Height
			widget.ShowPopUpMenuAtPosition(menu, l.state.Window.Canvas(), pos)
		})
		moreBtn.Importance = widget.LowImportance
		actionButtons = append(actionButtons, moreBtn)

		rightContainer := container.NewHBox(actionButtons...)
		itemContent := container.NewBorder(nil, nil, avatarContainer, rightContainer, container.NewPadded(container.NewVBox(textItems...)))
		return wrapCard(itemContent)
	}

	buildRequestItem := func(entry discord.RelationshipEntry, incoming bool) fyne.CanvasObject {
		avatarContainer := buildAvatar(entry)
		name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		name.Wrapping = fyne.TextWrapOff
		name.Truncation = fyne.TextTruncateEllipsis

		var actions []fyne.CanvasObject
		uid := entry.UserID
		if incoming {
			acceptBtn := widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.action.accept", "Accept"), theme.ConfirmIcon(), func() {
				ds.AcceptFriendRequest(uid, func(err error) {
					fyne.Do(func() {
						if err != nil {
							l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
							return
						}
						refreshAll()
					})
				})
			})
			acceptBtn.Importance = widget.HighImportance
			rejectBtn := widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.action.reject", "Reject"), theme.CancelIcon(), func() {
				ds.RejectFriendRequest(uid, func(err error) {
					fyne.Do(func() {
						if err != nil {
							l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
							return
						}
						refreshAll()
					})
				})
			})
			actions = append(actions, acceptBtn, rejectBtn)
		} else {
			cancelBtn := widget.NewButton(lang.LocalizeKey("common.cancel", "Cancel"), func() {
				ds.CancelFriendRequest(uid, func(err error) {
					fyne.Do(func() {
						if err != nil {
							l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
							return
						}
						refreshAll()
					})
				})
			})
			actions = append(actions, cancelBtn)
		}
		return wrapCard(container.NewBorder(nil, nil, avatarContainer, container.NewHBox(actions...), container.NewPadded(name)))
	}

	buildBlockedItem := func(entry discord.RelationshipEntry) fyne.CanvasObject {
		avatarContainer := buildAvatar(entry)
		name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		name.Wrapping = fyne.TextWrapOff
		name.Truncation = fyne.TextTruncateEllipsis
		uid := entry.UserID
		friendName := entry.DisplayName
		unblockBtn := widget.NewButton(lang.LocalizeKey("launcher.discord_friends.action.unblock", "Unblock"), func() {
			dialog.ShowConfirm(
				lang.LocalizeKey("launcher.discord_friends.unblock_confirm_title", "Unblock User"),
				lang.LocalizeKey("launcher.discord_friends.unblock_confirm_message", "Unblock {{.Name}}?", map[string]any{"Name": friendName}),
				func(confirm bool) {
					if !confirm {
						return
					}
					ds.UnblockUser(uid, func(err error) {
						fyne.Do(func() {
							if err != nil {
								l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.unblock_failed", "Failed to unblock user.")))
								return
							}
							refreshAll()
						})
					})
				},
				l.state.Window,
			)
		})
		return wrapCard(container.NewBorder(nil, nil, avatarContainer, unblockBtn, container.NewPadded(name)))
	}

	sortEntries := func(entries []discord.RelationshipEntry) {
		sort.Slice(entries, func(i, j int) bool {
			pI := discordStatusPriority(entries[i].Status, entries[i].PlayingModOfUs, entries[i].CanJoin, entries[i].InSameSession)
			pJ := discordStatusPriority(entries[j].Status, entries[j].PlayingModOfUs, entries[j].CanJoin, entries[j].InSameSession)
			if pI != pJ {
				return pI < pJ
			}
			return strings.ToLower(entries[i].DisplayName) < strings.ToLower(entries[j].DisplayName)
		})
	}

	refreshAll = func() {
		if dialogClosed {
			return
		}
		refreshSeq++
		mySeq := refreshSeq
		query := strings.ToLower(strings.TrimSpace(searchBar.Text))
		loading.Show()
		go func() {
			myLobby := l.state.Core.GetLobbyInfo()
			var myLobbyHash string
			if myLobby != nil && myLobby.IsConnected && myLobby.LobbyCode != "" {
				myLobbyHash = discord.ComputeLobbyHashHex(myLobby.MatchMakerIp, myLobby.MatchMakerPort, myLobby.ServerIP, myLobby.ServerPort, myLobby.LobbyCode)
			}
			myShareURL := strings.TrimSpace(l.state.Core.GetSharedRoom().URL)
			proxUsers := l.inSameRoomProximityUserIDs()
			snap, err := ds.GetRelationshipsSnapshot(myLobbyHash, myShareURL)
			fyne.Do(func() {
				if dialogClosed || mySeq != refreshSeq {
					return
				}
				loading.Hide()
				if err != nil {
					if !errors.Is(err, discord.ErrNotLoggedIn) {
						l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.load_failed", "Failed to load Discord friends.")))
					}
					return
				}
				if inviteHint != nil {
					if l.canSendDiscordInvite() {
						inviteHint.Hide()
					} else {
						inviteHint.Show()
					}
				}

				// Tab 1: Friends (sectioned per Unified Friends List guidelines)
				var playing, onlineElsewhere, offline []discord.RelationshipEntry
				for _, f := range snap.Friends {
					if proxUsers[f.UserID] {
						f.InSameSession = true
						f.CanJoin = false
					}
					if query != "" && !strings.Contains(strings.ToLower(f.DisplayName), query) && !strings.Contains(strings.ToLower(f.Username), query) {
						continue
					}
					switch {
					case f.PlayingModOfUs:
						playing = append(playing, f)
					case f.Status != discordsdk.StatusTypeOffline && f.Status != discordsdk.StatusTypeInvisible:
						onlineElsewhere = append(onlineElsewhere, f)
					default:
						offline = append(offline, f)
					}
				}
				sortEntries(playing)
				sortEntries(onlineElsewhere)
				sortEntries(offline)

				friendsBox.Objects = nil
				if len(playing) > 0 {
					friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_playing", "Online — Mod of Us"), len(playing)))
					for _, e := range playing {
						friendsBox.Add(buildFriendItem(e, false))
					}
				}
				if len(onlineElsewhere) > 0 {
					friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_elsewhere", "Online — Elsewhere"), len(onlineElsewhere)))
					for _, e := range onlineElsewhere {
						friendsBox.Add(buildFriendItem(e, e.IsDiscordFriend))
					}
				}
				if len(offline) > 0 {
					friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_offline", "Offline"), len(offline)))
					for _, e := range offline {
						friendsBox.Add(buildFriendItem(e, false))
					}
				}
				if len(friendsBox.Objects) == 0 {
					friendsEmpty.Show()
				} else {
					friendsEmpty.Hide()
				}
				friendsBox.Refresh()
				friendsScroll.Refresh()

				// Tab 2: Friend Requests
				requestsBox.Objects = nil
				if len(snap.Incoming) > 0 {
					requestsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_incoming", "Incoming Requests"), len(snap.Incoming)))
					for _, e := range snap.Incoming {
						requestsBox.Add(buildRequestItem(e, true))
					}
				}
				if len(snap.Outgoing) > 0 {
					requestsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_outgoing", "Outgoing Requests"), len(snap.Outgoing)))
					for _, e := range snap.Outgoing {
						requestsBox.Add(buildRequestItem(e, false))
					}
				}
				if len(requestsBox.Objects) == 0 {
					requestsEmpty.Show()
				} else {
					requestsEmpty.Hide()
				}
				requestsBox.Refresh()
				requestsScroll.Refresh()

				// Tab 3: Blocked Users
				blockedBox.Objects = nil
				for _, e := range snap.Blocked {
					blockedBox.Add(buildBlockedItem(e))
				}
				if len(blockedBox.Objects) == 0 {
					blockedEmpty.Show()
				} else {
					blockedEmpty.Hide()
				}
				blockedBox.Refresh()
				blockedScroll.Refresh()
			})
		}()
	}

	searchBar.OnChanged = func(_ string) {
		refreshAll()
	}

	canInvite := l.canSendDiscordInvite()
	inviteHint = widget.NewLabelWithStyle(
		lang.LocalizeKey("launcher.discord_friends.invite_unavailable_message", "Invites are available only while sharing a room."),
		fyne.TextAlignLeading,
		fyne.TextStyle{Italic: true},
	)
	inviteHint.Wrapping = fyne.TextWrapWord
	if canInvite {
		inviteHint.Hide()
	}

	addFriendEntry := widget.NewEntry()
	addFriendEntry.SetPlaceHolder(lang.LocalizeKey("launcher.discord_friends.add_placeholder", "Enter Discord username..."))
	addFriendBtn := widget.NewButtonWithIcon(lang.LocalizeKey("launcher.discord_friends.action.add", "Send Request"), theme.ContentAddIcon(), func() {
		username := strings.TrimSpace(addFriendEntry.Text)
		if username == "" {
			return
		}
		ds.SendFriendRequest(username, func(code int32, err error) {
			fyne.Do(func() {
				if err != nil {
					var msg string
					switch code {
					case 80004:
						msg = lang.LocalizeKey("launcher.discord_friends.error.user_not_found", "No Discord user found with that username.")
					case 80003:
						msg = lang.LocalizeKey("launcher.discord_friends.error.self_request", "You cannot send a friend request to yourself.")
					case 80007:
						msg = lang.LocalizeKey("launcher.discord_friends.error.already_friends", "You are already friends with this user.")
					case 30002:
						msg = lang.LocalizeKey("launcher.discord_friends.error.limit_reached", "Maximum number of friends reached.")
					case 80002:
						msg = lang.LocalizeKey("launcher.discord_friends.error.cannot_add", "Cannot send a friend request to this account.")
					default:
						// Intentionally generic (covers code 80001 without revealing block status).
						msg = lang.LocalizeKey("launcher.discord_friends.error.request_failed", "Failed to send friend request.")
					}
					l.state.ShowErrorDialog(errors.New(msg))
					return
				}
				addFriendEntry.SetText("")
				l.state.ShowInfoDialog(
					lang.LocalizeKey("launcher.discord_friends.request_sent_title", "Friend Request Sent"),
					lang.LocalizeKey("launcher.discord_friends.request_sent_message", "Sent a friend request to {{.Name}}.", map[string]any{"Name": username}),
				)
				refreshAll()
			})
		})
	})
	addFriendRow := container.NewBorder(nil, nil, nil, addFriendBtn, addFriendEntry)

	friendsTab := container.NewBorder(
		container.NewVBox(inviteHint, searchBar, loading),
		nil, nil, nil,
		container.NewStack(friendsScroll, container.NewCenter(friendsEmpty)),
	)
	requestsTab := container.NewBorder(
		container.NewPadded(addFriendRow),
		nil, nil, nil,
		container.NewStack(requestsScroll, container.NewCenter(requestsEmpty)),
	)
	blockedTab := container.NewStack(blockedScroll, container.NewCenter(blockedEmpty))

	tabs := container.NewAppTabs(
		container.NewTabItem(lang.LocalizeKey("launcher.discord_friends.tab_friends", "Friends"), friendsTab),
		container.NewTabItem(lang.LocalizeKey("launcher.discord_friends.tab_requests", "Requests"), requestsTab),
		container.NewTabItem(lang.LocalizeKey("launcher.discord_friends.tab_blocked", "Blocked"), blockedTab),
	)

	d = dialog.NewCustom(
		lang.LocalizeKey("launcher.discord_friends.title", "Discord Friends"),
		lang.LocalizeKey("common.close", "Close"),
		tabs,
		l.state.Window,
	)

	callbackID := ds.AddRelationshipChangedCallback(func(_ []discordsdk.UserHandle) {
		fyne.Do(refreshAll)
	})
	logoutCbID := ds.AddLogoutCallback(func() {
		fyne.Do(func() {
			if !dialogClosed {
				dialogClosed = true
				d.Hide()
			}
		})
	})
	d.SetOnClosed(func() {
		dialogClosed = true
		ds.RemoveRelationshipChangedCallback(callbackID)
		ds.RemoveLogoutCallback(logoutCbID)
	})

	refreshAll()
	d.Resize(fyne.NewSize(520, 600))
	d.Show()
}

func (l *Launcher) shareProfile(prof profile.Profile) {
	var d *dialog.CustomDialog
	shareCodeBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.copy_code", "Copy Share Code"),
		theme.ContentCopyIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsCode(prof, true)
		},
	)
	shareArchiveCopyBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.copy_archive", "Copy Archive"),
		theme.ContentCopyIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsArchive(prof, true)
		},
	)
	shareArchiveSaveBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.share.action.save_archive", "Save Archive"),
		theme.DocumentSaveIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.shareProfileAsArchive(prof, false)
		},
	)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.share.options_hint", "Choose share action.")),
		shareCodeBtn,
		shareArchiveCopyBtn,
		shareArchiveSaveBtn,
	)

	d = dialog.NewCustom(
		lang.LocalizeKey("profile.share.options_title", "Share Profile"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(420, 240))
	d.Show()
}

func (l *Launcher) shareProfileAsCode(prof profile.Profile, copyToClipboard bool) {
	uri, err := l.state.Core.ExportProfile(prof)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if copyToClipboard {
		fyne.CurrentApp().Clipboard().SetContent(uri)
		dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.shared_clipboard", "Copied share code to clipboard."), l.state.Window)
		return
	}
	l.saveProfileShareCodeToFile(prof, uri)
}

func (l *Launcher) saveProfileShareCodeToFile(prof profile.Profile, uri string) {
	path, err := l.state.ExplorerSaveFile(
		lang.LocalizeKey("profile.share.code_file_type", "Share Code"),
		"*.txt",
		profileShareFileBaseName(prof)+".txt",
	)
	if err != nil {
		slog.Info("Save share code cancelled or failed", "error", err)
		return
	}
	if err := os.WriteFile(path, []byte(uri), 0600); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_save_share_code", "Failed to save share code: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.saved", "Saved profile output."), l.state.Window)
}

func (l *Launcher) shareProfileAsArchive(prof profile.Profile, copyToClipboard bool) {
	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	archive, err := l.state.Core.ExportProfileArchive(prof, iconPNG)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if copyToClipboard {
		tempFilePath := filepath.Join(os.TempDir(), profileShareFileBaseName(prof)+".aupack")
		if err := os.WriteFile(tempFilePath, archive, 0600); err != nil {
			dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_create_temp_archive", "Failed to create temporary archive file: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
			return
		}
		if err := l.state.ClipboardSetFile(tempFilePath); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.archive_clipboard", "Copied archive to clipboard."), l.state.Window)
		return
	}

	path, err := l.state.ExplorerSaveFile(
		lang.LocalizeKey("profile.share.archive_file_type", "Archive"),
		"*.aupack",
		profileShareFileBaseName(prof)+".aupack",
	)
	if err != nil {
		slog.Info("Save archive cancelled or failed", "error", err)
		return
	}
	if err := os.WriteFile(path, archive, 0600); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_save_archive", "Failed to save profile archive: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	dialog.ShowInformation(lang.LocalizeKey("common.success", "Success"), lang.LocalizeKey("profile.share.saved", "Saved profile output."), l.state.Window)
}

func profileShareFileBaseName(prof profile.Profile) string {
	name := strings.TrimSpace(prof.Name)
	if name == "" {
		return "mod-of-us-profile"
	}
	invalidChars := []string{"\\", "/", ":", "*", "?", "\"", "<", ">", "|"}
	for _, ch := range invalidChars {
		name = strings.ReplaceAll(name, ch, "_")
	}
	return name
}

func (l *Launcher) showImportDialog() {
	var d *dialog.CustomDialog
	importCodeBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.import_clipboard", "Import from Clipboard"),
		theme.ContentPasteIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.showImportCodeDialog()
		},
	)
	importArchiveBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.import_file", "Import from Archive"),
		theme.FolderOpenIcon(),
		func() {
			if d != nil {
				d.Hide()
			}
			l.importProfileFromArchiveFileDialog()
		},
	)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.import_source_hint", "Choose how to import profile data.")),
		importCodeBtn,
		importArchiveBtn,
		widget.NewSeparator(),
		widget.NewLabel(lang.LocalizeKey("profile.import_drop_hint", "Or drop an archive (.aupack) onto this window to import.")),
	)
	d = dialog.NewCustom(
		lang.LocalizeKey("profile.import_source_title", "Import Profile"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(500, 220))
	d.Show()
}

func (l *Launcher) showImportCodeDialog() {
	entry := widget.NewMultiLineEntry()
	entry.PlaceHolder = "mod-of-us://profile/..."
	entry.SetMinRowsVisible(3)

	dialog.ShowCustomConfirm(lang.LocalizeKey("profile.import_title", "Import Profile"), lang.LocalizeKey("common.add", "Import"), lang.LocalizeKey("common.cancel", "Cancel"), entry, func(confirm bool) {
		if !confirm {
			return
		}
		l.state.SharedURI = strings.TrimSpace(entry.Text)
		l.checkSharedURI()
	}, l.state.Window)
}

func (l *Launcher) importProfileFromArchiveFileDialog() {
	path, err := l.state.ExplorerOpenFile(
		lang.LocalizeKey("profile.import_file_dialog_type", "Archive"),
		"*.aupack",
	)
	if err != nil {
		slog.Info("Archive selection cancelled or failed", "error", err)
		return
	}
	l.importProfileFromArchiveFile(path)
}

func (l *Launcher) importProfileFromArchiveFile(path string) {
	shared, iconPNG, err := l.state.Core.HandleSharedProfileArchiveFile(path)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.confirmAndImportProfile(shared, iconPNG)
}

func (l *Launcher) importProfileFromArchiveURI(uri fyne.URI) {
	if uri == nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.import_drop_unsupported", "Dropped item is not supported.")), l.state.Window)
		return
	}

	reader, err := storage.Reader(uri)
	if err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_read_dropped_archive", "Failed to read dropped archive: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	defer reader.Close()

	shared, iconPNG, err := l.state.Core.HandleImportReader(reader, uri.Extension())
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.confirmAndImportProfile(shared, iconPNG)
}

func (l *Launcher) handleDroppedURIs(uris []fyne.URI) {
	for _, uri := range uris {
		if uri != nil && strings.EqualFold(uri.Extension(), ".aupack") {
			l.importProfileFromArchiveURI(uri)
			return
		}
	}
	dialog.ShowError(errors.New(lang.LocalizeKey("profile.import_drop_no_zip", "No archive (.aupack) found in dropped items.")), l.state.Window)
}

func (l *Launcher) checkSharedURI() {
	if l.state.SharedURI == "" {
		return
	}
	sharedURI := strings.TrimSpace(l.state.SharedURI)
	l.state.SharedURI = ""
	if sharedURI == "" {
		return
	}
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})

	if parsed, err := url.Parse(sharedURI); err == nil {
		switch {
		case strings.EqualFold(parsed.Scheme, "http"), strings.EqualFold(parsed.Scheme, "https"):
			l.importProfileFromArchiveURL(parsed.String())
			return
		case strings.EqualFold(parsed.Scheme, "mod-of-us"):
			switch strings.ToLower(parsed.Host) {
			case "join_game":
				l.handleJoinGameURI(sharedURI)
				return
			case "profile":
				prof, err := l.state.Core.HandleSharedProfile(sharedURI)
				if err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.confirmAndImportProfile(prof, nil)
			default:
				slog.Info("Unknown mod-of-us URI host", "host", parsed.Host)
			}
			return
		}
	}

}

func (l *Launcher) joinGameErrorMessage(errorType string) string {
	switch errorType {
	case rest.JoinGameErrorSessionExpired:
		return lang.LocalizeKey("launcher.join_link.error.session_expired", "The join link has expired.")
	case rest.JoinGameErrorSessionNotFound:
		return lang.LocalizeKey("launcher.join_link.error.session_not_found", "The join link was not found.")
	case rest.JoinGameErrorInvalidSession:
		return lang.LocalizeKey("launcher.join_link.error.invalid_session", "The join link is invalid.")
	default:
		return lang.LocalizeKey("launcher.join_link.error.invalid_session", "The join link is invalid.")
	}
}

func (l *Launcher) handleJoinGameURI(sharedURI string) {
	l.handleJoinGameURIWithVoiceDecision(sharedURI, proximity.RoomDecisionUndecided, false)
}

func (l *Launcher) handleJoinGameURIWithVoiceDecision(sharedURI string, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	joinURI, err := l.state.Core.ParseJoinGameURI(sharedURI)
	if err != nil {
		uicommon.Alert(
			lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
			lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
		)
		dialog.ShowError(err, l.state.Window)
		return
	}
	if joinURI.ErrorType != "" {
		errMsg := l.joinGameErrorMessage(joinURI.ErrorType)
		uicommon.Alert(
			lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
			lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
		)
		l.state.ShowErrorDialog(errors.New(errMsg))
		return
	}
	l.handleGameLinkWithVoiceDecision(joinURI, presetDecision, allowDiscordFallback)
}

func (l *Launcher) handleGameLinkWithVoiceDecision(joinURI *core.JoinGameLink, presetDecision proximity.RoomDecision, allowDiscordFallback bool) {
	if joinURI == nil || strings.TrimSpace(joinURI.SessionID) == "" {
		return
	}

	if !l.tryStartJoinSession(joinURI.SessionID) {
		return
	}
	attemptGen := l.currentJoinAttemptGen()

	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	go func() {
		defer l.finishJoinSession(joinURI.SessionID)

		shared, iconPNG, joinInfo, err := l.state.Core.HandleJoinGameDownload(joinURI.SessionID, joinURI.ServerBase)
		fyne.DoAndWait(func() {
			if err != nil {
				uicommon.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
				)
				dialog.ShowError(err, l.state.Window)
				return
			}

			if joinInfo != nil && joinInfo.GameVersion != "" {
				gamePath := l.state.ModInstallDir()
				if gamePath == "" {
					gamePath, _ = l.state.Core.DetectGamePath()
				}
				if gamePath != "" {
					gameVersion, err := aumgr.GetVersion(gamePath)
					if err == nil && gameVersion != "" && joinInfo.GameVersion != gameVersion {
						errMsg := lang.LocalizeKey(
							"launcher.error.game_version_mismatch",
							"The room's Among Us version ({{.RoomVersion}}) does not match your installed game version ({{.GameVersion}}).",
							map[string]any{
								"RoomVersion": joinInfo.GameVersion,
								"GameVersion": gameVersion,
							},
						)
						uicommon.Alert(
							lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
							lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
						)
						l.state.ShowErrorDialog(errors.New(errMsg))
						return
					}
				}
			}

			var roomLauncherVer string
			if joinInfo != nil {
				roomLauncherVer = joinInfo.LauncherVersion
			}
			if roomLauncherVer == "" && shared != nil {
				roomLauncherVer = shared.LauncherVersion
			}
			if matched, normRoom, normLocal := versioning.CheckLauncherVersionMatch(roomLauncherVer, l.state.Version); !matched {
				var errMsg string
				if normRoom != "" {
					errMsg = lang.LocalizeKey(
						"launcher.error.launcher_version_mismatch",
						"The room's launcher version ({{.RoomVersion}}) does not match your launcher version ({{.LauncherVersion}}). Please update your launcher to the same version.",
						map[string]any{
							"RoomVersion":     normRoom,
							"LauncherVersion": normLocal,
						},
					)
				} else {
					errMsg = lang.LocalizeKey(
						"launcher.error.launcher_version_legacy_host",
						"Cannot join because the host is using an older launcher version (your version: {{.LauncherVersion}}). Please ask the host to update their launcher.",
						map[string]any{
							"LauncherVersion": normLocal,
						},
					)
				}
				uicommon.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": errMsg}),
				)
				l.state.ShowErrorDialog(errors.New(errMsg))
				return
			}

			proceedJoin := func(decision proximity.RoomDecision) {
				if decision != proximity.RoomDecisionUndecided && joinInfo != nil && l.state.Core != nil && l.state.Core.Proximity != nil {
					rk := proximity.ComputeRoomVoiceKey(
						joinInfo.MatchMakerIp,
						int(joinInfo.MatchMakerPort),
						joinInfo.ServerIP,
						int(joinInfo.ServerPort),
						joinInfo.LobbyCode,
					)
					l.state.Core.Proximity.SetPresetGuestVoiceDecision(rk, decision)
				}

				runningProfileID, runningPID := l.state.Core.CurrentRunningProfileAndPID()
				if runningProfile, ok := l.state.Core.ProfileManager.Get(runningProfileID); ok && runningPID > 0 && runningProfile.MatchesShared(*shared) && l.state.Core.IsDirectJoinEnabledForRunningProfile() {
					if !l.trySendDirectJoin(runningPID, *joinInfo) {
						return
					}
					if errCh := l.state.Core.SendLobbyJoinByPID(runningPID, *joinInfo); errCh != nil {
						go func() {
							if err := <-errCh; err != nil {
								uicommon.Alert(
									lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
									lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
								)
								fyne.Do(func() {
									dialog.ShowError(errors.New(lang.LocalizeKey("launcher.error.failed_to_send_join_request", "Could not send the join request to Among Us: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
								})
							}
						}()
					}
					uicommon.Notify(
						lang.LocalizeKey("notification.game_launch_success.title", "Game Launched"),
						lang.LocalizeKey("launcher.join_link.join_sent", "Joining the room in Among Us..."),
					)
					l.state.ShowInfoDialog(
						lang.LocalizeKey("common.success", "Success"),
						lang.LocalizeKey("launcher.join_link.join_sent", "Joining the room in Among Us..."),
					)
					return
				}
				if err := l.importProfileWithJoinInfo(shared, iconPNG, joinInfo); err != nil {
					uicommon.Alert(
						lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
						lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": err.Error()}),
					)
					dialog.ShowError(err, l.state.Window)
					return
				}
			}

			if joinInfo != nil {
				lobbyHash := discord.ComputeLobbyHashHex(joinInfo.MatchMakerIp, int(joinInfo.MatchMakerPort), joinInfo.ServerIP, int(joinInfo.ServerPort), joinInfo.LobbyCode)
				if presetDecision != proximity.RoomDecisionUndecided {
					_ = l.consumePendingAcceptVoiceDecision(lobbyHash)
				} else if allowDiscordFallback {
					presetDecision = l.consumePendingAcceptVoiceDecision(lobbyHash)
					if presetDecision == proximity.RoomDecisionUndecided && l.state != nil && l.state.Core != nil && l.state.Core.DiscordService != nil {
						if found, joinVC := l.state.Core.DiscordService.ConsumeSentJoinRequestWithVoiceByLobbyHash(lobbyHash); found {
							if joinVC {
								presetDecision = proximity.RoomDecisionAccepted
							} else {
								presetDecision = proximity.RoomDecisionDeclined
							}
						}
					}
				}
			}

			if presetDecision != proximity.RoomDecisionUndecided {
				proceedJoin(presetDecision)
				return
			}
			sameVoiceServer := l.state != nil && l.state.Rest != nil && sameAPIServerBase(joinURI.ServerBase, l.state.Rest.ServerBaseURL())
			if joinInfo != nil && joinInfo.VoiceEnabled && sameVoiceServer {
				loggedIn := l.state.Core != nil && l.state.Core.DiscordService != nil && l.state.Core.DiscordService.IsLoggedIn()
				msgText := lang.LocalizeKey("voice.join_prompt.message", "Proximity voice chat is enabled in this room. Join voice chat when entering?")
				if !loggedIn {
					msgText = lang.LocalizeKey("voice.join_prompt.message_login_required", "Proximity voice chat is enabled in this room. Sign in with Discord to join voice chat.")
				}
				msgLabel := widget.NewLabel(msgText)
				msgLabel.Wrapping = fyne.TextWrapWord

				var modal *dialog.CustomDialog
				cancelBtn := widget.NewButton(lang.LocalizeKey("common.cancel", "Cancel"), func() {
					if modal != nil {
						modal.Hide()
					}
				})
				withoutVCBtn := widget.NewButton(lang.LocalizeKey("voice.join_prompt.without_vc", "Join Without VC"), func() {
					if modal != nil {
						modal.Hide()
					}
					if l.currentJoinAttemptGen() != attemptGen {
						return
					}
					proceedJoin(proximity.RoomDecisionDeclined)
				})
				var primaryBtn fyne.CanvasObject
				if loggedIn {
					btn := widget.NewButton(lang.LocalizeKey("voice.join_prompt.with_vc", "Join with VC"), func() {
						if modal != nil {
							modal.Hide()
						}
						if l.currentJoinAttemptGen() != attemptGen {
							return
						}
						proceedJoin(proximity.RoomDecisionAccepted)
					})
					btn.Importance = widget.HighImportance
					primaryBtn = btn
				} else {
					primaryBtn = uicommon.NewDiscordBlurpleButton(lang.LocalizeKey("voice.join_prompt.login_and_join", "Sign in & Join VC"), func() {
						if modal != nil {
							modal.Hide()
						}
						if l.currentJoinAttemptGen() != attemptGen {
							return
						}
						uicommon.StartDiscordAccountLinking(l.state, func() {
							fyne.Do(func() {
								if l.currentJoinAttemptGen() != attemptGen {
									return
								}
								proceedJoin(proximity.RoomDecisionAccepted)
							})
						})
					})
				}

				modal = dialog.NewCustomWithoutButtons(
					lang.LocalizeKey("voice.join_prompt.title", "Proximity Voice Chat"),
					container.NewPadded(msgLabel),
					l.state.Window,
				)
				modal.SetButtons([]fyne.CanvasObject{cancelBtn, withoutVCBtn, primaryBtn})
				modal.Resize(fyne.NewSize(460, 200))
				modal.Show()
				return
			}

			proceedJoin(proximity.RoomDecisionUndecided)
		})
	}()
}

func (l *Launcher) checkSharedArchive() {
	if l.state.SharedArchive == "" {
		return
	}
	path := l.state.SharedArchive
	l.state.SharedArchive = ""
	fyne.Do(func() {
		if l.state.ShowWindow != nil {
			l.state.ShowWindow()
		} else if l.state.Window != nil {
			l.state.Window.Show()
			l.state.Window.RequestFocus()
		}
	})
	l.importProfileFromArchiveFile(path)
}

func (l *Launcher) importProfileFromArchiveURL(archiveURL string) {
	if archiveURL == "" {
		return
	}

	bar := widget.NewProgressBar()
	bar.SetValue(0)
	loadingProgress := progress.NewFyneProgress(bar)

	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.import_url_loading", "Downloading archive...")),
		bar,
	)
	loadingDialog := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("profile.import_title", "Import Profile"),
		content,
		l.state.Window,
	)
	loadingDialog.Resize(fyne.NewSize(420, 130))
	loadingDialog.Show()

	go func() {
		path, err := l.state.Core.DownloadArchiveURLToTempFile(archiveURL, loadingProgress)
		fyne.Do(func() {
			if loadingDialog != nil {
				loadingDialog.Hide()
			}
			if err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			defer os.Remove(path)
			l.importProfileFromArchiveFile(path)
		})
	}()
}

func (l *Launcher) confirmAndImportProfile(prof *profile.SharedProfile, iconPNG []byte) {
	dialog.ShowConfirm(lang.LocalizeKey("profile.import_title", "Import Profile"), lang.LocalizeKey("profile.import_message", "Do you want to import the shared profile '{{.Name}}'?", map[string]any{"Name": prof.Name}), func(confirm bool) {
		if !confirm {
			return
		}

		if existing, found := l.state.ProfileManager.Get(prof.ID); found {
			if existing.UpdatedAt.After(prof.UpdatedAt) {
				dialog.ShowConfirm(lang.LocalizeKey("profile.overwrite_title", "Overwrite Profile"), lang.LocalizeKey("profile.overwrite_message", "The existing profile is newer than the imported one. Do you want to overwrite it?"), func(confirm bool) {
					if !confirm {
						return
					}
					l.importProfile(prof, iconPNG)
				}, l.state.Window)
				return
			}
		}

		l.importProfile(prof, iconPNG)
	}, l.state.Window)
}

func (l *Launcher) importProfile(shared *profile.SharedProfile, iconPNG []byte) {
	prof, err := l.state.Core.ImportSharedProfile(shared, iconPNG)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if prof != nil {
		l.invalidateProfileIconCache(prof.ID)
	}
	l.refreshProfiles()
}

func (l *Launcher) importProfileWithJoinInfo(shared *profile.SharedProfile, iconPNG []byte, joinInfo *core.LaunchJoinInfo) error {
	prof, err := l.state.Core.ImportSharedProfile(shared, iconPNG)
	if err != nil {
		return err
	}

	if prof != nil {
		l.invalidateProfileIconCache(prof.ID)
	}

	l.refreshProfiles()
	for i, p := range l.profiles {
		if p.ID == prof.ID {
			l.profileList.Select(i)
			break
		}
	}
	if joinInfo != nil {
		l.state.SetPendingJoinInfo(joinInfo)
		l.runLaunch()
	}
	return nil
}

func (l *Launcher) setupProfileList() {
	l.profileList = widget.NewList(
		func() int {
			return len(l.profiles)
		},
		func() fyne.CanvasObject {
			img := l.newProfileIconCanvas(profile.Profile{}, launcherListThumbMinSize, 8)
			imgBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			imgBg.CornerRadius = 3
			runningBadge := l.newRunningProfileBadge()
			runningBadge.Hide()
			imgArea := container.NewStack(imgBg, img, runningBadge)

			title := widget.NewLabel("Profile Name")
			title.TextStyle = fyne.TextStyle{Bold: true}
			title.SizeName = theme.SizeNameSubHeadingText
			title.Wrapping = fyne.TextWrapOff
			title.Truncation = fyne.TextTruncateEllipsis
			meta := widget.NewLabel("Last launched")
			meta.SizeName = theme.SizeNameCaptionText
			meta.TextStyle = fyne.TextStyle{Monospace: true}
			meta.Wrapping = fyne.TextWrapOff
			stats := widget.NewLabel("Mods and play time")
			stats.SizeName = theme.SizeNameCaptionText
			stats.Wrapping = fyne.TextWrapOff
			textArea := container.NewVBox(title, meta, stats)
			menuBtn := widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), nil)
			menuBtn.Importance = widget.LowImportance

			content := container.New(&launcherListItemLayout{
				minThumbSize: launcherListThumbMinSize,
				spacing:      theme.Padding(),
			},
				imgArea,
				menuBtn,
				container.NewPadded(textArea),
			)
			tappable := uicommon.NewTappableContainerWithSecondary(content, nil, nil)

			bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
			bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
			bg.StrokeWidth = 1
			bg.CornerRadius = theme.InputRadiusSize()

			return container.NewStack(bg, container.NewPadded(tappable))
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id >= len(l.profiles) {
				return
			}
			prof := l.profiles[id]
			root := item.(*fyne.Container)
			bg := root.Objects[0].(*canvas.Rectangle)
			tappable := root.Objects[1].(*fyne.Container).Objects[0].(*uicommon.TappableContainer)
			content := tappable.Content.(*fyne.Container)

			imgArea := content.Objects[0].(*fyne.Container)
			img := imgArea.Objects[1].(*canvas.Image)
			runningBadge := imgArea.Objects[2]
			l.refreshProfileIconCanvas(img, prof, int(launcherListThumbMinSize))
			if l.state.Core.IsProfileRunning(prof.ID) {
				runningBadge.Show()
			} else {
				runningBadge.Hide()
			}

			textArea := content.Objects[2].(*fyne.Container).Objects[0].(*fyne.Container)
			title := textArea.Objects[0].(*widget.Label)
			meta := textArea.Objects[1].(*widget.Label)
			stats := textArea.Objects[2].(*widget.Label)
			menuBtn := content.Objects[1].(*widget.Button)
			title.SetText(prof.Name)
			meta.SetText(l.profileMetaText(prof))
			stats.SetText(lang.LocalizeKey("launcher.profile.stats", "Mods: {{.Mods}}  Play: {{.Duration}}", map[string]any{"Mods": len(prof.ModVersions), "Duration": formatPlayDuration(time.Duration(prof.PlayDurationNS))}))

			tappable.OnTapped = func() {
				l.profileList.Select(id)
			}
			tappable.OnSecondaryTapped = func(ev *fyne.PointEvent) {
				l.showProfileMenuAt(ev.AbsolutePosition, prof)
			}

			menuBtn.OnTapped = func() {
				l.showProfileMenuAt(fyne.CurrentApp().Driver().AbsolutePositionForObject(menuBtn).Add(fyne.NewPos(0, fyne.CanvasObject(menuBtn).Size().Height)), prof)
			}

			l.applyProfileBorderStyle(bg, prof.ID)
			bg.Refresh()
		},
	)

	l.profileList.OnSelected = func(id widget.ListItemID) {
		if id >= len(l.profiles) {
			return
		}
		l.selectedProfileID = l.profiles[id].ID
		_ = l.state.ActiveProfile.Set(l.selectedProfileID.String())
		l.checkLaunchState()
		l.refreshProfileGrid()
		l.profileList.Refresh()
	}
	l.profileList.OnUnselected = func(id widget.ListItemID) {
		l.selectedProfileID = uuid.Nil()
		l.checkLaunchState()
		l.refreshProfileGrid()
		l.profileList.Refresh()
	}
}

type launcherListItemLayout struct {
	minThumbSize float32
	spacing      float32
}

func (l *launcherListItemLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 3 {
		return
	}
	thumb := objects[0]
	menu := objects[1]
	body := objects[2]

	menuSize := menu.MinSize()
	menu.Resize(menuSize)
	menuX := size.Width - menuSize.Width
	if menuX < 0 {
		menuX = 0
	}
	menuY := (size.Height - menuSize.Height) / 2
	if menuY < 0 {
		menuY = 0
	}
	menu.Move(fyne.NewPos(menuX, menuY))

	thumbSide := max(size.Height, l.minThumbSize)
	maxThumbSide := size.Width - menuSize.Width - l.spacing*2
	if maxThumbSide < 0 {
		maxThumbSide = 0
	}
	if thumbSide > maxThumbSide {
		thumbSide = maxThumbSide
	}
	thumb.Resize(fyne.NewSize(thumbSide, thumbSide))
	// thumb.Move(fyne.NewPos(0, (size.Height-thumbSide)/2))

	bodyX := thumbSide + l.spacing
	bodyRight := menuX - l.spacing
	bodyWidth := bodyRight - bodyX
	if bodyWidth < 0 {
		bodyWidth = 0
	}
	body.Resize(fyne.NewSize(bodyWidth, size.Height))
	body.Move(fyne.NewPos(bodyX, 0))
}

func (l *launcherListItemLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) < 3 {
		return fyne.NewSize(0, 0)
	}
	thumbMinSize := objects[0].MinSize()
	menuMinSize := objects[1].MinSize()
	bodyMinSize := objects[2].MinSize()

	thumbSide := max(l.minThumbSize, max(thumbMinSize.Width, thumbMinSize.Height))
	height := max(thumbSide, max(menuMinSize.Height, bodyMinSize.Height))
	width := thumbSide + l.spacing + bodyMinSize.Width + l.spacing + menuMinSize.Width
	return fyne.NewSize(width, height)
}

type discordFriendAvatarLayout struct {
	statusSize float32
	inset      float32
}

func (l *discordFriendAvatarLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 3 {
		return
	}
	bg := objects[0]
	avatar := objects[1]
	status := objects[2]

	bg.Resize(size)
	bg.Move(fyne.NewPos(0, 0))
	avatar.Resize(size)
	avatar.Move(fyne.NewPos(0, 0))

	statusSize := l.statusSize
	if statusSize <= 0 {
		statusSize = min(size.Width, size.Height)
	}
	if statusSize > size.Width {
		statusSize = size.Width
	}
	if statusSize > size.Height {
		statusSize = size.Height
	}
	status.Resize(fyne.NewSquareSize(statusSize))
	status.Move(fyne.NewPos(
		size.Width-statusSize-l.inset,
		size.Height-statusSize-l.inset,
	))
}

func (l *discordFriendAvatarLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) == 0 {
		return fyne.NewSize(0, 0)
	}
	return objects[0].MinSize()
}

func (l *Launcher) setupProfileGrid() {
	l.profileGrid = container.New(&launcherProfileGridLayout{
		cardSize: fyne.NewSize(launcherGridCardWidth, launcherGridCardHeight),
		spacing:  theme.Padding(),
	})
	l.profileGridScroll = container.NewVScroll(l.profileGrid)
}

type launcherProfileGridLayout struct {
	cardSize fyne.Size
	spacing  float32
}

func (l *launcherProfileGridLayout) columnCount(width float32) int {
	if l.cardSize.Width <= 0 {
		return 1
	}
	cols := int((width + l.spacing) / (l.cardSize.Width + l.spacing))
	if cols < 1 {
		return 1
	}
	return cols
}

func (l *launcherProfileGridLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) == 0 {
		return
	}
	cols := l.columnCount(size.Width)

	gridWidth := float32(cols)*l.cardSize.Width + float32(cols-1)*l.spacing
	offsetX := (size.Width - gridWidth) / 2
	if offsetX < 0 {
		offsetX = 0
	}

	for i, obj := range objects {
		row := i / cols
		col := i % cols
		x := offsetX + float32(col)*(l.cardSize.Width+l.spacing)
		y := float32(row) * (l.cardSize.Height + l.spacing)
		obj.Move(fyne.NewPos(x, y))
		obj.Resize(l.cardSize)
	}
}

func (l *launcherProfileGridLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if l.cardSize.Width <= 0 || l.cardSize.Height <= 0 {
		return fyne.NewSize(0, 0)
	}
	if len(objects) == 0 {
		return fyne.NewSize(l.cardSize.Width, 0)
	}
	rows := len(objects)
	height := float32(rows)*l.cardSize.Height + float32(max(rows-1, 0))*l.spacing
	return fyne.NewSize(l.cardSize.Width, height)
}

func (l *Launcher) setupToolbar() {
	l.toggleViewButton = widget.NewButtonWithIcon("", theme.GridIcon(), func() {
		l.isGridView = !l.isGridView
		if l.isGridView {
			fyne.CurrentApp().Preferences().SetString(prefLauncherViewMode, viewModeGrid)
		} else {
			fyne.CurrentApp().Preferences().SetString(prefLauncherViewMode, viewModeList)
		}
		l.updateViewToggleButton()
		l.switchProfileView()
	})
	l.toggleViewButton.Importance = widget.LowImportance
	l.sortSelect = widget.NewSelect([]string{
		lang.LocalizeKey("launcher.sort.name", "Name"),
		lang.LocalizeKey("launcher.sort.playtime", "Play Time"),
		lang.LocalizeKey("launcher.sort.recent", "Recently Launched"),
	}, func(selected string) {
		switch selected {
		case lang.LocalizeKey("launcher.sort.playtime", "Play Time"):
			l.sortMode = sortModePlaytime
		case lang.LocalizeKey("launcher.sort.recent", "Recently Launched"):
			l.sortMode = sortModeRecent
		default:
			l.sortMode = sortModeName
		}
		fyne.CurrentApp().Preferences().SetString(prefLauncherSortMode, l.sortMode)
		l.refreshProfiles()
	})
	l.sortOrderButton = widget.NewButtonWithIcon("", theme.MoveDownIcon(), func() {
		l.sortDescending = !l.sortDescending
		fyne.CurrentApp().Preferences().SetBool(prefLauncherSortDescending, l.sortDescending)
		l.updateSortOrderButton()
		l.refreshProfiles()
	})
	l.sortOrderButton.Importance = widget.LowImportance
	l.sortSelect.SetSelected(l.sortModeLabel(l.sortMode))
	l.updateSortOrderButton()
	l.updateViewToggleButton()
}

func (l *Launcher) updateViewToggleButton() {
	if l.isGridView {
		l.toggleViewButton.SetIcon(theme.ListIcon())
		// l.toggleViewButton.SetText(lang.LocalizeKey("launcher.view.list", "List"))
		return
	}
	l.toggleViewButton.SetIcon(theme.GridIcon())
	// l.toggleViewButton.SetText(lang.LocalizeKey("launcher.view.grid", "Grid"))
}

func (l *Launcher) switchProfileView() {
	if l.profileViews == nil {
		return
	}
	if l.isGridView {
		l.refreshProfileGrid()
		l.profileGridScroll.Show()
		l.profileList.Hide()
		return
	}
	l.profileList.Show()
	l.profileGridScroll.Hide()
}

func (l *Launcher) refreshProfileGrid() {
	if l.profileGrid == nil || !l.isGridView {
		return
	}
	var items []fyne.CanvasObject
	for i, prof := range l.profiles {
		index := i
		p := prof

		iconSize := launcherGridIconAreaSize - launcherGridIconInset*2
		img := l.newProfileIconCanvas(p, iconSize, 3)

		text := widget.NewLabelWithStyle(prof.Name, fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
		text.Wrapping = fyne.TextWrapOff
		text.Truncation = fyne.TextTruncateEllipsis
		desc := uitheme.NewSecondaryText(l.profileMetaText(p), fyne.TextAlignLeading, 0.76)

		menuBtn := widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), nil)
		menuBtn.Importance = widget.LowImportance
		menuBtn.Resize(fyne.NewSquareSize(launcherGridMenuSize))
		menuBtn.Move(fyne.NewPos(
			launcherGridIconAreaSize-launcherGridMenuSize-launcherGridMenuInset,
			launcherGridMenuInset,
		))
		menuBtn.OnTapped = func() {
			l.showProfileMenuAt(fyne.CurrentApp().Driver().AbsolutePositionForObject(menuBtn).Add(fyne.NewPos(0, fyne.CanvasObject(menuBtn).Size().Height)), p)
		}

		runningBadge := l.newRunningProfileBadge()
		if !l.state.Core.IsProfileRunning(p.ID) {
			runningBadge.Hide()
		}

		iconAreaBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
		iconAreaBg.CornerRadius = 6
		iconAreaBg.Resize(fyne.NewSquareSize(launcherGridIconAreaSize))
		iconAreaBg.SetMinSize(fyne.NewSquareSize(launcherGridIconAreaSize))
		img.Move(fyne.NewPos(launcherGridIconInset, launcherGridIconInset))
		img.Resize(fyne.NewSquareSize(iconSize))
		iconAreaSizer := canvas.NewRectangle(color.Transparent)
		iconAreaSizer.SetMinSize(fyne.NewSquareSize(launcherGridIconAreaSize))
		iconArea := container.NewStack(
			iconAreaSizer,
			container.NewWithoutLayout(iconAreaBg, img, menuBtn, runningBadge),
		)

		cardContent := container.NewBorder(
			nil,
			desc,
			nil,
			nil,
			container.NewVBox(
				container.New(
					layout.NewGridWrapLayout(
						fyne.NewSquareSize(launcherGridIconAreaSize),
					),
					iconArea,
				),
				text,
			),
		)
		tappable := uicommon.NewTappableContainerWithSecondary(cardContent, func() {
			l.profileList.Select(index)
		}, func(ev *fyne.PointEvent) {
			l.showProfileMenuAt(ev.AbsolutePosition, p)
		})

		bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
		bg.CornerRadius = theme.InputRadiusSize()
		l.applyProfileBorderStyle(bg, p.ID)

		items = append(items, container.NewStack(bg, container.NewPadded(tappable)))
	}
	if len(items) == 0 {
		items = append(items, container.NewCenter(widget.NewLabel(lang.LocalizeKey("launcher.no_profiles", "No profiles found."))))
	}
	fyne.Do(func() {
		l.profileGrid.Objects = items
		l.profileGrid.Refresh()
	})
}

func (l *Launcher) Tab() (*container.TabItem, error) {
	header := container.NewVBox(
		container.NewPadded(container.NewBorder(
			nil,
			nil,
			container.NewHBox(l.toggleViewButton, l.sortOrderButton, l.sortSelect),
			container.NewHBox(l.createProfileButton, l.importProfileButton, l.inviteFriendsButton),
		)),
	)

	l.voicePanel = newVoicePanel(l)

	footer := container.NewVBox(
		l.voicePanel.widget(),
		l.roomLinkTray,
		l.launchButton,
		l.state.ErrorText,
	)
	l.profileViews = container.NewStack(l.profileList, l.profileGridScroll)
	l.switchProfileView()

	l.content = container.NewBorder(
		header,
		footer,
		nil,
		nil,
		l.profileViews,
	)
	return container.NewTabItem(lang.LocalizeKey("launcher.tab_name", "Launcher"), l.content), nil
}

func (l *Launcher) runLaunch() {
	l.state.ClearError()
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_path", "Game path is not specified.")))
		return
	}

	if l.selectedProfileID == uuid.Nil() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_profile", "Please select a profile to launch.")))
		return
	}

	binaryType, err := aumgr.GetBinaryType(path)
	if err != nil {
		_ = l.state.TakePendingJoinInfo()
		dialog.ShowError(err, l.state.Window)
		return
	}

	// Find selected profile
	var targetProfile profile.Profile
	for _, prof := range l.profiles {
		if prof.ID == l.selectedProfileID {
			targetProfile = prof
			break
		}
	}
	if targetProfile.ID == uuid.Nil() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.error.no_profile", "Please select a profile to launch.")))
		return
	}
	if l.state.Core.IsAnyProfileBusy() {
		_ = l.state.TakePendingJoinInfo()
		l.state.ShowErrorDialog(errors.New(lang.LocalizeKey("error.game_already_running", "Already running.")))
		return
	}
	l.state.Core.SetRunningDirectJoin(false)
	l.state.Core.SetRunningProximityVoice(false)

	launchDialog, launchProgress := l.newLaunchProgressDialog()
	l.state.Core.SetLaunchingProfile(targetProfile.ID, true)
	l.checkLaunchState()
	l.launchButton.Disable()
	if err := l.state.CanInstall.Set(false); err != nil {
		slog.Warn("Failed to set canInstall", "error", err)
	}
	if err := l.state.CanLaunch.Set(false); err != nil {
		slog.Warn("Failed to set canLaunch", "error", err)
	} // Disable launch while downloading
	fyne.Do(launchDialog.Show)

	go func() {
		var launchErr error
		progressShown := true
		defer func() {
			l.state.Core.SetLaunchingProfile(targetProfile.ID, false)
			fyne.DoAndWait(func() {
				if progressShown {
					launchDialog.Hide()
				}
				l.checkLaunchState()
			})
			if launchErr != nil {
				_ = l.state.TakePendingJoinInfo()
				l.state.SetError(launchErr)
				uicommon.Alert(
					lang.LocalizeKey("notification.game_launch_failed.title", "Launch Failed"),
					lang.LocalizeKey("notification.game_launch_failed.message", "Failed to launch game: {{.Error}}", map[string]any{"Error": launchErr.Error()}),
				)
			}
		}()

		// Resolve dependencies
		resolvedVersions, err := l.state.Core.ResolveDependenciesForProfile(targetProfile)
		if err != nil {
			launchErr = errors.New(lang.LocalizeKey("launcher.error.failed_to_resolve_dependencies", "Failed to resolve dependencies: {{.Error}}", map[string]any{"Error": err.Error()}))
			return
		}
		if targetProfile.IsLobbyUtilsEnabled() {
			if _, err := l.state.Core.ResolveBundledLobbyUtils(); err != nil {
				slog.Error("Failed to resolve bundled LobbyUtils.dll", "error", err)
				launchErr = errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found."))
				return
			}
		}
		if core.HasBepInExDependency(resolvedVersions) {
			if _, err := l.state.Core.ResolveBundledProfileIsolation(); err != nil {
				slog.Error("Failed to resolve bundled ProfileIsolationPatcher.dll", "error", err)
				launchErr = errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found."))
				return
			}
		}

		// Download mods to cache
		configDir, err := os.UserConfigDir()
		if err != nil {
			launchErr = err
			return
		}
		cacheDir := filepath.Join(configDir, "au_mod_installer", "mods")

		if err := modmgr.DownloadMods(cacheDir, resolvedVersions, binaryType, launchProgress, false); err != nil {
			launchErr = err
			return
		}

		// Set active profile
		if err := l.state.ActiveProfile.Set(targetProfile.ID.String()); err != nil {
			launchErr = err
			return
		}

		l.state.ClearError()
		fyne.DoAndWait(func() {
			launchDialog.Hide()
			progressShown = false
		})
		directJoinEnabled := l.state.Core.ProfileHasDirectJoin(targetProfile, resolvedVersions)
		proximityVoiceEnabled := l.state.Core.ProfileHasProximityVoice(targetProfile, resolvedVersions)
		l.state.Core.SetRunningDirectJoin(directJoinEnabled)
		l.state.Core.SetRunningProximityVoice(proximityVoiceEnabled)
		l.state.Core.SetLaunchingProfile(targetProfile.ID, false)
		l.state.Core.SetRunningProfile(targetProfile.ID)
		fyne.DoAndWait(l.checkLaunchState)

		// Proceed to Launch (cleanup runs once launch completes or Epic re-auth is cancelled).
		l.state.Launch(path, directJoinEnabled, proximityVoiceEnabled, func() {
			l.state.Core.StopLobbyPolling()
			l.state.Core.SetRunningDirectJoin(false)
			l.state.Core.SetRunningProximityVoice(false)
			l.state.Core.SetRunningPlayStartedAt(time.Time{})
			l.state.Core.ClearRunningProfile(targetProfile.ID)
			_ = l.state.CanLaunch.Set(true)
			_ = l.state.CanInstall.Set(true)
			fyne.Do(l.checkLaunchState)
		})
	}()
}

func (l *Launcher) newLaunchProgressDialog() (*dialog.CustomDialog, *progress.FyneProgress) {
	return l.newProgressDialog(
		"launcher.launch.title",
		"Launching",
		"launcher.launch.in_progress",
		"Preparing launch. Please wait...",
	)
}

func (l *Launcher) checkLaunchState() {
	runningProfileID, launching := l.state.Core.CurrentBusyProfile()
	if runningProfileID != uuid.Nil() && launching {
		l.launchButton.SetText(lang.LocalizeKey("launcher.launch.preparing", "Preparing launch..."))
		l.launchButton.SetIcon(theme.MediaStopIcon())
		l.launchButton.Disable()
		return
	}
	if runningProfileID != uuid.Nil() {
		l.launchButton.SetText(lang.LocalizeKey("launcher.launch.running", "Running..."))
		l.launchButton.SetIcon(theme.MediaStopIcon())
		l.launchButton.Disable()
		return
	}
	l.launchButton.SetText(lang.LocalizeKey("launcher.launch", "Launch"))
	l.launchButton.SetIcon(theme.MediaPlayIcon())

	// Enable launch if profile selected and game path exists
	// We might also check if game is running (handled in state.Launch but button state is good to have)

	// Check Game Path
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		l.launchButton.Disable()
		return
	}
	if _, err := os.Stat(filepath.Join(path, "Among Us.exe")); os.IsNotExist(err) {
		l.launchButton.Disable()
		return
	}

	// Check Profile Selected
	if l.selectedProfileID == uuid.Nil() {
		l.launchButton.Disable()
		return
	}

	l.launchButton.Enable()
}

func (l *Launcher) syncProfile(prof profile.Profile) {
	if l.state.Core.IsProfileBusy(prof.ID) {
		dialog.ShowError(errors.New(lang.LocalizeKey("error.game_already_running", "Already running.")), l.state.Window)
		return
	}
	path, err := l.state.SelectedGamePath.Get()
	if err != nil || path == "" {
		dialog.ShowError(errors.New(lang.LocalizeKey("launcher.error.no_path", "Game path is not specified.")), l.state.Window)
		return
	}

	binaryType, err := aumgr.GetBinaryType(path)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}

	gameVersion, err := aumgr.GetVersion(path)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}

	syncDialog, syncProgress := l.newSyncProgressDialog()
	l.launchButton.Disable()
	if err := l.state.CanInstall.Set(false); err != nil {
		slog.Warn("Failed to set canInstall", "error", err)
	}
	if err := l.state.CanLaunch.Set(false); err != nil {
		slog.Warn("Failed to set canLaunch", "error", err)
	}
	fyne.Do(syncDialog.Show)

	go func() {
		var syncErr error
		defer func() {
			fyne.DoAndWait(func() {
				syncDialog.Hide()
				l.checkLaunchState()
			})
			if syncErr != nil {
				l.state.SetError(syncErr)
				return
			}
			l.state.ClearError()
			l.state.ShowInfoDialog(
				lang.LocalizeKey("common.success", "Success"),
				lang.LocalizeKey("launcher.sync.success", "Profile has been re-synced and mods re-downloaded."),
			)
		}()

		// Resolve dependencies
		resolvedVersions, err := l.state.Core.ResolveDependenciesForProfile(prof)
		if err != nil {
			syncErr = errors.New(lang.LocalizeKey("launcher.error.failed_to_resolve_dependencies", "Failed to resolve dependencies: {{.Error}}", map[string]any{"Error": err.Error()}))
			return
		}
		if prof.IsLobbyUtilsEnabled() {
			if _, err := l.state.Core.ResolveBundledLobbyUtils(); err != nil {
				slog.Error("Failed to resolve bundled LobbyUtils.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found."))
				return
			}
		}
		if core.HasBepInExDependency(resolvedVersions) {
			if _, err := l.state.Core.ResolveBundledProfileIsolation(); err != nil {
				slog.Error("Failed to resolve bundled ProfileIsolationPatcher.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found."))
				return
			}
		}

		// Download mods to cache with force=false (don't clear global cache)
		configDir, err := os.UserConfigDir()
		if err != nil {
			syncErr = err
			return
		}
		cacheDir := filepath.Join(configDir, "au_mod_installer", "mods")

		downloadProgress := progress.NewPhaseProgress(syncProgress, 0.0, 0.5)
		if err := modmgr.DownloadMods(cacheDir, resolvedVersions, binaryType, downloadProgress, true); err != nil {
			syncErr = err
			return
		}

		// Sync profile directory
		copyProgress := progress.NewPhaseProgress(syncProgress, 0.5, 0.5)
		if err := l.state.Core.SyncProfile(prof.ID, binaryType, gameVersion, copyProgress); err != nil {
			if errors.Is(err, lobbyutils.ErrNotAvailable) {
				slog.Error("Failed to resolve bundled LobbyUtils.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_lobby_utils_missing", "Bundled LobbyUtils.dll not found."))
				return
			}
			if errors.Is(err, profileisolation.ErrNotAvailable) {
				slog.Error("Failed to resolve bundled ProfileIsolationPatcher.dll", "error", err)
				syncErr = errors.New(lang.LocalizeKey("profile.error.bundled_profile_isolation_missing", "Bundled ProfileIsolationPatcher.dll not found."))
				return
			}
			syncErr = err
			return
		}
	}()
}

func (l *Launcher) newSyncProgressDialog() (*dialog.CustomDialog, *progress.FyneProgress) {
	return l.newProgressDialog(
		"launcher.sync.title",
		"Syncing Profile",
		"launcher.sync.in_progress",
		"Syncing profile. Please wait...",
	)
}

func (l *Launcher) newProgressDialog(titleKey, titleDefault, messageKey, messageDefault string) (*dialog.CustomDialog, *progress.FyneProgress) {
	bar := widget.NewProgressBar()
	bar.SetValue(0)
	progressBar := progress.NewFyneProgress(bar)
	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey(messageKey, messageDefault)),
		bar,
	)
	d := dialog.NewCustomWithoutButtons(
		lang.LocalizeKey(titleKey, titleDefault),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(420, 140))
	return d, progressBar
}

func (l *Launcher) refreshProfiles() {
	l.profiles = l.state.ProfileManager.List()
	l.sortProfiles()
	l.profileList.Refresh()
	l.refreshProfileGrid()

	// Select active profile
	activeIDStr, _ := l.state.ActiveProfile.Get()
	if activeIDStr != "" {
		activeID, _ := uuid.Parse(activeIDStr)
		for i, p := range l.profiles {
			if p.ID == activeID {
				l.profileList.Select(i)
				break
			}
		}
	} else {
		l.profileList.UnselectAll()
		l.selectedProfileID = uuid.Nil()
		l.checkLaunchState()
		l.refreshProfileGrid()
	}
}

func (l *Launcher) sortProfiles() {
	sort.SliceStable(l.profiles, func(i, j int) bool {
		cmp := l.compareProfiles(l.profiles[i], l.profiles[j])
		if cmp == 0 {
			return false
		}
		if l.sortDescending {
			return cmp > 0
		}
		return cmp < 0
	})
}

func (l *Launcher) profileMetaText(p profile.Profile) string {
	if p.LastLaunchedAt.IsZero() {
		return lang.LocalizeKey("launcher.meta.never_launched", "Never launched")
	}
	return lang.LocalizeKey("launcher.meta.last_launched", "Last: {{.Date}}", map[string]any{
		"Date": p.LastLaunchedAt.Format("2006-01-02"),
	})
}

func normalizeSortMode(mode string) string {
	switch mode {
	case sortModePlaytime, sortModeRecent, sortModeName:
		return mode
	default:
		return sortModeName
	}
}

func defaultSortDescendingForMode(mode string) bool {
	switch mode {
	case sortModePlaytime, sortModeRecent:
		return true
	default:
		return false
	}
}

func (l *Launcher) compareProfiles(a, b profile.Profile) int {
	nameCmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	switch l.sortMode {
	case sortModePlaytime:
		if a.PlayDurationNS < b.PlayDurationNS {
			return -1
		}
		if a.PlayDurationNS > b.PlayDurationNS {
			return 1
		}
		return nameCmp
	case sortModeRecent:
		if a.LastLaunchedAt.Before(b.LastLaunchedAt) {
			return -1
		}
		if a.LastLaunchedAt.After(b.LastLaunchedAt) {
			return 1
		}
		return nameCmp
	default:
		return nameCmp
	}
}

func (l *Launcher) updateSortOrderButton() {
	if l.sortDescending {
		l.sortOrderButton.SetIcon(theme.MoveDownIcon())
		return
	}
	l.sortOrderButton.SetIcon(theme.MoveUpIcon())
}

func (l *Launcher) sortModeLabel(mode string) string {
	switch mode {
	case sortModePlaytime:
		return lang.LocalizeKey("launcher.sort.playtime", "Play Time")
	case sortModeRecent:
		return lang.LocalizeKey("launcher.sort.recent", "Recently Launched")
	default:
		return lang.LocalizeKey("launcher.sort.name", "Name")
	}
}

func formatPlayDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSeconds := int64(d.Round(time.Second).Seconds())
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func (l *Launcher) showProfileMenuAt(pos fyne.Position, prof profile.Profile) {
	isBusy := l.state.Core.IsProfileBusy(prof.ID)
	editItem := fyne.NewMenuItem(lang.LocalizeKey("profile.edit", "Edit"), func() {
		l.openProfileEditor(prof)
	})
	syncItem := fyne.NewMenuItem(lang.LocalizeKey("profile.sync", "Sync (Clear & Re-download)"), func() {
		l.syncProfile(prof)
	})
	shareItem := fyne.NewMenuItem(lang.LocalizeKey("profile.share", "Share"), func() {
		l.shareProfile(prof)
	})
	openFolderItem := fyne.NewMenuItem(lang.LocalizeKey("profile.open_folder", "Open Folder"), func() {
		l.openProfileFolder(prof)
	})
	duplicateItem := fyne.NewMenuItem(lang.LocalizeKey("profile.duplicate", "Duplicate"), func() {
		l.showDuplicateDialog(prof)
	})
	deleteItem := fyne.NewMenuItem(lang.LocalizeKey("profile.delete", "Delete"), func() {
		l.deleteProfile(prof.ID)
	})
	if isBusy {
		editItem.Disabled = true
		syncItem.Disabled = true
		shareItem.Disabled = true
		openFolderItem.Disabled = true
		duplicateItem.Disabled = true
		deleteItem.Disabled = true
	}
	menu := fyne.NewMenu("",
		editItem,
		syncItem,
		shareItem,
		openFolderItem,
		duplicateItem,
		deleteItem,
	)
	widget.ShowPopUpMenuAtPosition(menu, l.state.Window.Canvas(), pos)
}

func (l *Launcher) openProfileFolder(prof profile.Profile) {
	dir, err := l.state.ProfileManager.ProfileDir(prof.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_create_directory", "Failed to create profile directory: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	if err := l.state.ExplorerOpenFolder(dir); err != nil {
		dialog.ShowError(err, l.state.Window)
	}
}

// -- Profile Management Methods --

func (l *Launcher) createProfile() {
	baseName := lang.LocalizeKey("launcher.profile.default_name", "New Profile")
	name := baseName
	counter := 1
	existing := l.state.ProfileManager.List()
	for {
		found := false
		for _, prof := range existing {
			if prof.Name == name {
				found = true
				break
			}
		}
		if !found {
			break
		}
		counter++
		name = fmt.Sprintf("%s (%d)", baseName, counter)
	}

	prof := profile.Profile{
		ID:          uuid.New(),
		Name:        name,
		ModVersions: map[string]modmgr.ModVersion{},
		UpdatedAt:   time.Now(),
	}
	prof.SetLobbyUtilsEnabled(true)

	if err := l.state.ProfileManager.Add(prof); err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.refreshProfiles()

	// Select the new profile
	for i, pr := range l.profiles {
		if pr.ID == prof.ID {
			l.profileList.Select(i)
			break
		}
	}

	l.openProfileEditor(prof)
}

func (l *Launcher) deleteProfile(id uuid.UUID) {
	if id == uuid.Nil() {
		return
	}

	dialog.ShowConfirm(lang.LocalizeKey("profile.delete_confirm_title", "Delete Profile"), lang.LocalizeKey("profile.delete_confirm_message", "Are you sure you want to delete this profile?"), func(confirm bool) {
		if !confirm {
			return
		}

		if err := l.state.ProfileManager.Remove(id); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		l.invalidateProfileIconCache(id)
		l.refreshProfiles()
		l.profileList.UnselectAll()
	}, l.state.Window)
}

func (l *Launcher) showDuplicateDialog(prof profile.Profile) {
	entry := widget.NewEntry()
	entry.SetText(prof.Name + " - Copy")
	entry.Validator = func(s string) error {
		if s == "" {
			return os.ErrInvalid
		}
		return nil
	}

	d := dialog.NewForm(lang.LocalizeKey("profile.duplicate_title", "Duplicate Profile"), lang.LocalizeKey("common.save", "Save"), lang.LocalizeKey("common.cancel", "Cancel"), []*widget.FormItem{
		widget.NewFormItem(lang.LocalizeKey("profile.name", "Profile Name"), entry),
	}, func(confirm bool) {
		if !confirm {
			return
		}
		newName := entry.Text

		newProf := prof.Clone()
		newProf.ID = uuid.New()
		newProf.Name = newName
		newProf.UpdatedAt = time.Now()

		if err := l.state.ProfileManager.Add(newProf); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
		if err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		if len(iconPNG) > 0 {
			if err := l.state.ProfileManager.SaveIconPNG(newProf.ID, iconPNG); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
		}
		l.refreshProfiles()
	}, l.state.Window)
	d.Resize(fyne.NewSize(400, 200))
	d.Show()
}

func (l *Launcher) openProfileEditor(prof profile.Profile) {
	currentProfile := prof.Clone()
	currentProfile.NormalizeBundledMods()

	var saveBtn *widget.Button
	var removeIconBtn *widget.Button
	var d *dialog.CustomDialog
	nameEntry := widget.NewEntry()
	nameEntry.SetText(currentProfile.Name)
	nameEntry.OnChanged = func(s string) {
		if nameEntry.Validate() != nil {
			saveBtn.Disable()
		} else {
			saveBtn.Enable()
		}
	}
	nameEntry.Validator = func(s string) (err error) {
		if s == "" {
			return errors.New(lang.LocalizeKey("profile.error_name_empty", "Profile name cannot be empty"))
		}
		return nil
	}
	nameForm := widget.NewForm(widget.NewFormItem(lang.LocalizeKey("profile.name", "Profile Name"), nameEntry))

	lastLaunchedText := lang.LocalizeKey("profile.stats.never_launched", "Last Launch: Never")
	if !currentProfile.LastLaunchedAt.IsZero() {
		lastLaunchedText = lang.LocalizeKey("profile.stats.last_launched", "Last Launch: {{.Date}}", map[string]any{
			"Date": currentProfile.LastLaunchedAt.Format("2006-01-02 15:04:05"),
		})
	}
	playDurationText := lang.LocalizeKey("profile.stats.play_time", "Play Time: {{.Duration}}", map[string]any{
		"Duration": formatPlayDuration(currentProfile.PlayDuration()),
	})
	statsContent := container.NewVBox(
		widget.NewLabel(lastLaunchedText),
		widget.NewLabel(playDurationText),
	)
	statsCard := widget.NewCard(lang.LocalizeKey("profile.stats.title", "Play Stats"), "", statsContent)

	currentIconPNG, err := l.state.ProfileManager.LoadIconPNG(currentProfile.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		currentIconPNG = nil
	}
	selectedIconPNG := []byte(nil)
	removeIcon := false

	iconPlaceholder := l.newProfileIconCanvasFromPNG(currentIconPNG, 128, 8)
	selectIconBtn := widget.NewButtonWithIcon(lang.LocalizeKey("profile.icon.select", "Select Icon"), theme.FolderOpenIcon(), func() {
		l.showProfileIconSelectionDialog(currentProfile, func(iconPNG []byte) {
			selectedIconPNG = iconPNG
			currentIconPNG = iconPNG
			removeIcon = false
			l.refreshProfileIconCanvasFromPNG(iconPlaceholder, currentIconPNG, 128)
			removeIconBtn.Enable()
		})
	})
	removeIconBtn = widget.NewButtonWithIcon(lang.LocalizeKey("profile.icon.remove", "Remove Icon"), theme.DeleteIcon(), func() {
		selectedIconPNG = nil
		currentIconPNG = nil
		removeIcon = true
		l.refreshProfileIconCanvasFromPNG(iconPlaceholder, currentIconPNG, 128)
		removeIconBtn.Disable()
	})
	if len(currentIconPNG) == 0 {
		removeIconBtn.Disable()
	}
	iconArea := container.NewVBox(
		container.NewCenter(iconPlaceholder),
		container.NewGridWithRows(2, selectIconBtn, removeIconBtn),
	)

	modListBox := container.NewVBox()
	var modThumbs map[string]*canvas.Image
	updatesAvailable := make(map[string]string) // ModID -> LatestVersionID
	var applyLatestBtn *widget.Button
	var content *fyne.Container
	var scroll *container.Scroll
	var refreshModList func()

	applyLatestBtn = widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.apply_latest", "Apply Latest Version"),
		theme.DownloadIcon(),
		func() {
			if len(updatesAvailable) == 0 {
				return
			}
			updated := false
			for modID, latestID := range updatesAvailable {
				version, fetchErr := l.state.Rest.GetModVersion(modID, latestID)
				if fetchErr != nil {
					if updated {
						refreshModList()
					}
					dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_fetch_latest_version", "Failed to fetch latest version for {{.ModID}}:{{.VersionID}}: {{.Error}}", map[string]any{"ModID": modID, "VersionID": latestID, "Error": fetchErr.Error()})), l.state.Window)
					return
				}
				currentProfile.AddModVersion(*version)
				delete(updatesAvailable, modID)
				updated = true
			}
			applyLatestBtn.Hide()
			refreshModList()
		},
	)
	applyLatestBtn.Hide()
	initialLobbyUtils := currentProfile.IsLobbyUtilsEnabled()
	currentProfile.SetLobbyUtilsEnabled(initialLobbyUtils)
	lobbyUtilsCheck := widget.NewCheck(
		lang.LocalizeKey("profile.lobby_utils.enabled", "Enable Launcher Features"),
		func(b bool) {
			currentProfile.SetLobbyUtilsEnabled(b)
		},
	)
	lobbyUtilsCheck.SetChecked(initialLobbyUtils)

	refreshModList = func() {
		versions := currentProfile.Versions()
		modThumbs = make(map[string]*canvas.Image, len(versions))
		objects := make([]fyne.CanvasObject, 0, len(versions)*2)
		for i, v := range versions {
			if i > 0 {
				objects = append(objects, widget.NewSeparator())
			}
			modID := v.ModID
			thumb := l.newModThumbnailCanvas(modID, 64, 6)
			modThumbs[modID] = thumb
			l.ensureModThumbnailLoaded(modID, func() {
				if currentThumb, ok := modThumbs[modID]; ok {
					l.refreshModThumbnailCanvas(currentThumb, modID, 64)
				}
			})
			thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			thumbBg.CornerRadius = 6
			thumbArea := container.NewStack(thumbBg, container.NewCenter(thumb))

			label := widget.NewLabel(v.ModID + " (" + v.VersionID + ")")
			label.Wrapping = fyne.TextWrapOff
			label.Truncation = fyne.TextTruncateEllipsis
			textObjs := []fyne.CanvasObject{label}
			buttonObjs := make([]fyne.CanvasObject, 0, 2)

			if latestID, ok := updatesAvailable[modID]; ok {
				badge := widget.NewLabel(lang.LocalizeKey("repository.update_available", "Update Available") + " (" + latestID + ")")
				badge.Importance = widget.WarningImportance
				badge.Wrapping = fyne.TextWrapOff
				badge.Truncation = fyne.TextTruncateEllipsis
				textObjs = append(textObjs, badge)

				latestVersionID := latestID
				updateBtn := widget.NewButtonWithIcon("", theme.DownloadIcon(), func() {
					version, fetchErr := l.state.Rest.GetModVersion(modID, latestVersionID)
					if fetchErr != nil {
						dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_fetch_latest_version", "Failed to fetch latest version for {{.ModID}}:{{.VersionID}}: {{.Error}}", map[string]any{"ModID": modID, "VersionID": latestVersionID, "Error": fetchErr.Error()})), l.state.Window)
						return
					}
					currentProfile.AddModVersion(*version)
					delete(updatesAvailable, modID)
					if len(updatesAvailable) == 0 {
						applyLatestBtn.Hide()
					}
					refreshModList()
				})
				buttonObjs = append(buttonObjs, updateBtn)
			}

			deleteBtn := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
				currentProfile.RemoveModVersion(modID)
				delete(updatesAvailable, modID)
				if len(updatesAvailable) == 0 {
					applyLatestBtn.Hide()
				}
				refreshModList()
			})
			buttonObjs = append(buttonObjs, deleteBtn)

			textArea := container.NewVBox(textObjs...)
			buttonsArea := container.NewHBox(buttonObjs...)
			row := container.New(layout.NewBorderLayout(nil, nil, thumbArea, buttonsArea),
				thumbArea,
				buttonsArea,
				container.NewPadded(textArea),
			)
			objects = append(objects, container.NewPadded(row))
		}
		modListBox.Objects = objects
		modListBox.Refresh()
		if content != nil {
			content.Refresh()
		}
		if scroll != nil {
			scroll.Refresh()
		}
	}

	addModBtn := widget.NewButtonWithIcon(lang.LocalizeKey("profile.add_mod", "Add Mod"), theme.ContentAddIcon(), func() {
		l.showAddModDialog(func(addedMods []modmgr.ModVersion) {
			for _, m := range addedMods {
				currentProfile.AddModVersion(m)
			}
			refreshModList()
		})
	})

	saveBtn = widget.NewButtonWithIcon(lang.LocalizeKey("common.save", "Save"), theme.DocumentSaveIcon(),
		func() {
			if err := nameForm.Validate(); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			newName := nameEntry.Text
			if err := nameEntry.Validate(); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}

			oldID := prof.ID
			currentProfile.Name = newName
			currentProfile.UpdatedAt = time.Now()

			if err := l.state.ProfileManager.Add(currentProfile); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			if removeIcon && selectedIconPNG == nil {
				if err := l.state.ProfileManager.RemoveIcon(currentProfile.ID); err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.invalidateProfileIconCache(currentProfile.ID)
			}
			if selectedIconPNG != nil {
				if err := l.state.ProfileManager.SaveIconPNG(currentProfile.ID, selectedIconPNG); err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.invalidateProfileIconCache(currentProfile.ID)
			}

			if oldID != currentProfile.ID {
				if err := l.state.ProfileManager.Remove(oldID); err != nil {
					slog.Warn("Failed to remove old profile", "error", err)
				}
				l.invalidateProfileIconCache(oldID)
			}

			l.refreshProfiles()
			for i, pr := range l.profiles {
				if pr.ID == currentProfile.ID {
					l.profileList.Select(i)
					break
				}
			}
			d.Dismiss()
		})

	content = container.NewVBox(
		container.NewBorder(
			nil,
			nil,
			iconArea,
			nil,
			container.NewBorder(
				nil,
				statsCard,
				nil,
				nil,
				nameForm,
			),
		),
		widget.NewSeparator(),
		lobbyUtilsCheck,
		widget.NewSeparator(),
		container.NewBorder(
			nil,
			nil,
			widget.NewLabel(lang.LocalizeKey("profile.mods", "Mods")),
			applyLatestBtn,
		),
		modListBox,
		addModBtn,
	)
	scroll = container.NewVScroll(container.NewPadded(content))
	refreshModList()

	installed := make(map[string]string)
	for _, v := range currentProfile.Versions() {
		if v.ModID == modmgr.ModIDLobbyUtils {
			continue
		}
		installed[v.ModID] = v.VersionID
	}
	if len(installed) > 0 && l.state.Rest != nil {
		go func(installed map[string]string) {
			updates, err := l.state.Rest.CheckForUpdates(installed)
			if err != nil {
				return
			}
			fyne.Do(func() {
				for modID, latest := range updates {
					if currentVer, ok := currentProfile.ModVersions[modID]; ok && currentVer.VersionID == installed[modID] {
						updatesAvailable[modID] = latest.VersionID
					}
				}
				if len(updatesAvailable) > 0 {
					applyLatestBtn.Show()
				} else {
					applyLatestBtn.Hide()
				}
				refreshModList()
			})
		}(installed)
	}

	d = dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("profile.edit_title", "Edit Profile"),
		scroll,
		l.state.Window,
	)
	d.SetButtons([]fyne.CanvasObject{
		widget.NewButtonWithIcon(lang.LocalizeKey("common.cancel", "Cancel"), theme.CancelIcon(), func() {
			d.Dismiss()
		}),
		saveBtn,
	})
	d.Resize(fyne.NewSize(500, 600))
	d.Show()
}

func (l *Launcher) showProfileIconSelectionDialog(prof profile.Profile, onSelect func([]byte)) {
	var d *dialog.CustomDialog
	selectFromExplorerBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.icon.select_from_explorer", "Choose from Explorer"),
		theme.FolderOpenIcon(),
		func() {
			iconPNG, err := l.pickProfileIconFromExplorer()
			if err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			if len(iconPNG) == 0 {
				return
			}
			if onSelect != nil {
				onSelect(iconPNG)
			}
			d.Dismiss()
		},
	)

	modIDSet := map[string]struct{}{}
	modIDs := make([]string, 0, len(prof.Versions()))
	for _, version := range prof.Versions() {
		if version.ModID == "" {
			continue
		}
		if _, exists := modIDSet[version.ModID]; exists {
			continue
		}
		modIDSet[version.ModID] = struct{}{}
		modIDs = append(modIDs, version.ModID)
	}
	sort.Strings(modIDs)

	modsLabel := widget.NewLabelWithStyle(
		lang.LocalizeKey("profile.icon.select_from_mod_thumbnails", "Choose from MOD thumbnails"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)

	var modArea fyne.CanvasObject
	if len(modIDs) == 0 {
		modArea = widget.NewLabel(lang.LocalizeKey("profile.icon.no_mods_in_profile", "No MODs in this profile."))
	} else {
		modGrid := container.NewGridWrap(fyne.NewSize(130, 148))
		for _, modID := range modIDs {
			thumb := l.newModThumbnailCanvas(modID, 88, 8)
			l.ensureModThumbnailLoaded(modID, modGrid.Refresh)
			thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			thumbBg.CornerRadius = 8

			name := widget.NewLabel(modID)
			name.Alignment = fyne.TextAlignCenter
			name.Wrapping = fyne.TextWrapOff
			name.Truncation = fyne.TextTruncateEllipsis

			itemBody := container.NewVBox(
				container.NewCenter(container.NewStack(thumbBg, container.NewCenter(thumb))),
				name,
			)
			item := uicommon.NewTappableContainer(itemBody, func() {
				iconPNG, err := l.profileIconPNGFromModThumbnail(modID)
				if err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				if onSelect != nil {
					onSelect(iconPNG)
				}
				d.Dismiss()
			})

			itemBg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
			itemBg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
			itemBg.StrokeWidth = 1
			itemBg.CornerRadius = theme.InputRadiusSize()
			modGrid.Add(container.NewStack(itemBg, container.NewPadded(item)))
		}
		scroll := container.NewVScroll(modGrid)
		scroll.SetMinSize(fyne.NewSize(0, 300))
		modArea = scroll
	}

	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.icon.select_source_hint", "Select how to choose the profile icon.")),
		selectFromExplorerBtn,
		widget.NewSeparator(),
		modsLabel,
		modArea,
	)

	d = dialog.NewCustom(
		lang.LocalizeKey("profile.icon.select_source_title", "Select Profile Icon"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(560, 500))
	d.Show()
}

func (l *Launcher) pickProfileIconFromExplorer() ([]byte, error) {
	path, err := l.state.ExplorerOpenFile(lang.LocalizeKey("profile.icon.select_dialog_title", "Profile Icon"), "*.png;*.jpg;*.jpeg;*.gif")
	if err != nil {
		slog.Info("File selection cancelled or failed", "error", err)
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	decoded, _, err := image.Decode(f)
	if err != nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.invalid", "Selected file is not a valid image."))
	}

	iconPNG, err := encodeSquarePNG(decoded)
	if err != nil {
		return nil, err
	}
	return iconPNG, nil
}

func (l *Launcher) profileIconPNGFromModThumbnail(modID string) ([]byte, error) {
	if modID == "" {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	l.modThumbMu.Lock()
	cached := l.modThumbnailImageCache[modID]
	l.modThumbMu.Unlock()
	if cached != nil {
		return encodeSquarePNG(cached)
	}
	if l.state.Rest == nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	thumbBytes, err := l.state.Rest.GetModThumbnail(modID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lang.LocalizeKey("profile.icon.mod_thumbnail_load_failed", "Failed to load MOD thumbnail."), err)
	}
	if len(thumbBytes) == 0 {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	decoded, _, err := image.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_invalid", "MOD thumbnail is not a valid image."))
	}
	decoded = centerCropSquare(decoded)

	l.modThumbMu.Lock()
	l.modThumbnailImageCache[modID] = decoded
	l.modThumbnailFetched[modID] = true
	l.modThumbMu.Unlock()

	return encodeSquarePNG(decoded)
}

func (l *Launcher) showAddModDialog(onAdd func([]modmgr.ModVersion)) {
	contentBox := container.NewVBox()
	scroll := container.NewVScroll(contentBox)

	// Create dialog first
	var d *dialog.CustomDialog

	buildItem := func(modID, title, subtitle string, onTap func()) fyne.CanvasObject {
		thumb := l.newModThumbnailCanvas(modID, 80, 6)
		l.ensureModThumbnailLoaded(modID, func() {
			l.refreshModThumbnailCanvas(thumb, modID, 80)
		})
		thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
		thumbBg.CornerRadius = 6
		thumbArea := container.NewStack(thumbBg, container.NewCenter(thumb))

		titleLabel := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		titleLabel.Wrapping = fyne.TextWrapOff
		titleLabel.Truncation = fyne.TextTruncateEllipsis
		subtitleLabel := widget.NewLabel(subtitle)
		subtitleLabel.Wrapping = fyne.TextWrapOff
		subtitleLabel.Truncation = fyne.TextTruncateEllipsis
		textContainer := container.NewVBox(titleLabel, subtitleLabel)

		itemContent := container.New(layout.NewBorderLayout(nil, nil, thumbArea, nil),
			thumbArea,
			container.NewPadded(textContainer),
		)

		card := uicommon.NewTappableContainer(itemContent, onTap)
		bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
		bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
		bg.StrokeWidth = 1
		bg.CornerRadius = theme.InputRadiusSize()
		return container.NewStack(bg, container.NewPadded(card))
	}

	go func() {
		modIDs, err := l.state.Rest.GetModIDs(100, "", "")
		if err != nil {
			fyne.Do(func() {
				dialog.ShowError(err, l.state.Window)
			})
			return
		}
		filteredIDs := make([]string, 0, len(modIDs))
		for _, id := range modIDs {
			if id == modmgr.ModIDLobbyUtils {
				continue
			}
			filteredIDs = append(filteredIDs, id)
		}
		modIDs = filteredIDs
		fyne.Do(func() {
			contentBox.Objects = nil
			for range modIDs {
				contentBox.Add(buildItem("", lang.LocalizeKey("profile.loading_mod", "Loading mod details..."), "", nil))
			}
			endLabel := uitheme.NewSecondaryLabelWithStyle(lang.LocalizeKey("common.scroll_end_reached", "Reached the bottom."), fyne.TextAlignCenter, fyne.TextStyle{})
			contentBox.Add(container.NewCenter(endLabel))
			contentBox.Refresh()
		})

		for i, modID := range modIDs {
			go func(index int, id string) {
				mod, fetchErr := l.state.Rest.GetMod(id)
				fyne.Do(func() {
					if index >= len(contentBox.Objects) {
						return
					}
					if fetchErr != nil || mod == nil {
						if fetchErr != nil {
							slog.Warn("Failed to fetch mod details", "modID", id, "error", fetchErr)
						}
						title := lang.LocalizeKey("profile.failed_mod", "Failed to load mod '{{.ID}}'", map[string]any{"ID": id})
						subtitle := lang.LocalizeKey("profile.failed_mod_description", "Reopen this dialog to retry")
						contentBox.Objects[index] = buildItem(id, title, subtitle, nil)
						contentBox.Refresh()
						return
					}

					contentBox.Objects[index] = buildItem(mod.ID, mod.Name, mod.Author, func() {
						detailsDialog := l.newModDetailsDialog(mod, func(v modmgr.ModVersion) {
							onAdd([]modmgr.ModVersion{v})
							d.Dismiss()
						})
						detailsDialog.Show()
					})
					contentBox.Refresh()
				})
			}(i, modID)
		}
	}()

	d = dialog.NewCustom(
		lang.LocalizeKey("profile.add_mod_title", "Add Mods"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		scroll,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(600, 600))
	d.Show()
}

func placeholderProfileIcon(size int) image.Image {
	return image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{theme.Color(theme.ColorNameInputBorder)})
}

func centerCropSquare(src image.Image) image.Image {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return placeholderProfileIcon(1)
	}

	side := min(width, height)
	startX := bounds.Min.X + (width-side)/2
	startY := bounds.Min.Y + (height-side)/2
	dstRect := image.Rect(0, 0, side, side)
	dst := image.NewRGBA(dstRect)
	imagedraw.Draw(dst, dstRect, src, image.Point{X: startX, Y: startY}, imagedraw.Src)
	return dst
}

func encodeSquarePNG(src image.Image) ([]byte, error) {
	cropped := centerCropSquare(src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, cropped); err != nil {
		return nil, fmt.Errorf("failed to encode profile icon: %w", err)
	}
	return buf.Bytes(), nil
}

func (l *Launcher) invalidateProfileIconCache(id uuid.UUID) {
	l.profileIconMu.Lock()
	defer l.profileIconMu.Unlock()
	delete(l.profileIconCache, id)
	delete(l.profileIconFetched, id)
}

func (l *Launcher) profileSquareIconImage(prof profile.Profile, fallbackSize int) image.Image {
	if prof.ID == uuid.Nil() {
		return placeholderProfileIcon(fallbackSize)
	}

	l.profileIconMu.Lock()
	if img, ok := l.profileIconCache[prof.ID]; ok {
		l.profileIconMu.Unlock()
		return img
	}
	l.profileIconMu.Unlock()

	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		slog.Warn("Failed to load profile icon image", "profileID", prof.ID.String(), "error", err)
		return placeholderProfileIcon(fallbackSize)
	}

	img := l.squareIconImageFromPNG(iconPNG, fallbackSize, prof.ID)

	l.profileIconMu.Lock()
	l.profileIconCache[prof.ID] = img
	l.profileIconFetched[prof.ID] = true
	l.profileIconMu.Unlock()

	return img
}

func (l *Launcher) squareIconImageFromPNG(iconPNG []byte, fallbackSize int, profileID uuid.UUID) image.Image {
	if len(iconPNG) == 0 {
		return placeholderProfileIcon(fallbackSize)
	}
	decoded, _, err := image.Decode(bytes.NewReader(iconPNG))
	if err != nil {
		slog.Warn("Failed to decode profile icon image", "profileID", profileID.String(), "error", err)
		return placeholderProfileIcon(fallbackSize)
	}
	return centerCropSquare(decoded)
}

func (l *Launcher) newProfileIconCanvas(prof profile.Profile, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.profileSquareIconImage(prof, int(size)))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) newProfileIconCanvasFromPNG(iconPNG []byte, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.squareIconImageFromPNG(iconPNG, int(size), uuid.Nil()))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) refreshProfileIconCanvas(target *canvas.Image, prof profile.Profile, fallbackSize int) {
	target.Image = l.profileSquareIconImage(prof, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func (l *Launcher) refreshProfileIconCanvasFromPNG(target *canvas.Image, iconPNG []byte, fallbackSize int) {
	target.Image = l.squareIconImageFromPNG(iconPNG, fallbackSize, uuid.Nil())
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func placeholderModThumbnail(size int) image.Image {
	return image.NewPaletted(image.Rect(0, 0, max(size, 1), max(size, 1)), color.Palette{theme.Color(theme.ColorNameInputBorder)})
}

func (l *Launcher) modThumbnailImage(modID string, fallbackSize int) image.Image {
	l.modThumbMu.Lock()
	img := l.modThumbnailImageCache[modID]
	l.modThumbMu.Unlock()
	if img == nil {
		return placeholderModThumbnail(fallbackSize)
	}
	return img
}

func (l *Launcher) newModThumbnailCanvas(modID string, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.modThumbnailImage(modID, int(size)))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) refreshModThumbnailCanvas(target *canvas.Image, modID string, fallbackSize int) {
	target.Image = l.modThumbnailImage(modID, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func (l *Launcher) ensureModThumbnailLoaded(modID string, onLoaded func()) {
	if modID == "" || l.state.Rest == nil {
		return
	}
	l.modThumbMu.Lock()
	if l.modThumbnailFetched[modID] || l.modThumbnailLoading[modID] {
		l.modThumbMu.Unlock()
		return
	}
	l.modThumbnailLoading[modID] = true
	l.modThumbMu.Unlock()

	go func(targetModID string) {
		thumbBytes, err := l.state.Rest.GetModThumbnail(targetModID)
		var decoded image.Image
		if err == nil && len(thumbBytes) > 0 {
			decoded, _, err = image.Decode(bytes.NewReader(thumbBytes))
			if err == nil {
				decoded = centerCropSquare(decoded)
			}
		}
		if err != nil {
			slog.Debug("Failed to load mod thumbnail", "modID", targetModID, "error", err)
		}

		l.modThumbMu.Lock()
		delete(l.modThumbnailLoading, targetModID)
		l.modThumbnailFetched[targetModID] = true
		if decoded != nil {
			l.modThumbnailImageCache[targetModID] = decoded
		}
		l.modThumbMu.Unlock()

		if onLoaded != nil {
			fyne.Do(onLoaded)
		}
	}(modID)
}

func (l *Launcher) discordFriendAvatarImage(userID uint64, fallbackSize int) image.Image {
	l.friendAvatarMu.Lock()
	img := l.friendAvatarCache[userID]
	l.friendAvatarMu.Unlock()
	if img == nil {
		return placeholderProfileIcon(fallbackSize)
	}
	return img
}

func (l *Launcher) refreshDiscordFriendAvatarCanvas(target *canvas.Image, userID uint64, fallbackSize int) {
	target.Image = l.discordFriendAvatarImage(userID, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func (l *Launcher) ensureDiscordFriendAvatarLoaded(userID uint64, avatarURL string, onLoaded func()) {
	if userID == 0 {
		return
	}
	if strings.TrimSpace(avatarURL) == "" {
		l.friendAvatarMu.Lock()
		l.friendAvatarFetched[userID] = true
		l.friendAvatarMu.Unlock()
		return
	}
	l.friendAvatarMu.Lock()
	if l.friendAvatarFetched[userID] || l.friendAvatarLoading[userID] {
		l.friendAvatarMu.Unlock()
		return
	}
	l.friendAvatarLoading[userID] = true
	l.friendAvatarMu.Unlock()

	go func(targetUserID uint64, targetURL string) {
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(targetURL)
		var decoded image.Image
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("unexpected status %d", resp.StatusCode)
			} else {
				decoded, _, err = image.Decode(resp.Body)
				if err == nil {
					decoded = centerCropSquare(decoded)
				}
			}
		}
		if err != nil {
			slog.Debug("Failed to load Discord avatar", "userID", targetUserID, "error", err)
		}

		l.friendAvatarMu.Lock()
		delete(l.friendAvatarLoading, targetUserID)
		l.friendAvatarFetched[targetUserID] = true
		if decoded != nil {
			l.friendAvatarCache[targetUserID] = decoded
		}
		l.friendAvatarMu.Unlock()

		if onLoaded != nil {
			fyne.Do(onLoaded)
		}
	}(userID, avatarURL)
}

func (l *Launcher) newModDetailsDialog(mod *modmgr.Mod, onSelect func(modmgr.ModVersion)) *dialog.CustomDialog {
	loading := widget.NewProgressBarInfinite()
	loading.Start()

	type versionRow struct {
		versionID string
		version   *modmgr.ModVersion
		err       error
		loading   bool
	}

	var rows []versionRow
	var d *dialog.CustomDialog

	versionList := widget.NewList(
		func() int { return len(rows) },
		func() fyne.CanvasObject {
			return widget.NewButton("ver", nil)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id >= len(rows) {
				return
			}
			row := rows[id]
			btn := item.(*widget.Button)

			btn.OnTapped = nil
			btn.Disable()

			switch {
			case row.loading:
				btn.SetText(lang.LocalizeKey("profile.loading_version", "Loading version '{{.ID}}'...", map[string]any{"ID": row.versionID}))
			case row.err != nil:
				btn.SetText(lang.LocalizeKey("profile.failed_version", "Failed to load version '{{.ID}}'", map[string]any{"ID": row.versionID}))
			case row.version != nil:
				btn.SetText(row.version.VersionID)
				btn.Enable()
				version := *row.version
				btn.OnTapped = func() {
					d.Dismiss()
					onSelect(version)
				}
			default:
				btn.SetText(lang.LocalizeKey("profile.unavailable_version", "Version '{{.ID}}' unavailable", map[string]any{"ID": row.versionID}))
			}
		},
	)

	description := widget.NewRichTextFromMarkdown(mod.Description)
	content := container.NewBorder(description,
		loading, nil, nil,
		description,
		loading,
		versionList,
	)

	d = dialog.NewCustom(mod.Name, lang.LocalizeKey("common.cancel", "Cancel"), content, l.state.Window)
	d.Resize(fyne.NewSize(400, 300))

	go func() {
		v, err := l.state.Rest.GetModVersionIDs(mod.ID, 100, "")
		if err != nil {
			fyne.Do(func() {
				d.Hide()
				dialog.ShowError(err, l.state.Window)
			})
			return
		}
		fyne.Do(func() {
			rows = make([]versionRow, len(v))
			for i, versionID := range v {
				rows[i] = versionRow{
					versionID: versionID,
					loading:   true,
				}
			}
			versionList.Refresh()
		})

		var wg sync.WaitGroup
		for i, id := range v {
			wg.Add(1)
			go func(index int, versionID string) {
				defer wg.Done()
				version, fetchErr := l.state.Rest.GetModVersion(mod.ID, versionID)
				fyne.Do(func() {
					if index >= len(rows) {
						return
					}
					rows[index].loading = false
					rows[index].err = fetchErr
					if fetchErr == nil && version != nil {
						rows[index].version = version
					}
					versionList.RefreshItem(index)
				})
			}(i, id)
		}
		wg.Wait()
		fyne.Do(loading.Hide)
	}()
	return d
}
