package audit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryStore_RecordAndList(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	require.NoError(t, store.Record(ctx, Entry{
		ActorType:  "system",
		Action:     "admin.bootstrap",
		TargetType: "account",
		TargetID:   "acc-1",
		Diff:       map[string]any{"role": "admin"},
	}))
	require.NoError(t, store.Record(ctx, Entry{
		ActorType:  "api_key",
		Action:     "flag.update",
		TargetType: "feature_flag",
		TargetID:   "proximity_voice.host_enabled",
	}))

	all, err := store.List(ctx, ListFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "flag.update", all[0].Action)
	assert.Equal(t, "admin.bootstrap", all[1].Action)
	assert.NotEmpty(t, all[0].ID)

	filtered, err := store.List(ctx, ListFilter{Action: "admin.bootstrap"})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "acc-1", filtered[0].TargetID)
}

func TestMemoryStore_ImmutabilityAndOrdering(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()

	actor := "acc-original"
	diff := map[string]any{
		"nested": map[string]any{
			"role": "admin",
		},
		"items": []any{
			map[string]any{"k": "v1"},
		},
	}

	newer := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Minute)

	// Record newer first, then older, to verify sorting matches SQLStore (created_at DESC, id DESC).
	require.NoError(t, store.Record(ctx, Entry{
		ID:             "id-a",
		ActorAccountID: &actor,
		ActorType:      "user",
		Action:         "flag.update",
		TargetType:     "feature_flag",
		TargetID:       "f1",
		Diff:           diff,
		CreatedAt:      newer,
	}))
	require.NoError(t, store.Record(ctx, Entry{
		ID:         "id-b",
		ActorType:  "user",
		Action:     "flag.update",
		TargetType: "feature_flag",
		TargetID:   "f1",
		CreatedAt:  newer,
	}))
	require.NoError(t, store.Record(ctx, Entry{
		ID:         "id-c",
		ActorType:  "user",
		Action:     "flag.update",
		TargetType: "feature_flag",
		TargetID:   "f1",
		CreatedAt:  older,
	}))

	// Mutate caller inputs after Record.
	actor = "acc-mutated"
	diff["nested"].(map[string]any)["role"] = "tampered"
	diff["items"].([]any)[0].(map[string]any)["k"] = "tampered"

	top, err := store.List(ctx, ListFilter{Limit: 1})
	require.NoError(t, err)
	require.Len(t, top, 1)
	assert.Equal(t, "id-b", top[0].ID)

	all, err := store.List(ctx, ListFilter{Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "id-b", all[0].ID)
	assert.Equal(t, "id-a", all[1].ID)
	assert.Equal(t, "id-c", all[2].ID)
	require.NotNil(t, all[1].ActorAccountID)
	assert.Equal(t, "acc-original", *all[1].ActorAccountID)
	assert.Equal(t, "admin", all[1].Diff["nested"].(map[string]any)["role"])
	assert.Equal(t, "v1", all[1].Diff["items"].([]any)[0].(map[string]any)["k"])

	// Mutate returned entry from List and verify stored entry remains unchanged.
	*all[1].ActorAccountID = "acc-list-mutated"
	all[1].Diff["nested"].(map[string]any)["role"] = "list-tampered"
	all[1].Diff["items"].([]any)[0].(map[string]any)["k"] = "list-tampered"

	recheck, err := store.List(ctx, ListFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, "acc-original", *recheck[1].ActorAccountID)
	assert.Equal(t, "admin", recheck[1].Diff["nested"].(map[string]any)["role"])
	assert.Equal(t, "v1", recheck[1].Diff["items"].([]any)[0].(map[string]any)["k"])

	// Compound (Before, BeforeID) cursor pages cleanly across equal timestamps.
	page1, err := store.List(ctx, ListFilter{Limit: 1})
	require.NoError(t, err)
	require.Len(t, page1, 1)
	assert.Equal(t, "id-b", page1[0].ID)

	page2, err := store.List(ctx, ListFilter{Before: &page1[0].CreatedAt, BeforeID: page1[0].ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.Equal(t, "id-a", page2[0].ID)

	page3, err := store.List(ctx, ListFilter{Before: &page2[0].CreatedAt, BeforeID: page2[0].ID, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page3, 1)
	assert.Equal(t, "id-c", page3[0].ID)
}
