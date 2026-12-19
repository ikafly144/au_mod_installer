package lobbyutils

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// EnvOverridePath explicitly overrides the bundled LobbyUtils.dll for debugging.
	EnvOverridePath = "MOD_OF_US_LOBBY_UTILS_DLL"
	// PluginRelPath is the destination path inside a profile directory.
	PluginRelPath = "BepInEx/plugins/LobbyUtils.dll"
)

// ErrNotAvailable is returned when no bundled or override LobbyUtils.dll can be resolved.
var ErrNotAvailable = errors.New("bundled LobbyUtils.dll is not available")

// Asset contains the resolved LobbyUtils.dll bytes, its SHA256 hex digest, and its source label.
type Asset struct {
	Data   []byte
	SHA256 string
	Source string
}

// IsEmbedded reports whether this binary was built with LobbyUtils.dll embedded.
func IsEmbedded() bool {
	return len(embeddedDLL) > 0
}

// Resolve locates LobbyUtils.dll according to the active build mode:
//  1. Explicit MOD_OF_US_LOBBY_UTILS_DLL override (never falls back on error).
//  2. Embedded binary when built with -tags embed_lobby_utils.
//  3. Local development fallback paths when built without embed_lobby_utils.
func Resolve() (*Asset, error) {
	var exeDir string
	if exePath, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exePath)
	}
	cwd, _ := os.Getwd()
	return resolveWith(os.Getenv(EnvOverridePath), exeDir, cwd, embeddedDLL)
}

func resolveWith(envPath, exeDir, cwd string, embedded []byte) (*Asset, error) {
	if trimmed := strings.TrimSpace(envPath); trimmed != "" {
		data, err := readNonEmptyFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("failed to read %s (%q): %w", EnvOverridePath, trimmed, err)
		}
		return &Asset{
			Data:   data,
			SHA256: sha256Hex(data),
			Source: "env:" + trimmed,
		}, nil
	}

	if len(embedded) > 0 {
		return &Asset{
			Data:   embedded,
			SHA256: sha256Hex(embedded),
			Source: "embedded",
		}, nil
	}

	var candidates []string
	if exeDir != "" {
		candidates = append(candidates, filepath.Join(exeDir, "LobbyUtils.dll"))
	}
	if cwd != "" {
		candidates = append(candidates,
			filepath.Join(cwd, "lobby-utils", "bin", "Release", "net6.0", "LobbyUtils.dll"),
			filepath.Join(cwd, "lobby-utils", "bin", "Debug", "net6.0", "LobbyUtils.dll"),
		)
	}
	for _, candidate := range candidates {
		data, err := readNonEmptyFile(candidate)
		if err != nil {
			continue
		}
		return &Asset{
			Data:   data,
			SHA256: sha256Hex(data),
			Source: "dev:" + candidate,
		}, nil
	}

	return nil, fmt.Errorf("%w: build lobby-utils (scripts/build_lobby_utils.ps1) or set %s", ErrNotAvailable, EnvOverridePath)
}

func readNonEmptyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("file is empty")
	}
	return data, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
