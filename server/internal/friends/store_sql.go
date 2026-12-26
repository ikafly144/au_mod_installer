package friends

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const pgUniqueViolation = "23505"

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation
}

// SQLStore is a PostgreSQL-backed friends Store using database/sql.
type SQLStore struct {
	db *sql.DB
}

var _ Store = (*SQLStore)(nil)

func NewSQLStore(db *sql.DB) *SQLStore {
	return &SQLStore{db: db}
}

func (s *SQLStore) GetOrCreateProfile(ctx context.Context, accountID, defaultFriendCode string, now time.Time) (*Profile, error) {
	if p, err := s.GetProfile(ctx, accountID); err == nil {
		return p, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO account_profiles (account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at)
		VALUES ($1, '', $2, $3, $4, $5, $5)
		ON CONFLICT (account_id) DO NOTHING
	`, accountID, defaultFriendCode, rest.DefaultAvatarPreset, rest.PresenceVisibilityFriends, now)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrRequestAlreadyExists
		}
		return nil, fmt.Errorf("insert profile: %w", err)
	}
	return s.GetProfile(ctx, accountID)
}

func (s *SQLStore) GetProfile(ctx context.Context, accountID string) (*Profile, error) {
	var p Profile
	err := s.db.QueryRowContext(ctx, `
		SELECT account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at
		FROM account_profiles
		WHERE account_id = $1
	`, accountID).Scan(&p.AccountID, &p.DisplayName, &p.FriendCode, &p.AvatarPreset, &p.PresenceVisibility, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("query profile: %w", err)
	}
	return &p, nil
}

func (s *SQLStore) GetProfiles(ctx context.Context, accountIDs []string) (map[string]Profile, error) {
	out := make(map[string]Profile, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(accountIDs))
	args := make([]any, len(accountIDs))
	for i, id := range accountIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	query := `
		SELECT account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at
		FROM account_profiles
		WHERE account_id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query profiles batch: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p Profile
		if err := rows.Scan(&p.AccountID, &p.DisplayName, &p.FriendCode, &p.AvatarPreset, &p.PresenceVisibility, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan profile: %w", err)
		}
		out[p.AccountID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate profiles: %w", err)
	}
	return out, nil
}

func (s *SQLStore) GetProfileByFriendCode(ctx context.Context, canonicalCode string) (*Profile, error) {
	var p Profile
	err := s.db.QueryRowContext(ctx, `
		SELECT account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at
		FROM account_profiles
		WHERE friend_code = $1
	`, canonicalCode).Scan(&p.AccountID, &p.DisplayName, &p.FriendCode, &p.AvatarPreset, &p.PresenceVisibility, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("query profile by friend code: %w", err)
	}
	return &p, nil
}

func (s *SQLStore) UpdateProfile(ctx context.Context, accountID string, upd ProfileUpdate, now time.Time) (*Profile, error) {
	setClauses := []string{"updated_at = $2"}
	args := []any{accountID, now}
	idx := 3
	if upd.DisplayName != nil {
		setClauses = append(setClauses, fmt.Sprintf("display_name = $%d", idx))
		args = append(args, *upd.DisplayName)
		idx++
	}
	if upd.AvatarPreset != nil {
		setClauses = append(setClauses, fmt.Sprintf("avatar_preset = $%d", idx))
		args = append(args, *upd.AvatarPreset)
		idx++
	}
	if upd.PresenceVisibility != nil {
		setClauses = append(setClauses, fmt.Sprintf("presence_visibility = $%d", idx))
		args = append(args, *upd.PresenceVisibility)
	}
	var p Profile
	query := `
		UPDATE account_profiles
		SET ` + strings.Join(setClauses, ", ") + `
		WHERE account_id = $1
		RETURNING account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at`
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&p.AccountID, &p.DisplayName, &p.FriendCode, &p.AvatarPreset, &p.PresenceVisibility, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("update profile: %w", err)
	}
	return &p, nil
}

func (s *SQLStore) SetFriendCode(ctx context.Context, accountID, newCanonicalCode string, now time.Time) (*Profile, error) {
	var p Profile
	err := s.db.QueryRowContext(ctx, `
		UPDATE account_profiles
		SET friend_code = $2, updated_at = $3
		WHERE account_id = $1
		RETURNING account_id, display_name, friend_code, avatar_preset, presence_visibility, created_at, updated_at
	`, accountID, newCanonicalCode, now).Scan(
		&p.AccountID, &p.DisplayName, &p.FriendCode, &p.AvatarPreset, &p.PresenceVisibility, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if isUniqueViolation(err) {
			return nil, ErrRequestAlreadyExists
		}
		return nil, fmt.Errorf("update friend code: %w", err)
	}
	return &p, nil
}

