package uicommon

import (
	"testing"

	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

func TestFormatInstallOptions(t *testing.T) {
	t.Run("distinct launchers use clean names", func(t *testing.T) {
		installs := []aumgr.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: aumgr.LauncherSteam},
			{Path: `C:\Program Files\Epic Games\AmongUs`, Launcher: aumgr.LauncherEpicGames},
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
		installs := []aumgr.DetectedInstallation{
			{Path: `C:\Steam\steamapps\common\Among Us`, Launcher: aumgr.LauncherSteam},
			{Path: `D:\Games\Among Us`, Launcher: aumgr.LauncherSteam},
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
