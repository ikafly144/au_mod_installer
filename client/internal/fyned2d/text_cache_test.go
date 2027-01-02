package fyned2d

import (
	"slices"
	"testing"

	"fyne.io/fyne/v2"
)

func TestLRUCacheEvictionAndPromotion(t *testing.T) {
	var evicted []string
	c := NewLRUCache[string, string](2, func(v string) {
		evicted = append(evicted, v)
	})

	c.Put("a", "va")
	c.Put("b", "vb")
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", c.Len())
	}

	// Promote "a" so "b" becomes least recently used.
	if got, ok := c.Get("a"); !ok || got != "va" {
		t.Fatalf("Get(a) = (%q, %v), want (va, true)", got, ok)
	}

	c.Put("c", "vc")
	if _, ok := c.Get("b"); ok {
		t.Fatalf("expected b to be evicted")
	}
	if !slices.Equal(evicted, []string{"vb"}) {
		t.Fatalf("evicted = %v, want [vb]", evicted)
	}

	// Replacing an existing key invokes onEvict on the previous value.
	c.Put("a", "va2")
	if !slices.Equal(evicted, []string{"vb", "va"}) {
		t.Fatalf("evicted after replace = %v, want [vb va]", evicted)
	}

	c.Clear()
	if c.Len() != 0 {
		t.Fatalf("Len() after Clear = %d, want 0", c.Len())
	}
	if len(evicted) != 4 {
		t.Fatalf("expected all 4 replaced/evicted/cleared entries, got %v", evicted)
	}
}

func TestNormalizeSingleLineText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"hello", "hello"},
		{"a\nb", "a\uFFFDb"},
		{"a\r\nb\r", "a\uFFFDb"},
		{"日本語テスト", "日本語テスト"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeSingleLineText(tc.in); got != tc.want {
			t.Fatalf("NormalizeSingleLineText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveSystemFontFamily(t *testing.T) {
	cases := []struct {
		style fyne.TextStyle
		want  string
	}{
		{fyne.TextStyle{}, "Segoe UI"},
		{fyne.TextStyle{Bold: true, Italic: true}, "Segoe UI"},
		{fyne.TextStyle{Monospace: true}, "Consolas"},
		{fyne.TextStyle{Symbol: true}, "Segoe UI Symbol"},
	}
	for _, tc := range cases {
		if got := ResolveSystemFontFamily(tc.style); got != tc.want {
			t.Fatalf("ResolveSystemFontFamily(%+v) = %q, want %q", tc.style, got, tc.want)
		}
	}
}

func TestComputeTextDrawOrigin(t *testing.T) {
	pos := fyne.NewPos(10, 20)
	box := fyne.NewSize(100, 40)
	measured := fyne.NewSize(40, 16)

	x, y := ComputeTextDrawOrigin(pos, box, measured, fyne.TextAlignLeading)
	if x != 10 || y != 32 {
		t.Fatalf("leading = (%v, %v), want (10, 32)", x, y)
	}

	x, y = ComputeTextDrawOrigin(pos, box, measured, fyne.TextAlignCenter)
	if x != 40 || y != 32 {
		t.Fatalf("center = (%v, %v), want (40, 32)", x, y)
	}

	x, y = ComputeTextDrawOrigin(pos, box, measured, fyne.TextAlignTrailing)
	if x != 70 || y != 32 {
		t.Fatalf("trailing = (%v, %v), want (70, 32)", x, y)
	}

	// Do not shift upward when box height is smaller than or equal to measured height.
	x, y = ComputeTextDrawOrigin(pos, fyne.NewSize(100, 10), measured, fyne.TextAlignLeading)
	if x != 10 || y != 20 {
		t.Fatalf("compact height = (%v, %v), want (10, 20)", x, y)
	}
}
