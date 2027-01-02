//go:build windows

package main

import (
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const (
	wsOverlappedWindow      = 0x00CF0000
	wsVisible               = 0x10000000
	wsExAppWindow           = 0x00040000
	wsExNoRedirectionBitmap = 0x00200000
	cwUseDefault            = 0x80000000
	swShow                  = 5

	csHRedraw = 0x0002
	csVRedraw = 0x0001

	idcArrow = 32512

	wmDestroy         = 0x0002
	wmSize            = 0x0005
	wmPaint           = 0x000F
	wmEraseBkgnd      = 0x0014
	wmGetMinMaxInfo   = 0x0024
	wmNCCalcSize      = 0x0083
	wmNCHitTest       = 0x0084
	wmNCMouseMove     = 0x00A0
	wmNCLButtonDown   = 0x00A1
	wmNCLButtonUp     = 0x00A2
	wmNCRButtonDown   = 0x00A4
	wmNCRButtonUp     = 0x00A5
	wmKeyDown         = 0x0100
	wmSysCommand      = 0x0112
	wmLButtonUp       = 0x0202
	wmRButtonUp       = 0x0205
	wmNCMouseLeave    = 0x02A2
	wmDPIChanged      = 0x02E0
	wmPopupSystemMenu = 0x0313

	tmeLeave     = 0x00000002
	tmeNonClient = 0x00000010

	scMinimize = 0xF020
	scMaximize = 0xF030
	scClose    = 0xF060
	scRestore  = 0xF120

	monitorDefaultToNearest = 0x00000002

	htClient    = 1
	htCaption   = 2
	htMinButton = 8
	htMaxButton = 9
	htTop       = 12
	htTopLeft   = 13
	htTopRight  = 14
	htClose     = 20

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020

	vkKeyC = 'C'

	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4
	coinitApartmentThreaded              = 0x2

	titleBarHeightDIP = float32(40)
	captionBtnWidth   = float32(46)
	resizeBorderPx    = int32(6)

	sampleJapaneseText = "日本語 ClearType / DirectWrite 検証: こんにちは世界 🎮 漢字・ひらがな・カタカナ"
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type rect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       point
	lPrivate uint32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type ncCalcSizeParams struct {
	rgrc  [3]rect
	lppos uintptr
}

type minMaxInfo struct {
	ptReserved     point
	ptMaxSize      point
	ptMaxPosition  point
	ptMinTrackSize point
	ptMaxTrackSize point
}

type monitorInfo struct {
	cbSize    uint32
	rcMonitor rect
	rcWork    rect
	dwFlags   uint32
}

type trackMouseEvent struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procScreenToClient                = user32.NewProc("ScreenToClient")
	procTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procIsZoomed                      = user32.NewProc("IsZoomed")
	procBeginPaint                    = user32.NewProc("BeginPaint")
	procEndPaint                      = user32.NewProc("EndPaint")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procMonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
	procRtlMoveMemory                 = kernel32.NewProc("RtlMoveMemory")
	procCoInitializeEx                = ole32.NewProc("CoInitializeEx")
	procCoUninitialize                = ole32.NewProc("CoUninitialize")
)

type spikeApp struct {
	hwnd           uintptr
	dev            *native.Device
	surf           *native.Surface
	width          uint32
	height         uint32
	dpi            float32
	resizeCount    int
	lastRenderTime time.Duration
	captureStatus  string
	hoveredCaption uintptr
	pressedCaption uintptr
	trackingNC     bool
}

var activeApp *spikeApp

func getDPI(hwnd uintptr) float32 {
	if procGetDpiForWindow.Find() == nil && hwnd != 0 {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			return float32(d)
		}
	}
	return 96.0
}

func isZoomed(hwnd uintptr) bool {
	r, _, _ := procIsZoomed.Call(hwnd)
	return r != 0
}

func getMonitorInfoForWindow(hwnd uintptr) (monitorInfo, bool) {
	var mi monitorInfo
	if hwnd == 0 {
		return mi, false
	}
	mon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	if mon == 0 {
		return mi, false
	}
	mi.cbSize = uint32(unsafe.Sizeof(mi))
	ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	return mi, ok != 0
}

func isCaptionButton(ht uintptr) bool {
	return ht == htMinButton || ht == htMaxButton || ht == htClose
}

