package settings

import (
	"fmt"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSettingsRowAlignsControlsInWideModeAndStacksInNarrowMode(t *testing.T) {
	_ = test.NewApp()
	defer test.NewApp()

	shortCtrl := widget.NewSelect([]string{"A", "B"}, nil)
	longCtrl := widget.NewSelect([]string{"A", "B"}, nil)

	shortRow := settingsEntry("入力音量", shortCtrl).(*fyne.Container)
	longRow := settingsEntry("プッシュ・トゥ・トーク解除遅延", longCtrl).(*fyne.Container)

	assert.LessOrEqual(t, shortRow.MinSize().Width, float32(240))
	assert.LessOrEqual(t, longRow.MinSize().Width, float32(240))

	// Wide mode: both controls share exact same X and Width regardless of label length.
	shortRow.Resize(fyne.NewSize(460, 48))
	longRow.Resize(fyne.NewSize(460, 48))
	assert.InDelta(t, shortCtrl.Position().X, longCtrl.Position().X, 0.5)
	assert.InDelta(t, shortCtrl.Size().Width, longCtrl.Size().Width, 0.5)
	assert.Greater(t, shortCtrl.Position().X, settingsLabelColumnWidth)

	// Narrow mode: label stacks above full-width control.
	longRow.Resize(fyne.NewSize(300, 80))
	longLabel := longRow.Objects[0]
	assert.Greater(t, longCtrl.Position().Y, longLabel.Position().Y)
	assert.InDelta(t, float32(300), longCtrl.Size().Width, 0.5)
}

func TestLabeledSliderFixedValueWidth(t *testing.T) {
	_ = test.NewApp()

	s1 := newLabeledSlider(0, 200, 1, func(v float64) string { return fmt.Sprintf("%.0f%%", v) })
	s2 := newLabeledSlider(-100, 0, 1, func(v float64) string { return fmt.Sprintf("%.0f dB", v) })
	s1.SetValue(5)
	s2.SetValue(-100)

	s1.row.Resize(fyne.NewSize(300, 36))
	s2.row.Resize(fyne.NewSize(300, 36))

	initialWidth := s1.slider.Size().Width
	assert.InDelta(t, initialWidth, s2.slider.Size().Width, 0.5)

	s1.SetValue(200)
	s1.row.Resize(fyne.NewSize(300, 36))
	assert.InDelta(t, initialWidth, s1.slider.Size().Width, 0.5)
}

func TestWrapRowLayoutCompactMinWidthAndWrapping(t *testing.T) {
	_ = test.NewApp()

	b1 := widget.NewButton("Discordから設定を取り込む", nil)
	b2 := widget.NewButton("ボイス診断情報を開く", nil)
	row := newWrapRow(nil, b1, b2)

	maxSingle := max(b1.MinSize().Width, b2.MinSize().Width)
	sumBoth := b1.MinSize().Width + b2.MinSize().Width
	assert.InDelta(t, maxSingle, row.MinSize().Width, 0.5)
	assert.Less(t, row.MinSize().Width, sumBoth)

	// Wide: single line.
	row.Resize(fyne.NewSize(sumBoth+40, 80))
	assert.InDelta(t, b1.Position().Y, b2.Position().Y, 0.5)
	assert.Greater(t, b2.Position().X, b1.Position().X)

	// Narrow: wraps onto 2 rows.
	row.Resize(fyne.NewSize(maxSingle+10, 120))
	assert.Greater(t, b2.Position().Y, b1.Position().Y)
	assert.InDelta(t, float32(0), b2.Position().X, 0.5)
}

func TestWrappedCheckCompactWidthAndDisable(t *testing.T) {
	_ = test.NewApp()

	var toggled bool
	wc := newWrappedCheck("監視カメラ越しに周辺の声を聞けるようにするとても長いチェックボックスラベル", func(v bool) {
		toggled = v
	}, nil)
	require.NotNil(t, wc)
	assert.Less(t, wc.MinSize().Width, float32(140))

	wc.Resize(fyne.NewSize(260, 48))
	assert.False(t, wc.Checked())
	wc.Tapped(&fyne.PointEvent{})
	assert.True(t, wc.Checked())
	assert.True(t, toggled)

	wc.Disable()
	assert.True(t, wc.Disabled())
	assert.Equal(t, widget.LowImportance, wc.label.Importance)
	wc.Tapped(&fyne.PointEvent{})
	assert.True(t, wc.Checked(), "disabled wrappedCheck must ignore taps")

	wc.Enable()
	assert.Equal(t, widget.MediumImportance, wc.label.Importance)
	wc.Tapped(&fyne.PointEvent{})
	assert.False(t, wc.Checked())
}
