//go:build windows

package fyned2d

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
)

// NewApp creates a Fyne application backed by the Win32 + Direct2D/DirectComposition driver.
func NewApp() fyne.App {
	return NewAppWithID("")
}

// NewAppWithID creates a Fyne application backed by the Win32 + Direct2D/DirectComposition driver
// with the specified unique ID.
func NewAppWithID(id string) fyne.App {
	drv := NewDriver().(*d2dDriver)
	return app.NewWithDriver(drv, newDriverClipboard(drv), id)
}
