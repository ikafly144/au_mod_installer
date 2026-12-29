package friends

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

type fakeDiscordIDs map[string]string

func (f fakeDiscordIDs) GetCredentialSubject(_ context.Context, accountID, provider string) (string, bool, error) {
	if provider != "discord" {
		return "", false, nil
	}
	id, ok := f[accountID]
	return id, ok, nil
}

type fakeRoomLookup map[string]*RoomInviteInfo

func (f fakeRoomLookup) GetRoomInviteInfo(_ context.Context, roomID string) (*RoomInviteInfo, error) {
	info, ok := f[roomID]
	if !ok {
		return nil, ErrRoomNotFound
	}
	return info, nil
}

func (f fakeRoomLookup) IssueInviteJoinToken(_ context.Context, roomID, _, targetAccountID string, _ time.Duration) (string, error) {
	info, ok := f[roomID]
	if !ok {
		return "", ErrRoomNotFound
	}
	if !info.ShareAvailable {
		return "", ErrRoomNotJoinable
	}
	return "tok-" + roomID + "-" + targetAccountID[:8], nil
}

func TestFriendCode_GenerateNormalizeFormat(t *testing.T) {
	code, err := GenerateFriendCode()
	require.NoError(t, err)
	assert.Len(t, code, 8)
	formatted := FormatFriendCode(code)
	assert.Equal(t, 9, len(formatted))
	assert.Equal(t, byte('-'), formatted[4])

	norm, err := NormalizeFriendCode("ab1i-l0o2")
	require.NoError(t, err)
	assert.Equal(t, "AB111002", norm)

	_, err = NormalizeFriendCode("short")
	assert.ErrorIs(t, err, ErrInvalidInput)
	_, err = NormalizeFriendCode("ABCD-EFG$")
	assert.ErrorIs(t, err, ErrInvalidInput)
}

