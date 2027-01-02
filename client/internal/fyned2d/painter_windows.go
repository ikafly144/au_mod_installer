//go:build windows

package fyned2d

import (
	"errors"
	"image"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/theme"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const (
	maxD2DTextureSize = 16384
	defaultVectorPad  = float32(2)
)

type cachedBitmap struct {
	bmp *native.Bitmap
	w   int
	h   int
}

type d2dPainter struct {
	canvas     *d2dCanvas
	surf       *native.Surface
	width      int
	height     int
	scale      float32
	clipActive bool
	bitmaps    map[fyne.CanvasObject]*cachedBitmap
}

var _ driverkit.Painter = (*d2dPainter)(nil)

func newD2DPainter(c *d2dCanvas, surf *native.Surface) *d2dPainter {
	return &d2dPainter{
		canvas:  c,
		surf:    surf,
		scale:   1.0,
		bitmaps: make(map[fyne.CanvasObject]*cachedBitmap),
	}
}

func (p *d2dPainter) Init() {}

func (p *d2dPainter) SetOutputSize(w, h int) {
	p.width = w
	p.height = h
}

func (p *d2dPainter) SetFrameBufferScale(s float32) {
	if s <= 0 {
		s = 1.0
	}
	p.scale = s
}

func (p *d2dPainter) MaxTextureSize() int {
	return maxD2DTextureSize
}

func (p *d2dPainter) Clear() {
	if p.surf == nil {
		return
	}
	p.clipActive = false
	bg := native.ColorFromGo(theme.Color(theme.ColorNameBackground))
	_ = p.surf.BeginDraw(bg)
}

func (p *d2dPainter) FinishFrame(syncInterval uint32) error {
	if p.surf == nil {
		return nil
	}
	if p.clipActive {
		p.surf.PopClip()
		p.clipActive = false
	}
	return p.surf.EndDraw(syncInterval)
}

func (p *d2dPainter) StartClipping(pos fyne.Position, size fyne.Size) {
	if p.surf == nil {
		return
	}
	if p.clipActive {
		p.surf.PopClip()
	}
	p.surf.PushClip(pos.X, pos.Y, size.Width, size.Height)
	p.clipActive = true
}

func (p *d2dPainter) StopClipping() {
	if p.surf == nil || !p.clipActive {
		return
	}
	p.surf.PopClip()
	p.clipActive = false
}

func (p *d2dPainter) Free(obj fyne.CanvasObject) {
	if cb, ok := p.bitmaps[obj]; ok {
		cb.bmp.Close()
		delete(p.bitmaps, obj)
	}
}

func (p *d2dPainter) DestroyAll() {
	for obj, cb := range p.bitmaps {
		cb.bmp.Close()
		delete(p.bitmaps, obj)
	}
}

func (p *d2dPainter) SetSurface(surf *native.Surface) {
	p.DestroyAll()
	p.surf = surf
	p.clipActive = false
}

func (p *d2dPainter) Capture(c fyne.Canvas) image.Image {
	if p.surf == nil || p.width <= 0 || p.height <= 0 {
		return nil
	}
	for attempt := range 2 {
		if dc, ok := c.(*d2dCanvas); ok {
			dc.FreeDirtyTextures()
			dc.EnsureMinSize()
			dc.paint(dc.Size())
		}
		if p.clipActive {
			p.surf.PopClip()
			p.clipActive = false
		}
		err := p.surf.EndDrawOnly()
		var img image.Image
		if err == nil {
			img, err = p.surf.Capture(uint32(p.width), uint32(p.height))
		}
		if presErr := p.surf.Present(0); err == nil {
			err = presErr
		}
		if err == nil {
			return img
		}
		if attempt == 0 && errors.Is(err, native.ErrDeviceLost) && p.canvas != nil && p.canvas.win != nil && p.canvas.win.drv != nil {
			if p.canvas.win.drv.recoverDeviceLost() && p.surf != nil {
				continue
			}
		}
		return nil
	}
	return nil
}

