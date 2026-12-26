//go:build windows && (amd64 || arm64)

package win32

import (
	"encoding/binary"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	uiaAllEnabledNodeMask uint32 = (1 << uiaNodeSlotCount) - 1

	uiaPatternText       uintptr = 10014
	uiaAttrForeground    int32   = 40008
	uiaVtblTextRangePt           = 3
	uiaVtblTextDocRange          = 7
	uiaVtblTRFindAttr            = 7
	uiaVtblTRFindText            = 8
	uiaVtblTRGetChildren         = 20
	uiaVtblElemArrLen            = 3

	uiaProviderValueSet   = 3
	uiaProviderRangeSet   = 3
	uiaProviderElemFromPt = 3
	uiaProviderTRFromPt   = 6
	uiaProviderTRFindAttr = 7
	uiaProviderTRFindText = 8
	uiaProviderTRGetText  = 12
	uiaProviderTRMove     = 13
)

var (
	iidUIATextPatternClient = windows.GUID{
		Data1: 0x32eba289, Data2: 0x3583, Data3: 0x42c9,
		Data4: [8]byte{0x9c, 0x59, 0x3b, 0x6d, 0x9a, 0x1e, 0x9b, 0x6a},
	}
	procUiaTestSysAllocStringLen = uiaABIOleAut32.NewProc("SysAllocStringLen")
)

type uiaSpikeNode struct {
	mu sync.Mutex

	hwnd      uintptr
	optVal    int32
	panicHook func(stage string)

	lastElemPtX   float64
	lastElemPtY   float64
	lastRangeVal  float64
	lastValueStr  string
	lastValueOK   bool
	lastTRPtX     float64
	lastTRPtY     float64
	docRangeObj   *uiaSpikeRange
	providerCalls int
}

func (n *uiaSpikeNode) maybePanic(stage string) {
	n.mu.Lock()
	fn := n.panicHook
	n.mu.Unlock()
	if fn != nil {
		fn(stage)
	}
}

func (n *uiaSpikeNode) providerOptions() int32 {
	n.maybePanic("options")
	n.mu.Lock()
	defer n.mu.Unlock()
	n.providerCalls++
	if n.optVal != 0 {
		return n.optVal
	}
	return uiaProviderOptionsStandard
}

func (n *uiaSpikeNode) propertyValue(propID int32, out *uiaVariant) uint32 {
	out.vt = 0x5678
	out.data[0] = 0xAA
	n.maybePanic("variant")
	n.mu.Lock()
	defer n.mu.Unlock()
	if propID == 30003 { // UIA_ControlTypePropertyId
		out.vt = uiaVariantTypeI4
		binary.LittleEndian.PutUint32(out.data[:4], 50032) // Window
		return 0
	}
	if propID == 30005 { // UIA_NamePropertyId
		b := uiaAllocBSTR("stage0-window")
		out.vt = uiaVariantTypeBSTR
		binary.LittleEndian.PutUint64(out.data[:8], uint64(b))
		return 0
	}
	*out = uiaVariant{}
	return 0
}

func (n *uiaSpikeNode) hostRawElementProvider(out *uintptr) uint32 {
	*out = 0xCAFEBABE
	n.maybePanic("ptr")
	n.mu.Lock()
	hwnd := n.hwnd
	n.mu.Unlock()
	if hwnd == 0 || procUiaHostProviderFromHwnd.Find() != nil {
		*out = 0
		return 0
	}
	return uint32(call(procUiaHostProviderFromHwnd, hwnd, uintptr(unsafe.Pointer(out))))
}

func (n *uiaSpikeNode) boundingRect(out *uiaRect) uint32 {
	*out = uiaRect{left: 9, top: 8, width: 7, height: 6}
	n.maybePanic("rect")
	*out = uiaRect{left: 10, top: 20, width: 300, height: 200}
	return 0
}

func (n *uiaSpikeNode) fragmentRoot(base uintptr, out *uintptr) uint32 {
	if uiaNodeAddRefBase(base) == 0 {
		return hrUIAElementNotAvailable
	}
	*out = base + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0))
	return 0
}

func (n *uiaSpikeNode) elementProviderFromPoint(base uintptr, x, y float64, out *uintptr) uint32 {
	n.mu.Lock()
	n.lastElemPtX = x
	n.lastElemPtY = y
	n.mu.Unlock()
	if uiaNodeAddRefBase(base) == 0 {
		return hrUIAElementNotAvailable
	}
	*out = base + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0))
	return 0
}

func (n *uiaSpikeNode) rangeValueSetValue(val float64) uint32 {
	n.mu.Lock()
	n.lastRangeVal = val
	n.mu.Unlock()
	return 0
}

func (n *uiaSpikeNode) rangeValueGetValue(out *float64) uint32 {
	*out = 999.5
	n.maybePanic("f64")
	n.mu.Lock()
	*out = n.lastRangeVal
	n.mu.Unlock()
	return 0
}

