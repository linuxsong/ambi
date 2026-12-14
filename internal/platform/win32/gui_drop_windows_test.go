//go:build windows

package win32

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestWin32ABIStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(shellExecuteInfoW{}); got != 112 {
			t.Fatalf("sizeof(SHELLEXECUTEINFOW) = %d, want 112", got)
		}
		if got := unsafe.Sizeof(formatETC{}); got != 32 {
			t.Fatalf("sizeof(FORMATETC) = %d, want 32", got)
		}
		if got := unsafe.Sizeof(stgMedium{}); got != 24 {
			t.Fatalf("sizeof(STGMEDIUM) = %d, want 24", got)
		}
	}
}

type winDragRecorder struct {
	*recorder
	events []platform.ExternalDragEvent
	reply  func(platform.ExternalDragEvent) platform.DragOperation
}

func (d *winDragRecorder) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	d.events = append(d.events, e)
	if d.reply != nil {
		return d.reply(e)
	}
	return platform.DragNone
}

func openDragTestWindow(h *harness, opts platform.WindowOptions, rec platform.Handler) *window {
	h.t.Helper()
	var pw platform.Window
	var err error
	h.do(func() { pw, err = h.p.NewWindow(opts, rec) })
	if err != nil {
		h.fatalf("NewWindow: %v", err)
	}
	return pw.(*window)
}

func TestGUILauncherContracts(t *testing.T) {
	runHarness(t, func(h *harness) {
		var sawHWND uintptr
		var sawTarget string
		h.do(func() {
			h.p.shellExecHook = func(hwnd uintptr, target string) error {
				sawHWND = hwnd
				sawTarget = target
				return nil
			}
		})
		defer h.do(func() { h.p.shellExecHook = nil })

		rec := &winDragRecorder{recorder: &recorder{}}
		w := openDragTestWindow(h, platform.WindowOptions{Title: "launch", Width: 200, Height: 120, Hidden: true}, rec)
		defer h.do(func() {
			if !w.closed {
				w.Close()
			}
		})

		doneCh := make(chan error, 4)
		h.do(func() {
			h.p.OpenURL(context.Background(), "https://example.com/test", w, func(err error) {
				if !h.p.onUIThread() {
					t.Error("OpenURL callback ran off UI thread")
				}
				doneCh <- err
			})
			if len(doneCh) > 0 {
				t.Error("OpenURL invoked callback synchronously")
			}
		})
		if err := <-doneCh; err != nil {
			t.Fatalf("OpenURL error = %v", err)
		}
		if sawHWND != w.hwnd || sawTarget != "https://example.com/test" {
			t.Fatalf("shellExecHook got (%#x, %q), want (%#x, %q)", sawHWND, sawTarget, w.hwnd, "https://example.com/test")
		}

		// Pre-canceled context never calls shellExecHook.
		sawTarget = ""
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		h.do(func() {
			h.p.OpenFile(canceledCtx, `C:\tmp\file.txt`, w, func(err error) {
				doneCh <- err
			})
		})
		if err := <-doneCh; !errors.Is(err, platform.ErrCanceled) || sawTarget != "" {
			t.Fatalf("pre-canceled OpenFile = (%v, %q), want ErrCanceled and no launch", err, sawTarget)
		}

		// Once the launch has started, a later cancellation does not replace
		// its real result, and done runs once.
		blockCh := make(chan struct{})
		releaseCh := make(chan struct{})
		hookDone := make(chan struct{})
		var calls atomic.Int32
		h.do(func() {
			h.p.shellExecHook = func(uintptr, string) error {
				defer close(hookDone)
				close(blockCh)
				<-releaseCh
				return nil
			}
		})
		ctx, cancelInflight := context.WithCancel(context.Background())
		h.do(func() {
			h.p.OpenURL(ctx, "https://example.com/slow", w, func(err error) {
				calls.Add(1)
				doneCh <- err
			})
		})
		<-blockCh
		cancelInflight()
		close(releaseCh)
		<-hookDone
		if err := <-doneCh; err != nil {
			t.Fatalf("started launch after cancel = %v, want its real result", err)
		}
		time.Sleep(30 * time.Millisecond)
		if calls.Load() != 1 || len(doneCh) != 0 {
			t.Fatalf("expected single callback on canceled launch, got %d", calls.Load())
		}
	})
}

