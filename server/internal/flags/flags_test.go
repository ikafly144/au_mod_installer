package flags

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/auth"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/valkey"
)

func TestEvaluateFlag_DeterministicBucketAndMonotonicRollout(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	flag := FeatureFlag{
		Key:            "exp.test",
		Enabled:        true,
		Salt:           "salt-v1",
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
			"on":  {Enabled: true},
		},
	}

	// Same bucket_seed always hashes to the exact same bucket.
	b1 := Bucket("salt-v1", "seed-abc")
	b2 := Bucket("salt-v1", "seed-abc")
	assert.Equal(t, b1, b2)
	assert.Less(t, b1, uint16(10000))

	// Increasing rollout_bps is strictly monotonic: once enabled, staying enabled.
	enabledAtPrev := make(map[string]bool)
	var prevCount int
	for _, bps := range []int{0, 1000, 2500, 5000, 7500, 10000} {
		flag.Rules = []FlagRule{{RolloutBPS: bps, Variant: "on"}}
		count := 0
		for i := range 200 {
			seed := fmt.Sprintf("user-%03d", i)
			ev := EvaluateFlag(flag, nil, seed, seed, "v2.0.0", now)
			if enabledAtPrev[seed] {
				assert.True(t, ev.Enabled, "seed %s must remain enabled at bps=%d", seed, bps)
			}
			if ev.Enabled {
				enabledAtPrev[seed] = true
				count++
			}
		}
		assert.GreaterOrEqual(t, count, prevCount)
		prevCount = count
	}
	assert.Equal(t, 200, prevCount)
}

func TestEvaluateFlag_PrecedenceAndRules(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	flag := FeatureFlag{
		Key:            rest.FlagProximityVoiceHostEnabled,
		Enabled:        false,
		Salt:           "pv-host-v1",
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
			"on":  {Enabled: true, Payload: map[string]any{"max_active_vc_rooms": float64(42)}},
			"b":   {Enabled: true, Payload: map[string]any{"variant_label": "beta"}},
		},
		Rules: []FlagRule{
			{RolloutBPS: 10000, Variant: "on", MinClientVersion: "v2.1.0"},
		},
	}

	activeOv := []Override{{
		FlagKey:    flag.Key,
		TargetType: TargetTypeAccountID,
		TargetID:   "acc-1",
		Variant:    "on",
		ExpiresAt:  &future,
	}}
	expiredOv := []Override{{
		FlagKey:    flag.Key,
		TargetType: TargetTypeAccountID,
		TargetID:   "acc-1",
		Variant:    "on",
		ExpiresAt:  &past,
	}}

	// 1. Global kill switch beats active override and 100% rollout rule.
	ev := EvaluateFlag(flag, activeOv, "acc-1", "seed-1", "v2.5.0", now)
	assert.False(t, ev.Enabled)
	assert.Equal(t, "off", ev.Variant)

	// 2. When flag is enabled, active override beats min_client_version rule.
	flag.Enabled = true
	ev = EvaluateFlag(flag, activeOv, "acc-1", "seed-1", "v2.0.0", now)
	assert.True(t, ev.Enabled)
	assert.Equal(t, "on", ev.Variant)
	assert.Equal(t, int64(42), ExtractMaxActiveVCRooms(ev, 50))

	// 3. Expired override is ignored; min_client_version gates rule.
	ev = EvaluateFlag(flag, expiredOv, "acc-1", "seed-1", "v2.0.0", now)
	assert.False(t, ev.Enabled)
	ev = EvaluateFlag(flag, expiredOv, "acc-1", "seed-1", "v2.1.0", now)
	assert.True(t, ev.Enabled)

	// 4. Variant weights A/B split selects deterministically.
	flag.Rules = []FlagRule{{VariantWeights: map[string]int{"on": 5000, "b": 5000}}}
	evAB := EvaluateFlag(flag, nil, "acc-2", "seed-2", "v2.0.0", now)
	assert.True(t, evAB.Enabled)
	assert.Contains(t, []string{"on", "b"}, evAB.Variant)
	assert.Equal(t, evAB, EvaluateFlag(flag, nil, "acc-2", "seed-2", "v2.0.0", now))
}

