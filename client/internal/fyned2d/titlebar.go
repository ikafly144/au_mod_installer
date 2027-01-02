package fyned2d

import (
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

// TitleBarHit classifies a hit-test point within a custom title bar window.
type TitleBarHit int32

const (
	TitleBarHitClient TitleBarHit = iota
	TitleBarHitCaption
	TitleBarHitMinButton
	TitleBarHitMaxButton
	TitleBarHitClose
	TitleBarHitTop
	TitleBarHitTopLeft
	TitleBarHitTopRight
)

// HitTestTitleBar maps client-relative pixel coordinates to a custom title bar hit zone.
// When zoomed (maximized), the top resize border is disabled so Fitts's Law applies to
// the top-right close button. Caption buttons are checked before isInteractive.
func HitTestTitleBar(ptX, ptY, winW int32, dpi, canvasScale float32, zoomed bool, barHDIP, btnWDIP float32, isInteractive bool) TitleBarHit {
	if dpi <= 0 {
		dpi = 96.0
	}
	if canvasScale <= 0 {
		canvasScale = 1.0
	}
	if barHDIP <= 0 {
		barHDIP = 46.0
	}
	if btnWDIP <= 0 {
		btnWDIP = 46.0
	}

	if !zoomed {
		resizeBorderPx := max(int32(math.Round(6.0*float64(dpi)/96.0)), 4)
		if ptY >= 0 && ptY < resizeBorderPx {
			switch {
			case ptX < resizeBorderPx:
				return TitleBarHitTopLeft
			case ptX >= winW-resizeBorderPx:
				return TitleBarHitTopRight
			default:
				return TitleBarHitTop
			}
		}
	}

	yDIP := float32(ptY) / canvasScale
	if yDIP < 0 || yDIP >= barHDIP {
		return TitleBarHitClient
	}

	wDIP := float32(winW) / canvasScale
	xDIP := float32(ptX) / canvasScale
	closeX := wDIP - btnWDIP
	maxX := closeX - btnWDIP
	minX := maxX - btnWDIP
	switch {
	case xDIP >= closeX && xDIP <= wDIP:
		return TitleBarHitClose
	case xDIP >= maxX && xDIP < closeX:
		return TitleBarHitMaxButton
	case xDIP >= minX && xDIP < maxX:
		return TitleBarHitMinButton
	}

	if isInteractive {
		return TitleBarHitClient
	}
	return TitleBarHitCaption
}

// CaptionPalette holds theme-matched fill and glyph colors for custom caption buttons.
type CaptionPalette struct {
	MinFill     native.Color
	MaxFill     native.Color
	CloseFill   native.Color
	Glyph       native.Color
	CloseGlyph  native.Color
	RestoreMask native.Color
}

func blendOver(fg, bg native.Color) native.Color {
	a := fg.A
	if a <= 0 {
		return native.Color{R: bg.R, G: bg.G, B: bg.B, A: 1}
	}
	if a >= 1 {
		return native.Color{R: fg.R, G: fg.G, B: fg.B, A: 1}
	}
	return native.Color{
		R: fg.R*a + bg.R*(1-a),
		G: fg.G*a + bg.G*(1-a),
		B: fg.B*a + bg.B*(1-a),
		A: 1,
	}
}

// ComputeCaptionPalette derives Win11-style caption button colors from bg and focus/hover/press state.
func ComputeCaptionPalette(bg color.Color, focused bool, hovered, pressed TitleBarHit) CaptionPalette {
	base := native.ColorFromGo(bg)
	base.A = 1

	isLight := false
	if bg != nil {
		r, g, b, _ := bg.RGBA()
		isLight = (r+g+b)/3 > 0x8000
	}

	var hoverFill, pressFill, glyph native.Color
	if isLight {
		hoverFill = native.Color{R: 0, G: 0, B: 0, A: 0.055}
		pressFill = native.Color{R: 0, G: 0, B: 0, A: 0.10}
		glyph = native.Color{R: 0.10, G: 0.10, B: 0.10, A: 0.90}
	} else {
		hoverFill = native.Color{R: 1, G: 1, B: 1, A: 0.08}
		pressFill = native.Color{R: 1, G: 1, B: 1, A: 0.14}
		glyph = native.Color{R: 0.92, G: 0.94, B: 0.97, A: 0.92}
	}
	if !focused {
		glyph.A = 0.45
	}

	var pal CaptionPalette
	pal.Glyph = glyph
	pal.CloseGlyph = glyph

	switch {
	case pressed == TitleBarHitMinButton:
		pal.MinFill = pressFill
	case hovered == TitleBarHitMinButton:
		pal.MinFill = hoverFill
	}

	switch {
	case pressed == TitleBarHitMaxButton:
		pal.MaxFill = pressFill
	case hovered == TitleBarHitMaxButton:
		pal.MaxFill = hoverFill
	}

	switch {
	case pressed == TitleBarHitClose:
		pal.CloseFill = native.Color{R: 0xC4 / 255.0, G: 0x2B / 255.0, B: 0x1C / 255.0, A: 0.82}
		pal.CloseGlyph = native.Color{R: 1, G: 1, B: 1, A: 1}
	case hovered == TitleBarHitClose:
		pal.CloseFill = native.Color{R: 0xC4 / 255.0, G: 0x2B / 255.0, B: 0x1C / 255.0, A: 1.0}
		pal.CloseGlyph = native.Color{R: 1, G: 1, B: 1, A: 1}
	}

	pal.RestoreMask = blendOver(pal.MaxFill, base)
	return pal
}

// ComputeModalContentArea returns the region available to modal dialog content.
// When an integrated custom title bar is enabled outside fullscreen, modals are
// confined below barH so the title bar and caption buttons remain unobstructed.
func ComputeModalContentArea(canvasSize fyne.Size, customTitleBarEnabled, fullScreen bool, barH float32) (fyne.Position, fyne.Size) {
	if customTitleBarEnabled && !fullScreen && canvasSize.Height > 0 {
		top := min(max(barH, float32(0)), max(canvasSize.Height-1, float32(0)))
		return fyne.NewPos(0, top), fyne.NewSize(canvasSize.Width, canvasSize.Height-top)
	}
	return fyne.Position{}, canvasSize
}

func isInteractiveTitleBarObj(o fyne.CanvasObject) bool {
	switch o.(type) {
	case fyne.Tappable, fyne.SecondaryTappable, fyne.DoubleTappable, fyne.Focusable, desktop.Mouseable, fyne.Draggable:
		return true
	}
	return false
}

// IsTitleBarPointInteractive reports whether dipPos inside the title bar strip
// should remain HTCLIENT instead of draggable HTCAPTION, accounting for modal
// overlays (which keep empty title bar space draggable while blocking TopBar controls)
// and non-modal popups (which keep HTCLIENT so outside clicks dismiss them).
func IsTitleBarPointInteractive(
	dipPos fyne.Position,
	topOverlay, content fyne.CanvasObject,
	customInteractive func(fyne.Position) bool,
) bool {
	if topOverlay != nil {
		if mo, ok := topOverlay.(interface{ IsModal() bool }); ok && mo.IsModal() {
			if obj, _, _ := driverkit.FindObjectAtPositionMatching(dipPos, func(o fyne.CanvasObject) bool {
				return o != topOverlay && isInteractiveTitleBarObj(o)
			}, topOverlay); obj != nil {
				return true
			}
			if customInteractive != nil && customInteractive(dipPos) {
				return true
			}
			if obj, _, _ := driverkit.FindObjectAtPositionMatching(dipPos, isInteractiveTitleBarObj, nil, content); obj != nil {
				return true
			}
			return false
		}
		return true
	}
	if customInteractive != nil && customInteractive(dipPos) {
		return true
	}
	if obj, _, _ := driverkit.FindObjectAtPositionMatching(dipPos, isInteractiveTitleBarObj, nil, content); obj != nil {
		return true
	}
	return false
}
