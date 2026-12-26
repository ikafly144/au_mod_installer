package auth

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
)

// Store persists accounts, rotating refresh token sessions, and API keys.
type Store interface {
	CreateAnonymousAccount(ctx context.Context, acc Account, sess Session) error
	GetAccountByID(ctx context.Context, accountID string) (*Account, error)
	GetAccountProviders(ctx context.Context, accountID string) ([]string, error)
	GetCredentialSubject(ctx context.Context, accountID, provider string) (string, bool, error)
	UpsertAccountCredential(ctx context.Context, accountID, provider, subject string, now time.Time) error
	RotateSession(ctx context.Context, oldTokenHash, rotationIDHash []byte, newSess Session, now time.Time) (*Account, error)
	LookupAPIKeyByHash(ctx context.Context, keyHash []byte, now time.Time) (*APIKey, *Account, error)
	TouchAPIKeyLastUsed(ctx context.Context, keyID string, now time.Time) error
	ListAPIKeys(ctx context.Context) ([]APIKey, error)
	GetAPIKeyByID(ctx context.Context, keyID string) (*APIKey, error)
	CreateAPIKey(ctx context.Context, key APIKey) error
	CreateAPIKeyWithAudit(ctx context.Context, key APIKey, auditEntry *audit.Entry) error
	RevokeAPIKey(ctx context.Context, keyID string, now time.Time) error
	RevokeAPIKeyWithAudit(ctx context.Context, keyID string, now time.Time, auditEntry *audit.Entry) error
}

// SQLStore is a PostgreSQL-backed auth Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore constructs a SQL-backed auth Store.
func NewSQLStore(db *sql.DB) *SQLStore {
	return &SQLStore{db: db}
}

func (s *SQLStore) CreateAnonymousAccount(ctx context.Context, acc Account, sess Session) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("auth store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create anonymous tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if acc.TokenVersion <= 0 {
		acc.TokenVersion = 1
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO accounts (id, role, status, bucket_seed, token_version, created_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, acc.ID, acc.Role, acc.Status, acc.BucketSeed, acc.TokenVersion, acc.CreatedAt, acc.LastSeenAt); err != nil {
		return fmt.Errorf("insert anonymous account: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO account_sessions (id, account_id, refresh_token_hash, client_version, ip_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, sess.ID, sess.AccountID, sess.RefreshTokenHash, sess.ClientVersion, sess.IPHash, sess.ExpiresAt, sess.CreatedAt); err != nil {
		return fmt.Errorf("insert anonymous session: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create anonymous tx: %w", err)
	}
	return nil
}

func (s *SQLStore) GetAccountByID(ctx context.Context, accountID string) (*Account, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("auth store database not initialized")
	}
	var (
		acc        Account
		mergedInto sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, role, status, merged_into_id, bucket_seed, token_version, created_at, last_seen_at
		FROM accounts
		WHERE id = $1
	`, accountID).Scan(&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.TokenVersion, &acc.CreatedAt, &acc.LastSeenAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	if mergedInto.Valid {
		v := mergedInto.String
		acc.MergedIntoID = &v
	}
	return &acc, nil
}

func (s *SQLStore) GetAccountProviders(ctx context.Context, accountID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("auth store database not initialized")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT provider
		FROM account_credentials
		WHERE account_id = $1 AND revoked_at IS NULL
		ORDER BY provider ASC
	`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	providers := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		providers = append(providers, p)
	}
	return providers, rows.Err()
}

func (s *SQLStore) GetCredentialSubject(ctx context.Context, accountID, provider string) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, fmt.Errorf("auth store database not initialized")
	}
	var subject string
	err := s.db.QueryRowContext(ctx, `
		SELECT provider_subject
		FROM account_credentials
		WHERE account_id = $1 AND provider = $2 AND revoked_at IS NULL
		ORDER BY created_at DESC, id DESC
		LIMIT 1
	`, accountID, provider).Scan(&subject)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return subject, true, nil
}

