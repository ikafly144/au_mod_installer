//go:build windows

package fyned2d

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/storage"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const dragMoveThresholdDIP = float32(2)

type d2dWindow struct {
	drv   *d2dDriver
	hwnd  uintptr
	surf  *native.Surface
	paint *d2dPainter

	title          string
	icon           fyne.Resource
	mainMenu       *fyne.MainMenu
	master         bool
	fixedSize      bool
	fullScreen     bool
	visible        bool
	closed         bool
	savedPlacement windowPlacement
	savedStyle     uintptr

	dpi    float32
	physW  uint32
	physH  uint32
	canvas *d2dCanvas

	onClosed       func()
	closeIntercept func()
	onDropped      func(fyne.Position, []fyne.URI)

	hovered       desktop.Hoverable
	currentCursor desktop.Cursor
	trackingMouse bool

	mouseDownPos fyne.Position
	mouseDownObj fyne.CanvasObject
	mousePressed desktop.MouseButton
	dragging     fyne.Draggable
	dragStarted  bool
	lastDragPos  fyne.Position
	lastMousePos fyne.Position
	suppressChar bool
}

var (
	_ fyne.Window         = (*d2dWindow)(nil)
	_ driver.NativeWindow = (*d2dWindow)(nil)
)

func newD2DWindow(drv *d2dDriver, title string) *d2dWindow {
	w := &d2dWindow{
		drv:           drv,
		title:         title,
		dpi:           96.0,
		currentCursor: desktop.DefaultCursor,
	}
	w.canvas = newD2DCanvas(w)

	titlePtr, _ := syscall.UTF16PtrFromString(title)
	clsPtr, _ := syscall.UTF16PtrFromString(windowClassName)
	style := uintptr(wsOverlappedWindow)
	exStyle := uintptr(wsExAppWindow | wsExNoRedirectionBitmap)

	hwnd, _, err := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		style,
		cwUseDefault, cwUseDefault,
		960, 600,
		0, 0, drv.hInstance, 0,
	)
	if hwnd == 0 {
		fyne.LogError("fyned2d: CreateWindowExW failed", err)
		return w
	}

	w.hwnd = hwnd
	drv.windowsByHWND[hwnd] = w
	_, _, _ = procDragAcceptFiles.Call(hwnd, 1)

	w.dpi = getWindowDPI(hwnd)
	w.canvas.scale = w.computedScale()

	var cr winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w.physW = uint32(max(cr.right-cr.left, 1))
	w.physH = uint32(max(cr.bottom-cr.top, 1))

	if drv.dev != nil {
		surf, surfErr := drv.dev.NewSurface(hwnd, w.physW, w.physH, w.dpi)
		if surfErr != nil {
			fyne.LogError("fyned2d: NewSurface failed", surfErr)
		} else {
			w.surf = surf
			w.paint = newD2DPainter(w.canvas, surf)
			w.paint.SetOutputSize(int(w.physW), int(w.physH))
			w.paint.SetFrameBufferScale(w.canvas.scale)
			w.canvas.SetPainter(w.paint)
		}
	}

	logicalSize := fyne.NewSize(float32(w.physW)/w.canvas.scale, float32(w.physH)/w.canvas.scale)
	w.canvas.Resize(logicalSize)
	return w
}

func (w *d2dWindow) computedScale() float32 {
	dpiScale := w.dpi / 96.0
	if dpiScale <= 0 {
		dpiScale = 1.0
	}
	userScale := float32(1.0)
	if a := fyne.CurrentApp(); a != nil && a.Settings() != nil && a.Settings().Scale() > 0 {
		userScale = a.Settings().Scale()
	}
	return dpiScale * userScale
}

func (w *d2dWindow) reloadScale() {
	newScale := w.computedScale()
	if math.Abs(float64(newScale-w.canvas.scale)) < 0.001 {
		return
	}
	w.canvas.scale = newScale
	if w.paint != nil {
		w.paint.SetFrameBufferScale(newScale)
	}
	logicalSize := fyne.NewSize(float32(w.physW)/newScale, float32(w.physH)/newScale)
	w.canvas.Resize(logicalSize)
	w.canvas.SetDirty()
}

