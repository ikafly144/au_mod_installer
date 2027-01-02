/*
 * Strict C-subset C++ Direct2D 1.1 / D3D11 / DirectComposition / DirectWrite shim.
 * Compiled with: -std=c++17 -fno-exceptions -fno-rtti -O2
 * Rules: NO STL, NO exceptions, NO RTTI, NO new/delete, NO static objects with ctors/dtors.
 * This keeps zero dependency on libgcc_s / libstdc++ DLLs and avoids -static-libgcc.
 */

#include "d2d_internal.h"

#ifndef DWMWA_NCRENDERING_POLICY
#define DWMWA_NCRENDERING_POLICY 2
#endif

#ifndef DWMWA_USE_IMMERSIVE_DARK_MODE
#define DWMWA_USE_IMMERSIVE_DARK_MODE 20
#endif

#ifndef DWMWA_WINDOW_CORNER_PREF
#define DWMWA_WINDOW_CORNER_PREF 33
#endif

#ifndef DWMWA_BORDER_COLOR
#define DWMWA_BORDER_COLOR 34
#endif

#ifndef DWMWA_CAPTION_COLOR
#define DWMWA_CAPTION_COLOR 35
#endif

#ifndef DWMWA_TEXT_COLOR
#define DWMWA_TEXT_COLOR 36
#endif

#ifndef DWMWA_SYSTEMBACKDROP_TYPE
#define DWMWA_SYSTEMBACKDROP_TYPE 38
#endif

#ifndef DWMNCRP_ENABLED
#define DWMNCRP_ENABLED 2
#endif

#ifndef DWMWCP_ROUND
#define DWMWCP_ROUND 2
#endif

#ifndef DWMSBT_NONE
#define DWMSBT_NONE 1
#endif

#ifndef DWMSBT_MAINWINDOW
#define DWMSBT_MAINWINDOW 2
#endif

#ifndef DWMSBT_TRANSIENTWINDOW
#define DWMSBT_TRANSIENTWINDOW 3
#endif

#ifndef DWMSBT_TABBEDWINDOW
#define DWMSBT_TABBEDWINDOW 4
#endif

/* D2D1_DRAW_TEXT_OPTIONS_ENABLE_COLOR_FONT */
static const D2D1_DRAW_TEXT_OPTIONS kDrawTextEnableColorFont =
    static_cast<D2D1_DRAW_TEXT_OPTIONS>(0x00000004);

static inline uint32_t clamp_dim(uint32_t v) {
    return v == 0 ? 1u : v;
}

static inline float clamp_dpi(float dpi) {
    return dpi <= 0.0f ? 96.0f : dpi;
}

static HRESULT create_target_bitmap(F2DSurface *surf) {
    if (surf == nullptr || surf->swapChain == nullptr || surf->d2dContext == nullptr) {
        return E_INVALIDARG;
    }

    IDXGISurface *dxgiBackBuffer = nullptr;
    HRESULT hr = surf->swapChain->GetBuffer(
        0,
        __uuidof(IDXGISurface),
        reinterpret_cast<void **>(&dxgiBackBuffer));
    if (FAILED(hr)) {
        return hr;
    }

    D2D1_BITMAP_PROPERTIES1 props;
    props.pixelFormat.format = DXGI_FORMAT_B8G8R8A8_UNORM;
    props.pixelFormat.alphaMode = D2D1_ALPHA_MODE_PREMULTIPLIED;
    props.dpiX = surf->dpi;
    props.dpiY = surf->dpi;
    props.bitmapOptions = static_cast<D2D1_BITMAP_OPTIONS>(
        D2D1_BITMAP_OPTIONS_TARGET | D2D1_BITMAP_OPTIONS_CANNOT_DRAW);
    props.colorContext = nullptr;

    ID2D1Bitmap1 *bitmap = nullptr;
    hr = surf->d2dContext->CreateBitmapFromDxgiSurface(dxgiBackBuffer, &props, &bitmap);
    safe_release(&dxgiBackBuffer);
    if (FAILED(hr)) {
        return hr;
    }

    surf->d2dContext->SetDpi(surf->dpi, surf->dpi);
    surf->d2dContext->SetTarget(bitmap);
    safe_release(&surf->targetBitmap);
    surf->targetBitmap = bitmap;
    return S_OK;
}

static HRESULT create_text_layout(
    F2DDevice *dev,
    const uint16_t *text,
    uint32_t text_len,
    const uint16_t *font_family,
    float font_size,
    int32_t bold,
    int32_t italic,
    float max_width,
    float max_height,
    IDWriteTextFormat **out_format,
    IDWriteTextLayout **out_layout) {

    if (dev == nullptr || dev->dwriteFactory == nullptr || out_format == nullptr || out_layout == nullptr) {
        return E_INVALIDARG;
    }

    static const WCHAR kDefaultFamily[] = L"Segoe UI";
    const WCHAR *family = kDefaultFamily;
    if (font_family != nullptr && font_family[0] != 0) {
        family = reinterpret_cast<const WCHAR *>(font_family);
    }

    DWRITE_FONT_WEIGHT weight = bold ? DWRITE_FONT_WEIGHT_BOLD : DWRITE_FONT_WEIGHT_REGULAR;
    DWRITE_FONT_STYLE style = italic ? DWRITE_FONT_STYLE_ITALIC : DWRITE_FONT_STYLE_NORMAL;
    float size = font_size > 0.0f ? font_size : 14.0f;

    IDWriteTextFormat *format = nullptr;
    HRESULT hr = dev->dwriteFactory->CreateTextFormat(
        family,
        nullptr,
        weight,
        style,
        DWRITE_FONT_STRETCH_NORMAL,
        size,
        L"",
        &format);
    if (FAILED(hr)) {
        return hr;
    }

    static const WCHAR kEmptyText[] = L"";
    const WCHAR *srcText = (text != nullptr && text_len > 0)
        ? reinterpret_cast<const WCHAR *>(text)
        : kEmptyText;

    float layoutW = max_width > 0.0f ? max_width : 100000.0f;
    float layoutH = max_height > 0.0f ? max_height : 100000.0f;

    IDWriteTextLayout *layout = nullptr;
    hr = dev->dwriteFactory->CreateTextLayout(
        srcText,
        text_len,
        format,
        layoutW,
        layoutH,
        &layout);
    if (FAILED(hr)) {
        safe_release(&format);
        return hr;
    }

    *out_format = format;
    *out_layout = layout;
    return S_OK;
}

