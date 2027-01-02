package fyned2d

import (
	"encoding/binary"
	"image/color"
	"math"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/native"
)

func readFloat32LE(t *testing.T, buf []byte, idx int) float32 {
	t.Helper()
	return math.Float32frombits(binary.LittleEndian.Uint32(buf[idx*4 : (idx+1)*4]))
}

func assertNear(t *testing.T, label string, got, want, tol float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > float64(tol) {
		t.Errorf("%s = %v, want %v (tol %v)", label, got, want, tol)
	}
}

func TestIsShadowVisible(t *testing.T) {
	if IsShadowVisible(canvas.Shadow{}) {
		t.Error("zero shadow should not be visible")
	}
	if IsShadowVisible(canvas.Shadow{Color: color.Transparent, BlurRadius: 8}) {
		t.Error("transparent shadow should not be visible")
	}
	if IsShadowVisible(canvas.Shadow{Color: color.NRGBA{R: 0, G: 0, B: 0, A: 0}, BlurRadius: 8}) {
		t.Error("zero-alpha shadow should not be visible")
	}
	if IsShadowVisible(canvas.Shadow{Color: color.NRGBA{A: 128}}) {
		t.Error("drop shadow with zero blur/offset/spread should not be visible")
	}
	if !IsShadowVisible(canvas.Shadow{Color: color.NRGBA{A: 128}, BlurRadius: 4}) {
		t.Error("shadow with blur should be visible")
	}
	if !IsShadowVisible(canvas.Shadow{Color: color.NRGBA{A: 128}, Offset: fyne.NewPos(2, 0)}) {
		t.Error("shadow with offset should be visible")
	}
	if !IsShadowVisible(canvas.Shadow{Color: color.NRGBA{A: 128}, Spread: 1}) {
		t.Error("shadow with spread should be visible")
	}
	if !IsShadowVisible(canvas.Shadow{Color: color.NRGBA{A: 128}, Variant: canvas.BoxShadow}) {
		t.Error("BoxShadow with visible color should be visible")
	}
}

func TestShadowPaddingsDIP(t *testing.T) {
	l, tp, r, b := ShadowPaddingsDIP(canvas.Shadow{})
	if l != 0 || tp != 0 || r != 0 || b != 0 {
		t.Fatalf("empty shadow pads = (%v,%v,%v,%v), want zeros", l, tp, r, b)
	}
	sh := canvas.Shadow{
		Color:      color.NRGBA{A: 100},
		Offset:     fyne.NewPos(3, -2),
		BlurRadius: 8,
		Spread:     1,
	}
	l, tp, r, b = ShadowPaddingsDIP(sh)
	assertNear(t, "left", l, 6, 1e-4)
	assertNear(t, "top", tp, 11, 1e-4)
	assertNear(t, "right", r, 12, 1e-4)
	assertNear(t, "bottom", b, 7, 1e-4)
}

func TestResolveRectangleCorners(t *testing.T) {
	r := &canvas.Rectangle{CornerRadius: 6}
	tr, br, tl, bl, per := ResolveRectangleCorners(r, fyne.NewSize(40, 20))
	if per {
		t.Error("uniform CornerRadius should have hasPerCorner=false")
	}
	assertNear(t, "tr", tr, 6, 1e-4)
	assertNear(t, "br", br, 6, 1e-4)
	assertNear(t, "tl", tl, 6, 1e-4)
	assertNear(t, "bl", bl, 6, 1e-4)

	r2 := &canvas.Rectangle{
		TopLeftCornerRadius:     18,
		TopRightCornerRadius:    0,
		BottomLeftCornerRadius:  0,
		BottomRightCornerRadius: 0,
	}
	tr, br, tl, bl, per = ResolveRectangleCorners(r2, fyne.NewSize(40, 20))
	if !per {
		t.Error("asymmetric corners should have hasPerCorner=true")
	}
	assertNear(t, "tl borrowed", tl, 18, 1e-4)
	assertNear(t, "tr", tr, 0, 1e-4)
	assertNear(t, "br", br, 0, 1e-4)
	assertNear(t, "bl", bl, 0, 1e-4)
}

func TestAspectInsetRect(t *testing.T) {
	pos, sz := AspectInsetRect(fyne.NewPos(10, 20), fyne.NewSize(100, 50), 0)
	if pos != fyne.NewPos(10, 20) || sz != fyne.NewSize(100, 50) {
		t.Fatalf("aspect=0 modified rect: %v %v", pos, sz)
	}
	pos, sz = AspectInsetRect(fyne.NewPos(10, 20), fyne.NewSize(100, 50), 1.0)
	if pos != fyne.NewPos(35, 20) || sz != fyne.NewSize(50, 50) {
		t.Fatalf("wide aspect=1.0 got %v %v, want (35,20) (50,50)", pos, sz)
	}
	pos, sz = AspectInsetRect(fyne.NewPos(10, 20), fyne.NewSize(50, 100), 1.0)
	if pos != fyne.NewPos(10, 45) || sz != fyne.NewSize(50, 50) {
		t.Fatalf("tall aspect=1.0 got %v %v, want (10,45) (50,50)", pos, sz)
	}
}

