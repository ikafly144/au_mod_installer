package proximity

import (
	"strconv"
	"strings"
	"sync"
)

type memberMetaRecord struct {
	ClientID   int
	PlayerID   int
	PlayerName string
}

// PlayerMapper maps Discord user IDs in the lobby to Among Us PlayerState records.
type PlayerMapper struct {
	mu            sync.RWMutex
	members       map[uint64]memberMetaRecord
	manualLinks   map[uint64]int // discordUID -> clientID
	lastResolved  map[uint64]int // discordUID -> resolved clientID
	localUID      uint64
	localClientID int
	localPlayerID int
	localName     string
}

// NewPlayerMapper creates an empty PlayerMapper.
func NewPlayerMapper() *PlayerMapper {
	return &PlayerMapper{
		members:       make(map[uint64]memberMetaRecord),
		manualLinks:   make(map[uint64]int),
		lastResolved:  make(map[uint64]int),
		localPlayerID: -1,
	}
}

// SetLocalHint registers the logged-in local user's Discord UID and local Among Us player hints
// so the local player is auto-linked even before Discord lobby metadata round-trips.
// Pass discordUID == 0 to clear the hint.
func (m *PlayerMapper) SetLocalHint(discordUID uint64, clientID, playerID int, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if discordUID == 0 {
		m.localUID = 0
		m.localClientID = 0
		m.localPlayerID = -1
		m.localName = ""
		return
	}
	m.localUID = discordUID
	m.localClientID = clientID
	m.localPlayerID = playerID
	m.localName = strings.TrimSpace(name)
}

// SyncMembers updates all known lobby members and their metadata.
func (m *PlayerMapper) SyncMembers(members []LobbyMemberInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()

	next := make(map[uint64]memberMetaRecord, len(members))
	for _, mem := range members {
		rec := memberMetaRecord{
			ClientID:   parseIntOr(mem.Metadata[MemberMetaClientID], -1),
			PlayerID:   parseIntOr(mem.Metadata[MemberMetaPlayerID], -1),
			PlayerName: strings.TrimSpace(mem.Metadata[MemberMetaPlayerName]),
		}
		if rec.PlayerName == "" {
			rec.PlayerName = strings.TrimSpace(mem.DisplayName)
		}
		next[mem.UserID] = rec
	}
	m.members = next
}

// SetManualOverride pins a Discord user ID to a specific Among Us ClientID.
// Pass clientID <= 0 to clear the override.
func (m *PlayerMapper) SetManualOverride(discordUID uint64, clientID int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if clientID <= 0 {
		delete(m.manualLinks, discordUID)
		return
	}
	m.manualLinks[discordUID] = clientID
}

// ResetResolved clears cached player-to-Discord linkages when leaving or switching rooms.
func (m *PlayerMapper) ResetResolved() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastResolved = nil
}

// Resolve matches Discord users to the current Among Us player list and updates lastResolved.
// Priority: manual override -> local auto-link -> ClientID -> PlayerID -> unique case-insensitive name.
func (m *PlayerMapper) Resolve(players []PlayerState) (linked map[uint64]*PlayerState, unlinked []PlayerState) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var resolvedClientIDs map[uint64]int
	linked, unlinked, resolvedClientIDs = resolveFromState(
		m.members,
		m.manualLinks,
		m.localUID,
		m.localClientID,
		m.localPlayerID,
		m.localName,
		players,
	)
	m.lastResolved = resolvedClientIDs
	return linked, unlinked
}

// ResolveReadOnly matches Discord users to players without mutating any mapper state.
func (m *PlayerMapper) ResolveReadOnly(players []PlayerState, localUID uint64, localClientID, localPlayerID int, localName string) (linked map[uint64]*PlayerState, unlinked []PlayerState) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	linked, unlinked, _ = resolveFromState(
		m.members,
		m.manualLinks,
		localUID,
		localClientID,
		localPlayerID,
		strings.TrimSpace(localName),
		players,
	)
	return linked, unlinked
}

