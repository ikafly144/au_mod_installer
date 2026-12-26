//go:build windows

package sidebar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core/friends"
	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	sidebarAvatarSize    = float32(34)
	sidebarStatusDotSize = float32(11)
	pendingPruneInterval = 15 * time.Second
)

// Callbacks connects the friends sidebar to launcher actions and room state.
type Callbacks struct {
	CanSendInvite           func() bool
	CanSendNativeInvite     func() bool
	IsFriendInSameRoom      func(userID uint64) bool
	InSameRoomUserIDs       func() map[uint64]bool
	GetMyLobbyContext       func() (lobbyHash string, shareURL string)
	GetMyRoomID             func() string
	OnAcceptInvite          func(inviteID string)
	OnAcceptJoinRequest     func(inviteID string)
	OnRejectJoinRequest     func(inviteID string)
	OnSendInvite            func(userID uint64, displayName string, onDone func(error))
	OnSendJoinRequest       func(userID uint64, displayName string, onDone func(error))
	OnSendNativeInvite      func(accountID string, displayName string, onDone func(error))
	OnSendNativeJoinRequest func(roomID string, displayName string, onDone func(error))
}

// FriendsSidebar is a permanently expanded right-hand friends panel (fixed 280px width).
type FriendsSidebar struct {
	state   *uicommon.State
	avatars *uicommon.DiscordAvatarCache
	cb      Callbacks

	pendingSubID int
	friendsSubID int

	root             fyne.CanvasObject
	connectingView   fyne.CanvasObject
	loggedOutView    fyne.CanvasObject
	loggedInView     fyne.CanvasObject
	discordBanner    fyne.CanvasObject
	contentStack     *fyne.Container
	pendingContainer *fyne.Container
	pendingListBox   *fyne.Container
	searchEntry      *widget.Entry
	friendsBox       *fyne.Container
	friendsScroll    *container.Scroll
	friendsEmpty     *uitheme.SecondaryLabel

	activePopup *widget.PopUp

	mu                 sync.Mutex
	closed             bool
	waitingReady       bool
	refreshSeq         uint64
	lastNativeBlocks   []commonrest.BlockedUserView
	lastDiscordBlocked []discord.RelationshipEntry
	relCbID            int
	readyCbID          int
	logoutCbID         int
	stopTickerOnce     sync.Once
	stopTickerCh       chan struct{}
}

// NewFriendsSidebar constructs the fixed-width right friends sidebar.
func NewFriendsSidebar(state *uicommon.State, avatars *uicommon.DiscordAvatarCache, cb Callbacks) *FriendsSidebar {
	s := &FriendsSidebar{
		state:        state,
		avatars:      avatars,
		cb:           cb,
		stopTickerCh: make(chan struct{}),
	}

	s.buildUI()
	s.registerDiscordCallbacks()
	s.registerFriendsCallbacks()
	s.registerInviteCallbacks()
	s.startExpiryTicker()
	s.Refresh()

	return s
}

func (s *FriendsSidebar) Object() fyne.CanvasObject {
	return s.root
}