func (s *SQLStore) ListFriendships(ctx context.Context, accountID string) ([]Friendship, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT CASE WHEN user_low_id = $1 THEN user_high_id ELSE user_low_id END AS peer_id, created_at
		FROM friendships
		WHERE user_low_id = $1 OR user_high_id = $1
		ORDER BY created_at ASC
	`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list friendships: %w", err)
	}
	defer rows.Close()
	out := make([]Friendship, 0)
	for rows.Next() {
		var f Friendship
		if err := rows.Scan(&f.PeerAccountID, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan friendship: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate friendships: %w", err)
	}
	return out, nil
}

func (s *SQLStore) AreFriends(ctx context.Context, a, b string) (bool, error) {
	low, high := canonicalPair(a, b)
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT 1 FROM friendships WHERE user_low_id = $1 AND user_high_id = $2
	`, low, high).Scan(&exists)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("check friendship: %w", err)
	}
	return true, nil
}

func (s *SQLStore) RemoveFriendship(ctx context.Context, a, b string) (bool, error) {
	low, high := canonicalPair(a, b)
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM friendships WHERE user_low_id = $1 AND user_high_id = $2
	`, low, high)
	if err != nil {
		return false, fmt.Errorf("remove friendship: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *SQLStore) ListPendingRequests(ctx context.Context, accountID string) (incoming []FriendRequest, outgoing []FriendRequest, err error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, from_account_id, to_account_id, status, created_at, updated_at
		FROM friend_requests
		WHERE status = $2 AND (to_account_id = $1 OR from_account_id = $1)
		ORDER BY created_at DESC
	`, accountID, rest.FriendRequestPending)
	if err != nil {
		return nil, nil, fmt.Errorf("list pending requests: %w", err)
	}
	defer rows.Close()
	incoming = make([]FriendRequest, 0)
	outgoing = make([]FriendRequest, 0)
	for rows.Next() {
		var r FriendRequest
		if err := rows.Scan(&r.ID, &r.FromAccountID, &r.ToAccountID, &r.Status, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, nil, fmt.Errorf("scan friend request: %w", err)
		}
		if r.ToAccountID == accountID {
			incoming = append(incoming, r)
		} else {
			outgoing = append(outgoing, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate friend requests: %w", err)
	}
	return incoming, outgoing, nil
}

func (s *SQLStore) GetFriendRequestByID(ctx context.Context, requestID string) (*FriendRequest, error) {
	var r FriendRequest
	err := s.db.QueryRowContext(ctx, `
		SELECT id, from_account_id, to_account_id, status, created_at, updated_at
		FROM friend_requests
		WHERE id = $1
	`, requestID).Scan(&r.ID, &r.FromAccountID, &r.ToAccountID, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get friend request: %w", err)
	}
	return &r, nil
}

func (s *SQLStore) CreateFriendRequest(ctx context.Context, id, fromID, toID string, now time.Time) (*CreateRequestResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create friend request tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// If there is a pending reverse request, auto-accept both into a friendship atomically.
	var reverse FriendRequest
	err = tx.QueryRowContext(ctx, `
		SELECT id, from_account_id, to_account_id, status, created_at, updated_at
		FROM friend_requests
		WHERE from_account_id = $1 AND to_account_id = $2 AND status = $3
		FOR UPDATE
	`, toID, fromID, rest.FriendRequestPending).Scan(
		&reverse.ID, &reverse.FromAccountID, &reverse.ToAccountID, &reverse.Status, &reverse.CreatedAt, &reverse.UpdatedAt,
	)
	if err == nil {
		if _, err := tx.ExecContext(ctx, `
			UPDATE friend_requests SET status = $2, updated_at = $3 WHERE id = $1
		`, reverse.ID, rest.FriendRequestAccepted, now); err != nil {
			return nil, fmt.Errorf("accept reverse friend request: %w", err)
		}
		low, high := canonicalPair(fromID, toID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO friendships (user_low_id, user_high_id, created_at)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_low_id, user_high_id) DO NOTHING
		`, low, high, now); err != nil {
			return nil, fmt.Errorf("insert friendship: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit mutual friend request tx: %w", err)
		}
		reverse.Status = rest.FriendRequestAccepted
		reverse.UpdatedAt = now
		return &CreateRequestResult{
			Request:      reverse,
			AutoAccepted: true,
			Friendship:   &Friendship{PeerAccountID: toID, CreatedAt: now},
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check reverse friend request: %w", err)
	}

	req := FriendRequest{
		ID:            id,
		FromAccountID: fromID,
		ToAccountID:   toID,
		Status:        rest.FriendRequestPending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO friend_requests (id, from_account_id, to_account_id, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
	`, req.ID, req.FromAccountID, req.ToAccountID, req.Status, now); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrRequestAlreadyExists
		}
		return nil, fmt.Errorf("insert friend request: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit friend request tx: %w", err)
	}
	return &CreateRequestResult{Request: req}, nil
}

