package uicommon

import (
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/pkg/progress"
)

var _ progress.Progress = (*FyneProgress)(nil)

// FyneProgress adapts a Fyne ProgressBar to the UI-agnostic progress.Progress interface.
type FyneProgress struct {
	l        sync.Mutex
	working  bool
	progress *widget.ProgressBar
	bind     binding.Float
}

// NewFyneProgress binds a newly created float binding to bar and returns a FyneProgress.
func NewFyneProgress(bar *widget.ProgressBar) *FyneProgress {
	bind := binding.NewFloat()
	bar.Bind(bind)
	return &FyneProgress{
		progress: bar,
		bind:     bind,
	}
}

func (p *FyneProgress) SetValue(value float64) {
	_ = p.bind.Set(value)
}

func (p *FyneProgress) Done() {
	p.l.Lock()
	defer p.l.Unlock()
	p.SetValue(1.0)
	p.working = false
}

func (p *FyneProgress) Canvas() fyne.CanvasObject {
	return p.progress
}

func (p *FyneProgress) Start() bool {
	p.l.Lock()
	defer p.l.Unlock()
	if p.working {
		return false
	}
	p.working = true
	return true
}

func (p *FyneProgress) Working() bool {
	p.l.Lock()
	defer p.l.Unlock()
	return p.working
}

func (p *FyneProgress) GetValue() float64 {
	val, _ := p.bind.Get()
	return val
}
