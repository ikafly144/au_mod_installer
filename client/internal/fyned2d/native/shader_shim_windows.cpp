/*
 * Strict C-subset C++ Direct2D 1.1 generic custom pixel shader & backdrop blur shim.
 * Compiled with: -std=c++17 -fno-exceptions -fno-rtti -Wall -Wextra -O2
 * Rules: NO STL, NO exceptions, NO RTTI, NO global new/delete, NO static ctors/dtors.
 */

#include "d2d_internal.h"
#include "shader_shim.h"

#include <d2d1effects.h>
#include <d2d1effectauthor.h>
#include <d3dcompiler.h>
#include <objbase.h>

struct F2DShaderPlacementTag {};

inline void *operator new(size_t, F2DShaderPlacementTag, void *p) noexcept {
    return p;
}

inline void operator delete(void *, F2DShaderPlacementTag, void *) noexcept {
}

static const GUID kCLSID_D2D1GaussianBlur =
    {0x1feb6d69, 0x2fe6, 0x4ac9, {0x8c, 0x58, 0x1d, 0x7f, 0x93, 0xe7, 0xa6, 0xa5}};

static const GUID kCLSID_D2D1Composite =
    {0x48fc9f51, 0xf6ac, 0x48f1, {0x8b, 0x58, 0x3b, 0x28, 0xac, 0x46, 0xf7, 0x6d}};

/* {7F6D9E31-5B42-4F8C-9C64-2A8D1E4F9001} */
static const GUID kCLSID_F2DShaderGenEffect =
    {0x7f6d9e31, 0x5b42, 0x4f8c, {0x9c, 0x64, 0x2a, 0x8d, 0x1e, 0x4f, 0x90, 0x01}};

/* {7F6D9E31-5B42-4F8C-9C64-2A8D1E4F9002} */
static const GUID kCLSID_F2DShaderTexEffect =
    {0x7f6d9e31, 0x5b42, 0x4f8c, {0x9c, 0x64, 0x2a, 0x8d, 0x1e, 0x4f, 0x90, 0x02}};

static const uint32_t kMaxConstantsBytes = 1024u;
static const uint32_t kMaxShaderInputs = 4u;

enum F2DShaderProp {
    F2D_SHADER_PROP_DESC = 0,
    F2D_SHADER_PROP_OUTPUT_RECT = 1,
    F2D_SHADER_PROP_CONSTANTS = 2
};

struct F2DShaderProgram {
    GUID shaderId;
    uint8_t *dxbc;
    uint32_t dxbcLen;
    uint32_t inputCount;
};

struct F2DShaderDescBlob {
    GUID shaderId;
    uintptr_t dxbcPtr;
    uintptr_t devPtr;
    uint32_t dxbcLen;
    uint32_t inputCount;
};

class F2DShaderEffect final : public ID2D1EffectImpl, public ID2D1DrawTransform {
public:
    explicit F2DShaderEffect(uint32_t inputs)
        : refCount(1),
          inputCount(inputs),
          constantsLen(0),
          effectContext(nullptr),
          drawInfo(nullptr) {
        memset(&outputRect, 0, sizeof(outputRect));
        memset(&shaderDesc, 0, sizeof(shaderDesc));
        memset(constantsBuf, 0, sizeof(constantsBuf));
    }

