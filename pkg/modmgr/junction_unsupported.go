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

func ensureGameDataJunctionToTarget(profileDir, targetDataDir string) error {
	return nil
}

func getGameDataJunctionTarget(profileDir string) (string, bool, error) {
	return "", false, nil
}
