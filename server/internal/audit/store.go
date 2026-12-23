package audit

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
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
	Limit      int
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
	id := entry.ID
	if id == "" {
		id = uuid.NewV7().String()
	}
	diffBytes := []byte("{}")
	if entry.Diff != nil {
		var err error
		diffBytes, err = json.Marshal(entry.Diff)
		if err != nil {
			return fmt.Errorf("marshal audit diff: %w", err)
		}
	}
	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, id, entry.ActorAccountID, entry.ActorType, entry.Action, entry.TargetType, entry.TargetID, diffBytes, entry.IPHash, createdAt)
	return err
}

func (s *SQLStore) List(ctx context.Context, filter ListFilter) ([]Entry, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("audit store database not initialized")
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := `
		SELECT id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at
		FROM audit_logs
		WHERE ($1 = '' OR action = $1)
		  AND ($2 = '' OR target_type = $2)
		  AND ($3::timestamptz IS NULL OR created_at < $3)
		ORDER BY created_at DESC, id DESC
		LIMIT $4
	`
	rows, err := s.db.QueryContext(ctx, query, filter.Action, filter.TargetType, filter.Before, limit)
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

func (m *MemoryStore) Record(_ context.Context, entry Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.ID == "" {
		entry.ID = uuid.NewV7().String()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	m.entries = append(m.entries, entry)
	return nil
}

func (m *MemoryStore) List(_ context.Context, filter ListFilter) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := make([]Entry, 0, min(limit, len(m.entries)))
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := m.entries[i]
		if filter.Action != "" && e.Action != filter.Action {
			continue
		}
		if filter.TargetType != "" && e.TargetType != filter.TargetType {
			continue
		}
		if filter.Before != nil && !e.CreatedAt.Before(*filter.Before) {
			continue
		}
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
