//go:build windows

package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
)

func TestDropOverlayHidePreservesAboveOverlays(t *testing.T) {
	app := test.NewTempApp(t)
	w := app.NewWindow("test")
	w.Resize(fyne.NewSize(800, 600))

	ov := newDropOverlay(w)
	ov.Update(uicommon.DropPreview{
		Kind:   uicommon.DropPreviewProfileArchive,
		Detail: "pack.aupack",
	})

	dialogObj := widget.NewLabel("confirm")
	wantPos := fyne.NewPos(120, 90)
	wantSize := fyne.NewSize(320, 180)
	w.Canvas().Overlays().Add(dialogObj)
	dialogObj.Move(wantPos)
	dialogObj.Resize(wantSize)

	ov.Hide()

	list := w.Canvas().Overlays().List()
	if len(list) != 1 {
		t.Fatalf("expected 1 preserved overlay, got %d", len(list))
	}
	if list[0] != dialogObj {
		t.Fatalf("expected dialogObj to remain on overlay stack")
	}
	if list[0].Position() != wantPos || list[0].Size() != wantSize {
		t.Fatalf("preserved overlay geometry = (pos=%v, size=%v), want (pos=%v, size=%v)",
			list[0].Position(), list[0].Size(), wantPos, wantSize)
	}
}
