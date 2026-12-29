//go:build windows && arm64

package win32

import (
	"math"
	"syscall"
	"unsafe"
)

// uiaARM64Frame is packed on the native stack by uiaARM64CommonEntry and
// copied by value on entry to uiaARM64Dispatch so no stack pointer escapes.
type uiaARM64Frame struct {
	dispatchID uint64     // 0
	r          [5]uintptr // 8..40
	f0         float64    // 48
	f1         float64    // 56
}

var (
	_ = [1]struct{}{}[unsafe.Offsetof(uiaARM64Frame{}.dispatchID)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaARM64Frame{}.r)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaARM64Frame{}.f0)-48]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaARM64Frame{}.f1)-56]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaARM64Frame{})-64]
)

var uiaARM64DispatchCB uintptr //nolint:unused // Referenced by uia_trampoline_windows_arm64.s.

const (
	uiaMethodCountSimple         = 7
	uiaMethodCountFragment       = 9
	uiaMethodCountFragmentRoot   = 5
	uiaMethodCountInvoke         = 4
	uiaMethodCountToggle         = 5
	uiaMethodCountSelection      = 6
	uiaMethodCountSelectionItem  = 8
	uiaMethodCountExpandCollapse = 6
	uiaMethodCountValue          = 6
	uiaMethodCountRangeValue     = 10
	uiaMethodCountGrid           = 6
	uiaMethodCountGridItem       = 8
	uiaMethodCountTable          = 6
	uiaMethodCountTableItem      = 5
	uiaMethodCountWindow         = 12
	uiaMethodCountTextProvider2  = 11
	uiaMethodCountTextRange      = 21
)

func uiaHandleTextRangeFromPointCoords(this, xBits, yBits, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		x := math.Float64frombits(uint64(xBits))
		y := math.Float64frombits(uint64(yBits))
		return uintptr(h.textRangeFromPoint(x, y, (*uintptr)(addrPointer(out))))
	})
}

func uiaARM64FillStubs(dst *[uiaTotalDispatchCount]uintptr)

type uiaARM64DispatchKind uint8

const (
	uiaA64StubNoOut uiaARM64DispatchKind = iota
	uiaA64StubOutPtr
	uiaA64StubOutI32
	uiaA64Custom
)

type uiaARM64VtableRange struct {
	slot  int
	start int
	count int
}

var uiaARM64NodeRanges = [...]uiaARM64VtableRange{
	{uiaSlotSimple, 0, uiaMethodCountSimple},
	{uiaSlotFragment, 7, uiaMethodCountFragment},
	{uiaSlotFragmentRoot, 16, uiaMethodCountFragmentRoot},
	{uiaSlotInvoke, 21, uiaMethodCountInvoke},
	{uiaSlotToggle, 25, uiaMethodCountToggle},
	{uiaSlotSelection, 30, uiaMethodCountSelection},
	{uiaSlotSelectionItem, 36, uiaMethodCountSelectionItem},
	{uiaSlotExpandCollapse, 44, uiaMethodCountExpandCollapse},
	{uiaSlotValue, 50, uiaMethodCountValue},
	{uiaSlotRangeValue, 56, uiaMethodCountRangeValue},
	{uiaSlotGrid, 66, uiaMethodCountGrid},
	{uiaSlotGridItem, 72, uiaMethodCountGridItem},
	{uiaSlotTable, 80, uiaMethodCountTable},
	{uiaSlotTableItem, 86, uiaMethodCountTableItem},
	{uiaSlotWindow, 91, uiaMethodCountWindow},
	{uiaSlotTextProvider2, 103, uiaMethodCountTextProvider2},
}

const uiaARM64RangeStart = 114

type uiaARM64MethodEntry struct {
	slot   int
	method int
	kind   uiaARM64DispatchKind
	outArg int
}

var uiaARM64DispatchTable = buildUIAArm64DispatchTable()

