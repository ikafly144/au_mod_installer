package audiotest

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputePCM16Level(t *testing.T) {
	level, db := ComputePCM16Level(nil, 1.0)
	assert.Equal(t, 0.0, level)
	assert.Equal(t, -100.0, db)

	silence := make([]int16, 480)
	level, db = ComputePCM16Level(silence, 1.0)
	assert.Equal(t, 0.0, level)
	assert.Equal(t, -100.0, db)

	// Full-scale sine wave has RMS ~ 1/sqrt(2) => ~ -3.01 dBFS
	sine := make([]int16, 4800)
	for i := range sine {
		sine[i] = int16(math.Round(32767.0 * math.Sin(2*math.Pi*440*float64(i)/SampleRate)))
	}
	level, db = ComputePCM16Level(sine, 1.0)
	assert.InDelta(t, -3.01, db, 0.2)
	assert.InDelta(t, 0.95, level, 0.02)

	// Half gain reduces level by ~6 dB
	_, dbHalf := ComputePCM16Level(sine, 0.5)
	assert.InDelta(t, db-6.02, dbHalf, 0.25)

	// Zero gain yields silence
	levelZero, dbZero := ComputePCM16Level(sine, 0)
	assert.Equal(t, 0.0, levelZero)
	assert.Equal(t, -100.0, dbZero)
}

func TestGenerateTestChimePCM16(t *testing.T) {
	pcm := GenerateTestChimePCM16(SampleRate, 1.0)
	require.NotEmpty(t, pcm)
	assert.Zero(t, len(pcm)%2, "stereo chime must have even sample count")

	var maxAbs int16
	for _, s := range pcm {
		if s == -32768 {
			maxAbs = 32767
			continue
		}
		if s < 0 {
			s = -s
		}
		if s > maxAbs {
			maxAbs = s
		}
	}
	assert.Greater(t, maxAbs, int16(1000))
	assert.LessOrEqual(t, maxAbs, int16(15000))

	quiet := GenerateTestChimePCM16(SampleRate, 0.0)
	for _, s := range quiet {
		assert.Equal(t, int16(0), s)
	}
}

func TestPCMRingBuffer(t *testing.T) {
	rb := newPCMRingBuffer(8)
	rb.Write([]int16{1, 2, 3, 4, 5})
	assert.Equal(t, 5, rb.Len())

	dst := make([]int16, 3)
	n := rb.Read(dst)
	assert.Equal(t, 3, n)
	assert.Equal(t, []int16{1, 2, 3}, dst)
	assert.Equal(t, 2, rb.Len())

	// Overflow should drop oldest samples and keep newest 8
	rb.Write([]int16{6, 7, 8, 9, 10, 11, 12})
	assert.Equal(t, 8, rb.Len())

	all := make([]int16, 10)
	n = rb.Read(all)
	assert.Equal(t, 8, n)
	assert.Equal(t, []int16{5, 6, 7, 8, 9, 10, 11, 12}, all[:n])
	assert.Equal(t, 0, rb.Len())

	rb.Write([]int16{1, 2})
	rb.Reset()
	assert.Equal(t, 0, rb.Len())
}
