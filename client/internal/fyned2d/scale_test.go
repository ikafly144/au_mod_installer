package fyned2d

import (
	"testing"

	"fyne.io/fyne/v2"
	"github.com/stretchr/testify/assert"
)

func TestComputeRescaledClientSize(t *testing.T) {
	tests := []struct {
		name       string
		canvasSize fyne.Size
		minSize    fyne.Size
		newScale   float32
		wantW      int32
		wantH      int32
	}{
		{
			name:       "100% to 50%",
			canvasSize: fyne.NewSize(840, 600),
			minSize:    fyne.NewSize(840, 600),
			newScale:   0.5,
			wantW:      420,
			wantH:      300,
		},
		{
			name:       "50% to 100%",
			canvasSize: fyne.NewSize(880, 720),
			minSize:    fyne.NewSize(840, 600),
			newScale:   1.0,
			wantW:      880,
			wantH:      720,
		},
		{
			name:       "100% to 150%",
			canvasSize: fyne.NewSize(1320, 1080),
			minSize:    fyne.NewSize(840, 600),
			newScale:   1.5,
			wantW:      1980,
			wantH:      1620,
		},
		{
			name:       "clamps canvas below minSize",
			canvasSize: fyne.NewSize(500, 400),
			minSize:    fyne.NewSize(840, 600),
			newScale:   1.0,
			wantW:      840,
			wantH:      600,
		},
		{
			name:       "non-positive scale defaults to 1.0",
			canvasSize: fyne.NewSize(880, 720),
			minSize:    fyne.NewSize(840, 600),
			newScale:   0,
			wantW:      880,
			wantH:      720,
		},
		{
			name:       "zero sizes clamp to 1x1",
			canvasSize: fyne.NewSize(0, 0),
			minSize:    fyne.NewSize(0, 0),
			newScale:   1.0,
			wantW:      1,
			wantH:      1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotW, gotH := ComputeRescaledClientSize(tt.canvasSize, tt.minSize, tt.newScale)
			assert.Equal(t, tt.wantW, gotW)
			assert.Equal(t, tt.wantH, gotH)
		})
	}
}
