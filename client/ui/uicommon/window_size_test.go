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

func TestResolveSavedMainWindowPrefs(t *testing.T) {
	tests := []struct {
		name           string
		placement      WindowPlacementState
		currentSize    fyne.Size
		lastNormalSize fyne.Size
		wantSize       fyne.Size
		wantSaveSize   bool
		wantMaximized  bool
	}{
		{
			name:           "normal saves current size and maximized false",
			placement:      WindowPlacementState{},
			currentSize:    fyne.NewSize(1100, 800),
			lastNormalSize: fyne.NewSize(900, 700),
			wantSize:       fyne.NewSize(1100, 800),
			wantSaveSize:   true,
			wantMaximized:  false,
		},
		{
			name:           "maximized with lastNormal saves lastNormal and maximized true",
			placement:      WindowPlacementState{Maximized: true},
			currentSize:    fyne.NewSize(1920, 1032),
			lastNormalSize: fyne.NewSize(1100, 800),
			wantSize:       fyne.NewSize(1100, 800),
			wantSaveSize:   true,
			wantMaximized:  true,
		},
		{
			name:           "maximized without lastNormal skips size write and saves maximized true",
			placement:      WindowPlacementState{Maximized: true},
			currentSize:    fyne.NewSize(1920, 1032),
			lastNormalSize: fyne.Size{},
			wantSize:       fyne.Size{},
			wantSaveSize:   false,
			wantMaximized:  true,
		},
		{
			name:           "minimized from normal keeps lastNormal and maximized false",
			placement:      WindowPlacementState{Minimized: true},
			currentSize:    fyne.NewSize(0, 0),
			lastNormalSize: fyne.NewSize(1024, 768),
			wantSize:       fyne.NewSize(1024, 768),
			wantSaveSize:   true,
			wantMaximized:  false,
		},
		{
			name:           "minimized from maximized keeps lastNormal and maximized true",
			placement:      WindowPlacementState{Minimized: true, Maximized: true},
			currentSize:    fyne.NewSize(0, 0),
			lastNormalSize: fyne.NewSize(1024, 768),
			wantSize:       fyne.NewSize(1024, 768),
			wantSaveSize:   true,
			wantMaximized:  true,
		},
		{
			name:           "fullscreen keeps lastNormal and maximized false",
			placement:      WindowPlacementState{FullScreen: true},
			currentSize:    fyne.NewSize(1920, 1080),
			lastNormalSize: fyne.NewSize(1024, 768),
			wantSize:       fyne.NewSize(1024, 768),
			wantSaveSize:   true,
			wantMaximized:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSize, gotSaveSize, gotMaximized := ResolveSavedMainWindowPrefs(
				tt.placement,
				tt.currentSize,
				tt.lastNormalSize,
			)
			assert.Equal(t, tt.wantSize, gotSize)
			assert.Equal(t, tt.wantSaveSize, gotSaveSize)
			assert.Equal(t, tt.wantMaximized, gotMaximized)
		})
	}
}

