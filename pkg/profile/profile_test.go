package profile

import (
	"encoding/json/v2"
	"os"
	"testing"
	"time"

	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

func TestProfileManager_AddAndGet(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "profile_test_*")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)

	manager, err := NewManager(tempDir)
	require.NoError(t, err)

	profileID := uuid.New()
	modID := "test-mod"
	versionID := "v1.0.0"

	p := Profile{
		ID:        profileID,
		Name:      "Test Profile",
		UpdatedAt: time.Now(),
	}
	p.AddModVersion(modmgr.ModVersion{
		VersionID: versionID,
		ModID:     modID,
	})

	err = manager.Add(p)
	require.NoError(t, err)

	// Verify it was saved and can be loaded
	loadedProfile, ok := manager.Get(profileID)
	assert.True(t, ok)
	assert.Equal(t, "Test Profile", loadedProfile.Name)
	assert.Equal(t, versionID, loadedProfile.ModVersions[modID].VersionID)

	// Verify persistence
	newManager, err := NewManager(tempDir)
	require.NoError(t, err)
	persistedProfile, ok := newManager.Get(profileID)
	assert.True(t, ok)
	assert.Equal(t, versionID, persistedProfile.ModVersions[modID].VersionID)
}

func TestProfile_VersionTracking(t *testing.T) {
	p := Profile{
		ID:   uuid.New(),
		Name: "Tracking Profile",
	}

	modID := "example-mod"
	v1 := modmgr.ModVersion{
		VersionID: "v1",
		ModID:     modID,
	}
	v2 := modmgr.ModVersion{
		VersionID: "v2",
		ModID:     modID,
	}

	p.AddModVersion(v1)
	assert.Equal(t, "v1", p.ModVersions[modID].VersionID)

	// Updating the version for the same mod
	p.AddModVersion(v2)
	assert.Equal(t, "v2", p.ModVersions[modID].VersionID)
}

func TestProfileManager_IconFileCRUD(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "profile_icon_test_*")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)

	manager, err := NewManager(tempDir)
	require.NoError(t, err)

	id := uuid.New()
	icon := []byte("png-bytes")

	err = manager.SaveIconPNG(id, icon)
	require.NoError(t, err)

	loaded, err := manager.LoadIconPNG(id)
	require.NoError(t, err)
	assert.Equal(t, icon, loaded)

	err = manager.RemoveIcon(id)
	require.NoError(t, err)

	loaded, err = manager.LoadIconPNG(id)
	require.NoError(t, err)
	assert.Nil(t, loaded)
}

