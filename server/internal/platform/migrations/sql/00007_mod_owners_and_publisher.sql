-- +goose Up
CREATE TABLE IF NOT EXISTS mod_owners (
    mod_id TEXT NOT NULL REFERENCES mod_details(id) ON UPDATE CASCADE ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'owner',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (mod_id, account_id)
);

CREATE INDEX IF NOT EXISTS idx_mod_owners_account_id ON mod_owners (account_id);

ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS allowed_oidc_ref_pattern TEXT DEFAULT NULL;
ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ DEFAULT NULL;
ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS approved_by_account_id UUID DEFAULT NULL REFERENCES accounts(id) ON DELETE SET NULL;
ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS suspended_at TIMESTAMPTZ DEFAULT NULL;
ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS suspended_reason TEXT DEFAULT NULL;

CREATE INDEX IF NOT EXISTS idx_mod_details_status ON mod_details (status);

-- +goose Down
DROP INDEX IF EXISTS idx_mod_details_status;
ALTER TABLE mod_details DROP COLUMN IF EXISTS suspended_reason;
ALTER TABLE mod_details DROP COLUMN IF EXISTS suspended_at;
ALTER TABLE mod_details DROP COLUMN IF EXISTS approved_by_account_id;
ALTER TABLE mod_details DROP COLUMN IF EXISTS approved_at;
ALTER TABLE mod_details DROP COLUMN IF EXISTS allowed_oidc_ref_pattern;
DROP TABLE IF EXISTS mod_owners;
