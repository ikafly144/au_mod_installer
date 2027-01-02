package rooms

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	DefaultRoomTTL            = 10 * time.Minute
	DefaultMemberTimeout      = 90 * time.Second
	DefaultShareTTL           = 30 * time.Minute
	DefaultShareLinkTTL       = 15 * time.Minute
	DefaultJoinTokenRetention = 1 * time.Hour
	DefaultReaperInterval     = 15 * time.Second
	DefaultLobbyCreatingLease = 20 * time.Second
	DefaultPendingDeleteTTL   = 24 * time.Hour
	MaxPendingDeleteAttempts  = 10
	MaxInitialLobbyMembers    = 25
	MaxRoomMembers            = 32
	MaxShareAupackBytes       = 10 << 20 // 10 MiB
	RoomSSEKeepaliveInterval  = 25 * time.Second
	RoomSSEWriteTimeout       = 10 * time.Second

	JoinTokenKindShare   = "share"
	JoinTokenKindDiscord = "discord"
	JoinTokenKindInvite  = "invite"
)

var (
	ErrInvalidInput         = errors.New("invalid room input")
	ErrRoomNotFound         = errors.New("room not found")
	ErrRoomClosed           = errors.New("room closed")
	ErrRoomFull             = errors.New("room member limit reached")
	ErrNotMember            = errors.New("caller is not a room member")
	ErrNotHost              = errors.New("caller is not room host")
	ErrForbidden            = errors.New("forbidden")
	ErrRateLimited          = errors.New("rate limited")
	ErrFeatureNotEnabled    = errors.New("feature not enabled")
	ErrVCCapacityReached    = errors.New("active vc room capacity reached")
	ErrDiscordNotConfigured = errors.New("discord integration not configured")
	ErrDiscordUpstream      = errors.New("discord upstream error")
	ErrShareNotFound        = errors.New("shared game not found")
	ErrShareExpired         = errors.New("shared game expired")
	ErrJoinTokenNotFound    = errors.New("join link not found")
	ErrJoinTokenExpired     = errors.New("join link expired")
)

// VoicePolicy enforces feature flags and global active VC room capacity.
type VoicePolicy interface {
	CheckHostEnable(ctx context.Context, accountID, clientVersion string) (allowed bool, maxRooms int64, err error)
	GlobalMaxActiveVCRooms(ctx context.Context) (int64, error)
	CheckGuestJoin(ctx context.Context, accountID, clientVersion string) (bool, error)
	AcquireActiveVCRoom(ctx context.Context, roomKey string, maxRooms int64) (bool, error)
	TouchActiveVCRoom(ctx context.Context, roomKey string) (bool, error)
	ReleaseActiveVCRoom(ctx context.Context, roomKey string) error
}

// DiscordIdentityResolver returns a server-verified Discord SDK user ID (snowflake) for an account.
type DiscordIdentityResolver interface {
	ResolveDiscordSDKUserID(ctx context.Context, accountID string) (string, error)
}