func (s *SQLStore) UpsertAccountCredential(ctx context.Context, accountID, provider, subject string, now time.Time) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("auth store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert credential tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var lockedID string
	if err := tx.QueryRowContext(ctx, `
		SELECT id
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	`, accountID).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAccountNotFound
		}
		return fmt.Errorf("lock account for credential upsert: %w", err)
	}

	var existingForAccount string
	err = tx.QueryRowContext(ctx, `
		SELECT provider_subject
		FROM account_credentials
		WHERE account_id = $1 AND provider = $2 AND revoked_at IS NULL
		LIMIT 1
		FOR UPDATE
	`, accountID, provider).Scan(&existingForAccount)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check existing account credential: %w", err)
	}
	if err == nil && existingForAccount != subject {
		return ErrCredentialConflict
	}

	var (
		credID            string
		existingAccountID string
		revokedAt         sql.NullTime
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, account_id, revoked_at
		FROM account_credentials
		WHERE provider = $1 AND provider_subject = $2
		FOR UPDATE
	`, provider, subject).Scan(&credID, &existingAccountID, &revokedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO account_credentials (id, account_id, provider, provider_subject, created_at)
			VALUES ($1, $2, $3, $4, $5)
		`, uuid.NewV7().String(), accountID, provider, subject, now); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrCredentialConflict
			}
			return fmt.Errorf("insert account credential: %w", err)
		}
	case err != nil:
		return fmt.Errorf("lookup credential by subject: %w", err)
	case !revokedAt.Valid:
		if existingAccountID != accountID {
			return ErrCredentialConflict
		}
	case existingAccountID == accountID:
		if _, err := tx.ExecContext(ctx, `
			UPDATE account_credentials SET revoked_at = NULL WHERE id = $1
		`, credID); err != nil {
			return fmt.Errorf("restore account credential: %w", err)
		}
	default:
		if _, err := tx.ExecContext(ctx, `
			UPDATE account_credentials SET account_id = $1, revoked_at = NULL, created_at = $2 WHERE id = $3
		`, accountID, now, credID); err != nil {
			return fmt.Errorf("reassign revoked account credential: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit upsert credential tx: %w", err)
	}
	return nil
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func (s *SQLStore) RotateSession(ctx context.Context, oldTokenHash, rotationIDHash []byte, newSess Session, now time.Time) (*Account, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("auth store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin rotate session tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var accountID string
	err = tx.QueryRowContext(ctx, `
		SELECT account_id
		FROM account_sessions
		WHERE refresh_token_hash = $1
	`, oldTokenHash).Scan(&accountID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}

	// Lock the account row first so concurrent rotations across sibling sessions serialize.
	var (
		acc        Account
		mergedInto sql.NullString
	)
	if err := tx.QueryRowContext(ctx, `
		SELECT id, role, status, merged_into_id, bucket_seed, token_version, created_at, last_seen_at
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	`, accountID).Scan(&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.TokenVersion, &acc.CreatedAt, &acc.LastSeenAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	if mergedInto.Valid {
		v := mergedInto.String
		acc.MergedIntoID = &v
	}

	// Re-read the target session under the account lock before checking revocation or rotating.
	var (
		oldID             string
		expiresAt         time.Time
		revokedAt         sql.NullTime
		replacedBy        sql.NullString
		oldRotationIDHash []byte
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, account_id, expires_at, revoked_at, replaced_by_session_id, rotation_id_hash
		FROM account_sessions
		WHERE refresh_token_hash = $1
		FOR UPDATE
	`, oldTokenHash).Scan(&oldID, &accountID, &expiresAt, &revokedAt, &replacedBy, &oldRotationIDHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}

	if revokedAt.Valid {
		// Allow idempotent recovery when the client retries the exact rotation whose response was lost
		// and the successor session has never been used or replaced.
		if len(rotationIDHash) > 0 && len(oldRotationIDHash) > 0 &&
			subtle.ConstantTimeCompare(oldRotationIDHash, rotationIDHash) == 1 &&
			replacedBy.Valid {
			var (
				succID         string
				succExpiresAt  time.Time
				succRevokedAt  sql.NullTime
				succReplacedBy sql.NullString
			)
			succErr := tx.QueryRowContext(ctx, `
				SELECT id, expires_at, revoked_at, replaced_by_session_id
				FROM account_sessions
				WHERE id = $1
				FOR UPDATE
			`, replacedBy.String).Scan(&succID, &succExpiresAt, &succRevokedAt, &succReplacedBy)
			if succErr != nil && !errors.Is(succErr, sql.ErrNoRows) {
				return nil, fmt.Errorf("load successor session: %w", succErr)
			}
			if succErr == nil && !succRevokedAt.Valid && !succReplacedBy.Valid {
				if !expiresAt.After(now) || !succExpiresAt.After(now) {
					return nil, ErrTokenExpired
				}
				if acc.Status != StatusActive {
					return nil, ErrAccountSuspended
				}
				newSess.AccountID = accountID
				// Insert the new session before updating replaced_by_session_id to satisfy the FK constraint.
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO account_sessions (id, account_id, refresh_token_hash, client_version, ip_hash, expires_at, created_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7)
				`, newSess.ID, newSess.AccountID, newSess.RefreshTokenHash, newSess.ClientVersion, newSess.IPHash, newSess.ExpiresAt, newSess.CreatedAt); err != nil {
					return nil, fmt.Errorf("insert recovered session: %w", err)
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE account_sessions SET revoked_at = $1 WHERE id = $2
				`, now, succID); err != nil {
					return nil, fmt.Errorf("revoke unacknowledged successor session: %w", err)
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE account_sessions SET replaced_by_session_id = $1 WHERE id = $2
				`, newSess.ID, oldID); err != nil {
					return nil, fmt.Errorf("update replaced_by_session_id on recovery: %w", err)
				}
				acc.TokenVersion++
				acc.LastSeenAt = now
				if _, err := tx.ExecContext(ctx, `
					UPDATE accounts SET token_version = $1, last_seen_at = $2 WHERE id = $3
				`, acc.TokenVersion, now, accountID); err != nil {
					return nil, fmt.Errorf("bump token_version on recovery: %w", err)
				}
				if err := tx.Commit(); err != nil {
					return nil, fmt.Errorf("commit idempotent session recovery: %w", err)
				}
				return &acc, nil
			}
		}

		// Refresh token reuse detected: revoke every active session, bump token_version to invalidate
		// outstanding JWTs immediately, and record the audit log atomically.
		if _, err := tx.ExecContext(ctx, `
			UPDATE account_sessions
			SET revoked_at = $1
			WHERE account_id = $2 AND revoked_at IS NULL
		`, now, accountID); err != nil {
			return nil, fmt.Errorf("revoke sessions after token reuse: %w", err)
		}
		acc.TokenVersion++
		if _, err := tx.ExecContext(ctx, `
			UPDATE accounts SET token_version = $1 WHERE id = $2
		`, acc.TokenVersion, accountID); err != nil {
			return nil, fmt.Errorf("bump token_version after token reuse: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		`, uuid.NewV7().String(), acc.ID, "system", "auth.token_reuse_detected", "account", acc.ID, []byte("{}"), newSess.IPHash, now); err != nil {
			return nil, fmt.Errorf("insert token reuse audit log: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit token reuse revocation: %w", err)
		}
		return &acc, ErrTokenReuseDetected
	}

	if !expiresAt.After(now) {
		return nil, ErrTokenExpired
	}

	if acc.Status != StatusActive {
		return nil, ErrAccountSuspended
	}

	newSess.AccountID = accountID
	// Insert the new session before linking old.replaced_by_session_id to satisfy the FK constraint.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO account_sessions (id, account_id, refresh_token_hash, client_version, ip_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, newSess.ID, newSess.AccountID, newSess.RefreshTokenHash, newSess.ClientVersion, newSess.IPHash, newSess.ExpiresAt, newSess.CreatedAt); err != nil {
		return nil, fmt.Errorf("insert rotated session: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE account_sessions
		SET revoked_at = $1, replaced_by_session_id = $2, rotation_id_hash = $3
		WHERE id = $4
	`, now, newSess.ID, nullableBytes(rotationIDHash), oldID); err != nil {
		return nil, fmt.Errorf("revoke rotated session: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE accounts SET last_seen_at = $1 WHERE id = $2
	`, now, accountID); err != nil {
		return nil, fmt.Errorf("update account last_seen_at: %w", err)
	}
	acc.LastSeenAt = now

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit rotate session tx: %w", err)
	}
	return &acc, nil
}

