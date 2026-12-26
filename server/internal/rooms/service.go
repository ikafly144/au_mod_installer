package rooms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/discordapi"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	createRateNamespace = "v3_room_create"
	createRateLimit     = int64(30)
	createRateWindow    = time.Minute
	shareRateNamespace  = "v3_room_share"
	shareRateLimit      = int64(15)
	shareRateWindow     = time.Minute
	discordOpTimeout    = 10 * time.Second
)

// ServiceOptions configures a v3 Server-Authoritative Rooms Service.
type ServiceOptions struct {
	Valkey         valkey.Store
	Limiter        *ratelimit.Limiter
	Discord        discordapi.Client
	Identity       DiscordIdentityResolver
	VoicePolicy    VoicePolicy
	Now            func() time.Time
	RoomTTL        time.Duration
	MemberTimeout  time.Duration
	ShareTTL       time.Duration
	ReaperInterval time.Duration
}

type roomLockEntry struct {
	mu   sync.Mutex
	refs int
}

// Service manages v3 Server-Authoritative rooms, Discord Lobby lifecycles, and SSE Pub/Sub events.
type Service struct {
	store          *store
	limiter        *ratelimit.Limiter
	discord        discordapi.Client
	identity       DiscordIdentityResolver
	policy         VoicePolicy
	now            func() time.Time
	roomTTL        time.Duration
	memberTimeout  time.Duration
	shareTTL       time.Duration
	reaperInterval time.Duration

	locksMu sync.Mutex
	locks   map[string]*roomLockEntry

	coPlayerMu       sync.RWMutex
	coPlayerRecorder func(ctx context.Context, accountIDs []string)

	reaperOnce sync.Once
	closeOnce  sync.Once
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

// RoomInviteSummary exposes minimal room metadata for friend invites and join requests.
type RoomInviteSummary struct {
	RoomID         string
	HostAccountID  string
	Visibility     string
	ShareAvailable bool
	VoiceEnabled   bool
	MemberIDs      map[string]bool
}

// SetCoPlayerRecorder registers a callback invoked when a member joins a room with >= 2 members.
func (s *Service) SetCoPlayerRecorder(fn func(ctx context.Context, accountIDs []string)) {
	s.coPlayerMu.Lock()
	s.coPlayerRecorder = fn
	s.coPlayerMu.Unlock()
}

func (s *Service) recordCoPlayers(ctx context.Context, members map[string]RoomMember) {
	if len(members) < 2 {
		return
	}
	s.coPlayerMu.RLock()
	fn := s.coPlayerRecorder
	s.coPlayerMu.RUnlock()
	if fn == nil {
		return
	}
	ids := make([]string, 0, len(members))
	for id := range members {
		ids = append(ids, id)
	}
	fn(ctx, ids)
}

// GetRoomInviteSummary returns minimal metadata for friend invites and join requests.
func (s *Service) GetRoomInviteSummary(ctx context.Context, roomID string) (*RoomInviteSummary, error) {
	room, hit, err := s.store.loadRoom(ctx, strings.TrimSpace(roomID))
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	memberIDs := make(map[string]bool, len(room.Members))
	for id := range room.Members {
		memberIDs[id] = true
	}
	return &RoomInviteSummary{
		RoomID:         room.ID,
		HostAccountID:  room.HostAccountID,
		Visibility:     room.Visibility,
		ShareAvailable: room.Share != nil && now.Before(room.Share.ExpiresAt),
		VoiceEnabled:   room.Voice.Enabled,
		MemberIDs:      memberIDs,
	}, nil
}

// NewService creates a v3 Rooms Service.
func NewService(opts ServiceOptions) (*Service, error) {
	if opts.Valkey == nil {
		return nil, fmt.Errorf("rooms valkey store is required")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	roomTTL := opts.RoomTTL
	if roomTTL <= 0 {
		roomTTL = DefaultRoomTTL
	}
	memberTimeout := opts.MemberTimeout
	if memberTimeout <= 0 {
		memberTimeout = DefaultMemberTimeout
	}
	shareTTL := opts.ShareTTL
	if shareTTL <= 0 {
		shareTTL = DefaultShareTTL
	}
	reaperInterval := opts.ReaperInterval
	if reaperInterval <= 0 {
		reaperInterval = DefaultReaperInterval
	}
	return &Service{
		store:          &store{vk: opts.Valkey},
		limiter:        opts.Limiter,
		discord:        opts.Discord,
		identity:       opts.Identity,
		policy:         opts.VoicePolicy,
		now:            nowFn,
		roomTTL:        roomTTL,
		memberTimeout:  memberTimeout,
		shareTTL:       shareTTL,
		reaperInterval: reaperInterval,
		locks:          make(map[string]*roomLockEntry),
		stopCh:         make(chan struct{}),
	}, nil
}

func (s *Service) lockRoom(roomID string) func() {
	s.locksMu.Lock()
	entry, ok := s.locks[roomID]
	if !ok {
		entry = &roomLockEntry{}
		s.locks[roomID] = entry
	}
	entry.refs++
	s.locksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.locks, roomID)
		}
		s.locksMu.Unlock()
	}
}

func generateLobbySecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate lobby secret: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func (s *Service) allowRate(ctx context.Context, namespace, key string, limit int64, window time.Duration) error {
	if s.limiter == nil {
		return nil
	}
	allowed, err := s.limiter.Allow(ctx, namespace, key, limit, window)
	if err != nil {
		return fmt.Errorf("rate limit check failed: %w", err)
	}
	if !allowed {
		return ErrRateLimited
	}
	return nil
}

func (s *Service) newEvent(evType string, room *Room, actorID, targetID string, now time.Time) rest.RoomEvent {
	return rest.RoomEvent{
		Type:            evType,
		Room:            room.toView(now, true),
		ActorAccountID:  actorID,
		TargetAccountID: targetID,
		Timestamp:       now,
	}
}

func (s *Service) bestEffortDeleteLobby(ctx context.Context, lobbyID string) {
	if s.discord == nil || lobbyID == "" {
		return
	}
	dCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discordOpTimeout)
	defer cancel()
	if err := s.discord.DeleteLobby(dCtx, lobbyID); err != nil {
		slog.WarnContext(ctx, "Best-effort Discord lobby delete failed", "lobby_id", lobbyID, "error", err)
	}
}

func (s *Service) bestEffortRemoveLobbyMember(ctx context.Context, lobbyID, discordUserID string) {
	if s.discord == nil || lobbyID == "" || discordUserID == "" {
		return
	}
	dCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discordOpTimeout)
	defer cancel()
	if err := s.discord.RemoveLobbyMember(dCtx, lobbyID, discordUserID); err != nil {
		slog.WarnContext(ctx, "Best-effort Discord lobby member removal failed", "lobby_id", lobbyID, "error", err)
	}
}

func (s *Service) bestEffortReleaseVCSlot(ctx context.Context, roomID string) {
	if s.policy == nil || roomID == "" {
		return
	}
	rCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.policy.ReleaseActiveVCRoom(rCtx, vcCapacityRoomKey(roomID)); err != nil {
		slog.WarnContext(ctx, "Best-effort active VC slot release failed", "room_id", roomID, "error", err)
	}
}

