//go:build windows

package native

/*
#include "ole_drop_shim.h"
*/
import "C"

import (
	"errors"
	"runtime/cgo"
)

// OLEDropCallbacks receives extracted UTF-8 OLE drop payloads on the STA thread.
type OLEDropCallbacks interface {
	OnDropEnter(files []string, text string, allowed uint32) uint32
	OnDropLeave()
	OnDropPerform(files []string, text string, allowed uint32) uint32
}

// OLEDropTarget owns a registered COM IDropTarget bound to an HWND.
type OLEDropTarget struct {
	ptr    *C.F2DDropTarget
	handle cgo.Handle
	cb     OLEDropCallbacks
}

// NewOLEDropTarget attaches a native OLE IDropTarget to hwnd.
func NewOLEDropTarget(hwnd uintptr, cb OLEDropCallbacks) (*OLEDropTarget, error) {
	if hwnd == 0 || cb == nil {
		return nil, errors.New("fyned2d: invalid OLE drop target arguments")
	}
	t := &OLEDropTarget{cb: cb}
	t.handle = cgo.NewHandle(t)
	var ptr *C.F2DDropTarget
	rc := C.f2d_oledrop_attach(C.uintptr_t(hwnd), C.uintptr_t(t.handle), &ptr)
	if err := checkResult("f2d_oledrop_attach", rc); err != nil {
		t.handle.Delete()
		t.handle = 0
		return nil, err
	}
	t.ptr = ptr
	return t, nil
}

// Close revokes and releases the registered COM IDropTarget.
func (t *OLEDropTarget) Close() {
	if t == nil {
		return
	}
	if t.ptr != nil {
		C.f2d_oledrop_detach(t.ptr)
		t.ptr = nil
	}
	if t.handle != 0 {
		t.handle.Delete()
		t.handle = 0
	}
}

func oleDropTargetFromHandle(h C.uintptr_t) *OLEDropTarget {
	if h == 0 {
		return nil
	}
	t, _ := cgo.Handle(h).Value().(*OLEDropTarget)
	if t == nil || t.cb == nil {
		return nil
	}
	return t
}

func goStringN(ptr *C.char, n C.uint32_t) string {
	if ptr == nil || n == 0 {
		return ""
	}
	return C.GoStringN(ptr, C.int(n))
}

//export f2dGoDropEnter
func f2dGoDropEnter(handle C.uintptr_t, filesNul *C.char, filesLen C.uint32_t, textUTF8 *C.char, textLen C.uint32_t, allowed C.uint32_t) C.uint32_t {
	t := oleDropTargetFromHandle(handle)
	if t == nil {
		return 0
	}
	files := SplitNulSeparatedStrings(goStringN(filesNul, filesLen))
	text := goStringN(textUTF8, textLen)
	return C.uint32_t(t.cb.OnDropEnter(files, text, uint32(allowed)))
}

//export f2dGoDropLeave
func f2dGoDropLeave(handle C.uintptr_t) {
	t := oleDropTargetFromHandle(handle)
	if t == nil {
		return
	}
	t.cb.OnDropLeave()
}

//export f2dGoDropPerform
func f2dGoDropPerform(handle C.uintptr_t, filesNul *C.char, filesLen C.uint32_t, textUTF8 *C.char, textLen C.uint32_t, allowed C.uint32_t) C.uint32_t {
	t := oleDropTargetFromHandle(handle)
	if t == nil {
		return 0
	}
	files := SplitNulSeparatedStrings(goStringN(filesNul, filesLen))
	text := goStringN(textUTF8, textLen)
	return C.uint32_t(t.cb.OnDropPerform(files, text, uint32(allowed)))
}
