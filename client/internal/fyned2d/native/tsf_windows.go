//go:build windows

package native

/*
#include "tsf_shim.h"
*/
import "C"

import (
	"fmt"
	"runtime/cgo"
	"unsafe"
)

// TSFHandler receives composition, commit, selection, and geometry requests
// from the Windows Text Services Framework (TSF).
type TSFHandler interface {
	OnTSFPreedit(replaceStartUTF16, replaceEndUTF16 int, preeditUTF16 []uint16, selStartUTF16, selEndUTF16 int)
	OnTSFCommit(replaceStartUTF16, replaceEndUTF16 int, insertUTF16 []uint16, selStartUTF16, selEndUTF16 int)
	OnTSFCancel()
	OnTSFSelection(selStartUTF16, selEndUTF16 int)
	GetTSFTextExt(startRune, endRune int) (left, top, right, bottom int32, ok bool)
	GetTSFScreenExt() (left, top, right, bottom int32, ok bool)
}

// TSFManager owns the per-thread ITfThreadMgr and disabled fallback document manager.
type TSFManager struct {
	ptr *C.F2DTSFManager
}

// NewTSFManager activates TSF on the calling STA thread.
func NewTSFManager() (*TSFManager, error) {
	var ptr *C.F2DTSFManager
	hr := C.f2d_tsf_manager_create(&ptr)
	if hr != 0 || ptr == nil {
		return nil, fmt.Errorf("f2d_tsf_manager_create failed: hr=0x%08X", uint32(hr))
	}
	return &TSFManager{ptr: ptr}, nil
}

// Close deactivates and releases the TSF thread manager.
func (m *TSFManager) Close() {
	if m == nil || m.ptr == nil {
		return
	}
	C.f2d_tsf_manager_destroy(m.ptr)
	m.ptr = nil
}

// TSFDoc binds an ITfDocumentMgr/ITextStoreACP to a window HWND and Go callback handler.
type TSFDoc struct {
	ptr     *C.F2DTSFDoc
	handle  cgo.Handle
	handler TSFHandler
}

// NewDocument creates a TSF document bound to hwnd and handler.
func (m *TSFManager) NewDocument(hwnd uintptr, handler TSFHandler) (*TSFDoc, error) {
	if m == nil || m.ptr == nil || hwnd == 0 || handler == nil {
		return nil, fmt.Errorf("f2d_tsf_doc_create: invalid argument")
	}
	doc := &TSFDoc{handler: handler}
	doc.handle = cgo.NewHandle(doc)
	var ptr *C.F2DTSFDoc
	hr := C.f2d_tsf_doc_create(m.ptr, C.uintptr_t(hwnd), C.uintptr_t(doc.handle), &ptr)
	if hr != 0 || ptr == nil {
		doc.handle.Delete()
		doc.handle = 0
		return nil, fmt.Errorf("f2d_tsf_doc_create failed: hr=0x%08X", uint32(hr))
	}
	doc.ptr = ptr
	return doc, nil
}

// Close detaches the text store, destroys the TSF document, and frees the cgo handle.
func (d *TSFDoc) Close() {
	if d == nil {
		return
	}
	if d.ptr != nil {
		C.f2d_tsf_doc_destroy(d.ptr)
		d.ptr = nil
	}
	if d.handle != 0 {
		d.handle.Delete()
		d.handle = 0
	}
}

// SetFocus activates or disables the IME text store for this window.
func (d *TSFDoc) SetFocus(enabled bool) {
	if d == nil || d.ptr == nil {
		return
	}
	flag := C.int32_t(0)
	if enabled {
		flag = 1
	}
	C.f2d_tsf_doc_set_focus(d.ptr, flag)
}

// SyncText updates the TSF backing text and selection when edited outside TSF.
func (d *TSFDoc) SyncText(utf16Text []uint16, selStart, selEnd int) {
	if d == nil || d.ptr == nil {
		return
	}
	var ptr *C.uint16_t
	var n C.int32_t
	if len(utf16Text) > 0 {
		ptr = (*C.uint16_t)(unsafe.Pointer(&utf16Text[0]))
		n = C.int32_t(len(utf16Text))
	}
	C.f2d_tsf_doc_sync_text(d.ptr, ptr, n, C.int32_t(selStart), C.int32_t(selEnd))
}

