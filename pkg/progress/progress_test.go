package progress

import (
	"bytes"
	"errors"
	"sync"
	"testing"
)

type fakeProgress struct {
	mu      sync.Mutex
	working bool
	value   float64
}

func (f *fakeProgress) SetValue(value float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.value = value
}

func (f *fakeProgress) Done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.value = 1.0
	f.working = false
}

func (f *fakeProgress) Start() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.working {
		return false
	}
	f.working = true
	return true
}

func (f *fakeProgress) Working() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.working
}

func (f *fakeProgress) GetValue() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.value
}

func TestPhaseProgress_LifecycleAndClamping(t *testing.T) {
	parent := &fakeProgress{}
	phase := NewPhaseProgress(parent, 0.2, 0.5)

	if phase.Working() {
		t.Fatal("expected initial Working() to be false")
	}
	if !phase.Start() {
		t.Fatal("expected first Start() to succeed")
	}
	if !phase.Working() {
		t.Fatal("expected Working() to be true after Start()")
	}
	if phase.Start() {
		t.Fatal("expected second Start() to return false while working")
	}

	phase.SetValue(0.5)
	if got := parent.GetValue(); got != 0.45 {
		t.Fatalf("parent value = %v, want 0.45", got)
	}
	if got := phase.GetValue(); got != 0.5 {
		t.Fatalf("phase value = %v, want 0.5", got)
	}

	phase.SetValue(-1.0)
	if got := parent.GetValue(); got != 0.2 {
		t.Fatalf("parent value after negative clamp = %v, want 0.2", got)
	}
	phase.SetValue(2.0)
	if got := parent.GetValue(); got != 0.7 {
		t.Fatalf("parent value after upper clamp = %v, want 0.7", got)
	}

	parent.SetValue(0.1)
	if got := phase.GetValue(); got != 0.0 {
		t.Fatalf("phase GetValue lower clamp = %v, want 0.0", got)
	}
	parent.SetValue(0.9)
	if got := phase.GetValue(); got != 1.0 {
		t.Fatalf("phase GetValue upper clamp = %v, want 1.0", got)
	}

	phase.Done()
	if phase.Working() {
		t.Fatal("expected Working() to be false after Done()")
	}
	if got := parent.GetValue(); got != 0.7 {
		t.Fatalf("parent value after Done() = %v, want 0.7", got)
	}
}

func TestPhaseProgress_NilParentAndNonPositiveScale(t *testing.T) {
	p := NewPhaseProgress(nil, 0.2, 0.5)
	p.SetValue(0.5)
	p.Done()
	if got := p.GetValue(); got != 0 {
		t.Fatalf("GetValue with nil parent = %v, want 0", got)
	}

	parent := &fakeProgress{value: 0.8}
	zeroScale := NewPhaseProgress(parent, 0.2, 0)
	if got := zeroScale.GetValue(); got != 0 {
		t.Fatalf("GetValue with zero scale = %v, want 0", got)
	}
}

type failingWriter struct {
	n   int
	err error
}

func (f failingWriter) Write([]byte) (int, error) {
	return f.n, f.err
}

func TestProgressWriter_WriteCompleteAndEdges(t *testing.T) {
	var buf bytes.Buffer
	prog := &fakeProgress{}
	pw := NewProgressWriter(0.2, 0.6, 10, prog, nil)

	pw.SetWriter(&buf)
	n, err := pw.Write([]byte("12345"))
	if err != nil || n != 5 {
		t.Fatalf("Write() = (%d, %v), want (5, nil)", n, err)
	}
	if got := buf.String(); got != "12345" {
		t.Fatalf("buffer = %q, want %q", got, "12345")
	}
	if got := prog.GetValue(); got != 0.5 {
		t.Fatalf("progress = %v, want 0.5", got)
	}

	// Exceeding goal clamps at start + scale.
	n, err = pw.Write([]byte("67890123"))
	if err != nil || n != 8 {
		t.Fatalf("Write() = (%d, %v), want (8, nil)", n, err)
	}
	if got := prog.GetValue(); got != 0.8 {
		t.Fatalf("progress clamped = %v, want 0.8", got)
	}

	// Writer error is forwarded and partial bytes are counted.
	sentinel := errors.New("write boom")
	pw2 := NewProgressWriter(0.0, 1.0, 10, prog, failingWriter{n: 3, err: sentinel})
	n, err = pw2.Write([]byte("abcdef"))
	if !errors.Is(err, sentinel) || n != 3 {
		t.Fatalf("Write() = (%d, %v), want (3, %v)", n, err, sentinel)
	}
	if got := prog.GetValue(); got != 0.3 {
		t.Fatalf("progress after partial write = %v, want 0.3", got)
	}

	// Nil writer & zero goal do not panic or change progress.
	prog.SetValue(0.25)
	pw3 := NewProgressWriter(0.1, 0.5, 0, prog, nil)
	n, err = pw3.Write([]byte("ignored"))
	if err != nil || n != 0 {
		t.Fatalf("Write() with nil writer = (%d, %v), want (0, nil)", n, err)
	}
	if got := prog.GetValue(); got != 0.25 {
		t.Fatalf("progress with zero goal = %v, want 0.25", got)
	}

	// Nil progress does not panic.
	pw4 := NewProgressWriter(0.1, 0.5, 10, nil, &buf)
	if _, err := pw4.Write([]byte("x")); err != nil {
		t.Fatalf("Write() with nil progress error = %v", err)
	}
	pw4.Complete()

	pw3.Complete()
	if got := prog.GetValue(); got != 0.6 {
		t.Fatalf("progress after Complete() = %v, want 0.6", got)
	}
}