const hrNotImplemented = 0x80004001

type testDataObjectCOM struct {
	vtable uintptr
	refs   uint32
	files  []string
}

var (
	testDataObjects   = map[uintptr][]string{}
	testDataObjMethod = [12]uintptr{
		windows.NewCallback(testDataObjQI),
		windows.NewCallback(testDataObjAddRef),
		windows.NewCallback(testDataObjRelease),
		windows.NewCallback(testDataObjGetData),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjQueryGetData),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
	}
	testDataObjVtable = sync.OnceValue(func() uintptr {
		if err := procCoTaskMemAlloc.Find(); err != nil {
			return 0
		}
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(testDataObjMethod))
		if ptr != 0 {
			*(*[12]uintptr)(addrPointer(ptr)) = testDataObjMethod
		}
		return ptr
	})
)

func newTestDataObject(files []string) comObject {
	vt := testDataObjVtable()
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(testDataObjectCOM{}))
	*(*testDataObjectCOM)(addrPointer(this)) = testDataObjectCOM{vtable: vt, refs: 1}
	if files != nil {
		testDataObjects[this] = files
	}
	return comObject(this)
}

func testDataObjQI(this, riid, out uintptr) uintptr {
	if out == 0 {
		return hrPointer
	}
	*(*uintptr)(addrPointer(out)) = 0
	if riid == 0 {
		return hrPointer
	}
	*(*uintptr)(addrPointer(out)) = this
	testDataObjAddRef(this)
	return 0
}

func testDataObjAddRef(this uintptr) uintptr {
	o := (*testDataObjectCOM)(addrPointer(this))
	o.refs++
	return uintptr(o.refs)
}

func testDataObjRelease(this uintptr) uintptr {
	o := (*testDataObjectCOM)(addrPointer(this))
	o.refs--
	if o.refs != 0 {
		return uintptr(o.refs)
	}
	delete(testDataObjects, this)
	call(procCoTaskMemFree, this)
	return 0
}

func testDataObjNotImpl(uintptr) uintptr { return hrNotImplemented }

func testDataObjQueryGetData(this, pFormatETC uintptr) uintptr {
	if pFormatETC == 0 {
		return hrPointer
	}
	fe := (*formatETC)(addrPointer(pFormatETC))
	if fe.cfFormat != cfHDrop || fe.tymed&tymedHGlobal == 0 {
		return hrNoInterface
	}
	if _, ok := testDataObjects[this]; !ok {
		return hrNoInterface
	}
	return 0
}

func testDataObjGetData(this, pFormatETC, pMedium uintptr) uintptr {
	if pFormatETC == 0 || pMedium == 0 {
		return hrPointer
	}
	if hr := testDataObjQueryGetData(this, pFormatETC); hr != 0 {
		return hr
	}
	raw := encodeHDROP(testDataObjects[this])
	hg := call(procGlobalAlloc, ghnd, uintptr(max(len(raw), 1)))
	if hg == 0 {
		return hrOutOfMemory
	}
	ptr := call(procGlobalLock, hg)
	copy(unsafe.Slice((*byte)(addrPointer(ptr)), len(raw)), raw)
	call(procGlobalUnlock, hg)
	*(*stgMedium)(addrPointer(pMedium)) = stgMedium{tymed: tymedHGlobal, hGlobal: hg}
	return 0
}

