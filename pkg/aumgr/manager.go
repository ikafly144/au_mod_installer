package aumgr

import (
	"path/filepath"
	"strings"
)

type LauncherType string

const (
	LauncherUnknown   LauncherType = ""
	LauncherSteam     LauncherType = "steam"
	LauncherEpicGames LauncherType = "epic"
	LauncherMicrosoft LauncherType = "microsoft"
	LauncherItch      LauncherType = "itch"
)

var launcherTypeNames = map[LauncherType]string{
	LauncherUnknown:   "Unknown",
	LauncherSteam:     "Steam",
	LauncherEpicGames: "Epic Games",
	LauncherMicrosoft: "Microsoft Store",
	LauncherItch:      "itch.io",
}

func (lt LauncherType) String() string {
	return launcherTypeNames[lt]
}

func LauncherFromString(s string) LauncherType {
	for k, v := range launcherTypeNames {
		if v == s {
			return k
		}
	}
	return LauncherUnknown
}

func DetectLauncherType(amongUsDir string) LauncherType {
	amongUsDir = strings.TrimSpace(amongUsDir)
	if amongUsDir == "" {
		return LauncherUnknown
	}
	if strings.EqualFold(filepath.Base(amongUsDir), "Among Us.exe") {
		amongUsDir = filepath.Dir(amongUsDir)
	}
	amongUsDir = filepath.Clean(amongUsDir)

	// 1. Inspect store-exclusive files/folders inside the installation directory (works in custom locations).
	if lt := detectLauncherFromStrongFiles(amongUsDir); lt != LauncherUnknown {
		return lt
	}

	// 2. Match against launcher metadata (Epic manifests, Microsoft AppModel, Steam libraryfolders.vdf).
	if lt := detectLauncherFromMetadata(amongUsDir); lt != LauncherUnknown {
		return lt
	}

	// 3. Fallback to case-insensitive path heuristics.
	if lt := detectLauncherFromPath(amongUsDir); lt != LauncherUnknown {
		return lt
	}

	// 4. Last-resort fallback for moved Steam installs that only retain Steamworks plugin DLLs.
	// Checked last because non-Steam Unity builds (e.g. Epic Games) may also bundle steam_api DLLs.
	return detectLauncherFromWeakFiles(amongUsDir)
}

func detectLauncherFromPath(amongUsDir string) LauncherType {
	lowerPath := strings.ToLower(amongUsDir)
	lowerBase := strings.ToLower(filepath.Base(amongUsDir))

	if lowerBase == "among us" && (strings.Contains(lowerPath, "steam") || strings.Contains(lowerPath, "steamapps")) {
		return LauncherSteam
	}
	if lowerBase == "amongus" && strings.Contains(lowerPath, "epic games") {
		return LauncherEpicGames
	}
	if (strings.Contains(lowerPath, "innersloth.amongus") && strings.Contains(lowerPath, "windowsapps")) ||
		strings.Contains(lowerPath, "xboxgames") {
		return LauncherMicrosoft
	}
	if strings.Contains(lowerPath, "among-us") && (strings.Contains(lowerPath, "amongusitch") || strings.Contains(lowerPath, "itch")) {
		return LauncherItch
	}
	return LauncherUnknown
}
