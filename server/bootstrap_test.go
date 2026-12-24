package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerateBootstrapPAT(t *testing.T) {
	plain, prefix, hash, err := generateBootstrapPAT()
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(plain, adminPATPrefix))
	assert.Len(t, prefix, 12)
	assert.True(t, strings.HasPrefix(plain, prefix))

	want := sha256.Sum256([]byte(plain))
	assert.Equal(t, want[:], hash)

	plain2, _, _, err := generateBootstrapPAT()
	require.NoError(t, err)
	assert.NotEqual(t, plain, plain2)
}

func TestGenerateBucketSeed(t *testing.T) {
	s1, err := generateBucketSeed()
	require.NoError(t, err)
	s2, err := generateBucketSeed()
	require.NoError(t, err)
	assert.Len(t, s1, 32)
	assert.NotEqual(t, s1, s2)
}

func TestValidateBootstrapOptions(t *testing.T) {
	assert.NoError(t, validateBootstrapOptions(BootstrapAdminOptions{}))
	assert.NoError(t, validateBootstrapOptions(BootstrapAdminOptions{Reissue: true}))
	assert.NoError(t, validateBootstrapOptions(BootstrapAdminOptions{Reissue: true, RevokeExisting: true, AccountID: "acc-1"}))
	assert.Error(t, validateBootstrapOptions(BootstrapAdminOptions{RevokeExisting: true}))
	assert.Error(t, validateBootstrapOptions(BootstrapAdminOptions{AccountID: "acc-1"}))
}

func TestWriteBootstrapFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "admin.txt")

	require.NoError(t, writeBootstrapFile(target, "secret-content\n"))
	info, err := os.Stat(target)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "secret-content\n", string(data))

	// Refuses overwriting existing regular file.
	assert.Error(t, writeBootstrapFile(target, "overwrite\n"))
	data, err = os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "secret-content\n", string(data))

	// Refuses dangling symlink target (O_CREAT|O_EXCL never follows symlinks).
	if runtime.GOOS != "windows" {
		dangling := filepath.Join(dir, "dangling-link")
		require.NoError(t, os.Symlink(filepath.Join(dir, "nonexistent"), dangling))
		assert.Error(t, writeBootstrapFile(dangling, "via-link\n"))
		_, statErr := os.Stat(filepath.Join(dir, "nonexistent"))
		assert.True(t, os.IsNotExist(statErr))
	}
}

// Lightweight stdlib database/sql/driver stub to verify transaction commit/rollback
// and SQL parameter binding for bootstrapAdmin without a live PostgreSQL server.
type stubExecCall struct {
	query string
	args  []driver.Value
}

type stubBootstrapDBState struct {
	existingAdmins int64
	adminIDs       []string
	revokedRows    int64
	commitErr      error
	commits        int
	rollbacks      int
	execs          []stubExecCall
}

type stubConnector struct {
	state *stubBootstrapDBState
}

func (c *stubConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubConn{state: c.state}, nil
}

func (c *stubConnector) Driver() driver.Driver { return stubDriver{} }

type stubDriver struct{}

func (stubDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unused")
}

type stubConn struct {
	state *stubBootstrapDBState
}

func (c *stubConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubConn) Close() error                        { return nil }
func (c *stubConn) Begin() (driver.Tx, error)           { return c, nil }
func (c *stubConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c, nil
}
func (c *stubConn) Commit() error {
	c.state.commits++
	return c.state.commitErr
}
func (c *stubConn) Rollback() error {
	c.state.rollbacks++
	return nil
}

func (c *stubConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	vals := make([]driver.Value, len(args))
	for i, a := range args {
		vals[i] = a.Value
	}
	c.state.execs = append(c.state.execs, stubExecCall{query: query, args: vals})
	if strings.Contains(query, "UPDATE api_keys SET revoked_at") {
		return driver.RowsAffected(c.state.revokedRows), nil
	}
	return driver.RowsAffected(1), nil
}

func (c *stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "SELECT COUNT(*) FROM accounts"):
		return &stubRows{cols: []string{"count"}, data: [][]driver.Value{{c.state.existingAdmins}}}, nil
	case strings.Contains(query, "SELECT id FROM accounts WHERE id ="):
		target := args[0].Value.(string)
		for _, id := range c.state.adminIDs {
			if id == target {
				return &stubRows{cols: []string{"id"}, data: [][]driver.Value{{id}}}, nil
			}
		}
		return &stubRows{cols: []string{"id"}}, nil
	case strings.Contains(query, "SELECT id FROM accounts"):
		rows := make([][]driver.Value, 0, len(c.state.adminIDs))
		for _, id := range c.state.adminIDs {
			rows = append(rows, []driver.Value{id})
		}
		return &stubRows{cols: []string{"id"}, data: rows}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

type stubRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func newStubSQLDB(state *stubBootstrapDBState) *sql.DB {
	return sql.OpenDB(&stubConnector{state: state})
}

func TestBootstrapAdmin_RollsBackOnBeforeCommitError(t *testing.T) {
	state := &stubBootstrapDBState{}
	db := newStubSQLDB(state)
	defer db.Close()

	_, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{KeyName: "init"}, func(*BootstrapAdminResult) error {
		return errors.New("disk full")
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rolled back")
	assert.Equal(t, 0, state.commits)
	assert.Equal(t, 1, state.rollbacks)
}

func TestBootstrapAdmin_CommitsAndUsesDistinctAuditParams(t *testing.T) {
	state := &stubBootstrapDBState{}
	db := newStubSQLDB(state)
	defer db.Close()

	var captured *BootstrapAdminResult
	res, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{KeyName: "init"}, func(r *BootstrapAdminResult) error {
		captured = r
		return nil
	})
	require.NoError(t, err)
	require.NotNil(t, captured)
	assert.Equal(t, res.PlainToken, captured.PlainToken)
	assert.False(t, res.Reissued)
	assert.Equal(t, 1, state.commits)
	assert.Equal(t, 0, state.rollbacks)

	var foundAudit bool
	for _, ex := range state.execs {
		if strings.Contains(ex.query, "INSERT INTO audit_logs") {
			foundAudit = true
			require.Len(t, ex.args, 6)
			assert.Equal(t, res.AccountID, ex.args[1])
			assert.Equal(t, "admin.bootstrap", ex.args[2])
			assert.Equal(t, res.AccountID, ex.args[3])
		}
	}
	assert.True(t, foundAudit)
}

func TestBootstrapAdmin_ReissueRevokeAndRollback(t *testing.T) {
	t.Run("commits with revocation and audit", func(t *testing.T) {
		state := &stubBootstrapDBState{
			adminIDs:    []string{"admin-uuid-1"},
			revokedRows: 2,
		}
		db := newStubSQLDB(state)
		defer db.Close()

		res, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{
			KeyName:        "recovered",
			Reissue:        true,
			RevokeExisting: true,
		}, func(r *BootstrapAdminResult) error {
			assert.True(t, r.Reissued)
			assert.Equal(t, int64(2), r.RevokedCount)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, "admin-uuid-1", res.AccountID)
		assert.Equal(t, int64(2), res.RevokedCount)
		assert.Equal(t, 1, state.commits)
		assert.Equal(t, 0, state.rollbacks)

		var sawRevoke, sawAudit bool
		for _, ex := range state.execs {
			if strings.Contains(ex.query, "UPDATE api_keys SET revoked_at") {
				sawRevoke = true
			}
			if strings.Contains(ex.query, "INSERT INTO audit_logs") {
				sawAudit = true
				assert.Equal(t, "admin.key_reissue", ex.args[2])
				assert.Contains(t, string(ex.args[4].([]byte)), `"revoked_count":2`)
			}
		}
		assert.True(t, sawRevoke)
		assert.True(t, sawAudit)
	})

	t.Run("rolls back on output error", func(t *testing.T) {
		state := &stubBootstrapDBState{
			adminIDs:    []string{"admin-uuid-1"},
			revokedRows: 1,
		}
		db := newStubSQLDB(state)
		defer db.Close()

		_, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{
			Reissue:        true,
			RevokeExisting: true,
		}, func(*BootstrapAdminResult) error {
			return errors.New("write failed")
		})
		require.Error(t, err)
		assert.Equal(t, 0, state.commits)
		assert.Equal(t, 1, state.rollbacks)
	})

	t.Run("requires account-id when multiple admins exist", func(t *testing.T) {
		state := &stubBootstrapDBState{
			adminIDs: []string{"admin-1", "admin-2"},
		}
		db := newStubSQLDB(state)
		defer db.Close()

		_, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{Reissue: true}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--account-id")
		assert.Equal(t, 0, state.commits)
	})
}

func TestBootstrapAdmin_CommitErrorIsUncertain(t *testing.T) {
	state := &stubBootstrapDBState{
		commitErr: errors.New("connection reset after commit"),
	}
	db := newStubSQLDB(state)
	defer db.Close()

	_, err := bootstrapAdmin(context.Background(), db, BootstrapAdminOptions{KeyName: "init"}, func(*BootstrapAdminResult) error {
		return nil
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, errBootstrapCommitUncertain)
	assert.Equal(t, 1, state.commits)
}
