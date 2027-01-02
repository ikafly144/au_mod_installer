package uicommon

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

var _ dialog.Dialog = (*ClosableDialog)(nil)

// ClosableDialog is a modal dialog with a title header, top-right close ("×") button,
// separator, and no bottom action button bar.
type ClosableDialog struct {
	popup       *widget.PopUp
	titleLabel  *widget.Label
	closeBtn    *widget.Button
	desiredSize fyne.Size
	closed      bool
	onClosed    func()
}

// NewClosableDialog creates a modal dialog with a top-right "×" close button on the title row.
func NewClosableDialog(title string, content fyne.CanvasObject, parent fyne.Window) *ClosableDialog {
	d := &ClosableDialog{}

	titleLabel := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	titleLabel.Truncation = fyne.TextTruncateEllipsis
	d.titleLabel = titleLabel

	closeBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() {
		d.Hide()
	})
	closeBtn.Importance = widget.LowImportance
	d.closeBtn = closeBtn

	header := container.NewVBox(
		container.NewBorder(nil, nil, nil, closeBtn, titleLabel),
		widget.NewSeparator(),
	)
	body := container.NewPadded(
		container.NewBorder(header, nil, nil, nil, content),
	)

	if parent != nil && parent.Canvas() != nil {
		d.popup = widget.NewModalPopUp(body, parent.Canvas())
	}
	return d
}

// Show displays the dialog centered on the parent window.
func (d *ClosableDialog) Show() {
	if d == nil || d.popup == nil {
		return
	}
	d.closed = false
	if !d.desiredSize.IsZero() {
		d.popup.Resize(maxDialogSize(d.desiredSize, d.MinSize()))
	}
	d.popup.Show()
}

// Hide closes the dialog and invokes any registered OnClosed callback once.
func (d *ClosableDialog) Hide() {
	if d == nil || d.popup == nil {
		return
	}
	if d.closed {
		return
	}
	d.closed = true
	d.popup.Hide()
	if d.onClosed != nil {
		d.onClosed()
	}
}

// Dismiss closes the dialog without any affirmative action.
func (d *ClosableDialog) Dismiss() {
	d.Hide()
}

// SetDismissText is a no-op because ClosableDialog uses an icon-only close button.
func (d *ClosableDialog) SetDismissText(string) {}

// SetOnClosed registers a callback invoked when the dialog closes.
// Multiple calls chain callbacks in registration order.
func (d *ClosableDialog) SetOnClosed(closed func()) {
	if d == nil {
		return
	}
	prev := d.onClosed
	d.onClosed = func() {
		if prev != nil {
			prev()
		}
		if closed != nil {
			closed()
		}
	}
}

// Refresh redraws the dialog popup.
func (d *ClosableDialog) Refresh() {
	if d == nil || d.popup == nil {
		return
	}
	d.popup.Refresh()
}

// Resize resizes the dialog, clamping to its minimum size.
func (d *ClosableDialog) Resize(size fyne.Size) {
	if d == nil {
		return
	}
	clamped := maxDialogSize(size, d.MinSize())
	d.desiredSize = clamped
	if d.popup != nil {
		d.popup.Resize(clamped)
		if d.popup.Canvas != nil {
			for _, overlay := range d.popup.Canvas.Overlays().List() {
				overlay.Refresh()
			}
		}
	}
}

// MinSize returns the minimum size of the dialog.
func (d *ClosableDialog) MinSize() fyne.Size {
	if d == nil || d.popup == nil {
		return fyne.NewSquareSize(1)
	}
	return d.popup.MinSize()
}

func maxDialogSize(a, b fyne.Size) fyne.Size {
	return fyne.NewSize(
		fyne.Max(a.Width, b.Width),
		fyne.Max(a.Height, b.Height),
	)
}
