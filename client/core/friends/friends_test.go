package friends

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

type fakeBlockProvider struct {
	mu        sync.Mutex
	ids       []uint64
	listeners map[int]func()
	nextID    int
}

func (f *fakeBlockProvider) BlockedUserIDs() []uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]uint64, len(f.ids))
	copy(out, f.ids)
	return out
}

func (f *fakeBlockProvider) AddBlockListChangedCallback(cb func()) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listeners == nil {
		f.listeners = make(map[int]func())
	}
	f.nextID++
	f.listeners[f.nextID] = cb
	return f.nextID
}

func (f *fakeBlockProvider) RemoveBlockListChangedCallback(id int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.listeners, id)
}

func (f *fakeBlockProvider) setIDs(ids []uint64) {
	f.mu.Lock()
	f.ids = ids
	cbs := make([]func(), 0, len(f.listeners))
	for _, cb := range f.listeners {
		cbs = append(cbs, cb)
	}
	f.mu.Unlock()
	for _, cb := range cbs {
		cb()
	}
}

func TestMergeFriends_DeduplicationBlocksAndSort(t *testing.T) {
	native := []commonrest.FriendView{
		{
			AccountID:     "acc-linked",
			DisplayName:   "LinkedNative",
			AvatarPreset:  "crewmate_blue",
			DiscordUserID: "100",
			Presence: &commonrest.PresenceState{
				Status:      commonrest.PresenceStatusInLobby,
				RoomID:      "r-1",
				Joinable:    true,
				ProfileName: "TOR",
			},
		},
		{
			AccountID:    "acc-offline",
			DisplayName:  "OfflineNative",
			AvatarPreset: "crewmate_red",
			Presence:     &commonrest.PresenceState{Status: commonrest.PresenceStatusOffline},
		},
		{
			AccountID:     "acc-blocked",
			DisplayName:   "BlockedNative",
			DiscordUserID: "300",
		},
		{
			AccountID:     "acc-disc-blocked",
			DisplayName:   "BlockedViaDiscord",
			DiscordUserID: "400",
		},
	}
	discord := []DiscordFriendInput{
		{
			UserID:          100,
			DisplayName:     "LinkedDiscord",
			Username:        "linked_u",
			AvatarURL:       "https://cdn.example/100.png",
			Status:          "online",
			IsDiscordFriend: true,
			InSameSession:   true,
		},
		{
			UserID:          200,
			DisplayName:     "DiscordOnly",
			Username:        "disc_only",
			Status:          "online",
			IsDiscordFriend: true,
		},
		{
			UserID:      400,
			DisplayName: "DiscordBlocked",
			Status:      "online",
		},
	}
	blocks := []commonrest.BlockedUserView{
		{AccountID: "acc-blocked", DiscordUserID: "300"},
	}
	discordBlocked := []uint64{400}

	got := MergeFriends(native, discord, blocks, discordBlocked)
	require.Len(t, got, 3)

	assert.Equal(t, "acc-linked", got[0].AccountID)
	assert.Equal(t, SourceBoth, got[0].Source)
	assert.Equal(t, RouteNative, got[0].ActionRoute)
	assert.Equal(t, "LinkedNative", got[0].DisplayName)
	assert.Equal(t, "linked_u", got[0].Username)
	assert.Equal(t, "https://cdn.example/100.png", got[0].AvatarURL)
	assert.True(t, got[0].InSameSession)
	assert.True(t, got[0].CanJoin)
	assert.True(t, got[0].PlayingModOfUs)
	assert.Equal(t, "r-1", got[0].RoomID)

	assert.Equal(t, uint64(200), got[1].DiscordUserID)
	assert.Equal(t, SourceDiscord, got[1].Source)
	assert.Equal(t, RouteDiscord, got[1].ActionRoute)

	assert.Equal(t, "acc-offline", got[2].AccountID)
	assert.Equal(t, SourceModOfUs, got[2].Source)
	assert.Equal(t, RouteNative, got[2].ActionRoute)
}

