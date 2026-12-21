package aumgr

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveMatchMakerPort(t *testing.T) {
	tests := []struct {
		name  string
		rawIP string
		port  uint16
		want  uint16
	}{
		{name: "explicit port overrides URL port", rawIP: "https://host:8443", port: 9443, want: 9443},
		{name: "https embedded port preserved", rawIP: "https://host:8443", port: 0, want: 8443},
		{name: "http embedded port preserved", rawIP: "http://host:8080", port: 0, want: 8080},
		{name: "https default port", rawIP: "https://host", port: 0, want: 443},
		{name: "http default port", rawIP: "http://host", port: 0, want: 80},
		{name: "malformed URL embedded port rejected", rawIP: "https://host:abc", port: 0, want: 0},
		{name: "host with port", rawIP: "host:22023", port: 0, want: 22023},
		{name: "ipv6 bracketed with port", rawIP: "[::1]:8443", port: 0, want: 8443},
		{name: "bare host returns zero", rawIP: "host", port: 0, want: 0},
		{name: "empty returns zero", rawIP: "  ", port: 0, want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ResolveMatchMakerPort(tc.rawIP, tc.port))
		})
	}
}

func TestBuildLaunchEnv(t *testing.T) {
	envToMap := func(env []string) map[string]string {
		m := make(map[string]string, len(env))
		for _, entry := range env {
			k, v, ok := strings.Cut(entry, "=")
			if ok {
				m[strings.ToLower(k)] = v
			}
		}
		return m
	}

	gameDir := filepath.Join("games", "Among Us")
	wantGameAssembly := filepath.Join(gameDir, "GameAssembly.dll")

	t.Run("vanilla launch inherits environment unchanged", func(t *testing.T) {
		env := buildLaunchEnv([]string{"FOO=bar"}, gameDir, "", true)
		assert.Nil(t, env)
	})

	t.Run("non-Steam modded launch sets only BEPINEX_GAME_ASSEMBLY_PATH", func(t *testing.T) {
		env := buildLaunchEnv([]string{"FOO=bar", "bepinex_game_assembly_path=old"}, gameDir, "profileDir", false)
		require.NotNil(t, env)
		m := envToMap(env)
		assert.Equal(t, "bar", m["foo"])
		assert.Equal(t, wantGameAssembly, m["bepinex_game_assembly_path"])
		assert.NotContains(t, m, "steamappid")
		assert.NotContains(t, m, "steamgameid")
	})

	t.Run("Steam modded launch sets SteamAppId and SteamGameId", func(t *testing.T) {
		env := buildLaunchEnv([]string{"FOO=bar"}, gameDir, "profileDir", true)
		require.NotNil(t, env)
		m := envToMap(env)
		assert.Equal(t, wantGameAssembly, m["bepinex_game_assembly_path"])
		assert.Equal(t, SteamAmongUsAppID, m["steamappid"])
		assert.Equal(t, SteamAmongUsAppID, m["steamgameid"])
	})

	t.Run("Steam modded launch preserves existing SteamAppId case-insensitively", func(t *testing.T) {
		env := buildLaunchEnv([]string{"steamappid=12345"}, gameDir, "profileDir", true)
		require.NotNil(t, env)
		m := envToMap(env)
		assert.Equal(t, "12345", m["steamappid"])
		assert.Equal(t, SteamAmongUsAppID, m["steamgameid"])
		count := 0
		for _, entry := range env {
			k, _, _ := strings.Cut(entry, "=")
			if strings.EqualFold(k, "SteamAppId") {
				count++
			}
		}
		assert.Equal(t, 1, count)
	})
}
