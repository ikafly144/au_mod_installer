//go:build windows

package fyned2d

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/lang"
)

type d2dDevice struct{}

var _ fyne.Device = (*d2dDevice)(nil)

func (*d2dDevice) Orientation() fyne.DeviceOrientation {
	return fyne.OrientationHorizontalLeft
}

func (*d2dDevice) IsMobile() bool {
	return false
}

func (*d2dDevice) IsBrowser() bool {
	return false
}

func (*d2dDevice) HasKeyboard() bool {
	return true
}

func (*d2dDevice) SystemScaleForWindow(w fyne.Window) float32 {
	if dw, ok := w.(*d2dWindow); ok && dw.dpi > 0 {
		return dw.dpi / 96.0
	}
	return 1.0
}

func (*d2dDevice) Locale() fyne.Locale {
	return lang.SystemLocale()
}
