//go:build windows

package aumgr

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func collectCandidateInstallations() []DetectedInstallation {
	var candidates []DetectedInstallation

	// 1. Existing Among Us protocol registry entry (highest priority)
	if regDir, err := getAmongUsDirFromRegistry(); err == nil && regDir != "" {
		candidates = append(candidates, DetectedInstallation{Path: regDir})
	}

	// 2. Steam libraries (registry + libraryfolders.vdf + default paths)
	for _, dir := range discoverSteamAmongUsDirs() {
		candidates = append(candidates, DetectedInstallation{
			Path:     dir,
			Launcher: LauncherSteam,
		})
	}

	// 3. Epic Games (launcher manifests + default paths)
	for _, dir := range discoverEpicAmongUsDirs() {
		candidates = append(candidates, DetectedInstallation{
			Path:     dir,
			Launcher: LauncherEpicGames,
		})
	}

	// 4. Microsoft Store / Xbox (default XboxGames + AppModel registry)
	for _, dir := range discoverMicrosoftAmongUsDirs() {
		candidates = append(candidates, DetectedInstallation{
			Path:     dir,
			Launcher: LauncherMicrosoft,
		})
	}

	// 5. itch.io (default paths)
	for _, dir := range discoverItchAmongUsDirs() {
		candidates = append(candidates, DetectedInstallation{
			Path:     dir,
			Launcher: LauncherItch,
		})
	}

	return candidates
}

func detectLauncherFromMetadata(amongUsDir string) LauncherType {
	targetKey := normalizePathKey(amongUsDir)
	if targetKey == "" {
		return LauncherUnknown
	}

	for _, epicDir := range discoverEpicManifestDirs() {
		if normalizePathKey(epicDir) == targetKey {
			return LauncherEpicGames
		}
	}

	for _, msDir := range discoverMicrosoftAppModelDirs() {
		msKey := normalizePathKey(msDir)
		if msKey == targetKey || strings.HasPrefix(targetKey, msKey+"/") {
			return LauncherMicrosoft
		}
	}

	for _, libRoot := range discoverSteamLibraryRoots() {
		libKey := normalizePathKey(libRoot)
		if libKey != "" && (targetKey == libKey || strings.HasPrefix(targetKey, libKey+"/")) {
			return LauncherSteam
		}
	}

	return LauncherUnknown
}

func discoverSteamRoots() []string {
	var roots []string
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE); err == nil {
		if p, _, err := k.GetStringValue("SteamPath"); err == nil && p != "" {
			roots = append(roots, filepath.Clean(p))
		}
		_ = k.Close()
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, registry.QUERY_VALUE); err == nil {
		if p, _, err := k.GetStringValue("InstallPath"); err == nil && p != "" {
			roots = append(roots, filepath.Clean(p))
		}
		_ = k.Close()
	}
	roots = append(roots,
		`C:\Program Files (x86)\Steam`,
		`C:\Program Files\Steam`,
	)
	return roots
}

func discoverSteamLibraryRoots() []string {
	seen := make(map[string]struct{})
	var libraries []string
	addLib := func(p string) {
		key := normalizePathKey(p)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		libraries = append(libraries, filepath.Clean(p))
	}

	for _, root := range discoverSteamRoots() {
		addLib(root)
		vdfPath := filepath.Join(root, "steamapps", "libraryfolders.vdf")
		if raw, err := os.ReadFile(vdfPath); err == nil {
			for _, lib := range parseSteamLibraryFoldersVDF(string(raw)) {
				addLib(lib)
			}
		}
	}
	return libraries
}

func discoverSteamAmongUsDirs() []string {
	libraries := discoverSteamLibraryRoots()
	dirs := make([]string, 0, len(libraries))
	for _, lib := range libraries {
		dirs = append(dirs, filepath.Join(lib, "steamapps", "common", "Among Us"))
	}
	return dirs
}

func discoverEpicManifestDirs() []string {
	programData := os.Getenv("PROGRAMDATA")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	manifestDir := filepath.Join(programData, "Epic", "EpicGamesLauncher", "Data", "Manifests")
	entries, err := os.ReadDir(manifestDir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".item") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(manifestDir, entry.Name()))
		if err != nil {
			continue
		}
		if loc, ok := parseEpicManifestItem(raw); ok {
			dirs = append(dirs, loc)
		}
	}
	return dirs
}

func discoverEpicAmongUsDirs() []string {
	dirs := discoverEpicManifestDirs()
	dirs = append(dirs,
		`C:\Program Files\Epic Games\AmongUs`,
		`C:\Program Files (x86)\Epic Games\AmongUs`,
	)
	return dirs
}

func discoverMicrosoftAppModelDirs() []string {
	const packagesKey = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	k, err := registry.OpenKey(registry.CURRENT_USER, packagesKey, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()

	subKeys, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, name := range subKeys {
		if !strings.Contains(strings.ToLower(name), "innersloth.amongus") {
			continue
		}
		sub, err := registry.OpenKey(k, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if root, _, err := sub.GetStringValue("PackageRootFolder"); err == nil && root != "" {
			dirs = append(dirs, root)
		}
		_ = sub.Close()
	}
	return dirs
}

func discoverMicrosoftAmongUsDirs() []string {
	dirs := []string{
		`C:\XboxGames\Among Us\Content`,
	}
	dirs = append(dirs, discoverMicrosoftAppModelDirs()...)
	return dirs
}

func discoverItchAmongUsDirs() []string {
	var dirs []string
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "itch", "apps", "among-us"))
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "itch", "apps", "among-us"))
	}
	return dirs
}
