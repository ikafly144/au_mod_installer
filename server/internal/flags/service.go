package flags

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	flagsCacheKey    = "flags:definitions"
	flagsCacheTTL    = 60 * time.Second
	vcActiveRoomsKey = "vc:active_rooms"
	vcActiveRoomTTL  = 120 * time.Second
)

// DiscordIdentityLookup resolves a server-verified Discord user ID for an account.
type DiscordIdentityLookup interface {
	GetDiscordUserID(ctx context.Context, accountID string) (string, bool, error)
}

// Service evaluates feature flags with Valkey caching and tracks active VC room capacity.
type Service struct {
	store         Store
	valkey        valkey.Store
	discordLookup DiscordIdentityLookup
	now           func() time.Time
}

// SetDiscordIdentityLookup configures optional discord_user_id override lookup.
func (s *Service) SetDiscordIdentityLookup(l DiscordIdentityLookup) {
	s.discordLookup = l
}

func (s *Service) loadOverridesForAccount(ctx context.Context, accountID string) (string, []Override, error) {
	overrides, err := s.store.ListOverridesByTarget(ctx, TargetTypeAccountID, accountID)
	if err != nil {
		return "", nil, fmt.Errorf("load account flag overrides: %w", err)
	}
	if s.discordLookup == nil || accountID == "" {
		return "", overrides, nil
	}
	discordUserID, ok, err := s.discordLookup.GetDiscordUserID(ctx, accountID)
	if err != nil {
		return "", nil, fmt.Errorf("lookup linked discord user id: %w", err)
	}
	if !ok || discordUserID == "" {
		return "", overrides, nil
	}
	discordOverrides, err := s.store.ListOverridesByTarget(ctx, TargetTypeDiscordUserID, discordUserID)
	if err != nil {
		return "", nil, fmt.Errorf("load discord flag overrides: %w", err)
	}
	if len(discordOverrides) > 0 {
		overrides = append(overrides, discordOverrides...)
	}
	return discordUserID, overrides, nil
}

// NewService constructs a feature flags Service.
func NewService(store Store, vk valkey.Store) *Service {
	return &Service{
		store:  store,
		valkey: vk,
		now:    time.Now,
	}
}

func (s *Service) loadDefinitions(ctx context.Context) ([]FeatureFlag, error) {
	if s.valkey != nil {
		if raw, hit, err := s.valkey.Get(ctx, flagsCacheKey); err != nil {
			slog.WarnContext(ctx, "Failed to read feature flags cache from Valkey", "error", err)
		} else if hit {
			var defs []FeatureFlag
			if err := json.Unmarshal([]byte(raw), &defs); err == nil {
				return defs, nil
			}
			slog.WarnContext(ctx, "Failed to decode cached feature flags; reloading from store")
		}
	}

	defs, err := s.store.ListFlags(ctx)
	if err != nil {
		return nil, err
	}
	if s.valkey != nil {
		if raw, err := json.Marshal(defs); err == nil {
			if cacheErr := s.valkey.Set(ctx, flagsCacheKey, string(raw), flagsCacheTTL); cacheErr != nil {
				slog.WarnContext(ctx, "Failed to cache feature flags in Valkey", "error", cacheErr)
			}
		}
	}
	return defs, nil
}

// InvalidateDefinitionsCache clears cached flag definitions in Valkey.
func (s *Service) InvalidateDefinitionsCache(ctx context.Context) error {
	if s.valkey == nil {
		return nil
	}
	return s.valkey.Del(ctx, flagsCacheKey)
}

