package rooms

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

type fakeDiscordLobbies struct {
	mu             sync.Mutex
	nextLobbyID    string
	createCalls    int
	updateCalls    int
	lastUpdateMeta map[string]string
	addedMembers   []string
	removedMembers []string
	deletedLobbies []string
	createFn       func(req discordapi.CreateLobbyRequest) (*discordapi.Lobby, error)
	updateFn       func(lobbyID string, req discordapi.UpdateLobbyRequest) (*discordapi.Lobby, error)
	addMemberFn    func(lobbyID, userID string) (*discordapi.LobbyMember, error)
	removeMemberFn func(lobbyID, userID string) error
	deleteFn       func(lobbyID string) error
	createErr      error
}

func (f *fakeDiscordLobbies) IssueProvisionalToken(context.Context, string) (*discordapi.ProvisionalTokenResponse, error) {
	return nil, errors.New("unused")
}
func (f *fakeDiscordLobbies) ExchangeAuthorizationCode(context.Context, discordapi.ExchangeCodeRequest) (*discordapi.OAuthTokenResponse, error) {
	return nil, errors.New("unused")
}
func (f *fakeDiscordLobbies) RefreshOAuthToken(context.Context, string) (*discordapi.OAuthTokenResponse, error) {
	return nil, errors.New("unused")
}
func (f *fakeDiscordLobbies) RevokeOAuthToken(context.Context, string) error {
	return nil
}
func (f *fakeDiscordLobbies) GetCurrentUser(context.Context, string) (*discordapi.User, error) {
	return nil, errors.New("unused")
}

func (f *fakeDiscordLobbies) CreateLobby(_ context.Context, req discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
	f.mu.Lock()
	f.createCalls++
	fn := f.createFn
	createErr := f.createErr
	id := f.nextLobbyID
	if id == "" {
		id = fmt.Sprintf("999000%03d", f.createCalls)
	}
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	if createErr != nil {
		return nil, createErr
	}
	return &discordapi.Lobby{ID: id, Metadata: req.Metadata, Members: req.Members}, nil
}

func (f *fakeDiscordLobbies) UpdateLobby(_ context.Context, lobbyID string, req discordapi.UpdateLobbyRequest) (*discordapi.Lobby, error) {
	f.mu.Lock()
	f.updateCalls++
	f.lastUpdateMeta = cloneStringMap(req.Metadata)
	fn := f.updateFn
	f.mu.Unlock()
	if fn != nil {
		return fn(lobbyID, req)
	}
	return &discordapi.Lobby{ID: lobbyID, Metadata: req.Metadata}, nil
}

func (f *fakeDiscordLobbies) AddLobbyMember(_ context.Context, lobbyID, userID string, _ map[string]string, _ int) (*discordapi.LobbyMember, error) {
	f.mu.Lock()
	fn := f.addMemberFn
	f.addedMembers = append(f.addedMembers, lobbyID+":"+userID)
	f.mu.Unlock()
	if fn != nil {
		return fn(lobbyID, userID)
	}
	return &discordapi.LobbyMember{ID: userID}, nil
}

func (f *fakeDiscordLobbies) RemoveLobbyMember(_ context.Context, lobbyID, userID string) error {
	f.mu.Lock()
	fn := f.removeMemberFn
	f.removedMembers = append(f.removedMembers, lobbyID+":"+userID)
	f.mu.Unlock()
	if fn != nil {
		return fn(lobbyID, userID)
	}
	return nil
}

func (f *fakeDiscordLobbies) DeleteLobby(_ context.Context, lobbyID string) error {
	f.mu.Lock()
	fn := f.deleteFn
	f.deletedLobbies = append(f.deletedLobbies, lobbyID)
	f.mu.Unlock()
	if fn != nil {
		return fn(lobbyID)
	}
	return nil
}

type fakeIdentity map[string]string

func (f fakeIdentity) ResolveDiscordSDKUserID(_ context.Context, accountID string) (string, error) {
	id, ok := f[accountID]
	if !ok {
		return "", errors.New("unknown account")
	}
	return id, nil
}

type fakeVoicePolicy struct {
	mu           sync.Mutex
	hostAllowed  map[string]bool
	guestAllowed bool
	maxRooms     int64
	activeSlots  map[string]bool
}

func newFakeVoicePolicy(maxRooms int64) *fakeVoicePolicy {
	return &fakeVoicePolicy{
		hostAllowed:  make(map[string]bool),
		guestAllowed: true,
		maxRooms:     maxRooms,
		activeSlots:  make(map[string]bool),
	}
}

func (p *fakeVoicePolicy) CheckHostEnable(_ context.Context, accountID, _ string) (bool, int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hostAllowed[accountID], p.maxRooms, nil
}

func (p *fakeVoicePolicy) GlobalMaxActiveVCRooms(context.Context) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxRooms, nil
}

func (p *fakeVoicePolicy) CheckGuestJoin(context.Context, string, string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.guestAllowed, nil
}

func (p *fakeVoicePolicy) AcquireActiveVCRoom(_ context.Context, roomKey string, maxRooms int64) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activeSlots[roomKey] {
		return true, nil
	}
	if int64(len(p.activeSlots)) >= maxRooms {
		return false, nil
	}
	p.activeSlots[roomKey] = true
	return true, nil
}

func (p *fakeVoicePolicy) TouchActiveVCRoom(_ context.Context, roomKey string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeSlots[roomKey], nil
}

func (p *fakeVoicePolicy) ReleaseActiveVCRoom(_ context.Context, roomKey string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.activeSlots, roomKey)
	return nil
}

