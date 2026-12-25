//go:build !windows

package explorer

import "errors"

// OpenFile is not implemented on non-Windows platforms.
func OpenFile(_ uintptr, _, _, _ string) (string, error) {
	return "", errors.New("file explorer is not implemented on this platform")
}

// SaveFile is not implemented on non-Windows platforms.
func SaveFile(_ uintptr, _, _, _, _ string) (string, error) {
	return "", errors.New("file explorer is not implemented on this platform")
}

// OpenFolder is not implemented on non-Windows platforms.
func OpenFolder(_ string) error {
	return errors.New("file explorer is not implemented on this platform")
}
