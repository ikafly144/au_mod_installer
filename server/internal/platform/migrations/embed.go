package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const defaultSessionUnlockTimeout = 5 * time.Second

type timeoutSessionLocker struct {
	lock.SessionLocker
	unlockTimeout time.Duration
}

func (l *timeoutSessionLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	unlockCtx, cancel := context.WithTimeout(ctx, l.unlockTimeout)
	defer cancel()
	return l.SessionLocker.SessionUnlock(unlockCtx, conn)
}

//go:embed sql/*.sql
var embeddedSQL embed.FS

// FS returns the embedded SQL migrations filesystem rooted at sql/.
func FS() (fs.FS, error) {
	return fs.Sub(embeddedSQL, "sql")
}

// NewProvider constructs a goose.Provider backed by the embedded SQL migrations
// and protected by a PostgreSQL session advisory lock.
func NewProvider(db *sql.DB) (*goose.Provider, error) {
	sqlFS, err := FS()
	if err != nil {
		return nil, fmt.Errorf("load embedded migrations fs: %w", err)
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, fmt.Errorf("initialize postgres session locker: %w", err)
	}
	boundedLocker := &timeoutSessionLocker{
		SessionLocker: locker,
		unlockTimeout: defaultSessionUnlockTimeout,
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, sqlFS, goose.WithSessionLocker(boundedLocker))
	if err != nil {
		return nil, fmt.Errorf("initialize goose provider: %w", err)
	}
	return provider, nil
}

// Up applies all pending SQL migrations.
func Up(ctx context.Context, db *sql.DB) ([]*goose.MigrationResult, error) {
	provider, err := NewProvider(db)
	if err != nil {
		return nil, err
	}
	return provider.Up(ctx)
}

// Down rolls back the most recent SQL migration.
func Down(ctx context.Context, db *sql.DB) (*goose.MigrationResult, error) {
	provider, err := NewProvider(db)
	if err != nil {
		return nil, err
	}
	return provider.Down(ctx)
}

// Status reports the applied/pending state of every embedded migration.
func Status(ctx context.Context, db *sql.DB) ([]*goose.MigrationStatus, error) {
	provider, err := NewProvider(db)
	if err != nil {
		return nil, err
	}
	return provider.Status(ctx)
}
