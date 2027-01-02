//go:build windows

package fyned2d

import (
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
)

type d2dClipboard struct{}

var _ fyne.Clipboard = (*d2dClipboard)(nil)

// NewClipboard returns a Win32 CF_UNICODETEXT clipboard implementation.
func NewClipboard() fyne.Clipboard {
	return &d2dClipboard{}
}

func (*d2dClipboard) Content() string {
	avail, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText)
	if avail == 0 {
		return ""
	}
	ok, _, _ := procOpenClipboard.Call(0)
	if ok == 0 {
		return ""
	}
	defer func() {
		_, _, _ = procCloseClipboard.Call()
	}()

	hMem, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return ""
	}
	defer func() {
		_, _, _ = procGlobalUnlock.Call(hMem)
	}()

	size, _, _ := procGlobalSize.Call(hMem)
	if size < 2 {
		return ""
	}
	u16 := make([]uint16, size/2)
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&u16[0])), ptr, uintptr(len(u16)*2))
	return syscall.UTF16ToString(u16)
}

func (*d2dClipboard) SetContent(content string) {
	u16, err := syscall.UTF16FromString(content)
	if err != nil {
		return
	}
	byteLen := uintptr(len(u16) * 2)

	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), byteLen)
	_, _, _ = procGlobalUnlock.Call(hMem)

	ok, _, _ := procOpenClipboard.Call(0)
	if ok == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return
	}
	defer func() {
		_, _, _ = procCloseClipboard.Call()
	}()

	_, _, _ = procEmptyClipboard.Call()
	res, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	if res == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
	}
}
