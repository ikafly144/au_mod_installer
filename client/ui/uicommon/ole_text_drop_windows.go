//go:build windows

package uicommon

import (
	"bytes"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"github.com/zzl/go-win32api/v2/win32"
)

type oleTextDropTarget struct {
	lpVtbl             *oleTextDropTargetVtbl
	refCount           int32
	currentEffect      uint32
	onDropText         func(string)
	onDropFiles        func([]string)
	onDragStateChanged func(DropPreview)
}

type oleTextDropTargetVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	DragEnter      uintptr
	DragOver       uintptr
	DragLeave      uintptr
	Drop           uintptr
}

var globalOleTextDropTargetVtbl = oleTextDropTargetVtbl{
	QueryInterface: syscall.NewCallback(oleDropTargetQueryInterface),
	AddRef:         syscall.NewCallback(oleDropTargetAddRef),
	Release:        syscall.NewCallback(oleDropTargetRelease),
	DragEnter:      syscall.NewCallback(oleDropTargetDragEnter),
	DragOver:       syscall.NewCallback(oleDropTargetDragOver),
	DragLeave:      syscall.NewCallback(oleDropTargetDragLeave),
	Drop:           syscall.NewCallback(oleDropTargetDrop),
}

func (s *State) EnableNativeTextDrop() (func(), error) {
	if s.Window == nil {
		return nil, fmt.Errorf("window is nil")
	}

	hwnd, err := nativeHWNDFromFyneWindow(s.Window)
	if err != nil {
		return nil, fmt.Errorf("failed to get HWND for native text drop: %w", err)
	}

	hr := win32.OleInitialize(nil)
	if hr < 0 {
		return nil, fmt.Errorf("OleInitialize failed: 0x%08X", uint32(hr))
	}

	target := &oleTextDropTarget{
		lpVtbl:   &globalOleTextDropTargetVtbl,
		refCount: 1,
		onDropText: func(text string) {
			s.handleOLEDroppedText(text)
		},
		onDropFiles: func(files []string) {
			s.handleOLEDroppedFiles(files)
		},
		onDragStateChanged: func(preview DropPreview) {
			s.NotifyDragStateChanged(preview)
		},
	}
	hr = win32.RegisterDragDrop(win32.HWND(hwnd), (*win32.IDropTarget)(unsafe.Pointer(target)))
	if hr < 0 {
		win32.OleUninitialize()
		return nil, fmt.Errorf("RegisterDragDrop failed: 0x%08X", uint32(hr))
	}

	cleanup := func() {
		_ = target // keep target alive while registered
		s.NotifyDragStateChanged(DropPreview{Kind: DropPreviewNone})
		_ = win32.RevokeDragDrop(win32.HWND(hwnd))
		win32.OleUninitialize()
	}
	return cleanup, nil
}

func (s *State) handleOLEDroppedFiles(files []string) {
	slog.Info("Received OLE dropped files", "count", len(files), "files", files)
	for _, file := range files {
		if strings.EqualFold(filepath.Ext(file), ".aupack") {
			s.NotifySharedArchive(file)
			return
		}
	}

	if s.OnDroppedURIs != nil && len(files) > 0 {
		uris := make([]fyne.URI, 0, len(files))
		for _, f := range files {
			uris = append(uris, storage.NewFileURI(f))
		}
		s.OnDroppedURIs(uris)
	}
}

func (s *State) handleOLEDroppedText(text string) {
	slog.Info("Received OLE dropped text", "text", text)
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		token := strings.TrimSpace(line)
		if token == "" {
			continue
		}
		if archivePath, ok := parseDroppedArchivePath(token); ok {
			s.NotifySharedArchive(archivePath)
			return
		}
		if parsedURI, ok := parseDroppedURI(token); ok {
			s.NotifySharedURI(parsedURI)
			return
		}
	}
}

