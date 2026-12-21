package versioning

import (
	"debug/buildinfo"
	"fmt"
	"runtime/debug"
)

// ExtractBuildInfoVersion returns the normalized main module version from a
// Go binary's debug.BuildInfo. Unset or development markers ("", "(devel)",
// "unknown") normalize to "".
func ExtractBuildInfoVersion(info *debug.BuildInfo) string {
	if info == nil {
		return ""
	}
	return NormalizeLauncherVersion(info.Main.Version)
}

// ReadBinaryVersion reads embedded Go build info from the executable at path
// and returns its normalized main module version.
func ReadBinaryVersion(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("binary path is empty")
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", err
	}
	return ExtractBuildInfoVersion(info), nil
}
