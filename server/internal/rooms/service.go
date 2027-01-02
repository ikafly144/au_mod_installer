package rooms

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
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
	createRateNamespace    = "v3_room_create"
	createRateLimit        = int64(30)
	createRateWindow       = time.Minute
	shareRateNamespace     = "v3_room_share"
	shareRateLimit         = int64(15)
	shareRateWindow        = time.Minute
	joinLinkRateNamespace  = "v3_room_join_link"
	joinLinkRateLimit      = int64(20)
	joinLinkRateWindow     = time.Minute
	joinTokenRateNamespace = "v3_join_token"
	joinTokenRateLimit     = int64(60)
	joinTokenRateWindow    = time.Minute
	discordOpTimeout       = 10 * time.Second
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
	ShareLinkTTL   time.Duration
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
	shareLinkTTL   time.Duration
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
		ShareAvailable: room.Share != nil && room.Share.FriendsOpen && now.Before(room.Share.ExpiresAt),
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
	shareLinkTTL := opts.ShareLinkTTL
	if shareLinkTTL <= 0 {
		shareLinkTTL = DefaultShareLinkTTL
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
		shareLinkTTL:   shareLinkTTL,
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

func lobbyRetryBackoff(attempt int) time.Duration {
	if attempt <= 1 {
		return 5 * time.Second
	}
	return min(5*time.Second<<min(attempt-1, 4), 60*time.Second)
}

func classifyDiscordLobbyError(err error, attempt int, now time.Time) (code, msg string, permanent bool, retryAfter time.Time) {
	if err == nil {
		return "", "", false, time.Time{}
	}
	msg = err.Error()
	switch {
	case errors.Is(err, discordapi.ErrNotConfigured):
		return rest.VoiceLobbyErrorNotConfigured, msg, true, now.Add(10 * time.Second)
	case errors.Is(err, discordapi.ErrUnauthorized):
		return rest.VoiceLobbyErrorUnauthorized, msg, true, now.Add(10 * time.Second)
	case errors.Is(err, discordapi.ErrBadRequest):
		return rest.VoiceLobbyErrorBadRequest, msg, true, now.Add(10 * time.Second)
	case errors.Is(err, discordapi.ErrRateLimited):
		delay := lobbyRetryBackoff(attempt)
		var apiErr *discordapi.APIError
		if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
			headerDelay := time.Duration(math.Ceil(apiErr.RetryAfter)) * time.Second
			if headerDelay > delay {
				delay = headerDelay
			}
		}
		return rest.VoiceLobbyErrorRateLimited, msg, false, now.Add(delay)
	case errors.Is(err, discordapi.ErrNotFound):
		return rest.VoiceLobbyErrorLobbyNotFound, msg, false, now.Add(lobbyRetryBackoff(attempt))
	default:
		return rest.VoiceLobbyErrorUpstream, msg, false, now.Add(lobbyRetryBackoff(attempt))
	}
}