    /* IUnknown */
    STDMETHODIMP QueryInterface(REFIID riid, void **ppv) override {
        if (ppv == nullptr) {
            return E_INVALIDARG;
        }
        *ppv = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_ID2D1EffectImpl)) {
            *ppv = static_cast<ID2D1EffectImpl *>(this);
        } else if (IsEqualIID(riid, IID_ID2D1DrawTransform)) {
            *ppv = static_cast<ID2D1DrawTransform *>(this);
        } else if (IsEqualIID(riid, IID_ID2D1Transform)) {
            *ppv = static_cast<ID2D1Transform *>(this);
        } else if (IsEqualIID(riid, IID_ID2D1TransformNode)) {
            *ppv = static_cast<ID2D1TransformNode *>(this);
        } else {
            return E_NOINTERFACE;
        }
        AddRef();
        return S_OK;
    }

    STDMETHODIMP_(ULONG) AddRef() override {
        return static_cast<ULONG>(InterlockedIncrement(&refCount));
    }

    STDMETHODIMP_(ULONG) Release() override {
        LONG next = InterlockedDecrement(&refCount);
        if (next == 0) {
            safe_release(&drawInfo);
            safe_release(&effectContext);
            free(this);
        }
        return static_cast<ULONG>(next);
    }

    /* ID2D1EffectImpl */
    STDMETHODIMP Initialize(ID2D1EffectContext *ctx, ID2D1TransformGraph *graph) override {
        if (ctx == nullptr || graph == nullptr) {
            return E_INVALIDARG;
        }
        safe_release(&effectContext);
        effectContext = ctx;
        effectContext->AddRef();
        return graph->SetSingleTransformNode(static_cast<ID2D1TransformNode *>(this));
    }

    STDMETHODIMP PrepareForRender(D2D1_CHANGE_TYPE) override {
        if (effectContext == nullptr || drawInfo == nullptr) {
            return E_UNEXPECTED;
        }
        if (shaderDesc.dxbcPtr == 0 || shaderDesc.dxbcLen == 0) {
            return E_INVALIDARG;
        }
        F2DDevice *dev = reinterpret_cast<F2DDevice *>(shaderDesc.devPtr);
        if (!effectContext->IsShaderLoaded(shaderDesc.shaderId)) {
            HRESULT hr = effectContext->LoadPixelShader(
                shaderDesc.shaderId,
                reinterpret_cast<const BYTE *>(shaderDesc.dxbcPtr),
                shaderDesc.dxbcLen);
            if (FAILED(hr)) {
                if (dev != nullptr) {
                    dev->lastShaderHr = map_hr(hr);
                    dev->lastShaderStage = 1;
                }
                return hr;
            }
        }
        HRESULT hr = drawInfo->SetPixelShader(shaderDesc.shaderId, D2D1_PIXEL_OPTIONS_NONE);
        if (FAILED(hr)) {
            if (dev != nullptr) {
                dev->lastShaderHr = map_hr(hr);
                dev->lastShaderStage = 2;
            }
            return hr;
        }
        if (constantsLen > 0) {
            hr = drawInfo->SetPixelShaderConstantBuffer(constantsBuf, constantsLen);
            if (FAILED(hr)) {
                if (dev != nullptr) {
                    dev->lastShaderHr = map_hr(hr);
                    dev->lastShaderStage = 3;
                }
                return hr;
            }
        }
        return S_OK;
    }

    STDMETHODIMP SetGraph(ID2D1TransformGraph *graph) override {
        if (graph == nullptr) {
            return E_INVALIDARG;
        }
        return graph->SetSingleTransformNode(static_cast<ID2D1TransformNode *>(this));
    }

    /* ID2D1TransformNode */
    STDMETHODIMP_(UINT32) GetInputCount() const override {
        return inputCount;
    }

    /* ID2D1Transform */
    STDMETHODIMP MapOutputRectToInputRects(
        const D2D1_RECT_L *pOutputRect,
        D2D1_RECT_L *pInputRects,
        UINT32 inputRectsCount) const override {
        if (pOutputRect == nullptr) {
            return E_INVALIDARG;
        }
        for (UINT32 i = 0; i < inputRectsCount; ++i) {
            pInputRects[i] = *pOutputRect;
        }
        return S_OK;
    }

    STDMETHODIMP MapInputRectsToOutputRect(
        const D2D1_RECT_L *,
        const D2D1_RECT_L *,
        UINT32,
        D2D1_RECT_L *pOutputRect,
        D2D1_RECT_L *pOutputOpaqueSubRect) override {
        if (pOutputRect == nullptr || pOutputOpaqueSubRect == nullptr) {
            return E_INVALIDARG;
        }
        *pOutputRect = outputRect;
        pOutputOpaqueSubRect->left = 0;
        pOutputOpaqueSubRect->top = 0;
        pOutputOpaqueSubRect->right = 0;
        pOutputOpaqueSubRect->bottom = 0;
        return S_OK;
    }

    STDMETHODIMP MapInvalidRect(
        UINT32,
        D2D1_RECT_L,
        D2D1_RECT_L *pInvalidOutputRect) const override {
        if (pInvalidOutputRect == nullptr) {
            return E_INVALIDARG;
        }
        *pInvalidOutputRect = outputRect;
        return S_OK;
    }

    /* ID2D1DrawTransform */
    STDMETHODIMP SetDrawInfo(ID2D1DrawInfo *info) override {
        safe_release(&drawInfo);
        drawInfo = info;
        if (drawInfo != nullptr) {
            drawInfo->AddRef();
        }
        return S_OK;
    }

    /* Property callbacks */
    static HRESULT CALLBACK SetShaderDesc(IUnknown *effect, const BYTE *data, UINT32 dataSize) {
        if (effect == nullptr || data == nullptr || dataSize != sizeof(F2DShaderDescBlob)) {
            return E_INVALIDARG;
        }
        F2DShaderEffect *self = static_cast<F2DShaderEffect *>(static_cast<ID2D1EffectImpl *>(effect));
        memcpy(&self->shaderDesc, data, sizeof(F2DShaderDescBlob));
        return S_OK;
    }

    static HRESULT CALLBACK GetShaderDesc(const IUnknown *effect, BYTE *data, UINT32 dataSize, UINT32 *actualSize) {
        if (actualSize != nullptr) {
            *actualSize = sizeof(F2DShaderDescBlob);
        }
        if (data == nullptr || dataSize == 0) {
            return S_OK;
        }
        if (dataSize < sizeof(F2DShaderDescBlob)) {
            return E_NOT_SUFFICIENT_BUFFER;
        }
        const F2DShaderEffect *self = static_cast<const F2DShaderEffect *>(static_cast<const ID2D1EffectImpl *>(effect));
        memcpy(data, &self->shaderDesc, sizeof(F2DShaderDescBlob));
        return S_OK;
    }

    static HRESULT CALLBACK SetOutputRect(IUnknown *effect, const BYTE *data, UINT32 dataSize) {
        if (effect == nullptr || data == nullptr || dataSize != sizeof(D2D1_VECTOR_4F)) {
            return E_INVALIDARG;
        }
        D2D1_VECTOR_4F v;
        memcpy(&v, data, sizeof(v));
        F2DShaderEffect *self = static_cast<F2DShaderEffect *>(static_cast<ID2D1EffectImpl *>(effect));
        self->outputRect.left = static_cast<LONG>(v.x);
        self->outputRect.top = static_cast<LONG>(v.y);
        self->outputRect.right = static_cast<LONG>(v.z);
        self->outputRect.bottom = static_cast<LONG>(v.w);
        return S_OK;
    }

    static HRESULT CALLBACK GetOutputRect(const IUnknown *effect, BYTE *data, UINT32 dataSize, UINT32 *actualSize) {
        if (actualSize != nullptr) {
            *actualSize = sizeof(D2D1_VECTOR_4F);
        }
        if (data == nullptr || dataSize == 0) {
            return S_OK;
        }
        if (dataSize < sizeof(D2D1_VECTOR_4F)) {
            return E_NOT_SUFFICIENT_BUFFER;
        }
        const F2DShaderEffect *self = static_cast<const F2DShaderEffect *>(static_cast<const ID2D1EffectImpl *>(effect));
        D2D1_VECTOR_4F v;
        v.x = static_cast<float>(self->outputRect.left);
        v.y = static_cast<float>(self->outputRect.top);
        v.z = static_cast<float>(self->outputRect.right);
        v.w = static_cast<float>(self->outputRect.bottom);
        memcpy(data, &v, sizeof(v));
        return S_OK;
    }

    static HRESULT CALLBACK SetConstants(IUnknown *effect, const BYTE *data, UINT32 dataSize) {
        if (effect == nullptr) {
            return E_INVALIDARG;
        }
        if (dataSize > kMaxConstantsBytes) {
            return E_INVALIDARG;
        }
        F2DShaderEffect *self = static_cast<F2DShaderEffect *>(static_cast<ID2D1EffectImpl *>(effect));
        if (dataSize == 0 || data == nullptr) {
            self->constantsLen = 0;
            return S_OK;
        }
        memcpy(self->constantsBuf, data, dataSize);
        self->constantsLen = dataSize;
        return S_OK;
    }

    static HRESULT CALLBACK GetConstants(const IUnknown *effect, BYTE *data, UINT32 dataSize, UINT32 *actualSize) {
        const F2DShaderEffect *self = static_cast<const F2DShaderEffect *>(static_cast<const ID2D1EffectImpl *>(effect));
        if (actualSize != nullptr) {
            *actualSize = self->constantsLen;
        }
        if (data == nullptr || dataSize == 0) {
            return S_OK;
        }
        if (dataSize < self->constantsLen) {
            return E_NOT_SUFFICIENT_BUFFER;
        }
        if (self->constantsLen > 0) {
            memcpy(data, self->constantsBuf, self->constantsLen);
        }
        return S_OK;
    }

