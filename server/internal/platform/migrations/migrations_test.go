package migrations

import (
	"context"
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedMigrations_DiscoverAndParse(t *testing.T) {
	sqlFS, err := FS()
	require.NoError(t, err)

	// sql.Open with pgx is lazy (does not dial on Open), allowing goose.NewProvider
	// to parse and validate all embedded SQL migrations without a live DB connection.
	dummyDB, err := sql.Open("pgx", "postgres://127.0.0.1:1/unused?sslmode=disable")
	require.NoError(t, err)
	defer dummyDB.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, dummyDB, sqlFS, goose.WithAllowOutofOrder(false))
	require.NoError(t, err)

	sources := provider.ListSources()
	require.Len(t, sources, 3)
	assert.Equal(t, int64(1), sources[0].Version)
	assert.Equal(t, int64(2), sources[1].Version)
	assert.Equal(t, int64(3), sources[2].Version)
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

	// Roll back all 3 migrations, then re-apply.
	for range 3 {
		_, err = Down(ctx, db)
		require.NoError(t, err)
	}
	res, err = Up(ctx, db)
	require.NoError(t, err)
	assert.Len(t, res, 3)
}
