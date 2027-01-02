//go:build windows

package fyned2d

import (
	"errors"
	"image/color"
	"math"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/storage"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/win32ext"
)

const dragMoveThresholdDIP = float32(2)

type d2dWindow struct {
	drv   *d2dDriver
	hwnd  uintptr
	surf  *native.Surface
	paint *d2dPainter

	title          string
	icon           fyne.Resource
	hIconBig       uintptr
	hIconSmall     uintptr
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

	mouseDownPos         fyne.Position
	mousePressedObj      fyne.CanvasObject
	mousePressed         desktop.MouseButton
	dragging             fyne.Draggable
	dragStarted          bool
	dragOffset           fyne.Position
	dragObjStart         fyne.Position
	lastDragPos          fyne.Position
	lastMousePos         fyne.Position
	suppressChar         bool
	pendingHighSurrogate rune

	tsfDoc          *native.TSFDoc
	hasWinFocus     bool
	isActive        bool
	imeTarget       driverkit.IMEEditable
	imeTargetObj    fyne.CanvasObject
	imeLastText     string
	imeLastSelStart int
	imeLastSelEnd   int
	imeTSFFocused   bool

	backdrop            win32ext.BackdropType
	darkMode            bool
	transparentBackdrop bool
	customTitleBar      win32ext.TitleBarConfig
	hoveredCaption      TitleBarHit
	pressedCaption      TitleBarHit
	trackingNC          bool

	oleDrop        *native.OLEDropTarget
	oleDropHandler win32ext.OLEDropHandler
}

var (
	_ fyne.Window                = (*d2dWindow)(nil)
	_ driver.NativeWindow        = (*d2dWindow)(nil)
	_ native.TSFHandler          = (*d2dWindow)(nil)
	_ win32ext.Win32Window       = (*d2dWindow)(nil)
	_ win32ext.OLEDragDropWindow = (*d2dWindow)(nil)
)

type windowOLEDropBridge struct {
	handler win32ext.OLEDropHandler
}

func (b *windowOLEDropBridge) OnDropEnter(files []string, text string, allowed uint32) uint32 {
	if b.handler == nil {
		return win32ext.DropEffectNone
	}
	return b.handler.OnDragEnter(win32ext.OLEDropPayload{Files: files, Text: text}, allowed)
}

func (b *windowOLEDropBridge) OnDropLeave() {
	if b.handler != nil {
		b.handler.OnDragLeave()
	}
}

func (b *windowOLEDropBridge) OnDropPerform(files []string, text string, allowed uint32) uint32 {
	if b.handler == nil {
		return win32ext.DropEffectNone
	}
	return b.handler.OnDrop(win32ext.OLEDropPayload{Files: files, Text: text}, allowed)
}

func (w *d2dWindow) titleBarMetrics() (barH, btnW float32) {
	barH = w.customTitleBar.HeightDIP
	if w.customTitleBar.HeightProvider != nil {
		if h := w.customTitleBar.HeightProvider(); h > 0 {
			barH = h
		}
	}
	if barH <= 0 {
		barH = 46
	}
	btnW = w.customTitleBar.CaptionButtonWidthDIP
	if btnW <= 0 {
		btnW = 46
	}
	return barH, btnW
}

func (w *d2dWindow) adjustWindowSize(style, exStyle uintptr, clientW, clientH int32) (int32, int32) {
	ww, wh := adjustWindowSizeForClient(style, exStyle, clientW, clientH, uint32(w.dpi))
	if w.customTitleBar.Enabled && !w.fullScreen {
		inset := topFrameInsetForDPI(style, exStyle, uint32(w.dpi))
		wh -= inset
		if wh < clientH {
			wh = clientH
		}
	}
	return ww, wh
}

func (w *d2dWindow) SetBackdrop(kind win32ext.BackdropType, darkMode bool) error {
	w.backdrop = kind
	w.darkMode = darkMode
	var err error
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		extendMode := int32(1)
		if w.transparentBackdrop {
			extendMode = 2
		}
		err = native.ApplyWindowBackdrop(w.hwnd, int32(kind), darkMode, extendMode)
		if w.canvas != nil {
			w.canvas.SetDirty()
		}
	})
	return err
}

func (w *d2dWindow) SetWindowColors(caption, text, border color.Color) error {
	var err error
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		err = native.ApplyWindowColors(w.hwnd, caption, text, border)
	})
	return err
}

func (w *d2dWindow) SetCustomTitleBar(cfg win32ext.TitleBarConfig) {
	w.runOnMain(func() {
		w.customTitleBar = cfg
		w.transparentBackdrop = cfg.Enabled && cfg.TransparentBackdrop
		w.hoveredCaption = TitleBarHitClient
		w.pressedCaption = TitleBarHitClient
		if w.hwnd == 0 {
			return
		}
		if w.backdrop != win32ext.BackdropNone {
			extendMode := int32(1)
			if w.transparentBackdrop {
				extendMode = 2
			}
			_ = native.ApplyWindowBackdrop(w.hwnd, int32(w.backdrop), w.darkMode, extendMode)
		}
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
		if w.canvas != nil {
			w.canvas.SetDirty()
		}
	})
}

func (w *d2dWindow) SkipResizeNudge() bool {
	return true
}

func (w *d2dWindow) SetOLEDragDropHandler(h win32ext.OLEDropHandler) error {
	var err error
	w.runOnMain(func() {
		if w.oleDrop != nil {
			w.oleDrop.Close()
			w.oleDrop = nil
		}
		w.oleDropHandler = h
		if w.hwnd == 0 {
			return
		}
		if h == nil {
			_, _, _ = procDragAcceptFiles.Call(w.hwnd, 1)
			return
		}
		var target *native.OLEDropTarget
		target, err = native.NewOLEDropTarget(w.hwnd, &windowOLEDropBridge{handler: h})
		if err != nil {
			_, _, _ = procDragAcceptFiles.Call(w.hwnd, 1)
			return
		}
		w.oleDrop = target
	})
	return err
}

