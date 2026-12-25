package aumgr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DetectedInstallation represents a verified Among Us installation directory and its launcher type.
type DetectedInstallation struct {
	Path     string
	Launcher LauncherType
}

// DetectAmongUsInstallations scans the registry, launcher metadata, and common default paths
// and returns all existing Among Us installations (deduplicated, in priority order).
func DetectAmongUsInstallations() []DetectedInstallation {
	candidates := collectCandidateInstallations()
	verified := make([]DetectedInstallation, 0, len(candidates))
	for _, c := range candidates {
		dir := strings.TrimSpace(c.Path)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if !hasAmongUsExecutable(dir) {
			continue
		}
		launcher := DetectLauncherType(dir)
		if launcher == LauncherUnknown {
			launcher = c.Launcher
		}
		verified = append(verified, DetectedInstallation{
			Path:     dir,
			Launcher: launcher,
		})
	}
	return deduplicateInstallations(verified)
}

func hasAmongUsExecutable(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "Among Us.exe"))
	return err == nil && !info.IsDir()
}

func normalizePathKey(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	return strings.ToLower(strings.TrimRight(cleaned, "/"))
}

func deduplicateInstallations(items []DetectedInstallation) []DetectedInstallation {
	seen := make(map[string]struct{}, len(items))
	out := make([]DetectedInstallation, 0, len(items))
	for _, item := range items {
		key := normalizePathKey(item.Path)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		item.Path = filepath.Clean(strings.TrimSpace(item.Path))
		out = append(out, item)
	}
	return out
}

func detectLauncherFromFiles(dir string) LauncherType {
	if dir == "" {
		return LauncherUnknown
	}

	// Microsoft Store / Xbox (MSIX / GDK packaging)
	msMarkers := []string{
		filepath.Join(dir, "AppxManifest.xml"),
		filepath.Join(dir, "MicrosoftGame.config"),
		filepath.Join(filepath.Dir(dir), "AppxManifest.xml"),
	}
	for _, marker := range msMarkers {
		if fileExists(marker) {
			return LauncherMicrosoft
		}
	}

	// Steam (Steamworks DLLs or steam_appid.txt)
	steamMarkers := []string{
		filepath.Join(dir, "Among Us_Data", "Plugins", "x86", "steam_api.dll"),
		filepath.Join(dir, "Among Us_Data", "Plugins", "x86_64", "steam_api64.dll"),
		filepath.Join(dir, "Among Us_Data", "Plugins", "steam_api.dll"),
		filepath.Join(dir, "Among Us_Data", "Plugins", "steam_api64.dll"),
		filepath.Join(dir, "steam_appid.txt"),
	}
	for _, marker := range steamMarkers {
		if fileExists(marker) {
			return LauncherSteam
		}
	}

	// Epic Games (.egstore directory created by Epic Games Launcher)
	if dirExists(filepath.Join(dir, ".egstore")) {
		return LauncherEpicGames
	}

	// itch.io (.itch directory created by itch app)
	if dirExists(filepath.Join(dir, ".itch")) {
		return LauncherItch
	}

	return LauncherUnknown
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

var (
	vdfPathLineRe   = regexp.MustCompile(`(?i)"path"\s+"([^"]+)"`)
	vdfLegacyLineRe = regexp.MustCompile(`"(\d+)"\s+"([^"]+)"`)
)

// parseSteamLibraryFoldersVDF extracts library root paths from Steam's libraryfolders.vdf
// supporting both the modern ("path" "...") and legacy ("1" "...") formats.
func parseSteamLibraryFoldersVDF(content string) []string {
	var rawPaths []string
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		if m := vdfPathLineRe.FindStringSubmatch(line); len(m) == 2 {
			rawPaths = append(rawPaths, strings.ReplaceAll(m[1], `\\`, `\`))
			continue
		}
		if m := vdfLegacyLineRe.FindStringSubmatch(line); len(m) == 3 {
			// Skip numeric keys whose values are not filesystem paths (e.g., appid -> size).
			val := strings.ReplaceAll(m[2], `\\`, `\`)
			if strings.Contains(val, `\`) || strings.Contains(val, `/`) {
				rawPaths = append(rawPaths, val)
			}
		}
	}
	seen := make(map[string]struct{}, len(rawPaths))
	out := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		key := normalizePathKey(p)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

type epicManifestItem struct {
	DisplayName      string `json:"DisplayName"`
	AppName          string `json:"AppName"`
	LaunchExecutable string `json:"LaunchExecutable"`
	InstallLocation  string `json:"InstallLocation"`
}

const epicAmongUsAppName = "963137e4c29d4c79a81323b8fab03a40"

// parseEpicManifestItem parses an Epic Games Launcher .item manifest and returns
// the InstallLocation if it represents Among Us.
func parseEpicManifestItem(data []byte) (string, bool) {
	var item epicManifestItem
	if err := json.Unmarshal(data, &item); err != nil {
		return "", false
	}
	loc := strings.TrimSpace(item.InstallLocation)
	if loc == "" {
		return "", false
	}
	if strings.EqualFold(strings.TrimSpace(item.AppName), epicAmongUsAppName) ||
		strings.Contains(strings.ToLower(item.DisplayName), "among us") ||
		strings.EqualFold(filepath.Base(strings.TrimSpace(item.LaunchExecutable)), "Among Us.exe") {
		return loc, true
	}
	return "", false
}
