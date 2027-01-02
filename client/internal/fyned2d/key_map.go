package fyned2d

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

// Win32 virtual key codes shared across pure-Go mapping tests and Windows input handling.
const (
	vkBack      = 0x08
	vkTab       = 0x09
	vkReturn    = 0x0D
	vkShift     = 0x10
	vkControl   = 0x11
	vkMenu      = 0x12 // Alt
	vkCapital   = 0x14 // CapsLock
	vkEscape    = 0x1B
	vkSpace     = 0x20
	vkPrior     = 0x21 // PageUp
	vkNext      = 0x22 // PageDown
	vkEnd       = 0x23
	vkHome      = 0x24
	vkLeft      = 0x25
	vkUp        = 0x26
	vkRight     = 0x27
	vkDown      = 0x28
	vkSnapshot  = 0x2C // PrintScreen
	vkInsert    = 0x2D
	vkDelete    = 0x2E
	vkLWin      = 0x5B
	vkRWin      = 0x5C
	vkApps      = 0x5D // Menu
	vkNumpad0   = 0x60
	vkNumpad9   = 0x69
	vkMultiply  = 0x6A
	vkAdd       = 0x6B
	vkSubtract  = 0x6D
	vkDecimal   = 0x6E
	vkDivide    = 0x6F
	vkF1        = 0x70
	vkF12       = 0x7B
	vkLShift    = 0xA0
	vkRShift    = 0xA1
	vkLControl  = 0xA2
	vkRControl  = 0xA3
	vkLMenu     = 0xA4
	vkRMenu     = 0xA5
	vkOem1      = 0xBA // ;:
	vkOemPlus   = 0xBB // =+
	vkOemComma  = 0xBC // ,<
	vkOemMinus  = 0xBD // -_
	vkOemPeriod = 0xBE // .>
	vkOem2      = 0xBF // /?
	vkOem3      = 0xC0 // `~
	vkOem4      = 0xDB // [{
	vkOem5      = 0xDC // \|
	vkOem6      = 0xDD // ]}
	vkOem7      = 0xDE // '"
)

// MapWin32VirtualKey maps a Win32 WM_KEYDOWN/WM_KEYUP (wParam, lParam) pair to a Fyne KeyName.
func MapWin32VirtualKey(vk, lParam uintptr) fyne.KeyName {
	extended := (lParam & (1 << 24)) != 0
	scancode := (lParam >> 16) & 0xFF

	switch vk {
	case vkBack:
		return fyne.KeyBackspace
	case vkTab:
		return fyne.KeyTab
	case vkReturn:
		if extended {
			return fyne.KeyEnter
		}
		return fyne.KeyReturn
	case vkShift:
		if scancode == 0x36 {
			return desktop.KeyShiftRight
		}
		return desktop.KeyShiftLeft
	case vkControl:
		if extended {
			return desktop.KeyControlRight
		}
		return desktop.KeyControlLeft
	case vkMenu:
		if extended {
			return desktop.KeyAltRight
		}
		return desktop.KeyAltLeft
	case vkCapital:
		return desktop.KeyCapsLock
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
	case vkSnapshot:
		return desktop.KeyPrintScreen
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
	case vkApps:
		return desktop.KeyMenu
	case vkMultiply:
		return fyne.KeyAsterisk
	case vkAdd:
		return fyne.KeyPlus
	case vkSubtract:
		return fyne.KeyMinus
	case vkDecimal:
		return fyne.KeyPeriod
	case vkDivide:
		return fyne.KeySlash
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
	if vk >= vkNumpad0 && vk <= vkNumpad9 {
		return fyne.KeyName(string(rune('0' + (vk - vkNumpad0))))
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

// IsModifierKeyName reports whether name represents a modifier key.
func IsModifierKeyName(name fyne.KeyName) bool {
	switch name {
	case desktop.KeyShiftLeft, desktop.KeyShiftRight,
		desktop.KeyControlLeft, desktop.KeyControlRight,
		desktop.KeyAltLeft, desktop.KeyAltRight,
		desktop.KeySuperLeft, desktop.KeySuperRight:
		return true
	}
	return false
}

// BuildWin32Shortcut converts a key and modifier mask into a Fyne shortcut matching
// the desktop GLFW driver behavior, or returns nil when no shortcut applies.
func BuildWin32Shortcut(key fyne.KeyName, mod fyne.KeyModifier, clip fyne.Clipboard) fyne.Shortcut {
	if key == "" {
		return nil
	}

	var shortcut fyne.Shortcut
	if mod == fyne.KeyModifierControl {
		switch key {
		case fyne.KeyZ:
			shortcut = &fyne.ShortcutUndo{}
		case fyne.KeyY:
			shortcut = &fyne.ShortcutRedo{}
		case fyne.KeyC:
			shortcut = &fyne.ShortcutCopy{Clipboard: clip}
		case fyne.KeyV:
			shortcut = &fyne.ShortcutPaste{Clipboard: clip}
		case fyne.KeyX:
			shortcut = &fyne.ShortcutCut{Clipboard: clip}
		case fyne.KeyA:
			shortcut = &fyne.ShortcutSelectAll{}
		case fyne.KeyInsert:
			shortcut = &fyne.ShortcutCopy{Clipboard: clip, Secondary: true}
		}
	}

	if mod == fyne.KeyModifierShift {
		switch key {
		case fyne.KeyInsert:
			shortcut = &fyne.ShortcutPaste{Clipboard: clip, Secondary: true}
		case fyne.KeyDelete:
			shortcut = &fyne.ShortcutCut{Clipboard: clip, Secondary: true}
		}
	}

	if shortcut == nil && mod != 0 && mod != fyne.KeyModifierShift && !IsModifierKeyName(key) {
		shortcut = &desktop.CustomShortcut{KeyName: key, Modifier: mod}
	}
	return shortcut
}
