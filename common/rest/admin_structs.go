package rest

import (
	"time"

	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
)

// AdminMod represents a Mod record returned by Admin Plane endpoints.
type AdminMod struct {
	ID                    string     `json:"id"`
	Name                  string     `json:"name"`
	Description           string     `json:"description"`
	Author                string     `json:"author"`
	ThumbnailURI          *string    `json:"thumbnail_uri,omitempty"`
	LatestVersionID       string     `json:"latest_version,omitempty"`
	Status                string     `json:"status"`
	SourceRepo            *string    `json:"source_repo,omitempty"`
	AllowedOIDCRefPattern *string    `json:"allowed_oidc_ref_pattern,omitempty"`
	ApprovedAt            *time.Time `json:"approved_at,omitempty"`
	ApprovedByAccountID   *string    `json:"approved_by_account_id,omitempty"`
	SuspendedAt           *time.Time `json:"suspended_at,omitempty"`
	SuspendedReason       *string    `json:"suspended_reason,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// AdminModListResponse is returned by GET /v2/admin/mods.
type AdminModListResponse struct {
	Mods   []AdminMod `json:"mods"`
	NextID string     `json:"next_id,omitempty"`
}

// AdminCreateModRequest is accepted by POST /v2/admin/mods.
type AdminCreateModRequest struct {
	ID           string  `json:"id,omitempty"`
	Name         string  `json:"name"`
	Description  string  `json:"description,omitempty"`
	Author       string  `json:"author"`
	ThumbnailURI *string `json:"thumbnail_uri,omitempty"`
	SourceRepo   *string `json:"source_repo,omitempty"`
}

// AdminUpdateModRequest is accepted by PATCH /v2/admin/mods/:mod_id.
type AdminUpdateModRequest struct {
	Name               *string `json:"name,omitzero"`
	Description        *string `json:"description,omitzero"`
	Author             *string `json:"author,omitzero"`
	ThumbnailURI       *string `json:"thumbnail_uri,omitzero"`
	ClearThumbnail     bool    `json:"clear_thumbnail,omitempty"`
	LatestVersionID    *string `json:"latest_version_id,omitzero"`
	ClearLatestVersion bool    `json:"clear_latest_version,omitempty"`
	SourceRepo         *string `json:"source_repo,omitzero"`
	ClearSourceRepo    bool    `json:"clear_source_repo,omitempty"`
}

// AdminApproveModRequest is optionally accepted by POST /v2/admin/mods/:mod_id/approve.
type AdminApproveModRequest struct {
	SourceRepo            *string `json:"source_repo,omitempty"`
	AllowedOIDCRefPattern *string `json:"allowed_oidc_ref_pattern,omitempty"`
}

// AdminSuspendModRequest is optionally accepted by POST /v2/admin/mods/:mod_id/suspend.
type AdminSuspendModRequest struct {
	Reason string `json:"reason,omitempty"`
}

// AdminModVersionFileInput describes an external Mod file to verify server-side.
type AdminModVersionFileInput struct {
	Filename       string                   `json:"filename,omitempty"`
	ContentType    restmodel.ContentType    `json:"content_type"`
	ExtractPath    *string                  `json:"extract_path,omitempty"`
	TargetPlatform restmodel.TargetPlatform `json:"target_platform,omitempty"`
	ExpectedSHA256 string                   `json:"expected_sha256,omitempty"`
	Downloads      []string                 `json:"downloads"`
}

// AdminModVersion represents a Mod version record returned by Admin Plane endpoints.
type AdminModVersion struct {
	ID                   string                           `json:"id"`
	VersionID            string                           `json:"version_id"`
	ModID                string                           `json:"mod_id"`
	Status               string                           `json:"status"`
	YankedAt             *time.Time                       `json:"yanked_at,omitempty"`
	PublishedByAccountID *string                          `json:"published_by_account_id,omitempty"`
	Files                []restmodel.ModVersionFile       `json:"files,omitempty"`
	Dependencies         []restmodel.ModVersionDependency `json:"dependencies,omitempty"`
	Features             map[string]any                   `json:"features,omitempty"`
	CreatedAt            time.Time                        `json:"created_at"`
	UpdatedAt            time.Time                        `json:"updated_at"`
}

// AdminModVersionListResponse is returned by GET /v2/admin/mods/:mod_id/versions.
type AdminModVersionListResponse struct {
	Versions []AdminModVersion `json:"versions"`
}

// AdminCreateModVersionRequest is accepted by POST /v2/admin/mods/:mod_id/versions.
type AdminCreateModVersionRequest struct {
	VersionID    string                           `json:"version_id,omitempty"`
	Files        []AdminModVersionFileInput       `json:"files"`
	Dependencies []restmodel.ModVersionDependency `json:"dependencies,omitempty"`
	Features     map[string]any                   `json:"features,omitempty"`
	SetLatest    bool                             `json:"set_latest,omitempty"`
}

// AdminUpdateModVersionRequest is accepted by PATCH /v2/admin/mods/:mod_id/versions/:version_id.
type AdminUpdateModVersionRequest struct {
	Dependencies       *[]restmodel.ModVersionDependency `json:"dependencies,omitzero"`
	Features           *map[string]any                   `json:"features,omitzero"`
	SetLatest          bool                              `json:"set_latest,omitempty"`
	ClearLatestVersion bool                              `json:"clear_latest_version,omitempty"`
}

// AdminFlagVariant defines a feature flag variant for Admin API requests/responses.
type AdminFlagVariant struct {
	Enabled bool           `json:"enabled"`
	Payload map[string]any `json:"payload,omitempty"`
}

// AdminFlagRule defines a feature flag rollout/A-B rule for Admin API requests/responses.
type AdminFlagRule struct {
	RolloutBPS       int            `json:"rollout_bps"`
	Variant          string         `json:"variant,omitempty"`
	VariantWeights   map[string]int `json:"variant_weights,omitempty"`
	MinClientVersion string         `json:"min_client_version,omitempty"`
	Payload          map[string]any `json:"payload,omitempty"`
}

// AdminFeatureFlag represents a feature flag definition in the Admin API.
type AdminFeatureFlag struct {
	Key            string                      `json:"key"`
	Enabled        bool                        `json:"enabled"`
	Salt           string                      `json:"salt"`
	DefaultVariant string                      `json:"default_variant"`
	Variants       map[string]AdminFlagVariant `json:"variants"`
	Rules          []AdminFlagRule             `json:"rules"`
	UpdatedAt      time.Time                   `json:"updated_at"`
}

// AdminFlagsListResponse is returned by GET /v2/admin/flags.
type AdminFlagsListResponse struct {
	Flags []AdminFeatureFlag `json:"flags"`
}

// AdminUpsertFlagRequest is accepted by PUT /v2/admin/flags/:key.
type AdminUpsertFlagRequest struct {
	Enabled        bool                        `json:"enabled"`
	Salt           string                      `json:"salt"`
	DefaultVariant string                      `json:"default_variant"`
	Variants       map[string]AdminFlagVariant `json:"variants"`
	Rules          []AdminFlagRule             `json:"rules"`
}

// AdminFlagOverride represents a target-specific feature flag override in the Admin API.
type AdminFlagOverride struct {
	ID         string     `json:"id"`
	FlagKey    string     `json:"flag_key"`
	TargetType string     `json:"target_type"`
	TargetID   string     `json:"target_id"`
	Variant    string     `json:"variant"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// AdminFlagOverridesListResponse is returned by GET /v2/admin/flags/:key/overrides.
type AdminFlagOverridesListResponse struct {
	Overrides []AdminFlagOverride `json:"overrides"`
}

// AdminUpsertFlagOverrideRequest is accepted by POST /v2/admin/flags/:key/overrides.
type AdminUpsertFlagOverrideRequest struct {
	TargetType string     `json:"target_type"`
	TargetID   string     `json:"target_id"`
	Variant    string     `json:"variant"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Reason     string     `json:"reason,omitempty"`
}

// AdminAPIKey represents an API key metadata record (never includes the plaintext token).
type AdminAPIKey struct {
	ID         string     `json:"id"`
	AccountID  string     `json:"account_id"`
	Name       string     `json:"name"`
	KeyPrefix  string     `json:"key_prefix"`
	Scopes     []string   `json:"scopes"`
	ModIDScope *string    `json:"mod_id_scope,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// AdminAPIKeysListResponse is returned by GET /v2/admin/api-keys.
type AdminAPIKeysListResponse struct {
	APIKeys []AdminAPIKey `json:"api_keys"`
}

// AdminCreateAPIKeyRequest is accepted by POST /v2/admin/api-keys.
type AdminCreateAPIKeyRequest struct {
	AccountID  string     `json:"account_id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	ModIDScope *string    `json:"mod_id_scope,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

// AdminCreateAPIKeyResponse is returned by POST /v2/admin/api-keys.
// Token is returned only once at creation time.
type AdminCreateAPIKeyResponse struct {
	APIKey AdminAPIKey `json:"api_key"`
	Token  string      `json:"token"`
}

// AdminAuditEntry represents an audit log record returned by GET /v2/admin/audit-logs.
type AdminAuditEntry struct {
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

// AdminAuditLogsResponse is returned by GET /v2/admin/audit-logs.
type AdminAuditLogsResponse struct {
	Entries []AdminAuditEntry `json:"entries"`
}
