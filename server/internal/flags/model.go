package flags

import (
	"errors"
	"time"
)

const (
	TargetTypeAccountID     = "account_id"
	TargetTypeDiscordUserID = "discord_user_id"
	DefaultMaxActiveVCRooms = int64(50)
)

var (
	ErrFlagNotFound      = errors.New("feature flag not found")
	ErrOverrideNotFound  = errors.New("feature flag override not found")
	ErrInvalidFlag       = errors.New("invalid feature flag")
	ErrVCCapacityReached = errors.New("active vc room capacity reached")
)

// VariantDefinition describes the enablement state and optional payload for a named flag variant.
type VariantDefinition struct {
	Enabled bool           `json:"enabled"`
	Payload map[string]any `json:"payload,omitempty"`
}

// FlagRule configures a deterministic rollout or A/B weight split.
type FlagRule struct {
	RolloutBPS       int            `json:"rollout_bps"`
	Variant          string         `json:"variant,omitempty"`
	VariantWeights   map[string]int `json:"variant_weights,omitempty"`
	MinClientVersion string         `json:"min_client_version,omitempty"`
	Payload          map[string]any `json:"payload,omitempty"`
}

// FeatureFlag represents a persisted feature flag definition.
type FeatureFlag struct {
	Key            string                       `json:"key"`
	Enabled        bool                         `json:"enabled"`
	Salt           string                       `json:"salt"`
	DefaultVariant string                       `json:"default_variant"`
	Variants       map[string]VariantDefinition `json:"variants"`
	Rules          []FlagRule                   `json:"rules"`
	UpdatedAt      time.Time                    `json:"updated_at"`
}

// Override grants a specific variant to a target (e.g., account_id) until ExpiresAt.
type Override struct {
	ID         string     `json:"id"`
	FlagKey    string     `json:"flag_key"`
	TargetType string     `json:"target_type"`
	TargetID   string     `json:"target_id"`
	Variant    string     `json:"variant"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}