func (n *uiaSpikeNode) valueSetValue(val string, valid bool) uint32 {
	n.mu.Lock()
	n.lastValueStr = val
	n.lastValueOK = valid
	n.mu.Unlock()
	if !valid {
		return uiaEInvalidArg
	}
	return 0
}

func (n *uiaSpikeNode) valueGetValue(out *uintptr) uint32 {
	n.mu.Lock()
	s := n.lastValueStr
	n.mu.Unlock()
	*out = uiaAllocBSTR(s)
	return 0
}

func (n *uiaSpikeNode) newRange() (uintptr, uint32) {
	n.mu.Lock()
	rng := n.docRangeObj
	n.mu.Unlock()
	if rng == nil {
		return 0, uiaEFail
	}
	rBase, err := newUIATextRangeCOM(rng)
	if err != nil {
		return 0, uiaEOutOfMemory
	}
	return rBase, 0
}

func (n *uiaSpikeNode) textRangeFromPoint(x, y float64, out *uintptr) uint32 {
	n.mu.Lock()
	n.lastTRPtX = x
	n.lastTRPtY = y
	n.mu.Unlock()
	rBase, hr := n.newRange()
	if failed(hr) {
		return hr
	}
	*out = rBase
	return 0
}

func (n *uiaSpikeNode) textGetDocumentRange(out *uintptr) uint32 {
	rBase, hr := n.newRange()
	if failed(hr) {
		return hr
	}
	*out = rBase
	return 0
}

func (n *uiaSpikeNode) textGetCaretRange(isActive *int32, out *uintptr) uint32 {
	*isActive = 1
	rBase, hr := n.newRange()
	if failed(hr) {
		*isActive = 0
		return hr
	}
	*out = rBase
	return 0
}

type uiaSpikeRange struct {
	mu sync.Mutex

	lastAttrID     int32
	lastAttrVar    uiaVariant
	lastBackward   bool
	lastFindText   string
	lastIgnoreCase bool
	lastMaxLen     int32
	lastMoveUnit   int32
	lastMoveCount  int32
	findCalls      int
	childrenCalls  int
}

func (r *uiaSpikeRange) findAttribute(attrID int32, val uiaVariant, backward bool, out *uintptr) uint32 {
	r.mu.Lock()
	r.lastAttrID = attrID
	r.lastAttrVar = val
	r.lastBackward = backward
	r.findCalls++
	r.mu.Unlock()
	rBase, err := newUIATextRangeCOM(r)
	if err != nil {
		return uiaEOutOfMemory
	}
	*out = rBase
	return 0
}

func (r *uiaSpikeRange) findText(text string, backward, ignoreCase bool, out *uintptr) uint32 {
	r.mu.Lock()
	r.lastFindText = text
	r.lastBackward = backward
	r.lastIgnoreCase = ignoreCase
	r.mu.Unlock()
	rBase, err := newUIATextRangeCOM(r)
	if err != nil {
		return uiaEOutOfMemory
	}
	*out = rBase
	return 0
}

