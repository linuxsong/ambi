//go:build windows && (amd64 || arm64)

package win32

import (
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
)

type uiaSpikeAttrCall struct {
	attrID   int32
	val      uiaVariant
	backward bool
}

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
		out.data[0] = 50032 // Window
		return 0
	}
	if propID == 30005 { // UIA_NamePropertyId
		b := uiaAllocBSTR("stage0-window")
		out.vt = uiaVariantTypeBSTR
		out.data[0] = uint64(b)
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

func (n *uiaSpikeNode) navigate(int32, *uintptr) uint32 { return 0 }
func (n *uiaSpikeNode) getRuntimeID(*uintptr) uint32    { return 0 }
func (n *uiaSpikeNode) getFocus(*uintptr) uint32        { return 0 }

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

func (n *uiaSpikeNode) fragmentSetFocus() uint32 { return 0 }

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

func (n *uiaSpikeNode) invoke() uint32                                { return 0 }
func (n *uiaSpikeNode) toggle() uint32                                { return 0 }
func (n *uiaSpikeNode) toggleGetState(*int32) uint32                  { return 0 }
func (n *uiaSpikeNode) selectionGetSelection(*uintptr) uint32         { return 0 }
func (n *uiaSpikeNode) selectionCanSelectMultiple(*int32) uint32      { return 0 }
func (n *uiaSpikeNode) selectionIsSelectionRequired(*int32) uint32    { return 0 }
func (n *uiaSpikeNode) selectionItemSelect() uint32                   { return 0 }
func (n *uiaSpikeNode) selectionItemAddToSelection() uint32           { return 0 }
func (n *uiaSpikeNode) selectionItemRemoveFromSelection() uint32      { return 0 }
func (n *uiaSpikeNode) selectionItemGetIsSelected(*int32) uint32      { return 0 }
func (n *uiaSpikeNode) selectionItemGetContainer(*uintptr) uint32     { return 0 }
func (n *uiaSpikeNode) expandCollapseExpand() uint32                  { return 0 }
func (n *uiaSpikeNode) expandCollapseCollapse() uint32                { return 0 }
func (n *uiaSpikeNode) expandCollapseGetState(*int32) uint32          { return 0 }
func (n *uiaSpikeNode) gridGetItem(int32, int32, *uintptr) uint32     { return 0 }
func (n *uiaSpikeNode) gridGetRowCount(*int32) uint32                 { return 0 }
func (n *uiaSpikeNode) gridGetColumnCount(*int32) uint32              { return 0 }
func (n *uiaSpikeNode) gridItemGetRow(*int32) uint32                  { return 0 }
func (n *uiaSpikeNode) gridItemGetColumn(*int32) uint32               { return 0 }
func (n *uiaSpikeNode) gridItemGetRowSpan(*int32) uint32              { return 0 }
func (n *uiaSpikeNode) gridItemGetColumnSpan(*int32) uint32           { return 0 }
func (n *uiaSpikeNode) gridItemGetContainingGrid(*uintptr) uint32     { return 0 }
func (n *uiaSpikeNode) tableGetRowHeaders(*uintptr) uint32            { return 0 }
func (n *uiaSpikeNode) tableGetColumnHeaders(*uintptr) uint32         { return 0 }
func (n *uiaSpikeNode) tableGetRowOrColumnMajor(*int32) uint32        { return 0 }
func (n *uiaSpikeNode) tableItemGetRowHeaderItems(*uintptr) uint32    { return 0 }
func (n *uiaSpikeNode) tableItemGetColumnHeaderItems(*uintptr) uint32 { return 0 }
func (n *uiaSpikeNode) windowSetVisualState(int32) uint32             { return 0 }
func (n *uiaSpikeNode) windowClose() uint32                           { return 0 }
func (n *uiaSpikeNode) windowWaitForInputIdle(int32, *int32) uint32   { return 0 }
func (n *uiaSpikeNode) windowCanMaximize(*int32) uint32               { return 0 }
func (n *uiaSpikeNode) windowCanMinimize(*int32) uint32               { return 0 }
func (n *uiaSpikeNode) windowIsModal(*int32) uint32                   { return 0 }
func (n *uiaSpikeNode) windowGetVisualState(*int32) uint32            { return 0 }
func (n *uiaSpikeNode) windowGetInteractionState(*int32) uint32       { return 0 }
func (n *uiaSpikeNode) windowIsTopmost(*int32) uint32                 { return 0 }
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

func (n *uiaSpikeNode) rangeValueIsReadOnly(*int32) uint32       { return 0 }
func (n *uiaSpikeNode) rangeValueGetMaximum(*float64) uint32     { return 0 }
func (n *uiaSpikeNode) rangeValueGetMinimum(*float64) uint32     { return 0 }
func (n *uiaSpikeNode) rangeValueGetLargeChange(*float64) uint32 { return 0 }
func (n *uiaSpikeNode) rangeValueGetSmallChange(*float64) uint32 { return 0 }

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

func (n *uiaSpikeNode) valueIsReadOnly(*int32) uint32 { return 0 }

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
	attrCalls      []uiaSpikeAttrCall
	childrenCalls  int
}

