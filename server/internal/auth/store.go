package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
)

// Store persists accounts, rotating refresh token sessions, and API keys.
type Store interface {
	CreateAnonymousAccount(ctx context.Context, acc Account, sess Session) error
	GetAccountByID(ctx context.Context, accountID string) (*Account, error)
	GetAccountProviders(ctx context.Context, accountID string) ([]string, error)
	RotateSession(ctx context.Context, oldTokenHash []byte, newSess Session, now time.Time) (*Account, error)
	LookupAPIKeyByHash(ctx context.Context, keyHash []byte, now time.Time) (*APIKey, *Account, error)
	TouchAPIKeyLastUsed(ctx context.Context, keyID string, now time.Time) error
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

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO accounts (id, role, status, bucket_seed, created_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, acc.ID, acc.Role, acc.Status, acc.BucketSeed, acc.CreatedAt, acc.LastSeenAt); err != nil {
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
		SELECT id, role, status, merged_into_id, bucket_seed, created_at, last_seen_at
		FROM accounts
		WHERE id = $1
	`, accountID).Scan(&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.CreatedAt, &acc.LastSeenAt)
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

func (s *SQLStore) RotateSession(ctx context.Context, oldTokenHash []byte, newSess Session, now time.Time) (*Account, error) {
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
		SELECT id, role, status, merged_into_id, bucket_seed, created_at, last_seen_at
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	`, accountID).Scan(&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.CreatedAt, &acc.LastSeenAt); err != nil {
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
		oldID     string
		expiresAt time.Time
		revokedAt sql.NullTime
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, account_id, expires_at, revoked_at
		FROM account_sessions
		WHERE refresh_token_hash = $1
		FOR UPDATE
	`, oldTokenHash).Scan(&oldID, &accountID, &expiresAt, &revokedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}

	if revokedAt.Valid {
		// Refresh token reuse detected: revoke every active session and record the audit log atomically.
		if _, err := tx.ExecContext(ctx, `
			UPDATE account_sessions
			SET revoked_at = $1
			WHERE account_id = $2 AND revoked_at IS NULL
		`, now, accountID); err != nil {
			return nil, fmt.Errorf("revoke sessions after token reuse: %w", err)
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

	if _, err := tx.ExecContext(ctx, `
		UPDATE account_sessions SET revoked_at = $1 WHERE id = $2
	`, now, oldID); err != nil {
		return nil, fmt.Errorf("revoke rotated session: %w", err)
	}

	newSess.AccountID = accountID
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO account_sessions (id, account_id, refresh_token_hash, client_version, ip_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, newSess.ID, newSess.AccountID, newSess.RefreshTokenHash, newSess.ClientVersion, newSess.IPHash, newSess.ExpiresAt, newSess.CreatedAt); err != nil {
		return nil, fmt.Errorf("insert rotated session: %w", err)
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
			a.id, a.role, a.status, a.merged_into_id, a.bucket_seed, a.created_at, a.last_seen_at
		FROM api_keys k
		JOIN accounts a ON a.id = k.account_id
		WHERE k.key_hash = $1
	`, keyHash).Scan(
		&k.ID, &k.AccountID, &k.Name, &k.KeyPrefix, &k.KeyHash, &scopesRaw,
		&modIDScope, &expiresAt, &lastUsedAt, &k.CreatedAt, &revokedAt,
		&acc.ID, &acc.Role, &acc.Status, &mergedInto, &acc.BucketSeed, &acc.CreatedAt, &acc.LastSeenAt,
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

// MemoryStore is a thread-safe in-memory auth Store matching SQLStore semantics.
type MemoryStore struct {
	mu         sync.Mutex
	accounts   map[string]Account
	providers  map[string][]string
	sessions   map[string]Session
	apiKeys    map[string]APIKey
	auditStore audit.Store
}

// NewMemoryStore creates an in-memory auth Store for unit tests.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithAudit(nil)
}

// NewMemoryStoreWithAudit creates an in-memory auth Store that records reuse audit entries atomically.
func NewMemoryStoreWithAudit(auditStore audit.Store) *MemoryStore {
	return &MemoryStore{
		accounts:   make(map[string]Account),
		providers:  make(map[string][]string),
		sessions:   make(map[string]Session),
		apiKeys:    make(map[string]APIKey),
		auditStore: auditStore,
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
	m.accounts[acc.ID] = cloneAccount(acc)
	sess.RefreshTokenHash = append([]byte(nil), sess.RefreshTokenHash...)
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
	list := append([]string(nil), m.providers[accountID]...)
	slices.Sort(list)
	if list == nil {
		return []string{}, nil
	}
	return list, nil
}

func (m *MemoryStore) RotateSession(ctx context.Context, oldTokenHash []byte, newSess Session, now time.Time) (*Account, error) {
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
	old.RevokedAt = &revoked
	m.sessions[oldID] = old

	newSess.AccountID = acc.ID
	newSess.RefreshTokenHash = append([]byte(nil), newSess.RefreshTokenHash...)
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
