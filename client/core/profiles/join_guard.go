package profiles

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultRecentJoinTTL prevents duplicate handling of the same join session ID.
	DefaultRecentJoinTTL = 5 * time.Second
	// DefaultDirectJoinDebounceTTL prevents duplicate direct-join IPC requests to the same process and lobby.
	DefaultDirectJoinDebounceTTL = 5 * time.Second
	// DefaultRecentInviteMsgTTL deduplicates incoming Discord invite messages by message ID.
	DefaultRecentInviteMsgTTL = 60 * time.Second
)

// JoinGuard serializes and deduplicates game join sessions, direct-join IPC dispatches,
// and incoming invite message IDs.
type JoinGuard struct {
	mu                   sync.Mutex
	now                  func() time.Time
	attemptGen           uint64
	inFlightJoinSession  string
	recentJoinSessions   map[string]time.Time
	lastDirectJoinKey    string
	lastDirectJoinTime   time.Time
	recentInviteMessages map[uint64]time.Time
}

// NewJoinGuard creates a JoinGuard using nowFn (defaulting to time.Now when nil).
func NewJoinGuard(nowFn func() time.Time) *JoinGuard {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &JoinGuard{
		now:                  nowFn,
		recentJoinSessions:   make(map[string]time.Time),
		recentInviteMessages: make(map[uint64]time.Time),
	}
}

// TryStartSession reserves sessionID as the active in-flight join session.
// It returns false if sessionID is empty, another session is already in flight,
// or sessionID was started within DefaultRecentJoinTTL.
func (g *JoinGuard) TryStartSession(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.inFlightJoinSession != "" {
		return false
	}
	if g.recentJoinSessions == nil {
		g.recentJoinSessions = make(map[string]time.Time)
	}
	now := g.now()
	for k, t := range g.recentJoinSessions {
		if now.Sub(t) > DefaultRecentJoinTTL {
			delete(g.recentJoinSessions, k)
		}
	}
	if t, ok := g.recentJoinSessions[sessionID]; ok && now.Sub(t) < DefaultRecentJoinTTL {
		return false
	}

	g.attemptGen++
	g.inFlightJoinSession = sessionID
	g.recentJoinSessions[sessionID] = now
	return true
}

// AttemptGen returns the monotonically increasing counter of started join attempts.
func (g *JoinGuard) AttemptGen() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attemptGen
}

// FinishSession releases the in-flight lock if it currently belongs to sessionID.
func (g *JoinGuard) FinishSession(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inFlightJoinSession == sessionID {
		g.inFlightJoinSession = ""
	}
}

// TryDirectJoin returns true if a direct-join request for the given process and lobby
// has not been sent within DefaultDirectJoinDebounceTTL.
func (g *JoinGuard) TryDirectJoin(pid int, lobbyCode, matchMakerIP string, matchMakerPort uint16) bool {
	joinKey := fmt.Sprintf("%d:%s:%s:%d", pid, lobbyCode, matchMakerIP, matchMakerPort)
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now()
	if g.lastDirectJoinKey == joinKey && now.Sub(g.lastDirectJoinTime) < DefaultDirectJoinDebounceTTL {
		return false
	}
	g.lastDirectJoinKey = joinKey
	g.lastDirectJoinTime = now
	return true
}

// MarkInviteMessageHandled records msgID and reports true if it was already seen
// within DefaultRecentInviteMsgTTL. A zero msgID is never deduplicated.
func (g *JoinGuard) MarkInviteMessageHandled(msgID uint64) bool {
	if msgID == 0 {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now()
	if g.recentInviteMessages == nil {
		g.recentInviteMessages = make(map[uint64]time.Time)
	}
	for id, t := range g.recentInviteMessages {
		if now.Sub(t) > DefaultRecentInviteMsgTTL {
			delete(g.recentInviteMessages, id)
		}
	}
	if t, ok := g.recentInviteMessages[msgID]; ok && now.Sub(t) <= DefaultRecentInviteMsgTTL {
		return true
	}
	g.recentInviteMessages[msgID] = now
	return false
}

// SameAPIServerBase reports whether two API base URLs share the same scheme, host,
// and normalized path (case-insensitive for scheme and host).
func SameAPIServerBase(a, b string) bool {
	pa, errA := url.Parse(strings.TrimSpace(a))
	pb, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || pa.Scheme == "" || pa.Host == "" || pb.Scheme == "" || pb.Host == "" {
		return false
	}
	return strings.EqualFold(pa.Scheme, pb.Scheme) &&
		strings.EqualFold(pa.Host, pb.Host) &&
		strings.TrimRight(pa.Path, "/") == strings.TrimRight(pb.Path, "/")
}