func (s *Service) CreateOrJoinRoom(ctx context.Context, accountID, clientVersion, ip string, req rest.RoomCreateRequest) (*rest.RoomSnapshotResponse, error) {
	if err := s.allowRate(ctx, createRateNamespace, accountID+":"+ip, createRateLimit, createRateWindow); err != nil {
		return nil, err
	}
	vis, ok := normalizeVisibility(req.Visibility)
	if !ok {
		return nil, fmt.Errorf("%w: invalid visibility", ErrInvalidInput)
	}
	roomKey := strings.TrimSpace(req.RoomKey)
	if roomKey != "" && !isValidRoomKeyHex(roomKey) {
		return nil, fmt.Errorf("%w: room_key must be 64 lowercase hex characters", ErrInvalidInput)
	}

	if roomKey != "" {
		for range 2 {
			candidateID := uuid.NewV7().String()
			acquired, err := s.store.setRoomKeyNX(ctx, roomKey, candidateID, s.roomTTL)
			if err != nil {
				return nil, err
			}
			if acquired {
				unlock := s.lockRoom(candidateID)
				defer unlock()
				room, err := s.createFreshRoom(ctx, candidateID, roomKey, accountID, vis, req)
				if err != nil {
					_ = s.store.delRoomKey(ctx, roomKey)
					return nil, err
				}
				return room.snapshotFor(accountID, s.now().UTC(), true), nil
			}

			existingID, hit, err := s.store.getRoomIDByKey(ctx, roomKey)
			if err != nil {
				return nil, err
			}
			if !hit || existingID == "" {
				continue
			}
			snap, err := s.JoinRoom(ctx, accountID, clientVersion, ip, existingID, rest.RoomJoinRequest{
				ClientID:     req.ClientID,
				HostClientID: req.HostClientID,
			})
			if errors.Is(err, ErrRoomNotFound) || errors.Is(err, ErrRoomClosed) {
				_ = s.store.delRoomKey(ctx, roomKey)
				continue
			}
			return snap, err
		}
		return nil, fmt.Errorf("%w: could not allocate room_key", ErrInvalidInput)
	}

	roomID := uuid.NewV7().String()
	unlock := s.lockRoom(roomID)
	defer unlock()
	room, err := s.createFreshRoom(ctx, roomID, "", accountID, vis, req)
	if err != nil {
		return nil, err
	}
	return room.snapshotFor(accountID, s.now().UTC(), true), nil
}

func (s *Service) createFreshRoom(ctx context.Context, roomID, roomKey, accountID, visibility string, req rest.RoomCreateRequest) (*Room, error) {
	now := s.now().UTC()
	room := &Room{
		ID:                    roomID,
		RoomKey:               roomKey,
		State:                 rest.RoomStateLobby,
		Version:               1,
		Visibility:            visibility,
		HostAccountID:         accountID,
		EffectiveHostClientID: req.ClientID,
		Room:                  req.Room,
		Voice: RoomVoice{
			Config: cloneStringMap(req.VoiceConfig),
		},
		Members: map[string]RoomMember{
			accountID: {
				AccountID:    accountID,
				ClientID:     req.ClientID,
				HostClientID: req.HostClientID,
				Role:         rest.RoomRoleHost,
				JoinedAt:     now,
				LastSeenAt:   now,
			},
		},
		CreatedAt: now,
		UpdatedAt: now,
		ExpiresAt: now.Add(s.roomTTL),
	}
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return room, nil
}

func (s *Service) GetRoom(ctx context.Context, accountID, roomID string) (*rest.RoomSnapshotResponse, error) {
	room, hit, err := s.store.loadRoom(ctx, strings.TrimSpace(roomID))
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if _, isMember := room.Members[accountID]; isMember {
		return room.snapshotFor(accountID, now, true), nil
	}
	hasActiveShare := room.Share != nil && now.Before(room.Share.ExpiresAt)
	if room.Visibility == rest.RoomVisibilityPublic || hasActiveShare {
		return room.snapshotFor(accountID, now, false), nil
	}
	return nil, ErrForbidden
}

