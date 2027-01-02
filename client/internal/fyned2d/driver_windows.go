//go:build windows

package fyned2d

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/theme"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const (
	windowClassName           = "FyneD2DWindowClass"
	msgClassName              = "FyneD2DMessageClass"
	hwndMessage               = ^uintptr(2) // (HWND)-3
	maxTextLayoutCacheEntries = 2048
	maxFontCacheEntries       = 32
	deviceLostRetryBackoff    = 250 * time.Millisecond
)

type d2dDriver struct {
	hInstance       uintptr
	dev             *native.Device
	tsfMgr          *native.TSFManager
	roundRectShader *native.ShaderProgram
	ellipseShader   *native.ShaderProgram
	msgHwnd         uintptr

	windows       []fyne.Window
	windowsByHWND map[uintptr]*d2dWindow

	animation           driverkit.AnimationRunner
	currentKeyModifiers fyne.KeyModifier

	tasks *TaskQueue

	textMu                sync.Mutex
	textCache             *LRUCache[TextLayoutKey, *native.TextLayout]
	fontCache             *LRUCache[string, *native.Font]
	lastRecoverAttempt    time.Time
	recovering            bool
	needsRecovery         bool
	shaderRenderErrLogged bool

	quitOnce sync.Once
	quitting atomic.Bool

	systrayStarted  bool
	systrayStopOnce sync.Once
	systrayMenu     *fyne.Menu
	systrayIcon     fyne.Resource
	systrayWindow   fyne.Window
}

var (
	_ fyne.Driver    = (*d2dDriver)(nil)
	_ desktop.Driver = (*d2dDriver)(nil)

	activeDriver *d2dDriver
	classRegOnce sync.Once
)

// NewDriver initializes the Win32 + Direct2D/DirectComposition Fyne driver.
func NewDriver() fyne.Driver {
	runtime.LockOSThread()
	_, _, _ = procOleInitialize.Call(0)
	if procSetProcessDpiAwarenessContext.Find() == nil {
		_, _, _ = procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorAwareV2)
	}
	driverkit.SetMainGoroutine()
	driverkit.RegisterFileRepository()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	d := &d2dDriver{
		hInstance:     hInstance,
		windowsByHWND: make(map[uintptr]*d2dWindow),
		textCache: NewLRUCache[TextLayoutKey, *native.TextLayout](maxTextLayoutCacheEntries, func(tl *native.TextLayout) {
			if tl != nil {
				tl.Close()
			}
		}),
		fontCache: NewLRUCache[string, *native.Font](maxFontCacheEntries, func(f *native.Font) {
			if f != nil {
				f.Close()
			}
		}),
	}
	d.tasks = NewTaskQueue(func() {
		if d.msgHwnd != 0 {
			_, _, _ = procPostMessageW.Call(d.msgHwnd, wmAppRun, 0, 0)
		}
	})
	activeDriver = d

	dev, err := native.NewDevice()
	if err != nil {
		fyne.LogError("fyned2d: failed to create Direct2D device", err)
	} else {
		d.dev = dev
		d.initBuiltinShaders()
	}

	tsfMgr, tsfErr := native.NewTSFManager()
	if tsfErr != nil {
		fyne.LogError("fyned2d: failed to initialize TSF manager", tsfErr)
	} else {
		d.tsfMgr = tsfMgr
	}

	d.registerClasses()
	d.createMessageWindow()
	return d
}

func (d *d2dDriver) registerClasses() {
	classRegOnce.Do(func() {
		hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		cb := syscall.NewCallback(d2dWndProc)

		winClsPtr, _ := syscall.UTF16PtrFromString(windowClassName)
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			style:         csHRedraw | csVRedraw | csDblClks,
			lpfnWndProc:   cb,
			hInstance:     d.hInstance,
			hCursor:       hCursor,
			hbrBackground: 0,
			lpszClassName: winClsPtr,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		msgClsPtr, _ := syscall.UTF16PtrFromString(msgClassName)
		mc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   cb,
			hInstance:     d.hInstance,
			lpszClassName: msgClsPtr,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&mc)))
	})
}

