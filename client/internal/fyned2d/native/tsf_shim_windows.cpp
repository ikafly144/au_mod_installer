/*
 * Strict C-subset C++ Windows Text Services Framework (TSF) shim.
 * Compiled with: -std=c++17 -fno-exceptions -fno-rtti -Wall -Wextra -O2
 * Rules: NO STL, NO exceptions, NO RTTI, NO global new/delete, NO static ctors/dtors.
 */

#include "tsf_shim.h"

#include <windows.h>
#include <msctf.h>
#include <textstor.h>
#include <olectl.h>
#include <stdlib.h>
#include <string.h>

extern "C" {
extern void f2dTSFOnPreedit(
    uintptr_t handle,
    int32_t replace_start,
    int32_t replace_end,
    uint16_t *text,
    int32_t text_len,
    int32_t sel_start,
    int32_t sel_end);
extern void f2dTSFOnCommit(
    uintptr_t handle,
    int32_t replace_start,
    int32_t replace_end,
    uint16_t *text,
    int32_t text_len,
    int32_t sel_start,
    int32_t sel_end);
extern void f2dTSFOnCancel(uintptr_t handle);
extern void f2dTSFOnSelection(uintptr_t handle, int32_t sel_start, int32_t sel_end);
extern int32_t f2dTSFGetTextExt(
    uintptr_t handle,
    int32_t start_rune,
    int32_t end_rune,
    int32_t *left,
    int32_t *top,
    int32_t *right,
    int32_t *bottom);
extern int32_t f2dTSFGetScreenExt(
    uintptr_t handle,
    int32_t *left,
    int32_t *top,
    int32_t *right,
    int32_t *bottom);
}

struct F2DPlacementTag {};

inline void *operator new(size_t, F2DPlacementTag, void *p) noexcept {
    return p;
}

inline void operator delete(void *, F2DPlacementTag, void *) noexcept {
}

template <typename T>
static inline void tsf_safe_release(T **ptr) {
    if (ptr != nullptr && *ptr != nullptr) {
        (*ptr)->Release();
        *ptr = nullptr;
    }
}

static inline LONG tsf_clamp(LONG v, LONG lo, LONG hi) {
    if (v < lo) {
        return lo;
    }
    if (v > hi) {
        return hi;
    }
    return v;
}

static inline bool is_high_surrogate(WCHAR c) {
    return c >= 0xD800 && c <= 0xDBFF;
}

static inline bool is_low_surrogate(WCHAR c) {
    return c >= 0xDC00 && c <= 0xDFFF;
}

static LONG utf16_acp_to_rune(const WCHAR *buf, LONG len, LONG acp) {
    if (buf == nullptr || len <= 0 || acp <= 0) {
        return 0;
    }
    if (acp > len) {
        acp = len;
    }
    LONG r = 0;
    LONG i = 0;
    while (i < acp) {
        if (is_high_surrogate(buf[i]) && i + 1 < len && is_low_surrogate(buf[i + 1])) {
            if (i + 1 >= acp) {
                /* Offset landed inside a surrogate pair; snap to the rune start. */
                break;
            }
            i += 2;
        } else {
            i += 1;
        }
        r += 1;
    }
    return r;
}

static void compute_common_diff(
    const WCHAR *oldBuf,
    LONG oldLen,
    const WCHAR *newBuf,
    LONG newLen,
    LONG *outPrefix,
    LONG *outSuffix) {
    LONG minLen = oldLen < newLen ? oldLen : newLen;
    LONG p = 0;
    while (p < minLen && oldBuf[p] == newBuf[p]) {
        p++;
    }
    /* Avoid splitting a UTF-16 surrogate pair at the prefix boundary. */
    if (p > 0) {
        bool oldSplit = (p < oldLen && is_high_surrogate(oldBuf[p - 1]) && is_low_surrogate(oldBuf[p]));
        bool newSplit = (p < newLen && is_high_surrogate(newBuf[p - 1]) && is_low_surrogate(newBuf[p]));
        if (oldSplit || newSplit) {
            p--;
        }
    }

    LONG maxSuffix = (oldLen - p) < (newLen - p) ? (oldLen - p) : (newLen - p);
    LONG s = 0;
    while (s < maxSuffix && oldBuf[oldLen - 1 - s] == newBuf[newLen - 1 - s]) {
        s++;
    }
    /* Avoid splitting a UTF-16 surrogate pair at the suffix boundary. */
    if (s > 0) {
        LONG oi = oldLen - s;
        LONG ni = newLen - s;
        bool oldSplit = (oi > 0 && oi < oldLen && is_high_surrogate(oldBuf[oi - 1]) && is_low_surrogate(oldBuf[oi]));
        bool newSplit = (ni > 0 && ni < newLen && is_high_surrogate(newBuf[ni - 1]) && is_low_surrogate(newBuf[ni]));
        if (oldSplit || newSplit) {
            s--;
        }
    }

    *outPrefix = p;
    *outSuffix = s;
}

struct F2DWCharBuf {
    WCHAR *data;
    LONG len;
    LONG cap;

    bool ensureCap(LONG needed) {
        if (needed <= cap) {
            return true;
        }
        LONG newCap = cap > 0 ? cap : 64;
        while (newCap < needed) {
            if (newCap > (1 << 28)) {
                return false;
            }
            newCap *= 2;
        }
        size_t bytes = static_cast<size_t>(newCap) * sizeof(WCHAR);
        WCHAR *next = static_cast<WCHAR *>(data != nullptr ? realloc(data, bytes) : malloc(bytes));
        if (next == nullptr) {
            return false;
        }
        data = next;
        cap = newCap;
        return true;
    }