func (p *d2dPainter) Paint(obj fyne.CanvasObject, pos fyne.Position, frame fyne.Size, clip *driverkit.ClipItem) {
	if p.surf == nil || obj == nil || !obj.Visible() {
		return
	}

	size := obj.Size()
	var clipPos fyne.Position
	var clipSize fyne.Size
	if clip != nil {
		clipPos, clipSize = clip.Rect()
	} else {
		clipSize = frame
	}
	if pos.Y > clipPos.Y+clipSize.Height || pos.Y+size.Height < clipPos.Y ||
		pos.X > clipPos.X+clipSize.Width || pos.X+size.Width < clipPos.X {
		return
	}

	switch o := obj.(type) {
	case *canvas.Rectangle:
		p.drawRectangle(o, pos, size)
	case *canvas.Circle:
		p.drawCircle(o, pos, size)
	case *canvas.Ellipse:
		p.drawEllipse(o, pos, size)
	case *canvas.Line:
		p.drawLine(o, pos)
	case *canvas.LinearGradient:
		p.drawLinearGradient(o, pos, size)
	case *canvas.RadialGradient:
		p.drawRadialGradient(o, pos, size)
	case *canvas.Text:
		p.drawText(o, pos, size)
	case *canvas.Image:
		p.drawImage(o, pos, size)
	case *canvas.Raster:
		p.drawRaster(o, pos, size)
	case *canvas.Arc:
		p.drawCachedRaster(o, pos, size, func(w, h int) image.Image {
			return driverkit.DrawArc(o, defaultVectorPad, p.pixelScaleFunc)
		})
	case *canvas.RegularPolygon:
		p.drawCachedRaster(o, pos, size, func(w, h int) image.Image {
			return driverkit.DrawPolygon(o, defaultVectorPad, p.pixelScaleFunc)
		})
	case *canvas.ArbitraryPolygon:
		p.drawCachedRaster(o, pos, size, func(w, h int) image.Image {
			return driverkit.DrawArbitraryPolygon(o, defaultVectorPad, p.pixelScaleFunc)
		})
	case *canvas.BezierCurve:
		p.drawCachedRaster(o, pos, size, func(w, h int) image.Image {
			return driverkit.DrawBezierCurve(o, defaultVectorPad, p.pixelScaleFunc)
		})
	}
}

func (p *d2dPainter) pixelScaleFunc(v float32) float32 {
	return v * p.scale
}

func (p *d2dPainter) drawRectangle(r *canvas.Rectangle, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	fill := native.ColorFromGo(r.FillColor)
	stroke := native.ColorFromGo(r.StrokeColor)
	sw := r.StrokeWidth
	if fill.A <= 0 && (stroke.A <= 0 || sw <= 0) {
		return
	}

	x, y, w, h := pos.X, pos.Y, size.Width, size.Height
	if sw > 0 && stroke.A > 0 {
		half := sw / 2
		x += half
		y += half
		w -= sw
		h -= sw
		if w <= 0 || h <= 0 {
			return
		}
	}

	radius := r.CornerRadius
	if radius > 0 {
		maxR := driverkit.GetMaximumRadius(fyne.NewSize(w, h))
		if radius > maxR {
			radius = maxR
		}
	}
	_ = p.surf.DrawRoundedRect(x, y, w, h, radius, radius, fill, stroke, sw)
}

func (p *d2dPainter) drawCircle(c *canvas.Circle, pos fyne.Position, size fyne.Size) {
	p.drawOval(pos, size, c.FillColor, c.StrokeColor, c.StrokeWidth)
}

func (p *d2dPainter) drawEllipse(e *canvas.Ellipse, pos fyne.Position, size fyne.Size) {
	p.drawOval(pos, size, e.FillColor, e.StrokeColor, e.StrokeWidth)
}

func (p *d2dPainter) drawOval(pos fyne.Position, size fyne.Size, fillGo, strokeGo any, sw float32) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	var fill, stroke native.Color
	if fc, ok := fillGo.(interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}); ok {
		fill = native.ColorFromGo(fc)
	}
	if sc, ok := strokeGo.(interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}); ok {
		stroke = native.ColorFromGo(sc)
	}
	if fill.A <= 0 && (stroke.A <= 0 || sw <= 0) {
		return
	}

	rx := size.Width / 2
	ry := size.Height / 2
	if sw > 0 && stroke.A > 0 {
		rx -= sw / 2
		ry -= sw / 2
	}
	if rx <= 0 || ry <= 0 {
		return
	}
	cx := pos.X + size.Width/2
	cy := pos.Y + size.Height/2
	_ = p.surf.DrawEllipse(cx, cy, rx, ry, fill, stroke, sw)
}