func TestService_CacheETagAndActiveVCRooms(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	store.SeedDefaults()
	vk := valkey.NewMemoryStore()
	vk.SetClock(func() time.Time { return now })

	svc := NewService(store, vk)
	svc.now = func() time.Time { return now }

	acc := &auth.Account{ID: "acc-cache", Role: auth.RoleUser, Status: auth.StatusActive, BucketSeed: "seed-c"}

	resp1, etag1, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
	require.NoError(t, err)
	assert.False(t, resp1.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)
	assert.True(t, resp1.Flags[rest.FlagProximityVoiceGuestJoinEnabled].Enabled)
	assert.NotEmpty(t, etag1)

	// ETag stays identical even as EvaluatedAt advances.
	now = now.Add(5 * time.Minute)
	_, etag2, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
	require.NoError(t, err)
	assert.Equal(t, etag1, etag2)

	// Updating store without invalidating cache returns stale cached definition.
	f, err := store.GetFlag(ctx, rest.FlagProximityVoiceHostEnabled)
	require.NoError(t, err)
	f.Enabled = true
	f.Rules = []FlagRule{{RolloutBPS: 10000, Variant: "on"}}
	require.NoError(t, store.UpsertFlag(ctx, *f))

	staleResp, staleETag, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
	require.NoError(t, err)
	assert.False(t, staleResp.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)
	assert.Equal(t, etag1, staleETag)

	// Invalidating cache immediately exposes the updated definition and changes ETag.
	require.NoError(t, svc.InvalidateDefinitionsCache(ctx))
	freshResp, freshETag, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
	require.NoError(t, err)
	assert.True(t, freshResp.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)
	assert.NotEqual(t, etag1, freshETag)

	// Valkey ZSET active VC rooms capacity enforcement.
	ok, err := svc.AcquireActiveVCRoom(ctx, "room-1", 1)
	require.NoError(t, err)
	assert.True(t, ok)

	// Same room can refresh while at capacity.
	ok, err = svc.AcquireActiveVCRoom(ctx, "room-1", 1)
	require.NoError(t, err)
	assert.True(t, ok)

	// Second room rejected while capacity=1 is full.
	ok, err = svc.AcquireActiveVCRoom(ctx, "room-2", 1)
	require.NoError(t, err)
	assert.False(t, ok)

	// Touch keeps room-1 alive; releasing frees slot for room-2.
	touched, err := svc.TouchActiveVCRoom(ctx, "room-1")
	require.NoError(t, err)
	assert.True(t, touched)
	require.NoError(t, svc.ReleaseActiveVCRoom(ctx, "room-1"))
	touched, err = svc.TouchActiveVCRoom(ctx, "room-1")
	require.NoError(t, err)
	assert.False(t, touched)
	ok, err = svc.AcquireActiveVCRoom(ctx, "room-2", 1)
	require.NoError(t, err)
	assert.True(t, ok)

	// GlobalMaxActiveVCRooms reads the single global cap from the "on" variant regardless of A/B variant payloads.
	hostFlag, err := store.GetFlag(ctx, rest.FlagProximityVoiceHostEnabled)
	require.NoError(t, err)
	hostFlag.Variants["on"] = VariantDefinition{Enabled: true, Payload: map[string]any{"max_active_vc_rooms": float64(7)}}
	hostFlag.Variants["canary"] = VariantDefinition{Enabled: true, Payload: map[string]any{"max_active_vc_rooms": float64(99)}}
	require.NoError(t, store.UpsertFlag(ctx, *hostFlag))
	require.NoError(t, svc.InvalidateDefinitionsCache(ctx))

	globalMax, err := svc.GlobalMaxActiveVCRooms(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), globalMax)

	// Deterministic ETag stays stable across repeated evaluations with multi-key payloads.
	hostFlag.Variants["on"] = VariantDefinition{
		Enabled: true,
		Payload: map[string]any{"z_key": 1, "a_key": 2, "m_key": 3, "max_active_vc_rooms": float64(7)},
	}
	require.NoError(t, store.UpsertFlag(ctx, *hostFlag))
	require.NoError(t, svc.InvalidateDefinitionsCache(ctx))
	_, detETag1, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
	require.NoError(t, err)
	for range 20 {
		_, detETagN, err := svc.EvaluateAll(ctx, acc, "v2.0.0")
		require.NoError(t, err)
		assert.Equal(t, detETag1, detETagN)
	}
}

func TestService_UpsertFlagValidation(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	store.SeedDefaults()
	svc := NewService(store, valkey.NewMemoryStore())

	// Overflowing variant_weights must be rejected without integer overflow.
	_, err := svc.UpsertFlag(ctx, FeatureFlag{
		Key:            "exp.overflow",
		Enabled:        true,
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
			"on":  {Enabled: true},
		},
		Rules: []FlagRule{{
			VariantWeights: map[string]int{
				"off": 9223372036854775807,
				"on":  1,
			},
		}},
	})
	assert.ErrorIs(t, err, ErrInvalidFlag)

	// Removing a variant referenced by an existing override must be rejected.
	_, err = svc.UpsertFlag(ctx, FeatureFlag{
		Key:            "exp.ov",
		Enabled:        true,
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off":  {Enabled: false},
			"beta": {Enabled: true},
		},
	})
	require.NoError(t, err)
	_, err = svc.UpsertOverride(ctx, Override{
		FlagKey:    "exp.ov",
		TargetType: TargetTypeAccountID,
		TargetID:   "acc-1",
		Variant:    "beta",
	})
	require.NoError(t, err)

	_, err = svc.UpsertFlag(ctx, FeatureFlag{
		Key:            "exp.ov",
		Enabled:        true,
		DefaultVariant: "off",
		Variants: map[string]VariantDefinition{
			"off": {Enabled: false},
		},
	})
	assert.ErrorIs(t, err, ErrInvalidFlag)
}

