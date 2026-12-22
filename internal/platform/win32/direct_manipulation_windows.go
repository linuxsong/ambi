//go:build windows

package win32

import (
	"sync"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

// DirectManipulation COM class, interfaces, and vtable indices (from Windows
// directmanipulation.idl).
var (
	clsidDirectManipulationManager = windows.GUID{Data1: 0x54e211b6, Data2: 0x3650, Data3: 0x4f75,
		Data4: [8]byte{0x83, 0x34, 0xfa, 0x35, 0x95, 0x98, 0xe1, 0xc5}}
	iidDirectManipulationManager = windows.GUID{Data1: 0xfbf5d3b4, Data2: 0x70c7, Data3: 0x4163,
		Data4: [8]byte{0x93, 0x22, 0x5a, 0x6f, 0x66, 0x0d, 0x6f, 0xbc}}
	iidDirectManipulationUpdateManager = windows.GUID{Data1: 0xb0ae62fd, Data2: 0xbe34, Data3: 0x46e7,
		Data4: [8]byte{0x9c, 0xaa, 0xd3, 0x61, 0xfa, 0xcb, 0xb9, 0xcc}}
	iidDirectManipulationViewport = windows.GUID{Data1: 0x28b85a3d, Data2: 0x60a0, Data3: 0x48bd,
		Data4: [8]byte{0x9b, 0xa1, 0x5c, 0xe8, 0xd9, 0xea, 0x3a, 0x6d}}
	iidDirectManipulationViewportEventHandler = windows.GUID{Data1: 0x952121da, Data2: 0xd69f, Data3: 0x45f9,
		Data4: [8]byte{0xb0, 0xf9, 0xf2, 0x39, 0x44, 0x32, 0x1a, 0x6d}}
	iidDirectManipulationInteractionEventHandler = windows.GUID{Data1: 0xe43f45b8, Data2: 0x42b4, Data3: 0x403e,
		Data4: [8]byte{0xb1, 0xf2, 0x27, 0x3b, 0x8f, 0x51, 0x08, 0x30}}
)

const (
	dmMgrActivate         = 3
	dmMgrDeactivate       = 4
	dmMgrGetUpdateManager = 7
	dmMgrCreateViewport   = 8

	dmUpdateMgrUpdate = 5

	dmViewportEnable                = 3
	dmViewportDisable               = 4
	dmViewportSetContact            = 5
	dmViewportSetViewportRect       = 12
	dmViewportZoomToRect            = 13
	dmViewportSetViewportOptions    = 19
	dmViewportActivateConfiguration = 22
	dmViewportAddEventHandler       = 25
	dmViewportRemoveEventHandler    = 26
	dmViewportStop                  = 29
	dmViewportAbandon               = 30

	dmContentGetContentTransform = 9
)

type dmTarget interface {
	dmStatusChanged(viewport comObject, current, previous uint32)
	dmContentUpdated(viewport, content comObject)
	dmInteraction(interaction uint32)
}

// dmCOMHandler is the native dual-interface COM object implementing both
// IDirectManipulationViewportEventHandler (primary) and
// IDirectManipulationInteractionEventHandler (embedded sub-interface).
// Neither the object nor its shared vtables hold any Go pointers.
type dmCOMHandler struct {
	vtblViewport    uintptr
	vtblInteraction uintptr
	refs            comRefCount
	slot            int
}

const dmInteractionOffset = unsafe.Offsetof(dmCOMHandler{}.vtblInteraction)

var dmHandlerPool comSlotPool[dmTarget]

// NewCallback trampolines cannot be freed; allocate exactly ten per process.
var dmViewportMethods = [...]uintptr{
	syscall.NewCallback(dmVPQueryInterface),
	syscall.NewCallback(dmVPAddRef),
	syscall.NewCallback(dmVPRelease),
	syscall.NewCallback(dmVPOnStatusChanged),
	syscall.NewCallback(dmVPOnViewportUpdated),
	syscall.NewCallback(dmVPOnContentUpdated),
}

var dmInteractionMethods = [...]uintptr{
	syscall.NewCallback(dmIntQueryInterface),
	syscall.NewCallback(dmIntAddRef),
	syscall.NewCallback(dmIntRelease),
	syscall.NewCallback(dmIntOnInteraction),
}

var nativeDMViewportVtable = sync.OnceValue(func() uintptr {
	ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(dmViewportMethods))
	if ptr != 0 {
		*(*[len(dmViewportMethods)]uintptr)(addrPointer(ptr)) = dmViewportMethods
	}
	return ptr
})

var nativeDMInteractionVtable = sync.OnceValue(func() uintptr {
	ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(dmInteractionMethods))
	if ptr != 0 {
		*(*[len(dmInteractionMethods)]uintptr)(addrPointer(ptr)) = dmInteractionMethods
	}
	return ptr
})

