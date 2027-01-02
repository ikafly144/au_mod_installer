//go:build windows

package fyned2d

import (
	"os"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const (
	windowClassName = "FyneD2DWindowClass"
	msgClassName    = "FyneD2DMessageClass"
	hwndMessage     = ^uintptr(2) // (HWND)-3
)

type d2dDriver struct {
	hInstance uintptr
	dev       *native.Device
	msgHwnd   uintptr

	windows       []fyne.Window
	windowsByHWND map[uintptr]*d2dWindow

	animation           driverkit.AnimationRunner
	currentKeyModifiers fyne.KeyModifier

	tasks *TaskQueue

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
	anyRefreshed := false
	for _, fw := range d.windows {
		w := fw.(*d2dWindow)
		if !w.visible || w.closed || w.canvas == nil {
			continue
		}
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

func (d *d2dDriver) RenderedTextSize(text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	return driverkit.RenderedTextSize(text, fontSize, style, source)
}

func (d *d2dDriver) RenderedTextSizeFor(o fyne.CanvasObject, text string, fontSize float32, style fyne.TextStyle, source fyne.Resource) (fyne.Size, float32) {
	return driverkit.RenderedTextSizeFor(o, text, fontSize, style, source)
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
			driverkit.ResetThemeCaches()
			driverkit.ApplySettingsWithCallback(s, a, func(fw fyne.Window) {
				if w, ok := fw.(*d2dWindow); ok {
					w.reloadScale()
					w.canvas.SetDirty()
				}
			})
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
	d.tasks.DrainAndStop()
	if a := fyne.CurrentApp(); a != nil {
		driverkit.TriggerExitedForeground(a)
		driverkit.TriggerStopped(a)
		driverkit.FinalizeLifecycle(a)
	}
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
