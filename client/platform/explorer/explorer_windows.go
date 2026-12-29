//go:build windows

package explorer

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/TheTitanrain/w32"
	"golang.org/x/sys/windows"
)

const (
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	comSOK                  = 0x00000000
	comSFalse               = 0x00000001
	comRPCChangedMode       = 0x80010106
)

var (
	modOle32                       = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx             = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize             = modOle32.NewProc("CoUninitialize")
	modShell32                     = windows.NewLazySystemDLL("shell32.dll")
	procILCreateFromPathW          = modShell32.NewProc("ILCreateFromPathW")
	procILFree                     = modShell32.NewProc("ILFree")
	procSHOpenFolderAndSelectItems = modShell32.NewProc("SHOpenFolderAndSelectItems")
	modUser32                      = windows.NewLazySystemDLL("user32.dll")
	procGetWindowThreadProcessId   = modUser32.NewProc("GetWindowThreadProcessId")

	errCOMChangedMode = errors.New("COM apartment already initialized in a different mode")
)

func runOnSTAThread(fn func() error) error {
	var lastErr error
	for range 2 {
		errCh := make(chan error, 1)
		go func() {
			runtime.LockOSThread()
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
			switch uint32(hr) {
			case comSOK, comSFalse:
				defer runtime.UnlockOSThread()
				defer func() {
					_, _, _ = procCoUninitialize.Call()
				}()
			case comRPCChangedMode:
				// Leave this OS thread locked on exit so the Go runtime retires the MTA thread
				// instead of reusing it for subsequent STA work.
				errCh <- errCOMChangedMode
				return
			default:
				defer runtime.UnlockOSThread()
				errCh <- fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hr))
				return
			}
			errCh <- fn()
		}()
		lastErr = <-errCh
		if !errors.Is(lastErr, errCOMChangedMode) {
			return lastErr
		}
	}
	return lastErr
}

func windowThreadID(hwnd uintptr) uint32 {
	if hwnd == 0 {
		return 0
	}
	tid, _, _ := procGetWindowThreadProcessId.Call(hwnd, 0)
	return uint32(tid)
}

func runFileDialogOnSTA(ownerHWND uintptr, fn func(resolvedOwner uintptr) error) error {
	if ownerHWND != 0 {
		runtime.LockOSThread()
		curTID := windows.GetCurrentThreadId()
		ownerTID := windowThreadID(ownerHWND)
		if shouldRunFileDialogInline(ownerHWND, curTID, ownerTID) {
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
			switch uint32(hr) {
			case comSOK, comSFalse:
				defer runtime.UnlockOSThread()
				defer func() {
					_, _, _ = procCoUninitialize.Call()
				}()
				return fn(ownerHWND)
			case comRPCChangedMode:
				// Avoid deadlocking the MTA caller thread by running ownerless on a fresh STA thread.
				runtime.UnlockOSThread()
				return runOnSTAThread(func() error {
					return fn(0)
				})
			default:
				runtime.UnlockOSThread()
				return fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hr))
			}
		}
		runtime.UnlockOSThread()
	}
	return runOnSTAThread(func() error {
		return fn(ownerHWND)
	})
}

// OpenFile opens the native Windows file picker dialog.
func OpenFile(ownerHWND uintptr, title, fileType, ext string) (string, error) {
	buf := make([]uint16, w32.MAX_PATH)
	filterSlice := buildDialogFilterUTF16(fileType, ext)
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	ofn := &w32.OPENFILENAME{
		Owner:   w32.HWND(ownerHWND),
		File:    unsafe.SliceData(buf),
		MaxFile: uint32(len(buf)),
		Flags:   w32.OFN_FILEMUSTEXIST | w32.OFN_PATHMUSTEXIST | w32.OFN_NOCHANGEDIR,
		Filter:  unsafe.SliceData(filterSlice),
		Title:   titlePtr,
	}
	ofn.StructSize = uint32(unsafe.Sizeof(*ofn))

	var ok bool
	var extErr uint
	err = runFileDialogOnSTA(ownerHWND, func(resolvedOwner uintptr) error {
		ofn.Owner = w32.HWND(resolvedOwner)
		ok = w32.GetOpenFileName(ofn)
		if !ok {
			extErr = w32.CommDlgExtendedError()
		}
		return nil
	})
	runtime.KeepAlive(buf)
	runtime.KeepAlive(filterSlice)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(ofn)
	if err != nil {
		return "", fmt.Errorf("failed to initialize file picker dialog: %w", err)
	}
	if !ok {
		if extErr != 0 {
			return "", fmt.Errorf("file picker dialog failed: 0x%04x", extErr)
		}
		return "", errors.New("file selection cancelled")
	}
	return utf16BufferToString(buf), nil
}