    bool assign(const WCHAR *src, LONG n) {
        if (n <= 0) {
            len = 0;
            return true;
        }
        if (src == nullptr) {
            len = 0;
            return false;
        }
        if (!ensureCap(n)) {
            return false;
        }
        memmove(data, src, static_cast<size_t>(n) * sizeof(WCHAR));
        len = n;
        return true;
    }

    bool replaceRange(LONG start, LONG end, const WCHAR *src, LONG srcLen) {
        start = tsf_clamp(start, 0, len);
        end = tsf_clamp(end, start, len);
        if (srcLen < 0) {
            srcLen = 0;
        }
        LONG tailLen = len - end;
        LONG newLen = start + srcLen + tailLen;
        if (newLen > 0 && !ensureCap(newLen)) {
            return false;
        }
        if (tailLen > 0 && start + srcLen != end) {
            memmove(data + start + srcLen, data + end, static_cast<size_t>(tailLen) * sizeof(WCHAR));
        }
        if (srcLen > 0 && src != nullptr) {
            memcpy(data + start, src, static_cast<size_t>(srcLen) * sizeof(WCHAR));
        }
        len = newLen;
        return true;
    }

    bool equals(const F2DWCharBuf &other) const {
        if (len != other.len) {
            return false;
        }
        if (len == 0) {
            return true;
        }
        return memcmp(data, other.data, static_cast<size_t>(len) * sizeof(WCHAR)) == 0;
    }

    void freeBuf() {
        if (data != nullptr) {
            free(data);
            data = nullptr;
        }
        len = 0;
        cap = 0;
    }
};

static const TsViewCookie kF2DTSFViewCookie = 1;

class F2DTextStore final : public ITextStoreACP, public ITfContextOwnerCompositionSink {
public:
    F2DTextStore(HWND w, uintptr_t handle)
        : refCount(1),
          hwnd(w),
          goHandle(handle),
          detached(FALSE),
          sink(nullptr),
          sinkMask(0),
          activeLock(0),
          pendingLock(0),
          selStart(0),
          selEnd(0),
          activeSelEnd(TS_AE_END),
          interimChar(FALSE),
          inComposition(FALSE),
          compStart(0),
          compEnd(0),
          textChangedInLock(FALSE),
          selChangedInLock(FALSE),
          compEndedInLock(FALSE) {
        buf.data = nullptr;
        buf.len = 0;
        buf.cap = 0;
        committedBuf.data = nullptr;
        committedBuf.len = 0;
        committedBuf.cap = 0;
    }

    void detach() {
        detached = TRUE;
        goHandle = 0;
        tsf_safe_release(&sink);
        sinkMask = 0;
    }

    bool isComposing() const {
        return inComposition != FALSE;
    }

    bool isLocked() const {
        return activeLock != 0;
    }

    void forceCancelComposition() {
        inComposition = FALSE;
        compStart = 0;
        compEnd = 0;
        compEndedInLock = FALSE;
        buf.assign(committedBuf.data, committedBuf.len);
        selStart = tsf_clamp(selStart, 0, buf.len);
        selEnd = tsf_clamp(selEnd, selStart, buf.len);
    }

    void syncFromHost(const uint16_t *text, int32_t textLen, int32_t newSelStart, int32_t newSelEnd) {
        if (activeLock != 0 || inComposition) {
            return;
        }
        const WCHAR *wtext = reinterpret_cast<const WCHAR *>(text);
        LONG len = textLen > 0 ? static_cast<LONG>(textLen) : 0;
        bool textChanged = (len != committedBuf.len) ||
                           (len > 0 && wtext != nullptr &&
                            memcmp(wtext, committedBuf.data, static_cast<size_t>(len) * sizeof(WCHAR)) != 0);

        LONG ns = tsf_clamp(static_cast<LONG>(newSelStart), 0, len);
        LONG ne = tsf_clamp(static_cast<LONG>(newSelEnd), ns, len);
        bool selChanged = (ns != selStart || ne != selEnd);

        if (textChanged) {
            LONG oldLen = buf.len;
            buf.assign(wtext, len);
            committedBuf.assign(wtext, len);
            selStart = ns;
            selEnd = ne;
            activeSelEnd = TS_AE_END;
            if (sink != nullptr && (sinkMask & TS_AS_TEXT_CHANGE) != 0) {
                TS_TEXTCHANGE ch;
                ch.acpStart = 0;
                ch.acpOldEnd = oldLen;
                ch.acpNewEnd = buf.len;
                sink->OnTextChange(0, &ch);
            }
            if (sink != nullptr && (sinkMask & TS_AS_SEL_CHANGE) != 0) {
                sink->OnSelectionChange();
            }
        } else if (selChanged) {
            selStart = ns;
            selEnd = ne;
            activeSelEnd = TS_AE_END;
            if (sink != nullptr && (sinkMask & TS_AS_SEL_CHANGE) != 0) {
                sink->OnSelectionChange();
            }
        }
    }

    void notifyLayout() {
        if (activeLock != 0 || sink == nullptr) {
            return;
        }
        if ((sinkMask & TS_AS_LAYOUT_CHANGE) != 0) {
            sink->OnLayoutChange(TS_LC_CHANGE, kF2DTSFViewCookie);
        }
    }