func (s *Service) JoinRoom(ctx context.Context, accountID, clientVersion, _ string, roomID string, req rest.RoomJoinRequest) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, ErrRoomNotFound
	}
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}

	member, alreadyMember := room.Members[accountID]
	if !alreadyMember && len(room.Members) >= MaxRoomMembers {
		return nil, ErrRoomFull
	}

	if !alreadyMember {
		role := rest.RoomRoleMember
		if room.HostAccountID == accountID {
			role = rest.RoomRoleHost
		}
		member = RoomMember{
			AccountID:    accountID,
			ClientID:     req.ClientID,
			HostClientID: req.HostClientID,
			Role:         role,
			JoinedAt:     now,
			LastSeenAt:   now,
		}
	} else {
		if req.ClientID > 0 {
			member.ClientID = req.ClientID
		}
		if req.HostClientID > 0 {
			member.HostClientID = req.HostClientID
		}
		member.LastSeenAt = now
	}

	evType := rest.RoomEventMemberJoined
	if alreadyMember {
		evType = rest.RoomEventUpdated
	}

	room.Members[accountID] = member
	if room.HostAccountID != accountID && req.ClientID > 0 && req.HostClientID == req.ClientID {
		curHost := room.Members[room.HostAccountID]
		if curHost.ClientID != req.HostClientID && (curHost.HostClientID == req.HostClientID || curHost.HostClientID == 0) {
			setHostMember(room, accountID)
			member = room.Members[accountID]
			evType = rest.RoomEventHostChanged
		}
	}

	if room.Voice.Enabled && room.Voice.Entitled && !member.InVoice {
		if s.policy != nil {
			allowed, err := s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, ErrFeatureNotEnabled
			}
		}
		if s.discord != nil && s.identity != nil && room.Voice.DiscordLobbyID != "" {
			discordUID, err := s.identity.ResolveDiscordSDKUserID(ctx, accountID)
			if err != nil {
				slog.WarnContext(ctx, "Could not resolve Discord user ID for room voice join", "room_id", room.ID, "account_id", accountID, "error", err)
			} else {
				meta := map[string]string{"role": member.Role}
				if member.ClientID > 0 {
					meta["client_id"] = fmt.Sprintf("%d", member.ClientID)
				}
				if _, err := s.discord.AddLobbyMember(ctx, room.Voice.DiscordLobbyID, discordUID, meta, 0); err != nil {
					return nil, fmt.Errorf("%w: add lobby member: %v", ErrDiscordUpstream, err)
				}
				member.DiscordUserID = discordUID
				member.InVoice = true
			}
		}
	}

	room.Members[accountID] = member
	room.Version++
	room.UpdatedAt = now
	room.ExpiresAt = now.Add(s.roomTTL)
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	s.recordCoPlayers(ctx, room.Members)
	s.store.publishEvent(ctx, room.ID, s.newEvent(evType, room, accountID, accountID, now))
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) Heartbeat(ctx context.Context, accountID, clientVersion, _ string, roomID string, req rest.RoomHeartbeatRequest) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	member, ok := room.Members[accountID]
	if !ok {
		return nil, ErrNotMember
	}

	evType := ""
	if req.ClientID > 0 && req.ClientID != member.ClientID {
		member.ClientID = req.ClientID
		if room.HostAccountID == accountID {
			room.EffectiveHostClientID = member.ClientID
		}
		evType = rest.RoomEventUpdated
	}
	if req.HostClientID > 0 {
		member.HostClientID = req.HostClientID
	}
	member.LastSeenAt = now
	room.Members[accountID] = member

	if room.HostAccountID == accountID {
		if req.State != "" {
			if req.State != rest.RoomStateLobby && req.State != rest.RoomStateInMatch {
				return nil, fmt.Errorf("%w: invalid room state", ErrInvalidInput)
			}
			if room.State != req.State {
				room.State = req.State
				evType = rest.RoomEventUpdated
			}
		}
		if req.Visibility != "" {
			if req.Visibility != rest.RoomVisibilityPublic && req.Visibility != rest.RoomVisibilityInviteOnly {
				return nil, fmt.Errorf("%w: invalid room visibility", ErrInvalidInput)
			}
			if room.Visibility != req.Visibility {
				room.Visibility = req.Visibility
				evType = rest.RoomEventUpdated
			}
		}
		if req.Room != nil {
			room.Room = *req.Room
			evType = rest.RoomEventUpdated
		}
		if req.HostClientID > 0 && req.HostClientID != member.ClientID {
			for otherID, other := range room.Members {
				if otherID != accountID && other.ClientID == req.HostClientID {
					setHostMember(room, otherID)
					evType = rest.RoomEventHostChanged
					break
				}
			}
		}
		if room.Share != nil {
			refreshed, err := s.store.refreshShareAupackTTL(ctx, room.ID, s.shareTTL)
			if err != nil {
				slog.WarnContext(ctx, "Failed to refresh room share aupack TTL", "room_id", room.ID, "error", err)
			} else if refreshed {
				room.Share.ExpiresAt = now.Add(s.shareTTL)
			} else {
				room.Share = nil
				evType = rest.RoomEventUpdated
			}
		}
	}

	if room.Voice.Enabled && room.Voice.Entitled && !member.InVoice {
		allowed := true
		if accountID != room.HostAccountID && s.policy != nil {
			var policyErr error
			allowed, policyErr = s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
			if policyErr != nil {
				slog.WarnContext(ctx, "Guest join policy check failed during heartbeat voice retry", "room_id", room.ID, "account_id", accountID, "error", policyErr)
				allowed = false
			}
		}
		if allowed && s.discord != nil && s.identity != nil && room.Voice.DiscordLobbyID != "" {
			discordUID, idErr := s.identity.ResolveDiscordSDKUserID(ctx, accountID)
			if idErr != nil {
				slog.WarnContext(ctx, "Could not resolve Discord user ID during heartbeat voice retry", "room_id", room.ID, "account_id", accountID, "error", idErr)
			} else {
				meta := map[string]string{"role": member.Role}
				if member.ClientID > 0 {
					meta["client_id"] = fmt.Sprintf("%d", member.ClientID)
				}
				if _, addErr := s.discord.AddLobbyMember(ctx, room.Voice.DiscordLobbyID, discordUID, meta, 0); addErr != nil {
					slog.WarnContext(ctx, "Failed to add member to Discord lobby during heartbeat retry", "room_id", room.ID, "account_id", accountID, "error", addErr)
				} else {
					member = room.Members[accountID]
					member.DiscordUserID = discordUID
					member.InVoice = true
					room.Members[accountID] = member
					if evType == "" {
						evType = rest.RoomEventUpdated
					}
				}
			}
		}
	}

	var lobbyToDelete string
	if room.Voice.Enabled && s.policy != nil {
		touched, err := s.policy.TouchActiveVCRoom(ctx, vcCapacityRoomKey(room.ID))
		if err != nil {
			slog.WarnContext(ctx, "Failed to touch active VC room slot", "room_id", room.ID, "error", err)
		} else if !touched {
			maxRooms, capErr := s.policy.GlobalMaxActiveVCRooms(ctx)
			reacquired := false
			if capErr == nil {
				ok, acqErr := s.policy.AcquireActiveVCRoom(ctx, vcCapacityRoomKey(room.ID), maxRooms)
				reacquired = acqErr == nil && ok
			}
			if !reacquired {
				lobbyToDelete = room.Voice.DiscordLobbyID
				clearRoomVoice(room)
				evType = rest.RoomEventVoiceUpdated
			}
		}
	}

	room.UpdatedAt = now
	room.ExpiresAt = now.Add(s.roomTTL)
	if evType != "" {
		room.Version++
	}
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	if lobbyToDelete != "" {
		s.bestEffortDeleteLobby(ctx, lobbyToDelete)
	}
	if evType != "" {
		s.store.publishEvent(ctx, room.ID, s.newEvent(evType, room, accountID, "", now))
	}
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) LeaveRoom(ctx context.Context, accountID, roomID string) error {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return err
	}
	if !hit {
		return ErrRoomNotFound
	}
	member, ok := room.Members[accountID]
	if !ok {
		return ErrNotMember
	}
	now := s.now().UTC()
	delete(room.Members, accountID)

	if len(room.Members) == 0 {
		s.closeRoomLocked(ctx, room, accountID, now)
		return nil
	}

	evType := rest.RoomEventMemberLeft
	targetID := accountID
	if room.HostAccountID == accountID {
		newHost := promoteOldestMember(room)
		evType = rest.RoomEventHostChanged
		targetID = newHost
	}
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return err
	}
	if member.InVoice && room.Voice.DiscordLobbyID != "" {
		s.bestEffortRemoveLobbyMember(ctx, room.Voice.DiscordLobbyID, member.DiscordUserID)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(evType, room, accountID, targetID, now))
	return nil
}

