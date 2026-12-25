//go:build windows

package hotkey

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	whKeyboardLL = 13
	whMouseLL    = 14

	pmNoRemove = 0x0000

	wmQuit        = 0x0012
	wmKeyDown     = 0x0100
	wmKeyUp       = 0x0101
	wmSysKeyDown  = 0x0104
	wmSysKeyUp    = 0x0105
	wmMButtonDown = 0x0207
	wmMButtonUp   = 0x0208
	wmXButtonDown = 0x020B
	wmXButtonUp   = 0x020C

	xButton1 = 0x0001
	xButton2 = 0x0002

	hookEventBufferSize  = 256
	subscriberBufferSize = 128
)

var (
	user32DLL               = windows.NewLazySystemDLL("user32.dll")
	kernel32DLL             = windows.NewLazySystemDLL("kernel32.dll")
	procSetWindowsHookExW   = user32DLL.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = user32DLL.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx      = user32DLL.NewProc("CallNextHookEx")
	procGetMessageW         = user32DLL.NewProc("GetMessageW")
	procPeekMessageW        = user32DLL.NewProc("PeekMessageW")
	procPostThreadMessageW  = user32DLL.NewProc("PostThreadMessageW")
	procGetCurrentThreadId  = kernel32DLL.NewProc("GetCurrentThreadId")
)

