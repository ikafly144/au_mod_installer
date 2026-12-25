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

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

const (
	flagsCacheKey    = "flags:definitions"
	flagsCacheTTL    = 60 * time.Second
	vcActiveRoomsKey = "vc:active_rooms"
	vcActiveRoomTTL  = 120 * time.Second
)

// Service evaluates feature flags with Valkey caching and tracks active VC room capacity.
type Service struct {
	store  Store
	valkey valkey.Store
	now    func() time.Time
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
	var accountID, bucketSeed string
	var overrides []Override
	if acc != nil {
		accountID = acc.ID
		bucketSeed = acc.BucketSeed
		overrides, err = s.store.ListAccountOverrides(ctx, accountID)
		if err != nil {
			return nil, "", fmt.Errorf("load account flag overrides: %w", err)
		}
	}

	now := s.now().UTC()
	evaluated := make(map[string]rest.EvaluatedFlag, len(defs))
	for _, f := range defs {
		evaluated[f.Key] = EvaluateFlag(f, overrides, accountID, bucketSeed, clientVersion, now)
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
	var accountID, bucketSeed string
	var overrides []Override
	if acc != nil {
		accountID = acc.ID
		bucketSeed = acc.BucketSeed
		overrides, err = s.store.ListAccountOverrides(ctx, accountID)
		if err != nil {
			return rest.EvaluatedFlag{}, fmt.Errorf("load account flag overrides: %w", err)
		}
	}
	return EvaluateFlag(*target, overrides, accountID, bucketSeed, clientVersion, s.now().UTC()), nil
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
