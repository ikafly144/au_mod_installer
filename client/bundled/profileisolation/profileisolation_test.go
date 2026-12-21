package profileisolation

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, data, 0644))
}

func expectedSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestResolveWith_EnvOverrideWinsAndNeverFallsBack(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, "custom.dll")
	envBytes := []byte("override-dll")
	mustWriteFile(t, envFile, envBytes)

	asset, err := resolveWith(envFile, dir, dir, []byte("embedded-dll"))
	require.NoError(t, err)
	assert.Equal(t, envBytes, asset.Data)
	assert.Equal(t, expectedSHA256(envBytes), asset.SHA256)
	assert.Equal(t, "env:"+envFile, asset.Source)

	missing := filepath.Join(dir, "does-not-exist.dll")
	_, err = resolveWith(missing, dir, dir, []byte("embedded-dll"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNotAvailable)
	assert.Contains(t, err.Error(), EnvOverridePath)

	empty := filepath.Join(dir, "empty.dll")
	mustWriteFile(t, empty, nil)
	_, err = resolveWith(empty, dir, dir, []byte("embedded-dll"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNotAvailable)
}

func TestResolveWith_EmbeddedIgnoresExeDirDLL(t *testing.T) {
	exeDir := t.TempDir()
	mustWriteFile(t, filepath.Join(exeDir, "ProfileIsolationPatcher.dll"), []byte("planted-dll"))

	embedded := []byte("official-embedded-dll")
	asset, err := resolveWith("", exeDir, exeDir, embedded)
	require.NoError(t, err)
	assert.Equal(t, embedded, asset.Data)
	assert.Equal(t, expectedSHA256(embedded), asset.SHA256)
	assert.Equal(t, "embedded", asset.Source)
}

func TestResolveWith_DevFallbackOrder(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	exeDLL := filepath.Join(exeDir, "ProfileIsolationPatcher.dll")
	releaseDLL := filepath.Join(cwd, "patchers", "profile-isolation", "bin", "Release", "net6.0", "ProfileIsolationPatcher.dll")
	debugDLL := filepath.Join(cwd, "patchers", "profile-isolation", "bin", "Debug", "net6.0", "ProfileIsolationPatcher.dll")

	mustWriteFile(t, debugDLL, []byte("debug-dll"))
	asset, err := resolveWith("", exeDir, cwd, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("debug-dll"), asset.Data)
	assert.Equal(t, "dev:"+debugDLL, asset.Source)

	mustWriteFile(t, releaseDLL, []byte("release-dll"))
	asset, err = resolveWith("", exeDir, cwd, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("release-dll"), asset.Data)
	assert.Equal(t, "dev:"+releaseDLL, asset.Source)

	mustWriteFile(t, exeDLL, []byte("exe-dll"))
	asset, err = resolveWith("", exeDir, cwd, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("exe-dll"), asset.Data)
	assert.Equal(t, "dev:"+exeDLL, asset.Source)
}

func TestResolveWith_NotAvailable(t *testing.T) {
	emptyDir := t.TempDir()
	_, err := resolveWith("", emptyDir, emptyDir, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNotAvailable)
	assert.NotContains(t, err.Error(), "build_profile_isolation")
	assert.NotContains(t, err.Error(), EnvOverridePath)
}

func TestEmbeddedAssetWhenTagEnabled(t *testing.T) {
	if !IsEmbedded() {
		t.Skip("built without -tags embed_profile_isolation")
	}
	t.Setenv(EnvOverridePath, "")
	asset, err := Resolve()
	require.NoError(t, err)
	assert.Equal(t, "embedded", asset.Source)
	require.Greater(t, len(asset.Data), 2)
	assert.Equal(t, []byte("MZ"), asset.Data[:2], "embedded ProfileIsolationPatcher.dll must be a valid PE binary")
	assert.Len(t, asset.SHA256, 64)
}
