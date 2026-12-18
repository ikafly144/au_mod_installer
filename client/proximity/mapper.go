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
	mu           sync.RWMutex
	members      map[uint64]memberMetaRecord
	manualLinks  map[uint64]int // discordUID -> clientID
	lastResolved map[uint64]int // discordUID -> resolved clientID
}

// NewPlayerMapper creates an empty PlayerMapper.
func NewPlayerMapper() *PlayerMapper {
	return &PlayerMapper{
		members:      make(map[uint64]memberMetaRecord),
		manualLinks:  make(map[uint64]int),
		lastResolved: make(map[uint64]int),
	}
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

// Resolve matches Discord users to the current Among Us player list.
// Priority: manual override -> ClientID -> PlayerID -> unique case-insensitive name.
func (m *PlayerMapper) Resolve(players []PlayerState) (linked map[uint64]*PlayerState, unlinked []PlayerState) {
	m.mu.Lock()
	defer m.mu.Unlock()

	linked = make(map[uint64]*PlayerState, len(m.members))
	if len(players) == 0 {
		m.lastResolved = make(map[uint64]int)
		return linked, nil
	}

	byClientID := make(map[int]*PlayerState, len(players))
	byPlayerID := make(map[int]*PlayerState, len(players))
	nameCounts := make(map[string]int, len(players))
	byUniqueName := make(map[string]*PlayerState, len(players))

	playerCopies := make([]PlayerState, len(players))
	copy(playerCopies, players)

	for i := range playerCopies {
		p := &playerCopies[i]
		if p.ClientID > 0 {
			byClientID[p.ClientID] = p
		}
		if p.PlayerID >= 0 {
			byPlayerID[p.PlayerID] = p
		}
		if norm := normalizeName(p.Name); norm != "" {
			nameCounts[norm]++
			byUniqueName[norm] = p
		}
	}

	claimedPlayers := make(map[int]bool, len(players))
	resolvedClientIDs := make(map[uint64]int, len(m.members))

	// Pass 1: Manual overrides
	for uid, cid := range m.manualLinks {
		if _, exists := m.members[uid]; !exists {
			continue
		}
		if p, ok := byClientID[cid]; ok && !claimedPlayers[p.ClientID] {
			linked[uid] = p
			claimedPlayers[p.ClientID] = true
			resolvedClientIDs[uid] = p.ClientID
		}
	}

	// Pass 2: Exact ClientID match
	for uid, rec := range m.members {
		if _, already := linked[uid]; already || rec.ClientID <= 0 {
			continue
		}
		if p, ok := byClientID[rec.ClientID]; ok && !claimedPlayers[p.ClientID] {
			linked[uid] = p
			claimedPlayers[p.ClientID] = true
			resolvedClientIDs[uid] = p.ClientID
		}
	}

	// Pass 3: Exact PlayerID match
	for uid, rec := range m.members {
		if _, already := linked[uid]; already || rec.PlayerID < 0 {
			continue
		}
		if p, ok := byPlayerID[rec.PlayerID]; ok && !claimedPlayers[p.ClientID] {
			linked[uid] = p
			if p.ClientID > 0 {
				claimedPlayers[p.ClientID] = true
				resolvedClientIDs[uid] = p.ClientID
			}
		}
	}

	// Pass 4: Unique case-insensitive name match
	for uid, rec := range m.members {
		if _, already := linked[uid]; already {
			continue
		}
		norm := normalizeName(rec.PlayerName)
		if norm == "" || nameCounts[norm] != 1 {
			continue
		}
		if p, ok := byUniqueName[norm]; ok {
			if p.ClientID > 0 && claimedPlayers[p.ClientID] {
				continue
			}
			linked[uid] = p
			if p.ClientID > 0 {
				claimedPlayers[p.ClientID] = true
				resolvedClientIDs[uid] = p.ClientID
			}
		}
	}

	m.lastResolved = resolvedClientIDs

	for i := range playerCopies {
		p := playerCopies[i]
		if p.ClientID > 0 && claimedPlayers[p.ClientID] {
			continue
		}
		isLinked := false
		for _, lp := range linked {
			if lp == &playerCopies[i] {
				isLinked = true
				break
			}
		}
		if !isLinked {
			unlinked = append(unlinked, p)
		}
	}

	return linked, unlinked
}

// DiscordUserByClientID returns the Discord UID last resolved to the given Among Us ClientID.
func (m *PlayerMapper) DiscordUserByClientID(clientID int) (uint64, bool) {
	if clientID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for uid, cid := range m.lastResolved {
		if cid == clientID {
			return uid, true
		}
	}
	for uid, rec := range m.members {
		if rec.ClientID == clientID {
			return uid, true
		}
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
