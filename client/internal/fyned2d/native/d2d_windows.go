//go:build windows

package native

/*
#cgo CXXFLAGS: -std=c++17 -fno-exceptions -fno-rtti -Wall -Wextra -O2
#cgo LDFLAGS: -ld3d11 -ld2d1 -ldwrite -ldxgi -ldcomp -ldwmapi -ld3dcompiler -lshell32 -lole32 -luuid
#include "d2d_shim.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"syscall"
	"unsafe"
)

// Device holds shared D3D11, Direct2D 1.1, DirectComposition, and DirectWrite resources.
type Device struct {
	ptr    *C.F2DDevice
	isWarp bool
}

// Surface owns a DirectComposition swap chain and D2D1 device context bound to an HWND.
type Surface struct {
	ptr *C.F2DSurface
}

// Bitmap owns a GPU-side Direct2D bitmap created on a Surface.
type Bitmap struct {
	ptr    *C.F2DBitmap
	width  uint32
	height uint32
}

// Font owns a DirectWrite in-memory font collection paired with system fallbacks.
type Font struct {
	ptr *C.F2DFont
}

// Close releases the underlying DirectWrite font collection.
func (f *Font) Close() {
	if f == nil || f.ptr == nil {
		return
	}
	C.f2d_font_destroy(f.ptr)
	f.ptr = nil
}

// TextLayout owns a cached DirectWrite IDWriteTextLayout and its measured metrics.
type TextLayout struct {
	ptr     *C.F2DTextLayout
	metrics TextMetrics
}

// Metrics returns the measured DIP width, height, and baseline of the layout.
func (tl *TextLayout) Metrics() TextMetrics {
	if tl == nil {
		return TextMetrics{}
	}
	return tl.metrics
}

// Close releases the underlying DirectWrite text layout.
func (tl *TextLayout) Close() {
	if tl == nil || tl.ptr == nil {
		return
	}
	C.f2d_text_layout_destroy(tl.ptr)
	tl.ptr = nil
}

// Width returns the bitmap width in pixels.
func (b *Bitmap) Width() uint32 {
	if b == nil {
		return 0
	}
	return b.width
}

// Height returns the bitmap height in pixels.
func (b *Bitmap) Height() uint32 {
	if b == nil {
		return 0
	}
	return b.height
}

// Close releases the underlying Direct2D bitmap resource.
func (b *Bitmap) Close() {
	if b == nil || b.ptr == nil {
		return
	}
	C.f2d_bitmap_destroy(b.ptr)
	b.ptr = nil
}

func checkResult(op string, code C.int32_t) error {
	if code == C.F2D_OK {
		return nil
	}
	if code == C.F2D_ERR_DEVICE_LOST {
		return fmt.Errorf("%s: %w", op, ErrDeviceLost)
	}
	return fmt.Errorf("%s failed: hr=0x%08X", op, uint32(code))
}

func toCColor(c Color) C.F2DColor {
	return C.F2DColor{
		r: C.float(c.R),
		g: C.float(c.G),
		b: C.float(c.B),
		a: C.float(c.A),
	}
}

func utf16Slice(s string) ([]uint16, error) {
	if s == "" {
		return nil, nil
	}
	u16, err := syscall.UTF16FromString(s)
	if err != nil {
		return nil, err
	}
	return u16, nil
}

// NewDevice initializes the shared D3D11/D2D1/DComp/DirectWrite device.
func NewDevice() (*Device, error) {
	var ptr *C.F2DDevice
	var isWarp C.int32_t
	rc := C.f2d_device_create(&ptr, &isWarp)
	if err := checkResult("f2d_device_create", rc); err != nil {
		return nil, err
	}
	return &Device{ptr: ptr, isWarp: isWarp != 0}, nil
}

// Close releases all underlying COM device interfaces.
func (d *Device) Close() {
	if d == nil || d.ptr == nil {
		return
	}
	C.f2d_device_destroy(d.ptr)
	d.ptr = nil
}

// IsWARP reports whether D3D11 fell back to the software WARP rasterizer.
func (d *Device) IsWARP() bool {
	return d != nil && d.isWarp
}

// NewFontFromMemory registers raw TTF/OTF font bytes with DirectWrite and returns
// a font collection merged with Windows system fonts for CJK and emoji fallback.
func (d *Device) NewFontFromMemory(data []byte) (*Font, error) {
	if d == nil || d.ptr == nil {
		return nil, errors.New("fyned2d: device is closed")
	}
	if len(data) == 0 {
		return nil, errors.New("fyned2d: font data is empty")
	}
	var ptr *C.F2DFont
	rc := C.f2d_font_create_memory(
		d.ptr,
		(*C.uint8_t)(unsafe.Pointer(&data[0])),
		C.uint32_t(len(data)),
		&ptr,
	)
	if err := checkResult("f2d_font_create_memory", rc); err != nil {
		return nil, err
	}
	return &Font{ptr: ptr}, nil
}

// NewTextLayout creates a reusable single-line DirectWrite text layout and computes its metrics.
func (d *Device) NewTextLayout(
	text, fontFamily string,
	customFont *Font,
	fontSize float32,
	bold, italic, underline, strikethrough bool,
	tabStop float32,
) (*TextLayout, error) {
	if d == nil || d.ptr == nil {
		return nil, errors.New("fyned2d: device is closed")
	}

	textU16, err := utf16Slice(text)
	if err != nil {
		return nil, err
	}
	famU16, err := utf16Slice(fontFamily)
	if err != nil {
		return nil, err
	}

	var textPtr *C.uint16_t
	var textLen C.uint32_t
	if len(textU16) > 1 {
		textPtr = (*C.uint16_t)(unsafe.Pointer(&textU16[0]))
		textLen = C.uint32_t(len(textU16) - 1)
	}
	var famPtr *C.uint16_t
	if len(famU16) > 0 {
		famPtr = (*C.uint16_t)(unsafe.Pointer(&famU16[0]))
	}
	var fontPtr *C.F2DFont
	if customFont != nil {
		fontPtr = customFont.ptr
	}

	var boldInt, italicInt, underlineInt, strikeInt C.int32_t
	if bold {
		boldInt = 1
	}
	if italic {
		italicInt = 1
	}
	if underline {
		underlineInt = 1
	}
	if strikethrough {
		strikeInt = 1
	}

	var layoutPtr *C.F2DTextLayout
	var metrics C.F2DTextMetrics
	rc := C.f2d_text_layout_create(
		d.ptr,
		textPtr,
		textLen,
		famPtr,
		fontPtr,
		C.float(fontSize),
		boldInt,
		italicInt,
		underlineInt,
		strikeInt,
		C.float(tabStop),
		&layoutPtr,
		&metrics,
	)
	if err := checkResult("f2d_text_layout_create", rc); err != nil {
		return nil, err
	}
	return &TextLayout{
		ptr: layoutPtr,
		metrics: TextMetrics{
			Width:    float32(metrics.width),
			Height:   float32(metrics.height),
			Baseline: float32(metrics.baseline),
		},
	}, nil
}

// DrawTextLayout renders a cached DirectWrite text layout at (x, y) in DIPs.
func (s *Surface) DrawTextLayout(tl *TextLayout, x, y float32, color Color) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	if tl == nil || tl.ptr == nil {
		return errors.New("fyned2d: text layout is closed")
	}
	rc := C.f2d_draw_text_layout(s.ptr, tl.ptr, C.float(x), C.float(y), toCColor(color))
	return checkResult("f2d_draw_text_layout", rc)
}

// MeasureText measures UTF-16 text using DirectWrite in DIPs.
func (d *Device) MeasureText(text, fontFamily string, fontSize float32, bold, italic bool, maxWidth float32) (TextMetrics, error) {
	if d == nil || d.ptr == nil {
		return TextMetrics{}, errors.New("fyned2d: device is closed")
	}

	textU16, err := utf16Slice(text)
	if err != nil {
		return TextMetrics{}, err
	}
	famU16, err := utf16Slice(fontFamily)
	if err != nil {
		return TextMetrics{}, err
	}

	var textPtr *C.uint16_t
	var textLen C.uint32_t
	if len(textU16) > 1 {
		textPtr = (*C.uint16_t)(unsafe.Pointer(&textU16[0]))
		textLen = C.uint32_t(len(textU16) - 1)
	}
	var famPtr *C.uint16_t
	if len(famU16) > 0 {
		famPtr = (*C.uint16_t)(unsafe.Pointer(&famU16[0]))
	}

	var boldInt, italicInt C.int32_t
	if bold {
		boldInt = 1
	}
	if italic {
		italicInt = 1
	}

	var metrics C.F2DTextMetrics
	rc := C.f2d_measure_text(
		d.ptr,
		textPtr,
		textLen,
		famPtr,
		C.float(fontSize),
		boldInt,
		italicInt,
		C.float(maxWidth),
		&metrics,
	)
	if err := checkResult("f2d_measure_text", rc); err != nil {
		return TextMetrics{}, err
	}
	return TextMetrics{
		Width:    float32(metrics.width),
		Height:   float32(metrics.height),
		Baseline: float32(metrics.baseline),
	}, nil
}

// NewSurface creates a DirectComposition swap chain and Direct2D context for hwnd.
func (d *Device) NewSurface(hwnd uintptr, width, height uint32, dpi float32) (*Surface, error) {
	if d == nil || d.ptr == nil {
		return nil, errors.New("fyned2d: device is closed")
	}
	var ptr *C.F2DSurface
	rc := C.f2d_surface_create(d.ptr, C.uintptr_t(hwnd), C.uint32_t(width), C.uint32_t(height), C.float(dpi), &ptr)
	if err := checkResult("f2d_surface_create", rc); err != nil {
		return nil, err
	}
	return &Surface{ptr: ptr}, nil
}

// Close releases the surface, swap chain, and DirectComposition resources.
func (s *Surface) Close() {
	if s == nil || s.ptr == nil {
		return
	}
	C.f2d_surface_destroy(s.ptr)
	s.ptr = nil
}

// Resize resizes the swap chain and updates Direct2D DPI.
func (s *Surface) Resize(width, height uint32, dpi float32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	return checkResult("f2d_surface_resize", C.f2d_surface_resize(s.ptr, C.uint32_t(width), C.uint32_t(height), C.float(dpi)))
}

// BeginDraw begins a Direct2D drawing batch and clears with clearColor.
func (s *Surface) BeginDraw(clearColor Color) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	return checkResult("f2d_surface_begin_draw", C.f2d_surface_begin_draw(s.ptr, toCColor(clearColor)))
}

// EndDrawOnly ends the Direct2D drawing batch and flushes D3D11 commands
// without presenting the swap chain, allowing deterministic Capture() before FLIP_DISCARD.
func (s *Surface) EndDrawOnly() error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	return checkResult("f2d_surface_end_draw_only", C.f2d_surface_end_draw_only(s.ptr))
}

// Present presents the swap chain and commits DirectComposition.
func (s *Surface) Present(syncInterval uint32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	return checkResult("f2d_surface_present", C.f2d_surface_present(s.ptr, C.uint32_t(syncInterval)))
}

// EndDraw ends the Direct2D batch, presents the swap chain, and commits DirectComposition.
func (s *Surface) EndDraw(syncInterval uint32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	return checkResult("f2d_surface_end_draw", C.f2d_surface_end_draw(s.ptr, C.uint32_t(syncInterval)))
}

// SetTextAntialiasMode sets Direct2D text antialiasing (use TextAAGrayscale over transparent Mica).
func (s *Surface) SetTextAntialiasMode(mode TextAntialiasMode) {
	if s == nil || s.ptr == nil {
		return
	}
	C.f2d_surface_set_text_aa(s.ptr, C.int32_t(mode))
}

// PushClip pushes an axis-aligned clip rectangle in DIPs onto the Direct2D context stack.
func (s *Surface) PushClip(x, y, w, h float32) {
	if s == nil || s.ptr == nil {
		return
	}
	C.f2d_push_clip(s.ptr, C.float(x), C.float(y), C.float(w), C.float(h))
}

// PopClip pops the most recently pushed axis-aligned clip rectangle.
func (s *Surface) PopClip() {
	if s == nil || s.ptr == nil {
		return
	}
	C.f2d_pop_clip(s.ptr)
}

// DrawRoundedRect draws a filled and/or stroked rounded rectangle in DIPs.
func (s *Surface) DrawRoundedRect(x, y, w, h, rx, ry float32, fill, stroke Color, strokeWidth float32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_draw_rounded_rect(
		s.ptr,
		C.float(x), C.float(y), C.float(w), C.float(h),
		C.float(rx), C.float(ry),
		toCColor(fill), toCColor(stroke), C.float(strokeWidth),
	)
	return checkResult("f2d_draw_rounded_rect", rc)
}

// DrawEllipse draws a filled and/or stroked ellipse in DIPs.
func (s *Surface) DrawEllipse(cx, cy, rx, ry float32, fill, stroke Color, strokeWidth float32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_draw_ellipse(
		s.ptr,
		C.float(cx), C.float(cy), C.float(rx), C.float(ry),
		toCColor(fill), toCColor(stroke), C.float(strokeWidth),
	)
	return checkResult("f2d_draw_ellipse", rc)
}

// DrawLine draws a line segment in DIPs.
func (s *Surface) DrawLine(x1, y1, x2, y2 float32, color Color, strokeWidth float32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_draw_line(
		s.ptr,
		C.float(x1), C.float(y1), C.float(x2), C.float(y2),
		toCColor(color), C.float(strokeWidth),
	)
	return checkResult("f2d_draw_line", rc)
}

// DrawLinearGradient fills the given rectangle with a two-stop linear gradient in DIPs.
func (s *Surface) DrawLinearGradient(x, y, w, h, startX, startY, endX, endY float32, startColor, endColor Color) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_draw_linear_gradient(
		s.ptr,
		C.float(x), C.float(y), C.float(w), C.float(h),
		C.float(startX), C.float(startY), C.float(endX), C.float(endY),
		toCColor(startColor), toCColor(endColor),
	)
	return checkResult("f2d_draw_linear_gradient", rc)
}

// DrawRadialGradient fills the given rectangle with a two-stop radial gradient in DIPs.
func (s *Surface) DrawRadialGradient(x, y, w, h, centerX, centerY, offsetX, offsetY, radiusX, radiusY float32, startColor, endColor Color) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_draw_radial_gradient(
		s.ptr,
		C.float(x), C.float(y), C.float(w), C.float(h),
		C.float(centerX), C.float(centerY), C.float(offsetX), C.float(offsetY),
		C.float(radiusX), C.float(radiusY),
		toCColor(startColor), toCColor(endColor),
	)
	return checkResult("f2d_draw_radial_gradient", rc)
}

// NewBitmapBGRA uploads tightly packed premultiplied BGRA8 pixels to a Direct2D bitmap.
func (s *Surface) NewBitmapBGRA(premulBGRA []byte, width, height uint32) (*Bitmap, error) {
	if s == nil || s.ptr == nil {
		return nil, errors.New("fyned2d: surface is closed")
	}
	if width == 0 || height == 0 {
		return nil, fmt.Errorf("fyned2d: invalid bitmap dimensions %dx%d", width, height)
	}
	stride := uint64(width) * 4
	required := stride * uint64(height)
	if uint64(len(premulBGRA)) < required {
		return nil, fmt.Errorf("fyned2d: bitmap buffer too small: got %d bytes, need %d", len(premulBGRA), required)
	}
	var ptr *C.F2DBitmap
	rc := C.f2d_bitmap_create(
		s.ptr,
		C.uint32_t(width),
		C.uint32_t(height),
		(*C.uint8_t)(unsafe.Pointer(&premulBGRA[0])),
		C.uint32_t(stride),
		&ptr,
	)
	if err := checkResult("f2d_bitmap_create", rc); err != nil {
		return nil, err
	}
	return &Bitmap{ptr: ptr, width: width, height: height}, nil
}

// NewBitmap converts img to premultiplied BGRA8 and uploads it to a Direct2D bitmap.
func (s *Surface) NewBitmap(img image.Image) (*Bitmap, error) {
	bgra, w, h, err := ImageToPremulBGRA(img)
	if err != nil {
		return nil, err
	}
	return s.NewBitmapBGRA(bgra, uint32(w), uint32(h))
}

// DrawBitmap draws the full bitmap into the destination rectangle in DIPs.
func (s *Surface) DrawBitmap(bmp *Bitmap, dstX, dstY, dstW, dstH, opacity float32, interp InterpolationMode) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	if bmp == nil || bmp.ptr == nil {
		return errors.New("fyned2d: bitmap is closed")
	}
	rc := C.f2d_draw_bitmap(
		s.ptr,
		bmp.ptr,
		C.float(dstX), C.float(dstY), C.float(dstW), C.float(dstH),
		C.float(opacity), C.int32_t(interp),
		0, 0, 0, 0, 0,
	)
	return checkResult("f2d_draw_bitmap", rc)
}

// DrawBitmapRegion draws a sub-rectangle of bmp (in bitmap pixels) into the destination rectangle in DIPs.
func (s *Surface) DrawBitmapRegion(bmp *Bitmap, dstX, dstY, dstW, dstH, srcX, srcY, srcW, srcH, opacity float32, interp InterpolationMode) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	if bmp == nil || bmp.ptr == nil {
		return errors.New("fyned2d: bitmap is closed")
	}
	rc := C.f2d_draw_bitmap(
		s.ptr,
		bmp.ptr,
		C.float(dstX), C.float(dstY), C.float(dstW), C.float(dstH),
		C.float(opacity), C.int32_t(interp),
		1, C.float(srcX), C.float(srcY), C.float(srcW), C.float(srcH),
	)
	return checkResult("f2d_draw_bitmap", rc)
}

// DrawBitmapRounded draws the full bitmap clipped to a rounded rectangle in DIPs.
func (s *Surface) DrawBitmapRounded(bmp *Bitmap, dstX, dstY, dstW, dstH, cornerRadius, opacity float32, interp InterpolationMode) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	if bmp == nil || bmp.ptr == nil {
		return errors.New("fyned2d: bitmap is closed")
	}
	rc := C.f2d_draw_bitmap_rounded(
		s.ptr,
		bmp.ptr,
		C.float(dstX), C.float(dstY), C.float(dstW), C.float(dstH),
		C.float(cornerRadius), C.float(opacity), C.int32_t(interp),
		0, 0, 0, 0, 0,
	)
	return checkResult("f2d_draw_bitmap_rounded", rc)
}

// DrawBitmapRegionRounded draws a sub-rectangle of bmp (in bitmap pixels) clipped to a rounded rectangle in DIPs.
func (s *Surface) DrawBitmapRegionRounded(bmp *Bitmap, dstX, dstY, dstW, dstH, cornerRadius, srcX, srcY, srcW, srcH, opacity float32, interp InterpolationMode) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	if bmp == nil || bmp.ptr == nil {
		return errors.New("fyned2d: bitmap is closed")
	}
	rc := C.f2d_draw_bitmap_rounded(
		s.ptr,
		bmp.ptr,
		C.float(dstX), C.float(dstY), C.float(dstW), C.float(dstH),
		C.float(cornerRadius), C.float(opacity), C.int32_t(interp),
		1, C.float(srcX), C.float(srcY), C.float(srcW), C.float(srcH),
	)
	return checkResult("f2d_draw_bitmap_rounded", rc)
}

// DrawText renders UTF-16 text via DirectWrite with color emoji enabled (leading alignment).
// When noWrap is true, text stays on a single line with ellipsis trimming.
func (s *Surface) DrawText(text, fontFamily string, fontSize float32, bold, italic, noWrap bool, x, y, maxWidth, maxHeight float32, color Color) error {
	return s.DrawTextAligned(text, fontFamily, fontSize, bold, italic, noWrap, TextAlignLeading, x, y, maxWidth, maxHeight, color)
}

// DrawTextAligned renders UTF-16 text via DirectWrite with color emoji enabled and horizontal alignment.
// When noWrap is true, text stays on a single line with ellipsis trimming.
func (s *Surface) DrawTextAligned(text, fontFamily string, fontSize float32, bold, italic, noWrap bool, align TextAlignment, x, y, maxWidth, maxHeight float32, color Color) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}

	textU16, err := utf16Slice(text)
	if err != nil {
		return err
	}
	famU16, err := utf16Slice(fontFamily)
	if err != nil {
		return err
	}

	var textPtr *C.uint16_t
	var textLen C.uint32_t
	if len(textU16) > 1 {
		textPtr = (*C.uint16_t)(unsafe.Pointer(&textU16[0]))
		textLen = C.uint32_t(len(textU16) - 1)
	}
	var famPtr *C.uint16_t
	if len(famU16) > 0 {
		famPtr = (*C.uint16_t)(unsafe.Pointer(&famU16[0]))
	}

	var boldInt, italicInt, noWrapInt C.int32_t
	if bold {
		boldInt = 1
	}
	if italic {
		italicInt = 1
	}
	if noWrap {
		noWrapInt = 1
	}

	rc := C.f2d_draw_text_aligned(
		s.ptr,
		textPtr,
		textLen,
		famPtr,
		C.float(fontSize),
		boldInt,
		italicInt,
		noWrapInt,
		C.int32_t(align),
		C.float(x),
		C.float(y),
		C.float(maxWidth),
		C.float(maxHeight),
		toCColor(color),
	)
	return checkResult("f2d_draw_text_aligned", rc)
}

// Capture reads back the current swap chain backbuffer into a straight-alpha image.NRGBA.
func (s *Surface) Capture(width, height uint32) (*image.NRGBA, error) {
	if s == nil || s.ptr == nil {
		return nil, errors.New("fyned2d: surface is closed")
	}
	if width == 0 {
		width = 1
	}
	if height == 0 {
		height = 1
	}

	bufLen := uint64(width) * uint64(height) * 4
	buf := make([]byte, bufLen)
	var outW, outH C.uint32_t
	rc := C.f2d_surface_capture_bgra(
		s.ptr,
		(*C.uint8_t)(unsafe.Pointer(&buf[0])),
		C.uint32_t(len(buf)),
		&outW,
		&outH,
	)
	if err := checkResult("f2d_surface_capture_bgra", rc); err != nil {
		return nil, err
	}
	return PremulBGRAToNRGBA(buf, int(outW), int(outH))
}

// ApplyMicaBackdrop enables Windows 11 Mica backdrop, dark mode, rounded corners,
// and optionally extends the DWM frame across the full client area.
func ApplyMicaBackdrop(hwnd uintptr, darkMode, extendClientFrame bool) error {
	var darkInt, extendInt C.int32_t
	if darkMode {
		darkInt = 1
	}
	if extendClientFrame {
		extendInt = 1
	}
	return checkResult("f2d_apply_mica_backdrop", C.f2d_apply_mica_backdrop(C.uintptr_t(hwnd), darkInt, extendInt))
}

// ApplyWindowBackdrop configures Windows 11 DWM backdrop material, dark mode, rounded corners,
// and frame extension mode (0=none, 1=top 1px, 2=full client area).
func ApplyWindowBackdrop(hwnd uintptr, backdropType int32, darkMode bool, extendMode int32) error {
	var darkInt C.int32_t
	if darkMode {
		darkInt = 1
	}
	return checkResult(
		"f2d_apply_window_backdrop",
		C.f2d_apply_window_backdrop(C.uintptr_t(hwnd), C.int32_t(backdropType), darkInt, C.int32_t(extendMode)),
	)
}

func colorToDWMColorRef(c color.Color, transparentAsNone bool) (uint32, bool) {
	if c == nil {
		return 0, false
	}
	r16, g16, b16, a16 := c.RGBA()
	if a16 == 0 {
		if transparentAsNone {
			return 0xFFFFFFFE, true // DWMWA_COLOR_NONE
		}
		return 0, false
	}
	r8 := uint32(r16 >> 8)
	g8 := uint32(g16 >> 8)
	b8 := uint32(b16 >> 8)
	return b8<<16 | g8<<8 | r8, true
}

// ApplyWindowColors applies optional DWM caption, text, and border colors.
// A transparent border color maps to DWMWA_COLOR_NONE.
func ApplyWindowColors(hwnd uintptr, caption, text, border color.Color) error {
	capRGB, hasCap := colorToDWMColorRef(caption, false)
	txtRGB, hasTxt := colorToDWMColorRef(text, false)
	brdRGB, hasBrd := colorToDWMColorRef(border, true)
	var hasCapInt, hasTxtInt, hasBrdInt C.int32_t
	if hasCap {
		hasCapInt = 1
	}
	if hasTxt {
		hasTxtInt = 1
	}
	if hasBrd {
		hasBrdInt = 1
	}
	return checkResult(
		"f2d_apply_window_colors",
		C.f2d_apply_window_colors(
			C.uintptr_t(hwnd),
			hasCapInt, C.uint32_t(capRGB),
			hasTxtInt, C.uint32_t(txtRGB),
			hasBrdInt, C.uint32_t(brdRGB),
		),
	)
}
