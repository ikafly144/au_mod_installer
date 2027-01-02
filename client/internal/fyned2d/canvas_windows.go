//go:build windows

package fyned2d

import (
	"image"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/theme"
)

type d2dCanvas struct {
	driverkit.CommonCanvas

	win     *d2dWindow
	content fyne.CanvasObject
	padded  bool
	size    fyne.Size
	scale   float32

	onTypedRune func(rune)
	onTypedKey  func(*fyne.KeyEvent)
	onKeyDown   func(*fyne.KeyEvent)
	onKeyUp     func(*fyne.KeyEvent)
}

var (
	_ fyne.Canvas    = (*d2dCanvas)(nil)
	_ desktop.Canvas = (*d2dCanvas)(nil)
)

func newD2DCanvas(w *d2dWindow) *d2dCanvas {
	c := &d2dCanvas{
		win:    w,
		padded: true,
		scale:  1.0,
	}
	c.Initialize(c, c.overlayChanged)
	c.setContent(&canvas.Rectangle{FillColor: theme.Color(theme.ColorNameBackground)})
	return c
}

func (c *d2dCanvas) overlayChanged() {
	c.SetDirty()
}

func (c *d2dCanvas) setContent(content fyne.CanvasObject) {
	c.content = content
	c.SetContentTreeAndFocusMgr(content)
}

func (c *d2dCanvas) Content() fyne.CanvasObject {
	return c.content
}

func (c *d2dCanvas) SetContent(content fyne.CanvasObject) {
	if content == nil {
		return
	}
	newSize := driverkit.MaxSizes(c.size, c.canvasSize(content.MinSize()))
	c.setContent(content)
	c.Resize(newSize)
	c.SetDirty()
}

func (c *d2dCanvas) MinSize() fyne.Size {
	if c.content == nil {
		return fyne.Size{}
	}
	return c.canvasSize(c.content.MinSize())
}

func (c *d2dCanvas) canvasSize(contentSize fyne.Size) fyne.Size {
	if c.padded {
		return contentSize.Add(fyne.NewSquareSize(theme.Padding() * 2))
	}
	return contentSize
}

func (c *d2dCanvas) contentPos() fyne.Position {
	if c.padded {
		return fyne.NewSquareOffsetPos(theme.Padding())
	}
	return fyne.Position{}
}

func (c *d2dCanvas) contentSize(canvasSize fyne.Size) fyne.Size {
	if c.padded {
		return canvasSize.Subtract(fyne.NewSquareSize(theme.Padding() * 2))
	}
	return canvasSize
}

func (c *d2dCanvas) Padded() bool {
	return c.padded
}

func (c *d2dCanvas) SetPadded(padded bool) {
	c.padded = padded
	if c.content != nil {
		c.content.Move(c.contentPos())
		c.content.Resize(c.contentSize(c.size))
	}
	c.SetDirty()
}

func (c *d2dCanvas) Size() fyne.Size {
	return c.size
}

func (c *d2dCanvas) Scale() float32 {
	if c.scale <= 0 {
		return 1.0
	}
	return c.scale
}

func (c *d2dCanvas) Resize(size fyne.Size) {
	if size.Width < 0 {
		size.Width = 0
	}
	if size.Height < 0 {
		size.Height = 0
	}
	c.size = size
	for _, overlay := range c.Overlays().List() {
		overlay.Resize(size)
	}
	if c.content != nil {
		c.content.Resize(c.contentSize(size))
		c.content.Move(c.contentPos())
	}
	c.SetDirty()
}

func (c *d2dCanvas) InteractiveArea() (fyne.Position, fyne.Size) {
	return fyne.Position{}, c.Size()
}

func (c *d2dCanvas) ModalContentArea() (fyne.Position, fyne.Size) {
	if c.win != nil && c.win.customTitleBar.Enabled && !c.win.fullScreen {
		barH, _ := c.win.titleBarMetrics()
		return ComputeModalContentArea(c.size, true, false, barH)
	}
	return fyne.Position{}, c.size
}

func (c *d2dCanvas) PixelCoordinateForPosition(pos fyne.Position) (int, int) {
	s := c.Scale()
	return int(math.Round(float64(pos.X * s))), int(math.Round(float64(pos.Y * s)))
}

func (c *d2dCanvas) OnTypedRune() func(rune) {
	return c.onTypedRune
}

func (c *d2dCanvas) SetOnTypedRune(fn func(rune)) {
	c.onTypedRune = fn
}

func (c *d2dCanvas) OnTypedKey() func(*fyne.KeyEvent) {
	return c.onTypedKey
}

func (c *d2dCanvas) SetOnTypedKey(fn func(*fyne.KeyEvent)) {
	c.onTypedKey = fn
}

func (c *d2dCanvas) OnKeyDown() func(*fyne.KeyEvent) {
	return c.onKeyDown
}

func (c *d2dCanvas) SetOnKeyDown(fn func(*fyne.KeyEvent)) {
	c.onKeyDown = fn
}

func (c *d2dCanvas) OnKeyUp() func(*fyne.KeyEvent) {
	return c.onKeyUp
}

func (c *d2dCanvas) SetOnKeyUp(fn func(*fyne.KeyEvent)) {
	c.onKeyUp = fn
}

func (c *d2dCanvas) Capture() image.Image {
	p := c.Painter()
	if p == nil {
		return nil
	}
	var img image.Image
	if c.win != nil && c.win.drv != nil && !driverkit.IsMainGoroutine() {
		c.win.drv.DoFromGoroutine(func() {
			img = p.Capture(c)
		}, true)
		return img
	}
	return p.Capture(c)
}

func (c *d2dCanvas) paint(size fyne.Size) {
	if c.Content() == nil || c.Painter() == nil {
		return
	}
	clips := &driverkit.ClipStack{}
	c.Painter().Clear()

	paintNode := func(node *driverkit.RenderCacheNode, pos fyne.Position) {
		obj := node.Obj()
		if driverkit.IsClip(obj) {
			inner := clips.Push(pos, obj.Size())
			c.Painter().StartClipping(inner.Rect())
		}
		if size.Width <= 0 || size.Height <= 0 {
			return
		}
		c.Painter().Paint(obj, pos, size, clips.Top())
	}
	afterPaint := func(node *driverkit.RenderCacheNode, _ fyne.Position) {
		if driverkit.IsClip(node.Obj()) {
			clips.Pop()
			if top := clips.Top(); top != nil {
				c.Painter().StartClipping(top.Rect())
			} else {
				c.Painter().StopClipping()
			}
		}
	}
	c.WalkTrees(paintNode, afterPaint)
	c.Painter().StopClipping()
	if dp, ok := c.Painter().(*d2dPainter); ok {
		dp.DrawCustomCaptionButtons()
	}
}
