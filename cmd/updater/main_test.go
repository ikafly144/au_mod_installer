//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldPerformUpdate(t *testing.T) {
	assert.True(t, shouldPerformUpdate("v1.0.0", "v1.1.0"))
	assert.True(t, shouldPerformUpdate("v1.0.0-rc.1", "v1.0.0"))
	assert.True(t, shouldPerformUpdate("v1.0.0-rc.1", "v1.0.0-rc.2"))
	assert.True(t, shouldPerformUpdate("v1.0.0+dirty", "v1.0.0"))
	assert.True(t, shouldPerformUpdate("v1.0.0-0.20261221102320-77e44d5c00d0", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("unknown", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("(devel)", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("v1.1.0", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("v1.0.0", "v1.0.0"))
	assert.False(t, shouldPerformUpdate("v1.0.0-rc.1", "v1.0.0-rc.1"))
	assert.False(t, shouldPerformUpdate("v1.0.0", ""))
}

func TestShouldUpdateClient(t *testing.T) {
	readErr := errors.New("read failed")
	assert.True(t, shouldUpdateClient("", readErr, "v1.0.0"))
	assert.False(t, shouldUpdateClient("", readErr, ""))
	assert.False(t, shouldUpdateClient("", nil, "v1.0.0"))
	assert.False(t, shouldUpdateClient("(devel)", nil, "v1.0.0"))
	assert.False(t, shouldUpdateClient("unknown", nil, "v1.0.0"))
	assert.True(t, shouldUpdateClient("v1.0.0", nil, "v1.1.0"))
	assert.False(t, shouldUpdateClient("v1.1.0", nil, "v1.0.0"))
	assert.False(t, shouldUpdateClient("v1.0.0", nil, "v1.0.0"))
}

func TestReadClientVersion(t *testing.T) {
	_, err := readClientVersion(filepath.Join(t.TempDir(), "missing.exe"))
	require.Error(t, err)

	nonGo := filepath.Join(t.TempDir(), "not-go.exe")
	require.NoError(t, os.WriteFile(nonGo, []byte("plain text"), 0644))
	_, err = readClientVersion(nonGo)
	require.Error(t, err)

	exePath, err := os.Executable()
	require.NoError(t, err)
	_, err = readClientVersion(exePath)
	require.NoError(t, err)
}

func TestReadUpdateBranchPreference(t *testing.T) {
	branch := readUpdateBranchPreference()
	assert.NotEmpty(t, branch)
}

func TestBuildLaunchArgs(t *testing.T) {
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"-silent"}))
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"-target", "Mod of Us.exe", "-silent"}))
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"-target=Mod of Us.exe", "-silent"}))
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"--target", "C:\\Mod of Us.exe", "-silent"}))
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"-from-temp", "-target", "Mod of Us.exe", "-silent"}))
	assert.Equal(t, []string{"-silent", "-initial"}, buildLaunchArgs([]string{"-silent", "-initial"}))
}

func TestResolveTargetPath(t *testing.T) {
	absPath := `C:\Program Files\Mod of Us\Mod of Us.exe`
	assert.Equal(t, absPath, resolveTargetPath(absPath))
	assert.NotEmpty(t, resolveTargetPath(""))

	t.Run("prefers Mod of Us.exe when present", func(t *testing.T) {
		dir := t.TempDir()
		mainExe := filepath.Join(dir, "Mod of Us.exe")
		clientExe := filepath.Join(dir, "client.exe")
		require.NoError(t, os.WriteFile(mainExe, nil, 0644))
		require.NoError(t, os.WriteFile(clientExe, nil, 0644))
		assert.Equal(t, mainExe, resolveTargetPathInDir(dir, ""))
	})

	t.Run("falls back to client.exe only when it exists", func(t *testing.T) {
		dir := t.TempDir()
		clientExe := filepath.Join(dir, "client.exe")
		require.NoError(t, os.WriteFile(clientExe, nil, 0644))
		assert.Equal(t, clientExe, resolveTargetPathInDir(dir, ""))
	})

	t.Run("returns Mod of Us.exe when neither exists", func(t *testing.T) {
		dir := t.TempDir()
		assert.Equal(t, filepath.Join(dir, "Mod of Us.exe"), resolveTargetPathInDir(dir, ""))
	})

	t.Run("resolves relative target next to updater", func(t *testing.T) {
		dir := t.TempDir()
		customExe := filepath.Join(dir, "custom.exe")
		require.NoError(t, os.WriteFile(customExe, nil, 0644))
		assert.Equal(t, customExe, resolveTargetPathInDir(dir, "custom.exe"))
	})

	t.Run("returns absolute target as-is", func(t *testing.T) {
		dir := t.TempDir()
		assert.Equal(t, absPath, resolveTargetPathInDir(dir, absPath))
	})
}

func TestIsMainAppRunning(t *testing.T) {
	// Calling isMainAppRunning should succeed and return boolean without error/panic
	_ = isMainAppRunning()
}
