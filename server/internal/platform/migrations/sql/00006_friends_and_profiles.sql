-- +goose Up
-- Mod of Us native profiles, Crockford Base32 friend codes, friendships, friend requests, and blocks.

CREATE TABLE IF NOT EXISTS account_profiles (
    account_id UUID PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    display_name TEXT NOT NULL DEFAULT '',
    friend_code TEXT NOT NULL UNIQUE,
    avatar_preset TEXT NOT NULL DEFAULT 'crewmate_red',
    presence_visibility TEXT NOT NULL DEFAULT 'friends',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_account_profiles_visibility CHECK (presence_visibility IN ('friends', 'invisible'))
);

CREATE TABLE IF NOT EXISTS friendships (
    user_low_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    user_high_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_low_id, user_high_id),
    CONSTRAINT chk_friendships_order CHECK (user_low_id < user_high_id)
);

CREATE INDEX IF NOT EXISTS idx_friendships_high ON friendships (user_high_id);

CREATE TABLE IF NOT EXISTS friend_requests (
    id UUID PRIMARY KEY,
    from_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    to_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'pending',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_friend_requests_status CHECK (status IN ('pending', 'accepted', 'declined', 'canceled')),
    CONSTRAINT chk_friend_requests_not_self CHECK (from_account_id <> to_account_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS uidx_friend_requests_pending_pair
    ON friend_requests (from_account_id, to_account_id)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_friend_requests_to_status ON friend_requests (to_account_id, status);
CREATE INDEX IF NOT EXISTS idx_friend_requests_from_status ON friend_requests (from_account_id, status);

CREATE TABLE IF NOT EXISTS account_blocks (
    blocker_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    blocked_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (blocker_account_id, blocked_account_id),
    CONSTRAINT chk_account_blocks_not_self CHECK (blocker_account_id <> blocked_account_id)
);

CREATE INDEX IF NOT EXISTS idx_account_blocks_blocked ON account_blocks (blocked_account_id);

-- +goose Down
DROP TABLE IF EXISTS account_blocks;
DROP TABLE IF EXISTS friend_requests;
DROP TABLE IF EXISTS friendships;
DROP TABLE IF EXISTS account_profiles;