func (w *d2dWindow) renderFrame(syncInterval uint32) {
	if w.closed || w.surf == nil || w.paint == nil {
		return
	}
	w.canvas.FreeDirtyTextures()
	w.canvas.EnsureMinSize()
	w.canvas.paint(w.canvas.Size())
	if err := w.paint.FinishFrame(syncInterval); err != nil {
		fyne.LogError("fyned2d: present failed", err)
	}
}

func (w *d2dWindow) Title() string {
	return w.title
}

func (w *d2dWindow) SetTitle(title string) {
	w.title = title
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		if ptr, err := syscall.UTF16PtrFromString(title); err == nil {
			_, _, _ = procSetWindowTextW.Call(w.hwnd, uintptr(unsafe.Pointer(ptr)))
		}
	})
}

func (w *d2dWindow) FullScreen() bool {
	return w.fullScreen
}

func (w *d2dWindow) SetFullScreen(full bool) {
	w.runOnMain(func() {
		if w.hwnd == 0 || w.fullScreen == full {
			return
		}
		w.fullScreen = full
		if full {
			w.savedStyle, _, _ = procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
			w.savedPlacement.length = uint32(unsafe.Sizeof(w.savedPlacement))
			_, _, _ = procGetWindowPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.savedPlacement)))
			mi, ok := getMonitorInfoForWindow(w.hwnd)
			if !ok {
				return
			}
			_, _, _ = procSetWindowLongPtrW.Call(w.hwnd, gwlStyle, w.savedStyle & ^uintptr(wsOverlappedWindow) | wsPopup | wsVisible)
			_, _, _ = procSetWindowPos.Call(
				w.hwnd,
				hwndTop,
				uintptr(mi.rcMonitor.left),
				uintptr(mi.rcMonitor.top),
				uintptr(mi.rcMonitor.right-mi.rcMonitor.left),
				uintptr(mi.rcMonitor.bottom-mi.rcMonitor.top),
				swpFrameChanged|swpShowWindow,
			)
		} else {
			_, _, _ = procSetWindowLongPtrW.Call(w.hwnd, gwlStyle, w.savedStyle)
			_, _, _ = procSetWindowPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.savedPlacement)))
			_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpFrameChanged)
		}
	})
}

func (w *d2dWindow) Resize(size fyne.Size) {
	w.canvas.Resize(size)
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		scale := w.canvas.Scale()
		cw := int32(math.Round(float64(size.Width * scale)))
		ch := int32(math.Round(float64(size.Height * scale)))
		if cw < 1 {
			cw = 1
		}
		if ch < 1 {
			ch = 1
		}
		style, _, _ := procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
		exStyle := uintptr(wsExAppWindow | wsExNoRedirectionBitmap)
		ww, wh := adjustWindowSizeForClient(style, exStyle, cw, ch, uint32(w.dpi))
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(ww), uintptr(wh), swpNoMove|swpNoZOrder|swpNoActivate)
	})
}

func (w *d2dWindow) RequestFocus() {
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		_, _, _ = procShowWindow.Call(w.hwnd, swRestore)
		_, _, _ = procSetForegroundWindow.Call(w.hwnd)
		_, _, _ = procBringWindowToTop.Call(w.hwnd)
	})
}

func (w *d2dWindow) FixedSize() bool {
	return w.fixedSize
}

func (w *d2dWindow) SetFixedSize(fixed bool) {
	w.fixedSize = fixed
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		style, _, _ := procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
		if fixed {
			style &^= wsThickFrame | wsMaximizeBox
		} else {
			style |= wsThickFrame | wsMaximizeBox
		}
		_, _, _ = procSetWindowLongPtrW.Call(w.hwnd, gwlStyle, style)
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpFrameChanged|swpNoActivate)
	})
}

func (w *d2dWindow) CenterOnScreen() {
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		var wr winRect
		_, _, _ = procGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&wr)))
		winW := wr.right - wr.left
		winH := wr.bottom - wr.top

		var area winRect
		if mi, ok := getMonitorInfoForWindow(w.hwnd); ok {
			area = mi.rcWork
		} else {
			sw, _, _ := procGetSystemMetrics.Call(smCxScreen)
			sh, _, _ := procGetSystemMetrics.Call(smCyScreen)
			area = winRect{right: int32(sw), bottom: int32(sh)}
		}
		x := area.left + (area.right-area.left-winW)/2
		y := area.top + (area.bottom-area.top-winH)/2
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
	})
}

