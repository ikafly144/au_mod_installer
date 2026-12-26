package friends

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	defaultBackoffInitial = 1 * time.Second
	defaultBackoffMax     = 30 * time.Second
	defaultSyncReqTimeout = 10 * time.Second
)

// Option configures a Service.
type Option func(*Service)

// WithCallbacks sets initial event callbacks.
func WithCallbacks(cb EventCallbacks) Option {
	return func(s *Service) {
		s.callbacks = cb
	}
}

// WithBlocksUpdatedCallback sets a callback fired whenever native blocks change.
func WithBlocksUpdatedCallback(cb func([]commonrest.BlockedUserView)) Option {
	return func(s *Service) {
		s.onBlocksUpdated = cb
	}
}

// WithBackoff overrides SSE reconnect backoff bounds (primarily for tests).
func WithBackoff(initial, max time.Duration) Option {
	return func(s *Service) {
		if initial > 0 {
			s.backoffInitial = initial
		}
		if max > 0 {
			s.backoffMax = max
		}
	}
}

// Service caches native Mod of Us profile, friends, requests, blocks, and recent players,
// keeping them synchronized via /api/v3/me/events SSE with automatic reconnect.
type Service struct {
	backend Backend

	mu              sync.RWMutex
	profile         *commonrest.UserProfileView
	friends         []commonrest.FriendView
	incoming        []commonrest.FriendRequestView
	outgoing        []commonrest.FriendRequestView
	blocks          []commonrest.BlockedUserView
	recentPlayers   []commonrest.RecentPlayerView
	connected       bool
	callbacks       EventCallbacks
	onBlocksUpdated func([]commonrest.BlockedUserView)
	stateListeners  map[int]func()
	nextListenerID  int

	backoffInitial time.Duration
	backoffMax     time.Duration
}