func TestGUIExternalDropCOMTarget(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("COM IDropTarget vtable test expects 64-bit POINTL argument packing")
	}
	runHarness(t, func(h *harness) {
		slotsBefore := len(dropTargetSlots) - len(dropTargetFree)
		rec := &winDragRecorder{
			recorder: &recorder{},
			reply: func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave || e.Formats&platform.ClipboardFiles == 0 {
					return platform.DragNone
				}
				return platform.DragCopy
			},
		}
		w := openDragTestWindow(h, platform.WindowOptions{Title: "drop", Width: 320, Height: 240, Hidden: true}, rec)
		if w.drop == nil || w.drop.obj == 0 {
			h.fatalf("window did not register IDropTarget")
		}

		emptyObj := newTestDataObject(nil)
		filesObj := newTestDataObject([]string{`C:\temp\a b.txt`, `C:\temp\中文.md`})
		defer h.do(func() {
			emptyObj.release()
			filesObj.release()
		})

		h.do(func() {
			pt := point{x: 64, y: 48}
			call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&pt)))
			ptArg := uintptr(uint32(pt.x)) | uintptr(uint32(pt.y))<<32

			// Non-file IDataObject must yield DROPEFFECT_NONE.
			eff := dropEffectCopy
			w.drop.obj.call(3, uintptr(emptyObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone || len(rec.events) != 1 || rec.events[0].Formats != 0 {
				t.Errorf("non-file DragEnter = (eff=%d, events=%+v)", eff, rec.events)
			}

			// Valid CF_HDROP IDataObject: DragEnter -> DragOver -> DragLeave -> DragEnter -> Drop.
			rec.events = nil
			eff = dropEffectCopy | dropEffectLink
			w.drop.obj.call(3, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectCopy {
				t.Errorf("DragEnter effect = %d, want %d", eff, dropEffectCopy)
			}
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(4, 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectCopy {
				t.Errorf("DragOver effect = %d, want %d", eff, dropEffectCopy)
			}
			w.drop.obj.call(5)

			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			eff = dropEffectCopy
			w.drop.obj.call(6, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectCopy {
				t.Errorf("Drop effect = %d, want %d", eff, dropEffectCopy)
			}

			if len(rec.events) != 5 {
				t.Fatalf("expected 5 drag events, got %d: %+v", len(rec.events), rec.events)
			}
			wantX, wantY := w.logical(point{x: 64, y: 48})
			if math.Abs(float64(rec.events[0].X-wantX)) > 0.5 || math.Abs(float64(rec.events[0].Y-wantY)) > 0.5 {
				t.Errorf("DragEnter logical = (%v, %v), want (%v, %v)", rec.events[0].X, rec.events[0].Y, wantX, wantY)
			}
			if rec.events[2].Kind != platform.ExternalDragLeave {
				t.Errorf("DragLeave event = %+v", rec.events[2])
			}
			dropEv := rec.events[4]
			if dropEv.Kind != platform.ExternalDragDrop || !reflect.DeepEqual(dropEv.Data.Files, []string{`C:\temp\a b.txt`, `C:\temp\中文.md`}) {
				t.Errorf("Drop event = %+v", dropEv)
			}

			// Move-only file drags must be rejected during DragEnter, DragOver, and Drop.
			eff = dropEffectMove
			w.drop.obj.call(3, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone {
				t.Errorf("Move-only DragEnter effect = %d, want %d", eff, dropEffectNone)
			}
			eff = dropEffectMove
			w.drop.obj.call(4, 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone {
				t.Errorf("Move-only DragOver effect = %d, want %d", eff, dropEffectNone)
			}
			eff = dropEffectMove
			w.drop.obj.call(6, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone {
				t.Errorf("Move-only Drop effect = %d, want %d", eff, dropEffectNone)
			}

			// Rejected Copy drop (handler returns DragNone) must yield DROPEFFECT_NONE.
			origReply := rec.reply
			rec.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragDrop {
					return platform.DragNone
				}
				return platform.DragCopy
			}
			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			eff = dropEffectCopy
			w.drop.obj.call(6, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone {
				t.Errorf("rejected Copy Drop effect = %d, want %d", eff, dropEffectNone)
			}
			rec.reply = origReply

			// Close mid-hover must emit ExternalDragLeave and release IDropTarget slot.
			rec.events = nil
			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(filesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			w.Close()
			if len(rec.events) != 2 || rec.events[1].Kind != platform.ExternalDragLeave {
				t.Errorf("Close mid-drag events = %+v, want [Move Leave]", rec.events)
			}
		})

		h.do(func() {
			if active := len(dropTargetSlots) - len(dropTargetFree); active != slotsBefore {
				t.Errorf("leaked dropTarget slots: before=%d after=%d", slotsBefore, active)
			}
		})
	})
}

type richDropEntry struct {
	cf        uint32
	data      []byte
	zeroAlloc bool
}

type richDropState struct {
	entries []richDropEntry
}

type richEnumState struct {
	entries []richDropEntry
	idx     int
}

type testRichEnumCOM struct {
	vtable uintptr
	refs   uint32
}

var (
	testRichDropStates = map[uintptr]*richDropState{}
	testRichEnumStates = map[uintptr]*richEnumState{}

	testRichDataMethod = [12]uintptr{
		windows.NewCallback(testRichObjQI),
		windows.NewCallback(testRichObjAddRef),
		windows.NewCallback(testRichObjRelease),
		windows.NewCallback(testRichObjGetData),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testRichObjQueryGetData),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testRichObjEnumFormatEtc),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testDataObjNotImpl),
	}
	testRichEnumMethod = [7]uintptr{
		windows.NewCallback(testRichEnumQI),
		windows.NewCallback(testRichEnumAddRef),
		windows.NewCallback(testRichEnumRelease),
		windows.NewCallback(testRichEnumNext),
		windows.NewCallback(testDataObjNotImpl),
		windows.NewCallback(testRichEnumReset),
		windows.NewCallback(testDataObjNotImpl),
	}
	testRichDataVtable = sync.OnceValue(func() uintptr {
		if err := procCoTaskMemAlloc.Find(); err != nil {
			return 0
		}
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(testRichDataMethod))
		if ptr != 0 {
			*(*[12]uintptr)(addrPointer(ptr)) = testRichDataMethod
		}
		return ptr
	})
	testRichEnumVtable = sync.OnceValue(func() uintptr {
		if err := procCoTaskMemAlloc.Find(); err != nil {
			return 0
		}
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(testRichEnumMethod))
		if ptr != 0 {
			*(*[7]uintptr)(addrPointer(ptr)) = testRichEnumMethod
		}
		return ptr
	})
)

