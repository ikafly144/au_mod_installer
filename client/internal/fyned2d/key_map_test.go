package fyned2d

import (
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

func TestMapWin32VirtualKeyReturnAndSpace(t *testing.T) {
	if got := MapWin32VirtualKey(vkReturn, 0); got != fyne.KeyReturn {
		t.Fatalf("normal VK_RETURN = %q, want %q", got, fyne.KeyReturn)
	}
	if got := MapWin32VirtualKey(vkReturn, 1<<24); got != fyne.KeyEnter {
		t.Fatalf("extended VK_RETURN = %q, want %q", got, fyne.KeyEnter)
	}
	if got := MapWin32VirtualKey(vkSpace, 0); got != fyne.KeySpace {
		t.Fatalf("VK_SPACE = %q, want %q", got, fyne.KeySpace)
	}
}

func TestMapWin32VirtualKeyModifiers(t *testing.T) {
	if got := MapWin32VirtualKey(vkShift, 0x2A<<16); got != desktop.KeyShiftLeft {
		t.Fatalf("left VK_SHIFT = %q, want %q", got, desktop.KeyShiftLeft)
	}
	if got := MapWin32VirtualKey(vkShift, 0x36<<16); got != desktop.KeyShiftRight {
		t.Fatalf("right VK_SHIFT = %q, want %q", got, desktop.KeyShiftRight)
	}
	if got := MapWin32VirtualKey(vkControl, 0); got != desktop.KeyControlLeft {
		t.Fatalf("left VK_CONTROL = %q, want %q", got, desktop.KeyControlLeft)
	}
	if got := MapWin32VirtualKey(vkControl, 1<<24); got != desktop.KeyControlRight {
		t.Fatalf("right VK_CONTROL = %q, want %q", got, desktop.KeyControlRight)
	}
	if got := MapWin32VirtualKey(vkMenu, 0); got != desktop.KeyAltLeft {
		t.Fatalf("left VK_MENU = %q, want %q", got, desktop.KeyAltLeft)
	}
	if got := MapWin32VirtualKey(vkMenu, 1<<24); got != desktop.KeyAltRight {
		t.Fatalf("right VK_MENU = %q, want %q", got, desktop.KeyAltRight)
	}
}

func TestMapWin32VirtualKeyNumpadAndSpecials(t *testing.T) {
	for i := range uintptr(10) {
		want := fyne.KeyName(fmt.Sprintf("%d", i))
		if got := MapWin32VirtualKey(vkNumpad0+i, 0); got != want {
			t.Fatalf("VK_NUMPAD%d = %q, want %q", i, got, want)
		}
	}
	cases := []struct {
		vk   uintptr
		want fyne.KeyName
	}{
		{vkMultiply, fyne.KeyAsterisk},
		{vkAdd, fyne.KeyPlus},
		{vkSubtract, fyne.KeyMinus},
		{vkDecimal, fyne.KeyPeriod},
		{vkDivide, fyne.KeySlash},
		{vkCapital, desktop.KeyCapsLock},
		{vkSnapshot, desktop.KeyPrintScreen},
		{vkApps, desktop.KeyMenu},
		{vkF1, fyne.KeyF1},
		{vkF12, fyne.KeyF12},
		{'A', fyne.KeyA},
		{'Z', fyne.KeyZ},
		{'0', fyne.Key0},
		{'9', fyne.Key9},
	}
	for _, tc := range cases {
		if got := MapWin32VirtualKey(tc.vk, 0); got != tc.want {
			t.Fatalf("vk=0x%X -> %q, want %q", tc.vk, got, tc.want)
		}
	}
}

func TestBuildWin32Shortcut(t *testing.T) {
	cases := []struct {
		name      string
		key       fyne.KeyName
		mod       fyne.KeyModifier
		wantNil   bool
		wantName  string
		secondary bool
	}{
		{name: "ctrl+c", key: fyne.KeyC, mod: fyne.KeyModifierControl, wantName: "Copy"},
		{name: "ctrl+v", key: fyne.KeyV, mod: fyne.KeyModifierControl, wantName: "Paste"},
		{name: "ctrl+x", key: fyne.KeyX, mod: fyne.KeyModifierControl, wantName: "Cut"},
		{name: "ctrl+a", key: fyne.KeyA, mod: fyne.KeyModifierControl, wantName: "SelectAll"},
		{name: "ctrl+z", key: fyne.KeyZ, mod: fyne.KeyModifierControl, wantName: "Undo"},
		{name: "ctrl+y", key: fyne.KeyY, mod: fyne.KeyModifierControl, wantName: "Redo"},
		{name: "ctrl+insert", key: fyne.KeyInsert, mod: fyne.KeyModifierControl, wantName: "Copy", secondary: true},
		{name: "shift+insert", key: fyne.KeyInsert, mod: fyne.KeyModifierShift, wantName: "Paste", secondary: true},
		{name: "shift+delete", key: fyne.KeyDelete, mod: fyne.KeyModifierShift, wantName: "Cut", secondary: true},
		{name: "ctrl+s custom", key: fyne.KeyS, mod: fyne.KeyModifierControl, wantName: "CustomDesktop:Control+S"},
		{name: "bare ctrl", key: desktop.KeyControlLeft, mod: fyne.KeyModifierControl, wantNil: true},
		{name: "bare shift", key: desktop.KeyShiftLeft, mod: fyne.KeyModifierShift, wantNil: true},
		{name: "shift+a", key: fyne.KeyA, mod: fyne.KeyModifierShift, wantNil: true},
		{name: "empty key", key: "", mod: fyne.KeyModifierControl, wantNil: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildWin32Shortcut(tc.key, tc.mod, nil)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("got %T (%s), want nil", got, got.ShortcutName())
				}
				return
			}
			if got == nil {
				t.Fatalf("got nil, want %q", tc.wantName)
			}
			if got.ShortcutName() != tc.wantName {
				t.Fatalf("ShortcutName() = %q, want %q", got.ShortcutName(), tc.wantName)
			}
			switch s := got.(type) {
			case *fyne.ShortcutCopy:
				if s.Secondary != tc.secondary {
					t.Fatalf("Copy.Secondary = %v, want %v", s.Secondary, tc.secondary)
				}
			case *fyne.ShortcutPaste:
				if s.Secondary != tc.secondary {
					t.Fatalf("Paste.Secondary = %v, want %v", s.Secondary, tc.secondary)
				}
			case *fyne.ShortcutCut:
				if s.Secondary != tc.secondary {
					t.Fatalf("Cut.Secondary = %v, want %v", s.Secondary, tc.secondary)
				}
			}
		})
	}
}
