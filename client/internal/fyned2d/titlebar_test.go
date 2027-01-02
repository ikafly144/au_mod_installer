package fyned2d

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestIsTitleBarPointInteractive_WithRealOverlays(t *testing.T) {
	w := test.NewTempWindow(t, nil)
	w.SetPadded(false)

	tabBtn := widget.NewButton("Launcher", func() {})
	tabBtn.Move(fyne.NewPos(0, 0))
	tabBtn.Resize(fyne.NewSize(120, 55))

	settingsBtn := widget.NewButton("Settings", func() {})
	settingsBtn.Move(fyne.NewPos(680, 0))
	settingsBtn.Resize(fyne.NewSize(60, 55))

	topBarContent := container.NewWithoutLayout(tabBtn, settingsBtn)
	w.SetContent(topBarContent)
	w.Resize(fyne.NewSize(880, 720))

	// Show a real modal popup positioned below barH (55).
	modal := widget.NewModalPopUp(widget.NewLabel("Settings"), w.Canvas())
	modal.Resize(fyne.NewSize(792, 598))
	modal.Show()
	modal.Move(fyne.NewPos(44, 88))

	topOverlay := w.Canvas().Overlays().Top()
	require.NotNil(t, topOverlay)
	mo, ok := topOverlay.(interface{ IsModal() bool })
	require.True(t, ok, "top overlay must expose IsModal() from the updated Fyne fork")
	assert.True(t, mo.IsModal())

	// Empty title bar space remains draggable HTCAPTION.
	emptyPos := fyne.NewPos(300, 20)
	assert.False(t, IsTitleBarPointInteractive(emptyPos, topOverlay, w.Canvas().Content(), nil))
	assert.Equal(t, TitleBarHitCaption, HitTestTitleBar(300, 20, 880, 96, 1, false, 55, 46, false))

	// TopBar interactive buttons stay HTCLIENT so the modal scrim blocks them cleanly.
	tabPos := fyne.NewPos(40, 20)
	assert.True(t, IsTitleBarPointInteractive(tabPos, topOverlay, w.Canvas().Content(), nil))
	assert.Equal(t, TitleBarHitClient, HitTestTitleBar(40, 20, 880, 96, 1, false, 55, 46, true))

	settingsPos := fyne.NewPos(700, 20)
	assert.True(t, IsTitleBarPointInteractive(settingsPos, topOverlay, w.Canvas().Content(), nil))
	assert.Equal(t, TitleBarHitClient, HitTestTitleBar(700, 20, 880, 96, 1, false, 55, 46, true))

	// Caption buttons still take precedence.
	assert.Equal(t, TitleBarHitClose, HitTestTitleBar(860, 20, 880, 96, 1, false, 55, 46, true))

	// Defensive check: if a modal child intrudes into y < 55, yield to HTCLIENT.
	modal.Move(fyne.NewPos(200, 10))
	assert.True(t, IsTitleBarPointInteractive(emptyPos, topOverlay, w.Canvas().Content(), nil))

	// Non-modal popup keeps empty title bar space HTCLIENT so outside clicks dismiss it.
	modal.Hide()
	popup := widget.NewPopUp(widget.NewLabel("Menu"), w.Canvas())
	popup.Show()

	nonModalOverlay := w.Canvas().Overlays().Top()
	require.NotNil(t, nonModalOverlay)
	nmo, ok := nonModalOverlay.(interface{ IsModal() bool })
	require.True(t, ok)
	assert.False(t, nmo.IsModal())
	assert.True(t, IsTitleBarPointInteractive(emptyPos, nonModalOverlay, w.Canvas().Content(), nil))
}
