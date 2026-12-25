package server

import (
	"image"
	"image/color"
	"math"
	"sort"

	"fyne.io/fyne/v2"
)

type rowVerticalBounds struct {
	Index  int
	Top    float32
	Height float32
}

// computeCropRect converts a logical canvas object rectangle into physical pixel coordinates
// inside a captured canvas image, clamped to imgBounds.
func computeCropRect(canvasSize fyne.Size, imgBounds image.Rectangle, objPos fyne.Position, objSize fyne.Size) image.Rectangle {
	if canvasSize.Width <= 0 || canvasSize.Height <= 0 || objSize.Width <= 0 || objSize.Height <= 0 || imgBounds.Empty() {
		return image.Rectangle{}
	}

	scaleX := float64(imgBounds.Dx()) / float64(canvasSize.Width)
	scaleY := float64(imgBounds.Dy()) / float64(canvasSize.Height)

	x0 := imgBounds.Min.X + int(math.Round(float64(objPos.X)*scaleX))
	y0 := imgBounds.Min.Y + int(math.Round(float64(objPos.Y)*scaleY))
	x1 := imgBounds.Min.X + int(math.Round(float64(objPos.X+objSize.Width)*scaleX))
	y1 := imgBounds.Min.Y + int(math.Round(float64(objPos.Y+objSize.Height)*scaleY))

	return image.Rect(x0, y0, x1, y1).Intersect(imgBounds)
}

// cropAndFadeImage crops rect from src and multiplies each pixel's alpha channel by alphaScale.
func cropAndFadeImage(src image.Image, rect image.Rectangle, alphaScale float64) *image.NRGBA {
	if src == nil {
		return nil
	}
	clipped := rect.Intersect(src.Bounds())
	if clipped.Empty() {
		return nil
	}
	if alphaScale < 0 {
		alphaScale = 0
	} else if alphaScale > 1 {
		alphaScale = 1
	}

	dst := image.NewNRGBA(image.Rect(0, 0, clipped.Dx(), clipped.Dy()))
	for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
		for x := clipped.Min.X; x < clipped.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			c.A = uint8(math.Round(float64(c.A) * alphaScale))
			dst.SetNRGBA(x-clipped.Min.X, y-clipped.Min.Y, c)
		}
	}
	return dst
}

// findInsertionSlot returns the insertion slot (0..totalCount) and indicator Y coordinate
// corresponding to pointerY among the currently visible row bounds.
func findInsertionSlot(pointerY float32, rows []rowVerticalBounds, totalCount int) (slot int, lineY float32, ok bool) {
	if totalCount <= 0 || len(rows) == 0 {
		return 0, 0, false
	}

	valid := make([]rowVerticalBounds, 0, len(rows))
	for _, r := range rows {
		if r.Index < 0 || r.Index >= totalCount || r.Height <= 0 {
			continue
		}
		valid = append(valid, r)
	}
	if len(valid) == 0 {
		return 0, 0, false
	}

	sort.Slice(valid, func(i, j int) bool {
		if valid[i].Top == valid[j].Top {
			return valid[i].Index < valid[j].Index
		}
		return valid[i].Top < valid[j].Top
	})

	for _, r := range valid {
		mid := r.Top + r.Height/2
		if pointerY < mid {
			return r.Index, r.Top, true
		}
	}

	last := valid[len(valid)-1]
	slot = last.Index + 1
	if slot > totalCount {
		slot = totalCount
	}
	return slot, last.Top + last.Height, true
}

// computeDropDestination converts an insertion slot (0..count) and dragged source index
// into the final slice index for moveRegion. Returns moved=false when the item would stay in place.
func computeDropDestination(from, slot, count int) (to int, moved bool) {
	if count <= 1 || from < 0 || from >= count || slot < 0 || slot > count {
		return from, false
	}
	if slot == from || slot == from+1 {
		return from, false
	}
	if slot > from {
		return slot - 1, true
	}
	return slot, true
}

func clampFloat32(v, minV, maxV float32) float32 {
	if maxV < minV {
		return v
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// removeOverlayPreservingAbove removes target from overlays while restoring any
// overlays that were stacked above it (with their original position and size).
func removeOverlayPreservingAbove(overlays fyne.OverlayStack, target fyne.CanvasObject) {
	if overlays == nil || target == nil {
		return
	}
	list := overlays.List()
	targetIdx := -1
	for i, item := range list {
		if item == target {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return
	}
	type savedOverlay struct {
		obj  fyne.CanvasObject
		pos  fyne.Position
		size fyne.Size
	}
	above := make([]savedOverlay, 0, len(list)-targetIdx-1)
	for _, item := range list[targetIdx+1:] {
		above = append(above, savedOverlay{
			obj:  item,
			pos:  item.Position(),
			size: item.Size(),
		})
	}
	overlays.Remove(target)
	for _, s := range above {
		overlays.Add(s.obj)
		s.obj.Resize(s.size)
		s.obj.Move(s.pos)
	}
}
