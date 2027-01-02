package uicommon

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2"
	"github.com/stretchr/testify/assert"
)

func TestClampMainWindowSize(t *testing.T) {
	tests := []struct {
		name        string
		saved       fyne.Size
		contentMin  fyne.Size
		want        fyne.Size
		wantDefault bool
	}{
		{
			name:        "zero saved uses base default",
			saved:       fyne.NewSize(0, 0),
			contentMin:  fyne.NewSize(400, 300),
			want:        fyne.NewSize(BaseWindowWidth, BaseWindowHeight),
			wantDefault: true,
		},
		{
			name:        "legacy 440x720 clamps width to MinWindowWidth",
			saved:       fyne.NewSize(440, 720),
			contentMin:  fyne.NewSize(0, 0),
			want:        fyne.NewSize(MinWindowWidth, 720),
			wantDefault: false,
		},
		{
			name:        "undersized saved clamps both dimensions",
			saved:       fyne.NewSize(500, 400),
			contentMin:  fyne.NewSize(0, 0),
			want:        fyne.NewSize(MinWindowWidth, MinWindowHeight),
			wantDefault: false,
		},
		{
			name:        "larger saved size is preserved",
			saved:       fyne.NewSize(1200, 900),
			contentMin:  fyne.NewSize(840, 600),
			want:        fyne.NewSize(1200, 900),
			wantDefault: false,
		},
		{
			name:        "contentMin exceeding MinWindowWidth wins",
			saved:       fyne.NewSize(860, 650),
			contentMin:  fyne.NewSize(960, 700),
			want:        fyne.NewSize(960, 700),
			wantDefault: false,
		},
		{
			name:        "contentMin exceeding base default on initial launch wins",
			saved:       fyne.NewSize(0, 0),
			contentMin:  fyne.NewSize(1000, 800),
			want:        fyne.NewSize(1000, 800),
			wantDefault: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, usedDefault := ClampMainWindowSize(tt.saved, tt.contentMin)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantDefault, usedDefault)
		})
	}
}

func TestSettingsModalSize(t *testing.T) {
	assert.Equal(t, fyne.NewSize(780, 620), SettingsModalSize(fyne.NewSize(0, 0)))

	small := SettingsModalSize(fyne.NewSize(880, 720))
	assert.InDelta(t, 792, small.Width, 0.1)
	assert.InDelta(t, 648, small.Height, 0.1)

	large := SettingsModalSize(fyne.NewSize(1400, 900))
	assert.InDelta(t, 1260, large.Width, 0.1)
	assert.InDelta(t, 810, large.Height, 0.1)

	tiny := SettingsModalSize(fyne.NewSize(400, 300))
	assert.InDelta(t, 376, tiny.Width, 0.1)
	assert.InDelta(t, 276, tiny.Height, 0.1)

	belowTitle := SettingsModalSize(fyne.NewSize(880, 665))
	assert.InDelta(t, 792, belowTitle.Width, 0.1)
	assert.InDelta(t, 598.5, belowTitle.Height, 0.1)

	shortBelowTitle := SettingsModalSize(fyne.NewSize(880, 545))
	assert.InDelta(t, 792, shortBelowTitle.Width, 0.1)
	assert.InDelta(t, 490.5, shortBelowTitle.Height, 0.1)
}

func TestOpaqueColorOver(t *testing.T) {
	lightBg := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	darkBg := color.NRGBA{R: 0x20, G: 0x20, B: 0x24, A: 0xFF}

	opaqueFg := color.NRGBA{R: 0xD0, G: 0xD0, B: 0xD4, A: 0xFF}
	assert.Equal(t, opaqueFg, OpaqueColorOver(opaqueFg, lightBg))

	semiFg := color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x80}
	gotLight := OpaqueColorOver(semiFg, lightBg)
	assert.Equal(t, uint8(255), gotLight.A)
	assert.InDelta(t, 127, gotLight.R, 1)
	assert.InDelta(t, 127, gotLight.G, 1)
	assert.InDelta(t, 127, gotLight.B, 1)

	gotDark := OpaqueColorOver(semiFg, darkBg)
	assert.Equal(t, uint8(255), gotDark.A)
	assert.InDelta(t, 16, gotDark.R, 1)
	assert.InDelta(t, 16, gotDark.G, 1)
	assert.InDelta(t, 18, gotDark.B, 1)

	assert.Equal(t, darkBg, OpaqueColorOver(nil, darkBg))
	assert.Equal(t, color.NRGBA{R: 0, G: 0, B: 0, A: 255}, OpaqueColorOver(nil, nil))
}

func TestClampPopupPosition(t *testing.T) {
	canvasSize := fyne.NewSize(880, 720)
	popupSize := fyne.NewSize(260, 200)

	// Overflow right and bottom
	got := ClampPopupPosition(fyne.NewPos(800, 650), popupSize, canvasSize)
	assert.Equal(t, fyne.NewPos(612, 512), got)

	// Overflow left and top
	got = ClampPopupPosition(fyne.NewPos(-20, -10), popupSize, canvasSize)
	assert.Equal(t, fyne.NewPos(8, 8), got)

	// Inside bounds unchanged
	got = ClampPopupPosition(fyne.NewPos(100, 120), popupSize, canvasSize)
	assert.Equal(t, fyne.NewPos(100, 120), got)
}

func TestScaledMainWindowSize(t *testing.T) {
	assert.Equal(t, fyne.NewSize(BaseWindowWidth, BaseWindowHeight), ScaledMainWindowSize(0))
	assert.Equal(t, fyne.NewSize(BaseWindowWidth, BaseWindowHeight), ScaledMainWindowSize(1.0))
	// Low scale still clamps to minimum dimensions.
	assert.Equal(t, fyne.NewSize(MinWindowWidth, MinWindowHeight), ScaledMainWindowSize(0.5))
	assert.Equal(t, fyne.NewSize(BaseWindowWidth*1.5, BaseWindowHeight*1.5), ScaledMainWindowSize(1.5))
}