private:
    LONG refCount;
    uint32_t inputCount;
    D2D1_RECT_L outputRect;
    F2DShaderDescBlob shaderDesc;
    uint8_t constantsBuf[kMaxConstantsBytes];
    uint32_t constantsLen;
    ID2D1EffectContext *effectContext;
    ID2D1DrawInfo *drawInfo;
};

static HRESULT CALLBACK create_shader_gen_effect(IUnknown **ppEffectImpl) {
    if (ppEffectImpl == nullptr) {
        return E_INVALIDARG;
    }
    void *mem = calloc(1, sizeof(F2DShaderEffect));
    if (mem == nullptr) {
        return E_OUTOFMEMORY;
    }
    F2DShaderEffect *fx = new (F2DShaderPlacementTag{}, mem) F2DShaderEffect(0);
    *ppEffectImpl = static_cast<ID2D1EffectImpl *>(fx);
    return S_OK;
}

static HRESULT CALLBACK create_shader_tex_effect(IUnknown **ppEffectImpl) {
    if (ppEffectImpl == nullptr) {
        return E_INVALIDARG;
    }
    void *mem = calloc(1, sizeof(F2DShaderEffect));
    if (mem == nullptr) {
        return E_OUTOFMEMORY;
    }
    F2DShaderEffect *fx = new (F2DShaderPlacementTag{}, mem) F2DShaderEffect(kMaxShaderInputs);
    *ppEffectImpl = static_cast<ID2D1EffectImpl *>(fx);
    return S_OK;
}

static const D2D1_PROPERTY_BINDING kShaderBindings[] = {
    {L"ShaderDesc", F2DShaderEffect::SetShaderDesc, F2DShaderEffect::GetShaderDesc},
    {L"OutputRect", F2DShaderEffect::SetOutputRect, F2DShaderEffect::GetOutputRect},
    {L"Constants", F2DShaderEffect::SetConstants, F2DShaderEffect::GetConstants},
};

static const WCHAR kGenEffectXml[] =
    L"<?xml version='1.0'?>"
    L"<Effect>"
    L"  <Property name='DisplayName' type='string' value='FyneD2DShaderGen'/>"
    L"  <Property name='Author' type='string' value='Mod of Us'/>"
    L"  <Property name='Category' type='string' value='Rendering'/>"
    L"  <Property name='Description' type='string' value='Generic 0-input HLSL pixel shader'/>"
    L"  <Inputs></Inputs>"
    L"  <Property name='ShaderDesc' type='blob'>"
    L"    <Property name='DisplayName' type='string' value='ShaderDesc'/>"
    L"  </Property>"
    L"  <Property name='OutputRect' type='vector4'>"
    L"    <Property name='DisplayName' type='string' value='OutputRect'/>"
    L"    <Property name='Default' type='vector4' value='(0.0,0.0,0.0,0.0)'/>"
    L"  </Property>"
    L"  <Property name='Constants' type='blob'>"
    L"    <Property name='DisplayName' type='string' value='Constants'/>"
    L"  </Property>"
    L"</Effect>";

