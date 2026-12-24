package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"
)

const (
	adminPATPrefix = "mus_pat_"
	// Advisory lock key dedicated to one-shot admin bootstrap serialization.
	bootstrapAdminLockID int64 = 0x6d75735f626f6f74 // "mus_boot"
)

// ErrAdminAlreadyExists is returned when bootstrap-admin is invoked after an active admin already exists.
var ErrAdminAlreadyExists = errors.New("an active admin account already exists; bootstrap-admin can only run once")

// BootstrapAdminResult holds the one-shot output of server bootstrap-admin.
type BootstrapAdminResult struct {
	AccountID   string
	KeyRecordID string
	KeyPrefix   string
	PlainToken  string
}

func generateBootstrapPAT() (plain string, prefix string, hash []byte, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", nil, fmt.Errorf("generate random PAT: %w", err)
	}
	plain = adminPATPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix = plain[:min(12, len(plain))]
	sum := sha256.Sum256([]byte(plain))
	return plain, prefix, sum[:], nil
}

func generateBucketSeed() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate bucket seed: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// bootstrapAdmin creates the initial admin account and an admin:* PAT inside a
// serialized transaction. Only the SHA-256 hash is stored; the plaintext token is
// returned once for stdout display.
func bootstrapAdmin(ctx context.Context, sqlDB *sql.DB, keyName string) (*BootstrapAdminResult, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	keyName = strings.TrimSpace(keyName)
	if keyName == "" {
		keyName = "bootstrap-admin"
	}

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return nil, fmt.Errorf("begin bootstrap transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapAdminLockID); err != nil {
		return nil, fmt.Errorf("acquire bootstrap advisory lock: %w", err)
	}

	var existingAdmins int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE role = 'admin' AND status = 'active'`).Scan(&existingAdmins); err != nil {
		return nil, fmt.Errorf("check existing admin accounts: %w", err)
	}
	if existingAdmins > 0 {
		return nil, ErrAdminAlreadyExists
	}

	accountID := uuid.NewV7().String()
	apiKeyID := uuid.NewV7().String()
	auditID := uuid.NewV7().String()

	bucketSeed, err := generateBucketSeed()
	if err != nil {
		return nil, err
	}
	plainToken, keyPrefix, keyHash, err := generateBootstrapPAT()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO accounts (id, role, status, bucket_seed, created_at, last_seen_at)
		VALUES ($1, 'admin', 'active', $2, $3, $3)
	`, accountID, bucketSeed, now); err != nil {
		return nil, fmt.Errorf("insert admin account: %w", err)
	}

	scopesJSON, err := json.Marshal([]string{"admin:*"})
	if err != nil {
		return nil, fmt.Errorf("marshal admin scopes: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO api_keys (id, account_id, name, key_prefix, key_hash, scopes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, apiKeyID, accountID, keyName, keyPrefix, keyHash, scopesJSON, now); err != nil {
		return nil, fmt.Errorf("insert admin api key: %w", err)
	}

	diffJSON, err := json.Marshal(map[string]any{
		"key_name":   keyName,
		"key_prefix": keyPrefix,
		"scopes":     []string{"admin:*"},
	})
	if err != nil {
		return nil, fmt.Errorf("marshal bootstrap audit diff: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
		VALUES ($1, $2, 'system', 'admin.bootstrap', 'account', $3, $4, '', $5)
	`, auditID, accountID, accountID, diffJSON, now); err != nil {
		return nil, fmt.Errorf("insert bootstrap audit log: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit bootstrap transaction: %w", err)
	}

	return &BootstrapAdminResult{
		AccountID:   accountID,
		KeyRecordID: apiKeyID,
		KeyPrefix:   keyPrefix,
		PlainToken:  plainToken,
	}, nil
}
