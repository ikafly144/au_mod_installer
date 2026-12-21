package uicommon

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// TappableContainer is a container that handles tap events
type TappableContainer struct {
	widget.BaseWidget
	Content           fyne.CanvasObject
	OnTapped          func()
	OnSecondaryTapped func(*fyne.PointEvent)
	focused           bool
}

func NewTappableContainer(content fyne.CanvasObject, tapped func()) *TappableContainer {
	c := &TappableContainer{Content: content, OnTapped: tapped}
	c.ExtendBaseWidget(c)
	return c
}

func NewTappableContainerWithSecondary(content fyne.CanvasObject, tapped func(), secondaryTapped func(*fyne.PointEvent)) *TappableContainer {
	c := &TappableContainer{Content: content, OnTapped: tapped, OnSecondaryTapped: secondaryTapped}
	c.ExtendBaseWidget(c)
	return c
}

func (c *TappableContainer) CreateRenderer() fyne.WidgetRenderer {
	focusBorder := canvas.NewRectangle(color.Transparent)
	focusBorder.StrokeColor = theme.Color(theme.ColorNameFocus)
	focusBorder.StrokeWidth = 2
	focusBorder.CornerRadius = theme.InputRadiusSize()
	if !c.focused {
		focusBorder.Hide()
	}
	return &tappableContainerRenderer{
		container:   c,
		focusBorder: focusBorder,
	}
}

type tappableContainerRenderer struct {
	container   *TappableContainer
	focusBorder *canvas.Rectangle
}

func (r *tappableContainerRenderer) Layout(size fyne.Size) {
	if r.container.Content != nil {
		r.container.Content.Move(fyne.NewPos(0, 0))
		r.container.Content.Resize(size)
	}
	r.focusBorder.Move(fyne.NewPos(0, 0))
	r.focusBorder.Resize(size)
}

func (r *tappableContainerRenderer) MinSize() fyne.Size {
	if r.container.Content == nil {
		return fyne.NewSize(0, 0)
	}
	return r.container.Content.MinSize()
}

func (r *tappableContainerRenderer) Refresh() {
	r.focusBorder.StrokeColor = theme.Color(theme.ColorNameFocus)
	r.focusBorder.CornerRadius = theme.InputRadiusSize()
	if r.container.focused {
		r.focusBorder.Show()
	} else {
		r.focusBorder.Hide()
	}
	r.focusBorder.Refresh()
	if r.container.Content != nil {
		r.container.Content.Refresh()
	}
}

func (r *tappableContainerRenderer) Objects() []fyne.CanvasObject {
	if r.container.Content == nil {
		return []fyne.CanvasObject{r.focusBorder}
	}
	return []fyne.CanvasObject{r.container.Content, r.focusBorder}
}

func (r *tappableContainerRenderer) Destroy() {}

func (c *TappableContainer) Tapped(_ *fyne.PointEvent) {
	if c.OnTapped != nil {
		c.OnTapped()
	}
}

func (c *TappableContainer) TappedSecondary(ev *fyne.PointEvent) {
	if c.OnSecondaryTapped != nil {
		c.OnSecondaryTapped(ev)
	}
}

func (c *TappableContainer) Cursor() desktop.Cursor {
	return desktop.PointerCursor
}

func (c *TappableContainer) MouseIn(*desktop.MouseEvent) {
	// Optional: hover effect
}

func (c *TappableContainer) MouseOut() {
	// Optional: hover effect
}

func (c *TappableContainer) MouseMoved(*desktop.MouseEvent) {
}

func (c *TappableContainer) FocusGained() {
	c.focused = true
	c.Refresh()
}

func (c *TappableContainer) FocusLost() {
	c.focused = false
	c.Refresh()
}

func (c *TappableContainer) TypedRune(_ rune) {
}

func (c *TappableContainer) TypedKey(ev *fyne.KeyEvent) {
	if ev == nil {
		return
	}
	if ev.Name == fyne.KeyReturn || ev.Name == fyne.KeyEnter || ev.Name == fyne.KeySpace {
		if c.OnTapped != nil {
			c.OnTapped()
		}
	}
}

// Ensure TappableContainer implements necessary interfaces
var _ fyne.Widget = (*TappableContainer)(nil)
var _ fyne.Tappable = (*TappableContainer)(nil)
var _ fyne.SecondaryTappable = (*TappableContainer)(nil)
var _ fyne.Focusable = (*TappableContainer)(nil)
var _ desktop.Hoverable = (*TappableContainer)(nil)
