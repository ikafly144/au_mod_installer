package launcher

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	_ "image/png"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed assets/crew_base.png
var embeddedCrewBaseBytes []byte

//go:embed assets/ghost_base.png
var embeddedGhostBaseBytes []byte

const (
	ghostAnimFrameCount  = 8
	ghostAnimInterval    = 125 * time.Millisecond
	ghostAlphaScale      = 0.64
	crewSpriteCacheLimit = 64
	ghostBobAmplitudePx  = 3.0
	ghostCanvasPadTopBot = 4
)

type crewPaletteColor struct {
	Body   color.NRGBA
	Shadow color.NRGBA
}

var (
	defaultVisorColor = color.NRGBA{R: 149, G: 202, B: 220, A: 255}
	unlinkedCrewColor = crewPaletteColor{
		Body:   color.NRGBA{R: 136, G: 146, B: 158, A: 255},
		Shadow: color.NRGBA{R: 84, G: 94, B: 106, A: 255},
	}

	// Official Among Us vanilla 18-color fallback table (used when lobby-utils does not send live Palette colors).
	vanillaCrewColors = []crewPaletteColor{
		{Body: color.NRGBA{R: 197, G: 17, B: 17, A: 255}, Shadow: color.NRGBA{R: 122, G: 8, B: 56, A: 255}},      // 0 Red
		{Body: color.NRGBA{R: 19, G: 46, B: 209, A: 255}, Shadow: color.NRGBA{R: 9, G: 21, B: 142, A: 255}},      // 1 Blue
		{Body: color.NRGBA{R: 17, G: 127, B: 45, A: 255}, Shadow: color.NRGBA{R: 10, G: 77, B: 46, A: 255}},      // 2 Green
		{Body: color.NRGBA{R: 237, G: 84, B: 186, A: 255}, Shadow: color.NRGBA{R: 171, G: 43, B: 173, A: 255}},   // 3 Pink
		{Body: color.NRGBA{R: 239, G: 125, B: 13, A: 255}, Shadow: color.NRGBA{R: 179, G: 62, B: 21, A: 255}},    // 4 Orange
		{Body: color.NRGBA{R: 245, G: 245, B: 87, A: 255}, Shadow: color.NRGBA{R: 195, G: 136, B: 35, A: 255}},   // 5 Yellow
		{Body: color.NRGBA{R: 63, G: 71, B: 78, A: 255}, Shadow: color.NRGBA{R: 30, G: 31, B: 38, A: 255}},       // 6 Black
		{Body: color.NRGBA{R: 214, G: 224, B: 240, A: 255}, Shadow: color.NRGBA{R: 131, G: 148, B: 191, A: 255}}, // 7 White
		{Body: color.NRGBA{R: 107, G: 47, B: 187, A: 255}, Shadow: color.NRGBA{R: 59, G: 23, B: 124, A: 255}},    // 8 Purple
		{Body: color.NRGBA{R: 113, G: 73, B: 30, A: 255}, Shadow: color.NRGBA{R: 94, G: 38, B: 21, A: 255}},      // 9 Brown
		{Body: color.NRGBA{R: 56, G: 254, B: 220, A: 255}, Shadow: color.NRGBA{R: 36, G: 168, B: 190, A: 255}},   // 10 Cyan
		{Body: color.NRGBA{R: 80, G: 239, B: 57, A: 255}, Shadow: color.NRGBA{R: 21, G: 167, B: 66, A: 255}},     // 11 Lime
		{Body: color.NRGBA{R: 107, G: 43, B: 60, A: 255}, Shadow: color.NRGBA{R: 61, G: 17, B: 32, A: 255}},      // 12 Maroon
		{Body: color.NRGBA{R: 236, G: 192, B: 211, A: 255}, Shadow: color.NRGBA{R: 173, G: 118, B: 144, A: 255}}, // 13 Rose
		{Body: color.NRGBA{R: 255, G: 253, B: 190, A: 255}, Shadow: color.NRGBA{R: 208, G: 163, B: 90, A: 255}},  // 14 Banana
		{Body: color.NRGBA{R: 117, G: 133, B: 147, A: 255}, Shadow: color.NRGBA{R: 71, G: 82, B: 92, A: 255}},    // 15 Gray
		{Body: color.NRGBA{R: 145, G: 136, B: 119, A: 255}, Shadow: color.NRGBA{R: 81, G: 64, B: 62, A: 255}},    // 16 Tan
		{Body: color.NRGBA{R: 215, G: 100, B: 100, A: 255}, Shadow: color.NRGBA{R: 150, G: 59, B: 61, A: 255}},   // 17 Coral
	}
)