func (r *uiaSpikeRange) getBoundingRectangles(out *uintptr) uint32 {
	sa, hr := uiaAllocEmptyUnknownSafeArray()
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (r *uiaSpikeRange) getEnclosingElement(out *uintptr) uint32 {
	*out = 0
	return 0
}

func (r *uiaSpikeRange) getText(maxLength int32, out *uintptr) uint32 {
	r.mu.Lock()
	r.lastMaxLen = maxLength
	r.mu.Unlock()
	*out = uiaAllocBSTR("stage0")
	return 0
}

func (r *uiaSpikeRange) move(unit, count int32, moved *int32) uint32 {
	r.mu.Lock()
	r.lastMoveUnit = unit
	r.lastMoveCount = count
	r.mu.Unlock()
	*moved = count
	return 0
}

func (r *uiaSpikeRange) getChildren(out *uintptr) uint32 {
	r.mu.Lock()
	r.childrenCalls++
	r.mu.Unlock()
	sa, hr := uiaAllocEmptyUnknownSafeArray()
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func uiaAssertPoolsEmpty(t *testing.T) {
	t.Helper()
	if n, r := uiaNodePool.activeCount(), uiaTextRangePool.activeCount(); n != 0 || r != 0 {
		t.Fatalf("COM pools leaked: nodes=%d ranges=%d", n, r)
	}
}

func TestUIAStage0LayoutsAndCallbackBudget(t *testing.T) {
	t.Logf("runtime.GOARCH=%s uiaCallbackSlotCount=%d", runtime.GOARCH, uiaCallbackSlotCount())
	if unsafe.Sizeof(uiaNodeCOM{}) != 160 || unsafe.Sizeof(uiaTextRangeCOM{}) != 24 ||
		unsafe.Sizeof(uiaVariant{}) != 24 || unsafe.Sizeof(uiaPoint{}) != 16 || unsafe.Sizeof(uiaRect{}) != 32 {
		t.Fatalf("unexpected ABI struct sizes")
	}
	wantSlots := 135
	if runtime.GOARCH == "arm64" {
		wantSlots = 1
	}
	if got := uiaCallbackSlotCount(); got != wantSlots {
		t.Fatalf("uiaCallbackSlotCount() = %d on %s, want %d", got, runtime.GOARCH, wantSlots)
	}
	checkUIAStage0ArchLayout(t)

	node := &uiaSpikeNode{}
	base, err := newUIANodeCOM(uiaAllEnabledNodeMask, node)
	if err != nil {
		t.Fatal(err)
	}
	own := (*uiaNodeCOM)(addrPointer(base))
	if own.vtables[uiaSlotScrollPlaceholder] != 0 || own.vtables[uiaSlotScrollItemPlaceholder] != 0 || own.reserved != 0 {
		t.Fatalf("reserved slots/padding not zero: slot10=%#x slot11=%#x reserved=%#x",
			own.vtables[uiaSlotScrollPlaceholder], own.vtables[uiaSlotScrollItemPlaceholder], own.reserved)
	}
	uiaNodeReleaseBase(base)

	rBase, err := newUIATextRangeCOM(&uiaSpikeRange{})
	if err != nil {
		t.Fatal(err)
	}
	rOwn := (*uiaTextRangeCOM)(addrPointer(rBase))
	if rOwn.pad != 0 {
		t.Fatalf("uiaTextRangeCOM.pad = %#x, want 0", rOwn.pad)
	}
	uiaRangeReleaseBase(rBase)
	uiaAssertPoolsEmpty(t)
}

func TestUIAStage0MultiInterfaceIdentityAndSlots(t *testing.T) {
	// Not parallel: swaps package-level uiaNoteExternalEvent hook.
	var axEvents atomic.Int64
	prevNote := uiaNoteExternalEvent
	uiaNoteExternalEvent = func(kind platform.ExternalEventKind) {
		if kind != platform.ExternalEventAccessibility {
			t.Errorf("unexpected external event kind %v", kind)
		}
		axEvents.Add(1)
	}
	defer func() { uiaNoteExternalEvent = prevNote }()

	base, err := newUIANodeCOM(uiaAllEnabledNodeMask, &uiaSpikeNode{})
	if err != nil {
		t.Fatal(err)
	}
	root := comObject(base)

	iids := []struct {
		name string
		slot int
		iid  windows.GUID
	}{
		{"Simple", 0, iidUIARawElementProviderSimple},
		{"Fragment", 1, iidUIARawElementProviderFragment},
		{"FragmentRoot", 2, iidUIARawElementProviderFragmentRoot},
		{"Invoke", 3, iidUIAInvokeProvider},
		{"Toggle", 4, iidUIAToggleProvider},
		{"Selection", 5, iidUIASelectionProvider},
		{"SelectionItem", 6, iidUIASelectionItemProvider},
		{"ExpandCollapse", 7, iidUIAExpandCollapseProvider},
		{"Value", 8, iidUIAValueProvider},
		{"RangeValue", 9, iidUIARangeValueProvider},
		{"Grid", 12, iidUIAGridProvider},
		{"GridItem", 13, iidUIAGridItemProvider},
		{"Table", 14, iidUIATableProvider},
		{"TableItem", 15, iidUIATableItemProvider},
		{"Window", 16, iidUIAWindowProvider},
		{"TextProvider", 17, iidUIATextProvider},
		{"TextProvider2", 17, iidUIATextProvider2},
	}
	for _, tc := range iids {
		want := comObject(base + uintptr(tc.slot)*unsafe.Sizeof(uintptr(0)))
		var got comObject
		if hr := root.call(unknownQueryInterface, uintptr(unsafe.Pointer(&tc.iid)), uintptr(unsafe.Pointer(&got))); hr != 0 || got != want {
			t.Fatalf("QI(%s): hr=%#x got=%#x want=%#x", tc.name, hr, got, want)
		}
		if n := got.call(unknownAddRef); n != 3 {
			t.Fatalf("%s AddRef = %d, want 3", tc.name, n)
		}
		var unk comObject
		if hr := got.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidIUnknown)), uintptr(unsafe.Pointer(&unk))); hr != 0 || unk != root {
			t.Fatalf("%s QI(IUnknown): hr=%#x unk=%#x want=%#x", tc.name, hr, unk, root)
		}
		unk.call(unknownRelease)
		got.call(unknownRelease)
		if rem := got.call(unknownRelease); rem != 1 {
			t.Fatalf("%s Release = %d, want 1", tc.name, rem)
		}
	}

	// Slots 10/11: QI returns E_NOINTERFACE + NULL; GetPatternProvider returns S_OK + NULL.
	for _, iid := range []windows.GUID{iidUIAScrollProvider, iidUIAScrollItemProvider} {
		out := comObject(0xDEADBEEF)
		if hr := root.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out))); hr != uiaENoInterface || out != 0 {
			t.Fatalf("QI(scroll placeholder): hr=%#x out=%#x, want E_NOINTERFACE/0", hr, out)
		}
	}
	for _, pid := range []int32{uiaScrollPatternID, uiaScrollItemPatternID} {
		out := comObject(0xCAFEBABE)
		if hr := root.call(4, uintptr(uint32(pid)), uintptr(unsafe.Pointer(&out))); hr != 0 || out != 0 {
			t.Fatalf("GetPatternProvider(%d): hr=%#x out=%#x, want S_OK/0", pid, hr, out)
		}
	}
	if axEvents.Load() == 0 {
		t.Fatal("uiaNoteExternalEvent was not called by COM inbound calls")
	}
	uiaNodeReleaseBase(base)

	// Subset mask must reject disabled interfaces via QI and return S_OK+NULL via GetPatternProvider.
	simpleOnly, err := newUIANodeCOM(1<<uiaSlotSimple, &uiaSpikeNode{})
	if err != nil {
		t.Fatal(err)
	}
	simpleObj := comObject(simpleOnly)
	var disOut comObject = 0xDEADBEEF
	if hr := simpleObj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidUIAInvokeProvider)), uintptr(unsafe.Pointer(&disOut))); hr != uiaENoInterface || disOut != 0 {
		uiaNodeReleaseBase(simpleOnly)
		t.Fatalf("disabled QI(Invoke): hr=%#x out=%#x, want E_NOINTERFACE/0", hr, disOut)
	}
	disOut = 0xCAFEBABE
	if hr := simpleObj.call(4, uintptr(uint32(uiaInvokePatternID)), uintptr(unsafe.Pointer(&disOut))); hr != 0 || disOut != 0 {
		uiaNodeReleaseBase(simpleOnly)
		t.Fatalf("disabled GetPatternProvider(Invoke): hr=%#x out=%#x, want S_OK/0", hr, disOut)
	}
	uiaNodeReleaseBase(simpleOnly)
	uiaAssertPoolsEmpty(t)
}