type winPoint struct {
	X int32
	Y int32
}

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type msLLHookStruct struct {
	Pt          winPoint
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

var (
	hookCallbackOnce sync.Once
	kbdHookProcPtr   uintptr
	mouseHookProcPtr uintptr
	activeEventCh    atomic.Pointer[chan inputEvent]
)

func initHookCallbacks() {
	hookCallbackOnce.Do(func() {
		kbdHookProcPtr = syscall.NewCallback(lowLevelKeyboardProc)
		mouseHookProcPtr = syscall.NewCallback(lowLevelMouseProc)
	})
}

func lowLevelKeyboardProc(nCode, wParam, lParam uintptr) uintptr {
	if int32(nCode) >= 0 && lParam != 0 {
		var down, relevant bool
		switch wParam {
		case wmKeyDown, wmSysKeyDown:
			down = true
			relevant = true
		case wmKeyUp, wmSysKeyUp:
			down = false
			relevant = true
		}
		if relevant {
			kb := (*kbdLLHookStruct)(unsafe.Pointer(lParam)) //nolint:govet // lParam is an OS-owned KBDLLHOOKSTRUCT pointer from Win32 hook callback
			dispatchRawHookEvent(inputEvent{VK: kb.VkCode, Down: down})
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
	return ret
}

func lowLevelMouseProc(nCode, wParam, lParam uintptr) uintptr {
	if int32(nCode) >= 0 && lParam != 0 {
		switch wParam {
		case wmMButtonDown:
			dispatchRawHookEvent(inputEvent{VK: vkMButton, Down: true})
		case wmMButtonUp:
			dispatchRawHookEvent(inputEvent{VK: vkMButton, Down: false})
		case wmXButtonDown, wmXButtonUp:
			ms := (*msLLHookStruct)(unsafe.Pointer(lParam)) //nolint:govet // lParam is an OS-owned MSLLHOOKSTRUCT pointer from Win32 hook callback
			var vk uint32
			switch uint16(ms.MouseData >> 16) {
			case xButton1:
				vk = vkXButton1
			case xButton2:
				vk = vkXButton2
			}
			if vk != 0 {
				dispatchRawHookEvent(inputEvent{VK: vk, Down: wParam == wmXButtonDown})
			}
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
	return ret
}

func dispatchRawHookEvent(ev inputEvent) {
	chPtr := activeEventCh.Load()
	if chPtr == nil {
		return
	}
	select {
	case *chPtr <- ev:
	default:
	}
}

type inputEvent struct {
	VK   uint32
	Down bool
}

type hookSubscriber struct {
	ch        chan inputEvent
	resetCh   chan struct{}
	isCapture bool
}

// sharedHookEngine manages a single reference-counted WH_KEYBOARD_LL + WH_MOUSE_LL
// hook thread shared by Manager instances and CaptureNextBinding calls.
type sharedHookEngine struct {
	lifecycleMu sync.Mutex

	subMu          sync.Mutex
	nextID         uint64
	subscribers    map[uint64]hookSubscriber
	capturingCount int

	running  bool
	threadID uint32
	hookWG   sync.WaitGroup
	dispWG   sync.WaitGroup
}

var globalHookEngine = &sharedHookEngine{
	subscribers: make(map[uint64]hookSubscriber),
}

func (e *sharedHookEngine) notifyResetsLocked() {
	for _, sub := range e.subscribers {
		if sub.isCapture || sub.resetCh == nil {
			continue
		}
		select {
		case sub.resetCh <- struct{}{}:
		default:
		}
	}
}

func (e *sharedHookEngine) subscribe(isCapture bool) (uint64, <-chan inputEvent, <-chan struct{}, error) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()

	if !e.running {
		if err := e.startLocked(); err != nil {
			return 0, nil, nil, err
		}
	}

	e.subMu.Lock()
	e.nextID++
	id := e.nextID
	ch := make(chan inputEvent, subscriberBufferSize)
	var resetCh chan struct{}
	if !isCapture {
		resetCh = make(chan struct{}, 1)
	}
	e.subscribers[id] = hookSubscriber{ch: ch, resetCh: resetCh, isCapture: isCapture}
	if isCapture {
		prev := e.capturingCount
		e.capturingCount++
		if prev == 0 {
			e.notifyResetsLocked()
		}
	}
	e.subMu.Unlock()
	return id, ch, resetCh, nil
}

func (e *sharedHookEngine) unsubscribe(id uint64) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()

	e.subMu.Lock()
	sub, ok := e.subscribers[id]
	if !ok {
		e.subMu.Unlock()
		return
	}
	delete(e.subscribers, id)
	if sub.isCapture && e.capturingCount > 0 {
		e.capturingCount--
		if e.capturingCount == 0 {
			e.notifyResetsLocked()
		}
	}
	remaining := len(e.subscribers)
	e.subMu.Unlock()

	if remaining > 0 || !e.running {
		return
	}

	tid := e.threadID
	e.running = false
	e.threadID = 0

	if tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
	e.hookWG.Wait()
	e.dispWG.Wait()
}

func (e *sharedHookEngine) startLocked() error {
	initHookCallbacks()

	evCh := make(chan inputEvent, hookEventBufferSize)
	ready := make(chan error, 1)

	activeEventCh.Store(&evCh)

	e.hookWG.Add(1)
	go e.runHookLoop(evCh, ready)

	if err := <-ready; err != nil {
		activeEventCh.CompareAndSwap(&evCh, nil)
		e.hookWG.Wait()
		return err
	}

	e.running = true
	e.dispWG.Add(1)
	go e.runDispatcher(evCh)
	return nil
}

func (e *sharedHookEngine) runHookLoop(evCh chan inputEvent, ready chan<- error) {
	defer e.hookWG.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Ensure this thread has a Windows message queue before PostThreadMessageW can be called.
	var peek winMsg
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&peek)), 0, 0, 0, pmNoRemove)

	tid, _, _ := procGetCurrentThreadId.Call()

	kbdHook, _, kbdErr := procSetWindowsHookExW.Call(whKeyboardLL, kbdHookProcPtr, 0, 0)
	if kbdHook == 0 {
		ready <- fmt.Errorf("SetWindowsHookExW(WH_KEYBOARD_LL): %w", kbdErr)
		return
	}
	mouseHook, _, mouseErr := procSetWindowsHookExW.Call(whMouseLL, mouseHookProcPtr, 0, 0)
	if mouseHook == 0 {
		_, _, _ = procUnhookWindowsHookEx.Call(kbdHook)
		ready <- fmt.Errorf("SetWindowsHookExW(WH_MOUSE_LL): %w", mouseErr)
		return
	}

	e.threadID = uint32(tid)
	ready <- nil

	defer func() {
		_, _, _ = procUnhookWindowsHookEx.Call(mouseHook)
		_, _, _ = procUnhookWindowsHookEx.Call(kbdHook)
		activeEventCh.CompareAndSwap(&evCh, nil)
		close(evCh)
	}()

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
	}
}