func (s *FriendsSidebar) buildUI() {
	// Connecting / sign-in in progress view (used only if native friends service is absent)
	connectingTitle := widget.NewLabelWithStyle(
		lang.LocalizeKey("sidebar.title", "Friends"),
		fyne.TextAlignCenter,
		fyne.TextStyle{Bold: true},
	)
	connectingMsg := uitheme.NewSecondaryLabel(
		lang.LocalizeKey("settings.discord_connecting", "Connecting to Discord..."),
	)
	connectingMsg.Alignment = fyne.TextAlignCenter
	connectingMsg.Wrapping = fyne.TextWrapWord
	connectingProgress := widget.NewProgressBarInfinite()
	s.connectingView = container.NewCenter(
		container.NewPadded(
			container.NewVBox(
				container.NewCenter(uicommon.NewDiscordBadgeIcon(36)),
				connectingTitle,
				connectingMsg,
				connectingProgress,
			),
		),
	)

	// Logged-out fallback view (used only if native friends service is absent)
	loggedOutTitle := widget.NewLabelWithStyle(
		lang.LocalizeKey("sidebar.title", "Friends"),
		fyne.TextAlignCenter,
		fyne.TextStyle{Bold: true},
	)
	loggedOutMsg := uitheme.NewSecondaryLabel(
		lang.LocalizeKey("sidebar.logged_out.message", "Sign in with Discord to see friends and join or invite them."),
	)
	loggedOutMsg.Alignment = fyne.TextAlignCenter
	loggedOutMsg.Wrapping = fyne.TextWrapWord

	loginBtn := uicommon.NewDiscordBlurpleButton(
		lang.LocalizeKey("settings.discord_login", "Sign in with Discord"),
		func() {
			uicommon.StartDiscordAccountLinking(s.state, s.Refresh)
		},
	)
	s.loggedOutView = container.NewCenter(
		container.NewPadded(
			container.NewVBox(
				container.NewCenter(uicommon.NewDiscordBadgeIcon(36)),
				loggedOutTitle,
				loggedOutMsg,
				loginBtn,
			),
		),
	)

	// Compact bottom prompt when Discord is not connected in unified mode
	bannerBtn := uicommon.NewDiscordBlurpleButton(
		lang.LocalizeKey("sidebar.connect_discord", "Connect Discord Friends"),
		func() {
			uicommon.StartDiscordAccountLinking(s.state, s.Refresh)
		},
	)
	s.discordBanner = container.NewVBox(
		widget.NewSeparator(),
		container.NewPadded(bannerBtn),
	)
	s.discordBanner.Hide()

	// Unified friends view
	title := widget.NewLabelWithStyle(
		lang.LocalizeKey("sidebar.title", "Friends"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	addBtn := widget.NewButtonWithIcon("", theme.ContentAddIcon(), s.showAddFriendDialog)
	addBtn.Importance = widget.LowImportance
	blockedBtn := widget.NewButtonWithIcon("", theme.VisibilityOffIcon(), s.showBlockedUsersDialog)
	blockedBtn.Importance = widget.LowImportance
	headerRow := container.NewBorder(nil, nil, nil, container.NewHBox(addBtn, blockedBtn), title)

	s.searchEntry = widget.NewEntry()
	s.searchEntry.SetPlaceHolder(lang.LocalizeKey("launcher.discord_friends.search_placeholder", "Search by name..."))
	s.searchEntry.OnChanged = func(_ string) {
		s.Refresh()
	}

	s.pendingListBox = container.NewVBox()
	pendingHeader := uitheme.NewSecondaryLabelWithStyle(
		lang.LocalizeKey("sidebar.pending.header", "Invites & Requests"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	pendingHeader.Truncation = fyne.TextTruncateEllipsis
	s.pendingContainer = container.NewVBox(container.NewPadded(pendingHeader), s.pendingListBox, widget.NewSeparator())
	s.pendingContainer.Hide()

	s.friendsBox = container.NewVBox()
	s.friendsScroll = container.NewVScroll(container.NewPadded(s.friendsBox))
	s.friendsEmpty = uitheme.NewSecondaryLabel(lang.LocalizeKey("launcher.discord_friends.empty", "No friends found."))
	s.friendsEmpty.Alignment = fyne.TextAlignCenter
	s.friendsEmpty.Wrapping = fyne.TextWrapWord
	s.friendsEmpty.Hide()

	topArea := container.NewVBox(
		s.pendingContainer,
		container.NewPadded(container.NewVBox(headerRow, s.searchEntry)),
	)
	s.loggedInView = container.NewBorder(
		topArea,
		s.discordBanner, nil, nil,
		container.NewStack(s.friendsScroll, container.NewCenter(s.friendsEmpty)),
	)

	s.contentStack = container.NewStack(s.connectingView, s.loggedOutView, s.loggedInView)

	inner := uicommon.NewFixedWidthContainer(uicommon.FriendsSidebarWidth, s.contentStack)
	s.root = container.NewBorder(nil, nil, widget.NewSeparator(), nil, inner)
}

func (s *FriendsSidebar) registerDiscordCallbacks() {
	if s.state == nil || s.state.Core == nil || s.state.Core.DiscordService == nil {
		return
	}
	ds := s.state.Core.DiscordService
	s.relCbID = ds.AddRelationshipsUpdatedCallback(func() {
		fyne.Do(s.Refresh)
	})
	s.readyCbID = ds.AddClientReadyCallback(func() {
		fyne.Do(s.Refresh)
	})
	s.logoutCbID = ds.AddLogoutCallback(func() {
		fyne.Do(func() {
			s.dismissActivePopup()
			s.renderPending()
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) registerFriendsCallbacks() {
	if s.state == nil || s.state.Core == nil || s.state.Core.Friends == nil {
		return
	}
	s.friendsSubID = s.state.Core.Friends.AddStateChangedListener(func() {
		if !s.isClosed() {
			fyne.Do(s.Refresh)
		}
	})
}

func (s *FriendsSidebar) registerInviteCallbacks() {
	if s.state == nil || s.state.Core == nil || s.state.Core.Invites == nil {
		return
	}
	s.pendingSubID = s.state.Core.Invites.Subscribe(func(_ []invites.PendingInvite) {
		if !s.isClosed() {
			fyne.Do(s.renderPending)
		}
	})
	fyne.Do(s.renderPending)
}

func (s *FriendsSidebar) startExpiryTicker() {
	go func() {
		ticker := time.NewTicker(pendingPruneInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopTickerCh:
				return
			case <-ticker.C:
				if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
					s.state.Core.Invites.PruneExpired()
				}
			}
		}
	}()
}

// DismissPopups hides any currently open friend detail popup.
func (s *FriendsSidebar) DismissPopups() {
	s.dismissActivePopup()
}

// Close unregisters Discord/friends/invite callbacks and stops the expiry ticker.
func (s *FriendsSidebar) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	relCbID := s.relCbID
	readyCbID := s.readyCbID
	logoutCbID := s.logoutCbID
	friendsSubID := s.friendsSubID
	pendingSubID := s.pendingSubID
	s.relCbID = 0
	s.readyCbID = 0
	s.logoutCbID = 0
	s.friendsSubID = 0
	s.pendingSubID = 0
	s.mu.Unlock()

	s.stopTickerOnce.Do(func() {
		close(s.stopTickerCh)
	})

	if s.state != nil && s.state.Core != nil && s.state.Core.DiscordService != nil {
		ds := s.state.Core.DiscordService
		ds.RemoveRelationshipsUpdatedCallback(relCbID)
		ds.RemoveClientReadyCallback(readyCbID)
		ds.RemoveLogoutCallback(logoutCbID)
	}
	if s.state != nil && s.state.Core != nil && s.state.Core.Friends != nil {
		s.state.Core.Friends.RemoveStateChangedListener(friendsSubID)
	}
	if s.state != nil && s.state.Core != nil && s.state.Core.Invites != nil {
		s.state.Core.Invites.Unsubscribe(pendingSubID)
	}

	s.dismissActivePopup()
}

func (s *FriendsSidebar) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// RefreshInviteAvailability refreshes friend rows so invite availability stays accurate
// after room share start/stop events.
func (s *FriendsSidebar) RefreshInviteAvailability() {
	s.Refresh()
}

func (s *FriendsSidebar) watchDiscordReady(ds *discord.DiscordService) {
	if ds == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.waitingReady {
		s.mu.Unlock()
		return
	}
	s.waitingReady = true
	s.mu.Unlock()

	go func() {
		ds.WaitReady()
		s.mu.Lock()
		s.waitingReady = false
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			fyne.Do(s.Refresh)
		}
	}()
}

func discordEntriesToInputs(entries []discord.RelationshipEntry) []friends.DiscordFriendInput {
	if len(entries) == 0 {
		return nil
	}
	out := make([]friends.DiscordFriendInput, 0, len(entries))
	for _, e := range entries {
		out = append(out, friends.DiscordFriendInput{
			UserID:          e.UserID,
			DisplayName:     e.DisplayName,
			Username:        e.Username,
			AvatarURL:       e.AvatarURL,
			Status:          discordStatusString(e.Status),
			PlayingModOfUs:  e.PlayingModOfUs,
			ActivityDetails: e.ActivityDetails,
			PartyID:         e.PartyID,
			CanJoin:         e.CanJoin,
			InSameSession:   e.InSameSession,
			IsDiscordFriend: e.IsDiscordFriend,
			IsSpam:          e.IsSpam,
		})
	}
	return out
}

func discordStatusString(status discord.PresenceStatus) string {
	switch status {
	case discord.PresenceOnline:
		return commonrest.PresenceStatusOnline
	case discord.PresenceIdle, discord.PresenceStreaming:
		return "idle"
	case discord.PresenceDnd:
		return "dnd"
	default:
		return commonrest.PresenceStatusOffline
	}
}

// Refresh reloads native Mod of Us friends and Discord relationships, merging them into the sidebar.
func (s *FriendsSidebar) Refresh() {
	if s.isClosed() {
		return
	}
	s.renderPending()

	ds := s.discordService()
	fs := s.friendsService()
	discConnecting := ds != nil && ds.IsConnecting()
	discLoggedIn := ds != nil && ds.IsLoggedIn()

	if fs == nil {
		if discConnecting {
			s.loggedInView.Hide()
			s.loggedOutView.Hide()
			s.connectingView.Show()
			s.contentStack.Refresh()
			s.watchDiscordReady(ds)
			return
		}
		if !discLoggedIn {
			s.connectingView.Hide()
			s.loggedInView.Hide()
			s.loggedOutView.Show()
			s.contentStack.Refresh()
			return
		}
	}

	s.connectingView.Hide()
	s.loggedOutView.Hide()
	s.loggedInView.Show()
	if !discLoggedIn && !discConnecting {
		s.discordBanner.Show()
	} else {
		s.discordBanner.Hide()
	}
	if discConnecting {
		s.watchDiscordReady(ds)
	}
	s.contentStack.Refresh()

	s.mu.Lock()
	s.refreshSeq++
	mySeq := s.refreshSeq
	s.mu.Unlock()

	query := ""
	if s.searchEntry != nil {
		query = strings.ToLower(strings.TrimSpace(s.searchEntry.Text))
	}

	go func() {
		var nativeSnap friends.UnifiedSnapshot
		if fs != nil {
			nativeSnap = fs.Snapshot()
		}

		var discSnap discord.RelationshipsSnapshot
		var discBlockedIDs []uint64
		if discLoggedIn && ds != nil {
			var myLobbyHash, myShareURL string
			if s.cb.GetMyLobbyContext != nil {
				myLobbyHash, myShareURL = s.cb.GetMyLobbyContext()
			}
			if snap, err := ds.GetRelationshipsSnapshot(myLobbyHash, myShareURL); err == nil {
				discSnap = snap
				discBlockedIDs = ds.BlockedUserIDs()
			}
		}

		var proxUsers map[uint64]bool
		if s.cb.InSameRoomUserIDs != nil {
			proxUsers = s.cb.InSameRoomUserIDs()
		}
		var myRoomID string
		if s.cb.GetMyRoomID != nil {
			myRoomID = strings.TrimSpace(s.cb.GetMyRoomID())
		}

		mergedFriends := friends.MergeFriends(
			nativeSnap.Friends,
			discordEntriesToInputs(discSnap.Friends),
			nativeSnap.Blocks,
			discBlockedIDs,
		)
		for i := range mergedFriends {
			uf := &mergedFriends[i]
			if (uf.DiscordUserID != 0 && proxUsers[uf.DiscordUserID]) || (myRoomID != "" && uf.RoomID == myRoomID) {
				uf.InSameSession = true
				uf.CanJoin = false
			}
		}
		mergedIn, mergedOut := friends.MergeRequests(
			nativeSnap.Incoming,
			nativeSnap.Outgoing,
			discordEntriesToInputs(discSnap.Incoming),
			discordEntriesToInputs(discSnap.Outgoing),
			nativeSnap.Blocks,
			discBlockedIDs,
		)

		fyne.Do(func() {
			s.mu.Lock()
			stale := s.closed || mySeq != s.refreshSeq
			if !stale {
				s.lastNativeBlocks = nativeSnap.Blocks
				s.lastDiscordBlocked = discSnap.Blocked
			}
			s.mu.Unlock()
			if stale {
				return
			}
			s.renderMerged(mergedFriends, mergedIn, mergedOut, query)
		})
	}()
}

func (s *FriendsSidebar) renderMerged(allFriends []friends.UnifiedFriend, allIncoming, allOutgoing []friends.UnifiedRequest, query string) {
	var playing, onlineElsewhere, offline []friends.UnifiedFriend
	for _, f := range allFriends {
		if query != "" && !strings.Contains(strings.ToLower(f.DisplayName), query) && !strings.Contains(strings.ToLower(f.Username), query) {
			continue
		}
		switch {
		case f.PlayingModOfUs:
			playing = append(playing, f)
		case isOnlinePresence(f.PresenceStatus):
			onlineElsewhere = append(onlineElsewhere, f)
		default:
			offline = append(offline, f)
		}
	}

	var incoming []friends.UnifiedRequest
	for _, req := range allIncoming {
		if query != "" && !strings.Contains(strings.ToLower(req.DisplayName), query) && !strings.Contains(strings.ToLower(req.Username), query) {
			continue
		}
		incoming = append(incoming, req)
	}
	var outgoing []friends.UnifiedRequest
	for _, req := range allOutgoing {
		if query != "" && !strings.Contains(strings.ToLower(req.DisplayName), query) && !strings.Contains(strings.ToLower(req.Username), query) {
			continue
		}
		outgoing = append(outgoing, req)
	}

	s.friendsBox.Objects = nil
	if len(playing) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_playing", "Online — Mod of Us"), len(playing)))
		for _, e := range playing {
			s.friendsBox.Add(s.buildFriendRow(e))
		}
	}
	if len(incoming) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_incoming", "Incoming Requests"), len(incoming)))
		for _, e := range incoming {
			s.friendsBox.Add(s.buildIncomingRequestRow(e))
		}
	}
	if len(onlineElsewhere) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_elsewhere", "Online — Elsewhere"), len(onlineElsewhere)))
		for _, e := range onlineElsewhere {
			s.friendsBox.Add(s.buildFriendRow(e))
		}
	}
	if len(offline) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_offline", "Offline"), len(offline)))
		for _, e := range offline {
			s.friendsBox.Add(s.buildFriendRow(e))
		}
	}
	if len(outgoing) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_outgoing", "Outgoing Requests"), len(outgoing)))
		for _, e := range outgoing {
			s.friendsBox.Add(s.buildOutgoingRequestRow(e))
		}
	}

	if len(s.friendsBox.Objects) == 0 {
		s.friendsEmpty.Show()
	} else {
		s.friendsEmpty.Hide()
	}
	s.friendsBox.Refresh()
	s.friendsScroll.Refresh()
}