func TestUIAStage0PanicClearsOutParams(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard.
	runGuarded := func(name string, fn func(node *uiaSpikeNode, root, frag, rng comObject, g *platform.FFIGuard)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			node := &uiaSpikeNode{}
			base, err := newUIANodeCOM(uiaAllEnabledNodeMask, node)
			if err != nil {
				t.Fatal(err)
			}
			g := platform.NewFFIGuard(nil)
			platform.BeginActiveFFIGuard(g)
			root := comObject(base)
			frag := comObject(base + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
			rng := comObject(base + uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0)))
			fn(node, root, frag, rng, g)
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			uiaNodeReleaseBase(base)
		})
	}

	runGuarded("ptr", func(node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		node.panicHook = func(s string) {
			if s == "ptr" {
				panic("boom-ptr")
			}
		}
		out := uintptr(0xDEADBEEF)
		hr := root.call(6, uintptr(unsafe.Pointer(&out)))
		if !failed(hr) || out != 0 || !g.Tripped() {
			t.Fatalf("ptr panic: hr=%#x out=%#x tripped=%v", hr, out, g.Tripped())
		}
		out = 0x11223344
		hr = root.call(6, uintptr(unsafe.Pointer(&out)))
		if !failed(hr) || out != 0 {
			t.Fatalf("ptr tripped: hr=%#x out=%#x", hr, out)
		}
	})
	runGuarded("variant", func(node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		node.panicHook = func(s string) {
			if s == "variant" {
				panic("boom-var")
			}
		}
		v := uiaVariant{vt: 0x1234, data: [16]byte{1, 2, 3, 4}}
		hr := root.call(5, 30003, uintptr(unsafe.Pointer(&v)))
		if !failed(hr) || v != (uiaVariant{}) || !g.Tripped() {
			t.Fatalf("variant panic: hr=%#x v=%+v tripped=%v", hr, v, g.Tripped())
		}
	})
	runGuarded("int32", func(node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		node.panicHook = func(s string) {
			if s == "options" {
				panic("boom-i32")
			}
		}
		out := int32(-999)
		hr := root.call(3, uintptr(unsafe.Pointer(&out)))
		if !failed(hr) || out != 0 || !g.Tripped() {
			t.Fatalf("int32 panic: hr=%#x out=%d tripped=%v", hr, out, g.Tripped())
		}
	})
	runGuarded("float64", func(node *uiaSpikeNode, _, _, rng comObject, g *platform.FFIGuard) {
		node.panicHook = func(s string) {
			if s == "f64" {
				panic("boom-f64")
			}
		}
		out := 123.456
		hr := rng.call(4, uintptr(unsafe.Pointer(&out)))
		if !failed(hr) || out != 0 || !g.Tripped() {
			t.Fatalf("float64 panic: hr=%#x out=%v tripped=%v", hr, out, g.Tripped())
		}
	})
	runGuarded("rect", func(node *uiaSpikeNode, _, frag, _ comObject, g *platform.FFIGuard) {
		node.panicHook = func(s string) {
			if s == "rect" {
				panic("boom-rect")
			}
		}
		out := uiaRect{left: 1, top: 2, width: 3, height: 4}
		hr := frag.call(5, uintptr(unsafe.Pointer(&out)))
		if !failed(hr) || out != (uiaRect{}) || !g.Tripped() {
			t.Fatalf("rect panic: hr=%#x out=%+v tripped=%v", hr, out, g.Tripped())
		}
	})
	uiaAssertPoolsEmpty(t)
}

