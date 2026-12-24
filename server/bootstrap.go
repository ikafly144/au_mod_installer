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
	"os"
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
var ErrAdminAlreadyExists = errors.New("an active admin account already exists; bootstrap-admin can only run once (use --reissue to issue a new key)")

// errBootstrapCommitUncertain is returned when tx.Commit() fails and the database
// commit outcome cannot be confirmed (the issued key may already be active).
var errBootstrapCommitUncertain = errors.New("bootstrap transaction commit outcome uncertain")

// BootstrapAdminOptions configures initial admin creation or admin API key reissue.
type BootstrapAdminOptions struct {
	KeyName        string
	Reissue        bool
	RevokeExisting bool
	AccountID      string
}

func validateBootstrapOptions(opts BootstrapAdminOptions) error {
	if opts.RevokeExisting && !opts.Reissue {
		return fmt.Errorf("--revoke-existing requires --reissue")
	}
	if strings.TrimSpace(opts.AccountID) != "" && !opts.Reissue {
		return fmt.Errorf("--account-id requires --reissue")
	}
	return nil
}

// BootstrapAdminResult holds the one-shot output of server bootstrap-admin.
type BootstrapAdminResult struct {
	AccountID    string
	KeyRecordID  string
	KeyPrefix    string
	PlainToken   string
	Reissued     bool
	RevokedCount int64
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

func formatBootstrapOutput(res *BootstrapAdminResult) string {
	var sb strings.Builder
	if res.Reissued {
		sb.WriteString("Admin API key reissued (this token is shown ONLY once):\n")
	} else {
		sb.WriteString("Admin account created (this token is shown ONLY once):\n")
	}
	sb.WriteString("  account_id: ")
	sb.WriteString(res.AccountID)
	sb.WriteString("\n  api_key_id: ")
	sb.WriteString(res.KeyRecordID)
	sb.WriteString("\n  key_prefix: ")
	sb.WriteString(res.KeyPrefix)
	if res.Reissued {
		fmt.Fprintf(&sb, "\n  revoked:    %d", res.RevokedCount)
	}
	sb.WriteString("\n  token:      ")
	sb.WriteString(res.PlainToken)
	sb.WriteByte('\n')
	return sb.String()
}

// writeBootstrapFile writes credentials exclusively to a new file with 0600 permissions.
// O_CREATE|O_EXCL refuses existing files and symlinks (including dangling symlinks).
func writeBootstrapFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create output file: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	if _, err := f.WriteString(content); err != nil {
		return fmt.Errorf("write output file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync output file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close output file: %w", err)
	}
	ok = true
	return nil
}

// bootstrapAdmin creates the initial admin account (or, when opts.Reissue is set,
// issues a new admin:* PAT for an existing active admin) inside a serialized transaction.
// Only the SHA-256 hash is stored. When beforeCommit is provided, it runs immediately
// before tx.Commit() so output write failures roll back all database changes.
func bootstrapAdmin(ctx context.Context, sqlDB *sql.DB, opts BootstrapAdminOptions, beforeCommit func(*BootstrapAdminResult) error) (*BootstrapAdminResult, error) {
	if err := validateBootstrapOptions(opts); err != nil {
		return nil, err
	}
	if sqlDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	keyName := strings.TrimSpace(opts.KeyName)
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

	var (
		accountID    string
		revokedCount int64
		action       string
		auditDiff    map[string]any
	)
	now := time.Now().UTC()

	apiKeyID := uuid.NewV7().String()
	auditID := uuid.NewV7().String()
	plainToken, keyPrefix, keyHash, err := generateBootstrapPAT()
	if err != nil {
		return nil, err
	}

	if !opts.Reissue {
		var existingAdmins int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE role = 'admin' AND status = 'active'`).Scan(&existingAdmins); err != nil {
			return nil, fmt.Errorf("check existing admin accounts: %w", err)
		}
		if existingAdmins > 0 {
			return nil, ErrAdminAlreadyExists
		}

		accountID = uuid.NewV7().String()
		bucketSeed, err := generateBucketSeed()
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO accounts (id, role, status, bucket_seed, created_at, last_seen_at)
			VALUES ($1, 'admin', 'active', $2, $3, $3)
		`, accountID, bucketSeed, now); err != nil {
			return nil, fmt.Errorf("insert admin account: %w", err)
		}
		action = "admin.bootstrap"
		auditDiff = map[string]any{
			"key_name":   keyName,
			"key_prefix": keyPrefix,
			"scopes":     []string{"admin:*"},
		}
	} else {
		targetID := strings.TrimSpace(opts.AccountID)
		if targetID != "" {
			if err := tx.QueryRowContext(ctx, `
				SELECT id FROM accounts WHERE id = $1 AND role = 'admin' AND status = 'active'
			`, targetID).Scan(&accountID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, fmt.Errorf("active admin account %q not found", targetID)
				}
				return nil, fmt.Errorf("lookup admin account: %w", err)
			}
		} else {
			rows, err := tx.QueryContext(ctx, `
				SELECT id FROM accounts WHERE role = 'admin' AND status = 'active' ORDER BY created_at ASC LIMIT 2
			`)
			if err != nil {
				return nil, fmt.Errorf("query active admin accounts: %w", err)
			}
			var ids []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("scan admin account id: %w", err)
				}
				ids = append(ids, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("iterate active admin accounts: %w", err)
			}
			if err := rows.Close(); err != nil {
				return nil, fmt.Errorf("close admin accounts rows: %w", err)
			}
			switch len(ids) {
			case 0:
				return nil, fmt.Errorf("no active admin account found; run bootstrap-admin without --reissue first")
			case 1:
				accountID = ids[0]
			default:
				return nil, fmt.Errorf("multiple active admin accounts found; specify --account-id")
			}
		}

		if opts.RevokeExisting {
			updRes, err := tx.ExecContext(ctx, `
				UPDATE api_keys SET revoked_at = $1 WHERE account_id = $2 AND revoked_at IS NULL
			`, now, accountID)
			if err != nil {
				return nil, fmt.Errorf("revoke existing admin api keys: %w", err)
			}
			revokedCount, err = updRes.RowsAffected()
			if err != nil {
				return nil, fmt.Errorf("read revoked api key count: %w", err)
			}
		}

		action = "admin.key_reissue"
		auditDiff = map[string]any{
			"key_name":        keyName,
			"key_prefix":      keyPrefix,
			"scopes":          []string{"admin:*"},
			"revoke_existing": opts.RevokeExisting,
			"revoked_count":   revokedCount,
		}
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

	diffJSON, err := json.Marshal(auditDiff)
	if err != nil {
		return nil, fmt.Errorf("marshal bootstrap audit diff: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
		VALUES ($1, $2, 'system', $3, 'account', $4, $5, '', $6)
	`, auditID, accountID, action, accountID, diffJSON, now); err != nil {
		return nil, fmt.Errorf("insert bootstrap audit log: %w", err)
	}

	res := &BootstrapAdminResult{
		AccountID:    accountID,
		KeyRecordID:  apiKeyID,
		KeyPrefix:    keyPrefix,
		PlainToken:   plainToken,
		Reissued:     opts.Reissue,
		RevokedCount: revokedCount,
	}

	if beforeCommit != nil {
		if err := beforeCommit(res); err != nil {
			return nil, fmt.Errorf("write bootstrap output (transaction rolled back): %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", errBootstrapCommitUncertain, err)
	}

	return res, nil
}
