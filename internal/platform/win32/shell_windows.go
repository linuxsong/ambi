//go:build windows

package win32

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	seeMaskNoAsync  = 0x00000100
	seeMaskFlagNoUI = 0x00000400

	fofSilent                  uint32 = 0x0004
	fofNoConfirmation          uint32 = 0x0010
	fofAllowUndo               uint32 = 0x0040
	fofNoErrorUI               uint32 = 0x0400
	fofxRecycleOnDelete        uint32 = 0x00080000
	tsfDeleteRecycleIfPossible uint32 = 0x00000080

	hrAbort uintptr = 0x80004004
)

var (
	clsidFileOperation = windows.GUID{
		Data1: 0x3ad05575, Data2: 0x8857, Data3: 0x4850,
		Data4: [8]byte{0x92, 0x77, 0x11, 0xb8, 0x5b, 0xdb, 0x8e, 0x09},
	}
	iidIFileOperation = windows.GUID{
		Data1: 0x947aab5f, Data2: 0x0a5c, Data3: 0x4c13,
		Data4: [8]byte{0xb4, 0xd6, 0x4b, 0xf7, 0x83, 0x6f, 0xc9, 0xf8},
	}
	iidIFileOperationProgressSink = windows.GUID{
		Data1: 0x04b0f1a7, Data2: 0x9490, Data3: 0x44bc,
		Data4: [8]byte{0x96, 0xe1, 0x42, 0x96, 0xa3, 0x12, 0x52, 0xe2},
	}
)

// shellExecuteInfoW mirrors SHELLEXECUTEINFOW (112 bytes on 64-bit, 60 bytes on 32-bit).
type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     uintptr
}

var (
	_ platform.Launcher   = (*plat)(nil)
	_ platform.ShellFiles = (*plat)(nil)

	revealInExplorerFn = revealInExplorer
	recyclePathFn      = recyclePath
)

// OpenURL implements platform.Launcher via ShellExecuteExW on a worker thread
// so shell/DDE resolution never blocks the UI pump.
func (p *plat) OpenURL(ctx context.Context, rawURL string, from platform.Window, done func(error)) {
	p.launchShellTarget(ctx, rawURL, "URL", from, done)
}

// OpenFile implements platform.Launcher via ShellExecuteExW on a worker thread.
func (p *plat) OpenFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	p.launchShellTarget(ctx, path, "file path", from, done)
}

func (p *plat) launchShellTarget(ctx context.Context, target, kind string, from platform.Window, done func(error)) {
	hwnd := p.shellOwnerWindow(from)
	hook := p.shellExecHook
	p.outbound.RunOperation(ctx, p.Post, done, func(opCtx context.Context) error {
		if err := platform.ShellCanceled(opCtx); err != nil {
			return err
		}
		if strings.TrimSpace(target) == "" || strings.ContainsRune(target, '\x00') {
			return fmt.Errorf("win32: invalid %s", kind)
		}
		if hook != nil {
			return hook(hwnd, target)
		}
		return execShellTarget(opCtx, hwnd, target)
	})
}

// RevealFile implements platform.ShellFiles: SHOpenFolderAndSelectItems opens
// the parent folder in Explorer with path selected.
func (p *plat) RevealFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	reveal := revealInExplorerFn
	p.outbound.RunOperation(ctx, p.Post, done, func(opCtx context.Context) error {
		if err := platform.ShellCanceled(opCtx); err != nil {
			return err
		}
		absPath, err := shellFilePath("RevealFile", path)
		if err != nil {
			return err
		}
		return reveal(opCtx, absPath)
	})
}

// TrashFile implements platform.ShellFiles: IFileOperation with
// FOFX_RECYCLEONDELETE moves path to the Recycle Bin, and a progress sink
// vetoes the delete when the volume cannot recycle it.
func (p *plat) TrashFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	hwnd := p.shellOwnerWindow(from)
	recycle := recyclePathFn
	p.outbound.RunOperation(ctx, p.Post, done, func(opCtx context.Context) error {
		if err := platform.ShellCanceled(opCtx); err != nil {
			return err
		}
		absPath, err := shellFilePath("TrashFile", path)
		if err != nil {
			return err
		}
		return recycle(opCtx, hwnd, absPath)
	})
}

func (p *plat) shellOwnerWindow(from platform.Window) uintptr {
	w, ok := from.(*window)
	if !ok || w == nil || w.closed || (w.p != nil && w.p != p) {
		return 0
	}
	return w.hwnd
}

// shellFilePath validates path and returns it in absolute form.
func shellFilePath(op, path string) (string, error) {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("win32: %s: invalid path", op)
	}
	if _, err := os.Lstat(path); err != nil {
		return "", fmt.Errorf("win32: %s %q: %w", op, path, err)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("win32: %s %q: %w", op, path, err)
	}
	return absPath, nil
}

