package audit

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"
)

// Entry represents an immutable audit log record.
type Entry struct {
	ID             string         `json:"id"`
	ActorAccountID *string        `json:"actor_account_id,omitempty"`
	ActorType      string         `json:"actor_type"`
	Action         string         `json:"action"`
	TargetType     string         `json:"target_type"`
	TargetID       string         `json:"target_id"`
	Diff           map[string]any `json:"diff,omitempty"`
	IPHash         string         `json:"ip_hash,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

// ListFilter filters audit log queries.
type ListFilter struct {
	Action     string
	TargetType string
	Before     *time.Time
	BeforeID   string
	Limit      int
}

// Execer executes a parameterized SQL statement (satisfied by *sql.DB and *sql.Tx).
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// NormalizeEntry fills default ID and CreatedAt values and serializes Diff for storage.
func NormalizeEntry(entry Entry) (Entry, []byte, error) {
	if entry.ID == "" {
		entry.ID = uuid.NewV7().String()
	}
	diffBytes := []byte("{}")
	if entry.Diff != nil {
		var err error
		diffBytes, err = json.Marshal(entry.Diff)
		if err != nil {
			return Entry{}, nil, fmt.Errorf("marshal audit diff: %w", err)
		}
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	return entry, diffBytes, nil
}

// RecordExec inserts an immutable audit entry using execer (e.g. inside an existing SQL transaction).
func RecordExec(ctx context.Context, execer Execer, entry Entry) error {
	norm, diffBytes, err := NormalizeEntry(entry)
	if err != nil {
		return err
	}
	_, err = execer.ExecContext(ctx, `
		INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, norm.ID, norm.ActorAccountID, norm.ActorType, norm.Action, norm.TargetType, norm.TargetID, diffBytes, norm.IPHash, norm.CreatedAt)
	return err
}

// Store persists and queries immutable audit logs.
type Store interface {
	Record(ctx context.Context, entry Entry) error
	List(ctx context.Context, filter ListFilter) ([]Entry, error)
}

// SQLStore is a PostgreSQL-backed audit Store.
type SQLStore struct {
	db *sql.DB
}

// NewSQLStore constructs a SQL-backed audit Store.
func NewSQLStore(db *sql.DB) *SQLStore {
	return &SQLStore{db: db}
}

func (s *SQLStore) Record(ctx context.Context, entry Entry) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("audit store database not initialized")
	}
	return RecordExec(ctx, s.db, entry)
}

func (s *SQLStore) List(ctx context.Context, filter ListFilter) ([]Entry, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("audit store database not initialized")
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	var beforeID any
	if filter.BeforeID != "" {
		beforeID = filter.BeforeID
	}
	query := `
		SELECT id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at
		FROM audit_logs
		WHERE ($1 = '' OR action = $1)
		  AND ($2 = '' OR target_type = $2)
		  AND ($3::timestamptz IS NULL OR created_at < $3 OR ($4::uuid IS NOT NULL AND created_at = $3 AND id < $4::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5
	`
	rows, err := s.db.QueryContext(ctx, query, filter.Action, filter.TargetType, filter.Before, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]Entry, 0, limit)
	for rows.Next() {
		var (
			e         Entry
			actorID   sql.NullString
			diffBytes []byte
		)
		if err := rows.Scan(&e.ID, &actorID, &e.ActorType, &e.Action, &e.TargetType, &e.TargetID, &diffBytes, &e.IPHash, &e.CreatedAt); err != nil {
			return nil, err
		}
		if actorID.Valid {
			v := actorID.String
			e.ActorAccountID = &v
		}
		if len(diffBytes) > 0 {
			var diff map[string]any
			if err := json.Unmarshal(diffBytes, &diff); err == nil {
				e.Diff = diff
			}
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// MemoryStore is an in-memory audit Store for unit tests.
type MemoryStore struct {
	mu      sync.Mutex
	entries []Entry
}

// NewMemoryStore creates an in-memory audit Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{}
}

func cloneEntry(entry Entry) Entry {
	if entry.ActorAccountID != nil {
		id := *entry.ActorAccountID
		entry.ActorAccountID = &id
	}
	if entry.Diff != nil {
		entry.Diff = cloneMap(entry.Diff)
	}
	return entry
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneMap(tv)
	case []any:
		dst := make([]any, len(tv))
		for i, item := range tv {
			dst[i] = cloneValue(item)
		}
		return dst
	case []string:
		return append([]string(nil), tv...)
	case []byte:
		return append([]byte(nil), tv...)
	default:
		return v
	}
}

func (m *MemoryStore) Record(_ context.Context, entry Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored := cloneEntry(entry)
	if stored.ID == "" {
		stored.ID = uuid.NewV7().String()
	}
	if stored.CreatedAt.IsZero() {
		stored.CreatedAt = time.Now().UTC()
	}
	m.entries = append(m.entries, stored)
	return nil
}

func (m *MemoryStore) List(_ context.Context, filter ListFilter) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	matched := make([]Entry, 0, len(m.entries))
	for _, e := range m.entries {
		if filter.Action != "" && e.Action != filter.Action {
			continue
		}
		if filter.TargetType != "" && e.TargetType != filter.TargetType {
			continue
		}
		if filter.Before != nil {
			cmp := e.CreatedAt.Compare(*filter.Before)
			if cmp > 0 {
				continue
			}
			if cmp == 0 && (filter.BeforeID == "" || e.ID >= filter.BeforeID) {
				continue
			}
		}
		matched = append(matched, e)
	}
	slices.SortFunc(matched, func(a, b Entry) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.ID, a.ID)
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]Entry, len(matched))
	for i, e := range matched {
		out[i] = cloneEntry(e)
	}
	return out, nil
}
