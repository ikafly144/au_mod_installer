package aumgr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectLauncherTypeFromFilesInCustomLocation(t *testing.T) {
	t.Run("steam via steam_api64.dll in custom dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "MyCustomGameFolder")
		dllPath := filepath.Join(dir, "Among Us_Data", "Plugins", "x86_64", "steam_api64.dll")
		if err := os.MkdirAll(filepath.Dir(dllPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dllPath, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherSteam {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherSteam)
		}
		if got := DetectLauncherType(filepath.Join(dir, "Among Us.exe")); got != LauncherSteam {
			t.Fatalf("DetectLauncherType(exe path) = %v, want %v", got, LauncherSteam)
		}
	})

	t.Run("steam via steam_appid.txt in custom dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "MovedGame")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "steam_appid.txt"), []byte("945360"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherSteam {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherSteam)
		}
	})

	t.Run("epic via .egstore directory in custom dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "CustomEpicDir")
		if err := os.MkdirAll(filepath.Join(dir, ".egstore"), 0755); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherEpicGames {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherEpicGames)
		}
	})

	t.Run("epic via .eg_store directory beats bundled steam_api64.dll", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "CustomEpicWithSteamDLL")
		if err := os.MkdirAll(filepath.Join(dir, ".eg_store"), 0755); err != nil {
			t.Fatal(err)
		}
		dllPath := filepath.Join(dir, "Among Us_Data", "Plugins", "x86_64", "steam_api64.dll")
		if err := os.MkdirAll(filepath.Dir(dllPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dllPath, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherEpicGames {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherEpicGames)
		}
	})

	t.Run("epic path heuristic beats bundled steam_api64.dll when no .egstore exists", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "Epic Games", "AmongUs")
		dllPath := filepath.Join(dir, "Among Us_Data", "Plugins", "x86_64", "steam_api64.dll")
		if err := os.MkdirAll(filepath.Dir(dllPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dllPath, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherEpicGames {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherEpicGames)
		}
	})

	t.Run("microsoft via AppxManifest.xml in parent or dir", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "CustomXbox")
		contentDir := filepath.Join(parent, "Content")
		if err := os.MkdirAll(contentDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, "AppxManifest.xml"), []byte("<Package/>"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(contentDir); got != LauncherMicrosoft {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", contentDir, got, LauncherMicrosoft)
		}
	})

	t.Run("dir-level store marker beats parent AppxManifest.xml", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "SharedParent")
		epicDir := filepath.Join(parent, "AmongUsEpic")
		if err := os.MkdirAll(filepath.Join(epicDir, ".egstore"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, "AppxManifest.xml"), []byte("<Package/>"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(epicDir); got != LauncherEpicGames {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", epicDir, got, LauncherEpicGames)
		}
	})

	t.Run("itch via .itch directory beats bundled steam_api.dll", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "PortableItch")
		if err := os.MkdirAll(filepath.Join(dir, ".itch"), 0755); err != nil {
			t.Fatal(err)
		}
		dllPath := filepath.Join(dir, "Among Us_Data", "Plugins", "x86", "steam_api.dll")
		if err := os.MkdirAll(filepath.Dir(dllPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dllPath, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := DetectLauncherType(dir); got != LauncherItch {
			t.Fatalf("DetectLauncherType(%q) = %v, want %v", dir, got, LauncherItch)
		}
	})
}

func TestNormalizePathKeyEmpty(t *testing.T) {
	if got := normalizePathKey(""); got != "" {
		t.Fatalf("normalizePathKey(empty) = %q, want empty", got)
	}
	if got := normalizePathKey("   "); got != "" {
		t.Fatalf("normalizePathKey(whitespace) = %q, want empty", got)
	}
}

func TestMatchesSteamAmongUsDir(t *testing.T) {
	steamDirs := []string{
		`D:\Games\steamapps\common\Among Us`,
		`C:\Program Files (x86)\Steam\steamapps\common\Among Us`,
	}
	if !matchesSteamAmongUsDir(`d:\games\steamapps\common\among us\`, steamDirs) {
		t.Fatal("expected exact Steam Among Us dir match")
	}
	if matchesSteamAmongUsDir(`D:\Games\AmongUsItch\among-us`, steamDirs) {
		t.Fatal("did not expect non-Steam subdir under Steam library root to match")
	}
	if matchesSteamAmongUsDir("", steamDirs) {
		t.Fatal("did not expect empty dir to match")
	}
}

func TestParseSteamLibraryFoldersVDF(t *testing.T) {
	modern := `
"libraryfolders"
{
	"0"
	{
		"path"		"C:\\Program Files (x86)\\Steam"
		"apps"
		{
			"945360"		"123456"
		}
	}
	"1"
	{
		"path"		"D:\\Games\\SteamLibrary"
	}
}
`
	got := parseSteamLibraryFoldersVDF(modern)
	if len(got) != 2 || got[0] != `C:\Program Files (x86)\Steam` || got[1] != `D:\Games\SteamLibrary` {
		t.Fatalf("parseSteamLibraryFoldersVDF(modern) = %#v", got)
	}

	legacy := `
"LibraryFolders"
{
	"TimeNextStatsReport"		"1600000000"
	"1"		"E:\\SteamAppsLib"
}
`
	gotLegacy := parseSteamLibraryFoldersVDF(legacy)
	if len(gotLegacy) != 1 || gotLegacy[0] != `E:\SteamAppsLib` {
		t.Fatalf("parseSteamLibraryFoldersVDF(legacy) = %#v", gotLegacy)
	}
}

func TestParseEpicManifestItem(t *testing.T) {
	auManifest := []byte(`{
		"DisplayName": "Among Us",
		"AppName": "963137e4c29d4c79a81323b8fab03a40",
		"LaunchExecutable": "Among Us.exe",
		"InstallLocation": "D:\\EpicLibrary\\AmongUs"
	}`)
	loc, ok := parseEpicManifestItem(auManifest)
	if !ok || loc != `D:\EpicLibrary\AmongUs` {
		t.Fatalf("parseEpicManifestItem(AU) = (%q, %v)", loc, ok)
	}

	otherManifest := []byte(`{
		"DisplayName": "Fortnite",
		"AppName": "Fortnite",
		"LaunchExecutable": "Fortnite.exe",
		"InstallLocation": "D:\\EpicLibrary\\Fortnite"
	}`)
	if _, ok := parseEpicManifestItem(otherManifest); ok {
		t.Fatal("expected non-Among Us manifest to return ok=false")
	}
}

func TestDeduplicateInstallations(t *testing.T) {
	items := []DetectedInstallation{
		{Path: `C:\Program Files (x86)\Steam\steamapps\common\Among Us\`, Launcher: LauncherSteam},
		{Path: `c:\program files (x86)\steam\steamapps\common\among us`, Launcher: LauncherSteam},
		{Path: `D:\Epic\AmongUs`, Launcher: LauncherEpicGames},
	}
	got := deduplicateInstallations(items)
	if len(got) != 2 {
		t.Fatalf("deduplicateInstallations() len = %d, want 2 (%#v)", len(got), got)
	}
}
