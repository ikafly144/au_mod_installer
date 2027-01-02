//go:build windows

package fyned2d

import (
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/driverkit"
)

type d2dClipboard struct {
	drv *d2dDriver
}

var _ fyne.Clipboard = (*d2dClipboard)(nil)

// NewClipboard returns a Win32 CF_UNICODETEXT clipboard implementation.
func NewClipboard() fyne.Clipboard {
	return &d2dClipboard{}
}

func newDriverClipboard(drv *d2dDriver) fyne.Clipboard {
	return &d2dClipboard{drv: drv}
}

func (c *d2dClipboard) resolvedDriver() *d2dDriver {
	if c != nil && c.drv != nil {
		return c.drv
	}
	return activeDriver
}

func (c *d2dClipboard) runOnMain(fn func()) {
	drv := c.resolvedDriver()
	if drv == nil || driverkit.IsMainGoroutine() {
		fn()
		return
	}
	drv.DoFromGoroutine(fn, true)
}

func (c *d2dClipboard) Content() string {
	var out string
	c.runOnMain(func() {
		avail, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText)
		if avail == 0 {
			return
		}
		var owner uintptr
		if drv := c.resolvedDriver(); drv != nil {
			owner = drv.clipboardOwnerHWND()
		}
		ok, _, _ := procOpenClipboard.Call(owner)
		if ok == 0 {
			return
		}
		defer func() {
			_, _, _ = procCloseClipboard.Call()
		}()

		hMem, _, _ := procGetClipboardData.Call(cfUnicodeText)
		if hMem == 0 {
			return
		}
		ptr, _, _ := procGlobalLock.Call(hMem)
		if ptr == 0 {
			return
		}
		defer func() {
			_, _, _ = procGlobalUnlock.Call(hMem)
		}()

		size, _, _ := procGlobalSize.Call(hMem)
		if size < 2 {
			return
		}
		u16 := make([]uint16, size/2)
		_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&u16[0])), ptr, uintptr(len(u16)*2))
		out = syscall.UTF16ToString(u16)
	})
	return out
}

func (c *d2dClipboard) SetContent(content string) {
	u16, err := syscall.UTF16FromString(content)
	if err != nil {
		fyne.LogError("fyned2d: clipboard UTF-16 encoding failed", err)
		return
	}
	c.runOnMain(func() {
		byteLen := uintptr(len(u16) * 2)

		hMem, _, allocErr := procGlobalAlloc.Call(gmemMoveable, byteLen)
		if hMem == 0 {
			fyne.LogError("fyned2d: GlobalAlloc failed for clipboard", allocErr)
			return
		}
		ptr, _, lockErr := procGlobalLock.Call(hMem)
		if ptr == 0 {
			fyne.LogError("fyned2d: GlobalLock failed for clipboard", lockErr)
			_, _, _ = procGlobalFree.Call(hMem)
			return
		}
		_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), byteLen)
		_, _, _ = procGlobalUnlock.Call(hMem)

		var owner uintptr
		if drv := c.resolvedDriver(); drv != nil {
			owner = drv.clipboardOwnerHWND()
		}
		ok, _, openErr := procOpenClipboard.Call(owner)
		if ok == 0 {
			fyne.LogError("fyned2d: OpenClipboard failed", openErr)
			_, _, _ = procGlobalFree.Call(hMem)
			return
		}
		defer func() {
			_, _, _ = procCloseClipboard.Call()
		}()

		emptied, _, emptyErr := procEmptyClipboard.Call()
		if emptied == 0 {
			fyne.LogError("fyned2d: EmptyClipboard failed", emptyErr)
			_, _, _ = procGlobalFree.Call(hMem)
			return
		}
		res, _, setErr := procSetClipboardData.Call(cfUnicodeText, hMem)
		if res == 0 {
			fyne.LogError("fyned2d: SetClipboardData failed", setErr)
			_, _, _ = procGlobalFree.Call(hMem)
		}
	})
}