func TestService_RoomLifecycleVoiceAndSecretIsolation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	dc := &fakeDiscordLobbies{nextLobbyID: "777000111"}
	policy := newFakeVoicePolicy(1)
	policy.hostAllowed["host-1"] = true
	identity := fakeIdentity{
		"host-1":  "100000000000000001",
		"guest-1": "100000000000000002",
	}

	svc, err := NewService(ServiceOptions{
		Valkey:        vk,
		Discord:       dc,
		Identity:      identity,
		VoicePolicy:   policy,
		Now:           func() time.Time { return now },
		RoomTTL:       10 * time.Minute,
		MemberTimeout: 90 * time.Second,
		ShareTTL:      30 * time.Minute,
	})
	require.NoError(t, err)
	defer svc.Close()

	roomKey := strings.Repeat("ab", 32)
	hostSnap, err := svc.CreateOrJoinRoom(ctx, "host-1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
		Room:         rest.RoomInfo{LobbyCode: "ABCD", ServerIP: "10.0.0.1", ServerPort: 22023},
	})
	require.NoError(t, err)
	assert.True(t, hostSnap.IsAuthorizedHost)
	assert.Equal(t, rest.RoomRoleHost, hostSnap.SelfRole)
	roomID := hostSnap.Room.RoomID

	// Private room rejects non-member read.
	_, err = svc.GetRoom(ctx, "stranger", roomID)
	assert.ErrorIs(t, err, ErrForbidden)

	// Disallowed host cannot enable VC.
	otherSnap, err := svc.CreateOrJoinRoom(ctx, "guest-1", "v2.1.0", "198.51.100.2", rest.RoomCreateRequest{
		ClientID: 1, HostClientID: 1,
	})
	require.NoError(t, err)
	enabled := true
	_, err = svc.UpdateVoice(ctx, "guest-1", "v2.1.0", "198.51.100.2", otherSnap.Room.RoomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	assert.ErrorIs(t, err, ErrFeatureNotEnabled)
	require.NoError(t, svc.CloseRoom(ctx, "guest-1", otherSnap.Room.RoomID))

	// Subscribe to SSE before enabling VC and joining guest.
	initSnap, evCh, unsub, err := svc.SubscribeEvents(ctx, "host-1", roomID)
	require.NoError(t, err)
	defer unsub()
	assert.Equal(t, roomID, initSnap.Room.RoomID)

	// Authorized host enables VC -> Discord Lobby created via POST /lobbies with active status.
	vcSnap, err := svc.UpdateVoice(ctx, "host-1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
		Config:  map[string]string{"mode": "spatial"},
	})
	require.NoError(t, err)
	assert.True(t, vcSnap.Room.Voice.Enabled)
	require.NotNil(t, vcSnap.Room.Voice.Lobby)
	assert.Equal(t, rest.VoiceLobbyStatusActive, vcSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, "777000111", vcSnap.Room.Voice.Lobby.ID)
	assert.False(t, vcSnap.Room.Voice.Lobby.CreatedAt.IsZero())
	assert.False(t, vcSnap.Room.Voice.Lobby.LastSyncedAt.IsZero())
	assert.Equal(t, 1, dc.createCalls)
	rawView, err := json.Marshal(vcSnap.Room)
	require.NoError(t, err)
	assert.NotContains(t, string(rawView), "secret")

	// Consume creating event then active event.
	evCreating := <-evCh
	assert.Equal(t, rest.RoomEventVoiceUpdated, evCreating.Type)
	require.NotNil(t, evCreating.Room.Voice.Lobby)
	assert.Equal(t, rest.VoiceLobbyStatusCreating, evCreating.Room.Voice.Lobby.Status)

	ev := <-evCh
	assert.Equal(t, rest.RoomEventVoiceUpdated, ev.Type)
	require.NotNil(t, ev.Room.Voice.Lobby)
	assert.Equal(t, rest.VoiceLobbyStatusActive, ev.Room.Voice.Lobby.Status)
	assert.Equal(t, "777000111", ev.Room.Voice.Lobby.ID)

	// Config update while active calls PATCH /lobbies/{id}, NOT POST /lobbies.
	_, err = svc.UpdateVoice(ctx, "host-1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{
		Config: map[string]string{"mode": "mono"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, dc.createCalls)
	assert.Equal(t, 1, dc.updateCalls)
	assert.Equal(t, "mono", dc.lastUpdateMeta["mode"])

	// Global VC capacity=1 rejects second room.
	policy.hostAllowed["host-2"] = true
	r2, err := svc.CreateOrJoinRoom(ctx, "host-2", "v2.1.0", "198.51.100.3", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	_, err = svc.UpdateVoice(ctx, "host-2", "v2.1.0", "198.51.100.3", r2.Room.RoomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	assert.ErrorIs(t, err, ErrVCCapacityReached)
	require.NoError(t, svc.CloseRoom(ctx, "host-2", r2.Room.RoomID))

	// Guest joins via room_key -> added to Discord Lobby automatically (host-entitled pass-through).
	guestSnap, err := svc.CreateOrJoinRoom(ctx, "guest-1", "v2.1.0", "198.51.100.2", rest.RoomCreateRequest{
		RoomKey: roomKey, ClientID: 2, HostClientID: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, roomID, guestSnap.Room.RoomID)
	assert.False(t, guestSnap.IsAuthorizedHost)
	assert.Contains(t, dc.addedMembers, "777000111:100000000000000002")

	// Upload share .aupack and verify download via Discord/temp token + public read hides lobby info.
	share, err := svc.PutShare(ctx, "host-1", "198.51.100.1", roomID, []byte("pack-bytes"), rest.RoomVisibilityPublic, true, nil)
	require.NoError(t, err)
	assert.True(t, share.ExpiresAt.After(now))
	assert.NotEmpty(t, share.DiscordToken)
	assert.Nil(t, share.ActiveLink)
	pubSnap, err := svc.GetRoom(ctx, "stranger", roomID)
	require.NoError(t, err)
	assert.Empty(t, pubSnap.Room.Members)
	assert.Nil(t, pubSnap.Room.Voice.Lobby)
	assert.Empty(t, pubSnap.Room.Room.LobbyCode)
	require.NotNil(t, pubSnap.Room.Share)
	assert.Empty(t, pubSnap.Room.Share.DiscordJoinURL)
	assert.Nil(t, pubSnap.Room.Share.JoinLink)
	dl, err := svc.GetJoinDownloadByToken(ctx, "198.51.100.9", share.DiscordToken)
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-bytes"), dl.Aupack)
	assert.True(t, dl.VoiceEnabled)

	// Host transfers to guest, then host leaves -> removed from Discord Lobby.
	trSnap, err := svc.TransferHost(ctx, "host-1", roomID, "guest-1")
	require.NoError(t, err)
	assert.Equal(t, "guest-1", trSnap.Room.HostAccountID)

	require.NoError(t, svc.LeaveRoom(ctx, "host-1", roomID))
	assert.Contains(t, dc.removedMembers, "777000111:100000000000000001")

	// New host closes room -> Discord Lobby deleted and VC capacity released.
	require.NoError(t, svc.CloseRoom(ctx, "guest-1", roomID))
	assert.Contains(t, dc.deletedLobbies, "777000111")
	assert.Empty(t, policy.activeSlots)
}

func TestService_ReapOnce_PromotesHostAndClosesExpiredRooms(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	dc := &fakeDiscordLobbies{nextLobbyID: "888000222"}
	policy := newFakeVoicePolicy(5)
	policy.hostAllowed["h1"] = true
	identity := fakeIdentity{"h1": "200000000000000001", "g1": "200000000000000002"}

	svc, err := NewService(ServiceOptions{
		Valkey:        vk,
		Discord:       dc,
		Identity:      identity,
		VoicePolicy:   policy,
		Now:           func() time.Time { return now },
		RoomTTL:       10 * time.Minute,
		MemberTimeout: 60 * time.Second,
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	enabled := true
	_, err = svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)

	_, err = svc.JoinRoom(ctx, "g1", "v2.1.0", "198.51.100.2", roomID, rest.RoomJoinRequest{ClientID: 2, HostClientID: 1})
	require.NoError(t, err)

	// Advance 40s: g1 sends heartbeat, h1 stays silent.
	now = now.Add(40 * time.Second)
	_, err = svc.Heartbeat(ctx, "g1", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{ClientID: 2, HostClientID: 1})
	require.NoError(t, err)

	// Advance 25s (h1 idle for 65s > 60s; g1 idle for 25s < 60s): reaper removes h1 and promotes g1.
	now = now.Add(25 * time.Second)
	require.NoError(t, svc.ReapOnce(ctx))

	after, err := svc.GetRoom(ctx, "g1", roomID)
	require.NoError(t, err)
	assert.Equal(t, "g1", after.Room.HostAccountID)
	assert.True(t, after.IsAuthorizedHost)
	assert.Len(t, after.Room.Members, 1)
	assert.Contains(t, dc.removedMembers, "888000222:200000000000000001")

	// Advance past g1 timeout: reaper closes room and deletes Discord Lobby.
	now = now.Add(61 * time.Second)
	require.NoError(t, svc.ReapOnce(ctx))
	_, err = svc.GetRoom(ctx, "g1", roomID)
	assert.ErrorIs(t, err, ErrRoomNotFound)
	assert.Contains(t, dc.deletedLobbies, "888000222")
	assert.Empty(t, policy.activeSlots)
}

func TestService_GuestCreatedRoomHostHandoverHeartbeatAndShareTTL(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	dc := &fakeDiscordLobbies{nextLobbyID: "555000333"}
	policy := newFakeVoicePolicy(5)
	policy.hostAllowed["real-host"] = true
	identity := fakeIdentity{
		"real-host": "300000000000000001",
		// guest-1 initially missing so AddLobbyMember is skipped on join and retried on heartbeat.
	}

	svc, err := NewService(ServiceOptions{
		Valkey:        vk,
		Discord:       dc,
		Identity:      identity,
		VoicePolicy:   policy,
		Now:           func() time.Time { return now },
		RoomTTL:       60 * time.Minute,
		MemberTimeout: 90 * time.Second,
		ShareTTL:      30 * time.Minute,
	})
	require.NoError(t, err)
	defer svc.Close()

	roomKey := strings.Repeat("cd", 32)
	// Guest creates room first (ClientID=2, HostClientID=1).
	guestSnap, err := svc.CreateOrJoinRoom(ctx, "guest-1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{
		RoomKey:      roomKey,
		ClientID:     2,
		HostClientID: 1,
	})
	require.NoError(t, err)
	roomID := guestSnap.Room.RoomID
	assert.Equal(t, "guest-1", guestSnap.Room.HostAccountID)

	_, evCh, unsub, err := svc.SubscribeEvents(ctx, "guest-1", roomID)
	require.NoError(t, err)
	defer unsub()

	// Real host joins (ClientID=1, HostClientID=1) and immediately becomes host.
	hostSnap, err := svc.CreateOrJoinRoom(ctx, "real-host", "v2.1.0", "198.51.100.2", rest.RoomCreateRequest{
		RoomKey:      roomKey,
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, roomID, hostSnap.Room.RoomID)
	assert.True(t, hostSnap.IsAuthorizedHost)
	assert.Equal(t, rest.RoomRoleHost, hostSnap.SelfRole)
	assert.Equal(t, "real-host", hostSnap.Room.HostAccountID)

	ev := <-evCh
	assert.Equal(t, rest.RoomEventHostChanged, ev.Type)
	assert.Equal(t, "real-host", ev.Room.HostAccountID)

	// Heartbeat with ClientID=0 does not clobber existing ClientID=1.
	hbSnap, err := svc.Heartbeat(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{
		ClientID:     0,
		HostClientID: 0,
	})
	require.NoError(t, err)
	var hostClientID int
	for _, m := range hbSnap.Room.Members {
		if m.AccountID == "real-host" {
			hostClientID = m.ClientID
		}
	}
	assert.Equal(t, 1, hostClientID)

	// Host uploads share; heartbeat refreshes Share.ExpiresAt and DiscordToken TTL.
	share, err := svc.PutShare(ctx, "real-host", "198.51.100.2", roomID, []byte("pack-v3"), rest.RoomVisibilityPublic, true, nil)
	require.NoError(t, err)
	origExp := share.ExpiresAt
	discordTok := share.DiscordToken
	require.NotEmpty(t, discordTok)

	now = now.Add(20 * time.Minute)
	hbShareSnap, err := svc.Heartbeat(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	require.NotNil(t, hbShareSnap.Room.Share)
	assert.True(t, hbShareSnap.Room.Share.ExpiresAt.After(origExp))
	assert.Equal(t, now.Add(30*time.Minute), hbShareSnap.Room.Share.ExpiresAt)
	assert.Equal(t, "/join/"+discordTok, hbShareSnap.Room.Share.DiscordJoinURL)

	// Host updates room visibility via heartbeat (public -> invite_only); invalid visibility rejected.
	assert.Equal(t, rest.RoomVisibilityPublic, hbShareSnap.Room.Visibility)
	hbVisSnap, err := svc.Heartbeat(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
		Visibility:   rest.RoomVisibilityInviteOnly,
	})
	require.NoError(t, err)
	assert.Equal(t, rest.RoomVisibilityInviteOnly, hbVisSnap.Room.Visibility)
	_, err = svc.Heartbeat(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
		Visibility:   "bogus",
	})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Past original expiry (now + 15m = 35m after upload), share aupack and discord token are still valid.
	now = now.Add(15 * time.Minute)
	dl, err := svc.GetJoinDownloadByToken(ctx, "198.51.100.9", discordTok)
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-v3"), dl.Aupack)

	// Host enables VC while guest-1 identity is still unresolved.
	enabled := true
	_, err = svc.UpdateVoice(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
	})
	require.NoError(t, err)
	assert.NotContains(t, dc.addedMembers, "555000333:300000000000000002")

	// Once guest-1 identity resolves and retry backoff elapses, guest heartbeat retries AddLobbyMember and sets VoiceStatus=joined.
	now = now.Add(6 * time.Second)
	identity["guest-1"] = "300000000000000002"
	guestHB, err := svc.Heartbeat(ctx, "guest-1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:     2,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.Contains(t, dc.addedMembers, "555000333:300000000000000002")
	var guestVoiceStatus string
	for _, m := range guestHB.Room.Members {
		if m.AccountID == "guest-1" {
			guestVoiceStatus = m.VoiceStatus
		}
	}
	assert.Equal(t, rest.MemberVoiceStatusJoined, guestVoiceStatus)
}

func TestService_LobbyFailureCooldownRateLimitAndPermanent(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	dc := &fakeDiscordLobbies{
		createErr: &discordapi.APIError{StatusCode: 403, Code: 50001, Message: "Missing Access"},
	}
	policy := newFakeVoicePolicy(2)
	policy.hostAllowed["h1"] = true
	identity := fakeIdentity{"h1": "400000000000000001"}

	svc, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	enabled := true
	// Permanent 403 returns snapshot with Lobby.Status=failed, releases VC slot, and blocks rapid retry.
	failSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.False(t, failSnap.Room.Voice.Enabled)
	require.NotNil(t, failSnap.Room.Voice.Lobby)
	assert.Equal(t, rest.VoiceLobbyStatusFailed, failSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, rest.VoiceLobbyErrorUnauthorized, failSnap.Room.Voice.Lobby.ErrorCode)
	assert.True(t, failSnap.Room.Voice.Lobby.ErrorPermanent)
	assert.Empty(t, policy.activeSlots)
	assert.Equal(t, 1, dc.createCalls)

	// Retry inside cooldown does NOT hit Discord again.
	coolSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, rest.VoiceLobbyStatusFailed, coolSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, 1, dc.createCalls)

	// Advance past cooldown; Discord now returns 429 with RetryAfter=12s.
	now = now.Add(11 * time.Second)
	dc.createErr = &discordapi.APIError{StatusCode: 429, Message: "Rate limited", RetryAfter: 12}
	rlSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, rest.VoiceLobbyStatusFailed, rlSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, rest.VoiceLobbyErrorRateLimited, rlSnap.Room.Voice.Lobby.ErrorCode)
	assert.False(t, rlSnap.Room.Voice.Lobby.ErrorPermanent)
	assert.Equal(t, now.Add(12*time.Second), rlSnap.Room.Voice.Lobby.RetryAfter)
	assert.Equal(t, 2, dc.createCalls)

	// Retry after 10s still blocked; after 13s succeeds!
	now = now.Add(10 * time.Second)
	_, err = svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, 2, dc.createCalls)

	now = now.Add(3 * time.Second)
	dc.createErr = nil
	dc.nextLobbyID = "123456789"
	okSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.True(t, okSnap.Room.Voice.Enabled)
	assert.Equal(t, rest.VoiceLobbyStatusActive, okSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, "123456789", okSnap.Room.Voice.Lobby.ID)
	assert.Equal(t, 3, dc.createCalls)
}

