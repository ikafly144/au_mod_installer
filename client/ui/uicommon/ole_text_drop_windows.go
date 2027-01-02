//go:build windows

package uicommon

import (
	"bytes"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/storage"
	"github.com/zzl/go-win32api/v2/win32"

	"github.com/ikafly144/au_mod_installer/v2/client/internal/fyned2d/win32ext"
)

type oleDropQueue struct {
	mu     sync.Mutex
	items  []func()
	closed bool
	notify chan struct{}
	done   chan struct{}
}

func newOleDropQueue() *oleDropQueue {
	q := &oleDropQueue{
		notify: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	go q.run()
	return q
}

func (q *oleDropQueue) run() {
	defer close(q.done)
	for {
		<-q.notify
		for {
			q.mu.Lock()
			if len(q.items) == 0 {
				closed := q.closed
				q.mu.Unlock()
				if closed {
					return
				}
				break
			}
			fn := q.items[0]
			q.items[0] = nil
			q.items = q.items[1:]
			if len(q.items) == 0 {
				q.items = nil
			}
			q.mu.Unlock()
			if fn != nil {
				fn()
			}
		}
	}
}

func (q *oleDropQueue) Enqueue(fn func()) bool {
	if q == nil || fn == nil {
		return false
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, fn)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
	return true
}

func (q *oleDropQueue) Close() {
	if q == nil {
		return
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		<-q.done
		return
	}
	q.closed = true
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
	<-q.done
}

type oleTextDropTarget struct {
	lpVtbl             *oleTextDropTargetVtbl
	refCount           int32
	hasSupported       uint32
	queue              *oleDropQueue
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

type fyned2dOLEDropHandler struct {
	state *State
}

func (h *fyned2dOLEDropHandler) resolve(payload win32ext.OLEDropPayload) (preview DropPreview, files []string, text string, useFiles bool) {
	if len(payload.Files) > 0 {
		if p := ClassifyDroppedFiles(payload.Files); p.IsSupported() {
			return p, payload.Files, "", true
		}
	}
	if trimmed := strings.TrimSpace(payload.Text); trimmed != "" {
		if p := ClassifyDroppedText(trimmed); p.IsSupported() {
			return p, nil, trimmed, false
		}
	}
	return DropPreview{Kind: DropPreviewNone}, nil, "", false
}

func (h *fyned2dOLEDropHandler) OnDragEnter(payload win32ext.OLEDropPayload, allowed uint32) uint32 {
	preview, _, _, _ := h.resolve(payload)
	chosen := chooseDropEffect(allowed, preview.IsSupported())
	notify := DropPreview{Kind: DropPreviewNone}
	if chosen != win32ext.DropEffectNone {
		notify = preview
	}
	fyne.Do(func() {
		h.state.NotifyDragStateChanged(notify)
	})
	return chosen
}

func (h *fyned2dOLEDropHandler) OnDragLeave() {
	fyne.Do(func() {
		h.state.NotifyDragStateChanged(DropPreview{Kind: DropPreviewNone})
	})
}

func (h *fyned2dOLEDropHandler) OnDrop(payload win32ext.OLEDropPayload, allowed uint32) uint32 {
	preview, files, text, useFiles := h.resolve(payload)
	chosen := chooseDropEffect(allowed, preview.IsSupported())
	var filesCopy []string
	if useFiles && len(files) > 0 {
		filesCopy = append([]string(nil), files...)
	}
	fyne.Do(func() {
		h.state.NotifyDragStateChanged(DropPreview{Kind: DropPreviewNone})
		if chosen == win32ext.DropEffectNone {
			return
		}
		if useFiles {
			h.state.handleOLEDroppedFiles(filesCopy)
			return
		}
		h.state.handleOLEDroppedText(text)
	})
	return chosen
}

func (s *State) enableFyned2dOLETextDrop(oleWin win32ext.OLEDragDropWindow) (func(), error) {
	if err := oleWin.SetOLEDragDropHandler(&fyned2dOLEDropHandler{state: s}); err != nil {
		return nil, err
	}
	cleanup := func() {
		_ = oleWin.SetOLEDragDropHandler(nil)
		s.NotifyDragStateChanged(DropPreview{Kind: DropPreviewNone})
	}
	return cleanup, nil
}

func (s *State) EnableNativeTextDrop() (func(), error) {
	if s.Window == nil {
		return nil, fmt.Errorf("window is nil")
	}

	if oleWin, ok := s.Window.(win32ext.OLEDragDropWindow); ok {
		return s.enableFyned2dOLETextDrop(oleWin)
	}

	hwnd, err := nativeHWNDFromFyneWindow(s.Window)
	if err != nil {
		return nil, fmt.Errorf("failed to get HWND for native text drop: %w", err)
	}

	hr := win32.OleInitialize(nil)
	if hr < 0 {
		return nil, fmt.Errorf("OleInitialize failed: 0x%08X", uint32(hr))
	}

	queue := newOleDropQueue()
	target := &oleTextDropTarget{
		lpVtbl:   &globalOleTextDropTargetVtbl,
		refCount: 1,
		queue:    queue,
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
		queue.Close()
		win32.OleUninitialize()
		return nil, fmt.Errorf("RegisterDragDrop failed: 0x%08X", uint32(hr))
	}

	cleanup := func() {
		_ = target // keep target alive while registered
		_ = win32.RevokeDragDrop(win32.HWND(hwnd))
		queue.Close()
		s.NotifyDragStateChanged(DropPreview{Kind: DropPreviewNone})
		win32.OleUninitialize()
	}
	return cleanup, nil
}

func (s *State) handleOLEDroppedFiles(files []string) {
	slog.Info("Received OLE dropped files", "count", len(files), "files", files)
	if archivePath, preview := ResolveDroppedFiles(files); preview.IsSupported() && archivePath != "" {
		s.NotifySharedArchive(archivePath)
		return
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
	archivePath, uri, preview := ResolveDroppedText(text)
	if !preview.IsSupported() {
		return
	}
	if archivePath != "" {
		s.NotifySharedArchive(archivePath)
		return
	}
	if uri != "" {
		s.NotifySharedURI(uri)
	}
}

func resolveDataObjectDrop(dataObj *win32.IDataObject) (preview DropPreview, files []string, text string, useFiles bool) {
	if dataObj == nil {
		return DropPreview{Kind: DropPreviewNone}, nil, "", false
	}
	if droppedFiles, ok := extractFilesFromDataObject(dataObj); ok && len(droppedFiles) > 0 {
		if p := ClassifyDroppedFiles(droppedFiles); p.IsSupported() {
			return p, droppedFiles, "", true
		}
	}
	if droppedText, ok := extractTextFromDataObject(dataObj); ok && droppedText != "" {
		if p := ClassifyDroppedText(droppedText); p.IsSupported() {
			return p, nil, droppedText, false
		}
	}
	return DropPreview{Kind: DropPreviewNone}, nil, "", false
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
	allowed := *effect
	*effect = uint32(win32.DROPEFFECT_NONE)

	if this == 0 {
		return hresultToUintptr(win32.S_OK)
	}

	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	preview, _, _, _ := resolveDataObjectDrop((*win32.IDataObject)(unsafe.Pointer(dataObjPtr)))
	chosen := chooseDropEffect(allowed, preview.IsSupported())
	*effect = chosen
	if preview.IsSupported() {
		atomic.StoreUint32(&target.hasSupported, 1)
	} else {
		atomic.StoreUint32(&target.hasSupported, 0)
	}
	notifyPreview := DropPreview{Kind: DropPreviewNone}
	if chosen != uint32(win32.DROPEFFECT_NONE) {
		notifyPreview = preview
	}
	if target.onDragStateChanged != nil && target.queue != nil {
		target.queue.Enqueue(func() {
			target.onDragStateChanged(notifyPreview)
		})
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
	allowed := *effect
	if this == 0 {
		*effect = uint32(win32.DROPEFFECT_NONE)
		return hresultToUintptr(win32.S_OK)
	}
	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	*effect = chooseDropEffect(allowed, atomic.LoadUint32(&target.hasSupported) != 0)
	return hresultToUintptr(win32.S_OK)
}

//nolint:govet // COM callback receives object pointer as uintptr from Win32.
func oleDropTargetDragLeave(this uintptr) uintptr {
	defer recoverOleDropCallback()
	if this != 0 {
		target := (*oleTextDropTarget)(unsafe.Pointer(this))
		atomic.StoreUint32(&target.hasSupported, 0)
		if target.onDragStateChanged != nil && target.queue != nil {
			target.queue.Enqueue(func() {
				target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
			})
		}
	}
	return hresultToUintptr(win32.S_OK)
}

//nolint:govet // COM callback receives object/effect/data pointers as uintptr from Win32.
func oleDropTargetDrop(this, dataObjPtr, _, _, effectPtr uintptr) uintptr {
	defer recoverOleDropCallback()
	if this == 0 {
		if effectPtr != 0 {
			*(*uint32)(unsafe.Pointer(effectPtr)) = uint32(win32.DROPEFFECT_NONE)
		}
		return hresultToUintptr(win32.E_INVALIDARG)
	}

	target := (*oleTextDropTarget)(unsafe.Pointer(this))
	atomic.StoreUint32(&target.hasSupported, 0)

	if effectPtr == 0 {
		if target.onDragStateChanged != nil && target.queue != nil {
			target.queue.Enqueue(func() {
				target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
			})
		}
		return hresultToUintptr(win32.S_OK)
	}
	effect := (*uint32)(unsafe.Pointer(effectPtr))
	allowed := *effect
	*effect = uint32(win32.DROPEFFECT_NONE)

	if dataObjPtr == 0 {
		if target.onDragStateChanged != nil && target.queue != nil {
			target.queue.Enqueue(func() {
				target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
			})
		}
		return hresultToUintptr(win32.E_INVALIDARG)
	}

	dataObj := (*win32.IDataObject)(unsafe.Pointer(dataObjPtr))
	preview, files, text, useFiles := resolveDataObjectDrop(dataObj)
	chosen := chooseDropEffect(allowed, preview.IsSupported())
	*effect = chosen

	var filesCopy []string
	var textCopy string
	if chosen != uint32(win32.DROPEFFECT_NONE) {
		if useFiles {
			filesCopy = make([]string, len(files))
			copy(filesCopy, files)
		} else {
			textCopy = text
		}
	}

	if target.queue != nil {
		// Dispatch asynchronously via a FIFO queue so IDropTarget::Drop returns immediately
		// and Hide is always queued before the drop handler (and its confirmation dialogs).
		target.queue.Enqueue(func() {
			if target.onDragStateChanged != nil {
				target.onDragStateChanged(DropPreview{Kind: DropPreviewNone})
			}
			if chosen == uint32(win32.DROPEFFECT_NONE) {
				return
			}
			if useFiles {
				if target.onDropFiles != nil {
					target.onDropFiles(filesCopy)
				}
				return
			}
			if target.onDropText != nil {
				target.onDropText(textCopy)
			}
		})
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
