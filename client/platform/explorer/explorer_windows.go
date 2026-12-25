//go:build windows

package explorer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/TheTitanrain/w32"
)

// OpenFile opens the native Windows file picker dialog.
func OpenFile(ownerHWND uintptr, title, fileType, ext string) (string, error) {
	buf := make([]uint16, w32.MAX_PATH)
	filter := unsafe.SliceData(utf16.Encode([]rune(fileType + " (" + ext + ")\000" + ext + "\000\000")))
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	ofn := &w32.OPENFILENAME{
		Owner:   w32.HWND(ownerHWND),
		File:    unsafe.SliceData(buf),
		MaxFile: uint32(len(buf)),
		Flags:   w32.OFN_FILEMUSTEXIST | w32.OFN_PATHMUSTEXIST | w32.OFN_NOCHANGEDIR,
		Filter:  filter,
		Title:   titlePtr,
	}
	ofn.StructSize = uint32(unsafe.Sizeof(*ofn))
	if !w32.GetOpenFileName(ofn) {
		return "", errors.New("file selection cancelled")
	}
	i := 0
	for i < len(buf) && buf[i] != 0 {
		i++
	}
	return syscall.UTF16ToString(buf[:i]), nil
}

// SaveFile opens the native Windows save file dialog.
func SaveFile(ownerHWND uintptr, title, fileType, ext, defaultFileName string) (string, error) {
	buf := make([]uint16, w32.MAX_PATH)
	if defaultFileName != "" {
		nameUTF16, convErr := syscall.UTF16FromString(defaultFileName)
		if convErr != nil {
			return "", fmt.Errorf("failed to encode default filename: %w", convErr)
		}
		copy(buf, nameUTF16)
	}
	filter := unsafe.SliceData(utf16.Encode([]rune(fileType + " (" + ext + ")\000" + ext + "\000\000")))
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	ofn := &w32.OPENFILENAME{
		Owner:   w32.HWND(ownerHWND),
		File:    unsafe.SliceData(buf),
		MaxFile: uint32(len(buf)),
		Flags:   w32.OFN_OVERWRITEPROMPT | w32.OFN_PATHMUSTEXIST | w32.OFN_NOCHANGEDIR,
		Filter:  filter,
		Title:   titlePtr,
	}
	ofn.StructSize = uint32(unsafe.Sizeof(*ofn))
	if !w32.GetSaveFileName(ofn) {
		return "", errors.New("file save cancelled")
	}
	i := 0
	for i < len(buf) && buf[i] != 0 {
		i++
	}
	return syscall.UTF16ToString(buf[:i]), nil
}

// OpenFolder opens path in Windows Explorer.
func OpenFolder(path string) error {
	if path == "" {
		return errors.New("folder path is empty")
	}
	cleanPath := filepath.Clean(path)
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("folder path is not accessible: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("path is not a directory: %s", cleanPath)
	}
	cmd := exec.Command("explorer.exe", cleanPath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to open folder in explorer: %w", err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