func (r *uiaSpikeRange) findAttribute(attrID int32, val uiaVariant, backward bool, out *uintptr) uint32 {
	r.mu.Lock()
	r.lastAttrID = attrID
	r.lastAttrVar = val
	r.lastBackward = backward
	r.attrCalls = append(r.attrCalls, uiaSpikeAttrCall{attrID: attrID, val: val, backward: backward})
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
	sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeR8)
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
	sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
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
		unsafe.Sizeof(uiaVariant{}) != 24 || unsafe.Alignof(uiaVariant{}) != 8 ||
		unsafe.Sizeof(uiaPoint{}) != 16 || unsafe.Sizeof(uiaRect{}) != 32 {
		t.Fatalf("unexpected ABI struct layout")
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
		t.Fatalf("reserved slots/reserved not zero: slot10=%#x slot11=%#x reserved=%#x",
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

	// Subset mask omitting slot 0 must still force slot 0 on, enable requested slots, and disable others.
	invokeOnly, err := newUIANodeCOM(1<<uiaSlotInvoke, &uiaSpikeNode{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if invokeOnly != 0 {
			uiaNodeReleaseBase(invokeOnly)
		}
	}()
	simpleObj := comObject(invokeOnly)
	var simpleOut comObject
	if hr := simpleObj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidUIARawElementProviderSimple)), uintptr(unsafe.Pointer(&simpleOut))); hr != 0 || simpleOut != simpleObj {
		t.Fatalf("forced slot 0 QI(Simple): hr=%#x out=%#x want S_OK/%#x", hr, simpleOut, simpleObj)
	}
	simpleOut.call(unknownRelease)
	var invOut comObject
	if hr := simpleObj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidUIAInvokeProvider)), uintptr(unsafe.Pointer(&invOut))); hr != 0 || invOut != comObject(invokeOnly+uintptr(uiaSlotInvoke)*unsafe.Sizeof(uintptr(0))) {
		t.Fatalf("enabled QI(Invoke): hr=%#x out=%#x", hr, invOut)
	}
	invOut.call(unknownRelease)
	disOut := comObject(0xDEADBEEF)
	if hr := simpleObj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidUIAToggleProvider)), uintptr(unsafe.Pointer(&disOut))); hr != uiaENoInterface || disOut != 0 {
		t.Fatalf("disabled QI(Toggle): hr=%#x out=%#x, want E_NOINTERFACE/0", hr, disOut)
	}
	disOut = 0xCAFEBABE
	if hr := simpleObj.call(4, uintptr(uint32(uiaTogglePatternID)), uintptr(unsafe.Pointer(&disOut))); hr != 0 || disOut != 0 {
		t.Fatalf("disabled GetPatternProvider(Toggle): hr=%#x out=%#x, want S_OK/0", hr, disOut)
	}
	uiaNodeReleaseBase(invokeOnly)
	invokeOnly = 0
	uiaAssertPoolsEmpty(t)
}

