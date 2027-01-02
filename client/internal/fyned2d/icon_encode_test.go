package fyned2d

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"fyne.io/fyne/v2"
)

func makeSolidPNGResource(t *testing.T, name string, w, h int, c color.NRGBA) fyne.Resource {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return fyne.NewStaticResource(name, buf.Bytes())
}

func assertValidICO(t *testing.T, icoBytes []byte, wantW, wantH byte) {
	t.Helper()
	if len(icoBytes) < 22 {
		t.Fatalf("ICO too short: %d bytes", len(icoBytes))
	}
	if icoBytes[0] != 0 || icoBytes[1] != 0 || icoBytes[2] != 1 || icoBytes[3] != 0 {
		t.Fatalf("unexpected ICO header: %v", icoBytes[:4])
	}
	if icoBytes[6] != wantW || icoBytes[7] != wantH {
		t.Fatalf("unexpected ICO dimensions: got %dx%d, want %dx%d", icoBytes[6], icoBytes[7], wantW, wantH)
	}
}

func TestEncodeTrayIconICOSmallPNG(t *testing.T) {
	res := makeSolidPNGResource(t, "icon.png", 32, 32, color.NRGBA{R: 0x33, G: 0x88, B: 0xFF, A: 0xFF})
	got, err := EncodeTrayIconICO(res)
	if err != nil {
		t.Fatalf("EncodeTrayIconICO failed: %v", err)
	}
	assertValidICO(t, got, 32, 32)
}

func TestEncodeTrayIconICOOversizedPNG(t *testing.T) {
	res := makeSolidPNGResource(t, "big.png", 512, 512, color.NRGBA{R: 0xAA, G: 0x44, B: 0x22, A: 0xFF})
	got, err := EncodeTrayIconICO(res)
	if err != nil {
		t.Fatalf("EncodeTrayIconICO failed: %v", err)
	}
	assertValidICO(t, got, trayIconMaxDim, trayIconMaxDim)
}

func TestEncodeTrayIconICOPassthrough(t *testing.T) {
	orig := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10, 0x00, 0x00}
	res := fyne.NewStaticResource("app.ico", orig)
	got, err := EncodeTrayIconICO(res)
	if err != nil {
		t.Fatalf("EncodeTrayIconICO failed: %v", err)
	}
	if !bytes.Equal(got, orig) {
		t.Fatalf("expected ICO passthrough bytes to match original")
	}
	got[0] = 0xFF
	if orig[0] != 0x00 {
		t.Fatalf("expected returned slice to be an independent copy")
	}
}

func TestEncodeTrayIconICOInvalidInputs(t *testing.T) {
	cases := []struct {
		name string
		res  fyne.Resource
	}{
		{name: "nil", res: nil},
		{name: "empty", res: fyne.NewStaticResource("empty.png", nil)},
		{name: "corrupt", res: fyne.NewStaticResource("bad.png", []byte("not an image"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := EncodeTrayIconICO(tc.res); err == nil {
				t.Fatalf("expected error for %s input", tc.name)
			}
		})
	}
}