func buildUIAArm64DispatchTable() [uiaTotalDispatchCount]uiaARM64MethodEntry {
	var tbl [uiaTotalDispatchCount]uiaARM64MethodEntry
	for _, vr := range uiaARM64NodeRanges {
		for m := range vr.count {
			tbl[vr.start+m] = uiaARM64MethodEntry{
				slot:   vr.slot,
				method: m,
				kind:   uiaA64Custom,
			}
		}
	}
	for m := range uiaMethodCountTextRange {
		tbl[uiaARM64RangeStart+m] = uiaARM64MethodEntry{
			slot:   -1,
			method: m,
			kind:   uiaA64Custom,
		}
	}
	mark := func(id int, kind uiaARM64DispatchKind, outArg int) {
		tbl[id].kind = kind
		tbl[id].outArg = outArg
	}
	// Fragment (Navigate=10, GetRuntimeId=11, SetFocus=14 are custom handlers)
	mark(13, uiaA64StubOutPtr, 1)
	// FragmentRoot (GetFocus=20 is a custom handler)
	// Invoke / Toggle / Selection / SelectionItem / ExpandCollapse / Value /
	// RangeValue / Grid / GridItem / Table / TableItem / Window / TextProvider2 /
	// TextRange are custom handlers.
	return tbl
}

func uiaARM64Dispatch(framePtr uintptr) uintptr {
	f := *(*uiaARM64Frame)(addrPointer(framePtr))
	if f.dispatchID >= uiaTotalDispatchCount {
		return uiaGuardedHRESULT(nil, func() uintptr { return uintptr(uiaENotImpl) })
	}
	entry := uiaARM64DispatchTable[f.dispatchID]
	if entry.slot < 0 {
		return uiaARM64DispatchRange(entry, &f)
	}
	return uiaARM64DispatchNode(entry, &f)
}

