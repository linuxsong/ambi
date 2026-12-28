//go:build windows

package win32

import (
	"sync"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	cfHDrop         = 15
	dvaspectContent = 1
	tymedHGlobal    = 1

	dataObjectGetData      = 3
	dataObjectQueryGetData = 5

	dropTargetHelperDragEnter = 3
	dropTargetHelperDragLeave = 4
	dropTargetHelperDragOver  = 5
	dropTargetHelperDrop      = 6
)

var (
	iidDropTarget = windows.GUID{
		Data1: 0x00000122, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	clsidDragDropHelper = windows.GUID{
		Data1: 0x4657278a, Data2: 0x411b, Data3: 0x11d2,
		Data4: [8]byte{0x83, 0x9a, 0x00, 0xc0, 0x4f, 0xd9, 0x18, 0xd0},
	}
	iidDropTargetHelper = windows.GUID{
		Data1: 0x4657278b, Data2: 0x411b, Data3: 0x11d2,
		Data4: [8]byte{0x83, 0x9a, 0x00, 0xc0, 0x4f, 0xd9, 0x18, 0xd0},
	}
)

type formatETC struct {
	cfFormat uint16
	ptd      uintptr
	dwAspect uint32
	lindex   int32
	tymed    uint32
}

type stgMedium struct {
	tymed          uint32
	hGlobal        uintptr
	pUnkForRelease uintptr
}

// dropTargetCOM is allocated with CoTaskMemAlloc so OLE's IDropTarget pointer
// stays pinned off the Go heap.
type dropTargetCOM struct {
	vtable uintptr
	refs   comRefCount
	slot   int
}

type dropTargetState struct {
	w       *window
	obj     comObject
	helper  comObject
	slot    int
	active  bool
	formats platform.ClipboardFormat
}

var dropTargetPool comSlotPool[*dropTargetState]

// NewCallback trampolines cannot be freed; allocate IDropTarget's 7-entry
// vtable once per process on the COM heap.
var dropTargetMethods = [7]uintptr{
	syscall.NewCallback(dropTargetQueryInterface),
	syscall.NewCallback(dropTargetAddRef),
	syscall.NewCallback(dropTargetRelease),
	syscall.NewCallback(dropTargetDragEnter),
	syscall.NewCallback(dropTargetDragOver),
	syscall.NewCallback(dropTargetDragLeave),
	syscall.NewCallback(dropTargetDrop),
}

var nativeDropTargetVtable = sync.OnceValue(func() uintptr {
	if err := procCoTaskMemAlloc.Find(); err != nil {
		return 0
	}
	ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(dropTargetMethods))
	if ptr != 0 {
		*(*[len(dropTargetMethods)]uintptr)(addrPointer(ptr)) = dropTargetMethods
	}
	return ptr
})

func newDropTarget(w *window) (*dropTargetState, error) {
	vtable := nativeDropTargetVtable()
	if vtable == 0 {
		return nil, hresultError("allocate IDropTarget vtable", hrOutOfMemory)
	}
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(dropTargetCOM{}))
	if this == 0 {
		return nil, hresultError("allocate IDropTarget", hrOutOfMemory)
	}
	st := &dropTargetState{w: w, obj: comObject(this)}
	slot := dropTargetPool.alloc(st)
	st.slot = slot
	own := (*dropTargetCOM)(addrPointer(this))
	own.vtable = vtable
	own.refs.init()
	own.slot = slot

	// Best-effort shell drag image preview helper; failure leaves drag-drop intact.
	if procCoCreateInstance.Find() == nil {
		var helper comObject
		if hr := uint32(call(procCoCreateInstance,
			uintptr(unsafe.Pointer(&clsidDragDropHelper)), 0, clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidDropTargetHelper)), uintptr(unsafe.Pointer(&helper)))); !failed(hr) {
			st.helper = helper
		}
	}
	return st, nil
}

func dropTargetAt(this uintptr) *dropTargetState {
	if this == 0 {
		return nil
	}
	return dropTargetPool.get((*dropTargetCOM)(addrPointer(this)).slot)
}

