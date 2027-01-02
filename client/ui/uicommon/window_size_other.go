//go:build !windows

package uicommon

import "fyne.io/fyne/v2"

func nudgeWindowPosition(_ fyne.Window) {}

func queryWindowPlacementState(w fyne.Window) (WindowPlacementState, bool) {
	if w == nil {
		return WindowPlacementState{}, false
	}
	return WindowPlacementState{FullScreen: w.FullScreen()}, true
}

func queryMonitorWorkAreaDIP(_ fyne.Window) fyne.Size {
	return fyne.Size{}
}

func maximizeMainWindow(_ fyne.Window) {}

// BringMainWindowToFront is a no-op on non-Windows platforms.
func BringMainWindowToFront(_ fyne.Window) {}
