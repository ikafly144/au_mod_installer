package friends

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/ratelimit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	presenceKeyPrefix       = "v3:presence:"
	recentPlayersKeyPrefix  = "v3:recent_players:"
	userEventsChannelPrefix = "v3:user_events:"
	roomJoinReqKeyPrefix    = "v3:room_join_req:"

	codeRotateRateNS    = "v3_friend_code_rotate"
	codeRotateRateLimit = int64(5)
	codeRotateWindow    = time.Hour

	presenceRateNS    = "v3_presence_update"
	presenceRateLimit = int64(60)
	presenceWindow    = time.Minute

	friendReqRateNS    = "v3_friend_req"
	friendReqRateLimit = int64(20)
	friendReqWindow    = time.Minute

	roomInviteRateNS    = "v3_room_invite"
	roomInviteRateLimit = int64(30)
	roomInviteWindow    = time.Minute

	roomJoinReqRateNS    = "v3_room_join_req"
	roomJoinReqRateLimit = int64(20)
	roomJoinReqWindow    = time.Minute
)

func presenceKey(accountID string) string        { return presenceKeyPrefix + accountID }
func recentPlayersKey(accountID string) string   { return recentPlayersKeyPrefix + accountID }
func userEventsChannel(accountID string) string  { return userEventsChannelPrefix + accountID }
func roomJoinReqKey(roomID, reqID string) string { return roomJoinReqKeyPrefix + roomID + ":" + reqID }

// ServiceOptions configures the Mod of Us native friends, profiles, presence, and user SSE service.
type ServiceOptions struct {
	Store           Store
	Valkey          valkey.Store
	Limiter         *ratelimit.Limiter
	DiscordIdentity DiscordIdentityLookup
	Rooms           RoomLookup
	Now             func() time.Time
}

// Service implements Mod of Us native friends, profiles, blocks, presence, recent players, and room invites.
type Service struct {
	store   Store
	vk      valkey.Store
	limiter *ratelimit.Limiter
	discord DiscordIdentityLookup
	rooms   RoomLookup
	now     func() time.Time
}

func NewService(opts ServiceOptions) (*Service, error) {
	if opts.Store == nil {
		return nil, fmt.Errorf("friends store is required")
	}
	if opts.Valkey == nil {
		return nil, fmt.Errorf("friends valkey store is required")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		store:   opts.Store,
		vk:      opts.Valkey,
		limiter: opts.Limiter,
		discord: opts.DiscordIdentity,
		rooms:   opts.Rooms,
		now:     nowFn,
	}, nil
}

func (s *Service) allowRate(ctx context.Context, namespace, key string, limit int64, window time.Duration) error {
	if s.limiter == nil {
		return nil
	}
	allowed, err := s.limiter.Allow(ctx, namespace, key, limit, window)
	if err != nil {
		return fmt.Errorf("rate limit check: %w", err)
	}
	if !allowed {
		return ErrRateLimited
	}
	return nil
}

func (s *Service) linkedDiscordID(ctx context.Context, accountID string) string {
	if s.discord == nil {
		return ""
	}
	id, ok, err := s.discord.GetCredentialSubject(ctx, accountID, "discord")
	if err != nil || !ok {
		return ""
	}
	return id
}

func (s *Service) publishUserEvent(ctx context.Context, accountID string, ev rest.UserEvent) {
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.WarnContext(ctx, "Failed to marshal user SSE event", "account_id", accountID, "type", ev.Type, "error", err)
		return
	}
	if err := s.vk.Publish(ctx, userEventsChannel(accountID), string(payload)); err != nil {
		slog.WarnContext(ctx, "Failed to publish user SSE event", "account_id", accountID, "type", ev.Type, "error", err)
	}
}

