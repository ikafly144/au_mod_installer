package win32ext

import (
	"image/color"

	"fyne.io/fyne/v2"
)

// BackdropType identifies a Windows 11 DWM system backdrop material.
type BackdropType int32

const (
	BackdropNone    BackdropType = 0
	BackdropMica    BackdropType = 1
	BackdropAcrylic BackdropType = 2
	BackdropMicaAlt BackdropType = 3
)

// TitleBarConfig configures the optional integrated custom title bar on Win32 windows.
type TitleBarConfig struct {
	Enabled               bool
	HeightDIP             float32
	CaptionButtonWidthDIP float32
	// TransparentBackdrop clears the swap chain transparently and switches text rendering
	// to grayscale AA so DWM Mica shows through. When false, the window keeps an opaque
	// background with ClearType subpixel rendering.
	TransparentBackdrop bool
	// HeightProvider optionally returns the dynamic title bar height in DIPs.
	HeightProvider func() float32
	// IsInteractive optionally reports whether a DIP position inside the title bar
	// should stay HTCLIENT instead of draggable HTCAPTION.
	IsInteractive func(pos fyne.Position) bool
}

// Win32Window exposes optional Windows 11 native integration hooks implemented by fyned2d.
type Win32Window interface {
	SetBackdrop(kind BackdropType, darkMode bool) error
	SetWindowColors(caption, text, border color.Color) error
	SetCustomTitleBar(cfg TitleBarConfig)
	SkipResizeNudge() bool
}

const (
	DropEffectNone uint32 = 0
	DropEffectCopy uint32 = 1
	DropEffectLink uint32 = 4
)

// OLEDropPayload carries files (UTF-8 paths) and/or text extracted from an OLE IDataObject.
type OLEDropPayload struct {
	Files []string
	Text  string
}

// OLEDropHandler receives OLE IDropTarget lifecycle events from the native window.
// Callbacks run on the Win32 STA thread and should dispatch UI work asynchronously.
type OLEDropHandler interface {
	OnDragEnter(payload OLEDropPayload, allowed uint32) uint32
	OnDragLeave()
	OnDrop(payload OLEDropPayload, allowed uint32) uint32
}

// OLEDragDropWindow allows attaching a single native OLE IDropTarget handler to the window.
type OLEDragDropWindow interface {
	SetOLEDragDropHandler(h OLEDropHandler) error
}
