package versioning

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractBuildInfoVersion(t *testing.T) {
	assert.Equal(t, "", ExtractBuildInfoVersion(nil))

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: ""},
		{name: "whitespace", raw: "   ", want: ""},
		{name: "devel", raw: "(devel)", want: ""},
		{name: "unknown", raw: "unknown", want: ""},
		{name: "trimmed tag", raw: " v1.10.5 ", want: "v1.10.5"},
		{name: "prerelease", raw: "v1.10.5-rc.1", want: "v1.10.5-rc.1"},
		{name: "pseudo-version", raw: "v1.10.5-0.20261221102320-77e44d5c00d0", want: "v1.10.5-0.20261221102320-77e44d5c00d0"},
		{name: "dirty build metadata", raw: "v1.10.5+dirty", want: "v1.10.5+dirty"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := &debug.BuildInfo{}
			info.Main.Version = tc.raw
			assert.Equal(t, tc.want, ExtractBuildInfoVersion(info))
		})
	}
}

func cleanGitEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if strings.HasPrefix(entry, "GIT_DIR=") ||
			strings.HasPrefix(entry, "GIT_WORK_TREE=") ||
			strings.HasPrefix(entry, "GIT_INDEX_FILE=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func runInDir(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s %v failed: %s", name, args, string(out))
}

func TestReadBinaryVersion(t *testing.T) {
	_, err := ReadBinaryVersion("")
	require.Error(t, err)

	_, err = ReadBinaryVersion(filepath.Join(t.TempDir(), "missing.exe"))
	require.Error(t, err)

	nonGo := filepath.Join(t.TempDir(), "not-go.exe")
	require.NoError(t, os.WriteFile(nonGo, []byte("plain text"), 0644))
	_, err = ReadBinaryVersion(nonGo)
	require.Error(t, err)

	exePath, err := os.Executable()
	require.NoError(t, err)
	gotSelf, err := ReadBinaryVersion(exePath)
	require.NoError(t, err)
	rtInfo, ok := debug.ReadBuildInfo()
	require.True(t, ok)
	assert.Equal(t, ExtractBuildInfoVersion(rtInfo), gotSelf)

	t.Run("windows PE binary built with tagged version", func(t *testing.T) {
		if _, err := exec.LookPath("go"); err != nil {
			t.Skip("go not available")
		}
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not available")
		}

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/testclient\n\ngo 1.24\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0644))

		env := cleanGitEnv(os.Environ())
		runInDir(t, dir, env, "git", "-c", "init.defaultBranch=main", "init")
		runInDir(t, dir, env, "git", "config", "user.name", "test")
		runInDir(t, dir, env, "git", "config", "user.email", "test@example.com")
		runInDir(t, dir, env, "git", "add", ".")
		runInDir(t, dir, env, "git", "-c", "commit.gpgsign=false", "commit", "-m", "init")
		runInDir(t, dir, env, "git", "-c", "tag.gpgSign=false", "-c", "tag.forceSignAnnotated=false", "tag", "--no-sign", "v1.2.3")

		outExe := filepath.Join(dir, "Mod of Us.exe")
		buildEnv := append(env, "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		runInDir(t, dir, buildEnv, "go", "build", "-buildvcs=true", "-trimpath", "-ldflags", "-s -w -H=windowsgui", "-o", outExe, ".")

		ver, err := ReadBinaryVersion(outExe)
		require.NoError(t, err)
		assert.Equal(t, "v1.2.3", ver)
	})

	t.Run("windows PE binary built without VCS version returns empty without error", func(t *testing.T) {
		if _, err := exec.LookPath("go"); err != nil {
			t.Skip("go not available")
		}

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/testclient\n\ngo 1.24\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main() {}\n"), 0644))

		outExe := filepath.Join(dir, "Mod of Us.exe")
		buildEnv := append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		runInDir(t, dir, buildEnv, "go", "build", "-buildvcs=false", "-o", outExe, ".")

		ver, err := ReadBinaryVersion(outExe)
		require.NoError(t, err)
		assert.Equal(t, "", ver)
	})
}
