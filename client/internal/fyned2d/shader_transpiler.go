package fyned2d

import "sync"

// TranspiledShader describes an HLSL pixel shader translated from another language
// (such as GLSL via Slang or SPIRV-Cross) for execution on the D2D1 custom shader pipeline.
type TranspiledShader struct {
	HLSL               string
	EntryPoint         string
	InputCount         int
	UniformOffsets     map[string]int
	TextureNames       []string
	ConstantBufferSize int
}

// ShaderTranspiler translates GLSL fragment shaders (from canvas.Shader) into HLSL
// compatible with Direct2D custom pixel shader effects (ps_4_0).
type ShaderTranspiler interface {
	TranspileGLSL(name string, glslSource []byte) (TranspiledShader, error)
}

var (
	shaderTranspilerMu sync.RWMutex
	shaderTranspiler   ShaderTranspiler
)

// SetShaderTranspiler installs (or clears when nil) the global GLSL-to-HLSL transpiler
// used by canvas.Shader rendering.
func SetShaderTranspiler(t ShaderTranspiler) {
	shaderTranspilerMu.Lock()
	shaderTranspiler = t
	shaderTranspilerMu.Unlock()
}

// GetShaderTranspiler returns the currently registered GLSL-to-HLSL transpiler, or nil.
func GetShaderTranspiler() ShaderTranspiler {
	shaderTranspilerMu.RLock()
	t := shaderTranspiler
	shaderTranspilerMu.RUnlock()
	return t
}
