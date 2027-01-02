package fyned2d

import (
	"encoding/binary"
	"image/color"
	"math"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

const (
	roundRectSDFCBufSize  = 7 * 16 // 112 bytes (7 x float4)
	ellipseSDFCBufSize    = 6 * 16 // 96 bytes (6 x float4)
	sdfEdgeSoftnessBase   = float32(0.5)
	maxBlurRadiusDIP      = float32(50.0)
	maxBlurKernelRadiusPx = float32(50.0)
)

// IsShadowVisible reports whether shadow produces visible output.
func IsShadowVisible(shadow canvas.Shadow) bool {
	if shadow.Color == nil || shadow.Color == color.Transparent {
		return false
	}
	if _, _, _, a := shadow.Color.RGBA(); a == 0 {
		return false
	}
	return !shadow.Offset.IsZero() || shadow.BlurRadius > 0 || shadow.Variant != canvas.DropShadow || shadow.Spread > 0
}

// ShadowPaddingsDIP returns the outward shadow expansion (left, top, right, bottom) in DIPs.
func ShadowPaddingsDIP(shadow canvas.Shadow) (left, top, right, bottom float32) {
	if !IsShadowVisible(shadow) {
		return 0, 0, 0, 0
	}
	soft := shadow.BlurRadius
	spread := shadow.Spread
	if l := -shadow.Offset.X + soft + spread; l > 0 {
		left = l
	}
	if t := -shadow.Offset.Y + soft + spread; t > 0 {
		top = t
	}
	if r := shadow.Offset.X + soft + spread; r > 0 {
		right = r
	}
	if b := shadow.Offset.Y + soft + spread; b > 0 {
		bottom = b
	}
	return left, top, right, bottom
}

// GetMaximumCornerRadius computes the maximum corner radius allowed for one corner,
// borrowing unused space from adjacent corners to match Fyne's GL painter.
func GetMaximumCornerRadius(radius, adjWidth, adjHeight float32, size fyne.Size) float32 {
	if radius <= 0 {
		return 0
	}
	maxW := size.Width / 2
	maxH := size.Height / 2
	if radius <= min(maxW, maxH) {
		return radius
	}
	expW := 2*maxW - min(maxW, adjWidth)
	expH := 2*maxH - min(maxH, adjHeight)
	return min(min(expW, expH), radius)
}

func resolveCorner(perCorner, base float32) float32 {
	if perCorner == 0 {
		return base
	}
	return perCorner
}

// ResolveRectangleCorners resolves and clamps the four corner radii (TR, BR, TL, BL)
// of a Rectangle and reports whether per-corner radii differ.
func ResolveRectangleCorners(r *canvas.Rectangle, size fyne.Size) (tr, br, tl, bl float32, hasPerCorner bool) {
	rawTR := resolveCorner(r.TopRightCornerRadius, r.CornerRadius)
	rawBR := resolveCorner(r.BottomRightCornerRadius, r.CornerRadius)
	rawTL := resolveCorner(r.TopLeftCornerRadius, r.CornerRadius)
	rawBL := resolveCorner(r.BottomLeftCornerRadius, r.CornerRadius)

	hasAnyPerCorner := r.TopRightCornerRadius != 0 ||
		r.BottomRightCornerRadius != 0 ||
		r.TopLeftCornerRadius != 0 ||
		r.BottomLeftCornerRadius != 0
	allEqual := rawTR == rawBR && rawBR == rawTL && rawTL == rawBL
	hasPerCorner = hasAnyPerCorner && !allEqual

	tr = GetMaximumCornerRadius(rawTR, rawTL, rawBR, size)
	tl = GetMaximumCornerRadius(rawTL, rawTR, rawBL, size)
	br = GetMaximumCornerRadius(rawBR, rawBL, rawTR, size)
	bl = GetMaximumCornerRadius(rawBL, rawBR, rawTL, size)
	return tr, br, tl, bl, hasPerCorner
}

// AspectInsetRect insets (pos, size) to preserve aspect when aspect > 0.
func AspectInsetRect(pos fyne.Position, size fyne.Size, aspect float32) (fyne.Position, fyne.Size) {
	if aspect <= 0 || size.Width <= 0 || size.Height <= 0 {
		return pos, size
	}
	frameAspect := size.Width / size.Height
	xPad, yPad := float32(0), float32(0)
	if frameAspect > aspect {
		newW := size.Height * aspect
		xPad = (size.Width - newW) / 2
	} else if frameAspect < aspect {
		newH := size.Width / aspect
		yPad = (size.Height - newH) / 2
	}
	return fyne.NewPos(pos.X+xPad, pos.Y+yPad), fyne.NewSize(size.Width-2*xPad, size.Height-2*yPad)
}

func putFloat32LE(dst []byte, idx int, v float32) {
	binary.LittleEndian.PutUint32(dst[idx*4:(idx+1)*4], math.Float32bits(v))
}

func shadowParams(shadow canvas.Shadow, scale float32) (col native.Color, offX, offY, blurPx, spreadPx, addShadow, shadowType float32) {
	if !IsShadowVisible(shadow) {
		return native.Color{}, 0, 0, 0, 0, 0, 0
	}
	col = native.ColorFromGo(shadow.Color)
	offX = shadow.Offset.X * scale
	offY = shadow.Offset.Y * scale
	blurPx = max(shadow.BlurRadius*scale, 0)
	spreadPx = shadow.Spread * scale
	addShadow = 1.0
	shadowType = float32(shadow.Variant)
	return col, offX, offY, blurPx, spreadPx, addShadow, shadowType
}

func computeSDFOutputRectPx(x1Px, y1Px, x2Px, y2Px, scale, edgeSoftness float32, shadow canvas.Shadow) (outL, outT, outR, outB int32) {
	padL, padT, padR, padB := ShadowPaddingsDIP(shadow)
	extra := float32(math.Ceil(float64(edgeSoftness))) + 2.0
	outL = int32(math.Floor(float64(x1Px - padL*scale - extra)))
	outT = int32(math.Floor(float64(y1Px - padT*scale - extra)))
	outR = int32(math.Ceil(float64(x2Px + padR*scale + extra)))
	outB = int32(math.Ceil(float64(y2Px + padB*scale + extra)))
	if outR <= outL {
		outR = outL + 1
	}
	if outB <= outT {
		outB = outT + 1
	}
	return outL, outT, outR, outB
}

// PackRoundRectSDF encodes the 112-byte constant buffer for round_rect_sdf.hlsl
// and computes the expanded output rectangle in physical pixels.
func PackRoundRectSDF(
	pos fyne.Position,
	size fyne.Size,
	scale float32,
	tr, br, tl, bl, strokeWidth float32,
	fill, stroke native.Color,
	shadow canvas.Shadow,
) (cbuf []byte, outL, outT, outR, outB int32) {
	if scale <= 0 {
		scale = 1.0
	}
	x1Px := pos.X * scale
	y1Px := pos.Y * scale
	x2Px := (pos.X + size.Width) * scale
	y2Px := (pos.Y + size.Height) * scale
	centerX := (x1Px + x2Px) * 0.5
	centerY := (y1Px + y2Px) * 0.5

	swPx := max(strokeWidth*scale, 0)
	halfW := max((x2Px-x1Px-swPx)*0.5, 0)
	halfH := max((y2Px-y1Px-swPx)*0.5, 0)
	edgeSoft := max(sdfEdgeSoftnessBase*scale, 0.5)

	shCol, offX, offY, blurPx, spreadPx, addSh, shType := shadowParams(shadow, scale)

	cbuf = make([]byte, roundRectSDFCBufSize)
	// c0: centerX, centerY, halfW, halfH
	putFloat32LE(cbuf, 0, centerX)
	putFloat32LE(cbuf, 1, centerY)
	putFloat32LE(cbuf, 2, halfW)
	putFloat32LE(cbuf, 3, halfH)
	// c1: radiusTR, radiusBR, radiusTL, radiusBL
	putFloat32LE(cbuf, 4, max(tr*scale, 0))
	putFloat32LE(cbuf, 5, max(br*scale, 0))
	putFloat32LE(cbuf, 6, max(tl*scale, 0))
	putFloat32LE(cbuf, 7, max(bl*scale, 0))
	// c2: strokeWidthHalf, edgeSoftness, shadowBlurRadius, shadowSpread
	putFloat32LE(cbuf, 8, swPx*0.5)
	putFloat32LE(cbuf, 9, edgeSoft)
	putFloat32LE(cbuf, 10, blurPx)
	putFloat32LE(cbuf, 11, spreadPx)
	// c3: fill RGBA
	putFloat32LE(cbuf, 12, fill.R)
	putFloat32LE(cbuf, 13, fill.G)
	putFloat32LE(cbuf, 14, fill.B)
	putFloat32LE(cbuf, 15, fill.A)
	// c4: stroke RGBA
	putFloat32LE(cbuf, 16, stroke.R)
	putFloat32LE(cbuf, 17, stroke.G)
	putFloat32LE(cbuf, 18, stroke.B)
	putFloat32LE(cbuf, 19, stroke.A)
	// c5: shadow RGBA
	putFloat32LE(cbuf, 20, shCol.R)
	putFloat32LE(cbuf, 21, shCol.G)
	putFloat32LE(cbuf, 22, shCol.B)
	putFloat32LE(cbuf, 23, shCol.A)
	// c6: shadowOffX, shadowOffY, addShadow, shadowType
	putFloat32LE(cbuf, 24, offX)
	putFloat32LE(cbuf, 25, offY)
	putFloat32LE(cbuf, 26, addSh)
	putFloat32LE(cbuf, 27, shType)

	outL, outT, outR, outB = computeSDFOutputRectPx(x1Px, y1Px, x2Px, y2Px, scale, edgeSoft, shadow)
	return cbuf, outL, outT, outR, outB
}

// PackEllipseSDF encodes the 96-byte constant buffer for ellipse_sdf.hlsl
// and computes the expanded output rectangle in physical pixels.
func PackEllipseSDF(
	pos fyne.Position,
	size fyne.Size,
	scale float32,
	strokeWidth float32,
	fill, stroke native.Color,
	shadow canvas.Shadow,
) (cbuf []byte, outL, outT, outR, outB int32) {
	if scale <= 0 {
		scale = 1.0
	}
	x1Px := pos.X * scale
	y1Px := pos.Y * scale
	x2Px := (pos.X + size.Width) * scale
	y2Px := (pos.Y + size.Height) * scale
	centerX := (x1Px + x2Px) * 0.5
	centerY := (y1Px + y2Px) * 0.5
	rx := max((x2Px-x1Px)*0.5, 0)
	ry := max((y2Px-y1Px)*0.5, 0)
	swPx := max(strokeWidth*scale, 0)
	edgeSoft := max(sdfEdgeSoftnessBase*scale, 0.5)

	shCol, offX, offY, blurPx, spreadPx, addSh, shType := shadowParams(shadow, scale)

	cbuf = make([]byte, ellipseSDFCBufSize)
	// c0: centerX, centerY, radiusX, radiusY
	putFloat32LE(cbuf, 0, centerX)
	putFloat32LE(cbuf, 1, centerY)
	putFloat32LE(cbuf, 2, rx)
	putFloat32LE(cbuf, 3, ry)
	// c1: strokeWidth, edgeSoftness, shadowBlurRadius, shadowSpread
	putFloat32LE(cbuf, 4, swPx)
	putFloat32LE(cbuf, 5, edgeSoft)
	putFloat32LE(cbuf, 6, blurPx)
	putFloat32LE(cbuf, 7, spreadPx)
	// c2: fill RGBA
	putFloat32LE(cbuf, 8, fill.R)
	putFloat32LE(cbuf, 9, fill.G)
	putFloat32LE(cbuf, 10, fill.B)
	putFloat32LE(cbuf, 11, fill.A)
	// c3: stroke RGBA
	putFloat32LE(cbuf, 12, stroke.R)
	putFloat32LE(cbuf, 13, stroke.G)
	putFloat32LE(cbuf, 14, stroke.B)
	putFloat32LE(cbuf, 15, stroke.A)
	// c4: shadow RGBA
	putFloat32LE(cbuf, 16, shCol.R)
	putFloat32LE(cbuf, 17, shCol.G)
	putFloat32LE(cbuf, 18, shCol.B)
	putFloat32LE(cbuf, 19, shCol.A)
	// c5: shadowOffX, shadowOffY, addShadow, shadowType
	putFloat32LE(cbuf, 20, offX)
	putFloat32LE(cbuf, 21, offY)
	putFloat32LE(cbuf, 22, addSh)
	putFloat32LE(cbuf, 23, shType)

	outL, outT, outR, outB = computeSDFOutputRectPx(x1Px, y1Px, x2Px, y2Px, scale, edgeSoft, shadow)
	return cbuf, outL, outT, outR, outB
}

// ComputeBlurCopyRectPx converts a blur region in DIPs into a physical pixel rect
// clamped to [0, surfW] x [0, surfH].
func ComputeBlurCopyRectPx(pos fyne.Position, size fyne.Size, scale float32, surfW, surfH int) (x, y, w, h int, ok bool) {
	if size.Width <= 0 || size.Height <= 0 || surfW <= 0 || surfH <= 0 {
		return 0, 0, 0, 0, false
	}
	if scale <= 0 {
		scale = 1.0
	}
	x0 := int(math.Round(float64(pos.X * scale)))
	y0 := int(math.Round(float64(pos.Y * scale)))
	x1 := int(math.Round(float64((pos.X + size.Width) * scale)))
	y1 := int(math.Round(float64((pos.Y + size.Height) * scale)))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > surfW {
		x1 = surfW
	}
	if y1 > surfH {
		y1 = surfH
	}
	if x1 <= x0 || y1 <= y0 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1 - x0, y1 - y0, true
}

// BlurStdDevPx converts a Fyne canvas.Blur radius (in DIPs, clamped to [0, 50])
// to a Direct2D GaussianBlur standard deviation in pixels, matching Fyne GL's
// exp(-x^2 / (4*r)) kernel and sampleScale when physical radius exceeds 50px.
func BlurStdDevPx(radiusDIP, scale float32) float32 {
	if radiusDIP <= 0 {
		return 0
	}
	if radiusDIP > maxBlurRadiusDIP {
		radiusDIP = maxBlurRadiusDIP
	}
	if scale <= 0 {
		scale = 1.0
	}
	physRadius := radiusDIP * scale
	kernelRadius := physRadius
	sampleScale := float32(1.0)
	if kernelRadius > maxBlurKernelRadiusPx {
		sampleScale = kernelRadius / maxBlurKernelRadiusPx
		kernelRadius = maxBlurKernelRadiusPx
	}
	return float32(math.Sqrt(2.0*float64(kernelRadius))) * sampleScale
}
