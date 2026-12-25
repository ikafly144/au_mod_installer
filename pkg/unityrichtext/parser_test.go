package unityrichtext

import (
	"image/color"
	"reflect"
	"testing"
)

func TestParse_BasicAndEmpty(t *testing.T) {
	if got := Parse(""); got != nil {
		t.Fatalf("Parse(\"\") = %#v, want nil", got)
	}
	if got := Parse("<b></b>"); got != nil {
		t.Fatalf("Parse(\"<b></b>\") = %#v, want nil", got)
	}

	got := Parse("カスタム サーバー")
	want := []Span{{Text: "カスタム サーバー", SizeScale: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() = %#v, want %#v", got, want)
	}
}

func TestParse_StylesAndNesting(t *testing.T) {
	got := Parse("a<b>b<i>c<u>d</u>e</i>f</b>g")
	want := []Span{
		{Text: "a", SizeScale: 1},
		{Text: "b", Bold: true, SizeScale: 1},
		{Text: "c", Bold: true, Italic: true, SizeScale: 1},
		{Text: "d", Bold: true, Italic: true, Underline: true, SizeScale: 1},
		{Text: "e", Bold: true, Italic: true, SizeScale: 1},
		{Text: "f", Bold: true, SizeScale: 1},
		{Text: "g", SizeScale: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestParse_Colors(t *testing.T) {
	got := Parse(`<color=red>r</color><color="#112233">h6</color><color='#11223380'>h8</color><#00FF00>short</#><color=notacolor>inv</color>`)
	want := []Span{
		{Text: "r", Color: color.NRGBA{R: 255, G: 0, B: 0, A: 255}, SizeScale: 1},
		{Text: "h6", Color: color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 255}, SizeScale: 1},
		{Text: "h8", Color: color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x80}, SizeScale: 1},
		{Text: "short", Color: color.NRGBA{R: 0, G: 255, B: 0, A: 255}, SizeScale: 1},
		{Text: "inv", SizeScale: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestParse_Size(t *testing.T) {
	got := Parse(`<size=150%>pct</size><size=2>rel</size><size=10>ten</size><size=10.5>abs10</size><size=20>abs<size=120%>nested</size>back</size><size=-5>bad</size>`)
	want := []Span{
		{Text: "pct", SizeScale: 1.5},
		{Text: "rel", SizeScale: 2},
		{Text: "ten", SizeScale: 10},
		{Text: "abs10", SizeAbs: 10.5},
		{Text: "abs", SizeAbs: 20},
		{Text: "nested", SizeScale: 1.2},
		{Text: "back", SizeAbs: 20},
		{Text: "bad", SizeScale: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestParse_CaseTransformsAndLineBreaks(t *testing.T) {
	got := Parse(`<uppercase>ab<lowercase>CD</lowercase>ef</uppercase><br><allcaps>gh</allcaps><br/><smallcaps>IJ</smallcaps>`)
	want := []Span{
		{Text: "AB", SizeScale: 1},
		{Text: "cd", SizeScale: 1},
		{Text: "EF", SizeScale: 1},
		{Text: "\n"},
		{Text: "GH", SizeScale: 1},
		{Text: "\n"},
		{Text: "ij", SizeScale: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestParse_MalformedAndUnsupportedTags(t *testing.T) {
	got := Parse(`</b>x<b>unclosed<unknown>y<>z<dangling`)
	want := []Span{
		{Text: "x", SizeScale: 1},
		{Text: "unclosed", Bold: true, SizeScale: 1},
		{Text: "y<>z<dangling", Bold: true, SizeScale: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse() =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestPlainText(t *testing.T) {
	input := `<b><color=#FF0000>Mod</color></b> of <uppercase>us</uppercase><br/>JP`
	if got, want := PlainText(input), "Mod of US\nJP"; got != want {
		t.Fatalf("PlainText() = %q, want %q", got, want)
	}
	if got := PlainText(""); got != "" {
		t.Fatalf("PlainText(\"\") = %q, want empty", got)
	}
}
