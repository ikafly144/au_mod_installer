package friends

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

type pairKey struct {
	low  string
	high string
}

func makePairKey(a, b string) pairKey {
	l, h := canonicalPair(a, b)
	return pairKey{low: l, high: h}
}

type blockKey struct {
	blocker string
	blocked string
}

// MemoryStore is an in-memory Store implementation for unit and HTTP tests.
type MemoryStore struct {
	mu          sync.Mutex
	profiles    map[string]Profile
	byCode      map[string]string
	friendships map[pairKey]time.Time
	requests    map[string]FriendRequest
	blocks      map[blockKey]time.Time
}

var _ Store = (*MemoryStore)(nil)

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		profiles:    make(map[string]Profile),
		byCode:      make(map[string]string),
		friendships: make(map[pairKey]time.Time),
		requests:    make(map[string]FriendRequest),
		blocks:      make(map[blockKey]time.Time),
	}
}

func (m *MemoryStore) GetOrCreateProfile(_ context.Context, accountID, defaultFriendCode string, now time.Time) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.profiles[accountID]; ok {
		cp := p
		return &cp, nil
	}
	if _, exists := m.byCode[defaultFriendCode]; exists {
		return nil, ErrRequestAlreadyExists
	}
	p := Profile{
		AccountID:          accountID,
		DisplayName:        "",
		FriendCode:         defaultFriendCode,
		AvatarPreset:       rest.DefaultAvatarPreset,
		PresenceVisibility: rest.PresenceVisibilityFriends,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	m.profiles[accountID] = p
	m.byCode[defaultFriendCode] = accountID
	cp := p
	return &cp, nil
}

func (m *MemoryStore) GetProfile(_ context.Context, accountID string) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[accountID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := p
	return &cp, nil
}

func (m *MemoryStore) GetProfiles(_ context.Context, accountIDs []string) (map[string]Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]Profile, len(accountIDs))
	for _, id := range accountIDs {
		if p, ok := m.profiles[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (m *MemoryStore) GetProfileByFriendCode(_ context.Context, canonicalCode string) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byCode[canonicalCode]
	if !ok {
		return nil, ErrNotFound
	}
	p := m.profiles[id]
	return &p, nil
}

func (m *MemoryStore) UpdateProfile(_ context.Context, accountID string, upd ProfileUpdate, now time.Time) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[accountID]
	if !ok {
		return nil, ErrNotFound
	}
	if upd.DisplayName != nil {
		p.DisplayName = *upd.DisplayName
	}
	if upd.AvatarPreset != nil {
		p.AvatarPreset = *upd.AvatarPreset
	}
	if upd.PresenceVisibility != nil {
		p.PresenceVisibility = *upd.PresenceVisibility
	}
	p.UpdatedAt = now
	m.profiles[accountID] = p
	cp := p
	return &cp, nil
}

func (m *MemoryStore) SetFriendCode(_ context.Context, accountID, newCanonicalCode string, now time.Time) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[accountID]
	if !ok {
		return nil, ErrNotFound
	}
	if owner, exists := m.byCode[newCanonicalCode]; exists && owner != accountID {
		return nil, ErrRequestAlreadyExists
	}
	delete(m.byCode, p.FriendCode)
	p.FriendCode = newCanonicalCode
	p.UpdatedAt = now
	m.profiles[accountID] = p
	m.byCode[newCanonicalCode] = accountID
	cp := p
	return &cp, nil
}

func (m *MemoryStore) ListFriendships(_ context.Context, accountID string) ([]Friendship, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Friendship, 0)
	for pair, createdAt := range m.friendships {
		if pair.low == accountID {
			out = append(out, Friendship{PeerAccountID: pair.high, CreatedAt: createdAt})
		} else if pair.high == accountID {
			out = append(out, Friendship{PeerAccountID: pair.low, CreatedAt: createdAt})
		}
	}
	slices.SortFunc(out, func(a, b Friendship) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.PeerAccountID, b.PeerAccountID)
	})
	return out, nil
}

func (m *MemoryStore) AreFriends(_ context.Context, a, b string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.friendships[makePairKey(a, b)]
	return ok, nil
}

func (m *MemoryStore) RemoveFriendship(_ context.Context, a, b string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := makePairKey(a, b)
	if _, ok := m.friendships[k]; !ok {
		return false, nil
	}
	delete(m.friendships, k)
	return true, nil
}

func (m *MemoryStore) ListPendingRequests(_ context.Context, accountID string) ([]FriendRequest, []FriendRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	incoming := make([]FriendRequest, 0)
	outgoing := make([]FriendRequest, 0)
	for _, r := range m.requests {
		if r.Status != rest.FriendRequestPending {
			continue
		}
		if r.ToAccountID == accountID {
			incoming = append(incoming, r)
		} else if r.FromAccountID == accountID {
			outgoing = append(outgoing, r)
		}
	}
	sortFn := func(a, b FriendRequest) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	}
	slices.SortFunc(incoming, sortFn)
	slices.SortFunc(outgoing, sortFn)
	return incoming, outgoing, nil
}