    /* IUnknown */
    STDMETHODIMP QueryInterface(REFIID riid, void **ppv) override {
        if (ppv == nullptr) {
            return E_INVALIDARG;
        }
        *ppv = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_ITextStoreACP)) {
            *ppv = static_cast<ITextStoreACP *>(this);
        } else if (IsEqualIID(riid, IID_ITfContextOwnerCompositionSink)) {
            *ppv = static_cast<ITfContextOwnerCompositionSink *>(this);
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
            cleanup();
            free(this);
        }
        return static_cast<ULONG>(next);
    }

    /* ITextStoreACP */
    STDMETHODIMP AdviseSink(REFIID riid, IUnknown *punk, DWORD dwMask) override {
        if (punk == nullptr) {
            return E_INVALIDARG;
        }
        if (!IsEqualIID(riid, IID_ITextStoreACPSink)) {
            return E_INVALIDARG;
        }
        if (sink != nullptr) {
            IUnknown *existingUnk = nullptr;
            IUnknown *newUnk = nullptr;
            sink->QueryInterface(IID_IUnknown, reinterpret_cast<void **>(&existingUnk));
            punk->QueryInterface(IID_IUnknown, reinterpret_cast<void **>(&newUnk));
            bool same = (existingUnk == newUnk);
            tsf_safe_release(&existingUnk);
            tsf_safe_release(&newUnk);
            if (same) {
                sinkMask = dwMask;
                return S_OK;
            }
            return CONNECT_E_ADVISELIMIT;
        }
        ITextStoreACPSink *newSink = nullptr;
        HRESULT hr = punk->QueryInterface(IID_ITextStoreACPSink, reinterpret_cast<void **>(&newSink));
        if (FAILED(hr) || newSink == nullptr) {
            return E_NOINTERFACE;
        }
        sink = newSink;
        sinkMask = dwMask;
        return S_OK;
    }

    STDMETHODIMP UnadviseSink(IUnknown *punk) override {
        if (punk == nullptr) {
            return E_INVALIDARG;
        }
        if (sink == nullptr) {
            return CONNECT_E_NOCONNECTION;
        }
        IUnknown *existingUnk = nullptr;
        IUnknown *newUnk = nullptr;
        sink->QueryInterface(IID_IUnknown, reinterpret_cast<void **>(&existingUnk));
        punk->QueryInterface(IID_IUnknown, reinterpret_cast<void **>(&newUnk));
        bool same = (existingUnk == newUnk);
        tsf_safe_release(&existingUnk);
        tsf_safe_release(&newUnk);
        if (!same) {
            return CONNECT_E_NOCONNECTION;
        }
        tsf_safe_release(&sink);
        sinkMask = 0;
        return S_OK;
    }

    STDMETHODIMP RequestLock(DWORD dwLockFlags, HRESULT *phrSession) override {
        if (phrSession == nullptr) {
            return E_INVALIDARG;
        }
        if (sink == nullptr) {
            return E_FAIL;
        }
        if (activeLock != 0) {
            if ((dwLockFlags & TS_LF_SYNC) != 0) {
                *phrSession = TS_E_SYNCHRONOUS;
                return S_OK;
            }
            pendingLock |= (dwLockFlags & ~TS_LF_SYNC);
            *phrSession = TS_S_ASYNC;
            return S_OK;
        }

        AddRef();
        activeLock = dwLockFlags & TS_LF_READWRITE;
        if (activeLock == 0) {
            activeLock = TS_LF_READ;
        }
        textChangedInLock = FALSE;
        selChangedInLock = FALSE;
        compEndedInLock = FALSE;

        *phrSession = sink->OnLockGranted(activeLock);
        BOOL hadWrite = (activeLock & TS_LF_READWRITE) == TS_LF_READWRITE;
        activeLock = 0;

        if (hadWrite) {
            onWriteLockCompleted();
        }

        while (pendingLock != 0 && sink != nullptr && !detached) {
            DWORD next = pendingLock;
            pendingLock = 0;
            activeLock = next & TS_LF_READWRITE;
            if (activeLock == 0) {
                activeLock = TS_LF_READ;
            }
            textChangedInLock = FALSE;
            selChangedInLock = FALSE;
            compEndedInLock = FALSE;
            sink->OnLockGranted(activeLock);
            BOOL nextWrite = (activeLock & TS_LF_READWRITE) == TS_LF_READWRITE;
            activeLock = 0;
            if (nextWrite) {
                onWriteLockCompleted();
            }
        }
        Release();
        return S_OK;
    }

    STDMETHODIMP GetStatus(TS_STATUS *pdcs) override {
        if (pdcs == nullptr) {
            return E_INVALIDARG;
        }
        pdcs->dwDynamicFlags = 0;
        pdcs->dwStaticFlags = TS_SS_NOHIDDENTEXT;
        return S_OK;
    }

    STDMETHODIMP QueryInsert(
        LONG acpTestStart,
        LONG acpTestEnd,
        ULONG,
        LONG *pacpResultStart,
        LONG *pacpResultEnd) override {
        if (pacpResultStart == nullptr || pacpResultEnd == nullptr) {
            return E_INVALIDARG;
        }
        if (acpTestStart < 0 || acpTestStart > acpTestEnd || acpTestEnd > buf.len) {
            return E_INVALIDARG;
        }
        *pacpResultStart = acpTestStart;
        *pacpResultEnd = acpTestEnd;
        return S_OK;
    }

    STDMETHODIMP GetSelection(
        ULONG ulIndex,
        ULONG ulCount,
        TS_SELECTION_ACP *pSelection,
        ULONG *pcFetched) override {
        if (pcFetched == nullptr) {
            return E_INVALIDARG;
        }
        *pcFetched = 0;
        if (activeLock == 0) {
            return TS_E_NOLOCK;
        }
        if (ulCount == 0) {
            return S_OK;
        }
        if (pSelection == nullptr) {
            return E_INVALIDARG;
        }
        if (ulIndex != TF_DEFAULT_SELECTION && ulIndex != 0) {
            return TS_E_NOSELECTION;
        }
        pSelection[0].acpStart = tsf_clamp(selStart, 0, buf.len);
        pSelection[0].acpEnd = tsf_clamp(selEnd, pSelection[0].acpStart, buf.len);
        pSelection[0].style.ase = activeSelEnd;
        pSelection[0].style.fInterimChar = interimChar;
        *pcFetched = 1;
        return S_OK;
    }

    STDMETHODIMP SetSelection(ULONG ulCount, const TS_SELECTION_ACP *pSelection) override {
        if ((activeLock & TS_LF_READWRITE) != TS_LF_READWRITE) {
            return TS_E_NOLOCK;
        }
        if (ulCount == 0) {
            return S_OK;
        }
        if (pSelection == nullptr) {
            return E_INVALIDARG;
        }
        if (pSelection[0].acpStart < 0 || pSelection[0].acpEnd < pSelection[0].acpStart || pSelection[0].acpEnd > buf.len) {
            return TF_E_INVALIDPOS;
        }
        selStart = pSelection[0].acpStart;
        selEnd = pSelection[0].acpEnd;
        activeSelEnd = pSelection[0].style.ase;
        interimChar = pSelection[0].style.fInterimChar;
        selChangedInLock = TRUE;
        return S_OK;
    }

    STDMETHODIMP GetText(
        LONG acpStart,
        LONG acpEnd,
        WCHAR *pchPlain,
        ULONG cchPlainReq,
        ULONG *pcchPlainRet,
        TS_RUNINFO *prgRunInfo,
        ULONG cRunInfoReq,
        ULONG *pcRunInfoRet,
        LONG *pacpNext) override {
        if (activeLock == 0) {
            return TS_E_NOLOCK;
        }
        if (pcchPlainRet != nullptr) {
            *pcchPlainRet = 0;
        }
        if (pcRunInfoRet != nullptr) {
            *pcRunInfoRet = 0;
        }
        if (pacpNext != nullptr) {
            *pacpNext = acpStart;
        }
        if (acpStart < 0 || acpStart > buf.len || acpEnd < -1 || acpEnd > buf.len) {
            return TS_E_INVALIDPOS;
        }
        if (acpEnd == -1) {
            acpEnd = buf.len;
        }
        if (acpEnd < acpStart) {
            return TS_E_INVALIDPOS;
        }

        LONG avail = acpEnd - acpStart;
        LONG copyLen = avail;
        if (cchPlainReq > 0) {
            if (pchPlain == nullptr) {
                return E_INVALIDARG;
            }
            if (copyLen > static_cast<LONG>(cchPlainReq)) {
                copyLen = static_cast<LONG>(cchPlainReq);
            }
            if (copyLen > 0) {
                memcpy(pchPlain, buf.data + acpStart, static_cast<size_t>(copyLen) * sizeof(WCHAR));
            }
            if (pcchPlainRet != nullptr) {
                *pcchPlainRet = static_cast<ULONG>(copyLen);
            }
        } else if (cRunInfoReq == 0) {
            copyLen = 0;
        }

        if (cRunInfoReq > 0 && prgRunInfo != nullptr) {
            if (copyLen > 0) {
                prgRunInfo[0].uCount = static_cast<ULONG>(copyLen);
                prgRunInfo[0].type = TS_RT_PLAIN;
                if (pcRunInfoRet != nullptr) {
                    *pcRunInfoRet = 1;
                }
            } else if (pcRunInfoRet != nullptr) {
                *pcRunInfoRet = 0;
            }
        }
        if (pacpNext != nullptr) {
            *pacpNext = acpStart + copyLen;
        }
        return S_OK;
    }

    STDMETHODIMP SetText(
        DWORD,
        LONG acpStart,
        LONG acpEnd,
        const WCHAR *pchText,
        ULONG cch,
        TS_TEXTCHANGE *pChange) override {
        if ((activeLock & TS_LF_READWRITE) != TS_LF_READWRITE) {
            return TS_E_NOLOCK;
        }
        if (acpStart < 0 || acpEnd < acpStart || acpEnd > buf.len) {
            return TS_E_INVALIDPOS;
        }
        if (pchText == nullptr && cch > 0) {
            return E_INVALIDARG;
        }
        LONG insertLen = static_cast<LONG>(cch);
        if (!buf.replaceRange(acpStart, acpEnd, pchText, insertLen)) {
            return E_OUTOFMEMORY;
        }
        LONG newEnd = acpStart + insertLen;
        LONG delta = newEnd - acpEnd;

        if (pChange != nullptr) {
            pChange->acpStart = acpStart;
            pChange->acpOldEnd = acpEnd;
            pChange->acpNewEnd = newEnd;
        }

        if (selEnd <= acpStart) {
            /* Before edit: unchanged. */
        } else if (selStart >= acpEnd) {
            selStart += delta;
            selEnd += delta;
        } else {
            selStart = newEnd;
            selEnd = newEnd;
            activeSelEnd = TS_AE_END;
        }

        if (inComposition) {
            if (acpEnd <= compStart) {
                compStart += delta;
                compEnd += delta;
            } else if (acpStart >= compEnd) {
                /* After composition: unchanged. */
            } else {
                if (acpStart < compStart) {
                    compStart = acpStart;
                }
                compEnd += delta;
                if (compEnd < compStart) {
                    compEnd = compStart;
                }
            }
            compStart = tsf_clamp(compStart, 0, buf.len);
            compEnd = tsf_clamp(compEnd, compStart, buf.len);
        }

        selStart = tsf_clamp(selStart, 0, buf.len);
        selEnd = tsf_clamp(selEnd, selStart, buf.len);
        textChangedInLock = TRUE;
        return S_OK;
    }

    STDMETHODIMP GetFormattedText(LONG, LONG, IDataObject **) override {
        return E_NOTIMPL;
    }

    STDMETHODIMP GetEmbedded(LONG, REFGUID, REFIID, IUnknown **) override {
        return E_NOTIMPL;
    }

    STDMETHODIMP QueryInsertEmbedded(const GUID *, const FORMATETC *, WINBOOL *pfInsertable) override {
        if (pfInsertable != nullptr) {
            *pfInsertable = FALSE;
        }
        return S_OK;
    }

    STDMETHODIMP InsertEmbedded(DWORD, LONG, LONG, IDataObject *, TS_TEXTCHANGE *) override {
        return E_NOTIMPL;
    }

    STDMETHODIMP InsertTextAtSelection(
        DWORD dwFlags,
        const WCHAR *pchText,
        ULONG cch,
        LONG *pacpStart,
        LONG *pacpEnd,
        TS_TEXTCHANGE *pChange) override {
        if ((activeLock & TS_LF_READWRITE) != TS_LF_READWRITE) {
            return TS_E_NOLOCK;
        }
        if ((dwFlags & TS_IAS_QUERYONLY) != 0) {
            if (pacpStart != nullptr) {
                *pacpStart = selStart;
            }
            if (pacpEnd != nullptr) {
                *pacpEnd = selEnd;
            }
            if (pChange != nullptr) {
                pChange->acpStart = selStart;
                pChange->acpOldEnd = selEnd;
                pChange->acpNewEnd = selEnd;
            }
            return S_OK;
        }

        TS_TEXTCHANGE localChange;
        localChange.acpStart = 0;
        localChange.acpOldEnd = 0;
        localChange.acpNewEnd = 0;
        HRESULT hr = SetText(0, selStart, selEnd, pchText, cch, &localChange);
        if (FAILED(hr)) {
            return hr;
        }
        selStart = localChange.acpNewEnd;
        selEnd = localChange.acpNewEnd;
        activeSelEnd = TS_AE_END;
        selChangedInLock = TRUE;

        if (pChange != nullptr) {
            *pChange = localChange;
        }
        if ((dwFlags & TS_IAS_NOQUERY) == 0) {
            if (pacpStart != nullptr) {
                *pacpStart = localChange.acpStart;
            }
            if (pacpEnd != nullptr) {
                *pacpEnd = localChange.acpNewEnd;
            }
        }
        return S_OK;
    }

    STDMETHODIMP InsertEmbeddedAtSelection(DWORD, IDataObject *, LONG *, LONG *, TS_TEXTCHANGE *) override {
        return E_NOTIMPL;
    }

    STDMETHODIMP RequestSupportedAttrs(DWORD, ULONG, const TS_ATTRID *) override {
        return S_OK;
    }

    STDMETHODIMP RequestAttrsAtPosition(LONG, ULONG, const TS_ATTRID *, DWORD) override {
        return S_OK;
    }

    STDMETHODIMP RequestAttrsTransitioningAtPosition(LONG, ULONG, const TS_ATTRID *, DWORD) override {
        return S_OK;
    }

    STDMETHODIMP FindNextAttrTransition(
        LONG,
        LONG,
        ULONG,
        const TS_ATTRID *,
        DWORD,
        LONG *pacpNext,
        WINBOOL *pfFound,
        LONG *plFoundOffset) override {
        if (pacpNext != nullptr) {
            *pacpNext = buf.len;
        }
        if (pfFound != nullptr) {
            *pfFound = FALSE;
        }
        if (plFoundOffset != nullptr) {
            *plFoundOffset = 0;
        }
        return S_OK;
    }

    STDMETHODIMP RetrieveRequestedAttrs(ULONG, TS_ATTRVAL *, ULONG *pcFetched) override {
        if (pcFetched != nullptr) {
            *pcFetched = 0;
        }
        return S_OK;
    }

    STDMETHODIMP GetEndACP(LONG *pacp) override {
        if (pacp == nullptr) {
            return E_INVALIDARG;
        }
        if (activeLock == 0) {
            return TS_E_NOLOCK;
        }
        *pacp = buf.len;
        return S_OK;
    }

    STDMETHODIMP GetActiveView(TsViewCookie *pvcView) override {
        if (pvcView == nullptr) {
            return E_INVALIDARG;
        }
        *pvcView = kF2DTSFViewCookie;
        return S_OK;
    }

    STDMETHODIMP GetACPFromPoint(TsViewCookie, const POINT *, DWORD, LONG *) override {
        return E_NOTIMPL;
    }

    STDMETHODIMP GetTextExt(
        TsViewCookie vcView,
        LONG acpStart,
        LONG acpEnd,
        RECT *prc,
        WINBOOL *pfClipped) override {
        if (prc == nullptr || pfClipped == nullptr) {
            return E_INVALIDARG;
        }
        *pfClipped = FALSE;
        if (vcView != kF2DTSFViewCookie) {
            return TF_E_INVALIDVIEW;
        }
        if (activeLock == 0) {
            return TS_E_NOLOCK;
        }
        if (acpEnd == -1) {
            acpEnd = buf.len;
        }
        acpStart = tsf_clamp(acpStart, 0, buf.len);
        acpEnd = tsf_clamp(acpEnd, acpStart, buf.len);

        if (detached || goHandle == 0) {
            return E_FAIL;
        }
        int32_t startRune = static_cast<int32_t>(utf16_acp_to_rune(buf.data, buf.len, acpStart));
        int32_t endRune = static_cast<int32_t>(utf16_acp_to_rune(buf.data, buf.len, acpEnd));
        int32_t l = 0, t = 0, r = 0, b = 0;
        if (!f2dTSFGetTextExt(goHandle, startRune, endRune, &l, &t, &r, &b)) {
            return E_FAIL;
        }
        prc->left = l;
        prc->top = t;
        prc->right = r;
        prc->bottom = b;
        return S_OK;
    }

    STDMETHODIMP GetScreenExt(TsViewCookie vcView, RECT *prc) override {
        if (prc == nullptr) {
            return E_INVALIDARG;
        }
        if (vcView != kF2DTSFViewCookie) {
            return TF_E_INVALIDVIEW;
        }
        if (detached || goHandle == 0) {
            return E_FAIL;
        }
        int32_t l = 0, t = 0, r = 0, b = 0;
        if (!f2dTSFGetScreenExt(goHandle, &l, &t, &r, &b)) {
            return E_FAIL;
        }
        prc->left = l;
        prc->top = t;
        prc->right = r;
        prc->bottom = b;
        return S_OK;
    }

    STDMETHODIMP GetWnd(TsViewCookie vcView, HWND *phwnd) override {
        if (phwnd == nullptr) {
            return E_INVALIDARG;
        }
        if (vcView != kF2DTSFViewCookie) {
            return TF_E_INVALIDVIEW;
        }
        *phwnd = hwnd;
        return S_OK;
    }

    /* ITfContextOwnerCompositionSink */
    STDMETHODIMP OnStartComposition(ITfCompositionView *pComposition, WINBOOL *pfOk) override {
        if (pfOk != nullptr) {
            *pfOk = TRUE;
        }
        inComposition = TRUE;
        compEndedInLock = FALSE;
        updateCompRangeFromView(pComposition, nullptr);
        return S_OK;
    }

    STDMETHODIMP OnUpdateComposition(ITfCompositionView *pComposition, ITfRange *pRangeNew) override {
        inComposition = TRUE;
        updateCompRangeFromView(pComposition, pRangeNew);
        return S_OK;
    }

    STDMETHODIMP OnEndComposition(ITfCompositionView *) override {
        inComposition = FALSE;
        compStart = 0;
        compEnd = 0;
        compEndedInLock = TRUE;
        return S_OK;
    }