// NewService constructs a native friends service backed by the given REST backend.
func NewService(backend Backend, opts ...Option) *Service {
	s := &Service{
		backend:        backend,
		backoffInitial: defaultBackoffInitial,
		backoffMax:     defaultBackoffMax,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// SetCallbacks replaces the UI-facing event callbacks.
func (s *Service) SetCallbacks(cb EventCallbacks) {
	s.mu.Lock()
	s.callbacks = cb
	s.mu.Unlock()
}

// SetOnBlocksUpdated sets the hook invoked whenever the native block list changes.
func (s *Service) SetOnBlocksUpdated(cb func([]commonrest.BlockedUserView)) {
	s.mu.Lock()
	s.onBlocksUpdated = cb
	s.mu.Unlock()
}

// AddStateChangedListener registers a listener invoked on cached state changes
// (without replacing EventCallbacks).
func (s *Service) AddStateChangedListener(cb func()) int {
	if s == nil || cb == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stateListeners == nil {
		s.stateListeners = make(map[int]func())
	}
	s.nextListenerID++
	id := s.nextListenerID
	s.stateListeners[id] = cb
	return id
}

// RemoveStateChangedListener removes a previously registered state listener.
func (s *Service) RemoveStateChangedListener(id int) {
	if s == nil || id == 0 {
		return
	}
	s.mu.Lock()
	delete(s.stateListeners, id)
	s.mu.Unlock()
}

func (s *Service) snapshotStateListenersLocked() (func(), []func()) {
	cb := s.callbacks.OnStateChanged
	if len(s.stateListeners) == 0 {
		return cb, nil
	}
	listeners := make([]func(), 0, len(s.stateListeners))
	for _, fn := range s.stateListeners {
		if fn != nil {
			listeners = append(listeners, fn)
		}
	}
	return cb, listeners
}

func fireStateListeners(cb func(), listeners []func()) {
	if cb != nil {
		cb()
	}
	for _, fn := range listeners {
		fn()
	}
}

// Start runs an initial RefreshAll and then maintains an auto-reconnecting SSE subscription
// until ctx is canceled.
func (s *Service) Start(ctx context.Context) {
	if s == nil || s.backend == nil {
		return
	}
	go func() {
		backoff := s.backoffInitial
		for {
			if ctx.Err() != nil {
				s.setConnected(false)
				return
			}
			reqCtx, cancel := context.WithTimeout(ctx, defaultSyncReqTimeout)
			if err := s.RefreshAll(reqCtx); err != nil && ctx.Err() == nil {
				slog.Warn("Failed to refresh native friends state", "error", err)
			}
			cancel()

			if ctx.Err() != nil {
				s.setConnected(false)
				return
			}

			err := s.backend.SubscribeUserEvents(ctx, func(ev commonrest.UserEvent) {
				if ev.Type == commonrest.UserEventConnected {
					backoff = s.backoffInitial
				}
				s.handleUserEvent(ev)
			})
			s.setConnected(false)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Debug("User events SSE disconnected; reconnecting", "error", err, "backoff", backoff)
			}

			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff *= 2
			if backoff > s.backoffMax {
				backoff = s.backoffMax
			}
		}
	}()
}

func (s *Service) setConnected(connected bool) {
	s.mu.Lock()
	changed := s.connected != connected
	s.connected = connected
	var cb func()
	var listeners []func()
	if changed {
		cb, listeners = s.snapshotStateListenersLocked()
	}
	s.mu.Unlock()
	if changed {
		fireStateListeners(cb, listeners)
	}
}

func (s *Service) handleUserEvent(ev commonrest.UserEvent) {
	var stateChanged bool
	var onState func()
	var stateListeners []func()
	var onInvite func(commonrest.RoomInvitePayload)
	var onJoinReq func(commonrest.RoomJoinRequestPayload)
	var onJoinApproved func(commonrest.RoomJoinRequestPayload)

	s.mu.Lock()
	onInvite = s.callbacks.OnRoomInviteReceived
	onJoinReq = s.callbacks.OnRoomJoinRequestReceived
	onJoinApproved = s.callbacks.OnRoomJoinApproved

	switch ev.Type {
	case commonrest.UserEventConnected:
		if !s.connected {
			s.connected = true
			stateChanged = true
		}

	case commonrest.UserEventFriendPresence:
		if ev.Presence != nil && ev.Presence.AccountID != "" {
			pres := ev.Presence.Presence
			for i := range s.friends {
				if s.friends[i].AccountID == ev.Presence.AccountID {
					s.friends[i].Presence = &pres
					stateChanged = true
					break
				}
			}
		}

	case commonrest.UserEventFriendRequestReceived:
		if ev.FriendRequest != nil && ev.FriendRequest.ID != "" {
			s.upsertIncomingLocked(*ev.FriendRequest)
			stateChanged = true
		}

	case commonrest.UserEventFriendRequestAccepted:
		if ev.Friend != nil && ev.Friend.AccountID != "" {
			s.upsertFriendLocked(*ev.Friend)
			s.incoming = slices.DeleteFunc(s.incoming, func(r commonrest.FriendRequestView) bool {
				return r.FromAccountID == ev.Friend.AccountID
			})
			s.outgoing = slices.DeleteFunc(s.outgoing, func(r commonrest.FriendRequestView) bool {
				return r.ToAccountID == ev.Friend.AccountID
			})
			stateChanged = true
		}

	case commonrest.UserEventFriendRemoved:
		if ev.AccountID != "" {
			before := len(s.friends)
			s.friends = slices.DeleteFunc(s.friends, func(f commonrest.FriendView) bool {
				return f.AccountID == ev.AccountID
			})
			if len(s.friends) != before {
				stateChanged = true
			}
		}
	}
	if stateChanged {
		onState, stateListeners = s.snapshotStateListenersLocked()
	}
	s.mu.Unlock()

	if stateChanged {
		fireStateListeners(onState, stateListeners)
	}
	switch ev.Type {
	case commonrest.UserEventRoomInviteReceived:
		if ev.RoomInvite != nil && onInvite != nil {
			onInvite(*ev.RoomInvite)
		}
	case commonrest.UserEventRoomJoinRequestReceived:
		if ev.RoomJoinReq != nil && onJoinReq != nil {
			onJoinReq(*ev.RoomJoinReq)
		}
	case commonrest.UserEventRoomJoinApproved:
		if ev.RoomJoinReq != nil && onJoinApproved != nil {
			onJoinApproved(*ev.RoomJoinReq)
		}
	}
}

func (s *Service) upsertFriendLocked(f commonrest.FriendView) {
	for i := range s.friends {
		if s.friends[i].AccountID == f.AccountID {
			s.friends[i] = f
			return
		}
	}
	s.friends = append(s.friends, f)
}

func (s *Service) upsertIncomingLocked(req commonrest.FriendRequestView) {
	for i := range s.incoming {
		if s.incoming[i].ID == req.ID {
			s.incoming[i] = req
			return
		}
	}
	s.incoming = append(s.incoming, req)
}

func (s *Service) upsertOutgoingLocked(req commonrest.FriendRequestView) {
	for i := range s.outgoing {
		if s.outgoing[i].ID == req.ID {
			s.outgoing[i] = req
			return
		}
	}
	s.outgoing = append(s.outgoing, req)
}

func (s *Service) notifyBlocks(blocks []commonrest.BlockedUserView) {
	s.mu.RLock()
	hook := s.onBlocksUpdated
	cb := s.callbacks.OnBlocksUpdated
	s.mu.RUnlock()
	if hook != nil {
		hook(slices.Clone(blocks))
	}
	if cb != nil {
		cb(slices.Clone(blocks))
	}
}

func (s *Service) notifyState() {
	s.mu.RLock()
	cb, listeners := s.snapshotStateListenersLocked()
	s.mu.RUnlock()
	fireStateListeners(cb, listeners)
}

// Snapshot returns a defensive copy of all cached state.
func (s *Service) Snapshot() UnifiedSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var prof *commonrest.UserProfileView
	if s.profile != nil {
		cp := *s.profile
		prof = &cp
	}
	return UnifiedSnapshot{
		Profile:       prof,
		Friends:       slices.Clone(s.friends),
		Incoming:      slices.Clone(s.incoming),
		Outgoing:      slices.Clone(s.outgoing),
		Blocks:        slices.Clone(s.blocks),
		RecentPlayers: slices.Clone(s.recentPlayers),
		Connected:     s.connected,
	}
}

