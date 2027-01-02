//go:build windows

package fyned2d

import (
	"errors"
	"image"
	"math"
	"sort"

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

type cachedCustomShader struct {
	prog     *native.ShaderProgram
	meta     TranspiledShader
	failed   bool
	textures map[string]*cachedShaderTex
}

type cachedShaderTex struct {
	src image.Image
	bmp *native.Bitmap
}

type d2dPainter struct {
	canvas              *d2dCanvas
	surf                *native.Surface
	width               int
	height              int
	scale               float32
	clipActive          bool
	frameErr            error
	bitmaps             *bitmapCache[fyne.CanvasObject, *cachedBitmap]
	customShaders       map[string]*cachedCustomShader
	shaderDrawErrLogged bool
}

var _ driverkit.Painter = (*d2dPainter)(nil)

func newD2DPainter(c *d2dCanvas, surf *native.Surface) *d2dPainter {
	return &d2dPainter{
		canvas: c,
		surf:   surf,
		scale:  1.0,
		bitmaps: newBitmapCache[fyne.CanvasObject, *cachedBitmap](
			defaultMaxCachedBitmaps,
			defaultBitmapIdleFrames,
			func(cb *cachedBitmap) {
				if cb != nil && cb.bmp != nil {
					cb.bmp.Close()
				}
			},
		),
		customShaders: make(map[string]*cachedCustomShader),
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
	p.frameErr = nil
	p.bitmaps.BeginFrame()
	var bg native.Color
	if p.canvas != nil && p.canvas.win != nil && p.canvas.win.transparentBackdrop {
		bg = native.Color{R: 0, G: 0, B: 0, A: 0}
	} else {
		bg = native.ColorFromGo(theme.Color(theme.ColorNameBackground))
		bg.A = 1
	}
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
	frameErr := p.frameErr
	p.frameErr = nil
	endErr := p.surf.EndDraw(syncInterval)
	p.bitmaps.Sweep()
	if errors.Is(frameErr, native.ErrDeviceLost) {
		return frameErr
	}
	if endErr != nil {
		return endErr
	}
	return frameErr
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
	p.bitmaps.Delete(obj)
}

func (p *d2dPainter) DestroyAll() {
	p.bitmaps.Clear()
	for name, cs := range p.customShaders {
		for k, tx := range cs.textures {
			if tx != nil && tx.bmp != nil {
				tx.bmp.Close()
			}
			delete(cs.textures, k)
		}
		if cs.prog != nil {
			cs.prog.Close()
		}
		delete(p.customShaders, name)
	}
}

func (p *d2dPainter) SetSurface(surf *native.Surface) {
	p.DestroyAll()
	p.surf = surf
	p.clipActive = false
	p.frameErr = nil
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
		frameErr := p.frameErr
		p.frameErr = nil
		err := p.surf.EndDrawOnly()
		if errors.Is(frameErr, native.ErrDeviceLost) {
			err = frameErr
		} else if err == nil && frameErr != nil {
			err = frameErr
		}
		var img image.Image
		if err == nil {
			img, err = p.surf.Capture(uint32(p.width), uint32(p.height))
		}
		if presErr := p.surf.Present(0); err == nil {
			err = presErr
		}
		p.bitmaps.Sweep()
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
	var padL, padT, padR, padB float32
	switch o := obj.(type) {
	case *canvas.Rectangle:
		padL, padT, padR, padB = ShadowPaddingsDIP(o.Shadow)
	case *canvas.Circle:
		padL, padT, padR, padB = ShadowPaddingsDIP(o.Shadow)
	case *canvas.Ellipse:
		padL, padT, padR, padB = ShadowPaddingsDIP(o.Shadow)
	}
	if pos.Y-padT > clipPos.Y+clipSize.Height || pos.Y+size.Height+padB < clipPos.Y ||
		pos.X-padL > clipPos.X+clipSize.Width || pos.X+size.Width+padR < clipPos.X {
		return
	}

	switch o := obj.(type) {
	case *canvas.Blur:
		p.drawBlur(o, pos, size)
	case *canvas.Shader:
		p.drawShader(o, pos, size, frame)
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

func (p *d2dPainter) roundRectShader() *native.ShaderProgram {
	if p.canvas == nil || p.canvas.win == nil || p.canvas.win.drv == nil {
		return nil
	}
	return p.canvas.win.drv.roundRectShader
}

func (p *d2dPainter) ellipseShader() *native.ShaderProgram {
	if p.canvas == nil || p.canvas.win == nil || p.canvas.win.drv == nil {
		return nil
	}
	return p.canvas.win.drv.ellipseShader
}

func (p *d2dPainter) drawRectangle(r *canvas.Rectangle, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	adjPos, adjSize := AspectInsetRect(pos, size, r.Aspect)
	if adjSize.Width <= 0 || adjSize.Height <= 0 {
		return
	}

	fill := native.ColorFromGo(r.FillColor)
	stroke := native.ColorFromGo(r.StrokeColor)
	sw := r.StrokeWidth
	hasShadow := IsShadowVisible(r.Shadow)
	if !hasShadow && fill.A <= 0 && (stroke.A <= 0 || sw <= 0) {
		return
	}

	tr, br, tl, bl, hasPerCorner := ResolveRectangleCorners(r, adjSize)
	if (hasShadow || hasPerCorner) && p.roundRectShader() != nil {
		cbuf, outL, outT, outR, outB := PackRoundRectSDF(adjPos, adjSize, p.scale, tr, br, tl, bl, sw, fill, stroke, r.Shadow)
		if err := p.surf.DrawShader(p.roundRectShader(), outL, outT, outR, outB, cbuf, nil); err == nil {
			return
		} else if !p.shaderDrawErrLogged {
			p.shaderDrawErrLogged = true
			fyne.LogError("fyned2d: DrawShader(roundRect) failed; falling back to DrawRoundedRect", err)
		}
	}

	x, y, w, h := adjPos.X, adjPos.Y, adjSize.Width, adjSize.Height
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
	if !hasPerCorner || radius <= 0 {
		radius = tr
	}
	if radius > 0 {
		maxR := driverkit.GetMaximumRadius(fyne.NewSize(w, h))
		if radius > maxR {
			radius = maxR
		}
	}
	_ = p.surf.DrawRoundedRect(x, y, w, h, radius, radius, fill, stroke, sw)
}

func (p *d2dPainter) drawCircle(c *canvas.Circle, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	adjPos, adjSize := AspectInsetRect(pos, size, 1.0)
	if adjSize.Width <= 0 || adjSize.Height <= 0 {
		return
	}
	if IsShadowVisible(c.Shadow) && p.roundRectShader() != nil {
		rad := driverkit.GetMaximumRadius(adjSize)
		fill := native.ColorFromGo(c.FillColor)
		stroke := native.ColorFromGo(c.StrokeColor)
		cbuf, outL, outT, outR, outB := PackRoundRectSDF(adjPos, adjSize, p.scale, rad, rad, rad, rad, c.StrokeWidth, fill, stroke, c.Shadow)
		if err := p.surf.DrawShader(p.roundRectShader(), outL, outT, outR, outB, cbuf, nil); err == nil {
			return
		} else if !p.shaderDrawErrLogged {
			p.shaderDrawErrLogged = true
			fyne.LogError("fyned2d: DrawShader(circle) failed; falling back to drawOval", err)
		}
	}
	p.drawOval(adjPos, adjSize, c.FillColor, c.StrokeColor, c.StrokeWidth)
}

func (p *d2dPainter) drawEllipse(e *canvas.Ellipse, pos fyne.Position, size fyne.Size) {
	if size.Width <= 0 || size.Height <= 0 {
		return
	}
	if IsShadowVisible(e.Shadow) && p.ellipseShader() != nil {
		fill := native.ColorFromGo(e.FillColor)
		stroke := native.ColorFromGo(e.StrokeColor)
		cbuf, outL, outT, outR, outB := PackEllipseSDF(pos, size, p.scale, e.StrokeWidth, fill, stroke, e.Shadow)
		if err := p.surf.DrawShader(p.ellipseShader(), outL, outT, outR, outB, cbuf, nil); err == nil {
			return
		} else if !p.shaderDrawErrLogged {
			p.shaderDrawErrLogged = true
			fyne.LogError("fyned2d: DrawShader(ellipse) failed; falling back to drawOval", err)
		}
	}
	p.drawOval(pos, size, e.FillColor, e.StrokeColor, e.StrokeWidth)
}

func (p *d2dPainter) drawBlur(b *canvas.Blur, pos fyne.Position, size fyne.Size) {
	if b.Radius <= 0 || size.Width <= 0 || size.Height <= 0 {
		return
	}
	x, y, w, h, ok := ComputeBlurCopyRectPx(pos, size, p.scale, p.width, p.height)
	if !ok {
		return
	}
	stdDevPx := BlurStdDevPx(b.Radius, p.scale)
	cr := min(driverkit.GetMaximumRadius(size), max(b.CornerRadius, 0))
	cornerRadiusPx := cr * p.scale
	if err := p.surf.DrawBackdropBlur(int32(x), int32(y), int32(w), int32(h), stdDevPx, cornerRadiusPx); err != nil {
		if p.frameErr == nil || errors.Is(err, native.ErrDeviceLost) {
			p.frameErr = err
		}
	}
}

func (p *d2dPainter) drawShader(s *canvas.Shader, pos fyne.Position, size, frame fyne.Size) {
	tr := GetShaderTranspiler()
	if tr == nil || s.Name == "" || len(s.Source) == 0 || size.Width <= 0 || size.Height <= 0 {
		return
	}
	if p.canvas == nil || p.canvas.win == nil || p.canvas.win.drv == nil || p.canvas.win.drv.dev == nil {
		return
	}
	cs, ok := p.customShaders[s.Name]
	if !ok {
		cs = &cachedCustomShader{textures: make(map[string]*cachedShaderTex)}
		p.customShaders[s.Name] = cs
		meta, err := tr.TranspileGLSL(s.Name, s.Source)
		if err != nil {
			cs.failed = true
			fyne.LogError("fyned2d: shader transpile failed: "+s.Name, err)
			return
		}
		entry := meta.EntryPoint
		if entry == "" {
			entry = "main"
		}
		prog, err := p.canvas.win.drv.dev.CompileHLSL(meta.HLSL, entry, s.Name, uint32(max(meta.InputCount, 0)))
		if err != nil {
			cs.failed = true
			fyne.LogError("fyned2d: shader compile failed: "+s.Name, err)
			return
		}
		cs.prog = prog
		cs.meta = meta
	}
	if cs.failed || cs.prog == nil {
		return
	}

	var cbuf []byte
	if cs.meta.ConstantBufferSize > 0 {
		cbuf = make([]byte, cs.meta.ConstantBufferSize)
		putAt := func(name string, vals ...float32) {
			off, exists := cs.meta.UniformOffsets[name]
			if !exists || off < 0 {
				return
			}
			for i, v := range vals {
				idx := off + i*4
				if idx+4 <= len(cbuf) {
					putFloat32LE(cbuf, idx/4, v)
				}
			}
		}
		putAt("frame", frame.Width*p.scale, frame.Height*p.scale)
		putAt("bounds", pos.X*p.scale, pos.Y*p.scale, (pos.X+size.Width)*p.scale, (pos.Y+size.Height)*p.scale)
		for k, v := range s.Uniforms {
			putAt(k, v)
		}
	}

	var inputs []*native.Bitmap
	if len(s.Textures) > 0 && cs.prog.InputCount() > 0 {
		names := cs.meta.TextureNames
		if len(names) == 0 {
			names = make([]string, 0, len(s.Textures))
			for k := range s.Textures {
				names = append(names, k)
			}
			sort.Strings(names)
		}
		limit := min(len(names), int(min(cs.prog.InputCount(), 4)))
		inputs = make([]*native.Bitmap, limit)
		for i := range limit {
			name := names[i]
			img := s.Textures[name]
			if img == nil {
				continue
			}
			cached := cs.textures[name]
			if cached == nil || cached.src != img {
				if cached != nil && cached.bmp != nil {
					cached.bmp.Close()
				}
				bmp, err := p.surf.NewBitmap(img)
				if err != nil {
					continue
				}
				cached = &cachedShaderTex{src: img, bmp: bmp}
				cs.textures[name] = cached
			}
			inputs[i] = cached.bmp
		}
	}

	outL := int32(math.Floor(float64(pos.X * p.scale)))
	outT := int32(math.Floor(float64(pos.Y * p.scale)))
	outR := int32(math.Ceil(float64((pos.X + size.Width) * p.scale)))
	outB := int32(math.Ceil(float64((pos.Y + size.Height) * p.scale)))
	if outR <= outL {
		outR = outL + 1
	}
	if outB <= outT {
		outB = outT + 1
	}
	if err := p.surf.DrawShader(cs.prog, outL, outT, outR, outB, cbuf, inputs); err != nil && !p.shaderDrawErrLogged {
		p.shaderDrawErrLogged = true
		fyne.LogError("fyned2d: DrawShader(custom) failed: "+s.Name, err)
	}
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

	aaMode := native.TextAAClearType
	if p.canvas != nil && p.canvas.win != nil && p.canvas.win.transparentBackdrop {
		aaMode = native.TextAAGrayscale
	}
	p.surf.SetTextAntialiasMode(aaMode)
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

	cb, ok := p.bitmaps.Get(img)
	if !ok || cb.w != pxW || cb.h != pxH {
		rendered := driverkit.PaintImage(img, p.canvas, pxW, pxH)
		if rendered == nil {
			p.bitmaps.Delete(img)
			return
		}
		bmp, err := p.surf.NewBitmap(rendered)
		if err != nil {
			p.bitmaps.Delete(img)
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps.Put(img, cb)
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
		imgAspect := img.Aspect()
		if imgAspect <= 0 {
			imgAspect = natW / natH
		}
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

	cb, ok := p.bitmaps.Get(r)
	if !ok || cb.w != pxW || cb.h != pxH {
		generated := r.Generator(pxW, pxH)
		if generated == nil {
			p.bitmaps.Delete(r)
			return
		}
		bmp, err := p.surf.NewBitmap(generated)
		if err != nil {
			p.bitmaps.Delete(r)
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps.Put(r, cb)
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

	cb, ok := p.bitmaps.Get(obj)
	if !ok || cb.w != pxW || cb.h != pxH {
		rendered := gen(pxW, pxH)
		if rendered == nil {
			p.bitmaps.Delete(obj)
			return
		}
		bmp, err := p.surf.NewBitmap(rendered)
		if err != nil {
			p.bitmaps.Delete(obj)
			return
		}
		cb = &cachedBitmap{bmp: bmp, w: pxW, h: pxH}
		p.bitmaps.Put(obj, cb)
	}
	pad := defaultVectorPad
	_ = p.surf.DrawBitmap(cb.bmp, pos.X-pad, pos.Y-pad, size.Width+pad*2, size.Height+pad*2, 1.0, native.InterpLinear)
}

// DrawCustomCaptionButtons renders Win11-style minimize, maximize/restore, and close
// buttons aligned with HitTestTitleBar when the integrated custom title bar is enabled.
func (p *d2dPainter) DrawCustomCaptionButtons() {
	if p.surf == nil || p.canvas == nil || p.canvas.win == nil {
		return
	}
	w := p.canvas.win
	if !w.customTitleBar.Enabled || w.fullScreen {
		return
	}
	canvasSize := p.canvas.Size()
	if canvasSize.Width <= 0 || canvasSize.Height <= 0 {
		return
	}
	barH, btnW := w.titleBarMetrics()
	closeX := canvasSize.Width - btnW
	maxX := closeX - btnW
	minX := maxX - btnW

	pal := ComputeCaptionPalette(
		theme.Color(theme.ColorNameBackground),
		w.isActive,
		w.hoveredCaption,
		w.pressedCaption,
	)

	if pal.MinFill.A > 0 {
		_ = p.surf.DrawRoundedRect(minX, 0, btnW, barH, 0, 0, pal.MinFill, native.Color{}, 0)
	}
	if pal.MaxFill.A > 0 {
		_ = p.surf.DrawRoundedRect(maxX, 0, btnW, barH, 0, 0, pal.MaxFill, native.Color{}, 0)
	}
	if pal.CloseFill.A > 0 {
		_ = p.surf.DrawRoundedRect(closeX, 0, btnW, barH, 0, 0, pal.CloseFill, native.Color{}, 0)
	}

	cy := barH * 0.5
	minCX := minX + btnW*0.5
	maxCX := maxX + btnW*0.5
	closeCX := closeX + btnW*0.5

	// Minimize glyph (10px horizontal line).
	_ = p.surf.DrawLine(minCX-5, cy, minCX+5, cy, pal.Glyph, 1.0)

	// Maximize / Restore glyph.
	if w.hwnd != 0 && isWindowZoomed(w.hwnd) {
		_ = p.surf.DrawRoundedRect(maxCX-3, cy-5, 8, 8, 1, 1, native.Color{}, pal.Glyph, 1.0)
		_ = p.surf.DrawRoundedRect(maxCX-5, cy-3, 8, 8, 1, 1, pal.RestoreMask, pal.Glyph, 1.0)
	} else {
		_ = p.surf.DrawRoundedRect(maxCX-5, cy-5, 10, 10, 1, 1, native.Color{}, pal.Glyph, 1.0)
	}

	// Close glyph (10x10 cross).
	_ = p.surf.DrawLine(closeCX-5, cy-5, closeCX+5, cy+5, pal.CloseGlyph, 1.0)
	_ = p.surf.DrawLine(closeCX+5, cy-5, closeCX-5, cy+5, pal.CloseGlyph, 1.0)
}