func (w *d2dWindow) Padded() bool {
	return w.canvas.Padded()
}

func (w *d2dWindow) SetPadded(padded bool) {
	w.canvas.SetPadded(padded)
}

func (w *d2dWindow) Icon() fyne.Resource {
	if w.icon != nil {
		return w.icon
	}
	if a := fyne.CurrentApp(); a != nil {
		return a.Icon()
	}
	return nil
}

func (w *d2dWindow) SetIcon(icon fyne.Resource) {
	w.icon = icon
}

func (w *d2dWindow) SetMaster() {
	w.master = true
}

func (w *d2dWindow) MainMenu() *fyne.MainMenu {
	return w.mainMenu
}

func (w *d2dWindow) SetMainMenu(m *fyne.MainMenu) {
	w.mainMenu = m
}

func (w *d2dWindow) SetOnClosed(fn func()) {
	w.onClosed = fn
}

func (w *d2dWindow) SetCloseIntercept(fn func()) {
	w.closeIntercept = fn
}

func (w *d2dWindow) SetOnDropped(fn func(fyne.Position, []fyne.URI)) {
	w.onDropped = fn
}

func (w *d2dWindow) Show() {
	w.runOnMain(func() {
		if w.hwnd == 0 || w.closed {
			return
		}
		w.visible = true
		w.renderFrame(1)
		_, _, _ = procShowWindow.Call(w.hwnd, swShow)
		w.canvas.SetDirty()
	})
}

func (w *d2dWindow) Hide() {
	w.runOnMain(func() {
		if w.hwnd == 0 || w.closed {
			return
		}
		w.visible = false
		_, _, _ = procShowWindow.Call(w.hwnd, swHide)
	})
}

func (w *d2dWindow) Close() {
	w.runOnMain(func() {
		if w.closed {
			return
		}
		w.closed = true
		w.visible = false
		hwnd := w.hwnd
		w.hwnd = 0

		if w.paint != nil {
			w.paint.DestroyAll()
			w.paint = nil
		}
		if w.surf != nil {
			w.surf.Close()
			w.surf = nil
		}
		driverkit.CleanCanvas(w.canvas)
		if hwnd != 0 {
			delete(w.drv.windowsByHWND, hwnd)
			_, _, _ = procDestroyWindow.Call(hwnd)
		}
		w.drv.removeWindow(w)

		if w.onClosed != nil {
			w.onClosed()
		}
		if w.master || (len(w.drv.windows) == 0 && w.drv.systrayMenu == nil) {
			w.drv.Quit()
		}
	})
}

func (w *d2dWindow) ShowAndRun() {
	w.Show()
	if a := fyne.CurrentApp(); a != nil {
		a.Run()
	}
}

func (w *d2dWindow) Content() fyne.CanvasObject {
	return w.canvas.Content()
}

func (w *d2dWindow) SetContent(obj fyne.CanvasObject) {
	w.canvas.SetContent(obj)
}

func (w *d2dWindow) Canvas() fyne.Canvas {
	return w.canvas
}

func (w *d2dWindow) Clipboard() fyne.Clipboard {
	if a := fyne.CurrentApp(); a != nil {
		return a.Clipboard()
	}
	return NewClipboard()
}

func (w *d2dWindow) RunNative(fn func(context any)) {
	if fn == nil {
		return
	}
	fn(driver.WindowsWindowContext{HWND: w.hwnd})
}

func (w *d2dWindow) runOnMain(fn func()) {
	if w.drv == nil || driverkit.IsMainGoroutine() {
		fn()
		return
	}
	w.drv.DoFromGoroutine(fn, true)
}

func (w *d2dWindow) clientPxToDIP(pxX, pxY int32) fyne.Position {
	s := w.canvas.Scale()
	return fyne.NewPos(float32(pxX)/s, float32(pxY)/s)
}

