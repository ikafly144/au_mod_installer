package profiles

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestJoinGuardSessionLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	g := NewJoinGuard(func() time.Time { return now })

	assert.False(t, g.TryStartSession(""))
	assert.False(t, g.TryStartSession("   "))
	assert.Equal(t, uint64(0), g.AttemptGen())

	assert.True(t, g.TryStartSession("  sess-1  "))
	assert.Equal(t, uint64(1), g.AttemptGen())

	// Blocked while sess-1 is in flight (even for a different session).
	assert.False(t, g.TryStartSession("sess-2"))
	assert.Equal(t, uint64(1), g.AttemptGen())

	// Finishing a different session does not release sess-1.
	g.FinishSession("sess-2")
	assert.False(t, g.TryStartSession("sess-2"))

	g.FinishSession("sess-1")

	// Same session blocked within DefaultRecentJoinTTL.
	now = now.Add(DefaultRecentJoinTTL - time.Second)
	assert.False(t, g.TryStartSession("sess-1"))
	// Different session allowed once in-flight is cleared.
	assert.True(t, g.TryStartSession("sess-2"))
	assert.Equal(t, uint64(2), g.AttemptGen())
	g.FinishSession("sess-2")

	// Same session allowed again once TTL expires.
	now = now.Add(time.Second)
	assert.True(t, g.TryStartSession("sess-1"))
	assert.Equal(t, uint64(3), g.AttemptGen())
	g.FinishSession("sess-1")
}

func TestJoinGuardDirectJoinDebounce(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	g := NewJoinGuard(func() time.Time { return now })

	assert.True(t, g.TryDirectJoin(1234, "ABCDEF", "127.0.0.1", 22023))
	assert.False(t, g.TryDirectJoin(1234, "ABCDEF", "127.0.0.1", 22023))
	// Different key is allowed immediately.
	assert.True(t, g.TryDirectJoin(1234, "ZYXWVU", "127.0.0.1", 22023))

	now = now.Add(DefaultDirectJoinDebounceTTL)
	assert.True(t, g.TryDirectJoin(1234, "ZYXWVU", "127.0.0.1", 22023))
}

func TestJoinGuardInviteMessageDedup(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	g := NewJoinGuard(func() time.Time { return now })

	assert.False(t, g.MarkInviteMessageHandled(0))
	assert.False(t, g.MarkInviteMessageHandled(0))

	assert.False(t, g.MarkInviteMessageHandled(99))
	assert.True(t, g.MarkInviteMessageHandled(99))

	now = now.Add(DefaultRecentInviteMsgTTL)
	// Exact TTL boundary is still considered handled (<=).
	assert.True(t, g.MarkInviteMessageHandled(99))

	now = now.Add(time.Millisecond)
	assert.False(t, g.MarkInviteMessageHandled(99))
}

func TestJoinGuardConcurrentAccess(t *testing.T) {
	g := NewJoinGuard(nil)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sess := fmt.Sprintf("sess-%d", id)
			if g.TryStartSession(sess) {
				_ = g.AttemptGen()
				g.FinishSession(sess)
			}
			_ = g.TryDirectJoin(id, "CODE", "127.0.0.1", 22023)
			_ = g.MarkInviteMessageHandled(uint64(id + 1))
		}(i)
	}
	wg.Wait()
}

func TestSameAPIServerBase(t *testing.T) {
	assert.True(t, SameAPIServerBase("https://api.example.com/v2/", "HTTPS://API.EXAMPLE.COM/v2"))
	assert.True(t, SameAPIServerBase("  http://localhost:8080  ", "http://localhost:8080/"))
	assert.False(t, SameAPIServerBase("https://api.example.com/v2", "https://api.example.com/v1"))
	assert.False(t, SameAPIServerBase("http://api.example.com", "https://api.example.com"))
	assert.False(t, SameAPIServerBase("", "https://api.example.com"))
	assert.False(t, SameAPIServerBase("not-a-url", "https://api.example.com"))
}
