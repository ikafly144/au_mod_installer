//go:build windows && win32d2d

package main

import (
	"fyne.io/fyne/v2"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d"
)

func newFyneApp() fyne.App {
	return fyned2d.NewApp()
}
