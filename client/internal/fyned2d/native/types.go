package native

import (
	"errors"
	"fmt"
	"image"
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

// Color represents a straight-alpha sRGB color in [0, 1].
type Color struct {
	R, G, B, A float32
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