func newTestRichDataObject(entries []richDropEntry) comObject {
	vt := testRichDataVtable()
	this := call(procCoTaskMemAlloc, unsafe.Sizeof(testDataObjectCOM{}))
	*(*testDataObjectCOM)(addrPointer(this)) = testDataObjectCOM{vtable: vt, refs: 1}
	testRichDropStates[this] = &richDropState{entries: entries}
	return comObject(this)
}

func testRichObjQI(this, riid, out uintptr) uintptr {
	if out == 0 || riid == 0 {
		return hrPointer
	}
	*(*uintptr)(addrPointer(out)) = this
	testRichObjAddRef(this)
	return 0
}

func testRichObjAddRef(this uintptr) uintptr {
	o := (*testDataObjectCOM)(addrPointer(this))
	o.refs++
	return uintptr(o.refs)
}

func testRichObjRelease(this uintptr) uintptr {
	o := (*testDataObjectCOM)(addrPointer(this))
	o.refs--
	if o.refs != 0 {
		return uintptr(o.refs)
	}
	delete(testRichDropStates, this)
	call(procCoTaskMemFree, this)
	return 0
}

func testRichObjQueryGetData(this, pFormatETC uintptr) uintptr {
	if pFormatETC == 0 {
		return hrPointer
	}
	fe := (*formatETC)(addrPointer(pFormatETC))
	if fe.tymed != 0 && fe.tymed&tymedHGlobal == 0 {
		return hrNoInterface
	}
	st := testRichDropStates[this]
	if st == nil {
		return hrNoInterface
	}
	for _, e := range st.entries {
		if e.cf == uint32(fe.cfFormat) {
			return 0
		}
	}
	return hrNoInterface
}

func testRichObjGetData(this, pFormatETC, pMedium uintptr) uintptr {
	if pFormatETC == 0 || pMedium == 0 {
		return hrPointer
	}
	fe := (*formatETC)(addrPointer(pFormatETC))
	if fe.tymed != 0 && fe.tymed&tymedHGlobal == 0 {
		return hrNoInterface
	}
	st := testRichDropStates[this]
	if st == nil {
		return hrNoInterface
	}
	for _, e := range st.entries {
		if e.cf == uint32(fe.cfFormat) {
			allocSize := uintptr(max(len(e.data), 1))
			if e.zeroAlloc {
				allocSize = 0
			}
			hg := call(procGlobalAlloc, ghnd, allocSize)
			if hg == 0 {
				return hrOutOfMemory
			}
			if allocSize > 0 {
				ptr := call(procGlobalLock, hg)
				copy(unsafe.Slice((*byte)(addrPointer(ptr)), len(e.data)), e.data)
				call(procGlobalUnlock, hg)
			}
			*(*stgMedium)(addrPointer(pMedium)) = stgMedium{tymed: tymedHGlobal, hGlobal: hg}
			return 0
		}
	}
	return hrNoInterface
}