func (e *sharedHookEngine) runDispatcher(evCh <-chan inputEvent) {
	defer e.dispWG.Done()
	for ev := range evCh {
		e.subMu.Lock()
		capturing := e.capturingCount > 0
		for _, sub := range e.subscribers {
			if capturing && !sub.isCapture {
				continue
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
		e.subMu.Unlock()
	}
}

// Manager monitors Windows global keyboard and mouse input via low-level hooks
// without blocking Among Us input.
type Manager struct {
	notifyMu  sync.Mutex
	mu        sync.Mutex
	cfg       Config
	cfgGen    uint64
	keyState  KeyState
	tracker   StateTracker
	subID     uint64
	cancel    context.CancelFunc
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewManager creates and starts a global hotkey Manager backed by Windows low-level hooks.
func NewManager(cfg Config) *Manager {
	m := &Manager{cfg: cfg}
	subID, ch, resetCh, err := globalHookEngine.subscribe(false)
	if err != nil {
		slog.Error("Failed to register Windows global input hooks; hotkeys disabled", "error", err)
		return m
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.subID = subID
	m.cancel = cancel
	m.wg.Add(1)
	go m.loop(ctx, ch, resetCh)
	return m
}

// UpdateConfig updates bindings and callbacks live.
func (m *Manager) UpdateConfig(cfg Config) {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()

	m.mu.Lock()
	wasPTT := resetKeyAndTracker(&m.keyState, &m.tracker)
	onPTT := m.cfg.OnPTTChanged
	m.cfgGen++
	m.cfg = cfg
	m.mu.Unlock()

	if wasPTT && onPTT != nil {
		onPTT(false)
	}
}

func (m *Manager) resetState() {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()

	m.mu.Lock()
	wasPTT := resetKeyAndTracker(&m.keyState, &m.tracker)
	onPTT := m.cfg.OnPTTChanged
	m.mu.Unlock()

	if wasPTT && onPTT != nil {
		onPTT(false)
	}
}

func drainEvents(ch <-chan inputEvent) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// Close stops the hotkey event loop and releases hook resources when no subscribers remain.
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		if m.cancel != nil {
			m.cancel()
		}
		if m.subID != 0 {
			globalHookEngine.unsubscribe(m.subID)
		}
		m.wg.Wait()
	})
}

func (m *Manager) loop(ctx context.Context, ch <-chan inputEvent, resetCh <-chan struct{}) {
	defer m.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-resetCh:
			drainEvents(ch)
			m.resetState()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			select {
			case <-resetCh:
				drainEvents(ch)
				m.resetState()
				continue
			default:
			}
			m.handleEvent(ev)
		}
	}
}

func (m *Manager) handleEvent(ev inputEvent) {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()

	m.mu.Lock()
	cfg := m.cfg
	gen := m.cfgGen
	m.keyState.Set(ev.VK, ev.Down)
	fireMute, fireDeaf, pttChanged, pttActive := evaluateBindings(cfg, &m.keyState, &m.tracker)
	stale := m.cfgGen != gen
	m.mu.Unlock()

	if stale {
		return
	}
	if fireMute && cfg.OnToggleMute != nil {
		cfg.OnToggleMute()
	}
	if fireDeaf && cfg.OnToggleDeafen != nil {
		cfg.OnToggleDeafen()
	}
	if pttChanged && cfg.OnPTTChanged != nil {
		cfg.OnPTTChanged(pttActive)
	}
}

// CaptureNextBinding waits for the user to press a key (or Mouse4/5/Middle) for binding configuration.
// Pressing Escape cancels capture and returns an error.
func CaptureNextBinding(ctx context.Context) (Binding, error) {
	if err := ctx.Err(); err != nil {
		return Binding{}, err
	}

	subID, ch, _, err := globalHookEngine.subscribe(true)
	if err != nil {
		slog.Error("Failed to register Windows input hooks for key capture", "error", err)
		return Binding{}, err
	}
	defer globalHookEngine.unsubscribe(subID)

	var state KeyState
	for {
		select {
		case <-ctx.Done():
			return Binding{}, ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				return Binding{}, errors.New("input hook closed")
			}
			state.Set(ev.VK, ev.Down)
			if !ev.Down {
				continue
			}
			if ev.VK == vkEscape {
				return Binding{}, errors.New("cancelled")
			}
			if isPrimaryCaptureVK(ev.VK) {
				return Binding{
					Modifiers: state.Modifiers(),
					VK:        ev.VK,
				}, nil
			}
		}
	}
}