func TestMergeRequests_FiltersBlocksAndSorts(t *testing.T) {
	now := time.Now()
	in, out := MergeRequests(
		[]commonrest.FriendRequestView{
			{ID: "r1", FromAccountID: "a1", DisplayName: "Older", CreatedAt: now.Add(-time.Hour)},
			{ID: "r2", FromAccountID: "a2", DisplayName: "Newer", CreatedAt: now},
			{ID: "r3", FromAccountID: "blocked-acc", DisplayName: "Blocked", CreatedAt: now.Add(time.Minute)},
		},
		[]commonrest.FriendRequestView{
			{ID: "o1", ToAccountID: "a3", DisplayName: "Out1", CreatedAt: now},
		},
		[]DiscordFriendInput{
			{UserID: 55, DisplayName: "DiscIn"},
			{UserID: 66, DisplayName: "DiscBlocked"},
		},
		[]DiscordFriendInput{
			{UserID: 77, DisplayName: "DiscOut"},
		},
		[]commonrest.BlockedUserView{{AccountID: "blocked-acc"}},
		[]uint64{66},
	)
	require.Len(t, in, 3)
	assert.Equal(t, "r2", in[0].RequestID)
	assert.Equal(t, "r1", in[1].RequestID)
	assert.Equal(t, uint64(55), in[2].DiscordUserID)

	require.Len(t, out, 2)
	assert.Equal(t, "o1", out[0].RequestID)
	assert.Equal(t, uint64(77), out[1].DiscordUserID)
}

func TestCompositeBlockListProvider_UnionAndNotify(t *testing.T) {
	fp := &fakeBlockProvider{ids: []uint64{30, 10}}
	cp := NewCompositeBlockListProvider(fp)
	defer cp.Close()

	var changes atomic.Int32
	id := cp.AddBlockListChangedCallback(func() {
		changes.Add(1)
	})

	assert.Equal(t, []uint64{10, 30}, cp.BlockedUserIDs())

	cp.SetNativeBlocks([]commonrest.BlockedUserView{
		{AccountID: "b1", DiscordUserID: "20"},
		{AccountID: "b2", DiscordUserID: "10"},
		{AccountID: "b3", DiscordUserID: ""},
	})
	assert.Equal(t, []uint64{10, 20, 30}, cp.BlockedUserIDs())
	assert.Equal(t, int32(1), changes.Load())

	// Identical set should not notify again
	cp.SetNativeBlocks([]commonrest.BlockedUserView{
		{AccountID: "b2", DiscordUserID: "10"},
		{AccountID: "b1", DiscordUserID: "20"},
	})
	assert.Equal(t, int32(1), changes.Load())

	fp.setIDs([]uint64{40})
	assert.Equal(t, []uint64{10, 20, 40}, cp.BlockedUserIDs())
	assert.Equal(t, int32(2), changes.Load())

	cp.RemoveBlockListChangedCallback(id)
	cp.SetNativeBlocks(nil)
	assert.Equal(t, int32(2), changes.Load())
	assert.Equal(t, []uint64{40}, cp.BlockedUserIDs())
}

type mockBackend struct {
	mu           sync.Mutex
	profile      *commonrest.UserProfileView
	friends      []commonrest.FriendView
	incoming     []commonrest.FriendRequestView
	outgoing     []commonrest.FriendRequestView
	blocks       []commonrest.BlockedUserView
	recent       []commonrest.RecentPlayerView
	subCalls     atomic.Int32
	subHandler   func(context.Context, func(commonrest.UserEvent)) error
	refreshCount atomic.Int32
}