func isOnlinePresence(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case commonrest.PresenceStatusOnline,
		commonrest.PresenceStatusInMenu,
		commonrest.PresenceStatusInLobby,
		commonrest.PresenceStatusInGame,
		"idle",
		"streaming",
		"dnd":
		return true
	default:
		return false
	}
}

func buildSectionHeader(title string, count int) fyne.CanvasObject {
	lbl := uitheme.NewSecondaryLabelWithStyle(
		fmt.Sprintf("%s (%d)", title, count),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)
	lbl.Truncation = fyne.TextTruncateEllipsis
	return container.NewPadded(lbl)
}

func wrapFriendCard(content fyne.CanvasObject) fyne.CanvasObject {
	bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
	bg.StrokeWidth = 1
	bg.CornerRadius = theme.InputRadiusSize()
	return container.NewStack(bg, container.NewPadded(content))
}

func (s *FriendsSidebar) buildFriendRow(entry friends.UnifiedFriend) fyne.CanvasObject {
	avatar := uicommon.NewUnifiedAvatarWidget(
		s.avatars,
		entry.DiscordUserID,
		entry.AvatarURL,
		entry.AvatarPreset,
		entry.PresenceStatus,
		sidebarAvatarSize,
		sidebarStatusDotSize,
	)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis
	var nameRow fyne.CanvasObject = name
	if entry.Source == friends.SourceDiscord {
		nameRow = container.NewBorder(nil, nil, nil, uicommon.NewDiscordBadgeIcon(14), name)
	}

	subtitle := uitheme.NewSecondaryLabel(statusSubtitleForUnifiedFriend(entry))
	subtitle.Wrapping = fyne.TextWrapOff
	subtitle.Truncation = fyne.TextTruncateEllipsis

	textCol := container.NewVBox(nameRow, subtitle)

	var trailing fyne.CanvasObject
	if entry.CanJoin && !entry.InSameSession {
		joinBtn := widget.NewButtonWithIcon("", theme.LoginIcon(), func() {
			s.triggerJoinRequest(entry)
		})
		joinBtn.Importance = widget.HighImportance
		trailing = joinBtn
	}

	rowContent := container.NewBorder(nil, nil, avatar, trailing, container.NewVBox(textCol))
	var tappable *uicommon.TappableContainer
	tappable = uicommon.NewTappableContainerWithSecondary(
		rowContent,
		func() {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(tappable)
			s.showFriendPopup(entry, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showFriendContextMenu(entry, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

func (s *FriendsSidebar) buildIncomingRequestRow(entry friends.UnifiedRequest) fyne.CanvasObject {
	avatar := uicommon.NewUnifiedAvatarWidget(
		s.avatars,
		entry.DiscordUserID,
		entry.AvatarURL,
		entry.AvatarPreset,
		commonrest.PresenceStatusOffline,
		sidebarAvatarSize,
		sidebarStatusDotSize,
	)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis

	acceptBtn := widget.NewButtonWithIcon("", theme.ConfirmIcon(), func() {
		s.acceptFriendRequest(entry)
	})
	acceptBtn.Importance = widget.HighImportance
	rejectBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() {
		s.rejectFriendRequest(entry)
	})
	rejectBtn.Importance = widget.LowImportance

	rowContent := container.NewBorder(nil, nil, avatar, container.NewHBox(acceptBtn, rejectBtn), name)
	var tappable *uicommon.TappableContainer
	tappable = uicommon.NewTappableContainerWithSecondary(
		rowContent,
		func() {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(tappable)
			s.showRequestPopup(entry, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showRequestContextMenu(entry, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

func (s *FriendsSidebar) buildOutgoingRequestRow(entry friends.UnifiedRequest) fyne.CanvasObject {
	avatar := uicommon.NewUnifiedAvatarWidget(
		s.avatars,
		entry.DiscordUserID,
		entry.AvatarURL,
		entry.AvatarPreset,
		commonrest.PresenceStatusOffline,
		sidebarAvatarSize,
		sidebarStatusDotSize,
	)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis

	rowContent := container.NewBorder(nil, nil, avatar, nil, name)
	var tappable *uicommon.TappableContainer
	tappable = uicommon.NewTappableContainerWithSecondary(
		rowContent,
		func() {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(tappable)
			s.showRequestPopup(entry, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showRequestContextMenu(entry, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

func (s *FriendsSidebar) showFriendContextMenu(entry friends.UnifiedFriend, pos fyne.Position) {
	if s.state == nil || s.state.Window == nil {
		return
	}
	var items []*fyne.MenuItem
	if entry.CanJoin && !entry.InSameSession {
		joinLabel := lang.LocalizeKey("sidebar.action.request_join", "Request to Join")
		joinItem := fyne.NewMenuItem(joinLabel, func() {
			s.triggerJoinRequest(entry)
		})
		if entry.ActionRoute == friends.RouteDiscord {
			joinItem.Icon = uicommon.DiscordClydeBlurpleResource()
		} else {
			joinItem.Icon = theme.LoginIcon()
		}
		items = append(items, joinItem)
	}
	if !entry.InSameSession {
		inviteLabel := lang.LocalizeKey("sidebar.action.invite_modofus", "Invite to Room")
		inviteIcon := theme.MailSendIcon()
		if entry.ActionRoute == friends.RouteDiscord {
			inviteLabel = lang.LocalizeKey("sidebar.action.invite_discord", "Invite on Discord")
			inviteIcon = uicommon.DiscordClydeBlurpleResource()
		}
		inviteItem := fyne.NewMenuItem(inviteLabel, func() {
			s.triggerSendInvite(entry)
		})
		inviteItem.Icon = inviteIcon
		inviteItem.Disabled = !s.canSendInviteFor(entry)
		items = append(items, inviteItem)
	}
	if len(items) > 0 {
		items = append(items, fyne.NewMenuItemSeparator())
	}
	items = append(items,
		fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.remove", "Remove Friend"), func() {
			s.confirmRemoveFriend(entry)
		}),
		fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.block", "Block"), func() {
			s.confirmBlockFriend(entry)
		}),
	)
	menu := fyne.NewMenu("", items...)
	widget.ShowPopUpMenuAtPosition(menu, s.state.Window.Canvas(), pos)
}

func (s *FriendsSidebar) showRequestContextMenu(entry friends.UnifiedRequest, pos fyne.Position) {
	if s.state == nil || s.state.Window == nil {
		return
	}
	var items []*fyne.MenuItem
	if entry.Direction == "incoming" {
		items = append(items,
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.accept", "Accept"), func() {
				s.acceptFriendRequest(entry)
			}),
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.reject", "Reject"), func() {
				s.rejectFriendRequest(entry)
			}),
			fyne.NewMenuItemSeparator(),
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.block", "Block"), func() {
				s.confirmBlockRequest(entry)
			}),
		)
	} else {
		items = append(items,
			fyne.NewMenuItem(lang.LocalizeKey("sidebar.action.cancel_request", "Cancel Request"), func() {
				s.cancelFriendRequest(entry)
			}),
		)
	}
	menu := fyne.NewMenu("", items...)
	widget.ShowPopUpMenuAtPosition(menu, s.state.Window.Canvas(), pos)
}

func (s *FriendsSidebar) canSendInvite() bool {
	if s.cb.CanSendInvite == nil {
		return false
	}
	return s.cb.CanSendInvite()
}

func (s *FriendsSidebar) canSendNativeInvite() bool {
	if s.cb.CanSendNativeInvite == nil {
		return false
	}
	return s.cb.CanSendNativeInvite()
}

func (s *FriendsSidebar) canSendInviteFor(entry friends.UnifiedFriend) bool {
	if entry.ActionRoute == friends.RouteNative && entry.AccountID != "" {
		return s.canSendNativeInvite()
	}
	return s.canSendInvite()
}

func (s *FriendsSidebar) triggerJoinRequest(entry friends.UnifiedFriend) {
	if entry.ActionRoute == friends.RouteNative && entry.RoomID != "" && s.cb.OnSendNativeJoinRequest != nil {
		s.cb.OnSendNativeJoinRequest(entry.RoomID, entry.DisplayName, func(err error) {
			if err != nil {
				fyne.Do(s.Refresh)
			}
		})
		return
	}
	if entry.DiscordUserID != 0 && s.cb.OnSendJoinRequest != nil {
		s.cb.OnSendJoinRequest(entry.DiscordUserID, entry.DisplayName, func(err error) {
			if err != nil {
				fyne.Do(s.Refresh)
			}
		})
	}
}

func (s *FriendsSidebar) triggerSendInvite(entry friends.UnifiedFriend) {
	if entry.ActionRoute == friends.RouteNative && entry.AccountID != "" && s.cb.OnSendNativeInvite != nil {
		if !s.canSendNativeInvite() || entry.InSameSession {
			s.Refresh()
			return
		}
		s.cb.OnSendNativeInvite(entry.AccountID, entry.DisplayName, func(_ error) {
			fyne.Do(s.Refresh)
		})
		return
	}
	if entry.DiscordUserID != 0 && s.cb.OnSendInvite != nil {
		if !s.canSendInvite() || entry.InSameSession {
			s.Refresh()
			return
		}
		s.cb.OnSendInvite(entry.DiscordUserID, entry.DisplayName, func(_ error) {
			fyne.Do(s.Refresh)
		})
	}
}

func (s *FriendsSidebar) acceptFriendRequest(entry friends.UnifiedRequest) {
	if entry.Source == friends.SourceModOfUs && entry.RequestID != "" {
		fs := s.friendsService()
		if fs == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := fs.AcceptFriendRequest(ctx, entry.RequestID)
			fyne.Do(func() {
				if err != nil {
					s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
					return
				}
				s.Refresh()
			})
		}()
		return
	}
	ds := s.discordService()
	if ds == nil || entry.DiscordUserID == 0 {
		return
	}
	ds.AcceptFriendRequest(entry.DiscordUserID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) rejectFriendRequest(entry friends.UnifiedRequest) {
	if entry.Source == friends.SourceModOfUs && entry.RequestID != "" {
		fs := s.friendsService()
		if fs == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := fs.DeclineFriendRequest(ctx, entry.RequestID)
			fyne.Do(func() {
				if err != nil {
					s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
					return
				}
				s.Refresh()
			})
		}()
		return
	}
	ds := s.discordService()
	if ds == nil || entry.DiscordUserID == 0 {
		return
	}
	ds.RejectFriendRequest(entry.DiscordUserID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) cancelFriendRequest(entry friends.UnifiedRequest) {
	if entry.Source == friends.SourceModOfUs && entry.RequestID != "" {
		fs := s.friendsService()
		if fs == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := fs.CancelFriendRequest(ctx, entry.RequestID)
			fyne.Do(func() {
				if err != nil {
					s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
					return
				}
				s.Refresh()
			})
		}()
		return
	}
	ds := s.discordService()
	if ds == nil || entry.DiscordUserID == 0 {
		return
	}
	ds.CancelFriendRequest(entry.DiscordUserID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) confirmRemoveFriend(entry friends.UnifiedFriend) {
	if s.state.Window == nil {
		return
	}
	dialog.ShowConfirm(
		lang.LocalizeKey("launcher.discord_friends.remove_confirm_title", "Remove Friend"),
		lang.LocalizeKey("launcher.discord_friends.remove_confirm_message", "Remove {{.Name}} from your friends list?", map[string]any{"Name": entry.DisplayName}),
		func(confirm bool) {
			if !confirm {
				return
			}
			if entry.AccountID != "" {
				fs := s.friendsService()
				if fs == nil {
					return
				}
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					err := fs.RemoveFriend(ctx, entry.AccountID)
					fyne.Do(func() {
						if err != nil {
							s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.remove_failed", "Failed to remove friend.")))
							return
						}
						s.Refresh()
					})
				}()
				return
			}
			ds := s.discordService()
			if ds == nil || entry.DiscordUserID == 0 {
				return
			}
			ds.RemoveFriend(entry.DiscordUserID, func(err error) {
				fyne.Do(func() {
					if err != nil {
						s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.remove_failed", "Failed to remove friend.")))
						return
					}
					s.Refresh()
				})
			})
		},
		s.state.Window,
	)
}

func (s *FriendsSidebar) confirmBlockFriend(entry friends.UnifiedFriend) {
	s.confirmBlockIdentity(entry.DisplayName, entry.AccountID, entry.DiscordUserID)
}

func (s *FriendsSidebar) confirmBlockRequest(entry friends.UnifiedRequest) {
	s.confirmBlockIdentity(entry.DisplayName, entry.AccountID, entry.DiscordUserID)
}

func (s *FriendsSidebar) confirmBlockIdentity(displayName, accountID string, discordUserID uint64) {
	if s.state.Window == nil {
		return
	}
	dialog.ShowConfirm(
		lang.LocalizeKey("launcher.discord_friends.block_confirm_title", "Block User"),
		lang.LocalizeKey("launcher.discord_friends.block_confirm_message", "Block {{.Name}}? This removes any friendship and mutes each other in voice chat.", map[string]any{"Name": displayName}),
		func(confirm bool) {
			if !confirm {
				return
			}
			if accountID != "" {
				fs := s.friendsService()
				if fs == nil {
					return
				}
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					err := fs.AddBlock(ctx, accountID)
					fyne.Do(func() {
						if err != nil {
							s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.block_failed", "Failed to block user.")))
							return
						}
						s.Refresh()
					})
				}()
				return
			}
			ds := s.discordService()
			if ds == nil || discordUserID == 0 {
				return
			}
			ds.BlockUser(discordUserID, func(err error) {
				fyne.Do(func() {
					if err != nil {
						s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.block_failed", "Failed to block user.")))
						return
					}
					s.Refresh()
				})
			})
		},
		s.state.Window,
	)
}

func (s *FriendsSidebar) showBlockedUsersDialog() {
	if s.state.Window == nil {
		return
	}
	s.mu.Lock()
	nativeBlocks := append([]commonrest.BlockedUserView(nil), s.lastNativeBlocks...)
	discordBlocks := append([]discord.RelationshipEntry(nil), s.lastDiscordBlocked...)
	s.mu.Unlock()

	seenDiscord := make(map[uint64]bool, len(nativeBlocks))
	listBox := container.NewVBox()
	var d *uicommon.ClosableDialog

	addRow := func(displayName, accountID string, discordUserID uint64, avatarURL, avatarPreset string) {
		avatar := uicommon.NewUnifiedAvatarWidget(s.avatars, discordUserID, avatarURL, avatarPreset, commonrest.PresenceStatusOffline, sidebarAvatarSize, sidebarStatusDotSize)
		name := widget.NewLabelWithStyle(displayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		name.Truncation = fyne.TextTruncateEllipsis
		unblockBtn := widget.NewButton(lang.LocalizeKey("launcher.discord_friends.action.unblock", "Unblock"), func() {
			dialog.ShowConfirm(
				lang.LocalizeKey("launcher.discord_friends.unblock_confirm_title", "Unblock User"),
				lang.LocalizeKey("launcher.discord_friends.unblock_confirm_message", "Unblock {{.Name}}?", map[string]any{"Name": displayName}),
				func(confirm bool) {
					if !confirm {
						return
					}
					if accountID != "" {
						fs := s.friendsService()
						if fs == nil {
							return
						}
						go func() {
							ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							defer cancel()
							err := fs.RemoveBlock(ctx, accountID)
							fyne.Do(func() {
								if err != nil {
									s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.unblock_failed", "Failed to unblock user.")))
									return
								}
								if d != nil {
									d.Hide()
								}
								s.Refresh()
							})
						}()
						return
					}
					ds := s.discordService()
					if ds == nil || discordUserID == 0 {
						return
					}
					ds.UnblockUser(discordUserID, func(err error) {
						fyne.Do(func() {
							if err != nil {
								s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.unblock_failed", "Failed to unblock user.")))
								return
							}
							if d != nil {
								d.Hide()
							}
							s.Refresh()
						})
					})
				},
				s.state.Window,
			)
		})
		listBox.Add(wrapFriendCard(container.NewBorder(nil, nil, avatar, unblockBtn, name)))
	}

	for _, nb := range nativeBlocks {
		did := friends.ParseDiscordUserID(nb.DiscordUserID)
		if did != 0 {
			seenDiscord[did] = true
		}
		addRow(nb.DisplayName, nb.AccountID, did, "", nb.AvatarPreset)
	}
	for _, db := range discordBlocks {
		if seenDiscord[db.UserID] {
			continue
		}
		addRow(db.DisplayName, "", db.UserID, db.AvatarURL, "")
	}

	if len(listBox.Objects) == 0 {
		empty := uitheme.NewSecondaryLabel(lang.LocalizeKey("launcher.discord_friends.blocked_empty", "No blocked users."))
		empty.Alignment = fyne.TextAlignCenter
		listBox.Add(container.NewPadded(empty))
	}

	d = uicommon.NewClosableDialog(
		lang.LocalizeKey("sidebar.action.blocked_title", "Blocked Users"),
		container.NewVScroll(listBox),
		s.state.Window,
	)
	d.Resize(fyne.NewSize(380, 420))
	d.Show()
}

func (s *FriendsSidebar) discordService() *discord.DiscordService {
	if s.state == nil || s.state.Core == nil {
		return nil
	}
	return s.state.Core.DiscordService
}

func (s *FriendsSidebar) friendsService() *friends.Service {
	if s.state == nil || s.state.Core == nil {
		return nil
	}
	return s.state.Core.Friends
}

func statusSubtitleForUnifiedFriend(entry friends.UnifiedFriend) string {
	if entry.InSameSession {
		return lang.LocalizeKey("launcher.discord_friends.in_same_session", "In Same Room")
	}
	status := strings.ToLower(strings.TrimSpace(entry.PresenceStatus))
	switch status {
	case commonrest.PresenceStatusInGame:
		return lang.LocalizeKey("discord.status.in_game", "In Game")
	case commonrest.PresenceStatusInLobby:
		if entry.MaxPlayers > 0 {
			return fmt.Sprintf("%s (%d/%d)", lang.LocalizeKey("discord.status.in_lobby", "In Lobby"), entry.PlayerCount, entry.MaxPlayers)
		}
		return lang.LocalizeKey("discord.status.in_lobby", "In Lobby")
	case commonrest.PresenceStatusInMenu:
		return lang.LocalizeKey("discord.status.in_main_menu", "In Main Menu")
	}
	if entry.PlayingModOfUs {
		if entry.ActivityDetails != "" {
			return entry.ActivityDetails
		}
		return lang.LocalizeKey("sidebar.status.playing_modofus", "Playing Mod of Us")
	}
	switch status {
	case commonrest.PresenceStatusOnline:
		return lang.LocalizeKey("sidebar.status.online", "Online")
	case "idle", "streaming":
		return lang.LocalizeKey("sidebar.status.idle", "Idle")
	case "dnd":
		return lang.LocalizeKey("sidebar.status.dnd", "Do Not Disturb")
	default:
		return lang.LocalizeKey("sidebar.status.offline", "Offline")
	}
}