// Profile returns a copy of the cached user profile, or nil if not loaded yet.
func (s *Service) Profile() *commonrest.UserProfileView {
	return s.Snapshot().Profile
}

// Friends returns a copy of cached native friends.
func (s *Service) Friends() []commonrest.FriendView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.friends)
}

// Requests returns copies of cached incoming and outgoing friend requests.
func (s *Service) Requests() (incoming, outgoing []commonrest.FriendRequestView) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.incoming), slices.Clone(s.outgoing)
}

// Blocks returns a copy of cached native blocks.
func (s *Service) Blocks() []commonrest.BlockedUserView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.blocks)
}

// RecentPlayers returns a copy of cached recent co-players.
func (s *Service) RecentPlayers() []commonrest.RecentPlayerView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.recentPlayers)
}

// IsConnected reports whether the /api/v3/me/events SSE stream is currently connected.
func (s *Service) IsConnected() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.connected
}

// RefreshAll fetches profile, friends, requests, blocks, and recent players from the server.
func (s *Service) RefreshAll(ctx context.Context) error {
	var (
		profile *commonrest.UserProfileView
		friends *commonrest.FriendsListResponse
		reqs    *commonrest.FriendRequestsListResponse
		blocks  *commonrest.BlocksListResponse
		recent  *commonrest.RecentPlayersResponse
		errProf error
		errFr   error
		errReq  error
		errBlk  error
		errRec  error
	)

	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		profile, errProf = s.backend.GetMyProfile(ctx)
	}()
	go func() {
		defer wg.Done()
		friends, errFr = s.backend.ListFriends(ctx)
	}()
	go func() {
		defer wg.Done()
		reqs, errReq = s.backend.ListFriendRequests(ctx)
	}()
	go func() {
		defer wg.Done()
		blocks, errBlk = s.backend.ListBlocks(ctx)
	}()
	go func() {
		defer wg.Done()
		recent, errRec = s.backend.ListRecentPlayers(ctx)
	}()
	wg.Wait()

	var blocksCopy []commonrest.BlockedUserView
	blocksUpdated := false

	s.mu.Lock()
	if errProf == nil && profile != nil {
		cp := *profile
		s.profile = &cp
	}
	if errFr == nil && friends != nil {
		s.friends = slices.Clone(friends.Friends)
	}
	if errReq == nil && reqs != nil {
		s.incoming = slices.Clone(reqs.Incoming)
		s.outgoing = slices.Clone(reqs.Outgoing)
	}
	if errBlk == nil && blocks != nil {
		s.blocks = slices.Clone(blocks.Blocks)
		blocksCopy = slices.Clone(s.blocks)
		blocksUpdated = true
	}
	if errRec == nil && recent != nil {
		s.recentPlayers = slices.Clone(recent.Players)
	}
	s.mu.Unlock()

	if blocksUpdated {
		s.notifyBlocks(blocksCopy)
	}
	s.notifyState()

	for _, err := range []error{errProf, errFr, errReq, errBlk, errRec} {
		if err != nil {
			return err
		}
	}
	return nil
}