func (m *MemoryStore) GetFriendRequestByID(_ context.Context, requestID string) (*FriendRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[requestID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := r
	return &cp, nil
}

func (m *MemoryStore) CreateFriendRequest(_ context.Context, id, fromID, toID string, now time.Time) (*CreateRequestResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for reqID, r := range m.requests {
		if r.Status != rest.FriendRequestPending {
			continue
		}
		if r.FromAccountID == toID && r.ToAccountID == fromID {
			r.Status = rest.FriendRequestAccepted
			r.UpdatedAt = now
			m.requests[reqID] = r
			m.friendships[makePairKey(fromID, toID)] = now
			return &CreateRequestResult{
				Request:      r,
				AutoAccepted: true,
				Friendship:   &Friendship{PeerAccountID: toID, CreatedAt: now},
			}, nil
		}
		if r.FromAccountID == fromID && r.ToAccountID == toID {
			return nil, ErrRequestAlreadyExists
		}
	}
	req := FriendRequest{
		ID:            id,
		FromAccountID: fromID,
		ToAccountID:   toID,
		Status:        rest.FriendRequestPending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	m.requests[id] = req
	return &CreateRequestResult{Request: req}, nil
}

func (m *MemoryStore) AcceptFriendRequest(_ context.Context, requestID, actorID string, now time.Time) (*FriendRequest, *Friendship, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[requestID]
	if !ok {
		return nil, nil, ErrNotFound
	}
	if r.ToAccountID != actorID {
		return nil, nil, ErrForbidden
	}
	if r.Status != rest.FriendRequestPending {
		return nil, nil, ErrNotFound
	}
	r.Status = rest.FriendRequestAccepted
	r.UpdatedAt = now
	m.requests[requestID] = r
	m.friendships[makePairKey(r.FromAccountID, r.ToAccountID)] = now
	return &r, &Friendship{PeerAccountID: r.FromAccountID, CreatedAt: now}, nil
}

func (m *MemoryStore) DeclineFriendRequest(_ context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error) {
	return m.transitionLocked(requestID, actorID, false, rest.FriendRequestDeclined, now)
}

func (m *MemoryStore) CancelFriendRequest(_ context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error) {
	return m.transitionLocked(requestID, actorID, true, rest.FriendRequestCanceled, now)
}

func (m *MemoryStore) transitionLocked(requestID, actorID string, expectSender bool, nextStatus string, now time.Time) (*FriendRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[requestID]
	if !ok {
		return nil, ErrNotFound
	}
	if (expectSender && r.FromAccountID != actorID) || (!expectSender && r.ToAccountID != actorID) {
		return nil, ErrForbidden
	}
	if r.Status != rest.FriendRequestPending {
		return nil, ErrNotFound
	}
	r.Status = nextStatus
	r.UpdatedAt = now
	m.requests[requestID] = r
	return &r, nil
}

func (m *MemoryStore) ListBlocks(_ context.Context, blockerID string) ([]Block, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Block, 0)
	for k, createdAt := range m.blocks {
		if k.blocker == blockerID {
			out = append(out, Block{BlockedAccountID: k.blocked, CreatedAt: createdAt})
		}
	}
	slices.SortFunc(out, func(a, b Block) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.BlockedAccountID, b.BlockedAccountID)
	})
	return out, nil
}

func (m *MemoryStore) IsBlockedEitherWay(_ context.Context, a, b string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ab := m.blocks[blockKey{blocker: a, blocked: b}]
	_, ba := m.blocks[blockKey{blocker: b, blocked: a}]
	return ab || ba, nil
}

func (m *MemoryStore) AddBlock(_ context.Context, blockerID, blockedID string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blocks[blockKey{blocker: blockerID, blocked: blockedID}] = now
	k := makePairKey(blockerID, blockedID)
	_, wasFriends := m.friendships[k]
	delete(m.friendships, k)
	for id, r := range m.requests {
		if r.Status != rest.FriendRequestPending {
			continue
		}
		if (r.FromAccountID == blockerID && r.ToAccountID == blockedID) ||
			(r.FromAccountID == blockedID && r.ToAccountID == blockerID) {
			r.Status = rest.FriendRequestCanceled
			r.UpdatedAt = now
			m.requests[id] = r
		}
	}
	return wasFriends, nil
}

func (m *MemoryStore) RemoveBlock(_ context.Context, blockerID, blockedID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.blocks, blockKey{blocker: blockerID, blocked: blockedID})
	return nil
}