func dropTargetQueryInterface(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if out == 0 {
			return hrPointer
		}
		result := (*uintptr)(addrPointer(out))
		*result = 0
		if riid == 0 || this == 0 {
			return hrPointer
		}
		if iid := *(*windows.GUID)(addrPointer(riid)); iid != iidIUnknown && iid != iidDropTarget {
			return hrNoInterface
		}
		own := (*dropTargetCOM)(addrPointer(this))
		if own.refs.addRef() == 0 {
			return hrNoInterface
		}
		*result = this
		return 0
	})
}

func dropTargetAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		own := (*dropTargetCOM)(addrPointer(this))
		return uintptr(own.refs.addRef())
	})
}

func dropTargetRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		own := (*dropTargetCOM)(addrPointer(this))
		rem, freed := own.refs.release()
		if !freed {
			return uintptr(rem)
		}
		if st, ok := dropTargetPool.takeAndFree(own.slot); ok && st != nil {
			if st.helper != 0 {
				st.helper.release()
				st.helper = 0
			}
			st.w = nil
			st.obj = 0
		}
		call(procCoTaskMemFree, this)
		return 0
	})
}

func dropTargetDragLeave(this uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if st := dropTargetAt(this); st != nil {
			st.leave()
		}
		return 0
	})
}

func dispatchExternalDrag(p *plat, w *window, eh platform.ExternalDragHandler, ev platform.ExternalDragEvent) platform.DragOperation {
	p.enterUI()
	defer p.leaveUI()
	return eh.ExternalDrag(w, ev)
}

func (st *dropTargetState) dragEnter(pDataObj uintptr, screenPt point, pdwEffect uintptr) uintptr {
	if pdwEffect == 0 {
		return hrPointer
	}
	effPtr := (*uint32)(addrPointer(pdwEffect))
	allowed := winDropEffectsToPlatform(*effPtr)
	if st == nil || st.w == nil || st.w.closed {
		*effPtr = dropEffectNone
		return 0
	}
	formats := queryDataObjectFormats(comObject(pDataObj))
	if st.w == nil || st.w.closed {
		st.active = false
		st.formats = 0
		*effPtr = dropEffectNone
		return 0
	}
	st.formats = formats
	st.active = true

	var effect uint32
	if eh, ok := st.w.h.(platform.ExternalDragHandler); ok {
		x, y := st.w.logical(st.w.clientPoint(screenPt))
		op := dispatchExternalDrag(st.w.p, st.w, eh, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          x,
			Y:          y,
			Formats:    formats,
			Allowed:    allowed,
			AllowedSet: true,
		})
		if formats&platform.ClipboardFiles != 0 && formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardURLs|platform.ClipboardCustom) == 0 {
			effect = platformFileDragOperationToWinEffect(op, allowed)
		} else {
			effect = platformDragOperationToWinEffect(op, allowed)
		}
	}
	*effPtr = effect
	if st.helper != 0 && st.w != nil && !st.w.closed {
		st.helper.call(dropTargetHelperDragEnter, st.w.hwnd, pDataObj, uintptr(unsafe.Pointer(&screenPt)), uintptr(effect))
	}
	return 0
}

func (st *dropTargetState) dragOver(screenPt point, pdwEffect uintptr) uintptr {
	if pdwEffect == 0 {
		return hrPointer
	}
	effPtr := (*uint32)(addrPointer(pdwEffect))
	allowed := winDropEffectsToPlatform(*effPtr)
	if st == nil || st.w == nil || st.w.closed {
		*effPtr = dropEffectNone
		return 0
	}
	st.active = true
	var effect uint32
	if eh, ok := st.w.h.(platform.ExternalDragHandler); ok {
		x, y := st.w.logical(st.w.clientPoint(screenPt))
		op := dispatchExternalDrag(st.w.p, st.w, eh, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          x,
			Y:          y,
			Formats:    st.formats,
			Allowed:    allowed,
			AllowedSet: true,
		})
		if st.formats&platform.ClipboardFiles != 0 && st.formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardURLs|platform.ClipboardCustom) == 0 {
			effect = platformFileDragOperationToWinEffect(op, allowed)
		} else {
			effect = platformDragOperationToWinEffect(op, allowed)
		}
	}
	*effPtr = effect
	if st.helper != 0 && st.w != nil && !st.w.closed {
		st.helper.call(dropTargetHelperDragOver, uintptr(unsafe.Pointer(&screenPt)), uintptr(effect))
	}
	return 0
}

