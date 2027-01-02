package fyned2d

import (
	"bytes"
	"encoding/binary"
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

func TestSelectICOEntry(t *testing.T) {
	payload16 := []byte("ICON16")
	payload32 := []byte("ICON32DATA")
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 1, 0, 2, 0})

	off16 := uint32(6 + 2*16)
	off32 := off16 + uint32(len(payload16))

	writeEntry := func(w, h byte, size, off uint32) {
		e := make([]byte, 16)
		e[0] = w
		e[1] = h
		binary.LittleEndian.PutUint32(e[8:12], size)
		binary.LittleEndian.PutUint32(e[12:16], off)
		buf.Write(e)
	}
	writeEntry(16, 16, uint32(len(payload16)), off16)
	writeEntry(32, 32, uint32(len(payload32)), off32)
	buf.Write(payload16)
	buf.Write(payload32)

	got16, ok := selectICOEntry(buf.Bytes(), 16, 16)
	if !ok || !bytes.Equal(got16, payload16) {
		t.Fatalf("selectICOEntry(16,16) = (%q, %v), want (%q, true)", got16, ok, payload16)
	}
	got32, ok := selectICOEntry(buf.Bytes(), 32, 32)
	if !ok || !bytes.Equal(got32, payload32) {
		t.Fatalf("selectICOEntry(32,32) = (%q, %v), want (%q, true)", got32, ok, payload32)
	}
	if _, ok := selectICOEntry([]byte{0, 0, 1, 0}, 32, 32); ok {
		t.Fatal("expected truncated ICO to return ok=false")
	}
}
