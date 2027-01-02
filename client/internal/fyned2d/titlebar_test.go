package fyned2d

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"github.com/stretchr/testify/assert"
)

func TestHitTestTitleBar(t *testing.T) {
	tests := []struct {
		name          string
		ptX, ptY      int32
		winW          int32
		dpi           float32
		scale         float32
		zoomed        bool
		barH, btnW    float32
		isInteractive bool
		want          TitleBarHit
	}{
		{
			name:  "restored top-left resize corner",
			ptX:   2,
			ptY:   2,
			winW:  1000,
			dpi:   96,
			scale: 1,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitTopLeft,
		},
		{
			name:  "restored top-right resize corner",
			ptX:   998,
			ptY:   2,
			winW:  1000,
			dpi:   96,
			scale: 1,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitTopRight,
		},
		{
			name:  "restored top resize edge",
			ptX:   500,
			ptY:   3,
			winW:  1000,
			dpi:   96,
			scale: 1,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitTop,
		},
		{
			name:  "high DPI scales top resize border to 9px",
			ptX:   500,
			ptY:   8,
			winW:  1000,
			dpi:   144,
			scale: 1.5,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitTop,
		},
		{
			name:   "maximized top-right corner hits close (Fitts Law)",
			ptX:    999,
			ptY:    0,
			winW:   1000,
			dpi:    96,
			scale:  1,
			zoomed: true,
			barH:   46,
			btnW:   46,
			want:   TitleBarHitClose,
		},
		{
			name:          "caption buttons take precedence over isInteractive",
			ptX:           930,
			ptY:           20,
			winW:          1000,
			dpi:           96,
			scale:         1,
			barH:          46,
			btnW:          46,
			isInteractive: true,
			want:          TitleBarHitMaxButton,
		},
		{
			name:  "minimize button at 1.5x scale",
			ptX:   827,
			ptY:   20,
			winW:  1000,
			dpi:   144,
			scale: 1.5,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitMinButton,
		},
		{
			name:  "0.5x scale keeps caption height proportional",
			ptX:   100,
			ptY:   20,
			winW:  600,
			dpi:   96,
			scale: 0.5,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitCaption,
		},
		{
			name:  "0.5x scale below barH returns client",
			ptX:   100,
			ptY:   25,
			winW:  600,
			dpi:   96,
			scale: 0.5,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitClient,
		},
		{
			name:          "interactive widget stays client",
			ptX:           120,
			ptY:           20,
			winW:          1000,
			dpi:           96,
			scale:         1,
			barH:          46,
			btnW:          46,
			isInteractive: true,
			want:          TitleBarHitClient,
		},
		{
			name:  "empty bar space is draggable caption",
			ptX:   450,
			ptY:   20,
			winW:  1000,
			dpi:   96,
			scale: 1,
			barH:  46,
			btnW:  46,
			want:  TitleBarHitCaption,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HitTestTitleBar(tt.ptX, tt.ptY, tt.winW, tt.dpi, tt.scale, tt.zoomed, tt.barH, tt.btnW, tt.isInteractive)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestComputeCaptionPalette(t *testing.T) {
	lightBg := color.NRGBA{R: 0xF5, G: 0xF5, B: 0xF5, A: 0xFF}
	darkBg := color.NRGBA{R: 0x1E, G: 0x1F, B: 0x22, A: 0xFF}

	lightFocused := ComputeCaptionPalette(lightBg, true, TitleBarHitMinButton, TitleBarHitClient)
	assert.InDelta(t, 0.10, lightFocused.Glyph.R, 0.01)
	assert.InDelta(t, 0.90, lightFocused.Glyph.A, 0.01)
	assert.InDelta(t, 0.055, lightFocused.MinFill.A, 0.005)
	assert.Equal(t, float32(0), lightFocused.MaxFill.A)

	lightUnfocused := ComputeCaptionPalette(lightBg, false, TitleBarHitClient, TitleBarHitClient)
	assert.InDelta(t, 0.45, lightUnfocused.Glyph.A, 0.01)

	darkHoverClose := ComputeCaptionPalette(darkBg, true, TitleBarHitClose, TitleBarHitClient)
	assert.InDelta(t, 0.92, darkHoverClose.Glyph.R, 0.01)
	assert.InDelta(t, float32(0xC4)/255.0, darkHoverClose.CloseFill.R, 0.01)
	assert.InDelta(t, 1.0, darkHoverClose.CloseFill.A, 0.01)
	assert.Equal(t, float32(1), darkHoverClose.CloseGlyph.R)
	assert.Equal(t, float32(1), darkHoverClose.CloseGlyph.A)

	darkPressMax := ComputeCaptionPalette(darkBg, true, TitleBarHitMaxButton, TitleBarHitMaxButton)
	assert.InDelta(t, 0.14, darkPressMax.MaxFill.A, 0.005)
	assert.Equal(t, float32(1), darkPressMax.RestoreMask.A)
	assert.Greater(t, darkPressMax.RestoreMask.R, float32(0x1E)/255.0)
}

func TestComputeModalContentArea(t *testing.T) {
	pos, sz := ComputeModalContentArea(fyne.NewSize(880, 720), true, false, 55)
	assert.Equal(t, fyne.NewPos(0, 55), pos)
	assert.Equal(t, fyne.NewSize(880, 665), sz)

	pos, sz = ComputeModalContentArea(fyne.NewSize(880, 720), false, false, 55)
	assert.Equal(t, fyne.Position{}, pos)
	assert.Equal(t, fyne.NewSize(880, 720), sz)

	pos, sz = ComputeModalContentArea(fyne.NewSize(880, 720), true, true, 55)
	assert.Equal(t, fyne.Position{}, pos)
	assert.Equal(t, fyne.NewSize(880, 720), sz)

	pos, sz = ComputeModalContentArea(fyne.NewSize(880, 40), true, false, 55)
	assert.Equal(t, fyne.NewPos(0, 39), pos)
	assert.Equal(t, fyne.NewSize(880, 1), sz)
}