func TestUIAStage0PanicClearsOutParams(t *testing.T) {
	// Not parallel: mutates package-level ActiveFFIGuard and uiaNoteExternalEvent.
	runGuarded := func(name string, fn func(t *testing.T, node *uiaSpikeNode, root, frag, rng comObject, g *platform.FFIGuard)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			node := &uiaSpikeNode{}
			base, err := newUIANodeCOM(uiaAllEnabledNodeMask, node)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { uiaNodeReleaseBase(base) })
			g := platform.NewFFIGuard(nil)
			t.Cleanup(func() {
				platform.EndActiveFFIGuard(g)
				g.DisarmWatchdog()
				platform.ResetProcessFFIFatalForTest()
			})
			platform.BeginActiveFFIGuard(g)
			root := comObject(base)
			frag := comObject(base + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
			rng := comObject(base + uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0)))
			fn(t, node, root, frag, rng, g)
		})
	}

	runGuarded("ptr", func(t *testing.T, node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		t.Helper()
		node.panicHook = func(s string) {
			if s == "ptr" {
				panic("boom-ptr")
			}
		}
		out := uintptr(0xDEADBEEF)
		hr := root.call(6, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != 0 || !g.Tripped() {
			t.Fatalf("ptr panic: hr=%#x out=%#x tripped=%v, want E_UNEXPECTED/0/true", hr, out, g.Tripped())
		}
	})
	runGuarded("variant", func(t *testing.T, node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		t.Helper()
		node.panicHook = func(s string) {
			if s == "variant" {
				panic("boom-var")
			}
		}
		v := uiaVariant{vt: 0x1234, data: [2]uint64{0x04030201, 0x08070605}}
		hr := root.call(5, 30003, uintptr(unsafe.Pointer(&v)))
		if hr != uiaEUnexpected || v != (uiaVariant{}) || !g.Tripped() {
			t.Fatalf("variant panic: hr=%#x v=%+v tripped=%v, want E_UNEXPECTED/zero/true", hr, v, g.Tripped())
		}
	})
	runGuarded("int32", func(t *testing.T, node *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		t.Helper()
		node.panicHook = func(s string) {
			if s == "options" {
				panic("boom-i32")
			}
		}
		out := int32(-999)
		hr := root.call(3, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != 0 || !g.Tripped() {
			t.Fatalf("int32 panic: hr=%#x out=%d tripped=%v, want E_UNEXPECTED/0/true", hr, out, g.Tripped())
		}
	})
	runGuarded("float64", func(t *testing.T, node *uiaSpikeNode, _, _, rng comObject, g *platform.FFIGuard) {
		t.Helper()
		node.panicHook = func(s string) {
			if s == "f64" {
				panic("boom-f64")
			}
		}
		out := 123.456
		hr := rng.call(4, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != 0 || !g.Tripped() {
			t.Fatalf("float64 panic: hr=%#x out=%v tripped=%v, want E_UNEXPECTED/0/true", hr, out, g.Tripped())
		}
	})
	runGuarded("rect", func(t *testing.T, node *uiaSpikeNode, _, frag, _ comObject, g *platform.FFIGuard) {
		t.Helper()
		node.panicHook = func(s string) {
			if s == "rect" {
				panic("boom-rect")
			}
		}
		out := uiaRect{left: 1, top: 2, width: 3, height: 4}
		hr := frag.call(5, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != (uiaRect{}) || !g.Tripped() {
			t.Fatalf("rect panic: hr=%#x out=%+v tripped=%v, want E_UNEXPECTED/zero/true", hr, out, g.Tripped())
		}
	})
	runGuarded("enter_panic_and_tripped_skip_enter", func(t *testing.T, _ *uiaSpikeNode, root, _, _ comObject, g *platform.FFIGuard) {
		t.Helper()
		var enterCalls atomic.Int32
		prevNote := uiaNoteExternalEvent
		uiaNoteExternalEvent = func(platform.ExternalEventKind) {
			enterCalls.Add(1)
			panic("boom-enter")
		}
		t.Cleanup(func() { uiaNoteExternalEvent = prevNote })

		out := uintptr(0xDEADBEEF)
		hr := root.call(6, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != 0 || !g.Tripped() || enterCalls.Load() != 1 {
			t.Fatalf("enter panic: hr=%#x out=%#x tripped=%v enters=%d", hr, out, g.Tripped(), enterCalls.Load())
		}

		// Once tripped, HRESULT/QI/AddRef must short-circuit without calling uiaNoteExternalEvent.
		out = 0x11223344
		hr = root.call(6, uintptr(unsafe.Pointer(&out)))
		if hr != uiaEUnexpected || out != 0 || enterCalls.Load() != 1 {
			t.Fatalf("tripped HRESULT: hr=%#x out=%#x enters=%d", hr, out, enterCalls.Load())
		}
		qiOut := uintptr(0x55667788)
		hr = root.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidIUnknown)), uintptr(unsafe.Pointer(&qiOut)))
		if hr != uiaEUnexpected || qiOut != 0 || enterCalls.Load() != 1 {
			t.Fatalf("tripped QI: hr=%#x out=%#x enters=%d", hr, qiOut, enterCalls.Load())
		}
		if ref := root.call(unknownAddRef); ref != 0 || enterCalls.Load() != 1 {
			t.Fatalf("tripped AddRef: ref=%d enters=%d, want 0/1", ref, enterCalls.Load())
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

	// Real BSTR with embedded NUL round-tripped via uiaAllocBSTR (SysAllocStringLen) and FindText.
	bstr := uiaAllocBSTR("a\x00b")
	if bstr == 0 {
		t.Fatal("uiaAllocBSTR failed")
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

	// Empty BSTR allocation via SysAllocStringLen(0, 0).
	emptyBSTR := uiaAllocBSTR("")
	if emptyBSTR == 0 {
		t.Fatal("uiaAllocBSTR empty failed")
	}
	if got := readBSTR(emptyBSTR); got != "" {
		call(procUiaSysFreeString, emptyBSTR)
		t.Fatalf("readBSTR(empty) = %q, want empty", got)
	}
	call(procUiaSysFreeString, emptyBSTR)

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
	// Reset recorded attrCalls before Track 2 MTA assertions.
	rng.mu.Lock()
	rng.attrCalls = nil
	rng.mu.Unlock()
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

type uiaSpikeSTAReq struct {
	fn   func()
	done chan struct{}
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

func startUIAStage0STAWindow(t *testing.T, rootBase uintptr, node *uiaSpikeNode) (hwnd uintptr, runOnSTA func(func()), detach func(), stop func()) {
	t.Helper()
	ready := make(chan uintptr, 1)
	errs := make(chan error, 1)
	reqCh := make(chan uiaSpikeSTAReq, 8)
	stopCh := make(chan struct{})
	done := make(chan struct{})
	var detachHost func()
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hr := uint32(call(procOleInitialize, 0))
		if hr != 0 && hr != 1 {
			errs <- hresultError("OleInitialize", hr)
			return
		}
		defer call(procOleUninitialize)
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
		detached := false
		detachHost = func() {
			if detached {
				return
			}
			detached = true
			uiaSpikeActiveHost.Store(nil)
			_ = call(procUiaReturnRawElementProvider, h, 0, 0, 0)
		}
		ready <- h

		var m msg
		for {
			for peekMessage(&m, 0, 0, 0, pmRemove) {
				call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
				call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
			}
			select {
			case req := <-reqCh:
				req.fn()
				close(req.done)
			case <-stopCh:
				detachHost()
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
	var stopOnce sync.Once
	stop = func() {
		stopOnce.Do(func() {
			close(stopCh)
			<-done
		})
	}
	t.Cleanup(stop)
	runOnSTA = func(fn func()) {
		req := uiaSpikeSTAReq{fn: fn, done: make(chan struct{})}
		select {
		case reqCh <- req:
			select {
			case <-req.done:
			case <-done:
			}
		case <-done:
		}
	}
	// detach revokes WM_GETOBJECT exposure on the STA thread before callers drop
	// the authoritative root provider reference.
	detach = func() {
		runOnSTA(detachHost)
	}
	return hwnd, runOnSTA, detach, stop
}

func runUIAStage0STAWithMTA(t *testing.T, rootBase uintptr, node *uiaSpikeNode, rng *uiaSpikeRange) {
	t.Helper()
	hwnd, _, detach, stop := startUIAStage0STAWindow(t, rootBase, node)
	wantVars := []uiaVariant{
		{vt: uiaVariantTypeBool, data: [2]uint64{0xFFFF, 0}},
		{vt: uiaVariantTypeI4, data: [2]uint64{0x00112233, 0}},
		{vt: uiaVariantTypeR8, data: [2]uint64{math.Float64bits(12.75), 0}},
	}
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

		valPat := uiaPattern(elem, uiaPatternValue, &iidUIAValuePattern)
		if valPat == 0 {
			errCh <- hresultError("GetPatternAs(ValuePattern)", uiaENoInterface)
			return
		}
		bVal, berr := allocBSTR("mta-hello")
		if berr != nil {
			valPat.release()
			errCh <- berr
			return
		}
		valHR := valPat.call(uiaValueSetValue, bVal)
		call(procUiaSysFreeString, bVal)
		valPat.release()
		if failed(valHR) {
			errCh <- hresultError("ValuePattern.SetValue", valHR)
			return
		}

		rangePat := uiaPattern(elem, uiaPatternRangeValue, &iidUIARangePattern)
		if rangePat == 0 {
			errCh <- hresultError("GetPatternAs(RangeValuePattern)", uiaENoInterface)
			return
		}
		rangeHR := uiaRangeSetFloat(rangePat, 42.625)
		rangePat.release()
		if failed(rangeHR) {
			errCh <- hresultError("RangeValuePattern.SetValue", rangeHR)
			return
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
		if hr := textPat.call(uiaVtblTextRangePt, ptVal, uintptr(unsafe.Pointer(&ptRange))); failed(hr) || ptRange == 0 {
			errCh <- hresultError("RangeFromPoint", hr)
			return
		}
		ptRange.release()

		var docRange comObject
		if hr := textPat.call(uiaVtblTextDocRange, uintptr(unsafe.Pointer(&docRange))); failed(hr) || docRange == 0 {
			errCh <- hresultError("DocumentRange", hr)
			return
		}
		defer docRange.release()

		// Verify 24-byte VARIANT (VT_BOOL, VT_I4, VT_R8) + 5th stack slot out across MTA->STA.
		for _, vc := range wantVars {
			var match comObject
			if hr := docRange.call(uiaVtblTRFindAttr, uintptr(uint32(uiaAttrForeground)), uintptr(unsafe.Pointer(&vc)), 1, uintptr(unsafe.Pointer(&match))); failed(hr) || match == 0 {
				errCh <- hresultError("FindAttribute", hr)
				return
			}
			match.release()
		}

		bProbe, berr := allocBSTR("probe")
		if berr != nil {
			errCh <- berr
			return
		}
		var match comObject
		hr := docRange.call(uiaVtblTRFindText, bProbe, 0, 1, uintptr(unsafe.Pointer(&match)))
		call(procUiaSysFreeString, bProbe)
		if failed(hr) || match == 0 {
			errCh <- hresultError("FindText", hr)
			return
		}
		match.release()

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
	detach()
	uiaNodeReleaseBase(rootBase)
	stop()

	select {
	case err := <-errCh:
		t.Fatalf("MTA CUIAutomation8 check failed: %v", err)
	default:
	}

	node.mu.Lock()
	gotVal, gotRange, gotX, gotY := node.lastValueStr, node.lastRangeVal, node.lastTRPtX, node.lastTRPtY
	node.mu.Unlock()
	if gotVal != "mta-hello" || gotRange != 42.625 {
		t.Fatalf("MTA values mismatch: value=%q range=%v", gotVal, gotRange)
	}
	if gotX != 15 || gotY != 25 {
		t.Fatalf("MTA RangeFromPoint mismatch: got=(%v, %v), want (15, 25)", gotX, gotY)
	}

	rng.mu.Lock()
	attrCalls := append([]uiaSpikeAttrCall(nil), rng.attrCalls...)
	gotFindText, gotBW, gotIC, gotChildren := rng.lastFindText, rng.lastBackward, rng.lastIgnoreCase, rng.childrenCalls
	rng.mu.Unlock()
	if len(attrCalls) != len(wantVars) {
		t.Fatalf("FindAttribute calls = %d, want %d", len(attrCalls), len(wantVars))
	}
	for i, want := range wantVars {
		got := attrCalls[i]
		if got.attrID != uiaAttrForeground || !got.backward || got.val != want {
			t.Fatalf("FindAttribute[%d] = %+v, want attr=%d backward=true val=%+v", i, got, uiaAttrForeground, want)
		}
	}
	if gotFindText != "probe" || gotBW || !gotIC || gotChildren == 0 {
		t.Fatalf("MTA text range mismatch: findText=%q bw=%v ic=%v children=%d",
			gotFindText, gotBW, gotIC, gotChildren)
	}
}

func TestUIAStage0DisconnectQueueNoUAF(t *testing.T) {
	// Not parallel: owns uiaSpikeActiveHost and global COM pools.
	disconnectStrict := func(label string) func(uintptr) uint32 {
		return func(base uintptr) uint32 {
			if err := procUiaDisconnectProvider.Find(); err != nil {
				t.Errorf("%s: UiaDisconnectProvider.Find failed: %v", label, err)
				return uiaEFail
			}
			hr := uint32(call(procUiaDisconnectProvider, base))
			if hr != hrUIASOK {
				t.Errorf("%s: UiaDisconnectProvider hr=%#x, want S_OK (0)", label, hr)
			}
			return hr
		}
	}

	// Scenario 1: external client releases first; server enqueues under its own
	// authoritative ref and disconnects on the STA thread safe point.
	node1 := &uiaSpikeNode{}
	base1, err := newUIANodeCOM(uiaAllEnabledNodeMask, node1)
	if err != nil {
		t.Fatal(err)
	}
	base1Owned := true
	t.Cleanup(func() {
		if base1Owned {
			uiaNodeReleaseBase(base1)
		}
	})
	hwnd1, runOnSTA1, detach1, stop1 := startUIAStage0STAWindow(t, base1, node1)
	mtaDone := make(chan error, 1)
	go func() {
		client, cerr := newUIAClient()
		if cerr != nil {
			mtaDone <- cerr
			return
		}
		defer client.close()
		el, cerr := client.elementFromHandle(hwnd1)
		if cerr != nil {
			mtaDone <- cerr
			return
		}
		el.release()
		mtaDone <- nil
	}()
	if cerr := <-mtaDone; cerr != nil {
		t.Fatalf("scenario 1 MTA fetch failed: %v", cerr)
	}
	detach1()
	var q1 uiaDisconnectQueue
	var flushed int
	var deferred bool
	runOnSTA1(func() {
		if !q1.enqueue(base1, uiaNodeAddRefBase) {
			t.Errorf("q1.enqueue failed")
			return
		}
		uiaNodeReleaseBase(base1)
		base1Owned = false
		flushed, deferred = q1.flush(func() bool { return true }, disconnectStrict("scenario1"), uiaNodeReleaseBase)
	})
	if flushed != 1 || deferred || q1.len() != 0 || q1.quarantinedLen() != 0 {
		t.Fatalf("scenario 1 flush: flushed=%d deferred=%v len=%d q=%d", flushed, deferred, q1.len(), q1.quarantinedLen())
	}
	stop1()
	t.Logf("after scenario 1: nodes=%d ranges=%d", uiaNodePool.activeCount(), uiaTextRangePool.activeCount())
	uiaAssertPoolsEmpty(t)

	// Scenario 2: external CUIAutomation8 client keeps a live element while the
	// STA thread disconnects and drops the queue ref first; the client releases afterward.
	node2 := &uiaSpikeNode{}
	base2, err := newUIANodeCOM(uiaAllEnabledNodeMask, node2)
	if err != nil {
		t.Fatal(err)
	}
	base2Owned := true
	extRefHeld := false
	t.Cleanup(func() {
		if extRefHeld {
			uiaNodeReleaseBase(base2)
		}
		if base2Owned {
			uiaNodeReleaseBase(base2)
		}
	})
	hwnd2, runOnSTA2, detach2, stop2 := startUIAStage0STAWindow(t, base2, node2)
	extAcquired := make(chan error, 1)
	releaseExt := make(chan struct{})
	extDone := make(chan struct{})
	var extCloseOnce sync.Once
	closeExt := func() {
		extCloseOnce.Do(func() {
			close(releaseExt)
			<-extDone
		})
	}
	t.Cleanup(closeExt)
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
		t.Fatalf("scenario 2 MTA acquire failed: %v", cerr)
	}
	if extRef := uiaNodeAddRefBase(base2); extRef < 2 {
		t.Fatalf("scenario 2 extRef = %d, want >= 2", extRef)
	}
	extRefHeld = true
	detach2()
	var q2 uiaDisconnectQueue
	runOnSTA2(func() {
		if !q2.enqueue(base2, uiaNodeAddRefBase) {
			t.Errorf("q2.enqueue failed")
			return
		}
		uiaNodeReleaseBase(base2)
		base2Owned = false
		flushed, deferred = q2.flush(func() bool { return true }, disconnectStrict("scenario2"), uiaNodeReleaseBase)
	})
	if flushed != 1 || deferred || q2.len() != 0 || q2.quarantinedLen() != 0 {
		t.Fatalf("scenario 2 flush: flushed=%d deferred=%v len=%d q=%d", flushed, deferred, q2.len(), q2.quarantinedLen())
	}
	if got := uiaNodePool.activeCount(); got != 1 {
		t.Fatalf("scenario 2 activeCount before external release = %d, want 1", got)
	}
	// Release both external references after disconnect completed.
	closeExt()
	uiaNodeReleaseBase(base2)
	extRefHeld = false
	stop2()
	t.Logf("after scenario 2: nodes=%d ranges=%d", uiaNodePool.activeCount(), uiaTextRangePool.activeCount())
	uiaAssertPoolsEmpty(t)

	// Scenario 3: real STA-hosted provider first hits RPC_E_CANTCALLOUT_ININPUTSYNCCALL
	// (keeps head and ref), then drains with real UiaDisconnectProvider == S_OK on the STA safe point.
	node3 := &uiaSpikeNode{}
	base3, err := newUIANodeCOM(uiaAllEnabledNodeMask, node3)
	if err != nil {
		t.Fatal(err)
	}
	base3Owned := true
	t.Cleanup(func() {
		if base3Owned {
			uiaNodeReleaseBase(base3)
		}
	})
	hwnd3, runOnSTA3, detach3, stop3 := startUIAStage0STAWindow(t, base3, node3)
	mtaDone3 := make(chan error, 1)
	go func() {
		client, cerr := newUIAClient()
		if cerr != nil {
			mtaDone3 <- cerr
			return
		}
		defer client.close()
		el, cerr := client.elementFromHandle(hwnd3)
		if cerr != nil {
			mtaDone3 <- cerr
			return
		}
		el.release()
		mtaDone3 <- nil
	}()
	if cerr := <-mtaDone3; cerr != nil {
		t.Fatalf("scenario 3 MTA fetch failed: %v", cerr)
	}
	detach3()
	var q3 uiaDisconnectQueue
	runOnSTA3(func() {
		if !q3.enqueue(base3, uiaNodeAddRefBase) {
			t.Errorf("q3.enqueue failed")
			return
		}
		uiaNodeReleaseBase(base3)
		base3Owned = false
		flushed, deferred = q3.flush(func() bool { return true }, func(uintptr) uint32 {
			return hrUIACantCalloutInInputSyncCall
		}, uiaNodeReleaseBase)
	})
	if flushed != 0 || !deferred || q3.len() != 1 || q3.quarantinedLen() != 0 || uiaNodePool.activeCount() != 1 {
		runOnSTA3(func() { q3.drainAfterDisconnectAll(uiaNodeReleaseBase) })
		t.Fatalf("scenario 3 deferred: flushed=%d deferred=%v len=%d q=%d active=%d",
			flushed, deferred, q3.len(), q3.quarantinedLen(), uiaNodePool.activeCount())
	}
	runOnSTA3(func() {
		flushed, deferred = q3.flush(func() bool { return true }, disconnectStrict("scenario3"), uiaNodeReleaseBase)
	})
	if flushed != 1 || deferred || q3.len() != 0 || q3.quarantinedLen() != 0 {
		runOnSTA3(func() { q3.drainAfterDisconnectAll(uiaNodeReleaseBase) })
		t.Fatalf("scenario 3 drain: flushed=%d deferred=%v len=%d q=%d", flushed, deferred, q3.len(), q3.quarantinedLen())
	}
	stop3()
	t.Logf("after scenario 3: nodes=%d ranges=%d", uiaNodePool.activeCount(), uiaTextRangePool.activeCount())
	uiaAssertPoolsEmpty(t)
}