func (w *d2dWindow) findAt(pos fyne.Position, match func(fyne.CanvasObject) bool) (fyne.CanvasObject, fyne.Position) {
	obj, rel, _ := driverkit.FindObjectAtPositionMatching(pos, match, w.canvas.Overlays().Top(), w.canvas.Content())
	return obj, rel
}

func (w *d2dWindow) applyCursorForPos(pos fyne.Position) {
	var cursor desktop.Cursor = desktop.DefaultCursor
	obj, _ := w.findAt(pos, func(o fyne.CanvasObject) bool {
		_, ok := o.(desktop.Cursorable)
		return ok
	})
	if obj != nil {
		cursor = obj.(desktop.Cursorable).Cursor()
	}
	w.currentCursor = cursor
	w.setNativeCursor(cursor)
}

func (w *d2dWindow) setNativeCursor(c desktop.Cursor) {
	id := uintptr(idcArrow)
	switch c {
	case desktop.TextCursor:
		id = idcIBeam
	case desktop.PointerCursor:
		id = idcHand
	case desktop.CrosshairCursor:
		id = idcCross
	case desktop.HResizeCursor:
		id = idcSizeWE
	case desktop.VResizeCursor:
		id = idcSizeNS
	case desktop.HiddenCursor:
		_, _, _ = procSetCursor.Call(0)
		return
	}
	hCursor, _, _ := procLoadCursorW.Call(0, id)
	if hCursor != 0 {
		_, _, _ = procSetCursor.Call(hCursor)
	}
}

func (w *d2dWindow) currentModifiers() fyne.KeyModifier {
	var mod fyne.KeyModifier
	if isKeyDown(vkShift) {
		mod |= fyne.KeyModifierShift
	}
	if isKeyDown(vkControl) {
		mod |= fyne.KeyModifierControl
	}
	if isKeyDown(vkMenu) {
		mod |= fyne.KeyModifierAlt
	}
	if isKeyDown(vkLWin) || isKeyDown(vkRWin) {
		mod |= fyne.KeyModifierSuper
	}
	return mod
}

func (w *d2dWindow) handleMouseMove(pos fyne.Position) {
	w.lastMousePos = pos
	if !w.trackingMouse {
		tme := trackMouseEvent{
			cbSize:    uint32(unsafe.Sizeof(trackMouseEvent{})),
			dwFlags:   tmeLeave,
			hwndTrack: w.hwnd,
		}
		_, _, _ = procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		w.trackingMouse = true
	}

	if w.mousePressed == desktop.MouseButtonPrimary && w.mouseDownObj != nil {
		dx := pos.X - w.mouseDownPos.X
		dy := pos.Y - w.mouseDownPos.Y
		if !w.dragStarted && (math.Abs(float64(dx)) >= float64(dragMoveThresholdDIP) || math.Abs(float64(dy)) >= float64(dragMoveThresholdDIP)) {
			dragObj, _ := w.findAt(w.mouseDownPos, func(o fyne.CanvasObject) bool {
				_, ok := o.(fyne.Draggable)
				return ok
			})
			if dragObj != nil {
				w.dragging = dragObj.(fyne.Draggable)
				w.dragStarted = true
				w.lastDragPos = w.mouseDownPos
			}
		}
		if w.dragStarted && w.dragging != nil {
			delta := fyne.Delta{DX: pos.X - w.lastDragPos.X, DY: pos.Y - w.lastDragPos.Y}
			w.lastDragPos = pos
			ev := &fyne.DragEvent{
				PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: pos},
				Dragged:    delta,
			}
			w.dragging.Dragged(ev)
			return
		}
	}

	hovObj, relPos := w.findAt(pos, func(o fyne.CanvasObject) bool {
		_, ok := o.(desktop.Hoverable)
		return ok
	})
	var next desktop.Hoverable
	if hovObj != nil {
		next = hovObj.(desktop.Hoverable)
	}
	me := &desktop.MouseEvent{
		PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: relPos},
		Modifier:   w.currentModifiers(),
	}
	if next == w.hovered {
		if next != nil {
			next.MouseMoved(me)
		}
	} else {
		if w.hovered != nil {
			w.hovered.MouseOut()
		}
		w.hovered = next
		if next != nil {
			next.MouseIn(me)
		}
	}
	w.applyCursorForPos(pos)
}