func previewFromDataObject(dataObj *win32.IDataObject) DropPreview {
	if dataObj == nil {
		return DropPreview{Kind: DropPreviewNone}
	}
	if files, ok := extractFilesFromDataObject(dataObj); ok && len(files) > 0 {
		if preview := ClassifyDroppedFiles(files); preview.IsSupported() {
			return preview
		}
	}
	if text, ok := extractTextFromDataObject(dataObj); ok && text != "" {
		if preview := ClassifyDroppedText(text); preview.IsSupported() {
			return preview
		}
	}
	return DropPreview{Kind: DropPreviewNone}
}

func extractFilesFromDataObject(dataObj *win32.IDataObject) ([]string, bool) {
	if dataObj == nil {
		return nil, false
	}
	formatEtc := win32.FORMATETC{
		CfFormat: uint16(win32.CF_HDROP),
		DwAspect: uint32(win32.DVASPECT_CONTENT),
		Lindex:   -1,
		Tymed:    uint32(win32.TYMED_HGLOBAL),
	}
	var medium win32.STGMEDIUM
	if dataObj.GetData(&formatEtc, &medium) < 0 {
		return nil, false
	}
	defer win32.ReleaseStgMedium(&medium)

	if medium.Tymed != win32.TYMED_HGLOBAL {
		return nil, false
	}
	hGlobal := medium.HGlobalVal()
	if hGlobal == 0 {
		return nil, false
	}

	hDrop := win32.HDROP(hGlobal)
	count := win32.DragQueryFile(hDrop, 0xFFFFFFFF, nil, 0)
	if count == 0 {
		return nil, false
	}

	var files []string
	buf := make([]uint16, 1024)
	for i := range count {
		length := win32.DragQueryFile(hDrop, i, &buf[0], uint32(len(buf)))
		if length > 0 {
			filePath := syscall.UTF16ToString(buf[:length])
			if filePath != "" {
				files = append(files, filePath)
			}
		}
	}
	return files, len(files) > 0
}

func extractTextFromDataObject(dataObj *win32.IDataObject) (string, bool) {
	if dataObj == nil {
		return "", false
	}
	if text, ok := extractUTF16TextFromDataObject(dataObj, uint16(win32.CF_UNICODETEXT)); ok {
		return text, true
	}
	if cf := registerClipboardFormatID("UniformResourceLocatorW"); cf != 0 {
		if text, ok := extractUTF16TextFromDataObject(dataObj, cf); ok {
			return text, true
		}
	}
	if cf := registerClipboardFormatID("text/x-moz-url"); cf != 0 {
		if text, ok := extractUTF16TextFromDataObject(dataObj, cf); ok {
			if idx := strings.Index(text, "\n"); idx != -1 {
				text = strings.TrimSpace(text[:idx])
			}
			if text != "" {
				return text, true
			}
		}
	}
	if cf := registerClipboardFormatID("UniformResourceLocator"); cf != 0 {
		if text, ok := extractANSITextFromDataObject(dataObj, cf); ok {
			return text, true
		}
	}
	return "", false
}

//nolint:govet // COM callback pointers are raw Win32 pointers passed as uintptr.
func oleDropTargetQueryInterface(this, riidPtr, ppvPtr uintptr) uintptr {
	defer recoverOleDropCallback()
	if ppvPtr == 0 {
		return hresultToUintptr(win32.E_POINTER)
	}
	ppv := (*unsafe.Pointer)(unsafe.Pointer(ppvPtr))
	*ppv = nil
	if riidPtr == 0 {
		return hresultToUintptr(win32.E_INVALIDARG)
	}
	riid := (*syscall.GUID)(unsafe.Pointer(riidPtr))
	if *riid == win32.IID_IUnknown || *riid == win32.IID_IDropTarget {
		*ppv = unsafe.Pointer(this)
		oleDropTargetAddRef(this)
		return hresultToUintptr(win32.S_OK)
	}
	return hresultToUintptr(win32.E_NOINTERFACE)
}

//nolint:govet // COM callback receives object pointer as uintptr from Win32.
func oleDropTargetAddRef(this uintptr) uintptr {
	defer recoverOleDropCallback()
	if this == 0 {
		return 0
	}
	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	return uintptr(atomic.AddInt32(&target.refCount, 1))
}

