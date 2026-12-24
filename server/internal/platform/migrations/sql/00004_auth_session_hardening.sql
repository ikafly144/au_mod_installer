-- +goose Up
-- Add token_version for immediate JWT revocation on reuse/recovery and rotation tracking for idempotent refresh recovery.

ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS token_version INTEGER NOT NULL DEFAULT 1;

ALTER TABLE account_sessions
    ADD COLUMN IF NOT EXISTS replaced_by_session_id UUID DEFAULT NULL REFERENCES account_sessions(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS rotation_id_hash BYTEA DEFAULT NULL;

-- +goose Down
ALTER TABLE account_sessions
    DROP COLUMN IF EXISTS rotation_id_hash,
    DROP COLUMN IF EXISTS replaced_by_session_id;

ALTER TABLE accounts
    DROP COLUMN IF EXISTS token_version;
