package versioning

import "strings"

// NormalizeLauncherVersion trims whitespace and maps unset or development build
// markers ("", "(devel)", "unknown") to the empty string.
func NormalizeLauncherVersion(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || strings.EqualFold(trimmed, "(devel)") || strings.EqualFold(trimmed, "unknown") {
		return ""
	}
	return trimmed
}

// IsDevLauncherVersion reports whether v represents an unversioned or local
// development launcher build.
func IsDevLauncherVersion(v string) bool {
	return NormalizeLauncherVersion(v) == ""
}

// CheckLauncherVersionMatch checks whether roomVersion matches localVersion.
// Local development builds skip verification; otherwise a missing roomVersion
// (legacy host) is rejected as a mismatch and non-empty versions must match exactly.
func CheckLauncherVersionMatch(roomVersion, localVersion string) (matched bool, normalizedRoom, normalizedLocal string) {
	normalizedLocal = NormalizeLauncherVersion(localVersion)
	normalizedRoom = NormalizeLauncherVersion(roomVersion)
	if normalizedLocal == "" {
		return true, normalizedRoom, ""
	}
	if normalizedRoom == "" {
		return false, "", normalizedLocal
	}
	return normalizedRoom == normalizedLocal, normalizedRoom, normalizedLocal
}