func (p *d2dPainter) drawLine(l *canvas.Line, pos fyne.Position) {
	col := native.ColorFromGo(l.StrokeColor)
	if col.A <= 0 || l.StrokeWidth <= 0 {
		return
	}
	origin := l.Position()
	p1 := pos.Add(l.Position1.Subtract(origin))
	p2 := pos.Add(l.Position2.Subtract(origin))
	_ = p.surf.DrawLine(p1.X, p1.Y, p2.X, p2.Y, col, l.StrokeWidth)
}

func (p *d2dPainter) drawLinearGradient(g *canvas.LinearGradient, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	x, y, w, h := pos.X, pos.Y, size.Width, size.Height
	sx, sy, ex, ey := x, y, x, y+h
	switch g.Angle {
	case 90, -270:
		sx, sy, ex, ey = x+w, y, x, y
	case 270, -90:
		sx, sy, ex, ey = x, y, x+w, y
	case 45, -315:
		sx, sy, ex, ey = x+w, y, x, y+h
	case 225, -135:
		sx, sy, ex, ey = x, y+h, x+w, y
	case 135, -225:
		sx, sy, ex, ey = x+w, y+h, x, y
	case 315, -45:
		sx, sy, ex, ey = x, y, x+w, y+h
	case 180, -180:
		sx, sy, ex, ey = x, y+h, x, y
	}
	_ = p.surf.DrawLinearGradient(x, y, w, h, sx, sy, ex, ey, native.ColorFromGo(g.StartColor), native.ColorFromGo(g.EndColor))
}

func (p *d2dPainter) drawRadialGradient(g *canvas.RadialGradient, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	x, y, w, h := pos.X, pos.Y, size.Width, size.Height
	cx := x + w/2 + w*float32(g.CenterOffsetX)
	cy := y + h/2 + h*float32(g.CenterOffsetY)

	rx := cx - x
	if g.CenterOffsetX < 0 {
		rx = (x + w) - cx
	}
	ry := cy - y
	if g.CenterOffsetY < 0 {
		ry = (y + h) - cy
	}
	if rx <= 0 {
		rx = w / 2
	}
	if ry <= 0 {
		ry = h / 2
	}
	_ = p.surf.DrawRadialGradient(x, y, w, h, cx, cy, 0, 0, rx, ry, native.ColorFromGo(g.StartColor), native.ColorFromGo(g.EndColor))
}

func (p *d2dPainter) drawText(t *canvas.Text, pos fyne.Position, size fyne.Size) {
	if t.Text == "" {
		return
	}
	decorated := t.TextStyle.Underline || t.TextStyle.Strikethrough
	if t.Text == " " && !decorated {
		return
	}
	col := native.ColorFromGo(t.Color)
	if col.A <= 0 {
		return
	}

	textSize := t.TextSize
	if textSize <= 0 {
		textSize = theme.TextSize()
	}

	p.surf.SetTextAntialiasMode(native.TextAAClearType)
	if p.canvas != nil && p.canvas.win != nil && p.canvas.win.drv != nil {
		p.canvas.win.drv.drawCachedText(p.surf, t.Text, textSize, t.TextStyle, t.FontSource, pos, size, t.Alignment, col)
	}
}

