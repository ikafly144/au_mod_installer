package uicommon

import (
	"image/color"
	"log/slog"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
)

const (
	BaseWindowWidth     = float32(880)
	MinWindowWidth      = float32(840)
	BaseWindowHeight    = float32(720)
	MinWindowHeight     = float32(600)
	FriendsSidebarWidth = float32(280)

	preferenceMainWindowWidth        = "ui.main_window_width"
	preferenceMainWindowHeight       = "ui.main_window_height"
	preferenceMainWindowMaximized    = "ui.main_window_maximized"
	preferenceMainWindowStateVersion = "ui.main_window_state_version"
	currentMainWindowStateVersion    = 1

	legacyRescueMinWorkMargin   = float32(64)
	legacyRescueWidthThreshold  = float32(0.95)
	legacyRescueHeightThreshold = float32(0.90)
)

// WindowPlacementState reports the current native window state.
type WindowPlacementState struct {
	Maximized  bool
	Minimized  bool
	FullScreen bool
}

// RestoredMainWindowState holds the resolved startup window state.
type RestoredMainWindowState struct {
	NormalSize    fyne.Size
	Maximized     bool
	UsedDefault   bool
	RescuedLegacy bool
}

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

func clampSizeToWorkArea(size, contentMin, workArea fyne.Size) fyne.Size {
	if workArea.Width <= 0 || workArea.Height <= 0 {
		return size
	}
	minW := max(MinWindowWidth, contentMin.Width)
	minH := max(MinWindowHeight, contentMin.Height)
	if workArea.Width >= minW && size.Width > workArea.Width {
		size.Width = workArea.Width
	}
	if workArea.Height >= minH && size.Height > workArea.Height {
		size.Height = workArea.Height
	}
	return size
}

// ResolveRestoredMainWindowState computes the normal window size and maximized state
// from persisted preferences, handling one-time legacy maximized-size rescue and
// clamping overflowing normal sizes to the monitor work area.
func ResolveRestoredMainWindowState(
	savedSize fyne.Size,
	savedMaximized bool,
	stateVersion int,
	contentMin fyne.Size,
	workArea fyne.Size,
) RestoredMainWindowState {
	if stateVersion < currentMainWindowStateVersion &&
		savedSize.Width > 0 && savedSize.Height > 0 &&
		workArea.Width >= MinWindowWidth+legacyRescueMinWorkMargin &&
		workArea.Height >= MinWindowHeight+legacyRescueMinWorkMargin &&
		savedSize.Width >= workArea.Width*legacyRescueWidthThreshold &&
		savedSize.Height >= workArea.Height*legacyRescueHeightThreshold {
		defaultSize, _ := ClampMainWindowSize(fyne.Size{}, contentMin)
		defaultSize = clampSizeToWorkArea(defaultSize, contentMin, workArea)
		return RestoredMainWindowState{
			NormalSize:    defaultSize,
			Maximized:     true,
			UsedDefault:   true,
			RescuedLegacy: true,
		}
	}

	normalSize, usedDefault := ClampMainWindowSize(savedSize, contentMin)
	normalSize = clampSizeToWorkArea(normalSize, contentMin, workArea)
	return RestoredMainWindowState{
		NormalSize:    normalSize,
		Maximized:     savedMaximized,
		UsedDefault:   usedDefault,
		RescuedLegacy: false,
	}
}

// ResolveSavedMainWindowPrefs decides what normal size and maximized flag to persist.
// Returns saveSize=false when the stored normal size should be preserved untouched.
func ResolveSavedMainWindowPrefs(
	placement WindowPlacementState,
	currentSize fyne.Size,
	lastNormalSize fyne.Size,
) (sizeToSave fyne.Size, saveSize bool, maximized bool) {
	if placement.Maximized {
		if lastNormalSize.Width > 0 && lastNormalSize.Height > 0 {
			return lastNormalSize, true, true
		}
		return fyne.Size{}, false, true
	}
	if placement.Minimized || placement.FullScreen {
		if lastNormalSize.Width > 0 && lastNormalSize.Height > 0 {
			return lastNormalSize, true, false
		}
		return fyne.Size{}, false, false
	}
	if currentSize.Width > 0 && currentSize.Height > 0 {
		return currentSize, true, false
	}
	if lastNormalSize.Width > 0 && lastNormalSize.Height > 0 {
		return lastNormalSize, true, false
	}
	return fyne.Size{}, false, false
}

