-- +goose Up
-- Idempotent baseline for existing GORM-managed mod catalog tables, plus
-- forward-compatible status and ownership columns for Phase 1/2.

CREATE TABLE IF NOT EXISTS mod_details (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL,
    author TEXT NOT NULL,
    thumbnail_uri TEXT DEFAULT NULL,
    latest_version_id TEXT DEFAULT NULL,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_mod_details_latest_version_id ON mod_details (latest_version_id);

ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'published';
ALTER TABLE mod_details ADD COLUMN IF NOT EXISTS source_repo TEXT DEFAULT NULL;

CREATE TABLE IF NOT EXISTS mod_version_details (
    id TEXT PRIMARY KEY,
    version_id TEXT,
    mod_id TEXT REFERENCES mod_details(id) ON UPDATE CASCADE ON DELETE CASCADE,
    dependencies JSON,
    features JSON,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_mod_version_details ON mod_version_details (version_id, mod_id);

ALTER TABLE mod_version_details ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'published';
ALTER TABLE mod_version_details ADD COLUMN IF NOT EXISTS yanked_at TIMESTAMPTZ DEFAULT NULL;
ALTER TABLE mod_version_details ADD COLUMN IF NOT EXISTS published_by_account_id UUID DEFAULT NULL;

CREATE TABLE IF NOT EXISTS mod_version_files (
    id TEXT PRIMARY KEY,
    mod_id TEXT NOT NULL REFERENCES mod_details(id) ON UPDATE CASCADE ON DELETE CASCADE,
    version_id TEXT NOT NULL REFERENCES mod_version_details(id) ON UPDATE CASCADE ON DELETE CASCADE,
    filename TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size BIGINT NOT NULL,
    extract_path TEXT DEFAULT NULL,
    target_platform TEXT NOT NULL DEFAULT 'any',
    hashes JSON,
    downloads JSON,
    created_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_mod_version_file ON mod_version_files (mod_id, version_id);

-- +goose Down
-- Only drop columns added by this migration so existing catalog tables are never destroyed on rollback.
ALTER TABLE mod_version_details DROP COLUMN IF EXISTS published_by_account_id;
ALTER TABLE mod_version_details DROP COLUMN IF EXISTS yanked_at;
ALTER TABLE mod_version_details DROP COLUMN IF EXISTS status;
ALTER TABLE mod_details DROP COLUMN IF EXISTS source_repo;
ALTER TABLE mod_details DROP COLUMN IF EXISTS status;
