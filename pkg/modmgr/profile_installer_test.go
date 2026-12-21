package modmgr

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestDownloadMods_EmptySucceeds(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "mods-cache")
	err := DownloadMods(cacheDir, nil, aumgr.BinaryType64Bit, nil, false)
	require.NoError(t, err)
	info, err := os.Stat(cacheDir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestPrepareProfileDirectory_BundledFileLifecycle(t *testing.T) {
	base := t.TempDir()
	profileDir := filepath.Join(base, "profile")
	cacheDir := filepath.Join(base, "cache")
	require.NoError(t, os.MkdirAll(profileDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("winhttp"), 0644))

	relPath := "BepInEx/plugins/LobbyUtils.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	v1 := []byte("lobby-utils-v1")
	v2 := []byte("lobby-utils-v2")

	// 1. Initial write
	err := PrepareProfileDirectory(profileDir, "", cacheDir, nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, []BundledFile{
		{RelPath: relPath, Data: v1},
	})
	require.NoError(t, err)
	got, err := os.ReadFile(diskPath)
	require.NoError(t, err)
	assert.Equal(t, v1, got)
	meta, err := GetProfileMetadata(profileDir)
	require.NoError(t, err)
	require.NotNil(t, meta)
	assert.Equal(t, testSHA256(v1), meta.BundledFiles[relPath])

	// 2. Same SHA256 skips rewriting
	oldTime := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	require.NoError(t, os.Chtimes(diskPath, oldTime, oldTime))
	err = PrepareProfileDirectory(profileDir, "", cacheDir, nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, []BundledFile{
		{RelPath: relPath, Data: v1, SHA256: testSHA256(v1)},
	})
	require.NoError(t, err)
	stat, err := os.Stat(diskPath)
	require.NoError(t, err)
	assert.True(t, stat.ModTime().Equal(oldTime), "matching SHA256 must not rewrite file")

	// 3. Updated SHA256 overwrites even when shouldInstall is false
	err = PrepareProfileDirectory(profileDir, "", cacheDir, nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, []BundledFile{
		{RelPath: relPath, Data: v2},
	})
	require.NoError(t, err)
	got, err = os.ReadFile(diskPath)
	require.NoError(t, err)
	assert.Equal(t, v2, got)
	meta, err = GetProfileMetadata(profileDir)
	require.NoError(t, err)
	assert.Equal(t, testSHA256(v2), meta.BundledFiles[relPath])

	// 4. Toggle OFF removes injected plugin and clears metadata
	err = PrepareProfileDirectory(profileDir, "", cacheDir, nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, nil)
	require.NoError(t, err)
	_, err = os.Stat(diskPath)
	assert.True(t, os.IsNotExist(err))
	meta, err = GetProfileMetadata(profileDir)
	require.NoError(t, err)
	assert.Empty(t, meta.BundledFiles)
}

func TestPrepareProfileDirectory_BundledRequiresWinHTTPAndCleansVanilla(t *testing.T) {
	base := t.TempDir()
	profileDir := filepath.Join(base, "vanilla")
	cacheDir := filepath.Join(base, "nonexistent-cache")

	// Bundled file without winhttp.dll fails
	err := PrepareProfileDirectory(profileDir, "", cacheDir, nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, []BundledFile{
		{RelPath: "BepInEx/plugins/LobbyUtils.dll", Data: []byte("dll")},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "winhttp.dll")

	// Pure vanilla succeeds even when cacheDir does not exist and removes stale doorstop_config.ini
	doorstop := filepath.Join(profileDir, "doorstop_config.ini")
	require.NoError(t, os.WriteFile(doorstop, []byte("stale"), 0644))
	err = PrepareProfileDirectory(profileDir, "", filepath.Join(base, "another-missing-cache"), nil, aumgr.BinaryType64Bit, "2026.9.29", false, nil, nil)
	require.NoError(t, err)
	_, err = os.Stat(doorstop)
	assert.True(t, os.IsNotExist(err))
}

func TestResolveDependenciesWithExtraRequired(t *testing.T) {
	bepV1 := modVersion(ModIDBepInEx, "v1.0.0")
	bepV2 := modVersion(ModIDBepInEx, "v2.0.0")
	provider := &mockVersionProvider{
		versions: map[string]map[string]ModVersion{
			ModIDBepInEx: {
				"v1.0.0": bepV1,
				"v2.0.0": bepV2,
			},
		},
		ids: map[string][]string{
			ModIDBepInEx: {"v2.0.0", "v1.0.0"},
		},
		latest: map[string]string{
			ModIDBepInEx: "v2.0.0",
		},
	}
	extraBep := []model.ModVersionDependency{
		{ModID: ModIDBepInEx, VersionID: "any", DependencyType: ModDependencyTypeRequired},
	}

	t.Run("vanilla profile resolves latest bepinex", func(t *testing.T) {
		resolved, err := ResolveDependenciesWithExtraRequired(nil, extraBep, provider)
		require.NoError(t, err)
		require.Contains(t, resolved, ModIDBepInEx)
		assert.Equal(t, "v2.0.0", resolved[ModIDBepInEx].VersionID)
	})

	t.Run("merges with mod constraint on bepinex", func(t *testing.T) {
		modA := modVersion("mod-a", "v1.0.0", model.ModVersionDependency{
			ModID:          ModIDBepInEx,
			VersionID:      "v1.0.0",
			DependencyType: ModDependencyTypeRequired,
		})
		resolved, err := ResolveDependenciesWithExtraRequired([]ModVersion{modA}, extraBep, provider)
		require.NoError(t, err)
		require.Contains(t, resolved, ModIDBepInEx)
		assert.Equal(t, "v1.0.0", resolved[ModIDBepInEx].VersionID)
	})

	t.Run("embedded bepinex satisfies extra required", func(t *testing.T) {
		modEmbed := modVersion("mod-embed", "v1.0.0", model.ModVersionDependency{
			ModID:          ModIDBepInEx,
			VersionID:      "any",
			DependencyType: ModDependencyTypeEmbedded,
		})
		emptyProvider := &mockVersionProvider{}
		resolved, err := ResolveDependenciesWithExtraRequired([]ModVersion{modEmbed}, extraBep, emptyProvider)
		require.NoError(t, err)
		assert.Contains(t, resolved, "mod-embed")
		assert.NotContains(t, resolved, ModIDBepInEx)
	})
}

func TestSyncBundledFilesRollsBackOnMetadataSaveFailure(t *testing.T) {
	const (
		relPath  = "BepInEx/plugins/LobbyUtils.dll"
		dummySHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)

	t.Run("phase1 write-ahead ownership failure prevents DLL creation", func(t *testing.T) {
		profileDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("bep"), 0644))
		// Make metadata path a directory so saveProfileMetadata fails.
		require.NoError(t, os.Mkdir(getProfileMetadataPath(profileDir), 0755))

		root, err := os.OpenRoot(profileDir)
		require.NoError(t, err)
		defer root.Close()

		meta := &ProfileMetadata{}
		err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
			{RelPath: relPath, Data: []byte("lobby-utils-dll"), SHA256: dummySHA},
		}, nil, aumgr.BinaryType64Bit, "2026.9.29")
		require.Error(t, err)

		_, statErr := os.Stat(filepath.Join(profileDir, filepath.FromSlash(relPath)))
		assert.True(t, os.IsNotExist(statErr), "DLL must not be written when phase 1 ownership save fails")
		assert.Empty(t, meta.BundledFiles)
	})

	t.Run("phase3 final metadata save failure rolls back created DLL", func(t *testing.T) {
		profileDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("bep"), 0644))
		// Make metadata path a directory so final saveProfileMetadata fails after DLL write.
		require.NoError(t, os.Mkdir(getProfileMetadataPath(profileDir), 0755))

		root, err := os.OpenRoot(profileDir)
		require.NoError(t, err)
		defer root.Close()

		// Seed write-ahead ownership marker so Phase 1 is skipped and Phase 3 runs.
		meta := &ProfileMetadata{BundledFiles: map[string]string{relPath: ""}}
		err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
			{RelPath: relPath, Data: []byte("lobby-utils-dll"), SHA256: dummySHA},
		}, nil, aumgr.BinaryType64Bit, "2026.9.29")
		require.Error(t, err)

		_, statErr := os.Stat(filepath.Join(profileDir, filepath.FromSlash(relPath)))
		assert.True(t, os.IsNotExist(statErr), "newly created bundled DLL must be rolled back when phase 3 metadata save fails")
		assert.Equal(t, map[string]string{relPath: ""}, meta.BundledFiles)
	})
}

