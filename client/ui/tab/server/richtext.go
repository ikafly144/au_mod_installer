package server

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/pkg/unityrichtext"
)

type textSegment struct {
	text      string
	style     fyne.TextStyle
	col       color.Color
	sizeScale float32
	sizeAbs   float32
}

func (s *textSegment) Inline() bool { return true }

func (s *textSegment) Textual() string { return s.text }

func (s *textSegment) resolvedTextSize() float32 {
	if s.sizeAbs > 0 {
		return s.sizeAbs
	}
	if s.sizeScale > 0 {
		return theme.TextSize() * s.sizeScale
	}
	return theme.TextSize()
}

func (s *textSegment) Visual() fyne.CanvasObject {
	col := s.col
	if col == nil {
		col = theme.Color(theme.ColorNameForeground)
	}
	obj := canvas.NewText(s.text, col)
	obj.Alignment = fyne.TextAlignLeading
	obj.TextStyle = s.style
	obj.TextSize = s.resolvedTextSize()
	return obj
}

func (s *textSegment) Update(o fyne.CanvasObject) {
	obj := o.(*canvas.Text)
	obj.Text = s.text
	if s.col == nil {
		obj.Color = theme.Color(theme.ColorNameForeground)
	} else {
		obj.Color = s.col
	}
	obj.Alignment = fyne.TextAlignLeading
	obj.TextStyle = s.style
	obj.TextSize = s.resolvedTextSize()
	obj.Refresh()
}

func (s *textSegment) Select(_, _ fyne.Position) {}

func (s *textSegment) SelectedText() string { return "" }

func (s *textSegment) Unselect() {}

func toFyneSegments(spans []unityrichtext.Span) []widget.RichTextSegment {
	if len(spans) == 0 {
		return []widget.RichTextSegment{&textSegment{text: ""}}
	}
	segments := make([]widget.RichTextSegment, len(spans))
	for i, sp := range spans {
		segments[i] = &textSegment{
			text:      sp.Text,
			style:     fyne.TextStyle{Bold: sp.Bold, Italic: sp.Italic, Underline: sp.Underline},
			col:       sp.Color,
			sizeScale: sp.SizeScale,
			sizeAbs:   sp.SizeAbs,
		}
	}
	return segments
}
