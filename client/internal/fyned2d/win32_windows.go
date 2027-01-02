//go:build windows

package fyned2d

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wsOverlappedWindow      = 0x00CF0000
	wsVisible               = 0x10000000
	wsPopup                 = 0x80000000
	wsThickFrame            = 0x00040000
	wsCaption               = 0x00C00000
	wsMinimizeBox           = 0x00020000
	wsMaximizeBox           = 0x00010000
	wsSysMenu               = 0x00080000
	wsExAppWindow           = 0x00040000
	wsExNoRedirectionBitmap = 0x00200000

	cwUseDefault = 0x80000000

	swHide          = 0
	swShowMaximized = 3
	swShow          = 5
	swRestore       = 9

	csHRedraw = 0x0002
	csVRedraw = 0x0001
	csDblClks = 0x0008

	idcArrow    = 32512
	idcIBeam    = 32513
	idcCross    = 32515
	idcSizeNS   = 32645
	idcSizeWE   = 32644
	idcHand     = 32649
	idcNo       = 32648
	imageIcon   = 1
	lrDefaultSz = 0x0040

	wmCreate          = 0x0001
	wmDestroy         = 0x0002
	wmMove            = 0x0003
	wmSize            = 0x0005
	wmActivate        = 0x0006
	waInactive        = 0
	wmSetFocus        = 0x0007
	wmKillFocus       = 0x0008
	wmPaint           = 0x000F
	wmClose           = 0x0010
	wmQuit            = 0x0012
	wmEraseBkgnd      = 0x0014
	wmCancelMode      = 0x001F
	wmGetMinMaxInfo   = 0x0024
	wmSetCursor       = 0x0020
	wmSetIcon         = 0x0080
	wmNCCalcSize      = 0x0083
	wmNCHitTest       = 0x0084
	wmNCMouseMove     = 0x00A0
	wmNCLButtonDown   = 0x00A1
	wmNCLButtonUp     = 0x00A2
	wmNCRButtonDown   = 0x00A4
	wmNCRButtonUp     = 0x00A5
	wmKeyDown         = 0x0100
	wmKeyUp           = 0x0101
	wmChar            = 0x0102
	wmSysKeyDown      = 0x0104
	wmSysKeyUp        = 0x0105
	wmSysCommand      = 0x0112
	wmTimer           = 0x0113
	wmMouseMove       = 0x0200
	wmLButtonDown     = 0x0201
	wmLButtonUp       = 0x0202
	wmLButtonDblClk   = 0x0203
	wmRButtonDown     = 0x0204
	wmRButtonUp       = 0x0205
	wmRButtonDblClk   = 0x0206
	wmMButtonDown     = 0x0207
	wmMButtonUp       = 0x0208
	wmMButtonDblClk   = 0x0209
	wmMouseWheel      = 0x020A
	wmMouseHWheel     = 0x020E
	wmCaptureChanged  = 0x0215
	wmDropFiles       = 0x0233
	wmIMESetContext   = 0x0281
	wmNCMouseLeave    = 0x02A2
	wmMouseLeave      = 0x02A3
	wmDPIChanged      = 0x02E0
	wmPopupSystemMenu = 0x0313
	wmAppRun          = 0x8001

	vkProcessKey = 0xE5

	iscShowUICompositionWindow = 0x80000000

	htClient    = 1
	htCaption   = 2
	htMinButton = 8
	htMaxButton = 9
	htTop       = 12
	htTopLeft   = 13
	htTopRight  = 14
	htClose     = 20

	scMinimize = 0xF020
	scMaximize = 0xF030
	scClose    = 0xF060
	scRestore  = 0xF120

	tmeLeave     = 0x00000002
	tmeNonClient = 0x00000010

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040

	hwndTop = uintptr(0)

	gwlStyle = ^uintptr(15) // -16 (GWL_STYLE)

	iconSmall      = 0
	iconBig        = 1
	lrDefaultColor = 0

	smCxScreen = 0
	smCyScreen = 1
	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50

	monitorDefaultToNearest = 0x00000002

	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4

	timerRenderID = uintptr(1)
	timerRenderMs = uintptr(16)

	wheelDelta  = 120.0
	wheelStepDP = 40.0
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

type winRect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       winPoint
	lPrivate uint32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     winRect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type minMaxInfo struct {
	ptReserved     winPoint
	ptMaxSize      winPoint
	ptMaxPosition  winPoint
	ptMinTrackSize winPoint
	ptMaxTrackSize winPoint
}

