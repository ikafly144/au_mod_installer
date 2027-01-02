package fyned2d

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/driverkit"
	"github.com/fyne-io/image/ico"
)

const (
	trayIconMaxDim = 128
	traySVGSize    = 64
)

// EncodeTrayIconICO converts a Fyne image resource (ICO, PNG, JPEG, or SVG) into
// Windows ICO bytes, downscaling images larger than 256px so uint8 ICO dimensions
// do not truncate.
func EncodeTrayIconICO(res fyne.Resource) ([]byte, error) {
	if res == nil {
		return nil, errors.New("fyned2d: tray icon resource is nil")
	}
	data := res.Content()
	if len(data) == 0 {
		return nil, errors.New("fyned2d: tray icon resource is empty")
	}

	if len(data) >= 4 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 {
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}

	var img image.Image
	if isSVGResource(res) {
		img = driverkit.PaintImage(canvas.NewImageFromResource(res), nil, traySVGSize, traySVGSize)
		if img == nil {
			return nil, errors.New("fyned2d: failed to rasterize SVG tray icon")
		}
	} else {
		var err error
		img, _, err = image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("fyned2d: tray icon image has zero dimensions")
	}
	if w > 256 || h > 256 {
		dstW, dstH := fitWithinBounds(w, h, trayIconMaxDim)
		img = downscaleBox(img, dstW, dstH)
	}

	var buf bytes.Buffer
	if err := ico.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// selectICOEntry selects the raw icon image payload from an ICO file whose
// dimensions are closest to targetW x targetH.
func selectICOEntry(icoBytes []byte, targetW, targetH int) ([]byte, bool) {
	if len(icoBytes) < 6 {
		return nil, false
	}
	if icoBytes[0] != 0 || icoBytes[1] != 0 || icoBytes[2] != 1 || icoBytes[3] != 0 {
		return nil, false
	}
	count := int(binary.LittleEndian.Uint16(icoBytes[4:6]))
	if count <= 0 || len(icoBytes) < 6+count*16 {
		return nil, false
	}
	if targetW <= 0 {
		targetW = 32
	}
	if targetH <= 0 {
		targetH = 32
	}

	bestScore := int(math.MaxInt)
	var bestOff, bestLen uint64
	found := false
	for i := range count {
		entry := icoBytes[6+i*16 : 6+(i+1)*16]
		w := int(entry[0])
		if w == 0 {
			w = 256
		}
		h := int(entry[1])
		if h == 0 {
			h = 256
		}
		bytesInRes := uint64(binary.LittleEndian.Uint32(entry[8:12]))
		imgOff := uint64(binary.LittleEndian.Uint32(entry[12:16]))
		if bytesInRes == 0 || imgOff > uint64(len(icoBytes)) || bytesInRes > uint64(len(icoBytes))-imgOff {
			continue
		}
		dw := w - targetW
		if dw < 0 {
			dw = -dw
		}
		dh := h - targetH
		if dh < 0 {
			dh = -dh
		}
		score := dw + dh
		if !found || score < bestScore {
			found = true
			bestScore = score
			bestOff = imgOff
			bestLen = bytesInRes
		}
	}
	if !found {
		return nil, false
	}
	return icoBytes[bestOff : bestOff+bestLen], true
}

func isSVGResource(res fyne.Resource) bool {
	if strings.HasSuffix(strings.ToLower(res.Name()), ".svg") {
		return true
	}
	content := res.Content()
	if len(content) > 512 {
		content = content[:512]
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(string(content))), "<svg")
}

func fitWithinBounds(w, h, maxDim int) (int, int) {
	if w >= h {
		dstW := maxDim
		dstH := max(int(math.Round(float64(h)*float64(maxDim)/float64(w))), 1)
		return dstW, dstH
	}
	dstH := maxDim
	dstW := max(int(math.Round(float64(w)*float64(maxDim)/float64(h))), 1)
	return dstW, dstH
}

func downscaleBox(src image.Image, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	srcW := sb.Dx()
	srcH := sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))

	for dy := range dstH {
		y0 := sb.Min.Y + (dy*srcH)/dstH
		y1 := sb.Min.Y + ((dy+1)*srcH)/dstH
		if y1 <= y0 {
			y1 = min(y0+1, sb.Max.Y)
		}
		for dx := range dstW {
			x0 := sb.Min.X + (dx*srcW)/dstW
			x1 := sb.Min.X + ((dx+1)*srcW)/dstW
			if x1 <= x0 {
				x1 = min(x0+1, sb.Max.X)
			}

			var sumR, sumG, sumB, sumA, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					r, g, b, a := src.At(sx, sy).RGBA()
					sumR += uint64(r)
					sumG += uint64(g)
					sumB += uint64(b)
					sumA += uint64(a)
					count++
				}
			}
			if count == 0 || sumA == 0 {
				continue
			}
			avgA := sumA / count
			a8 := uint8((avgA*255 + 32767) / 65535)
			r8 := uint8(min((sumR*255+sumA/2)/sumA, 255))
			g8 := uint8(min((sumG*255+sumA/2)/sumA, 255))
			b8 := uint8(min((sumB*255+sumA/2)/sumA, 255))
			dst.SetNRGBA(dx, dy, color.NRGBA{R: r8, G: g8, B: b8, A: a8})
		}
	}
	return dst
}