func titleBarHitToWin32(hit TitleBarHit) uintptr {
	switch hit {
	case TitleBarHitCaption:
		return htCaption
	case TitleBarHitMinButton:
		return htMinButton
	case TitleBarHitMaxButton:
		return htMaxButton
	case TitleBarHitClose:
		return htClose
	case TitleBarHitTop:
		return htTop
	case TitleBarHitTopLeft:
		return htTopLeft
	case TitleBarHitTopRight:
		return htTopRight
	default:
		return htClient
	}
}

func win32HTToTitleBarHit(ht uintptr) TitleBarHit {
	switch ht {
	case htMinButton:
		return TitleBarHitMinButton
	case htMaxButton:
		return TitleBarHitMaxButton
	case htClose:
		return TitleBarHitClose
	case htCaption:
		return TitleBarHitCaption
	case htTop:
		return TitleBarHitTop
	case htTopLeft:
		return TitleBarHitTopLeft
	case htTopRight:
		return TitleBarHitTopRight
	default:
		return TitleBarHitClient
	}
}

func isCaptionHit(hit TitleBarHit) bool {
	return hit == TitleBarHitMinButton || hit == TitleBarHitMaxButton || hit == TitleBarHitClose
}

func newD2DWindow(drv *d2dDriver, title string) *d2dWindow {
	w := &d2dWindow{
		drv:           drv,
		title:         title,
		dpi:           96.0,
		currentCursor: desktop.DefaultCursor,
		isActive:      true,
	}
	w.canvas = newD2DCanvas(w)
	w.canvas.OnFocus = func(fyne.Focusable) { w.syncIMEFocus() }
	w.canvas.OnUnfocus = func() { w.syncIMEFocus() }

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

	if drv.tsfMgr != nil {
		tsfDoc, tsfErr := drv.tsfMgr.NewDocument(hwnd, w)
		if tsfErr != nil {
			fyne.LogError("fyned2d: failed to create TSF document", tsfErr)
		} else {
			w.tsfDoc = tsfDoc
		}
	}

	w.dpi = getWindowDPI(hwnd)
	w.canvas.scale = w.computedScale()

	var cr winRect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w.physW = uint32(max(cr.right-cr.left, 1))
	w.physH = uint32(max(cr.bottom-cr.top, 1))

	if drv.dev != nil {
		surf, surfErr := drv.dev.NewSurface(hwnd, w.physW, w.physH, w.effectiveDPI())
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
	w.applyWindowIcon(nil)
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

func (w *d2dWindow) effectiveDPI() float32 {
	return w.canvas.Scale() * 96.0
}

func (w *d2dWindow) reloadScale(resizeWindow bool) {
	newScale := w.computedScale()
	if math.Abs(float64(newScale-w.canvas.scale)) < 0.001 {
		return
	}
	prevLogical := w.canvas.Size()
	w.canvas.scale = newScale
	if w.paint != nil {
		w.paint.SetFrameBufferScale(newScale)
	}

	shouldResizeWin := resizeWindow && w.hwnd != 0 && !w.fullScreen && !isWindowZoomed(w.hwnd) && !isWindowIconic(w.hwnd)
	if shouldResizeWin {
		cw, ch := ComputeRescaledClientSize(prevLogical, w.canvas.MinSize(), newScale)
		style, _, _ := procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
		exStyle := uintptr(wsExAppWindow | wsExNoRedirectionBitmap)
		ww, wh := w.adjustWindowSize(style, exStyle, cw, ch)
		oldPhysW, oldPhysH := w.physW, w.physH
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(ww), uintptr(wh), swpNoMove|swpNoZOrder|swpNoActivate)
		if w.physW == oldPhysW && w.physH == oldPhysH {
			if w.surf != nil && w.physW > 0 && w.physH > 0 {
				if err := w.surf.Resize(w.physW, w.physH, w.effectiveDPI()); err != nil {
					if errors.Is(err, native.ErrDeviceLost) && w.drv != nil {
						w.drv.recoverDeviceLost()
					} else {
						fyne.LogError("fyned2d: Resize failed on scale reload", err)
					}
				}
			}
			logicalSize := fyne.NewSize(float32(w.physW)/newScale, float32(w.physH)/newScale)
			w.canvas.Resize(logicalSize)
		}
	} else {
		if w.surf != nil && w.physW > 0 && w.physH > 0 {
			if err := w.surf.Resize(w.physW, w.physH, w.effectiveDPI()); err != nil {
				if errors.Is(err, native.ErrDeviceLost) && w.drv != nil {
					w.drv.recoverDeviceLost()
				} else {
					fyne.LogError("fyned2d: Resize failed on scale reload", err)
				}
			}
		}
		logicalSize := fyne.NewSize(float32(w.physW)/newScale, float32(w.physH)/newScale)
		w.canvas.Resize(logicalSize)
	}
	for _, overlay := range w.canvas.Overlays().List() {
		overlay.Refresh()
	}
	w.canvas.SetDirty()
}

func (w *d2dWindow) renderFrame(syncInterval uint32) {
	if w.closed {
		return
	}
	if w.surf == nil && w.drv != nil {
		if !w.drv.recoverDeviceLost() || w.surf == nil {
			return
		}
	}
	if w.surf == nil || w.paint == nil {
		return
	}
	w.canvas.FreeDirtyTextures()
	w.canvas.EnsureMinSize()
	w.canvas.paint(w.canvas.Size())
	if err := w.paint.FinishFrame(syncInterval); err != nil {
		if errors.Is(err, native.ErrDeviceLost) && w.drv != nil {
			if w.drv.recoverDeviceLost() && w.surf != nil && w.paint != nil && w.visible {
				w.canvas.FreeDirtyTextures()
				w.canvas.EnsureMinSize()
				w.canvas.paint(w.canvas.Size())
				_ = w.paint.FinishFrame(syncInterval)
			}
			return
		}
		fyne.LogError("fyned2d: present failed", err)
	}
	if w.drv != nil && w.drv.dev != nil && !w.drv.shaderRenderErrLogged {
		if shErr := w.drv.dev.LastShaderError(); shErr != nil {
			w.drv.shaderRenderErrLogged = true
			fyne.LogError("fyned2d: shader PrepareForRender failed", shErr)
		}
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
	w.runOnMain(func() {
		if w.hwnd == 0 {
			w.canvas.Resize(size)
			return
		}
		if w.fullScreen || isWindowZoomed(w.hwnd) || isWindowIconic(w.hwnd) {
			return
		}
		scale := w.canvas.Scale()
		cw, ch := ComputeRescaledClientSize(size, w.canvas.MinSize(), scale)
		style, _, _ := procGetWindowLongPtrW.Call(w.hwnd, gwlStyle)
		exStyle := uintptr(wsExAppWindow | wsExNoRedirectionBitmap)
		ww, wh := w.adjustWindowSize(style, exStyle, cw, ch)
		oldPhysW, oldPhysH := w.physW, w.physH
		_, _, _ = procSetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(ww), uintptr(wh), swpNoMove|swpNoZOrder|swpNoActivate)
		if w.physW == oldPhysW && w.physH == oldPhysH {
			logicalSize := fyne.NewSize(float32(w.physW)/scale, float32(w.physH)/scale)
			w.canvas.Resize(logicalSize)
		}
	})
}

func (w *d2dWindow) RequestFocus() {
	w.runOnMain(func() {
		if w.hwnd == 0 {
			return
		}
		if isWindowIconic(w.hwnd) {
			_, _, _ = procShowWindow.Call(w.hwnd, swRestore)
		}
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
	w.runOnMain(func() {
		w.applyWindowIcon(icon)
	})
}

func (w *d2dWindow) destroyWindowIcons() {
	if w.hIconBig != 0 {
		_, _, _ = procDestroyIcon.Call(w.hIconBig)
		w.hIconBig = 0
	}
	if w.hIconSmall != 0 {
		_, _, _ = procDestroyIcon.Call(w.hIconSmall)
		w.hIconSmall = 0
	}
}

func createHICONFromICO(icoBytes []byte, width, height int32) uintptr {
	entry, ok := selectICOEntry(icoBytes, int(width), int(height))
	if !ok || len(entry) == 0 {
		return 0
	}
	hIcon, _, _ := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&entry[0])),
		uintptr(len(entry)),
		1,
		0x00030000,
		uintptr(width),
		uintptr(height),
		lrDefaultColor,
	)
	return hIcon
}