func TestService_ProfilesFriendsRequestsBlocksAndPresence(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })
	defer vk.Close()

	alice := uuid.NewV7().String()
	bob := uuid.NewV7().String()
	carol := uuid.NewV7().String()
	discordIDs := fakeDiscordIDs{
		alice: "111111111111111111",
		bob:   "222222222222222222",
	}
	rooms := fakeRoomLookup{}

	svc, err := NewService(ServiceOptions{
		Store:           NewMemoryStore(),
		Valkey:          vk,
		DiscordIdentity: discordIDs,
		Rooms:           rooms,
		Now:             func() time.Time { return now },
	})
	require.NoError(t, err)

	// Profiles & rotate.
	aliceName := "Alice"
	aliceAvatar := "crewmate_cyan"
	ap, err := svc.UpdateMyProfile(ctx, alice, rest.UpdateProfileRequest{
		DisplayName:  &aliceName,
		AvatarPreset: &aliceAvatar,
	})
	require.NoError(t, err)
	assert.Equal(t, "Alice", ap.DisplayName)
	assert.Equal(t, "crewmate_cyan", ap.AvatarPreset)
	assert.Equal(t, "111111111111111111", ap.DiscordUserID)

	oldCode := ap.FriendCode
	rotated, err := svc.RotateFriendCode(ctx, alice)
	require.NoError(t, err)
	assert.NotEqual(t, oldCode, rotated.FriendCode)

	bp, err := svc.GetMyProfile(ctx, bob)
	require.NoError(t, err)

	// Invalid avatar preset rejected.
	badAvatar := "crewmate_invalid"
	_, err = svc.UpdateMyProfile(ctx, bob, rest.UpdateProfileRequest{AvatarPreset: &badAvatar})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Self friend request rejected.
	_, err = svc.SendFriendRequest(ctx, alice, "127.0.0.1", rest.CreateFriendRequest{AccountID: alice})
	assert.ErrorIs(t, err, ErrSelfAction)

	// Subscribe Bob to unified SSE before Alice sends friend request.
	bobEvents, unsubBob, err := svc.SubscribeUserEvents(ctx, bob)
	require.NoError(t, err)
	defer unsubBob()

	reqView, err := svc.SendFriendRequest(ctx, alice, "127.0.0.1", rest.CreateFriendRequest{FriendCode: bp.FriendCode})
	require.NoError(t, err)
	assert.Equal(t, rest.FriendRequestPending, reqView.Status)

	ev := <-bobEvents
	assert.Equal(t, rest.UserEventFriendRequestReceived, ev.Type)
	require.NotNil(t, ev.FriendRequest)
	assert.Equal(t, alice, ev.FriendRequest.FromAccountID)

	// Duplicate request rejected.
	_, err = svc.SendFriendRequest(ctx, alice, "127.0.0.1", rest.CreateFriendRequest{AccountID: bob})
	assert.ErrorIs(t, err, ErrRequestAlreadyExists)

	// Mutual request from Bob to Alice auto-accepts!
	aliceEvents, unsubAlice, err := svc.SubscribeUserEvents(ctx, alice)
	require.NoError(t, err)
	defer unsubAlice()

	mutRes, err := svc.SendFriendRequest(ctx, bob, "127.0.0.1", rest.CreateFriendRequest{AccountID: alice})
	require.NoError(t, err)
	assert.Equal(t, rest.FriendRequestAccepted, mutRes.Status)

	aEv := <-aliceEvents
	assert.Equal(t, rest.UserEventFriendRequestAccepted, aEv.Type)
	bEv := <-bobEvents
	assert.Equal(t, rest.UserEventFriendRequestAccepted, bEv.Type)

	// Already friends rejects new request.
	_, err = svc.SendFriendRequest(ctx, alice, "127.0.0.1", rest.CreateFriendRequest{AccountID: bob})
	assert.ErrorIs(t, err, ErrAlreadyFriends)

	// Presence update broadcasts to Bob.
	_, err = svc.UpdatePresence(ctx, alice, rest.UpdatePresenceRequest{
		Status:      rest.PresenceStatusInLobby,
		ProfileName: "Among Us Modded",
		RoomID:      "room-1",
		Joinable:    true,
		PlayerCount: 4,
		MaxPlayers:  10,
	})
	require.NoError(t, err)
	presEv := <-bobEvents
	assert.Equal(t, rest.UserEventFriendPresence, presEv.Type)
	require.NotNil(t, presEv.Presence)
	assert.Equal(t, rest.PresenceStatusInLobby, presEv.Presence.Presence.Status)

	fl, err := svc.ListFriends(ctx, bob)
	require.NoError(t, err)
	require.Len(t, fl.Friends, 1)
	assert.Equal(t, "111111111111111111", fl.Friends[0].DiscordUserID)
	require.NotNil(t, fl.Friends[0].Presence)
	assert.Equal(t, rest.PresenceStatusInLobby, fl.Friends[0].Presence.Status)

	// Invisible visibility clears presence and broadcasts offline.
	inv := rest.PresenceVisibilityInvisible
	_, err = svc.UpdateMyProfile(ctx, alice, rest.UpdateProfileRequest{PresenceVisibility: &inv})
	require.NoError(t, err)
	offEv := <-bobEvents
	assert.Equal(t, rest.UserEventFriendPresence, offEv.Type)
	assert.Equal(t, rest.PresenceStatusOffline, offEv.Presence.Presence.Status)
	fl, err = svc.ListFriends(ctx, bob)
	require.NoError(t, err)
	assert.Nil(t, fl.Friends[0].Presence)

	// Room invites & join requests (public auto-approve + invite-only pending/reply).
	rooms["room-pub"] = &RoomInviteInfo{
		RoomID:         "room-pub",
		HostAccountID:  alice,
		Visibility:     rest.RoomVisibilityPublic,
		ShareAvailable: true,
		VoiceEnabled:   true,
		MemberIDs:      map[string]bool{alice: true},
	}
	buildJoinURL := func(token string) string {
		return "https://example.com/api/v3/join/" + token
	}
	require.NoError(t, svc.SendRoomInvite(ctx, alice, "room-pub", bob, buildJoinURL, "127.0.0.1"))
	invEv := <-bobEvents
	assert.Equal(t, rest.UserEventRoomInviteReceived, invEv.Type)
	assert.Equal(t, "room-pub", invEv.RoomInvite.RoomID)
	assert.Contains(t, invEv.RoomInvite.JoinURL, "/api/v3/join/tok-room-pub-")

	jrPub, err := svc.SendRoomJoinRequest(ctx, bob, "room-pub", buildJoinURL, "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, "approved", jrPub.Status)
	assert.Contains(t, jrPub.JoinURL, "/api/v3/join/tok-room-pub-")
	approvedEv := <-bobEvents
	assert.Equal(t, rest.UserEventRoomJoinApproved, approvedEv.Type)

	rooms["room-priv"] = &RoomInviteInfo{
		RoomID:         "room-priv",
		HostAccountID:  alice,
		Visibility:     rest.RoomVisibilityInviteOnly,
		ShareAvailable: true,
		VoiceEnabled:   true,
		MemberIDs:      map[string]bool{alice: true},
	}
	jrPriv, err := svc.SendRoomJoinRequest(ctx, bob, "room-priv", buildJoinURL, "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, "pending", jrPriv.Status)
	jrEv := <-aliceEvents
	assert.Equal(t, rest.UserEventRoomJoinRequestReceived, jrEv.Type)
	assert.Equal(t, bob, jrEv.RoomJoinReq.RequesterAccountID)

	require.NoError(t, svc.ReplyRoomJoinRequest(ctx, alice, "room-priv", bob, true, buildJoinURL))
	jrApprovedEv := <-bobEvents
	assert.Equal(t, rest.UserEventRoomJoinApproved, jrApprovedEv.Type)
	assert.Equal(t, "room-priv", jrApprovedEv.RoomInvite.RoomID)
	assert.Contains(t, jrApprovedEv.RoomInvite.JoinURL, "/api/v3/join/tok-room-priv-")

	// Recent players recorded and filtered by block list.
	_, _ = svc.GetMyProfile(ctx, carol)
	svc.RecordCoPlayers(ctx, []string{alice, bob, carol})
	recent, err := svc.ListRecentPlayers(ctx, alice)
	require.NoError(t, err)
	assert.Len(t, recent.Players, 2)

	// Block removes friendship, notifies Bob, blocks requests/invites, and hides from recent players.
	require.NoError(t, svc.AddBlock(ctx, alice, bob))
	remEv := <-bobEvents
	assert.Equal(t, rest.UserEventFriendRemoved, remEv.Type)
	assert.Equal(t, alice, remEv.AccountID)

	_, err = svc.SendFriendRequest(ctx, bob, "127.0.0.1", rest.CreateFriendRequest{AccountID: alice})
	assert.ErrorIs(t, err, ErrBlocked)
	err = svc.SendRoomInvite(ctx, alice, "room-pub", bob, buildJoinURL, "127.0.0.1")
	assert.ErrorIs(t, err, ErrBlocked)

	recentAfterBlock, err := svc.ListRecentPlayers(ctx, alice)
	require.NoError(t, err)
	assert.Len(t, recentAfterBlock.Players, 1)
	assert.Equal(t, carol, recentAfterBlock.Players[0].AccountID)

	blocks, err := svc.ListBlocks(ctx, alice)
	require.NoError(t, err)
	require.Len(t, blocks.Blocks, 1)
	assert.Equal(t, bob, blocks.Blocks[0].AccountID)

	// Unblock restores ability to send friend request.
	require.NoError(t, svc.RemoveBlock(ctx, alice, bob))
	_, err = svc.SendFriendRequest(ctx, bob, "127.0.0.1", rest.CreateFriendRequest{AccountID: alice})
	require.NoError(t, err)
}