func (a *spikeApp) captionButtonFill(btn uintptr) native.Color {
	if a.pressedCaption == btn {
		if btn == htClose {
			return native.Color{R: 0.77, G: 0.17, B: 0.11, A: 0.75}
		}
		return native.Color{R: 1, G: 1, B: 1, A: 0.14}
	}
	if a.hoveredCaption == btn {
		if btn == htClose {
			return native.Color{R: 0.77, G: 0.17, B: 0.11, A: 0.90}
		}
		return native.Color{R: 1, G: 1, B: 1, A: 0.08}
	}
	return native.Color{}
}

func postSystemMenuAtCursor(hwnd uintptr) {
	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	lp := uintptr(uint16(int16(pt.x))) | (uintptr(uint16(int16(pt.y))) << 16)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	_, _, _ = procPostMessageW.Call(hwnd, wmPopupSystemMenu, 0, lp)
}

func (a *spikeApp) drawFrame() error {
	if a.surf == nil || a.dev == nil {
		return nil
	}

	// Clear fully transparent so Windows 11 Mica shows through below the opaque 40 DIP titlebar.
	if err := a.surf.BeginDraw(native.Color{R: 0, G: 0, B: 0, A: 0}); err != nil {
		return err
	}

	wDIP := native.PixelsToDIP(a.width, a.dpi)
	hDIP := native.PixelsToDIP(a.height, a.dpi)
	barH := titleBarHeightDIP
	reservedRight := captionBtnWidth*3 + 8

	// Paint an opaque 40 DIP bar to cover DWM's 31px caption buttons while leaving Mica below.
	barBg := native.Color{R: 0.125, G: 0.133, B: 0.157, A: 1.0}
	_ = a.surf.DrawRoundedRect(0, 0, wDIP, barH, 0, 0, barBg, native.Color{}, 0)
	a.surf.SetTextAntialiasMode(native.TextAAClearType)

	titleW := wDIP - reservedRight - 16
	if titleW < 20 {
		titleW = 20
	}
	titleY := (barH - 18) / 2
	if titleY < 2 {
		titleY = 2
	}
	_ = a.surf.DrawText(
		"Mod of Us — Phase 0 Direct2D + DirectComposition + Mica",
		"Segoe UI",
		13,
		true,
		false,
		true,
		16,
		titleY,
		titleW,
		barH,
		native.Color{R: 0.93, G: 0.95, B: 0.98, A: 1},
	)

	closeX := wDIP - captionBtnWidth
	maxX := closeX - captionBtnWidth
	minX := maxX - captionBtnWidth

	minFill := a.captionButtonFill(htMinButton)
	maxFill := a.captionButtonFill(htMaxButton)
	closeFill := a.captionButtonFill(htClose)
	if minFill.A > 0 {
		_ = a.surf.DrawRoundedRect(minX, 0, captionBtnWidth, barH, 0, 0, minFill, native.Color{}, 0)
	}
	if maxFill.A > 0 {
		_ = a.surf.DrawRoundedRect(maxX, 0, captionBtnWidth, barH, 0, 0, maxFill, native.Color{}, 0)
	}
	if closeFill.A > 0 {
		_ = a.surf.DrawRoundedRect(closeX, 0, captionBtnWidth, barH, 0, 0, closeFill, native.Color{}, 0)
	}

	btnColor := native.Color{R: 0.88, G: 0.90, B: 0.94, A: 0.92}
	closeColor := btnColor
	if a.hoveredCaption == htClose || a.pressedCaption == htClose {
		closeColor = native.Color{R: 1, G: 1, B: 1, A: 1}
	}
	cy := barH / 2
	_ = a.surf.DrawLine(minX+18, cy, minX+28, cy, btnColor, 1.1)
	if isZoomed(a.hwnd) {
		maskBg := barBg
		if maxFill.A > 0 {
			maskBg = native.Color{R: 0.19, G: 0.20, B: 0.22, A: 1.0}
		}
		_ = a.surf.DrawRoundedRect(maxX+20, cy-6, 8, 8, 1, 1, native.Color{}, btnColor, 1.1)
		_ = a.surf.DrawRoundedRect(maxX+17, cy-3, 8, 8, 1, 1, maskBg, btnColor, 1.1)
	} else {
		_ = a.surf.DrawRoundedRect(maxX+18, cy-5, 10, 10, 1, 1, native.Color{}, btnColor, 1.1)
	}
	_ = a.surf.DrawLine(closeX+18, cy-5, closeX+28, cy+5, closeColor, 1.1)
	_ = a.surf.DrawLine(closeX+28, cy-5, closeX+18, cy+5, closeColor, 1.1)

	// Subtle divider under titlebar.
	_ = a.surf.DrawLine(
		0, barH,
		wDIP, barH,
		native.Color{R: 1, G: 1, B: 1, A: 0.08},
		1,
	)

	// Opaque main card -> safe to use ClearType subpixel antialiasing.
	cardX := float32(16)
	cardY := barH + 16
	cardW := wDIP - 32
	if cardW < 120 {
		cardW = 120
	}
	cardH := hDIP - cardY - 16
	if cardH < 100 {
		cardH = 100
	}
	_ = a.surf.DrawRoundedRect(
		cardX, cardY, cardW, cardH, 10, 10,
		native.Color{R: 0.11, G: 0.12, B: 0.15, A: 0.96},
		native.Color{R: 0.35, G: 0.45, B: 0.65, A: 0.45},
		1,
	)

	// Decorative accent badge.
	_ = a.surf.DrawEllipse(
		cardX+28, cardY+28, 8, 8,
		native.Color{R: 0.24, G: 0.62, B: 0.96, A: 1},
		native.Color{}, 0,
	)

	a.surf.SetTextAntialiasMode(native.TextAAClearType)
	_ = a.surf.DrawText(
		"Opaque Card Surface (ClearType Enabled)",
		"Segoe UI",
		16,
		true,
		false,
		false,
		cardX+46,
		cardY+16,
		cardW-64,
		32,
		native.Color{R: 0.95, G: 0.97, B: 1, A: 1},
	)

	// Measure and draw Japanese + emoji text with exact MeasureText bounding box overlay.
	textX := cardX + 20
	textY := cardY + 62
	maxTextW := cardW - 40
	if maxTextW < 60 {
		maxTextW = 60
	}
	metrics, err := a.dev.MeasureText(sampleJapaneseText, "Segoe UI", 16, false, false, maxTextW)
	if err == nil {
		_ = a.surf.DrawRoundedRect(
			textX, textY, metrics.Width, metrics.Height, 2, 2,
			native.Color{R: 0.18, G: 0.25, B: 0.38, A: 0.35},
			native.Color{R: 0.30, G: 0.72, B: 0.98, A: 0.85},
			1,
		)
	}
	_ = a.surf.DrawText(
		sampleJapaneseText,
		"Segoe UI",
		16,
		false,
		false,
		false,
		textX,
		textY,
		maxTextW,
		200,
		native.Color{R: 0.94, G: 0.96, B: 0.99, A: 1},
	)

	driverMode := "Hardware D3D11"
	if a.dev.IsWARP() {
		driverMode = "WARP Software"
	}
	infoY := textY + metrics.Height + 24
	status := fmt.Sprintf(
		"Mode: %s\nDPI: %.0f (scale %.2fx)\nPhysical: %dx%d px  |  Logical: %.1fx%.1f DIP\nMeasureText: %.1fx%.1f DIP (baseline %.1f)\nResizes: %d  |  Last frame: %.2f ms\nControls: Hover Max button for Snap Layouts  |  Press [C] to Capture PNG\nCapture: %s",
		driverMode,
		a.dpi, a.dpi/96.0,
		a.width, a.height,
		wDIP, hDIP,
		metrics.Width, metrics.Height, metrics.Baseline,
		a.resizeCount,
		float64(a.lastRenderTime.Microseconds())/1000.0,
		a.captureStatus,
	)
	_ = a.surf.DrawText(
		status,
		"Consolas",
		13,
		false,
		false,
		false,
		cardX+20,
		infoY,
		maxTextW,
		cardH-(infoY-cardY)-16,
		native.Color{R: 0.76, G: 0.82, B: 0.90, A: 1},
	)
	return nil
}

