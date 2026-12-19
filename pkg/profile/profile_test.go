package profile

import (
	"os"
	"testing"
	"time"

	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/common/rest/model"
	"github.com/ikafly144/au_mod_installer/pkg/modmgr"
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

	t.Run("compares explicit LobbyUtils toggle", func(t *testing.T) {
		tr := true
		fa := false
		localOff := p.Clone()
		localOff.SetLobbyUtilsEnabled(false)
		sharedOn := SharedProfile{
			ID:          id,
			ModVersions: map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
			LobbyUtils:  &tr,
		}
		sharedOff := SharedProfile{
			ID:          id,
			ModVersions: map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
			LobbyUtils:  &fa,
		}
		sharedNil := SharedProfile{
			ID:          id,
			ModVersions: map[string]string{"mod-a": "1.0.0", "mod-b": "2.0.0"},
		}
		assert.False(t, localOff.MatchesShared(sharedOn))
		assert.True(t, localOff.MatchesShared(sharedOff))
		assert.True(t, localOff.MatchesShared(sharedNil))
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

	// Clone deep-copies LobbyUtils pointer
	cloned := modded.Clone()
	cloned.SetLobbyUtilsEnabled(true)
	assert.False(t, modded.IsLobbyUtilsEnabled())
	assert.True(t, cloned.IsLobbyUtilsEnabled())

	// Legacy lobby-utils entry enables toggle and gets removed by NormalizeBundledMods
	legacy := &Profile{
		ID: uuid.New(),
		ModVersions: map[string]modmgr.ModVersion{
			modmgr.ModIDLobbyUtils: {ModVersionDetails: model.ModVersionDetails{ModID: modmgr.ModIDLobbyUtils, VersionID: "v1.5.2"}},
		},
	}
	assert.True(t, legacy.IsLobbyUtilsEnabled())
	shared := legacy.MakeShared()
	assert.NotContains(t, shared.ModVersions, modmgr.ModIDLobbyUtils)
	require.NotNil(t, shared.LobbyUtils)
	assert.True(t, *shared.LobbyUtils)

	assert.True(t, legacy.NormalizeBundledMods())
	assert.NotContains(t, legacy.ModVersions, modmgr.ModIDLobbyUtils)
	assert.True(t, legacy.IsLobbyUtilsEnabled())
	assert.False(t, legacy.NormalizeBundledMods())
}
