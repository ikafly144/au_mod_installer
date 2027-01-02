package fyned2d

import (
	"math"
	"unicode/utf16"

	"fyne.io/fyne/v2"
)

// EncodeUTF16 encodes a UTF-8 string into UTF-16 code units.
func EncodeUTF16(s string) []uint16 {
	if s == "" {
		return nil
	}
	return utf16.Encode([]rune(s))
}

// DecodeUTF16 decodes UTF-16 code units into a UTF-8 string.
func DecodeUTF16(u16 []uint16) string {
	if len(u16) == 0 {
		return ""
	}
	return string(utf16.Decode(u16))
}

// DecodeWMCharUnit processes a single UTF-16 code unit from WM_CHAR, combining
// high/low surrogate pairs into a single Unicode scalar value.
func DecodeWMCharUnit(pendingHigh rune, unit uint16) (out rune, nextPendingHigh rune, emit bool) {
	r := rune(unit)
	switch {
	case unit >= 0xD800 && unit <= 0xDBFF:
		return 0, r, false
	case unit >= 0xDC00 && unit <= 0xDFFF:
		if pendingHigh != 0 {
			return utf16.DecodeRune(pendingHigh, r), 0, true
		}
		return 0, 0, false
	default:
		return r, 0, true
	}
}

// RuneOffsetToUTF16 converts a rune offset in s into a UTF-16 code unit offset.
// Out-of-range offsets are clamped to [0, len([]rune(s))].
func RuneOffsetToUTF16(s string, runeOffset int) int {
	if runeOffset <= 0 {
		return 0
	}
	u16Pos := 0
	rPos := 0
	for _, r := range s {
		if rPos >= runeOffset {
			break
		}
		if r > 0xFFFF {
			u16Pos += 2
		} else {
			u16Pos++
		}
		rPos++
	}
	return u16Pos
}

// UTF16OffsetToRune converts a UTF-16 code unit offset in s into a rune offset.
// Out-of-range offsets are clamped to the string bounds, and an offset that falls
// inside a surrogate pair snaps safely back to the start of that rune.
func UTF16OffsetToRune(s string, utf16Offset int) int {
	if utf16Offset <= 0 {
		return 0
	}
	u16Pos := 0
	rPos := 0
	for _, r := range s {
		units := 1
		if r > 0xFFFF {
			units = 2
		}
		if utf16Offset < u16Pos+units {
			return rPos
		}
		u16Pos += units
		rPos++
		if utf16Offset == u16Pos {
			return rPos
		}
	}
	return rPos
}

// ComputeScreenRectDIPToPx converts a widget-local DIP rectangle into physical
// screen pixel coordinates suitable for TSF GetTextExt / GetScreenExt.
// It always returns a non-empty rectangle (right > left, bottom > top).
func ComputeScreenRectDIPToPx(
	entryAbs fyne.Position,
	localPos fyne.Position,
	localSize fyne.Size,
	scale float32,
	clientOriginX, clientOriginY int32,
) (left, top, right, bottom int32) {
	if scale <= 0 {
		scale = 1.0
	}
	absX := entryAbs.X + localPos.X
	absY := entryAbs.Y + localPos.Y
	left = clientOriginX + int32(math.Round(float64(absX*scale)))
	top = clientOriginY + int32(math.Round(float64(absY*scale)))
	right = clientOriginX + int32(math.Round(float64((absX+localSize.Width)*scale)))
	bottom = clientOriginY + int32(math.Round(float64((absY+localSize.Height)*scale)))
	if right <= left {
		right = left + 1
	}
	if bottom <= top {
		bottom = top + 1
	}
	return left, top, right, bottom
}
