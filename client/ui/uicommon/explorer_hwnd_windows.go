//go:build windows

package uicommon

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
)

func nativeWindowHWND(win fyne.Window) uintptr {
	var hwnd uintptr
	if w, ok := win.(driver.NativeWindow); ok {
		w.RunNative(func(context any) {
			if window, ok := context.(driver.WindowsWindowContext); ok {
				hwnd = window.HWND
			}
		})
	}
	return hwnd
}
