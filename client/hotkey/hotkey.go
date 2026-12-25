package hotkey

import (
	"fmt"
	"strconv"
	"strings"
)

// ModifierMask represents modifier keys combined with a primary key.
type ModifierMask uint8

const (
	ModCtrl  ModifierMask = 1 << 0
	ModAlt   ModifierMask = 1 << 1
	ModShift ModifierMask = 1 << 2
)

// Common Win32 virtual-key constants (defined platform-agnostically so parsing/testing works on all OSes).
const (
	vkLButton  uint32 = 0x01
	vkRButton  uint32 = 0x02
	vkMButton  uint32 = 0x04
	vkXButton1 uint32 = 0x05
	vkXButton2 uint32 = 0x06
	vkBack     uint32 = 0x08
	vkTab      uint32 = 0x09
	vkReturn   uint32 = 0x0D
	vkShift    uint32 = 0x10
	vkControl  uint32 = 0x11
	vkMenu     uint32 = 0x12
	vkCapital  uint32 = 0x14
	vkEscape   uint32 = 0x1B
	vkSpace    uint32 = 0x20
	vkPrior    uint32 = 0x21
	vkNext     uint32 = 0x22
	vkEnd      uint32 = 0x23
	vkHome     uint32 = 0x24
	vkLeft     uint32 = 0x25
	vkUp       uint32 = 0x26
	vkRight    uint32 = 0x27
	vkDown     uint32 = 0x28
	vkInsert   uint32 = 0x2D
	vkDelete   uint32 = 0x2E
	vkNumpad0  uint32 = 0x60
	vkF1       uint32 = 0x70
	vkLShift   uint32 = 0xA0
	vkRShift   uint32 = 0xA1
	vkLControl uint32 = 0xA2
	vkRControl uint32 = 0xA3
	vkLMenu    uint32 = 0xA4
	vkRMenu    uint32 = 0xA5
)