func uiaARM64DispatchNode(entry uiaARM64MethodEntry, f *uiaARM64Frame) uintptr {
	switch entry.method {
	case unknownQueryInterface:
		return uiaNodeQI(f.r[0], entry.slot, f.r[1], f.r[2])
	case unknownAddRef:
		return uiaNodeAddRef(f.r[0], entry.slot)
	case unknownRelease:
		return uiaNodeRelease(f.r[0], entry.slot)
	}
	switch entry.kind {
	case uiaA64StubOutPtr:
		return uiaHandleNodeStubOutPtr(f.r[0], entry.slot, f.r[entry.outArg])
	case uiaA64Custom:
	}
	switch f.dispatchID {
	case 3:
		return uiaHandleGetProviderOptions(f.r[0], f.r[1])
	case 4:
		return uiaHandleGetPatternProvider(f.r[0], f.r[1], f.r[2])
	case 5:
		return uiaHandleGetPropertyValue(f.r[0], f.r[1], f.r[2])
	case 6:
		return uiaHandleGetHostRawElementProvider(f.r[0], f.r[1])
	case 10:
		return uiaHandleNavigate(f.r[0], f.r[1], f.r[2])
	case 11:
		return uiaHandleGetRuntimeID(f.r[0], f.r[1])
	case 12:
		return uiaHandleGetBoundingRectangle(f.r[0], f.r[1])
	case 14:
		return uiaHandleFragmentSetFocus(f.r[0])
	case 15:
		return uiaHandleGetFragmentRoot(f.r[0], f.r[1])
	case 19:
		// AAPCS64: X0=this, D0=x, D1=y, X1=out
		return uiaHandleElemFromPointBits(f.r[0], uintptr(math.Float64bits(f.f0)), uintptr(math.Float64bits(f.f1)), f.r[1])
	case 20:
		return uiaHandleGetFocus(f.r[0], f.r[1])
	case 24:
		return uiaHandleInvoke(f.r[0])
	case 28:
		return uiaHandleToggle(f.r[0])
	case 29:
		return uiaHandleGetToggleState(f.r[0], f.r[1])
	case 33:
		return uiaHandleSelectionGetSelection(f.r[0], f.r[1])
	case 34:
		return uiaHandleSelectionCanSelectMultiple(f.r[0], f.r[1])
	case 35:
		return uiaHandleSelectionIsSelectionRequired(f.r[0], f.r[1])
	case 39:
		return uiaHandleSelectionItemSelect(f.r[0])
	case 40:
		return uiaHandleSelectionItemAddToSelection(f.r[0])
	case 41:
		return uiaHandleSelectionItemRemoveFromSelection(f.r[0])
	case 42:
		return uiaHandleSelectionItemGetIsSelected(f.r[0], f.r[1])
	case 43:
		return uiaHandleSelectionItemGetContainer(f.r[0], f.r[1])
	case 47:
		return uiaHandleExpand(f.r[0])
	case 48:
		return uiaHandleCollapse(f.r[0])
	case 49:
		return uiaHandleGetExpandCollapseState(f.r[0], f.r[1])
	case 53:
		return uiaHandleValueSetValue(f.r[0], f.r[1])
	case 54:
		return uiaHandleValueGetValue(f.r[0], f.r[1])
	case 55:
		return uiaHandleValueIsReadOnly(f.r[0], f.r[1])
	case 59:
		// AAPCS64: X0=this, D0=val
		return uiaHandleRangeSetValBits(f.r[0], uintptr(math.Float64bits(f.f0)))
	case 60:
		return uiaHandleRangeGetValue(f.r[0], f.r[1])
	case 61:
		return uiaHandleRangeIsReadOnly(f.r[0], f.r[1])
	case 62:
		return uiaHandleRangeGetMaximum(f.r[0], f.r[1])
	case 63:
		return uiaHandleRangeGetMinimum(f.r[0], f.r[1])
	case 64:
		return uiaHandleRangeGetLargeChange(f.r[0], f.r[1])
	case 65:
		return uiaHandleRangeGetSmallChange(f.r[0], f.r[1])
	case 69:
		// AAPCS64: X0=this, W1=row, W2=col, X3=out
		return uiaHandleGridGetItem(f.r[0], f.r[1], f.r[2], f.r[3])
	case 70:
		return uiaHandleGridGetRowCount(f.r[0], f.r[1])
	case 71:
		return uiaHandleGridGetColumnCount(f.r[0], f.r[1])
	case 75:
		return uiaHandleGridItemGetRow(f.r[0], f.r[1])
	case 76:
		return uiaHandleGridItemGetColumn(f.r[0], f.r[1])
	case 77:
		return uiaHandleGridItemGetRowSpan(f.r[0], f.r[1])
	case 78:
		return uiaHandleGridItemGetColumnSpan(f.r[0], f.r[1])
	case 79:
		return uiaHandleGridItemGetContainingGrid(f.r[0], f.r[1])
	case 83:
		return uiaHandleTableGetRowHeaders(f.r[0], f.r[1])
	case 84:
		return uiaHandleTableGetColumnHeaders(f.r[0], f.r[1])
	case 85:
		return uiaHandleTableGetRowOrColumnMajor(f.r[0], f.r[1])
	case 89:
		return uiaHandleTableItemGetRowHeaderItems(f.r[0], f.r[1])
	case 90:
		return uiaHandleTableItemGetColumnHeaderItems(f.r[0], f.r[1])
	case 94:
		// AAPCS64: X0=this, W1=state
		return uiaHandleWindowSetVisualState(f.r[0], f.r[1])
	case 95:
		return uiaHandleWindowClose(f.r[0])
	case 96:
		// AAPCS64: X0=this, W1=milliseconds, X2=out
		return uiaHandleWindowWaitForInputIdle(f.r[0], f.r[1], f.r[2])
	case 97:
		return uiaHandleWindowCanMaximize(f.r[0], f.r[1])
	case 98:
		return uiaHandleWindowCanMinimize(f.r[0], f.r[1])
	case 99:
		return uiaHandleWindowIsModal(f.r[0], f.r[1])
	case 100:
		return uiaHandleWindowGetVisualState(f.r[0], f.r[1])
	case 101:
		return uiaHandleWindowGetInteractionState(f.r[0], f.r[1])
	case 102:
		return uiaHandleWindowIsTopmost(f.r[0], f.r[1])
	case 106:
		return uiaHandleTextGetSelection(f.r[0], f.r[1])
	case 107:
		return uiaHandleTextGetVisibleRanges(f.r[0], f.r[1])
	case 108:
		return uiaHandleTextRangeFromChild(f.r[0], f.r[1], f.r[2])
	case 109:
		// AAPCS64: X0=this, D0=pt.x, D1=pt.y (HFA), X1=out
		return uiaHandleTextRangeFromPointCoords(f.r[0], uintptr(math.Float64bits(f.f0)), uintptr(math.Float64bits(f.f1)), f.r[1])
	case 110:
		return uiaHandleTextGetDocumentRange(f.r[0], f.r[1])
	case 111:
		return uiaHandleTextSupportedSelection(f.r[0], f.r[1])
	case 112:
		return uiaHandleTextRangeFromAnnotation(f.r[0], f.r[1], f.r[2])
	case 113:
		return uiaHandleTextGetCaretRange(f.r[0], f.r[1], f.r[2])
	default:
		return uiaGuardedHRESULT(nil, func() uintptr { return uintptr(uiaENotImpl) })
	}
}