type staticDiscordLookup map[string]string

func (m staticDiscordLookup) GetDiscordUserID(_ context.Context, accountID string) (string, bool, error) {
	id, ok := m[accountID]
	return id, ok, nil
}

func TestDiscordUserIDOverridePrecedenceAndLookup(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	store := NewMemoryStore()
	store.SeedDefaults()
	svc := NewService(store, valkey.NewMemoryStore())
	svc.now = func() time.Time { return now }

	// Validate snowflake constraint on UpsertOverride.
	_, err := svc.UpsertOverride(ctx, Override{
		FlagKey:    rest.FlagProximityVoiceHostEnabled,
		TargetType: TargetTypeDiscordUserID,
		TargetID:   "not-a-snowflake",
		Variant:    "on",
	})
	assert.ErrorIs(t, err, ErrInvalidFlag)

	_, err = svc.UpsertOverride(ctx, Override{
		FlagKey:    rest.FlagProximityVoiceHostEnabled,
		TargetType: TargetTypeDiscordUserID,
		TargetID:   "123456789012345678",
		Variant:    "on",
		ExpiresAt:  &future,
	})
	require.NoError(t, err)

	// Enable flag globally with default off.
	f, err := store.GetFlag(ctx, rest.FlagProximityVoiceHostEnabled)
	require.NoError(t, err)
	f.Enabled = true
	require.NoError(t, store.UpsertFlag(ctx, *f))
	require.NoError(t, svc.InvalidateDefinitionsCache(ctx))

	acc := &auth.Account{ID: "acc-d1", Role: auth.RoleUser, Status: auth.StatusActive, BucketSeed: "seed-d1"}

	// Before linking Discord, override does not apply.
	beforeResp, beforeETag, err := svc.EvaluateAll(ctx, acc, "v2.1.0")
	require.NoError(t, err)
	assert.False(t, beforeResp.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)

	// After linking Discord, discord_user_id override enables flag and changes ETag.
	svc.SetDiscordIdentityLookup(staticDiscordLookup{"acc-d1": "123456789012345678"})
	afterResp, afterETag, err := svc.EvaluateAll(ctx, acc, "v2.1.0")
	require.NoError(t, err)
	assert.True(t, afterResp.Flags[rest.FlagProximityVoiceHostEnabled].Enabled)
	assert.NotEqual(t, beforeETag, afterETag)

	// EvaluateOne matches EvaluateAll.
	evOne, err := svc.EvaluateOne(ctx, acc, rest.FlagProximityVoiceHostEnabled, "v2.1.0")
	require.NoError(t, err)
	assert.True(t, evOne.Enabled)

	// account_id override takes precedence over discord_user_id override.
	_, err = svc.UpsertOverride(ctx, Override{
		FlagKey:    rest.FlagProximityVoiceHostEnabled,
		TargetType: TargetTypeAccountID,
		TargetID:   "acc-d1",
		Variant:    "off",
	})
	require.NoError(t, err)
	evAccWins, err := svc.EvaluateOne(ctx, acc, rest.FlagProximityVoiceHostEnabled, "v2.1.0")
	require.NoError(t, err)
	assert.False(t, evAccWins.Enabled)

	// Global kill switch beats discord_user_id override.
	f.Enabled = false
	require.NoError(t, store.UpsertFlag(ctx, *f))
	require.NoError(t, svc.InvalidateDefinitionsCache(ctx))
	evKill := EvaluateFlagWithTargets(*f, []Override{{
		FlagKey:    f.Key,
		TargetType: TargetTypeDiscordUserID,
		TargetID:   "123456789012345678",
		Variant:    "on",
		ExpiresAt:  &future,
	}}, "acc-d2", "123456789012345678", "seed-d2", "v2.1.0", now)
	assert.False(t, evKill.Enabled)

	// Expired discord_user_id override is ignored.
	f.Enabled = true
	evExp := EvaluateFlagWithTargets(*f, []Override{{
		FlagKey:    f.Key,
		TargetType: TargetTypeDiscordUserID,
		TargetID:   "123456789012345678",
		Variant:    "on",
		ExpiresAt:  &past,
	}}, "acc-d2", "123456789012345678", "seed-d2", "v2.1.0", now)
	assert.False(t, evExp.Enabled)
}