func TestSyncBundledFilesOverwritesUntrackedExistingDLL(t *testing.T) {
	profileDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("bep"), 0644))
	relPath := "BepInEx/plugins/LobbyUtils.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	require.NoError(t, os.WriteFile(diskPath, []byte("old-untracked"), 0644))

	root, err := os.OpenRoot(profileDir)
	require.NoError(t, err)
	defer root.Close()

	meta := &ProfileMetadata{}
	newData := []byte("bundled-new")
	err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
		{RelPath: relPath, Data: newData},
	}, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.NoError(t, err)

	got, err := os.ReadFile(diskPath)
	require.NoError(t, err)
	assert.Equal(t, newData, got)
	assert.Equal(t, testSHA256(newData), meta.BundledFiles[relPath])
}

func TestSyncBundledFilesDisableRollbackRestoresRemovedDLL(t *testing.T) {
	profileDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("bep"), 0644))
	relPath := "BepInEx/plugins/LobbyUtils.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	dllData := []byte("installed-dll")
	require.NoError(t, os.WriteFile(diskPath, dllData, 0644))
	// Make metadata path a directory so final saveProfileMetadata fails during disable.
	require.NoError(t, os.Mkdir(getProfileMetadataPath(profileDir), 0755))

	root, err := os.OpenRoot(profileDir)
	require.NoError(t, err)
	defer root.Close()

	meta := &ProfileMetadata{
		BundledFiles: map[string]string{relPath: testSHA256(dllData)},
	}
	err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
		{RelPath: relPath, Disabled: true},
	}, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.Error(t, err)

	got, readErr := os.ReadFile(diskPath)
	require.NoError(t, readErr, "removed bundled DLL must be restored when metadata save fails")
	assert.Equal(t, dllData, got)
	assert.Equal(t, testSHA256(dllData), meta.BundledFiles[relPath])
}