func (s *Service) ensureProfile(ctx context.Context, accountID string) (*Profile, error) {
	now := s.now().UTC()
	for range 5 {
		code, err := GenerateFriendCode()
		if err != nil {
			return nil, err
		}
		p, err := s.store.GetOrCreateProfile(ctx, accountID, code, now)
		if errors.Is(err, ErrRequestAlreadyExists) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, fmt.Errorf("failed to allocate unique friend code")
}

func (s *Service) profileView(ctx context.Context, p *Profile) *rest.UserProfileView {
	return &rest.UserProfileView{
		AccountID:          p.AccountID,
		DisplayName:        p.DisplayName,
		FriendCode:         FormatFriendCode(p.FriendCode),
		AvatarPreset:       p.AvatarPreset,
		PresenceVisibility: p.PresenceVisibility,
		DiscordUserID:      s.linkedDiscordID(ctx, p.AccountID),
		UpdatedAt:          p.UpdatedAt,
	}
}

func (s *Service) GetMyProfile(ctx context.Context, accountID string) (*rest.UserProfileView, error) {
	p, err := s.ensureProfile(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return s.profileView(ctx, p), nil
}

func (s *Service) UpdateMyProfile(ctx context.Context, accountID string, req rest.UpdateProfileRequest) (*rest.UserProfileView, error) {
	if _, err := s.ensureProfile(ctx, accountID); err != nil {
		return nil, err
	}
	var upd ProfileUpdate
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		if n := utf8.RuneCountInString(trimmed); n > MaxDisplayNameRunes {
			return nil, fmt.Errorf("%w: display_name exceeds %d characters", ErrInvalidInput, MaxDisplayNameRunes)
		}
		upd.DisplayName = &trimmed
	}
	if req.AvatarPreset != nil {
		preset := strings.TrimSpace(*req.AvatarPreset)
		if !IsValidAvatarPreset(preset) {
			return nil, fmt.Errorf("%w: invalid avatar_preset", ErrInvalidInput)
		}
		upd.AvatarPreset = &preset
	}
	becameInvisible := false
	if req.PresenceVisibility != nil {
		vis := strings.TrimSpace(*req.PresenceVisibility)
		if vis != rest.PresenceVisibilityFriends && vis != rest.PresenceVisibilityInvisible {
			return nil, fmt.Errorf("%w: invalid presence_visibility", ErrInvalidInput)
		}
		upd.PresenceVisibility = &vis
		becameInvisible = vis == rest.PresenceVisibilityInvisible
	}

	now := s.now().UTC()
	p, err := s.store.UpdateProfile(ctx, accountID, upd, now)
	if err != nil {
		return nil, err
	}
	if becameInvisible {
		_ = s.vk.Del(ctx, presenceKey(accountID))
		s.broadcastPresence(ctx, accountID, rest.PresenceState{
			Status:    rest.PresenceStatusOffline,
			UpdatedAt: now,
		})
	}
	return s.profileView(ctx, p), nil
}

func (s *Service) RotateFriendCode(ctx context.Context, accountID string) (*rest.RotateFriendCodeResponse, error) {
	if err := s.allowRate(ctx, codeRotateRateNS, accountID, codeRotateRateLimit, codeRotateWindow); err != nil {
		return nil, err
	}
	if _, err := s.ensureProfile(ctx, accountID); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	for range 5 {
		code, err := GenerateFriendCode()
		if err != nil {
			return nil, err
		}
		p, err := s.store.SetFriendCode(ctx, accountID, code, now)
		if errors.Is(err, ErrRequestAlreadyExists) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &rest.RotateFriendCodeResponse{
			FriendCode: FormatFriendCode(p.FriendCode),
			UpdatedAt:  p.UpdatedAt,
		}, nil
	}
	return nil, fmt.Errorf("failed to rotate friend code")
}

func isValidPresenceStatus(status string) bool {
	switch status {
	case rest.PresenceStatusOffline,
		rest.PresenceStatusOnline,
		rest.PresenceStatusInMenu,
		rest.PresenceStatusInLobby,
		rest.PresenceStatusInGame:
		return true
	default:
		return false
	}
}

func (s *Service) UpdatePresence(ctx context.Context, accountID string, req rest.UpdatePresenceRequest) (*rest.PresenceState, error) {
	if err := s.allowRate(ctx, presenceRateNS, accountID, presenceRateLimit, presenceWindow); err != nil {
		return nil, err
	}
	status := strings.TrimSpace(req.Status)
	if !isValidPresenceStatus(status) {
		return nil, fmt.Errorf("%w: invalid presence status", ErrInvalidInput)
	}
	p, err := s.ensureProfile(ctx, accountID)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if p.PresenceVisibility == rest.PresenceVisibilityInvisible || status == rest.PresenceStatusOffline {
		_ = s.vk.Del(ctx, presenceKey(accountID))
		offline := rest.PresenceState{Status: rest.PresenceStatusOffline, UpdatedAt: now}
		s.broadcastPresence(ctx, accountID, offline)
		return &offline, nil
	}
	state := rest.PresenceState{
		Status:      status,
		ProfileName: strings.TrimSpace(req.ProfileName),
		RoomID:      strings.TrimSpace(req.RoomID),
		Joinable:    req.Joinable,
		RoomPrivacy: strings.TrimSpace(req.RoomPrivacy),
		PlayerCount: max(req.PlayerCount, 0),
		MaxPlayers:  max(req.MaxPlayers, 0),
		UpdatedAt:   now,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("marshal presence: %w", err)
	}
	if err := s.vk.Set(ctx, presenceKey(accountID), string(raw), PresenceTTL); err != nil {
		return nil, fmt.Errorf("store presence: %w", err)
	}
	s.broadcastPresence(ctx, accountID, state)
	return &state, nil
}

func (s *Service) broadcastPresence(ctx context.Context, accountID string, state rest.PresenceState) {
	friendships, err := s.store.ListFriendships(ctx, accountID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to list friendships for presence broadcast", "account_id", accountID, "error", err)
		return
	}
	ev := rest.UserEvent{
		Type: rest.UserEventFriendPresence,
		Presence: &rest.FriendPresenceEvent{
			AccountID: accountID,
			Presence:  state,
		},
		Timestamp: state.UpdatedAt,
	}
	for _, f := range friendships {
		s.publishUserEvent(ctx, f.PeerAccountID, ev)
	}
}

func (s *Service) ListFriends(ctx context.Context, accountID string) (*rest.FriendsListResponse, error) {
	friendships, err := s.store.ListFriendships(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if len(friendships) == 0 {
		return &rest.FriendsListResponse{Friends: []rest.FriendView{}}, nil
	}
	peerIDs := make([]string, len(friendships))
	pKeys := make([]string, len(friendships))
	for i, f := range friendships {
		peerIDs[i] = f.PeerAccountID
		pKeys[i] = presenceKey(f.PeerAccountID)
	}
	profiles, err := s.store.GetProfiles(ctx, peerIDs)
	if err != nil {
		return nil, err
	}
	presMap, err := s.vk.MGet(ctx, pKeys...)
	if err != nil {
		slog.WarnContext(ctx, "Failed to batch load friend presence", "error", err)
		presMap = nil
	}
	out := make([]rest.FriendView, 0, len(friendships))
	for _, f := range friendships {
		prof := profiles[f.PeerAccountID]
		avatar := prof.AvatarPreset
		if avatar == "" {
			avatar = rest.DefaultAvatarPreset
		}
		var pres *rest.PresenceState
		if prof.PresenceVisibility != rest.PresenceVisibilityInvisible {
			if raw, ok := presMap[presenceKey(f.PeerAccountID)]; ok && raw != "" {
				var decoded rest.PresenceState
				if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
					pres = &decoded
				}
			}
		}
		out = append(out, rest.FriendView{
			AccountID:     f.PeerAccountID,
			DisplayName:   prof.DisplayName,
			AvatarPreset:  avatar,
			DiscordUserID: s.linkedDiscordID(ctx, f.PeerAccountID),
			Presence:      pres,
			FriendsSince:  f.CreatedAt,
		})
	}
	return &rest.FriendsListResponse{Friends: out}, nil
}

func (s *Service) RemoveFriend(ctx context.Context, accountID, peerAccountID string) error {
	peerAccountID = strings.TrimSpace(peerAccountID)
	if peerAccountID == "" {
		return fmt.Errorf("%w: account_id is required", ErrInvalidInput)
	}
	removed, err := s.store.RemoveFriendship(ctx, accountID, peerAccountID)
	if err != nil {
		return err
	}
	if !removed {
		return ErrNotFound
	}
	s.publishUserEvent(ctx, peerAccountID, rest.UserEvent{
		Type:      rest.UserEventFriendRemoved,
		AccountID: accountID,
		Timestamp: s.now().UTC(),
	})
	return nil
}

func (s *Service) ListFriendRequests(ctx context.Context, accountID string) (*rest.FriendRequestsListResponse, error) {
	incoming, outgoing, err := s.store.ListPendingRequests(ctx, accountID)
	if err != nil {
		return nil, err
	}
	idSet := make(map[string]struct{}, len(incoming)+len(outgoing))
	ids := make([]string, 0, len(incoming)+len(outgoing))
	addID := func(id string) {
		if _, ok := idSet[id]; !ok {
			idSet[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	for _, r := range incoming {
		addID(r.FromAccountID)
	}
	for _, r := range outgoing {
		addID(r.ToAccountID)
	}
	profiles, err := s.store.GetProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	toView := func(r FriendRequest, peerID, direction string) rest.FriendRequestView {
		p := profiles[peerID]
		avatar := p.AvatarPreset
		if avatar == "" {
			avatar = rest.DefaultAvatarPreset
		}
		return rest.FriendRequestView{
			ID:            r.ID,
			FromAccountID: r.FromAccountID,
			ToAccountID:   r.ToAccountID,
			DisplayName:   p.DisplayName,
			AvatarPreset:  avatar,
			Direction:     direction,
			Status:        r.Status,
			CreatedAt:     r.CreatedAt,
			UpdatedAt:     r.UpdatedAt,
		}
	}
	res := &rest.FriendRequestsListResponse{
		Incoming: make([]rest.FriendRequestView, 0, len(incoming)),
		Outgoing: make([]rest.FriendRequestView, 0, len(outgoing)),
	}
	for _, r := range incoming {
		res.Incoming = append(res.Incoming, toView(r, r.FromAccountID, "incoming"))
	}
	for _, r := range outgoing {
		res.Outgoing = append(res.Outgoing, toView(r, r.ToAccountID, "outgoing"))
	}
	return res, nil
}

func (s *Service) SendFriendRequest(ctx context.Context, fromAccountID, ip string, req rest.CreateFriendRequest) (*rest.FriendRequestView, error) {
	if err := s.allowRate(ctx, friendReqRateNS, fromAccountID+":"+ip, friendReqRateLimit, friendReqWindow); err != nil {
		return nil, err
	}
	fromProfile, err := s.ensureProfile(ctx, fromAccountID)
	if err != nil {
		return nil, err
	}

	var targetID string
	switch {
	case strings.TrimSpace(req.FriendCode) != "":
		canonical, err := NormalizeFriendCode(req.FriendCode)
		if err != nil {
			return nil, err
		}
		targetProfile, err := s.store.GetProfileByFriendCode(ctx, canonical)
		if err != nil {
			return nil, err
		}
		targetID = targetProfile.AccountID
	case strings.TrimSpace(req.AccountID) != "":
		targetID = strings.TrimSpace(req.AccountID)
		if _, err := uuid.Parse(targetID); err != nil {
			return nil, fmt.Errorf("%w: invalid account_id", ErrInvalidInput)
		}
	default:
		return nil, fmt.Errorf("%w: friend_code or account_id is required", ErrInvalidInput)
	}

	if targetID == fromAccountID {
		return nil, ErrSelfAction
	}
	blocked, err := s.store.IsBlockedEitherWay(ctx, fromAccountID, targetID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrBlocked
	}
	already, err := s.store.AreFriends(ctx, fromAccountID, targetID)
	if err != nil {
		return nil, err
	}
	if already {
		return nil, ErrAlreadyFriends
	}

	now := s.now().UTC()
	res, err := s.store.CreateFriendRequest(ctx, uuid.NewV7().String(), fromAccountID, targetID, now)
	if err != nil {
		return nil, err
	}
	targetProfile, _ := s.store.GetProfile(ctx, targetID)
	targetName := ""
	targetAvatar := rest.DefaultAvatarPreset
	if targetProfile != nil {
		targetName = targetProfile.DisplayName
		if targetProfile.AvatarPreset != "" {
			targetAvatar = targetProfile.AvatarPreset
		}
	}

	if res.AutoAccepted {
		s.publishUserEvent(ctx, targetID, rest.UserEvent{
			Type: rest.UserEventFriendRequestAccepted,
			Friend: &rest.FriendView{
				AccountID:     fromAccountID,
				DisplayName:   fromProfile.DisplayName,
				AvatarPreset:  fromProfile.AvatarPreset,
				DiscordUserID: s.linkedDiscordID(ctx, fromAccountID),
				FriendsSince:  now,
			},
			Timestamp: now,
		})
		s.publishUserEvent(ctx, fromAccountID, rest.UserEvent{
			Type: rest.UserEventFriendRequestAccepted,
			Friend: &rest.FriendView{
				AccountID:     targetID,
				DisplayName:   targetName,
				AvatarPreset:  targetAvatar,
				DiscordUserID: s.linkedDiscordID(ctx, targetID),
				FriendsSince:  now,
			},
			Timestamp: now,
		})
		return &rest.FriendRequestView{
			ID:            res.Request.ID,
			FromAccountID: res.Request.FromAccountID,
			ToAccountID:   res.Request.ToAccountID,
			DisplayName:   targetName,
			AvatarPreset:  targetAvatar,
			Direction:     "outgoing",
			Status:        rest.FriendRequestAccepted,
			CreatedAt:     res.Request.CreatedAt,
			UpdatedAt:     res.Request.UpdatedAt,
		}, nil
	}

	s.publishUserEvent(ctx, targetID, rest.UserEvent{
		Type: rest.UserEventFriendRequestReceived,
		FriendRequest: &rest.FriendRequestView{
			ID:            res.Request.ID,
			FromAccountID: fromAccountID,
			ToAccountID:   targetID,
			DisplayName:   fromProfile.DisplayName,
			AvatarPreset:  fromProfile.AvatarPreset,
			Direction:     "incoming",
			Status:        rest.FriendRequestPending,
			CreatedAt:     res.Request.CreatedAt,
			UpdatedAt:     res.Request.UpdatedAt,
		},
		Timestamp: now,
	})
	return &rest.FriendRequestView{
		ID:            res.Request.ID,
		FromAccountID: fromAccountID,
		ToAccountID:   targetID,
		DisplayName:   targetName,
		AvatarPreset:  targetAvatar,
		Direction:     "outgoing",
		Status:        rest.FriendRequestPending,
		CreatedAt:     res.Request.CreatedAt,
		UpdatedAt:     res.Request.UpdatedAt,
	}, nil
}

func (s *Service) AcceptFriendRequest(ctx context.Context, actorID, requestID string) (*rest.FriendView, error) {
	req, err := s.store.GetFriendRequestByID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	if req.ToAccountID != actorID {
		return nil, ErrForbidden
	}
	blocked, err := s.store.IsBlockedEitherWay(ctx, actorID, req.FromAccountID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrBlocked
	}
	now := s.now().UTC()
	accepted, friendship, err := s.store.AcceptFriendRequest(ctx, requestID, actorID, now)
	if err != nil {
		return nil, err
	}
	actorProfile, _ := s.ensureProfile(ctx, actorID)
	peerProfile, _ := s.store.GetProfile(ctx, accepted.FromAccountID)
	peerName := ""
	peerAvatar := rest.DefaultAvatarPreset
	if peerProfile != nil {
		peerName = peerProfile.DisplayName
		if peerProfile.AvatarPreset != "" {
			peerAvatar = peerProfile.AvatarPreset
		}
	}
	actorName := ""
	actorAvatar := rest.DefaultAvatarPreset
	if actorProfile != nil {
		actorName = actorProfile.DisplayName
		if actorProfile.AvatarPreset != "" {
			actorAvatar = actorProfile.AvatarPreset
		}
	}
	s.publishUserEvent(ctx, accepted.FromAccountID, rest.UserEvent{
		Type: rest.UserEventFriendRequestAccepted,
		Friend: &rest.FriendView{
			AccountID:     actorID,
			DisplayName:   actorName,
			AvatarPreset:  actorAvatar,
			DiscordUserID: s.linkedDiscordID(ctx, actorID),
			FriendsSince:  friendship.CreatedAt,
		},
		Timestamp: now,
	})
	return &rest.FriendView{
		AccountID:     accepted.FromAccountID,
		DisplayName:   peerName,
		AvatarPreset:  peerAvatar,
		DiscordUserID: s.linkedDiscordID(ctx, accepted.FromAccountID),
		FriendsSince:  friendship.CreatedAt,
	}, nil
}

func (s *Service) DeclineFriendRequest(ctx context.Context, actorID, requestID string) error {
	_, err := s.store.DeclineFriendRequest(ctx, requestID, actorID, s.now().UTC())
	return err
}

func (s *Service) CancelFriendRequest(ctx context.Context, actorID, requestID string) error {
	_, err := s.store.CancelFriendRequest(ctx, requestID, actorID, s.now().UTC())
	return err
}

func (s *Service) ListBlocks(ctx context.Context, blockerID string) (*rest.BlocksListResponse, error) {
	blocks, err := s.store.ListBlocks(ctx, blockerID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(blocks))
	for i, b := range blocks {
		ids[i] = b.BlockedAccountID
	}
	profiles, err := s.store.GetProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]rest.BlockedUserView, 0, len(blocks))
	for _, b := range blocks {
		p := profiles[b.BlockedAccountID]
		avatar := p.AvatarPreset
		if avatar == "" {
			avatar = rest.DefaultAvatarPreset
		}
		out = append(out, rest.BlockedUserView{
			AccountID:     b.BlockedAccountID,
			DisplayName:   p.DisplayName,
			AvatarPreset:  avatar,
			DiscordUserID: s.linkedDiscordID(ctx, b.BlockedAccountID),
			BlockedAt:     b.CreatedAt,
		})
	}
	return &rest.BlocksListResponse{Blocks: out}, nil
}

func (s *Service) AddBlock(ctx context.Context, blockerID, blockedID string) error {
	blockedID = strings.TrimSpace(blockedID)
	if _, err := uuid.Parse(blockedID); err != nil {
		return fmt.Errorf("%w: invalid account_id", ErrInvalidInput)
	}
	if blockerID == blockedID {
		return ErrSelfAction
	}
	now := s.now().UTC()
	wasFriends, err := s.store.AddBlock(ctx, blockerID, blockedID, now)
	if err != nil {
		return err
	}
	if wasFriends {
		s.publishUserEvent(ctx, blockedID, rest.UserEvent{
			Type:      rest.UserEventFriendRemoved,
			AccountID: blockerID,
			Timestamp: now,
		})
	}
	return nil
}

func (s *Service) RemoveBlock(ctx context.Context, blockerID, blockedID string) error {
	blockedID = strings.TrimSpace(blockedID)
	if _, err := uuid.Parse(blockedID); err != nil {
		return fmt.Errorf("%w: invalid account_id", ErrInvalidInput)
	}
	return s.store.RemoveBlock(ctx, blockerID, blockedID)
}

// RecordCoPlayers records recent co-player relationships for all pairs in accountIDs.
func (s *Service) RecordCoPlayers(ctx context.Context, accountIDs []string) {
	if len(accountIDs) < 2 {
		return
	}
	nowUnix := s.now().UTC().Unix()
	for _, a := range accountIDs {
		if a == "" {
			continue
		}
		key := recentPlayersKey(a)
		for _, b := range accountIDs {
			if b == "" || b == a {
				continue
			}
			if err := s.vk.ZAdd(ctx, key, b, nowUnix); err != nil {
				slog.WarnContext(ctx, "Failed to record recent co-player", "account_id", a, "peer_id", b, "error", err)
			}
		}
		_, _ = s.vk.Expire(ctx, key, RecentPlayersTTL)
	}
}

func (s *Service) ListRecentPlayers(ctx context.Context, accountID string) (*rest.RecentPlayersResponse, error) {
	peerIDs, err := s.vk.ZRevRangeWithLimit(ctx, recentPlayersKey(accountID), RecentPlayersLimit)
	if err != nil {
		return nil, err
	}
	if len(peerIDs) == 0 {
		return &rest.RecentPlayersResponse{Players: []rest.RecentPlayerView{}}, nil
	}
	friendships, err := s.store.ListFriendships(ctx, accountID)
	if err != nil {
		return nil, err
	}
	friendSet := make(map[string]bool, len(friendships))
	for _, f := range friendships {
		friendSet[f.PeerAccountID] = true
	}
	incoming, outgoing, err := s.store.ListPendingRequests(ctx, accountID)
	if err != nil {
		return nil, err
	}
	pendingSet := make(map[string]bool, len(incoming)+len(outgoing))
	for _, r := range incoming {
		pendingSet[r.FromAccountID] = true
	}
	for _, r := range outgoing {
		pendingSet[r.ToAccountID] = true
	}
	profiles, err := s.store.GetProfiles(ctx, peerIDs)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	out := make([]rest.RecentPlayerView, 0, len(peerIDs))
	for _, pid := range peerIDs {
		if pid == "" || pid == accountID {
			continue
		}
		if blocked, err := s.store.IsBlockedEitherWay(ctx, accountID, pid); err == nil && blocked {
			continue
		}
		p := profiles[pid]
		avatar := p.AvatarPreset
		if avatar == "" {
			avatar = rest.DefaultAvatarPreset
		}
		out = append(out, rest.RecentPlayerView{
			AccountID:      pid,
			DisplayName:    p.DisplayName,
			AvatarPreset:   avatar,
			DiscordUserID:  s.linkedDiscordID(ctx, pid),
			LastPlayedAt:   now,
			IsFriend:       friendSet[pid],
			PendingRequest: pendingSet[pid],
		})
	}
	return &rest.RecentPlayersResponse{Players: out}, nil
}

func (s *Service) SendRoomInvite(ctx context.Context, fromAccountID, roomID, targetAccountID string, buildJoinURL func(token string) string, ip string) error {
	if err := s.allowRate(ctx, roomInviteRateNS, fromAccountID+":"+ip, roomInviteRateLimit, roomInviteWindow); err != nil {
		return err
	}
	if s.rooms == nil {
		return ErrRoomNotFound
	}
	targetAccountID = strings.TrimSpace(targetAccountID)
	if targetAccountID == "" || targetAccountID == fromAccountID {
		return ErrInvalidInput
	}
	blocked, err := s.store.IsBlockedEitherWay(ctx, fromAccountID, targetAccountID)
	if err != nil {
		return err
	}
	if blocked {
		return ErrBlocked
	}
	isFriend, err := s.store.AreFriends(ctx, fromAccountID, targetAccountID)
	if err != nil {
		return err
	}
	if !isFriend {
		return ErrForbidden
	}
	roomInfo, err := s.rooms.GetRoomInviteInfo(ctx, roomID)
	if err != nil {
		return err
	}
	if roomInfo == nil {
		return ErrRoomNotFound
	}
	if !roomInfo.MemberIDs[fromAccountID] {
		return ErrForbidden
	}
	if !roomInfo.ShareAvailable {
		return ErrRoomNotJoinable
	}
	token, err := s.rooms.IssueInviteJoinToken(ctx, roomInfo.RoomID, fromAccountID, targetAccountID, RoomInviteTTL)
	if err != nil {
		return err
	}
	joinURL := ""
	if buildJoinURL != nil {
		joinURL = buildJoinURL(token)
	}
	fromProfile, _ := s.ensureProfile(ctx, fromAccountID)
	fromName := ""
	fromAvatar := rest.DefaultAvatarPreset
	if fromProfile != nil {
		fromName = fromProfile.DisplayName
		if fromProfile.AvatarPreset != "" {
			fromAvatar = fromProfile.AvatarPreset
		}
	}
	now := s.now().UTC()
	s.publishUserEvent(ctx, targetAccountID, rest.UserEvent{
		Type: rest.UserEventRoomInviteReceived,
		RoomInvite: &rest.RoomInvitePayload{
			InviteID:        uuid.NewV7().String(),
			RoomID:          roomInfo.RoomID,
			JoinURL:         joinURL,
			FromAccountID:   fromAccountID,
			FromDisplayName: fromName,
			FromAvatar:      fromAvatar,
			VoiceEnabled:    roomInfo.VoiceEnabled,
			ExpiresAt:       now.Add(RoomInviteTTL),
		},
		Timestamp: now,
	})
	return nil
}

func (s *Service) SendRoomJoinRequest(ctx context.Context, fromAccountID, roomID string, buildJoinURL func(token string) string, ip string) (*rest.RoomJoinRequestResponse, error) {
	if err := s.allowRate(ctx, roomJoinReqRateNS, fromAccountID+":"+ip, roomJoinReqRateLimit, roomJoinReqWindow); err != nil {
		return nil, err
	}
	if s.rooms == nil {
		return nil, ErrRoomNotFound
	}
	roomInfo, err := s.rooms.GetRoomInviteInfo(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if roomInfo == nil {
		return nil, ErrRoomNotFound
	}
	if roomInfo.HostAccountID == "" || roomInfo.HostAccountID == fromAccountID {
		return nil, ErrInvalidInput
	}
	if !roomInfo.ShareAvailable {
		return nil, ErrRoomNotJoinable
	}
	blocked, err := s.store.IsBlockedEitherWay(ctx, fromAccountID, roomInfo.HostAccountID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrBlocked
	}
	isFriend, err := s.store.AreFriends(ctx, fromAccountID, roomInfo.HostAccountID)
	if err != nil {
		return nil, err
	}
	if !isFriend {
		return nil, ErrForbidden
	}

	now := s.now().UTC()
	// Public rooms auto-approve immediately and notify requester via unified SSE (same UX as invite).
	if roomInfo.Visibility == rest.RoomVisibilityPublic {
		token, err := s.rooms.IssueInviteJoinToken(ctx, roomInfo.RoomID, roomInfo.HostAccountID, fromAccountID, RoomInviteTTL)
		if err != nil {
			return nil, err
		}
		joinURL := ""
		if buildJoinURL != nil {
			joinURL = buildJoinURL(token)
		}
		hostProfile, _ := s.store.GetProfile(ctx, roomInfo.HostAccountID)
		hostName := ""
		hostAvatar := rest.DefaultAvatarPreset
		if hostProfile != nil {
			hostName = hostProfile.DisplayName
			if hostProfile.AvatarPreset != "" {
				hostAvatar = hostProfile.AvatarPreset
			}
		}
		s.publishUserEvent(ctx, fromAccountID, rest.UserEvent{
			Type: rest.UserEventRoomJoinApproved,
			RoomInvite: &rest.RoomInvitePayload{
				InviteID:        uuid.NewV7().String(),
				RoomID:          roomInfo.RoomID,
				JoinURL:         joinURL,
				FromAccountID:   roomInfo.HostAccountID,
				FromDisplayName: hostName,
				FromAvatar:      hostAvatar,
				VoiceEnabled:    roomInfo.VoiceEnabled,
				ExpiresAt:       now.Add(RoomInviteTTL),
			},
			Timestamp: now,
		})
		return &rest.RoomJoinRequestResponse{
			Status:  "approved",
			JoinURL: joinURL,
		}, nil
	}

	if err := s.vk.Set(ctx, roomJoinReqKey(roomInfo.RoomID, fromAccountID), "pending", RoomInviteTTL); err != nil {
		return nil, fmt.Errorf("store join request: %w", err)
	}
	fromProfile, _ := s.ensureProfile(ctx, fromAccountID)
	fromName := ""
	fromAvatar := rest.DefaultAvatarPreset
	if fromProfile != nil {
		fromName = fromProfile.DisplayName
		if fromProfile.AvatarPreset != "" {
			fromAvatar = fromProfile.AvatarPreset
		}
	}
	s.publishUserEvent(ctx, roomInfo.HostAccountID, rest.UserEvent{
		Type: rest.UserEventRoomJoinRequestReceived,
		RoomJoinReq: &rest.RoomJoinRequestPayload{
			RoomID:               roomInfo.RoomID,
			RequesterAccountID:   fromAccountID,
			RequesterDisplayName: fromName,
			RequesterAvatar:      fromAvatar,
			VoiceEnabled:         roomInfo.VoiceEnabled,
			ExpiresAt:            now.Add(RoomInviteTTL),
		},
		Timestamp: now,
	})
	return &rest.RoomJoinRequestResponse{Status: "pending"}, nil
}

func (s *Service) ReplyRoomJoinRequest(ctx context.Context, hostAccountID, roomID, requesterAccountID string, approve bool, buildJoinURL func(token string) string) error {
	if s.rooms == nil {
		return ErrRoomNotFound
	}
	roomInfo, err := s.rooms.GetRoomInviteInfo(ctx, roomID)
	if err != nil {
		return err
	}
	if roomInfo == nil {
		return ErrRoomNotFound
	}
	if roomInfo.HostAccountID != hostAccountID {
		return ErrForbidden
	}
	key := roomJoinReqKey(roomInfo.RoomID, requesterAccountID)
	_, ok, err := s.vk.Get(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	_ = s.vk.Del(ctx, key)

	if !approve {
		return nil
	}
	if !roomInfo.ShareAvailable {
		return ErrRoomNotJoinable
	}
	blocked, err := s.store.IsBlockedEitherWay(ctx, hostAccountID, requesterAccountID)
	if err != nil {
		return err
	}
	if blocked {
		return ErrBlocked
	}
	token, err := s.rooms.IssueInviteJoinToken(ctx, roomInfo.RoomID, hostAccountID, requesterAccountID, RoomInviteTTL)
	if err != nil {
		return err
	}
	joinURL := ""
	if buildJoinURL != nil {
		joinURL = buildJoinURL(token)
	}
	hostProfile, _ := s.store.GetProfile(ctx, hostAccountID)
	hostName := ""
	hostAvatar := rest.DefaultAvatarPreset
	if hostProfile != nil {
		hostName = hostProfile.DisplayName
		if hostProfile.AvatarPreset != "" {
			hostAvatar = hostProfile.AvatarPreset
		}
	}
	now := s.now().UTC()
	s.publishUserEvent(ctx, requesterAccountID, rest.UserEvent{
		Type: rest.UserEventRoomJoinApproved,
		RoomInvite: &rest.RoomInvitePayload{
			InviteID:        uuid.NewV7().String(),
			RoomID:          roomInfo.RoomID,
			JoinURL:         joinURL,
			FromAccountID:   hostAccountID,
			FromDisplayName: hostName,
			FromAvatar:      hostAvatar,
			VoiceEnabled:    roomInfo.VoiceEnabled,
			ExpiresAt:       now.Add(RoomInviteTTL),
		},
		Timestamp: now,
	})
	return nil
}

// SubscribeUserEvents subscribes to unified user events on Valkey Pub/Sub.
func (s *Service) SubscribeUserEvents(ctx context.Context, accountID string) (<-chan rest.UserEvent, func(), error) {
	subCtx, cancelSub := context.WithCancel(ctx)
	rawCh, rawUnsub, err := s.vk.Subscribe(subCtx, userEventsChannel(accountID))
	if err != nil {
		cancelSub()
		return nil, nil, err
	}
	out := make(chan rest.UserEvent, 32)
	done := make(chan struct{})
	var unsubOnce sync.Once
	unsub := func() {
		unsubOnce.Do(func() {
			cancelSub()
			rawUnsub()
		})
		<-done
	}
	go func() {
		defer close(done)
		defer close(out)
		for msg := range rawCh {
			var ev rest.UserEvent
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				slog.WarnContext(ctx, "Failed to decode user SSE event", "account_id", accountID, "error", err)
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
	return out, unsub, nil
}