func (st *dropTargetState) leave() {
	st.leaveWithClosed(false)
}

func (st *dropTargetState) leaveForClose() {
	st.leaveWithClosed(true)
}

func (st *dropTargetState) leaveWithClosed(closing bool) {
	if st == nil {
		return
	}
	wasActive := st.active
	st.active = false
	st.formats = 0
	if wasActive && st.w != nil && (closing || !st.w.closed) {
		if eh, ok := st.w.h.(platform.ExternalDragHandler); ok {
			dispatchExternalDrag(st.w.p, st.w, eh, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		}
	}
	if st.helper != 0 {
		st.helper.call(dropTargetHelperDragLeave)
	}
}

func (st *dropTargetState) drop(pDataObj uintptr, screenPt point, pdwEffect uintptr) uintptr {
	if pdwEffect == 0 {
		return hrPointer
	}
	effPtr := (*uint32)(addrPointer(pdwEffect))
	allowed := winDropEffectsToPlatform(*effPtr)
	if st == nil || st.w == nil || st.w.closed {
		*effPtr = dropEffectNone
		return 0
	}
	formats := queryDataObjectFormats(comObject(pDataObj))
	if st.w == nil || st.w.closed {
		st.active = false
		st.formats = 0
		*effPtr = dropEffectNone
		return 0
	}

	data, err := readDataObject(comObject(pDataObj), formats)
	if st.w == nil || st.w.closed {
		st.active = false
		st.formats = 0
		*effPtr = dropEffectNone
		return 0
	}
	if err != nil {
		st.leave()
		*effPtr = dropEffectNone
		return 0
	}
	st.active = false
	st.formats = 0

	var effect uint32
	if eh, ok := st.w.h.(platform.ExternalDragHandler); ok {
		x, y := st.w.logical(st.w.clientPoint(screenPt))
		op := dispatchExternalDrag(st.w.p, st.w, eh, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragDrop,
			X:          x,
			Y:          y,
			Formats:    formats,
			Allowed:    allowed,
			AllowedSet: true,
			Data:       data,
		})
		hasNonFile := data.HasText || data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.URLs) > 0 || len(data.Custom) > 0 || len(data.Files) == 0
		if !hasNonFile && len(data.Files) > 0 {
			effect = platformFileDragOperationToWinEffect(op, allowed)
		} else {
			effect = platformDragOperationToWinEffect(op, allowed)
		}
	}
	*effPtr = effect
	if st.helper != 0 && st.w != nil && !st.w.closed {
		st.helper.call(dropTargetHelperDrop, pDataObj, uintptr(unsafe.Pointer(&screenPt)), uintptr(effect))
	}
	return 0
}

func (w *window) registerDropTarget() {
	if w.hwnd == 0 || w.drop != nil {
		return
	}
	if err := w.p.initOLE(); err != nil {
		// MTA threads (e.g. TestGUIWebViewRejectsMTA) cannot register OLE
		// drop targets; skip gracefully without failing window creation.
		return
	}
	st, err := newDropTarget(w)
	if err != nil {
		return
	}
	hr := uint32(call(procRegisterDragDrop, w.hwnd, uintptr(st.obj)))
	if failed(hr) {
		st.obj.release()
		return
	}
	w.drop = st
}

func (w *window) leaveExternalDrag() {
	if w.drop != nil {
		w.drop.leave()
	}
}

func (w *window) leaveExternalDragOnClose() {
	if w.drop != nil {
		w.drop.leaveForClose()
	}
}

// revokeDropTarget revokes OLE drag registration before DestroyWindow; OLE docs
// require RevokeDragDrop prior to destroying the HWND.
func (w *window) revokeDropTarget() {
	st := w.drop
	if st == nil {
		return
	}
	w.drop = nil
	st.active = false
	st.formats = 0
	st.w = nil
	if w.hwnd != 0 {
		call(procRevokeDragDrop, w.hwnd)
	}
	st.obj.release()
}
