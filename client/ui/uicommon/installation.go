package uicommon

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2/lang"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
)

func manualSelectLabel() string {
	return lang.LocalizeKey("installer.manual_select", "Manual Selection")
}

func formatInstallOptions(installations []core.DetectedInstallation, manualLabel string) ([]string, map[string]string) {
	counts := make(map[core.LauncherType]int, len(installations))
	for _, inst := range installations {
		counts[inst.Launcher]++
	}

	options := make([]string, 0, len(installations)+1)
	labelToPath := make(map[string]string, len(installations))
	for _, inst := range installations {
		base := inst.Launcher.String()
		if base == "" {
			base = core.LauncherUnknown.String()
		}
		label := base
		if counts[inst.Launcher] > 1 || label == manualLabel {
			label = fmt.Sprintf("%s (%s)", base, inst.Path)
		}
		if _, exists := labelToPath[label]; exists {
			label = fmt.Sprintf("%s (%s)", base, inst.Path)
		}
		options = append(options, label)
		labelToPath[label] = inst.Path
	}
	options = append(options, manualLabel)
	return options, labelToPath
}

func (i *State) configureInstallOptions(installations []core.DetectedInstallation, selectedPath string) {
	if len(installations) == 0 && strings.TrimSpace(selectedPath) != "" {
		installations = []core.DetectedInstallation{
			{
				Path:     filepath.Clean(selectedPath),
				Launcher: i.Core.DetectLauncherType(selectedPath),
			},
		}
	}
	i.installations = append([]core.DetectedInstallation(nil), installations...)
	options, labelToPath := formatInstallOptions(i.installations, manualSelectLabel())
	i.InstallOptions = labelToPath
	i.InstallSelect.Options = options
	if label, ok := i.labelForPath(selectedPath); ok {
		i.InstallSelect.Selected = label
	} else {
		i.InstallSelect.Selected = ""
	}
}

func (i *State) labelForPath(path string) (string, bool) {
	target := strings.ToLower(filepath.Clean(strings.TrimSpace(path)))
	if target == "" || target == "." {
		return "", false
	}
	for _, opt := range i.InstallSelect.Options {
		if p, ok := i.InstallOptions[opt]; ok {
			if strings.ToLower(filepath.Clean(strings.TrimSpace(p))) == target {
				return opt, true
			}
		}
	}
	return "", false
}

func (i *State) ensureOptionForPath(dir string, launcher core.LauncherType) string {
	if label, ok := i.labelForPath(dir); ok {
		return label
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	manualLabel := manualSelectLabel()
	if len(i.installations) > 0 || len(i.InstallOptions) == 0 {
		i.installations = append(i.installations, core.DetectedInstallation{
			Path:     cleanDir,
			Launcher: launcher,
		})
		options, labelToPath := formatInstallOptions(i.installations, manualLabel)
		i.InstallOptions = labelToPath
		i.InstallSelect.Options = options
		if label, ok := i.labelForPath(cleanDir); ok {
			return label
		}
	}

	base := launcher.String()
	if base == "" {
		base = core.LauncherUnknown.String()
	}
	label := base
	if hasLauncherOption(i.InstallOptions, base) || label == manualLabel {
		label = fmt.Sprintf("%s (%s)", base, cleanDir)
	}
	if i.InstallOptions == nil {
		i.InstallOptions = make(map[string]string)
	}
	i.InstallOptions[label] = cleanDir

	nextOptions := make([]string, 0, len(i.InstallSelect.Options)+1)
	for _, opt := range i.InstallSelect.Options {
		if opt == manualLabel {
			continue
		}
		nextOptions = append(nextOptions, opt)
	}
	nextOptions = append(nextOptions, label, manualLabel)
	i.InstallSelect.Options = nextOptions
	return label
}

func hasLauncherOption(options map[string]string, base string) bool {
	prefix := base + " ("
	for k := range options {
		if k == base || strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func (i *State) selectLauncher(s string) {
	i.ErrorText.Hide()
	if path, ok := i.InstallOptions[s]; ok {
		_ = i.SelectedGamePath.Set(path)
		return
	}

	beforePath, err := i.SelectedGamePath.Get()
	if err != nil {
		slog.Warn("Failed to get selected game path", "error", err)
	}
	beforeLabel, _ := i.labelForPath(beforePath)

	path, err := i.ExplorerOpenFile("Among Us", "Among Us.exe")
	if err != nil {
		slog.Info("File selection cancelled or failed", "error", err)
		i.InstallSelect.Selected = beforeLabel
		i.InstallSelect.Refresh()
		return
	}
	slog.Info("User selected game path", "path", path)
	dir := filepath.Dir(path)
	l := i.Core.DetectLauncherType(dir)
	_ = i.SelectedGamePath.Set(dir)
	label := i.ensureOptionForPath(dir, l)
	i.InstallSelect.Selected = label
	i.InstallSelect.Refresh()
}