func testRichObjEnumFormatEtc(this, dir, ppEnum uintptr) uintptr {
	if ppEnum == 0 {
		return hrPointer
	}
	*(*uintptr)(addrPointer(ppEnum)) = 0
	if dir != datadirGet {
		return hrNotImplemented
	}
	st := testRichDropStates[this]
	if st == nil {
		return hrNoInterface
	}
	enumThis := call(procCoTaskMemAlloc, unsafe.Sizeof(testRichEnumCOM{}))
	*(*testRichEnumCOM)(addrPointer(enumThis)) = testRichEnumCOM{vtable: testRichEnumVtable(), refs: 1}
	testRichEnumStates[enumThis] = &richEnumState{entries: st.entries}
	*(*uintptr)(addrPointer(ppEnum)) = enumThis
	return 0
}

func testRichEnumQI(this, riid, out uintptr) uintptr {
	if out == 0 || riid == 0 {
		return hrPointer
	}
	*(*uintptr)(addrPointer(out)) = this
	testRichEnumAddRef(this)
	return 0
}

func testRichEnumAddRef(this uintptr) uintptr {
	o := (*testRichEnumCOM)(addrPointer(this))
	o.refs++
	return uintptr(o.refs)
}

func testRichEnumRelease(this uintptr) uintptr {
	o := (*testRichEnumCOM)(addrPointer(this))
	o.refs--
	if o.refs != 0 {
		return uintptr(o.refs)
	}
	delete(testRichEnumStates, this)
	call(procCoTaskMemFree, this)
	return 0
}

func testRichEnumReset(this uintptr) uintptr {
	if st := testRichEnumStates[this]; st != nil {
		st.idx = 0
	}
	return 0
}

func testRichEnumNext(this, celt, rgelt, pceltFetched uintptr) uintptr {
	st := testRichEnumStates[this]
	if st == nil || rgelt == 0 || celt == 0 {
		return hrPointer
	}
	if st.idx >= len(st.entries) {
		if pceltFetched != 0 {
			*(*uint32)(addrPointer(pceltFetched)) = 0
		}
		return 1
	}
	*(*formatETC)(addrPointer(rgelt)) = hglobalFormatETC(st.entries[st.idx].cf)
	st.idx++
	if pceltFetched != 0 {
		*(*uint32)(addrPointer(pceltFetched)) = 1
	}
	return 0
}