func (w *d2dWindow) handleMouseLeave() {
	w.trackingMouse = false
	if w.hovered != nil {
		w.hovered.MouseOut()
		w.hovered = nil
	}
}

func (w *d2dWindow) handleMouseDown(pos fyne.Position, btn desktop.MouseButton) {
	_, _, _ = procSetCapture.Call(w.hwnd)
	w.mouseDownPos = pos
	w.mousePressed = btn
	w.dragStarted = false
	w.dragging = nil

	obj, rel := w.findAt(pos, func(o fyne.CanvasObject) bool {
		switch o.(type) {
		case desktop.Mouseable, fyne.Tappable, fyne.SecondaryTappable, fyne.Focusable, fyne.Draggable:
			return true
		}
		return false
	})
	w.mouseDownObj = obj

	if btn == desktop.MouseButtonPrimary {
		focusObj, _ := w.findAt(pos, func(o fyne.CanvasObject) bool {
			f, ok := o.(fyne.Focusable)
			if !ok {
				return false
			}
			if dis, ok := o.(fyne.Disableable); ok && dis.Disabled() {
				return false
			}
			return f != nil
		})
		if focusObj != nil {
			w.canvas.Focus(focusObj.(fyne.Focusable))
		} else {
			w.canvas.Unfocus()
		}
	}

	if m, ok := obj.(desktop.Mouseable); ok {
		m.MouseDown(&desktop.MouseEvent{
			PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
			Button:     btn,
			Modifier:   w.currentModifiers(),
		})
	}
}

func (w *d2dWindow) handleMouseUp(pos fyne.Position, btn desktop.MouseButton) {
	_, _, _ = procReleaseCapture.Call()
	wasDragging := w.dragStarted && w.dragging != nil
	if wasDragging {
		w.dragging.DragEnd()
	}
	w.dragging = nil
	w.dragStarted = false
	w.mousePressed = 0
	w.mouseDownObj = nil

	obj, rel := w.findAt(pos, func(o fyne.CanvasObject) bool {
		switch o.(type) {
		case desktop.Mouseable, fyne.Tappable, fyne.SecondaryTappable:
			return true
		}
		return false
	})
	if m, ok := obj.(desktop.Mouseable); ok {
		m.MouseUp(&desktop.MouseEvent{
			PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
			Button:     btn,
			Modifier:   w.currentModifiers(),
		})
	}
	if wasDragging {
		return
	}

	switch btn {
	case desktop.MouseButtonPrimary:
		if tapObj, tapRel := w.findAt(pos, func(o fyne.CanvasObject) bool {
			_, ok := o.(fyne.Tappable)
			return ok
		}); tapObj != nil {
			tapObj.(fyne.Tappable).Tapped(&fyne.PointEvent{AbsolutePosition: pos, Position: tapRel})
		}
	case desktop.MouseButtonSecondary:
		if secObj, secRel := w.findAt(pos, func(o fyne.CanvasObject) bool {
			_, ok := o.(fyne.SecondaryTappable)
			return ok
		}); secObj != nil {
			secObj.(fyne.SecondaryTappable).TappedSecondary(&fyne.PointEvent{AbsolutePosition: pos, Position: secRel})
		}
	}
}

func (w *d2dWindow) handleDoubleClick(pos fyne.Position) {
	if dblObj, rel := w.findAt(pos, func(o fyne.CanvasObject) bool {
		_, ok := o.(fyne.DoubleTappable)
		return ok
	}); dblObj != nil {
		dblObj.(fyne.DoubleTappable).DoubleTapped(&fyne.PointEvent{AbsolutePosition: pos, Position: rel})
	}
}

func (w *d2dWindow) handleWheel(deltaY, deltaX float32) {
	pos := w.lastMousePos
	scrollObj, rel := w.findAt(pos, func(o fyne.CanvasObject) bool {
		_, ok := o.(fyne.Scrollable)
		return ok
	})
	if scrollObj == nil {
		return
	}
	scrollObj.(fyne.Scrollable).Scrolled(&fyne.ScrollEvent{
		PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
		Scrolled:   fyne.Delta{DX: deltaX, DY: deltaY},
	})
}