func (a *spikeApp) render(syncInterval uint32) {
	if a.surf == nil || a.dev == nil {
		return
	}
	start := time.Now()
	if err := a.drawFrame(); err != nil {
		log.Printf("drawFrame error: %v", err)
		return
	}
	if err := a.surf.EndDraw(syncInterval); err != nil {
		log.Printf("EndDraw error: %v", err)
	}
	a.lastRenderTime = time.Since(start)
}

func (a *spikeApp) renderAndCapture(syncInterval uint32) (*image.NRGBA, error) {
	if a.surf == nil || a.dev == nil {
		return nil, fmt.Errorf("surface or device not initialized")
	}
	start := time.Now()
	if err := a.drawFrame(); err != nil {
		return nil, err
	}
	if err := a.surf.EndDrawOnly(); err != nil {
		return nil, err
	}
	img, capErr := a.surf.Capture(a.width, a.height)
	presErr := a.surf.Present(syncInterval)
	a.lastRenderTime = time.Since(start)
	if capErr != nil {
		return nil, capErr
	}
	if presErr != nil {
		return nil, presErr
	}
	return img, nil
}

func (a *spikeApp) hitTest(screenX, screenY int32) uintptr {
	pt := point{x: screenX, y: screenY}
	_, _, _ = procScreenToClient.Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))

	var cr rect
	_, _, _ = procGetClientRect.Call(a.hwnd, uintptr(unsafe.Pointer(&cr)))
	winW := cr.right - cr.left

	if !isZoomed(a.hwnd) && pt.y < resizeBorderPx {
		if pt.x < resizeBorderPx {
			return htTopLeft
		}
		if pt.x >= winW-resizeBorderPx {
			return htTopRight
		}
		return htTop
	}

	yDIP := native.PixelsToDIP(uint32(max(pt.y, 0)), a.dpi)
	if yDIP < titleBarHeightDIP {
		xDIP := native.PixelsToDIP(uint32(max(pt.x, 0)), a.dpi)
		wDIP := native.PixelsToDIP(uint32(max(winW, 0)), a.dpi)
		closeX := wDIP - captionBtnWidth
		maxX := closeX - captionBtnWidth
		minX := maxX - captionBtnWidth
		switch {
		case xDIP >= closeX:
			return htClose
		case xDIP >= maxX:
			return htMaxButton // Enables Windows 11 Snap Layouts flyout.
		case xDIP >= minX:
			return htMinButton
		default:
			return htCaption
		}
	}
	return htClient
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := activeApp
	switch message {
	case wmEraseBkgnd:
		return 1
	case wmGetMinMaxInfo:
		if lParam != 0 {
			var mmi minMaxInfo
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&mmi)), lParam, unsafe.Sizeof(mmi))
			mmi.ptMinTrackSize.x = 320
			mmi.ptMinTrackSize.y = 240
			_, _, _ = procRtlMoveMemory.Call(lParam, uintptr(unsafe.Pointer(&mmi)), unsafe.Sizeof(mmi))
			return 0
		}
	case wmNCCalcSize:
		if wParam != 0 && lParam != 0 {
			var params ncCalcSizeParams
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&params)), lParam, unsafe.Sizeof(params))
			origTop := params.rgrc[0].top
			_, _, _ = procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&params)), lParam, unsafe.Sizeof(params))
			if isZoomed(hwnd) {
				if mi, ok := getMonitorInfoForWindow(hwnd); ok {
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
		defHT, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		if defHT != htClient {
			return defHT
		}
		if a != nil {
			sx := int32(int16(lParam & 0xFFFF))
			sy := int32(int16((lParam >> 16) & 0xFFFF))
			return a.hitTest(sx, sy)
		}
	case wmNCRButtonDown:
		if wParam == htCaption {
			// Prevent DefWindowProcW from capturing the mouse and swallowing WM_NCRBUTTONUP.
			return 0
		}
	case wmNCRButtonUp:
		if wParam == htCaption {
			postSystemMenuAtCursor(hwnd)
			return 0
		}
	case wmRButtonUp:
		if a != nil {
			py := int32(int16((lParam >> 16) & 0xFFFF))
			if py >= 0 && native.PixelsToDIP(uint32(py), a.dpi) < titleBarHeightDIP {
				postSystemMenuAtCursor(hwnd)
				return 0
			}
		}
	case wmNCMouseMove:
		if a != nil {
			nextHover := uintptr(0)
			if isCaptionButton(wParam) {
				nextHover = wParam
			}
			if !a.trackingNC {
				tme := trackMouseEvent{
					cbSize:    uint32(unsafe.Sizeof(trackMouseEvent{})),
					dwFlags:   tmeLeave | tmeNonClient,
					hwndTrack: hwnd,
				}
				_, _, _ = procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
				a.trackingNC = true
			}
			if nextHover != a.hoveredCaption {
				a.hoveredCaption = nextHover
				a.render(0)
			}
			if isCaptionButton(wParam) {
				return 0
			}
		}
	case wmNCMouseLeave:
		if a != nil {
			a.trackingNC = false
			if a.hoveredCaption != 0 || a.pressedCaption != 0 {
				a.hoveredCaption = 0
				a.pressedCaption = 0
				a.render(0)
			}
			return 0
		}
	case wmNCLButtonDown:
		if a != nil && isCaptionButton(wParam) {
			a.pressedCaption = wParam
			a.render(0)
			return 0
		}
	case wmNCLButtonUp:
		if a != nil && a.pressedCaption != 0 {
			btn := a.pressedCaption
			a.pressedCaption = 0
			a.render(0)
			if wParam == btn {
				switch btn {
				case htMinButton:
					_, _, _ = procPostMessageW.Call(hwnd, wmSysCommand, scMinimize, 0)
				case htMaxButton:
					if isZoomed(hwnd) {
						_, _, _ = procPostMessageW.Call(hwnd, wmSysCommand, scRestore, 0)
					} else {
						_, _, _ = procPostMessageW.Call(hwnd, wmSysCommand, scMaximize, 0)
					}
				case htClose:
					_, _, _ = procPostMessageW.Call(hwnd, wmSysCommand, scClose, 0)
				}
			}
			return 0
		}
	case wmLButtonUp:
		if a != nil && a.pressedCaption != 0 {
			a.pressedCaption = 0
			a.render(0)
			return 0
		}
	case wmSize:
		if a != nil && a.surf != nil {
			w := uint32(lParam & 0xFFFF)
			h := uint32((lParam >> 16) & 0xFFFF)
			if w > 0 && h > 0 {
				a.width = w
				a.height = h
				a.dpi = getDPI(hwnd)
				a.resizeCount++
				if err := a.surf.Resize(w, h, a.dpi); err != nil {
					log.Printf("Resize error: %v", err)
				}
				a.render(0)
			}
		}
		return 0
	case wmDPIChanged:
		if a != nil && lParam != 0 {
			var suggested rect
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
			a.dpi = float32(wParam & 0xFFFF)
			_, _, _ = procSetWindowPos.Call(
				hwnd, 0,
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
		_, _, _ = procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if a != nil {
			a.render(1)
		}
		_, _, _ = procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmKeyDown:
		if a != nil && a.surf != nil && wParam == vkKeyC {
			outPath := "fyned2d_spike_capture.png"
			img, err := a.renderAndCapture(0)
			if err != nil {
				a.captureStatus = fmt.Sprintf("ERROR: %v", err)
			} else if err := savePNG(img, outPath); err != nil {
				a.captureStatus = fmt.Sprintf("ERROR: %v", err)
			} else {
				a.captureStatus = fmt.Sprintf("Saved %s (%dx%d)", outPath, img.Bounds().Dx(), img.Bounds().Dy())
			}
			a.render(0)
		}
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func savePNG(img *image.NRGBA, outPath string) error {
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func createSpikeWindow(className, title string, width, height uint32, visible bool) (uintptr, error) {
	clsPtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return 0, err
	}
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	hCursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		style:         csHRedraw | csVRedraw,
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInstance,
		hCursor:       hCursor,
		hbrBackground: 0, // Avoid GDI white flash before DirectComposition presents.
		lpszClassName: clsPtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return 0, fmt.Errorf("RegisterClassExW failed: %w", regErr)
	}

	style := uintptr(wsOverlappedWindow)
	if visible {
		style |= wsVisible
	}
	exStyle := uintptr(wsExNoRedirectionBitmap | wsExAppWindow)
	hwnd, _, createErr := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		style,
		cwUseDefault, cwUseDefault,
		uintptr(width), uintptr(height),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW failed: %w", createErr)
	}
	return hwnd, nil
}

func runHeadlessSmoke(captureOut string) error {
	hwnd, err := createSpikeWindow("FyneD2DSpikeSmoke", "FyneD2D Smoke", 320, 240, false)
	if err != nil {
		return err
	}
	defer procDestroyWindow.Call(hwnd)

	var cr rect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w := uint32(max(cr.right-cr.left, 1))
	h := uint32(max(cr.bottom-cr.top, 1))
	dpi := getDPI(hwnd)

	dev, err := native.NewDevice()
	if err != nil {
		return err
	}
	defer dev.Close()

	surf, err := dev.NewSurface(hwnd, w, h, dpi)
	if err != nil {
		return err
	}
	defer surf.Close()

	app := &spikeApp{
		hwnd:          hwnd,
		dev:           dev,
		surf:          surf,
		width:         w,
		height:        h,
		dpi:           dpi,
		captureStatus: "smoke",
	}
	activeApp = app
	defer func() { activeApp = nil }()

	singleMetrics, err := dev.MeasureText(sampleJapaneseText, "Segoe UI", 16, false, false, 1000)
	if err != nil {
		return fmt.Errorf("MeasureText (single-line) failed: %w", err)
	}
	if singleMetrics.Width <= 0 || singleMetrics.Height <= 0 || singleMetrics.Baseline <= 0 {
		return fmt.Errorf("invalid single-line text metrics: %+v", singleMetrics)
	}

	wrappedMetrics, err := dev.MeasureText(sampleJapaneseText, "Segoe UI", 16, false, false, 240)
	if err != nil {
		return fmt.Errorf("MeasureText (wrapped) failed: %w", err)
	}
	if wrappedMetrics.Width <= 0 || wrappedMetrics.Height <= 0 || wrappedMetrics.Baseline <= 0 {
		return fmt.Errorf("invalid wrapped text metrics: %+v", wrappedMetrics)
	}

	img, err := app.renderAndCapture(0)
	if err != nil {
		return fmt.Errorf("renderAndCapture failed: %w", err)
	}
	if img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
		return fmt.Errorf("captured empty image: %v", img.Bounds())
	}

	nonZero := false
	for _, b := range img.Pix {
		if b != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		return fmt.Errorf("captured image is completely zeroed")
	}

	if captureOut != "" {
		if err := savePNG(img, captureOut); err != nil {
			return err
		}
	}

	log.Printf("HEADLESS SMOKE OK: %dx%d DPI=%.0f warp=%v single=%.1fx%.1f(bl=%.1f) wrapped=%.1fx%.1f(bl=%.1f)",
		img.Bounds().Dx(), img.Bounds().Dy(), dpi, dev.IsWARP(),
		singleMetrics.Width, singleMetrics.Height, singleMetrics.Baseline,
		wrappedMetrics.Width, wrappedMetrics.Height, wrappedMetrics.Baseline)
	return nil
}

func main() {
	headlessSmoke := flag.Bool("headless-smoke", false, "run hidden-window render/measure/capture smoke test and exit")
	captureOut := flag.String("capture-out", "", "optional PNG output path for -headless-smoke")
	flag.Parse()

	runtime.LockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hr) >= 0 {
		defer procCoUninitialize.Call()
	}

	if procSetProcessDpiAwarenessContext.Find() == nil {
		_, _, _ = procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorAwareV2)
	}

	if *headlessSmoke {
		if err := runHeadlessSmoke(*captureOut); err != nil {
			log.Fatal(err)
		}
		return
	}

	hwnd, err := createSpikeWindow("FyneD2DSpikeWindow", "Mod of Us — Phase 0 Direct2D Spike", 960, 600, false)
	if err != nil {
		log.Fatal(err)
	}
	if err := native.ApplyMicaBackdrop(hwnd, true, true); err != nil {
		log.Printf("ApplyMicaBackdrop warning (may be non-Win11): %v", err)
	}
	// Trigger WM_NCCALCSIZE before measuring client area or first show so the OS titlebar never flashes.
	_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate)

	var cr rect
	_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	w := uint32(max(cr.right-cr.left, 1))
	h := uint32(max(cr.bottom-cr.top, 1))
	dpi := getDPI(hwnd)

	dev, err := native.NewDevice()
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()

	surf, err := dev.NewSurface(hwnd, w, h, dpi)
	if err != nil {
		log.Fatal(err)
	}
	defer surf.Close()

	activeApp = &spikeApp{
		hwnd:          hwnd,
		dev:           dev,
		surf:          surf,
		width:         w,
		height:        h,
		dpi:           dpi,
		captureStatus: "ready (press C)",
	}
	defer func() { activeApp = nil }()

	activeApp.render(1)
	_, _, _ = procShowWindow.Call(hwnd, swShow)

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}
