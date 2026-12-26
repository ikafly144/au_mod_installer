package flags

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
)

// Store persists feature flag definitions and per-target overrides.
type Store interface {
	ListFlags(ctx context.Context) ([]FeatureFlag, error)
	GetFlag(ctx context.Context, key string) (*FeatureFlag, error)
	UpsertFlag(ctx context.Context, flag FeatureFlag) error
	UpsertFlagWithAudit(ctx context.Context, flag FeatureFlag, auditEntry *audit.Entry) error
	DeleteFlag(ctx context.Context, key string) error
	DeleteFlagWithAudit(ctx context.Context, key string, auditEntry *audit.Entry) error
	ListAccountOverrides(ctx context.Context, accountID string) ([]Override, error)
	ListOverridesByTarget(ctx context.Context, targetType, targetID string) ([]Override, error)
	ListFlagOverrides(ctx context.Context, flagKey string) ([]Override, error)
	UpsertOverride(ctx context.Context, ov Override) error
	UpsertOverrideWithAudit(ctx context.Context, ov Override, auditEntry *audit.Entry) error
	DeleteOverride(ctx context.Context, flagKey, overrideID string) error
	DeleteOverrideWithAudit(ctx context.Context, flagKey, overrideID string, auditEntry *audit.Entry) error
}

// SQLStore is a PostgreSQL-backed feature flags Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore constructs a SQL-backed Store.
func NewSQLStore(db *sql.DB) *SQLStore {
	return &SQLStore{db: db}
}

func (s *SQLStore) ListFlags(ctx context.Context) ([]FeatureFlag, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("flags store database not initialized")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT key, enabled, salt, default_variant, variants_json, rules_json, updated_at
		FROM feature_flags
		ORDER BY key ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	flags := make([]FeatureFlag, 0)
	for rows.Next() {
		f, err := scanFlag(rows)
		if err != nil {
			return nil, err
		}
		flags = append(flags, f)
	}
	return flags, rows.Err()
}