int32_t f2d_device_create(F2DDevice **out_dev, int32_t *out_is_warp) {
    if (out_dev == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_dev = nullptr;
    if (out_is_warp != nullptr) {
        *out_is_warp = 0;
    }

    F2DDevice *dev = static_cast<F2DDevice *>(calloc(1, sizeof(F2DDevice)));
    if (dev == nullptr) {
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }

    UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
    D3D_FEATURE_LEVEL featureLevels[] = {
        D3D_FEATURE_LEVEL_11_1,
        D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_10_1,
        D3D_FEATURE_LEVEL_10_0
    };
    D3D_FEATURE_LEVEL achieved = D3D_FEATURE_LEVEL_11_0;

    HRESULT hr = D3D11CreateDevice(
        nullptr,
        D3D_DRIVER_TYPE_HARDWARE,
        nullptr,
        flags,
        featureLevels,
        sizeof(featureLevels) / sizeof(featureLevels[0]),
        D3D11_SDK_VERSION,
        &dev->d3dDevice,
        &achieved,
        &dev->d3dContext);
    if (FAILED(hr)) {
        dev->isWarp = 1;
        hr = D3D11CreateDevice(
            nullptr,
            D3D_DRIVER_TYPE_WARP,
            nullptr,
            flags,
            featureLevels,
            sizeof(featureLevels) / sizeof(featureLevels[0]),
            D3D11_SDK_VERSION,
            &dev->d3dDevice,
            &achieved,
            &dev->d3dContext);
    }
    if (FAILED(hr)) {
        f2d_device_destroy(dev);
        return map_hr(hr);
    }

    hr = dev->d3dDevice->QueryInterface(
        __uuidof(IDXGIDevice),
        reinterpret_cast<void **>(&dev->dxgiDevice));
    if (FAILED(hr)) {
        f2d_device_destroy(dev);
        return map_hr(hr);
    }

    D2D1_FACTORY_OPTIONS opts;
    opts.debugLevel = D2D1_DEBUG_LEVEL_NONE;
    hr = D2D1CreateFactory(
        D2D1_FACTORY_TYPE_SINGLE_THREADED,
        __uuidof(ID2D1Factory1),
        &opts,
        reinterpret_cast<void **>(&dev->d2dFactory));
    if (FAILED(hr)) {
        f2d_device_destroy(dev);
        return map_hr(hr);
    }

    hr = dev->d2dFactory->CreateDevice(dev->dxgiDevice, &dev->d2dDevice);
    if (FAILED(hr)) {
        f2d_device_destroy(dev);
        return map_hr(hr);
    }

    hr = DCompositionCreateDevice(
        dev->dxgiDevice,
        __uuidof(IDCompositionDevice),
        reinterpret_cast<void **>(&dev->dcompDevice));
    if (FAILED(hr)) {
        f2d_device_destroy(dev);
        return map_hr(hr);
    }

    IDWriteFactory5 *dwrite5 = nullptr;
    hr = DWriteCreateFactory(
        DWRITE_FACTORY_TYPE_SHARED,
        __uuidof(IDWriteFactory5),
        reinterpret_cast<IUnknown **>(&dwrite5));
    if (SUCCEEDED(hr) && dwrite5 != nullptr) {
        dev->dwriteFactory5 = dwrite5;
        dwrite5->AddRef();
        dev->dwriteFactory = dwrite5;

        IDWriteInMemoryFontFileLoader *loader = nullptr;
        if (SUCCEEDED(dwrite5->CreateInMemoryFontFileLoader(&loader)) && loader != nullptr) {
            if (SUCCEEDED(dwrite5->RegisterFontFileLoader(loader))) {
                dev->inMemFontLoader = loader;
            } else {
                safe_release(&loader);
            }
        }
    } else {
        hr = DWriteCreateFactory(
            DWRITE_FACTORY_TYPE_SHARED,
            __uuidof(IDWriteFactory),
            reinterpret_cast<IUnknown **>(&dev->dwriteFactory));
        if (FAILED(hr)) {
            f2d_device_destroy(dev);
            return map_hr(hr);
        }
    }

    dev->customEffectsHr = f2d_shader_register_effects(dev);

    if (out_is_warp != nullptr) {
        *out_is_warp = dev->isWarp;
    }
    *out_dev = dev;
    return F2D_OK;
}

void f2d_device_destroy(F2DDevice *dev) {
    if (dev == nullptr) {
        return;
    }
    f2d_shader_unregister_effects(dev);
    if (dev->inMemFontLoader != nullptr && dev->dwriteFactory != nullptr) {
        dev->dwriteFactory->UnregisterFontFileLoader(dev->inMemFontLoader);
        safe_release(&dev->inMemFontLoader);
    }
    safe_release(&dev->dwriteFactory5);
    safe_release(&dev->dwriteFactory);
    safe_release(&dev->dcompDevice);
    safe_release(&dev->d2dDevice);
    safe_release(&dev->d2dFactory);
    safe_release(&dev->dxgiDevice);
    safe_release(&dev->d3dContext);
    safe_release(&dev->d3dDevice);
    free(dev);
}

int32_t f2d_surface_create(F2DDevice *dev, uintptr_t hwnd, uint32_t width, uint32_t height, float dpi, F2DSurface **out_surf) {
    if (dev == nullptr || hwnd == 0 || out_surf == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_surf = nullptr;

    F2DSurface *surf = static_cast<F2DSurface *>(calloc(1, sizeof(F2DSurface)));
    if (surf == nullptr) {
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }

    surf->dev = dev;
    surf->hwnd = reinterpret_cast<HWND>(hwnd);
    surf->width = clamp_dim(width);
    surf->height = clamp_dim(height);
    surf->dpi = clamp_dpi(dpi);

    IDXGIAdapter *adapter = nullptr;
    HRESULT hr = dev->dxgiDevice->GetAdapter(&adapter);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    IDXGIFactory2 *dxgiFactory = nullptr;
    hr = adapter->GetParent(
        __uuidof(IDXGIFactory2),
        reinterpret_cast<void **>(&dxgiFactory));
    safe_release(&adapter);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    DXGI_SWAP_CHAIN_DESC1 scDesc;
    memset(&scDesc, 0, sizeof(scDesc));
    scDesc.Width = surf->width;
    scDesc.Height = surf->height;
    scDesc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    scDesc.Stereo = FALSE;
    scDesc.SampleDesc.Count = 1;
    scDesc.SampleDesc.Quality = 0;
    scDesc.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
    scDesc.BufferCount = 2;
    scDesc.Scaling = DXGI_SCALING_STRETCH;
    scDesc.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
    scDesc.AlphaMode = DXGI_ALPHA_MODE_PREMULTIPLIED;

    hr = dxgiFactory->CreateSwapChainForComposition(
        dev->d3dDevice,
        &scDesc,
        nullptr,
        &surf->swapChain);
    safe_release(&dxgiFactory);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = dev->d2dDevice->CreateDeviceContext(
        D2D1_DEVICE_CONTEXT_OPTIONS_NONE,
        &surf->d2dContext);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = create_target_bitmap(surf);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    D2D1_COLOR_F white;
    white.r = 1.0f;
    white.g = 1.0f;
    white.b = 1.0f;
    white.a = 1.0f;
    hr = surf->d2dContext->CreateSolidColorBrush(&white, nullptr, &surf->brush);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = dev->dcompDevice->CreateTargetForHwnd(surf->hwnd, TRUE, &surf->dcompTarget);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = dev->dcompDevice->CreateVisual(&surf->dcompVisual);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = surf->dcompVisual->SetContent(surf->swapChain);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = surf->dcompTarget->SetRoot(surf->dcompVisual);
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    hr = dev->dcompDevice->Commit();
    if (FAILED(hr)) {
        f2d_surface_destroy(surf);
        return map_hr(hr);
    }

    *out_surf = surf;
    return F2D_OK;
}

void f2d_surface_destroy(F2DSurface *surf) {
    if (surf == nullptr) {
        return;
    }
    if (surf->d2dContext != nullptr) {
        surf->d2dContext->SetTarget(nullptr);
    }
    if (surf->blurEffect != nullptr) {
        surf->blurEffect->SetInput(0, nullptr);
    }
    if (surf->blurCompositeIn != nullptr) {
        surf->blurCompositeIn->SetInput(0, nullptr);
        surf->blurCompositeIn->SetInput(1, nullptr);
    }
    if (surf->blurCompositeOut != nullptr) {
        surf->blurCompositeOut->SetInput(0, nullptr);
        surf->blurCompositeOut->SetInput(1, nullptr);
    }
    if (surf->blurCompositePlus != nullptr) {
        surf->blurCompositePlus->SetInput(0, nullptr);
        surf->blurCompositePlus->SetInput(1, nullptr);
    }
    f2d_shader_surface_destroy(surf);
    safe_release(&surf->blurCompositePlus);
    safe_release(&surf->blurCompositeOut);
    safe_release(&surf->blurCompositeIn);
    safe_release(&surf->blurEffect);
    safe_release(&surf->blurScratch);
    safe_release(&surf->dcompVisual);
    safe_release(&surf->dcompTarget);
    safe_release(&surf->brush);
    safe_release(&surf->targetBitmap);
    safe_release(&surf->d2dContext);
    safe_release(&surf->swapChain);
    free(surf);
}

int32_t f2d_surface_resize(F2DSurface *surf, uint32_t width, uint32_t height, float dpi) {
    if (surf == nullptr || surf->swapChain == nullptr || surf->d2dContext == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    uint32_t w = clamp_dim(width);
    uint32_t h = clamp_dim(height);
    float d = clamp_dpi(dpi);

    if (w == surf->width && h == surf->height && surf->targetBitmap != nullptr) {
        if (d != surf->dpi) {
            surf->dpi = d;
            surf->d2dContext->SetDpi(d, d);
        }
        return F2D_OK;
    }

    surf->d2dContext->SetTarget(nullptr);
    safe_release(&surf->targetBitmap);

    HRESULT hr = surf->swapChain->ResizeBuffers(2, w, h, DXGI_FORMAT_B8G8R8A8_UNORM, 0);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    surf->width = w;
    surf->height = h;
    surf->dpi = d;

    hr = create_target_bitmap(surf);
    return map_hr(hr);
}

int32_t f2d_surface_begin_draw(F2DSurface *surf, F2DColor clear_color) {
    if (surf == nullptr || surf->d2dContext == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    f2d_shader_surface_begin_frame(surf);
    surf->clipActive = 0;
    surf->d2dContext->BeginDraw();
    D2D1_MATRIX_3X2_F identity;
    identity._11 = 1.0f;
    identity._12 = 0.0f;
    identity._21 = 0.0f;
    identity._22 = 1.0f;
    identity._31 = 0.0f;
    identity._32 = 0.0f;
    surf->d2dContext->SetTransform(&identity);

    D2D1_COLOR_F c = to_d2d_color(clear_color);
    surf->d2dContext->Clear(&c);
    return F2D_OK;
}

int32_t f2d_surface_end_draw_only(F2DSurface *surf) {
    if (surf == nullptr || surf->d2dContext == nullptr || surf->dev == nullptr || surf->dev->d3dContext == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HRESULT hr = surf->d2dContext->EndDraw();
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    surf->dev->d3dContext->Flush();
    return F2D_OK;
}

int32_t f2d_surface_present(F2DSurface *surf, uint32_t sync_interval) {
    if (surf == nullptr || surf->swapChain == nullptr || surf->dev == nullptr || surf->dev->dcompDevice == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HRESULT hr = surf->swapChain->Present(sync_interval, 0);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    hr = surf->dev->dcompDevice->Commit();
    return map_hr(hr);
}

int32_t f2d_surface_end_draw(F2DSurface *surf, uint32_t sync_interval) {
    int32_t rc = f2d_surface_end_draw_only(surf);
    if (rc != F2D_OK) {
        return rc;
    }
    return f2d_surface_present(surf, sync_interval);
}

void f2d_surface_set_text_aa(F2DSurface *surf, int32_t mode) {
    if (surf == nullptr || surf->d2dContext == nullptr) {
        return;
    }
    D2D1_TEXT_ANTIALIAS_MODE d2dMode = D2D1_TEXT_ANTIALIAS_MODE_DEFAULT;
    if (mode == F2D_TEXT_AA_CLEARTYPE) {
        d2dMode = D2D1_TEXT_ANTIALIAS_MODE_CLEARTYPE;
    } else if (mode == F2D_TEXT_AA_GRAYSCALE) {
        d2dMode = D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE;
    }
    surf->d2dContext->SetTextAntialiasMode(d2dMode);
}

void f2d_push_clip(F2DSurface *surf, float x, float y, float w, float h) {
    if (surf == nullptr || surf->d2dContext == nullptr) {
        return;
    }
    D2D1_RECT_F r;
    r.left = x;
    r.top = y;
    r.right = x + w;
    r.bottom = y + h;
    surf->clipActive = 1;
    surf->clipRect = r;
    surf->d2dContext->PushAxisAlignedClip(&r, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
}

void f2d_pop_clip(F2DSurface *surf) {
    if (surf == nullptr || surf->d2dContext == nullptr) {
        return;
    }
    surf->clipActive = 0;
    surf->d2dContext->PopAxisAlignedClip();
}

int32_t f2d_draw_rounded_rect(F2DSurface *surf, float x, float y, float w, float h, float rx, float ry, F2DColor fill, F2DColor stroke, float stroke_width) {
    if (surf == nullptr || surf->d2dContext == nullptr || surf->brush == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    D2D1_ROUNDED_RECT rr;
    rr.rect.left = x;
    rr.rect.top = y;
    rr.rect.right = x + w;
    rr.rect.bottom = y + h;
    rr.radiusX = rx;
    rr.radiusY = ry;

    if (fill.a > 0.0f) {
        D2D1_COLOR_F fc = to_d2d_color(fill);
        surf->brush->SetColor(&fc);
        surf->d2dContext->FillRoundedRectangle(&rr, surf->brush);
    }
    if (stroke.a > 0.0f && stroke_width > 0.0f) {
        D2D1_COLOR_F sc = to_d2d_color(stroke);
        surf->brush->SetColor(&sc);
        surf->d2dContext->DrawRoundedRectangle(&rr, surf->brush, stroke_width, nullptr);
    }
    return F2D_OK;
}

int32_t f2d_draw_ellipse(F2DSurface *surf, float cx, float cy, float rx, float ry, F2DColor fill, F2DColor stroke, float stroke_width) {
    if (surf == nullptr || surf->d2dContext == nullptr || surf->brush == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    D2D1_ELLIPSE el;
    el.point.x = cx;
    el.point.y = cy;
    el.radiusX = rx;
    el.radiusY = ry;

    if (fill.a > 0.0f) {
        D2D1_COLOR_F fc = to_d2d_color(fill);
        surf->brush->SetColor(&fc);
        surf->d2dContext->FillEllipse(&el, surf->brush);
    }
    if (stroke.a > 0.0f && stroke_width > 0.0f) {
        D2D1_COLOR_F sc = to_d2d_color(stroke);
        surf->brush->SetColor(&sc);
        surf->d2dContext->DrawEllipse(&el, surf->brush, stroke_width, nullptr);
    }
    return F2D_OK;
}

int32_t f2d_draw_line(F2DSurface *surf, float x1, float y1, float x2, float y2, F2DColor color, float stroke_width) {
    if (surf == nullptr || surf->d2dContext == nullptr || surf->brush == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (color.a <= 0.0f || stroke_width <= 0.0f) {
        return F2D_OK;
    }

    D2D1_POINT_2F p0;
    p0.x = x1;
    p0.y = y1;
    D2D1_POINT_2F p1;
    p1.x = x2;
    p1.y = y2;
    D2D1_COLOR_F c = to_d2d_color(color);
    surf->brush->SetColor(&c);
    surf->d2dContext->DrawLine(p0, p1, surf->brush, stroke_width, nullptr);
    return F2D_OK;
}

int32_t f2d_draw_linear_gradient(
    F2DSurface *surf,
    float x,
    float y,
    float w,
    float h,
    float start_x,
    float start_y,
    float end_x,
    float end_y,
    F2DColor start_color,
    F2DColor end_color) {

    if (surf == nullptr || surf->d2dContext == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (w <= 0.0f || h <= 0.0f) {
        return F2D_OK;
    }

    D2D1_GRADIENT_STOP stops[2];
    stops[0].position = 0.0f;
    stops[0].color = to_d2d_color(start_color);
    stops[1].position = 1.0f;
    stops[1].color = to_d2d_color(end_color);

    ID2D1GradientStopCollection *stopCol = nullptr;
    HRESULT hr = surf->d2dContext->CreateGradientStopCollection(
        stops,
        2,
        D2D1_GAMMA_2_2,
        D2D1_EXTEND_MODE_CLAMP,
        &stopCol);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    D2D1_LINEAR_GRADIENT_BRUSH_PROPERTIES props;
    props.startPoint.x = start_x;
    props.startPoint.y = start_y;
    props.endPoint.x = end_x;
    props.endPoint.y = end_y;

    ID2D1LinearGradientBrush *brush = nullptr;
    hr = surf->d2dContext->CreateLinearGradientBrush(&props, nullptr, stopCol, &brush);
    if (SUCCEEDED(hr) && brush != nullptr) {
        D2D1_RECT_F rect;
        rect.left = x;
        rect.top = y;
        rect.right = x + w;
        rect.bottom = y + h;
        surf->d2dContext->FillRectangle(&rect, brush);
    }

    safe_release(&brush);
    safe_release(&stopCol);
    return map_hr(hr);
}

int32_t f2d_draw_radial_gradient(
    F2DSurface *surf,
    float x,
    float y,
    float w,
    float h,
    float center_x,
    float center_y,
    float offset_x,
    float offset_y,
    float radius_x,
    float radius_y,
    F2DColor start_color,
    F2DColor end_color) {

    if (surf == nullptr || surf->d2dContext == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (w <= 0.0f || h <= 0.0f || radius_x <= 0.0f || radius_y <= 0.0f) {
        return F2D_OK;
    }

    D2D1_GRADIENT_STOP stops[2];
    stops[0].position = 0.0f;
    stops[0].color = to_d2d_color(start_color);
    stops[1].position = 1.0f;
    stops[1].color = to_d2d_color(end_color);

    ID2D1GradientStopCollection *stopCol = nullptr;
    HRESULT hr = surf->d2dContext->CreateGradientStopCollection(
        stops,
        2,
        D2D1_GAMMA_2_2,
        D2D1_EXTEND_MODE_CLAMP,
        &stopCol);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    D2D1_RADIAL_GRADIENT_BRUSH_PROPERTIES props;
    props.center.x = center_x;
    props.center.y = center_y;
    props.gradientOriginOffset.x = offset_x;
    props.gradientOriginOffset.y = offset_y;
    props.radiusX = radius_x;
    props.radiusY = radius_y;

    ID2D1RadialGradientBrush *brush = nullptr;
    hr = surf->d2dContext->CreateRadialGradientBrush(&props, nullptr, stopCol, &brush);
    if (SUCCEEDED(hr) && brush != nullptr) {
        D2D1_RECT_F rect;
        rect.left = x;
        rect.top = y;
        rect.right = x + w;
        rect.bottom = y + h;
        surf->d2dContext->FillRectangle(&rect, brush);
    }

    safe_release(&brush);
    safe_release(&stopCol);
    return map_hr(hr);
}

int32_t f2d_bitmap_create(
    F2DSurface *surf,
    uint32_t width,
    uint32_t height,
    const uint8_t *premul_bgra,
    uint32_t stride,
    F2DBitmap **out_bmp) {

    if (surf == nullptr || surf->d2dContext == nullptr || out_bmp == nullptr ||
        premul_bgra == nullptr || width == 0 || height == 0 ||
        static_cast<uint64_t>(stride) < static_cast<uint64_t>(width) * 4u) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_bmp = nullptr;

    D2D1_BITMAP_PROPERTIES1 props;
    memset(&props, 0, sizeof(props));
    props.pixelFormat.format = DXGI_FORMAT_B8G8R8A8_UNORM;
    props.pixelFormat.alphaMode = D2D1_ALPHA_MODE_PREMULTIPLIED;
    props.dpiX = 96.0f;
    props.dpiY = 96.0f;
    props.bitmapOptions = D2D1_BITMAP_OPTIONS_NONE;
    props.colorContext = nullptr;

    D2D1_SIZE_U sz;
    sz.width = width;
    sz.height = height;

    ID2D1Bitmap1 *d2dBmp = nullptr;
    HRESULT hr = surf->d2dContext->CreateBitmap(sz, premul_bgra, stride, &props, &d2dBmp);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    F2DBitmap *bmp = static_cast<F2DBitmap *>(calloc(1, sizeof(F2DBitmap)));
    if (bmp == nullptr) {
        safe_release(&d2dBmp);
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    bmp->bitmap = d2dBmp;
    bmp->width = width;
    bmp->height = height;
    *out_bmp = bmp;
    return F2D_OK;
}

void f2d_bitmap_destroy(F2DBitmap *bmp) {
    if (bmp == nullptr) {
        return;
    }
    safe_release(&bmp->brush);
    safe_release(&bmp->bitmap);
    free(bmp);
}

int32_t f2d_draw_bitmap(
    F2DSurface *surf,
    F2DBitmap *bmp,
    float dst_x,
    float dst_y,
    float dst_w,
    float dst_h,
    float opacity,
    int32_t interp_mode,
    int32_t has_src,
    float src_x,
    float src_y,
    float src_w,
    float src_h) {

    if (surf == nullptr || surf->d2dContext == nullptr || bmp == nullptr || bmp->bitmap == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (dst_w <= 0.0f || dst_h <= 0.0f || opacity <= 0.0f) {
        return F2D_OK;
    }
    if (opacity > 1.0f) {
        opacity = 1.0f;
    }

    D2D1_RECT_F dst;
    dst.left = dst_x;
    dst.top = dst_y;
    dst.right = dst_x + dst_w;
    dst.bottom = dst_y + dst_h;

    D2D1_RECT_F src;
    const D2D1_RECT_F *srcPtr = nullptr;
    if (has_src != 0) {
        src.left = src_x;
        src.top = src_y;
        src.right = src_x + src_w;
        src.bottom = src_y + src_h;
        srcPtr = &src;
    }

    D2D1_BITMAP_INTERPOLATION_MODE mode = (interp_mode == F2D_INTERP_NEAREST)
        ? D2D1_BITMAP_INTERPOLATION_MODE_NEAREST_NEIGHBOR
        : D2D1_BITMAP_INTERPOLATION_MODE_LINEAR;
    static_cast<ID2D1RenderTarget *>(surf->d2dContext)->DrawBitmap(bmp->bitmap, &dst, opacity, mode, srcPtr);
    return F2D_OK;
}

int32_t f2d_draw_bitmap_rounded(
    F2DSurface *surf,
    F2DBitmap *bmp,
    float dst_x,
    float dst_y,
    float dst_w,
    float dst_h,
    float corner_radius,
    float opacity,
    int32_t interp_mode,
    int32_t has_src,
    float src_x,
    float src_y,
    float src_w,
    float src_h) {

    if (surf == nullptr || surf->d2dContext == nullptr || bmp == nullptr || bmp->bitmap == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    if (dst_w <= 0.0f || dst_h <= 0.0f || opacity <= 0.0f) {
        return F2D_OK;
    }
    if (corner_radius <= 0.0f) {
        return f2d_draw_bitmap(surf, bmp, dst_x, dst_y, dst_w, dst_h, opacity, interp_mode, has_src, src_x, src_y, src_w, src_h);
    }
    if (opacity > 1.0f) {
        opacity = 1.0f;
    }

    if (has_src == 0) {
        src_x = 0.0f;
        src_y = 0.0f;
        src_w = static_cast<float>(bmp->width);
        src_h = static_cast<float>(bmp->height);
    }
    if (src_w <= 0.0f || src_h <= 0.0f) {
        return F2D_OK;
    }

    float max_r = (dst_w < dst_h ? dst_w : dst_h) * 0.5f;
    if (corner_radius > max_r) {
        corner_radius = max_r;
    }

    D2D1_BITMAP_INTERPOLATION_MODE mode = (interp_mode == F2D_INTERP_NEAREST)
        ? D2D1_BITMAP_INTERPOLATION_MODE_NEAREST_NEIGHBOR
        : D2D1_BITMAP_INTERPOLATION_MODE_LINEAR;

    float scaleX = dst_w / src_w;
    float scaleY = dst_h / src_h;
    D2D1_MATRIX_3X2_F transform;
    transform._11 = scaleX;
    transform._12 = 0.0f;
    transform._21 = 0.0f;
    transform._22 = scaleY;
    transform._31 = dst_x - src_x * scaleX;
    transform._32 = dst_y - src_y * scaleY;

    if (bmp->brush == nullptr) {
        D2D1_BITMAP_BRUSH_PROPERTIES bbProps;
        bbProps.extendModeX = D2D1_EXTEND_MODE_CLAMP;
        bbProps.extendModeY = D2D1_EXTEND_MODE_CLAMP;
        bbProps.interpolationMode = mode;

        D2D1_BRUSH_PROPERTIES brushProps;
        brushProps.opacity = opacity;
        brushProps.transform = transform;

        HRESULT hr = static_cast<ID2D1RenderTarget *>(surf->d2dContext)->CreateBitmapBrush(
            bmp->bitmap, &bbProps, &brushProps, &bmp->brush);
        if (FAILED(hr)) {
            return map_hr(hr);
        }
    } else {
        bmp->brush->SetInterpolationMode(mode);
        bmp->brush->SetOpacity(opacity);
        bmp->brush->SetTransform(&transform);
    }

    D2D1_ROUNDED_RECT rr;
    rr.rect.left = dst_x;
    rr.rect.top = dst_y;
    rr.rect.right = dst_x + dst_w;
    rr.rect.bottom = dst_y + dst_h;
    rr.radiusX = corner_radius;
    rr.radiusY = corner_radius;
    surf->d2dContext->FillRoundedRectangle(&rr, bmp->brush);
    return F2D_OK;
}

static HRESULT extract_layout_metrics(IDWriteTextLayout *layout, float fallback_size, F2DTextMetrics *out_metrics) {
    DWRITE_TEXT_METRICS tm;
    memset(&tm, 0, sizeof(tm));
    HRESULT hr = layout->GetMetrics(&tm);
    if (FAILED(hr)) {
        return hr;
    }

    out_metrics->width = tm.widthIncludingTrailingWhitespace;
    out_metrics->height = tm.height > 0.0f ? tm.height : fallback_size;

    DWRITE_LINE_METRICS stackLines[16];
    memset(stackLines, 0, sizeof(stackLines));
    UINT32 lineCount = 0;
    HRESULT lineHr = layout->GetLineMetrics(stackLines, 16, &lineCount);
    if (SUCCEEDED(lineHr) && lineCount > 0) {
        out_metrics->baseline = stackLines[0].baseline;
    } else if (lineHr == E_NOT_SUFFICIENT_BUFFER && lineCount > 16) {
        DWRITE_LINE_METRICS *heapLines = static_cast<DWRITE_LINE_METRICS *>(
            calloc(lineCount, sizeof(DWRITE_LINE_METRICS)));
        if (heapLines != nullptr) {
            UINT32 actualCount = 0;
            HRESULT retryHr = layout->GetLineMetrics(heapLines, lineCount, &actualCount);
            if (SUCCEEDED(retryHr) && actualCount > 0) {
                out_metrics->baseline = heapLines[0].baseline;
            } else {
                out_metrics->baseline = out_metrics->height * 0.8f;
            }
            free(heapLines);
        } else {
            out_metrics->baseline = out_metrics->height * 0.8f;
        }
    } else {
        out_metrics->baseline = out_metrics->height * 0.8f;
    }
    if (out_metrics->baseline <= 0.0f) {
        out_metrics->baseline = out_metrics->height * 0.8f;
    }
    return S_OK;
}

int32_t f2d_font_create_memory(F2DDevice *dev, const uint8_t *data, uint32_t data_len, F2DFont **out_font) {
    if (dev == nullptr || data == nullptr || data_len == 0 || out_font == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_font = nullptr;
    if (dev->dwriteFactory5 == nullptr || dev->inMemFontLoader == nullptr) {
        return static_cast<int32_t>(E_NOTIMPL);
    }

    IDWriteFontFile *fontFile = nullptr;
    HRESULT hr = dev->inMemFontLoader->CreateInMemoryFontFileReference(
        dev->dwriteFactory,
        data,
        data_len,
        nullptr,
        &fontFile);
    if (FAILED(hr) || fontFile == nullptr) {
        return map_hr(hr);
    }

    IDWriteFontSetBuilder1 *singleBuilder = nullptr;
    IDWriteFontSet *singleSet = nullptr;
    IDWriteFontCollection1 *singleColl = nullptr;
    IDWriteFontFamily1 *family = nullptr;
    IDWriteLocalizedStrings *names = nullptr;
    IDWriteFontSetBuilder1 *mergedBuilder = nullptr;
    IDWriteFontSet *sysSet = nullptr;
    IDWriteFontSet *mergedSet = nullptr;
    IDWriteFontCollection1 *mergedColl = nullptr;
    WCHAR familyBuf[256];
    memset(familyBuf, 0, sizeof(familyBuf));

    hr = dev->dwriteFactory5->CreateFontSetBuilder(&singleBuilder);
    if (SUCCEEDED(hr) && singleBuilder != nullptr) {
        hr = singleBuilder->AddFontFile(fontFile);
    }
    if (SUCCEEDED(hr)) {
        hr = singleBuilder->CreateFontSet(&singleSet);
    }
    if (SUCCEEDED(hr) && singleSet != nullptr) {
        hr = dev->dwriteFactory5->CreateFontCollectionFromFontSet(singleSet, &singleColl);
    }
    if (SUCCEEDED(hr) && singleColl != nullptr && singleColl->GetFontFamilyCount() > 0) {
        hr = singleColl->GetFontFamily(0, &family);
    } else if (SUCCEEDED(hr)) {
        hr = E_FAIL;
    }
    if (SUCCEEDED(hr) && family != nullptr) {
        hr = family->GetFamilyNames(&names);
    }
    if (SUCCEEDED(hr) && names != nullptr && names->GetCount() > 0) {
        hr = names->GetString(0, familyBuf, sizeof(familyBuf) / sizeof(familyBuf[0]));
    } else if (SUCCEEDED(hr)) {
        hr = E_FAIL;
    }

    if (SUCCEEDED(hr)) {
        hr = dev->dwriteFactory5->CreateFontSetBuilder(&mergedBuilder);
    }
    if (SUCCEEDED(hr) && mergedBuilder != nullptr) {
        hr = mergedBuilder->AddFontFile(fontFile);
    }
    if (SUCCEEDED(hr)) {
        hr = dev->dwriteFactory5->GetSystemFontSet(&sysSet);
    }
    if (SUCCEEDED(hr) && sysSet != nullptr) {
        hr = mergedBuilder->AddFontSet(sysSet);
    }
    if (SUCCEEDED(hr)) {
        hr = mergedBuilder->CreateFontSet(&mergedSet);
    }
    if (SUCCEEDED(hr) && mergedSet != nullptr) {
        hr = dev->dwriteFactory5->CreateFontCollectionFromFontSet(mergedSet, &mergedColl);
    }

    safe_release(&mergedSet);
    safe_release(&sysSet);
    safe_release(&mergedBuilder);
    safe_release(&names);
    safe_release(&family);
    safe_release(&singleColl);
    safe_release(&singleSet);
    safe_release(&singleBuilder);
    safe_release(&fontFile);

    if (FAILED(hr) || mergedColl == nullptr) {
        safe_release(&mergedColl);
        return map_hr(hr);
    }

    F2DFont *font = static_cast<F2DFont *>(calloc(1, sizeof(F2DFont)));
    if (font == nullptr) {
        safe_release(&mergedColl);
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    font->collection = mergedColl;
    memcpy(font->familyName, familyBuf, sizeof(familyBuf));
    font->familyName[255] = 0;
    *out_font = font;
    return F2D_OK;
}

void f2d_font_destroy(F2DFont *font) {
    if (font == nullptr) {
        return;
    }
    safe_release(&font->collection);
    free(font);
}

int32_t f2d_text_layout_create(
    F2DDevice *dev,
    const uint16_t *text,
    uint32_t text_len,
    const uint16_t *font_family,
    F2DFont *custom_font,
    float font_size,
    int32_t bold,
    int32_t italic,
    int32_t underline,
    int32_t strikethrough,
    float tab_stop,
    F2DTextLayout **out_layout,
    F2DTextMetrics *out_metrics) {

    if (dev == nullptr || dev->dwriteFactory == nullptr || out_layout == nullptr || out_metrics == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_layout = nullptr;
    out_metrics->width = 0.0f;
    out_metrics->height = 0.0f;
    out_metrics->baseline = 0.0f;

    static const WCHAR kDefaultFamily[] = L"Segoe UI";
    const WCHAR *family = kDefaultFamily;
    IDWriteFontCollection *collection = nullptr;
    if (custom_font != nullptr && custom_font->collection != nullptr && custom_font->familyName[0] != 0) {
        family = custom_font->familyName;
        collection = custom_font->collection;
    } else if (font_family != nullptr && font_family[0] != 0) {
        family = reinterpret_cast<const WCHAR *>(font_family);
    }

    DWRITE_FONT_WEIGHT weight = bold ? DWRITE_FONT_WEIGHT_BOLD : DWRITE_FONT_WEIGHT_REGULAR;
    DWRITE_FONT_STYLE style = italic ? DWRITE_FONT_STYLE_ITALIC : DWRITE_FONT_STYLE_NORMAL;
    float size = font_size > 0.0f ? font_size : 14.0f;

    IDWriteTextFormat *format = nullptr;
    HRESULT hr = dev->dwriteFactory->CreateTextFormat(
        family,
        collection,
        weight,
        style,
        DWRITE_FONT_STRETCH_NORMAL,
        size,
        L"",
        &format);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    static const WCHAR kEmptyText[] = L"";
    const WCHAR *srcText = (text != nullptr && text_len > 0)
        ? reinterpret_cast<const WCHAR *>(text)
        : kEmptyText;

    IDWriteTextLayout *layout = nullptr;
    hr = dev->dwriteFactory->CreateTextLayout(
        srcText,
        text_len,
        format,
        100000.0f,
        100000.0f,
        &layout);
    safe_release(&format);
    if (FAILED(hr) || layout == nullptr) {
        return map_hr(hr);
    }

    layout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
    layout->SetTextAlignment(DWRITE_TEXT_ALIGNMENT_LEADING);
    if (tab_stop > 0.0f) {
        layout->SetIncrementalTabStop(tab_stop);
    }
    if (text_len > 0) {
        DWRITE_TEXT_RANGE fullRange;
        fullRange.startPosition = 0;
        fullRange.length = text_len;
        if (underline != 0) {
            layout->SetUnderline(TRUE, fullRange);
        }
        if (strikethrough != 0) {
            layout->SetStrikethrough(TRUE, fullRange);
        }
    }

    F2DTextMetrics metrics;
    memset(&metrics, 0, sizeof(metrics));
    hr = extract_layout_metrics(layout, size, &metrics);
    if (FAILED(hr)) {
        safe_release(&layout);
        return map_hr(hr);
    }

    F2DTextLayout *tl = static_cast<F2DTextLayout *>(calloc(1, sizeof(F2DTextLayout)));
    if (tl == nullptr) {
        safe_release(&layout);
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    tl->layout = layout;
    tl->metrics = metrics;
    *out_layout = tl;
    *out_metrics = metrics;
    return F2D_OK;
}

void f2d_text_layout_destroy(F2DTextLayout *layout) {
    if (layout == nullptr) {
        return;
    }
    safe_release(&layout->layout);
    free(layout);
}

int32_t f2d_draw_text_layout(F2DSurface *surf, F2DTextLayout *layout, float x, float y, F2DColor color) {
    if (surf == nullptr || surf->d2dContext == nullptr || surf->brush == nullptr || layout == nullptr || layout->layout == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    D2D1_POINT_2F origin;
    origin.x = x;
    origin.y = y;
    D2D1_COLOR_F c = to_d2d_color(color);
    surf->brush->SetColor(&c);
    surf->d2dContext->DrawTextLayout(origin, layout->layout, surf->brush, kDrawTextEnableColorFont);
    return F2D_OK;
}

int32_t f2d_measure_text(
    F2DDevice *dev,
    const uint16_t *text,
    uint32_t text_len,
    const uint16_t *font_family,
    float font_size,
    int32_t bold,
    int32_t italic,
    float max_width,
    F2DTextMetrics *out_metrics) {

    if (out_metrics == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    out_metrics->width = 0.0f;
    out_metrics->height = 0.0f;
    out_metrics->baseline = 0.0f;

    IDWriteTextFormat *format = nullptr;
    IDWriteTextLayout *layout = nullptr;
    HRESULT hr = create_text_layout(
        dev,
        text,
        text_len,
        font_family,
        font_size,
        bold,
        italic,
        max_width,
        100000.0f,
        &format,
        &layout);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    DWRITE_TEXT_METRICS tm;
    memset(&tm, 0, sizeof(tm));
    hr = layout->GetMetrics(&tm);
    if (SUCCEEDED(hr)) {
        out_metrics->width = tm.widthIncludingTrailingWhitespace;
        out_metrics->height = tm.height;

        DWRITE_LINE_METRICS stackLines[16];
        memset(stackLines, 0, sizeof(stackLines));
        UINT32 lineCount = 0;
        HRESULT lineHr = layout->GetLineMetrics(stackLines, 16, &lineCount);
        if (SUCCEEDED(lineHr) && lineCount > 0) {
            out_metrics->baseline = stackLines[0].baseline;
        } else if (lineHr == E_NOT_SUFFICIENT_BUFFER && lineCount > 16) {
            DWRITE_LINE_METRICS *heapLines = static_cast<DWRITE_LINE_METRICS *>(
                calloc(lineCount, sizeof(DWRITE_LINE_METRICS)));
            if (heapLines != nullptr) {
                UINT32 actualCount = 0;
                HRESULT retryHr = layout->GetLineMetrics(heapLines, lineCount, &actualCount);
                if (SUCCEEDED(retryHr) && actualCount > 0) {
                    out_metrics->baseline = heapLines[0].baseline;
                } else {
                    out_metrics->baseline = tm.height;
                }
                free(heapLines);
            } else {
                out_metrics->baseline = tm.height;
            }
        } else {
            out_metrics->baseline = tm.height;
        }
    }

    safe_release(&layout);
    safe_release(&format);
    return map_hr(hr);
}

int32_t f2d_draw_text_aligned(
    F2DSurface *surf,
    const uint16_t *text,
    uint32_t text_len,
    const uint16_t *font_family,
    float font_size,
    int32_t bold,
    int32_t italic,
    int32_t no_wrap,
    int32_t align,
    float x,
    float y,
    float max_width,
    float max_height,
    F2DColor color) {

    if (surf == nullptr || surf->d2dContext == nullptr || surf->brush == nullptr || surf->dev == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    IDWriteTextFormat *format = nullptr;
    IDWriteTextLayout *layout = nullptr;
    HRESULT hr = create_text_layout(
        surf->dev,
        text,
        text_len,
        font_family,
        font_size,
        bold,
        italic,
        max_width,
        max_height,
        &format,
        &layout);
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    DWRITE_TEXT_ALIGNMENT dwriteAlign = DWRITE_TEXT_ALIGNMENT_LEADING;
    if (align == F2D_TEXT_ALIGN_CENTER) {
        dwriteAlign = DWRITE_TEXT_ALIGNMENT_CENTER;
    } else if (align == F2D_TEXT_ALIGN_TRAILING) {
        dwriteAlign = DWRITE_TEXT_ALIGNMENT_TRAILING;
    }
    layout->SetTextAlignment(dwriteAlign);

    if (no_wrap != 0) {
        layout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
        DWRITE_TRIMMING trim;
        trim.granularity = DWRITE_TRIMMING_GRANULARITY_CHARACTER;
        trim.delimiter = 0;
        trim.delimiterCount = 0;
        IDWriteInlineObject *ellipsis = nullptr;
        if (SUCCEEDED(surf->dev->dwriteFactory->CreateEllipsisTrimmingSign(format, &ellipsis)) && ellipsis != nullptr) {
            layout->SetTrimming(&trim, ellipsis);
            safe_release(&ellipsis);
        }
    }

    D2D1_POINT_2F origin;
    origin.x = x;
    origin.y = y;
    D2D1_COLOR_F c = to_d2d_color(color);
    surf->brush->SetColor(&c);
    surf->d2dContext->DrawTextLayout(origin, layout, surf->brush, kDrawTextEnableColorFont);

    safe_release(&layout);
    safe_release(&format);
    return F2D_OK;
}

int32_t f2d_draw_text(
    F2DSurface *surf,
    const uint16_t *text,
    uint32_t text_len,
    const uint16_t *font_family,
    float font_size,
    int32_t bold,
    int32_t italic,
    int32_t no_wrap,
    float x,
    float y,
    float max_width,
    float max_height,
    F2DColor color) {

    return f2d_draw_text_aligned(
        surf,
        text,
        text_len,
        font_family,
        font_size,
        bold,
        italic,
        no_wrap,
        F2D_TEXT_ALIGN_LEADING,
        x,
        y,
        max_width,
        max_height,
        color);
}

int32_t f2d_surface_capture_bgra(
    F2DSurface *surf,
    uint8_t *dst_buf,
    uint32_t dst_len,
    uint32_t *out_width,
    uint32_t *out_height) {

    if (surf == nullptr || surf->swapChain == nullptr || surf->dev == nullptr ||
        surf->dev->d3dDevice == nullptr || surf->dev->d3dContext == nullptr ||
        out_width == nullptr || out_height == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    *out_width = surf->width;
    *out_height = surf->height;

    uint64_t required = static_cast<uint64_t>(surf->width) * static_cast<uint64_t>(surf->height) * 4u;
    if (dst_buf == nullptr || static_cast<uint64_t>(dst_len) < required) {
        return static_cast<int32_t>(HRESULT_FROM_WIN32(ERROR_INSUFFICIENT_BUFFER));
    }

    surf->dev->d3dContext->Flush();

    ID3D11Texture2D *backBuffer = nullptr;
    HRESULT hr = surf->swapChain->GetBuffer(
        0,
        __uuidof(ID3D11Texture2D),
        reinterpret_cast<void **>(&backBuffer));
    if (FAILED(hr)) {
        return map_hr(hr);
    }

    D3D11_TEXTURE2D_DESC desc;
    backBuffer->GetDesc(&desc);
    desc.Usage = D3D11_USAGE_STAGING;
    desc.BindFlags = 0;
    desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    desc.MiscFlags = 0;

    ID3D11Texture2D *staging = nullptr;
    hr = surf->dev->d3dDevice->CreateTexture2D(&desc, nullptr, &staging);
    if (FAILED(hr)) {
        safe_release(&backBuffer);
        return map_hr(hr);
    }

    surf->dev->d3dContext->CopyResource(staging, backBuffer);

    D3D11_MAPPED_SUBRESOURCE mapped;
    memset(&mapped, 0, sizeof(mapped));
    hr = surf->dev->d3dContext->Map(staging, 0, D3D11_MAP_READ, 0, &mapped);
    if (SUCCEEDED(hr)) {
        const uint32_t rowBytes = desc.Width * 4u;
        const uint8_t *src = static_cast<const uint8_t *>(mapped.pData);
        for (uint32_t row = 0; row < desc.Height; ++row) {
            memcpy(dst_buf + static_cast<size_t>(row) * rowBytes, src + static_cast<size_t>(row) * mapped.RowPitch, rowBytes);
        }
        surf->dev->d3dContext->Unmap(staging, 0);
        *out_width = desc.Width;
        *out_height = desc.Height;
    }

    safe_release(&staging);
    safe_release(&backBuffer);
    return map_hr(hr);
}

int32_t f2d_apply_mica_backdrop(uintptr_t hwnd, int32_t dark_mode, int32_t extend_client_frame) {
    if (hwnd == 0) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HWND h = reinterpret_cast<HWND>(hwnd);
    HRESULT lastErr = S_OK;
    int applied = 0;

    BOOL dark = dark_mode ? TRUE : FALSE;
    HRESULT hr = DwmSetWindowAttribute(h, DWMWA_USE_IMMERSIVE_DARK_MODE, &dark, sizeof(dark));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    DWORD corner = DWMWCP_ROUND;
    hr = DwmSetWindowAttribute(h, DWMWA_WINDOW_CORNER_PREF, &corner, sizeof(corner));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    DWORD backdrop = DWMSBT_MAINWINDOW;
    hr = DwmSetWindowAttribute(h, DWMWA_SYSTEMBACKDROP_TYPE, &backdrop, sizeof(backdrop));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    if (extend_client_frame != 0) {
        MARGINS margins;
        margins.cxLeftWidth = -1;
        margins.cxRightWidth = -1;
        margins.cyTopHeight = -1;
        margins.cyBottomHeight = -1;
        hr = DwmExtendFrameIntoClientArea(h, &margins);
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    }

    if (applied) {
        return F2D_OK;
    }
    return map_hr(lastErr);
}

int32_t f2d_apply_window_backdrop(uintptr_t hwnd, int32_t backdrop_type, int32_t dark_mode, int32_t extend_mode) {
    if (hwnd == 0) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HWND h = reinterpret_cast<HWND>(hwnd);
    HRESULT lastErr = S_OK;
    int applied = 0;

    DWORD ncPolicy = DWMNCRP_ENABLED;
    HRESULT hr = DwmSetWindowAttribute(h, DWMWA_NCRENDERING_POLICY, &ncPolicy, sizeof(ncPolicy));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    BOOL dark = dark_mode ? TRUE : FALSE;
    hr = DwmSetWindowAttribute(h, DWMWA_USE_IMMERSIVE_DARK_MODE, &dark, sizeof(dark));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    DWORD corner = DWMWCP_ROUND;
    hr = DwmSetWindowAttribute(h, DWMWA_WINDOW_CORNER_PREF, &corner, sizeof(corner));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    DWORD backdrop = DWMSBT_NONE;
    switch (backdrop_type) {
    case 1:
        backdrop = DWMSBT_MAINWINDOW;
        break;
    case 2:
        backdrop = DWMSBT_TRANSIENTWINDOW;
        break;
    case 3:
        backdrop = DWMSBT_TABBEDWINDOW;
        break;
    default:
        backdrop = DWMSBT_NONE;
        break;
    }
    hr = DwmSetWindowAttribute(h, DWMWA_SYSTEMBACKDROP_TYPE, &backdrop, sizeof(backdrop));
    if (SUCCEEDED(hr)) {
        applied = 1;
    } else {
        lastErr = hr;
    }

    if (extend_mode == 1) {
        MARGINS margins;
        margins.cxLeftWidth = 0;
        margins.cxRightWidth = 0;
        margins.cyTopHeight = 1;
        margins.cyBottomHeight = 0;
        hr = DwmExtendFrameIntoClientArea(h, &margins);
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    } else if (extend_mode == 2) {
        MARGINS margins;
        margins.cxLeftWidth = -1;
        margins.cxRightWidth = -1;
        margins.cyTopHeight = -1;
        margins.cyBottomHeight = -1;
        hr = DwmExtendFrameIntoClientArea(h, &margins);
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    }

    if (applied) {
        return F2D_OK;
    }
    return map_hr(lastErr);
}

int32_t f2d_apply_window_colors(
    uintptr_t hwnd,
    int32_t has_caption,
    uint32_t caption_rgb,
    int32_t has_text,
    uint32_t text_rgb,
    int32_t has_border,
    uint32_t border_rgb) {

    if (hwnd == 0) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HWND h = reinterpret_cast<HWND>(hwnd);
    HRESULT lastErr = S_OK;
    int applied = 0;
    int requested = 0;

    if (has_caption != 0) {
        requested = 1;
        COLORREF c = static_cast<COLORREF>(caption_rgb);
        HRESULT hr = DwmSetWindowAttribute(h, DWMWA_CAPTION_COLOR, &c, sizeof(c));
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    }
    if (has_text != 0) {
        requested = 1;
        COLORREF c = static_cast<COLORREF>(text_rgb);
        HRESULT hr = DwmSetWindowAttribute(h, DWMWA_TEXT_COLOR, &c, sizeof(c));
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    }
    if (has_border != 0) {
        requested = 1;
        COLORREF c = static_cast<COLORREF>(border_rgb);
        HRESULT hr = DwmSetWindowAttribute(h, DWMWA_BORDER_COLOR, &c, sizeof(c));
        if (SUCCEEDED(hr)) {
            applied = 1;
        } else {
            lastErr = hr;
        }
    }

    if (requested == 0 || applied != 0) {
        return F2D_OK;
    }
    return map_hr(lastErr);
}