func TestService_CreatingConcurrencyAndCancelAutoDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 3, 10, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	enteredCreate := make(chan struct{}, 1)
	releaseCreate := make(chan struct{})
	dc := &fakeDiscordLobbies{
		createFn: func(req discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
			enteredCreate <- struct{}{}
			<-releaseCreate
			return &discordapi.Lobby{ID: "555999000", Metadata: req.Metadata, Members: req.Members}, nil
		},
	}
	policy := newFakeVoicePolicy(2)
	policy.hostAllowed["h1"] = true
	identity := fakeIdentity{"h1": "500000000000000001"}

	svc, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	enabled := true
	disabled := false
	done := make(chan *rest.RoomSnapshotResponse, 1)
	go func() {
		rs, uErr := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
		require.NoError(t, uErr)
		done <- rs
	}()

	<-enteredCreate

	// Second enable while creating returns creating snapshot without calling POST /lobbies again.
	midSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, rest.VoiceLobbyStatusCreating, midSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, 1, dc.createCalls)

	// Host disables VC mid-create -> completion must auto-delete the newly created lobby.
	offSnap, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &disabled})
	require.NoError(t, err)
	assert.Equal(t, rest.VoiceLobbyStatusNone, offSnap.Room.Voice.Lobby.Status)

	close(releaseCreate)
	finalSnap := <-done
	assert.False(t, finalSnap.Room.Voice.Enabled)
	assert.Equal(t, rest.VoiceLobbyStatusNone, finalSnap.Room.Voice.Lobby.Status)
	assert.Contains(t, dc.deletedLobbies, "555999000")
	assert.Empty(t, policy.activeSlots)
}

