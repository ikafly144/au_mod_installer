package versioning

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeLauncherVersion(t *testing.T) {
	assert.Equal(t, "", NormalizeLauncherVersion(""))
	assert.Equal(t, "", NormalizeLauncherVersion("   "))
	assert.Equal(t, "", NormalizeLauncherVersion("(devel)"))
	assert.Equal(t, "", NormalizeLauncherVersion(" (DEVEL) "))
	assert.Equal(t, "", NormalizeLauncherVersion("unknown"))
	assert.Equal(t, "", NormalizeLauncherVersion("Unknown"))
	assert.Equal(t, "v1.6.0", NormalizeLauncherVersion("  v1.6.0  "))
	assert.True(t, IsDevLauncherVersion("(devel)"))
	assert.False(t, IsDevLauncherVersion("v1.6.0"))
}

func TestCheckLauncherVersionMatch(t *testing.T) {
	cases := []struct {
		name      string
		room      string
		local     string
		wantMatch bool
		wantRoom  string
		wantLocal string
	}{
		{
			name:      "exact match",
			room:      "v1.6.0",
			local:     "v1.6.0",
			wantMatch: true,
			wantRoom:  "v1.6.0",
			wantLocal: "v1.6.0",
		},
		{
			name:      "whitespace trimmed match",
			room:      " v1.6.0 ",
			local:     "v1.6.0\n",
			wantMatch: true,
			wantRoom:  "v1.6.0",
			wantLocal: "v1.6.0",
		},
		{
			name:      "patch mismatch",
			room:      "v1.6.0",
			local:     "v1.6.1",
			wantMatch: false,
			wantRoom:  "v1.6.0",
			wantLocal: "v1.6.1",
		},
		{
			name:      "snapshot pseudo-version match",
			room:      "v1.6.0-0.20261220000000-abcdef123456",
			local:     "v1.6.0-0.20261220000000-abcdef123456",
			wantMatch: true,
			wantRoom:  "v1.6.0-0.20261220000000-abcdef123456",
			wantLocal: "v1.6.0-0.20261220000000-abcdef123456",
		},
		{
			name:      "snapshot pseudo-version mismatch",
			room:      "v1.6.0-0.20261220000000-abcdef123456",
			local:     "v1.6.0-0.20261220000000-654321fedcba",
			wantMatch: false,
			wantRoom:  "v1.6.0-0.20261220000000-abcdef123456",
			wantLocal: "v1.6.0-0.20261220000000-654321fedcba",
		},
		{
			name:      "legacy host rejected",
			room:      "",
			local:     "v1.6.0",
			wantMatch: false,
			wantRoom:  "",
			wantLocal: "v1.6.0",
		},
		{
			name:      "legacy host unknown rejected",
			room:      "unknown",
			local:     "v1.6.0",
			wantMatch: false,
			wantRoom:  "",
			wantLocal: "v1.6.0",
		},
		{
			name:      "local devel skips verification against versioned room",
			room:      "v1.6.0",
			local:     "(devel)",
			wantMatch: true,
			wantRoom:  "v1.6.0",
			wantLocal: "",
		},
		{
			name:      "local unknown skips verification against empty room",
			room:      "",
			local:     "unknown",
			wantMatch: true,
			wantRoom:  "",
			wantLocal: "",
		},
		{
			name:      "local empty skips verification",
			room:      "v1.6.0",
			local:     "",
			wantMatch: true,
			wantRoom:  "v1.6.0",
			wantLocal: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			matched, normRoom, normLocal := CheckLauncherVersionMatch(tc.room, tc.local)
			assert.Equal(t, tc.wantMatch, matched)
			assert.Equal(t, tc.wantRoom, normRoom)
			assert.Equal(t, tc.wantLocal, normLocal)
		})
	}
}