func (w *d2dWindow) handleKeyDown(vk uintptr) {
	mod := w.currentModifiers()
	w.drv.currentKeyModifiers = mod
	w.suppressChar = false

	keyName := mapVirtualKey(vk)
	ev := &fyne.KeyEvent{Name: keyName}

	if focused := w.canvas.Focused(); focused != nil {
		if keyable, ok := focused.(desktop.Keyable); ok && keyName != "" {
			keyable.KeyDown(ev)
		}
	}
	if fn := w.canvas.OnKeyDown(); fn != nil && keyName != "" {
		fn(ev)
	}

	if keyName == fyne.KeyTab {
		captures := false
		if ent, ok := w.canvas.Focused().(fyne.Tabbable); ok {
			captures = ent.AcceptsTab()
		}
		if !captures {
			if mod&fyne.KeyModifierShift != 0 {
				w.canvas.FocusPrevious()
			} else {
				w.canvas.FocusNext()
			}
			w.suppressChar = true
			return
		}
	}

	if mod&fyne.KeyModifierControl != 0 && keyName != "" {
		if sc := buildShortcut(keyName, mod, w.Clipboard()); sc != nil {
			w.dispatchShortcut(sc)
			w.suppressChar = true
			return
		}
	}

	if keyName == "" {
		return
	}
	if isNonCharKey(keyName) {
		if focused := w.canvas.Focused(); focused != nil {
			focused.TypedKey(ev)
		} else if fn := w.canvas.OnTypedKey(); fn != nil {
			fn(ev)
		}
		w.suppressChar = true
	}
}

func (w *d2dWindow) handleKeyUp(vk uintptr) {
	w.drv.currentKeyModifiers = w.currentModifiers()
	keyName := mapVirtualKey(vk)
	if keyName == "" {
		return
	}
	ev := &fyne.KeyEvent{Name: keyName}
	if focused := w.canvas.Focused(); focused != nil {
		if keyable, ok := focused.(desktop.Keyable); ok {
			keyable.KeyUp(ev)
		}
	}
	if fn := w.canvas.OnKeyUp(); fn != nil {
		fn(ev)
	}
}

func (w *d2dWindow) handleChar(r rune) {
	if w.suppressChar {
		w.suppressChar = false
		return
	}
	if r < 32 || r == 127 {
		return
	}
	if focused := w.canvas.Focused(); focused != nil {
		focused.TypedRune(r)
	} else if fn := w.canvas.OnTypedRune(); fn != nil {
		fn(r)
	}
}

func (w *d2dWindow) dispatchShortcut(sc fyne.Shortcut) {
	if focused, ok := w.canvas.Focused().(fyne.Shortcutable); ok {
		focused.TypedShortcut(sc)
	}
	w.canvas.TypedShortcut(sc)
}

func (w *d2dWindow) handleDropFiles(hDrop uintptr) {
	defer func() {
		_, _, _ = procDragFinish.Call(hDrop)
	}()
	if w.onDropped == nil {
		return
	}
	var pt winPoint
	_, _, _ = procDragQueryPoint.Call(hDrop, uintptr(unsafe.Pointer(&pt)))
	count, _, _ := procDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if count == 0 {
		return
	}
	uris := make([]fyne.URI, 0, count)
	for i := uintptr(0); i < count; i++ {
		n, _, _ := procDragQueryFileW.Call(hDrop, i, 0, 0)
		if n == 0 {
			continue
		}
		buf := make([]uint16, n+1)
		got, _, _ := procDragQueryFileW.Call(hDrop, i, uintptr(unsafe.Pointer(&buf[0])), n+1)
		if got == 0 {
			continue
		}
		path := syscall.UTF16ToString(buf[:got])
		uris = append(uris, storage.NewFileURI(path))
	}
	if len(uris) > 0 {
		w.onDropped(w.clientPxToDIP(pt.x, pt.y), uris)
	}
}