func TestService_PendingDeleteRetryAnd404SelfHealAndStalledLease(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 3, 20, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	deleteAttempts := 0
	dc := &fakeDiscordLobbies{
		nextLobbyID: "111000111",
		deleteFn: func(lobbyID string) error {
			deleteAttempts++
			if deleteAttempts == 1 {
				return &discordapi.APIError{StatusCode: 500, Message: "boom"}
			}
			return nil
		},
		updateFn: func(lobbyID string, req discordapi.UpdateLobbyRequest) (*discordapi.Lobby, error) {
			if lobbyID == "111000111" {
				return nil, &discordapi.APIError{StatusCode: 404, Message: "Unknown Lobby"}
			}
			return &discordapi.Lobby{ID: lobbyID, Metadata: req.Metadata}, nil
		},
	}
	policy := newFakeVoicePolicy(5)
	policy.hostAllowed["h1"] = true
	identity := fakeIdentity{"h1": "600000000000000001"}

	svc, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	enabled := true
	_, err = svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)

	// 404 on UpdateLobby triggers 1-shot recreate to a new lobby ID.
	dc.nextLobbyID = "222000222"
	healed, err := svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{
		Config: map[string]string{"mode": "stereo"},
	})
	require.NoError(t, err)
	assert.True(t, healed.Room.Voice.Enabled)
	assert.Equal(t, rest.VoiceLobbyStatusActive, healed.Room.Voice.Lobby.Status)
	assert.Equal(t, "222000222", healed.Room.Voice.Lobby.ID)
	assert.Equal(t, 2, dc.createCalls)

	// Close room -> first DeleteLobby fails (500) and gets queued into pending_delete; reaper retries and succeeds.
	require.NoError(t, svc.CloseRoom(ctx, "h1", roomID))
	assert.Equal(t, 1, deleteAttempts)

	now = now.Add(20 * time.Second)
	require.NoError(t, svc.ReapOnce(ctx))
	assert.Equal(t, 2, deleteAttempts)

	// Stalled creating lease expires in ReapOnce.
	snap2, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	room2, hit, err := svc.store.loadRoom(ctx, snap2.Room.RoomID)
	require.NoError(t, err)
	require.True(t, hit)
	room2.Voice.DesiredEnabled = true
	room2.Voice.Lobby = RoomVoiceLobby{
		Status:             rest.VoiceLobbyStatusCreating,
		Generation:         1,
		CreatingLeaseUntil: now.Add(5 * time.Second),
	}
	require.NoError(t, svc.store.saveRoom(ctx, room2, svc.roomTTL, svc.memberTimeout))

	now = now.Add(6 * time.Second)
	require.NoError(t, svc.ReapOnce(ctx))
	recovered, err := svc.GetRoom(ctx, "h1", snap2.Room.RoomID)
	require.NoError(t, err)
	assert.Equal(t, rest.VoiceLobbyStatusFailed, recovered.Room.Voice.Lobby.Status)
	assert.Equal(t, rest.VoiceLobbyErrorUpstream, recovered.Room.Voice.Lobby.ErrorCode)
}

