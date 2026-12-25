package uicommon

import (
	"testing"

	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
)

func TestFormatInstallOptions(t *testing.T) {
	t.Run("distinct launchers use clean names", func(t *testing.T) {
		installs := []core.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: core.LauncherSteam},
			{Path: `C:\Program Files\Epic Games\AmongUs`, Launcher: core.LauncherEpicGames},
		}
		opts, mapping := formatInstallOptions(installs, "Manual Selection")
		if len(opts) != 3 {
			t.Fatalf("len(opts) = %d, want 3 (%#v)", len(opts), opts)
		}
		if opts[0] != "Steam" || opts[1] != "Epic Games" || opts[2] != "Manual Selection" {
			t.Fatalf("opts = %#v", opts)
		}
		if mapping["Steam"] != installs[0].Path || mapping["Epic Games"] != installs[1].Path {
			t.Fatalf("unexpected mapping: %#v", mapping)
		}
	})

	t.Run("duplicate launcher types include path disambiguator", func(t *testing.T) {
		installs := []core.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: core.LauncherSteam},
			{Path: `D:\Games\Among Us`, Launcher: core.LauncherSteam},
		}
		opts, mapping := formatInstallOptions(installs, "Manual Selection")
		if len(opts) != 3 {
			t.Fatalf("len(opts) = %d, want 3 (%#v)", len(opts), opts)
		}
		want0 := `Steam (C:\Steam\steamapps\common\Among Us)`
		want1 := `Steam (D:\Games\Among Us)`
		if opts[0] != want0 || opts[1] != want1 {
			t.Fatalf("opts = %#v, want [%q, %q, ...]", opts, want0, want1)
		}
		if mapping[want0] != installs[0].Path || mapping[want1] != installs[1].Path {
			t.Fatalf("unexpected mapping: %#v", mapping)
		}
	})

	t.Run("empty installations keeps manual selection only", func(t *testing.T) {
		opts, mapping := formatInstallOptions(nil, "Manual Selection")
		if len(opts) != 1 || opts[0] != "Manual Selection" {
			t.Fatalf("opts = %#v, want [Manual Selection]", opts)
		}
		if len(mapping) != 0 {
			t.Fatalf("mapping = %#v, want empty", mapping)
		}
	})
}

func TestEnsureOptionForPathDisambiguatesSameLauncher(t *testing.T) {
	t.Run("adding third Steam install keeps path disambiguator on all Steam options", func(t *testing.T) {
		s := &State{InstallSelect: widget.NewSelect(nil, nil)}
		initial := []core.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: core.LauncherSteam},
			{Path: `D:\Games\Among Us`, Launcher: core.LauncherSteam},
		}
		s.configureInstallOptions(initial, initial[0].Path)

		got := s.ensureOptionForPath(`E:\Custom\Among Us`, core.LauncherSteam)
		want := `Steam (E:\Custom\Among Us)`
		if got != want {
			t.Fatalf("ensureOptionForPath() = %q, want %q", got, want)
		}
		if s.InstallOptions[want] != `E:\Custom\Among Us` {
			t.Fatalf("InstallOptions[%q] = %q, want %q", want, s.InstallOptions[want], `E:\Custom\Among Us`)
		}
		if _, hasBare := s.InstallOptions["Steam"]; hasBare {
			t.Fatalf("unexpected bare Steam option in %#v", s.InstallOptions)
		}
	})

	t.Run("adding second Steam install disambiguates both existing and new options", func(t *testing.T) {
		s := &State{InstallSelect: widget.NewSelect(nil, nil)}
		initial := []core.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: core.LauncherSteam},
		}
		s.configureInstallOptions(initial, initial[0].Path)

		got := s.ensureOptionForPath(`D:\Games\Among Us`, core.LauncherSteam)
		wantNew := `Steam (D:\Games\Among Us)`
		wantOld := `Steam (C:\Steam\steamapps\common\Among Us)`
		if got != wantNew {
			t.Fatalf("ensureOptionForPath() = %q, want %q", got, wantNew)
		}
		if s.InstallOptions[wantOld] != initial[0].Path || s.InstallOptions[wantNew] != `D:\Games\Among Us` {
			t.Fatalf("unexpected InstallOptions: %#v", s.InstallOptions)
		}
	})

	t.Run("fallback without cached installations still disambiguates when suffixed option exists", func(t *testing.T) {
		s := &State{
			InstallSelect: widget.NewSelect([]string{
				`Steam (C:\Steam\steamapps\common\Among Us)`,
				`Steam (D:\Games\Among Us)`,
				"Manual Selection",
			}, nil),
			InstallOptions: map[string]string{
				`Steam (C:\Steam\steamapps\common\Among Us)`: `C:\Steam\steamapps\common\Among Us`,
				`Steam (D:\Games\Among Us)`:                  `D:\Games\Among Us`,
			},
		}

		got := s.ensureOptionForPath(`E:\Custom\Among Us`, core.LauncherSteam)
		want := `Steam (E:\Custom\Among Us)`
		if got != want {
			t.Fatalf("ensureOptionForPath() = %q, want %q", got, want)
		}
		if s.InstallOptions[want] != `E:\Custom\Among Us` {
			t.Fatalf("InstallOptions[%q] = %q", want, s.InstallOptions[want])
		}
	})
}
