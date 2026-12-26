package rooms

import (
	"context"
	"encoding/json/v2"
	"errors"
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
	createdSecrets []string
	addedMembers   []string
	removedMembers []string
	deletedLobbies []string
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

func (f *fakeDiscordLobbies) CreateOrUpdateLobby(_ context.Context, req discordapi.CreateOrUpdateLobbyRequest) (*discordapi.Lobby, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.createdSecrets = append(f.createdSecrets, req.Secret)
	id := f.nextLobbyID
	if id == "" {
		id = "999000111"
	}
	return &discordapi.Lobby{ID: id, Secret: req.Secret, Metadata: req.Metadata, Members: req.Members}, nil
}

func (f *fakeDiscordLobbies) AddLobbyMember(_ context.Context, lobbyID, userID string, _ map[string]string, _ int) (*discordapi.LobbyMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addedMembers = append(f.addedMembers, lobbyID+":"+userID)
	return &discordapi.LobbyMember{ID: userID}, nil
}

func (f *fakeDiscordLobbies) RemoveLobbyMember(_ context.Context, lobbyID, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedMembers = append(f.removedMembers, lobbyID+":"+userID)
	return nil
}

func (f *fakeDiscordLobbies) DeleteLobby(_ context.Context, lobbyID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedLobbies = append(f.deletedLobbies, lobbyID)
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

	// Authorized host enables VC -> Discord Lobby created, secret NEVER leaked in view/SSE.
	vcSnap, err := svc.UpdateVoice(ctx, "host-1", "v2.1.0", "198.51.100.1", roomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
		Config:  map[string]string{"mode": "spatial"},
	})
	require.NoError(t, err)
	assert.True(t, vcSnap.Room.Voice.Enabled)
	assert.Equal(t, "777000111", vcSnap.Room.Voice.DiscordLobbyID)
	rawView, err := json.Marshal(vcSnap.Room)
	require.NoError(t, err)
	require.Len(t, dc.createdSecrets, 1)
	assert.NotContains(t, string(rawView), dc.createdSecrets[0])

	ev := <-evCh
	assert.Equal(t, rest.RoomEventVoiceUpdated, ev.Type)
	assert.Equal(t, "777000111", ev.Room.Voice.DiscordLobbyID)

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

	// Upload share .aupack and verify download + public read.
	share, err := svc.PutShare(ctx, "host-1", "198.51.100.1", roomID, []byte("pack-bytes"), rest.RoomVisibilityPublic, nil)
	require.NoError(t, err)
	assert.True(t, share.ExpiresAt.After(now))
	pubSnap, err := svc.GetRoom(ctx, "stranger", roomID)
	require.NoError(t, err)
	assert.Empty(t, pubSnap.Room.Members)
	assert.Empty(t, pubSnap.Room.Voice.DiscordLobbyID)
	dl, err := svc.GetJoinDownload(ctx, roomID)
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

	// Host uploads share; heartbeat refreshes Share.ExpiresAt and Valkey TTL.
	share, err := svc.PutShare(ctx, "real-host", "198.51.100.2", roomID, []byte("pack-v3"), rest.RoomVisibilityPublic, nil)
	require.NoError(t, err)
	origExp := share.ExpiresAt

	now = now.Add(20 * time.Minute)
	hbShareSnap, err := svc.Heartbeat(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomHeartbeatRequest{
		ClientID:     1,
		HostClientID: 1,
	})
	require.NoError(t, err)
	require.NotNil(t, hbShareSnap.Room.Share)
	assert.True(t, hbShareSnap.Room.Share.ExpiresAt.After(origExp))
	assert.Equal(t, now.Add(30*time.Minute), hbShareSnap.Room.Share.ExpiresAt)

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

	// Past original expiry (now + 15m = 35m after upload), share aupack is still present in Valkey.
	now = now.Add(15 * time.Minute)
	dl, err := svc.GetJoinDownload(ctx, roomID)
	require.NoError(t, err)
	assert.Equal(t, []byte("pack-v3"), dl.Aupack)

	// Host enables VC while guest-1 identity is still unresolved.
	enabled := true
	_, err = svc.UpdateVoice(ctx, "real-host", "v2.1.0", "198.51.100.2", roomID, rest.RoomVoiceUpdateRequest{
		Enabled: &enabled,
	})
	require.NoError(t, err)
	assert.NotContains(t, dc.addedMembers, "555000333:300000000000000002")

	// Once guest-1 identity resolves, guest heartbeat retries AddLobbyMember and sets InVoice=true.
	identity["guest-1"] = "300000000000000002"
	guestHB, err := svc.Heartbeat(ctx, "guest-1", "v2.1.0", "198.51.100.1", roomID, rest.RoomHeartbeatRequest{
		ClientID:     2,
		HostClientID: 1,
	})
	require.NoError(t, err)
	assert.Contains(t, dc.addedMembers, "555000333:300000000000000002")
	var guestInVoice bool
	for _, m := range guestHB.Room.Members {
		if m.AccountID == "guest-1" {
			guestInVoice = m.InVoice
		}
	}
	assert.True(t, guestInVoice)
}