func TestService_ReviewRegressions(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 20, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	// #7: Legacy Valkey JSON (discord_lobby_id + in_voice) migrates cleanly on loadRoom and deletes legacy lobby on disable.
	dc := &fakeDiscordLobbies{nextLobbyID: "700001"}
	policy := newFakeVoicePolicy(10)
	policy.hostAllowed["h1"] = true
	identity := fakeIdentity{
		"h1": "700000000000000001",
		"g1": "700000000000000002",
		"g2": "700000000000000003",
	}
	svc, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	legacyJSON := `{"id":"legacy-room-1","state":"lobby","version":3,"visibility":"invite_only","host_account_id":"h1","voice":{"enabled":true,"entitled":true,"discord_lobby_id":"999888777"},"members":{"h1":{"account_id":"h1","discord_user_id":"700000000000000001","client_id":1,"role":"host","in_voice":true,"joined_at":"2026-12-30T04:19:00Z","last_seen_at":"2026-12-30T04:19:50Z"}},"created_at":"2026-12-30T04:19:00Z","updated_at":"2026-12-30T04:19:50Z","expires_at":"2026-12-30T04:29:50Z"}`
	require.NoError(t, vk.Set(ctx, roomRedisKey("legacy-room-1"), legacyJSON, 10*time.Minute))

	loaded, hit, err := svc.store.loadRoom(ctx, "legacy-room-1")
	require.NoError(t, err)
	require.True(t, hit)
	assert.Equal(t, "999888777", loaded.Voice.Lobby.ID)
	assert.Equal(t, rest.VoiceLobbyStatusActive, loaded.Voice.Lobby.Status)
	assert.True(t, loaded.Voice.DesiredEnabled)
	assert.Equal(t, rest.MemberVoiceStatusJoined, loaded.Members["h1"].VoiceStatus)

	disabled := false
	_, err = svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", "legacy-room-1", rest.RoomVoiceUpdateRequest{Enabled: &disabled})
	require.NoError(t, err)
	assert.Contains(t, dc.deletedLobbies, "999888777")

	// #10: JoinRoom into active lobby must persist VoiceStatus=joined and DiscordUserID immediately.
	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	roomID := snap.Room.RoomID
	enabled := true
	_, err = svc.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
	require.NoError(t, err)

	joinSnap, err := svc.JoinRoom(ctx, "g1", "v2.1.0", "198.51.100.2", roomID, rest.RoomJoinRequest{ClientID: 2, HostClientID: 1})
	require.NoError(t, err)
	var g1View *rest.RoomMemberView
	for i := range joinSnap.Room.Members {
		if joinSnap.Room.Members[i].AccountID == "g1" {
			g1View = &joinSnap.Room.Members[i]
		}
	}
	require.NotNil(t, g1View)
	assert.Equal(t, rest.MemberVoiceStatusJoined, g1View.VoiceStatus)
	assert.Equal(t, "700000000000000002", g1View.DiscordUserID)

	// #11 & #14: Concurrent config update and member Leave during POST /lobbies.
	inCreate := make(chan struct{})
	releaseCreate := make(chan struct{})
	var patchedMeta map[string]string
	dc2 := &fakeDiscordLobbies{
		nextLobbyID: "700002",
		createFn: func(req discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
			close(inCreate)
			<-releaseCreate
			return &discordapi.Lobby{ID: "700002", Metadata: req.Metadata}, nil
		},
		updateFn: func(lobbyID string, req discordapi.UpdateLobbyRequest) (*discordapi.Lobby, error) {
			patchedMeta = req.Metadata
			return &discordapi.Lobby{ID: lobbyID, Metadata: req.Metadata}, nil
		},
	}
	svc2, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc2,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc2.Close()

	s2, err := svc2.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	_, err = svc2.JoinRoom(ctx, "g1", "v2.1.0", "198.51.100.2", s2.Room.RoomID, rest.RoomJoinRequest{ClientID: 2, HostClientID: 1})
	require.NoError(t, err)

	createDone := make(chan *rest.RoomSnapshotResponse, 1)
	go func() {
		res, uErr := svc2.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", s2.Room.RoomID, rest.RoomVoiceUpdateRequest{
			Enabled: &enabled,
			Config:  map[string]string{"mode": "old"},
		})
		if uErr == nil {
			createDone <- res
		}
	}()
	<-inCreate

	// Update config and remove g1 while POST /lobbies is in flight.
	_, err = svc2.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", s2.Room.RoomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
		Config:  map[string]string{"mode": "new"},
	})
	require.NoError(t, err)
	require.NoError(t, svc2.LeaveRoom(ctx, "g1", s2.Room.RoomID))

	// Disallowed guest trying to join while creating must be rejected (#9).
	policy.guestAllowed = false
	_, err = svc2.JoinRoom(ctx, "g2", "v2.1.0", "198.51.100.3", s2.Room.RoomID, rest.RoomJoinRequest{ClientID: 3, HostClientID: 1})
	assert.ErrorIs(t, err, ErrFeatureNotEnabled)
	policy.guestAllowed = true

	close(releaseCreate)
	doneSnap := <-createDone
	assert.Equal(t, rest.VoiceLobbyStatusActive, doneSnap.Room.Voice.Lobby.Status)
	assert.Equal(t, "new", patchedMeta["mode"], "concurrent config update during creating must be PATCHed after POST")
	assert.Contains(t, dc2.removedMembers, "700002:700000000000000002", "member who left during POST must be removed from created lobby")

	// #12: Config update during failed cooldown is persisted without calling Discord.
	dc3 := &fakeDiscordLobbies{
		createFn: func(discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
			return nil, &discordapi.APIError{StatusCode: 429, RetryAfter: 30, Message: "rate limited"}
		},
	}
	svc3, err := NewService(ServiceOptions{
		Valkey:      vk,
		Discord:     dc3,
		Identity:    identity,
		VoicePolicy: policy,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc3.Close()

	s3, err := svc3.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	_, err = svc3.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", s3.Room.RoomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
		Config:  map[string]string{"mode": "old"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, dc3.createCalls)

	_, err = svc3.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", s3.Room.RoomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
		Config:  map[string]string{"mode": "updated"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, dc3.createCalls, "cooldown must suppress Discord create call")
	got3, err := svc3.GetRoom(ctx, "h1", s3.Room.RoomID)
	require.NoError(t, err)
	assert.Equal(t, "updated", got3.Room.Voice.Config["mode"])

	// New #3: If guest policy flips to deny during POST /lobbies for an initial member:
	// (a) removal succeeds -> member is removed from Discord and marked none.
	// (b) removal fails -> member retains VoiceStatus=joined so subsequent LeaveRoom removes them.
	for _, failRemove := range []bool{false, true} {
		inCreatePol := make(chan struct{})
		releasePol := make(chan struct{})
		removeCalls := 0
		dcPol := &fakeDiscordLobbies{
			nextLobbyID: "700009",
			createFn: func(req discordapi.CreateLobbyRequest) (*discordapi.Lobby, error) {
				close(inCreatePol)
				<-releasePol
				return &discordapi.Lobby{ID: "700009", Metadata: req.Metadata}, nil
			},
			removeMemberFn: func(lobbyID, userID string) error {
				removeCalls++
				if failRemove && removeCalls == 1 {
					return &discordapi.APIError{StatusCode: 500, Message: "temp failure"}
				}
				return nil
			},
		}
		pol := newFakeVoicePolicy(10)
		pol.hostAllowed["h1"] = true
		pol.guestAllowed = true
		svcPol, err := NewService(ServiceOptions{
			Valkey:      vk,
			Discord:     dcPol,
			Identity:    identity,
			VoicePolicy: pol,
			Now:         func() time.Time { return now },
		})
		require.NoError(t, err)

		sp, err := svcPol.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{ClientID: 1, HostClientID: 1})
		require.NoError(t, err)
		_, err = svcPol.JoinRoom(ctx, "g1", "v2.1.0", "198.51.100.2", sp.Room.RoomID, rest.RoomJoinRequest{ClientID: 2, HostClientID: 1})
		require.NoError(t, err)

		donePol := make(chan *rest.RoomSnapshotResponse, 1)
		go func() {
			res, uErr := svcPol.UpdateVoice(ctx, "h1", "v2.1.0", "198.51.100.1", sp.Room.RoomID, rest.RoomVoiceUpdateRequest{Enabled: &enabled})
			if uErr == nil {
				donePol <- res
			}
		}()
		<-inCreatePol
		pol.guestAllowed = false
		close(releasePol)

		resPol := <-donePol
		var g1Status string
		for _, m := range resPol.Room.Members {
			if m.AccountID == "g1" {
				g1Status = m.VoiceStatus
			}
		}
		assert.Equal(t, 1, removeCalls)
		if !failRemove {
			assert.Equal(t, rest.MemberVoiceStatusNone, g1Status)
		} else {
			assert.Equal(t, rest.MemberVoiceStatusJoined, g1Status)
			require.NoError(t, svcPol.LeaveRoom(ctx, "g1", sp.Room.RoomID))
			assert.Equal(t, 2, removeCalls, "LeaveRoom must retry RemoveLobbyMember when initial removal failed")
		}
		svcPol.Close()
	}
}

