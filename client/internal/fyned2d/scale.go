package fyned2d

import (
	"math"

	"fyne.io/fyne/v2"
)

// ComputeRescaledClientSize computes the desired Win32 client area size in physical pixels
// when the effective scale changes, preserving the logical canvas size (clamped to minSize)
// to match Fyne's GLFW RescaleContext behavior.
func ComputeRescaledClientSize(canvasSize, minSize fyne.Size, newScale float32) (int32, int32) {
	if newScale <= 0 {
		newScale = 1.0
	}
	targetW := max(canvasSize.Width, minSize.Width)
	targetH := max(canvasSize.Height, minSize.Height)
	cw := max(int32(math.Round(float64(targetW*newScale))), 1)
	ch := max(int32(math.Round(float64(targetH*newScale))), 1)
	return cw, ch
}
