//go:build windows

package native

/*
#include "shader_shim.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

// ShaderProgram owns a compiled DirectX Bytecode (DXBC ps_4_0) pixel shader
// usable with Direct2D custom effects.
type ShaderProgram struct {
	ptr        *C.F2DShaderProgram
	inputCount uint32
}

// InputCount returns the number of texture inputs expected by this shader.
func (p *ShaderProgram) InputCount() uint32 {
	if p == nil {
		return 0
	}
	return p.inputCount
}

// Close releases the compiled DXBC bytecode buffer.
func (p *ShaderProgram) Close() {
	if p == nil || p.ptr == nil {
		return
	}
	C.f2d_shader_destroy(p.ptr)
	p.ptr = nil
}

// ShaderEffectError returns any error captured when registering Direct2D custom shader effects.
func (d *Device) ShaderEffectError() error {
	if d == nil || d.ptr == nil {
		return errors.New("fyned2d: device is closed")
	}
	rc := C.f2d_device_shader_status(d.ptr)
	return checkResult("f2d_shader_register_effects", rc)
}

// LastShaderError returns the most recent PrepareForRender shader stage error, if any.
func (d *Device) LastShaderError() error {
	if d == nil || d.ptr == nil {
		return nil
	}
	var stage C.int32_t
	rc := C.f2d_device_last_shader_error(d.ptr, &stage)
	if rc == C.F2D_OK {
		return nil
	}
	stageName := "unknown"
	switch stage {
	case 1:
		stageName = "LoadPixelShader"
	case 2:
		stageName = "SetPixelShader"
	case 3:
		stageName = "SetPixelShaderConstantBuffer"
	}
	return fmt.Errorf("f2d_shader_prepare(%s) failed: hr=0x%08X", stageName, uint32(rc))
}

// CompileHLSL compiles HLSL pixel shader source (ps_4_0) into DXBC via OS-standard D3DCOMPILER_47.dll.
func (d *Device) CompileHLSL(hlsl, entryPoint, name string, inputCount uint32) (*ShaderProgram, error) {
	if d == nil || d.ptr == nil {
		return nil, errors.New("fyned2d: device is closed")
	}
	if hlsl == "" || entryPoint == "" {
		return nil, errors.New("fyned2d: empty HLSL source or entry point")
	}

	srcBytes := []byte(hlsl)
	entryBytes := append([]byte(entryPoint), 0)
	nameBytes := append([]byte(name), 0)
	var errBuf [1024]C.char

	var ptr *C.F2DShaderProgram
	rc := C.f2d_shader_compile_hlsl(
		d.ptr,
		(*C.char)(unsafe.Pointer(&srcBytes[0])),
		C.uint32_t(len(srcBytes)),
		(*C.char)(unsafe.Pointer(&entryBytes[0])),
		(*C.char)(unsafe.Pointer(&nameBytes[0])),
		C.uint32_t(inputCount),
		&ptr,
		&errBuf[0],
		C.uint32_t(len(errBuf)),
	)
	if rc != C.F2D_OK || ptr == nil {
		msg := C.GoString(&errBuf[0])
		if msg != "" {
			return nil, fmt.Errorf("f2d_shader_compile_hlsl(%s) failed (hr=0x%08X): %s", name, uint32(rc), msg)
		}
		return nil, checkResult("f2d_shader_compile_hlsl", rc)
	}
	return &ShaderProgram{ptr: ptr, inputCount: inputCount}, nil
}

// DrawShader executes prog over physical pixel bounds [outL, outT, outR, outB)
// with the supplied constant buffer and optional texture inputs (0..4).
func (s *Surface) DrawShader(prog *ShaderProgram, outL, outT, outR, outB int32, cbuf []byte, inputs []*Bitmap) error {
	if s == nil || s.ptr == nil || prog == nil || prog.ptr == nil {
		return errors.New("fyned2d: surface or shader is closed")
	}
	var cbufPtr *C.uint8_t
	var cbufLen C.uint32_t
	if len(cbuf) > 0 {
		cbufPtr = (*C.uint8_t)(unsafe.Pointer(&cbuf[0]))
		cbufLen = C.uint32_t(len(cbuf))
	}
	var inArr [4]*C.F2DBitmap
	var inPtr **C.F2DBitmap
	inCount := uint32(len(inputs))
	if inCount > 4 {
		inCount = 4
	}
	if inCount > 0 {
		for i := range inCount {
			if inputs[i] != nil {
				inArr[i] = inputs[i].ptr
			}
		}
		inPtr = &inArr[0]
	}
	rc := C.f2d_surface_draw_shader(
		s.ptr,
		prog.ptr,
		C.int32_t(outL),
		C.int32_t(outT),
		C.int32_t(outR),
		C.int32_t(outB),
		cbufPtr,
		cbufLen,
		inPtr,
		C.uint32_t(inCount),
	)
	return checkResult("f2d_surface_draw_shader", rc)
}

// DrawBackdropBlur blurs the already-rendered pixels in [x, y, x+w, y+h) using
// Direct2D's built-in GaussianBlur effect, optionally masked with cornerRadiusPx.
func (s *Surface) DrawBackdropBlur(x, y, w, h int32, stdDevPx, cornerRadiusPx float32) error {
	if s == nil || s.ptr == nil {
		return errors.New("fyned2d: surface is closed")
	}
	rc := C.f2d_surface_draw_backdrop_blur(
		s.ptr,
		C.int32_t(x),
		C.int32_t(y),
		C.int32_t(w),
		C.int32_t(h),
		C.float(stdDevPx),
		C.float(cornerRadiusPx),
	)
	return checkResult("f2d_surface_draw_backdrop_blur", rc)
}
