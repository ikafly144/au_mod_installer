//go:build windows

package fyned2d

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/systray"
)

var systrayShortcutKeys = map[fyne.KeyName]string{
	fyne.KeyEnter:    "Enter",
	fyne.KeyPageDown: "PageDown",
	fyne.KeyPageUp:   "PageUp",
}

func systrayShortcutKey(key fyne.KeyName) string {
	if name, ok := systrayShortcutKeys[key]; ok {
		return name
	}
	return string(key)
}

func systrayModifiers(mod fyne.KeyModifier) (mods systray.KeyModifier) {
	if mod&fyne.KeyModifierShift != 0 {
		mods |= systray.KeyModifierShift
	}
	if mod&fyne.KeyModifierControl != 0 {
		mods |= systray.KeyModifierControl
	}
	if mod&fyne.KeyModifierAlt != 0 {
		mods |= systray.KeyModifierAlt
	}
	if mod&fyne.KeyModifierSuper != 0 {
		mods |= systray.KeyModifierSuper
	}
	return mods
}

// ensureSystrayStarted registers the Windows notification icon synchronously on the
// main OS thread so the driver's GetMessageW loop dispatches all tray window messages.
func (d *d2dDriver) ensureSystrayStarted() {
	if d.systrayStarted {
		return
	}
	d.systrayStarted = true
	systray.Register(nil, nil)

	if a := fyne.CurrentApp(); a != nil {
		title := a.Metadata().Name
		if title == "" {
			title = a.UniqueID()
		}
		if title != "" {
			systray.SetTooltip(title)
		}
		switch {
		case d.systrayIcon != nil:
			d.applySystrayIcon(d.systrayIcon)
		case a.Icon() != nil:
			d.applySystrayIcon(a.Icon())
		default:
			d.applySystrayIcon(theme.BrokenImageIcon())
		}
	} else if d.systrayIcon != nil {
		d.applySystrayIcon(d.systrayIcon)
	}
}

func (d *d2dDriver) stopSystray() {
	if !d.systrayStarted {
		return
	}
	d.systrayStopOnce.Do(func() {
		systray.Quit()
	})
}

func (d *d2dDriver) SetSystemTrayMenu(m *fyne.Menu) {
	d.runOnMainSync(func() {
		d.systrayMenu = m
		d.ensureSystrayStarted()
		if m != nil && m.Label != "" {
			systray.SetTooltip(m.Label)
		}
		d.refreshSystray(m)
	})
}

func (d *d2dDriver) SetSystemTrayIcon(icon fyne.Resource) {
	d.runOnMainSync(func() {
		d.systrayIcon = icon
		if d.systrayStarted && icon != nil {
			d.applySystrayIcon(icon)
		}
	})
}

func (d *d2dDriver) applySystrayIcon(icon fyne.Resource) {
	icoBytes, err := EncodeTrayIconICO(icon)
	if err != nil {
		fyne.LogError("fyned2d: failed to convert systray icon", err)
		return
	}
	systray.SetIcon(icoBytes)
}

func (d *d2dDriver) SetSystemTrayWindow(w fyne.Window) {
	d.runOnMainSync(func() {
		d.systrayWindow = w
		d.ensureSystrayStarted()
		if w == nil {
			return
		}
		w.SetCloseIntercept(w.Hide)
		systray.SetOnTapped(func() {
			fyne.Do(w.Show)
		})
	})
}

func (d *d2dDriver) refreshSystray(m *fyne.Menu) {
	systray.ResetMenu()
	if m == nil {
		return
	}
	d.ensureQuitMenuItem(m)
	d.populateSystrayMenu(m, nil)
}

func (d *d2dDriver) ensureQuitMenuItem(m *fyne.Menu) {
	localQuit := lang.L("Quit")
	if len(m.Items) > 0 {
		lastItem := m.Items[len(m.Items)-1]
		if lastItem.Label == localQuit {
			lastItem.IsQuit = true
		}
	}
	hasQuit := false
	for _, item := range m.Items {
		if item.IsQuit {
			hasQuit = true
			if item.Action == nil {
				item.Action = d.Quit
			}
		}
	}
	if !hasQuit {
		quitItem := fyne.NewMenuItem(localQuit, d.Quit)
		quitItem.IsQuit = true
		m.Items = append(m.Items, fyne.NewMenuItemSeparator(), quitItem)
	}
}

func (d *d2dDriver) populateSystrayMenu(m *fyne.Menu, parent *systray.MenuItem) {
	if m == nil {
		return
	}
	for _, i := range m.Items {
		item := addSystrayMenuItem(i, parent)
		if item == nil {
			continue
		}
		if i.ChildMenu != nil {
			d.populateSystrayMenu(i.ChildMenu, item)
		}
		fn := i.Action
		go func(ch <-chan struct{}, action func()) {
			for range ch {
				if action != nil {
					d.DoFromGoroutine(action, false)
				}
			}
		}(item.ClickedCh, fn)
	}
}

func addSystrayMenuItem(i *fyne.MenuItem, parent *systray.MenuItem) *systray.MenuItem {
	if i.IsSeparator {
		if parent != nil {
			parent.AddSeparator()
		} else {
			systray.AddSeparator()
		}
		return nil
	}

	var item *systray.MenuItem
	if i.Checked {
		if parent != nil {
			item = parent.AddSubMenuItemCheckbox(i.Label, "", true)
		} else {
			item = systray.AddMenuItemCheckbox(i.Label, "", true)
		}
	} else {
		if parent != nil {
			item = parent.AddSubMenuItem(i.Label, "")
		} else {
			item = systray.AddMenuItem(i.Label, "")
		}
	}
	if i.Disabled {
		item.Disable()
	}
	if s, ok := i.Shortcut.(fyne.KeyboardShortcut); ok {
		item.SetShortcut(systrayModifiers(s.Mod()), systrayShortcutKey(s.Key()))
	}
	if i.Icon != nil {
		icoBytes, err := EncodeTrayIconICO(i.Icon)
		if err != nil {
			fyne.LogError("fyned2d: failed to convert systray menu item icon", err)
		} else {
			item.SetIcon(icoBytes)
		}
	}
	return item
}
