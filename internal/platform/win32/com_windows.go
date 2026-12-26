//go:build windows

package win32

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	unknownQueryInterface = 0
	unknownAddRef         = 1
	unknownRelease        = 2

	coinitApartment      = 0x2 // COINIT_APARTMENTTHREADED
	coinitDisableOLE1DDE = 0x4
	clsctxInprocServer   = 0x1

	roInitSingleThreaded = 0
	roInitMultithreaded  = 1

	hrNoInterface   = 0x80004002
	hrPointer       = 0x80004003
	hrOutOfMemory   = 0x8007000e
	rpcEChangedMode = 0x80010106
)

var iidIUnknown = windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var procCoTaskMemAlloc = ole32.NewProc("CoTaskMemAlloc")
var comProcs = []*windows.LazyProc{
	procCoCreateInstance,
	procCoInitializeEx,
	procCoTaskMemAlloc,
	procCoTaskMemFree,
	procCoUninitialize,
}

var (
	combaseOnce               sync.Once
	combase                   *windows.LazyDLL
	procRoInitialize          *windows.LazyProc
	procRoUninitialize        *windows.LazyProc
	procRoGetActFactory       *windows.LazyProc
	procRoActivateInstance    *windows.LazyProc
	procWinCreateString       *windows.LazyProc
	procWinDeleteString       *windows.LazyProc
	procWinGetStringRawBuffer *windows.LazyProc
)

// comObject is a COM interface pointer.
type comObject uintptr

// call calls the method at index method of the object's vtable and
// returns its HRESULT. Pointer arguments are moved to the heap as for the
// package's call: callers like file dialogs run a message loop, which calls Go code.
//
//go:uintptrescapes
func (o comObject) call(method int, args ...uintptr) uint32 {
	if o == 0 {
		return hrPointer
	}
	vtable := *(*uintptr)(addrPointer(uintptr(o)))
	fn := *(*uintptr)(addrPointer(vtable + uintptr(method)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(o)}, args...)...)
	return uint32(r)
}

func (o comObject) release() {
	if o != 0 {
		o.call(unknownRelease)
	}
}

func failed(hr uint32) bool { return int32(hr) < 0 }

func hresultError(what string, hr uint32) error {
	return fmt.Errorf("win32: %s: %w (%#x)", what, syscall.Errno(hr), hr)
}

// initCOM initializes COM/OLE on the UI thread once as a single-threaded
// apartment (preferring OleInitialize for shell dialogs and OLE drag-and-drop,
// falling back to CoInitializeEx when OLE procs are unavailable). A thread
// already initialized as multithreaded keeps that mode, and shutdown does not
// uninitialize it.
func (p *plat) initCOM() error {
	if p.comReady {
		return nil
	}
	if err := procOleInitialize.Find(); err == nil && procOleUninitialize.Find() == nil {
		hr := uint32(call(procOleInitialize, 0))
		switch {
		case hr == rpcEChangedMode:
		case failed(hr):
			return hresultError("OleInitialize", hr)
		default: // S_OK or S_FALSE when already STA: balanced by OleUninitialize
			p.oleReady = true
			p.oleUninitialize = true
			p.comUninitialize = true
		}
		p.comReady = true
		return nil
	}
	if err := findProcs(comProcs); err != nil {
		return err
	}
	hr := uint32(call(procCoInitializeEx, 0, coinitApartment|coinitDisableOLE1DDE))
	switch {
	case hr == rpcEChangedMode:
	case failed(hr):
		return hresultError("CoInitializeEx", hr)
	default: // S_OK, or S_FALSE when already initialized: both are counted
		p.coUninitialize = true
		p.comUninitialize = true
	}
	p.comReady = true
	return nil
}

// staReady reports whether COM was initialized as a single-threaded apartment
// owned by this platform (rejecting threads previously initialized as MTA).
func (p *plat) staReady() bool {
	return p != nil && p.comReady && p.comUninitialize
}