func (s *SQLStore) AcceptFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, *Friendship, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin accept friend request tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var r FriendRequest
	err = tx.QueryRowContext(ctx, `
		SELECT id, from_account_id, to_account_id, status, created_at, updated_at
		FROM friend_requests
		WHERE id = $1
		FOR UPDATE
	`, requestID).Scan(&r.ID, &r.FromAccountID, &r.ToAccountID, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("lock friend request: %w", err)
	}
	if r.ToAccountID != actorID {
		return nil, nil, ErrForbidden
	}
	if r.Status != rest.FriendRequestPending {
		return nil, nil, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE friend_requests SET status = $2, updated_at = $3 WHERE id = $1
	`, r.ID, rest.FriendRequestAccepted, now); err != nil {
		return nil, nil, fmt.Errorf("update friend request accepted: %w", err)
	}
	low, high := canonicalPair(r.FromAccountID, r.ToAccountID)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO friendships (user_low_id, user_high_id, created_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_low_id, user_high_id) DO NOTHING
	`, low, high, now); err != nil {
		return nil, nil, fmt.Errorf("insert friendship: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit accept friend request tx: %w", err)
	}
	r.Status = rest.FriendRequestAccepted
	r.UpdatedAt = now
	return &r, &Friendship{PeerAccountID: r.FromAccountID, CreatedAt: now}, nil
}

func (s *SQLStore) DeclineFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error) {
	return s.transitionFriendRequest(ctx, requestID, actorID, false, rest.FriendRequestDeclined, now)
}

func (s *SQLStore) CancelFriendRequest(ctx context.Context, requestID, actorID string, now time.Time) (*FriendRequest, error) {
	return s.transitionFriendRequest(ctx, requestID, actorID, true, rest.FriendRequestCanceled, now)
}

func (s *SQLStore) transitionFriendRequest(ctx context.Context, requestID, actorID string, expectSender bool, nextStatus string, now time.Time) (*FriendRequest, error) {
	var r FriendRequest
	err := s.db.QueryRowContext(ctx, `
		SELECT id, from_account_id, to_account_id, status, created_at, updated_at
		FROM friend_requests
		WHERE id = $1
	`, requestID).Scan(&r.ID, &r.FromAccountID, &r.ToAccountID, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get friend request: %w", err)
	}
	if (expectSender && r.FromAccountID != actorID) || (!expectSender && r.ToAccountID != actorID) {
		return nil, ErrForbidden
	}
	if r.Status != rest.FriendRequestPending {
		return nil, ErrNotFound
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE friend_requests SET status = $2, updated_at = $3 WHERE id = $1 AND status = $4
	`, r.ID, nextStatus, now, rest.FriendRequestPending); err != nil {
		return nil, fmt.Errorf("update friend request status: %w", err)
	}
	r.Status = nextStatus
	r.UpdatedAt = now
	return &r, nil
}

func (s *SQLStore) ListBlocks(ctx context.Context, blockerID string) ([]Block, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT blocked_account_id, created_at
		FROM account_blocks
		WHERE blocker_account_id = $1
		ORDER BY created_at DESC
	`, blockerID)
	if err != nil {
		return nil, fmt.Errorf("list blocks: %w", err)
	}
	defer rows.Close()
	out := make([]Block, 0)
	for rows.Next() {
		var b Block
		if err := rows.Scan(&b.BlockedAccountID, &b.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan block: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate blocks: %w", err)
	}
	return out, nil
}

func (s *SQLStore) IsBlockedEitherWay(ctx context.Context, a, b string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT 1
		FROM account_blocks
		WHERE (blocker_account_id = $1 AND blocked_account_id = $2)
		   OR (blocker_account_id = $2 AND blocked_account_id = $1)
		LIMIT 1
	`, a, b).Scan(&exists)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("check block: %w", err)
	}
	return true, nil
}

func (s *SQLStore) AddBlock(ctx context.Context, blockerID, blockedID string, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin add block tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO account_blocks (blocker_account_id, blocked_account_id, created_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (blocker_account_id, blocked_account_id) DO NOTHING
	`, blockerID, blockedID, now); err != nil {
		return false, fmt.Errorf("insert block: %w", err)
	}

	low, high := canonicalPair(blockerID, blockedID)
	res, err := tx.ExecContext(ctx, `
		DELETE FROM friendships WHERE user_low_id = $1 AND user_high_id = $2
	`, low, high)
	if err != nil {
		return false, fmt.Errorf("remove friendship on block: %w", err)
	}
	n, _ := res.RowsAffected()

	if _, err := tx.ExecContext(ctx, `
		UPDATE friend_requests
		SET status = $3, updated_at = $4
		WHERE status = $5
		  AND ((from_account_id = $1 AND to_account_id = $2)
		    OR (from_account_id = $2 AND to_account_id = $1))
	`, blockerID, blockedID, rest.FriendRequestCanceled, now, rest.FriendRequestPending); err != nil {
		return false, fmt.Errorf("cancel friend requests on block: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit add block tx: %w", err)
	}
	return n > 0, nil
}

func (s *SQLStore) RemoveBlock(ctx context.Context, blockerID, blockedID string) error {
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM account_blocks WHERE blocker_account_id = $1 AND blocked_account_id = $2
	`, blockerID, blockedID); err != nil {
		return fmt.Errorf("remove block: %w", err)
	}
	return nil
}