func TestPackRoundRectAndEllipseSDF(t *testing.T) {
	sh := canvas.Shadow{
		Color:      color.NRGBA{R: 0, G: 0, B: 0, A: 128},
		BlurRadius: 8,
		Offset:     fyne.NewPos(0, 2),
		Spread:     1,
		Variant:    canvas.DropShadow,
	}
	fill := native.Color{R: 1, G: 0.5, B: 0.25, A: 1}
	stroke := native.Color{R: 0, G: 0, B: 1, A: 1}

	cbuf, l, tp, r, b := PackRoundRectSDF(fyne.NewPos(10, 20), fyne.NewSize(100, 40), 1.5, 5, 6, 7, 8, 2, fill, stroke, sh)
	if len(cbuf) != roundRectSDFCBufSize {
		t.Fatalf("round rect cbuf len = %d, want %d", len(cbuf), roundRectSDFCBufSize)
	}
	assertNear(t, "centerX", readFloat32LE(t, cbuf, 0), 90, 1e-4)
	assertNear(t, "centerY", readFloat32LE(t, cbuf, 1), 60, 1e-4)
	assertNear(t, "halfW", readFloat32LE(t, cbuf, 2), 73.5, 1e-4)
	assertNear(t, "halfH", readFloat32LE(t, cbuf, 3), 28.5, 1e-4)
	assertNear(t, "radiusTR", readFloat32LE(t, cbuf, 4), 7.5, 1e-4)
	assertNear(t, "radiusBR", readFloat32LE(t, cbuf, 5), 9.0, 1e-4)
	assertNear(t, "radiusTL", readFloat32LE(t, cbuf, 6), 10.5, 1e-4)
	assertNear(t, "radiusBL", readFloat32LE(t, cbuf, 7), 12.0, 1e-4)
	assertNear(t, "strokeWidthHalf", readFloat32LE(t, cbuf, 8), 1.5, 1e-4)
	assertNear(t, "edgeSoftness", readFloat32LE(t, cbuf, 9), 0.75, 1e-4)
	assertNear(t, "shadowBlur", readFloat32LE(t, cbuf, 10), 12, 1e-4)
	assertNear(t, "shadowSpread", readFloat32LE(t, cbuf, 11), 1.5, 1e-4)
	assertNear(t, "shadowOffY", readFloat32LE(t, cbuf, 25), 3, 1e-4)
	assertNear(t, "addShadow", readFloat32LE(t, cbuf, 26), 1, 1e-4)
	if l >= 15 || tp >= 30 || r <= 165 || b <= 90 {
		t.Errorf("expected expanded output rect around (15,30)-(165,90), got (%d,%d)-(%d,%d)", l, tp, r, b)
	}

	ecbuf, el, et, er, eb := PackEllipseSDF(fyne.NewPos(10, 20), fyne.NewSize(80, 40), 2.0, 2, fill, stroke, sh)
	if len(ecbuf) != ellipseSDFCBufSize {
		t.Fatalf("ellipse cbuf len = %d, want %d", len(ecbuf), ellipseSDFCBufSize)
	}
	assertNear(t, "ellipse centerX", readFloat32LE(t, ecbuf, 0), 100, 1e-4)
	assertNear(t, "ellipse centerY", readFloat32LE(t, ecbuf, 1), 80, 1e-4)
	assertNear(t, "ellipse rx", readFloat32LE(t, ecbuf, 2), 80, 1e-4)
	assertNear(t, "ellipse ry", readFloat32LE(t, ecbuf, 3), 40, 1e-4)
	assertNear(t, "ellipse stroke", readFloat32LE(t, ecbuf, 4), 4, 1e-4)
	if el >= 20 || et >= 40 || er <= 180 || eb <= 120 {
		t.Errorf("expected expanded ellipse rect around (20,40)-(180,120), got (%d,%d)-(%d,%d)", el, et, er, eb)
	}
}

func TestComputeBlurCopyRectPxAndStdDev(t *testing.T) {
	x, y, w, h, ok := ComputeBlurCopyRectPx(fyne.NewPos(-10, 10), fyne.NewSize(100, 50), 2.0, 150, 100)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if x != 0 || y != 20 || w != 150 || h != 80 {
		t.Errorf("got (%d,%d,%d,%d), want (0,20,150,80)", x, y, w, h)
	}
	if _, _, _, _, ok := ComputeBlurCopyRectPx(fyne.NewPos(200, 0), fyne.NewSize(50, 50), 1.0, 150, 100); ok {
		t.Error("out-of-bounds rect should return ok=false")
	}
	if got := BlurStdDevPx(0, 1.0); got != 0 {
		t.Errorf("BlurStdDevPx(0) = %v, want 0", got)
	}
	assertNear(t, "stddev 1.5@1x", BlurStdDevPx(1.5, 1.0), float32(math.Sqrt(3.0)), 1e-4)
	assertNear(t, "stddev 1.5@2x", BlurStdDevPx(1.5, 2.0), float32(math.Sqrt(6.0)), 1e-4)
	assertNear(t, "stddev clamp 100@1x", BlurStdDevPx(100, 1.0), float32(math.Sqrt(100.0)), 1e-4)
	assertNear(t, "stddev 25@2x at 50px cap", BlurStdDevPx(25, 2.0), 10.0, 1e-4)
	assertNear(t, "stddev 50@2x above 50px cap", BlurStdDevPx(50, 2.0), 20.0, 1e-4)
}

type stubTranspiler struct{}

func (stubTranspiler) TranspileGLSL(name string, _ []byte) (TranspiledShader, error) {
	return TranspiledShader{HLSL: name, EntryPoint: "main"}, nil
}

func TestShaderTranspilerHook(t *testing.T) {
	t.Cleanup(func() { SetShaderTranspiler(nil) })
	SetShaderTranspiler(stubTranspiler{})
	got := GetShaderTranspiler()
	if got == nil {
		t.Fatal("expected registered transpiler")
	}
	out, err := got.TranspileGLSL("test", nil)
	if err != nil || out.HLSL != "test" {
		t.Fatalf("unexpected transpile result: %+v, err=%v", out, err)
	}
	SetShaderTranspiler(nil)
	if GetShaderTranspiler() != nil {
		t.Fatal("expected nil transpiler after reset")
	}
}
