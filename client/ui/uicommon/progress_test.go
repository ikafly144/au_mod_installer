package uicommon

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func TestFyneProgress_Lifecycle(t *testing.T) {
	test.NewTempApp(t)

	bar := widget.NewProgressBar()
	p := NewFyneProgress(bar)

	if p.Canvas() != bar {
		t.Fatal("Canvas() did not return underlying ProgressBar")
	}
	if p.Working() {
		t.Fatal("expected initial Working() to be false")
	}
	if !p.Start() {
		t.Fatal("expected first Start() to succeed")
	}
	if !p.Working() {
		t.Fatal("expected Working() to be true after Start()")
	}
	if p.Start() {
		t.Fatal("expected second Start() to return false while working")
	}

	p.SetValue(0.4)
	if got := p.GetValue(); got != 0.4 {
		t.Fatalf("GetValue() = %v, want 0.4", got)
	}

	p.Done()
	if p.Working() {
		t.Fatal("expected Working() to be false after Done()")
	}
	if got := p.GetValue(); got != 1.0 {
		t.Fatalf("GetValue() after Done() = %v, want 1.0", got)
	}
}