func newDMHandler(target dmTarget) (comObject, error) {
	vpVtbl := nativeDMViewportVtable()
	intVtbl := nativeDMInteractionVtable()
	if vpVtbl == 0 || intVtbl == 0 {
		return 0, hresultError("allocate DirectManipulation handler vtable", hrOutOfMemory)
	}
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(dmCOMHandler{}))
	if this == 0 {
		return 0, hresultError("allocate DirectManipulation handler", hrOutOfMemory)
	}
	slot := dmHandlerPool.alloc(target)
	own := (*dmCOMHandler)(addrPointer(this))
	own.vtblViewport = vpVtbl
	own.vtblInteraction = intVtbl
	own.refs.init()
	own.slot = slot
	return comObject(this), nil
}

// dmDisconnectHandler clears the Go target before releasing our local reference
// so delayed native Releases cannot reach destroyed window state.
func dmDisconnectHandler(handler comObject) {
	if handler == 0 {
		return
	}
	slot := (*dmCOMHandler)(addrPointer(uintptr(handler))).slot
	dmHandlerPool.clear(slot)
}

func dmHandlerFromInteraction(this uintptr) *dmCOMHandler {
	return (*dmCOMHandler)(addrPointer(this - dmInteractionOffset))
}

func dmQueryInterface(own *dmCOMHandler, riid, out uintptr) uintptr {
	if out == 0 {
		return hrPointer
	}
	result := (*uintptr)(addrPointer(out))
	*result = 0
	if riid == 0 || own == nil {
		return hrPointer
	}
	switch *(*windows.GUID)(addrPointer(riid)) {
	case iidIUnknown, iidDirectManipulationViewportEventHandler:
		if own.refs.addRef() == 0 {
			return hrNoInterface
		}
		*result = uintptr(unsafe.Pointer(own))
		return 0
	case iidDirectManipulationInteractionEventHandler:
		if own.refs.addRef() == 0 {
			return hrNoInterface
		}
		*result = uintptr(unsafe.Pointer(&own.vtblInteraction))
		return 0
	default:
		return hrNoInterface
	}
}

func dmAddRef(own *dmCOMHandler) uintptr {
	if own == nil {
		return 0
	}
	return uintptr(own.refs.addRef())
}

func dmRelease(own *dmCOMHandler) uintptr {
	if own == nil {
		return 0
	}
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = dmHandlerPool.takeAndFree(own.slot)
	call(procCoTaskMemFree, uintptr(unsafe.Pointer(own)))
	return 0
}

func dmVPQueryInterface(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if this == 0 {
			return dmQueryInterface(nil, riid, out)
		}
		return dmQueryInterface((*dmCOMHandler)(addrPointer(this)), riid, out)
	})
}

func dmVPAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		return dmAddRef((*dmCOMHandler)(addrPointer(this)))
	})
}

func dmVPRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		return dmRelease((*dmCOMHandler)(addrPointer(this)))
	})
}

func dmVPOnStatusChanged(this, viewport, current, previous uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if this == 0 {
			return 0
		}
		if target := dmHandlerPool.get((*dmCOMHandler)(addrPointer(this)).slot); target != nil {
			target.dmStatusChanged(comObject(viewport), uint32(current), uint32(previous))
		}
		return 0
	})
}

func dmVPOnViewportUpdated(_, _ uintptr) uintptr {
	return guardedHRESULT(func() uintptr { return 0 })
}

func dmVPOnContentUpdated(this, viewport, content uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if this == 0 {
			return 0
		}
		if target := dmHandlerPool.get((*dmCOMHandler)(addrPointer(this)).slot); target != nil {
			target.dmContentUpdated(comObject(viewport), comObject(content))
		}
		return 0
	})
}

func dmIntQueryInterface(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if this == 0 {
			return dmQueryInterface(nil, riid, out)
		}
		return dmQueryInterface(dmHandlerFromInteraction(this), riid, out)
	})
}

func dmIntAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		return dmAddRef(dmHandlerFromInteraction(this))
	})
}

func dmIntRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		return dmRelease(dmHandlerFromInteraction(this))
	})
}

func dmIntOnInteraction(this, _, interaction uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if this == 0 {
			return 0
		}
		if target := dmHandlerPool.get(dmHandlerFromInteraction(this).slot); target != nil {
			target.dmInteraction(uint32(interaction))
		}
		return 0
	})
}

type dmClient struct {
	ready         bool
	inPump        bool
	pendingReset  bool
	pendingFlush  bool
	manager       comObject
	updateManager comObject
	viewport      comObject
	handler       comObject
	cookie        uint32
	vpWidth       int32
	vpHeight      int32
	state         dmState
	queued        []platform.ScrollEvent
}

