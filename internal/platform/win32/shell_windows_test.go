//go:build windows

package win32

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestWin32ShareSupportAndErrorClassification(t *testing.T) {
	if got := classifyGetForWindowHR(0, 1, false); got != platform.CapabilitySupported {
		t.Fatalf("GetForWindow S_OK = %v", got)
	}
	if got := classifyGetForWindowHR(hrNoPackageHRESULT, 0, false); got != platform.CapabilityRequiresPackage {
		t.Fatalf("GetForWindow NO_PACKAGE = %v", got)
	}
	if got := classifyGetForWindowHR(hrNoPackageHRESULT, 0, true); got != platform.CapabilityUnsupported {
		t.Fatalf("GetForWindow NO_PACKAGE with identity = %v", got)
	}
	base := errors.New("hr")
	if err := classifyWinRTShareErrorWithIdentity(base, hrNoPackageHRESULT, false); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("NO_PACKAGE without identity = %v", err)
	}
	if err := classifyWinRTShareErrorWithIdentity(base, hrNoPackageHRESULT, true); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("NO_PACKAGE with identity = %v", err)
	}
	if err := classifyWinRTShareErrorWithIdentity(base, hrNotImpl, true); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("E_NOTIMPL = %v", err)
	}
}

func TestWin32RecycleProgressSinkVeto(t *testing.T) {
	sink, sinkPtr, err := newRecycleProgressSink()
	if err != nil {
		t.Fatal(err)
	}
	defer recycleProgressSinkRelease(sinkPtr)
	if hr := recycleProgressSinkPreDeleteItem(sinkPtr, uintptr(tsfDeleteRecycleIfPossible), 0); hr != 0 || sink.blockedPermanent.Load() != 0 {
		t.Fatalf("PreDeleteItem(recycle) = %#x, blocked %d", hr, sink.blockedPermanent.Load())
	}
	if hr := recycleProgressSinkPreDeleteItem(sinkPtr, 0, 0); hr != hrAbort || sink.blockedPermanent.Load() != 1 {
		t.Fatalf("PreDeleteItem(permanent) = %#x, blocked %d", hr, sink.blockedPermanent.Load())
	}
}

