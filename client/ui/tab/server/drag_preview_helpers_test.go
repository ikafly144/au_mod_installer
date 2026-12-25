package server

import (
	"image"
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestComputeCropRect(t *testing.T) {
	tests := []struct {
		name       string
		canvasSize fyne.Size
		imgBounds  image.Rectangle
		objPos     fyne.Position
		objSize    fyne.Size
		want       image.Rectangle
	}{
		{
			name:       "100 percent scale",
			canvasSize: fyne.NewSize(800, 600),
			imgBounds:  image.Rect(0, 0, 800, 600),
			objPos:     fyne.NewPos(20, 100),
			objSize:    fyne.NewSize(760, 64),
			want:       image.Rect(20, 100, 780, 164),
		},
		{
			name:       "150 percent DPI scale",
			canvasSize: fyne.NewSize(800, 600),
			imgBounds:  image.Rect(0, 0, 1200, 900),
			objPos:     fyne.NewPos(10, 40),
			objSize:    fyne.NewSize(200, 50),
			want:       image.Rect(15, 60, 315, 135),
		},
		{
			name:       "125 percent DPI scale clamped to bounds",
			canvasSize: fyne.NewSize(400, 300),
			imgBounds:  image.Rect(0, 0, 500, 375),
			objPos:     fyne.NewPos(-10, 280),
			objSize:    fyne.NewSize(420, 50),
			want:       image.Rect(0, 350, 500, 375),
		},
		{
			name:       "invalid zero canvas size",
			canvasSize: fyne.NewSize(0, 600),
			imgBounds:  image.Rect(0, 0, 800, 600),
			objPos:     fyne.NewPos(10, 10),
			objSize:    fyne.NewSize(100, 50),
			want:       image.Rectangle{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeCropRect(tc.canvasSize, tc.imgBounds, tc.objPos, tc.objSize)
			if got != tc.want {
				t.Fatalf("computeCropRect() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCropAndFadeImage(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 100, G: 150, B: 200, A: 200})
		}
	}

	dst := cropAndFadeImage(src, image.Rect(2, 3, 6, 8), 0.5)
	if dst == nil {
		t.Fatal("cropAndFadeImage() returned nil")
	}
	if dst.Bounds() != image.Rect(0, 0, 4, 5) {
		t.Fatalf("dst.Bounds() = %v, want (0,0)-(4,5)", dst.Bounds())
	}
	px := dst.NRGBAAt(0, 0)
	want := color.NRGBA{R: 100, G: 150, B: 200, A: 100}
	if px != want {
		t.Fatalf("dst pixel = %v, want %v", px, want)
	}

	if got := cropAndFadeImage(nil, image.Rect(0, 0, 2, 2), 0.5); got != nil {
		t.Fatalf("cropAndFadeImage(nil) = %v, want nil", got)
	}
	if got := cropAndFadeImage(src, image.Rect(20, 20, 30, 30), 0.5); got != nil {
		t.Fatalf("cropAndFadeImage(out-of-bounds) = %v, want nil", got)
	}
}

func TestFindInsertionSlot(t *testing.T) {
	// Unsorted visible rows representing scrolled indices 2, 3, 4.
	rows := []rowVerticalBounds{
		{Index: 4, Top: 220, Height: 60},
		{Index: 2, Top: 100, Height: 60},
		{Index: 3, Top: 160, Height: 60},
	}

	tests := []struct {
		name     string
		pointerY float32
		wantSlot int
		wantY    float32
		wantOK   bool
	}{
		{name: "above first visible midpoint", pointerY: 110, wantSlot: 2, wantY: 100, wantOK: true},
		{name: "between row 2 and row 3", pointerY: 150, wantSlot: 3, wantY: 160, wantOK: true},
		{name: "before row 4 midpoint", pointerY: 240, wantSlot: 4, wantY: 220, wantOK: true},
		{name: "below last visible midpoint", pointerY: 260, wantSlot: 5, wantY: 280, wantOK: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			slot, lineY, ok := findInsertionSlot(tc.pointerY, rows, 6)
			if ok != tc.wantOK || slot != tc.wantSlot || lineY != tc.wantY {
				t.Fatalf("findInsertionSlot(%v) = (%d, %v, %v), want (%d, %v, %v)",
					tc.pointerY, slot, lineY, ok, tc.wantSlot, tc.wantY, tc.wantOK)
			}
		})
	}

	if _, _, ok := findInsertionSlot(100, nil, 3); ok {
		t.Fatal("expected ok=false for empty rows")
	}
}

func TestComputeDropDestination(t *testing.T) {
	tests := []struct {
		name      string
		from      int
		slot      int
		count     int
		wantTo    int
		wantMoved bool
	}{
		{name: "same slot is no-op", from: 1, slot: 1, count: 4, wantTo: 1, wantMoved: false},
		{name: "immediately after is no-op", from: 1, slot: 2, count: 4, wantTo: 1, wantMoved: false},
		{name: "move up to top", from: 2, slot: 0, count: 4, wantTo: 0, wantMoved: true},
		{name: "move down by one", from: 1, slot: 3, count: 4, wantTo: 2, wantMoved: true},
		{name: "move down to end", from: 0, slot: 4, count: 4, wantTo: 3, wantMoved: true},
		{name: "single item list", from: 0, slot: 1, count: 1, wantTo: 0, wantMoved: false},
		{name: "invalid slot", from: 1, slot: 5, count: 4, wantTo: 1, wantMoved: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			to, moved := computeDropDestination(tc.from, tc.slot, tc.count)
			if to != tc.wantTo || moved != tc.wantMoved {
				t.Fatalf("computeDropDestination(%d, %d, %d) = (%d, %v), want (%d, %v)",
					tc.from, tc.slot, tc.count, to, moved, tc.wantTo, tc.wantMoved)
			}
		})
	}
}

func TestClampFloat32(t *testing.T) {
	if got := clampFloat32(5, 10, 20); got != 10 {
		t.Fatalf("clampFloat32(5,10,20) = %v, want 10", got)
	}
	if got := clampFloat32(25, 10, 20); got != 20 {
		t.Fatalf("clampFloat32(25,10,20) = %v, want 20", got)
	}
	if got := clampFloat32(15, 10, 20); got != 15 {
		t.Fatalf("clampFloat32(15,10,20) = %v, want 15", got)
	}
	if got := clampFloat32(15, 20, 10); got != 15 {
		t.Fatalf("clampFloat32(15,20,10) = %v, want 15", got)
	}
}

func TestRemoveOverlayPreservingAbove(t *testing.T) {
	app := test.NewTempApp(t)
	w := app.NewWindow("test")
	w.Resize(fyne.NewSize(800, 600))

	previewObj := widget.NewLabel("preview")
	topObj := widget.NewLabel("top-dialog")
	wantPos := fyne.NewPos(140, 80)
	wantSize := fyne.NewSize(300, 160)

	overlays := w.Canvas().Overlays()
	overlays.Add(previewObj)
	overlays.Add(topObj)
	topObj.Move(wantPos)
	topObj.Resize(wantSize)

	removeOverlayPreservingAbove(overlays, previewObj)

	list := overlays.List()
	if len(list) != 1 || list[0] != topObj {
		t.Fatalf("expected only topObj to remain, got %d overlays", len(list))
	}
	if list[0].Position() != wantPos || list[0].Size() != wantSize {
		t.Fatalf("topObj geometry = (pos=%v, size=%v), want (pos=%v, size=%v)",
			list[0].Position(), list[0].Size(), wantPos, wantSize)
	}
}