func (d *d2dDriver) createMessageWindow() {
	clsPtr, _ := syscall.UTF16PtrFromString(msgClassName)
	titlePtr, _ := syscall.UTF16PtrFromString("")
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0,
		0, 0, 0, 0,
		hwndMessage, 0, d.hInstance, 0,
	)
	d.msgHwnd = hwnd
}

func d2dWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	d := activeDriver
	if d != nil && hwnd == d.msgHwnd {
		switch message {
		case wmAppRun:
			d.drainTasks()
			return 0
		case wmTimer:
			if wParam == timerRenderID {
				d.tickAndPaint()
				return 0
			}
		}
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return ret
	}

	if d != nil {
		if w, ok := d.windowsByHWND[hwnd]; ok {
			return w.handleMessage(message, wParam, lParam)
		}
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (d *d2dDriver) drainTasks() {
	if d.tasks != nil {
		d.tasks.Drain()
	}
}

func (d *d2dDriver) tickAndPaint() {
	d.drainTasks()
	d.animation.TickAnimations()
	if d.needsRecovery {
		d.retryPendingRecovery()
	}
	anyRefreshed := false
	for _, fw := range d.windows {
		w := fw.(*d2dWindow)
		if !w.visible || w.closed || w.canvas == nil {
			continue
		}
		w.syncIMEFocus()
		if w.canvas.CheckDirtyAndClear() {
			w.renderFrame(1)
			anyRefreshed = true
		}
	}
	driverkit.CleanCache(anyRefreshed)
}

func (d *d2dDriver) CreateWindow(title string) fyne.Window {
	w := newD2DWindow(d, title)
	d.windows = append(d.windows, w)
	return w
}

func (d *d2dDriver) CreateSplashWindow() fyne.Window {
	return d.CreateWindow("")
}

func (d *d2dDriver) AllWindows() []fyne.Window {
	out := make([]fyne.Window, len(d.windows))
	copy(out, d.windows)
	return out
}

func (d *d2dDriver) removeWindow(target *d2dWindow) {
	for i, w := range d.windows {
		if w == target {
			d.windows = append(d.windows[:i], d.windows[i+1:]...)
			return
		}
	}
}

func fontResourceKey(source fyne.Resource) string {
	if source == nil {
		return ""
	}
	content := source.Content()
	if len(content) == 0 {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write(content)
	return fmt.Sprintf("%s:%016x", source.Name(), h.Sum64())
}

func (d *d2dDriver) initBuiltinShaders() {
	if d.dev == nil {
		return
	}
	d.closeBuiltinShaders()
	d.shaderRenderErrLogged = false
	if err := d.dev.ShaderEffectError(); err != nil {
		fyne.LogError("fyned2d: custom shader effect registration failed; shadows will fall back to flat shapes", err)
		return
	}
	if rr, err := d.dev.CompileHLSL(roundRectSDFHLSL, "main", "round_rect_sdf.hlsl", 0); err != nil {
		fyne.LogError("fyned2d: failed to compile round_rect_sdf shader", err)
	} else {
		d.roundRectShader = rr
	}
	if el, err := d.dev.CompileHLSL(ellipseSDFHLSL, "main", "ellipse_sdf.hlsl", 0); err != nil {
		fyne.LogError("fyned2d: failed to compile ellipse_sdf shader", err)
	} else {
		d.ellipseShader = el
	}
}

func (d *d2dDriver) closeBuiltinShaders() {
	if d.roundRectShader != nil {
		d.roundRectShader.Close()
		d.roundRectShader = nil
	}
	if d.ellipseShader != nil {
		d.ellipseShader.Close()
		d.ellipseShader = nil
	}
}

func (d *d2dDriver) clearTextCaches() {
	d.textMu.Lock()
	d.textCache.Clear()
	d.fontCache.Clear()
	d.textMu.Unlock()
}

func (d *d2dDriver) resolveCustomFontLocked(source fyne.Resource) (*native.Font, string) {
	if source == nil || d.dev == nil {
		return nil, ""
	}
	content := source.Content()
	if len(content) == 0 {
		return nil, ""
	}
	key := fontResourceKey(source)
	if f, ok := d.fontCache.Get(key); ok {
		return f, key
	}
	f, err := d.dev.NewFontFromMemory(content)
	if err != nil {
		fyne.LogError("fyned2d: failed to load in-memory font", err)
		d.fontCache.Put(key, nil)
		return nil, ""
	}
	d.fontCache.Put(key, f)
	return f, key
}

func (d *d2dDriver) getOrCreateTextLayoutLocked(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (*native.TextLayout, native.TextMetrics, error) {
	if d.dev == nil {
		return nil, native.TextMetrics{}, errors.New("fyned2d: device is closed")
	}
	norm := NormalizeSingleLineText(text)
	if fontSize <= 0 {
		fontSize = theme.TextSize()
	}
	customFont, fontKey := d.resolveCustomFontLocked(source)
	family := ResolveSystemFontFamily(style)
	tabWidth := 0
	if strings.ContainsRune(norm, '\t') {
		tabWidth = style.TabWidth
		if tabWidth <= 0 {
			tabWidth = 4
		}
	}
	key := TextLayoutKey{
		Text:          norm,
		FontFamily:    family,
		FontKey:       fontKey,
		FontSize:      fontSize,
		Bold:          style.Bold,
		Italic:        style.Italic,
		Underline:     style.Underline,
		Strikethrough: style.Strikethrough,
		TabWidth:      tabWidth,
	}
	if tl, ok := d.textCache.Get(key); ok {
		return tl, tl.Metrics(), nil
	}

	var tabStop float32
	if tabWidth > 0 {
		spaceStyle := fyne.TextStyle{
			Bold:      style.Bold,
			Italic:    style.Italic,
			Monospace: style.Monospace,
			Symbol:    style.Symbol,
		}
		if _, sm, err := d.getOrCreateTextLayoutLocked(" ", fontSize, spaceStyle, source); err == nil && sm.Width > 0 {
			tabStop = sm.Width * float32(tabWidth)
		}
	}

	tl, err := d.dev.NewTextLayout(
		norm,
		family,
		customFont,
		fontSize,
		style.Bold,
		style.Italic,
		style.Underline,
		style.Strikethrough,
		tabStop,
	)
	if err != nil {
		return nil, native.TextMetrics{}, err
	}
	d.textCache.Put(key, tl)
	return tl, tl.Metrics(), nil
}

func (d *d2dDriver) measureText(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	d.textMu.Lock()
	_, m, err := d.getOrCreateTextLayoutLocked(text, fontSize, style, source)
	d.textMu.Unlock()
	if err == nil {
		return fyne.NewSize(m.Width, m.Height), m.Baseline
	}
	return driverkit.RenderedTextSize(text, fontSize, style, source)
}

func (d *d2dDriver) drawCachedText(
	surf *native.Surface,
	text string,
	fontSize float32,
	style fyne.TextStyle,
	source fyne.Resource,
	pos fyne.Position,
	boxSize fyne.Size,
	align fyne.TextAlign,
	col native.Color,
) {
	d.textMu.Lock()
	defer d.textMu.Unlock()
	tl, m, err := d.getOrCreateTextLayoutLocked(text, fontSize, style, source)
	if err != nil {
		return
	}
	drawX, drawY := ComputeTextDrawOrigin(pos, boxSize, fyne.NewSize(m.Width, m.Height), align)
	_ = surf.DrawTextLayout(tl, drawX, drawY, col)
}

func (d *d2dDriver) clipboardOwnerHWND() uintptr {
	for _, fw := range d.windows {
		if w, ok := fw.(*d2dWindow); ok && !w.closed && w.hwnd != 0 {
			return w.hwnd
		}
	}
	return d.msgHwnd
}

func (d *d2dDriver) recreateWindowSurface(w *d2dWindow) bool {
	if d.dev == nil || w == nil || w.closed || w.hwnd == 0 {
		return true
	}
	w.dpi = getWindowDPI(w.hwnd)
	var cr winRect
	_, _, _ = procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&cr)))
	w.physW = uint32(max(cr.right-cr.left, 1))
	w.physH = uint32(max(cr.bottom-cr.top, 1))
	w.canvas.scale = w.computedScale()

	surf, surfErr := d.dev.NewSurface(w.hwnd, w.physW, w.physH, w.effectiveDPI())
	if surfErr != nil {
		fyne.LogError("fyned2d: failed to recreate surface after device lost", surfErr)
		return false
	}
	w.surf = surf
	if w.paint == nil {
		w.paint = newD2DPainter(w.canvas, surf)
		w.canvas.SetPainter(w.paint)
	} else {
		w.paint.SetSurface(surf)
	}
	w.paint.SetOutputSize(int(w.physW), int(w.physH))
	w.paint.SetFrameBufferScale(w.canvas.scale)
	logicalSize := fyne.NewSize(float32(w.physW)/w.canvas.scale, float32(w.physH)/w.canvas.scale)
	w.canvas.Resize(logicalSize)
	w.canvas.SetDirty()
	return true
}