func (s *Service) CloseRoom(ctx context.Context, accountID, roomID string) error {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return err
	}
	if !hit {
		return ErrRoomNotFound
	}
	if room.HostAccountID != accountID {
		return ErrNotHost
	}
	s.closeRoomLocked(ctx, room, accountID, s.now().UTC())
	return nil
}

func (s *Service) closeRoomLocked(ctx context.Context, room *Room, actorID string, now time.Time) {
	lobbyID := room.Voice.DiscordLobbyID
	wasVoiceEnabled := room.Voice.Enabled
	room.State = rest.RoomStateClosed
	room.Version++
	room.UpdatedAt = now
	clearRoomVoice(room)

	if err := s.store.deleteRoom(ctx, room); err != nil {
		slog.WarnContext(ctx, "Failed to delete closed v3 room from Valkey", "room_id", room.ID, "error", err)
	}
	if wasVoiceEnabled {
		s.bestEffortReleaseVCSlot(ctx, room.ID)
	}
	if lobbyID != "" {
		s.bestEffortDeleteLobby(ctx, lobbyID)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventClosed, room, actorID, "", now))
}

func (s *Service) TransferHost(ctx context.Context, accountID, roomID, targetAccountID string) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	targetAccountID = strings.TrimSpace(targetAccountID)
	if targetAccountID == "" {
		return nil, fmt.Errorf("%w: target_account_id is required", ErrInvalidInput)
	}
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if room.HostAccountID != accountID {
		return nil, ErrNotHost
	}
	if _, ok := room.Members[targetAccountID]; !ok {
		return nil, ErrNotMember
	}

	setHostMember(room, targetAccountID)
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventHostChanged, room, accountID, targetAccountID, now))
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) KickMember(ctx context.Context, accountID, roomID, targetAccountID string) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	targetAccountID = strings.TrimSpace(targetAccountID)
	if targetAccountID == "" {
		return nil, fmt.Errorf("%w: target_account_id is required", ErrInvalidInput)
	}
	if targetAccountID == accountID {
		return nil, fmt.Errorf("%w: host cannot kick self", ErrInvalidInput)
	}
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if room.HostAccountID != accountID {
		return nil, ErrNotHost
	}
	target, ok := room.Members[targetAccountID]
	if !ok {
		return nil, ErrNotMember
	}

	delete(room.Members, targetAccountID)
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	if target.InVoice && room.Voice.DiscordLobbyID != "" {
		s.bestEffortRemoveLobbyMember(ctx, room.Voice.DiscordLobbyID, target.DiscordUserID)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventMemberLeft, room, accountID, targetAccountID, now))
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) UpdateVoice(ctx context.Context, accountID, clientVersion, _ string, roomID string, req rest.RoomVoiceUpdateRequest) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if room.HostAccountID != accountID {
		return nil, ErrNotHost
	}

	if req.Config != nil {
		room.Voice.Config = cloneStringMap(req.Config)
	}

	wantEnabled := room.Voice.Enabled
	if req.Enabled != nil {
		wantEnabled = *req.Enabled
	}

	var lobbyToDelete string
	releaseSlot := false

	switch {
	case !room.Voice.Enabled && wantEnabled:
		var maxRooms int64
		if s.policy != nil {
			allowed, capVal, err := s.policy.CheckHostEnable(ctx, accountID, clientVersion)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, ErrFeatureNotEnabled
			}
			maxRooms = capVal
			acquired, err := s.policy.AcquireActiveVCRoom(ctx, vcCapacityRoomKey(room.ID), maxRooms)
			if err != nil {
				return nil, err
			}
			if !acquired {
				return nil, ErrVCCapacityReached
			}
		}
		if s.discord == nil || s.identity == nil {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			return nil, ErrDiscordNotConfigured
		}

		hostUID, err := s.identity.ResolveDiscordSDKUserID(ctx, room.HostAccountID)
		if err != nil {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			return nil, fmt.Errorf("%w: resolve host discord user id: %v", ErrDiscordUpstream, err)
		}
		lobbySecret, err := generateLobbySecret()
		if err != nil {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			return nil, err
		}

		members := make([]discordapi.LobbyMember, 0, len(room.Members))
		resolvedUIDs := map[string]string{room.HostAccountID: hostUID}
		for accID, m := range room.Members {
			uid := resolvedUIDs[accID]
			if uid == "" {
				uid, err = s.identity.ResolveDiscordSDKUserID(ctx, accID)
				if err != nil {
					slog.WarnContext(ctx, "Skipping member during VC lobby creation (Discord user ID unresolved)", "room_id", room.ID, "account_id", accID, "error", err)
					continue
				}
				resolvedUIDs[accID] = uid
			}
			meta := map[string]string{"role": m.Role}
			if m.ClientID > 0 {
				meta["client_id"] = fmt.Sprintf("%d", m.ClientID)
			}
			members = append(members, discordapi.LobbyMember{ID: uid, Metadata: meta})
		}

		lobby, err := s.discord.CreateOrUpdateLobby(ctx, discordapi.CreateOrUpdateLobbyRequest{
			Secret:             lobbySecret,
			Metadata:           cloneStringMap(room.Voice.Config),
			Members:            members,
			IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
		})
		if err != nil {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			return nil, fmt.Errorf("%w: create discord lobby: %v", ErrDiscordUpstream, err)
		}

		room.Voice.Enabled = true
		room.Voice.Entitled = true
		room.Voice.DiscordLobbyID = lobby.ID
		room.Voice.DiscordLobbySecret = lobbySecret
		for accID, uid := range resolvedUIDs {
			m := room.Members[accID]
			m.DiscordUserID = uid
			m.InVoice = true
			room.Members[accID] = m
		}

	case room.Voice.Enabled && !wantEnabled:
		lobbyToDelete = room.Voice.DiscordLobbyID
		releaseSlot = true
		clearRoomVoice(room)

	case room.Voice.Enabled && req.Config != nil && s.discord != nil && room.Voice.DiscordLobbySecret != "":
		if _, err := s.discord.CreateOrUpdateLobby(ctx, discordapi.CreateOrUpdateLobbyRequest{
			Secret:             room.Voice.DiscordLobbySecret,
			Metadata:           cloneStringMap(room.Voice.Config),
			IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
		}); err != nil {
			slog.WarnContext(ctx, "Failed to sync Discord lobby metadata update", "room_id", room.ID, "error", err)
		}
	}

	room.Version++
	room.UpdatedAt = now
	room.ExpiresAt = now.Add(s.roomTTL)
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	if releaseSlot {
		s.bestEffortReleaseVCSlot(ctx, room.ID)
	}
	if lobbyToDelete != "" {
		s.bestEffortDeleteLobby(ctx, lobbyToDelete)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) PutShare(ctx context.Context, accountID, ip, roomID string, aupack []byte, visibility string, roomInfo *rest.RoomInfo) (*RoomShare, error) {
	if err := s.allowRate(ctx, shareRateNamespace, accountID+":"+ip, shareRateLimit, shareRateWindow); err != nil {
		return nil, err
	}
	if len(aupack) == 0 || len(aupack) > MaxShareAupackBytes {
		return nil, fmt.Errorf("%w: invalid aupack size", ErrInvalidInput)
	}
	vis := ""
	if visibility != "" {
		var ok bool
		vis, ok = normalizeVisibility(visibility)
		if !ok {
			return nil, fmt.Errorf("%w: invalid visibility", ErrInvalidInput)
		}
	}

	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if room.HostAccountID != accountID {
		return nil, ErrNotHost
	}

	if err := s.store.saveShareAupack(ctx, room.ID, aupack, s.shareTTL); err != nil {
		return nil, err
	}
	share := &RoomShare{ExpiresAt: now.Add(s.shareTTL)}
	room.Share = share
	if vis != "" {
		room.Visibility = vis
	}
	if roomInfo != nil {
		room.Room = *roomInfo
	}
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return nil, err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return share, nil
}