type monitorInfo struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	dwFlags   uint32
}

type trackMouseEvent struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

type windowPlacement struct {
	length           uint32
	flags            uint32
	showCmd          uint32
	ptMinPosition    winPoint
	ptMaxPosition    winPoint
	rcNormalPosition winRect
}

type ncCalcSizeParams struct {
	rgrc  [3]winRect
	lppos uintptr
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procCreateIconFromResourceEx      = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon                   = user32.NewProc("DestroyIcon")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procSetCursor                     = user32.NewProc("SetCursor")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procClientToScreen                = user32.NewProc("ClientToScreen")
	procScreenToClient                = user32.NewProc("ScreenToClient")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procAdjustWindowRectExForDpi      = user32.NewProc("AdjustWindowRectExForDpi")
	procAdjustWindowRectEx            = user32.NewProc("AdjustWindowRectEx")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop              = user32.NewProc("BringWindowToTop")
	procSetCapture                    = user32.NewProc("SetCapture")
	procReleaseCapture                = user32.NewProc("ReleaseCapture")
	procTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	procBeginPaint                    = user32.NewProc("BeginPaint")
	procEndPaint                      = user32.NewProc("EndPaint")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procMonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	procGetWindowPlacement            = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement            = user32.NewProc("SetWindowPlacement")
	procIsZoomed                      = user32.NewProc("IsZoomed")
	procIsIconic                      = user32.NewProc("IsIconic")
	procGetKeyState                   = user32.NewProc("GetKeyState")
	procSetTimer                      = user32.NewProc("SetTimer")
	procKillTimer                     = user32.NewProc("KillTimer")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procCloseClipboard                = user32.NewProc("CloseClipboard")
	procEmptyClipboard                = user32.NewProc("EmptyClipboard")
	procGetClipboardData              = user32.NewProc("GetClipboardData")
	procSetClipboardData              = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvailable    = user32.NewProc("IsClipboardFormatAvailable")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalFree       = kernel32.NewProc("GlobalFree")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalSize       = kernel32.NewProc("GlobalSize")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")

	procOleInitialize   = ole32.NewProc("OleInitialize")
	procOleUninitialize = ole32.NewProc("OleUninitialize")

	procDragAcceptFiles = shell32.NewProc("DragAcceptFiles")
	procDragQueryFileW  = shell32.NewProc("DragQueryFileW")
	procDragQueryPoint  = shell32.NewProc("DragQueryPoint")
	procDragFinish      = shell32.NewProc("DragFinish")
)

func getWindowDPI(hwnd uintptr) float32 {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			return float32(d)
		}
	}
	return 96.0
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

func adjustWindowSizeForClient(style, exStyle uintptr, clientW, clientH int32, dpi uint32) (int32, int32) {
	r := winRect{left: 0, top: 0, right: clientW, bottom: clientH}
	if procAdjustWindowRectExForDpi.Find() == nil && dpi > 0 {
		if ok, _, _ := procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle, uintptr(dpi)); ok != 0 {
			return r.right - r.left, r.bottom - r.top
		}
	}
	if ok, _, _ := procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle); ok != 0 {
		return r.right - r.left, r.bottom - r.top
	}
	return clientW, clientH
}

func lowWordInt16(v uintptr) int32 {
	return int32(int16(v & 0xFFFF))
}

func highWordInt16(v uintptr) int32 {
	return int32(int16((v >> 16) & 0xFFFF))
}

func isKeyDown(vk int) bool {
	s, _, _ := procGetKeyState.Call(uintptr(vk))
	return (uint16(s) & 0x8000) != 0
}

func isWindowZoomed(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsZoomed.Call(hwnd)
	return r != 0
}

func isWindowIconic(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

func topFrameInsetForDPI(style, exStyle uintptr, dpi uint32) int32 {
	var r winRect
	if procAdjustWindowRectExForDpi.Find() == nil && dpi > 0 {
		if ok, _, _ := procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle, uintptr(dpi)); ok != 0 {
			if r.top < 0 {
				return -r.top
			}
			return 0
		}
	}
	if ok, _, _ := procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle); ok != 0 {
		if r.top < 0 {
			return -r.top
		}
	}
	return 0
}

func postSystemMenuAtCursor(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	lp := uintptr(uint16(int16(pt.x))) | (uintptr(uint16(int16(pt.y))) << 16)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	_, _, _ = procPostMessageW.Call(hwnd, wmPopupSystemMenu, 0, lp)
}
