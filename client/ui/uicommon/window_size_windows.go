//go:build windows

package uicommon

import (
	"log/slog"
	"unsafe"

	"fyne.io/fyne/v2"
	"github.com/zzl/go-win32api/v2/win32"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/win32ext"
)

func nudgeWindowPosition(w fyne.Window) {
	if ext, ok := w.(win32ext.Win32Window); ok && ext.SkipResizeNudge() {
		return
	}
	hwndValue, err := nativeHWNDFromFyneWindow(w)
	if err != nil || hwndValue == 0 {
		if err != nil {
			slog.Debug("Failed to get native HWND for window nudge", "error", err)
		}
		return
	}
	hwnd := win32.HWND(hwndValue)

	var rect win32.RECT
	if ok, winErr := win32.GetWindowRect(hwnd, &rect); ok == win32.FALSE {
		slog.Debug("GetWindowRect failed for window nudge", "error", winErr)
		return
	}

	x := rect.Left
	y := rect.Top
	flags := win32.SWP_NOSIZE | win32.SWP_NOZORDER | win32.SWP_NOACTIVATE | win32.SWP_NOSENDCHANGING
	if ok, winErr := win32.SetWindowPos(hwnd, 0, x+1, y+1, 0, 0, flags); ok == win32.FALSE {
		slog.Debug("SetWindowPos first nudge failed", "error", winErr)
		return
	}
	if ok, winErr := win32.SetWindowPos(hwnd, 0, x, y, 0, 0, flags); ok == win32.FALSE {
		slog.Debug("SetWindowPos restore nudge failed", "error", winErr)
	}
}

func queryWindowPlacementStateForHWND(hwnd win32.HWND) WindowPlacementState {
	var st WindowPlacementState
	st.Maximized = win32.IsZoomed(hwnd) != win32.FALSE
	st.Minimized = win32.IsIconic(hwnd) != win32.FALSE

	wp := win32.WINDOWPLACEMENT{Length: uint32(unsafe.Sizeof(win32.WINDOWPLACEMENT{}))}
	if ok, winErr := win32.GetWindowPlacement(hwnd, &wp); ok != win32.FALSE {
		if wp.ShowCmd == win32.SW_SHOWMAXIMIZED {
			st.Maximized = true
		}
		if wp.ShowCmd == win32.SW_SHOWMINIMIZED {
			st.Minimized = true
			if wp.Flags&win32.WPF_RESTORETOMAXIMIZED != 0 {
				st.Maximized = true
			}
		}
	} else {
		slog.Debug("GetWindowPlacement failed", "error", winErr)
	}
	return st
}

func queryWindowPlacementState(w fyne.Window) WindowPlacementState {
	var st WindowPlacementState
	if w == nil {
		return st
	}
	st.FullScreen = w.FullScreen()
	hwndValue, err := nativeHWNDFromFyneWindow(w)
	if err != nil || hwndValue == 0 {
		return st
	}
	hwndState := queryWindowPlacementStateForHWND(win32.HWND(hwndValue))
	hwndState.FullScreen = st.FullScreen
	return hwndState
}

func queryMonitorWorkAreaDIP(w fyne.Window) fyne.Size {
	if w == nil {
		return fyne.Size{}
	}
	hwndValue, err := nativeHWNDFromFyneWindow(w)
	if err != nil || hwndValue == 0 {
		return fyne.Size{}
	}
	hMonitor := win32.MonitorFromWindow(win32.HWND(hwndValue), win32.MONITOR_DEFAULTTONEAREST)
	if hMonitor == 0 {
		return fyne.Size{}
	}
	mi := win32.MONITORINFO{CbSize: uint32(unsafe.Sizeof(win32.MONITORINFO{}))}
	if win32.GetMonitorInfoW(hMonitor, &mi) == win32.FALSE {
		return fyne.Size{}
	}
	scale := float32(1)
	if c := w.Canvas(); c != nil && c.Scale() > 0 {
		scale = c.Scale()
	}
	return fyne.NewSize(
		float32(mi.RcWork.Right-mi.RcWork.Left)/scale,
		float32(mi.RcWork.Bottom-mi.RcWork.Top)/scale,
	)
}

func maximizeMainWindow(w fyne.Window) {
	hwndValue, err := nativeHWNDFromFyneWindow(w)
	if err != nil || hwndValue == 0 {
		if err != nil {
			slog.Debug("Failed to get native HWND for maximize", "error", err)
		}
		return
	}
	win32.ShowWindow(win32.HWND(hwndValue), win32.SW_MAXIMIZE)
}

// BringMainWindowToFront shows and focuses the window without un-maximizing it.
func BringMainWindowToFront(w fyne.Window) {
	hwndValue, err := nativeHWNDFromFyneWindow(w)
	if err != nil || hwndValue == 0 {
		if err != nil {
			slog.Debug("Failed to get native HWND for BringMainWindowToFront", "error", err)
		}
		return
	}
	hwnd := win32.HWND(hwndValue)
	if win32.IsIconic(hwnd) != win32.FALSE {
		win32.ShowWindow(hwnd, win32.SW_RESTORE)
	} else {
		st := queryWindowPlacementStateForHWND(hwnd)
		if st.Maximized {
			win32.ShowWindow(hwnd, win32.SW_SHOWMAXIMIZED)
		} else {
			win32.ShowWindow(hwnd, win32.SW_SHOW)
		}
	}
	_, _ = win32.SetWindowPos(hwnd, win32.HWND_TOPMOST, 0, 0, 0, 0, win32.SWP_NOMOVE|win32.SWP_NOSIZE|win32.SWP_SHOWWINDOW)
	_, _ = win32.SetWindowPos(hwnd, win32.HWND_NOTOPMOST, 0, 0, 0, 0, win32.SWP_NOMOVE|win32.SWP_NOSIZE|win32.SWP_SHOWWINDOW)
	win32.SetForegroundWindow(hwnd)
	_, _ = win32.BringWindowToTop(hwnd)
}