//nolint:govet // COM callback receives object pointer as uintptr from Win32.
func oleDropTargetRelease(this uintptr) uintptr {
	defer recoverOleDropCallback()
	if this == 0 {
		return 0
	}
	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	return uintptr(atomic.AddInt32(&target.refCount, -1))
}

//nolint:govet // COM callback receives object/effect/data pointers as uintptr from Win32.
func oleDropTargetDragEnter(this, dataObjPtr, _, _, effectPtr uintptr) uintptr {
	defer recoverOleDropCallback()
	if effectPtr == 0 {
		return hresultToUintptr(win32.S_OK)
	}
	effect := (*uint32)(unsafe.Pointer(effectPtr))
	*effect = uint32(win32.DROPEFFECT_NONE)

	if this == 0 {
		return hresultToUintptr(win32.S_OK)
	}

	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	preview := previewFromDataObject((*win32.IDataObject)(unsafe.Pointer(dataObjPtr)))
	if preview.IsSupported() {
		atomic.StoreUint32(&target.currentEffect, uint32(win32.DROPEFFECT_COPY))
		*effect = uint32(win32.DROPEFFECT_COPY)
	} else {
		atomic.StoreUint32(&target.currentEffect, uint32(win32.DROPEFFECT_NONE))
	}
	if target.onDragStateChanged != nil {
		previewCopy := preview
		go target.onDragStateChanged(previewCopy)
	}
	return hresultToUintptr(win32.S_OK)
}

//nolint:govet // COM callback receives object/effect pointers as uintptr from Win32.
func oleDropTargetDragOver(this, _, _, effectPtr uintptr) uintptr {
	defer recoverOleDropCallback()
	if effectPtr == 0 {
		return hresultToUintptr(win32.S_OK)
	}
	effect := (*uint32)(unsafe.Pointer(effectPtr))
	if this == 0 {
		*effect = uint32(win32.DROPEFFECT_NONE)
		return hresultToUintptr(win32.S_OK)
	}
	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	*effect = atomic.LoadUint32(&target.currentEffect)
	return hresultToUintptr(win32.S_OK)
}

//nolint:govet // COM callback receives object pointer as uintptr from Win32.
func oleDropTargetDragLeave(this uintptr) uintptr {
	defer recoverOleDropCallback()
	if this != 0 {
		target := (*oleTextDropTarget)(unsafe.Pointer(this))
		atomic.StoreUint32(&target.currentEffect, uint32(win32.DROPEFFECT_NONE))
		if target.onDragStateChanged != nil {
			go target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
		}
	}
	return hresultToUintptr(win32.S_OK)
}

//nolint:govet // COM callback receives object/effect/data pointers as uintptr from Win32.
func oleDropTargetDrop(this, dataObjPtr, _, _, effectPtr uintptr) uintptr {
	defer recoverOleDropCallback()
	if this != 0 {
		target := (*oleTextDropTarget)(unsafe.Pointer(this))
		atomic.StoreUint32(&target.currentEffect, uint32(win32.DROPEFFECT_NONE))
		if target.onDragStateChanged != nil {
			go target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
		}
	}
	if effectPtr == 0 {
		return hresultToUintptr(win32.S_OK)
	}
	effect := (*uint32)(unsafe.Pointer(effectPtr))
	*effect = uint32(win32.DROPEFFECT_NONE)

	if this == 0 || dataObjPtr == 0 {
		return hresultToUintptr(win32.E_INVALIDARG)
	}

	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	dataObj := (*win32.IDataObject)(unsafe.Pointer(dataObjPtr))

	// 1. Try file drop first (CF_HDROP)
	if files, ok := extractFilesFromDataObject(dataObj); ok && len(files) > 0 {
		*effect = uint32(win32.DROPEFFECT_COPY)
		if target.onDropFiles != nil {
			filesCopy := make([]string, len(files))
			copy(filesCopy, files)
			// Dispatch asynchronously so IDropTarget::Drop returns immediately
			// without blocking or freezing the OLE drag-and-drop modal loop.
			go target.onDropFiles(filesCopy)
		}
		return hresultToUintptr(win32.S_OK)
	}

	// 2. Try text/URL drop
	if text, ok := extractTextFromDataObject(dataObj); ok && text != "" {
		*effect = uint32(win32.DROPEFFECT_COPY)
		if target.onDropText != nil {
			textCopy := text
			// Dispatch asynchronously so IDropTarget::Drop returns immediately
			// without blocking or freezing the OLE drag-and-drop modal loop.
			go target.onDropText(textCopy)
		}
		return hresultToUintptr(win32.S_OK)
	}

	return hresultToUintptr(win32.S_OK)
}

