/*
 * Strict C-subset C++ COM IDropTarget shim for native Win32 OLE Drag & Drop.
 * Compiled with: -std=c++17 -fno-exceptions -fno-rtti -Wall -Wextra -O2
 * Rules: NO STL, NO exceptions, NO RTTI, NO global new/delete, NO static ctors/dtors.
 */

#include "d2d_internal.h"
#include "ole_drop_shim.h"

#include <ole2.h>
#include <shellapi.h>

struct F2DDropPlacementTag {};

inline void *operator new(size_t, F2DDropPlacementTag, void *p) noexcept {
    return p;
}

inline void operator delete(void *, F2DDropPlacementTag, void *) noexcept {
}

extern "C" {
uint32_t f2dGoDropEnter(
    uintptr_t handle,
    const char *files_nul,
    uint32_t files_len,
    const char *text_utf8,
    uint32_t text_len,
    uint32_t allowed_effect);
void f2dGoDropLeave(uintptr_t handle);
uint32_t f2dGoDropPerform(
    uintptr_t handle,
    const char *files_nul,
    uint32_t files_len,
    const char *text_utf8,
    uint32_t text_len,
    uint32_t allowed_effect);
}

static bool append_bytes(char **buf, uint32_t *len, uint32_t *cap, const char *src, uint32_t src_len) {
    if (src_len == 0) {
        return true;
    }
    uint32_t needed = *len + src_len;
    if (needed < *len) {
        return false;
    }
    if (needed > *cap) {
        uint32_t new_cap = (*cap == 0u) ? 256u : *cap;
        while (new_cap < needed) {
            if (new_cap > (0xFFFFFFFFu / 2u)) {
                new_cap = needed;
                break;
            }
            new_cap *= 2u;
        }
        char *grown = static_cast<char *>(realloc(*buf, new_cap));
        if (grown == nullptr) {
            return false;
        }
        *buf = grown;
        *cap = new_cap;
    }
    memcpy(*buf + *len, src, src_len);
    *len = needed;
    return true;
}

static char *utf16_to_utf8(const wchar_t *src, int src_chars, uint32_t *out_len) {
    *out_len = 0;
    if (src == nullptr || src_chars <= 0) {
        return nullptr;
    }
    int needed = WideCharToMultiByte(CP_UTF8, 0, src, src_chars, nullptr, 0, nullptr, nullptr);
    if (needed <= 0) {
        return nullptr;
    }
    char *out = static_cast<char *>(malloc(static_cast<size_t>(needed)));
    if (out == nullptr) {
        return nullptr;
    }
    int written = WideCharToMultiByte(CP_UTF8, 0, src, src_chars, out, needed, nullptr, nullptr);
    if (written <= 0) {
        free(out);
        return nullptr;
    }
    *out_len = static_cast<uint32_t>(written);
    return out;
}

static void extract_hdrop_utf8(IDataObject *data_obj, char **out_buf, uint32_t *out_len) {
    *out_buf = nullptr;
    *out_len = 0;
    if (data_obj == nullptr) {
        return;
    }

    FORMATETC fmt;
    memset(&fmt, 0, sizeof(fmt));
    fmt.cfFormat = CF_HDROP;
    fmt.dwAspect = DVASPECT_CONTENT;
    fmt.lindex = -1;
    fmt.tymed = TYMED_HGLOBAL;

    STGMEDIUM med;
    memset(&med, 0, sizeof(med));
    if (FAILED(data_obj->GetData(&fmt, &med))) {
        return;
    }

    if (med.tymed == TYMED_HGLOBAL && med.hGlobal != nullptr) {
        HDROP hdrop = reinterpret_cast<HDROP>(med.hGlobal);
        UINT count = DragQueryFileW(hdrop, 0xFFFFFFFFu, nullptr, 0);
        char *buf = nullptr;
        uint32_t len = 0;
        uint32_t cap = 0;
        for (UINT i = 0; i < count; ++i) {
            UINT path_len = DragQueryFileW(hdrop, i, nullptr, 0);
            if (path_len == 0) {
                continue;
            }
            wchar_t *wbuf = static_cast<wchar_t *>(malloc(static_cast<size_t>(path_len + 1u) * sizeof(wchar_t)));
            if (wbuf == nullptr) {
                break;
            }
            UINT copied = DragQueryFileW(hdrop, i, wbuf, path_len + 1u);
            if (copied > 0) {
                uint32_t u8_len = 0;
                char *u8 = utf16_to_utf8(wbuf, static_cast<int>(copied), &u8_len);
                if (u8 != nullptr && u8_len > 0) {
                    const char nul = '\0';
                    if (len > 0) {
                        append_bytes(&buf, &len, &cap, &nul, 1);
                    }
                    append_bytes(&buf, &len, &cap, u8, u8_len);
                }
                free(u8);
            }
            free(wbuf);
        }
        *out_buf = buf;
        *out_len = len;
    }

    ReleaseStgMedium(&med);
}

