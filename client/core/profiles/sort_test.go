package profiles

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func TestNormalizeSortModeAndDefaultDirection(t *testing.T) {
	assert.Equal(t, SortModeName, NormalizeSortMode(""))
	assert.Equal(t, SortModeName, NormalizeSortMode("unknown"))
	assert.Equal(t, SortModeName, NormalizeSortMode(SortModeName))
	assert.Equal(t, SortModePlaytime, NormalizeSortMode(SortModePlaytime))
	assert.Equal(t, SortModeRecent, NormalizeSortMode(SortModeRecent))

	assert.False(t, DefaultSortDescending(SortModeName))
	assert.False(t, DefaultSortDescending("unknown"))
	assert.True(t, DefaultSortDescending(SortModePlaytime))
	assert.True(t, DefaultSortDescending(SortModeRecent))
}

func TestSortProfiles(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	makeFixtures := func() []profile.Profile {
		return []profile.Profile{
			{Name: "charlie", PlayDurationNS: 100, LastLaunchedAt: t2},
			{Name: "Alpha", PlayDurationNS: 300, LastLaunchedAt: t1},
			{Name: "bravo", PlayDurationNS: 100, LastLaunchedAt: t3},
		}
	}

	names := func(items []profile.Profile) []string {
		out := make([]string, len(items))
		for i, p := range items {
			out[i] = p.Name
		}
		return out
	}

	items := makeFixtures()
	Sort(items, SortModeName, false)
	assert.Equal(t, []string{"Alpha", "bravo", "charlie"}, names(items))

	items = makeFixtures()
	Sort(items, SortModeName, true)
	assert.Equal(t, []string{"charlie", "bravo", "Alpha"}, names(items))

	items = makeFixtures()
	Sort(items, SortModePlaytime, true)
	assert.Equal(t, []string{"Alpha", "charlie", "bravo"}, names(items))

	items = makeFixtures()
	Sort(items, SortModePlaytime, false)
	assert.Equal(t, []string{"bravo", "charlie", "Alpha"}, names(items))

	items = makeFixtures()
	Sort(items, SortModeRecent, true)
	assert.Equal(t, []string{"bravo", "charlie", "Alpha"}, names(items))

	items = makeFixtures()
	Sort(items, SortModeRecent, false)
	assert.Equal(t, []string{"Alpha", "charlie", "bravo"}, names(items))

	// Unknown mode falls back to name sorting.
	items = makeFixtures()
	Sort(items, "invalid", false)
	assert.Equal(t, []string{"Alpha", "bravo", "charlie"}, names(items))
}

func TestSortStabilityOnFullTie(t *testing.T) {
	items := []profile.Profile{
		{Name: "Same", Description: "first"},
		{Name: "same", Description: "second"},
	}
	Sort(items, SortModeName, false)
	assert.Equal(t, "first", items[0].Description)
	assert.Equal(t, "second", items[1].Description)
}
