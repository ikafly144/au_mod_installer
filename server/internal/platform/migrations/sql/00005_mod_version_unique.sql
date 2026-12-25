-- +goose Up
CREATE UNIQUE INDEX IF NOT EXISTS uidx_mod_version_details_mod_version
    ON mod_version_details (mod_id, version_id);

-- +goose Down
DROP INDEX IF EXISTS uidx_mod_version_details_mod_version;