func (s *Service) deleteLobbyOrEnqueue(ctx context.Context, lobbyID string) {
	if s.discord == nil || lobbyID == "" {
		return
	}
	dCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := s.discord.DeleteLobby(dCtx, lobbyID)
	if err == nil || errors.Is(err, discordapi.ErrNotFound) {
		return
	}
	now := s.now().UTC()
	slog.WarnContext(ctx, "Discord lobby delete failed; enqueuing for reaper retry", "lobby_id", lobbyID, "error", err)
	meta := pendingDeleteLobbyMeta{
		Attempts:  1,
		LastError: err.Error(),
		CreatedAt: now,
	}
	if enqErr := s.store.enqueuePendingDeleteLobby(context.WithoutCancel(ctx), lobbyID, meta, now.Add(15*time.Second)); enqErr != nil {
		slog.WarnContext(ctx, "Failed to enqueue pending delete Discord lobby", "lobby_id", lobbyID, "error", enqErr)
	}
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

func generateJoinToken() (string, error) {
	var raw [18]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate join token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func isValidJoinToken(token string) bool {
	if len(token) == 0 || len(token) > 64 {
		return false
	}
	for i := range len(token) {
		c := token[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func (s *Service) revokeDiscordTokenLocked(ctx context.Context, room *Room) {
	if room == nil || room.Share == nil || room.Share.DiscordToken == "" {
		return
	}
	_ = s.store.revokeJoinToken(ctx, room.Share.DiscordToken)
	room.Share.DiscordToken = ""
}

func (s *Service) ensureDiscordTokenLocked(ctx context.Context, room *Room, issuedBy string, now time.Time) error {
	if room == nil || room.Share == nil || !room.Share.FriendsOpen {
		return nil
	}
	ttl := room.Share.ExpiresAt.Sub(now)
	if ttl <= 0 {
		return nil
	}
	tok := room.Share.DiscordToken
	if tok == "" {
		var err error
		tok, err = generateJoinToken()
		if err != nil {
			return err
		}
	}
	rec := JoinTokenRecord{
		Token:           tok,
		RoomID:          room.ID,
		Kind:            JoinTokenKindDiscord,
		ShareGeneration: room.Share.Generation,
		IssuedBy:        issuedBy,
		CreatedAt:       now,
		ExpiresAt:       room.Share.ExpiresAt,
	}
	if err := s.store.saveJoinToken(ctx, rec, ttl); err != nil {
		return err
	}
	room.Share.DiscordToken = tok
	return nil
}

func (s *Service) newEvent(evType string, room *Room, actorID, targetID string, now time.Time) rest.RoomEvent {
	return rest.RoomEvent{
		Type:            evType,
		Room:            room.toView(now, true, false),
		ActorAccountID:  actorID,
		TargetAccountID: targetID,
		Timestamp:       now,
	}
}

func (s *Service) bestEffortRemoveLobbyMember(ctx context.Context, lobbyID, discordUserID string) {
	if s.discord == nil || lobbyID == "" || discordUserID == "" {
		return
	}
	dCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discordOpTimeout)
	defer cancel()
	if err := s.discord.RemoveLobbyMember(dCtx, lobbyID, discordUserID); err != nil && !errors.Is(err, discordapi.ErrNotFound) {
		slog.WarnContext(ctx, "Best-effort Discord lobby member removal failed", "lobby_id", lobbyID, "error", err)
	}
}

func (s *Service) buildInitialLobbyMembers(ctx context.Context, roomID string, candidates []RoomMember, hostAccountID string) (initial []discordapi.LobbyMember, overflow []RoomMember, resolved map[string]string, memberErrors map[string]string, hostErr error) {
	resolved = make(map[string]string, len(candidates))
	memberErrors = make(map[string]string)

	hostUID, err := s.identity.ResolveDiscordSDKUserID(ctx, hostAccountID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	resolved[hostAccountID] = hostUID

	// Put host first so host is always within the initial 25-member batch.
	slices.SortFunc(candidates, func(a, b RoomMember) int {
		if a.AccountID == hostAccountID && b.AccountID != hostAccountID {
			return -1
		}
		if a.AccountID != hostAccountID && b.AccountID == hostAccountID {
			return 1
		}
		if cmp := a.JoinedAt.Compare(b.JoinedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.AccountID, b.AccountID)
	})

	for _, m := range candidates {
		uid := resolved[m.AccountID]
		if uid == "" {
			uid, err = s.identity.ResolveDiscordSDKUserID(ctx, m.AccountID)
			if err != nil {
				slog.WarnContext(ctx, "Skipping member during VC lobby creation (Discord user ID unresolved)", "room_id", roomID, "account_id", m.AccountID, "error", err)
				memberErrors[m.AccountID] = rest.VoiceLobbyErrorIdentityUnresolved
				continue
			}
			resolved[m.AccountID] = uid
		}
		if len(initial) >= MaxInitialLobbyMembers {
			overflow = append(overflow, m)
			continue
		}
		meta := map[string]string{"role": m.Role}
		if m.ClientID > 0 {
			meta["client_id"] = fmt.Sprintf("%d", m.ClientID)
		}
		initial = append(initial, discordapi.LobbyMember{ID: uid, Metadata: meta})
	}
	return initial, overflow, resolved, memberErrors, nil
}

func (s *Service) isGuestVoiceAllowed(ctx context.Context, room *Room, accountID, clientVersion string) bool {
	if room == nil || accountID == room.HostAccountID || s.policy == nil {
		return true
	}
	allowed, err := s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
	if err != nil {
		slog.WarnContext(ctx, "Guest join policy check failed", "room_id", room.ID, "account_id", accountID, "error", err)
		return false
	}
	return allowed
}

func (s *Service) reconcileSaveAfterLobbyCreate(ctx context.Context, roomID, createdLobbyID string) {
	if createdLobbyID == "" {
		return
	}
	saved, hit, loadErr := s.store.loadRoom(ctx, roomID)
	if loadErr != nil {
		slog.WarnContext(ctx, "Could not verify persisted room state after saveRoom error; skipping lobby cleanup", "room_id", roomID, "lobby_id", createdLobbyID, "error", loadErr)
		return
	}
	if hit && saved.State != rest.RoomStateClosed && saved.Voice.Lobby.ID == createdLobbyID {
		return
	}
	s.deleteLobbyOrEnqueue(ctx, createdLobbyID)
}

func (s *Service) failLobbyNotFoundLocked(ctx context.Context, room *Room, now time.Time, message string) {
	room.Voice.DesiredEnabled = false
	room.Voice.Enabled = false
	room.Voice.Entitled = false
	room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
	room.Voice.Lobby.CreatingLeaseUntil = time.Time{}
	room.Voice.Lobby.AttemptCount++
	room.Voice.Lobby.ErrorCode = rest.VoiceLobbyErrorLobbyNotFound
	room.Voice.Lobby.ErrorMessage = message
	room.Voice.Lobby.ErrorPermanent = false
	room.Voice.Lobby.RetryAfter = now.Add(lobbyRetryBackoff(room.Voice.Lobby.AttemptCount))
	room.Voice.Lobby.UpdatedAt = now
	resetMembersVoice(room)
	s.bestEffortReleaseVCSlot(ctx, room.ID)
}

func (s *Service) recreateLostLobbyLocked(ctx context.Context, room *Room, now time.Time) string {
	if room.Voice.Lobby.RecreatedOn404 {
		s.failLobbyNotFoundLocked(ctx, room, now, "discord lobby disappeared after recreate attempt")
		return ""
	}

	room.Voice.Lobby.RecreatedOn404 = true
	if s.discord == nil || s.identity == nil {
		room.Voice.DesiredEnabled = false
		room.Voice.Enabled = false
		room.Voice.Entitled = false
		room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
		room.Voice.Lobby.AttemptCount++
		room.Voice.Lobby.ErrorCode = rest.VoiceLobbyErrorNotConfigured
		room.Voice.Lobby.ErrorMessage = ErrDiscordNotConfigured.Error()
		room.Voice.Lobby.ErrorPermanent = true
		room.Voice.Lobby.RetryAfter = now.Add(10 * time.Second)
		room.Voice.Lobby.UpdatedAt = now
		resetMembersVoice(room)
		s.bestEffortReleaseVCSlot(ctx, room.ID)
		return ""
	}

	candidates := make([]RoomMember, 0, len(room.Members))
	disallowed := make(map[string]bool)
	for accID, m := range room.Members {
		if !s.isGuestVoiceAllowed(ctx, room, accID, m.ClientVersion) {
			disallowed[accID] = true
			continue
		}
		candidates = append(candidates, m)
	}
	initial, overflow, resolved, memberErrors, hostErr := s.buildInitialLobbyMembers(ctx, room.ID, candidates, room.HostAccountID)
	if hostErr != nil {
		room.Voice.DesiredEnabled = false
		room.Voice.Enabled = false
		room.Voice.Entitled = false
		room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
		room.Voice.Lobby.AttemptCount++
		room.Voice.Lobby.ErrorCode = rest.VoiceLobbyErrorIdentityUnresolved
		room.Voice.Lobby.ErrorMessage = hostErr.Error()
		room.Voice.Lobby.ErrorPermanent = false
		room.Voice.Lobby.RetryAfter = now.Add(lobbyRetryBackoff(room.Voice.Lobby.AttemptCount))
		room.Voice.Lobby.UpdatedAt = now
		resetMembersVoice(room)
		s.bestEffortReleaseVCSlot(ctx, room.ID)
		return ""
	}

	lobby, err := s.discord.CreateLobby(ctx, discordapi.CreateLobbyRequest{
		Metadata:           cloneStringMap(room.Voice.Config),
		Members:            initial,
		IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
	})
	if err != nil {
		code, msg, permanent, retryAfter := classifyDiscordLobbyError(err, room.Voice.Lobby.AttemptCount+1, now)
		room.Voice.DesiredEnabled = false
		room.Voice.Enabled = false
		room.Voice.Entitled = false
		room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
		room.Voice.Lobby.AttemptCount++
		room.Voice.Lobby.ErrorCode = code
		room.Voice.Lobby.ErrorMessage = msg
		room.Voice.Lobby.ErrorPermanent = permanent
		room.Voice.Lobby.RetryAfter = retryAfter
		room.Voice.Lobby.UpdatedAt = now
		resetMembersVoice(room)
		s.bestEffortReleaseVCSlot(ctx, room.ID)
		return ""
	}

	joinedSet := make(map[string]bool, len(initial)+len(overflow))
	for _, lm := range initial {
		joinedSet[lm.ID] = true
	}
	memberRetryAfter := make(map[string]time.Time)
	for _, m := range overflow {
		uid := resolved[m.AccountID]
		meta := map[string]string{"role": m.Role}
		if m.ClientID > 0 {
			meta["client_id"] = fmt.Sprintf("%d", m.ClientID)
		}
		if _, addErr := s.discord.AddLobbyMember(ctx, lobby.ID, uid, meta, 0); addErr != nil {
			if errors.Is(addErr, discordapi.ErrNotFound) {
				// RecreatedOn404 is already true; fail immediately per 404 single-recreate contract.
				s.failLobbyNotFoundLocked(ctx, room, now, "discord lobby disappeared during overflow member sync after recreate")
				return ""
			}
			code, _, _, retryAt := classifyDiscordLobbyError(addErr, m.VoiceAttempts+1, now)
			memberErrors[m.AccountID] = code
			memberRetryAfter[m.AccountID] = retryAt
			continue
		}
		joinedSet[uid] = true
	}

	room.Voice.Enabled = true
	room.Voice.Entitled = true
	room.Voice.DesiredEnabled = true
	room.Voice.Lobby.ID = lobby.ID
	room.Voice.Lobby.Status = rest.VoiceLobbyStatusActive
	room.Voice.Lobby.CreatingLeaseUntil = time.Time{}
	room.Voice.Lobby.AttemptCount = 0
	room.Voice.Lobby.ErrorCode = ""
	room.Voice.Lobby.ErrorMessage = ""
	room.Voice.Lobby.ErrorPermanent = false
	room.Voice.Lobby.RetryAfter = time.Time{}
	room.Voice.Lobby.CreatedAt = now
	room.Voice.Lobby.UpdatedAt = now
	room.Voice.Lobby.LastSyncedAt = now
	for accID, m := range room.Members {
		if disallowed[accID] {
			m.VoiceStatus = rest.MemberVoiceStatusNone
			m.VoiceError = ""
			m.VoiceRetryAfter = time.Time{}
			m.VoiceAttempts = 0
		} else if uid := resolved[accID]; uid != "" && joinedSet[uid] {
			m.DiscordUserID = uid
			m.VoiceStatus = rest.MemberVoiceStatusJoined
			m.VoiceError = ""
			m.VoiceRetryAfter = time.Time{}
			m.VoiceAttempts = 0
		} else if errCode := memberErrors[accID]; errCode != "" {
			if uid := resolved[accID]; uid != "" {
				m.DiscordUserID = uid
			}
			m.VoiceStatus = rest.MemberVoiceStatusFailed
			m.VoiceError = errCode
			m.VoiceAttempts++
			if retryAt, ok := memberRetryAfter[accID]; ok && !retryAt.IsZero() {
				m.VoiceRetryAfter = retryAt
			} else {
				m.VoiceRetryAfter = now.Add(lobbyRetryBackoff(m.VoiceAttempts))
			}
		} else {
			m.VoiceStatus = rest.MemberVoiceStatusPending
			m.VoiceError = ""
			m.VoiceRetryAfter = time.Time{}
		}
		room.Members[accID] = m
	}
	return lobby.ID
}

func (s *Service) syncMemberIntoActiveLobbyLocked(ctx context.Context, room *Room, accountID string, now time.Time) (string, string) {
	member, ok := room.Members[accountID]
	if !ok {
		return "", ""
	}
	if s.discord == nil || s.identity == nil || room.Voice.Lobby.ID == "" {
		return "", ""
	}
	discordUID, idErr := s.identity.ResolveDiscordSDKUserID(ctx, accountID)
	if idErr != nil {
		slog.WarnContext(ctx, "Could not resolve Discord user ID for room voice join", "room_id", room.ID, "account_id", accountID, "error", idErr)
		member.VoiceStatus = rest.MemberVoiceStatusFailed
		member.VoiceError = rest.VoiceLobbyErrorIdentityUnresolved
		member.VoiceAttempts++
		member.VoiceRetryAfter = now.Add(lobbyRetryBackoff(member.VoiceAttempts))
		room.Members[accountID] = member
		return rest.RoomEventUpdated, ""
	}
	meta := map[string]string{"role": member.Role}
	if member.ClientID > 0 {
		meta["client_id"] = fmt.Sprintf("%d", member.ClientID)
	}
	if _, addErr := s.discord.AddLobbyMember(ctx, room.Voice.Lobby.ID, discordUID, meta, 0); addErr != nil {
		if errors.Is(addErr, discordapi.ErrNotFound) {
			newLobbyID := s.recreateLostLobbyLocked(ctx, room, now)
			return rest.RoomEventVoiceUpdated, newLobbyID
		}
		code, _, _, retryAt := classifyDiscordLobbyError(addErr, member.VoiceAttempts+1, now)
		slog.WarnContext(ctx, "Failed to add member to Discord lobby", "room_id", room.ID, "account_id", accountID, "error", addErr)
		member.DiscordUserID = discordUID
		member.VoiceStatus = rest.MemberVoiceStatusFailed
		member.VoiceError = code
		member.VoiceAttempts++
		member.VoiceRetryAfter = retryAt
		room.Members[accountID] = member
		return rest.RoomEventUpdated, ""
	}
	member.DiscordUserID = discordUID
	member.VoiceStatus = rest.MemberVoiceStatusJoined
	member.VoiceError = ""
	member.VoiceRetryAfter = time.Time{}
	member.VoiceAttempts = 0
	room.Members[accountID] = member
	return rest.RoomEventUpdated, ""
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
				room, err := s.createFreshRoom(ctx, candidateID, roomKey, accountID, clientVersion, vis, req)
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
	room, err := s.createFreshRoom(ctx, roomID, "", accountID, clientVersion, vis, req)
	if err != nil {
		return nil, err
	}
	return room.snapshotFor(accountID, s.now().UTC(), true), nil
}

func (s *Service) createFreshRoom(ctx context.Context, roomID, roomKey, accountID, clientVersion, visibility string, req rest.RoomCreateRequest) (*Room, error) {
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
				AccountID:     accountID,
				ClientID:      req.ClientID,
				HostClientID:  req.HostClientID,
				ClientVersion: clientVersion,
				Role:          rest.RoomRoleHost,
				JoinedAt:      now,
				LastSeenAt:    now,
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
	if room.Visibility == rest.RoomVisibilityPublic {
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
			AccountID:     accountID,
			ClientID:      req.ClientID,
			HostClientID:  req.HostClientID,
			ClientVersion: clientVersion,
			Role:          role,
			JoinedAt:      now,
			LastSeenAt:    now,
		}
	} else {
		if req.ClientID > 0 {
			member.ClientID = req.ClientID
		}
		if req.HostClientID > 0 {
			member.HostClientID = req.HostClientID
		}
		if clientVersion != "" {
			member.ClientVersion = clientVersion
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

	var recreatedLobbyID string
	if room.Voice.Enabled && room.Voice.Entitled && room.Voice.Lobby.Status == rest.VoiceLobbyStatusActive && member.VoiceStatus != rest.MemberVoiceStatusJoined {
		if accountID != room.HostAccountID && s.policy != nil {
			allowed, err := s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, ErrFeatureNotEnabled
			}
		}
		syncEv, newLobbyID := s.syncMemberIntoActiveLobbyLocked(ctx, room, accountID, now)
		if newLobbyID != "" {
			recreatedLobbyID = newLobbyID
		}
		if syncEv == rest.RoomEventVoiceUpdated {
			evType = rest.RoomEventVoiceUpdated
		}
	} else if room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating && member.VoiceStatus != rest.MemberVoiceStatusJoined {
		if accountID != room.HostAccountID && s.policy != nil {
			allowed, err := s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, ErrFeatureNotEnabled
			}
		}
		member.VoiceStatus = rest.MemberVoiceStatusPending
		room.Members[accountID] = member
	}

	room.Version++
	room.UpdatedAt = now
	room.ExpiresAt = now.Add(s.roomTTL)
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		s.reconcileSaveAfterLobbyCreate(ctx, room.ID, recreatedLobbyID)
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
	} else if room.HostAccountID == accountID && room.EffectiveHostClientID == 0 && member.ClientID > 0 {
		room.EffectiveHostClientID = member.ClientID
		evType = rest.RoomEventUpdated
	}
	if req.HostClientID > 0 {
		member.HostClientID = req.HostClientID
	}
	if clientVersion != "" {
		member.ClientVersion = clientVersion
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
		staleShareGen := req.ShareGeneration != nil &&
			((room.Share != nil && *req.ShareGeneration != room.Share.Generation) ||
				(room.Share == nil && *req.ShareGeneration != room.ShareGeneration))
		if req.Visibility != "" {
			if req.Visibility != rest.RoomVisibilityPublic && req.Visibility != rest.RoomVisibilityInviteOnly {
				return nil, fmt.Errorf("%w: invalid room visibility", ErrInvalidInput)
			}
			if !staleShareGen && room.Visibility != req.Visibility {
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
					s.revokeDiscordTokenLocked(ctx, room)
					setHostMember(room, otherID)
					evType = rest.RoomEventHostChanged
					break
				}
			}
		}
		if room.Share != nil {
			if req.FriendsOpen != nil && !staleShareGen && room.Share.FriendsOpen != *req.FriendsOpen {
				room.Share.FriendsOpen = *req.FriendsOpen
				if !room.Share.FriendsOpen {
					s.revokeDiscordTokenLocked(ctx, room)
				}
				evType = rest.RoomEventUpdated
			}
			refreshed, err := s.store.refreshShareAupackTTL(ctx, room.ID, s.shareTTL)
			if err != nil {
				slog.WarnContext(ctx, "Failed to refresh room share aupack TTL", "room_id", room.ID, "error", err)
			} else if refreshed {
				room.Share.ExpiresAt = now.Add(s.shareTTL)
				if room.Share.FriendsOpen {
					if err := s.ensureDiscordTokenLocked(ctx, room, accountID, now); err != nil {
						slog.WarnContext(ctx, "Failed to refresh Discord join token TTL", "room_id", room.ID, "error", err)
					}
				}
				// Never extend manual temporary join link TTL on heartbeat; prune if expired.
				if room.Share.ActiveLink != nil && !now.Before(room.Share.ActiveLink.ExpiresAt) {
					_ = s.store.revokeJoinToken(ctx, room.Share.ActiveLink.Token)
					room.Share.ActiveLink = nil
					evType = rest.RoomEventUpdated
				}
			} else {
				s.revokeDiscordTokenLocked(ctx, room)
				if room.Share.ActiveLink != nil {
					_ = s.store.revokeJoinToken(ctx, room.Share.ActiveLink.Token)
				}
				room.ShareGeneration++
				room.Share = nil
				evType = rest.RoomEventUpdated
			}
		}
	}

	var recreatedLobbyID string
	if room.Voice.Enabled && room.Voice.Entitled && room.Voice.Lobby.Status == rest.VoiceLobbyStatusActive && member.VoiceStatus != rest.MemberVoiceStatusJoined {
		shouldAttempt := member.VoiceStatus == "" ||
			member.VoiceStatus == rest.MemberVoiceStatusNone ||
			member.VoiceStatus == rest.MemberVoiceStatusPending ||
			(member.VoiceStatus == rest.MemberVoiceStatusFailed && (member.VoiceRetryAfter.IsZero() || !now.Before(member.VoiceRetryAfter)))
		if shouldAttempt {
			allowed := true
			if accountID != room.HostAccountID && s.policy != nil {
				var policyErr error
				allowed, policyErr = s.policy.CheckGuestJoin(ctx, accountID, clientVersion)
				if policyErr != nil {
					slog.WarnContext(ctx, "Guest join policy check failed during heartbeat voice retry", "room_id", room.ID, "account_id", accountID, "error", policyErr)
					allowed = false
				}
			}
			if allowed {
				syncEv, newLobbyID := s.syncMemberIntoActiveLobbyLocked(ctx, room, accountID, now)
				if newLobbyID != "" {
					recreatedLobbyID = newLobbyID
				}
				if syncEv != "" {
					if syncEv == rest.RoomEventVoiceUpdated || evType == "" {
						evType = syncEv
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
				lobbyToDelete = room.Voice.Lobby.ID
				room.Voice.Lobby.Generation++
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
		s.reconcileSaveAfterLobbyCreate(ctx, room.ID, recreatedLobbyID)
		return nil, err
	}
	if lobbyToDelete != "" {
		s.deleteLobbyOrEnqueue(ctx, lobbyToDelete)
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
		s.revokeDiscordTokenLocked(ctx, room)
		newHost := promoteOldestMember(room)
		evType = rest.RoomEventHostChanged
		targetID = newHost
	}
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return err
	}
	if member.VoiceStatus == rest.MemberVoiceStatusJoined && room.Voice.Lobby.ID != "" {
		s.bestEffortRemoveLobbyMember(ctx, room.Voice.Lobby.ID, member.DiscordUserID)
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
	lobbyID := room.Voice.Lobby.ID
	wasVoiceActive := room.Voice.Enabled || room.Voice.DesiredEnabled || room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating
	room.Voice.Lobby.Generation++
	room.State = rest.RoomStateClosed
	room.Version++
	room.UpdatedAt = now
	clearRoomVoice(room)

	if err := s.store.deleteRoom(ctx, room); err != nil {
		slog.WarnContext(ctx, "Failed to delete closed v3 room from Valkey", "room_id", room.ID, "error", err)
	}
	if wasVoiceActive {
		s.bestEffortReleaseVCSlot(ctx, room.ID)
	}
	if lobbyID != "" {
		s.deleteLobbyOrEnqueue(ctx, lobbyID)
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

	s.revokeDiscordTokenLocked(ctx, room)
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
	if target.VoiceStatus == rest.MemberVoiceStatusJoined && room.Voice.Lobby.ID != "" {
		s.bestEffortRemoveLobbyMember(ctx, room.Voice.Lobby.ID, target.DiscordUserID)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventMemberLeft, room, accountID, targetAccountID, now))
	return room.snapshotFor(accountID, now, true), nil
}

func (s *Service) UpdateVoice(ctx context.Context, accountID, clientVersion, _ string, roomID string, req rest.RoomVoiceUpdateRequest) (*rest.RoomSnapshotResponse, error) {
	roomID = strings.TrimSpace(roomID)
	unlock := s.lockRoom(roomID)

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		unlock()
		return nil, err
	}
	if !hit {
		unlock()
		return nil, ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		unlock()
		return nil, ErrRoomClosed
	}
	if room.HostAccountID != accountID {
		unlock()
		return nil, ErrNotHost
	}

	configUpdated := req.Config != nil
	if configUpdated {
		room.Voice.Config = cloneStringMap(req.Config)
	}

	wantEnabled := room.Voice.DesiredEnabled || room.Voice.Enabled
	if req.Enabled != nil {
		wantEnabled = *req.Enabled
	}

	switch {
	case wantEnabled && room.Voice.Lobby.Status != rest.VoiceLobbyStatusActive:
		// Deduplicate concurrent create attempts while creating lease is valid.
		if room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating && now.Before(room.Voice.Lobby.CreatingLeaseUntil) {
			if configUpdated {
				room.Version++
				room.UpdatedAt = now
				room.ExpiresAt = now.Add(s.roomTTL)
				if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
					unlock()
					return nil, err
				}
			}
			snap := room.snapshotFor(accountID, now, true)
			unlock()
			return snap, nil
		}
		// Enforce cooldown during failed retry_after window.
		if room.Voice.Lobby.Status == rest.VoiceLobbyStatusFailed &&
			!room.Voice.Lobby.RetryAfter.IsZero() &&
			now.Before(room.Voice.Lobby.RetryAfter) {
			if configUpdated {
				room.Version++
				room.UpdatedAt = now
				room.ExpiresAt = now.Add(s.roomTTL)
				if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
					unlock()
					return nil, err
				}
				s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
			}
			snap := room.snapshotFor(accountID, now, true)
			unlock()
			return snap, nil
		}

		if s.policy != nil {
			allowed, maxRooms, pErr := s.policy.CheckHostEnable(ctx, accountID, clientVersion)
			if pErr != nil {
				unlock()
				return nil, pErr
			}
			if !allowed {
				unlock()
				return nil, ErrFeatureNotEnabled
			}
			acquired, aErr := s.policy.AcquireActiveVCRoom(ctx, vcCapacityRoomKey(room.ID), maxRooms)
			if aErr != nil {
				unlock()
				return nil, aErr
			}
			if !acquired {
				unlock()
				return nil, ErrVCCapacityReached
			}
		}

		if s.discord == nil || s.identity == nil {
			room.Voice.DesiredEnabled = false
			room.Voice.Enabled = false
			room.Voice.Entitled = false
			room.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
			room.Voice.Lobby.CreatingLeaseUntil = time.Time{}
			room.Voice.Lobby.AttemptCount++
			room.Voice.Lobby.ErrorCode = rest.VoiceLobbyErrorNotConfigured
			room.Voice.Lobby.ErrorMessage = ErrDiscordNotConfigured.Error()
			room.Voice.Lobby.ErrorPermanent = true
			room.Voice.Lobby.RetryAfter = now.Add(10 * time.Second)
			room.Voice.Lobby.UpdatedAt = now
			resetMembersVoice(room)
			room.Version++
			room.UpdatedAt = now
			room.ExpiresAt = now.Add(s.roomTTL)
			saveErr := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout)
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			if saveErr != nil {
				unlock()
				return nil, saveErr
			}
			s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
			snap := room.snapshotFor(accountID, now, true)
			unlock()
			return snap, nil
		}

		// Transition to creating and release room lock before calling Discord POST /lobbies.
		room.Voice.DesiredEnabled = true
		room.Voice.Enabled = false
		room.Voice.Entitled = false
		room.Voice.Lobby.Generation++
		opGen := room.Voice.Lobby.Generation
		room.Voice.Lobby.Status = rest.VoiceLobbyStatusCreating
		room.Voice.Lobby.CreatingLeaseUntil = now.Add(DefaultLobbyCreatingLease)
		room.Voice.Lobby.ErrorCode = ""
		room.Voice.Lobby.ErrorMessage = ""
		room.Voice.Lobby.ErrorPermanent = false
		room.Voice.Lobby.RetryAfter = time.Time{}
		room.Voice.Lobby.UpdatedAt = now
		candidates := make([]RoomMember, 0, len(room.Members))
		for accID, m := range room.Members {
			if !s.isGuestVoiceAllowed(ctx, room, accID, m.ClientVersion) {
				m.VoiceStatus = rest.MemberVoiceStatusNone
				m.VoiceError = ""
				m.VoiceRetryAfter = time.Time{}
				room.Members[accID] = m
				continue
			}
			m.VoiceStatus = rest.MemberVoiceStatusPending
			m.VoiceError = ""
			m.VoiceRetryAfter = time.Time{}
			room.Members[accID] = m
			candidates = append(candidates, m)
		}
		hostAccountID := room.HostAccountID
		cfgCopy := cloneStringMap(room.Voice.Config)
		room.Version++
		room.UpdatedAt = now
		room.ExpiresAt = now.Add(s.roomTTL)
		if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
			unlock()
			return nil, err
		}
		s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
		unlock()

		initial, overflow, resolved, memberErrors, hostErr := s.buildInitialLobbyMembers(ctx, roomID, candidates, hostAccountID)
		var (
			createdLobby *discordapi.Lobby
			createErr    error
			errCode      string
			errMsg       string
			errPermanent bool
			retryAfter   time.Time
		)
		finishNow := s.now().UTC()
		if hostErr != nil {
			createErr = hostErr
			errCode = rest.VoiceLobbyErrorIdentityUnresolved
			errMsg = hostErr.Error()
			errPermanent = false
		} else {
			createdLobby, createErr = s.discord.CreateLobby(ctx, discordapi.CreateLobbyRequest{
				Metadata:           cfgCopy,
				Members:            initial,
				IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
			})
			finishNow = s.now().UTC()
		}

		// Re-lock and reload to reconcile with any concurrent disable/close/update.
		unlock = s.lockRoom(roomID)
		reloaded, rHit, rErr := s.store.loadRoom(ctx, roomID)
		if rErr != nil {
			unlock()
			if createdLobby != nil {
				s.deleteLobbyOrEnqueue(ctx, createdLobby.ID)
			}
			// Do not release the VC slot without confirming generation ownership; a newer
			// generation may already own it, and any stalled creating lease is reaped by Reaper.
			return nil, rErr
		}
		if !rHit || reloaded.State == rest.RoomStateClosed {
			unlock()
			if createdLobby != nil {
				s.deleteLobbyOrEnqueue(ctx, createdLobby.ID)
			}
			if !rHit || reloaded.Voice.Lobby.Generation == opGen {
				s.bestEffortReleaseVCSlot(ctx, roomID)
			}
			return nil, ErrRoomClosed
		}
		if reloaded.Voice.Lobby.Generation != opGen || !reloaded.Voice.DesiredEnabled {
			snap := reloaded.snapshotFor(accountID, finishNow, true)
			unlock()
			if createdLobby != nil {
				s.deleteLobbyOrEnqueue(ctx, createdLobby.ID)
			}
			if !reloaded.Voice.Enabled && reloaded.Voice.Lobby.Status != rest.VoiceLobbyStatusCreating {
				s.bestEffortReleaseVCSlot(ctx, roomID)
			}
			return snap, nil
		}

		if createErr != nil {
			attempt := reloaded.Voice.Lobby.AttemptCount + 1
			if hostErr == nil {
				errCode, errMsg, errPermanent, retryAfter = classifyDiscordLobbyError(createErr, attempt, finishNow)
			} else {
				retryAfter = finishNow.Add(lobbyRetryBackoff(attempt))
			}
			reloaded.Voice.DesiredEnabled = false
			reloaded.Voice.Enabled = false
			reloaded.Voice.Entitled = false
			reloaded.Voice.Lobby.Status = rest.VoiceLobbyStatusFailed
			reloaded.Voice.Lobby.CreatingLeaseUntil = time.Time{}
			reloaded.Voice.Lobby.AttemptCount = attempt
			reloaded.Voice.Lobby.ErrorCode = errCode
			reloaded.Voice.Lobby.ErrorMessage = errMsg
			reloaded.Voice.Lobby.ErrorPermanent = errPermanent
			reloaded.Voice.Lobby.RetryAfter = retryAfter
			reloaded.Voice.Lobby.UpdatedAt = finishNow
			resetMembersVoice(reloaded)
			reloaded.Version++
			reloaded.UpdatedAt = finishNow
			reloaded.ExpiresAt = finishNow.Add(s.roomTTL)
			saveErr := s.store.saveRoom(ctx, reloaded, s.roomTTL, s.memberTimeout)
			s.bestEffortReleaseVCSlot(ctx, reloaded.ID)
			if saveErr != nil {
				unlock()
				return nil, saveErr
			}
			s.store.publishEvent(ctx, reloaded.ID, s.newEvent(rest.RoomEventVoiceUpdated, reloaded, accountID, "", finishNow))
			snap := reloaded.snapshotFor(accountID, finishNow, true)
			unlock()
			return snap, nil
		}

		joinedSet := make(map[string]bool, len(initial)+len(overflow))
		for _, lm := range initial {
			joinedSet[lm.ID] = true
		}
		// Remove any initial candidates that left or were kicked while POST /lobbies was in flight.
		for _, c := range candidates {
			uid := resolved[c.AccountID]
			if uid == "" || !joinedSet[uid] {
				continue
			}
			if _, stillMember := reloaded.Members[c.AccountID]; !stillMember {
				s.bestEffortRemoveLobbyMember(ctx, createdLobby.ID, uid)
				delete(joinedSet, uid)
			}
		}

		memberRetryAfter := make(map[string]time.Time)
		recreatedBy404 := false
		finalLobbyID := createdLobby.ID
		reloaded.Voice.Lobby.RecreatedOn404 = false
		for _, m := range overflow {
			curMember, stillMember := reloaded.Members[m.AccountID]
			if !stillMember {
				continue
			}
			uid := resolved[m.AccountID]
			meta := map[string]string{"role": curMember.Role}
			if curMember.ClientID > 0 {
				meta["client_id"] = fmt.Sprintf("%d", curMember.ClientID)
			}
			if _, addErr := s.discord.AddLobbyMember(ctx, createdLobby.ID, uid, meta, 0); addErr != nil {
				if errors.Is(addErr, discordapi.ErrNotFound) {
					reloaded.Voice.Lobby.ID = createdLobby.ID
					finalLobbyID = s.recreateLostLobbyLocked(ctx, reloaded, finishNow)
					recreatedBy404 = true
					break
				}
				code, _, _, retryAt := classifyDiscordLobbyError(addErr, curMember.VoiceAttempts+1, finishNow)
				memberErrors[m.AccountID] = code
				memberRetryAfter[m.AccountID] = retryAt
				continue
			}
			joinedSet[uid] = true
		}

		if !recreatedBy404 {
			configSynced := true
			if !maps.Equal(cfgCopy, reloaded.Voice.Config) {
				if _, patchErr := s.discord.UpdateLobby(ctx, createdLobby.ID, discordapi.UpdateLobbyRequest{
					Metadata:           cloneStringMap(reloaded.Voice.Config),
					IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
				}); patchErr != nil {
					if errors.Is(patchErr, discordapi.ErrNotFound) {
						reloaded.Voice.Lobby.ID = createdLobby.ID
						finalLobbyID = s.recreateLostLobbyLocked(ctx, reloaded, finishNow)
						recreatedBy404 = true
					} else {
						slog.WarnContext(ctx, "Failed to sync concurrent config update after Discord lobby creation", "room_id", reloaded.ID, "lobby_id", createdLobby.ID, "error", patchErr)
						configSynced = false
					}
				}
			}

			if !recreatedBy404 {
				reloaded.Voice.Enabled = true
				reloaded.Voice.Entitled = true
				reloaded.Voice.DesiredEnabled = true
				reloaded.Voice.Lobby.ID = createdLobby.ID
				reloaded.Voice.Lobby.Status = rest.VoiceLobbyStatusActive
				reloaded.Voice.Lobby.CreatingLeaseUntil = time.Time{}
				reloaded.Voice.Lobby.AttemptCount = 0
				reloaded.Voice.Lobby.RecreatedOn404 = false
				reloaded.Voice.Lobby.ErrorCode = ""
				reloaded.Voice.Lobby.ErrorMessage = ""
				reloaded.Voice.Lobby.ErrorPermanent = false
				reloaded.Voice.Lobby.RetryAfter = time.Time{}
				reloaded.Voice.Lobby.CreatedAt = finishNow
				reloaded.Voice.Lobby.UpdatedAt = finishNow
				if configSynced {
					reloaded.Voice.Lobby.LastSyncedAt = finishNow
				} else {
					reloaded.Voice.Lobby.LastSyncedAt = time.Time{}
				}
				for accID, m := range reloaded.Members {
					uid := resolved[accID]
					inDiscordLobby := uid != "" && joinedSet[uid]
					if !s.isGuestVoiceAllowed(ctx, reloaded, accID, m.ClientVersion) {
						if inDiscordLobby {
							dCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discordOpTimeout)
							rmErr := s.discord.RemoveLobbyMember(dCtx, createdLobby.ID, uid)
							cancel()
							if rmErr != nil && !errors.Is(rmErr, discordapi.ErrNotFound) {
								slog.WarnContext(ctx, "Failed to remove policy-denied member from newly created Discord lobby; retaining joined status", "room_id", reloaded.ID, "lobby_id", createdLobby.ID, "account_id", accID, "error", rmErr)
								m.DiscordUserID = uid
								m.VoiceStatus = rest.MemberVoiceStatusJoined
								m.VoiceError = ""
								m.VoiceRetryAfter = time.Time{}
								m.VoiceAttempts = 0
								reloaded.Members[accID] = m
								continue
							}
						}
						m.VoiceStatus = rest.MemberVoiceStatusNone
						m.VoiceError = ""
						m.VoiceRetryAfter = time.Time{}
						m.VoiceAttempts = 0
					} else if inDiscordLobby {
						m.DiscordUserID = uid
						m.VoiceStatus = rest.MemberVoiceStatusJoined
						m.VoiceError = ""
						m.VoiceRetryAfter = time.Time{}
						m.VoiceAttempts = 0
					} else if code := memberErrors[accID]; code != "" {
						if uid := resolved[accID]; uid != "" {
							m.DiscordUserID = uid
						}
						m.VoiceStatus = rest.MemberVoiceStatusFailed
						m.VoiceError = code
						m.VoiceAttempts++
						if retryAt, ok := memberRetryAfter[accID]; ok && !retryAt.IsZero() {
							m.VoiceRetryAfter = retryAt
						} else {
							m.VoiceRetryAfter = finishNow.Add(lobbyRetryBackoff(m.VoiceAttempts))
						}
					} else {
						m.VoiceStatus = rest.MemberVoiceStatusPending
						m.VoiceError = ""
						m.VoiceRetryAfter = time.Time{}
					}
					reloaded.Members[accID] = m
				}
			}
		}

		reloaded.Version++
		reloaded.UpdatedAt = finishNow
		reloaded.ExpiresAt = finishNow.Add(s.roomTTL)
		if err := s.store.saveRoom(ctx, reloaded, s.roomTTL, s.memberTimeout); err != nil {
			s.reconcileSaveAfterLobbyCreate(ctx, reloaded.ID, finalLobbyID)
			unlock()
			return nil, err
		}
		s.store.publishEvent(ctx, reloaded.ID, s.newEvent(rest.RoomEventVoiceUpdated, reloaded, accountID, "", finishNow))
		snap := reloaded.snapshotFor(accountID, finishNow, true)
		unlock()
		return snap, nil

	case !wantEnabled && (room.Voice.DesiredEnabled || room.Voice.Enabled || room.Voice.Lobby.Status == rest.VoiceLobbyStatusActive || room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating || room.Voice.Lobby.Status == rest.VoiceLobbyStatusFailed):
		lobbyToDelete := room.Voice.Lobby.ID
		releaseSlot := room.Voice.Enabled || room.Voice.Lobby.Status == rest.VoiceLobbyStatusCreating
		room.Voice.Lobby.Generation++
		clearRoomVoice(room)
		room.Version++
		room.UpdatedAt = now
		room.ExpiresAt = now.Add(s.roomTTL)
		if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
			unlock()
			return nil, err
		}
		if releaseSlot {
			s.bestEffortReleaseVCSlot(ctx, room.ID)
		}
		if lobbyToDelete != "" {
			s.deleteLobbyOrEnqueue(ctx, lobbyToDelete)
		}
		s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
		snap := room.snapshotFor(accountID, now, true)
		unlock()
		return snap, nil

	case wantEnabled && room.Voice.Lobby.Status == rest.VoiceLobbyStatusActive && configUpdated && s.discord != nil && room.Voice.Lobby.ID != "":
		var recreatedLobbyID string
		if _, err := s.discord.UpdateLobby(ctx, room.Voice.Lobby.ID, discordapi.UpdateLobbyRequest{
			Metadata:           cloneStringMap(room.Voice.Config),
			IdleTimeoutSeconds: int(s.roomTTL.Seconds()),
		}); err != nil {
			if errors.Is(err, discordapi.ErrNotFound) {
				recreatedLobbyID = s.recreateLostLobbyLocked(ctx, room, now)
			} else {
				slog.WarnContext(ctx, "Failed to sync Discord lobby metadata update", "room_id", room.ID, "error", err)
			}
		} else {
			room.Voice.Lobby.LastSyncedAt = now
			room.Voice.Lobby.UpdatedAt = now
		}

		room.Version++
		room.UpdatedAt = now
		room.ExpiresAt = now.Add(s.roomTTL)
		if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
			s.reconcileSaveAfterLobbyCreate(ctx, room.ID, recreatedLobbyID)
			unlock()
			return nil, err
		}
		s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
		snap := room.snapshotFor(accountID, now, true)
		unlock()
		return snap, nil
	}

	room.Version++
	room.UpdatedAt = now
	room.ExpiresAt = now.Add(s.roomTTL)
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		unlock()
		return nil, err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventVoiceUpdated, room, accountID, "", now))
	snap := room.snapshotFor(accountID, now, true)
	unlock()
	return snap, nil
}