func (w *d2dWindow) handleMessage(message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmEraseBkgnd:
		return 1
	case wmSetCursor:
		if lowWordInt16(lParam) == htClient {
			w.setNativeCursor(w.currentCursor)
			return 1
		}
	case wmGetMinMaxInfo:
		if lParam != 0 {
			var mmi minMaxInfo
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&mmi)), lParam, unsafe.Sizeof(mmi))
			minSize := w.canvas.MinSize()
			scale := w.canvas.Scale()
			minCW := int32(math.Ceil(float64(minSize.Width * scale)))
			minCH := int32(math.Ceil(float64(minSize.Height * scale)))
			if minCW < 100 {
				minCW = 100
			}
			if minCH < 60 {
				minCH = 60
			}
			style, _, _ := procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
			exStyle := uintptr(wsExAppWindow | wsExNoRedirectionBitmap)
			ww, wh := adjustWindowSizeForClient(style, exStyle, minCW, minCH, uint32(w.dpi))
			mmi.ptMinTrackSize.x = ww
			mmi.ptMinTrackSize.y = wh
			_, _, _ = procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&mmi)), unsafe.Sizeof(mmi))
			return 0
		}
	case wmSize:
		newW := uint32(lowWordInt16(lParam))
		newH := uint32(highWordInt16(lParam))
		if newW > 0 && newH > 0 {
			w.physW = newW
			w.physH = newH
			w.dpi = getWindowDPI(w.hwnd)
			w.canvas.scale = w.computedScale()
			if w.surf != nil {
				if err := w.surf.Resize(newW, newH, w.dpi); err != nil {
					fyne.LogError("fyned2d: Resize failed", err)
				}
			}
			if w.paint != nil {
				w.paint.SetOutputSize(int(newW), int(newH))
				w.paint.SetFrameBufferScale(w.canvas.scale)
			}
			logicalSize := fyne.NewSize(float32(newW)/w.canvas.scale, float32(newH)/w.canvas.scale)
			w.canvas.Resize(logicalSize)
			if w.visible {
				w.renderFrame(0)
			}
		}
		return 0
	case wmDPIChanged:
		if lParam != 0 {
			var suggested winRect
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
			w.dpi = float32(lowWordInt16(wParam))
			w.reloadScale()
			_, _, _ = procSetWindowPos.Call(
				w.hwnd, 0,
				uintptr(suggested.left),
				uintptr(suggested.top),
				uintptr(suggested.right-suggested.left),
				uintptr(suggested.bottom-suggested.top),
				swpNoZOrder|swpNoActivate,
			)
		}
		return 0
	case wmPaint:
		var ps paintStruct
		_, _, _ = procBeginPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
		if w.visible {
			w.renderFrame(1)
		}
		_, _, _ = procEndPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmSetFocus:
		w.canvas.FocusGained()
		return 0
	case wmKillFocus:
		w.canvas.FocusLost()
		return 0
	case wmMouseMove:
		w.handleMouseMove(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)))
		return 0
	case wmMouseLeave:
		w.handleMouseLeave()
		return 0
	case wmLButtonDown:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonPrimary)
		return 0
	case wmLButtonUp:
		w.handleMouseUp(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonPrimary)
		return 0
	case wmLButtonDblClk:
		w.handleDoubleClick(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)))
		return 0
	case wmRButtonDown:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonSecondary)
		return 0
	case wmRButtonUp:
		w.handleMouseUp(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonSecondary)
		return 0
	case wmMButtonDown:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonTertiary)
		return 0
	case wmMButtonUp:
		w.handleMouseUp(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonTertiary)
		return 0
	case wmMouseWheel:
		delta := float32(highWordInt16(wParam)) / wheelDelta * wheelStepDP
		w.handleWheel(delta, 0)
		return 0
	case wmMouseHWheel:
		delta := float32(highWordInt16(wParam)) / wheelDelta * wheelStepDP
		w.handleWheel(0, -delta)
		return 0
	case wmKeyDown, wmSysKeyDown:
		w.handleKeyDown(wParam)
		return 0
	case wmKeyUp, wmSysKeyUp:
		w.handleKeyUp(wParam)
		return 0
	case wmChar:
		w.handleChar(rune(wParam))
		return 0
	case wmDropFiles:
		w.handleDropFiles(wParam)
		return 0
	case wmClose:
		if w.closeIntercept != nil {
			w.closeIntercept()
			return 0
		}
		w.Close()
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(w.hwnd, uintptr(message), wParam, lParam)
	return ret
}

