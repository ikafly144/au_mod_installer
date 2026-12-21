//go:build !windows

package modmgr

// EnsureGameDataJunction is a no-op on non-Windows platforms.
func EnsureGameDataJunction(profileDir, gamePath string) error {
	return nil
}

// RemoveGameDataJunction is a no-op on non-Windows platforms.
func RemoveGameDataJunction(profileDir string) error {
	return nil
}