func computeFlagsETag(accountID string, evaluated map[string]rest.EvaluatedFlag) string {
	type canonicalItem struct {
		Key  string             `json:"key"`
		Flag rest.EvaluatedFlag `json:"flag"`
	}
	keys := make([]string, 0, len(evaluated))
	for k := range evaluated {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	items := make([]canonicalItem, len(keys))
	for i, k := range keys {
		items[i] = canonicalItem{Key: k, Flag: evaluated[k]}
	}
	payload := struct {
		AccountID string          `json:"account_id"`
		Flags     []canonicalItem `json:"flags"`
	}{
		AccountID: accountID,
		Flags:     items,
	}
	raw, err := json.Marshal(payload, json.Deterministic(true))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return `W/"` + hex.EncodeToString(sum[:])[:32] + `"`
}

// EvaluateAll evaluates every feature flag for acc and returns a deterministic ETag
// excluding EvaluatedAt so unchanged responses return 304 Not Modified.
func (s *Service) EvaluateAll(ctx context.Context, acc *auth.Account, clientVersion string) (*rest.FlagsResponse, string, error) {
	defs, err := s.loadDefinitions(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("load feature flags: %w", err)
	}
	var accountID, discordUserID, bucketSeed string
	var overrides []Override
	if acc != nil {
		accountID = acc.ID
		bucketSeed = acc.BucketSeed
		discordUserID, overrides, err = s.loadOverridesForAccount(ctx, accountID)
		if err != nil {
			return nil, "", err
		}
	}

	now := s.now().UTC()
	evaluated := make(map[string]rest.EvaluatedFlag, len(defs))
	for _, f := range defs {
		evaluated[f.Key] = EvaluateFlagWithTargets(f, overrides, accountID, discordUserID, bucketSeed, clientVersion, now)
	}

	resp := &rest.FlagsResponse{
		AccountID:   accountID,
		EvaluatedAt: now,
		Flags:       evaluated,
	}
	return resp, computeFlagsETag(accountID, evaluated), nil
}

// EvaluateOne evaluates a single flag key for acc (or anonymously if acc is nil).
// Missing flags fail closed as disabled.
func (s *Service) EvaluateOne(ctx context.Context, acc *auth.Account, key, clientVersion string) (rest.EvaluatedFlag, error) {
	defs, err := s.loadDefinitions(ctx)
	if err != nil {
		return rest.EvaluatedFlag{}, fmt.Errorf("load feature flags: %w", err)
	}
	var target *FeatureFlag
	for i := range defs {
		if defs[i].Key == key {
			target = &defs[i]
			break
		}
	}
	if target == nil {
		return rest.EvaluatedFlag{Enabled: false, Variant: "off"}, nil
	}
	var accountID, discordUserID, bucketSeed string
	var overrides []Override
	if acc != nil {
		accountID = acc.ID
		bucketSeed = acc.BucketSeed
		discordUserID, overrides, err = s.loadOverridesForAccount(ctx, accountID)
		if err != nil {
			return rest.EvaluatedFlag{}, err
		}
	}
	return EvaluateFlagWithTargets(*target, overrides, accountID, discordUserID, bucketSeed, clientVersion, s.now().UTC()), nil
}

// GlobalMaxActiveVCRooms returns the single global concurrent active VC room limit
// from proximity_voice.host_enabled's "on" variant definition (independent of caller A/B variant).
func (s *Service) GlobalMaxActiveVCRooms(ctx context.Context) (int64, error) {
	defs, err := s.loadDefinitions(ctx)
	if err != nil {
		return 0, fmt.Errorf("load feature flags: %w", err)
	}
	for i := range defs {
		if defs[i].Key != rest.FlagProximityVoiceHostEnabled {
			continue
		}
		if onDef, ok := defs[i].Variants["on"]; ok {
			return ExtractMaxActiveVCRooms(rest.EvaluatedFlag{
				Enabled: onDef.Enabled,
				Variant: "on",
				Payload: onDef.Payload,
			}, DefaultMaxActiveVCRooms), nil
		}
		break
	}
	return DefaultMaxActiveVCRooms, nil
}

// AcquireActiveVCRoom attempts to reserve or refresh a slot in the global active VC room ZSET.
func (s *Service) AcquireActiveVCRoom(ctx context.Context, roomKey string, maxRooms int64) (bool, error) {
	roomKey = strings.TrimSpace(roomKey)
	if roomKey == "" {
		return false, fmt.Errorf("room_key is required")
	}
	if maxRooms <= 0 {
		maxRooms = DefaultMaxActiveVCRooms
	}
	if s.valkey == nil {
		return true, nil
	}
	now := s.now().UTC()
	return s.valkey.ZAcquireWithLimit(ctx, vcActiveRoomsKey, roomKey, now.Unix(), now.Add(vcActiveRoomTTL).Unix(), maxRooms)
}

// TouchActiveVCRoom extends an existing live active VC room's expiration score in Valkey.
// Returns false if the slot is missing or already expired.
func (s *Service) TouchActiveVCRoom(ctx context.Context, roomKey string) (bool, error) {
	roomKey = strings.TrimSpace(roomKey)
	if roomKey == "" || s.valkey == nil {
		return true, nil
	}
	now := s.now().UTC()
	return s.valkey.ZTouch(ctx, vcActiveRoomsKey, roomKey, now.Unix(), now.Add(vcActiveRoomTTL).Unix())
}

// ReleaseActiveVCRoom removes a room from the active VC room ZSET.
func (s *Service) ReleaseActiveVCRoom(ctx context.Context, roomKey string) error {
	roomKey = strings.TrimSpace(roomKey)
	if roomKey == "" || s.valkey == nil {
		return nil
	}
	return s.valkey.ZRem(ctx, vcActiveRoomsKey, roomKey)
}

// ListFlags returns all feature flag definitions directly from the backing store.
func (s *Service) ListFlags(ctx context.Context) ([]FeatureFlag, error) {
	return s.store.ListFlags(ctx)
}

// GetFlag returns a single feature flag definition directly from the backing store.
func (s *Service) GetFlag(ctx context.Context, key string) (*FeatureFlag, error) {
	return s.store.GetFlag(ctx, key)
}

func isValidFlagKey(key string) bool {
	if key == "" || len(key) > 128 || strings.Contains(key, "/") {
		return false
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// UpsertFlag validates, persists, and immediately invalidates the Valkey cache for flag.
func (s *Service) UpsertFlag(ctx context.Context, flag FeatureFlag) (*FeatureFlag, error) {
	return s.UpsertFlagWithAudit(ctx, flag, nil)
}

// UpsertFlagWithAudit validates, atomically persists flag and auditEntry, and invalidates the Valkey cache.
func (s *Service) UpsertFlagWithAudit(ctx context.Context, flag FeatureFlag, auditEntry *audit.Entry) (*FeatureFlag, error) {
	flag.Key = strings.TrimSpace(flag.Key)
	flag.Salt = strings.TrimSpace(flag.Salt)
	flag.DefaultVariant = strings.TrimSpace(flag.DefaultVariant)
	if !isValidFlagKey(flag.Key) || flag.DefaultVariant == "" || len(flag.Variants) == 0 {
		return nil, ErrInvalidFlag
	}
	if _, ok := flag.Variants[flag.DefaultVariant]; !ok {
		return nil, fmt.Errorf("%w: default_variant %q not found in variants", ErrInvalidFlag, flag.DefaultVariant)
	}
	for _, r := range flag.Rules {
		if r.RolloutBPS < 0 || r.RolloutBPS > 10000 {
			return nil, fmt.Errorf("%w: rollout_bps must be between 0 and 10000", ErrInvalidFlag)
		}
		if len(r.VariantWeights) > 0 {
			total := 0
			for vk, w := range r.VariantWeights {
				if _, ok := flag.Variants[vk]; !ok {
					return nil, fmt.Errorf("%w: rule variant %q not found in variants", ErrInvalidFlag, vk)
				}
				if w < 0 || w > 10000-total {
					return nil, fmt.Errorf("%w: variant_weights must be non-negative and sum to at most 10000", ErrInvalidFlag)
				}
				total += w
			}
		} else if r.Variant != "" {
			if _, ok := flag.Variants[r.Variant]; !ok {
				return nil, fmt.Errorf("%w: rule variant %q not found in variants", ErrInvalidFlag, r.Variant)
			}
		}
	}
	if flag.Salt == "" {
		flag.Salt = flag.Key + "-v1"
	}
	flag.UpdatedAt = s.now().UTC()
	if err := s.store.UpsertFlagWithAudit(ctx, flag, auditEntry); err != nil {
		return nil, err
	}
	if err := s.InvalidateDefinitionsCache(ctx); err != nil {
		slog.WarnContext(ctx, "Failed to invalidate feature flags cache after upsert", "flag_key", flag.Key, "error", err)
	}
	return s.store.GetFlag(ctx, flag.Key)
}

// DeleteFlag removes a feature flag and invalidates the Valkey cache.
func (s *Service) DeleteFlag(ctx context.Context, key string) error {
	return s.DeleteFlagWithAudit(ctx, key, nil)
}

// DeleteFlagWithAudit atomically deletes a flag with auditEntry and invalidates the Valkey cache.
func (s *Service) DeleteFlagWithAudit(ctx context.Context, key string, auditEntry *audit.Entry) error {
	if err := s.store.DeleteFlagWithAudit(ctx, key, auditEntry); err != nil {
		return err
	}
	if err := s.InvalidateDefinitionsCache(ctx); err != nil {
		slog.WarnContext(ctx, "Failed to invalidate feature flags cache after delete", "flag_key", key, "error", err)
	}
	return nil
}

// ListFlagOverrides returns all overrides configured for flagKey.
func (s *Service) ListFlagOverrides(ctx context.Context, flagKey string) ([]Override, error) {
	if _, err := s.store.GetFlag(ctx, flagKey); err != nil {
		return nil, err
	}
	return s.store.ListFlagOverrides(ctx, flagKey)
}

// UpsertOverride validates and stores a target override for an existing flag.
func (s *Service) UpsertOverride(ctx context.Context, ov Override) (*Override, error) {
	return s.UpsertOverrideWithAudit(ctx, ov, nil)
}

func isValidDiscordSnowflake(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// UpsertOverrideWithAudit validates and atomically persists a target override alongside auditEntry.
func (s *Service) UpsertOverrideWithAudit(ctx context.Context, ov Override, auditEntry *audit.Entry) (*Override, error) {
	flag, err := s.store.GetFlag(ctx, ov.FlagKey)
	if err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(ov.TargetID)
	if targetID == "" {
		return nil, fmt.Errorf("%w: target_id is required", ErrInvalidFlag)
	}
	switch ov.TargetType {
	case TargetTypeAccountID:
	case TargetTypeDiscordUserID:
		if !isValidDiscordSnowflake(targetID) {
			return nil, fmt.Errorf("%w: discord_user_id target_id must be a numeric snowflake", ErrInvalidFlag)
		}
	default:
		return nil, fmt.Errorf("%w: target_type must be account_id or discord_user_id", ErrInvalidFlag)
	}
	if _, ok := flag.Variants[ov.Variant]; !ok {
		return nil, fmt.Errorf("%w: override variant %q not found in flag variants", ErrInvalidFlag, ov.Variant)
	}
	ov.TargetID = targetID
	ov.CreatedAt = s.now().UTC()
	if err := s.store.UpsertOverrideWithAudit(ctx, ov, auditEntry); err != nil {
		return nil, err
	}
	overrides, err := s.store.ListFlagOverrides(ctx, ov.FlagKey)
	if err != nil {
		return nil, err
	}
	for i := range overrides {
		if overrides[i].TargetType == ov.TargetType && overrides[i].TargetID == ov.TargetID {
			return &overrides[i], nil
		}
	}
	return &ov, nil
}

// DeleteOverride removes a specific override belonging to flagKey.
func (s *Service) DeleteOverride(ctx context.Context, flagKey, overrideID string) error {
	return s.DeleteOverrideWithAudit(ctx, flagKey, overrideID, nil)
}

// DeleteOverrideWithAudit atomically deletes a specific override alongside auditEntry.
func (s *Service) DeleteOverrideWithAudit(ctx context.Context, flagKey, overrideID string, auditEntry *audit.Entry) error {
	return s.store.DeleteOverrideWithAudit(ctx, flagKey, overrideID, auditEntry)
}