func (w *window) dmViewportRect() rect {
	vpW := max(w.width, 1)
	vpH := max(w.height, 1)
	w.dm.vpWidth = vpW
	w.dm.vpHeight = vpH
	return rect{right: vpW, bottom: vpH}
}

func (w *window) dmCursorPos() (x, y float32) {
	var pt point
	if call(procGetCursorPos, uintptr(unsafe.Pointer(&pt))) == 0 {
		return 0, 0
	}
	return w.logical(w.clientPoint(pt))
}

func (w *window) dmResetViewportTransform() {
	if w.dm.viewport != 0 {
		dmZoomToRect(w.dm.viewport, 0, 0, float32(max(w.dm.vpWidth, 1)), float32(max(w.dm.vpHeight, 1)), false)
	}
}

func (w *window) scheduleDMEventFlush() {
	if w.dm.pendingFlush || w.closed {
		return
	}
	w.dm.pendingFlush = true
	w.p.Post(func() {
		w.dm.pendingFlush = false
		if w.closed || !w.dm.ready {
			return
		}
		if w.dm.pendingReset {
			w.dm.pendingReset = false
			w.dmResetViewportTransform()
		}
		w.dispatchDMEvents()
	})
}

func (w *window) dmStatusChanged(_ comObject, current, previous uint32) {
	if w.closed || !w.dm.ready {
		return
	}
	x, y := w.dmCursorPos()
	ev, ok, wantReset := w.dm.state.onStatusChanged(current, previous, x, y, w.mods())
	if ok {
		w.dm.queued = append(w.dm.queued, ev)
	}
	if wantReset {
		w.dm.pendingReset = true
	}
	if !w.dm.inPump && (ok || wantReset) {
		w.scheduleDMEventFlush()
	}
}

func (w *window) dmContentUpdated(_, content comObject) {
	if w.closed || !w.dm.ready || content == 0 {
		return
	}
	var transform [6]float32
	if hr := content.call(dmContentGetContentTransform,
		uintptr(unsafe.Pointer(&transform[0])), uintptr(len(transform))); failed(hr) {
		return
	}
	x, y := w.dmCursorPos()
	events, n := w.dm.state.onContentUpdated(transform, x, y, w.mods(), w.scale())
	for i := range n {
		w.dm.queued = append(w.dm.queued, events[i])
	}
	if !w.dm.inPump && n > 0 {
		w.scheduleDMEventFlush()
	}
}

func (w *window) dmInteraction(interaction uint32) {
	if w.closed || !w.dm.ready {
		return
	}
	if w.dm.state.onInteraction(interaction) {
		w.p.armFrame()
	}
}

func (w *window) dispatchDMEvents() {
	var batch [8]platform.ScrollEvent
	for len(w.dm.queued) > 0 && !w.closed {
		n := copy(batch[:], w.dm.queued)
		remain := copy(w.dm.queued, w.dm.queued[n:])
		w.dm.queued = w.dm.queued[:remain]
		for i := range n {
			if w.closed {
				return
			}
			w.p.enterUI()
			w.h.Scroll(batch[i])
			w.p.leaveUI()
		}
	}
}