var namedKeys = map[string]uint32{
	"MOUSE4":      vkXButton1,
	"XBUTTON1":    vkXButton1,
	"MOUSE5":      vkXButton2,
	"XBUTTON2":    vkXButton2,
	"MOUSEMIDDLE": vkMButton,
	"MBUTTON":     vkMButton,
	"BACKSPACE":   vkBack,
	"TAB":         vkTab,
	"ENTER":       vkReturn,
	"RETURN":      vkReturn,
	"CAPSLOCK":    vkCapital,
	"SPACE":       vkSpace,
	"PAGEUP":      vkPrior,
	"PAGEDOWN":    vkNext,
	"END":         vkEnd,
	"HOME":        vkHome,
	"LEFT":        vkLeft,
	"UP":          vkUp,
	"RIGHT":       vkRight,
	"DOWN":        vkDown,
	"INSERT":      vkInsert,
	"DELETE":      vkDelete,
	"DEL":         vkDelete,
	";":           0xBA,
	"=":           0xBB,
	",":           0xBC,
	"-":           0xBD,
	".":           0xBE,
	"/":           0xBF,
	"`":           0xC0,
	"[":           0xDB,
	`\`:           0xDC,
	"]":           0xDD,
	"'":           0xDE,
}

var vkToName = map[uint32]string{
	vkXButton1: "Mouse4",
	vkXButton2: "Mouse5",
	vkMButton:  "MouseMiddle",
	vkBack:     "Backspace",
	vkTab:      "Tab",
	vkReturn:   "Enter",
	vkCapital:  "CapsLock",
	vkSpace:    "Space",
	vkPrior:    "PageUp",
	vkNext:     "PageDown",
	vkEnd:      "End",
	vkHome:     "Home",
	vkLeft:     "Left",
	vkUp:       "Up",
	vkRight:    "Right",
	vkDown:     "Down",
	vkInsert:   "Insert",
	vkDelete:   "Delete",
	0xBA:       ";",
	0xBB:       "=",
	0xBC:       ",",
	0xBD:       "-",
	0xBE:       ".",
	0xBF:       "/",
	0xC0:       "`",
	0xDB:       "[",
	0xDC:       `\`,
	0xDD:       "]",
	0xDE:       "'",
}

// Binding represents a global hotkey combination.
type Binding struct {
	Modifiers ModifierMask
	VK        uint32
}

// IsEmpty reports whether no key is bound.
func (b Binding) IsEmpty() bool {
	return b.VK == 0
}

// String formats a Binding into a canonical display string like "Ctrl+Shift+M".
func (b Binding) String() string {
	if b.VK == 0 {
		return ""
	}
	var parts []string
	if b.Modifiers&ModCtrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if b.Modifiers&ModAlt != 0 {
		parts = append(parts, "Alt")
	}
	if b.Modifiers&ModShift != 0 {
		parts = append(parts, "Shift")
	}
	parts = append(parts, formatVK(b.VK))
	return strings.Join(parts, "+")
}

// ParseBinding parses a hotkey string like "Ctrl+Shift+M", "V", or "Mouse4".
// An empty string returns an empty Binding and nil error.
func ParseBinding(s string) (Binding, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Binding{}, nil
	}
	tokens := strings.Split(s, "+")
	var b Binding
	for _, raw := range tokens {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return Binding{}, fmt.Errorf("invalid hotkey %q", s)
		}
		upper := strings.ToUpper(tok)
		switch upper {
		case "CTRL", "CONTROL":
			b.Modifiers |= ModCtrl
			continue
		case "ALT":
			b.Modifiers |= ModAlt
			continue
		case "SHIFT":
			b.Modifiers |= ModShift
			continue
		}
		if b.VK != 0 {
			return Binding{}, fmt.Errorf("multiple primary keys in hotkey %q", s)
		}
		vk, ok := parsePrimaryVK(upper)
		if !ok {
			return Binding{}, fmt.Errorf("unknown key %q in hotkey %q", tok, s)
		}
		b.VK = vk
	}
	if b.VK == 0 {
		return Binding{}, fmt.Errorf("hotkey %q missing primary key", s)
	}
	return b, nil
}

func parsePrimaryVK(upper string) (uint32, bool) {
	if vk, ok := namedKeys[upper]; ok {
		return vk, true
	}
	if len(upper) == 1 {
		ch := upper[0]
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return uint32(ch), true
		}
	}
	if strings.HasPrefix(upper, "F") && len(upper) >= 2 {
		n, err := strconv.Atoi(upper[1:])
		if err == nil && n >= 1 && n <= 24 {
			return vkF1 + uint32(n-1), true
		}
	}
	if strings.HasPrefix(upper, "NUMPAD") && len(upper) == 7 {
		n := upper[6]
		if n >= '0' && n <= '9' {
			return vkNumpad0 + uint32(n-'0'), true
		}
	}
	return 0, false
}

func formatVK(vk uint32) string {
	if name, ok := vkToName[vk]; ok {
		return name
	}
	if (vk >= 'A' && vk <= 'Z') || (vk >= '0' && vk <= '9') {
		return string(rune(vk))
	}
	if vk >= vkF1 && vk < vkF1+24 {
		return fmt.Sprintf("F%d", vk-vkF1+1)
	}
	if vk >= vkNumpad0 && vk <= vkNumpad0+9 {
		return fmt.Sprintf("Numpad%d", vk-vkNumpad0)
	}
	return fmt.Sprintf("0x%X", vk)
}

// Config holds the user's configured hotkey bindings and action callbacks.
type Config struct {
	ToggleMute   Binding
	ToggleDeafen Binding
	PushToTalk   Binding

	OnToggleMute   func()
	OnToggleDeafen func()
	OnPTTChanged   func(active bool)
}

// StateTracker converts raw pressed states into rising-edge toggle triggers and PTT transitions.
type StateTracker struct {
	prevMuteDown bool
	prevDeafDown bool
	prevPTT      bool
}

// Update advances the tracker and reports which actions should fire.
func (t *StateTracker) Update(muteDown, deafDown, pttDown bool) (fireMute, fireDeafen, pttChanged, pttActive bool) {
	fireMute = muteDown && !t.prevMuteDown
	fireDeafen = deafDown && !t.prevDeafDown
	pttChanged = pttDown != t.prevPTT
	pttActive = pttDown

	t.prevMuteDown = muteDown
	t.prevDeafDown = deafDown
	t.prevPTT = pttDown
	return fireMute, fireDeafen, pttChanged, pttActive
}

// MatchesToggle checks whether a toggle hotkey matches the current modifier and key states.
func MatchesToggle(b Binding, mods ModifierMask, keyDown bool) bool {
	if b.IsEmpty() || !keyDown {
		return false
	}
	return mods == b.Modifiers
}

// MatchesHold checks whether a push-to-talk hotkey matches the current modifier and key states.
func MatchesHold(b Binding, mods ModifierMask, keyDown bool) bool {
	if b.IsEmpty() || !keyDown {
		return false
	}
	if b.Modifiers == 0 {
		return true
	}
	return (mods & b.Modifiers) == b.Modifiers
}

// KeyState tracks currently pressed virtual keys from discrete press/release events.
type KeyState struct {
	pressed map[uint32]bool
}

// Set updates the pressed state for vk.
func (s *KeyState) Set(vk uint32, down bool) {
	if vk == 0 {
		return
	}
	if down {
		if s.pressed == nil {
			s.pressed = make(map[uint32]bool)
		}
		s.pressed[vk] = true
		return
	}
	delete(s.pressed, vk)
}

// IsDown reports whether vk is currently pressed.
func (s *KeyState) IsDown(vk uint32) bool {
	if vk == 0 || s.pressed == nil {
		return false
	}
	return s.pressed[vk]
}

// Modifiers returns the active modifier mask derived from pressed modifier keys.
func (s *KeyState) Modifiers() ModifierMask {
	var m ModifierMask
	if s.IsDown(vkControl) || s.IsDown(vkLControl) || s.IsDown(vkRControl) {
		m |= ModCtrl
	}
	if s.IsDown(vkMenu) || s.IsDown(vkLMenu) || s.IsDown(vkRMenu) {
		m |= ModAlt
	}
	if s.IsDown(vkShift) || s.IsDown(vkLShift) || s.IsDown(vkRShift) {
		m |= ModShift
	}
	return m
}

// Reset clears all tracked key states.
func (s *KeyState) Reset() {
	clear(s.pressed)
}

// Reset clears tracked key and toggle/PTT states and reports whether PTT was active.
func resetKeyAndTracker(state *KeyState, tracker *StateTracker) (wasPTT bool) {
	wasPTT = tracker.prevPTT
	state.Reset()
	*tracker = StateTracker{}
	return wasPTT
}

// evaluateBindings evaluates cfg against state and advances tracker.
func evaluateBindings(cfg Config, state *KeyState, tracker *StateTracker) (fireMute, fireDeafen, pttChanged, pttActive bool) {
	mods := state.Modifiers()
	muteDown := !cfg.ToggleMute.IsEmpty() && MatchesToggle(cfg.ToggleMute, mods, state.IsDown(cfg.ToggleMute.VK))
	deafDown := !cfg.ToggleDeafen.IsEmpty() && MatchesToggle(cfg.ToggleDeafen, mods, state.IsDown(cfg.ToggleDeafen.VK))
	pttDown := !cfg.PushToTalk.IsEmpty() && MatchesHold(cfg.PushToTalk, mods, state.IsDown(cfg.PushToTalk.VK))
	return tracker.Update(muteDown, deafDown, pttDown)
}

// isPrimaryCaptureVK reports whether vk is a bindable primary key or mouse button for CaptureNextBinding.
func isPrimaryCaptureVK(vk uint32) bool {
	switch vk {
	case vkMButton, vkXButton1, vkXButton2:
		return true
	case vkShift, vkControl, vkMenu, vkEscape,
		vkLShift, vkRShift, vkLControl, vkRControl, vkLMenu, vkRMenu,
		vkLButton, vkRButton:
		return false
	}
	if _, known := vkToName[vk]; known {
		return true
	}
	return (vk >= 'A' && vk <= 'Z') ||
		(vk >= '0' && vk <= '9') ||
		(vk >= vkF1 && vk < vkF1+24) ||
		(vk >= vkNumpad0 && vk <= vkNumpad0+9)
}
