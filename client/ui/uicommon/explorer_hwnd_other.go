//go:build !windows

package uicommon

import "fyne.io/fyne/v2"

func nativeWindowHWND(_ fyne.Window) uintptr {
	return 0
}
