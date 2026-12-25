//go:build !windows

package clipboard

import "errors"

func SetFile(path string) error {
	return errors.New("native file clipboard is not implemented on this platform")
}