private:
    void cleanup() {
        tsf_safe_release(&sink);
        buf.freeBuf();
        committedBuf.freeBuf();
    }

    void updateCompRangeFromView(ITfCompositionView *pComposition, ITfRange *pRangeNew) {
        ITfRange *range = pRangeNew;
        bool ownRange = false;
        if (range == nullptr && pComposition != nullptr) {
            if (SUCCEEDED(pComposition->GetRange(&range)) && range != nullptr) {
                ownRange = true;
            }
        }
        if (range != nullptr) {
            ITfRangeACP *rangeACP = nullptr;
            if (SUCCEEDED(range->QueryInterface(IID_ITfRangeACP, reinterpret_cast<void **>(&rangeACP))) && rangeACP != nullptr) {
                LONG anchor = 0;
                LONG cch = 0;
                if (SUCCEEDED(rangeACP->GetExtent(&anchor, &cch))) {
                    compStart = tsf_clamp(anchor, 0, buf.len);
                    compEnd = tsf_clamp(anchor + cch, compStart, buf.len);
                }
                rangeACP->Release();
            }
            if (ownRange) {
                range->Release();
            }
        }
    }

    void onWriteLockCompleted() {
        BOOL selChanged = selChangedInLock;
        BOOL compEnded = compEndedInLock;
        textChangedInLock = FALSE;
        selChangedInLock = FALSE;
        compEndedInLock = FALSE;

        if (detached || goHandle == 0) {
            return;
        }

        if (inComposition) {
            LONG cs = tsf_clamp(compStart, 0, buf.len);
            LONG ce = tsf_clamp(compEnd, cs, buf.len);
            LONG suffixLen = buf.len - ce;
            bool fastMatch = (cs <= committedBuf.len) &&
                             (suffixLen <= committedBuf.len - cs) &&
                             (cs == 0 || memcmp(buf.data, committedBuf.data, static_cast<size_t>(cs) * sizeof(WCHAR)) == 0) &&
                             (suffixLen == 0 || memcmp(buf.data + ce, committedBuf.data + (committedBuf.len - suffixLen), static_cast<size_t>(suffixLen) * sizeof(WCHAR)) == 0);

            LONG replaceStart = 0;
            LONG replaceEnd = 0;
            LONG preOffset = 0;
            LONG preLen = 0;
            if (fastMatch) {
                replaceStart = cs;
                replaceEnd = committedBuf.len - suffixLen;
                preOffset = cs;
                preLen = ce - cs;
            } else {
                LONG p = 0;
                LONG s = 0;
                compute_common_diff(committedBuf.data, committedBuf.len, buf.data, buf.len, &p, &s);
                replaceStart = p;
                replaceEnd = committedBuf.len - s;
                preOffset = p;
                preLen = buf.len - p - s;
            }
            LONG preSelStart = tsf_clamp(selStart - preOffset, 0, preLen);
            LONG preSelEnd = tsf_clamp(selEnd - preOffset, preSelStart, preLen);
            f2dTSFOnPreedit(
                goHandle,
                static_cast<int32_t>(replaceStart),
                static_cast<int32_t>(replaceEnd),
                reinterpret_cast<uint16_t *>(buf.data + preOffset),
                static_cast<int32_t>(preLen),
                static_cast<int32_t>(preSelStart),
                static_cast<int32_t>(preSelEnd));
            notifyLayout();
            return;
        }

        if (buf.equals(committedBuf)) {
            if (compEnded) {
                f2dTSFOnCancel(goHandle);
                f2dTSFOnSelection(goHandle, static_cast<int32_t>(selStart), static_cast<int32_t>(selEnd));
            } else if (selChanged) {
                f2dTSFOnSelection(goHandle, static_cast<int32_t>(selStart), static_cast<int32_t>(selEnd));
            }
            return;
        }

        LONG p = 0;
        LONG s = 0;
        compute_common_diff(committedBuf.data, committedBuf.len, buf.data, buf.len, &p, &s);
        LONG replaceStart = p;
        LONG replaceEnd = committedBuf.len - s;
        LONG insertLen = buf.len - p - s;
        committedBuf.assign(buf.data, buf.len);

        f2dTSFOnCommit(
            goHandle,
            static_cast<int32_t>(replaceStart),
            static_cast<int32_t>(replaceEnd),
            reinterpret_cast<uint16_t *>(buf.data + p),
            static_cast<int32_t>(insertLen),
            static_cast<int32_t>(selStart),
            static_cast<int32_t>(selEnd));
        notifyLayout();
    }

    LONG refCount;
    HWND hwnd;
    uintptr_t goHandle;
    BOOL detached;
    ITextStoreACPSink *sink;
    DWORD sinkMask;
    DWORD activeLock;
    DWORD pendingLock;
    F2DWCharBuf buf;
    F2DWCharBuf committedBuf;
    LONG selStart;
    LONG selEnd;
    TsActiveSelEnd activeSelEnd;
    BOOL interimChar;
    BOOL inComposition;
    LONG compStart;
    LONG compEnd;
    BOOL textChangedInLock;
    BOOL selChangedInLock;
    BOOL compEndedInLock;
};

