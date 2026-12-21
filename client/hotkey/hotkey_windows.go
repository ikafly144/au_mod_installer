//go:build windows

package hotkey

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/zzl/go-win32api/v2/win32"
)

const pollInterval = 20 * time.Millisecond

// Manager polls Windows global key state at 50Hz without hooking/blocking Among Us input.
type Manager struct {
	notifyMu sync.Mutex
	mu       sync.Mutex
	cfg      Config
	cfgGen   uint64
	tracker  StateTracker
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewManager creates and starts a global hotkey Manager.
func NewManager(cfg Config) *Manager {
	m := &Manager{cfg: cfg}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.wg.Add(1)
	go m.loop(ctx)
	return m
}

// UpdateConfig updates bindings and callbacks live.
func (m *Manager) UpdateConfig(cfg Config) {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()

	m.mu.Lock()
	wasPTT := m.tracker.prevPTT
	onPTT := m.cfg.OnPTTChanged
	m.cfgGen++
	m.cfg = cfg
	m.tracker = StateTracker{}
	m.mu.Unlock()

	if wasPTT && onPTT != nil {
		onPTT(false)
	}
}

// Close stops the hotkey polling loop.
func (m *Manager) Close() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *Manager) loop(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.pollOnce()
		}
	}
}

func (m *Manager) pollOnce() {
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()

	m.mu.Lock()
	cfg := m.cfg
	gen := m.cfgGen
	mods := readModifiers()
	muteDown := !cfg.ToggleMute.IsEmpty() && MatchesToggle(cfg.ToggleMute, mods, isVKDown(cfg.ToggleMute.VK))
	deafDown := !cfg.ToggleDeafen.IsEmpty() && MatchesToggle(cfg.ToggleDeafen, mods, isVKDown(cfg.ToggleDeafen.VK))
	pttDown := !cfg.PushToTalk.IsEmpty() && MatchesHold(cfg.PushToTalk, mods, isVKDown(cfg.PushToTalk.VK))

	fireMute, fireDeaf, pttChanged, pttActive := m.tracker.Update(muteDown, deafDown, pttDown)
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
// Pressing Escape cancels capture and returns context.Canceled-like error.
func CaptureNextBinding(ctx context.Context) (Binding, error) {
	// Wait briefly until previously held keys/mouse buttons are released.
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return Binding{}, ctx.Err()
		}
		if findPressedPrimaryVK() == 0 && !isVKDown(vkLButton) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return Binding{}, ctx.Err()
		case <-ticker.C:
			if isVKDown(vkEscape) {
				return Binding{}, errors.New("cancelled")
			}
			if vk := findPressedPrimaryVK(); vk != 0 {
				return Binding{
					Modifiers: readModifiers(),
					VK:        vk,
				}, nil
			}
		}
	}
}

func isVKDown(vk uint32) bool {
	if vk == 0 {
		return false
	}
	return uint16(win32.GetAsyncKeyState(int32(vk)))&0x8000 != 0
}

func readModifiers() ModifierMask {
	var m ModifierMask
	if isVKDown(vkControl) || isVKDown(vkLControl) || isVKDown(vkRControl) {
		m |= ModCtrl
	}
	if isVKDown(vkMenu) || isVKDown(vkLMenu) || isVKDown(vkRMenu) {
		m |= ModAlt
	}
	if isVKDown(vkShift) || isVKDown(vkLShift) || isVKDown(vkRShift) {
		m |= ModShift
	}
	return m
}

func findPressedPrimaryVK() uint32 {
	// Check mouse side/middle buttons first (skip left/right mouse buttons used for UI clicks)
	for _, vk := range []uint32{vkMButton, vkXButton1, vkXButton2} {
		if isVKDown(vk) {
			return vk
		}
	}
	for vk := uint32(0x08); vk <= 0xDF; vk++ {
		switch vk {
		case vkShift, vkControl, vkMenu, vkEscape,
			vkLShift, vkRShift, vkLControl, vkRControl, vkLMenu, vkRMenu,
			vkLButton, vkRButton:
			continue
		}
		if _, known := vkToName[vk]; known ||
			(vk >= 'A' && vk <= 'Z') ||
			(vk >= '0' && vk <= '9') ||
			(vk >= vkF1 && vk < vkF1+24) ||
			(vk >= vkNumpad0 && vk <= vkNumpad0+9) {
			if isVKDown(vk) {
				return vk
			}
		}
	}
	return 0
}
