//go:build windows

package topbar

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
)

// TabID identifies a primary workspace view in the launcher top bar.
type TabID int

const (
	TabLauncher TabID = iota
	TabRepository
	TabServer
)

type tabButton struct {
	id        TabID
	btn       *widget.Button
	indicator *canvas.Rectangle
	view      fyne.CanvasObject
}

// TopBar replaces container.NewAppTabs with left navigation buttons and a
// right-aligned 280px You Bar matching the width of the friends sidebar.
type TopBar struct {
	root   fyne.CanvasObject
	youBar *YouBar
	tabs   []tabButton
	active TabID
}

// NewTopBar creates the custom top bar.
func NewTopBar(state *uicommon.State, avatars *uicommon.DiscordAvatarCache, onSelect func(TabID), onOpenSettings func()) *TopBar {
	tb := &TopBar{
		active: TabLauncher,
	}

	defs := []struct {
		id    TabID
		label string
	}{
		{TabLauncher, lang.LocalizeKey("launcher.tab_name", "Launcher")},
		{TabRepository, lang.LocalizeKey("repository.tab_name", "Repository")},
		{TabServer, lang.LocalizeKey("server.tab_name", "Servers")},
	}

	tabObjects := make([]fyne.CanvasObject, 0, len(defs))
	for _, def := range defs {
		id := def.id
		btn := widget.NewButton(def.label, func() {
			tb.SetActive(id)
			if onSelect != nil {
				onSelect(id)
			}
		})
		btn.Importance = widget.LowImportance

		ind := canvas.NewRectangle(color.Transparent)
		ind.SetMinSize(fyne.NewSize(0, 3))

		view := container.NewBorder(nil, ind, nil, nil, btn)
		tb.tabs = append(tb.tabs, tabButton{
			id:        id,
			btn:       btn,
			indicator: ind,
			view:      view,
		})
		tabObjects = append(tabObjects, view)
	}

	tb.youBar = NewYouBar(state, avatars, onOpenSettings)

	leftTabs := container.NewPadded(container.NewHBox(tabObjects...))
	rightYouBar := container.NewBorder(nil, nil, widget.NewSeparator(), nil, tb.youBar.Object())
	row := container.NewBorder(nil, nil, nil, rightYouBar, leftTabs)

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	tb.root = container.NewBorder(nil, widget.NewSeparator(), nil, nil, container.NewStack(bg, row))
	tb.updateTabStyles()

	return tb
}

// Object returns the top bar canvas object.
func (tb *TopBar) Object() fyne.CanvasObject {
	return tb.root
}

// SetActive updates the highlighted active tab.
func (tb *TopBar) SetActive(id TabID) {
	tb.active = id
	tb.updateTabStyles()
}

// RefreshProfile updates the You Bar profile display.
func (tb *TopBar) RefreshProfile() {
	if tb.youBar != nil {
		tb.youBar.Refresh()
	}
}

// DismissPopups hides any open popups inside the top bar.
func (tb *TopBar) DismissPopups() {
	if tb.youBar != nil {
		tb.youBar.DismissPopups()
	}
}

// Close releases Discord callbacks and active popups owned by the top bar.
func (tb *TopBar) Close() {
	if tb.youBar != nil {
		tb.youBar.Close()
	}
}

func (tb *TopBar) updateTabStyles() {
	for _, t := range tb.tabs {
		if t.id == tb.active {
			t.btn.Importance = widget.HighImportance
			t.indicator.FillColor = theme.Color(theme.ColorNamePrimary)
		} else {
			t.btn.Importance = widget.LowImportance
			t.indicator.FillColor = color.Transparent
		}
		t.btn.Refresh()
		t.indicator.Refresh()
	}
}