// initDirectManipulation lazily creates a DirectManipulation manager and dummy
// viewport after the first frame is presented. Any failure falls back silently
// to WM_MOUSEWHEEL / WM_MOUSEHWHEEL.
func (w *window) initDirectManipulation() {
	if w.closed || w.dm.ready || !directManipulationEnabled() {
		return
	}
	if err := procGetPointerType.Find(); err != nil {
		return
	}
	if err := w.p.initCOM(); err != nil || !w.p.comUninitialize {
		return
	}
	var manager comObject
	if hr := uint32(call(procCoCreateInstance,
		uintptr(unsafe.Pointer(&clsidDirectManipulationManager)),
		0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidDirectManipulationManager)),
		uintptr(unsafe.Pointer(&manager)))); failed(hr) || manager == 0 {
		return
	}
	var updateManager comObject
	if hr := manager.call(dmMgrGetUpdateManager,
		uintptr(unsafe.Pointer(&iidDirectManipulationUpdateManager)),
		uintptr(unsafe.Pointer(&updateManager))); failed(hr) || updateManager == 0 {
		manager.release()
		return
	}
	var viewport comObject
	if hr := manager.call(dmMgrCreateViewport, 0, w.hwnd,
		uintptr(unsafe.Pointer(&iidDirectManipulationViewport)),
		uintptr(unsafe.Pointer(&viewport))); failed(hr) || viewport == 0 {
		updateManager.release()
		manager.release()
		return
	}
	cleanupViewport := func() {
		viewport.call(dmViewportAbandon)
		viewport.release()
		updateManager.release()
		manager.call(dmMgrDeactivate, w.hwnd)
		manager.release()
	}
	if hr := viewport.call(dmViewportSetViewportOptions, uintptr(dmViewportOptionManualUpdate)); failed(hr) {
		cleanupViewport()
		return
	}
	if hr := viewport.call(dmViewportActivateConfiguration, uintptr(dmViewportConfig)); failed(hr) {
		cleanupViewport()
		return
	}
	r := w.dmViewportRect()
	if hr := viewport.call(dmViewportSetViewportRect, uintptr(unsafe.Pointer(&r))); failed(hr) {
		cleanupViewport()
		return
	}
	handler, err := newDMHandler(w)
	if err != nil {
		cleanupViewport()
		return
	}
	var cookie uint32
	if hr := viewport.call(dmViewportAddEventHandler, w.hwnd, uintptr(handler), uintptr(unsafe.Pointer(&cookie))); failed(hr) {
		dmDisconnectHandler(handler)
		handler.release()
		cleanupViewport()
		return
	}
	if hr := manager.call(dmMgrActivate, w.hwnd); failed(hr) {
		viewport.call(dmViewportRemoveEventHandler, uintptr(cookie))
		dmDisconnectHandler(handler)
		handler.release()
		cleanupViewport()
		return
	}
	if hr := viewport.call(dmViewportEnable); failed(hr) {
		viewport.call(dmViewportRemoveEventHandler, uintptr(cookie))
		dmDisconnectHandler(handler)
		handler.release()
		cleanupViewport()
		return
	}

	w.dm.ready = true
	w.dm.manager = manager
	w.dm.updateManager = updateManager
	w.dm.viewport = viewport
	w.dm.handler = handler
	w.dm.cookie = cookie
	w.dm.state = newDMState()
	if cap(w.dm.queued) < 8 {
		w.dm.queued = make([]platform.ScrollEvent, 0, 8)
	}
	updateManager.call(dmUpdateMgrUpdate, 0)
}

func (w *window) resizeDirectManipulation() {
	if !w.dm.ready || w.closed || w.minimized || w.dm.viewport == 0 {
		return
	}
	r := w.dmViewportRect()
	w.dm.viewport.call(dmViewportSetViewportRect, uintptr(unsafe.Pointer(&r)))
}

func (w *window) handleDMPointerHitTest(wParam uintptr) {
	if !w.dm.ready || w.closed || w.dm.viewport == 0 {
		return
	}
	pointerID := uint32(wParam & 0xffff)
	var pointerType uint32
	if call(procGetPointerType, uintptr(pointerID), uintptr(unsafe.Pointer(&pointerType))) != 0 && pointerType == ptTouchpad {
		w.dm.viewport.call(dmViewportSetContact, uintptr(pointerID))
	}
}

func (w *window) pumpDirectManipulation() bool {
	if !w.dm.ready || w.closed || !w.dm.state.pumping {
		return false
	}
	w.dm.state.beginPumpTick()
	w.dm.inPump = true
	w.dm.updateManager.call(dmUpdateMgrUpdate, 0)
	if w.dm.pendingReset && w.dm.ready && !w.closed {
		w.dm.pendingReset = false
		w.dmResetViewportTransform()
	}
	w.dm.inPump = false
	stillPumping := w.dm.state.endPumpTick()
	w.dispatchDMEvents()
	return stillPumping && w.dm.ready && !w.closed
}

func (w *window) destroyDirectManipulation() {
	if !w.dm.ready {
		return
	}
	w.dm.ready = false
	w.dm.inPump = false
	w.dm.pendingReset = false
	w.dm.pendingFlush = false
	w.dm.state.pumping = false
	w.dm.queued = nil

	if w.dm.viewport != 0 {
		w.dm.viewport.call(dmViewportStop)
		w.dm.viewport.call(dmViewportDisable)
		if w.dm.cookie != 0 {
			w.dm.viewport.call(dmViewportRemoveEventHandler, uintptr(w.dm.cookie))
			w.dm.cookie = 0
		}
	}
	if w.dm.handler != 0 {
		dmDisconnectHandler(w.dm.handler)
		w.dm.handler.release()
		w.dm.handler = 0
	}
	if w.dm.viewport != 0 {
		w.dm.viewport.call(dmViewportAbandon)
		w.dm.viewport.release()
		w.dm.viewport = 0
	}
	if w.dm.updateManager != 0 {
		w.dm.updateManager.release()
		w.dm.updateManager = 0
	}
	if w.dm.manager != 0 {
		w.dm.manager.call(dmMgrDeactivate, w.hwnd)
		w.dm.manager.release()
		w.dm.manager = 0
	}
}