func (s *SQLStore) GetFlag(ctx context.Context, key string) (*FeatureFlag, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("flags store database not initialized")
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT key, enabled, salt, default_variant, variants_json, rules_json, updated_at
		FROM feature_flags
		WHERE key = $1
	`, key)
	f, err := scanFlag(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFlagNotFound
		}
		return nil, err
	}
	return &f, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFlag(r rowScanner) (FeatureFlag, error) {
	var (
		f           FeatureFlag
		variantsRaw []byte
		rulesRaw    []byte
	)
	if err := r.Scan(&f.Key, &f.Enabled, &f.Salt, &f.DefaultVariant, &variantsRaw, &rulesRaw, &f.UpdatedAt); err != nil {
		return FeatureFlag{}, err
	}
	if len(variantsRaw) > 0 {
		if err := json.Unmarshal(variantsRaw, &f.Variants); err != nil {
			return FeatureFlag{}, fmt.Errorf("unmarshal variants_json for %s: %w", f.Key, err)
		}
	}
	if f.Variants == nil {
		f.Variants = make(map[string]VariantDefinition)
	}
	if len(rulesRaw) > 0 {
		if err := json.Unmarshal(rulesRaw, &f.Rules); err != nil {
			return FeatureFlag{}, fmt.Errorf("unmarshal rules_json for %s: %w", f.Key, err)
		}
	}
	if f.Rules == nil {
		f.Rules = []FlagRule{}
	}
	return f, nil
}

func (s *SQLStore) UpsertFlag(ctx context.Context, flag FeatureFlag) error {
	return s.UpsertFlagWithAudit(ctx, flag, nil)
}

func (s *SQLStore) UpsertFlagWithAudit(ctx context.Context, flag FeatureFlag, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("flags store database not initialized")
	}
	variants := flag.Variants
	if variants == nil {
		variants = make(map[string]VariantDefinition)
	}
	rules := flag.Rules
	if rules == nil {
		rules = []FlagRule{}
	}
	variantsRaw, err := json.Marshal(variants)
	if err != nil {
		return fmt.Errorf("marshal variants_json: %w", err)
	}
	rulesRaw, err := json.Marshal(rules)
	if err != nil {
		return fmt.Errorf("marshal rules_json: %w", err)
	}
	updatedAt := flag.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize override checks against concurrent override writes on this flag.
	var existingKey string
	if err := tx.QueryRowContext(ctx, `SELECT key FROM feature_flags WHERE key = $1 FOR UPDATE`, flag.Key).Scan(&existingKey); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT variant FROM feature_flag_overrides WHERE flag_key = $1`, flag.Key)
	if err != nil {
		return err
	}
	for rows.Next() {
		var ovVariant string
		if err := rows.Scan(&ovVariant); err != nil {
			_ = rows.Close()
			return err
		}
		if _, ok := variants[ovVariant]; !ok {
			_ = rows.Close()
			return fmt.Errorf("%w: existing override references removed variant %q", ErrInvalidFlag, ovVariant)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO feature_flags (key, enabled, salt, default_variant, variants_json, rules_json, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (key) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			salt = EXCLUDED.salt,
			default_variant = EXCLUDED.default_variant,
			variants_json = EXCLUDED.variants_json,
			rules_json = EXCLUDED.rules_json,
			updated_at = EXCLUDED.updated_at
	`, flag.Key, flag.Enabled, flag.Salt, flag.DefaultVariant, variantsRaw, rulesRaw, updatedAt); err != nil {
		return err
	}
	if auditEntry != nil {
		if err := audit.RecordExec(ctx, tx, *auditEntry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLStore) DeleteFlag(ctx context.Context, key string) error {
	return s.DeleteFlagWithAudit(ctx, key, nil)
}

func (s *SQLStore) DeleteFlagWithAudit(ctx context.Context, key string, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("flags store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM feature_flags WHERE key = $1`, key)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrFlagNotFound
	}
	if auditEntry != nil {
		if err := audit.RecordExec(ctx, tx, *auditEntry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLStore) ListFlagOverrides(ctx context.Context, flagKey string) ([]Override, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("flags store database not initialized")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, flag_key, target_type, target_id, variant, expires_at, reason, created_at
		FROM feature_flag_overrides
		WHERE flag_key = $1
		ORDER BY created_at DESC, id DESC
	`, flagKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	overrides := make([]Override, 0)
	for rows.Next() {
		var (
			ov        Override
			expiresAt sql.NullTime
		)
		if err := rows.Scan(&ov.ID, &ov.FlagKey, &ov.TargetType, &ov.TargetID, &ov.Variant, &expiresAt, &ov.Reason, &ov.CreatedAt); err != nil {
			return nil, err
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			ov.ExpiresAt = &t
		}
		overrides = append(overrides, ov)
	}
	return overrides, rows.Err()
}

func (s *SQLStore) DeleteOverride(ctx context.Context, flagKey, overrideID string) error {
	return s.DeleteOverrideWithAudit(ctx, flagKey, overrideID, nil)
}

func (s *SQLStore) DeleteOverrideWithAudit(ctx context.Context, flagKey, overrideID string, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("flags store database not initialized")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		DELETE FROM feature_flag_overrides WHERE flag_key = $1 AND id = $2
	`, flagKey, overrideID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrOverrideNotFound
	}
	if auditEntry != nil {
		if err := audit.RecordExec(ctx, tx, *auditEntry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLStore) ListAccountOverrides(ctx context.Context, accountID string) ([]Override, error) {
	return s.ListOverridesByTarget(ctx, TargetTypeAccountID, accountID)
}

func (s *SQLStore) ListOverridesByTarget(ctx context.Context, targetType, targetID string) ([]Override, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("flags store database not initialized")
	}
	if targetType == "" || targetID == "" {
		return []Override{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, flag_key, target_type, target_id, variant, expires_at, reason, created_at
		FROM feature_flag_overrides
		WHERE target_type = $1 AND target_id = $2
	`, targetType, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	overrides := make([]Override, 0)
	for rows.Next() {
		var (
			ov        Override
			expiresAt sql.NullTime
		)
		if err := rows.Scan(&ov.ID, &ov.FlagKey, &ov.TargetType, &ov.TargetID, &ov.Variant, &expiresAt, &ov.Reason, &ov.CreatedAt); err != nil {
			return nil, err
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			ov.ExpiresAt = &t
		}
		overrides = append(overrides, ov)
	}
	return overrides, rows.Err()
}

func (s *SQLStore) UpsertOverride(ctx context.Context, ov Override) error {
	return s.UpsertOverrideWithAudit(ctx, ov, nil)
}

func (s *SQLStore) UpsertOverrideWithAudit(ctx context.Context, ov Override, auditEntry *audit.Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("flags store database not initialized")
	}
	id := ov.ID
	if id == "" {
		id = uuid.NewV7().String()
	}
	createdAt := ov.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var storedID string
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO feature_flag_overrides (id, flag_key, target_type, target_id, variant, expires_at, reason, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (flag_key, target_type, target_id) DO UPDATE SET
			variant = EXCLUDED.variant,
			expires_at = EXCLUDED.expires_at,
			reason = EXCLUDED.reason
		RETURNING id
	`, id, ov.FlagKey, ov.TargetType, ov.TargetID, ov.Variant, ov.ExpiresAt, ov.Reason, createdAt).Scan(&storedID); err != nil {
		return err
	}
	if auditEntry != nil {
		entry := *auditEntry
		if entry.TargetID == "" {
			entry.TargetID = storedID
		}
		if err := audit.RecordExec(ctx, tx, entry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MemoryStore is a thread-safe in-memory Store for unit tests.
type MemoryStore struct {
	mu         sync.Mutex
	flags      map[string]FeatureFlag
	overrides  map[string]Override
	auditStore audit.Store
}

// NewMemoryStore creates an empty in-memory feature flag Store.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithAudit(nil)
}

// NewMemoryStoreWithAudit creates an in-memory feature flag Store that records audit entries atomically.
func NewMemoryStoreWithAudit(auditStore audit.Store) *MemoryStore {
	return &MemoryStore{
		flags:      make(map[string]FeatureFlag),
		overrides:  make(map[string]Override),
		auditStore: auditStore,
	}
}

// SeedDefaults inserts the default VC rollout flags matching migration 00003.
func (m *MemoryStore) SeedDefaults() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.flags["proximity_voice.host_enabled"] = FeatureFlag{
		Key:            "proximity_voice.host_enabled",
		Enabled:        false,
		Salt:           "pv-host-v1",
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
			"on":  {Enabled: true, Payload: map[string]any{"max_active_vc_rooms": float64(DefaultMaxActiveVCRooms)}},
		},
		Rules:     []FlagRule{},
		UpdatedAt: now,
	}
	m.flags["proximity_voice.guest_join_enabled"] = FeatureFlag{
		Key:            "proximity_voice.guest_join_enabled",
		Enabled:        true,
		Salt:           "pv-guest-v1",
		DefaultVariant: "on",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
			"on":  {Enabled: true},
		},
		Rules:     []FlagRule{},
		UpdatedAt: now,
	}
}

func cloneFlag(f FeatureFlag) FeatureFlag {
	variants := make(map[string]VariantDefinition, len(f.Variants))
	for k, v := range f.Variants {
		variants[k] = VariantDefinition{
			Enabled: v.Enabled,
			Payload: clonePayload(v.Payload),
		}
	}
	rules := make([]FlagRule, len(f.Rules))
	for i, r := range f.Rules {
		var weights map[string]int
		if len(r.VariantWeights) > 0 {
			weights = make(map[string]int, len(r.VariantWeights))
			maps.Copy(weights, r.VariantWeights)
		}
		rules[i] = FlagRule{
			RolloutBPS:       r.RolloutBPS,
			Variant:          r.Variant,
			VariantWeights:   weights,
			MinClientVersion: r.MinClientVersion,
			Payload:          clonePayload(r.Payload),
		}
	}
	f.Variants = variants
	f.Rules = rules
	return f
}

func cloneOverride(ov Override) Override {
	if ov.ExpiresAt != nil {
		t := *ov.ExpiresAt
		ov.ExpiresAt = &t
	}
	return ov
}

func (m *MemoryStore) ListFlags(_ context.Context) ([]FeatureFlag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]FeatureFlag, 0, len(m.flags))
	for _, f := range m.flags {
		out = append(out, cloneFlag(f))
	}
	slices.SortFunc(out, func(a, b FeatureFlag) int {
		return strings.Compare(a.Key, b.Key)
	})
	return out, nil
}