func (s *Service) DeleteShare(ctx context.Context, accountID, roomID string) error {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return err
	}
	if !hit {
		return ErrRoomNotFound
	}
	if room.HostAccountID != accountID {
		return ErrNotHost
	}
	if err := s.store.deleteShareAupack(ctx, room.ID); err != nil {
		return err
	}
	now := s.now().UTC()
	room.Share = nil
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return nil
}

func (s *Service) GetJoinMeta(ctx context.Context, roomID string) (*Room, error) {
	room, hit, err := s.store.loadRoom(ctx, strings.TrimSpace(roomID))
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, ErrRoomClosed
	}
	if room.Share == nil {
		return nil, ErrShareNotFound
	}
	if !now.Before(room.Share.ExpiresAt) {
		return nil, ErrShareExpired
	}
	return room, nil
}

func (s *Service) GetJoinDownload(ctx context.Context, roomID string) (*rest.RoomJoinDownloadResponse, error) {
	room, err := s.GetJoinMeta(ctx, roomID)
	if err != nil {
		return nil, err
	}
	aupack, hit, err := s.store.loadShareAupack(ctx, room.ID)
	if err != nil {
		return nil, err
	}
	if !hit {
		return nil, ErrShareExpired
	}
	return &rest.RoomJoinDownloadResponse{
		RoomID:       room.ID,
		Aupack:       aupack,
		Room:         room.Room,
		VoiceEnabled: room.Voice.Enabled,
		ExpiresAt:    room.Share.ExpiresAt,
	}, nil
}