static char *extract_utf16_format_utf8(IDataObject *data_obj, CLIPFORMAT cf, bool first_line_only, uint32_t *out_len) {
    *out_len = 0;
    if (data_obj == nullptr || cf == 0) {
        return nullptr;
    }

    FORMATETC fmt;
    memset(&fmt, 0, sizeof(fmt));
    fmt.cfFormat = cf;
    fmt.dwAspect = DVASPECT_CONTENT;
    fmt.lindex = -1;
    fmt.tymed = TYMED_HGLOBAL;

    STGMEDIUM med;
    memset(&med, 0, sizeof(med));
    if (FAILED(data_obj->GetData(&fmt, &med))) {
        return nullptr;
    }

    char *result = nullptr;
    if (med.tymed == TYMED_HGLOBAL && med.hGlobal != nullptr) {
        SIZE_T bytes = GlobalSize(med.hGlobal);
        if (bytes >= sizeof(wchar_t)) {
            void *ptr = GlobalLock(med.hGlobal);
            if (ptr != nullptr) {
                const wchar_t *wstr = static_cast<const wchar_t *>(ptr);
                SIZE_T max_chars = bytes / sizeof(wchar_t);
                SIZE_T n = 0;
                while (n < max_chars && wstr[n] != L'\0') {
                    if (first_line_only && (wstr[n] == L'\n' || wstr[n] == L'\r')) {
                        break;
                    }
                    ++n;
                }
                if (n > 0) {
                    result = utf16_to_utf8(wstr, static_cast<int>(n), out_len);
                }
                GlobalUnlock(med.hGlobal);
            }
        }
    }

    ReleaseStgMedium(&med);
    return result;
}

static char *extract_ansi_format_utf8(IDataObject *data_obj, CLIPFORMAT cf, uint32_t *out_len) {
    *out_len = 0;
    if (data_obj == nullptr || cf == 0) {
        return nullptr;
    }

    FORMATETC fmt;
    memset(&fmt, 0, sizeof(fmt));
    fmt.cfFormat = cf;
    fmt.dwAspect = DVASPECT_CONTENT;
    fmt.lindex = -1;
    fmt.tymed = TYMED_HGLOBAL;

    STGMEDIUM med;
    memset(&med, 0, sizeof(med));
    if (FAILED(data_obj->GetData(&fmt, &med))) {
        return nullptr;
    }

    char *result = nullptr;
    if (med.tymed == TYMED_HGLOBAL && med.hGlobal != nullptr) {
        SIZE_T bytes = GlobalSize(med.hGlobal);
        if (bytes > 0) {
            void *ptr = GlobalLock(med.hGlobal);
            if (ptr != nullptr) {
                const char *astr = static_cast<const char *>(ptr);
                SIZE_T n = 0;
                while (n < bytes && astr[n] != '\0') {
                    ++n;
                }
                if (n > 0) {
                    int wneeded = MultiByteToWideChar(CP_ACP, 0, astr, static_cast<int>(n), nullptr, 0);
                    if (wneeded > 0) {
                        wchar_t *wbuf = static_cast<wchar_t *>(malloc(static_cast<size_t>(wneeded) * sizeof(wchar_t)));
                        if (wbuf != nullptr) {
                            int wwritten = MultiByteToWideChar(CP_ACP, 0, astr, static_cast<int>(n), wbuf, wneeded);
                            if (wwritten > 0) {
                                result = utf16_to_utf8(wbuf, wwritten, out_len);
                            }
                            free(wbuf);
                        }
                    }
                }
                GlobalUnlock(med.hGlobal);
            }
        }
    }

    ReleaseStgMedium(&med);
    return result;
}