func uiaVtblMethod(obj uintptr, index int) uintptr {
	vtbl := *(*uintptr)(addrPointer(obj))
	return *(*uintptr)(addrPointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
}

func TestUIAStage0ABIEdgeCalls(t *testing.T) {
	// Not parallel: owns a single-threaded COM test window class pointer.
	rng := &uiaSpikeRange{}
	node := &uiaSpikeNode{docRangeObj: rng}
	base, err := newUIANodeCOM(uiaAllEnabledNodeMask, node)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if base != 0 {
			uiaNodeReleaseBase(base)
		}
	}()
	rBase, err := newUIATextRangeCOM(rng)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if rBase != 0 {
			uiaRangeReleaseBase(rBase)
		}
	}()

	// Track 1: architecture-specific assembly call stubs + LPCWSTR/BSTR/int32 edges.
	runUIAStage0ArchStubChecks(t, base, rBase, node, rng)

	// Non-BSTR stack UTF-16 buffer prefixed with 0xFFFFFFFF (would AV if SysStringLen ran).
	valObj := comObject(base + uintptr(uiaSlotValue)*unsafe.Sizeof(uintptr(0)))
	raw := []uint16{0xFFFF, 0xFFFF, 'h', 'i', '!', 0}
	if hr := valObj.call(uiaProviderValueSet, uintptr(unsafe.Pointer(&raw[2]))); hr != 0 {
		t.Fatalf("IValueProvider::SetValue(LPCWSTR) hr=%#x", hr)
	}
	if !node.lastValueOK || node.lastValueStr != "hi!" {
		t.Fatalf("LPCWSTR got (%q, %v), want (\"hi!\", true)", node.lastValueStr, node.lastValueOK)
	}
	if hr := valObj.call(uiaProviderValueSet, 0); hr != 0 || node.lastValueStr != "" {
		t.Fatalf("LPCWSTR nil hr=%#x val=%q", hr, node.lastValueStr)
	}

	// Real BSTR with embedded NUL passed to FindText.
	pattern := []uint16{'a', 0, 'b'}
	bstr := call(procUiaTestSysAllocStringLen, uintptr(unsafe.Pointer(&pattern[0])), uintptr(len(pattern)))
	if bstr == 0 {
		t.Fatal("SysAllocStringLen failed")
	}
	var found uintptr
	hr := comObject(rBase).call(uiaProviderTRFindText, bstr, 1, 0, uintptr(unsafe.Pointer(&found)))
	call(procUiaSysFreeString, bstr)
	if hr != 0 || found == 0 {
		t.Fatalf("FindText(BSTR with NUL) hr=%#x found=%#x", hr, found)
	}
	uiaRangeReleaseBase(found)
	if rng.lastFindText != "a\x00b" || !rng.lastBackward || rng.lastIgnoreCase {
		t.Fatalf("FindText decoded (%q, bw=%v, ic=%v)", rng.lastFindText, rng.lastBackward, rng.lastIgnoreCase)
	}

	// Negative 32-bit arguments (-1) must narrow cleanly without sign corruption.
	negOne := uintptr(uint32(0xFFFFFFFF))
	var moved int32
	if hr := comObject(rBase).call(uiaProviderTRMove, negOne, negOne, uintptr(unsafe.Pointer(&moved))); hr != 0 || moved != -1 || rng.lastMoveUnit != -1 || rng.lastMoveCount != -1 {
		t.Fatalf("Move(-1,-1): hr=%#x moved=%d got=(%d,%d)", hr, moved, rng.lastMoveUnit, rng.lastMoveCount)
	}
	var textBSTR uintptr
	if hr := comObject(rBase).call(uiaProviderTRGetText, negOne, uintptr(unsafe.Pointer(&textBSTR))); hr != 0 || rng.lastMaxLen != -1 {
		t.Fatalf("GetText(-1): hr=%#x maxLen=%d", hr, rng.lastMaxLen)
	}
	if textBSTR != 0 {
		call(procUiaSysFreeString, textBSTR)
	}
	uiaRangeReleaseBase(rBase)
	rBase = 0

	// Track 2: real STA WM_GETOBJECT window + independent MTA CUIAutomation8.
	runUIAStage0STAWithMTA(t, base, node, rng)
	base = 0
	uiaAssertPoolsEmpty(t)
}

