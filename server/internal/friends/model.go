package friends

import (
	"context"
	"errors"
	"time"
)

const (
	PresenceTTL              = 45 * time.Second
	RecentPlayersTTL         = 7 * 24 * time.Hour
	RecentPlayersLimit       = 30
	RoomInviteTTL            = 5 * time.Minute
	UserSSEKeepaliveInterval = 25 * time.Second
	UserSSEWriteTimeout      = 10 * time.Second
	MaxDisplayNameRunes      = 32
)

var (
	ErrInvalidInput         = errors.New("invalid input")
	ErrNotFound             = errors.New("not found")
	ErrForbidden            = errors.New("forbidden")
	ErrBlocked              = errors.New("blocked")
	ErrAlreadyFriends       = errors.New("already friends")
	ErrRequestAlreadyExists = errors.New("friend request already exists")
	ErrRateLimited          = errors.New("rate limited")
	ErrSelfAction           = errors.New("cannot perform this action on yourself")
	ErrRoomNotFound         = errors.New("room not found")
	ErrRoomNotJoinable      = errors.New("room is not joinable")
)

type Profile struct {
	AccountID          string
	DisplayName        string
	FriendCode         string
	AvatarPreset       string
	PresenceVisibility string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

type ProfileUpdate struct {
	DisplayName        *string
	AvatarPreset       *string
	PresenceVisibility *string
}

type Friendship struct {
	PeerAccountID string
	CreatedAt     time.Time
}

type FriendRequest struct {
	ID            string
	FromAccountID string
	ToAccountID   string
	Status        string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type Block struct {
	BlockedAccountID string
	CreatedAt        time.Time
}

type RoomInviteInfo struct {
	RoomID         string
	HostAccountID  string
	Visibility     string
	ShareAvailable bool
	VoiceEnabled   bool
	MemberIDs      map[string]bool
}

type CreateRequestResult struct {
	Request      FriendRequest
	AutoAccepted bool
	Friendship   *Friendship
}

// Store persists native profiles, friendships, friend requests, and blocks.
type Store interface {
	GetOrCreateProfile(ctx context.Context, accountID, defaultFriendCode string, now time.Time) (*Profile, error)
	GetProfile(ctx context.Context, accountID string) (*Profile, error)
	GetProfiles(ctx context.Context, accountIDs []string) (map[string]Profile, error)
	GetProfileByFriendCode(ctx context.Context, canonicalCode string) (*Profile, error)
	UpdateProfile(ctx context.Context, accountID string, upd ProfileUpdate, now time.Time) (*Profile, error)
	SetFriendCode(ctx context.Context, accountID, newCanonicalCode string, now time.Time) (*Profile, error)

	ListFriendships(ctx context.Context, accountID string) ([]Friendship, error)
	AreFriends(ctx context.Context, a, b string) (bool, error)
	RemoveFriendship(ctx context.Context, a, b string) (bool, error)

	ListPendingRequests(ctx context.Context, accountID string) (incoming []FriendRequest, outgoing []FriendRequest, err error)
	GetFriendRequestByID(ctx context.Context, requestID string) (*FriendRequest, error)
	CreateFriendRequest(ctx context.Context, id, fromID, toID string, now time.Time) (*CreateRequestResult, error)
	AcceptFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, *Friendship, error)
	DeclineFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error)
	CancelFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error)

	ListBlocks(ctx context.Context, blockerID string) ([]Block, error)
	IsBlockedEitherWay(ctx context.Context, a, b string) (bool, error)
	AddBlock(ctx context.Context, blockerID, blockedID string, now time.Time) (wasFriends bool, err error)
	RemoveBlock(ctx context.Context, blockerID, blockedID string) error
}

// DiscordIdentityLookup returns the verified Discord user ID linked to an account, if any.
type DiscordIdentityLookup interface {
	GetCredentialSubject(ctx context.Context, accountID, provider string) (string, bool, error)
}

// RoomLookup resolves minimal v3 room metadata needed for invites and join requests,
// and mints short-lived temporary join tokens when invites or join requests are approved.
type RoomLookup interface {
	GetRoomInviteInfo(ctx context.Context, roomID string) (*RoomInviteInfo, error)
	IssueInviteJoinToken(ctx context.Context, roomID, issuedBy, targetAccountID string, ttl time.Duration) (string, error)
}
