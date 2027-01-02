//go:build windows && !win32d2d

package main

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
)

func newFyneApp() fyne.App {
	return app.New()
}