func hresultToUintptr(hr win32.HRESULT) uintptr {
	return uintptr(uint32(hr))
}

func extractUTF16TextFromDataObject(dataObj *win32.IDataObject, format uint16) (string, bool) {
	if dataObj == nil {
		return "", false
	}
	formatEtc := win32.FORMATETC{
		CfFormat: format,
		DwAspect: uint32(win32.DVASPECT_CONTENT),
		Lindex:   -1,
		Tymed:    uint32(win32.TYMED_HGLOBAL),
	}
	var medium win32.STGMEDIUM
	if dataObj.GetData(&formatEtc, &medium) < 0 {
		return "", false
	}
	defer win32.ReleaseStgMedium(&medium)

	if medium.Tymed != win32.TYMED_HGLOBAL {
		return "", false
	}
	hGlobal := medium.HGlobalVal()
	if hGlobal == 0 {
		return "", false
	}
	ptr, _ := win32.GlobalLock(hGlobal)
	if ptr == nil {
		return "", false
	}
	defer func() {
		_, _ = win32.GlobalUnlock(hGlobal)
	}()

	size, _ := win32.GlobalSize(hGlobal)
	if size < 2 {
		return "", false
	}

	maxChars := int(size / 2)
	u16Slice := unsafe.Slice((*uint16)(ptr), maxChars)
	nullIdx := -1
	for i, ch := range u16Slice {
		if ch == 0 {
			nullIdx = i
			break
		}
	}
	if nullIdx >= 0 {
		u16Slice = u16Slice[:nullIdx]
	}
	text := strings.TrimSpace(syscall.UTF16ToString(u16Slice))
	return text, text != ""
}

func extractANSITextFromDataObject(dataObj *win32.IDataObject, format uint16) (string, bool) {
	if dataObj == nil {
		return "", false
	}
	formatEtc := win32.FORMATETC{
		CfFormat: format,
		DwAspect: uint32(win32.DVASPECT_CONTENT),
		Lindex:   -1,
		Tymed:    uint32(win32.TYMED_HGLOBAL),
	}
	var medium win32.STGMEDIUM
	if dataObj.GetData(&formatEtc, &medium) < 0 {
		return "", false
	}
	defer win32.ReleaseStgMedium(&medium)

	if medium.Tymed != win32.TYMED_HGLOBAL {
		return "", false
	}
	hGlobal := medium.HGlobalVal()
	if hGlobal == 0 {
		return "", false
	}
	ptr, _ := win32.GlobalLock(hGlobal)
	if ptr == nil {
		return "", false
	}
	defer func() {
		_, _ = win32.GlobalUnlock(hGlobal)
	}()

	size, _ := win32.GlobalSize(hGlobal)
	if size == 0 {
		return "", false
	}
	raw := unsafe.Slice((*byte)(ptr), size)
	if len(raw) == 0 {
		return "", false
	}
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	text := strings.TrimSpace(string(raw))
	return text, text != ""
}

func registerClipboardFormatID(name string) uint16 {
	utf16Name, err := syscall.UTF16PtrFromString(name)
	if err != nil || utf16Name == nil {
		return 0
	}
	format, regErr := win32.RegisterClipboardFormat(utf16Name)
	if regErr != win32.WIN32_ERROR(0) || format == 0 {
		return 0
	}
	return uint16(format)
}

func recoverOleDropCallback() {
	if r := recover(); r != nil {
		stack := debug.Stack()
		slog.Error("OLE drop callback panicked", "panic", r, "stack", string(stack))
	}
}