func (s *Service) PutShare(ctx context.Context, accountID, ip, roomID string, aupack []byte, visibility string, friendsOpen bool, roomInfo *rest.RoomInfo) (*RoomShare, error) {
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

	var share *RoomShare
	if room.Share != nil && now.Before(room.Share.ExpiresAt) {
		share = room.Share
		share.ExpiresAt = now.Add(s.shareTTL)
		share.FriendsOpen = friendsOpen
		if share.ActiveLink != nil && !now.Before(share.ActiveLink.ExpiresAt) {
			_ = s.store.revokeJoinToken(ctx, share.ActiveLink.Token)
			share.ActiveLink = nil
		}
	} else {
		if room.Share != nil {
			s.revokeDiscordTokenLocked(ctx, room)
			if room.Share.ActiveLink != nil {
				_ = s.store.revokeJoinToken(ctx, room.Share.ActiveLink.Token)
			}
		}
		room.ShareGeneration++
		share = &RoomShare{
			Generation:  room.ShareGeneration,
			ExpiresAt:   now.Add(s.shareTTL),
			FriendsOpen: friendsOpen,
		}
		room.Share = share
	}

	if share.FriendsOpen {
		if err := s.ensureDiscordTokenLocked(ctx, room, accountID, now); err != nil {
			return nil, err
		}
	} else {
		s.revokeDiscordTokenLocked(ctx, room)
	}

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

// CreateJoinLink mints a fresh fixed-TTL external temporary join link for the room,
// immediately revoking any previously active external temporary link without touching
// Discord or friend-invite tokens.
func (s *Service) CreateJoinLink(ctx context.Context, accountID, ip, roomID string) (*RoomShareLink, error) {
	if err := s.allowRate(ctx, joinLinkRateNamespace, accountID+":"+ip, joinLinkRateLimit, joinLinkRateWindow); err != nil {
		return nil, err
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
	if room.Share == nil {
		return nil, ErrShareNotFound
	}
	if !now.Before(room.Share.ExpiresAt) {
		return nil, ErrShareExpired
	}

	token, err := generateJoinToken()
	if err != nil {
		return nil, err
	}
	linkExpiresAt := now.Add(s.shareLinkTTL)
	if room.Share.ExpiresAt.Before(linkExpiresAt) {
		if refreshed, rErr := s.store.refreshShareAupackTTL(ctx, room.ID, s.shareLinkTTL); rErr != nil {
			return nil, rErr
		} else if !refreshed {
			return nil, ErrShareExpired
		}
		room.Share.ExpiresAt = linkExpiresAt
	}

	rec := JoinTokenRecord{
		Token:           token,
		RoomID:          room.ID,
		Kind:            JoinTokenKindShare,
		ShareGeneration: room.Share.Generation,
		IssuedBy:        accountID,
		CreatedAt:       now,
		ExpiresAt:       linkExpiresAt,
	}
	if err := s.store.saveJoinToken(ctx, rec, s.shareLinkTTL); err != nil {
		return nil, err
	}

	oldToken := ""
	if room.Share.ActiveLink != nil {
		oldToken = room.Share.ActiveLink.Token
	}
	link := &RoomShareLink{
		Token:     token,
		CreatedAt: now,
		ExpiresAt: linkExpiresAt,
	}
	room.Share.ActiveLink = link
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		// saveRoom may fail on index ZAdd after the room JSON SET already succeeded.
		// Reload the persisted room before deciding whether the new token is unused.
		persisted, hit, loadErr := s.store.loadRoom(ctx, room.ID)
		if loadErr == nil {
			persistedNew := hit && persisted.Share != nil && persisted.Share.ActiveLink != nil && persisted.Share.ActiveLink.Token == token
			if persistedNew {
				if oldToken != "" && oldToken != token {
					_ = s.store.revokeJoinToken(ctx, oldToken)
				}
			} else {
				_ = s.store.deleteJoinToken(ctx, token)
			}
		}
		return nil, err
	}
	if oldToken != "" && oldToken != token {
		_ = s.store.revokeJoinToken(ctx, oldToken)
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return link, nil
}

// RevokeJoinLink invalidates only the room's external temporary join link without
// affecting Discord Rich Presence or friend invite availability.
func (s *Service) RevokeJoinLink(ctx context.Context, accountID, roomID string) error {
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
	if room.Share == nil || room.Share.ActiveLink == nil {
		return nil
	}
	oldToken := room.Share.ActiveLink.Token
	room.Share.ActiveLink = nil
	now := s.now().UTC()
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return err
	}
	_ = s.store.revokeJoinToken(ctx, oldToken)
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return nil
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
	if room.Share != nil {
		s.revokeDiscordTokenLocked(ctx, room)
		if room.Share.ActiveLink != nil {
			_ = s.store.revokeJoinToken(ctx, room.Share.ActiveLink.Token)
		}
	}
	now := s.now().UTC()
	room.ShareGeneration++
	room.Share = nil
	room.Version++
	room.UpdatedAt = now
	if err := s.store.saveRoom(ctx, room, s.roomTTL, s.memberTimeout); err != nil {
		return err
	}
	s.store.publishEvent(ctx, room.ID, s.newEvent(rest.RoomEventUpdated, room, accountID, "", now))
	return nil
}

// IssueInviteJoinToken mints a short-lived temporary join token for a native friend invite
// or approved join request. Requires the room to be open with FriendsOpen share enabled.
func (s *Service) IssueInviteJoinToken(ctx context.Context, roomID, issuedBy, targetAccountID string, ttl time.Duration) (string, error) {
	roomID = strings.TrimSpace(roomID)
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	unlock := s.lockRoom(roomID)
	defer unlock()

	room, hit, err := s.store.loadRoom(ctx, roomID)
	if err != nil {
		return "", err
	}
	if !hit {
		return "", ErrRoomNotFound
	}
	now := s.now().UTC()
	if room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return "", ErrRoomClosed
	}
	if room.Share == nil || !room.Share.FriendsOpen {
		return "", ErrShareNotFound
	}
	if !now.Before(room.Share.ExpiresAt) {
		return "", ErrShareExpired
	}
	token, err := generateJoinToken()
	if err != nil {
		return "", err
	}
	rec := JoinTokenRecord{
		Token:           token,
		RoomID:          room.ID,
		Kind:            JoinTokenKindInvite,
		ShareGeneration: room.Share.Generation,
		IssuedBy:        issuedBy,
		TargetAccountID: targetAccountID,
		CreatedAt:       now,
		ExpiresAt:       now.Add(ttl),
	}
	if err := s.store.saveJoinToken(ctx, rec, ttl); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Service) resolveJoinToken(ctx context.Context, ip, token string) (*Room, *JoinTokenRecord, error) {
	if err := s.allowRate(ctx, joinTokenRateNamespace, ip, joinTokenRateLimit, joinTokenRateWindow); err != nil {
		return nil, nil, err
	}
	token = strings.TrimSpace(token)
	if !isValidJoinToken(token) {
		return nil, nil, fmt.Errorf("%w: invalid join token", ErrInvalidInput)
	}
	rec, hit, err := s.store.loadJoinToken(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	if !hit {
		return nil, nil, ErrJoinTokenNotFound
	}
	if rec.Revoked {
		return nil, nil, ErrJoinTokenExpired
	}
	now := s.now().UTC()
	if !now.Before(rec.ExpiresAt) {
		return nil, nil, ErrJoinTokenExpired
	}
	room, roomHit, err := s.store.loadRoom(ctx, rec.RoomID)
	if err != nil {
		return nil, nil, err
	}
	if !roomHit || room.State == rest.RoomStateClosed || !now.Before(room.ExpiresAt) {
		return nil, nil, ErrRoomClosed
	}
	if room.Share == nil || !now.Before(room.Share.ExpiresAt) || room.Share.Generation != rec.ShareGeneration {
		return nil, nil, ErrJoinTokenExpired
	}
	switch rec.Kind {
	case JoinTokenKindShare:
		if room.Share.ActiveLink == nil || room.Share.ActiveLink.Token != rec.Token || !now.Before(room.Share.ActiveLink.ExpiresAt) {
			return nil, nil, ErrJoinTokenExpired
		}
	case JoinTokenKindDiscord:
		if !room.Share.FriendsOpen || room.Share.DiscordToken != rec.Token {
			return nil, nil, ErrJoinTokenExpired
		}
	case JoinTokenKindInvite:
		if !room.Share.FriendsOpen {
			return nil, nil, ErrJoinTokenExpired
		}
	default:
		return nil, nil, ErrJoinTokenExpired
	}
	return room, rec, nil
}

func (s *Service) GetJoinMetaByToken(ctx context.Context, ip, token string) (*Room, *JoinTokenRecord, error) {
	return s.resolveJoinToken(ctx, ip, token)
}

func (s *Service) GetJoinDownloadByToken(ctx context.Context, ip, token string) (*rest.RoomJoinDownloadResponse, error) {
	room, rec, err := s.resolveJoinToken(ctx, ip, token)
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
	exp := rec.ExpiresAt
	if room.Share != nil && room.Share.ExpiresAt.Before(exp) {
		exp = room.Share.ExpiresAt
	}
	return &rest.RoomJoinDownloadResponse{
		RoomID:       room.ID,
		Aupack:       aupack,
		Room:         room.Room,
		VoiceEnabled: room.Voice.Enabled,
		ExpiresAt:    exp,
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

func resetMembersVoice(room *Room) {
	for id, m := range room.Members {
		m.VoiceStatus = rest.MemberVoiceStatusNone
		m.VoiceError = ""
		m.VoiceRetryAfter = time.Time{}
		m.VoiceAttempts = 0
		room.Members[id] = m
	}
}

func clearRoomVoice(room *Room) {
	gen := room.Voice.Lobby.Generation
	room.Voice.DesiredEnabled = false
	room.Voice.Enabled = false
	room.Voice.Entitled = false
	room.Voice.Lobby = RoomVoiceLobby{
		Status:     rest.VoiceLobbyStatusNone,
		Generation: gen,
	}
	resetMembersVoice(room)
}