struct F2DTSFManager {
    ITfThreadMgr *threadMgr;
    TfClientId clientId;
    ITfDocumentMgr *disabledDocMgr;
};

struct F2DTSFDoc {
    F2DTSFManager *mgr;
    HWND hwnd;
    ITfDocumentMgr *activeDocMgr;
    ITfContext *context;
    TfEditCookie editCookie;
    F2DTextStore *store;
};

extern "C" {

int32_t f2d_tsf_manager_create(F2DTSFManager **out_mgr) {
    if (out_mgr == nullptr) {
        return E_INVALIDARG;
    }
    *out_mgr = nullptr;

    F2DTSFManager *mgr = static_cast<F2DTSFManager *>(calloc(1, sizeof(F2DTSFManager)));
    if (mgr == nullptr) {
        return E_OUTOFMEMORY;
    }

    HRESULT hr = CoCreateInstance(
        CLSID_TF_ThreadMgr,
        nullptr,
        CLSCTX_INPROC_SERVER,
        IID_ITfThreadMgr,
        reinterpret_cast<void **>(&mgr->threadMgr));
    if (FAILED(hr) || mgr->threadMgr == nullptr) {
        free(mgr);
        return static_cast<int32_t>(FAILED(hr) ? hr : E_FAIL);
    }

    hr = mgr->threadMgr->Activate(&mgr->clientId);
    if (FAILED(hr)) {
        tsf_safe_release(&mgr->threadMgr);
        free(mgr);
        return static_cast<int32_t>(hr);
    }

    hr = mgr->threadMgr->CreateDocumentMgr(&mgr->disabledDocMgr);
    if (FAILED(hr) || mgr->disabledDocMgr == nullptr) {
        mgr->threadMgr->Deactivate();
        tsf_safe_release(&mgr->threadMgr);
        free(mgr);
        return static_cast<int32_t>(FAILED(hr) ? hr : E_FAIL);
    }

    *out_mgr = mgr;
    return 0;
}

void f2d_tsf_manager_destroy(F2DTSFManager *mgr) {
    if (mgr == nullptr) {
        return;
    }
    tsf_safe_release(&mgr->disabledDocMgr);
    if (mgr->threadMgr != nullptr) {
        mgr->threadMgr->Deactivate();
        tsf_safe_release(&mgr->threadMgr);
    }
    free(mgr);
}

int32_t f2d_tsf_doc_create(F2DTSFManager *mgr, uintptr_t hwnd, uintptr_t go_handle, F2DTSFDoc **out_doc) {
    if (out_doc == nullptr) {
        return E_INVALIDARG;
    }
    *out_doc = nullptr;
    if (mgr == nullptr || mgr->threadMgr == nullptr || hwnd == 0) {
        return E_INVALIDARG;
    }

    F2DTSFDoc *doc = static_cast<F2DTSFDoc *>(calloc(1, sizeof(F2DTSFDoc)));
    if (doc == nullptr) {
        return E_OUTOFMEMORY;
    }
    doc->mgr = mgr;
    doc->hwnd = reinterpret_cast<HWND>(hwnd);

    void *storeMem = calloc(1, sizeof(F2DTextStore));
    if (storeMem == nullptr) {
        free(doc);
        return E_OUTOFMEMORY;
    }
    doc->store = new (F2DPlacementTag{}, storeMem) F2DTextStore(doc->hwnd, go_handle);

    HRESULT hr = mgr->threadMgr->CreateDocumentMgr(&doc->activeDocMgr);
    if (FAILED(hr) || doc->activeDocMgr == nullptr) {
        doc->store->detach();
        tsf_safe_release(&doc->store);
        free(doc);
        return static_cast<int32_t>(FAILED(hr) ? hr : E_FAIL);
    }

    hr = doc->activeDocMgr->CreateContext(
        mgr->clientId,
        0,
        static_cast<ITextStoreACP *>(doc->store),
        &doc->context,
        &doc->editCookie);
    if (FAILED(hr) || doc->context == nullptr) {
        tsf_safe_release(&doc->activeDocMgr);
        doc->store->detach();
        tsf_safe_release(&doc->store);
        free(doc);
        return static_cast<int32_t>(FAILED(hr) ? hr : E_FAIL);
    }

    hr = doc->activeDocMgr->Push(doc->context);
    if (FAILED(hr)) {
        tsf_safe_release(&doc->context);
        tsf_safe_release(&doc->activeDocMgr);
        doc->store->detach();
        tsf_safe_release(&doc->store);
        free(doc);
        return static_cast<int32_t>(hr);
    }

    ITfDocumentMgr *prev = nullptr;
    mgr->threadMgr->AssociateFocus(doc->hwnd, mgr->disabledDocMgr, &prev);
    tsf_safe_release(&prev);

    *out_doc = doc;
    return 0;
}

void f2d_tsf_doc_destroy(F2DTSFDoc *doc) {
    if (doc == nullptr) {
        return;
    }
    if (doc->store != nullptr) {
        doc->store->detach();
    }
    if (doc->mgr != nullptr && doc->mgr->threadMgr != nullptr && doc->hwnd != nullptr) {
        ITfDocumentMgr *prev = nullptr;
        doc->mgr->threadMgr->AssociateFocus(doc->hwnd, nullptr, &prev);
        tsf_safe_release(&prev);
    }
    if (doc->activeDocMgr != nullptr) {
        doc->activeDocMgr->Pop(TF_POPF_ALL);
    }
    tsf_safe_release(&doc->context);
    tsf_safe_release(&doc->activeDocMgr);
    tsf_safe_release(&doc->store);
    free(doc);
}

void f2d_tsf_doc_set_focus(F2DTSFDoc *doc, int32_t enabled) {
    if (doc == nullptr || doc->mgr == nullptr || doc->mgr->threadMgr == nullptr || doc->hwnd == nullptr) {
        return;
    }
    ITfDocumentMgr *target = enabled != 0 ? doc->activeDocMgr : doc->mgr->disabledDocMgr;
    ITfDocumentMgr *prev = nullptr;
    doc->mgr->threadMgr->AssociateFocus(doc->hwnd, target, &prev);
    tsf_safe_release(&prev);
    if (GetFocus() == doc->hwnd) {
        doc->mgr->threadMgr->SetFocus(target);
    }
}

void f2d_tsf_doc_sync_text(F2DTSFDoc *doc, const uint16_t *text, int32_t text_len, int32_t sel_start, int32_t sel_end) {
    if (doc == nullptr || doc->store == nullptr) {
        return;
    }
    doc->store->syncFromHost(text, text_len, sel_start, sel_end);
}

void f2d_tsf_doc_notify_layout(F2DTSFDoc *doc) {
    if (doc == nullptr || doc->store == nullptr) {
        return;
    }
    doc->store->notifyLayout();
}

void f2d_tsf_doc_terminate_composition(F2DTSFDoc *doc) {
    if (doc == nullptr || doc->store == nullptr || !doc->store->isComposing()) {
        return;
    }
    F2DTextStore *store = doc->store;
    store->AddRef();
    ITfContext *context = doc->context;
    if (context != nullptr) {
        context->AddRef();
        ITfContextOwnerCompositionServices *compSvc = nullptr;
        if (SUCCEEDED(context->QueryInterface(
                IID_ITfContextOwnerCompositionServices,
                reinterpret_cast<void **>(&compSvc))) &&
            compSvc != nullptr) {
            compSvc->TerminateComposition(nullptr);
            compSvc->Release();
        }
        context->Release();
    }
    if (store->isComposing() && !store->isLocked()) {
        store->forceCancelComposition();
    }
    store->Release();
}

int32_t f2d_tsf_doc_is_composing(F2DTSFDoc *doc) {
    if (doc == nullptr || doc->store == nullptr) {
        return 0;
    }
    return doc->store->isComposing() ? 1 : 0;
}

} /* extern "C" */
