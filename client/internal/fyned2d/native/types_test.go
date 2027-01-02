package native

import (
	"math"
	"testing"
)

func TestPremulBGRAToNRGBA(t *testing.T) {
	// 2x2 test image:
	// (0,0): opaque red   -> BGRA(0, 0, 255, 255)
	// (1,0): 50% blue     -> premul BGRA(128, 0, 0, 128) -> NRGBA(0, 0, 255, 128)
	// (0,1): transparent  -> premul BGRA(50, 50, 50, 0) -> NRGBA(0, 0, 0, 0)
	// (1,1): clamped over -> premul BGRA(200, 100, 50, 100) -> NRGBA(128, 255, 255, 100)
	bgra := []byte{
		0, 0, 255, 255,
		128, 0, 0, 128,
		50, 50, 50, 0,
		200, 100, 50, 100,
	}

	img, err := PremulBGRAToNRGBA(bgra, 2, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cases := []struct {
		x, y int
		want [4]uint8
	}{
		{0, 0, [4]uint8{255, 0, 0, 255}},
		{1, 0, [4]uint8{0, 0, 255, 128}},
		{0, 1, [4]uint8{0, 0, 0, 0}},
		{1, 1, [4]uint8{128, 255, 255, 100}},
	}
	for _, tc := range cases {
		c := img.NRGBAAt(tc.x, tc.y)
		got := [4]uint8{c.R, c.G, c.B, c.A}
		if got != tc.want {
			t.Errorf("pixel (%d,%d): got %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestPremulBGRAToNRGBAErrors(t *testing.T) {
	if _, err := PremulBGRAToNRGBA(nil, 0, 1); err == nil {
		t.Error("expected error for zero width")
	}
	if _, err := PremulBGRAToNRGBA(make([]byte, 3), 1, 1); err == nil {
		t.Error("expected error for short buffer")
	}
}

func TestDPIConversions(t *testing.T) {
	cases := []struct {
		dpi float32
		dip float32
		px  uint32
	}{
		{96, 100, 100},
		{144, 100, 150},
		{192, 100, 200},
		{0, 40, 40}, // fallback to 96 DPI
	}
	for _, tc := range cases {
		gotPx := DIPToPixels(tc.dip, tc.dpi)
		if gotPx != tc.px {
			t.Errorf("DIPToPixels(%v, %v): got %d, want %d", tc.dip, tc.dpi, gotPx, tc.px)
		}
		gotDIP := PixelsToDIP(tc.px, tc.dpi)
		if math.Abs(float64(gotDIP-tc.dip)) > 0.01 {
			t.Errorf("PixelsToDIP(%d, %v): got %v, want %v", tc.px, tc.dpi, gotDIP, tc.dip)
		}
	}
}