func (s *Service) SubscribeEvents(ctx context.Context, accountID, roomID string) (*rest.RoomSnapshotResponse, <-chan rest.RoomEvent, func(), error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, nil, nil, ErrRoomNotFound
	}
	subCtx, cancelSub := context.WithCancel(ctx)
	rawCh, rawUnsub, err := s.store.subscribeEvents(subCtx, roomID)
	if err != nil {
		cancelSub()
		return nil, nil, nil, err
	}
	cleanup := func() {
		cancelSub()
		rawUnsub()
	}

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		cleanup()
		return nil, nil, nil, err
	}
	if !hit {
		cleanup()
		return nil, nil, nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		cleanup()
		return nil, nil, nil, ErrRoomClosed
	}
	if _, ok := room.Members[accountID]; !ok {
		cleanup()
		return nil, nil, nil, ErrNotMember
	}

	initial := room.snapshotFor(accountID, now, true)
	out := make(chan rest.RoomEvent, 32)
	done := make(chan struct{})
	var unsubOnce sync.Once
	unsub := func() {
		unsubOnce.Do(cleanup)
		<-done
	}

	go func() {
		defer close(done)
		defer close(out)
		for msg := range rawCh {
			var ev rest.RoomEvent
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				slog.WarnContext(ctx, "Failed to decode v3 room SSE event", "room_id", roomID, "error", err)
				continue
			}
			select {
			case out <- ev:
			case <-subCtx.Done():
				return
			default:
			}
		}
	}()

	return initial, out, unsub, nil
}

func setHostMember(room *Room, newHostID string) {
	for id, m := range room.Members {
		if id == newHostID {
			m.Role = rest.RoomRoleHost
			room.EffectiveHostClientID = m.ClientID
		} else {
			m.Role = rest.RoomRoleMember
		}
		room.Members[id] = m
	}
	room.HostAccountID = newHostID
}

func promoteOldestMember(room *Room) string {
	ids := make([]string, 0, len(room.Members))
	for id := range room.Members {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		ma, mb := room.Members[a], room.Members[b]
		if cmp := ma.JoinedAt.Compare(mb.JoinedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a, b)
	})
	if len(ids) == 0 {
		room.HostAccountID = ""
		room.EffectiveHostClientID = 0
		return ""
	}
	setHostMember(room, ids[0])
	return ids[0]
}

func clearRoomVoice(room *Room) {
	room.Voice.Enabled = false
	room.Voice.Entitled = false
	room.Voice.DiscordLobbyID = ""
	room.Voice.DiscordLobbySecret = ""
	for id, m := range room.Members {
		m.InVoice = false
		room.Members[id] = m
	}
}
