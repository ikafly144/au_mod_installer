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
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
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
	indicator *uitheme.ThemedRect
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

// Options configures optional integrated custom title bar layout for TopBar.
type Options struct {
	CustomTitleBar      bool
	CaptionButtonsWidth float32
}

const (
	defaultCaptionButtonsWidth = float32(3 * 46)
	customTitleYouBarWidth     = float32(220)
	customTitleMinHeight       = float32(44)
	customTitleIconSize        = float32(18)
)

// NewTopBar creates the custom top bar.
func NewTopBar(state *uicommon.State, avatars *uicommon.DiscordAvatarCache, onSelect func(TabID), onOpenSettings func()) *TopBar {
	return NewTopBarWithOptions(state, avatars, onSelect, onOpenSettings, Options{})
}

// NewTopBarWithOptions creates the custom top bar with optional integrated Win11 title bar layout.
func NewTopBarWithOptions(state *uicommon.State, avatars *uicommon.DiscordAvatarCache, onSelect func(TabID), onOpenSettings func(), opts Options) *TopBar {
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

		ind := uitheme.NewThemedRect("")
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

	leftTabs := container.NewPadded(container.NewHBox(tabObjects...))
	var leftSide fyne.CanvasObject = leftTabs
	var rightSide fyne.CanvasObject

	if opts.CustomTitleBar {
		btnW := opts.CaptionButtonsWidth
		if btnW <= 0 {
			btnW = defaultCaptionButtonsWidth
		}
		if a := fyne.CurrentApp(); a != nil && a.Icon() != nil {
			appIcon := canvas.NewImageFromResource(a.Icon())
			appIcon.FillMode = canvas.ImageFillContain
			appIcon.SetMinSize(fyne.NewSquareSize(customTitleIconSize))
			iconPad := container.NewBorder(nil, nil, spacerRect(10, 0), nil, container.NewCenter(appIcon))
			leftSide = container.NewBorder(nil, nil, iconPad, nil, leftTabs)
		}
		tb.youBar = NewYouBarWithWidth(state, avatars, onOpenSettings, customTitleYouBarWidth)
		captionSpacer := spacerRect(btnW, 0)
		rightSide = container.NewBorder(nil, nil, widget.NewSeparator(), captionSpacer, tb.youBar.Object())
	} else {
		tb.youBar = NewYouBar(state, avatars, onOpenSettings)
		rightSide = container.NewBorder(nil, nil, widget.NewSeparator(), nil, tb.youBar.Object())
	}

	row := container.NewBorder(nil, nil, nil, rightSide, leftSide)
	tb.root = container.NewBorder(nil, widget.NewSeparator(), nil, nil, row)
	tb.updateTabStyles()

	return tb
}

func spacerRect(w, h float32) *canvas.Rectangle {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(w, h))
	return r
}

// TitleBarHeight returns the draggable/caption height of the top bar in DIPs,
// excluding the 1px bottom separator.
func (tb *TopBar) TitleBarHeight() float32 {
	if tb == nil || tb.root == nil {
		return customTitleMinHeight
	}
	return max(tb.root.Size().Height-1, customTitleMinHeight)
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
			t.indicator.FillName = theme.ColorNamePrimary
			t.indicator.FillColor = nil
		} else {
			t.btn.Importance = widget.LowImportance
			t.indicator.FillName = ""
			t.indicator.FillColor = color.Transparent
		}
		t.btn.Refresh()
		t.indicator.Refresh()
	}
}
