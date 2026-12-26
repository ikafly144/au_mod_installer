package flags

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
)

// Bucket deterministically maps (salt, bucketSeed) into [0, 9999].
func Bucket(salt, bucketSeed string) uint16 {
	sum := sha256.Sum256([]byte(salt + ":" + bucketSeed))
	return uint16(binary.BigEndian.Uint32(sum[:4]) % 10000)
}

func clonePayload(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]any, len(src))
	maps.Copy(dst, src)
	return dst
}

func resolveVariant(flag FeatureFlag, variantName string) rest.EvaluatedFlag {
	if def, ok := flag.Variants[variantName]; ok {
		return rest.EvaluatedFlag{
			Enabled: def.Enabled,
			Variant: variantName,
			Payload: clonePayload(def.Payload),
		}
	}
	return rest.EvaluatedFlag{
		Enabled: variantName != "" && variantName != "off",
		Variant: variantName,
	}
}

func meetsMinVersion(clientVersion, minVersion string) bool {
	minNorm := versioning.NormalizeLauncherVersion(minVersion)
	if minNorm == "" {
		return true
	}
	clientNorm := versioning.NormalizeLauncherVersion(clientVersion)
	if clientNorm == "" {
		return false
	}
	if !semver.IsValid(minNorm) || !semver.IsValid(clientNorm) {
		return false
	}
	return semver.Compare(clientNorm, minNorm) >= 0
}

// EvaluateFlag evaluates a single feature flag using strict precedence:
// 1. Global kill switch (flag.Enabled == false)
// 2. Non-expired account_id override
// 3. Deterministic rollout / A/B rules matching min_client_version
// 4. Default variant
func EvaluateFlag(flag FeatureFlag, overrides []Override, accountID, bucketSeed, clientVersion string, now time.Time) rest.EvaluatedFlag {
	return EvaluateFlagWithTargets(flag, overrides, accountID, "", bucketSeed, clientVersion, now)
}

// EvaluateFlagWithTargets evaluates a single feature flag using strict precedence:
// 1. Global kill switch (flag.Enabled == false)
// 2. Non-expired account_id override
// 3. Non-expired discord_user_id override
// 4. Deterministic rollout / A/B rules matching min_client_version
// 5. Default variant
func EvaluateFlagWithTargets(flag FeatureFlag, overrides []Override, accountID, discordUserID, bucketSeed, clientVersion string, now time.Time) rest.EvaluatedFlag {
	if !flag.Enabled {
		return rest.EvaluatedFlag{
			Enabled: false,
			Variant: flag.DefaultVariant,
		}
	}

	if accountID != "" {
		for _, ov := range overrides {
			if ov.FlagKey != flag.Key || ov.TargetType != TargetTypeAccountID || ov.TargetID != accountID {
				continue
			}
			if ov.ExpiresAt != nil && !ov.ExpiresAt.After(now) {
				continue
			}
			return resolveVariant(flag, ov.Variant)
		}
	}

	if discordUserID != "" {
		for _, ov := range overrides {
			if ov.FlagKey != flag.Key || ov.TargetType != TargetTypeDiscordUserID || ov.TargetID != discordUserID {
				continue
			}
			if ov.ExpiresAt != nil && !ov.ExpiresAt.After(now) {
				continue
			}
			return resolveVariant(flag, ov.Variant)
		}
	}

	seed := strings.TrimSpace(bucketSeed)
	if seed == "" {
		seed = accountID
	}
	b := int(Bucket(flag.Salt, seed))

	for _, rule := range flag.Rules {
		if rule.MinClientVersion != "" && !meetsMinVersion(clientVersion, rule.MinClientVersion) {
			continue
		}
		if len(rule.VariantWeights) > 0 {
			keys := make([]string, 0, len(rule.VariantWeights))
			for k, w := range rule.VariantWeights {
				if w > 0 {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			cumulative := 0
			for _, k := range keys {
				cumulative += rule.VariantWeights[k]
				if b < cumulative {
					ev := resolveVariant(flag, k)
					if len(rule.Payload) > 0 {
						merged := clonePayload(ev.Payload)
						if merged == nil {
							merged = make(map[string]any, len(rule.Payload))
						}
						maps.Copy(merged, rule.Payload)
						ev.Payload = merged
					}
					return ev
				}
			}
			continue
		}
		if rule.RolloutBPS > 0 && b < rule.RolloutBPS {
			variant := rule.Variant
			if variant == "" {
				variant = "on"
			}
			ev := resolveVariant(flag, variant)
			if len(rule.Payload) > 0 {
				merged := clonePayload(ev.Payload)
				if merged == nil {
					merged = make(map[string]any, len(rule.Payload))
				}
				maps.Copy(merged, rule.Payload)
				ev.Payload = merged
			}
			return ev
		}
	}

	return resolveVariant(flag, flag.DefaultVariant)
}

// ExtractMaxActiveVCRooms reads max_active_vc_rooms from a flag payload, returning fallback if absent or <= 0.
func ExtractMaxActiveVCRooms(flag rest.EvaluatedFlag, fallback int64) int64 {
	if len(flag.Payload) == 0 {
		return fallback
	}
	raw, ok := flag.Payload["max_active_vc_rooms"]
	if !ok {
		return fallback
	}
	switch v := raw.(type) {
	case int:
		if v > 0 {
			return int64(v)
		}
	case int64:
		if v > 0 {
			return v
		}
	case float64:
		if v > 0 {
			return int64(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return n
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
