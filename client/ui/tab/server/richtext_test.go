package server

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"github.com/ikafly144/au_mod_installer/v2/pkg/unityrichtext"
)

func TestToFyneSegments_Empty(t *testing.T) {
	test.NewTempApp(t)

	segs := toFyneSegments(nil)
	if len(segs) != 1 || segs[0].Textual() != "" {
		t.Fatalf("toFyneSegments(nil) = %#v, want single empty segment", segs)
	}
	obj := segs[0].Visual().(*canvas.Text)
	if obj.TextSize != theme.TextSize() {
		t.Fatalf("default TextSize = %v, want %v", obj.TextSize, theme.TextSize())
	}
}

func TestToFyneSegments_VisualAndUpdate(t *testing.T) {
	test.NewTempApp(t)

	red := color.NRGBA{R: 255, G: 0, B: 0, A: 255}
	segs := toFyneSegments([]unityrichtext.Span{
		{Text: "scaled", Bold: true, Italic: true, Underline: true, Color: red, SizeScale: 1.5},
		{Text: "abs", SizeAbs: 22},
		{Text: "default"},
	})
	if len(segs) != 3 {
		t.Fatalf("len(segs) = %d, want 3", len(segs))
	}

	txt := segs[0].Visual().(*canvas.Text)
	if txt.Text != "scaled" {
		t.Fatalf("Text = %q, want %q", txt.Text, "scaled")
	}
	wantStyle := fyne.TextStyle{Bold: true, Italic: true, Underline: true}
	if txt.TextStyle != wantStyle {
		t.Fatalf("TextStyle = %+v, want %+v", txt.TextStyle, wantStyle)
	}
	if txt.Color != red {
		t.Fatalf("Color = %#v, want %#v", txt.Color, red)
	}
	if want := theme.TextSize() * 1.5; txt.TextSize != want {
		t.Fatalf("scaled TextSize = %v, want %v", txt.TextSize, want)
	}

	segs[1].Update(txt)
	if txt.Text != "abs" || txt.TextSize != 22 {
		t.Fatalf("after Update(abs): text=%q size=%v, want abs / 22", txt.Text, txt.TextSize)
	}
	if txt.Color != theme.Color(theme.ColorNameForeground) {
		t.Fatalf("after Update(abs): Color = %#v, want theme foreground", txt.Color)
	}

	segs[2].Update(txt)
	if txt.Text != "default" || txt.TextSize != theme.TextSize() {
		t.Fatalf("after Update(default): text=%q size=%v, want default / %v", txt.Text, txt.TextSize, theme.TextSize())
	}

	app := fyne.CurrentApp()
	updatedTextSize := theme.TextSize() + 6
	app.Settings().SetTheme(&fixedTextSizeTheme{Theme: theme.DefaultTheme(), textSize: updatedTextSize})

	segs[0].Update(txt)
	if want := updatedTextSize * 1.5; txt.TextSize != want {
		t.Fatalf("after theme change Update(scaled): TextSize = %v, want %v", txt.TextSize, want)
	}
	segs[1].Update(txt)
	if txt.TextSize != 22 {
		t.Fatalf("after theme change Update(abs): TextSize = %v, want 22", txt.TextSize)
	}
}

type fixedTextSizeTheme struct {
	fyne.Theme
	textSize float32
}

func (t *fixedTextSizeTheme) Size(name fyne.ThemeSizeName) float32 {
	if name == theme.SizeNameText {
		return t.textSize
	}
	return t.Theme.Size(name)
}