type crewSpriteKey struct {
	linked    bool
	colorID   int
	bodyHex   string
	shadowHex string
	ghost     bool
}

type crewSpriteCache struct {
	mu          sync.Mutex
	crewBase    image.Image
	ghostFrames []image.Image
	entries     map[crewSpriteKey][]image.Image
	loadErr     error
	loaded      bool
}

func newCrewSpriteCache() *crewSpriteCache {
	return &crewSpriteCache{
		entries: make(map[crewSpriteKey][]image.Image),
	}
}

func (c *crewSpriteCache) ensureLoadedLocked() error {
	if c.loaded {
		return c.loadErr
	}
	c.loaded = true

	crewDecoded, err := decodeSpriteFrames(embeddedCrewBaseBytes)
	if err != nil || len(crewDecoded) == 0 {
		c.loadErr = err
		return c.loadErr
	}
	ghostDecoded, err := decodeSpriteFrames(embeddedGhostBaseBytes)
	if err != nil || len(ghostDecoded) == 0 {
		c.loadErr = err
		return c.loadErr
	}

	c.crewBase = crewDecoded[0]
	c.ghostFrames = ghostDecoded
	return nil
}

// Frames returns the tinted sprite frames for the given key.
// Normal crew sprites contain 1 frame; ghost sprites contain 8 floating frames (or all frames of an animated GIF).
func (c *crewSpriteCache) Frames(key crewSpriteKey) []image.Image {
	key.bodyHex = strings.ToUpper(strings.TrimSpace(key.bodyHex))
	key.shadowHex = strings.ToUpper(strings.TrimSpace(key.shadowHex))

	c.mu.Lock()
	defer c.mu.Unlock()

	if cached, ok := c.entries[key]; ok {
		return cached
	}
	if err := c.ensureLoadedLocked(); err != nil {
		return nil
	}

	pal := resolveCrewPalette(key.linked, key.colorID, key.bodyHex, key.shadowHex)
	var frames []image.Image
	if key.ghost {
		if len(c.ghostFrames) > 1 {
			frames = make([]image.Image, 0, len(c.ghostFrames))
			for _, f := range c.ghostFrames {
				frames = append(frames, tintCrewImage(f, pal.Body, pal.Shadow, defaultVisorColor, ghostAlphaScale))
			}
		} else {
			baseTinted := tintCrewImage(c.ghostFrames[0], pal.Body, pal.Shadow, defaultVisorColor, ghostAlphaScale)
			frames = buildFloatingFrames(baseTinted, ghostAnimFrameCount)
		}
	} else {
		frames = []image.Image{
			tintCrewImage(c.crewBase, pal.Body, pal.Shadow, defaultVisorColor, 1.0),
		}
	}

	if len(c.entries) >= crewSpriteCacheLimit {
		clear(c.entries)
	}
	c.entries[key] = frames
	return frames
}

// Frame returns a single sprite frame at frameIdx (wrapped modulo len(frames)).
func (c *crewSpriteCache) Frame(key crewSpriteKey, frameIdx int) image.Image {
	frames := c.Frames(key)
	if len(frames) == 0 {
		return nil
	}
	if frameIdx < 0 {
		frameIdx = 0
	}
	return frames[frameIdx%len(frames)]
}

func parseHexRGB(s string) (color.NRGBA, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return color.NRGBA{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.NRGBA{}, false
	}
	return color.NRGBA{
		R: uint8((v >> 16) & 0xFF),
		G: uint8((v >> 8) & 0xFF),
		B: uint8(v & 0xFF),
		A: 255,
	}, true
}

func scaleRGB(c color.NRGBA, factor float64) color.NRGBA {
	clamp := func(v float64) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 255 {
			return 255
		}
		return uint8(math.Round(v))
	}
	return color.NRGBA{
		R: clamp(float64(c.R) * factor),
		G: clamp(float64(c.G) * factor),
		B: clamp(float64(c.B) * factor),
		A: 255,
	}
}

func resolveCrewPalette(linked bool, colorID int, bodyHex, shadowHex string) crewPaletteColor {
	if !linked {
		return unlinkedCrewColor
	}

	body, hasBody := parseHexRGB(bodyHex)
	shadow, hasShadow := parseHexRGB(shadowHex)
	if hasBody && hasShadow {
		return crewPaletteColor{Body: body, Shadow: shadow}
	}
	if hasBody {
		return crewPaletteColor{Body: body, Shadow: scaleRGB(body, 0.62)}
	}
	if hasShadow {
		if colorID >= 0 && colorID < len(vanillaCrewColors) {
			return crewPaletteColor{Body: vanillaCrewColors[colorID].Body, Shadow: shadow}
		}
		return crewPaletteColor{Body: scaleRGB(shadow, 1.45), Shadow: shadow}
	}

	if colorID >= 0 && colorID < len(vanillaCrewColors) {
		return vanillaCrewColors[colorID]
	}
	return unlinkedCrewColor
}