static const WCHAR kTexEffectXml[] =
    L"<?xml version='1.0'?>"
    L"<Effect>"
    L"  <Property name='DisplayName' type='string' value='FyneD2DShaderTex'/>"
    L"  <Property name='Author' type='string' value='Mod of Us'/>"
    L"  <Property name='Category' type='string' value='Rendering'/>"
    L"  <Property name='Description' type='string' value='Generic multi-input HLSL pixel shader'/>"
    L"  <Inputs>"
    L"    <Input name='Input0'/>"
    L"    <Input name='Input1'/>"
    L"    <Input name='Input2'/>"
    L"    <Input name='Input3'/>"
    L"  </Inputs>"
    L"  <Property name='ShaderDesc' type='blob'>"
    L"    <Property name='DisplayName' type='string' value='ShaderDesc'/>"
    L"  </Property>"
    L"  <Property name='OutputRect' type='vector4'>"
    L"    <Property name='DisplayName' type='string' value='OutputRect'/>"
    L"    <Property name='Default' type='vector4' value='(0.0,0.0,0.0,0.0)'/>"
    L"  </Property>"
    L"  <Property name='Constants' type='blob'>"
    L"    <Property name='DisplayName' type='string' value='Constants'/>"
    L"  </Property>"
    L"</Effect>";