func TestService_TemporaryJoinLinksLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	svc, err := NewService(ServiceOptions{
		Valkey: vk,
		Now:    func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{
		ClientID:     1,
		HostClientID: 1,
		Visibility:   rest.RoomVisibilityInviteOnly,
		Room:         rest.RoomInfo{LobbyCode: "ABCDEF", ServerIP: "1.2.3.4", ServerPort: 22023},
	})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	// PutShare with friendsOpen=true issues DiscordToken, does NOT auto-create ActiveLink,
	// and invite_only rooms remain forbidden to non-members on GetRoom.
	share, err := svc.PutShare(ctx, "h1", "198.51.100.1", roomID, []byte("pack-1"), rest.RoomVisibilityInviteOnly, true, nil)
	require.NoError(t, err)
	require.NotEmpty(t, share.DiscordToken)
	assert.Nil(t, share.ActiveLink)
	_, err = svc.GetRoom(ctx, "stranger", roomID)
	assert.ErrorIs(t, err, ErrForbidden)

	// Manual temporary link (15m fixed TTL), rotation revokes old token immediately, Discord token unaffected.
	link1, err := svc.CreateJoinLink(ctx, "h1", "198.51.100.1", roomID)
	require.NoError(t, err)
	assert.Equal(t, now.Add(DefaultShareLinkTTL), link1.ExpiresAt)
	dl, err := svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link1.Token)
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-1"), dl.Aupack)

	link2, err := svc.CreateJoinLink(ctx, "h1", "198.51.100.1", roomID)
	require.NoError(t, err)
	assert.NotEqual(t, link1.Token, link2.Token)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link1.Token)
	assert.ErrorIs(t, err, ErrJoinTokenExpired)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link2.Token)
	require.NoError(t, err)

	// Truly unknown token (valid 24-char format) returns ErrJoinTokenNotFound (404).
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", "AAAAAAAAAAAAAAAAAAAAAAAA")
	assert.ErrorIs(t, err, ErrJoinTokenNotFound)

	// Invite token issued for friend works independently of share link revoke.
	invTok, err := svc.IssueInviteJoinToken(ctx, roomID, "h1", "friend-1", 5*time.Minute)
	require.NoError(t, err)
	require.NoError(t, svc.RevokeJoinLink(ctx, "h1", roomID))
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link2.Token)
	assert.ErrorIs(t, err, ErrJoinTokenExpired)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", share.DiscordToken)
	require.NoError(t, err)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", invTok)
	require.NoError(t, err)

	// Heartbeat does NOT extend manual temporary join link TTL (15m fixed).
	link3, err := svc.CreateJoinLink(ctx, "h1", "198.51.100.1", roomID)
	require.NoError(t, err)
	link3Exp := link3.ExpiresAt
	now = now.Add(8 * time.Minute)
	hbSnap, err := svc.Heartbeat(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{ClientID: 1, HostClientID: 1})
	require.NoError(t, err)
	require.NotNil(t, hbSnap.Room.Share)
	require.NotNil(t, hbSnap.Room.Share.JoinLink)
	assert.Equal(t, link3Exp, hbSnap.Room.Share.JoinLink.ExpiresAt)

	// Flipping FriendsOpen=false via heartbeat revokes DiscordToken while keeping link3 alive.
	friendsOff := false
	hbOff, err := svc.Heartbeat(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
		FriendsOpen:  &friendsOff,
	})
	require.NoError(t, err)
	assert.False(t, hbOff.Room.Share.FriendsOpen)
	assert.Empty(t, hbOff.Room.Share.DiscordJoinURL)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", share.DiscordToken)
	assert.ErrorIs(t, err, ErrJoinTokenExpired)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link3.Token)
	require.NoError(t, err)
	_, err = svc.IssueInviteJoinToken(ctx, roomID, "h1", "friend-2", 5*time.Minute)
	assert.ErrorIs(t, err, ErrShareNotFound)

	// Past 15 minutes (8m + 8m = 16m), link3 expires even though room & share are alive (room TTL renewed at +8m).
	now = now.Add(8 * time.Minute)
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", link3.Token)
	assert.ErrorIs(t, err, ErrJoinTokenExpired)

	// Re-enabling FriendsOpen=true mints a fresh DiscordToken; DeleteShare invalidates everything via ShareGeneration.
	friendsOn := true
	hbOn, err := svc.Heartbeat(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
		FriendsOpen:  &friendsOn,
	})
	require.NoError(t, err)
	assert.True(t, hbOn.Room.Share.FriendsOpen)
	assert.NotEmpty(t, hbOn.Room.Share.DiscordJoinURL)
	invTok2, err := svc.IssueInviteJoinToken(ctx, roomID, "h1", "friend-2", 5*time.Minute)
	require.NoError(t, err)

	require.NoError(t, svc.DeleteShare(ctx, "h1", roomID))
	_, err = svc.GetJoinDownloadByToken(ctx, "198.51.100.9", invTok2)
	assert.ErrorIs(t, err, ErrJoinTokenExpired)
}

