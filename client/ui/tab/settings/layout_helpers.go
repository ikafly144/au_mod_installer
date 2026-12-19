package settings

import (
	"math"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	settingsNavMinWidth        = float32(168)
	settingsLabelColumnWidth   = float32(148)
	settingsRowTwoColThreshold = float32(360)
	settingsSliderValueWidth   = float32(84)
	settingsControlMinWidth    = float32(140)
)

type settingsPageRefresher struct {
	scroll  *container.Scroll
	content *fyne.Container
	pending atomic.Bool
}

func (r *settingsPageRefresher) Request() {
	if r == nil {
		return
	}
	if !r.pending.CompareAndSwap(false, true) {
		return
	}
	fyne.Do(func() {
		r.pending.Store(false)
		if r.content != nil {
			r.content.Refresh()
		}
		if r.scroll != nil {
			r.scroll.Refresh()
		}
	})
}

func fixedWidthBox(width float32, obj fyne.CanvasObject) *fyne.Container {
	sizer := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	sizer.FillColor = nil
	sizer.StrokeColor = nil
	sizer.SetMinSize(fyne.NewSize(width, 0))
	return container.NewStack(sizer, obj)
}

func newHintLabel(text string) *widget.Label {
	lbl := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Italic: true})
	lbl.Wrapping = fyne.TextWrapWord
	return lbl
}

type settingsRowLayout struct {
	lastWidth       float32
	lastHeight      float32
	onHeightChanged func()
}

func settingsEntry(title string, content fyne.CanvasObject) fyne.CanvasObject {
	return settingsEntryWithRefresh(title, content, nil)
}

func settingsEntryWithRefresh(title string, content fyne.CanvasObject, onHeightChanged func()) fyne.CanvasObject {
	label := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	label.Wrapping = fyne.TextWrapWord
	return container.New(&settingsRowLayout{
		onHeightChanged: onHeightChanged,
	}, label, content)
}

func (l *settingsRowLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 2 {
		return
	}
	label := objects[0]
	control := objects[1]
	pad := theme.Padding()

	var neededH float32
	if size.Width < settingsRowTwoColThreshold {
		labelW := max(0, size.Width)
		label.Resize(fyne.NewSize(labelW, label.Size().Height))
		labelH := label.MinSize().Height
		label.Resize(fyne.NewSize(labelW, labelH))
		label.Move(fyne.NewPos(0, 0))

		ctrlH := control.MinSize().Height
		control.Resize(fyne.NewSize(labelW, ctrlH))
		control.Move(fyne.NewPos(0, labelH+pad/2))

		neededH = labelH + pad/2 + ctrlH
	} else {
		labelW := settingsLabelColumnWidth
		label.Resize(fyne.NewSize(labelW, label.Size().Height))
		labelH := label.MinSize().Height

		ctrlX := labelW + pad*2
		ctrlW := max(0, size.Width-ctrlX)
		ctrlH := control.MinSize().Height

		neededH = max(labelH, ctrlH)
		label.Resize(fyne.NewSize(labelW, labelH))
		label.Move(fyne.NewPos(0, (neededH-labelH)/2))

		control.Resize(fyne.NewSize(ctrlW, ctrlH))
		control.Move(fyne.NewPos(ctrlX, (neededH-ctrlH)/2))
	}

	l.lastWidth = size.Width
	if math.Abs(float64(neededH-l.lastHeight)) > 0.5 {
		l.lastHeight = neededH
		if l.onHeightChanged != nil {
			l.onHeightChanged()
		}
	}
}

func (l *settingsRowLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) < 2 {
		return fyne.NewSize(0, 0)
	}
	label := objects[0]
	control := objects[1]
	ctrlMin := control.MinSize()
	minW := max(settingsControlMinWidth, ctrlMin.Width)
	minH := l.lastHeight
	if minH <= 0 {
		minH = max(label.MinSize().Height, ctrlMin.Height)
	}
	return fyne.NewSize(minW, minH)
}

type labeledSlider struct {
	slider *widget.Slider
	label  *widget.Label
	row    *fyne.Container
	format func(float64) string
	cb     func(float64)
}

func newLabeledSlider(minVal, maxVal, step float64, format func(float64) string) *labeledSlider {
	ls := &labeledSlider{
		slider: widget.NewSlider(minVal, maxVal),
		label:  widget.NewLabel(format(minVal)),
		format: format,
	}
	ls.slider.Step = step
	ls.label.Alignment = fyne.TextAlignTrailing
	ls.label.TextStyle = fyne.TextStyle{Monospace: true}
	ls.row = container.NewBorder(nil, nil, nil, fixedWidthBox(settingsSliderValueWidth, ls.label), ls.slider)
	ls.slider.OnChanged = func(v float64) {
		ls.label.SetText(ls.format(v))
		if ls.cb != nil {
			ls.cb(v)
		}
	}
	return ls
}

func (ls *labeledSlider) SetValue(v float64) {
	ls.slider.SetValue(v)
	ls.label.SetText(ls.format(v))
}

type wrapRowLayout struct {
	lastHeight      float32
	onHeightChanged func()
}