func (p *plat) initOLE() error {
	if err := findProcs(oleProcs); err != nil {
		return err
	}
	if err := p.initCOM(); err != nil {
		return err
	}
	if !p.oleReady {
		return hresultError("OleInitialize", rpcEChangedMode)
	}
	return nil
}

func findWinRTProcs() error {
	combaseOnce.Do(func() {
		combase = windows.NewLazySystemDLL("combase.dll")
		procRoInitialize = combase.NewProc("RoInitialize")
		procRoUninitialize = combase.NewProc("RoUninitialize")
		procRoGetActFactory = combase.NewProc("RoGetActivationFactory")
		procRoActivateInstance = combase.NewProc("RoActivateInstance")
		procWinCreateString = combase.NewProc("WindowsCreateString")
		procWinDeleteString = combase.NewProc("WindowsDeleteString")
		procWinGetStringRawBuffer = combase.NewProc("WindowsGetStringRawBuffer")
	})
	if err := combase.Load(); err != nil {
		return err
	}
	return findProcs([]*windows.LazyProc{
		procRoInitialize,
		procRoUninitialize,
		procRoGetActFactory,
		procRoActivateInstance,
		procWinCreateString,
		procWinDeleteString,
		procWinGetStringRawBuffer,
	})
}

// acquireWinRTThread pins the current goroutine to an OS thread and initializes
// WinRT for worker goroutines without a window message loop. Call the returned
// release function after releasing all WinRT objects acquired on the thread.
func acquireWinRTThread() (func(), error) {
	if err := findWinRTProcs(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	hr := uint32(call(procRoInitialize, roInitMultithreaded))
	if hr == rpcEChangedMode {
		// Reuse an externally initialized STA only if WinRT accepts it.
		hr = uint32(call(procRoInitialize, roInitSingleThreaded))
	}
	if failed(hr) {
		runtime.UnlockOSThread()
		return nil, hresultError("RoInitialize", hr)
	}
	return func() {
		call(procRoUninitialize)
		runtime.UnlockOSThread()
	}, nil
}

func newHString(s string) (uintptr, error) {
	u := windows.StringToUTF16(s)
	var h uintptr
	r := 0
	if len(u) > 0 {
		r = len(u) - 1
	}
	hr := uint32(call(procWinCreateString, uintptr(unsafe.Pointer(&u[0])), uintptr(r), uintptr(unsafe.Pointer(&h))))
	if failed(hr) {
		return 0, hresultError("WindowsCreateString", hr)
	}
	return h, nil
}

func freeHString(h uintptr) {
	if h != 0 && procWinDeleteString != nil {
		call(procWinDeleteString, h)
	}
}

func hstringToString(h uintptr) string {
	if h == 0 || procWinGetStringRawBuffer == nil {
		return ""
	}
	var length uint32
	ptr := call(procWinGetStringRawBuffer, h, uintptr(unsafe.Pointer(&length)))
	if ptr == 0 || length == 0 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(addrPointer(ptr)), length))
}

func roActivateInstance(className string) (comObject, error) {
	hs, err := newHString(className)
	if err != nil {
		return 0, err
	}
	defer freeHString(hs)
	var obj comObject
	hr := uint32(call(procRoActivateInstance, hs, uintptr(unsafe.Pointer(&obj))))
	if failed(hr) {
		return 0, hresultError("RoActivateInstance("+className+")", hr)
	}
	return obj, nil
}

func roGetActivationFactory(className string, iid *windows.GUID) (comObject, error) {
	hs, err := newHString(className)
	if err != nil {
		return 0, err
	}
	defer freeHString(hs)
	var factory comObject
	hr := uint32(call(procRoGetActFactory, hs, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&factory))))
	if failed(hr) {
		return 0, hresultError("RoGetActivationFactory("+className+")", hr)
	}
	return factory, nil
}