func (w *d2dWindow) applyWindowIcon(res fyne.Resource) {
	if w.hwnd == 0 || w.closed {
		return
	}
	if res == nil {
		if a := fyne.CurrentApp(); a != nil {
			res = a.Icon()
		}
	}
	if res == nil {
		_, _, _ = procSendMessageW.Call(w.hwnd, wmSetIcon, iconBig, 0)
		_, _, _ = procSendMessageW.Call(w.hwnd, wmSetIcon, iconSmall, 0)
		w.destroyWindowIcons()
		return
	}
	icoBytes, err := EncodeTrayIconICO(res)
	if err != nil {
		return
	}
	bigW, _, _ := procGetSystemMetrics.Call(smCxIcon)
	bigH, _, _ := procGetSystemMetrics.Call(smCyIcon)
	smW, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	smH, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if bigW == 0 {
		bigW = 32
	}
	if bigH == 0 {
		bigH = 32
	}
	if smW == 0 {
		smW = 16
	}
	if smH == 0 {
		smH = 16
	}
	newBig := createHICONFromICO(icoBytes, int32(bigW), int32(bigH))
	newSmall := createHICONFromICO(icoBytes, int32(smW), int32(smH))
	if newBig == 0 && newSmall == 0 {
		return
	}
	oldBig, oldSmall := w.hIconBig, w.hIconSmall
	w.hIconBig = newBig
	w.hIconSmall = newSmall
	_, _, _ = procSendMessageW.Call(w.hwnd, wmSetIcon, iconBig, newBig)
	_, _, _ = procSendMessageW.Call(w.hwnd, wmSetIcon, iconSmall, newSmall)
	if oldBig != 0 {
		_, _, _ = procDestroyIcon.Call(oldBig)
	}
	if oldSmall != 0 {
		_, _, _ = procDestroyIcon.Call(oldSmall)
	}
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
		showCmd := uintptr(swShow)
		if isWindowZoomed(w.hwnd) {
			showCmd = swShowMaximized
		}
		_, _, _ = procShowWindow.Call(w.hwnd, showCmd)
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

		if w.oleDrop != nil {
			w.oleDrop.Close()
			w.oleDrop = nil
		}
		w.oleDropHandler = nil

		if w.tsfDoc != nil {
			w.tsfDoc.TerminateComposition()
			w.tsfDoc.Close()
			w.tsfDoc = nil
		}
		w.imeTarget = nil
		w.imeTargetObj = nil
		w.imeTSFFocused = false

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
		w.destroyWindowIcons()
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
	return newDriverClipboard(w.drv)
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

func (w *d2dWindow) findClickTarget(pos fyne.Position, dragStarted bool) (fyne.CanvasObject, fyne.Position) {
	return w.findAt(pos, func(o fyne.CanvasObject) bool {
		switch o.(type) {
		case fyne.Tappable, fyne.SecondaryTappable, fyne.DoubleTappable, fyne.Focusable, desktop.Mouseable:
			return true
		case fyne.Draggable:
			if dragStarted {
				return true
			}
		}
		return false
	})
}

func (w *d2dWindow) unfocusIfNeeded(pos fyne.Position, co fyne.CanvasObject) {
	focused := w.canvas.Focused()
	if focused == nil {
		return
	}
	if wid, ok := co.(fyne.Focusable); !ok || wid != focused {
		ignore := false
		if focusedObj, ok := focused.(fyne.CanvasObject); ok {
			found, _ := w.findAt(pos, func(object fyne.CanvasObject) bool {
				return object == focusedObj
			})
			ignore = found != nil
		}
		if !ignore {
			w.canvas.Unfocus()
		}
	}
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

	if w.mousePressed != 0 && w.mousePressed != desktop.MouseButtonSecondary {
		dx := pos.X - w.mouseDownPos.X
		dy := pos.Y - w.mouseDownPos.Y
		if !w.dragStarted && (math.Abs(float64(dx)) >= float64(dragMoveThresholdDIP) || math.Abs(float64(dy)) >= float64(dragMoveThresholdDIP)) {
			dragObj, dragRel := w.findAt(w.mouseDownPos, func(o fyne.CanvasObject) bool {
				_, ok := o.(fyne.Draggable)
				return ok
			})
			if dragObj != nil {
				w.dragging = dragObj.(fyne.Draggable)
				w.dragOffset = w.mouseDownPos.Subtract(dragRel)
				w.dragObjStart = dragObj.Position()
				w.dragStarted = true
				w.lastDragPos = w.mouseDownPos
			}
		}
		if w.dragStarted && w.dragging != nil {
			objDelta := w.dragObjStart.Subtract(w.dragging.(fyne.CanvasObject).Position())
			delta := fyne.Delta{DX: pos.X - w.lastDragPos.X, DY: pos.Y - w.lastDragPos.Y}
			w.lastDragPos = pos
			ev := &fyne.DragEvent{
				PointEvent: fyne.PointEvent{
					AbsolutePosition: pos,
					Position:         pos.Subtract(w.dragOffset).Add(objDelta),
				},
				Dragged: delta,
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
	w.mousePressedObj = nil

	if w.tsfDoc != nil && w.tsfDoc.IsComposing() {
		w.tsfDoc.TerminateComposition()
	}

	co, rel := w.findClickTarget(pos, false)
	if m, ok := co.(desktop.Mouseable); ok {
		m.MouseDown(&desktop.MouseEvent{
			PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
			Button:     btn,
			Modifier:   w.currentModifiers(),
		})
	}
	w.unfocusIfNeeded(pos, co)

	if _, tap := co.(fyne.Tappable); tap {
		w.mousePressedObj = co
	} else if _, altTap := co.(fyne.SecondaryTappable); altTap {
		w.mousePressedObj = co
	}
	w.syncIMEFocus()
	w.syncIMETextFromEntry()
}

func (w *d2dWindow) cancelMouseCapture() {
	if w.pressedCaption != TitleBarHitClient {
		w.pressedCaption = TitleBarHitClient
		if w.canvas != nil {
			w.canvas.SetDirty()
		}
	}
	if w.mousePressed == 0 && !w.dragStarted && w.dragging == nil && w.mousePressedObj == nil {
		return
	}
	wasDragging := w.dragStarted && w.dragging != nil
	dragged := w.dragging
	w.dragging = nil
	w.dragStarted = false
	w.mousePressed = 0
	w.mousePressedObj = nil
	if wasDragging {
		dragged.DragEnd()
	}
}

func (w *d2dWindow) handleMouseUp(pos fyne.Position, btn desktop.MouseButton) {
	wasDragging := w.dragStarted && w.dragging != nil
	dragged := w.dragging
	dragOffset := w.dragOffset
	pressedObj := w.mousePressedObj

	// Clear press/drag state before ReleaseCapture so synchronous WM_CAPTURECHANGED
	// cannot emit a duplicate DragEnd notification.
	w.dragging = nil
	w.dragStarted = false
	w.mousePressed = 0
	w.mousePressedObj = nil
	_, _, _ = procReleaseCapture.Call()

	co, rel := w.findClickTarget(pos, wasDragging)
	if dragged != nil {
		if dm, ok := dragged.(desktop.Mouseable); ok {
			dm.MouseUp(&desktop.MouseEvent{
				PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: pos.Subtract(dragOffset)},
				Button:     btn,
				Modifier:   w.currentModifiers(),
			})
		} else if m, ok := co.(desktop.Mouseable); ok {
			m.MouseUp(&desktop.MouseEvent{
				PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
				Button:     btn,
				Modifier:   w.currentModifiers(),
			})
		}
	} else if m, ok := co.(desktop.Mouseable); ok {
		m.MouseUp(&desktop.MouseEvent{
			PointEvent: fyne.PointEvent{AbsolutePosition: pos, Position: rel},
			Button:     btn,
			Modifier:   w.currentModifiers(),
		})
	}
	w.unfocusIfNeeded(pos, co)

	if wasDragging {
		dragged.DragEnd()
		w.syncIMEFocus()
		w.syncIMETextFromEntry()
		return
	}

	if co == nil || co != pressedObj {
		w.syncIMEFocus()
		w.syncIMETextFromEntry()
		return
	}

	ev := &fyne.PointEvent{AbsolutePosition: pos, Position: rel}
	switch btn {
	case desktop.MouseButtonPrimary:
		if tap, ok := co.(fyne.Tappable); ok {
			tap.Tapped(ev)
		}
	case desktop.MouseButtonSecondary:
		if sec, ok := co.(fyne.SecondaryTappable); ok {
			prevOverlay := w.canvas.Overlays().Top()
			sec.TappedSecondary(ev)
			if prevOverlay != nil && !slices.Contains(w.canvas.Overlays().List(), prevOverlay) {
				if secObj, secRel := w.findAt(pos, func(o fyne.CanvasObject) bool {
					_, ok := o.(fyne.SecondaryTappable)
					return ok
				}); secObj != nil {
					secObj.(fyne.SecondaryTappable).TappedSecondary(&fyne.PointEvent{
						AbsolutePosition: pos,
						Position:         secRel,
					})
				}
			}
		}
	}
	w.syncIMEFocus()
	w.syncIMETextFromEntry()
}

func (w *d2dWindow) handleDoubleClick(pos fyne.Position) {
	if dblObj, rel := w.findAt(pos, func(o fyne.CanvasObject) bool {
		_, ok := o.(fyne.DoubleTappable)
		return ok
	}); dblObj != nil {
		dblObj.(fyne.DoubleTappable).DoubleTapped(&fyne.PointEvent{AbsolutePosition: pos, Position: rel})
		return
	}
	w.handleMouseDown(pos, desktop.MouseButtonPrimary)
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

func (w *d2dWindow) capturesTab(mod fyne.KeyModifier) bool {
	if ent, ok := w.canvas.Focused().(fyne.Tabbable); ok && ent.AcceptsTab() {
		return true
	}
	switch mod {
	case 0:
		w.canvas.FocusNext()
		w.syncIMEFocus()
	case fyne.KeyModifierShift:
		w.canvas.FocusPrevious()
		w.syncIMEFocus()
	}
	return false
}

func (w *d2dWindow) triggersShortcut(keyName fyne.KeyName, mod fyne.KeyModifier) bool {
	sc := BuildWin32Shortcut(keyName, mod, w.Clipboard())
	if sc == nil {
		return false
	}
	if focused, ok := w.canvas.Focused().(fyne.Shortcutable); ok {
		shouldRun := true
		type selectableText interface {
			fyne.Disableable
			SelectedText() string
		}
		if dis, ok := focused.(selectableText); ok && dis.Disabled() {
			shouldRun = sc.ShortcutName() == "Copy"
		}
		if shouldRun {
			focused.TypedShortcut(sc)
		}
		return shouldRun
	}
	w.canvas.TypedShortcut(sc)
	return true
}

func (w *d2dWindow) handleKeyDown(vk, lParam uintptr) {
	if vk == vkProcessKey || w.isIMEComposing() {
		w.suppressChar = true
		return
	}
	defer func() {
		w.syncIMEFocus()
		w.syncIMETextFromEntry()
	}()
	w.suppressChar = false
	mod := w.currentModifiers()
	w.drv.currentKeyModifiers = mod

	keyName := MapWin32VirtualKey(vk, lParam)
	scancode := int((lParam >> 16) & 0xFF)
	isRepeat := (lParam & (1 << 30)) != 0
	ev := &fyne.KeyEvent{Name: keyName, Physical: fyne.HardwareKey{ScanCode: scancode}}

	if !isRepeat && keyName != "" {
		if focused := w.canvas.Focused(); focused != nil {
			if keyable, ok := focused.(desktop.Keyable); ok {
				keyable.KeyDown(ev)
			}
		} else if fn := w.canvas.OnKeyDown(); fn != nil {
			fn(ev)
		}
	}

	modOtherThanShift := mod & (fyne.KeyModifierControl | fyne.KeyModifierAlt | fyne.KeyModifierSuper)
	if keyName == fyne.KeyTab && modOtherThanShift == 0 && !w.capturesTab(mod) {
		w.suppressChar = true
		return
	}

	if w.triggersShortcut(keyName, mod) {
		w.suppressChar = mod&fyne.KeyModifierControl == 0 || mod&fyne.KeyModifierAlt == 0
		return
	}

	if keyName == "" {
		return
	}
	if focused := w.canvas.Focused(); focused != nil {
		focused.TypedKey(ev)
	} else if fn := w.canvas.OnTypedKey(); fn != nil {
		fn(ev)
	}
}

func (w *d2dWindow) handleKeyUp(vk, lParam uintptr) {
	w.suppressChar = false
	w.drv.currentKeyModifiers = w.currentModifiers()
	keyName := MapWin32VirtualKey(vk, lParam)
	if keyName == "" {
		return
	}
	scancode := int((lParam >> 16) & 0xFF)
	ev := &fyne.KeyEvent{Name: keyName, Physical: fyne.HardwareKey{ScanCode: scancode}}
	if focused := w.canvas.Focused(); focused != nil {
		if keyable, ok := focused.(desktop.Keyable); ok {
			keyable.KeyUp(ev)
		}
	} else if fn := w.canvas.OnKeyUp(); fn != nil {
		fn(ev)
	}
}

func (w *d2dWindow) handleChar(r rune) {
	if w.isIMEComposing() {
		return
	}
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
	w.syncIMETextFromEntry()
}

func (w *d2dWindow) isIMEComposing() bool {
	return w.tsfDoc != nil && w.tsfDoc.IsComposing()
}

func (w *d2dWindow) syncIMEFocus() {
	var nextTarget driverkit.IMEEditable
	var nextObj fyne.CanvasObject
	if focused := w.canvas.Focused(); focused != nil {
		if ed, ok := focused.(driverkit.IMEEditable); ok && ed.IMEEnabled() {
			nextTarget = ed
			nextObj, _ = focused.(fyne.CanvasObject)
		}
	}
	if nextTarget != w.imeTarget {
		if w.tsfDoc != nil && w.tsfDoc.IsComposing() {
			w.tsfDoc.TerminateComposition()
			if w.closed {
				return
			}
		}
		if w.imeTarget != nil {
			w.imeTarget.CancelIMEPreedit()
		}
		w.imeTarget = nextTarget
		w.imeTargetObj = nextObj
		w.imeLastText = ""
		w.imeLastSelStart = -1
		w.imeLastSelEnd = -1
	}
	wantFocus := w.imeTarget != nil && w.hasWinFocus
	if w.tsfDoc != nil && wantFocus != w.imeTSFFocused {
		w.imeTSFFocused = wantFocus
		w.tsfDoc.SetFocus(wantFocus)
	}
	if w.imeTarget != nil {
		w.syncIMETextFromEntry()
	}
}

func (w *d2dWindow) syncIMETextFromEntry() {
	if w.tsfDoc == nil || w.imeTarget == nil || w.tsfDoc.IsComposing() {
		return
	}
	text, selStart, selEnd := w.imeTarget.IMEState()
	if text == w.imeLastText && selStart == w.imeLastSelStart && selEnd == w.imeLastSelEnd {
		return
	}
	w.imeLastText = text
	w.imeLastSelStart = selStart
	w.imeLastSelEnd = selEnd
	u16 := EncodeUTF16(text)
	s16 := RuneOffsetToUTF16(text, selStart)
	e16 := RuneOffsetToUTF16(text, selEnd)
	w.tsfDoc.SyncText(u16, s16, e16)
}

func (w *d2dWindow) clientOriginScreen() (int32, int32) {
	if w.hwnd == 0 {
		return 0, 0
	}
	var pt winPoint
	_, _, _ = procClientToScreen.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt.x, pt.y
}

func (w *d2dWindow) OnTSFPreedit(replaceStartUTF16, replaceEndUTF16 int, preeditUTF16 []uint16, selStartUTF16, selEndUTF16 int) {
	target := w.imeTarget
	if target == nil || w.closed {
		return
	}
	committed, _, _ := target.IMEState()
	rStart := UTF16OffsetToRune(committed, replaceStartUTF16)
	rEnd := UTF16OffsetToRune(committed, replaceEndUTF16)
	preedit := DecodeUTF16(preeditUTF16)
	pSelStart := UTF16OffsetToRune(preedit, selStartUTF16)
	pSelEnd := UTF16OffsetToRune(preedit, selEndUTF16)
	target.SetIMEPreedit(rStart, rEnd, preedit, pSelStart, pSelEnd)
	if w.closed || w.imeTarget != target || w.canvas == nil {
		return
	}
	w.canvas.SetDirty()
}

func (w *d2dWindow) OnTSFCommit(replaceStartUTF16, replaceEndUTF16 int, insertUTF16 []uint16, _, selEndUTF16 int) {
	target := w.imeTarget
	if target == nil || w.closed {
		return
	}
	committed, _, _ := target.IMEState()
	rStart := UTF16OffsetToRune(committed, replaceStartUTF16)
	rEnd := UTF16OffsetToRune(committed, replaceEndUTF16)
	insert := DecodeUTF16(insertUTF16)
	oldRunes := []rune(committed)
	if rStart < 0 {
		rStart = 0
	}
	if rStart > len(oldRunes) {
		rStart = len(oldRunes)
	}
	if rEnd < rStart {
		rEnd = rStart
	}
	if rEnd > len(oldRunes) {
		rEnd = len(oldRunes)
	}
	var b strings.Builder
	b.WriteString(string(oldRunes[:rStart]))
	b.WriteString(insert)
	b.WriteString(string(oldRunes[rEnd:]))
	cursorRune := UTF16OffsetToRune(b.String(), selEndUTF16)
	target.CommitIMEText(rStart, rEnd, insert, cursorRune)
	if w.closed || w.imeTarget != target || w.canvas == nil {
		return
	}
	w.imeLastText = ""
	w.imeLastSelStart = -1
	w.imeLastSelEnd = -1
	w.canvas.SetDirty()
	if w.drv != nil && w.drv.tasks != nil && w.drv.tasks.IsRunning() {
		w.drv.DoFromGoroutine(func() {
			if !w.closed && w.imeTarget == target {
				w.syncIMETextFromEntry()
			}
		}, false)
	}
}

func (w *d2dWindow) OnTSFCancel() {
	target := w.imeTarget
	if target == nil || w.closed {
		return
	}
	target.CancelIMEPreedit()
	if w.closed || w.imeTarget != target || w.canvas == nil {
		return
	}
	w.canvas.SetDirty()
}

func (w *d2dWindow) OnTSFSelection(selStartUTF16, selEndUTF16 int) {
	target := w.imeTarget
	if target == nil || w.closed {
		return
	}
	committed, _, _ := target.IMEState()
	rStart := UTF16OffsetToRune(committed, selStartUTF16)
	rEnd := UTF16OffsetToRune(committed, selEndUTF16)
	target.SetIMESelection(rStart, rEnd)
	if w.closed || w.imeTarget != target || w.canvas == nil {
		return
	}
	_, w.imeLastSelStart, w.imeLastSelEnd = target.IMEState()
	w.canvas.SetDirty()
}

func (w *d2dWindow) GetTSFTextExt(startRune, endRune int) (int32, int32, int32, int32, bool) {
	if w.imeTarget == nil || w.imeTargetObj == nil || w.hwnd == 0 {
		return 0, 0, 0, 0, false
	}
	localPos, localSize := w.imeTarget.IMETextRect(startRune, endRune)
	entryAbs := w.drv.AbsolutePositionForObject(w.imeTargetObj)
	ox, oy := w.clientOriginScreen()
	l, t, r, b := ComputeScreenRectDIPToPx(entryAbs, localPos, localSize, w.canvas.Scale(), ox, oy)
	return l, t, r, b, true
}

func (w *d2dWindow) GetTSFScreenExt() (int32, int32, int32, int32, bool) {
	if w.imeTargetObj == nil || w.hwnd == 0 {
		return 0, 0, 0, 0, false
	}
	entryAbs := w.drv.AbsolutePositionForObject(w.imeTargetObj)
	ox, oy := w.clientOriginScreen()
	l, t, r, b := ComputeScreenRectDIPToPx(entryAbs, fyne.Position{}, w.imeTargetObj.Size(), w.canvas.Scale(), ox, oy)
	return l, t, r, b, true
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
			ww, wh := w.adjustWindowSize(style, exStyle, minCW, minCH)
			mmi.ptMinTrackSize.x = ww
			mmi.ptMinTrackSize.y = wh
			_, _, _ = procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&mmi)), unsafe.Sizeof(mmi))
			return 0
		}
	case wmMove:
		if w.tsfDoc != nil && w.imeTarget != nil {
			w.tsfDoc.NotifyLayout()
		}
	case wmSize:
		newW := uint32(lowWordInt16(lParam))
		newH := uint32(highWordInt16(lParam))
		if newW > 0 && newH > 0 {
			w.physW = newW
			w.physH = newH
			w.dpi = getWindowDPI(w.hwnd)
			scale := w.canvas.Scale()
			if w.surf != nil {
				if err := w.surf.Resize(newW, newH, w.effectiveDPI()); err != nil {
					if errors.Is(err, native.ErrDeviceLost) && w.drv != nil {
						w.drv.recoverDeviceLost()
					} else {
						fyne.LogError("fyned2d: Resize failed", err)
					}
				}
			}
			if w.paint != nil {
				w.paint.SetOutputSize(int(newW), int(newH))
				w.paint.SetFrameBufferScale(scale)
			}
			logicalSize := fyne.NewSize(float32(newW)/scale, float32(newH)/scale)
			w.canvas.Resize(logicalSize)
			if w.tsfDoc != nil && w.imeTarget != nil {
				w.tsfDoc.NotifyLayout()
			}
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
			w.reloadScale(false)
			_, _, _ = procSetWindowPos.Call(
				w.hwnd, 0,
				uintptr(suggested.left),
				uintptr(suggested.top),
				uintptr(suggested.right-suggested.left),
				uintptr(suggested.bottom-suggested.top),
				swpNoZOrder|swpNoActivate,
			)
			if w.surf != nil && w.physW > 0 && w.physH > 0 {
				if err := w.surf.Resize(w.physW, w.physH, w.effectiveDPI()); err != nil {
					if errors.Is(err, native.ErrDeviceLost) && w.drv != nil {
						w.drv.recoverDeviceLost()
					} else {
						fyne.LogError("fyned2d: Resize failed on DPI change", err)
					}
				}
			}
			if w.tsfDoc != nil && w.imeTarget != nil {
				w.tsfDoc.NotifyLayout()
			}
			if w.visible {
				w.renderFrame(0)
			}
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
	case wmNCCalcSize:
		if w.customTitleBar.Enabled && !w.fullScreen && wParam != 0 && lParam != 0 {
			var params ncCalcSizeParams
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&params)), lParam, unsafe.Sizeof(params))
			origTop := params.rgrc[0].top
			_, _, _ = procDefWindowProcW.Call(w.hwnd, uintptr(message), wParam, lParam)
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&params)), lParam, unsafe.Sizeof(params))
			if isWindowZoomed(w.hwnd) {
				if mi, ok := getMonitorInfoForWindow(w.hwnd); ok {
					params.rgrc[0].top = mi.rcWork.top
				} else {
					params.rgrc[0].top = origTop
				}
			} else {
				params.rgrc[0].top = origTop
			}
			_, _, _ = procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&params)), unsafe.Sizeof(params))
			return 0
		}
	case wmNCHitTest:
		if w.customTitleBar.Enabled && !w.fullScreen {
			defHT, _, _ := procDefWindowProcW.Call(w.hwnd, uintptr(message), wParam, lParam)
			if defHT != htClient {
				return defHT
			}
			pt := winPoint{x: lowWordInt16(lParam), y: highWordInt16(lParam)}
			_, _, _ = procScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
			var cr winRect
			_, _, _ = procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&cr)))
			winW := cr.right - cr.left
			barH, btnW := w.titleBarMetrics()
			scale := w.canvas.Scale()
			dipPos := fyne.NewPos(float32(pt.x)/scale, float32(pt.y)/scale)
			isInteractive := false
			if dipPos.Y >= 0 && dipPos.Y < barH {
				isInteractive = IsTitleBarPointInteractive(
					dipPos,
					w.canvas.Overlays().Top(),
					w.canvas.Content(),
					w.customTitleBar.IsInteractive,
				)
			}
			hit := HitTestTitleBar(pt.x, pt.y, winW, w.dpi, scale, isWindowZoomed(w.hwnd), barH, btnW, isInteractive)
			return titleBarHitToWin32(hit)
		}
	case wmNCRButtonDown:
		if w.customTitleBar.Enabled && wParam == htCaption {
			// Prevent DefWindowProcW from capturing the mouse and swallowing WM_NCRBUTTONUP.
			return 0
		}
	case wmNCRButtonUp:
		if w.customTitleBar.Enabled && wParam == htCaption {
			postSystemMenuAtCursor(w.hwnd)
			return 0
		}
	case wmNCMouseMove:
		if w.customTitleBar.Enabled && !w.fullScreen {
			hit := win32HTToTitleBarHit(wParam)
			nextHover := TitleBarHitClient
			if isCaptionHit(hit) {
				nextHover = hit
			}
			if !w.trackingNC {
				tme := trackMouseEvent{
					cbSize:    uint32(unsafe.Sizeof(trackMouseEvent{})),
					dwFlags:   tmeLeave | tmeNonClient,
					hwndTrack: w.hwnd,
				}
				_, _, _ = procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
				w.trackingNC = true
			}
			if nextHover != w.hoveredCaption {
				w.hoveredCaption = nextHover
				if w.visible {
					w.renderFrame(0)
				}
			}
			if isCaptionHit(hit) {
				return 0
			}
		}
	case wmNCMouseLeave:
		if w.customTitleBar.Enabled {
			w.trackingNC = false
			if w.hoveredCaption != TitleBarHitClient || w.pressedCaption != TitleBarHitClient {
				w.hoveredCaption = TitleBarHitClient
				w.pressedCaption = TitleBarHitClient
				if w.visible {
					w.renderFrame(0)
				}
			}
			return 0
		}
	case wmNCLButtonDown:
		if w.customTitleBar.Enabled && !w.fullScreen {
			hit := win32HTToTitleBarHit(wParam)
			if isCaptionHit(hit) {
				w.pressedCaption = hit
				if w.visible {
					w.renderFrame(0)
				}
				return 0
			}
		}
	case wmNCLButtonUp:
		if w.customTitleBar.Enabled && w.pressedCaption != TitleBarHitClient {
			btn := w.pressedCaption
			w.pressedCaption = TitleBarHitClient
			if w.visible {
				w.renderFrame(0)
			}
			if win32HTToTitleBarHit(wParam) == btn {
				switch btn {
				case TitleBarHitMinButton:
					_, _, _ = procPostMessageW.Call(w.hwnd, wmSysCommand, scMinimize, 0)
				case TitleBarHitMaxButton:
					if isWindowZoomed(w.hwnd) {
						_, _, _ = procPostMessageW.Call(w.hwnd, wmSysCommand, scRestore, 0)
					} else {
						_, _, _ = procPostMessageW.Call(w.hwnd, wmSysCommand, scMaximize, 0)
					}
				case TitleBarHitClose:
					_, _, _ = procPostMessageW.Call(w.hwnd, wmSysCommand, scClose, 0)
				}
			}
			return 0
		}
	case wmActivate:
		active := lowWordInt16(wParam) != waInactive
		if w.isActive != active {
			w.isActive = active
			if w.customTitleBar.Enabled && w.canvas != nil {
				w.canvas.SetDirty()
			}
		}
	case wmSetFocus:
		w.hasWinFocus = true
		w.canvas.FocusGained()
		w.syncIMEFocus()
		if w.customTitleBar.Enabled {
			w.canvas.SetDirty()
		}
		return 0
	case wmKillFocus:
		if w.tsfDoc != nil && w.tsfDoc.IsComposing() {
			w.tsfDoc.TerminateComposition()
		}
		w.pendingHighSurrogate = 0
		w.hasWinFocus = false
		w.canvas.FocusLost()
		w.syncIMEFocus()
		if w.customTitleBar.Enabled {
			w.canvas.SetDirty()
		}
		return 0
	case wmIMESetContext:
		lParam &^= iscShowUICompositionWindow
		ret, _, _ := procDefWindowProcW.Call(w.hwnd, uintptr(message), wParam, lParam)
		return ret
	case wmMouseMove:
		if w.hoveredCaption != TitleBarHitClient {
			w.hoveredCaption = TitleBarHitClient
			w.canvas.SetDirty()
		}
		w.handleMouseMove(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)))
		return 0
	case wmMouseLeave:
		w.handleMouseLeave()
		return 0
	case wmLButtonDown:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonPrimary)
		return 0
	case wmLButtonUp:
		if w.pressedCaption != TitleBarHitClient {
			w.pressedCaption = TitleBarHitClient
			w.canvas.SetDirty()
		}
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
	case wmRButtonDblClk:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonSecondary)
		return 0
	case wmMButtonDown:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonTertiary)
		return 0
	case wmMButtonUp:
		w.handleMouseUp(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonTertiary)
		return 0
	case wmMButtonDblClk:
		w.handleMouseDown(w.clientPxToDIP(lowWordInt16(lParam), highWordInt16(lParam)), desktop.MouseButtonTertiary)
		return 0
	case wmCaptureChanged:
		if lParam != w.hwnd {
			w.cancelMouseCapture()
		}
		return 0
	case wmCancelMode:
		w.cancelMouseCapture()
	case wmMouseWheel:
		delta := float32(highWordInt16(wParam)) / wheelDelta * wheelStepDP
		w.handleWheel(delta, 0)
		return 0
	case wmMouseHWheel:
		delta := float32(highWordInt16(wParam)) / wheelDelta * wheelStepDP
		w.handleWheel(0, -delta)
		return 0
	case wmKeyDown:
		w.handleKeyDown(wParam, lParam)
		return 0
	case wmSysKeyDown:
		w.handleKeyDown(wParam, lParam)
	case wmKeyUp:
		w.handleKeyUp(wParam, lParam)
		return 0
	case wmSysKeyUp:
		w.handleKeyUp(wParam, lParam)
	case wmChar:
		r, nextHigh, emit := DecodeWMCharUnit(w.pendingHighSurrogate, uint16(wParam))
		w.pendingHighSurrogate = nextHigh
		if emit {
			w.handleChar(r)
		}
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
