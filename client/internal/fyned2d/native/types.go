package native

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
)

// ErrDeviceLost indicates that the underlying D3D11/D2D1 device was removed or reset
// and all GPU resources (surface, swap chain, brushes, bitmaps) must be recreated.
var ErrDeviceLost = errors.New("fyned2d: graphics device lost")

// TextAntialiasMode controls Direct2D text antialiasing for the current render target.
type TextAntialiasMode int32

const (
	TextAADefault   TextAntialiasMode = 0
	TextAAClearType TextAntialiasMode = 1
	TextAAGrayscale TextAntialiasMode = 2
)

// TextAlignment controls horizontal text alignment in DirectWrite.
type TextAlignment int32

const (
	TextAlignLeading  TextAlignment = 0
	TextAlignCenter   TextAlignment = 1
	TextAlignTrailing TextAlignment = 2
)

// InterpolationMode controls Direct2D bitmap sampling interpolation.
type InterpolationMode int32

const (
	InterpLinear  InterpolationMode = 0
	InterpNearest InterpolationMode = 1
)

// Color represents a straight-alpha sRGB color in [0, 1].
type Color struct {
	R, G, B, A float32
}

// ColorFromGo converts any Go color.Color into a straight-alpha sRGB Color in [0, 1].
func ColorFromGo(c color.Color) Color {
	if c == nil {
		return Color{}
	}
	switch v := c.(type) {
	case color.NRGBA:
		if v.A == 0 {
			return Color{}
		}
		return Color{
			R: float32(v.R) / 255.0,
			G: float32(v.G) / 255.0,
			B: float32(v.B) / 255.0,
			A: float32(v.A) / 255.0,
		}
	case color.RGBA:
		if v.A == 0 {
			return Color{}
		}
		if v.A == 255 {
			return Color{
				R: float32(v.R) / 255.0,
				G: float32(v.G) / 255.0,
				B: float32(v.B) / 255.0,
				A: 1.0,
			}
		}
		af := float32(v.A)
		return Color{
			R: min(float32(v.R)/af, 1.0),
			G: min(float32(v.G)/af, 1.0),
			B: min(float32(v.B)/af, 1.0),
			A: af / 255.0,
		}
	default:
		r16, g16, b16, a16 := c.RGBA()
		if a16 == 0 {
			return Color{}
		}
		af := float32(a16)
		return Color{
			R: min(float32(r16)/af, 1.0),
			G: min(float32(g16)/af, 1.0),
			B: min(float32(b16)/af, 1.0),
			A: af / 65535.0,
		}
	}
}

// TextMetrics holds layout dimensions returned by DirectWrite in DIPs.
type TextMetrics struct {
	Width    float32
	Height   float32
	Baseline float32
}

// DIPToPixels converts device-independent pixels (1/96 inch) to physical pixels.
func DIPToPixels(dip float32, dpi float32) uint32 {
	if dip <= 0 {
		return 0
	}
	if dpi <= 0 {
		dpi = 96
	}
	px := math.Round(float64(dip) * float64(dpi) / 96.0)
	if px < 0 {
		return 0
	}
	return uint32(px)
}

// PixelsToDIP converts physical pixels to device-independent pixels (1/96 inch).
func PixelsToDIP(px uint32, dpi float32) float32 {
	if dpi <= 0 {
		dpi = 96
	}
	return float32(px) * 96.0 / dpi
}

// PremulBGRAToNRGBA converts premultiplied BGRA8 bytes (DXGI_FORMAT_B8G8R8A8_UNORM)
// into a straight-alpha image.NRGBA.
func PremulBGRAToNRGBA(bgra []byte, width, height int) (*image.NRGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("invalid dimensions %dx%d", width, height)
	}
	expected := int64(width) * int64(height) * 4
	if int64(len(bgra)) < expected {
		return nil, fmt.Errorf("buffer too small: got %d bytes, need %d", len(bgra), expected)
	}

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	dst := img.Pix
	pixels := width * height
	for i := 0; i < pixels; i++ {
		off := i * 4
		b := uint32(bgra[off])
		g := uint32(bgra[off+1])
		r := uint32(bgra[off+2])
		a := uint32(bgra[off+3])

		if a == 0 {
			dst[off] = 0
			dst[off+1] = 0
			dst[off+2] = 0
			dst[off+3] = 0
			continue
		}
		if a == 255 {
			dst[off] = uint8(r)
			dst[off+1] = uint8(g)
			dst[off+2] = uint8(b)
			dst[off+3] = 255
			continue
		}

		// Un-premultiply with rounding and clamp to 255.
		ur := (r*255 + a/2) / a
		ug := (g*255 + a/2) / a
		ub := (b*255 + a/2) / a
		if ur > 255 {
			ur = 255
		}
		if ug > 255 {
			ug = 255
		}
		if ub > 255 {
			ub = 255
		}
		dst[off] = uint8(ur)
		dst[off+1] = uint8(ug)
		dst[off+2] = uint8(ub)
		dst[off+3] = uint8(a)
	}
	return img, nil
}

// ImageToPremulBGRA converts any Go image.Image into tightly packed premultiplied BGRA8 bytes
// suitable for Direct2D DXGI_FORMAT_B8G8R8A8_UNORM bitmaps.
func ImageToPremulBGRA(img image.Image) (bgra []byte, width, height int, err error) {
	if img == nil {
		return nil, 0, 0, errors.New("fyned2d: image is nil")
	}
	b := img.Bounds()
	width = b.Dx()
	height = b.Dy()
	if width <= 0 || height <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid image dimensions %dx%d", width, height)
	}

	bgra = make([]byte, width*height*4)
	switch src := img.(type) {
	case *image.NRGBA:
		dstOff := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			rowOff := src.PixOffset(b.Min.X, y)
			for x := 0; x < width; x++ {
				so := rowOff + x*4
				r := uint32(src.Pix[so])
				g := uint32(src.Pix[so+1])
				bl := uint32(src.Pix[so+2])
				a := uint32(src.Pix[so+3])
				switch a {
				case 0:
					bgra[dstOff] = 0
					bgra[dstOff+1] = 0
					bgra[dstOff+2] = 0
					bgra[dstOff+3] = 0
				case 255:
					bgra[dstOff] = uint8(bl)
					bgra[dstOff+1] = uint8(g)
					bgra[dstOff+2] = uint8(r)
					bgra[dstOff+3] = 255
				default:
					bgra[dstOff] = uint8((bl*a + 127) / 255)
					bgra[dstOff+1] = uint8((g*a + 127) / 255)
					bgra[dstOff+2] = uint8((r*a + 127) / 255)
					bgra[dstOff+3] = uint8(a)
				}
				dstOff += 4
			}
		}
	case *image.RGBA:
		dstOff := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			rowOff := src.PixOffset(b.Min.X, y)
			for x := 0; x < width; x++ {
				so := rowOff + x*4
				bgra[dstOff] = src.Pix[so+2]
				bgra[dstOff+1] = src.Pix[so+1]
				bgra[dstOff+2] = src.Pix[so]
				bgra[dstOff+3] = src.Pix[so+3]
				dstOff += 4
			}
		}
	default:
		dstOff := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r16, g16, b16, a16 := img.At(x, y).RGBA()
				bgra[dstOff] = uint8(b16 >> 8)
				bgra[dstOff+1] = uint8(g16 >> 8)
				bgra[dstOff+2] = uint8(r16 >> 8)
				bgra[dstOff+3] = uint8(a16 >> 8)
				dstOff += 4
			}
		}
	}
	return bgra, width, height, nil
}
