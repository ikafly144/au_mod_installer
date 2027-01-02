//go:build windows

package server

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

const (
	serverDragPreviewAlpha    = 0.78
	serverInsertionLineHeight = float32(3)
)

type serverDragPreview struct {
	window        fyne.Window
	root          *fyne.Container
	previewCard   *fyne.Container
	insertionLine *uitheme.ThemedRect

	previewX    float32
	previewSize fyne.Size
	grabOffsetY float32
	visible     bool
}

func newServerDragPreview() *serverDragPreview {
	return &serverDragPreview{}
}

// Start captures rowObj from the window canvas, renders a translucent floating preview
// and an insertion line inside the window's overlay stack.
func (p *serverDragPreview) Start(w fyne.Window, rowObj fyne.CanvasObject, pointerY float32) bool {
	if p == nil || w == nil || w.Canvas() == nil || rowObj == nil {
		return false
	}
	p.Hide()

	app := fyne.CurrentApp()
	if app == nil || app.Driver() == nil {
		return false
	}

	winCanvas := w.Canvas()
	rowPos := app.Driver().AbsolutePositionForObject(rowObj)
	rowSize := rowObj.Size()
	if rowSize.Width <= 0 || rowSize.Height <= 0 {
		return false
	}

	captured := winCanvas.Capture()
	if captured == nil {
		return false
	}
	cropRect := computeCropRect(winCanvas.Size(), captured.Bounds(), rowPos, rowSize)
	faded := cropAndFadeImage(captured, cropRect, serverDragPreviewAlpha)
	if faded == nil {
		return false
	}

	img := canvas.NewImageFromImage(faded)
	img.FillMode = canvas.ImageFillStretch

	border := uitheme.NewThemedRect("")
	border.CornerRadiusSizeName = theme.SizeNameInputRadius
	border.StrokeName = theme.ColorNamePrimary
	border.StrokeWidth = 2

	previewCard := container.NewStack(img, border)
	previewCard.Resize(rowSize)
	previewCard.Move(rowPos)

	insertionLine := uitheme.NewThemedRect(theme.ColorNamePrimary)
	insertionLine.CornerRadius = serverInsertionLineHeight / 2
	insertionLine.Resize(fyne.NewSize(rowSize.Width, serverInsertionLineHeight))
	insertionLine.Move(fyne.NewPos(rowPos.X, rowPos.Y-serverInsertionLineHeight/2))

	root := container.NewWithoutLayout(insertionLine, previewCard)
	root.Move(fyne.NewPos(0, 0))
	root.Resize(winCanvas.Size())
	winCanvas.Overlays().Add(root)

	p.window = w
	p.root = root
	p.previewCard = previewCard
	p.insertionLine = insertionLine
	p.previewX = rowPos.X
	p.previewSize = rowSize
	p.grabOffsetY = pointerY - rowPos.Y
	p.visible = true

	root.Refresh()
	return true
}

// Update repositions the floating preview card and the insertion indicator line.
func (p *serverDragPreview) Update(pointerY, minY, maxY, lineX, lineWidth, lineY float32, showLine bool) {
	if p == nil || !p.visible || p.root == nil || p.previewCard == nil {
		return
	}

	targetY := pointerY - p.grabOffsetY
	if maxY >= minY {
		if targetY < minY {
			targetY = minY
		} else if targetY > maxY {
			targetY = maxY
		}
	}
	p.previewCard.Move(fyne.NewPos(p.previewX, targetY))

	if p.insertionLine != nil {
		if showLine && lineWidth > 0 {
			p.insertionLine.Resize(fyne.NewSize(lineWidth, serverInsertionLineHeight))
			p.insertionLine.Move(fyne.NewPos(lineX, lineY-serverInsertionLineHeight/2))
			p.insertionLine.Show()
		} else {
			p.insertionLine.Hide()
		}
	}

	p.root.Refresh()
}

// Hide removes the preview overlay from the window canvas.
func (p *serverDragPreview) Hide() {
	if p == nil || !p.visible {
		return
	}
	if p.window != nil && p.window.Canvas() != nil && p.root != nil {
		removeOverlayPreservingAbove(p.window.Canvas().Overlays(), p.root)
	}
	p.window = nil
	p.root = nil
	p.previewCard = nil
	p.insertionLine = nil
	p.visible = false
}

// PreviewSize returns the logical size of the currently captured row preview.
func (p *serverDragPreview) PreviewSize() fyne.Size {
	if p == nil {
		return fyne.Size{}
	}
	return p.previewSize
}