func (d *d2dDriver) retryPendingRecovery() {
	if d.dev == nil {
		d.recoverDeviceLost()
		return
	}
	if d.recovering {
		return
	}
	now := time.Now()
	if !d.lastRecoverAttempt.IsZero() && now.Sub(d.lastRecoverAttempt) < deviceLostRetryBackoff {
		return
	}
	d.recovering = true
	d.lastRecoverAttempt = now
	defer func() {
		d.recovering = false
	}()

	allOK := true
	for _, fw := range d.windows {
		w := fw.(*d2dWindow)
		if w.closed || w.hwnd == 0 || w.surf != nil {
			continue
		}
		if !d.recreateWindowSurface(w) {
			allOK = false
		}
	}
	if allOK {
		d.needsRecovery = false
		d.lastRecoverAttempt = time.Time{}
	} else {
		d.needsRecovery = true
	}
}

func (d *d2dDriver) recoverDeviceLost() bool {
	if d.recovering {
		return false
	}
	now := time.Now()
	if !d.lastRecoverAttempt.IsZero() && now.Sub(d.lastRecoverAttempt) < deviceLostRetryBackoff {
		return false
	}
	d.recovering = true
	d.lastRecoverAttempt = now
	defer func() {
		d.recovering = false
	}()

	for _, fw := range d.windows {
		w := fw.(*d2dWindow)
		if w.paint != nil {
			w.paint.SetSurface(nil)
		}
		if w.surf != nil {
			w.surf.Close()
			w.surf = nil
		}
	}
	d.clearTextCaches()
	d.closeBuiltinShaders()
	if d.dev != nil {
		d.dev.Close()
		d.dev = nil
	}

	dev, err := native.NewDevice()
	if err != nil {
		d.needsRecovery = true
		fyne.LogError("fyned2d: device recovery failed", err)
		return false
	}
	d.dev = dev
	d.initBuiltinShaders()

	allOK := true
	for _, fw := range d.windows {
		w := fw.(*d2dWindow)
		if w.closed || w.hwnd == 0 {
			continue
		}
		if !d.recreateWindowSurface(w) {
			allOK = false
		}
	}
	if !allOK {
		d.needsRecovery = true
		return false
	}
	d.needsRecovery = false
	d.lastRecoverAttempt = time.Time{}
	return true
}

