package audit

import (
	"context"
	"testing"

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