func TestService_HeartbeatStaleShareGenerationIgnored(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	svc, err := NewService(ServiceOptions{
		Valkey: vk,
		Now:    func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{
		ClientID:     1,
		HostClientID: 1,
		Visibility:   rest.RoomVisibilityPublic,
		Room:         rest.RoomInfo{LobbyCode: "STALE1", ServerIP: "1.2.3.4", ServerPort: 22023},
	})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	publicShare, err := svc.PutShare(ctx, "h1", "198.51.100.1", roomID, []byte("pack-pub"), rest.RoomVisibilityPublic, true, nil)
	require.NoError(t, err)
	oldGen := publicShare.Generation

	require.NoError(t, svc.DeleteShare(ctx, "h1", roomID))
	privateShare, err := svc.PutShare(ctx, "h1", "198.51.100.1", roomID, []byte("pack-priv"), rest.RoomVisibilityInviteOnly, false, nil)
	require.NoError(t, err)
	require.Greater(t, privateShare.Generation, oldGen)

	// Delayed heartbeat from the previous public share generation must NOT revert visibility or FriendsOpen.
	friendsOn := true
	hbSnap, err := svc.Heartbeat(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:        1,
		HostClientID:    1,
		Visibility:      rest.RoomVisibilityPublic,
		FriendsOpen:     &friendsOn,
		ShareGeneration: &oldGen,
	})
	require.NoError(t, err)
	assert.Equal(t, rest.RoomVisibilityInviteOnly, hbSnap.Room.Visibility)
	require.NotNil(t, hbSnap.Room.Share)
	assert.False(t, hbSnap.Room.Share.FriendsOpen)
	assert.Equal(t, privateShare.Generation, hbSnap.Room.Share.ShareGeneration)
	assert.Empty(t, hbSnap.Room.Share.DiscordJoinURL)
}