static bool has_non_whitespace_utf8(const char *s, uint32_t len) {
    if (s == nullptr || len == 0) {
        return false;
    }
    uint32_t i = 0;
    while (i < len) {
        unsigned char c = static_cast<unsigned char>(s[i]);
        if (c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f') {
            ++i;
            continue;
        }
        if (c == 0xC2 && i + 1 < len && static_cast<unsigned char>(s[i + 1]) == 0xA0) {
            i += 2;
            continue;
        }
        if (c == 0xE3 && i + 2 < len &&
            static_cast<unsigned char>(s[i + 1]) == 0x80 &&
            static_cast<unsigned char>(s[i + 2]) == 0x80) {
            i += 3;
            continue;
        }
        return true;
    }
    return false;
}

static void extract_text_utf8(IDataObject *data_obj, char **out_buf, uint32_t *out_len) {
    *out_buf = nullptr;
    *out_len = 0;
    if (data_obj == nullptr) {
        return;
    }

    uint32_t len = 0;
    char *s = extract_utf16_format_utf8(data_obj, CF_UNICODETEXT, false, &len);
    if (has_non_whitespace_utf8(s, len)) {
        *out_buf = s;
        *out_len = len;
        return;
    }
    free(s);

    UINT cf_url_w = RegisterClipboardFormatW(L"UniformResourceLocatorW");
    if (cf_url_w != 0) {
        s = extract_utf16_format_utf8(data_obj, static_cast<CLIPFORMAT>(cf_url_w), false, &len);
        if (has_non_whitespace_utf8(s, len)) {
            *out_buf = s;
            *out_len = len;
            return;
        }
        free(s);
    }

    UINT cf_moz = RegisterClipboardFormatW(L"text/x-moz-url");
    if (cf_moz != 0) {
        s = extract_utf16_format_utf8(data_obj, static_cast<CLIPFORMAT>(cf_moz), true, &len);
        if (has_non_whitespace_utf8(s, len)) {
            *out_buf = s;
            *out_len = len;
            return;
        }
        free(s);
    }

    UINT cf_url_a = RegisterClipboardFormatW(L"UniformResourceLocator");
    if (cf_url_a != 0) {
        s = extract_ansi_format_utf8(data_obj, static_cast<CLIPFORMAT>(cf_url_a), &len);
        if (has_non_whitespace_utf8(s, len)) {
            *out_buf = s;
            *out_len = len;
            return;
        }
        free(s);
    }
}

static DWORD choose_cached_effect(DWORD allowed, int supported) {
    if (!supported) {
        return DROPEFFECT_NONE;
    }
    if ((allowed & DROPEFFECT_COPY) != 0) {
        return DROPEFFECT_COPY;
    }
    if ((allowed & DROPEFFECT_LINK) != 0) {
        return DROPEFFECT_LINK;
    }
    return DROPEFFECT_NONE;
}

class F2DDropTargetImpl final : public IDropTarget {
public:
    F2DDropTargetImpl(HWND h, uintptr_t go_handle)
        : refCount(1), hwnd(h), handle(go_handle), hasSupported(0) {
    }