func (d *d2dDriver) RenderedTextSize(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	return d.measureText(text, fontSize, style, source)
}

func (d *d2dDriver) RenderedTextSizeFor(_ fyne.CanvasObject, text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	return d.measureText(text, fontSize, style, source)
}

func (d *d2dDriver) CanvasForObject(obj fyne.CanvasObject) fyne.Canvas {
	return driverkit.CanvasForObject(obj)
}

func (d *d2dDriver) AbsolutePositionForObject(co fyne.CanvasObject) fyne.Position {
	c := d.CanvasForObject(co)
	if c == nil {
		return fyne.NewPos(0, 0)
	}
	dc, ok := c.(*d2dCanvas)
	if !ok {
		return fyne.NewPos(0, 0)
	}
	return driverkit.AbsolutePositionForObject(co, dc.ObjectTrees())
}

func (d *d2dDriver) Device() fyne.Device {
	return &d2dDevice{}
}

func (d *d2dDriver) CurrentKeyModifiers() fyne.KeyModifier {
	return d.currentKeyModifiers
}

func (d *d2dDriver) HasSecondaryDisplay() bool {
	return false
}

func (d *d2dDriver) StartAnimation(a *fyne.Animation) {
	d.animation.Start(a)
}

func (d *d2dDriver) StopAnimation(a *fyne.Animation) {
	d.animation.Stop(a)
}

