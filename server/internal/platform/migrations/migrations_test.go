package migrations

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedMigrations_DiscoverAndDirectives(t *testing.T) {
	sqlFS, err := FS()
	require.NoError(t, err)

	// sql.Open with pgx is lazy (does not dial on Open), allowing NewProvider to
	// verify migration file discovery, version ordering, and session locker setup
	// without a live DB connection.
	dummyDB, err := sql.Open("pgx", "postgres://127.0.0.1:1/unused?sslmode=disable")
	require.NoError(t, err)
	defer dummyDB.Close()

	provider, err := NewProvider(dummyDB)
	require.NoError(t, err)

	sources := provider.ListSources()
	require.Len(t, sources, 7)
	assert.Equal(t, int64(1), sources[0].Version)
	assert.Equal(t, int64(2), sources[1].Version)
	assert.Equal(t, int64(3), sources[2].Version)
	assert.Equal(t, int64(4), sources[3].Version)
	assert.Equal(t, int64(5), sources[4].Version)
	assert.Equal(t, int64(6), sources[5].Version)
	assert.Equal(t, int64(7), sources[6].Version)

	// Explicitly inspect each embedded SQL file because goose.NewProvider does not
	// parse SQL bodies until execution time.
	entries, err := fs.ReadDir(sqlFS, ".")
	require.NoError(t, err)
	sqlCount := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		sqlCount++
		raw, err := fs.ReadFile(sqlFS, entry.Name())
		require.NoError(t, err, entry.Name())
		content := string(raw)

		_, afterUp, hasUp := strings.Cut(content, "-- +goose Up")
		require.True(t, hasUp, "%s missing -- +goose Up directive", entry.Name())

		upBody, downBody, hasDown := strings.Cut(afterUp, "-- +goose Down")
		require.True(t, hasDown, "%s missing -- +goose Down directive after -- +goose Up", entry.Name())

		assert.NotEmpty(t, strings.TrimSpace(upBody), "%s has empty Up section", entry.Name())
		assert.NotEmpty(t, strings.TrimSpace(downBody), "%s has empty Down section", entry.Name())
	}
	assert.Equal(t, len(sources), sqlCount)
}

func TestMigrations_PostgresUpDownRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping live PostgreSQL migration round-trip test")
	}

	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer db.Close()

	require.NoError(t, db.PingContext(ctx))

	_, err = Up(ctx, db)
	require.NoError(t, err)

	// Re-applying Up must be a no-op.
	res, err := Up(ctx, db)
	require.NoError(t, err)
	assert.Empty(t, res)

	// Roll back all 7 migrations, then re-apply.
	for range 7 {
		_, err = Down(ctx, db)
		require.NoError(t, err)
	}
	res, err = Up(ctx, db)
	require.NoError(t, err)
	assert.Len(t, res, 7)
}

type captureDeadlineLocker struct {
	hasDeadline bool
	remaining   time.Duration
}

func (c *captureDeadlineLocker) SessionLock(context.Context, *sql.Conn) error { return nil }

func (c *captureDeadlineLocker) SessionUnlock(ctx context.Context, _ *sql.Conn) error {
	dl, ok := ctx.Deadline()
	c.hasDeadline = ok
	if ok {
		c.remaining = time.Until(dl)
	}
	return nil
}

func TestTimeoutSessionLocker_BoundsWithoutCancelContext(t *testing.T) {
	inner := &captureDeadlineLocker{}
	wrapped := &timeoutSessionLocker{
		SessionLocker: inner,
		unlockTimeout: 5 * time.Second,
	}

	err := wrapped.SessionUnlock(context.WithoutCancel(context.Background()), nil)
	require.NoError(t, err)
	assert.True(t, inner.hasDeadline, "SessionUnlock must receive a context with a deadline")
	assert.Greater(t, inner.remaining, time.Duration(0))
	assert.LessOrEqual(t, inner.remaining, 5*time.Second)
}