func TestResolveRestoredMainWindowState(t *testing.T) {
	fhdWorkArea := fyne.NewSize(1920, 1032)
	contentMin := fyne.NewSize(MinWindowWidth, MinWindowHeight)

	tests := []struct {
		name           string
		savedSize      fyne.Size
		savedMaximized bool
		stateVersion   int
		contentMin     fyne.Size
		workArea       fyne.Size
		want           RestoredMainWindowState
	}{
		{
			name:           "legacy win32d2d maximized 1920x1032 rescues to default maximized",
			savedSize:      fyne.NewSize(1920, 1032),
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(BaseWindowWidth, BaseWindowHeight),
				Maximized:     true,
				UsedDefault:   true,
				RescuedLegacy: true,
			},
		},
		{
			name:           "legacy glfw maximized 1920x1001 rescues to default maximized",
			savedSize:      fyne.NewSize(1920, 1001),
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(BaseWindowWidth, BaseWindowHeight),
				Maximized:     true,
				UsedDefault:   true,
				RescuedLegacy: true,
			},
		},
		{
			name:           "legacy half-screen snap 960x1032 is preserved",
			savedSize:      fyne.NewSize(960, 1032),
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(960, 1032),
				Maximized:     false,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "legacy normal 1100x800 is preserved",
			savedSize:      fyne.NewSize(1100, 800),
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(1100, 800),
				Maximized:     false,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "legacy tiny screen 853x640 avoids false-positive rescue",
			savedSize:      fyne.NewSize(853, 640),
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fyne.NewSize(853, 640),
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(853, 640),
				Maximized:     false,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "migrated large non-maximized 1920x1032 stays non-maximized",
			savedSize:      fyne.NewSize(1920, 1032),
			savedMaximized: false,
			stateVersion:   currentMainWindowStateVersion,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(1920, 1032),
				Maximized:     false,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "migrated oversized 2200x1200 clamps to work area",
			savedSize:      fyne.NewSize(2200, 1200),
			savedMaximized: false,
			stateVersion:   currentMainWindowStateVersion,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(1920, 1032),
				Maximized:     false,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "migrated 1100x800 with savedMaximized true restores both",
			savedSize:      fyne.NewSize(1100, 800),
			savedMaximized: true,
			stateVersion:   currentMainWindowStateVersion,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(1100, 800),
				Maximized:     true,
				UsedDefault:   false,
				RescuedLegacy: false,
			},
		},
		{
			name:           "fresh install 0x0 uses default size non-maximized",
			savedSize:      fyne.Size{},
			savedMaximized: false,
			stateVersion:   0,
			contentMin:     contentMin,
			workArea:       fhdWorkArea,
			want: RestoredMainWindowState{
				NormalSize:    fyne.NewSize(BaseWindowWidth, BaseWindowHeight),
				Maximized:     false,
				UsedDefault:   true,
				RescuedLegacy: false,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveRestoredMainWindowState(
				tt.savedSize,
				tt.savedMaximized,
				tt.stateVersion,
				tt.contentMin,
				tt.workArea,
			)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestResolveWin32PlacementState(t *testing.T) {
	tests := []struct {
		name               string
		isZoomed           bool
		isIconic           bool
		hasPlacement       bool
		placementMaximized bool
		placementMinimized bool
		restoreToMaximized bool
		want               WindowPlacementState
	}{
		{
			name:         "normal visible",
			hasPlacement: true,
			want:         WindowPlacementState{},
		},
		{
			name:               "maximized visible",
			isZoomed:           true,
			hasPlacement:       true,
			placementMaximized: true,
			want:               WindowPlacementState{Maximized: true},
		},
		{
			name:         "maximized hidden (SW_HIDE)",
			isZoomed:     true,
			hasPlacement: true,
			want:         WindowPlacementState{Maximized: true},
		},
		{
			name:               "minimized from normal",
			isIconic:           true,
			hasPlacement:       true,
			placementMinimized: true,
			want:               WindowPlacementState{Minimized: true},
		},
		{
			name:               "minimized from maximized",
			isIconic:           true,
			hasPlacement:       true,
			placementMinimized: true,
			restoreToMaximized: true,
			want:               WindowPlacementState{Maximized: true, Minimized: true},
		},
		{
			name:               "minimized from maximized while hidden (SW_HIDE)",
			isIconic:           true,
			hasPlacement:       true,
			restoreToMaximized: true,
			want:               WindowPlacementState{Maximized: true, Minimized: true},
		},
		{
			name:         "GetWindowPlacement failure fallback",
			isZoomed:     true,
			hasPlacement: false,
			want:         WindowPlacementState{Maximized: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveWin32PlacementState(
				tt.isZoomed,
				tt.isIconic,
				tt.hasPlacement,
				tt.placementMaximized,
				tt.placementMinimized,
				tt.restoreToMaximized,
			)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIsMainWindowNormal_NilAndSaveNoOp(t *testing.T) {
	assert.False(t, IsMainWindowNormal(nil))
	assert.NotPanics(t, func() {
		SaveMainWindowState(nil, fyne.NewSize(1024, 768))
	})
}
