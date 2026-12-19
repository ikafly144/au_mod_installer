package audiotest

import (
	"math"
	"sync"
)

const (
	SampleRate = 48000
	minDBFS    = -100.0
	meterMinDB = -60.0
)

// ComputePCM16Level computes a normalized meter level [0, 1] and dBFS [-100, 0]
// from interleaved or mono 16-bit PCM samples after applying linear gain.
func ComputePCM16Level(samples []int16, gain float32) (level01 float64, dBFS float64) {
	if len(samples) == 0 || gain <= 0 {
		return 0, minDBFS
	}
	var sumSq float64
	g := float64(gain)
	for _, s := range samples {
		v := float64(s) * g
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		sumSq += v * v
	}
	rms := math.Sqrt(sumSq / float64(len(samples)))
	if rms <= 0.0001 {
		return 0, minDBFS
	}
	db := 20.0 * math.Log10(rms/32768.0)
	if db < minDBFS {
		db = minDBFS
	} else if db > 0 {
		db = 0
	}
	norm := (db - meterMinDB) / (0 - meterMinDB)
	if norm < 0 {
		norm = 0
	} else if norm > 1 {
		norm = 1
	}
	return norm, db
}

// GenerateTestChimePCM16 generates a gentle 3-note stereo 16-bit PCM chime
// (A4, C#5, E5) suitable for speaker/headset verification.
func GenerateTestChimePCM16(sampleRate int, volumeScale float32) []int16 {
	if sampleRate <= 0 {
		sampleRate = SampleRate
	}
	if volumeScale < 0 {
		volumeScale = 0
	} else if volumeScale > 2.0 {
		volumeScale = 2.0
	}

	notes := []float64{440.0, 554.37, 659.25} // A major triad
	noteFrames := sampleRate * 220 / 1000
	gapFrames := sampleRate * 30 / 1000
	fadeFrames := sampleRate * 15 / 1000
	totalFrames := len(notes)*(noteFrames+gapFrames) + gapFrames

	out := make([]int16, totalFrames*2) // stereo interleaved
	amp := 0.35 * float64(volumeScale) * 32767.0
	if amp > 32767.0 {
		amp = 32767.0
	}

	cursor := 0
	for _, freq := range notes {
		for i := 0; i < noteFrames; i++ {
			env := 1.0
			if i < fadeFrames {
				env = math.Sin((float64(i) / float64(fadeFrames)) * (math.Pi / 2))
			} else if i > noteFrames-fadeFrames {
				rem := noteFrames - i
				env = math.Sin((float64(rem) / float64(fadeFrames)) * (math.Pi / 2))
			}
			// Gentle exponential decay inside each chime note.
			decay := math.Exp(-2.2 * float64(i) / float64(noteFrames))
			val := amp * env * decay * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate))
			sample := clampInt16(val)
			idx := (cursor + i) * 2
			out[idx] = sample
			out[idx+1] = sample
		}
		cursor += noteFrames + gapFrames
	}
	return out
}

func clampInt16(v float64) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(math.Round(v))
}

// pcmRingBuffer is a bounded thread-safe ring buffer of mono int16 samples
// used for low-latency microphone loopback playback.
type pcmRingBuffer struct {
	mu    sync.Mutex
	buf   []int16
	read  int
	write int
	count int
}

func newPCMRingBuffer(capacity int) *pcmRingBuffer {
	if capacity <= 0 {
		capacity = SampleRate / 5 // 200ms
	}
	return &pcmRingBuffer{
		buf: make([]int16, capacity),
	}
}

func (r *pcmRingBuffer) Write(samples []int16) {
	if len(samples) == 0 {
		return
	}
	r.mu.Lock()
	capLen := len(r.buf)
	for _, s := range samples {
		r.buf[r.write] = s
		r.write++
		if r.write >= capLen {
			r.write = 0
		}
		if r.count < capLen {
			r.count++
		} else {
			// Overwrite oldest sample on overflow to keep latency bounded.
			r.read++
			if r.read >= capLen {
				r.read = 0
			}
		}
	}
	r.mu.Unlock()
}

func (r *pcmRingBuffer) Read(dst []int16) int {
	if len(dst) == 0 {
		return 0
	}
	r.mu.Lock()
	n := min(len(dst), r.count)
	capLen := len(r.buf)
	for i := 0; i < n; i++ {
		dst[i] = r.buf[r.read]
		r.read++
		if r.read >= capLen {
			r.read = 0
		}
	}
	r.count -= n
	r.mu.Unlock()
	return n
}

func (r *pcmRingBuffer) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *pcmRingBuffer) Reset() {
	r.mu.Lock()
	r.read = 0
	r.write = 0
	r.count = 0
	r.mu.Unlock()
}
