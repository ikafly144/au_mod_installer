package explorer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"
)

func shouldRunFileDialogInline(ownerHWND uintptr, currentThreadID, ownerThreadID uint32) bool {
	return ownerHWND != 0 && ownerThreadID != 0 && currentThreadID == ownerThreadID
}

func copyUTF16Buffer(dst, src []uint16) {
	if len(dst) == 0 {
		return
	}
	n := copy(dst[:len(dst)-1], src)
	if n > 0 && n < len(src) && dst[n-1] >= 0xD800 && dst[n-1] <= 0xDBFF {
		n--
	}
	dst[n] = 0
}

func buildDialogFilterUTF16(fileType, ext string) []uint16 {
	return utf16.Encode([]rune(fileType + " (" + ext + ")\x00" + ext + "\x00\x00"))
}

func utf16BufferToString(buf []uint16) string {
	i := 0
	for i < len(buf) && buf[i] != 0 {
		i++
	}
	return string(utf16.Decode(buf[:i]))
}

func validateFolderPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("folder path is empty")
	}
	cleanPath := filepath.Clean(path)
	absPath, err := filepath.Abs(cleanPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve folder path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("folder path is not accessible: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path is not a directory: %s", absPath)
	}
	return absPath, nil
}