func TestSaveProfileMetadataAtomicPreservesExistingFileOnFailure(t *testing.T) {
	profileDir := t.TempDir()
	metaPath := getProfileMetadataPath(profileDir)
	// Replace destination with a non-empty directory so os.Rename fails while keeping directory intact.
	require.NoError(t, os.Mkdir(metaPath, 0755))
	sentinel := filepath.Join(metaPath, "keep")
	require.NoError(t, os.WriteFile(sentinel, []byte("ok"), 0644))

	err := saveProfileMetadata(profileDir, &ProfileMetadata{GameVersion: "2026.9.29"})
	require.Error(t, err)

	entries, readDirErr := os.ReadDir(profileDir)
	require.NoError(t, readDirErr)
	require.Len(t, entries, 1, "temp files must be cleaned up on atomic save failure")
	assert.Equal(t, "profile_meta.json", entries[0].Name())
	_, statErr := os.Stat(sentinel)
	assert.NoError(t, statErr)
}

func TestSyncBundledFilesCrashOwnershipAndDisabledCleanup(t *testing.T) {
	profileDir := t.TempDir()
	relPath := "BepInEx/plugins/LobbyUtils.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	require.NoError(t, os.WriteFile(diskPath, []byte("crash-leftover"), 0644))

	root, err := os.OpenRoot(profileDir)
	require.NoError(t, err)
	defer root.Close()

	// Case 1: Write-Ahead Ownership marker ("") recorded before crash.
	meta := &ProfileMetadata{BundledFiles: map[string]string{relPath: ""}}
	require.NoError(t, saveProfileMetadata(profileDir, meta))
	err = syncBundledFiles(root, profileDir, &meta, nil, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.NoError(t, err)
	_, statErr := os.Stat(diskPath)
	assert.True(t, os.IsNotExist(statErr))
	assert.Empty(t, meta.BundledFiles)

	// Case 2: Untracked leftover cleaned up by Disabled:true on pure vanilla profile (no winhttp.dll).
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	require.NoError(t, os.WriteFile(diskPath, []byte("stale"), 0644))
	err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
		{RelPath: relPath, Disabled: true},
	}, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.NoError(t, err)
	_, statErr = os.Stat(diskPath)
	assert.True(t, os.IsNotExist(statErr))
}

func TestSyncBundledFilesDisablePreservesModOwnedDLL(t *testing.T) {
	profileDir := t.TempDir()
	relPath := "BepInEx/plugins/LobbyUtils.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	dllData := []byte("mod-owned-dll")
	require.NoError(t, os.WriteFile(diskPath, dllData, 0644))

	root, err := os.OpenRoot(profileDir)
	require.NoError(t, err)
	defer root.Close()

	meta := &ProfileMetadata{
		ModFiles:     []string{relPath},
		BundledFiles: map[string]string{relPath: testSHA256(dllData)},
	}
	err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
		{RelPath: relPath, Disabled: true},
	}, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.NoError(t, err)

	got, readErr := os.ReadFile(diskPath)
	require.NoError(t, readErr, "ModFiles-owned DLL must not be deleted when bundled copy is disabled")
	assert.Equal(t, dllData, got)
	assert.Empty(t, meta.BundledFiles)
}

func TestSyncBundledFilesSkipsModOwnedPath(t *testing.T) {
	profileDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(profileDir, "winhttp.dll"), []byte("bep"), 0644))

	relPath := "BepInEx/patchers/ProfileIsolationPatcher.dll"
	diskPath := filepath.Join(profileDir, filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(diskPath), 0755))
	modData := []byte("mod-owned-patcher")
	require.NoError(t, os.WriteFile(diskPath, modData, 0644))

	root, err := os.OpenRoot(profileDir)
	require.NoError(t, err)
	defer root.Close()

	meta := &ProfileMetadata{
		ModFiles:     []string{relPath},
		BundledFiles: map[string]string{relPath: testSHA256([]byte("stale-bundled"))},
	}
	err = syncBundledFiles(root, profileDir, &meta, []BundledFile{
		{
			RelPath: relPath,
			Data:    []byte("launcher-bundled-patcher"),
		},
	}, nil, aumgr.BinaryType64Bit, "2026.9.29")
	require.NoError(t, err)

	got, readErr := os.ReadFile(diskPath)
	require.NoError(t, readErr, "ModFiles-owned file must not be overwritten by bundled file")
	assert.Equal(t, modData, got)
	assert.NotContains(t, meta.BundledFiles, relPath)
}