func (m *MemoryStore) GetFlag(_ context.Context, key string) (*FeatureFlag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.flags[key]
	if !ok {
		return nil, ErrFlagNotFound
	}
	cp := cloneFlag(f)
	return &cp, nil
}

func (m *MemoryStore) UpsertFlag(_ context.Context, flag FeatureFlag) error {
	return m.UpsertFlagWithAudit(context.Background(), flag, nil)
}

func (m *MemoryStore) UpsertFlagWithAudit(ctx context.Context, flag FeatureFlag, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ov := range m.overrides {
		if ov.FlagKey == flag.Key {
			if _, ok := flag.Variants[ov.Variant]; !ok {
				return fmt.Errorf("%w: existing override references removed variant %q", ErrInvalidFlag, ov.Variant)
			}
		}
	}
	if m.auditStore != nil && auditEntry != nil {
		if err := m.auditStore.Record(ctx, *auditEntry); err != nil {
			return err
		}
	}
	if flag.UpdatedAt.IsZero() {
		flag.UpdatedAt = time.Now().UTC()
	}
	m.flags[flag.Key] = cloneFlag(flag)
	return nil
}

func (m *MemoryStore) DeleteFlag(_ context.Context, key string) error {
	return m.DeleteFlagWithAudit(context.Background(), key, nil)
}