// RefreshRecentPlayers refreshes the recent co-players cache.
func (s *Service) RefreshRecentPlayers(ctx context.Context) ([]commonrest.RecentPlayerView, error) {
	res, err := s.backend.ListRecentPlayers(ctx)
	if err != nil {
		return nil, err
	}
	var players []commonrest.RecentPlayerView
	if res != nil {
		players = slices.Clone(res.Players)
	}
	s.mu.Lock()
	s.recentPlayers = players
	s.mu.Unlock()
	s.notifyState()
	return slices.Clone(players), nil
}

// UpdateProfile updates the local user's profile and updates the cached copy.
func (s *Service) UpdateProfile(ctx context.Context, req commonrest.UpdateProfileRequest) (*commonrest.UserProfileView, error) {
	prof, err := s.backend.UpdateMyProfile(ctx, req)
	if err != nil {
		return nil, err
	}
	if prof != nil {
		cp := *prof
		s.mu.Lock()
		s.profile = &cp
		s.mu.Unlock()
		s.notifyState()
	}
	return prof, nil
}

// RotateFriendCode rotates the local user's friend code and updates the cached profile.
func (s *Service) RotateFriendCode(ctx context.Context) (*commonrest.RotateFriendCodeResponse, error) {
	res, err := s.backend.RotateFriendCode(ctx)
	if err != nil {
		return nil, err
	}
	if res != nil {
		s.mu.Lock()
		if s.profile != nil {
			s.profile.FriendCode = res.FriendCode
			s.profile.UpdatedAt = res.UpdatedAt
		}
		s.mu.Unlock()
		s.notifyState()
	}
	return res, nil
}

// UpdatePresence sends a presence update to the server.
func (s *Service) UpdatePresence(ctx context.Context, req commonrest.UpdatePresenceRequest) (*commonrest.PresenceState, error) {
	return s.backend.UpdateMyPresence(ctx, req)
}

// RemoveFriend removes a native friend and updates the cache.
func (s *Service) RemoveFriend(ctx context.Context, accountID string) error {
	if err := s.backend.RemoveFriend(ctx, accountID); err != nil {
		return err
	}
	s.mu.Lock()
	s.friends = slices.DeleteFunc(s.friends, func(f commonrest.FriendView) bool {
		return f.AccountID == accountID
	})
	s.mu.Unlock()
	s.notifyState()
	return nil
}

// SendFriendRequest creates a friend request by friend code or account ID.
// If the server auto-accepts (mutual request), RefreshAll updates the friends list.
func (s *Service) SendFriendRequest(ctx context.Context, req commonrest.CreateFriendRequest) (*commonrest.FriendRequestView, error) {
	res, err := s.backend.SendFriendRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if res != nil && res.Status == commonrest.FriendRequestAccepted {
		_ = s.RefreshAll(ctx)
		return res, nil
	}
	if res != nil && res.ID != "" {
		s.mu.Lock()
		s.upsertOutgoingLocked(*res)
		s.mu.Unlock()
		s.notifyState()
	}
	return res, nil
}

