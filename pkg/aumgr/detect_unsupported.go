//go:build !windows

package aumgr

func collectCandidateInstallations() []DetectedInstallation {
	return nil
}

func detectLauncherFromMetadata(_ string) LauncherType {
	return LauncherUnknown
}