type uiaSpikeWindowHost struct {
	hwnd     uintptr
	rootBase uintptr
}

var (
	uiaSpikeWinClassOnce sync.Once
	uiaSpikeWinClassName *uint16
	uiaSpikeWinClassErr  error
	uiaSpikeActiveHost   atomic.Pointer[uiaSpikeWindowHost]
	uiaSpikeWndProcCB    = syscall.NewCallback(uiaSpikeWndProc)
)

func uiaSpikeWndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	if message == wmGetObject && int32(uint32(lParam)) == uiaRootObjectID {
		if host := uiaSpikeActiveHost.Load(); host != nil && host.hwnd == hwnd && host.rootBase != 0 {
			// [in] borrow guard around UiaReturnRawElementProvider.
			if uiaNodeAddRefBase(host.rootBase) != 0 {
				defer uiaNodeReleaseBase(host.rootBase)
				return call(procUiaReturnRawElementProvider, hwnd, wParam, lParam, host.rootBase)
			}
		}
	}
	return defWindowProc(hwnd, message, wParam, lParam)
}

func uiaRegisterSpikeWindowClass() (*uint16, error) {
	uiaSpikeWinClassOnce.Do(func() {
		uiaSpikeWinClassName = utf16Ptr("AmbiUIAStage0Spike")
		inst := call(procGetModuleHandleW, 0)
		wc := wndClassEx{
			size:      uint32(unsafe.Sizeof(wndClassEx{})),
			wndProc:   uiaSpikeWndProcCB,
			instance:  inst,
			className: uiaSpikeWinClassName,
		}
		if call(procRegisterClassExW, uintptr(unsafe.Pointer(&wc))) == 0 {
			uiaSpikeWinClassErr = windows.GetLastError()
		}
	})
	return uiaSpikeWinClassName, uiaSpikeWinClassErr
}

