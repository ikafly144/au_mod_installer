package explorer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"
)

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
