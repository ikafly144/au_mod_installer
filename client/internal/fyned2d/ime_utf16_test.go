package fyned2d

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/driverkit"
	"fyne.io/fyne/v2/widget"
)

var _ driverkit.IMEEditable = (*widget.Entry)(nil)

func TestUTF16RoundTrip(t *testing.T) {
	cases := []string{
		"",
		"hello",
		"こんにちは世界",
		"🎮",
		"a🎮b",
		"日本語🎮テスト",
	}
	for _, tc := range cases {
		enc := EncodeUTF16(tc)
		dec := DecodeUTF16(enc)
		if dec != tc {
			t.Errorf("roundtrip(%q) = %q, want %q", tc, dec, tc)
		}
	}
}

func TestDecodeWMCharUnit(t *testing.T) {
	// BMP character emits immediately and clears any stale high surrogate.
	r, pending, emit := DecodeWMCharUnit(0xD83D, 'A')
	if !emit || r != 'A' || pending != 0 {
		t.Fatalf("BMP after stale high: got (%q, 0x%X, %v), want ('A', 0, true)", r, pending, emit)
	}

	// Valid surrogate pair emits grinning face emoji once.
	r, pending, emit = DecodeWMCharUnit(0, 0xD83D)
	if emit || pending != 0xD83D {
		t.Fatalf("high surrogate: got (%q, 0x%X, %v), want (0, 0xD83D, false)", r, pending, emit)
	}
	r, pending, emit = DecodeWMCharUnit(pending, 0xDE00)
	if !emit || r != '😀' || pending != 0 {
		t.Fatalf("low surrogate pair: got (%q, 0x%X, %v), want ('😀', 0, true)", r, pending, emit)
	}

	// Lone low surrogate is dropped.
	r, pending, emit = DecodeWMCharUnit(0, 0xDE00)
	if emit || r != 0 || pending != 0 {
		t.Fatalf("lone low surrogate: got (%q, 0x%X, %v), want (0, 0, false)", r, pending, emit)
	}

	// Consecutive high surrogates keep the latest one.
	_, pending, emit = DecodeWMCharUnit(0xD800, 0xD83D)
	if emit || pending != 0xD83D {
		t.Fatalf("consecutive high: got (0x%X, %v), want (0xD83D, false)", pending, emit)
	}
	r, pending, emit = DecodeWMCharUnit(pending, 0xDE00)
	if !emit || r != '😀' || pending != 0 {
		t.Fatalf("pair after replaced high: got (%q, 0x%X, %v), want ('😀', 0, true)", r, pending, emit)
	}
}

func TestRuneAndUTF16Offsets(t *testing.T) {
	tests := []struct {
		name     string
		s        string
		runeOff  int
		wantU16  int
		u16Off   int
		wantRune int
	}{
		{name: "empty", s: "", runeOff: 3, wantU16: 0, u16Off: 3, wantRune: 0},
		{name: "negative", s: "abc", runeOff: -2, wantU16: 0, u16Off: -1, wantRune: 0},
		{name: "ascii middle", s: "hello", runeOff: 2, wantU16: 2, u16Off: 2, wantRune: 2},
		{name: "japanese bmp", s: "こんにちは世界", runeOff: 5, wantU16: 5, u16Off: 5, wantRune: 5},
		{name: "emoji end", s: "🎮", runeOff: 1, wantU16: 2, u16Off: 2, wantRune: 1},
		{name: "emoji mid surrogate", s: "🎮", runeOff: 0, wantU16: 0, u16Off: 1, wantRune: 0},
		{name: "surrounded emoji after", s: "a🎮b", runeOff: 2, wantU16: 3, u16Off: 3, wantRune: 2},
		{name: "surrounded emoji mid", s: "a🎮b", runeOff: 1, wantU16: 1, u16Off: 2, wantRune: 1},
		{name: "mixed jp emoji before", s: "日本語🎮テスト", runeOff: 3, wantU16: 3, u16Off: 3, wantRune: 3},
		{name: "mixed jp emoji mid", s: "日本語🎮テスト", runeOff: 4, wantU16: 5, u16Off: 4, wantRune: 3},
		{name: "mixed jp emoji after", s: "日本語🎮テスト", runeOff: 5, wantU16: 6, u16Off: 6, wantRune: 5},
		{name: "mixed beyond end", s: "日本語🎮テスト", runeOff: 99, wantU16: 8, u16Off: 99, wantRune: 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RuneOffsetToUTF16(tt.s, tt.runeOff); got != tt.wantU16 {
				t.Errorf("RuneOffsetToUTF16(%q, %d) = %d, want %d", tt.s, tt.runeOff, got, tt.wantU16)
			}
			if got := UTF16OffsetToRune(tt.s, tt.u16Off); got != tt.wantRune {
				t.Errorf("UTF16OffsetToRune(%q, %d) = %d, want %d", tt.s, tt.u16Off, got, tt.wantRune)
			}
		})
	}
}

func TestComputeScreenRectDIPToPx(t *testing.T) {
	tests := []struct {
		name         string
		entryAbs     fyne.Position
		localPos     fyne.Position
		localSize    fyne.Size
		scale        float32
		originX      int32
		originY      int32
		wantL, wantT int32
		wantR, wantB int32
	}{
		{
			name:      "scale 1.0",
			entryAbs:  fyne.NewPos(10, 20),
			localPos:  fyne.NewPos(5, 4),
			localSize: fyne.NewSize(30, 18),
			scale:     1.0,
			originX:   100,
			originY:   200,
			wantL:     115, wantT: 224, wantR: 145, wantB: 242,
		},
		{
			name:      "scale 1.25",
			entryAbs:  fyne.NewPos(10, 20),
			localPos:  fyne.NewPos(2, 4),
			localSize: fyne.NewSize(20, 16),
			scale:     1.25,
			originX:   0,
			originY:   0,
			wantL:     15, wantT: 30, wantR: 40, wantB: 50,
		},
		{
			name:      "scale 1.5 negative multi monitor origin",
			entryAbs:  fyne.NewPos(100, 50),
			localPos:  fyne.NewPos(0, 0),
			localSize: fyne.NewSize(10, 20),
			scale:     1.5,
			originX:   -1920,
			originY:   -100,
			wantL:     -1770, wantT: -25, wantR: -1755, wantB: 5,
		},
		{
			name:      "zero size coerced to 1x1",
			entryAbs:  fyne.NewPos(10, 10),
			localPos:  fyne.NewPos(0, 0),
			localSize: fyne.NewSize(0, 0),
			scale:     1.0,
			originX:   50,
			originY:   60,
			wantL:     60, wantT: 70, wantR: 61, wantB: 71,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, tp, r, b := ComputeScreenRectDIPToPx(tt.entryAbs, tt.localPos, tt.localSize, tt.scale, tt.originX, tt.originY)
			if l != tt.wantL || tp != tt.wantT || r != tt.wantR || b != tt.wantB {
				t.Errorf("got (%d,%d,%d,%d), want (%d,%d,%d,%d)", l, tp, r, b, tt.wantL, tt.wantT, tt.wantR, tt.wantB)
			}
		})
	}
}