func uiaARM64DispatchRange(entry uiaARM64MethodEntry, f *uiaARM64Frame) uintptr {
	switch entry.method {
	case unknownQueryInterface:
		return uiaRangeQI(f.r[0], f.r[1], f.r[2])
	case unknownAddRef:
		return uiaRangeAddRef(f.r[0])
	case unknownRelease:
		return uiaRangeRelease(f.r[0])
	}
	switch entry.kind {
	case uiaA64StubNoOut:
		return uiaHandleRangeStubNoOut(f.r[0])
	case uiaA64StubOutPtr:
		return uiaHandleRangeStubOutPtr(f.r[0], f.r[entry.outArg])
	case uiaA64StubOutI32:
		return uiaHandleRangeStubOutI32(f.r[0], f.r[entry.outArg])
	default:
	}
	switch f.dispatchID {
	case 117:
		return uiaHandleRangeClone(f.r[0], f.r[1])
	case 118:
		return uiaHandleRangeCompare(f.r[0], f.r[1], f.r[2])
	case 119:
		return uiaHandleRangeCompareEndpoints(f.r[0], f.r[1], f.r[2], f.r[3], f.r[4])
	case 120:
		return uiaHandleRangeExpandToEnclosingUnit(f.r[0], f.r[1])
	case 121:
		// FindAttribute: X0=this, W1=attrID, X2=&VARIANT, W3=backward, X4=out
		return uiaHandleRangeFindAttribute(f.r[0], f.r[1], f.r[2], f.r[3], f.r[4])
	case 122:
		return uiaHandleRangeFindText(f.r[0], f.r[1], f.r[2], f.r[3], f.r[4])
	case 123:
		return uiaHandleRangeGetAttributeValue(f.r[0], f.r[1], f.r[2])
	case 124:
		return uiaHandleRangeGetBoundingRectangles(f.r[0], f.r[1])
	case 125:
		return uiaHandleRangeGetEnclosingElement(f.r[0], f.r[1])
	case 126:
		return uiaHandleRangeGetText(f.r[0], f.r[1], f.r[2])
	case 127:
		return uiaHandleRangeMove(f.r[0], f.r[1], f.r[2], f.r[3])
	case 128:
		return uiaHandleRangeMoveEndpointByUnit(f.r[0], f.r[1], f.r[2], f.r[3], f.r[4])
	case 129:
		return uiaHandleRangeMoveEndpointByRange(f.r[0], f.r[1], f.r[2], f.r[3])
	case 130:
		return uiaHandleRangeSelect(f.r[0])
	case 131:
		return uiaHandleRangeAddToSelection(f.r[0])
	case 132:
		return uiaHandleRangeRemoveFromSelection(f.r[0])
	case 133:
		return uiaHandleRangeScrollIntoView(f.r[0], f.r[1])
	case 134:
		return uiaHandleRangeGetChildren(f.r[0], f.r[1])
	default:
		return uiaGuardedHRESULT(nil, func() uintptr { return uintptr(uiaENotImpl) })
	}
}

func initUIAVtables() uiaVtableBundle {
	// Publish the single shared NewCallback target before any vtable is exposed.
	uiaARM64DispatchCB = syscall.NewCallback(uiaARM64Dispatch)
	var stubs [uiaTotalDispatchCount]uintptr
	uiaARM64FillStubs(&stubs)

	var b uiaVtableBundle
	for _, vr := range uiaARM64NodeRanges {
		b.nodes[vr.slot] = allocOffHeapVtable(stubs[vr.start : vr.start+vr.count])
	}
	b.textRange = allocOffHeapVtable(stubs[uiaARM64RangeStart : uiaARM64RangeStart+uiaMethodCountTextRange])
	b.slotsUsed = 1
	return b
}