func (p *d2dPainter) drawImage(img *canvas.Image, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 || img.Translucency >= 1.0 {
		return
	}
	pxW := max(int(math.Round(float64(size.Width*p.scale))), 1)
	pxH := max(int(math.Round(float64(size.Height*p.scale))), 1)

	cb, ok := p.bitmaps[img]
	if !ok || cb.w != pxW || cb.h != pxH {
		p.Free(img)
		rendered := driverkit.PaintImage(img, p.canvas, pxW, pxH)
		if rendered == nil {
			return
		}
		bmp, err := p.surf.NewBitmap(rendered)
		if err != nil {
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps[img] = cb
	}

	opacity := float32(1.0 - img.Translucency)
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}

	interp := native.InterpLinear
	if img.ScaleMode == canvas.ImageScalePixels {
		interp = native.InterpNearest
	}

	natW := float32(cb.bmp.Width())
	natH := float32(cb.bmp.Height())
	if natW <= 0 || natH <= 0 {
		return
	}

	dstX, dstY, dstW, dstH := pos.X, pos.Y, size.Width, size.Height
	var hasSrc bool
	var srcX, srcY, srcW, srcH float32
	switch img.FillMode {
	case canvas.ImageFillContain:
		imgAspect := natW / natH
		boxAspect := size.Width / size.Height
		if imgAspect > boxAspect {
			dstW = size.Width
			dstH = size.Width / imgAspect
			dstY = pos.Y + (size.Height-dstH)/2
		} else {
			dstH = size.Height
			dstW = size.Height * imgAspect
			dstX = pos.X + (size.Width-dstW)/2
		}
	case canvas.ImageFillOriginal:
		scale := p.scale
		if scale <= 0 {
			scale = 1.0
		}
		dstW = natW / scale
		dstH = natH / scale
		dstX = pos.X + (size.Width-dstW)/2
		dstY = pos.Y + (size.Height-dstH)/2
	case canvas.ImageFillCover:
		imgAspect := natW / natH
		boxAspect := size.Width / size.Height
		if imgAspect > boxAspect {
			srcH = natH
			srcW = natH * boxAspect
			srcX = (natW - srcW) / 2
		} else {
			srcW = natW
			srcH = natW / boxAspect
			srcY = (natH - srcH) / 2
		}
		hasSrc = true
	}

	radius := img.CornerRadius
	if radius > 0 {
		maxR := driverkit.GetMaximumRadius(fyne.NewSize(dstW, dstH))
		if radius > maxR {
			radius = maxR
		}
	}

	if hasSrc {
		if radius > 0 {
			_ = p.surf.DrawBitmapRegionRounded(cb.bmp, dstX, dstY, dstW, dstH, radius, srcX, srcY, srcW, srcH, opacity, interp)
		} else {
			_ = p.surf.DrawBitmapRegion(cb.bmp, dstX, dstY, dstW, dstH, srcX, srcY, srcW, srcH, opacity, interp)
		}
		return
	}

	if radius > 0 {
		_ = p.surf.DrawBitmapRounded(cb.bmp, dstX, dstY, dstW, dstH, radius, opacity, interp)
	} else {
		_ = p.surf.DrawBitmap(cb.bmp, dstX, dstY, dstW, dstH, opacity, interp)
	}
}

func (p *d2dPainter) drawRaster(r *canvas.Raster, pos fyne.Position, size fyne.Size) {
	if r.Generator == nil || size.Width <= 0 || size.Height <= 0 || r.Translucency >= 1.0 {
		return
	}
	pxW := max(int(math.Round(float64(size.Width*p.scale))), 1)
	pxH := max(int(math.Round(float64(size.Height*p.scale))), 1)

	cb, ok := p.bitmaps[r]
	if !ok || cb.w != pxW || cb.h != pxH {
		p.Free(r)
		generated := r.Generator(pxW, pxH)
		if generated == nil {
			return
		}
		bmp, err := p.surf.NewBitmap(generated)
		if err != nil {
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps[r] = cb
	}

	opacity := float32(1.0 - r.Translucency)
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	interp := native.InterpLinear
	if r.ScaleMode == canvas.ImageScalePixels {
		interp = native.InterpNearest
	}
	_ = p.surf.DrawBitmap(cb.bmp, pos.X, pos.Y, size.Width, size.Height, opacity, interp)
}

func (p *d2dPainter) drawCachedRaster(obj fyne.CanvasObject, pos fyne.Position, size fyne.Size, gen func(w, h int) image.Image) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	pxW := max(int(math.Round(float64(size.Width*p.scale))), 1)
	pxH := max(int(math.Round(float64(size.Height*p.scale))), 1)

	cb, ok := p.bitmaps[obj]
	if !ok || cb.w != pxW || cb.h != pxH {
		p.Free(obj)
		rendered := gen(pxW, pxH)
		if rendered == nil {
			return
		}
		bmp, err := p.surf.NewBitmap(rendered)
		if err != nil {
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps[obj] = cb
	}
	pad := defaultVectorPad
	_ = p.surf.DrawBitmap(cb.bmp, pos.X-pad, pos.Y-pad, size.Width+pad*2, size.Height+pad*2, 1.0, native.InterpLinear)
}
