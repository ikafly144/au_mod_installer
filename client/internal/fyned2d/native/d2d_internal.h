#ifndef FYNED2D_D2D_INTERNAL_H
#define FYNED2D_D2D_INTERNAL_H

#include "d2d_shim.h"

#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <d2d1_1.h>
#include <dwrite_3.h>
#include <dcomp.h>
#include <dwmapi.h>
#include <stdlib.h>
#include <string.h>

#ifndef D2DERR_RECREATE_TARGET
#define D2DERR_RECREATE_TARGET static_cast<HRESULT>(0x8899000CL)
#endif

struct F2DDevice {
    ID3D11Device *d3dDevice;
    ID3D11DeviceContext *d3dContext;
    IDXGIDevice *dxgiDevice;
    ID2D1Factory1 *d2dFactory;
    ID2D1Device *d2dDevice;
    IDCompositionDevice *dcompDevice;
    IDWriteFactory *dwriteFactory;
    IDWriteFactory5 *dwriteFactory5;
    IDWriteInMemoryFontFileLoader *inMemFontLoader;
    int32_t isWarp;
    int32_t customEffectsRegistered;
    int32_t customEffectsHr;
    int32_t lastShaderHr;
    int32_t lastShaderStage;
};

struct F2DSurface {
    F2DDevice *dev;
    HWND hwnd;
    uint32_t width;
    uint32_t height;
    float dpi;
    IDXGISwapChain1 *swapChain;
    ID2D1DeviceContext *d2dContext;
    ID2D1Bitmap1 *targetBitmap;
    ID2D1SolidColorBrush *brush;
    IDCompositionTarget *dcompTarget;
    IDCompositionVisual *dcompVisual;
    ID2D1Effect **shaderGenPool;
    uint32_t shaderGenCap;
    uint32_t shaderGenUsed;
    ID2D1Effect **shaderTexPool;
    uint32_t shaderTexCap;
    uint32_t shaderTexUsed;
    ID2D1Effect *blurEffect;
    ID2D1Effect *blurCompositeIn;
    ID2D1Effect *blurCompositeOut;
    ID2D1Effect *blurCompositePlus;
    ID2D1Bitmap1 *blurScratch;
    uint32_t blurScratchW;
    uint32_t blurScratchH;
    int32_t clipActive;
    D2D1_RECT_F clipRect;
};

struct F2DBitmap {
    ID2D1Bitmap1 *bitmap;
    ID2D1BitmapBrush *brush;
    uint32_t width;
    uint32_t height;
};

struct F2DFont {
    IDWriteFontCollection1 *collection;
    WCHAR familyName[256];
};

struct F2DTextLayout {
    IDWriteTextLayout *layout;
    F2DTextMetrics metrics;
};

template <typename T>
static inline void safe_release(T **ptr) {
    if (ptr != nullptr && *ptr != nullptr) {
        (*ptr)->Release();
        *ptr = nullptr;
    }
}

static inline int32_t map_hr(HRESULT hr) {
    if (SUCCEEDED(hr)) {
        return F2D_OK;
    }
    if (hr == DXGI_ERROR_DEVICE_REMOVED ||
        hr == DXGI_ERROR_DEVICE_RESET ||
        hr == D2DERR_RECREATE_TARGET) {
        return F2D_ERR_DEVICE_LOST;
    }
    return static_cast<int32_t>(hr);
}

static inline D2D1_COLOR_F to_d2d_color(F2DColor c) {
    D2D1_COLOR_F out;
    out.r = c.r;
    out.g = c.g;
    out.b = c.b;
    out.a = c.a;
    return out;
}

#ifdef __cplusplus
extern "C" {
#endif

int32_t f2d_shader_register_effects(F2DDevice *dev);
void f2d_shader_unregister_effects(F2DDevice *dev);
void f2d_shader_surface_begin_frame(F2DSurface *surf);
void f2d_shader_surface_destroy(F2DSurface *surf);

#ifdef __cplusplus
}
#endif

#endif /* FYNED2D_D2D_INTERNAL_H */
