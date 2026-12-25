//go:build windows

package sidebar

import (
	"errors"
	"fmt"
	"sort"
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

	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

const (
	sidebarAvatarSize    = float32(34)
	sidebarStatusDotSize = float32(11)
	pendingPruneInterval = 15 * time.Second
)

// Callbacks connects the friends sidebar to launcher actions and room state.
type Callbacks struct {
	CanSendInvite       func() bool
	IsFriendInSameRoom  func(userID uint64) bool
	InSameRoomUserIDs   func() map[uint64]bool
	GetMyLobbyContext   func() (lobbyHash string, shareURL string)
	OnAcceptInvite      func(inviteID string)
	OnAcceptJoinRequest func(inviteID string)
	OnSendInvite        func(userID uint64, displayName string, onDone func(error))
	OnSendJoinRequest   func(userID uint64, displayName string, onDone func(error))
}

// FriendsSidebar is a permanently expanded right-hand friends panel (fixed 280px width).
type FriendsSidebar struct {
	state   *uicommon.State
	avatars *uicommon.DiscordAvatarCache
	cb      Callbacks

	pendingSubID int

	root             fyne.CanvasObject
	connectingView   fyne.CanvasObject
	loggedOutView    fyne.CanvasObject
	loggedInView     fyne.CanvasObject
	contentStack     *fyne.Container
	pendingContainer *fyne.Container
	pendingListBox   *fyne.Container
	searchEntry      *widget.Entry
	friendsBox       *fyne.Container
	friendsScroll    *container.Scroll
	friendsEmpty     *uitheme.SecondaryLabel

	activePopup *widget.PopUp

	mu             sync.Mutex
	closed         bool
	waitingReady   bool
	refreshSeq     uint64
	lastBlocked    []discord.RelationshipEntry
	relCbID        int
	readyCbID      int
	logoutCbID     int
	stopTickerOnce sync.Once
	stopTickerCh   chan struct{}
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
	s.registerInviteCallbacks()
	s.startExpiryTicker()
	s.Refresh()

	return s
}

func (s *FriendsSidebar) Object() fyne.CanvasObject {
	return s.root
}

func (s *FriendsSidebar) buildUI() {
	// Connecting / sign-in in progress view (no login button)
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

	// Logged-out view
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

	// Logged-in view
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
		nil, nil, nil,
		container.NewStack(s.friendsScroll, container.NewCenter(s.friendsEmpty)),
	)

	s.contentStack = container.NewStack(s.connectingView, s.loggedOutView, s.loggedInView)

	// Enforce fixed width of FriendsSidebarWidth (280px).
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

// Close unregisters Discord/invite callbacks and stops the expiry ticker.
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
	pendingSubID := s.pendingSubID
	s.relCbID = 0
	s.readyCbID = 0
	s.logoutCbID = 0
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

// Refresh reloads the sidebar state and Discord relationship snapshot.
func (s *FriendsSidebar) Refresh() {
	if s.isClosed() {
		return
	}
	s.renderPending()

	ds := s.discordService()
	if ds != nil && ds.IsConnecting() {
		s.loggedInView.Hide()
		s.loggedOutView.Hide()
		s.connectingView.Show()
		s.contentStack.Refresh()
		s.watchDiscordReady(ds)
		return
	}
	if ds == nil || !ds.IsLoggedIn() {
		s.connectingView.Hide()
		s.loggedInView.Hide()
		s.loggedOutView.Show()
		s.contentStack.Refresh()
		return
	}

	s.connectingView.Hide()
	s.loggedOutView.Hide()
	s.loggedInView.Show()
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
		var myLobbyHash, myShareURL string
		if s.cb.GetMyLobbyContext != nil {
			myLobbyHash, myShareURL = s.cb.GetMyLobbyContext()
		}
		var proxUsers map[uint64]bool
		if s.cb.InSameRoomUserIDs != nil {
			proxUsers = s.cb.InSameRoomUserIDs()
		}
		snap, err := ds.GetRelationshipsSnapshot(myLobbyHash, myShareURL)
		fyne.Do(func() {
			s.mu.Lock()
			stale := s.closed || mySeq != s.refreshSeq
			if !stale && err == nil {
				s.lastBlocked = snap.Blocked
			}
			s.mu.Unlock()
			if stale {
				return
			}
			if err != nil {
				if errors.Is(err, discord.ErrNotLoggedIn) {
					s.loggedInView.Hide()
					s.loggedOutView.Show()
					s.contentStack.Refresh()
				}
				return
			}
			s.renderSnapshot(snap, proxUsers, query)
		})
	}()
}