func resolveWin32PlacementState(
	isZoomed, isIconic, hasPlacement, placementMaximized, placementMinimized, restoreToMaximized bool,
) WindowPlacementState {
	st := WindowPlacementState{
		Maximized: isZoomed,
		Minimized: isIconic,
	}
	if hasPlacement {
		if placementMaximized {
			st.Maximized = true
		}
		if placementMinimized {
			st.Minimized = true
		}
		if st.Minimized && restoreToMaximized {
			st.Maximized = true
		}
	}
	return st
}

// IsMainWindowNormal reports whether the window is currently in normal
// (non-maximized, non-minimized, non-fullscreen) state.
func IsMainWindowNormal(w fyne.Window) bool {
	if w == nil || w.FullScreen() {
		return false
	}
	st, ok := queryWindowPlacementState(w)
	if !ok {
		return false
	}
	return !st.Maximized && !st.Minimized && !st.FullScreen
}

// RestoreMainWindowState restores the saved normal window size and maximized state,
// running one-time rescue for legacy installs that persisted a maximized size.
// It centers the window before maximizing when falling back to the default size.
func RestoreMainWindowState(w fyne.Window) (normalSize fyne.Size, usedDefault bool) {
	if w == nil {
		return fyne.Size{}, false
	}
	prefs := fyne.CurrentApp().Preferences()
	width := float32(prefs.FloatWithFallback(preferenceMainWindowWidth, 0))
	height := float32(prefs.FloatWithFallback(preferenceMainWindowHeight, 0))
	savedMaximized := prefs.BoolWithFallback(preferenceMainWindowMaximized, false)
	stateVersion := prefs.IntWithFallback(preferenceMainWindowStateVersion, 0)

	var contentMin fyne.Size
	if content := w.Content(); content != nil {
		contentMin = content.MinSize()
	}
	workArea := queryMonitorWorkAreaDIP(w)

	resolved := ResolveRestoredMainWindowState(
		fyne.NewSize(width, height),
		savedMaximized,
		stateVersion,
		contentMin,
		workArea,
	)

	if stateVersion < currentMainWindowStateVersion {
		prefs.SetInt(preferenceMainWindowStateVersion, currentMainWindowStateVersion)
		if resolved.RescuedLegacy {
			prefs.SetFloat(preferenceMainWindowWidth, float64(resolved.NormalSize.Width))
			prefs.SetFloat(preferenceMainWindowHeight, float64(resolved.NormalSize.Height))
			prefs.SetBool(preferenceMainWindowMaximized, true)
		}
	}

	w.Resize(resolved.NormalSize)
	if resolved.UsedDefault {
		w.CenterOnScreen()
	}
	if resolved.Maximized {
		maximizeMainWindow(w)
	}
	return resolved.NormalSize, resolved.UsedDefault
}

// SaveMainWindowState persists the window's normal size and maximized state separately.
// lastNormalSize should track the most recent size observed while IsMainWindowNormal was true.
func SaveMainWindowState(w fyne.Window, lastNormalSize fyne.Size) {
	if w == nil {
		return
	}
	placement, ok := queryWindowPlacementState(w)
	if !ok {
		slog.Debug("Skipping main window state save because native window handle is unavailable")
		return
	}
	placement.FullScreen = placement.FullScreen || w.FullScreen()

	var currentSize fyne.Size
	if canvas := w.Canvas(); canvas != nil {
		currentSize = canvas.Size()
	}
	if (currentSize.Width <= 0 || currentSize.Height <= 0) && w.Content() != nil {
		currentSize = w.Content().Size()
	}

	sizeToSave, saveSize, maximized := ResolveSavedMainWindowPrefs(placement, currentSize, lastNormalSize)
	prefs := fyne.CurrentApp().Preferences()
	if saveSize {
		prefs.SetFloat(preferenceMainWindowWidth, float64(sizeToSave.Width))
		prefs.SetFloat(preferenceMainWindowHeight, float64(sizeToSave.Height))
	}
	prefs.SetBool(preferenceMainWindowMaximized, maximized)
	prefs.SetInt(preferenceMainWindowStateVersion, currentMainWindowStateVersion)
}

func RestoreMainWindowSize(w fyne.Window) (defaultSize bool) {
	_, usedDefault := RestoreMainWindowState(w)
	return usedDefault
}

func SaveMainWindowSize(w fyne.Window) {
	SaveMainWindowState(w, fyne.Size{})
}