    STDMETHODIMP QueryInterface(REFIID riid, void **ppv) override {
        if (ppv == nullptr) {
            return E_POINTER;
        }
        *ppv = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_IDropTarget)) {
            *ppv = static_cast<IDropTarget *>(this);
            AddRef();
            return S_OK;
        }
        return E_NOINTERFACE;
    }

    STDMETHODIMP_(ULONG) AddRef() override {
        return static_cast<ULONG>(InterlockedIncrement(&refCount));
    }

    STDMETHODIMP_(ULONG) Release() override {
        LONG next = InterlockedDecrement(&refCount);
        if (next == 0) {
            free(this);
        }
        return static_cast<ULONG>(next);
    }

    STDMETHODIMP DragEnter(IDataObject *pDataObj, DWORD, POINTL, DWORD *pdwEffect) override {
        if (pdwEffect == nullptr) {
            return S_OK;
        }
        DWORD allowed = *pdwEffect;
        *pdwEffect = DROPEFFECT_NONE;
        hasSupported = 0;

        if (handle == 0 || pDataObj == nullptr) {
            return S_OK;
        }

        char *files = nullptr;
        uint32_t files_len = 0;
        char *text = nullptr;
        uint32_t text_len = 0;
        extract_hdrop_utf8(pDataObj, &files, &files_len);
        extract_text_utf8(pDataObj, &text, &text_len);

        uint32_t chosen = f2dGoDropEnter(handle, files, files_len, text, text_len, static_cast<uint32_t>(allowed));
        free(files);
        free(text);

        *pdwEffect = static_cast<DWORD>(chosen);
        hasSupported = (chosen != DROPEFFECT_NONE) ? 1 : 0;
        return S_OK;
    }

    STDMETHODIMP DragOver(DWORD, POINTL, DWORD *pdwEffect) override {
        if (pdwEffect == nullptr) {
            return S_OK;
        }
        *pdwEffect = choose_cached_effect(*pdwEffect, hasSupported);
        return S_OK;
    }

    STDMETHODIMP DragLeave() override {
        hasSupported = 0;
        if (handle != 0) {
            f2dGoDropLeave(handle);
        }
        return S_OK;
    }

    STDMETHODIMP Drop(IDataObject *pDataObj, DWORD, POINTL, DWORD *pdwEffect) override {
        hasSupported = 0;
        if (pdwEffect == nullptr) {
            if (handle != 0) {
                f2dGoDropLeave(handle);
            }
            return S_OK;
        }
        DWORD allowed = *pdwEffect;
        *pdwEffect = DROPEFFECT_NONE;

        if (handle == 0 || pDataObj == nullptr) {
            if (handle != 0) {
                f2dGoDropLeave(handle);
            }
            return E_INVALIDARG;
        }

        char *files = nullptr;
        uint32_t files_len = 0;
        char *text = nullptr;
        uint32_t text_len = 0;
        extract_hdrop_utf8(pDataObj, &files, &files_len);
        extract_text_utf8(pDataObj, &text, &text_len);

        uint32_t chosen = f2dGoDropPerform(handle, files, files_len, text, text_len, static_cast<uint32_t>(allowed));
        free(files);
        free(text);

        *pdwEffect = static_cast<DWORD>(chosen);
        return S_OK;
    }

    LONG refCount;
    HWND hwnd;
    uintptr_t handle;
    int32_t hasSupported;
};

struct F2DDropTarget {
    F2DDropTargetImpl *impl;
};

extern "C" {

int32_t f2d_oledrop_attach(uintptr_t hwnd, uintptr_t go_handle, F2DDropTarget **out_target) {
    if (out_target == nullptr) {
        return static_cast<int32_t>(E_INVALIDARG);
    }
    *out_target = nullptr;
    if (hwnd == 0 || go_handle == 0) {
        return static_cast<int32_t>(E_INVALIDARG);
    }

    HWND h = reinterpret_cast<HWND>(hwnd);
    DragAcceptFiles(h, FALSE);

    void *mem = calloc(1, sizeof(F2DDropTargetImpl));
    if (mem == nullptr) {
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    F2DDropTargetImpl *impl = new (F2DDropPlacementTag{}, mem) F2DDropTargetImpl(h, go_handle);

    HRESULT hr = RegisterDragDrop(h, static_cast<IDropTarget *>(impl));
    if (FAILED(hr)) {
        impl->Release();
        return map_hr(hr);
    }

    F2DDropTarget *wrap = static_cast<F2DDropTarget *>(calloc(1, sizeof(F2DDropTarget)));
    if (wrap == nullptr) {
        impl->handle = 0;
        RevokeDragDrop(h);
        impl->Release();
        return static_cast<int32_t>(E_OUTOFMEMORY);
    }
    wrap->impl = impl;
    *out_target = wrap;
    return F2D_OK;
}

void f2d_oledrop_detach(F2DDropTarget *target) {
    if (target == nullptr) {
        return;
    }
    if (target->impl != nullptr) {
        target->impl->handle = 0;
        RevokeDragDrop(target->impl->hwnd);
        target->impl->Release();
        target->impl = nullptr;
    }
    free(target);
}

} /* extern "C" */