func (m *mockBackend) GetMyProfile(context.Context) (*commonrest.UserProfileView, error) {
	m.refreshCount.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.profile == nil {
		return nil, nil
	}
	cp := *m.profile
	return &cp, nil
}
func (m *mockBackend) UpdateMyProfile(_ context.Context, req commonrest.UpdateProfileRequest) (*commonrest.UserProfileView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.DisplayName != nil {
		m.profile.DisplayName = *req.DisplayName
	}
	cp := *m.profile
	return &cp, nil
}
func (m *mockBackend) RotateFriendCode(context.Context) (*commonrest.RotateFriendCodeResponse, error) {
	return &commonrest.RotateFriendCodeResponse{FriendCode: "NEWCODE1", UpdatedAt: time.Now()}, nil
}
func (m *mockBackend) UpdateMyPresence(_ context.Context, req commonrest.UpdatePresenceRequest) (*commonrest.PresenceState, error) {
	return &commonrest.PresenceState{Status: req.Status}, nil
}
func (m *mockBackend) ListRecentPlayers(context.Context) (*commonrest.RecentPlayersResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &commonrest.RecentPlayersResponse{Players: append([]commonrest.RecentPlayerView(nil), m.recent...)}, nil
}
func (m *mockBackend) ListFriends(context.Context) (*commonrest.FriendsListResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &commonrest.FriendsListResponse{Friends: append([]commonrest.FriendView(nil), m.friends...)}, nil
}
func (m *mockBackend) RemoveFriend(_ context.Context, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.friends[:0]
	for _, f := range m.friends {
		if f.AccountID != accountID {
			out = append(out, f)
		}
	}
	m.friends = out
	return nil
}
func (m *mockBackend) ListFriendRequests(context.Context) (*commonrest.FriendRequestsListResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &commonrest.FriendRequestsListResponse{
		Incoming: append([]commonrest.FriendRequestView(nil), m.incoming...),
		Outgoing: append([]commonrest.FriendRequestView(nil), m.outgoing...),
	}, nil
}
func (m *mockBackend) SendFriendRequest(_ context.Context, req commonrest.CreateFriendRequest) (*commonrest.FriendRequestView, error) {
	return &commonrest.FriendRequestView{ID: "req-new", ToAccountID: req.AccountID, Status: commonrest.FriendRequestPending}, nil
}
func (m *mockBackend) AcceptFriendRequest(context.Context, string) (*commonrest.FriendView, error) {
	return &commonrest.FriendView{AccountID: "acc-in", DisplayName: "Accepted"}, nil
}
func (m *mockBackend) DeclineFriendRequest(context.Context, string) error { return nil }
func (m *mockBackend) CancelFriendRequest(context.Context, string) error  { return nil }
func (m *mockBackend) ListBlocks(context.Context) (*commonrest.BlocksListResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &commonrest.BlocksListResponse{Blocks: append([]commonrest.BlockedUserView(nil), m.blocks...)}, nil
}
func (m *mockBackend) AddBlock(_ context.Context, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blocks = append(m.blocks, commonrest.BlockedUserView{AccountID: accountID, DiscordUserID: "777"})
	return nil
}
func (m *mockBackend) RemoveBlock(_ context.Context, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.blocks[:0]
	for _, b := range m.blocks {
		if b.AccountID != accountID {
			out = append(out, b)
		}
	}
	m.blocks = out
	return nil
}
func (m *mockBackend) SendRoomInvite(context.Context, string, string) error { return nil }
func (m *mockBackend) SendRoomJoinRequest(context.Context, string) (*commonrest.RoomJoinRequestResponse, error) {
	return &commonrest.RoomJoinRequestResponse{Status: "approved"}, nil
}
func (m *mockBackend) ReplyRoomJoinRequest(context.Context, string, string, bool) error { return nil }
func (m *mockBackend) SubscribeUserEvents(ctx context.Context, onEvent func(commonrest.UserEvent)) error {
	m.subCalls.Add(1)
	if m.subHandler != nil {
		return m.subHandler(ctx, onEvent)
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestService_SyncReconnectAndEvents(t *testing.T) {
	backend := &mockBackend{
		profile: &commonrest.UserProfileView{AccountID: "me", DisplayName: "Me", FriendCode: "CODE0001"},
		friends: []commonrest.FriendView{{AccountID: "acc-2", DisplayName: "Ally"}},
	}
	firstDone := make(chan struct{})
	inviteCh := make(chan commonrest.RoomInvitePayload, 1)
	joinReqCh := make(chan commonrest.RoomJoinRequestPayload, 1)
	joinAppCh := make(chan commonrest.RoomJoinRequestPayload, 1)
	var blocksCbCount atomic.Int32

	backend.subHandler = func(ctx context.Context, onEvent func(commonrest.UserEvent)) error {
		if backend.subCalls.Load() == 1 {
			onEvent(commonrest.UserEvent{Type: commonrest.UserEventConnected})
			pres := commonrest.PresenceState{Status: commonrest.PresenceStatusInLobby, RoomID: "r-9", Joinable: true}
			backend.mu.Lock()
			backend.friends[0].Presence = &pres
			backend.mu.Unlock()
			onEvent(commonrest.UserEvent{
				Type: commonrest.UserEventFriendPresence,
				Presence: &commonrest.FriendPresenceEvent{
					AccountID: "acc-2",
					Presence:  pres,
				},
			})
			req := commonrest.FriendRequestView{ID: "req-1", FromAccountID: "acc-3", DisplayName: "Bob"}
			backend.mu.Lock()
			backend.incoming = append(backend.incoming, req)
			backend.mu.Unlock()
			onEvent(commonrest.UserEvent{
				Type:          commonrest.UserEventFriendRequestReceived,
				FriendRequest: &req,
			})
			onEvent(commonrest.UserEvent{
				Type:       commonrest.UserEventRoomInviteReceived,
				RoomInvite: &commonrest.RoomInvitePayload{InviteID: "inv-1", RoomID: "r-9"},
			})
			onEvent(commonrest.UserEvent{
				Type:        commonrest.UserEventRoomJoinRequestReceived,
				RoomJoinReq: &commonrest.RoomJoinRequestPayload{RoomID: "r-9", RequesterAccountID: "acc-4"},
			})
			onEvent(commonrest.UserEvent{
				Type:        commonrest.UserEventRoomJoinApproved,
				RoomJoinReq: &commonrest.RoomJoinRequestPayload{RoomID: "r-9", JoinURL: "mod-of-us://join_game/v3/r-9"},
			})
			close(firstDone)
			return errors.New("drop")
		}
		<-ctx.Done()
		return ctx.Err()
	}

	svc := NewService(backend,
		WithBackoff(10*time.Millisecond, 20*time.Millisecond),
		WithBlocksUpdatedCallback(func([]commonrest.BlockedUserView) { blocksCbCount.Add(1) }),
		WithCallbacks(EventCallbacks{
			OnRoomInviteReceived:      func(p commonrest.RoomInvitePayload) { inviteCh <- p },
			OnRoomJoinRequestReceived: func(p commonrest.RoomJoinRequestPayload) { joinReqCh <- p },
			OnRoomJoinApproved:        func(p commonrest.RoomJoinRequestPayload) { joinAppCh <- p },
		}),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)

	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first SSE session")
	}
	assert.Equal(t, "inv-1", (<-inviteCh).InviteID)
	assert.Equal(t, "acc-4", (<-joinReqCh).RequesterAccountID)
	assert.Equal(t, "mod-of-us://join_game/v3/r-9", (<-joinAppCh).JoinURL)

	assert.Eventually(t, func() bool {
		return backend.subCalls.Load() >= 2
	}, 2*time.Second, 10*time.Millisecond)

	// Verify presence and incoming request persisted from SSE events
	friends := svc.Friends()
	require.Len(t, friends, 1)
	require.NotNil(t, friends[0].Presence)
	assert.Equal(t, "r-9", friends[0].Presence.RoomID)

	in, _ := svc.Requests()
	require.Len(t, in, 1)
	assert.Equal(t, "req-1", in[0].ID)

	// Verify CRUD mutations update cache and notify blocks hook
	require.NoError(t, svc.AddBlock(ctx, "acc-9"))
	assert.Len(t, svc.Blocks(), 1)
	assert.GreaterOrEqual(t, blocksCbCount.Load(), int32(2))

	require.NoError(t, svc.RemoveBlock(ctx, "acc-9"))
	assert.Empty(t, svc.Blocks())

	_, err := svc.RotateFriendCode(ctx)
	require.NoError(t, err)
	assert.Equal(t, "NEWCODE1", svc.Profile().FriendCode)
}

func TestService_MultipleStateListeners(t *testing.T) {
	backend := &mockBackend{
		profile: &commonrest.UserProfileView{AccountID: "me", DisplayName: "Me", FriendCode: "CODE0001"},
	}
	var cbCount, l1Count, l2Count atomic.Int32
	svc := NewService(backend, WithCallbacks(EventCallbacks{
		OnStateChanged: func() { cbCount.Add(1) },
	}))
	id1 := svc.AddStateChangedListener(func() { l1Count.Add(1) })
	id2 := svc.AddStateChangedListener(func() { l2Count.Add(1) })
	require.NotZero(t, id1)
	require.NotZero(t, id2)

	require.NoError(t, svc.RefreshAll(context.Background()))
	assert.Equal(t, int32(1), cbCount.Load())
	assert.Equal(t, int32(1), l1Count.Load())
	assert.Equal(t, int32(1), l2Count.Load())

	svc.RemoveStateChangedListener(id1)
	_, err := svc.RotateFriendCode(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int32(2), cbCount.Load())
	assert.Equal(t, int32(1), l1Count.Load())
	assert.Equal(t, int32(2), l2Count.Load())
}