func TestWin32StorageItemIterableAndIteratorCOM(t *testing.T) {
	itemA, err := newCOMHandler(iidStorageItem, func(_, _ uintptr) uint32 { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	defer itemA.release()
	itemB, err := newCOMHandler(iidStorageItem, func(_, _ uintptr) uint32 { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	defer itemB.release()
	iterable, err := newStorageItemIterable([]uintptr{uintptr(itemA), uintptr(itemB)})
	if err != nil {
		t.Fatal(err)
	}
	defer comRelease(iterable)
	var iter uintptr
	if hr := comCall(iterable, 6, uintptr(unsafe.Pointer(&iter))); failed(hr) || iter == 0 {
		t.Fatalf("IIterable.First = (%#x, %#x)", hr, iter)
	}
	defer comRelease(iter)
	var buf [3]uintptr
	var actual uint32
	if hr := comCall(iter, 9, 3, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&actual))); failed(hr) || actual != 2 ||
		buf[0] != uintptr(itemA) || buf[1] != uintptr(itemB) {
		t.Fatalf("GetMany = (hr=%#x actual=%d buf=%v)", hr, actual, buf)
	}
	comRelease(buf[0])
	comRelease(buf[1])
	var cur uintptr
	if hr := comCall(iter, 6, uintptr(unsafe.Pointer(&cur))); uintptr(hr) != hrBounds {
		t.Fatalf("Current(end) = %#x, want E_BOUNDS", hr)
	}
	// IIterator<IStorageItem> is 05b487c2-3830-5d3c-98da-25fa11542dbd.
	wantIterator := windows.GUID{Data1: 0x05b487c2, Data2: 0x3830, Data3: 0x5d3c,
		Data4: [8]byte{0x98, 0xda, 0x25, 0xfa, 0x11, 0x54, 0x2d, 0xbd}}
	again, err := comQueryInterface(iter, &wantIterator)
	if err != nil {
		t.Fatalf("QueryInterface(IIterator<IStorageItem>) = %v", err)
	}
	comRelease(again)
}

func TestWin32ShareTitleKeepsRunes(t *testing.T) {
	title := deriveShareTitle(platform.ClipboardData{Text: strings.Repeat("分享", 30)})
	if !utf8.ValidString(title) || len(title) != 78 {
		t.Fatalf("title = %q (%d bytes, valid %v)", title, len(title), utf8.ValidString(title))
	}
	for _, n := range []int{maxShareTitleBytes, maxShareTitleBytes + 1} {
		if got := deriveShareTitle(platform.ClipboardData{Text: strings.Repeat("a", n)}); len(got) != maxShareTitleBytes {
			t.Fatalf("%d-byte text gave a %d-byte title", n, len(got))
		}
	}
}

// iidAsyncOpStreamWithContentTypeDone is
// AsyncOperationCompletedHandler<IRandomAccessStreamWithContentType>.
var iidAsyncOpStreamWithContentTypeDone = windows.GUID{Data1: 0x3dddecf4, Data2: 0x1d39, Data3: 0x58e8,
	Data4: [8]byte{0x83, 0xb1, 0xdb, 0xed, 0x54, 0x1c, 0x7f, 0x35}}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWin32BitmapReferenceRoundTrip(t *testing.T) {
	if err := ensureWinRTProcs(); err != nil {
		t.Skipf("WinRT unavailable: %v", err)
	}
	if err := findProcs(winrtShareProcs); err != nil {
		t.Skipf("stream procs unavailable: %v", err)
	}
	release, err := acquireWinRTThread()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	data := testPNG(t)
	ref, err := createWinRTBitmapReference(data)
	if err != nil {
		t.Fatal(err)
	}
	defer comRelease(ref)
	var op uintptr
	if hr := comCall(ref, 6, uintptr(unsafe.Pointer(&op))); failed(hr) || op == 0 { // OpenReadAsync
		t.Fatalf("OpenReadAsync = %#x", hr)
	}
	defer comRelease(op)
	stream, err := awaitWinRTAsyncOp(context.Background(), op, iidAsyncOpStreamWithContentTypeDone)
	if err != nil {
		t.Fatal(err)
	}
	defer comRelease(stream)
	ras, err := comQueryInterface(stream, &iidRandomAccessStream)
	if err != nil {
		t.Fatal(err)
	}
	defer comRelease(ras)
	var size uint64
	if hr := comCall(ras, 6, uintptr(unsafe.Pointer(&size))); failed(hr) || size != uint64(len(data)) { // get_Size
		t.Fatalf("stream size = %d (%#x), want %d", size, hr, len(data))
	}
}

// pendingPNG is a platform.PendingImage that is already encoded.
type pendingPNG struct {
	png  []byte
	done chan struct{}
}

func newPendingPNG(data []byte) *pendingPNG {
	p := &pendingPNG{png: data, done: make(chan struct{})}
	close(p.done)
	return p
}

func (p *pendingPNG) Done() <-chan struct{} { return p.done }
func (p *pendingPNG) PNG() []byte           { return p.png }
func (p *pendingPNG) Image() image.Image    { return nil }
func (p *pendingPNG) Cancel()               {}

type fakeFileOp struct {
	vtable    uintptr
	sink      uintptr
	recycle   bool
	performed atomic.Int32
}

var (
	fakeFileOpOK     = syscall.NewCallback(func(uintptr) uintptr { return 0 })
	fakeFileOpOK1    = syscall.NewCallback(func(_, _ uintptr) uintptr { return 0 })
	fakeFileOpOK2    = syscall.NewCallback(func(_, _, _ uintptr) uintptr { return 0 })
	fakeFileOpAdvise = syscall.NewCallback(func(this, sink, cookie uintptr) uintptr {
		(*fakeFileOp)(addrPointer(this)).sink = sink
		*(*uint32)(addrPointer(cookie)) = 1
		return 0
	})
	fakeFileOpPerform = syscall.NewCallback(func(this uintptr) uintptr {
		f := (*fakeFileOp)(addrPointer(this))
		f.performed.Add(1)
		var flags uintptr
		if f.recycle {
			flags = uintptr(tsfDeleteRecycleIfPossible)
		}
		return uintptr(comCall(f.sink, 11, flags, 0)) // PreDeleteItem
	})
	fakeFileOpAborted = syscall.NewCallback(func(this, out uintptr) uintptr {
		aborted := uint32(1)
		if (*fakeFileOp)(addrPointer(this)).recycle {
			aborted = 0
		}
		*(*uint32)(addrPointer(out)) = aborted
		return 0
	})
	fakeFileOpMethods = [23]uintptr{
		fakeFileOpOK2, fakeFileOpOK, fakeFileOpOK, // IUnknown
		fakeFileOpAdvise, fakeFileOpOK1, fakeFileOpOK1, // Advise, Unadvise, SetOperationFlags
		fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, // ..., SetOwnerWindow
		fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1, fakeFileOpOK1,
		fakeFileOpOK2,     // 18: DeleteItem
		fakeFileOpOK1,     // 19
		fakeFileOpOK1,     // 20
		fakeFileOpPerform, // 21: PerformOperations
		fakeFileOpAborted, // 22: GetAnyOperationsAborted
	}
)

func TestWin32RecycleRefusesPermanentDeleteAndHonorsCancel(t *testing.T) {
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(&fakeFileOpMethods[0])
	run := func(ctx context.Context, recycle bool) (*fakeFileOp, error) {
		f := &fakeFileOp{vtable: uintptr(unsafe.Pointer(&fakeFileOpMethods[0])), recycle: recycle}
		pin.Pin(f)
		return f, recycleWithFileOperation(ctx, 0, `C:\x\file.txt`, comObject(uintptr(unsafe.Pointer(f))), 0)
	}
	if f, err := run(context.Background(), true); err != nil || f.performed.Load() != 1 {
		t.Fatalf("recyclable delete = %v (performed %d)", err, f.performed.Load())
	}
	if _, err := run(context.Background(), false); err == nil || !strings.Contains(err.Error(), "not deleting it permanently") {
		t.Fatalf("non-recyclable delete = %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if f, err := run(canceled, true); !errors.Is(err, platform.ErrCanceled) || f.performed.Load() != 0 {
		t.Fatalf("canceled delete = %v (performed %d)", err, f.performed.Load())
	}
}

// fakeWinRT is one fake WinRT object; each kind uses the fields it needs.
type fakeWinRT struct {
	vtable    uintptr
	t         *fakeShareHost
	kind      int
	handler   uintptr // registered event handler
	removed   atomic.Int32
	failCalls atomic.Int32
	onRemove  func(*fakeWinRT)
}

const (
	fakeDTM = iota
	fakeArgs
	fakeRequest
	fakePackage
	fakeProps
	fakePackage3
	fakePackage4
)

// fakeShareHost provides a DataTransferManager whose DataRequested event and
// DataPackage outcome events the test raises.
type fakeShareHost struct {
	pin       runtime.Pinner
	objs      [7]*fakeWinRT
	outcome   bool // the package exposes IDataPackage3 and IDataPackage4
	dataBytes atomic.Int32
}

var (
	fakeWinRTOK0 = syscall.NewCallback(func(uintptr) uintptr { return 1 })
	fakeWinRTOK1 = syscall.NewCallback(func(_, _ uintptr) uintptr { return 0 })
	fakeWinRTQI  = syscall.NewCallback(func(this, riid, out uintptr) uintptr {
		f := (*fakeWinRT)(addrPointer(this))
		iid := *(*windows.GUID)(addrPointer(riid))
		*(*uintptr)(addrPointer(out)) = 0
		switch {
		case f.kind == fakePackage && iid == iidDataPackage3 && f.t.outcome:
			*(*uintptr)(addrPointer(out)) = f.t.ptr(fakePackage3)
		case f.kind == fakePackage && iid == iidDataPackage4 && f.t.outcome:
			*(*uintptr)(addrPointer(out)) = f.t.ptr(fakePackage4)
		default:
			return 0x80004002 // E_NOINTERFACE
		}
		return 0
	})
	// add_X(handler, token*) and remove_X(token) of DTM, IDataPackage3 and IDataPackage4.
	fakeWinRTAdd = syscall.NewCallback(func(this, handler, token uintptr) uintptr {
		f := (*fakeWinRT)(addrPointer(this))
		f.handler = handler
		*(*uintptr)(addrPointer(token)) = 7
		return 0
	})
	fakeWinRTRemove = syscall.NewCallback(func(this, _ uintptr) uintptr {
		f := (*fakeWinRT)(addrPointer(this))
		f.removed.Add(1)
		f.handler = 0
		if f.onRemove != nil {
			cb := f.onRemove
			f.onRemove = nil
			cb(f)
		}
		return 0
	})
	fakeWinRTGet = syscall.NewCallback(func(this, out uintptr) uintptr { // get_Request, get_Data, get_Properties
		f := (*fakeWinRT)(addrPointer(this))
		next := map[int]int{fakeArgs: fakeRequest, fakeRequest: fakePackage, fakePackage: fakeProps}[f.kind]
		*(*uintptr)(addrPointer(out)) = f.t.ptr(next)
		return 0
	})
	fakeWinRTFail = syscall.NewCallback(func(this, _ uintptr) uintptr { // FailWithDisplayText
		(*fakeWinRT)(addrPointer(this)).failCalls.Add(1)
		return 0
	})
	fakeWinRTSetText = syscall.NewCallback(func(this, _ uintptr) uintptr {
		(*fakeWinRT)(addrPointer(this)).t.dataBytes.Add(1)
		return 0
	})
	fakeWinRTMethods = map[int]*[24]uintptr{
		fakeDTM:      {6: fakeWinRTAdd, 7: fakeWinRTRemove},
		fakeArgs:     {6: fakeWinRTGet},
		fakeRequest:  {6: fakeWinRTGet, 9: fakeWinRTFail},
		fakePackage:  {7: fakeWinRTGet, 16: fakeWinRTSetText},
		fakeProps:    {7: fakeWinRTOK1},
		fakePackage3: {6: fakeWinRTAdd, 7: fakeWinRTRemove},
		fakePackage4: {6: fakeWinRTAdd, 7: fakeWinRTRemove},
	}
)

func newFakeShareHost(t *testing.T, outcome bool) *fakeShareHost {
	h := &fakeShareHost{outcome: outcome}
	t.Cleanup(h.pin.Unpin)
	for kind, methods := range fakeWinRTMethods {
		if methods[0] == 0 {
			methods[0], methods[1], methods[2] = fakeWinRTQI, fakeWinRTOK0, fakeWinRTOK0
			for i := 3; i < len(methods); i++ {
				if methods[i] == 0 {
					methods[i] = fakeWinRTOK1
				}
			}
		}
		h.pin.Pin(&methods[0])
		h.objs[kind] = &fakeWinRT{vtable: uintptr(unsafe.Pointer(&methods[0])), t: h, kind: kind}
		h.pin.Pin(h.objs[kind])
	}
	return h
}

func (h *fakeShareHost) ptr(kind int) uintptr { return uintptr(unsafe.Pointer(h.objs[kind])) }

func (h *fakeShareHost) getForWindow(uintptr) (uintptr, uint32) { return h.ptr(fakeDTM), 0 }

// raise invokes a registered TypedEventHandler.
func (h *fakeShareHost) raise(kind int, args uintptr) {
	if handler := h.objs[kind].handler; handler != 0 {
		comCall(handler, 3, h.ptr(kind), args)
	}
}

func (h *fakeShareHost) dataRequested() { h.raise(fakeDTM, h.ptr(fakeArgs)) }

// newShareTestPlat returns a plat whose UI thread is the calling (locked) test
// goroutine, with the posted queue drained by drain.
func newShareTestPlat(t *testing.T) (p *plat, drain func()) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	if err := ensureWinRTProcs(); err != nil {
		t.Skipf("WinRT unavailable: %v", err)
	}
	p = &plat{}
	p.setThread(windows.GetCurrentThreadId())
	return p, func() {
		for {
			p.mu.Lock()
			q := p.queue
			p.queue = nil
			p.mu.Unlock()
			if len(q) == 0 {
				return
			}
			for _, fn := range q {
				fn()
			}
		}
	}
}

func TestWin32ShareSessionOutcomes(t *testing.T) {
	p, drain := newShareTestPlat(t)
	const hwnd = 0x40
	type result struct {
		calls int
		err   error
	}
	begin := func(ctx context.Context, host *fakeShareHost, show func(uintptr) uint32) (*result, *atomic.Int32) {
		r := &result{}
		released := &atomic.Int32{}
		s := p.beginShare(ctx, hwnd, func(err error) { r.calls++; r.err = err })
		p.presentShare(s, &winSharePrepared{title: "t", text: "hello", onRelease: func() { released.Add(1) }}, host.getForWindow, show)
		return r, released
	}

	// Without ShareCanceled, handing the data to the broker is completion.
	// DataRequested raised inside ShowShareUIForWindow keeps the handler
	// registered until the call returns.
	host := newFakeShareHost(t, false)
	var removedDuringShow int32
	r, released := begin(context.Background(), host, func(uintptr) uint32 {
		host.dataRequested()
		drain()
		removedDuringShow = host.objs[fakeDTM].removed.Load()
		return 0
	})
	drain()
	if r.calls != 1 || r.err != nil || host.dataBytes.Load() != 1 || removedDuringShow != 0 ||
		host.objs[fakeDTM].removed.Load() != 1 || released.Load() != 1 || len(p.shareSessions) != 0 {
		t.Fatalf("hand-off: calls=%d err=%v data=%d removedDuringShow=%d removed=%d released=%d sessions=%d",
			r.calls, r.err, host.dataBytes.Load(), removedDuringShow, host.objs[fakeDTM].removed.Load(), released.Load(), len(p.shareSessions))
	}

	// With ShareCompleted/ShareCanceled, the session waits for them.
	for _, tc := range []struct {
		event int
		want  error
	}{{fakePackage3, nil}, {fakePackage4, platform.ErrCanceled}} {
		host := newFakeShareHost(t, true)
		r, _ := begin(context.Background(), host, func(uintptr) uint32 { return 0 })
		host.dataRequested()
		drain()
		if r.calls != 0 {
			t.Fatalf("session ended before the outcome event: %v", r.err)
		}
		host.raise(tc.event, 0)
		drain()
		if r.calls != 1 || !errors.Is(r.err, tc.want) ||
			host.objs[fakePackage3].removed.Load() != 1 || host.objs[fakePackage4].removed.Load() != 1 {
			t.Fatalf("outcome %d: calls=%d err=%v removed=(%d, %d)", tc.event, r.calls, r.err,
				host.objs[fakePackage3].removed.Load(), host.objs[fakePackage4].removed.Load())
		}
	}

	// A newer Share on the same window cancels the shown one; the old
	// generation's DataRequested is failed instead of filled.
	oldHost := newFakeShareHost(t, false)
	old, _ := begin(context.Background(), oldHost, func(uintptr) uint32 { return 0 })
	oldHandler := oldHost.objs[fakeDTM].handler
	newHost := newFakeShareHost(t, true)
	cur, _ := begin(context.Background(), newHost, func(uintptr) uint32 { return 0 })
	comCall(oldHandler, 3, oldHost.ptr(fakeDTM), oldHost.ptr(fakeArgs)) // stale event still in flight
	drain()
	if old.calls != 1 || !errors.Is(old.err, platform.ErrCanceled) || oldHost.dataBytes.Load() != 0 ||
		oldHost.objs[fakeRequest].failCalls.Load() != 1 || cur.calls != 0 {
		t.Fatalf("replaced share: old=(%d, %v) data=%d failed=%d current calls=%d", old.calls, old.err,
			oldHost.dataBytes.Load(), oldHost.objs[fakeRequest].failCalls.Load(), cur.calls)
	}

	// Canceling ctx and closing the window end a shown session; later events
	// are failed.
	ctx, cancel := context.WithCancel(context.Background())
	newHost = newFakeShareHost(t, false)
	cur, _ = begin(ctx, newHost, func(uintptr) uint32 { return 0 })
	cancel()
	time.Sleep(10 * time.Millisecond) // context.AfterFunc runs on its own goroutine
	drain()
	newHost.dataRequested()
	if cur.calls != 1 || !errors.Is(cur.err, platform.ErrCanceled) || newHost.dataBytes.Load() != 0 {
		t.Fatalf("canceled share: calls=%d err=%v data=%d", cur.calls, cur.err, newHost.dataBytes.Load())
	}
	newHost = newFakeShareHost(t, false)
	cur, _ = begin(context.Background(), newHost, func(uintptr) uint32 { return 0 })
	p.cancelShareForWindow(hwnd)
	drain()
	if cur.calls != 1 || !errors.Is(cur.err, platform.ErrCanceled) {
		t.Fatalf("window close: calls=%d err=%v", cur.calls, cur.err)
	}

	// ShowShareUIForWindow failure and a missing DataRequested are reported.
	newHost = newFakeShareHost(t, false)
	cur, released = begin(context.Background(), newHost, func(uintptr) uint32 { return hrNotImpl })
	drain()
	if cur.calls != 1 || !errors.Is(cur.err, platform.ErrUnsupported) || released.Load() != 1 {
		t.Fatalf("show failure: calls=%d err=%v released=%d", cur.calls, cur.err, released.Load())
	}
	saved := shareDataRequestTimeout
	shareDataRequestTimeout = time.Millisecond
	defer func() { shareDataRequestTimeout = saved }()
	newHost = newFakeShareHost(t, false)
	cur, _ = begin(context.Background(), newHost, func(uintptr) uint32 { return 0 })
	time.Sleep(20 * time.Millisecond)
	drain()
	if cur.calls != 1 || cur.err == nil || !strings.Contains(cur.err.Error(), "did not request data") {
		t.Fatalf("timeout: calls=%d err=%v", cur.calls, cur.err)
	}
}

// explorerWindows returns the top-level folder windows of File Explorer.
func explorerWindows() map[uintptr]bool {
	found := map[uintptr]bool{}
	for _, class := range []string{"CabinetWClass", "ExploreWClass"} {
		name := utf16Ptr(class)
		for hwnd := uintptr(0); ; {
			hwnd = call(procFindWindowExW, 0, hwnd, uintptr(unsafe.Pointer(name)), 0)
			if hwnd == 0 {
				break
			}
			found[hwnd] = true
		}
	}
	return found
}

// closeNewExplorerWindows closes, when the test ends, the File Explorer
// folder windows opened while it ran. Explorer may open the window after
// RevealFile reported success, so the cleanup waits a little for one.
func closeNewExplorerWindows(t *testing.T) {
	before := explorerWindows()
	t.Cleanup(func() {
		var opened []uintptr
		deadline := time.Now().Add(10 * time.Second)
		for len(opened) == 0 && time.Now().Before(deadline) {
			for hwnd := range explorerWindows() {
				if !before[hwnd] {
					opened = append(opened, hwnd)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if len(opened) == 0 {
			t.Log("no new File Explorer window to close")
			return
		}
		for _, hwnd := range opened {
			t.Logf("closing File Explorer window %s", describe(hwnd))
			postMessage(hwnd, wmClose, 0, 0)
		}
		deadline = time.Now().Add(10 * time.Second)
		for _, hwnd := range opened {
			for call(procIsWindow, hwnd) != 0 {
				if time.Now().After(deadline) {
					t.Errorf("File Explorer window %s did not close", describe(hwnd))
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	})
}

func TestGUIShellFilesAndShare(t *testing.T) {
	runHarness(t, func(h *harness) {
		rec := &winDragRecorder{recorder: &recorder{}}
		w := openDragTestWindow(h, platform.WindowOptions{Title: "shell", Width: 240, Height: 160, Hidden: true}, rec)
		dir := t.TempDir()
		// Registered after TempDir, so it runs first: the folder window
		// RevealFile opens would otherwise stay in front of the tests that
		// run after this one and take the input they inject.
		closeNewExplorerWindows(t)
		file := filepath.Join(dir, "trash me.txt")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 8)
		onUI := func(err error) {
			if !h.p.onUIThread() {
				t.Error("callback off the UI thread")
			}
			results <- err
		}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		h.do(func() {
			h.p.RevealFile(context.Background(), file, w, onUI)
			h.p.TrashFile(canceled, file, w, onUI)
			h.p.TrashFile(context.Background(), filepath.Join(dir, "missing"), w, onUI)
		})
		got := map[string]error{}
		for range 3 {
			err := <-results
			switch {
			case errors.Is(err, platform.ErrCanceled):
				got["canceled"] = err
			case errors.Is(err, fs.ErrNotExist):
				got["missing"] = err
			default:
				got["reveal"] = err
			}
		}
		if len(got) != 3 || got["reveal"] != nil {
			t.Fatalf("results = %v", got)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("canceled TrashFile touched the file: %v", err)
		}
		h.do(func() { h.p.TrashFile(context.Background(), file, w, onUI) })
		if err := <-results; err != nil {
			t.Fatalf("TrashFile = %v", err)
		}
		if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("trashed file still present: %v", err)
		}

		// A real share sheet (the broker needs a visible owner window): report
		// how far it gets, then cancel it. The callback runs exactly once
		// whatever the host supports.
		shareWin := openDragTestWindow(h, platform.WindowOptions{Title: "share", Width: 240, Height: 160}, rec)
		defer h.do(shareWin.Close)
		var support platform.CapabilitySupport
		h.do(func() { support = h.p.ShareSupport(shareWin) })
		ctx, cancelShare := context.WithCancel(context.Background())
		var calls atomic.Int32
		h.do(func() {
			data := platform.ClipboardData{Text: "ambi share test", Image: newPendingPNG(testPNG(t))}
			h.p.Share(ctx, shareWin, platform.ShareData{Clipboard: data}, platform.Rect{}, func(err error) {
				calls.Add(1)
				results <- err
			})
		})
		handedOff := false
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && len(results) == 0 && !handedOff {
			h.do(func() {
				if s := h.p.shareSessions[shareWin.hwnd]; s != nil {
					handedOff = s.handedOff
				}
			})
			time.Sleep(50 * time.Millisecond)
		}
		cancelShare()
		err := <-results
		time.Sleep(100 * time.Millisecond)
		t.Logf("ShareSupport=%v handedOff=%v result=%v", support, handedOff, err)
		if err != nil && !errors.Is(err, platform.ErrCanceled) && support == platform.CapabilitySupported {
			t.Fatalf("Share with an image failed: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("Share callback ran %d times", calls.Load())
		}
		h.do(func() {
			h.p.Share(context.Background(), w, platform.ShareData{StreamFiles: []platform.ShareStreamFile{{Name: "v"}}}, platform.Rect{}, onUI)
			w.Close()
			h.p.Share(context.Background(), w, platform.ShareData{Clipboard: platform.ClipboardData{Text: "closed"}}, platform.Rect{}, onUI)
		})
		if err := <-results; !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("stream Share = %v", err)
		}
		if err := <-results; err == nil {
			t.Fatal("Share on a closed window succeeded")
		}
	})
}

func TestWin32ShareDetachedEndShareFlushedOnShutdownWithoutQueueDrain(t *testing.T) {
	p, _ := newShareTestPlat(t)
	host := newFakeShareHost(t, true)
	const hwnd = 0x42
	var doneCalls int
	var doneErr error
	released := &atomic.Int32{}

	s := p.beginShare(context.Background(), hwnd, func(err error) {
		doneCalls++
		doneErr = err
	})
	p.presentShare(s, &winSharePrepared{
		title:     "t",
		text:      "hello",
		onRelease: func() { released.Add(1) },
	}, host.getForWindow, func(uintptr) uint32 { return 0 })
	host.dataRequested()

	// Window close calls endShare while not shuttingDown yet: s is removed from
	// shareSessions and one combined settlement closure is queued via p.Post.
	p.endShare(s, platform.ErrCanceled)
	if len(p.shareSessions) != 0 || len(p.pendingShareReleases) != 1 || released.Load() != 0 || doneCalls != 0 {
		t.Fatalf("post-endShare state: sessions=%d pendingReleases=%d released=%d doneCalls=%d",
			len(p.shareSessions), len(p.pendingShareReleases), released.Load(), doneCalls)
	}

	p.mu.Lock()
	queued := len(p.queue)
	p.mu.Unlock()
	if queued != 1 {
		t.Fatalf("queued share settlement callbacks = %d, want 1", queued)
	}

	// Emulate inline App.Quit() stopping Run() and running shutdown() without draining p.queue:
	// shutdown() alone must release COM objects and deliver done(ErrCanceled).
	p.shutdown()
	if len(p.pendingShareReleases) != 0 || released.Load() != 1 ||
		doneCalls != 1 || !errors.Is(doneErr, platform.ErrCanceled) ||
		host.objs[fakeDTM].removed.Load() != 1 ||
		host.objs[fakePackage3].removed.Load() != 1 ||
		host.objs[fakePackage4].removed.Load() != 1 {
		t.Fatalf("shutdown missed detached share cleanup: pending=%d released=%d done=(%d,%v) removed=(%d,%d,%d)",
			len(p.pendingShareReleases), released.Load(), doneCalls, doneErr,
			host.objs[fakeDTM].removed.Load(),
			host.objs[fakePackage3].removed.Load(),
			host.objs[fakePackage4].removed.Load())
	}

	// Re-running settlement or invoking Share after shutdown must remain idempotent/ignored.
	p.releaseShareSession(s, true)
	p.Share(context.Background(), &window{p: p, hwnd: hwnd}, platform.ShareData{Clipboard: platform.ClipboardData{Text: "late"}}, platform.Rect{}, func(error) {
		doneCalls++
	})
	if released.Load() != 1 || doneCalls != 1 || len(p.shareSessions) != 0 {
		t.Fatalf("post-shutdown idempotency: released=%d doneCalls=%d sessions=%d", released.Load(), doneCalls, len(p.shareSessions))
	}
}

func TestWin32SharePreparedPayloadOwnershipZeroLeakOnShutdown(t *testing.T) {
	t.Run("attached-before-shutdown-queue-dropped", func(t *testing.T) {
		p, _ := newShareTestPlat(t)
		host := newFakeShareHost(t, false)
		const hwnd = 0x43
		var doneCalls int
		var doneErr error
		released := &atomic.Int32{}

		s := p.beginShare(context.Background(), hwnd, func(err error) {
			doneCalls++
			doneErr = err
		})
		prep := &winSharePrepared{title: "t", text: "queued", onRelease: func() { released.Add(1) }}
		if !s.attachPrepared(prep) {
			t.Fatal("attachPrepared unexpectedly returned false before release")
		}
		p.Post(func() { p.presentShare(s, nil, host.getForWindow, func(uintptr) uint32 { return 0 }) })

		// Drop p.queue in shutdown() before presentShare runs: prep must still release once and deliver ErrCanceled.
		p.shutdown()
		if released.Load() != 1 || doneCalls != 1 || !errors.Is(doneErr, platform.ErrCanceled) ||
			len(p.shareSessions) != 0 || len(p.pendingShareReleases) != 0 || s.takePrepared() != nil {
			t.Fatalf("shutdown drop mismatch: released=%d done=(%d,%v) sessions=%d pending=%d prep=%v",
				released.Load(), doneCalls, doneErr, len(p.shareSessions), len(p.pendingShareReleases), s.takePrepared())
		}

		p.presentShare(s, nil, host.getForWindow, func(uintptr) uint32 { return 0 })
		s.release()
		if released.Load() != 1 || doneCalls != 1 {
			t.Fatalf("double-release detected: released=%d doneCalls=%d", released.Load(), doneCalls)
		}
	})

	t.Run("worker-returns-after-shutdown", func(t *testing.T) {
		p, _ := newShareTestPlat(t)
		const hwnd = 0x44
		var doneCalls int
		var doneErr error
		released := &atomic.Int32{}

		s := p.beginShare(context.Background(), hwnd, func(err error) {
			doneCalls++
			doneErr = err
		})
		p.shutdown()
		if !s.released || doneCalls != 1 || !errors.Is(doneErr, platform.ErrCanceled) {
			t.Fatalf("shutdown state mismatch: released=%v done=(%d,%v)", s.released, doneCalls, doneErr)
		}

		// Background worker finishes late after shutdown() already released the session:
		// attachPrepared must release the agile COM payload immediately once and refuse posting.
		latePrep := &winSharePrepared{title: "t", text: "late", onRelease: func() { released.Add(1) }}
		if s.attachPrepared(latePrep) {
			t.Fatal("attachPrepared succeeded after shutdown released session")
		}
		s.release()
		if released.Load() != 1 || doneCalls != 1 || s.pendingPrep != nil || s.takePrepared() != nil {
			t.Fatalf("late worker cleanup mismatch: released=%d doneCalls=%d pendingPrep=%v",
				released.Load(), doneCalls, s.pendingPrep)
		}
	})

	t.Run("showing-endShare-preserves-done-for-shutdown", func(t *testing.T) {
		p, _ := newShareTestPlat(t)
		host := newFakeShareHost(t, false)
		const hwnd = 0x45
		var doneCalls int
		doneErr := platform.ErrUnsupported
		released := &atomic.Int32{}

		s := p.beginShare(context.Background(), hwnd, func(err error) {
			doneCalls++
			doneErr = err
		})
		p.presentShare(s, &winSharePrepared{
			title:     "t",
			text:      "handoff",
			onRelease: func() { released.Add(1) },
		}, host.getForWindow, func(uintptr) uint32 {
			host.dataRequested()
			return 0
		})
		// COM objects released synchronously when ShowShareUIForWindow returned, while
		// queued async done(nil) stays tracked until delivered or shutdown().
		if released.Load() != 1 || doneCalls != 0 || len(p.pendingShareReleases) != 1 {
			t.Fatalf("post-show state mismatch: released=%d doneCalls=%d pending=%d",
				released.Load(), doneCalls, len(p.pendingShareReleases))
		}
		p.shutdown()
		if released.Load() != 1 || doneCalls != 1 || doneErr != nil || len(p.pendingShareReleases) != 0 {
			t.Fatalf("shutdown after showing mismatch: released=%d done=(%d,%v) pending=%d",
				released.Load(), doneCalls, doneErr, len(p.pendingShareReleases))
		}
	})
}

func TestWin32ShareReentrantReleaseZeroDoubleRelease(t *testing.T) {
	p, drain := newShareTestPlat(t)
	host := newFakeShareHost(t, true)
	const hwnd = 0x46
	var doneCalls int
	var doneErr error
	released := &atomic.Int32{}
	pendingReleased := &atomic.Int32{}

	s := p.beginShare(context.Background(), hwnd, func(err error) {
		doneCalls++
		doneErr = err
	})
	prep := &winSharePrepared{
		title: "t",
		text:  "reentrant",
		onRelease: func() {
			released.Add(1)
			s.release()
		},
	}
	p.presentShare(s, prep, host.getForWindow, func(uintptr) uint32 { return 0 })
	host.dataRequested()

	if !s.attachPrepared(&winSharePrepared{
		title: "t",
		text:  "pending",
		onRelease: func() {
			pendingReleased.Add(1)
			s.release()
		},
	}) {
		t.Fatal("attachPrepared unexpectedly returned false")
	}

	// Simulate COM STA reentrancy during remove_ShareCompleted, remove_DataRequested,
	// and prep.onRelease: every COM/prep teardown must run strictly once.
	host.objs[fakePackage3].onRemove = func(*fakeWinRT) { s.release() }
	host.objs[fakeDTM].onRemove = func(*fakeWinRT) { s.release() }

	p.endShare(s, platform.ErrCanceled)
	drain()

	if released.Load() != 1 || pendingReleased.Load() != 1 ||
		host.objs[fakeDTM].removed.Load() != 1 ||
		host.objs[fakePackage3].removed.Load() != 1 ||
		host.objs[fakePackage4].removed.Load() != 1 ||
		doneCalls != 1 || !errors.Is(doneErr, platform.ErrCanceled) {
		t.Fatalf("reentrant release mismatch: released=%d pendingRel=%d removed=(dtm:%d p3:%d p4:%d) done=(%d,%v)",
			released.Load(), pendingReleased.Load(),
			host.objs[fakeDTM].removed.Load(), host.objs[fakePackage3].removed.Load(), host.objs[fakePackage4].removed.Load(),
			doneCalls, doneErr)
	}
}

type stubForeignWindow struct{ platform.Window }

func TestWin32ShellOwnerValidationAndStaleHWND(t *testing.T) {
	t.Run("owner-window-ui-thread-evaluation-and-platform-match", func(t *testing.T) {
		p := &plat{windows: make(map[uintptr]*window)}
		other := &plat{windows: make(map[uintptr]*window)}

		samePlatWin := &window{p: p, hwnd: 0x1234}
		unboundWin := &window{hwnd: 0x2345}
		foreignPlatWin := &window{p: other, hwnd: 0x3456}
		closedWin := &window{p: p, hwnd: 0x4567, closed: true}
		var typedNil *window

		if got := p.shellOwnerWindow(samePlatWin); got != 0x1234 {
			t.Fatalf("same-platform owner = %#x, want 0x1234", got)
		}
		if got := p.shellOwnerWindow(unboundWin); got != 0x2345 {
			t.Fatalf("nil-plat owner = %#x, want 0x2345", got)
		}
		if got := p.shellOwnerWindow(foreignPlatWin); got != 0 {
			t.Fatalf("cross-platform owner = %#x, want 0", got)
		}
		if got := p.shellOwnerWindow(closedWin); got != 0 {
			t.Fatalf("closed owner = %#x, want 0", got)
		}
		if got := p.shellOwnerWindow(nil); got != 0 {
			t.Fatalf("nil owner = %#x, want 0", got)
		}
		if got := p.shellOwnerWindow(typedNil); got != 0 {
			t.Fatalf("typed-nil owner = %#x, want 0", got)
		}
		if got := p.shellOwnerWindow(stubForeignWindow{}); got != 0 {
			t.Fatalf("foreign Window implementation = %#x, want 0", got)
		}

		// Owner HWND must be snapshotted on the UI thread before launching workers;
		// mutating w.closed/w.hwnd immediately after dispatch must neither race nor alter the snapshot.
		tmpFile := filepath.Join(t.TempDir(), "owner-race.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		var execHWND, trashHWND atomic.Uintptr
		var wg sync.WaitGroup
		wg.Add(3)
		p.shellExecHook = func(hwnd uintptr, _ string) error {
			execHWND.Store(hwnd)
			wg.Done()
			return nil
		}
		prevRecycle := recyclePathFn
		recyclePathFn = func(_ context.Context, hwnd uintptr, _ string) error {
			trashHWND.Store(hwnd)
			wg.Done()
			return nil
		}
		defer func() { recyclePathFn = prevRecycle }()

		liveWin := &window{p: p, hwnd: 0x5555}
		p.OpenURL(context.Background(), "https://example.com/snap", liveWin, func(error) {})
		p.OpenFile(context.Background(), tmpFile, liveWin, func(error) {})
		p.TrashFile(context.Background(), tmpFile, liveWin, func(error) {})
		liveWin.closed = true
		liveWin.hwnd = 0
		wg.Wait()
		if execHWND.Load() != 0x5555 || trashHWND.Load() != 0x5555 {
			t.Fatalf("snapshotted owner HWNDs = (exec:%#x trash:%#x), want (0x5555, 0x5555)",
				execHWND.Load(), trashHWND.Load())
		}
	})

	t.Run("stale-hwnd-cleared-before-real-win32-calls", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := findProcs(requiredProcs); err != nil {
			t.Fatalf("findProcs(requiredProcs): %v", err)
		}
		inst := call(procGetModuleHandleW, 0)
		if err := registerClasses(inst); err != nil {
			t.Fatalf("registerClasses: %v", err)
		}
		// Create and immediately destroy a real hidden HWND to obtain a genuine
		// non-zero destroyed handle (IsWindow == 0).
		deadHWND, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classHelper)), 0, wsPopup,
			0, 0, 1, 1, 0, 0, inst, 0)
		if deadHWND == 0 {
			t.Fatalf("CreateWindowExW: %v", err)
		}
		call(procDestroyWindow, deadHWND)
		if call(procIsWindow, deadHWND) != 0 {
			t.Fatalf("destroyed HWND %#x still reported valid by IsWindow", deadHWND)
		}

		// OpenFile with nil shellExecHook uses the default execShellTarget path, which
		// checks IsWindow and clears deadHWND to 0 before ShellExecuteExW. Using a
		// nonexistent file with SEE_MASK_FLAG_NO_UI avoids any UI dialog or app launch.
		p := &plat{windows: make(map[uintptr]*window)}
		staleWin := &window{p: p, hwnd: deadHWND}
		missing := filepath.Join(t.TempDir(), "nonexistent-ambi-shell-target.invalid")
		var openErr error
		p.OpenFile(context.Background(), missing, staleWin, func(err error) { openErr = err })
		waitWin32QueueLen(t, p, 1)
		drainWin32Posted(p)
		if openErr == nil {
			t.Fatal("OpenFile(default execShellTarget) succeeded for nonexistent path")
		}

		// TrashFile with default recyclePathFn checks IsWindow and clears deadHWND
		// to 0 before IFileOperation.
		trashTarget := filepath.Join(t.TempDir(), "stale-hwnd-trash.txt")
		if err := os.WriteFile(trashTarget, []byte("trash"), 0o600); err != nil {
			t.Fatal(err)
		}
		trashErr := errors.New("unset")
		p.TrashFile(context.Background(), trashTarget, staleWin, func(err error) { trashErr = err })
		waitWin32QueueLen(t, p, 1)
		drainWin32Posted(p)
		if trashErr != nil {
			t.Fatalf("TrashFile(default recyclePath) with stale HWND failed: %v", trashErr)
		}
		if _, err := os.Stat(trashTarget); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("recyclePath did not remove file: stat err=%v", err)
		}

		// revealInExplorer checks ShellCanceled right before SHOpenFolderAndSelectItems
		// without spawning an Explorer window.
		revealTarget := filepath.Join(t.TempDir(), "canceled-reveal.txt")
		if err := os.WriteFile(revealTarget, []byte("reveal"), 0o600); err != nil {
			t.Fatal(err)
		}
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := revealInExplorer(canceledCtx, revealTarget); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("revealInExplorer(canceled) = %v, want ErrCanceled", err)
		}

		// execShellTarget checks ShellCanceled after IsWindow and right before
		// ShellExecuteExW, returning ErrCanceled rather than a missing-file error.
		if err := execShellTarget(canceledCtx, deadHWND, missing); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("execShellTarget(canceled, deadHWND) = %v, want ErrCanceled", err)
		}
	})

	t.Run("exec-shell-target-honors-pre-call-cancel", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		missing := filepath.Join(t.TempDir(), "nonexistent-canceled-shell-target.invalid")
		if err := execShellTarget(canceledCtx, 0, missing); !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("execShellTarget(canceled) = %v, want ErrCanceled", err)
		}
	})
}