func TestProfile_MatchesShared(t *testing.T) {
	id := uuid.New()
	p := &Profile{
		ID: id,
		ModVersions: map[string]modmgr.ModVersion{
			"mod-a": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-a", VersionID: "1.0.0"}},
			"mod-b": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-b", VersionID: "2.0.0"}},
		},
	}

	t.Run("matching shared profile", func(t *testing.T) {
		shared := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
				"mod-b": "2.0.0",
			},
		}
		assert.True(t, p.MatchesShared(shared))
		assert.True(t, p.MatchesSharedModVersions(shared))
	})

	t.Run("different profile ID", func(t *testing.T) {
		shared := SharedProfile{
			ID: uuid.New(),
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
				"mod-b": "2.0.0",
			},
		}
		assert.False(t, p.MatchesShared(shared))
		assert.True(t, p.MatchesSharedModVersions(shared))
	})

	t.Run("different version for existing mod", func(t *testing.T) {
		shared := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
				"mod-b": "2.1.0",
			},
		}
		assert.False(t, p.MatchesShared(shared))
		assert.False(t, p.MatchesSharedModVersions(shared))
	})

	t.Run("missing a mod in shared", func(t *testing.T) {
		shared := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
			},
		}
		assert.False(t, p.MatchesShared(shared))
		assert.False(t, p.MatchesSharedModVersions(shared))
	})

	t.Run("extra mod in shared", func(t *testing.T) {
		shared := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
				"mod-b": "2.0.0",
				"mod-c": "3.0.0",
			},
		}
		assert.False(t, p.MatchesShared(shared))
		assert.False(t, p.MatchesSharedModVersions(shared))
	})

	t.Run("both empty mods", func(t *testing.T) {
		emptyP := &Profile{ID: id}
		shared := SharedProfile{ID: id}
		assert.True(t, emptyP.MatchesShared(shared))
		assert.True(t, emptyP.MatchesSharedModVersions(shared))
	})

	t.Run("ignores legacy lobby-utils on either side", func(t *testing.T) {
		sharedWithLegacy := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a":                "1.0.0",
				"mod-b":                "2.0.0",
				modmgr.ModIDLobbyUtils: "v1.5.2",
			},
		}
		assert.True(t, p.MatchesShared(sharedWithLegacy))

		pWithLegacy := p.Clone()
		pWithLegacy.AddModVersion(modmgr.ModVersion{
			ModVersionDetails: model.ModVersionDetails{ModID: modmgr.ModIDLobbyUtils, VersionID: "v1.5.2"},
		})
		sharedWithoutLegacy := SharedProfile{
			ID: id,
			ModVersions: map[string]string{
				"mod-a": "1.0.0",
				"mod-b": "2.0.0",
			},
		}
		assert.True(t, pWithLegacy.MatchesShared(sharedWithoutLegacy))
	})

	t.Run("compares feature flags for v2 and migrated v1 profiles", func(t *testing.T) {
		localOff := p.Clone()
		localOff.SetLobbyUtilsEnabled(false)
		sharedOn := SharedProfile{
			SchemaVersion: SharedProfileSchemaV2,
			ID:            id,
			ModVersions:   map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
			Features:      []ProfileFeature{FeatureLauncherFeatures},
		}
		sharedOff := SharedProfile{
			SchemaVersion: SharedProfileSchemaV2,
			ID:            id,
			ModVersions:   map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
			Features:      []ProfileFeature{},
		}
		sharedNilLegacy := SharedProfile{
			ID:          id,
			ModVersions: map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
		}
		assert.False(t, localOff.MatchesShared(sharedOn))
		assert.True(t, localOff.MatchesShared(sharedOff))
		assert.True(t, localOff.MatchesShared(sharedNilLegacy))

		localOn := p.Clone()
		localOn.SetLobbyUtilsEnabled(true)
		assert.True(t, localOn.MatchesShared(sharedOn))
		assert.False(t, localOn.MatchesShared(sharedOff))
	})
}

func TestProfile_LobbyUtilsToggleAndNormalize(t *testing.T) {
	// Existing empty profile defaults to false (pure vanilla)
	empty := &Profile{ID: uuid.New()}
	assert.False(t, empty.IsLobbyUtilsEnabled())

	// Existing modded profile defaults to true
	modded := &Profile{
		ID: uuid.New(),
		ModVersions: map[string]modmgr.ModVersion{
			"mod-a": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-a", VersionID: "1.0.0"}},
		},
	}
	assert.True(t, modded.IsLobbyUtilsEnabled())

	// Explicit false overrides modded default
	modded.SetLobbyUtilsEnabled(false)
	assert.False(t, modded.IsLobbyUtilsEnabled())
	require.NotNil(t, modded.Features)
	assert.Empty(t, modded.Features)

	// Clone deep-copies Features slice (preserving nil vs non-nil empty)
	cloned := modded.Clone()
	cloned.SetLobbyUtilsEnabled(true)
	assert.False(t, modded.IsLobbyUtilsEnabled())
	assert.True(t, cloned.IsLobbyUtilsEnabled())
	assert.Nil(t, empty.Clone().Features)
	assert.NotNil(t, modded.Clone().Features)

	// Legacy lobby-utils entry enables toggle and gets removed by NormalizeBundledMods
	legacy := &Profile{
		ID: uuid.New(),
		ModVersions: map[string]modmgr.ModVersion{
			modmgr.ModIDLobbyUtils: {ModVersionDetails: model.ModVersionDetails{ModID: modmgr.ModIDLobbyUtils, VersionID: "v1.5.2"}},
		},
	}
	assert.True(t, legacy.IsLobbyUtilsEnabled())
	shared := legacy.MakeShared()
	assert.Equal(t, SharedProfileSchemaV2, shared.SchemaVersion)
	assert.NotContains(t, shared.ModVersions, modmgr.ModIDLobbyUtils)
	assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures}, shared.Features)
	assert.True(t, shared.IsLobbyUtilsEnabled())

	assert.True(t, legacy.NormalizeBundledMods())
	assert.NotContains(t, legacy.ModVersions, modmgr.ModIDLobbyUtils)
	assert.True(t, legacy.IsLobbyUtilsEnabled())
	assert.False(t, legacy.NormalizeBundledMods())
}