// withSTA runs fn on the calling goroutine's OS thread inside a COM
// single-threaded apartment. When the thread is already in the multithreaded
// apartment, fn still runs unless requireSTA is set (IFileOperation and
// SHOpenFolderAndSelectItems are STA-only).
func withSTA(requireSTA bool, fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr := uint32(call(procCoInitializeEx, 0, coinitApartment|coinitDisableOLE1DDE))
	switch {
	case hr == rpcEChangedMode:
		if requireSTA {
			return hresultError("CoInitializeEx(STA)", hr)
		}
	case failed(hr):
		return hresultError("CoInitializeEx", hr)
	default:
		defer call(procCoUninitialize)
	}
	return fn()
}

func execShellTarget(ctx context.Context, hwnd uintptr, target string) error {
	if err := findProcs(launcherProcs); err != nil {
		return err
	}
	// ShellExecuteExW may use shell/DDE extensions that require an STA thread
	// balanced on the same OS thread before returning.
	return withSTA(false, func() error {
		if hwnd != 0 && call(procIsWindow, hwnd) == 0 {
			hwnd = 0
		}
		verb := utf16Ptr("open")
		file := utf16Ptr(target)
		sei := shellExecuteInfoW{
			cbSize: uint32(unsafe.Sizeof(shellExecuteInfoW{})),
			fMask:  seeMaskNoAsync | seeMaskFlagNoUI,
			hwnd:   hwnd,
			lpVerb: verb,
			lpFile: file,
			nShow:  swShowNormal,
		}
		if err := platform.ShellCanceled(ctx); err != nil {
			return err
		}
		r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
		runtime.KeepAlive(verb)
		runtime.KeepAlive(file)
		if r == 0 {
			if errno, ok := callErr.(windows.Errno); ok && errno != 0 {
				return fmt.Errorf("win32: ShellExecuteExW: %w", errno)
			}
			return errors.New("win32: ShellExecuteExW failed")
		}
		return nil
	})
}

// revealInExplorer selects absPath in its parent folder. With no item array,
// SHOpenFolderAndSelectItems takes the full PIDL of the single item to select.
func revealInExplorer(ctx context.Context, absPath string) error {
	if err := findProcs(shellFilesProcs); err != nil {
		return err
	}
	return withSTA(true, func() error {
		pathUTF16 := utf16Ptr(absPath)
		var pidl uintptr
		hr := uint32(call(procSHParseDisplayName, uintptr(unsafe.Pointer(pathUTF16)), 0, uintptr(unsafe.Pointer(&pidl)), 0, 0))
		runtime.KeepAlive(pathUTF16)
		if failed(hr) {
			return hresultError("SHParseDisplayName", hr)
		}
		if pidl == 0 {
			return errors.New("win32: SHParseDisplayName returned no item")
		}
		defer call(procCoTaskMemFree, pidl)
		if err := platform.ShellCanceled(ctx); err != nil {
			return err
		}
		if hr := uint32(call(procSHOpenFolderAndSelectItems, pidl, 0, 0, 0)); failed(hr) {
			return hresultError("SHOpenFolderAndSelectItems", hr)
		}
		return nil
	})
}

// recyclePath moves absPath to the Recycle Bin with IFileOperation.
func recyclePath(ctx context.Context, hwnd uintptr, absPath string) error {
	if err := findProcs(shellFilesProcs); err != nil {
		return err
	}
	return withSTA(true, func() error {
		pathUTF16 := utf16Ptr(absPath)
		var item comObject
		hr := uint32(call(procSHCreateItemFromParsingName, uintptr(unsafe.Pointer(pathUTF16)), 0,
			uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item))))
		runtime.KeepAlive(pathUTF16)
		if failed(hr) {
			return hresultError("SHCreateItemFromParsingName", hr)
		}
		defer item.release()

		var fileOp comObject
		hr = uint32(call(procCoCreateInstance,
			uintptr(unsafe.Pointer(&clsidFileOperation)), 0, clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidIFileOperation)), uintptr(unsafe.Pointer(&fileOp))))
		if failed(hr) {
			return hresultError("CoCreateInstance(IFileOperation)", hr)
		}
		defer fileOp.release()
		if hwnd != 0 && call(procIsWindow, hwnd) == 0 {
			hwnd = 0
		}
		return recycleWithFileOperation(ctx, hwnd, absPath, fileOp, item)
	})
}

