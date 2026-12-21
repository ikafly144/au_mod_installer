//go:build windows

package modmgr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// EnsureGameDataJunction ensures <profileDir>\Among Us_Data is an NTFS directory
// junction pointing to <gamePath>\Among Us_Data.
// If gamePath is empty, this is a no-op so existing junctions are preserved during sync.
// Real non-junction directories are never removed or replaced.
func EnsureGameDataJunction(profileDir, gamePath string) error {
	if strings.TrimSpace(gamePath) == "" {
		return nil
	}
	return ensureGameDataJunctionToTarget(profileDir, filepath.Join(gamePath, GameDataDirName))
}

func ensureGameDataJunctionToTarget(profileDir, targetDataDir string) error {
	if strings.TrimSpace(targetDataDir) == "" {
		return fmt.Errorf("game data target path is empty")
	}

	src, err := filepath.Abs(filepath.Clean(targetDataDir))
	if err != nil {
		return fmt.Errorf("failed to resolve game data path: %w", err)
	}
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("game data directory not accessible (%s): %w", src, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("game data path is not a directory: %s", src)
	}

	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return fmt.Errorf("failed to create profile directory: %w", err)
	}
	dst, err := filepath.Abs(filepath.Clean(filepath.Join(profileDir, GameDataDirName)))
	if err != nil {
		return fmt.Errorf("failed to resolve junction path: %w", err)
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return fmt.Errorf("invalid junction path %q: %w", dst, err)
	}

	attrs, err := windows.GetFileAttributes(dstPtr)
	if err == nil {
		if (attrs & windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 {
			return fmt.Errorf("refusing to replace existing non-junction path: %s", dst)
		}
		curTarget, readErr := readJunctionTarget(dst)
		if readErr != nil {
			return fmt.Errorf("refusing to replace non-mount-point reparse point (%s): %w", dst, readErr)
		}
		if normalizeWindowsPathForCompare(curTarget) == normalizeWindowsPathForCompare(src) {
			return nil
		}
		// Remove only the mount point itself, never its target contents.
		if rmErr := windows.RemoveDirectory(dstPtr); rmErr != nil {
			return fmt.Errorf("failed to remove outdated game data junction (%s): %w", dst, rmErr)
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return fmt.Errorf("failed to inspect junction path (%s): %w", dst, err)
	}

	return createJunction(dstPtr, dst, src)
}

func getGameDataJunctionTarget(profileDir string) (string, bool, error) {
	dst := filepath.Clean(filepath.Join(profileDir, GameDataDirName))
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return "", false, fmt.Errorf("invalid junction path %q: %w", dst, err)
	}

	attrs, err := windows.GetFileAttributes(dstPtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("failed to inspect junction path (%s): %w", dst, err)
	}
	if (attrs & windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 {
		return "", false, nil
	}
	target, err := readJunctionTarget(dst)
	if err != nil {
		return "", false, nil
	}
	return target, true, nil
}

// RemoveGameDataJunction removes <profileDir>\Among Us_Data only when it is an
// NTFS directory junction (IO_REPARSE_TAG_MOUNT_POINT). Real directories and
// other reparse points are left untouched.
func RemoveGameDataJunction(profileDir string) error {
	dst := filepath.Clean(filepath.Join(profileDir, GameDataDirName))
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return fmt.Errorf("invalid junction path %q: %w", dst, err)
	}

	attrs, err := windows.GetFileAttributes(dstPtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("failed to inspect junction path (%s): %w", dst, err)
	}
	if (attrs & windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 {
		return nil
	}
	if _, err := readJunctionTarget(dst); err != nil {
		return nil
	}
	if err := windows.RemoveDirectory(dstPtr); err != nil {
		return fmt.Errorf("failed to remove game data junction (%s): %w", dst, err)
	}
	return nil
}

func createJunction(dstPtr *uint16, dst, src string) error {
	buf, err := encodeMountPointReparseData(src)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(dstPtr, nil); err != nil {
		return fmt.Errorf("failed to create junction directory (%s): %w", dst, err)
	}

	handle, err := windows.CreateFile(
		dstPtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		_ = windows.RemoveDirectory(dstPtr)
		return fmt.Errorf("failed to open junction directory for reparse setup (%s): %w", dst, err)
	}

	var bytesReturned uint32
	ioErr := windows.DeviceIoControl(
		handle,
		windows.FSCTL_SET_REPARSE_POINT,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&bytesReturned,
		nil,
	)
	closeErr := windows.CloseHandle(handle)
	if ioErr != nil {
		_ = windows.RemoveDirectory(dstPtr)
		return fmt.Errorf("failed to set mount point reparse data (%s -> %s): %w", dst, src, ioErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close junction handle (%s): %w", dst, closeErr)
	}
	return nil
}

func readJunctionTarget(path string) (string, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)

	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		handle,
		windows.FSCTL_GET_REPARSE_POINT,
		nil,
		0,
		&buf[0],
		uint32(len(buf)),
		&bytesReturned,
		nil,
	); err != nil {
		return "", err
	}
	return decodeMountPointReparseData(buf[:bytesReturned])
}