func resolveFromState(
	members map[uint64]memberMetaRecord,
	manualLinks map[uint64]int,
	localUID uint64,
	localClientID, localPlayerID int,
	localName string,
	players []PlayerState,
) (linked map[uint64]*PlayerState, unlinked []PlayerState, resolvedClientIDs map[uint64]int) {
	linked = make(map[uint64]*PlayerState, len(members))
	resolvedClientIDs = make(map[uint64]int, len(members)+1)
	if len(players) == 0 {
		return linked, nil, resolvedClientIDs
	}

	byClientID := make(map[int]int, len(players))
	byPlayerID := make(map[int]int, len(players))
	nameCounts := make(map[string]int, len(players))
	byUniqueName := make(map[string]int, len(players))

	playerCopies := make([]PlayerState, len(players))
	copy(playerCopies, players)

	for i := range playerCopies {
		p := &playerCopies[i]
		if p.ClientID > 0 {
			byClientID[p.ClientID] = i
		}
		if p.PlayerID >= 0 {
			byPlayerID[p.PlayerID] = i
		}
		if norm := normalizeName(p.Name); norm != "" {
			nameCounts[norm]++
			byUniqueName[norm] = i
		}
	}

	claimedIdx := make(map[int]bool, len(players))

	claim := func(uid uint64, idx int) {
		p := &playerCopies[idx]
		linked[uid] = p
		claimedIdx[idx] = true
		if p.ClientID > 0 {
			resolvedClientIDs[uid] = p.ClientID
		}
	}

	// Pass 1: Manual overrides
	for uid, cid := range manualLinks {
		if _, exists := members[uid]; !exists {
			continue
		}
		if idx, ok := byClientID[cid]; ok && !claimedIdx[idx] {
			claim(uid, idx)
		}
	}

	// Pass 1.5: Local logged-in Discord user auto-link
	if localUID != 0 {
		if _, already := linked[localUID]; !already {
			matchedIdx := -1
			for i := range playerCopies {
				if claimedIdx[i] {
					continue
				}
				if playerCopies[i].IsLocal {
					matchedIdx = i
					break
				}
			}
			if matchedIdx < 0 && localClientID > 0 {
				if idx, ok := byClientID[localClientID]; ok && !claimedIdx[idx] {
					matchedIdx = idx
				}
			}
			if matchedIdx < 0 && localPlayerID >= 0 {
				if idx, ok := byPlayerID[localPlayerID]; ok && !claimedIdx[idx] {
					matchedIdx = idx
				}
			}
			if matchedIdx < 0 && localName != "" {
				norm := normalizeName(localName)
				if nameCounts[norm] == 1 {
					if idx, ok := byUniqueName[norm]; ok && !claimedIdx[idx] {
						matchedIdx = idx
					}
				}
			}
			if matchedIdx >= 0 {
				claim(localUID, matchedIdx)
			}
		}
	}

	// Pass 2: Exact ClientID match (skip ambiguous duplicate claims across members)
	clientIDClaims := make(map[int]int, len(members))
	for uid, rec := range members {
		if _, already := linked[uid]; already || rec.ClientID <= 0 {
			continue
		}
		clientIDClaims[rec.ClientID]++
	}
	for uid, rec := range members {
		if _, already := linked[uid]; already || rec.ClientID <= 0 || clientIDClaims[rec.ClientID] != 1 {
			continue
		}
		if idx, ok := byClientID[rec.ClientID]; ok && !claimedIdx[idx] {
			claim(uid, idx)
		}
	}

	// Pass 3: Exact PlayerID match (skip duplicate claims and players with ambiguous ClientID claims)
	playerIDClaims := make(map[int]int, len(members))
	for uid, rec := range members {
		if _, already := linked[uid]; already || rec.PlayerID < 0 {
			continue
		}
		playerIDClaims[rec.PlayerID]++
	}
	for uid, rec := range members {
		if _, already := linked[uid]; already || rec.PlayerID < 0 || playerIDClaims[rec.PlayerID] != 1 {
			continue
		}
		if idx, ok := byPlayerID[rec.PlayerID]; ok && !claimedIdx[idx] {
			if playerCopies[idx].ClientID > 0 && clientIDClaims[playerCopies[idx].ClientID] > 1 {
				continue
			}
			claim(uid, idx)
		}
	}

	// Pass 4: Unique case-insensitive name match (skip duplicate member claims and ambiguous ClientID targets)
	memberNameClaims := make(map[string]int, len(members))
	for uid, rec := range members {
		if _, already := linked[uid]; already {
			continue
		}
		if norm := normalizeName(rec.PlayerName); norm != "" {
			memberNameClaims[norm]++
		}
	}
	for uid, rec := range members {
		if _, already := linked[uid]; already {
			continue
		}
		norm := normalizeName(rec.PlayerName)
		if norm == "" || nameCounts[norm] != 1 || memberNameClaims[norm] != 1 {
			continue
		}
		if idx, ok := byUniqueName[norm]; ok && !claimedIdx[idx] {
			if playerCopies[idx].ClientID > 0 && clientIDClaims[playerCopies[idx].ClientID] > 1 {
				continue
			}
			claim(uid, idx)
		}
	}

	for i := range playerCopies {
		if claimedIdx[i] {
			continue
		}
		unlinked = append(unlinked, playerCopies[i])
	}

	return linked, unlinked, resolvedClientIDs
}

// DiscordUserByClientID returns the Discord UID reliably resolved to the given Among Us ClientID.
// Duplicate self-reported ClientID claims across members are rejected as ambiguous.
func (m *PlayerMapper) DiscordUserByClientID(clientID int) (uint64, bool) {
	if clientID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for uid, cid := range m.manualLinks {
		if cid == clientID {
			if _, exists := m.members[uid]; exists {
				return uid, true
			}
		}
	}
	if m.localUID != 0 && m.localClientID == clientID {
		return m.localUID, true
	}
	var matchedUID uint64
	claimCount := 0
	for uid, rec := range m.members {
		if rec.ClientID == clientID {
			matchedUID = uid
			claimCount++
		}
	}
	if claimCount == 1 {
		return matchedUID, true
	}
	return 0, false
}

func parseIntOr(s string, fallback int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return v
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