func TestGUIExternalDropMultiFormatCOMTarget(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("COM IDropTarget vtable test expects 64-bit POINTL argument packing")
	}
	runHarness(t, func(h *harness) {
		slotsBefore := len(dropTargetSlots) - len(dropTargetFree)
		rec := &winDragRecorder{
			recorder: &recorder{},
			reply: func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave {
					return platform.DragNone
				}
				if e.Allowed&platform.DragMove != 0 {
					return platform.DragMove
				}
				return platform.DragCopy
			},
		}
		w := openDragTestWindow(h, platform.WindowOptions{Title: "rich-drop", Width: 320, Height: 240, Hidden: true}, rec)

		var fmts winClipboardFormats
		var prefDropID, customID, shellLoopID, dropDescID uint32
		h.do(func() {
			fmts.ensure()
			prefDropID = registerClipboardFormat("Preferred DropEffect")
			customID = registerClipboardFormat("application/x-ambi-drop")
			shellLoopID = registerClipboardFormat("InShellDragLoop")
			dropDescID = registerClipboardFormat("DropDescription")
		})
		cfHTMLBytes, err := encodeCFHTML("<p>Drop <em>HTML</em></p>")
		if err != nil {
			t.Fatal(err)
		}
		textUTF16, err := windows.UTF16FromString("drop text")
		if err != nil {
			t.Fatal(err)
		}
		urlUTF16, err := windows.UTF16FromString("https://ambi.invalid/drop")
		if err != nil {
			t.Fatal(err)
		}

		richObj := newTestRichDataObject([]richDropEntry{
			{cf: cfUnicodeText, data: unsafe.Slice((*byte)(unsafe.Pointer(&textUTF16[0])), len(textUTF16)*2)},
			{cf: fmts.html, data: cfHTMLBytes},
			{cf: fmts.urlW, data: unsafe.Slice((*byte)(unsafe.Pointer(&urlUTF16[0])), len(urlUTF16)*2)},
			{cf: prefDropID, data: []byte{byte(dropEffectCopy), 0, 0, 0}},
			{cf: customID, data: []byte{9, 8, 7}},
		})
		tooBigObj := newTestRichDataObject([]richDropEntry{
			{cf: fmts.html, data: bytes.Repeat([]byte("a"), platform.MaxDataPackageBytes+maxCFHTMLEnvelope+1)},
		})
		partialOversizedObj := newTestRichDataObject([]richDropEntry{
			{cf: fmts.html, data: bytes.Repeat([]byte("a"), platform.MaxDataPackageBytes+maxCFHTMLEnvelope+1)},
			{cf: cfUnicodeText, data: unsafe.Slice((*byte)(unsafe.Pointer(&textUTF16[0])), len(textUTF16)*2)},
		})
		mixedFilesObj := newTestRichDataObject([]richDropEntry{
			{cf: cfHDrop, data: encodeHDROP([]string{`C:\temp\mixed.txt`})},
			{cf: cfUnicodeText, data: unsafe.Slice((*byte)(unsafe.Pointer(&textUTF16[0])), len(textUTF16)*2)},
			{cf: shellLoopID, data: []byte{1, 0, 0, 0}},
			{cf: dropDescID, data: []byte{0, 0, 0, 0}},
		})
		mixedFilesURLsObj := newTestRichDataObject([]richDropEntry{
			{cf: cfHDrop, data: encodeHDROP([]string{`C:\temp\linked.txt`})},
			{cf: fmts.urlW, data: unsafe.Slice((*byte)(unsafe.Pointer(&urlUTF16[0])), len(urlUTF16)*2)},
		})
		uriListObj := newTestRichDataObject([]richDropEntry{
			{cf: fmts.uriList, data: []byte("https://ambi.invalid/uri\r\n")},
		})
		zeroCustomObj := newTestRichDataObject([]richDropEntry{
			{cf: customID, zeroAlloc: true},
			{cf: cfUnicodeText, data: unsafe.Slice((*byte)(unsafe.Pointer(&textUTF16[0])), len(textUTF16)*2)},
		})
		defer h.do(func() {
			richObj.release()
			tooBigObj.release()
			partialOversizedObj.release()
			mixedFilesObj.release()
			mixedFilesURLsObj.release()
			uriListObj.release()
			zeroCustomObj.release()
		})

		h.do(func() {
			pt := point{x: 32, y: 24}
			call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&pt)))
			ptArg := uintptr(uint32(pt.x)) | uintptr(uint32(pt.y))<<32

			// Non-file multi-format drop allows Move.
			eff := dropEffectCopy | dropEffectMove
			w.drop.obj.call(3, uintptr(richObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove {
				t.Errorf("rich DragEnter effect = %d, want %d", eff, dropEffectMove)
			}
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(6, uintptr(richObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove {
				t.Errorf("rich Drop effect = %d, want %d", eff, dropEffectMove)
			}
			if len(rec.events) != 2 {
				t.Fatalf("expected 2 drag events, got %d", len(rec.events))
			}
			wantMask := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardURLs | platform.ClipboardCustom
			if rec.events[0].Formats != wantMask {
				t.Errorf("rich DragEnter Formats = %b, want %b", rec.events[0].Formats, wantMask)
			}
			d := rec.events[1].Data
			if d.Text != "drop text" || d.HTML != "<p>Drop <em>HTML</em></p>" ||
				!reflect.DeepEqual(d.URLs, []string{"https://ambi.invalid/drop"}) ||
				len(d.Custom) != 1 || !bytes.Equal(d.Custom["application/x-ambi-drop"], []byte{9, 8, 7}) {
				t.Errorf("rich Drop Data = %+v", d)
			}

			// Oversized-only payload aborts cleanly with Leave and DROPEFFECT_NONE.
			rec.events = nil
			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(tooBigObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			eff = dropEffectCopy
			w.drop.obj.call(6, uintptr(tooBigObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectNone {
				t.Errorf("oversized Drop effect = %d, want DROPEFFECT_NONE", eff)
			}
			if len(rec.events) != 2 || rec.events[1].Kind != platform.ExternalDragLeave {
				t.Errorf("oversized Drop events = %+v, want [Move Leave]", rec.events)
			}

			// Mixed partial-oversized payload still delivers valid sibling formats.
			rec.events = nil
			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(partialOversizedObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			eff = dropEffectCopy
			w.drop.obj.call(6, uintptr(partialOversizedObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectCopy || len(rec.events) != 2 || rec.events[1].Data.Text != "drop text" || rec.events[1].Data.HTML != "" {
				t.Errorf("partial oversized Drop = (eff=%d, events=%+v)", eff, rec.events)
			}

			// Mixed Files+Text filters Shell helper formats and allows Move.
			rec.events = nil
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(3, uintptr(mixedFilesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove {
				t.Errorf("mixed Files+Text DragEnter effect = %d, want DROPEFFECT_MOVE", eff)
			}
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(6, uintptr(mixedFilesObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove || len(rec.events) != 2 {
				t.Fatalf("mixed Files+Text Drop = (eff=%d, events=%+v)", eff, rec.events)
			}
			wantMixedMask := platform.ClipboardFiles | platform.ClipboardText
			if rec.events[0].Formats != wantMixedMask || rec.events[1].Data.Text != "drop text" || len(rec.events[1].Data.Files) != 1 || len(rec.events[1].Data.Custom) != 0 {
				t.Errorf("mixed Files+Text = (formats=%b, data=%+v)", rec.events[0].Formats, rec.events[1].Data)
			}

			// Mixed Files+URLs permits DragLink, and text/uri-list-only web URL permits DragMove.
			origReply := rec.reply
			rec.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave {
					return platform.DragNone
				}
				if e.Allowed&platform.DragLink != 0 {
					return platform.DragLink
				}
				if e.Allowed&platform.DragMove != 0 {
					return platform.DragMove
				}
				return platform.DragCopy
			}
			rec.events = nil
			eff = dropEffectCopy | dropEffectLink
			w.drop.obj.call(3, uintptr(mixedFilesURLsObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectLink {
				t.Errorf("mixed Files+URLs DragEnter effect = %d, want DROPEFFECT_LINK", eff)
			}
			eff = dropEffectCopy | dropEffectLink
			w.drop.obj.call(6, uintptr(mixedFilesURLsObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectLink || len(rec.events) != 2 || len(rec.events[1].Data.Files) != 1 || len(rec.events[1].Data.URLs) != 1 {
				t.Errorf("mixed Files+URLs Drop = (eff=%d, events=%+v)", eff, rec.events)
			}

			rec.events = nil
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(3, uintptr(uriListObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove {
				t.Errorf("uriList DragEnter effect = %d, want DROPEFFECT_MOVE", eff)
			}
			eff = dropEffectCopy | dropEffectMove
			w.drop.obj.call(6, uintptr(uriListObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectMove || len(rec.events) != 2 || len(rec.events[1].Data.URLs) != 1 {
				t.Errorf("uriList Drop = (eff=%d, events=%+v)", eff, rec.events)
			}
			rec.reply = origReply

			// Zero-byte custom HGLOBAL allocation does not abort sibling CF_UNICODETEXT.
			rec.events = nil
			eff = dropEffectCopy
			w.drop.obj.call(3, uintptr(zeroCustomObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			eff = dropEffectCopy
			w.drop.obj.call(6, uintptr(zeroCustomObj), 0, ptArg, uintptr(unsafe.Pointer(&eff)))
			if eff != dropEffectCopy || len(rec.events) != 2 || rec.events[1].Data.Text != "drop text" || len(rec.events[1].Data.Custom) != 0 {
				t.Errorf("zeroCustom Drop = (eff=%d, events=%+v)", eff, rec.events)
			}

			w.Close()
			if len(testRichEnumStates) != 0 {
				t.Errorf("leaked IEnumFORMATETC COM objects: %d", len(testRichEnumStates))
			}
		})

		h.do(func() {
			if active := len(dropTargetSlots) - len(dropTargetFree); active != slotsBefore {
				t.Errorf("leaked dropTarget slots: before=%d after=%d", slotsBefore, active)
			}
		})
	})
}
