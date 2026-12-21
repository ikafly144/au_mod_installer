//go:build windows

package modmgr

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
