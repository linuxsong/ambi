//go:build windows

package win32

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appModelErrorNoPackage   = 15700
	errInsufficientBufferWin = 122
	winrtTaskQueueCap        = 64
	maxShortcutScanFiles     = 512
	vtBSTR                   = 8
	vtLPWSTR                 = 31
)

var (
	procShellExecuteW             = shell32.NewProc("ShellExecuteW")
	procGetCurrentPackageFullName = kernel32.NewProc("GetCurrentPackageFullName")
	procPropVariantClear          = ole32.NewProc("PropVariantClear")

	iidIAgileObject = windows.GUID{Data1: 0x94ea2b94, Data2: 0xe9cc, Data3: 0x49e0,
		Data4: [8]byte{0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}}
	iidXmlDocumentIO = windows.GUID{Data1: 0x6cd0e74e, Data2: 0xee65, Data3: 0x4489,
		Data4: [8]byte{0x9e, 0xbf, 0xca, 0x43, 0xe8, 0x7b, 0xa6, 0x37}}
	iidToastManagerStatics = windows.GUID{Data1: 0x50ac103f, Data2: 0xd235, Data3: 0x4598,
		Data4: [8]byte{0xbb, 0xef, 0x98, 0xfe, 0x4d, 0x1a, 0x3a, 0xd4}}
	iidToastManagerStatics2 = windows.GUID{Data1: 0x7ab93c52, Data2: 0x0e48, Data3: 0x4750,
		Data4: [8]byte{0xba, 0x9d, 0x1a, 0x41, 0x13, 0x98, 0x18, 0x47}}
	iidToastNotificationHistory = windows.GUID{Data1: 0x5caddc63, Data2: 0x01d3, Data3: 0x4c97,
		Data4: [8]byte{0x98, 0x6f, 0x05, 0x33, 0x48, 0x3f, 0xee, 0x14}}
	iidToastNotificationFactory = windows.GUID{Data1: 0x04124b20, Data2: 0x82c6, Data3: 0x4229,
		Data4: [8]byte{0xb1, 0x09, 0xfd, 0x9e, 0xd4, 0x66, 0x2b, 0x53}}
	iidToastNotification2 = windows.GUID{Data1: 0x9dfb9fd1, Data2: 0x143a, Data3: 0x490e,
		Data4: [8]byte{0x90, 0xbf, 0xb9, 0xfb, 0xa7, 0x13, 0x2d, 0xe7}}
	iidToastActivatedEventArgs = windows.GUID{Data1: 0xe3bf92f3, Data2: 0xc197, Data3: 0x436f,
		Data4: [8]byte{0x82, 0x65, 0x06, 0x25, 0x82, 0x4f, 0x8d, 0xac}}
	iidToastActivatedEventArgs2 = windows.GUID{Data1: 0xab7da512, Data2: 0xcc61, Data3: 0x568e,
		Data4: [8]byte{0x81, 0xbe, 0x30, 0x4a, 0xc3, 0x10, 0x38, 0xfa}}
	iidToastDismissedEventArgs = windows.GUID{Data1: 0x3f89d935, Data2: 0xd9cb, Data3: 0x4538,
		Data4: [8]byte{0xa0, 0xf0, 0xff, 0xe7, 0x65, 0x99, 0x38, 0xf8}}
	iidToastActivatedHandler = windows.GUID{Data1: 0xab54de2d, Data2: 0x97d9, Data3: 0x5528,
		Data4: [8]byte{0xb6, 0xad, 0x10, 0x5a, 0xfe, 0x15, 0x65, 0x30}}
	iidToastDismissedHandler = windows.GUID{Data1: 0x61c2402f, Data2: 0x0ed0, Data3: 0x5a18,
		Data4: [8]byte{0xab, 0x69, 0x59, 0xf4, 0xaa, 0x99, 0xa3, 0x68}}
	iidWinRTMapHStringInspectable = windows.GUID{Data1: 0x1b0d3570, Data2: 0x0877, Data3: 0x5ec2,
		Data4: [8]byte{0x8a, 0x2c, 0x3b, 0x95, 0x39, 0x50, 0x6a, 0xca}}
	iidWinRTIterablePair = windows.GUID{Data1: 0xfe2f3d47, Data2: 0x5d47, Data3: 0x5499,
		Data4: [8]byte{0x83, 0x74, 0x43, 0x0c, 0x7c, 0xda, 0x02, 0x04}}
	iidWinRTKeyValuePair = windows.GUID{Data1: 0x09335560, Data2: 0x6c6b, Data3: 0x5a26,
		Data4: [8]byte{0x93, 0x48, 0x97, 0xb7, 0x81, 0x13, 0x2b, 0x20}}
	iidPropertyValue = windows.GUID{Data1: 0x4bd682dd, Data2: 0x7554, Data3: 0x40e9,
		Data4: [8]byte{0x9a, 0x9b, 0x82, 0x65, 0x4e, 0xde, 0x7e, 0x62}}

	clsidShellLink = windows.GUID{Data1: 0x00021401, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidShellLinkW = windows.GUID{Data1: 0x000214f9, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidPersistFile = windows.GUID{Data1: 0x0000010b, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidPropertyStore = windows.GUID{Data1: 0x886d8eeb, Data2: 0x8cf2, Data3: 0x4446,
		Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}
	pkeyAppUserModelID = winPropertyKey{
		fmtid: windows.GUID{Data1: 0x9f4c2855, Data2: 0x9f79, Data3: 0x4b39,
			Data4: [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}},
		pid: 5,
	}
)

type winPropertyKey struct {
	fmtid windows.GUID
	pid   uint32
}

type winPropVariant struct {
	vt         uint16
	wReserved1 uint16
	wReserved2 uint16
	wReserved3 uint16
	val        uintptr
	pad        uintptr
}

type winNotifyState struct {
	handlerMu         sync.RWMutex
	activationHandler func(platform.ActivationPayload)

	aumidMu       sync.Mutex
	identityAUMID string
	shortcutCache map[string]bool

	workerMu    sync.Mutex
	workerErr   error // terminal error, published before workerStop closes
	workerPosts sync.WaitGroup
	workerCh    chan winRTTask
	workerStop  chan struct{}
	workerDone  chan struct{}

	// Owned exclusively by the dedicated WinRT MTA worker thread.
	tracker *toastTracker
}

func (s *winNotifyState) invalidateAUMIDCache(aumid string) {
	s.aumidMu.Lock()
	s.identityAUMID = aumid
	s.shortcutCache = nil
	s.aumidMu.Unlock()
}

func (p *plat) getTracker() *toastTracker {
	if p.notify.tracker == nil {
		p.notify.tracker = newToastTracker(maxActiveWinToasts)
	}
	return p.notify.tracker
}

func ensureWinRTProcs() error {
	return findWinRTProcs()
}

// --- Thread-safe, free-threaded (IAgileObject) COM event handler for WinRT ---

type winrtHandler struct {
	vtable uintptr
	refs   uint32
	iid    windows.GUID
	slot   uint32
}

var (
	winrtHandlerMu    sync.Mutex
	winrtHandlerSlots []func(sender, args uintptr)
	winrtHandlerFree  []uint32

	winrtHandlerMethods = [...]uintptr{
		syscall.NewCallback(winrtHandlerQueryInterface),
		syscall.NewCallback(winrtHandlerAddRef),
		syscall.NewCallback(winrtHandlerRelease),
		syscall.NewCallback(winrtHandlerInvoke),
	}

	nativeWinRTHandlerVtable = sync.OnceValue(func() uintptr {
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(winrtHandlerMethods))
		if ptr != 0 {
			*(*[len(winrtHandlerMethods)]uintptr)(addrPointer(ptr)) = winrtHandlerMethods
		}
		return ptr
	})
)

func newWinRTHandler(iid windows.GUID, fn func(sender, args uintptr)) (uintptr, error) {
	vtable := nativeWinRTHandlerVtable()
	if vtable == 0 {
		return 0, hresultError("allocate WinRT handler vtable", hrOutOfMemory)
	}
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(winrtHandler{}))
	if this == 0 {
		return 0, hresultError("allocate WinRT handler", hrOutOfMemory)
	}
	winrtHandlerMu.Lock()
	var slot uint32
	if n := len(winrtHandlerFree); n > 0 {
		slot = winrtHandlerFree[n-1]
		winrtHandlerFree = winrtHandlerFree[:n-1]
		winrtHandlerSlots[slot] = fn
	} else {
		slot = uint32(len(winrtHandlerSlots))
		winrtHandlerSlots = append(winrtHandlerSlots, fn)
	}
	winrtHandlerMu.Unlock()

	*(*winrtHandler)(addrPointer(this)) = winrtHandler{
		vtable: vtable,
		refs:   1,
		iid:    iid,
		slot:   slot,
	}
	return this, nil
}

func disconnectWinRTHandler(this uintptr) {
	if this == 0 {
		return
	}
	own := (*winrtHandler)(addrPointer(this))
	winrtHandlerMu.Lock()
	if int(own.slot) < len(winrtHandlerSlots) {
		winrtHandlerSlots[own.slot] = nil
	}
	winrtHandlerMu.Unlock()
}

func winrtHandlerQueryInterface(this, riid, out uintptr) uintptr {
	if out == 0 {
		return hrPointer
	}
	result := (*uintptr)(addrPointer(out))
	*result = 0
	if riid == 0 {
		return hrPointer
	}
	own := (*winrtHandler)(addrPointer(this))
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != iidIAgileObject && iid != own.iid {
		return hrNoInterface
	}
	atomic.AddUint32(&own.refs, 1)
	*result = this
	return 0
}

func winrtHandlerAddRef(this uintptr) uintptr {
	own := (*winrtHandler)(addrPointer(this))
	return uintptr(atomic.AddUint32(&own.refs, 1))
}

func winrtHandlerRelease(this uintptr) uintptr {
	own := (*winrtHandler)(addrPointer(this))
	n := atomic.AddUint32(&own.refs, ^uint32(0))
	if n != 0 {
		return uintptr(n)
	}
	slot := own.slot
	winrtHandlerMu.Lock()
	if int(slot) < len(winrtHandlerSlots) {
		winrtHandlerSlots[slot] = nil
		winrtHandlerFree = append(winrtHandlerFree, slot)
	}
	winrtHandlerMu.Unlock()
	call(procCoTaskMemFree, this)
	return 0
}

func winrtHandlerInvoke(this, sender, args uintptr) uintptr {
	own := (*winrtHandler)(addrPointer(this))
	winrtHandlerMu.Lock()
	var fn func(sender, args uintptr)
	if int(own.slot) < len(winrtHandlerSlots) {
		fn = winrtHandlerSlots[own.slot]
	}
	winrtHandlerMu.Unlock()
	if fn != nil {
		fn(sender, args)
	}
	return 0
}

// --- COM helpers (WinRT HSTRING & Ro* live in com_windows.go) ---

// comCall invokes a COM interface vtable method and returns its HRESULT.
// Pointer arguments passed as uintptr must stay alive across potential Go
// stack growth during syscalls and WinRT callbacks.
//
//go:uintptrescapes
func comCall(obj uintptr, method int, args ...uintptr) uint32 {
	vtable := *(*uintptr)(addrPointer(obj))
	fn := *(*uintptr)(addrPointer(vtable + uintptr(method)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return uint32(r)
}

func comRelease(obj uintptr) {
	if obj != 0 {
		_ = comCall(obj, 2)
	}
}

func comQueryInterface(obj uintptr, iid *windows.GUID) (uintptr, error) {
	var out uintptr
	hr := comCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 {
		return 0, hresultError("QueryInterface", hr)
	}
	return out, nil
}

// --- Dedicated WinRT MTA Worker Thread ---

type winRTTask struct {
	ctx  context.Context
	run  func()
	fail func(error)
}

func (task winRTTask) dispatch(err error) {
	if task.ctx.Err() != nil {
		err = platform.ErrCanceled
	}
	if err == nil {
		task.run()
	} else if task.fail != nil {
		task.fail(err)
	}
}

// The queue can accept work during initialization. Only a successfully
// initialized worker may dispatch tasks to their native entry points.
func (p *plat) startWinRTWorkerLocked(acquire func() (func(), error)) {
	s := &p.notify
	s.workerCh = make(chan winRTTask, winrtTaskQueueCap)
	s.workerStop = make(chan struct{})
	s.workerDone = make(chan struct{})
	go p.runWinRTWorker(acquire)
}

func (p *plat) runWinRTWorker(acquire func() (func(), error)) {
	s := &p.notify
	defer close(s.workerDone)
	release, err := acquire()
	if err != nil {
		p.closeWinRTQueue(err)
	} else {
		defer release()
		defer p.releaseAllTrackedToasts()
		for err == nil {
			select {
			case task := <-s.workerCh:
				task.dispatch(nil)
			case <-s.workerStop:
				err = s.workerErr
			}
		}
	}

	// A sender admitted before closure can still win its send against stop.
	// Join those senders before rejecting every remaining queued task.
	s.workerPosts.Wait()
	close(s.workerCh)
	for task := range s.workerCh {
		task.dispatch(err)
	}
}

func (p *plat) postWinRT(ctx context.Context, run func(), fail func(error)) {
	if ctx == nil {
		ctx = context.Background()
	}
	task := winRTTask{ctx: ctx, run: run, fail: fail}
	if ctx.Err() != nil {
		task.dispatch(platform.ErrCanceled)
		return
	}
	s := &p.notify
	s.workerMu.Lock()
	if err := s.workerErr; err != nil {
		s.workerMu.Unlock()
		task.dispatch(err)
		return
	}
	if s.workerCh == nil {
		p.startWinRTWorkerLocked(acquireWinRTThread)
	}
	s.workerPosts.Add(1)
	s.workerMu.Unlock()
	var err error
	select {
	case s.workerCh <- task:
	case <-s.workerStop:
		err = s.workerErr
	case <-ctx.Done():
		err = platform.ErrCanceled
	}
	s.workerPosts.Done()
	if err != nil {
		task.dispatch(err)
	}
}

func (p *plat) runWinRTSync(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	p.postWinRT(ctx, func() { done <- fn() }, func(err error) { done <- err })
	if ctx == nil || ctx.Done() == nil {
		return <-done
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return platform.ErrCanceled
	}
}

func (p *plat) closeWinRTQueue(err error) <-chan struct{} {
	s := &p.notify
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	if s.workerErr == nil {
		s.workerErr = err
		if s.workerStop != nil {
			close(s.workerStop)
		}
	}
	return s.workerDone
}

func (p *plat) stopNotifications() {
	if done := p.closeWinRTQueue(platform.ErrUnavailable); done != nil {
		<-done
	}
}

func (p *plat) releaseToastRecord(rec *toastRecord) {
	if rec == nil {
		return
	}
	if rec.toast != 0 {
		if rec.actToken != 0 {
			_ = comCall(rec.toast, 12, uintptr(rec.actToken)) // IToastNotification::remove_Activated
		}
		if rec.disToken != 0 {
			_ = comCall(rec.toast, 10, uintptr(rec.disToken)) // IToastNotification::remove_Dismissed
		}
	}
	if rec.actHandler != 0 {
		disconnectWinRTHandler(rec.actHandler)
		comRelease(rec.actHandler)
	}
	if rec.disHandler != 0 {
		disconnectWinRTHandler(rec.disHandler)
		comRelease(rec.disHandler)
	}
	if rec.toast != 0 {
		comRelease(rec.toast)
	}
}

func (p *plat) releaseAllTrackedToasts() {
	if p.notify.tracker == nil {
		return
	}
	for _, rec := range p.notify.tracker.drainAll() {
		r := rec
		p.releaseToastRecord(&r)
	}
}

// --- Identity & Package/AUMID Verification ---

func hasWindowsPackageIdentity() bool {
	if procGetCurrentPackageFullName.Find() != nil {
		return false
	}
	var length uint32
	r, _, _ := procGetCurrentPackageFullName.Call(uintptr(unsafe.Pointer(&length)), 0)
	return r == 0 || r == errInsufficientBufferWin
}

func isAUMIDRegisteredInRegistry(aumid string) bool {
	if aumid == "" {
		return false
	}
	roots := []struct {
		root registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Classes\AppUserModelId\` + aumid},
		{registry.LOCAL_MACHINE, `Software\Classes\AppUserModelId\` + aumid},
		{registry.CLASSES_ROOT, `AppUserModelId\` + aumid},
	}
	for _, r := range roots {
		k, err := registry.OpenKey(r.root, r.path, registry.QUERY_VALUE)
		if err == nil {
			_ = k.Close()
			return true
		}
	}
	return false
}

func knownStartMenuDirs() []string {
	var dirs []string
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if progData := os.Getenv("ProgramData"); progData != "" {
		dirs = append(dirs, filepath.Join(progData, "Microsoft", "Windows", "Start Menu", "Programs"))
	} else if allUsers := os.Getenv("ALLUSERSPROFILE"); allUsers != "" {
		dirs = append(dirs, filepath.Join(allUsers, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	return dirs
}

func readShortcutAUMID(lnkPath string) (string, bool) {
	if procCoCreateInstance.Find() != nil || procPropVariantClear.Find() != nil {
		return "", false
	}
	var shellLink uintptr
	hr := uint32(call(
		procCoCreateInstance,
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidShellLinkW)),
		uintptr(unsafe.Pointer(&shellLink)),
	))
	if int32(hr) < 0 || shellLink == 0 {
		return "", false
	}
	defer comRelease(shellLink)

	persistFile, err := comQueryInterface(shellLink, &iidPersistFile)
	if err != nil {
		return "", false
	}
	defer comRelease(persistFile)

	pathPtr, err := windows.UTF16PtrFromString(lnkPath)
	if err != nil {
		return "", false
	}
	if hr := comCall(persistFile, 5, uintptr(unsafe.Pointer(pathPtr)), 0); int32(hr) < 0 { // IPersistFile::Load(..., STGM_READ)
		return "", false
	}

	propStore, err := comQueryInterface(shellLink, &iidPropertyStore)
	if err != nil {
		return "", false
	}
	defer comRelease(propStore)

	var pv winPropVariant
	hr = comCall(propStore, 5, uintptr(unsafe.Pointer(&pkeyAppUserModelID)), uintptr(unsafe.Pointer(&pv))) // IPropertyStore::GetValue
	if int32(hr) < 0 {
		return "", false
	}
	defer func() { _, _, _ = procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv))) }()

	if (pv.vt == vtLPWSTR || pv.vt == vtBSTR) && pv.val != 0 {
		return windows.UTF16PtrToString((*uint16)(addrPointer(pv.val))), true
	}
	return "", false
}

// isAUMIDRegisteredInStartMenuOnWorker scans Start Menu .lnk shortcuts on the
// WinRT/COM MTA worker thread and compares PKEY_AppUserModel_ID.
func isAUMIDRegisteredInStartMenuOnWorker(aumid string) bool {
	if aumid == "" {
		return false
	}
	seen := 0
	found := false
	errStop := errors.New("stop walk")
	for _, root := range knownStartMenuDirs() {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".lnk") {
				return nil
			}
			seen++
			if seen > maxShortcutScanFiles {
				return errStop
			}
			if id, ok := readShortcutAUMID(path); ok && id == aumid {
				found = true
				return errStop
			}
			return nil
		})
		if found || seen > maxShortcutScanFiles {
			break
		}
	}
	return found
}

func (p *plat) winToastAuthorityOnWorker(aumid string) (packaged bool, resolvedAUMID string, registered bool) {
	if hasWindowsPackageIdentity() {
		return true, aumid, true
	}
	if aumid == "" {
		return false, "", false
	}
	if isAUMIDRegisteredInRegistry(aumid) {
		return false, aumid, true
	}

	p.notify.aumidMu.Lock()
	if cached, ok := p.notify.shortcutCache[aumid]; ok {
		p.notify.aumidMu.Unlock()
		return false, aumid, cached
	}
	p.notify.aumidMu.Unlock()

	found := isAUMIDRegisteredInStartMenuOnWorker(aumid)

	p.notify.aumidMu.Lock()
	if p.notify.shortcutCache == nil {
		p.notify.shortcutCache = map[string]bool{}
	}
	if p.notify.identityAUMID == aumid || p.notify.identityAUMID == "" {
		p.notify.shortcutCache[aumid] = found
	}
	p.notify.aumidMu.Unlock()
	return false, aumid, found
}

func (p *plat) winToastAuthoritySync(ctx context.Context, aumid string) (packaged bool, resolvedAUMID string, registered bool) {
	if hasWindowsPackageIdentity() {
		return true, aumid, true
	}
	if aumid == "" {
		return false, "", false
	}
	if isAUMIDRegisteredInRegistry(aumid) {
		return false, aumid, true
	}

	p.notify.aumidMu.Lock()
	if cached, ok := p.notify.shortcutCache[aumid]; ok {
		p.notify.aumidMu.Unlock()
		return false, aumid, cached
	}
	p.notify.aumidMu.Unlock()

	_ = p.runWinRTSync(ctx, func() error {
		_, _, registered = p.winToastAuthorityOnWorker(aumid)
		return nil
	})
	return false, aumid, registered
}

// --- Platform Interfaces ---

var (
	_ platform.NotificationPlatform = (*plat)(nil)
	_ platform.PermissionPlatform   = (*plat)(nil)
	_ platform.ActivationPlatform   = (*plat)(nil)
)

// SetActivationHandler implements platform.ActivationPlatform.
func (p *plat) SetActivationHandler(fn func(platform.ActivationPayload)) {
	p.notify.handlerMu.Lock()
	p.notify.activationHandler = fn
	p.notify.handlerMu.Unlock()
}

func (p *plat) dispatchActivation(payload platform.ActivationPayload) {
	p.Post(func() {
		p.notify.handlerMu.RLock()
		h := p.notify.activationHandler
		p.notify.handlerMu.RUnlock()
		if h != nil {
			h(payload)
		}
	})
}

// NotificationCapabilities implements platform.NotificationPlatform.
// It inspects MSIX package identity (GetCurrentPackageFullName) or unpackaged
// AUMID registration (registry / Start Menu shortcut) instead of claiming full
// support for unregistered executables.
func (p *plat) NotificationCapabilities() platform.NotificationCapabilities {
	packaged, _, registered := p.winToastAuthoritySync(context.Background(), p.identity.ID)
	return evaluateWindowsCapabilities(packaged, registered)
}

func createToastNotifier(packaged bool, aumid string) (uintptr, error) {
	mgrFactory, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics)
	if err != nil {
		return 0, err
	}
	defer mgrFactory.release()

	var notifier uintptr
	if packaged {
		if hr := mgrFactory.call(6, uintptr(unsafe.Pointer(&notifier))); failed(hr) { // CreateToastNotifier
			return 0, hresultError("ToastNotificationManager.CreateToastNotifier", hr)
		}
		return notifier, nil
	}
	aumidHS, err := newHString(aumid)
	if err != nil {
		return 0, err
	}
	defer freeHString(aumidHS)
	if hr := mgrFactory.call(7, aumidHS, uintptr(unsafe.Pointer(&notifier))); failed(hr) { // CreateToastNotifierWithId
		return 0, hresultError("ToastNotificationManager.CreateToastNotifierWithId", hr)
	}
	return notifier, nil
}

func readPropertyValueString(inspectable uintptr) (string, bool) {
	if inspectable == 0 {
		return "", false
	}
	pv, err := comQueryInterface(inspectable, &iidPropertyValue)
	if err != nil {
		return "", false
	}
	defer comRelease(pv)

	var hs uintptr
	if hr := comCall(pv, 19, uintptr(unsafe.Pointer(&hs))); int32(hr) < 0 { // IPropertyValue::GetString
		return "", false
	}
	defer freeHString(hs)
	return hstringToString(hs), true
}

func extractToastUserInput(propSet uintptr, preferredKey string) string {
	if propSet == 0 {
		return ""
	}
	if preferredKey != "" {
		if m, err := comQueryInterface(propSet, &iidWinRTMapHStringInspectable); err == nil {
			defer comRelease(m)
			keyHS, err := newHString(preferredKey)
			if err == nil {
				defer freeHString(keyHS)
				var found uint8
				if hr := comCall(m, 8, keyHS, uintptr(unsafe.Pointer(&found))); int32(hr) >= 0 && found != 0 { // IMap::HasKey
					var val uintptr
					if hr := comCall(m, 6, keyHS, uintptr(unsafe.Pointer(&val))); int32(hr) >= 0 && val != 0 { // IMap::Lookup
						defer comRelease(val)
						if s, ok := readPropertyValueString(val); ok {
							return s
						}
					}
				}
			}
		}
	}

	iterObj, err := comQueryInterface(propSet, &iidWinRTIterablePair)
	if err != nil {
		return ""
	}
	defer comRelease(iterObj)

	var it uintptr
	if hr := comCall(iterObj, 6, uintptr(unsafe.Pointer(&it))); int32(hr) < 0 || it == 0 { // IIterable::First
		return ""
	}
	defer comRelease(it)

	var hasCurrent uint8
	if hr := comCall(it, 7, uintptr(unsafe.Pointer(&hasCurrent))); int32(hr) < 0 { // IIterator::get_HasCurrent
		return ""
	}
	for hasCurrent != 0 {
		var pair uintptr
		if hr := comCall(it, 6, uintptr(unsafe.Pointer(&pair))); int32(hr) >= 0 && pair != 0 { // IIterator::get_Current
			var val uintptr
			if hr := comCall(pair, 7, uintptr(unsafe.Pointer(&val))); int32(hr) >= 0 && val != 0 { // IKeyValuePair::get_Value
				s, ok := readPropertyValueString(val)
				comRelease(val)
				if ok && s != "" {
					comRelease(pair)
					return s
				}
			}
			comRelease(pair)
		}
		hasCurrent = 0
		if hr := comCall(it, 8, uintptr(unsafe.Pointer(&hasCurrent))); int32(hr) < 0 { // IIterator::MoveNext
			break
		}
	}
	return ""
}

func (p *plat) parseActivatedEvent(fallbackID string, args uintptr) platform.ActivationPayload {
	payload := platform.ActivationPayload{
		Kind:           platform.ActivationNotification,
		NotificationID: fallbackID,
	}
	if args == 0 {
		return payload
	}
	if actArgs, err := comQueryInterface(args, &iidToastActivatedEventArgs); err == nil {
		var argHS uintptr
		if hr := comCall(actArgs, 6, uintptr(unsafe.Pointer(&argHS))); int32(hr) >= 0 && argHS != 0 { // get_Arguments
			raw := hstringToString(argHS)
			freeHString(argHS)
			if id, act, ok := parseToastLaunchArg(raw); ok {
				payload.NotificationID = id
				payload.ActionID = act
			}
		}
		comRelease(actArgs)
	}
	if actArgs2, err := comQueryInterface(args, &iidToastActivatedEventArgs2); err == nil {
		var userInput uintptr
		if hr := comCall(actArgs2, 6, uintptr(unsafe.Pointer(&userInput))); int32(hr) >= 0 && userInput != 0 { // get_UserInput
			payload.InputText = extractToastUserInput(userInput, payload.ActionID)
			comRelease(userInput)
		}
		comRelease(actArgs2)
	}
	return payload
}

// SendNotification implements platform.NotificationPlatform using a dedicated
// WinRT MTA worker thread with paired RoInitialize(RO_INIT_MULTITHREADED)/RoUninitialize.
func (p *plat) SendNotification(ctx context.Context, spec platform.NotificationSpec, done func(error)) {
	postErr := func(err error) {
		if done != nil {
			p.Post(func() { done(err) })
		}
	}
	if ctx != nil && ctx.Err() != nil {
		postErr(platform.ErrCanceled)
		return
	}
	xmlText, err := buildToastXML(spec)
	if err != nil {
		postErr(err)
		return
	}
	rawAUMID := p.identity.ID
	if !hasWindowsPackageIdentity() && rawAUMID == "" {
		postErr(platform.ErrUnavailable)
		return
	}
	p.postWinRT(ctx, func() {
		packaged, aumid, registered := p.winToastAuthorityOnWorker(rawAUMID)
		if !packaged && !registered {
			postErr(platform.ErrUnavailable)
			return
		}
		err := p.showWindowsToastOnWorker(packaged, aumid, spec, xmlText)
		if ctx != nil && ctx.Err() != nil && err == nil {
			err = platform.ErrCanceled
		}
		postErr(err)
	}, postErr)
}

func (p *plat) showWindowsToastOnWorker(packaged bool, aumid string, spec platform.NotificationSpec, xmlText string) error {
	if err := ensureWinRTProcs(); err != nil {
		return err
	}

	docInspectable, err := roActivateInstance("Windows.Data.Xml.Dom.XmlDocument")
	if err != nil {
		return err
	}
	defer docInspectable.release()

	docIO, err := docInspectable.queryInterface(&iidXmlDocumentIO)
	if err != nil {
		return err
	}
	defer docIO.release()

	xmlHS, err := newHString(xmlText)
	if err != nil {
		return err
	}
	defer freeHString(xmlHS)
	if hr := docIO.call(6, xmlHS); failed(hr) { // IXmlDocumentIO::LoadXml
		return hresultError("IXmlDocumentIO.LoadXml", hr)
	}

	notifier, err := createToastNotifier(packaged, aumid)
	if err != nil {
		return err
	}
	defer comRelease(notifier)

	toastFactory, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotification", &iidToastNotificationFactory)
	if err != nil {
		return err
	}
	defer toastFactory.release()

	var toast uintptr
	if hr := toastFactory.call(6, uintptr(docInspectable), uintptr(unsafe.Pointer(&toast))); failed(hr) { // CreateToastNotification
		return hresultError("ToastNotificationFactory.CreateToastNotification", hr)
	}

	tag, group := toastTagAndGroup(spec.ID, spec.Group)
	if toast2, err := comQueryInterface(toast, &iidToastNotification2); err == nil {
		if tagHS, err := newHString(tag); err == nil {
			_ = comCall(toast2, 6, tagHS) // put_Tag
			freeHString(tagHS)
		}
		if groupHS, err := newHString(group); err == nil {
			_ = comCall(toast2, 8, groupHS) // put_Group
			freeHString(groupHS)
		}
		if spec.Presentation == platform.NotificationPresentationSilent {
			_ = comCall(toast2, 10, uintptr(1)) // put_SuppressPopup
		}
		comRelease(toast2)
	}

	tracker := p.getTracker()
	gen := tracker.allocGen()
	rec := toastRecord{
		notifID: spec.ID,
		gen:     gen,
		tag:     tag,
		group:   group,
		toast:   toast,
	}

	// Attach agile COM handlers before calling Show so fast callbacks cannot race.
	if actH, err := newWinRTHandler(iidToastActivatedHandler, func(_, args uintptr) {
		payload := p.parseActivatedEvent(spec.ID, args)
		p.postWinRT(nil, func() { p.releaseTrackedToast(spec.ID, gen) }, nil)
		p.dispatchActivation(payload)
	}); err == nil {
		var tok int64
		if hr := comCall(toast, 11, actH, uintptr(unsafe.Pointer(&tok))); int32(hr) >= 0 { // add_Activated
			rec.actHandler = actH
			rec.actToken = tok
		} else {
			disconnectWinRTHandler(actH)
			comRelease(actH)
		}
	}

	if disH, err := newWinRTHandler(iidToastDismissedHandler, func(_, args uintptr) {
		var reason uint32 = 99
		if args != 0 {
			if disArgs, err := comQueryInterface(args, &iidToastDismissedEventArgs); err == nil {
				_ = comCall(disArgs, 6, uintptr(unsafe.Pointer(&reason))) // get_Reason
				comRelease(disArgs)
			}
		}
		p.postWinRT(nil, func() { p.releaseTrackedToast(spec.ID, gen) }, nil)
		// Reason 0 = ToastDismissalReason.UserCanceled
		if reason == 0 {
			p.dispatchActivation(platform.ActivationPayload{
				Kind:           platform.ActivationNotification,
				NotificationID: spec.ID,
				Dismissed:      true,
			})
		}
	}); err == nil {
		var tok int64
		if hr := comCall(toast, 9, disH, uintptr(unsafe.Pointer(&tok))); int32(hr) >= 0 { // add_Dismissed
			rec.disHandler = disH
			rec.disToken = tok
		} else {
			disconnectWinRTHandler(disH)
			comRelease(disH)
		}
	}

	if hr := comCall(notifier, 6, toast); int32(hr) < 0 { // IToastNotifier::Show
		p.releaseToastRecord(&rec)
		return hresultError("IToastNotifier.Show", hr)
	}

	replaced, evicted := tracker.put(rec)
	if replaced != nil {
		p.releaseToastRecord(replaced)
	}
	if evicted != nil {
		p.releaseToastRecord(evicted)
	}
	return nil
}

func getToastHistory() (uintptr, error) {
	mgr2, err := roGetActivationFactory("Windows.UI.Notifications.ToastNotificationManager", &iidToastManagerStatics2)
	if err != nil {
		return 0, err
	}
	defer mgr2.release()

	var history uintptr
	if hr := mgr2.call(6, uintptr(unsafe.Pointer(&history))); failed(hr) { // get_History
		return 0, hresultError("ToastNotificationManager.get_History", hr)
	}
	return history, nil
}

// The worker owns the tracker. Keep its COM references until History has
// confirmed removal, then release only the generation we asked to dismiss.
func (p *plat) releaseTrackedToast(id string, gen uint64) {
	if old, ok := p.getTracker().removeIfMatch(id, gen); ok {
		p.releaseToastRecord(&old)
	}
}

func (p *plat) dismissTrackedToast(id string, remove func(tag, group string) error) error {
	rec := p.getTracker().items[id]
	if rec == nil {
		return remove(toastTagAndGroup(id, ""))
	}
	gen := rec.gen
	if err := remove(rec.tag, rec.group); err != nil {
		return err
	}
	p.releaseTrackedToast(id, gen)
	return nil
}

func (p *plat) clearTrackedToasts(clearHistory func() error) error {
	items := p.getTracker().items
	generations := make(map[string]uint64, len(items))
	for id, rec := range items {
		generations[id] = rec.gen
	}
	if err := clearHistory(); err != nil {
		return err
	}
	for id, gen := range generations {
		p.releaseTrackedToast(id, gen)
	}
	return nil
}

// DismissNotification implements platform.NotificationPlatform.
func (p *plat) DismissNotification(id string) error {
	if id == "" {
		return errors.New("win32: notification ID is empty")
	}
	rawAUMID := p.identity.ID
	if !hasWindowsPackageIdentity() && rawAUMID == "" {
		return platform.ErrUnavailable
	}
	return p.runWinRTSync(context.Background(), func() error {
		packaged, aumid, registered := p.winToastAuthorityOnWorker(rawAUMID)
		if !packaged && !registered {
			return platform.ErrUnavailable
		}
		if err := ensureWinRTProcs(); err != nil {
			return err
		}
		return p.dismissTrackedToast(id, func(tag, group string) error {
			history, err := getToastHistory()
			if err != nil {
				return err
			}
			defer comRelease(history)

			tagHS, err := newHString(tag)
			if err != nil {
				return err
			}
			defer freeHString(tagHS)
			groupHS, err := newHString(group)
			if err != nil {
				return err
			}
			defer freeHString(groupHS)

			if packaged {
				if hr := comCall(history, 9, tagHS, groupHS); int32(hr) < 0 { // RemoveGroupedTag
					return hresultError("ToastNotificationHistory.RemoveGroupedTag", hr)
				}
				return nil
			}
			aumidHS, err := newHString(aumid)
			if err != nil {
				return err
			}
			defer freeHString(aumidHS)
			if hr := comCall(history, 8, tagHS, groupHS, aumidHS); int32(hr) < 0 { // RemoveGroupedTagWithId
				return hresultError("ToastNotificationHistory.RemoveGroupedTagWithId", hr)
			}
			return nil
		})
	})
}

// DismissAllNotifications implements platform.NotificationPlatform.
func (p *plat) DismissAllNotifications() error {
	rawAUMID := p.identity.ID
	if !hasWindowsPackageIdentity() && rawAUMID == "" {
		return platform.ErrUnavailable
	}
	return p.runWinRTSync(context.Background(), func() error {
		packaged, aumid, registered := p.winToastAuthorityOnWorker(rawAUMID)
		if !packaged && !registered {
			return platform.ErrUnavailable
		}
		if err := ensureWinRTProcs(); err != nil {
			return err
		}
		return p.clearTrackedToasts(func() error {
			history, err := getToastHistory()
			if err != nil {
				return err
			}
			defer comRelease(history)

			if packaged {
				if hr := comCall(history, 11); int32(hr) < 0 { // Clear
					return hresultError("ToastNotificationHistory.Clear", hr)
				}
				return nil
			}
			aumidHS, err := newHString(aumid)
			if err != nil {
				return err
			}
			defer freeHString(aumidHS)
			if hr := comCall(history, 12, aumidHS); int32(hr) < 0 { // ClearWithId
				return hresultError("ToastNotificationHistory.ClearWithId", hr)
			}
			return nil
		})
	})
}

// PermissionStatus implements platform.PermissionPlatform by checking package/AUMID
// registration and querying IToastNotifier::get_Setting().
func (p *plat) PermissionStatus(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		p.Post(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	if kind != platform.PermissionNotifications {
		p.Post(func() { done(platform.PermissionUnsupported, platform.ErrUnsupported) })
		return
	}
	rawAUMID := p.identity.ID
	if !hasWindowsPackageIdentity() && rawAUMID == "" {
		p.Post(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
		return
	}
	p.postWinRT(ctx, func() {
		packaged, aumid, registered := p.winToastAuthorityOnWorker(rawAUMID)
		if !packaged && !registered {
			p.Post(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
			return
		}
		setting, err := p.queryNotificationSettingOnWorker(packaged, aumid)
		st, mappedErr := mapWindowsNotificationSetting(setting, err)
		p.Post(func() {
			if ctx != nil && ctx.Err() != nil && mappedErr == nil {
				done(platform.PermissionUnknown, platform.ErrCanceled)
				return
			}
			done(st, mappedErr)
		})
	}, func(err error) {
		status := platform.PermissionUnknown
		if err == platform.ErrUnavailable {
			status = platform.PermissionUnsupported
		}
		p.Post(func() { done(status, err) })
	})
}

func (p *plat) queryNotificationSettingOnWorker(packaged bool, aumid string) (uint32, error) {
	if err := ensureWinRTProcs(); err != nil {
		return 0, err
	}
	notifier, err := createToastNotifier(packaged, aumid)
	if err != nil {
		return 0, err
	}
	defer comRelease(notifier)

	var setting uint32
	if hr := comCall(notifier, 8, uintptr(unsafe.Pointer(&setting))); int32(hr) < 0 { // IToastNotifier::get_Setting
		return 0, hresultError("IToastNotifier.get_Setting", hr)
	}
	return setting, nil
}

// RequestPermission implements platform.PermissionPlatform.
func (p *plat) RequestPermission(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.PermissionStatus(ctx, kind, done)
}

// OpenPermissionSettings implements platform.PermissionPlatform by opening Windows
// notification settings.
func (p *plat) OpenPermissionSettings(kind platform.PermissionKind) error {
	if kind != platform.PermissionNotifications {
		return platform.ErrUnsupported
	}
	if err := procShellExecuteW.Find(); err != nil {
		return err
	}
	r, _, err := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(utf16Ptr("open"))),
		uintptr(unsafe.Pointer(utf16Ptr("ms-settings:notifications"))),
		0,
		0,
		1, // SW_SHOWNORMAL
	)
	if r <= 32 {
		return fmtError("ShellExecuteW", err)
	}
	return nil
}

func fmtError(op string, err error) error {
	if err != nil {
		return errors.New("win32: " + op + ": " + err.Error())
	}
	return errors.New("win32: " + op + " failed")
}
