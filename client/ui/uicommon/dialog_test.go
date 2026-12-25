package uicommon

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestClosableDialog_HeaderAndClose(t *testing.T) {
	app := test.NewApp()
	t.Cleanup(app.Quit)

	w := app.NewWindow("test")
	w.Resize(fyne.NewSize(640, 480))

	d := NewClosableDialog("Settings", widget.NewLabel("body"), w)
	if d.titleLabel == nil || d.titleLabel.Text != "Settings" {
		t.Fatalf("titleLabel = %v, want Settings", d.titleLabel)
	}
	if d.titleLabel.Truncation != fyne.TextTruncateEllipsis {
		t.Fatalf("titleLabel.Truncation = %v, want TextTruncateEllipsis", d.titleLabel.Truncation)
	}
	if d.closeBtn == nil || d.closeBtn.Importance != widget.LowImportance {
		t.Fatalf("closeBtn = %v, want LowImportance button", d.closeBtn)
	}

	closedCount := 0
	d.SetOnClosed(func() {
		closedCount++
	})

	d.Resize(fyne.NewSize(420, 300))
	d.Show()

	test.Tap(d.closeBtn)
	if closedCount != 1 {
		t.Fatalf("closedCount = %d after tap, want 1", closedCount)
	}

	// Subsequent Hide/Dismiss should not double-fire OnClosed.
	d.Dismiss()
	if closedCount != 1 {
		t.Fatalf("closedCount = %d after second Dismiss, want 1", closedCount)
	}
}