func TestProfile_FeaturesJSONRoundTrip(t *testing.T) {
	id := uuid.New()

	t.Run("nil features omitted from JSON", func(t *testing.T) {
		p := Profile{
			ID:   id,
			Name: "Legacy",
			ModVersions: map[string]modmgr.ModVersion{
				"mod-a": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-a", VersionID: "1.0.0"}},
			},
		}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), `"features"`)

		var decoded Profile
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Nil(t, decoded.Features)
		assert.True(t, decoded.IsLobbyUtilsEnabled())
	})

	t.Run("explicit empty features preserved as disabled", func(t *testing.T) {
		p := Profile{
			ID:   id,
			Name: "ExplicitOff",
			ModVersions: map[string]modmgr.ModVersion{
				"mod-a": {ModVersionDetails: model.ModVersionDetails{ModID: "mod-a", VersionID: "1.0.0"}},
			},
		}
		p.SetLobbyUtilsEnabled(false)
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"features":[]`)

		var decoded Profile
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.NotNil(t, decoded.Features)
		assert.Empty(t, decoded.Features)
		assert.False(t, decoded.IsLobbyUtilsEnabled())
	})

	t.Run("enabled feature preserved", func(t *testing.T) {
		p := Profile{ID: id, Name: "Enabled"}
		p.SetLobbyUtilsEnabled(true)
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"features":["launcher_features"]`)

		var decoded Profile
		require.NoError(t, json.Unmarshal(raw, &decoded))
		assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures}, decoded.Features)
		assert.True(t, decoded.IsLobbyUtilsEnabled())
	})
}

func TestDecodeSharedProfile_V1AndV2(t *testing.T) {
	id := uuid.New()

	t.Run("v1 with lobby-utils migrates to feature enabled", func(t *testing.T) {
		raw := []byte(`{"id":"` + id.String() + `","name":"LegacyOn","author":"a","mod_versions":{"mod-a":"1.0.0","lobby-utils":"v1.5.2"}}`)
		sp, err := DecodeSharedProfileV1(raw)
		require.NoError(t, err)
		assert.Equal(t, SharedProfileSchemaV1, sp.SchemaVersion)
		assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures}, sp.Features)
		assert.True(t, sp.IsLobbyUtilsEnabled())
		assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, sp.ModVersions)
	})

	t.Run("v1 without lobby-utils migrates to explicit disabled", func(t *testing.T) {
		raw := []byte(`{"id":"` + id.String() + `","name":"LegacyOff","author":"a","mod_versions":{"mod-a":"1.0.0"}}`)
		sp, err := DecodeSharedProfileV1(raw)
		require.NoError(t, err)
		assert.Equal(t, SharedProfileSchemaV1, sp.SchemaVersion)
		assert.NotNil(t, sp.Features)
		assert.Empty(t, sp.Features)
		assert.False(t, sp.IsLobbyUtilsEnabled())
		assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, sp.ModVersions)
	})

	t.Run("v2 normalizes duplicate and unsorted features", func(t *testing.T) {
		raw := []byte(`{"id":"` + id.String() + `","name":"V2","author":"a","mod_versions":{"mod-a":"1.0.0","lobby-utils":"v1.5.2"},"features":["zeta","launcher_features","zeta","  "]}`)
		sp, err := DecodeSharedProfileV2(raw)
		require.NoError(t, err)
		assert.Equal(t, SharedProfileSchemaV2, sp.SchemaVersion)
		assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures, "zeta"}, sp.Features)
		assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, sp.ModVersions)
		assert.True(t, sp.IsLobbyUtilsEnabled())
	})
}