// AcceptFriendRequest accepts an incoming request and moves the user into friends.
func (s *Service) AcceptFriendRequest(ctx context.Context, requestID string) (*commonrest.FriendView, error) {
	friend, err := s.backend.AcceptFriendRequest(ctx, requestID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.incoming = slices.DeleteFunc(s.incoming, func(r commonrest.FriendRequestView) bool {
		return r.ID == requestID
	})
	if friend != nil && friend.AccountID != "" {
		s.upsertFriendLocked(*friend)
	}
	s.mu.Unlock()
	s.notifyState()
	return friend, nil
}

// DeclineFriendRequest declines an incoming request.
func (s *Service) DeclineFriendRequest(ctx context.Context, requestID string) error {
	if err := s.backend.DeclineFriendRequest(ctx, requestID); err != nil {
		return err
	}
	s.mu.Lock()
	s.incoming = slices.DeleteFunc(s.incoming, func(r commonrest.FriendRequestView) bool {
		return r.ID == requestID
	})
	s.mu.Unlock()
	s.notifyState()
	return nil
}

// CancelFriendRequest cancels an outgoing request.
func (s *Service) CancelFriendRequest(ctx context.Context, requestID string) error {
	if err := s.backend.CancelFriendRequest(ctx, requestID); err != nil {
		return err
	}
	s.mu.Lock()
	s.outgoing = slices.DeleteFunc(s.outgoing, func(r commonrest.FriendRequestView) bool {
		return r.ID == requestID
	})
	s.mu.Unlock()
	s.notifyState()
	return nil
}

// AddBlock blocks a user, refreshes blocks/friends/requests, and notifies block listeners.
func (s *Service) AddBlock(ctx context.Context, accountID string) error {
	if err := s.backend.AddBlock(ctx, accountID); err != nil {
		return err
	}
	if err := s.RefreshAll(ctx); err != nil {
		s.mu.Lock()
		s.friends = slices.DeleteFunc(s.friends, func(f commonrest.FriendView) bool {
			return f.AccountID == accountID
		})
		s.mu.Unlock()
		s.notifyState()
	}
	return nil
}

// RemoveBlock unblocks a user and refreshes the block list.
func (s *Service) RemoveBlock(ctx context.Context, accountID string) error {
	if err := s.backend.RemoveBlock(ctx, accountID); err != nil {
		return err
	}
	blocks, err := s.backend.ListBlocks(ctx)
	var copyBlocks []commonrest.BlockedUserView
	s.mu.Lock()
	if err == nil && blocks != nil {
		s.blocks = slices.Clone(blocks.Blocks)
	} else {
		s.blocks = slices.DeleteFunc(s.blocks, func(b commonrest.BlockedUserView) bool {
			return b.AccountID == accountID
		})
	}
	copyBlocks = slices.Clone(s.blocks)
	s.mu.Unlock()
	s.notifyBlocks(copyBlocks)
	s.notifyState()
	return nil
}

// SendRoomInvite sends a native room invite.
func (s *Service) SendRoomInvite(ctx context.Context, roomID string, targetAccountID string) error {
	return s.backend.SendRoomInvite(ctx, roomID, targetAccountID)
}

// SendRoomJoinRequest sends a native room join request (auto-approved when room is public).
func (s *Service) SendRoomJoinRequest(ctx context.Context, roomID string) (*commonrest.RoomJoinRequestResponse, error) {
	return s.backend.SendRoomJoinRequest(ctx, roomID)
}

// ReplyRoomJoinRequest approves or declines a pending native room join request.
func (s *Service) ReplyRoomJoinRequest(ctx context.Context, roomID string, requesterAccountID string, approve bool) error {
	return s.backend.ReplyRoomJoinRequest(ctx, roomID, requesterAccountID, approve)
}