func mapVirtualKey(vk uintptr) fyne.KeyName {
	switch vk {
	case vkBack:
		return fyne.KeyBackspace
	case vkTab:
		return fyne.KeyTab
	case vkReturn:
		return fyne.KeyReturn
	case vkEscape:
		return fyne.KeyEscape
	case vkSpace:
		return fyne.KeySpace
	case vkPrior:
		return fyne.KeyPageUp
	case vkNext:
		return fyne.KeyPageDown
	case vkEnd:
		return fyne.KeyEnd
	case vkHome:
		return fyne.KeyHome
	case vkLeft:
		return fyne.KeyLeft
	case vkUp:
		return fyne.KeyUp
	case vkRight:
		return fyne.KeyRight
	case vkDown:
		return fyne.KeyDown
	case vkInsert:
		return fyne.KeyInsert
	case vkDelete:
		return fyne.KeyDelete
	case vkLShift:
		return desktop.KeyShiftLeft
	case vkRShift:
		return desktop.KeyShiftRight
	case vkLControl:
		return desktop.KeyControlLeft
	case vkRControl:
		return desktop.KeyControlRight
	case vkLMenu:
		return desktop.KeyAltLeft
	case vkRMenu:
		return desktop.KeyAltRight
	case vkLWin:
		return desktop.KeySuperLeft
	case vkRWin:
		return desktop.KeySuperRight
	case vkOem1:
		return fyne.KeySemicolon
	case vkOemPlus:
		return fyne.KeyEqual
	case vkOemComma:
		return fyne.KeyComma
	case vkOemMinus:
		return fyne.KeyMinus
	case vkOemPeriod:
		return fyne.KeyPeriod
	case vkOem2:
		return fyne.KeySlash
	case vkOem3:
		return fyne.KeyBackTick
	case vkOem4:
		return fyne.KeyLeftBracket
	case vkOem5:
		return fyne.KeyBackslash
	case vkOem6:
		return fyne.KeyRightBracket
	case vkOem7:
		return fyne.KeyApostrophe
	}
	if vk >= vkF1 && vk <= vkF12 {
		return fyne.KeyName(fmt.Sprintf("F%d", vk-vkF1+1))
	}
	if vk >= '0' && vk <= '9' {
		return fyne.KeyName(string(rune(vk)))
	}
	if vk >= 'A' && vk <= 'Z' {
		return fyne.KeyName(string(rune(vk)))
	}
	return ""
}

func isNonCharKey(name fyne.KeyName) bool {
	switch name {
	case fyne.KeyBackspace, fyne.KeyTab, fyne.KeyReturn, fyne.KeyEscape,
		fyne.KeyPageUp, fyne.KeyPageDown, fyne.KeyEnd, fyne.KeyHome,
		fyne.KeyLeft, fyne.KeyUp, fyne.KeyRight, fyne.KeyDown,
		fyne.KeyInsert, fyne.KeyDelete,
		fyne.KeyF1, fyne.KeyF2, fyne.KeyF3, fyne.KeyF4, fyne.KeyF5, fyne.KeyF6,
		fyne.KeyF7, fyne.KeyF8, fyne.KeyF9, fyne.KeyF10, fyne.KeyF11, fyne.KeyF12:
		return true
	}
	return false
}

func buildShortcut(key fyne.KeyName, mod fyne.KeyModifier, clip fyne.Clipboard) fyne.Shortcut {
	if mod == fyne.KeyModifierControl {
		switch key {
		case fyne.KeyC:
			return &fyne.ShortcutCopy{Clipboard: clip}
		case fyne.KeyV:
			return &fyne.ShortcutPaste{Clipboard: clip}
		case fyne.KeyX:
			return &fyne.ShortcutCut{Clipboard: clip}
		case fyne.KeyA:
			return &fyne.ShortcutSelectAll{}
		}
	}
	return &desktop.CustomShortcut{KeyName: key, Modifier: mod}
}
