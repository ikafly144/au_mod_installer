package launcher

import (
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedCrewAssetsDecode(t *testing.T) {
	crewFrames, err := decodeSpriteFrames(embeddedCrewBaseBytes)
	require.NoError(t, err)
	require.Len(t, crewFrames, 1)
	assert.Equal(t, 165, crewFrames[0].Bounds().Dx())
	assert.Equal(t, 211, crewFrames[0].Bounds().Dy())

	ghostFrames, err := decodeSpriteFrames(embeddedGhostBaseBytes)
	require.NoError(t, err)
	require.Len(t, ghostFrames, 1)
	assert.Equal(t, 188, ghostFrames[0].Bounds().Dx())
	assert.Equal(t, 221, ghostFrames[0].Bounds().Dy())
}

func TestResolveCrewPalette(t *testing.T) {
	// Unlinked always resolves to neutral gray.
	assert.Equal(t, unlinkedCrewColor, resolveCrewPalette(false, 0, "#FF0000", "#880000"))

	// Vanilla 0..17 range.
	require.Len(t, vanillaCrewColors, 18)
	assert.Equal(t, vanillaCrewColors[0], resolveCrewPalette(true, 0, "", ""))
	assert.Equal(t, vanillaCrewColors[17], resolveCrewPalette(true, 17, "", ""))

	// Out-of-range without hex falls back to neutral gray.
	assert.Equal(t, unlinkedCrewColor, resolveCrewPalette(true, 99, "", ""))
	assert.Equal(t, unlinkedCrewColor, resolveCrewPalette(true, -1, "", ""))

	// Both hex overrides take precedence even for modded color IDs.
	custom := resolveCrewPalette(true, 42, "#aa33ff", "#551188")
	assert.Equal(t, color.NRGBA{R: 0xAA, G: 0x33, B: 0xFF, A: 255}, custom.Body)
	assert.Equal(t, color.NRGBA{R: 0x55, G: 0x11, B: 0x88, A: 255}, custom.Shadow)

	// Body-only hex derives a darker shadow.
	bodyOnly := resolveCrewPalette(true, 42, "#646464", "")
	assert.Equal(t, color.NRGBA{R: 100, G: 100, B: 100, A: 255}, bodyOnly.Body)
	assert.Equal(t, color.NRGBA{R: 62, G: 62, B: 62, A: 255}, bodyOnly.Shadow)

	// Shadow-only hex keeps vanilla body when colorID is valid, or lightens shadow when modded.
	shadowVanilla := resolveCrewPalette(true, 1, "", "#102030")
	assert.Equal(t, vanillaCrewColors[1].Body, shadowVanilla.Body)
	assert.Equal(t, color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 255}, shadowVanilla.Shadow)

	shadowMod := resolveCrewPalette(true, 42, "", "#646464")
	assert.Equal(t, color.NRGBA{R: 145, G: 145, B: 145, A: 255}, shadowMod.Body)
}

func TestTintCrewPixel(t *testing.T) {
	body := color.NRGBA{R: 197, G: 17, B: 17, A: 255}
	shadow := color.NRGBA{R: 19, G: 46, B: 209, A: 255}
	visor := defaultVisorColor

	// Transparent stays transparent.
	assert.Equal(t, color.NRGBA{}, tintCrewPixel(color.NRGBA{R: 255, G: 0, B: 0, A: 0}, body, shadow, visor, 1.0))

	// Pure red maps to body color.
	redOut := tintCrewPixel(color.NRGBA{R: 255, G: 0, B: 0, A: 255}, body, shadow, visor, 1.0)
	assert.InDelta(t, body.R, redOut.R, 2)
	assert.InDelta(t, body.G, redOut.G, 2)
	assert.InDelta(t, body.B, redOut.B, 2)
	assert.Equal(t, uint8(255), redOut.A)

	// Pure blue maps to shadow color.
	blueOut := tintCrewPixel(color.NRGBA{R: 0, G: 0, B: 255, A: 255}, body, shadow, visor, 1.0)
	assert.InDelta(t, shadow.R, blueOut.R, 2)
	assert.InDelta(t, shadow.G, blueOut.G, 2)
	assert.InDelta(t, shadow.B, blueOut.B, 2)

	// Pure green maps to visor color.
	greenOut := tintCrewPixel(color.NRGBA{R: 0, G: 255, B: 0, A: 255}, body, shadow, visor, 1.0)
	assert.InDelta(t, visor.R, greenOut.R, 2)
	assert.InDelta(t, visor.G, greenOut.G, 2)
	assert.InDelta(t, visor.B, greenOut.B, 2)

	// Neutral white visor highlight and gray ground shadow stay neutral.
	whiteOut := tintCrewPixel(color.NRGBA{R: 255, G: 255, B: 255, A: 255}, body, shadow, visor, 1.0)
	assert.Equal(t, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, whiteOut)
	grayOut := tintCrewPixel(color.NRGBA{R: 64, G: 64, B: 64, A: 255}, body, shadow, visor, 1.0)
	assert.Equal(t, color.NRGBA{R: 64, G: 64, B: 64, A: 255}, grayOut)

	// Black crew stays dark on red mask (including slight VP8 bleed).
	black := vanillaCrewColors[6]
	blackOut := tintCrewPixel(color.NRGBA{R: 224, G: 16, B: 16, A: 255}, black.Body, black.Shadow, visor, 1.0)
	assert.Less(t, blackOut.R, uint8(90))
	assert.Less(t, blackOut.G, uint8(95))
	assert.Less(t, blackOut.B, uint8(105))

	// Ghost alpha scaling reduces opacity.
	ghostOut := tintCrewPixel(color.NRGBA{R: 255, G: 0, B: 0, A: 255}, body, shadow, visor, ghostAlphaScale)
	assert.InDelta(t, 255*ghostAlphaScale, ghostOut.A, 1)
}

func TestCrewSpriteCacheFramesAndLimit(t *testing.T) {
	cache := newCrewSpriteCache()

	crewKey := crewSpriteKey{linked: true, colorID: 0}
	crewFrames := cache.Frames(crewKey)
	require.Len(t, crewFrames, 1)
	assert.NotNil(t, cache.Frame(crewKey, 0))

	ghostKey := crewSpriteKey{linked: true, colorID: 0, ghost: true}
	ghostFrames := cache.Frames(ghostKey)
	require.Len(t, ghostFrames, ghostAnimFrameCount)
	assert.Equal(t, 221+ghostCanvasPadTopBot*2, ghostFrames[0].Bounds().Dy())
	assert.Same(t, ghostFrames[2], cache.Frame(ghostKey, ghostAnimFrameCount+2))

	// Cache evicts cleanly when exceeding crewSpriteCacheLimit.
	for i := range crewSpriteCacheLimit + 10 {
		_ = cache.Frames(crewSpriteKey{linked: true, colorID: i})
	}
	cache.mu.Lock()
	entryCount := len(cache.entries)
	cache.mu.Unlock()
	assert.LessOrEqual(t, entryCount, crewSpriteCacheLimit)
}
