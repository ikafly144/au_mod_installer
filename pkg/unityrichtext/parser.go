package unityrichtext

import (
	"image/color"
	"strconv"
	"strings"
)

// Span represents a UI-agnostic styled text run parsed from Unity Rich Text tags.
type Span struct {
	Text      string
	Bold      bool
	Italic    bool
	Underline bool
	Color     color.Color // nil means default foreground color
	SizeScale float32     // >0: multiplier against base text size (0 or 1 = default)
	SizeAbs   float32     // >0: explicit absolute text size in points (takes precedence over SizeScale when >0)
}

type richState struct {
	bold      bool
	italic    bool
	underline bool
	col       color.Color
	sizeScale float32
	sizeAbs   float32
	upper     bool
	lower     bool
}

type parsedSize struct {
	scale float32
	abs   float32
}

// Parse converts a subset of Unity Rich Text tags into UI-agnostic styled spans.
func Parse(input string) []Span {
	if input == "" {
		return nil
	}
	spans := make([]Span, 0, 4)
	stack := make([]richState, 0, 8)
	state := richState{sizeScale: 1}
	var buf strings.Builder

	flush := func() {
		if buf.Len() == 0 {
			return
		}
		text := buf.String()
		if state.upper {
			text = strings.ToUpper(text)
		} else if state.lower {
			text = strings.ToLower(text)
		}
		spans = append(spans, Span{
			Text:      text,
			Bold:      state.bold,
			Italic:    state.italic,
			Underline: state.underline,
			Color:     state.col,
			SizeScale: state.sizeScale,
			SizeAbs:   state.sizeAbs,
		})
		buf.Reset()
	}

	for i := 0; i < len(input); {
		if input[i] != '<' {
			buf.WriteByte(input[i])
			i++
			continue
		}

		endRel := strings.IndexByte(input[i:], '>')
		if endRel <= 0 {
			buf.WriteByte(input[i])
			i++
			continue
		}
		tag := strings.TrimSpace(input[i+1 : i+endRel])
		if tag == "" {
			buf.WriteByte(input[i])
			i++
			continue
		}
		lowerTag := strings.ToLower(tag)

		flush()
		switch {
		case lowerTag == "br" || lowerTag == "br/":
			spans = append(spans, Span{Text: "\n"})
		case lowerTag == "b":
			stack = append(stack, state)
			state.bold = true
		case lowerTag == "/b":
			state, stack = popState(state, stack)
		case lowerTag == "i":
			stack = append(stack, state)
			state.italic = true
		case lowerTag == "/i":
			state, stack = popState(state, stack)
		case lowerTag == "u":
			stack = append(stack, state)
			state.underline = true
		case lowerTag == "/u":
			state, stack = popState(state, stack)
		case strings.HasPrefix(lowerTag, "color="):
			stack = append(stack, state)
			colText := strings.TrimSpace(tag[len("color="):])
			colText = strings.Trim(colText, "\"'")
			if col, ok := parseColor(colText); ok {
				state.col = col
			}
		case lowerTag == "/color":
			state, stack = popState(state, stack)
		case strings.HasPrefix(lowerTag, "size="):
			stack = append(stack, state)
			sizeText := strings.TrimSpace(tag[len("size="):])
			sizeText = strings.Trim(sizeText, "\"'")
			if sz, ok := parseSize(sizeText); ok {
				state.sizeScale = sz.scale
				state.sizeAbs = sz.abs
			}
		case lowerTag == "/size":
			state, stack = popState(state, stack)
		case lowerTag == "uppercase" || lowerTag == "allcaps":
			stack = append(stack, state)
			state.upper = true
			state.lower = false
		case lowerTag == "/uppercase" || lowerTag == "/allcaps":
			state, stack = popState(state, stack)
		case lowerTag == "lowercase" || lowerTag == "smallcaps":
			stack = append(stack, state)
			state.lower = true
			state.upper = false
		case lowerTag == "/lowercase" || lowerTag == "/smallcaps":
			state, stack = popState(state, stack)
		case strings.HasPrefix(lowerTag, "#"):
			stack = append(stack, state)
			if col, ok := parseColor(lowerTag); ok {
				state.col = col
			}
		case lowerTag == "/#":
			state, stack = popState(state, stack)
		default:
			// Unsupported tag is ignored.
		}
		i += endRel + 1
	}
	flush()

	if len(spans) == 0 {
		return nil
	}
	return spans
}

// PlainText strips supported and unsupported tags and returns the concatenated text content.
func PlainText(input string) string {
	var b strings.Builder
	for _, span := range Parse(input) {
		b.WriteString(span.Text)
	}
	return b.String()
}

func popState(current richState, stack []richState) (richState, []richState) {
	if len(stack) == 0 {
		return current, stack
	}
	last := stack[len(stack)-1]
	return last, stack[:len(stack)-1]
}

func parseColor(v string) (color.Color, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "black":
		return color.NRGBA{R: 0, G: 0, B: 0, A: 255}, true
	case "blue":
		return color.NRGBA{R: 0, G: 0, B: 255, A: 255}, true
	case "cyan":
		return color.NRGBA{R: 0, G: 255, B: 255, A: 255}, true
	case "gray", "grey":
		return color.NRGBA{R: 128, G: 128, B: 128, A: 255}, true
	case "green":
		return color.NRGBA{R: 0, G: 128, B: 0, A: 255}, true
	case "magenta":
		return color.NRGBA{R: 255, G: 0, B: 255, A: 255}, true
	case "red":
		return color.NRGBA{R: 255, G: 0, B: 0, A: 255}, true
	case "white":
		return color.NRGBA{R: 255, G: 255, B: 255, A: 255}, true
	case "yellow":
		return color.NRGBA{R: 255, G: 255, B: 0, A: 255}, true
	}

	if hex, ok := strings.CutPrefix(s, "#"); ok {
		switch len(hex) {
		case 6:
			n, err := strconv.ParseUint(hex, 16, 32)
			if err != nil {
				return nil, false
			}
			return color.NRGBA{
				R: uint8((n >> 16) & 0xFF),
				G: uint8((n >> 8) & 0xFF),
				B: uint8(n & 0xFF),
				A: 255,
			}, true
		case 8:
			n, err := strconv.ParseUint(hex, 16, 32)
			if err != nil {
				return nil, false
			}
			return color.NRGBA{
				R: uint8((n >> 24) & 0xFF),
				G: uint8((n >> 16) & 0xFF),
				B: uint8((n >> 8) & 0xFF),
				A: uint8(n & 0xFF),
			}, true
		}
	}
	return nil, false
}

func parseSize(v string) (parsedSize, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return parsedSize{}, false
	}
	if before, ok := strings.CutSuffix(s, "%"); ok {
		n, err := strconv.ParseFloat(before, 64)
		if err != nil || n <= 0 {
			return parsedSize{}, false
		}
		return parsedSize{scale: float32(n / 100)}, true
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n <= 0 {
		return parsedSize{}, false
	}
	if n > 10 {
		return parsedSize{abs: float32(n)}, true
	}
	return parsedSize{scale: float32(n)}, true
}