func (m *MemoryStore) DeleteFlagWithAudit(ctx context.Context, key string, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.flags[key]; !ok {
		return ErrFlagNotFound
	}
	if m.auditStore != nil && auditEntry != nil {
		if err := m.auditStore.Record(ctx, *auditEntry); err != nil {
			return err
		}
	}
	delete(m.flags, key)
	for k, ov := range m.overrides {
		if ov.FlagKey == key {
			delete(m.overrides, k)
		}
	}
	return nil
}

func (m *MemoryStore) ListFlagOverrides(_ context.Context, flagKey string) ([]Override, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Override, 0)
	for _, ov := range m.overrides {
		if ov.FlagKey == flagKey {
			out = append(out, cloneOverride(ov))
		}
	}
	slices.SortFunc(out, func(a, b Override) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out, nil
}

func (m *MemoryStore) DeleteOverride(_ context.Context, flagKey, overrideID string) error {
	return m.DeleteOverrideWithAudit(context.Background(), flagKey, overrideID, nil)
}

func (m *MemoryStore) DeleteOverrideWithAudit(ctx context.Context, flagKey, overrideID string, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, ov := range m.overrides {
		if ov.FlagKey == flagKey && ov.ID == overrideID {
			if m.auditStore != nil && auditEntry != nil {
				if err := m.auditStore.Record(ctx, *auditEntry); err != nil {
					return err
				}
			}
			delete(m.overrides, k)
			return nil
		}
	}
	return ErrOverrideNotFound
}

func (m *MemoryStore) ListAccountOverrides(ctx context.Context, accountID string) ([]Override, error) {
	return m.ListOverridesByTarget(ctx, TargetTypeAccountID, accountID)
}

func (m *MemoryStore) ListOverridesByTarget(_ context.Context, targetType, targetID string) ([]Override, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if targetType == "" || targetID == "" {
		return []Override{}, nil
	}
	out := make([]Override, 0)
	for _, ov := range m.overrides {
		if ov.TargetType == targetType && ov.TargetID == targetID {
			out = append(out, cloneOverride(ov))
		}
	}
	return out, nil
}

func (m *MemoryStore) UpsertOverride(_ context.Context, ov Override) error {
	return m.UpsertOverrideWithAudit(context.Background(), ov, nil)
}

func (m *MemoryStore) UpsertOverrideWithAudit(ctx context.Context, ov Override, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ov.FlagKey + "\x00" + ov.TargetType + "\x00" + ov.TargetID
	if existing, ok := m.overrides[key]; ok {
		ov.ID = existing.ID
		ov.CreatedAt = existing.CreatedAt
	} else {
		if ov.ID == "" {
			ov.ID = uuid.NewV7().String()
		}
		if ov.CreatedAt.IsZero() {
			ov.CreatedAt = time.Now().UTC()
		}
	}
	if m.auditStore != nil && auditEntry != nil {
		entry := *auditEntry
		if entry.TargetID == "" {
			entry.TargetID = ov.ID
		}
		if err := m.auditStore.Record(ctx, entry); err != nil {
			return err
		}
	}
	m.overrides[key] = cloneOverride(ov)
	return nil
}