// NotifyLayout informs TSF that widget screen coordinates or window bounds changed.
func (d *TSFDoc) NotifyLayout() {
	if d == nil || d.ptr == nil {
		return
	}
	C.f2d_tsf_doc_notify_layout(d.ptr)
}

// TerminateComposition asks TSF to finish/cancel any active composition.
func (d *TSFDoc) TerminateComposition() {
	if d == nil || d.ptr == nil {
		return
	}
	C.f2d_tsf_doc_terminate_composition(d.ptr)
}

// IsComposing reports whether a TSF composition is currently active.
func (d *TSFDoc) IsComposing() bool {
	if d == nil || d.ptr == nil {
		return false
	}
	return C.f2d_tsf_doc_is_composing(d.ptr) != 0
}

func tsfDocFromHandle(handle C.uintptr_t) *TSFDoc {
	if handle == 0 {
		return nil
	}
	doc, _ := cgo.Handle(handle).Value().(*TSFDoc)
	if doc == nil || doc.handler == nil {
		return nil
	}
	return doc
}

func cUint16Slice(text *C.uint16_t, textLen C.int32_t) []uint16 {
	if text == nil || textLen <= 0 {
		return nil
	}
	return unsafe.Slice((*uint16)(unsafe.Pointer(text)), int(textLen))
}

//export f2dTSFOnPreedit
func f2dTSFOnPreedit(handle C.uintptr_t, replaceStart, replaceEnd C.int32_t, text *C.uint16_t, textLen, selStart, selEnd C.int32_t) {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return
	}
	doc.handler.OnTSFPreedit(int(replaceStart), int(replaceEnd), cUint16Slice(text, textLen), int(selStart), int(selEnd))
}

//export f2dTSFOnCommit
func f2dTSFOnCommit(handle C.uintptr_t, replaceStart, replaceEnd C.int32_t, text *C.uint16_t, textLen, selStart, selEnd C.int32_t) {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return
	}
	doc.handler.OnTSFCommit(int(replaceStart), int(replaceEnd), cUint16Slice(text, textLen), int(selStart), int(selEnd))
}

//export f2dTSFOnCancel
func f2dTSFOnCancel(handle C.uintptr_t) {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return
	}
	doc.handler.OnTSFCancel()
}

//export f2dTSFOnSelection
func f2dTSFOnSelection(handle C.uintptr_t, selStart, selEnd C.int32_t) {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return
	}
	doc.handler.OnTSFSelection(int(selStart), int(selEnd))
}

//export f2dTSFGetTextExt
func f2dTSFGetTextExt(handle C.uintptr_t, startRune, endRune C.int32_t, left, top, right, bottom *C.int32_t) C.int32_t {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return 0
	}
	l, t, r, b, ok := doc.handler.GetTSFTextExt(int(startRune), int(endRune))
	if !ok {
		return 0
	}
	if left != nil {
		*left = C.int32_t(l)
	}
	if top != nil {
		*top = C.int32_t(t)
	}
	if right != nil {
		*right = C.int32_t(r)
	}
	if bottom != nil {
		*bottom = C.int32_t(b)
	}
	return 1
}

//export f2dTSFGetScreenExt
func f2dTSFGetScreenExt(handle C.uintptr_t, left, top, right, bottom *C.int32_t) C.int32_t {
	doc := tsfDocFromHandle(handle)
	if doc == nil {
		return 0
	}
	l, t, r, b, ok := doc.handler.GetTSFScreenExt()
	if !ok {
		return 0
	}
	if left != nil {
		*left = C.int32_t(l)
	}
	if top != nil {
		*top = C.int32_t(t)
	}
	if right != nil {
		*right = C.int32_t(r)
	}
	if bottom != nil {
		*bottom = C.int32_t(b)
	}
	return 1
}