// SaveFile opens the native Windows save file dialog.
func SaveFile(ownerHWND uintptr, title, fileType, ext, defaultFileName string) (string, error) {
	buf := make([]uint16, w32.MAX_PATH)
	if defaultFileName != "" {
		nameUTF16, convErr := syscall.UTF16FromString(defaultFileName)
		if convErr != nil {
			return "", fmt.Errorf("failed to encode default filename: %w", convErr)
		}
		copyUTF16Buffer(buf, nameUTF16)
	}
	filterSlice := buildDialogFilterUTF16(fileType, ext)
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	ofn := &w32.OPENFILENAME{
		Owner:   w32.HWND(ownerHWND),
		File:    unsafe.SliceData(buf),
		MaxFile: uint32(len(buf)),
		Flags:   w32.OFN_OVERWRITEPROMPT | w32.OFN_PATHMUSTEXIST | w32.OFN_NOCHANGEDIR,
		Filter:  unsafe.SliceData(filterSlice),
		Title:   titlePtr,
	}
	ofn.StructSize = uint32(unsafe.Sizeof(*ofn))

	var ok bool
	var extErr uint
	err = runFileDialogOnSTA(ownerHWND, func(resolvedOwner uintptr) error {
		ofn.Owner = w32.HWND(resolvedOwner)
		ok = w32.GetSaveFileName(ofn)
		if !ok {
			extErr = w32.CommDlgExtendedError()
		}
		return nil
	})
	runtime.KeepAlive(buf)
	runtime.KeepAlive(filterSlice)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(ofn)
	if err != nil {
		return "", fmt.Errorf("failed to initialize save file dialog: %w", err)
	}
	if !ok {
		if extErr != 0 {
			return "", fmt.Errorf("save file dialog failed: 0x%04x", extErr)
		}
		return "", errors.New("file save cancelled")
	}
	return utf16BufferToString(buf), nil
}

// OpenFolder opens path in Windows Explorer using the Shell API, activating an existing
// Explorer window for the same folder instead of spawning a direct explorer.exe child process.
func OpenFolder(path string) error {
	absPath, err := validateFolderPath(path)
	if err != nil {
		return err
	}

	if err := openFolderWithShellAPI(absPath); err == nil {
		return nil
	}
	if err := shellExecuteOpen(absPath); err != nil {
		return fmt.Errorf("failed to open folder in explorer: %w", err)
	}
	return nil
}

func openFolderWithShellAPI(absPath string) error {
	pathPtr, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return err
	}
	err = runOnSTAThread(func() error {
		pidl, _, _ := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(pathPtr)))
		if pidl == 0 {
			return errors.New("ILCreateFromPathW returned null PIDL")
		}
		defer func() {
			_, _, _ = procILFree.Call(pidl)
		}()

		hr, _, _ := procSHOpenFolderAndSelectItems.Call(pidl, 0, 0, 0)
		if int32(hr) < 0 {
			return fmt.Errorf("SHOpenFolderAndSelectItems failed: 0x%08x", uint32(hr))
		}
		return nil
	})
	runtime.KeepAlive(pathPtr)
	return err
}

func shellExecuteOpen(absPath string) error {
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	pathPtr, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return err
	}
	err = windows.ShellExecute(0, verbPtr, pathPtr, nil, nil, windows.SW_SHOWNORMAL)
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(pathPtr)
	return err
}