// recycleWithFileOperation queues a recycle-only delete of item on fileOp and
// performs it after a final cancellation check.
func recycleWithFileOperation(ctx context.Context, hwnd uintptr, absPath string, fileOp, item comObject) error {
	flags := fofSilent | fofNoConfirmation | fofNoErrorUI | fofAllowUndo | fofxRecycleOnDelete
	if hr := uint32(fileOp.call(5, uintptr(flags))); failed(hr) { // SetOperationFlags
		return hresultError("IFileOperation.SetOperationFlags", hr)
	}
	if hwnd != 0 {
		_ = fileOp.call(9, hwnd) // SetOwnerWindow
	}
	sink, sinkPtr, err := newRecycleProgressSink()
	if err != nil {
		return err
	}
	defer recycleProgressSinkRelease(sinkPtr)
	var cookie uint32
	if hr := uint32(fileOp.call(3, sinkPtr, uintptr(unsafe.Pointer(&cookie)))); failed(hr) { // Advise
		return hresultError("IFileOperation.Advise", hr)
	}
	defer fileOp.call(4, uintptr(cookie)) // Unadvise

	if hr := uint32(fileOp.call(18, uintptr(item), 0)); failed(hr) { // DeleteItem
		return hresultError("IFileOperation.DeleteItem", hr)
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	hr := uint32(fileOp.call(21)) // PerformOperations
	var aborted uint32
	_ = fileOp.call(22, uintptr(unsafe.Pointer(&aborted))) // GetAnyOperationsAborted
	switch {
	case sink.blockedPermanent.Load() != 0:
		return fmt.Errorf("win32: the Recycle Bin cannot take %q; not deleting it permanently", absPath)
	case failed(hr):
		return hresultError("IFileOperation.PerformOperations", hr)
	case aborted != 0:
		return fmt.Errorf("win32: moving %q to the Recycle Bin was aborted", absPath)
	}
	return nil
}

// recycleProgressSink is an unmanaged C-heap IFileOperationProgressSink that
// vetoes non-recyclable deletions in PreDeleteItem. It holds no Go pointers.
type recycleProgressSink struct {
	vtable           uintptr
	refs             uint32
	blockedPermanent atomic.Uint32
}

var (
	recycleSinkNoop = syscall.NewCallback(func(uintptr, uintptr, uintptr, uintptr) uintptr {
		return guardedHRESULT(func() uintptr { return 0 })
	})
	recycleSinkQI  = syscall.NewCallback(recycleProgressSinkQI)
	recycleSinkAdd = syscall.NewCallback(recycleProgressSinkAddRef)
	recycleSinkRel = syscall.NewCallback(recycleProgressSinkRelease)
	recycleSinkPre = syscall.NewCallback(recycleProgressSinkPreDeleteItem)

	recycleSinkMethods = [19]uintptr{
		recycleSinkQI,   // 0: QueryInterface
		recycleSinkAdd,  // 1: AddRef
		recycleSinkRel,  // 2: Release
		recycleSinkNoop, // 3: StartOperations
		recycleSinkNoop, // 4: FinishOperations
		recycleSinkNoop, // 5: PreRenameItem
		recycleSinkNoop, // 6: PostRenameItem
		recycleSinkNoop, // 7: PreMoveItem
		recycleSinkNoop, // 8: PostMoveItem
		recycleSinkNoop, // 9: PreCopyItem
		recycleSinkNoop, // 10: PostCopyItem
		recycleSinkPre,  // 11: PreDeleteItem
		recycleSinkNoop, // 12: PostDeleteItem
		recycleSinkNoop, // 13: PreNewItem
		recycleSinkNoop, // 14: PostNewItem
		recycleSinkNoop, // 15: UpdateProgress
		recycleSinkNoop, // 16: ResetTimer
		recycleSinkNoop, // 17: PauseTimer
		recycleSinkNoop, // 18: ResumeTimer
	}

	nativeRecycleSinkVtable = sync.OnceValue(func() uintptr {
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(recycleSinkMethods))
		if ptr != 0 {
			*(*[len(recycleSinkMethods)]uintptr)(addrPointer(ptr)) = recycleSinkMethods
		}
		return ptr
	})
)

func newRecycleProgressSink() (*recycleProgressSink, uintptr, error) {
	vt := nativeRecycleSinkVtable()
	if vt == 0 {
		return nil, 0, hresultError("CoTaskMemAlloc", hrOutOfMemory)
	}
	ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(recycleProgressSink{}))
	if ptr == 0 {
		return nil, 0, hresultError("CoTaskMemAlloc", hrOutOfMemory)
	}
	sink := (*recycleProgressSink)(addrPointer(ptr))
	*sink = recycleProgressSink{vtable: vt, refs: 1}
	return sink, ptr, nil
}

func recycleProgressSinkQI(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		if riid == 0 {
			return hrPointer
		}
		id := *(*windows.GUID)(addrPointer(riid))
		if id == iidIUnknown || id == iidIFileOperationProgressSink {
			*(*uintptr)(addrPointer(out)) = this
			recycleProgressSinkAddRef(this)
			return 0
		}
		return hrNoInterface
	})
}

func recycleProgressSinkAddRef(this uintptr) uintptr {
	return guardedUintptr(func() uintptr {
		s := (*recycleProgressSink)(addrPointer(this))
		return uintptr(atomic.AddUint32(&s.refs, 1))
	})
}

func recycleProgressSinkRelease(this uintptr) uintptr {
	return guardedUintptr(func() uintptr {
		s := (*recycleProgressSink)(addrPointer(this))
		n := atomic.AddUint32(&s.refs, ^uint32(0))
		if n == 0 {
			call(procCoTaskMemFree, this)
		}
		return uintptr(n)
	})
}

func recycleProgressSinkPreDeleteItem(this, dwFlags, _ uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		s := (*recycleProgressSink)(addrPointer(this))
		if uint32(dwFlags)&tsfDeleteRecycleIfPossible == 0 {
			s.blockedPermanent.Store(1)
			return hrAbort
		}
		return 0
	})
}