func newWrapRow(onHeightChanged func(), objects ...fyne.CanvasObject) *fyne.Container {
	return container.New(&wrapRowLayout{
		onHeightChanged: onHeightChanged,
	}, objects...)
}

func (l *wrapRowLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	pad := theme.Padding()
	var x, y, rowH float32
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		minS := obj.MinSize()
		w := minS.Width
		if size.Width > 0 && w > size.Width {
			w = size.Width
		}
		h := minS.Height
		if x > 0 && x+w > size.Width {
			x = 0
			y += rowH + pad
			rowH = 0
		}
		obj.Move(fyne.NewPos(x, y))
		obj.Resize(fyne.NewSize(w, h))
		x += w + pad
		if h > rowH {
			rowH = h
		}
	}
	neededH := y + rowH
	if math.Abs(float64(neededH-l.lastHeight)) > 0.5 {
		l.lastHeight = neededH
		if l.onHeightChanged != nil {
			l.onHeightChanged()
		}
	}
}

func (l *wrapRowLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var maxW, maxH float32
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		minS := obj.MinSize()
		if minS.Width > maxW {
			maxW = minS.Width
		}
		if minS.Height > maxH {
			maxH = minS.Height
		}
	}
	minH := l.lastHeight
	if minH <= 0 {
		minH = maxH
	}
	return fyne.NewSize(maxW, minH)
}

type wrappedCheck struct {
	widget.BaseWidget
	check           *widget.Check
	label           *widget.Label
	onHeightChanged func()
	lastHeight      float32
}

var (
	_ fyne.Widget        = (*wrappedCheck)(nil)
	_ fyne.Tappable      = (*wrappedCheck)(nil)
	_ fyne.Disableable   = (*wrappedCheck)(nil)
	_ desktop.Cursorable = (*wrappedCheck)(nil)
)

func newWrappedCheck(text string, onChanged func(bool), onHeightChanged func()) *wrappedCheck {
	chk := widget.NewCheck("", onChanged)
	return newWrappedCheckFor(chk, text, onHeightChanged)
}

func newWrappedCheckFor(existing *widget.Check, text string, onHeightChanged func()) *wrappedCheck {
	existing.Text = ""
	existing.Refresh()
	lbl := widget.NewLabel(text)
	lbl.Wrapping = fyne.TextWrapWord
	w := &wrappedCheck{
		check:           existing,
		label:           lbl,
		onHeightChanged: onHeightChanged,
	}
	if existing.Disabled() {
		w.label.Importance = widget.LowImportance
	}
	w.ExtendBaseWidget(w)
	return w
}

func (w *wrappedCheck) SetChecked(checked bool) {
	w.check.SetChecked(checked)
}

func (w *wrappedCheck) Checked() bool {
	return w.check.Checked
}

func (w *wrappedCheck) SetOnChanged(fn func(bool)) {
	w.check.OnChanged = fn
}

func (w *wrappedCheck) Enable() {
	w.check.Enable()
	w.label.Importance = widget.MediumImportance
	w.label.Refresh()
}

func (w *wrappedCheck) Disable() {
	w.check.Disable()
	w.label.Importance = widget.LowImportance
	w.label.Refresh()
}

func (w *wrappedCheck) Disabled() bool {
	return w.check.Disabled()
}

func (w *wrappedCheck) Tapped(*fyne.PointEvent) {
	if w.Disabled() {
		return
	}
	w.check.SetChecked(!w.check.Checked)
}

func (w *wrappedCheck) Cursor() desktop.Cursor {
	if w.Disabled() {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}

func (w *wrappedCheck) CreateRenderer() fyne.WidgetRenderer {
	return &wrappedCheckRenderer{w: w}
}

type wrappedCheckRenderer struct {
	w *wrappedCheck
}

func (r *wrappedCheckRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.w.check, r.w.label}
}

func (r *wrappedCheckRenderer) Destroy() {}

func (r *wrappedCheckRenderer) Refresh() {
	r.w.check.Refresh()
	r.w.label.Refresh()
}

func (r *wrappedCheckRenderer) Layout(size fyne.Size) {
	checkSize := r.w.check.MinSize()
	labelW := max(0, size.Width-checkSize.Width)
	r.w.label.Resize(fyne.NewSize(labelW, r.w.label.Size().Height))
	labelH := r.w.label.MinSize().Height
	rowH := max(checkSize.Height, labelH)

	r.w.check.Resize(checkSize)
	checkY := float32(0)
	if labelH <= checkSize.Height {
		checkY = (rowH - checkSize.Height) / 2
	}
	r.w.check.Move(fyne.NewPos(0, checkY))

	r.w.label.Resize(fyne.NewSize(labelW, labelH))
	r.w.label.Move(fyne.NewPos(checkSize.Width, (rowH-labelH)/2))

	if math.Abs(float64(rowH-r.w.lastHeight)) > 0.5 {
		r.w.lastHeight = rowH
		if r.w.onHeightChanged != nil {
			r.w.onHeightChanged()
		}
	}
}

func (r *wrappedCheckRenderer) MinSize() fyne.Size {
	checkSize := r.w.check.MinSize()
	minH := max(checkSize.Height, r.w.lastHeight)
	return fyne.NewSize(checkSize.Width+60, minH)
}
