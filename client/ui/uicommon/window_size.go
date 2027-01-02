package uicommon

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
)

const (
	BaseWindowWidth     = float32(880)
	MinWindowWidth      = float32(840)
	BaseWindowHeight    = float32(720)
	MinWindowHeight     = float32(600)
	FriendsSidebarWidth = float32(280)

	preferenceMainWindowWidth  = "ui.main_window_width"
	preferenceMainWindowHeight = "ui.main_window_height"
)

// OpaqueColorOver composites fg over bg and returns an opaque RGB color suitable for Win32 COLORREF.
// If fg is nil, opaque bg is returned; if bg is nil, black is used as the backdrop.
func OpaqueColorOver(fg, bg color.Color) color.NRGBA {
	var br, bgc, bb uint32
	if bg != nil {
		br, bgc, bb, _ = bg.RGBA()
	}
	if fg == nil {
		return color.NRGBA{
			R: uint8(br >> 8),
			G: uint8(bgc >> 8),
			B: uint8(bb >> 8),
			A: 255,
		}
	}
	fr, fgC, fb, fa := fg.RGBA()
	invA := 0xFFFF - fa
	r := fr + (br*invA+0x7FFF)/0xFFFF
	g := fgC + (bgc*invA+0x7FFF)/0xFFFF
	b := fb + (bb*invA+0x7FFF)/0xFFFF
	return color.NRGBA{
		R: uint8(min(r>>8, 255)),
		G: uint8(min(g>>8, 255)),
		B: uint8(min(b>>8, 255)),
		A: 255,
	}
}

func ScaledMainWindowSize(scale float32) fyne.Size {
	if scale <= 0 {
		scale = 1
	}
	return fyne.NewSize(
		max(BaseWindowWidth*scale, MinWindowWidth),
		max(BaseWindowHeight*scale, MinWindowHeight),
	)
}

// NewFixedWidthContainer constrains content to an exact width while preserving its minimum height.
func NewFixedWidthContainer(width float32, content fyne.CanvasObject) fyne.CanvasObject {
	return container.New(&fixedWidthLayout{width: width}, content)
}

type fixedWidthLayout struct {
	width float32
}

func (l *fixedWidthLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var minH float32
	for _, o := range objects {
		if o != nil {
			minH = max(minH, o.MinSize().Height)
		}
	}
	return fyne.NewSize(l.width, minH)
}

func (l *fixedWidthLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, o := range objects {
		if o != nil {
			o.Move(fyne.NewPos(0, 0))
			o.Resize(size)
		}
	}
}

// ClampMainWindowSize computes the restored window size, clamping saved
// dimensions to at least MinWindowWidth x MinWindowHeight (and contentMin).
func ClampMainWindowSize(saved, contentMin fyne.Size) (size fyne.Size, usedDefault bool) {
	if saved.Width <= 0 || saved.Height <= 0 {
		return fyne.NewSize(
			max(contentMin.Width, BaseWindowWidth),
			max(contentMin.Height, BaseWindowHeight),
		), true
	}
	return fyne.NewSize(
		max(saved.Width, MinWindowWidth, contentMin.Width),
		max(saved.Height, MinWindowHeight, contentMin.Height),
	), false
}

// SettingsModalSize returns the overlay modal size (~90% of window dimensions).
func SettingsModalSize(windowSize fyne.Size) fyne.Size {
	if windowSize.Width <= 0 || windowSize.Height <= 0 {
		return fyne.NewSize(780, 620)
	}
	const margin = float32(24)
	maxW := max(windowSize.Width-margin, float32(1))
	maxH := max(windowSize.Height-margin, float32(1))
	targetW := windowSize.Width * 0.90
	targetH := windowSize.Height * 0.90
	minW := min(float32(640), maxW)
	minH := min(float32(480), maxH)
	w := min(max(targetW, minW), maxW)
	h := min(max(targetH, minH), maxH)
	return fyne.NewSize(w, h)
}

// ClampPopupPosition keeps a popup of popupSize within canvasSize bounds.
func ClampPopupPosition(pos fyne.Position, popupSize, canvasSize fyne.Size) fyne.Position {
	const pad = float32(8)
	x := pos.X
	y := pos.Y
	if canvasSize.Width > 0 {
		maxX := max(canvasSize.Width-popupSize.Width-pad, pad)
		if x > maxX {
			x = maxX
		}
		if x < pad {
			x = pad
		}
	}
	if canvasSize.Height > 0 {
		maxY := max(canvasSize.Height-popupSize.Height-pad, pad)
		if y > maxY {
			y = maxY
		}
		if y < pad {
			y = pad
		}
	}
	return fyne.NewPos(x, y)
}

func ApplyScaledMainWindowSize(w fyne.Window, scale float32) {
	if w == nil {
		return
	}
	size := ScaledMainWindowSize(scale)
	fyne.Do(func() {
		if c := w.Canvas(); c != nil {
			c.Refresh(w.Content())
		}
		w.Resize(size)
		nudgeWindowPosition(w)
	})
}

func RestoreMainWindowSize(w fyne.Window) (defaultSize bool) {
	if w == nil {
		return false
	}
	prefs := fyne.CurrentApp().Preferences()
	width := float32(prefs.FloatWithFallback(preferenceMainWindowWidth, 0))
	height := float32(prefs.FloatWithFallback(preferenceMainWindowHeight, 0))
	var contentMin fyne.Size
	if content := w.Content(); content != nil {
		contentMin = content.MinSize()
	}
	size, usedDefault := ClampMainWindowSize(fyne.NewSize(width, height), contentMin)
	w.Resize(size)
	return usedDefault
}

func SaveMainWindowSize(w fyne.Window) {
	if w == nil {
		return
	}
	var size fyne.Size
	if canvas := w.Canvas(); canvas != nil {
		size = canvas.Size()
	}
	if (size.Width <= 0 || size.Height <= 0) && w.Content() != nil {
		size = w.Content().Size()
	}
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	prefs := fyne.CurrentApp().Preferences()
	prefs.SetFloat(preferenceMainWindowWidth, float64(size.Width))
	prefs.SetFloat(preferenceMainWindowHeight, float64(size.Height))
}