func (s *FriendsSidebar) renderSnapshot(snap discord.RelationshipsSnapshot, proxUsers map[uint64]bool, query string) {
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
		case f.Status.IsOnline():
			onlineElsewhere = append(onlineElsewhere, f)
		default:
			offline = append(offline, f)
		}
	}

	sortEntries := func(entries []discord.RelationshipEntry) {
		sort.Slice(entries, func(i, j int) bool {
			pI := uicommon.DiscordStatusPriority(entries[i].Status, entries[i].PlayingModOfUs, entries[i].CanJoin, entries[i].InSameSession)
			pJ := uicommon.DiscordStatusPriority(entries[j].Status, entries[j].PlayingModOfUs, entries[j].CanJoin, entries[j].InSameSession)
			if pI != pJ {
				return pI < pJ
			}
			return strings.ToLower(entries[i].DisplayName) < strings.ToLower(entries[j].DisplayName)
		})
	}
	sortEntries(playing)
	sortEntries(onlineElsewhere)
	sortEntries(offline)

	var incoming []discord.RelationshipEntry
	for _, req := range snap.Incoming {
		if query != "" && !strings.Contains(strings.ToLower(req.DisplayName), query) && !strings.Contains(strings.ToLower(req.Username), query) {
			continue
		}
		incoming = append(incoming, req)
	}
	var outgoing []discord.RelationshipEntry
	for _, req := range snap.Outgoing {
		if query != "" && !strings.Contains(strings.ToLower(req.DisplayName), query) && !strings.Contains(strings.ToLower(req.Username), query) {
			continue
		}
		outgoing = append(outgoing, req)
	}

	s.friendsBox.Objects = nil
	if len(playing) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_playing", "Online — Mod of Us"), len(playing)))
		for _, e := range playing {
			s.friendsBox.Add(s.buildFriendRow(e, false))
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
			s.friendsBox.Add(s.buildFriendRow(e, e.IsDiscordFriend))
		}
	}
	if len(offline) > 0 {
		s.friendsBox.Add(buildSectionHeader(lang.LocalizeKey("launcher.discord_friends.section_offline", "Offline"), len(offline)))
		for _, e := range offline {
			s.friendsBox.Add(s.buildFriendRow(e, false))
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

func (s *FriendsSidebar) buildFriendRow(entry discord.RelationshipEntry, showDiscordBadge bool) fyne.CanvasObject {
	avatar := uicommon.NewDiscordAvatarWidget(s.avatars, entry.UserID, entry.AvatarURL, entry.Status, sidebarAvatarSize, sidebarStatusDotSize)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis
	var nameRow fyne.CanvasObject = name
	if showDiscordBadge {
		nameRow = container.NewBorder(nil, nil, nil, uicommon.NewDiscordBadgeIcon(14), name)
	}

	subtitleText := statusSubtitleForEntry(entry)
	subtitle := uitheme.NewSecondaryLabel(subtitleText)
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
			s.showFriendPopup(entry, friendRowKindFriend, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showFriendContextMenu(entry, friendRowKindFriend, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

func (s *FriendsSidebar) buildIncomingRequestRow(entry discord.RelationshipEntry) fyne.CanvasObject {
	avatar := uicommon.NewDiscordAvatarWidget(s.avatars, entry.UserID, entry.AvatarURL, entry.Status, sidebarAvatarSize, sidebarStatusDotSize)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis

	uid := entry.UserID
	acceptBtn := widget.NewButtonWithIcon("", theme.ConfirmIcon(), func() {
		s.acceptFriendRequest(uid)
	})
	acceptBtn.Importance = widget.HighImportance
	rejectBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() {
		s.rejectFriendRequest(uid)
	})
	rejectBtn.Importance = widget.LowImportance

	rowContent := container.NewBorder(nil, nil, avatar, container.NewHBox(acceptBtn, rejectBtn), name)
	var tappable *uicommon.TappableContainer
	tappable = uicommon.NewTappableContainerWithSecondary(
		rowContent,
		func() {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(tappable)
			s.showFriendPopup(entry, friendRowKindIncoming, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showFriendContextMenu(entry, friendRowKindIncoming, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

func (s *FriendsSidebar) buildOutgoingRequestRow(entry discord.RelationshipEntry) fyne.CanvasObject {
	avatar := uicommon.NewDiscordAvatarWidget(s.avatars, entry.UserID, entry.AvatarURL, entry.Status, sidebarAvatarSize, sidebarStatusDotSize)

	name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	name.Wrapping = fyne.TextWrapOff
	name.Truncation = fyne.TextTruncateEllipsis

	rowContent := container.NewBorder(nil, nil, avatar, nil, name)
	var tappable *uicommon.TappableContainer
	tappable = uicommon.NewTappableContainerWithSecondary(
		rowContent,
		func() {
			pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(tappable)
			s.showFriendPopup(entry, friendRowKindOutgoing, pos)
		},
		func(ev *fyne.PointEvent) {
			s.showFriendContextMenu(entry, friendRowKindOutgoing, ev.AbsolutePosition)
		},
	)
	return wrapFriendCard(tappable)
}

type friendRowKind int

const (
	friendRowKindFriend friendRowKind = iota
	friendRowKindIncoming
	friendRowKindOutgoing
)

func (s *FriendsSidebar) showFriendContextMenu(entry discord.RelationshipEntry, kind friendRowKind, pos fyne.Position) {
	if s.state == nil || s.state.Window == nil {
		return
	}
	var items []*fyne.MenuItem
	switch kind {
	case friendRowKindFriend:
		if entry.CanJoin && !entry.InSameSession {
			joinItem := fyne.NewMenuItem(lang.LocalizeKey("sidebar.action.request_join", "Request to Join"), func() {
				s.triggerJoinRequest(entry)
			})
			joinItem.Icon = uicommon.DiscordClydeBlurpleResource()
			items = append(items, joinItem)
		}
		if !entry.InSameSession {
			inviteItem := fyne.NewMenuItem(lang.LocalizeKey("sidebar.action.invite_discord", "Invite on Discord"), func() {
				s.triggerSendInvite(entry)
			})
			inviteItem.Icon = uicommon.DiscordClydeBlurpleResource()
			inviteItem.Disabled = !s.canSendInvite()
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
				s.confirmBlockUser(entry)
			}),
		)
	case friendRowKindIncoming:
		items = append(items,
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.accept", "Accept"), func() {
				s.acceptFriendRequest(entry.UserID)
			}),
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.reject", "Reject"), func() {
				s.rejectFriendRequest(entry.UserID)
			}),
			fyne.NewMenuItemSeparator(),
			fyne.NewMenuItem(lang.LocalizeKey("launcher.discord_friends.action.block", "Block"), func() {
				s.confirmBlockUser(entry)
			}),
		)
	case friendRowKindOutgoing:
		items = append(items,
			fyne.NewMenuItem(lang.LocalizeKey("sidebar.action.cancel_request", "Cancel Request"), func() {
				s.cancelFriendRequest(entry.UserID)
			}),
		)
	}
	if len(items) == 0 {
		return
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

func (s *FriendsSidebar) isInSameRoom(userID uint64) bool {
	if s.cb.IsFriendInSameRoom == nil {
		return false
	}
	return s.cb.IsFriendInSameRoom(userID)
}

func (s *FriendsSidebar) triggerJoinRequest(entry discord.RelationshipEntry) {
	if s.cb.OnSendJoinRequest == nil {
		return
	}
	s.cb.OnSendJoinRequest(entry.UserID, entry.DisplayName, func(err error) {
		if err != nil {
			fyne.Do(s.Refresh)
		}
	})
}

func (s *FriendsSidebar) triggerSendInvite(entry discord.RelationshipEntry) {
	if s.cb.OnSendInvite == nil {
		return
	}
	if !s.canSendInvite() || s.isInSameRoom(entry.UserID) {
		s.Refresh()
		return
	}
	s.cb.OnSendInvite(entry.UserID, entry.DisplayName, func(_ error) {
		fyne.Do(s.Refresh)
	})
}

func (s *FriendsSidebar) acceptFriendRequest(userID uint64) {
	ds := s.discordService()
	if ds == nil {
		return
	}
	ds.AcceptFriendRequest(userID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) rejectFriendRequest(userID uint64) {
	ds := s.discordService()
	if ds == nil {
		return
	}
	ds.RejectFriendRequest(userID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) cancelFriendRequest(userID uint64) {
	ds := s.discordService()
	if ds == nil {
		return
	}
	ds.CancelFriendRequest(userID, func(err error) {
		fyne.Do(func() {
			if err != nil {
				s.state.ShowErrorDialog(errors.New(lang.LocalizeKey("launcher.discord_friends.request_action_failed", "Failed to update friend request.")))
				return
			}
			s.Refresh()
		})
	})
}

func (s *FriendsSidebar) confirmRemoveFriend(entry discord.RelationshipEntry) {
	ds := s.discordService()
	if ds == nil || s.state.Window == nil {
		return
	}
	dialog.ShowConfirm(
		lang.LocalizeKey("launcher.discord_friends.remove_confirm_title", "Remove Friend"),
		lang.LocalizeKey("launcher.discord_friends.remove_confirm_message", "Remove {{.Name}} from your friends list?", map[string]any{"Name": entry.DisplayName}),
		func(confirm bool) {
			if !confirm {
				return
			}
			ds.RemoveFriend(entry.UserID, func(err error) {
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

func (s *FriendsSidebar) confirmBlockUser(entry discord.RelationshipEntry) {
	ds := s.discordService()
	if ds == nil || s.state.Window == nil {
		return
	}
	dialog.ShowConfirm(
		lang.LocalizeKey("launcher.discord_friends.block_confirm_title", "Block User"),
		lang.LocalizeKey("launcher.discord_friends.block_confirm_message", "Block {{.Name}}? This removes any friendship and mutes each other in voice chat.", map[string]any{"Name": entry.DisplayName}),
		func(confirm bool) {
			if !confirm {
				return
			}
			ds.BlockUser(entry.UserID, func(err error) {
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

func (s *FriendsSidebar) showAddFriendDialog() {
	ds := s.discordService()
	if ds == nil || !ds.IsLoggedIn() || s.state.Window == nil {
		return
	}
	usernameEntry := widget.NewEntry()
	usernameEntry.SetPlaceHolder(lang.LocalizeKey("launcher.discord_friends.add_placeholder", "Enter Discord username..."))

	d := dialog.NewCustomConfirm(
		lang.LocalizeKey("sidebar.action.add_friend_title", "Add Friend"),
		lang.LocalizeKey("launcher.discord_friends.action.add", "Send Request"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		container.NewVBox(usernameEntry),
		func(send bool) {
			if !send {
				return
			}
			username := strings.TrimSpace(usernameEntry.Text)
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
							msg = lang.LocalizeKey("launcher.discord_friends.error.request_failed", "Failed to send friend request.")
						}
						s.state.ShowErrorDialog(errors.New(msg))
						return
					}
					s.state.ShowInfoDialog(
						lang.LocalizeKey("launcher.discord_friends.request_sent_title", "Friend Request Sent"),
						lang.LocalizeKey("launcher.discord_friends.request_sent_message", "Sent a friend request to {{.Name}}.", map[string]any{"Name": username}),
					)
					s.Refresh()
				})
			})
		},
		s.state.Window,
	)
	d.Resize(fyne.NewSize(360, 160))
	d.Show()
}

func (s *FriendsSidebar) showBlockedUsersDialog() {
	ds := s.discordService()
	if ds == nil || !ds.IsLoggedIn() || s.state.Window == nil {
		return
	}
	s.mu.Lock()
	blocked := append([]discord.RelationshipEntry(nil), s.lastBlocked...)
	s.mu.Unlock()

	listBox := container.NewVBox()
	var d *dialog.CustomDialog
	rebuild := func(items []discord.RelationshipEntry) {
		listBox.Objects = nil
		if len(items) == 0 {
			empty := uitheme.NewSecondaryLabel(lang.LocalizeKey("launcher.discord_friends.blocked_empty", "No blocked users."))
			empty.Alignment = fyne.TextAlignCenter
			listBox.Add(container.NewPadded(empty))
		} else {
			for _, e := range items {
				entry := e
				avatar := uicommon.NewDiscordAvatarWidget(s.avatars, entry.UserID, entry.AvatarURL, entry.Status, sidebarAvatarSize, sidebarStatusDotSize)
				name := widget.NewLabelWithStyle(entry.DisplayName, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
				name.Truncation = fyne.TextTruncateEllipsis
				unblockBtn := widget.NewButton(lang.LocalizeKey("launcher.discord_friends.action.unblock", "Unblock"), func() {
					dialog.ShowConfirm(
						lang.LocalizeKey("launcher.discord_friends.unblock_confirm_title", "Unblock User"),
						lang.LocalizeKey("launcher.discord_friends.unblock_confirm_message", "Unblock {{.Name}}?", map[string]any{"Name": entry.DisplayName}),
						func(confirm bool) {
							if !confirm {
								return
							}
							ds.UnblockUser(entry.UserID, func(err error) {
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
		}
		listBox.Refresh()
	}
	rebuild(blocked)

	d = dialog.NewCustom(
		lang.LocalizeKey("sidebar.action.blocked_title", "Blocked Users"),
		lang.LocalizeKey("common.close", "Close"),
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

func statusSubtitleForEntry(entry discord.RelationshipEntry) string {
	if entry.InSameSession {
		return lang.LocalizeKey("launcher.discord_friends.in_same_session", "In Same Room")
	}
	if entry.PlayingModOfUs {
		if entry.ActivityDetails != "" {
			return entry.ActivityDetails
		}
		return lang.LocalizeKey("sidebar.status.playing_modofus", "Playing Mod of Us")
	}
	switch entry.Status {
	case discord.PresenceOnline:
		return lang.LocalizeKey("sidebar.status.online", "Online")
	case discord.PresenceIdle, discord.PresenceStreaming:
		return lang.LocalizeKey("sidebar.status.idle", "Idle")
	case discord.PresenceDnd:
		return lang.LocalizeKey("sidebar.status.dnd", "Do Not Disturb")
	default:
		return lang.LocalizeKey("sidebar.status.offline", "Offline")
	}
}