func tintCrewPixel(src, body, shadow, visor color.NRGBA, alphaScale float64) color.NRGBA {
	if src.A == 0 {
		return color.NRGBA{}
	}

	r := float64(src.R) / 255.0
	g := float64(src.G) / 255.0
	b := float64(src.B) / 255.0

	minC := math.Min(r, math.Min(g, b))
	maxC := math.Max(r, math.Max(g, b))
	chroma := maxC - minC

	var outR, outG, outB float64
	if chroma < 0.08 {
		// Neutral pixels: white visor highlight, gray ground shadow, and black outline.
		outR, outG, outB = r, g, b
	} else {
		neutral := minC
		if neutral < 0.15 {
			neutral = 0
		} else {
			neutral = (neutral - 0.15) / 0.85
		}
		wr := math.Max(0, r-minC)
		wg := math.Max(0, g-minC)
		wb := math.Max(0, b-minC)
		sumW := wr + wg + wb
		if sumW > 0 && maxC > 0.7 && neutral == 0 {
			scale := math.Min(1.12, maxC/sumW)
			wr *= scale
			wg *= scale
			wb *= scale
		}

		outR = neutral + wr*(float64(body.R)/255.0) + wg*(float64(visor.R)/255.0) + wb*(float64(shadow.R)/255.0)
		outG = neutral + wr*(float64(body.G)/255.0) + wg*(float64(visor.G)/255.0) + wb*(float64(shadow.G)/255.0)
		outB = neutral + wr*(float64(body.B)/255.0) + wg*(float64(visor.B)/255.0) + wb*(float64(shadow.B)/255.0)
	}

	clampByte := func(v float64) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(math.Round(v * 255.0))
	}

	alpha := float64(src.A) * alphaScale
	if alpha < 0 {
		alpha = 0
	} else if alpha > 255 {
		alpha = 255
	}
	return color.NRGBA{
		R: clampByte(outR),
		G: clampByte(outG),
		B: clampByte(outB),
		A: uint8(math.Round(alpha)),
	}
}

func tintCrewImage(src image.Image, body, shadow, visor color.NRGBA, alphaScale float64) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, tintCrewPixel(p, body, shadow, visor, alphaScale))
		}
	}
	return dst
}

func buildFloatingFrames(base *image.NRGBA, count int) []image.Image {
	if count <= 1 {
		return []image.Image{base}
	}
	w := base.Bounds().Dx()
	h := base.Bounds().Dy()
	paddedH := h + ghostCanvasPadTopBot*2
	frames := make([]image.Image, count)
	for i := range count {
		offsetY := int(math.Round(ghostBobAmplitudePx * math.Sin(2*math.Pi*float64(i)/float64(count))))
		canvasImg := image.NewNRGBA(image.Rect(0, 0, w, paddedH))
		dstRect := image.Rect(0, ghostCanvasPadTopBot+offsetY, w, ghostCanvasPadTopBot+offsetY+h)
		draw.Draw(canvasImg, dstRect, base, image.Point{}, draw.Src)
		frames[i] = canvasImg
	}
	return frames
}

func decodeSpriteFrames(data []byte) ([]image.Image, error) {
	if bytes.HasPrefix(data, []byte("GIF8")) {
		anim, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if len(anim.Image) == 0 {
			return nil, nil
		}
		bounds := image.Rect(0, 0, anim.Config.Width, anim.Config.Height)
		if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
			bounds = anim.Image[0].Bounds()
		}
		canvas := image.NewNRGBA(bounds)
		frames := make([]image.Image, 0, len(anim.Image))
		for i, src := range anim.Image {
			var prev *image.NRGBA
			disposal := byte(gif.DisposalNone)
			if i < len(anim.Disposal) {
				disposal = anim.Disposal[i]
			}
			if disposal == gif.DisposalPrevious {
				prev = image.NewNRGBA(bounds)
				copy(prev.Pix, canvas.Pix)
			}

			draw.Draw(canvas, src.Bounds(), src, src.Bounds().Min, draw.Over)

			snap := image.NewNRGBA(bounds)
			copy(snap.Pix, canvas.Pix)
			frames = append(frames, snap)

			switch disposal {
			case gif.DisposalBackground:
				draw.Draw(canvas, src.Bounds(), image.Transparent, image.Point{}, draw.Src)
			case gif.DisposalPrevious:
				if prev != nil {
					copy(canvas.Pix, prev.Pix)
				}
			}
		}
		return frames, nil
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return []image.Image{img}, nil
}
