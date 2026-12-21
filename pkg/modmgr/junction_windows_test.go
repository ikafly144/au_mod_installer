//go:build windows

package modmgr

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

func TestGameDataJunction_Lifecycle(t *testing.T) {
	base := t.TempDir()
	gameDir1 := filepath.Join(base, "game1")
	gameDir2 := filepath.Join(base, "game2")
	profileDir := filepath.Join(base, "profile")

	data1 := filepath.Join(gameDir1, GameDataDirName)
	data2 := filepath.Join(gameDir2, GameDataDirName)
	require.NoError(t, os.MkdirAll(data1, 0755))
	require.NoError(t, os.MkdirAll(data2, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(data1, "marker.txt"), []byte("game1"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(data2, "marker.txt"), []byte("game2"), 0644))

	// Create junction and read through it
	require.NoError(t, EnsureGameDataJunction(profileDir, gameDir1))
	junctionPath := filepath.Join(profileDir, GameDataDirName)
	got, err := os.ReadFile(filepath.Join(junctionPath, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("game1"), got)

	// Idempotent re-run keeps junction intact
	require.NoError(t, EnsureGameDataJunction(profileDir, gameDir1))
	got, err = os.ReadFile(filepath.Join(junctionPath, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("game1"), got)

	// Empty gamePath is a no-op (SyncProfile preserves existing junction)
	require.NoError(t, EnsureGameDataJunction(profileDir, ""))
	target, err := readJunctionTarget(junctionPath)
	require.NoError(t, err)
	assert.Equal(t, normalizeWindowsPathForCompare(data1), normalizeWindowsPathForCompare(target))

	// Updating gamePath retargets junction without touching game1 contents
	require.NoError(t, EnsureGameDataJunction(profileDir, gameDir2))
	got, err = os.ReadFile(filepath.Join(junctionPath, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("game2"), got)
	orig1, err := os.ReadFile(filepath.Join(data1, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("game1"), orig1)

	// Removing junction leaves target data2 contents completely intact
	require.NoError(t, RemoveGameDataJunction(profileDir))
	_, err = os.Lstat(junctionPath)
	assert.True(t, os.IsNotExist(err))
	orig2, err := os.ReadFile(filepath.Join(data2, "marker.txt"))
	require.NoError(t, err)
	assert.Equal(t, []byte("game2"), orig2)

	// Second remove is a no-op
	require.NoError(t, RemoveGameDataJunction(profileDir))
}

func TestGameDataJunction_RefusesRealDirectory(t *testing.T) {
	base := t.TempDir()
	gameDir := filepath.Join(base, "game")
	profileDir := filepath.Join(base, "profile")

	require.NoError(t, os.MkdirAll(filepath.Join(gameDir, GameDataDirName), 0755))
	realProfileData := filepath.Join(profileDir, GameDataDirName)
	require.NoError(t, os.MkdirAll(realProfileData, 0755))
	sentinel := filepath.Join(realProfileData, "keep.txt")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0644))

	// EnsureGameDataJunction must refuse to replace a real directory
	err := EnsureGameDataJunction(profileDir, gameDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-junction")

	// RemoveGameDataJunction must leave a real directory untouched
	require.NoError(t, RemoveGameDataJunction(profileDir))
	got, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	assert.Equal(t, []byte("keep"), got)
}

func stageModInCache(t *testing.T, cacheDir string, binaryType aumgr.BinaryType, mod ModVersion, contents map[string][]byte) {
	t.Helper()
	hashStr, err := hashModVersion(mod)
	require.NoError(t, err)
	modCacheDir := filepath.Join(cacheDir, string(binaryType), mod.ModID, hashStr)
	require.NoError(t, os.MkdirAll(modCacheDir, 0755))

	for rel, data := range contents {
		fullPath := filepath.Join(modCacheDir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0755))
		require.NoError(t, os.WriteFile(fullPath, data, 0644))
	}

	metaBytes, err := json.Marshal(CacheMetadata{ModVersion: mod})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(modCacheDir, "metadata.json"), metaBytes, 0644))
}

func TestPrepareProfileDirectory_UnlinksJunctionBeforeModWritesToGameData(t *testing.T) {
	base := t.TempDir()
	gameDir := filepath.Join(base, "game")
	profileDir := filepath.Join(base, "profile")
	cacheDir := filepath.Join(base, "cache")

	gameDataDir := filepath.Join(gameDir, GameDataDirName)
	require.NoError(t, os.MkdirAll(gameDataDir, 0755))
	require.NoError(t, os.MkdirAll(profileDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("winhttp"), 0644))
	require.NoError(t, EnsureGameDataJunction(profileDir, gameDir))

	winHTTPData := []byte("winhttp")
	customData := []byte("custom-streaming-asset")
	mod := ModVersion{
		ModVersionDetails: model.ModVersionDetails{
			ModID:     "game-data-mod",
			VersionID: "1.0.0",
			Files: []model.ModVersionFile{
				{
					Filename:       "winhttp.dll",
					ExtractPath:    "winhttp.dll",
					ContentType:    model.ContentTypeBinary,
					TargetPlatform: model.TargetPlatformAny,
					Hashes:         map[string]string{"sha256": testSHA256(winHTTPData)},
				},
				{
					Filename:       "custom.bin",
					ExtractPath:    GameDataDirName + "/StreamingAssets/custom.bin",
					ContentType:    model.ContentTypeBinary,
					TargetPlatform: model.TargetPlatformAny,
					Hashes:         map[string]string{"sha256": testSHA256(customData)},
				},
			},
		},
	}
	stageModInCache(t, cacheDir, aumgr.BinaryType64Bit, mod, map[string][]byte{
		"winhttp.dll": winHTTPData,
		GameDataDirName + "/StreamingAssets/custom.bin": customData,
	})

	// Simulate SyncProfile (gamePath="", force=true)
	err := PrepareProfileDirectory(profileDir, "", cacheDir, []ModVersion{mod}, aumgr.BinaryType64Bit, "2026.9.29", true, nil, nil)
	require.NoError(t, err)

	// File must be extracted into a real directory inside profileDir, never into gameDir.
	profileCustom := filepath.Join(profileDir, GameDataDirName, "StreamingAssets", "custom.bin")
	got, err := os.ReadFile(profileCustom)
	require.NoError(t, err)
	assert.Equal(t, customData, got)

	_, isJunction, err := getGameDataJunctionTarget(profileDir)
	require.NoError(t, err)
	assert.False(t, isJunction, "Among Us_Data must remain a real directory owned by the mod")

	_, err = os.Stat(filepath.Join(gameDir, GameDataDirName, "StreamingAssets", "custom.bin"))
	assert.True(t, os.IsNotExist(err), "real game directory must not be modified")
}

func TestPrepareProfileDirectory_SyncRestoresJunctionWhenNoConflict(t *testing.T) {
	base := t.TempDir()
	gameDir := filepath.Join(base, "game")
	profileDir := filepath.Join(base, "profile")
	cacheDir := filepath.Join(base, "cache")

	gameDataDir := filepath.Join(gameDir, GameDataDirName)
	require.NoError(t, os.MkdirAll(gameDataDir, 0755))
	require.NoError(t, os.MkdirAll(profileDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("winhttp"), 0644))
	require.NoError(t, EnsureGameDataJunction(profileDir, gameDir))

	winHTTPData := []byte("winhttp")
	pluginData := []byte("test-plugin")
	mod := ModVersion{
		ModVersionDetails: model.ModVersionDetails{
			ModID:     "normal-mod",
			VersionID: "1.0.0",
			Files: []model.ModVersionFile{
				{
					Filename:       "winhttp.dll",
					ExtractPath:    "winhttp.dll",
					ContentType:    model.ContentTypeBinary,
					TargetPlatform: model.TargetPlatformAny,
					Hashes:         map[string]string{"sha256": testSHA256(winHTTPData)},
				},
				{
					Filename:       "TestMod.dll",
					ExtractPath:    "BepInEx/plugins/TestMod.dll",
					ContentType:    model.ContentTypePluginDll,
					TargetPlatform: model.TargetPlatformAny,
					Hashes:         map[string]string{"sha256": testSHA256(pluginData)},
				},
			},
		},
	}
	stageModInCache(t, cacheDir, aumgr.BinaryType64Bit, mod, map[string][]byte{
		"winhttp.dll":                 winHTTPData,
		"BepInEx/plugins/TestMod.dll": pluginData,
	})

	// Simulate SyncProfile (gamePath="", force=true)
	err := PrepareProfileDirectory(profileDir, "", cacheDir, []ModVersion{mod}, aumgr.BinaryType64Bit, "2026.9.29", true, nil, nil)
	require.NoError(t, err)

	target, isJunction, err := getGameDataJunctionTarget(profileDir)
	require.NoError(t, err)
	assert.True(t, isJunction, "junction should be restored after non-conflicting sync")
	assert.Equal(t, normalizeWindowsPathForCompare(gameDataDir), normalizeWindowsPathForCompare(target))
}
