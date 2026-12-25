//go:build !windows

package autostart

// IsAutoStartEnabled checks if the application is set to launch on startup.
func IsAutoStartEnabled() bool {
	return false
}

// SetAutoStartEnabled enables or disables launching the application on startup.
func SetAutoStartEnabled(enabled bool, startSilent bool) error {
	return nil
}

// SyncAutoStart ensures the startup entry matches the preference.
func SyncAutoStart(enabled bool, startSilent bool) {
}