type failOnceZAddStore struct {
	*valkey.MemoryStore
	mu     sync.Mutex
	armed  bool
	failed bool
}

func (f *failOnceZAddStore) ZAdd(ctx context.Context, key string, member string, score int64) error {
	f.mu.Lock()
	shouldFail := f.armed && !f.failed
	if shouldFail {
		f.failed = true
	}
	f.mu.Unlock()
	if shouldFail {
		return errors.New("injected zadd failure")
	}
	return f.MemoryStore.ZAdd(ctx, key, member, score)
}

func TestService_CreateJoinLinkZAddFailureKeepsPersistedToken(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
	baseVK := valkey.NewMemoryStore()
	baseVK.SetClock(func() time.Time { return now })
	defer baseVK.Close()
	vk := &failOnceZAddStore{MemoryStore: baseVK}

	svc, err := NewService(ServiceOptions{
		Valkey: vk,
		Now:    func() time.Time { return now },
	})
	require.NoError(t, err)
	defer svc.Close()

	snap, err := svc.CreateOrJoinRoom(ctx, "h1", "v2.1.0", "198.51.100.1", rest.RoomCreateRequest{
		ClientID:     1,
		HostClientID: 1,
		Visibility:   rest.RoomVisibilityInviteOnly,
		Room:         rest.RoomInfo{LobbyCode: "ZADD01", ServerIP: "1.2.3.4", ServerPort: 22023},
	})
	require.NoError(t, err)
	roomID := snap.Room.RoomID

	_, err = svc.PutShare(ctx, "h1", "198.51.100.1", roomID, []byte("pack-zadd"), rest.RoomVisibilityInviteOnly, false, nil)
	require.NoError(t, err)

	vk.mu.Lock()
	vk.armed = true
	vk.mu.Unlock()

	_, err = svc.CreateJoinLink(ctx, "h1", "198.51.100.1", roomID)
	require.Error(t, err)

	// Because the room JSON SET succeeded before ZAdd failed, ActiveLink points to the new token
	// and that token must remain downloadable rather than being deleted.
	hbSnap, err := svc.Heartbeat(ctx, "h1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	require.NotNil(t, hbSnap.Room.Share)
	require.NotNil(t, hbSnap.Room.Share.JoinLink)
	_, tok, ok := strings.Cut(hbSnap.Room.Share.JoinLink.URL, "/join/")
	require.True(t, ok)
	dl, err := svc.GetJoinDownloadByToken(ctx, "198.51.100.9", tok)
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-zadd"), dl.Aupack)
}