func startUIAStage0STAWindow(t *testing.T, rootBase uintptr, node *uiaSpikeNode) (hwnd uintptr, stop func()) {
	t.Helper()
	ready := make(chan uintptr, 1)
	errs := make(chan error, 1)
	stopCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hr := uint32(call(procOleInitialize, 0))
		uninit := hr == 0 || hr == 1
		if failed(hr) && hr != rpcEChangedMode {
			errs <- hresultError("OleInitialize", hr)
			return
		}
		defer func() {
			if uninit {
				call(procOleUninitialize)
			}
		}()
		cls, err := uiaRegisterSpikeWindowClass()
		if err != nil {
			errs <- err
			return
		}
		inst := call(procGetModuleHandleW, 0)
		h := call(procCreateWindowExW, 0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(utf16Ptr("UIA Stage0"))),
			0, 0, 0, 320, 240, 0, 0, inst, 0)
		if h == 0 {
			errs <- windows.GetLastError()
			return
		}
		host := &uiaSpikeWindowHost{hwnd: h, rootBase: rootBase}
		node.mu.Lock()
		node.hwnd = h
		node.mu.Unlock()
		uiaSpikeActiveHost.Store(host)
		ready <- h

		var m msg
		for {
			for peekMessage(&m, 0, 0, 0, pmRemove) {
				call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
				call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
			}
			select {
			case <-stopCh:
				uiaSpikeActiveHost.Store(nil)
				_ = call(procUiaReturnRawElementProvider, h, 0, 0, 0)
				_ = call(procDestroyWindow, h)
				drainDeadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(drainDeadline) {
					for peekMessage(&m, 0, 0, 0, pmRemove) {
						call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
						call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
					}
					if uiaNodePool.activeCount() == 0 && uiaTextRangePool.activeCount() == 0 {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				return
			default:
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	select {
	case err := <-errs:
		t.Fatalf("STA window startup failed: %v", err)
	case hwnd = <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("STA window startup timed out")
	}
	return hwnd, func() {
		close(stopCh)
		<-done
	}
}

func runUIAStage0STAWithMTA(t *testing.T, rootBase uintptr, node *uiaSpikeNode, rng *uiaSpikeRange) {
	t.Helper()
	hwnd, stop := startUIAStage0STAWindow(t, rootBase, node)
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		client, err := newUIAClient()
		if err != nil {
			errCh <- err
			return
		}
		defer client.close()
		elem, err := client.elementFromHandle(hwnd)
		if err != nil {
			errCh <- err
			return
		}
		defer elem.release()

		if valPat := uiaPattern(elem, uiaPatternValue, &iidUIAValuePattern); valPat != 0 {
			b, berr := allocBSTR("mta-hello")
			if berr == nil {
				_ = valPat.call(uiaValueSetValue, b)
				call(procUiaSysFreeString, b)
			}
			valPat.release()
		}
		if rangePat := uiaPattern(elem, uiaPatternRangeValue, &iidUIARangePattern); rangePat != 0 {
			_ = uiaRangeSetFloat(rangePat, 42.625)
			rangePat.release()
		}
		textPat := uiaPattern(elem, uiaPatternText, &iidUIATextPatternClient)
		if textPat == 0 {
			errCh <- hresultError("GetPatternAs(TextPattern)", uiaENoInterface)
			return
		}
		defer textPat.release()

		// IUIAutomationTextPattern::RangeFromPoint takes POINT (x, y) by value (8 B).
		ptVal := uintptr(uint32(15)) | (uintptr(uint32(25)) << 32)
		var ptRange comObject
		if hr := textPat.call(uiaVtblTextRangePt, ptVal, uintptr(unsafe.Pointer(&ptRange))); !failed(hr) && ptRange != 0 {
			ptRange.release()
		}

		var docRange comObject
		if hr := textPat.call(uiaVtblTextDocRange, uintptr(unsafe.Pointer(&docRange))); failed(hr) || docRange == 0 {
			errCh <- hresultError("DocumentRange", hr)
			return
		}
		defer docRange.release()

		// Verify 24-byte VARIANT (VT_BOOL, VT_I4, VT_R8) + 5th stack slot out across MTA->STA.
		varCases := []uiaVariant{
			{vt: uiaVariantTypeBool, data: [16]byte{0xFF, 0xFF}},
			{vt: uiaVariantTypeI4, data: [16]byte{0x33, 0x22, 0x11, 0x00}},
			{vt: uiaVariantTypeR8},
		}
		binary.LittleEndian.PutUint64(varCases[2].data[:8], math.Float64bits(12.75))
		for _, vc := range varCases {
			var match comObject
			if hr := docRange.call(uiaVtblTRFindAttr, uintptr(uint32(uiaAttrForeground)), uintptr(unsafe.Pointer(&vc)), 1, uintptr(unsafe.Pointer(&match))); failed(hr) || match == 0 {
				errCh <- hresultError("FindAttribute", hr)
				return
			}
			match.release()
		}

		if b, berr := allocBSTR("probe"); berr == nil {
			var match comObject
			hr := docRange.call(uiaVtblTRFindText, b, 0, 1, uintptr(unsafe.Pointer(&match)))
			call(procUiaSysFreeString, b)
			if failed(hr) || match == 0 {
				errCh <- hresultError("FindText", hr)
				return
			}
			match.release()
		}

		// Index 20: GetChildren must return S_OK and an empty IUIAutomationElementArray.
		var children comObject
		if hr := docRange.call(uiaVtblTRGetChildren, uintptr(unsafe.Pointer(&children))); failed(hr) || children == 0 {
			errCh <- hresultError("GetChildren", hr)
			return
		}
		var n int32 = -1
		if hr := children.call(uiaVtblElemArrLen, uintptr(unsafe.Pointer(&n))); failed(hr) || n != 0 {
			children.release()
			errCh <- hresultError("ElementArray.Length", hr)
			return
		}
		children.release()
	}()
	<-done
	select {
	case err := <-errCh:
		uiaNodeReleaseBase(rootBase)
		stop()
		t.Fatalf("MTA CUIAutomation8 check failed: %v", err)
	default:
	}

	if node.lastValueStr != "mta-hello" || node.lastRangeVal != 42.625 {
		uiaNodeReleaseBase(rootBase)
		stop()
		t.Fatalf("MTA values mismatch: value=%q range=%v", node.lastValueStr, node.lastRangeVal)
	}
	if rng.findCalls < 3 || rng.childrenCalls == 0 {
		uiaNodeReleaseBase(rootBase)
		stop()
		t.Fatalf("MTA text range calls missing: findCalls=%d childrenCalls=%d", rng.findCalls, rng.childrenCalls)
	}
	uiaNodeReleaseBase(rootBase)
	stop()
}

func TestUIAStage0DisconnectQueueNoUAF(t *testing.T) {
	// Not parallel: owns uiaSpikeActiveHost and global COM pools.
	disconnectFn := func(base uintptr) uint32 {
		if err := procUiaDisconnectProvider.Find(); err != nil {
			return uiaEFail
		}
		return uint32(call(procUiaDisconnectProvider, base))
	}

	// Scenario 1: external client releases first; server enqueues under its own authoritative ref before dropping it.
	node1 := &uiaSpikeNode{}
	base1, err := newUIANodeCOM(uiaAllEnabledNodeMask, node1)
	if err != nil {
		t.Fatal(err)
	}
	hwnd1, stop1 := startUIAStage0STAWindow(t, base1, node1)
	mtaFetchAndRelease := func(hwnd uintptr) {
		done := make(chan error, 1)
		go func() {
			client, cerr := newUIAClient()
			if cerr != nil {
				done <- cerr
				return
			}
			defer client.close()
			el, cerr := client.elementFromHandle(hwnd)
			if cerr != nil {
				done <- cerr
				return
			}
			el.release()
			done <- nil
		}()
		if cerr := <-done; cerr != nil {
			t.Fatalf("MTA fetch failed: %v", cerr)
		}
	}
	mtaFetchAndRelease(hwnd1)
	var q1 uiaDisconnectQueue
	if !q1.enqueue(base1, uiaNodeAddRefBase) {
		t.Fatal("q1.enqueue failed")
	}
	uiaNodeReleaseBase(base1)
	flushed, deferred := q1.flush(func() bool { return true }, disconnectFn, uiaNodeReleaseBase)
	if flushed != 1 || deferred || q1.len() != 0 {
		t.Fatalf("scenario 1 flush: flushed=%d deferred=%v len=%d", flushed, deferred, q1.len())
	}
	stop1()
	t.Logf("after scenario 1: nodes=%d ranges=%d", uiaNodePool.activeCount(), uiaTextRangePool.activeCount())

	// Scenario 2: external CUIAutomation8 client keeps a live element while the
	// queue disconnects and drops its ref first; the client releases afterward.
	node2 := &uiaSpikeNode{}
	base2, err := newUIANodeCOM(uiaAllEnabledNodeMask, node2)
	if err != nil {
		t.Fatal(err)
	}
	hwnd2, stop2 := startUIAStage0STAWindow(t, base2, node2)
	extAcquired := make(chan error, 1)
	releaseExt := make(chan struct{})
	extDone := make(chan struct{})
	go func() {
		defer close(extDone)
		client, cerr := newUIAClient()
		if cerr != nil {
			extAcquired <- cerr
			return
		}
		defer client.close()
		el, cerr := client.elementFromHandle(hwnd2)
		if cerr != nil {
			extAcquired <- cerr
			return
		}
		extAcquired <- nil
		<-releaseExt
		el.release()
	}()
	if cerr := <-extAcquired; cerr != nil {
		close(releaseExt)
		<-extDone
		uiaNodeReleaseBase(base2)
		stop2()
		t.Fatalf("scenario 2 MTA acquire failed: %v", cerr)
	}
	extRef := uiaNodeAddRefBase(base2)
	if extRef < 2 {
		close(releaseExt)
		<-extDone
		uiaNodeReleaseBase(base2)
		stop2()
		t.Fatalf("scenario 2 extRef = %d, want >= 2", extRef)
	}
	var q2 uiaDisconnectQueue
	if !q2.enqueue(base2, uiaNodeAddRefBase) {
		close(releaseExt)
		<-extDone
		uiaNodeReleaseBase(base2)
		uiaNodeReleaseBase(base2)
		stop2()
		t.Fatal("q2.enqueue failed")
	}
	uiaNodeReleaseBase(base2)
	flushed, deferred = q2.flush(func() bool { return true }, disconnectFn, uiaNodeReleaseBase)
	if flushed != 1 || deferred || q2.len() != 0 {
		close(releaseExt)
		<-extDone
		uiaNodeReleaseBase(base2)
		stop2()
		t.Fatalf("scenario 2 flush: flushed=%d deferred=%v len=%d", flushed, deferred, q2.len())
	}
	// Release both external references after disconnect completed.
	close(releaseExt)
	<-extDone
	uiaNodeReleaseBase(base2)
	stop2()
	t.Logf("after scenario 2: nodes=%d ranges=%d", uiaNodePool.activeCount(), uiaTextRangePool.activeCount())

	// Scenario 3: RPC_E_CANTCALLOUT_ININPUTSYNCCALL keeps head, then next safe-point flush disconnects and frees.
	node3 := &uiaSpikeNode{}
	base3, err := newUIANodeCOM(uiaAllEnabledNodeMask, node3)
	if err != nil {
		t.Fatal(err)
	}
	var q3 uiaDisconnectQueue
	if !q3.enqueue(base3, uiaNodeAddRefBase) {
		t.Fatal("q3.enqueue failed")
	}
	uiaNodeReleaseBase(base3)
	flushed, deferred = q3.flush(func() bool { return true }, func(uintptr) uint32 {
		return hrUIACantCalloutInInputSyncCall
	}, uiaNodeReleaseBase)
	if flushed != 0 || !deferred || q3.len() != 1 || uiaNodePool.activeCount() != 1 {
		t.Fatalf("scenario 3 deferred: flushed=%d deferred=%v len=%d active=%d",
			flushed, deferred, q3.len(), uiaNodePool.activeCount())
	}
	flushed, deferred = q3.flush(func() bool { return true }, disconnectFn, uiaNodeReleaseBase)
	if flushed != 1 || deferred || q3.len() != 0 {
		t.Fatalf("scenario 3 drain: flushed=%d deferred=%v len=%d", flushed, deferred, q3.len())
	}
	uiaAssertPoolsEmpty(t)
}
