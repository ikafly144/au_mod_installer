package native

import (
	"image"
	"image/color"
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

func approxColor(a, b Color, eps float32) bool {
	diff := func(x, y float32) bool { return math.Abs(float64(x-y)) <= float64(eps) }
	return diff(a.R, b.R) && diff(a.G, b.G) && diff(a.B, b.B) && diff(a.A, b.A)
}

func TestColorFromGo(t *testing.T) {
	cases := []struct {
		name string
		in   color.Color
		want Color
	}{
		{"nil", nil, Color{}},
		{"transparent", color.Transparent, Color{}},
		{"opaque NRGBA", color.NRGBA{R: 255, G: 128, B: 0, A: 255}, Color{R: 1.0, G: 128.0 / 255.0, B: 0, A: 1.0}},
		{"semi NRGBA", color.NRGBA{R: 255, G: 0, B: 128, A: 128}, Color{R: 1.0, G: 0, B: 128.0 / 255.0, A: 128.0 / 255.0}},
		{"zero RGBA", color.RGBA{R: 10, G: 20, B: 30, A: 0}, Color{}},
		{"opaque RGBA", color.RGBA{R: 51, G: 102, B: 204, A: 255}, Color{R: 51.0 / 255.0, G: 102.0 / 255.0, B: 204.0 / 255.0, A: 1.0}},
		{"premul RGBA", color.RGBA{R: 128, G: 64, B: 200, A: 128}, Color{R: 1.0, G: 0.5, B: 1.0, A: 128.0 / 255.0}},
		{"NRGBA64", color.NRGBA64{R: 65535, G: 32768, B: 0, A: 32768}, Color{R: 1.0, G: 0.5, B: 0, A: 0.5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ColorFromGo(tc.in)
			if !approxColor(got, tc.want, 0.01) {
				t.Errorf("ColorFromGo(%#v): got %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestImageToPremulBGRA(t *testing.T) {
	t.Run("NRGBA sub-image and roundtrip", func(t *testing.T) {
		full := image.NewNRGBA(image.Rect(0, 0, 3, 2))
		full.SetNRGBA(1, 1, color.NRGBA{R: 255, G: 128, B: 0, A: 128})
		full.SetNRGBA(2, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
		sub := full.SubImage(image.Rect(1, 1, 3, 2)).(*image.NRGBA)

		bgra, w, h, err := ImageToPremulBGRA(sub)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w != 2 || h != 1 {
			t.Fatalf("got %dx%d, want 2x1", w, h)
		}
		// Pixel (0,0) = NRGBA(255,128,0,128) -> premul BGRA(0, 64, 128, 128)
		want0 := [4]byte{0, 64, 128, 128}
		got0 := [4]byte{bgra[0], bgra[1], bgra[2], bgra[3]}
		if got0 != want0 {
			t.Errorf("pixel 0: got %v, want %v", got0, want0)
		}
		// Pixel (1,0) = opaque NRGBA(10,20,30,255) -> BGRA(30,20,10,255)
		want1 := [4]byte{30, 20, 10, 255}
		got1 := [4]byte{bgra[4], bgra[5], bgra[6], bgra[7]}
		if got1 != want1 {
			t.Errorf("pixel 1: got %v, want %v", got1, want1)
		}

		rt, err := PremulBGRAToNRGBA(bgra, w, h)
		if err != nil {
			t.Fatalf("roundtrip error: %v", err)
		}
		if got := rt.NRGBAAt(1, 0); got != (color.NRGBA{R: 10, G: 20, B: 30, A: 255}) {
			t.Errorf("roundtrip pixel 1: got %+v", got)
		}
		c0 := rt.NRGBAAt(0, 0)
		if c0.R != 255 || c0.A != 128 || c0.B != 0 || math.Abs(float64(c0.G)-128) > 1 {
			t.Errorf("roundtrip pixel 0: got %+v", c0)
		}
	})

	t.Run("RGBA channel swap", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, color.RGBA{R: 120, G: 60, B: 30, A: 128})
		bgra, w, h, err := ImageToPremulBGRA(img)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w != 1 || h != 1 {
			t.Fatalf("got %dx%d, want 1x1", w, h)
		}
		want := [4]byte{30, 60, 120, 128}
		got := [4]byte{bgra[0], bgra[1], bgra[2], bgra[3]}
		if got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("generic fallback Gray", func(t *testing.T) {
		img := image.NewGray(image.Rect(0, 0, 1, 1))
		img.SetGray(0, 0, color.Gray{Y: 200})
		bgra, w, h, err := ImageToPremulBGRA(img)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if w != 1 || h != 1 {
			t.Fatalf("got %dx%d, want 1x1", w, h)
		}
		want := [4]byte{200, 200, 200, 255}
		got := [4]byte{bgra[0], bgra[1], bgra[2], bgra[3]}
		if got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("errors", func(t *testing.T) {
		if _, _, _, err := ImageToPremulBGRA(nil); err == nil {
			t.Error("expected error for nil image")
		}
		if _, _, _, err := ImageToPremulBGRA(image.NewNRGBA(image.Rectangle{})); err == nil {
			t.Error("expected error for empty image")
		}
	})
}