type RoomMember struct {
	AccountID       string    `json:"account_id"`
	DiscordUserID   string    `json:"discord_user_id,omitempty"`
	ClientID        int       `json:"client_id"`
	HostClientID    int       `json:"host_client_id,omitempty"`
	ClientVersion   string    `json:"client_version,omitempty"`
	Role            string    `json:"role"`
	VoiceStatus     string    `json:"voice_status,omitempty"`
	VoiceError      string    `json:"voice_error,omitempty"`
	VoiceRetryAfter time.Time `json:"voice_retry_after,omitzero"`
	VoiceAttempts   int       `json:"voice_attempts,omitempty"`
	InVoiceLegacy   bool      `json:"in_voice,omitempty"`
	Attested        bool      `json:"attested"`
	JoinedAt        time.Time `json:"joined_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
}

type RoomVoiceLobby struct {
	ID                 string    `json:"id,omitempty"`
	Status             string    `json:"status,omitempty"`
	Generation         uint64    `json:"generation,omitempty"`
	CreatingLeaseUntil time.Time `json:"creating_lease_until,omitzero"`
	AttemptCount       int       `json:"attempt_count,omitempty"`
	RecreatedOn404     bool      `json:"recreated_on_404,omitempty"`
	ErrorCode          string    `json:"error_code,omitempty"`
	ErrorMessage       string    `json:"error_message,omitempty"`
	ErrorPermanent     bool      `json:"error_permanent,omitempty"`
	RetryAfter         time.Time `json:"retry_after,omitzero"`
	CreatedAt          time.Time `json:"created_at,omitzero"`
	UpdatedAt          time.Time `json:"updated_at,omitzero"`
	LastSyncedAt       time.Time `json:"last_synced_at,omitzero"`
}

type RoomVoice struct {
	DesiredEnabled       bool              `json:"desired_enabled,omitempty"`
	Enabled              bool              `json:"enabled"`
	Entitled             bool              `json:"entitled"`
	Lobby                RoomVoiceLobby    `json:"lobby,omitzero"`
	LegacyDiscordLobbyID string            `json:"discord_lobby_id,omitempty"`
	Config               map[string]string `json:"config,omitempty"`
}

// migrateLegacyFields converts pre-redesign Valkey JSON fields (discord_lobby_id, in_voice)
// into the structured RoomVoice.Lobby and RoomMember.VoiceStatus fields upon load.
func (r *Room) migrateLegacyFields() {
	if r == nil {
		return
	}
	if r.Voice.LegacyDiscordLobbyID != "" {
		if r.Voice.Lobby.ID == "" {
			r.Voice.Lobby.ID = r.Voice.LegacyDiscordLobbyID
		}
		if r.Voice.Lobby.Status == "" || r.Voice.Lobby.Status == rest.VoiceLobbyStatusNone {
			if r.Voice.Enabled {
				r.Voice.Lobby.Status = rest.VoiceLobbyStatusActive
				r.Voice.DesiredEnabled = true
			}
		}
		r.Voice.LegacyDiscordLobbyID = ""
	}
	for accID, m := range r.Members {
		if m.InVoiceLegacy {
			if m.VoiceStatus == "" || m.VoiceStatus == rest.MemberVoiceStatusNone {
				m.VoiceStatus = rest.MemberVoiceStatusJoined
			}
			m.InVoiceLegacy = false
			r.Members[accID] = m
		}
	}
}

type RoomShareLink struct {
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RoomShare struct {
	Generation   uint64         `json:"generation"`
	ExpiresAt    time.Time      `json:"expires_at"`
	FriendsOpen  bool           `json:"friends_open"`
	DiscordToken string         `json:"discord_token,omitempty"`
	ActiveLink   *RoomShareLink `json:"active_link,omitempty"`
}

type JoinTokenRecord struct {
	Token           string    `json:"token"`
	RoomID          string    `json:"room_id,omitempty"`
	Kind            string    `json:"kind,omitempty"`
	ShareGeneration uint64    `json:"share_generation,omitempty"`
	IssuedBy        string    `json:"issued_by,omitempty"`
	TargetAccountID string    `json:"target_account_id,omitempty"`
	CreatedAt       time.Time `json:"created_at,omitzero"`
	ExpiresAt       time.Time `json:"expires_at,omitzero"`
	Revoked         bool      `json:"revoked,omitempty"`
}

type Room struct {
	ID                    string                `json:"id"`
	RoomKey               string                `json:"room_key,omitempty"`
	State                 string                `json:"state"`
	Version               uint64                `json:"version"`
	Visibility            string                `json:"visibility"`
	HostAccountID         string                `json:"host_account_id"`
	EffectiveHostClientID int                   `json:"effective_host_client_id"`
	Room                  rest.RoomInfo         `json:"room"`
	Voice                 RoomVoice             `json:"voice"`
	ShareGeneration       uint64                `json:"share_generation,omitempty"`
	Share                 *RoomShare            `json:"share,omitempty"`
	Members               map[string]RoomMember `json:"members"`
	CreatedAt             time.Time             `json:"created_at"`
	UpdatedAt             time.Time             `json:"updated_at"`
	ExpiresAt             time.Time             `json:"expires_at"`
}

func isValidRoomKeyHex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return false
		}
	}
	return true
}

func normalizeVisibility(v string) (string, bool) {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "", rest.RoomVisibilityInviteOnly:
		return rest.RoomVisibilityInviteOnly, true
	case rest.RoomVisibilityPublic:
		return rest.RoomVisibilityPublic, true
	default:
		return "", false
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	maps.Copy(dst, src)
	return dst
}

func (r *Room) toView(now time.Time, includePrivate bool, includeHostSecrets bool) rest.RoomView {
	roomInfo := r.Room
	if !includePrivate {
		roomInfo.LobbyCode = ""
		roomInfo.ServerIP = ""
		roomInfo.ServerPort = 0
		roomInfo.MatchMakerIp = ""
		roomInfo.MatchMakerPort = 0
	}
	view := rest.RoomView{
		RoomID:                r.ID,
		State:                 r.State,
		Version:               r.Version,
		Visibility:            r.Visibility,
		HostAccountID:         r.HostAccountID,
		EffectiveHostClientID: r.EffectiveHostClientID,
		Room:                  roomInfo,
		Voice: rest.RoomVoiceView{
			Enabled:  r.Voice.Enabled,
			Entitled: r.Voice.Entitled,
			Config:   cloneStringMap(r.Voice.Config),
		},
		Members:   []rest.RoomMemberView{},
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		ExpiresAt: r.ExpiresAt,
	}
	if r.Share != nil && now.Before(r.Share.ExpiresAt) {
		sv := &rest.RoomShareView{
			Available:       true,
			FriendsOpen:     r.Share.FriendsOpen,
			ShareGeneration: r.Share.Generation,
			ExpiresAt:       r.Share.ExpiresAt,
		}
		if includeHostSecrets {
			if r.Share.FriendsOpen && r.Share.DiscordToken != "" {
				sv.DiscordJoinURL = "/join/" + r.Share.DiscordToken
			}
			if r.Share.ActiveLink != nil && r.Share.ActiveLink.Token != "" && now.Before(r.Share.ActiveLink.ExpiresAt) {
				sv.JoinLink = &rest.RoomJoinLinkView{
					URL:       "/join/" + r.Share.ActiveLink.Token,
					CreatedAt: r.Share.ActiveLink.CreatedAt,
					ExpiresAt: r.Share.ActiveLink.ExpiresAt,
				}
			}
		}
		view.Share = sv
	}
	if includePrivate {
		view.RoomKey = r.RoomKey
		status := r.Voice.Lobby.Status
		if status == "" {
			status = rest.VoiceLobbyStatusNone
		}
		view.Voice.Lobby = &rest.RoomVoiceLobbyView{
			ID:             r.Voice.Lobby.ID,
			Status:         status,
			AttemptCount:   r.Voice.Lobby.AttemptCount,
			ErrorCode:      r.Voice.Lobby.ErrorCode,
			ErrorPermanent: r.Voice.Lobby.ErrorPermanent,
			RetryAfter:     r.Voice.Lobby.RetryAfter,
			CreatedAt:      r.Voice.Lobby.CreatedAt,
			UpdatedAt:      r.Voice.Lobby.UpdatedAt,
			LastSyncedAt:   r.Voice.Lobby.LastSyncedAt,
		}
		members := make([]rest.RoomMemberView, 0, len(r.Members))
		for _, m := range r.Members {
			vs := m.VoiceStatus
			if vs == "" {
				vs = rest.MemberVoiceStatusNone
			}
			members = append(members, rest.RoomMemberView{
				AccountID:     m.AccountID,
				DiscordUserID: m.DiscordUserID,
				ClientID:      m.ClientID,
				Role:          m.Role,
				VoiceStatus:   vs,
				VoiceError:    m.VoiceError,
				Attested:      m.Attested,
				JoinedAt:      m.JoinedAt,
				LastSeenAt:    m.LastSeenAt,
			})
		}
		slices.SortFunc(members, func(a, b rest.RoomMemberView) int {
			if cmp := a.JoinedAt.Compare(b.JoinedAt); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.AccountID, b.AccountID)
		})
		view.Members = members
	}
	return view
}

func (r *Room) snapshotFor(accountID string, now time.Time, includePrivate bool) *rest.RoomSnapshotResponse {
	role := ""
	isHost := false
	if m, ok := r.Members[accountID]; ok {
		role = m.Role
		isHost = r.HostAccountID == accountID
	}
	return &rest.RoomSnapshotResponse{
		Room:             r.toView(now, includePrivate, includePrivate && isHost),
		SelfRole:         role,
		IsAuthorizedHost: isHost,
	}
}

func (r *Room) nextCheckScore(memberTimeout time.Duration) int64 {
	earliest := r.ExpiresAt
	if r.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating && !r.Voice.Lobby.CreatingLeaseUntil.IsZero() && r.Voice.Lobby.CreatingLeaseUntil.Before(earliest) {
		earliest = r.Voice.Lobby.CreatingLeaseUntil
	}
	if r.Share != nil && r.Share.ActiveLink != nil && !r.Share.ActiveLink.ExpiresAt.IsZero() && r.Share.ActiveLink.ExpiresAt.Before(earliest) {
		earliest = r.Share.ActiveLink.ExpiresAt
	}
	for _, m := range r.Members {
		due := m.LastSeenAt.Add(memberTimeout)
		if due.Before(earliest) {
			earliest = due
		}
		if r.Voice.Enabled && r.Voice.Lobby.Status == rest.VoiceLobbyStatusActive {
			if m.VoiceStatus == rest.MemberVoiceStatusPending {
				if !m.LastSeenAt.IsZero() && m.LastSeenAt.Before(earliest) {
					earliest = m.LastSeenAt
				}
			} else if m.VoiceStatus == rest.MemberVoiceStatusFailed && !m.VoiceRetryAfter.IsZero() && m.VoiceRetryAfter.Before(earliest) {
				earliest = m.VoiceRetryAfter
			}
		}
	}
	return earliest.Unix()
}