// comHandler is the native representation of a COM callback object exposing
// IUnknown and an interface with a single Invoke(this, a, b) method.
// Neither the object nor its vtable, both allocated by COM, holds a Go pointer.
type comHandler struct {
	vtable uintptr
	refs   comRefCount
	iid    windows.GUID
	slot   int
}

type comInvoke func(a, b uintptr) uint32

var comHandlerPool comSlotPool[comInvoke]

// NewCallback trampolines cannot be freed. Create exactly four per process.
var comHandlerMethods = [...]uintptr{
	syscall.NewCallback(comHandlerQueryInterface),
	syscall.NewCallback(comHandlerAddRef),
	syscall.NewCallback(comHandlerRelease),
	syscall.NewCallback(comHandlerInvoke),
}

var nativeCOMHandlerVtable = sync.OnceValue(func() uintptr {
	ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(comHandlerMethods))
	if ptr != 0 {
		*(*[len(comHandlerMethods)]uintptr)(addrPointer(ptr)) = comHandlerMethods
	}
	return ptr
})

func newCOMHandler(iid windows.GUID, invoke comInvoke) (comObject, error) {
	vtable := nativeCOMHandlerVtable()
	if vtable == 0 {
		return 0, hresultError("allocate COM handler vtable", hrOutOfMemory)
	}
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(comHandler{}))
	if this == 0 {
		return 0, hresultError("allocate COM handler", hrOutOfMemory)
	}
	slot := comHandlerPool.alloc(invoke)
	own := (*comHandler)(addrPointer(this))
	own.vtable = vtable
	own.refs.init()
	own.iid = iid
	own.slot = slot
	return comObject(this), nil
}

func comHandlerQueryInterface(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if out == 0 {
			return hrPointer
		}
		result := (*uintptr)(addrPointer(out))
		*result = 0
		if riid == 0 || this == 0 {
			return hrPointer
		}
		own := (*comHandler)(addrPointer(this))
		if iid := *(*windows.GUID)(addrPointer(riid)); iid != iidIUnknown && iid != own.iid {
			return hrNoInterface
		}
		if own.refs.addRef() == 0 {
			return hrNoInterface
		}
		*result = this
		return 0
	})
}

func comHandlerAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		own := (*comHandler)(addrPointer(this))
		return uintptr(own.refs.addRef())
	})
}

func comHandlerRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		if this == 0 {
			return 0
		}
		own := (*comHandler)(addrPointer(this))
		rem, freed := own.refs.release()
		if !freed {
			return uintptr(rem)
		}
		_, _ = comHandlerPool.takeAndFree(own.slot)
		call(procCoTaskMemFree, this)
		return 0
	})
}

func comHandlerInvoke(this, a, b uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if this == 0 {
			return 0
		}
		if invoke := comHandlerPool.get((*comHandler)(addrPointer(this)).slot); invoke != nil {
			return uintptr(invoke(a, b))
		}
		return 0
	})
}

// disconnectCOMHandler drops its Go closure while the native caller still
// owns the object. The caller must hold a reference when disconnecting.
func disconnectCOMHandler(handler comObject) {
	if handler == 0 {
		return
	}
	slot := (*comHandler)(addrPointer(uintptr(handler))).slot
	comHandlerPool.clear(slot)
}

func (o comObject) query(iid *windows.GUID) comObject {
	result, err := o.queryInterface(iid)
	if err != nil {
		return 0
	}
	return result
}

func (o comObject) queryInterface(iid *windows.GUID) (comObject, error) {
	var result comObject
	if hr := o.call(unknownQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&result))); failed(hr) {
		return 0, hresultError("QueryInterface", hr)
	}
	return result, nil
}

func (o comObject) interfaceAt(method int) (comObject, uint32) {
	var result comObject
	hr := o.call(method, uintptr(unsafe.Pointer(&result)))
	return result, hr
}

func webUint(o comObject, method int) (uint32, bool) {
	var value uint32
	hr := o.call(method, uintptr(unsafe.Pointer(&value)))
	return value, !failed(hr)
}
