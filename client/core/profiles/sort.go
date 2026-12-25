package profiles

import (
	"sort"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

const (
	// SortModeName sorts profiles alphabetically by name (case-insensitive).
	SortModeName = "name"
	// SortModePlaytime sorts profiles by cumulative play duration.
	SortModePlaytime = "playtime"
	// SortModeRecent sorts profiles by last launch timestamp.
	SortModeRecent = "recent"
)

// NormalizeSortMode returns a supported sort mode, defaulting to SortModeName.
func NormalizeSortMode(mode string) string {
	switch mode {
	case SortModePlaytime, SortModeRecent, SortModeName:
		return mode
	default:
		return SortModeName
	}
}

// DefaultSortDescending reports the default sort direction for mode.
func DefaultSortDescending(mode string) bool {
	switch mode {
	case SortModePlaytime, SortModeRecent:
		return true
	default:
		return false
	}
}

// Compare compares two profiles using the given sort mode, breaking ties by name.
func Compare(a, b profile.Profile, mode string) int {
	nameCmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	switch mode {
	case SortModePlaytime:
		if a.PlayDurationNS < b.PlayDurationNS {
			return -1
		}
		if a.PlayDurationNS > b.PlayDurationNS {
			return 1
		}
		return nameCmp
	case SortModeRecent:
		if a.LastLaunchedAt.Before(b.LastLaunchedAt) {
			return -1
		}
		if a.LastLaunchedAt.After(b.LastLaunchedAt) {
			return 1
		}
		return nameCmp
	default:
		return nameCmp
	}
}

// Sort stably sorts items in place by mode and direction.
func Sort(items []profile.Profile, mode string, descending bool) {
	normalized := NormalizeSortMode(mode)
	sort.SliceStable(items, func(i, j int) bool {
		cmp := Compare(items[i], items[j], normalized)
		if cmp == 0 {
			return false
		}
		if descending {
			return cmp > 0
		}
		return cmp < 0
	})
}