func (s *SQLStore) LookupAPIKeyByHash(ctx context.Context, keyHash []byte, now time.Time) (*APIKey, *Account, error) {
	if s == nil || s.db == nil {
		return nil, nil, fmt.Errorf("auth store database not initialized")
	}
	var (
		k          APIKey
		acc        Account
		scopesRaw  []byte
		modIDScope sql.NullString
		expiresAt  sql.NullTime
		lastUsedAt sql.NullTime
		revokedAt  sql.NullTime
		mergedInto sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT
			k.id, k.account_id, k.name, k.key_prefix, k.key_hash, k.scopes,
			k.mod_id_scope, k.expires_at, k.last_used_at, k.created_at, k.revoked_at,
			a.id, a.role, a.status, a.merged_into_id, a.bucket_seed, a.token_version, a.created_at, a.last_seen_at
		FROM api_keys k
		JOIN accounts a ON a.id = k.account_id
		WHERE k.key_hash = $1
	`, keyHash).Scan(
		&k.ID, &k.AccountID, &k.Name, &k.KeyPrefix, &k.KeyHash, &scopesRaw,
		&modIDScope, &expiresAt, &lastUsedAt, &k.CreatedAt, &revokedAt,
		&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.TokenVersion, &acc.CreatedAt, &acc.LastSeenAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrInvalidToken
		}
		return nil, nil, err
	}

	if revokedAt.Valid {
		return nil, nil, ErrInvalidToken
	}
	if expiresAt.Valid && !expiresAt.Time.After(now) {
		return nil, nil, ErrTokenExpired
	}
	if acc.Status != StatusActive {
		return nil, nil, ErrAccountSuspended
	}

	if modIDScope.Valid {
		v := modIDScope.String
		k.ModIDScope = &v
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		k.ExpiresAt = &t
	}
	if lastUsedAt.Valid {
		t := lastUsedAt.Time
		k.LastUsedAt = &t
	}
	if len(scopesRaw) > 0 {
		if err := json.Unmarshal(scopesRaw, &k.Scopes); err != nil {
			return nil, nil, fmt.Errorf("unmarshal api key scopes: %w", err)
		}
	}
	if mergedInto.Valid {
		v := mergedInto.String
		acc.MergedIntoID = &v
	}
	return &k, &acc, nil
}

func (s *SQLStore) TouchAPIKeyLastUsed(ctx context.Context, keyID string, now time.Time) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("auth store database not initialized")
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE api_keys SET last_used_at = $1 WHERE id = $2
	`, now, keyID)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAPIKeyMetadata(scanner rowScanner) (APIKey, error) {
	var (
		k          APIKey
		scopesRaw  []byte
		modIDScope sql.NullString
		expiresAt  sql.NullTime
		lastUsedAt sql.NullTime
		revokedAt  sql.NullTime
	)
	if err := scanner.Scan(&k.ID, &k.AccountID, &k.Name, &k.KeyPrefix, &scopesRaw, &modIDScope, &expiresAt, &lastUsedAt, &k.CreatedAt, &revokedAt); err != nil {
		return APIKey{}, err
	}
	if modIDScope.Valid {
		v := modIDScope.String
		k.ModIDScope = &v
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		k.ExpiresAt = &t
	}
	if lastUsedAt.Valid {
		t := lastUsedAt.Time
		k.LastUsedAt = &t
	}
	if revokedAt.Valid {
		t := revokedAt.Time
		k.RevokedAt = &t
	}
	if len(scopesRaw) > 0 {
		if err := json.Unmarshal(scopesRaw, &k.Scopes); err != nil {
			return APIKey{}, fmt.Errorf("unmarshal api key scopes: %w", err)
		}
	}
	return k, nil
}

func (s *SQLStore) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("auth store database not initialized")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, account_id, name, key_prefix, scopes, mod_id_scope, expires_at, last_used_at, created_at, revoked_at
		FROM api_keys
		ORDER BY created_at DESC, id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	keys := make([]APIKey, 0)
	for rows.Next() {
		k, err := scanAPIKeyMetadata(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (s *SQLStore) GetAPIKeyByID(ctx context.Context, keyID string) (*APIKey, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("auth store database not initialized")
	}
	k, err := scanAPIKeyMetadata(s.db.QueryRowContext(ctx, `
		SELECT id, account_id, name, key_prefix, scopes, mod_id_scope, expires_at, last_used_at, created_at, revoked_at
		FROM api_keys
		WHERE id = $1
	`, keyID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAPIKeyNotFound
		}
		return nil, err
	}
	return &k, nil
}

func (s *SQLStore) CreateAPIKey(ctx context.Context, key APIKey) error {
	return s.CreateAPIKeyWithAudit(ctx, key, nil)
}

func (s *SQLStore) CreateAPIKeyWithAudit(ctx context.Context, key APIKey, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("auth store database not initialized")
	}
	scopesRaw, err := json.Marshal(key.Scopes)
	if err != nil {
		return fmt.Errorf("marshal api key scopes: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO api_keys (id, account_id, name, key_prefix, key_hash, scopes, mod_id_scope, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, key.ID, key.AccountID, key.Name, key.KeyPrefix, key.KeyHash, scopesRaw, key.ModIDScope, key.ExpiresAt, key.CreatedAt); err != nil {
		return err
	}
	if auditEntry != nil {
		if err := audit.RecordExec(ctx, tx, *auditEntry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLStore) RevokeAPIKey(ctx context.Context, keyID string, now time.Time) error {
	return s.RevokeAPIKeyWithAudit(ctx, keyID, now, nil)
}

func (s *SQLStore) RevokeAPIKeyWithAudit(ctx context.Context, keyID string, now time.Time, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("auth store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE api_keys SET revoked_at = $1 WHERE id = $2 AND revoked_at IS NULL
	`, now, keyID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_keys WHERE id = $1)`, keyID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrAPIKeyNotFound
		}
	}
	if auditEntry != nil {
		if err := audit.RecordExec(ctx, tx, *auditEntry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type memoryCredential struct {
	accountID string
	provider  string
	subject   string
	createdAt time.Time
	revokedAt *time.Time
}

// MemoryStore is a thread-safe in-memory auth Store matching SQLStore semantics.
type MemoryStore struct {
	mu          sync.Mutex
	accounts    map[string]Account
	providers   map[string][]string
	credentials map[string]memoryCredential
	sessions    map[string]Session
	apiKeys     map[string]APIKey
	auditStore  audit.Store
}

// NewMemoryStore creates an in-memory auth Store for unit tests.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithAudit(nil)
}

// NewMemoryStoreWithAudit creates an in-memory auth Store that records reuse audit entries atomically.
func NewMemoryStoreWithAudit(auditStore audit.Store) *MemoryStore {
	return &MemoryStore{
		accounts:    make(map[string]Account),
		providers:   make(map[string][]string),
		credentials: make(map[string]memoryCredential),
		sessions:    make(map[string]Session),
		apiKeys:     make(map[string]APIKey),
		auditStore:  auditStore,
	}
}

func cloneAccount(a Account) Account {
	if a.MergedIntoID != nil {
		v := *a.MergedIntoID
		a.MergedIntoID = &v
	}
	return a
}

func cloneAPIKey(k APIKey) APIKey {
	k.KeyHash = append([]byte(nil), k.KeyHash...)
	k.Scopes = append([]string(nil), k.Scopes...)
	if k.ModIDScope != nil {
		v := *k.ModIDScope
		k.ModIDScope = &v
	}
	if k.ExpiresAt != nil {
		t := *k.ExpiresAt
		k.ExpiresAt = &t
	}
	if k.LastUsedAt != nil {
		t := *k.LastUsedAt
		k.LastUsedAt = &t
	}
	if k.RevokedAt != nil {
		t := *k.RevokedAt
		k.RevokedAt = &t
	}
	return k
}

// AddAPIKey seeds an API key record in MemoryStore (test helper).
func (m *MemoryStore) AddAPIKey(k APIKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apiKeys[k.ID] = cloneAPIKey(k)
}

// AddAccount seeds an account record in MemoryStore (test helper).
func (m *MemoryStore) AddAccount(a Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.TokenVersion <= 0 {
		a.TokenVersion = 1
	}
	m.accounts[a.ID] = cloneAccount(a)
}

// SetAccountStatus updates an account's status in MemoryStore (test helper).
func (m *MemoryStore) SetAccountStatus(accountID, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if acc, ok := m.accounts[accountID]; ok {
		acc.Status = status
		m.accounts[accountID] = acc
	}
}

// ActiveSessionCount returns the number of non-revoked sessions for accountID (test helper).
func (m *MemoryStore) ActiveSessionCount(accountID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, s := range m.sessions {
		if s.AccountID == accountID && s.RevokedAt == nil {
			count++
		}
	}
	return count
}

func (m *MemoryStore) CreateAnonymousAccount(_ context.Context, acc Account, sess Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if acc.TokenVersion <= 0 {
		acc.TokenVersion = 1
	}
	m.accounts[acc.ID] = cloneAccount(acc)
	sess.RefreshTokenHash = append([]byte(nil), sess.RefreshTokenHash...)
	sess.RotationIDHash = append([]byte(nil), sess.RotationIDHash...)
	m.sessions[sess.ID] = sess
	return nil
}

func (m *MemoryStore) GetAccountByID(_ context.Context, accountID string) (*Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.accounts[accountID]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := cloneAccount(acc)
	return &cp, nil
}

func (m *MemoryStore) GetAccountProviders(_ context.Context, accountID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]struct{})
	list := make([]string, 0)
	for _, p := range m.providers[accountID] {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			list = append(list, p)
		}
	}
	for _, c := range m.credentials {
		if c.accountID == accountID && c.revokedAt == nil {
			if _, ok := seen[c.provider]; !ok {
				seen[c.provider] = struct{}{}
				list = append(list, c.provider)
			}
		}
	}
	slices.Sort(list)
	return list, nil
}

func (m *MemoryStore) GetCredentialSubject(_ context.Context, accountID, provider string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var (
		best   memoryCredential
		exists bool
	)
	for _, c := range m.credentials {
		if c.accountID != accountID || c.provider != provider || c.revokedAt != nil {
			continue
		}
		if !exists || c.createdAt.After(best.createdAt) {
			best = c
			exists = true
		}
	}
	if !exists {
		return "", false, nil
	}
	return best.subject, true, nil
}

func (m *MemoryStore) UpsertAccountCredential(_ context.Context, accountID, provider, subject string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[accountID]; !ok {
		return ErrAccountNotFound
	}
	for _, c := range m.credentials {
		if c.accountID == accountID && c.provider == provider && c.revokedAt == nil && c.subject != subject {
			return ErrCredentialConflict
		}
	}
	key := provider + "\x00" + subject
	if existing, ok := m.credentials[key]; ok {
		if existing.revokedAt == nil {
			if existing.accountID != accountID {
				return ErrCredentialConflict
			}
			return nil
		}
		if existing.accountID == accountID {
			existing.revokedAt = nil
			m.credentials[key] = existing
			return nil
		}
		existing.accountID = accountID
		existing.revokedAt = nil
		existing.createdAt = now
		m.credentials[key] = existing
		return nil
	}
	m.credentials[key] = memoryCredential{
		accountID: accountID,
		provider:  provider,
		subject:   subject,
		createdAt: now,
	}
	return nil
}

func (m *MemoryStore) RotateSession(ctx context.Context, oldTokenHash, rotationIDHash []byte, newSess Session, now time.Time) (*Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var (
		oldID string
		old   Session
		found bool
	)
	for id, s := range m.sessions {
		if bytes.Equal(s.RefreshTokenHash, oldTokenHash) {
			oldID = id
			old = s
			found = true
			break
		}
	}
	if !found {
		return nil, ErrInvalidToken
	}
	if old.RevokedAt != nil {
		acc, ok := m.accounts[old.AccountID]
		if !ok {
			return nil, ErrAccountNotFound
		}
		if len(rotationIDHash) > 0 && len(old.RotationIDHash) > 0 &&
			subtle.ConstantTimeCompare(old.RotationIDHash, rotationIDHash) == 1 &&
			old.ReplacedBySessionID != nil {
			succID := *old.ReplacedBySessionID
			if succ, succOK := m.sessions[succID]; succOK && succ.RevokedAt == nil && succ.ReplacedBySessionID == nil {
				if !old.ExpiresAt.After(now) || !succ.ExpiresAt.After(now) {
					return nil, ErrTokenExpired
				}
				if acc.Status != StatusActive {
					return nil, ErrAccountSuspended
				}
				revoked := now
				succ.RevokedAt = &revoked
				m.sessions[succID] = succ

				newSess.AccountID = acc.ID
				newSess.RefreshTokenHash = append([]byte(nil), newSess.RefreshTokenHash...)
				newSess.RotationIDHash = nil
				newSess.ReplacedBySessionID = nil
				m.sessions[newSess.ID] = newSess

				newID := newSess.ID
				old.ReplacedBySessionID = &newID
				m.sessions[oldID] = old

				acc.TokenVersion++
				acc.LastSeenAt = now
				m.accounts[acc.ID] = acc
				cp := cloneAccount(acc)
				return &cp, nil
			}
		}
		if m.auditStore != nil {
			actorID := acc.ID
			if err := m.auditStore.Record(ctx, audit.Entry{
				ActorAccountID: &actorID,
				ActorType:      "system",
				Action:         "auth.token_reuse_detected",
				TargetType:     "account",
				TargetID:       acc.ID,
				IPHash:         newSess.IPHash,
				CreatedAt:      now,
			}); err != nil {
				return nil, fmt.Errorf("insert token reuse audit log: %w", err)
			}
		}
		for id, s := range m.sessions {
			if s.AccountID == old.AccountID && s.RevokedAt == nil {
				revoked := now
				s.RevokedAt = &revoked
				m.sessions[id] = s
			}
		}
		acc.TokenVersion++
		m.accounts[acc.ID] = acc
		cp := cloneAccount(acc)
		return &cp, ErrTokenReuseDetected
	}
	if !old.ExpiresAt.After(now) {
		return nil, ErrTokenExpired
	}
	acc, ok := m.accounts[old.AccountID]
	if !ok {
		return nil, ErrAccountNotFound
	}
	if acc.Status != StatusActive {
		return nil, ErrAccountSuspended
	}
	revoked := now
	newID := newSess.ID
	old.RevokedAt = &revoked
	old.ReplacedBySessionID = &newID
	if len(rotationIDHash) > 0 {
		old.RotationIDHash = append([]byte(nil), rotationIDHash...)
	} else {
		old.RotationIDHash = nil
	}
	m.sessions[oldID] = old

	newSess.AccountID = acc.ID
	newSess.RefreshTokenHash = append([]byte(nil), newSess.RefreshTokenHash...)
	newSess.RotationIDHash = nil
	newSess.ReplacedBySessionID = nil
	m.sessions[newSess.ID] = newSess

	acc.LastSeenAt = now
	m.accounts[acc.ID] = acc
	cp := cloneAccount(acc)
	return &cp, nil
}

func (m *MemoryStore) LookupAPIKeyByHash(_ context.Context, keyHash []byte, now time.Time) (*APIKey, *Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.apiKeys {
		if !bytes.Equal(k.KeyHash, keyHash) {
			continue
		}
		if k.RevokedAt != nil {
			return nil, nil, ErrInvalidToken
		}
		if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
			return nil, nil, ErrTokenExpired
		}
		acc, ok := m.accounts[k.AccountID]
		if !ok {
			return nil, nil, ErrInvalidToken
		}
		if acc.Status != StatusActive {
			return nil, nil, ErrAccountSuspended
		}
		kc := cloneAPIKey(k)
		ac := cloneAccount(acc)
		return &kc, &ac, nil
	}
	return nil, nil, ErrInvalidToken
}

func (m *MemoryStore) TouchAPIKeyLastUsed(_ context.Context, keyID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.apiKeys[keyID]; ok {
		t := now
		k.LastUsedAt = &t
		m.apiKeys[keyID] = k
	}
	return nil
}

func (m *MemoryStore) GetAPIKeyByID(_ context.Context, keyID string) (*APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.apiKeys[keyID]
	if !ok {
		return nil, ErrAPIKeyNotFound
	}
	cp := cloneAPIKey(k)
	return &cp, nil
}

func (m *MemoryStore) ListAPIKeys(_ context.Context) ([]APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]APIKey, 0, len(m.apiKeys))
	for _, k := range m.apiKeys {
		out = append(out, cloneAPIKey(k))
	}
	slices.SortFunc(out, func(a, b APIKey) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		if a.ID > b.ID {
			return -1
		}
		if a.ID < b.ID {
			return 1
		}
		return 0
	})
	return out, nil
}

func (m *MemoryStore) CreateAPIKey(_ context.Context, key APIKey) error {
	return m.CreateAPIKeyWithAudit(context.Background(), key, nil)
}

func (m *MemoryStore) CreateAPIKeyWithAudit(ctx context.Context, key APIKey, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.auditStore != nil && auditEntry != nil {
		if err := m.auditStore.Record(ctx, *auditEntry); err != nil {
			return err
		}
	}
	m.apiKeys[key.ID] = cloneAPIKey(key)
	return nil
}

func (m *MemoryStore) RevokeAPIKey(_ context.Context, keyID string, now time.Time) error {
	return m.RevokeAPIKeyWithAudit(context.Background(), keyID, now, nil)
}

func (m *MemoryStore) RevokeAPIKeyWithAudit(ctx context.Context, keyID string, now time.Time, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.apiKeys[keyID]
	if !ok {
		return ErrAPIKeyNotFound
	}
	if m.auditStore != nil && auditEntry != nil {
		if err := m.auditStore.Record(ctx, *auditEntry); err != nil {
			return err
		}
	}
	if k.RevokedAt == nil {
		t := now
		k.RevokedAt = &t
		m.apiKeys[keyID] = k
	}
	return nil
}