func (d *d2dDriver) DoubleTapDelay() time.Duration {
	return 300 * time.Millisecond
}

func (d *d2dDriver) SetDisableScreenBlanking(bool) {}

func (d *d2dDriver) runOnMainSync(fn func()) {
	if fn == nil {
		return
	}
	if driverkit.IsMainGoroutine() {
		fn()
		return
	}
	d.DoFromGoroutine(fn, true)
}

func (d *d2dDriver) DoFromGoroutine(fn func(), wait bool) {
	if d.tasks == nil {
		if fn != nil {
			fn()
		}
		return
	}
	d.tasks.Do(fn, wait, driverkit.IsMainGoroutine())
}

func (d *d2dDriver) catchTerm(stop <-chan struct{}) {
	terminateSignal := make(chan os.Signal, 1)
	signal.Notify(terminateSignal, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(terminateSignal)

	select {
	case <-terminateSignal:
		d.Quit()
	case <-stop:
	}
}

func (d *d2dDriver) Run() {
	if d.tasks.IsRunning() {
		return
	}
	d.tasks.SetRunning(true)

	if a := fyne.CurrentApp(); a != nil {
		a.Settings().AddListener(func(s fyne.Settings) {
			apply := func() {
				driverkit.ResetThemeCaches()
				d.clearTextCaches()
				for _, fw := range d.AllWindows() {
					if w, ok := fw.(*d2dWindow); ok {
						w.reloadScale(true)
					}
				}
				driverkit.ApplySettingsWithCallback(s, a, func(fw fyne.Window) {
					if w, ok := fw.(*d2dWindow); ok {
						for _, overlay := range w.canvas.Overlays().List() {
							overlay.Refresh()
						}
						w.canvas.SetDirty()
					}
				})
			}
			if driverkit.IsMainGoroutine() {
				apply()
			} else {
				d.DoFromGoroutine(apply, false)
			}
		})
		driverkit.TriggerStarted(a)
		driverkit.TriggerEnteredForeground(a)
	}

	stopSig := make(chan struct{})
	go d.catchTerm(stopSig)

	if !d.quitting.Load() {
		if d.msgHwnd != 0 {
			_, _, _ = procSetTimer.Call(d.msgHwnd, timerRenderID, timerRenderMs, 0)
		}

		var m winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}

	d.tasks.SetRunning(false)
	close(stopSig)
	if d.msgHwnd != 0 {
		_, _, _ = procKillTimer.Call(d.msgHwnd, timerRenderID)
	}
	d.stopSystray()
	for _, fw := range d.AllWindows() {
		fw.Close()
	}
	if d.tsfMgr != nil {
		d.tsfMgr.Close()
		d.tsfMgr = nil
	}
	d.tasks.DrainAndStop()
	if a := fyne.CurrentApp(); a != nil {
		driverkit.TriggerExitedForeground(a)
		driverkit.TriggerStopped(a)
		driverkit.FinalizeLifecycle(a)
	}
	d.clearTextCaches()
	d.closeBuiltinShaders()
	if d.dev != nil {
		d.dev.Close()
		d.dev = nil
	}
	if d.msgHwnd != 0 {
		_, _, _ = procDestroyWindow.Call(d.msgHwnd)
		d.msgHwnd = 0
	}
	_, _, _ = procOleUninitialize.Call()
}

func (d *d2dDriver) Quit() {
	d.quitting.Store(true)
	d.quitOnce.Do(func() {
		post := func() {
			d.stopSystray()
			_, _, _ = procPostQuitMessage.Call(0)
		}
		if driverkit.IsMainGoroutine() {
			post()
		} else {
			d.DoFromGoroutine(post, false)
		}
	})
}
