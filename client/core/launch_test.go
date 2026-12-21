package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/bundled/lobbyutils"
	"github.com/ikafly144/au_mod_installer/v2/client/bundled/profileisolation"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func TestHasBepInExDependency(t *testing.T) {
	assert.False(t, HasBepInExDependency(nil))

	nonBep := []modmgr.ModVersion{
		{ModVersionDetails: model.ModVersionDetails{ModID: "some-mod", VersionID: "1.0.0"}},
	}
	assert.False(t, HasBepInExDependency(nonBep))

	directBep := []modmgr.ModVersion{
		{ModVersionDetails: model.ModVersionDetails{ModID: modmgr.ModIDBepInEx, VersionID: "6.0.0"}},
	}
	assert.True(t, HasBepInExDependency(directBep))

	embeddedBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-embedded-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: modmgr.ModDependencyTypeEmbedded},
				},
			},
		},
	}
	assert.True(t, HasBepInExDependency(embeddedBep))

	whitespaceEmbeddedBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-padded-embedded-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: " Embedded "},
				},
			},
		},
	}
	assert.True(t, HasBepInExDependency(whitespaceEmbeddedBep))

	upperEmbeddedBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-upper-embedded-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: "EMBEDDED"},
				},
			},
		},
	}
	assert.True(t, HasBepInExDependency(upperEmbeddedBep))

	optionalBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-optional-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: modmgr.ModDependencyTypeOptional},
				},
			},
		},
	}
	assert.False(t, HasBepInExDependency(optionalBep))

	paddedOptionalBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-padded-optional-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: " Optional "},
				},
			},
		},
	}
	assert.False(t, HasBepInExDependency(paddedOptionalBep))

	emptyDepTypeBep := []modmgr.ModVersion{
		{
			ModVersionDetails: model.ModVersionDetails{
				ModID:     "mod-with-empty-bep",
				VersionID: "1.0.0",
				Dependencies: []model.ModVersionDependency{
					{ModID: modmgr.ModIDBepInEx, VersionID: "any", DependencyType: ""},
				},
			},
		},
	}
	assert.False(t, HasBepInExDependency(emptyDepTypeBep))
}

func TestBundledFilesForProfile(t *testing.T) {
	dir := t.TempDir()
	lobbyDLL := filepath.Join(dir, "LobbyUtils.dll")
	patcherDLL := filepath.Join(dir, "ProfileIsolationPatcher.dll")
	require.NoError(t, os.WriteFile(lobbyDLL, []byte("lobby-bytes"), 0644))
	require.NoError(t, os.WriteFile(patcherDLL, []byte("patcher-bytes"), 0644))

	t.Setenv(lobbyutils.EnvOverridePath, lobbyDLL)
	t.Setenv(profileisolation.EnvOverridePath, patcherDLL)

	app := &App{}
	bepVersions := []modmgr.ModVersion{
		{ModVersionDetails: model.ModVersionDetails{ModID: modmgr.ModIDBepInEx, VersionID: "6.0.0"}},
	}

	t.Run("vanilla profile disables both bundled files", func(t *testing.T) {
		var prof profile.Profile
		prof.SetLobbyUtilsEnabled(false)
		files, err := app.bundledFilesForProfile(prof, nil)
		require.NoError(t, err)
		require.Len(t, files, 2)
		assert.Equal(t, lobbyutils.PluginRelPath, files[0].RelPath)
		assert.True(t, files[0].Disabled)
		assert.Equal(t, profileisolation.PatcherRelPath, files[1].RelPath)
		assert.True(t, files[1].Disabled)
	})

	t.Run("BepInEx profile with LobbyUtils OFF disables LobbyUtils and bundles ProfileIsolationPatcher", func(t *testing.T) {
		var prof profile.Profile
		prof.SetLobbyUtilsEnabled(false)
		files, err := app.bundledFilesForProfile(prof, bepVersions)
		require.NoError(t, err)
		require.Len(t, files, 2)
		assert.Equal(t, lobbyutils.PluginRelPath, files[0].RelPath)
		assert.True(t, files[0].Disabled)
		assert.Equal(t, profileisolation.PatcherRelPath, files[1].RelPath)
		assert.False(t, files[1].Disabled)
		assert.Equal(t, []byte("patcher-bytes"), files[1].Data)
	})

	t.Run("BepInEx profile with LobbyUtils ON bundles both DLLs", func(t *testing.T) {
		var prof profile.Profile
		prof.SetLobbyUtilsEnabled(true)
		files, err := app.bundledFilesForProfile(prof, bepVersions)
		require.NoError(t, err)
		require.Len(t, files, 2)
		assert.Equal(t, lobbyutils.PluginRelPath, files[0].RelPath)
		assert.False(t, files[0].Disabled)
		assert.Equal(t, []byte("lobby-bytes"), files[0].Data)
		assert.Equal(t, profileisolation.PatcherRelPath, files[1].RelPath)
		assert.False(t, files[1].Disabled)
		assert.Equal(t, []byte("patcher-bytes"), files[1].Data)
	})
}
