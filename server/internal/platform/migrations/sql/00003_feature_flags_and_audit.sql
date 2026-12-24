-- +goose Up
-- Feature flags, per-account overrides, and immutable audit logs.

CREATE TABLE IF NOT EXISTS feature_flags (
    key TEXT PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    salt TEXT NOT NULL,
    default_variant TEXT NOT NULL DEFAULT 'off',
    variants_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    rules_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS feature_flag_overrides (
    id UUID PRIMARY KEY,
    flag_key TEXT NOT NULL REFERENCES feature_flags(key) ON DELETE CASCADE,
    target_type TEXT NOT NULL,
    target_id TEXT NOT NULL,
    variant TEXT NOT NULL,
    expires_at TIMESTAMPTZ DEFAULT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_feature_flag_overrides_target UNIQUE (flag_key, target_type, target_id)
);

CREATE INDEX IF NOT EXISTS idx_feature_flag_overrides_flag_key ON feature_flag_overrides (flag_key);
CREATE INDEX IF NOT EXISTS idx_feature_flag_overrides_target ON feature_flag_overrides (target_type, target_id);

CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY,
    actor_account_id UUID DEFAULT NULL REFERENCES accounts(id) ON DELETE SET NULL,
    actor_type TEXT NOT NULL,
    action TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id TEXT NOT NULL,
    diff_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip_hash TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action ON audit_logs (action);
CREATE INDEX IF NOT EXISTS idx_audit_logs_target ON audit_logs (target_type, target_id);

-- Default VC rollout flags (idempotent).
INSERT INTO feature_flags (key, enabled, salt, default_variant, variants_json, rules_json)
VALUES
    (
        'proximity_voice.host_enabled',
        FALSE,
        'pv-host-v1',
        'off',
        '{"off":{"enabled":false},"on":{"enabled":true,"payload":{"max_active_vc_rooms":50}}}'::jsonb,
        '[]'::jsonb
    ),
    (
        'proximity_voice.guest_join_enabled',
        TRUE,
        'pv-guest-v1',
        'on',
        '{"off":{"enabled":false},"on":{"enabled":true}}'::jsonb,
        '[]'::jsonb
    )
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS feature_flag_overrides;
DROP TABLE IF EXISTS feature_flags;