static int32_t acquire_pooled_effect(F2DSurface *surf, bool useTex, ID2D1Effect **outEffect) {
    if (surf == nullptr || surf->d2dContext == nullptr || outEffect == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *outEffect = nullptr;

    ID2D1Effect ***poolPtr = useTex ? &surf->shaderTexPool : &surf->shaderGenPool;
    uint32_t *capPtr = useTex ? &surf->shaderTexCap : &surf->shaderGenCap;
    uint32_t *usedPtr = useTex ? &surf->shaderTexUsed : &surf->shaderGenUsed;

    uint32_t idx = *usedPtr;
    if (idx >= *capPtr) {
        uint32_t newCap = (*capPtr == 0u) ? 16u : (*capPtr * 2u);
        if (newCap < idx + 1u) {
            return static_cast<int32_t>(E_OUTOFMEMORY);
        }
        ID2D1Effect **grown = static_cast<ID2D1Effect **>(
            realloc(*poolPtr, static_cast<size_t>(newCap) * sizeof(ID2D1Effect *)));
        if (grown == nullptr) {
            return static_cast<int32_t>(E_OUTOFMEMORY);
        }
        memset(grown + *capPtr, 0, static_cast<size_t>(newCap - *capPtr) * sizeof(ID2D1Effect *));
        *poolPtr = grown;
        *capPtr = newCap;
    }

    ID2D1Effect *effect = (*poolPtr)[idx];
    if (effect == nullptr) {
        const GUID &clsid = useTex ? kCLSID_F2DShaderTexEffect : kCLSID_F2DShaderGenEffect;
        HRESULT hr = surf->d2dContext->CreateEffect(clsid, &effect);
        if (FAILED(hr) || effect == nullptr) {
            return map_hr(FAILED(hr) ? hr : E_FAIL);
        }
        (*poolPtr)[idx] = effect;
    }

    *usedPtr = idx + 1u;
    *outEffect = effect;
    return F2D_OK;
}

extern "C" {

int32_t f2d_shader_register_effects(F2DDevice *dev) {
    if (dev == nullptr || dev->d2dFactory == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (dev->customEffectsRegistered != 0) {
        return F2D_OK;
    }
    const UINT32 bindingCount = static_cast<UINT32>(sizeof(kShaderBindings) / sizeof(kShaderBindings[0]));
    HRESULT hr1 = dev->d2dFactory->RegisterEffectFromString(
        kCLSID_F2DShaderGenEffect,
        kGenEffectXml,
        kShaderBindings,
        bindingCount,
        create_shader_gen_effect);
    HRESULT hr2 = dev->d2dFactory->RegisterEffectFromString(
        kCLSID_F2DShaderTexEffect,
        kTexEffectXml,
        kShaderBindings,
        bindingCount,
        create_shader_tex_effect);
    if (FAILED(hr1)) {
        return map_hr(hr1);
    }
    if (FAILED(hr2)) {
        dev->d2dFactory->UnregisterEffect(kCLSID_F2DShaderGenEffect);
        return map_hr(hr2);
    }
    dev->customEffectsRegistered = 1;
    return F2D_OK;
}

void f2d_shader_unregister_effects(F2DDevice *dev) {
    if (dev == nullptr || dev->d2dFactory == nullptr || dev->customEffectsRegistered == 0) {
        return;
    }
    dev->d2dFactory->UnregisterEffect(kCLSID_F2DShaderGenEffect);
    dev->d2dFactory->UnregisterEffect(kCLSID_F2DShaderTexEffect);
    dev->customEffectsRegistered = 0;
}

void f2d_shader_surface_begin_frame(F2DSurface *surf) {
    if (surf == nullptr) {
        return;
    }
    surf->shaderGenUsed = 0;
    if (surf->shaderTexPool != nullptr) {
        uint32_t limit = surf->shaderTexUsed < surf->shaderTexCap ? surf->shaderTexUsed : surf->shaderTexCap;
        for (uint32_t i = 0; i < limit; ++i) {
            ID2D1Effect *fx = surf->shaderTexPool[i];
            if (fx != nullptr) {
                for (uint32_t k = 0; k < kMaxShaderInputs; ++k) {
                    fx->SetInput(k, nullptr);
                }
            }
        }
    }
    surf->shaderTexUsed = 0;
}

void f2d_shader_surface_destroy(F2DSurface *surf) {
    if (surf == nullptr) {
        return;
    }
    if (surf->shaderTexPool != nullptr) {
        for (uint32_t i = 0; i < surf->shaderTexCap; ++i) {
            ID2D1Effect *fx = surf->shaderTexPool[i];
            if (fx != nullptr) {
                for (uint32_t k = 0; k < kMaxShaderInputs; ++k) {
                    fx->SetInput(k, nullptr);
                }
                fx->Release();
                surf->shaderTexPool[i] = nullptr;
            }
        }
        free(surf->shaderTexPool);
        surf->shaderTexPool = nullptr;
    }
    surf->shaderTexCap = 0;
    surf->shaderTexUsed = 0;

    if (surf->shaderGenPool != nullptr) {
        for (uint32_t i = 0; i < surf->shaderGenCap; ++i) {
            ID2D1Effect *fx = surf->shaderGenPool[i];
            if (fx != nullptr) {
                fx->Release();
                surf->shaderGenPool[i] = nullptr;
            }
        }
        free(surf->shaderGenPool);
        surf->shaderGenPool = nullptr;
    }
    surf->shaderGenCap = 0;
    surf->shaderGenUsed = 0;
}

int32_t f2d_device_shader_status(F2DDevice *dev) {
    if (dev == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    return dev->customEffectsHr;
}

int32_t f2d_device_last_shader_error(F2DDevice *dev, int32_t *out_stage) {
    if (out_stage != nullptr) {
        *out_stage = 0;
    }
    if (dev == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (out_stage != nullptr) {
        *out_stage = dev->lastShaderStage;
    }
    return dev->lastShaderHr;
}

int32_t f2d_shader_compile_hlsl(
    F2DDevice *dev,
    const char *hlsl_src,
    uint32_t hlsl_len,
    const char *entry_point,
    const char *name,
    uint32_t input_count,
    F2DShaderProgram **out_prog,
    char *err_buf,
    uint32_t err_buf_len) {

    if (out_prog == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_prog = nullptr;
    if (err_buf != nullptr && err_buf_len > 0) {
        err_buf[0] = '\0';
    }
    if (dev == nullptr || hlsl_src == nullptr || hlsl_len == 0 || entry_point == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (input_count > kMaxShaderInputs) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    ID3DBlob *code = nullptr;
    ID3DBlob *errBlob = nullptr;
    HRESULT hr = D3DCompile(
        hlsl_src,
        hlsl_len,
        name != nullptr ? name : "fyned2d_shader",
        nullptr,
        nullptr,
        entry_point,
        "ps_4_0",
        D3DCOMPILE_OPTIMIZATION_LEVEL3,
        0,
        &code,
        &errBlob);
    if (FAILED(hr) || code == nullptr) {
        if (errBlob != nullptr && err_buf != nullptr && err_buf_len > 1) {
            const char *msg = static_cast<const char *>(errBlob->GetBufferPointer());
            SIZE_T msgLen = errBlob->GetBufferSize();
            if (msg != nullptr && msgLen > 0) {
                SIZE_T copyLen = msgLen;
                if (copyLen > err_buf_len - 1) {
                    copyLen = err_buf_len - 1;
                }
                memcpy(err_buf, msg, copyLen);
                err_buf[copyLen] = '\0';
            }
        }
        safe_release(&errBlob);
        safe_release(&code);
        return map_hr(FAILED(hr) ? hr : E_FAIL);
    }
    safe_release(&errBlob);

    SIZE_T byteLen = code->GetBufferSize();
    const void *bytePtr = code->GetBufferPointer();
    if (byteLen == 0 || bytePtr == nullptr) {
        safe_release(&code);
        return static_cast<int32_t>(E_FAIL);
    }

    F2DShaderProgram *prog = static_cast<F2DShaderProgram *>(calloc(1, sizeof(F2DShaderProgram)));
    if (prog == nullptr) {
        safe_release(&code);
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    prog->dxbc = static_cast<uint8_t *>(malloc(byteLen));
    if (prog->dxbc == nullptr) {
        free(prog);
        safe_release(&code);
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    memcpy(prog->dxbc, bytePtr, byteLen);
    prog->dxbcLen = static_cast<uint32_t>(byteLen);
    prog->inputCount = input_count;
    safe_release(&code);

    hr = CoCreateGuid(&prog->shaderId);
    if (FAILED(hr)) {
        free(prog->dxbc);
        free(prog);
        return map_hr(hr);
    }

    *out_prog = prog;
    return F2D_OK;
}

void f2d_shader_destroy(F2DShaderProgram *prog) {
    if (prog == nullptr) {
        return;
    }
    if (prog->dxbc != nullptr) {
        free(prog->dxbc);
        prog->dxbc = nullptr;
    }
    free(prog);
}

int32_t f2d_surface_draw_shader(
    F2DSurface *surf,
    F2DShaderProgram *prog,
    int32_t out_left,
    int32_t out_top,
    int32_t out_right,
    int32_t out_bottom,
    const uint8_t *cbuf,
    uint32_t cbuf_len,
    F2DBitmap *const *inputs,
    uint32_t input_count) {

    if (surf == nullptr || surf->d2dContext == nullptr || prog == nullptr || prog->dxbc == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (surf->dev == nullptr || surf->dev->customEffectsRegistered == 0) {
        if (surf->dev != nullptr && surf->dev->customEffectsHr != F2D_OK) {
            return surf->dev->customEffectsHr;
        }
        return static_cast<int32_t>(E_FAIL);
    }
    if (out_right <= out_left || out_bottom <= out_top) {
        return F2D_OK;
    }
    if (cbuf_len > kMaxConstantsBytes) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    bool useTex = prog->inputCount > 0;
    ID2D1Effect *effect = nullptr;
    int32_t poolRc = acquire_pooled_effect(surf, useTex, &effect);
    if (poolRc != F2D_OK || effect == nullptr) {
        return poolRc != F2D_OK ? poolRc : static_cast<int32_t>(E_FAIL);
    }

    if (useTex) {
        uint32_t limit = input_count < kMaxShaderInputs ? input_count : kMaxShaderInputs;
        for (uint32_t i = 0; i < kMaxShaderInputs; ++i) {
            ID2D1Image *img = nullptr;
            if (i < limit && inputs != nullptr && inputs[i] != nullptr) {
                img = inputs[i]->bitmap;
            }
            effect->SetInput(i, img);
        }
    }

    F2DShaderDescBlob desc;
    memset(&desc, 0, sizeof(desc));
    desc.shaderId = prog->shaderId;
    desc.dxbcPtr = reinterpret_cast<uintptr_t>(prog->dxbc);
    desc.devPtr = reinterpret_cast<uintptr_t>(surf->dev);
    desc.dxbcLen = prog->dxbcLen;
    desc.inputCount = prog->inputCount;
    HRESULT hr = effect->SetValue(
        F2D_SHADER_PROP_DESC,
        D2D1_PROPERTY_TYPE_BLOB,
        reinterpret_cast<const BYTE *>(&desc),
        sizeof(desc));
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    D2D1_VECTOR_4F rectVec;
    rectVec.x = static_cast<float>(out_left);
    rectVec.y = static_cast<float>(out_top);
    rectVec.z = static_cast<float>(out_right);
    rectVec.w = static_cast<float>(out_bottom);
    hr = effect->SetValue(
        F2D_SHADER_PROP_OUTPUT_RECT,
        D2D1_PROPERTY_TYPE_VECTOR4,
        reinterpret_cast<const BYTE *>(&rectVec),
        sizeof(rectVec));
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    static const uint8_t kEmptyConst = 0;
    const BYTE *constPtr = (cbuf != nullptr && cbuf_len > 0) ? cbuf : &kEmptyConst;
    hr = effect->SetValue(
        F2D_SHADER_PROP_CONSTANTS,
        D2D1_PROPERTY_TYPE_BLOB,
        constPtr,
        cbuf_len);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    D2D1_UNIT_MODE prevUnit = surf->d2dContext->GetUnitMode();
    surf->d2dContext->SetUnitMode(D2D1_UNIT_MODE_PIXELS);

    D2D1_POINT_2F targetOffset;
    targetOffset.x = static_cast<float>(out_left);
    targetOffset.y = static_cast<float>(out_top);
    D2D1_RECT_F imageRect;
    imageRect.left = static_cast<float>(out_left);
    imageRect.top = static_cast<float>(out_top);
    imageRect.right = static_cast<float>(out_right);
    imageRect.bottom = static_cast<float>(out_bottom);

    surf->d2dContext->DrawImage(
        effect,
        &targetOffset,
        &imageRect,
        D2D1_INTERPOLATION_MODE_NEAREST_NEIGHBOR,
        D2D1_COMPOSITE_MODE_SOURCE_OVER);

    surf->d2dContext->SetUnitMode(prevUnit);
    return F2D_OK;
}

int32_t f2d_surface_draw_backdrop_blur(
    F2DSurface *surf,
    int32_t x,
    int32_t y,
    int32_t w,
    int32_t h,
    float std_dev_px,
    float corner_radius_px) {

    if (surf == nullptr || surf->d2dContext == nullptr || surf->dev == nullptr || surf->dev->d2dFactory == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (w <= 0 || h <= 0 || std_dev_px <= 0.0f) {
        return F2D_OK;
    }

    int32_t x0 = x < 0 ? 0 : x;
    int32_t y0 = y < 0 ? 0 : y;
    int32_t x1 = x + w;
    int32_t y1 = y + h;
    if (x1 > static_cast<int32_t>(surf->width)) {
        x1 = static_cast<int32_t>(surf->width);
    }
    if (y1 > static_cast<int32_t>(surf->height)) {
        y1 = static_cast<int32_t>(surf->height);
    }
    if (x1 <= x0 || y1 <= y0) {
        return F2D_OK;
    }
    uint32_t bw = static_cast<uint32_t>(x1 - x0);
    uint32_t bh = static_cast<uint32_t>(y1 - y0);

    if (surf->blurScratch == nullptr || surf->blurScratchW != bw || surf->blurScratchH != bh) {
        if (surf->blurEffect != nullptr) {
            surf->blurEffect->SetInput(0, nullptr);
        }
        safe_release(&surf->blurScratch);
        D2D1_SIZE_U sz;
        sz.width = bw;
        sz.height = bh;
        D2D1_BITMAP_PROPERTIES1 props;
        memset(&props, 0, sizeof(props));
        props.pixelFormat.format = DXGI_FORMAT_B8G8R8A8_UNORM;
        props.pixelFormat.alphaMode = D2D1_ALPHA_MODE_PREMULTIPLIED;
        props.dpiX = 96.0f;
        props.dpiY = 96.0f;
        props.bitmapOptions = D2D1_BITMAP_OPTIONS_NONE;
        HRESULT hr = surf->d2dContext->CreateBitmap(sz, nullptr, 0, &props, &surf->blurScratch);
        if (FAILED(hr) || surf->blurScratch == nullptr) {
            return map_hr(FAILED(hr) ? hr : E_FAIL);
        }
        surf->blurScratchW = bw;
        surf->blurScratchH = bh;
    }

    D2D1_POINT_2U destPt;
    destPt.x = 0;
    destPt.y = 0;
    D2D1_RECT_U srcRect;
    srcRect.left = static_cast<UINT32>(x0);
    srcRect.top = static_cast<UINT32>(y0);
    srcRect.right = static_cast<UINT32>(x1);
    srcRect.bottom = static_cast<UINT32>(y1);

    bool hadClip = (surf->clipActive != 0);
    if (hadClip) {
        surf->d2dContext->PopAxisAlignedClip();
    }

    HRESULT hr = surf->blurScratch->CopyFromRenderTarget(&destPt, surf->d2dContext, &srcRect);
    if (FAILED(hr)) {
        if (hadClip) {
            surf->d2dContext->PushAxisAlignedClip(&surf->clipRect, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
        }
        return map_hr(hr);
    }

    if (surf->blurEffect == nullptr) {
        hr = surf->d2dContext->CreateEffect(kCLSID_D2D1GaussianBlur, &surf->blurEffect);
        if (FAILED(hr) || surf->blurEffect == nullptr) {
            if (hadClip) {
                surf->d2dContext->PushAxisAlignedClip(&surf->clipRect, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
            }
            return map_hr(FAILED(hr) ? hr : E_FAIL);
        }
    }

    surf->blurEffect->SetInput(0, surf->blurScratch);
    hr = surf->blurEffect->SetValue(
        D2D1_GAUSSIANBLUR_PROP_STANDARD_DEVIATION,
        D2D1_PROPERTY_TYPE_FLOAT,
        reinterpret_cast<const BYTE *>(&std_dev_px),
        sizeof(std_dev_px));
    if (FAILED(hr)) {
        surf->blurEffect->SetInput(0, nullptr);
        if (hadClip) {
            surf->d2dContext->PushAxisAlignedClip(&surf->clipRect, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
        }
        return map_hr(hr);
    }
    D2D1_BORDER_MODE borderMode = D2D1_BORDER_MODE_HARD;
    surf->blurEffect->SetValue(
        D2D1_GAUSSIANBLUR_PROP_BORDER_MODE,
        D2D1_PROPERTY_TYPE_ENUM,
        reinterpret_cast<const BYTE *>(&borderMode),
        sizeof(borderMode));
    /* D2D1_GAUSSIANBLUR_OPTIMIZATION_BALANCED (missing in older MinGW headers) */
    UINT32 optMode = 1u;
    surf->blurEffect->SetValue(
        D2D1_GAUSSIANBLUR_PROP_OPTIMIZATION,
        D2D1_PROPERTY_TYPE_ENUM,
        reinterpret_cast<const BYTE *>(&optMode),
        sizeof(optMode));

    D2D1_UNIT_MODE prevUnit = surf->d2dContext->GetUnitMode();
    D2D1_MATRIX_3X2_F prevTransform;
    surf->d2dContext->GetTransform(&prevTransform);
    surf->d2dContext->SetUnitMode(D2D1_UNIT_MODE_PIXELS);

    D2D1_POINT_2F targetOffset;
    targetOffset.x = static_cast<float>(x0);
    targetOffset.y = static_cast<float>(y0);
    D2D1_RECT_F imageRect;
    imageRect.left = 0.0f;
    imageRect.top = 0.0f;
    imageRect.right = static_cast<float>(bw);
    imageRect.bottom = static_cast<float>(bh);

    ID2D1Effect *drawOutput = surf->blurEffect;
    ID2D1RoundedRectangleGeometry *localGeom = nullptr;
    ID2D1CommandList *maskList = nullptr;

    if (corner_radius_px > 0.0f && surf->brush != nullptr && surf->targetBitmap != nullptr) {
        D2D1_ROUNDED_RECT rr;
        rr.rect.left = 0.0f;
        rr.rect.top = 0.0f;
        rr.rect.right = static_cast<float>(bw);
        rr.rect.bottom = static_cast<float>(bh);
        rr.radiusX = corner_radius_px;
        rr.radiusY = corner_radius_px;

        HRESULT maskHr = surf->dev->d2dFactory->CreateRoundedRectangleGeometry(&rr, &localGeom);
        if (SUCCEEDED(maskHr) && localGeom != nullptr) {
            maskHr = surf->d2dContext->CreateCommandList(&maskList);
        }
        if (SUCCEEDED(maskHr) && maskList != nullptr) {
            D2D1_MATRIX_3X2_F identity;
            identity._11 = 1.0f;
            identity._12 = 0.0f;
            identity._21 = 0.0f;
            identity._22 = 1.0f;
            identity._31 = 0.0f;
            identity._32 = 0.0f;

            surf->d2dContext->SetTransform(&identity);
            surf->d2dContext->SetTarget(maskList);
            D2D1_COLOR_F white;
            white.r = 1.0f;
            white.g = 1.0f;
            white.b = 1.0f;
            white.a = 1.0f;
            surf->brush->SetColor(&white);
            surf->d2dContext->FillGeometry(localGeom, surf->brush, nullptr);
            surf->d2dContext->SetTarget(surf->targetBitmap);
            surf->d2dContext->SetTransform(&prevTransform);
            maskHr = maskList->Close();
        }

        if (SUCCEEDED(maskHr) && maskList != nullptr) {
            if (surf->blurCompositeIn == nullptr) {
                maskHr = surf->d2dContext->CreateEffect(kCLSID_D2D1Composite, &surf->blurCompositeIn);
                if (SUCCEEDED(maskHr) && surf->blurCompositeIn != nullptr) {
                    D2D1_COMPOSITE_MODE modeIn = D2D1_COMPOSITE_MODE_SOURCE_IN;
                    maskHr = surf->blurCompositeIn->SetValue(
                        D2D1_COMPOSITE_PROP_MODE,
                        D2D1_PROPERTY_TYPE_ENUM,
                        reinterpret_cast<const BYTE *>(&modeIn),
                        sizeof(modeIn));
                }
            }
            if (SUCCEEDED(maskHr) && surf->blurCompositeOut == nullptr) {
                maskHr = surf->d2dContext->CreateEffect(kCLSID_D2D1Composite, &surf->blurCompositeOut);
                if (SUCCEEDED(maskHr) && surf->blurCompositeOut != nullptr) {
                    D2D1_COMPOSITE_MODE modeOut = D2D1_COMPOSITE_MODE_DESTINATION_OUT;
                    maskHr = surf->blurCompositeOut->SetValue(
                        D2D1_COMPOSITE_PROP_MODE,
                        D2D1_PROPERTY_TYPE_ENUM,
                        reinterpret_cast<const BYTE *>(&modeOut),
                        sizeof(modeOut));
                }
            }
            if (SUCCEEDED(maskHr) && surf->blurCompositePlus == nullptr) {
                maskHr = surf->d2dContext->CreateEffect(kCLSID_D2D1Composite, &surf->blurCompositePlus);
                if (SUCCEEDED(maskHr) && surf->blurCompositePlus != nullptr) {
                    D2D1_COMPOSITE_MODE modePlus = D2D1_COMPOSITE_MODE_PLUS;
                    maskHr = surf->blurCompositePlus->SetValue(
                        D2D1_COMPOSITE_PROP_MODE,
                        D2D1_PROPERTY_TYPE_ENUM,
                        reinterpret_cast<const BYTE *>(&modePlus),
                        sizeof(modePlus));
                }
            }

            if (SUCCEEDED(maskHr) &&
                surf->blurCompositeIn != nullptr &&
                surf->blurCompositeOut != nullptr &&
                surf->blurCompositePlus != nullptr) {
                /* Input 0 = Destination, Input 1 = Source. */
                surf->blurCompositeIn->SetInput(0, maskList);
                surf->blurCompositeIn->SetInputEffect(1, surf->blurEffect);

                surf->blurCompositeOut->SetInput(0, surf->blurScratch);
                surf->blurCompositeOut->SetInput(1, maskList);

                surf->blurCompositePlus->SetInputEffect(0, surf->blurCompositeOut);
                surf->blurCompositePlus->SetInputEffect(1, surf->blurCompositeIn);

                drawOutput = surf->blurCompositePlus;
            }
        }
    }

    if (hadClip) {
        surf->d2dContext->SetUnitMode(prevUnit);
        surf->d2dContext->PushAxisAlignedClip(&surf->clipRect, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
        surf->d2dContext->SetUnitMode(D2D1_UNIT_MODE_PIXELS);
    }

    surf->d2dContext->DrawImage(
        drawOutput,
        &targetOffset,
        &imageRect,
        D2D1_INTERPOLATION_MODE_NEAREST_NEIGHBOR,
        D2D1_COMPOSITE_MODE_BOUNDED_SOURCE_COPY);

    HRESULT flushHr = surf->d2dContext->Flush();

    if (surf->blurCompositePlus != nullptr) {
        surf->blurCompositePlus->SetInput(0, nullptr);
        surf->blurCompositePlus->SetInput(1, nullptr);
    }
    if (surf->blurCompositeOut != nullptr) {
        surf->blurCompositeOut->SetInput(0, nullptr);
        surf->blurCompositeOut->SetInput(1, nullptr);
    }
    if (surf->blurCompositeIn != nullptr) {
        surf->blurCompositeIn->SetInput(0, nullptr);
        surf->blurCompositeIn->SetInput(1, nullptr);
    }
    surf->blurEffect->SetInput(0, nullptr);
    safe_release(&maskList);
    safe_release(&localGeom);
    surf->d2dContext->SetTransform(&prevTransform);
    surf->d2dContext->SetUnitMode(prevUnit);
    return map_hr(flushHr);
}

} /* extern "C" */
