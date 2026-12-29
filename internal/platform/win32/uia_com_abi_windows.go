//go:build windows && (amd64 || arm64)

package win32

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	uiaTotalDispatchCount = 135

	uiaRootObjectID int32 = -25

	uiaInvokePatternID         int32 = 10000
	uiaSelectionPatternID      int32 = 10001
	uiaValuePatternID          int32 = 10002
	uiaRangeValuePatternID     int32 = 10003
	uiaScrollPatternID         int32 = 10004
	uiaExpandCollapsePatternID int32 = 10005
	uiaGridPatternID           int32 = 10006
	uiaGridItemPatternID       int32 = 10007
	uiaWindowPatternID         int32 = 10009
	uiaSelectionItemPatternID  int32 = 10010
	uiaTablePatternID          int32 = 10012
	uiaTableItemPatternID      int32 = 10013
	uiaTextPatternID           int32 = 10014
	uiaTogglePatternID         int32 = 10015
	uiaScrollItemPatternID     int32 = 10017
	uiaTextPattern2ID          int32 = 10024

	uiaProviderOptionsServerSide      int32  = 0x2
	uiaProviderOptionsUseComThreading int32  = 0x20
	uiaProviderOptionsRefuseNonClient int32  = 0x40
	uiaProviderOptionsStandard        int32  = uiaProviderOptionsServerSide | uiaProviderOptionsUseComThreading
	uiaProviderOptionsOverlay         int32  = uiaProviderOptionsStandard | uiaProviderOptionsRefuseNonClient
	uiaENotImpl                       uint32 = 0x80004001
	uiaENoInterface                   uint32 = 0x80004002
	uiaEPointer                       uint32 = 0x80004003
	uiaEFail                          uint32 = 0x80004005
	uiaEUnexpected                    uint32 = 0x8000FFFF
	uiaEOutOfMemory                   uint32 = 0x8007000e
	uiaVariantTypeEmpty               uint16 = 0
	uiaVariantTypeI4                  uint16 = 3
	uiaVariantTypeR8                  uint16 = 5
	uiaVariantTypeBSTR                uint16 = 8
	uiaVariantTypeBool                uint16 = 11
	uiaVariantTypeUnknown             uint16 = 13
	uiaVariantTypeArray               uint16 = 0x2000
	uiaDefaultMaxLPCWSTRUnits                = 1 << 20
	uiaSupportedTextSelectionNone     int32  = 0
	uiaSupportedTextSelectionSingle   int32  = 1
)

// Provider interface IIDs from UIAutomationCore.idl. Every symbol carries the
// Provider suffix so names never collide with client IIDs in tests.
var (
	iidUIARawElementProviderSimple = windows.GUID{
		Data1: 0xd6dd68d1, Data2: 0x86fd, Data3: 0x4332,
		Data4: [8]byte{0x86, 0x66, 0x9a, 0xbe, 0xde, 0xa2, 0xd2, 0x4c},
	}
	iidUIARawElementProviderFragment = windows.GUID{
		Data1: 0xf7063da8, Data2: 0x8359, Data3: 0x439c,
		Data4: [8]byte{0x92, 0x97, 0xbb, 0xc5, 0x29, 0x9a, 0x7d, 0x87},
	}
	iidUIARawElementProviderFragmentRoot = windows.GUID{
		Data1: 0x620ce2a5, Data2: 0xab8f, Data3: 0x40a9,
		Data4: [8]byte{0x86, 0xcb, 0xde, 0x3c, 0x75, 0x59, 0x9b, 0x58},
	}
	iidUIAInvokeProvider = windows.GUID{
		Data1: 0x54fcb24b, Data2: 0xe18e, Data3: 0x47a2,
		Data4: [8]byte{0xb4, 0xd3, 0xec, 0xcb, 0xe7, 0x75, 0x99, 0xa2},
	}
	iidUIAToggleProvider = windows.GUID{
		Data1: 0x56d00bd0, Data2: 0xc4f4, Data3: 0x433c,
		Data4: [8]byte{0xa8, 0x36, 0x1a, 0x52, 0xa5, 0x7e, 0x08, 0x92},
	}
	iidUIASelectionProvider = windows.GUID{
		Data1: 0xfb8b03af, Data2: 0x3bdf, Data3: 0x48d4,
		Data4: [8]byte{0xbd, 0x36, 0x1a, 0x65, 0x79, 0x3b, 0xe1, 0x68},
	}
	iidUIASelectionItemProvider = windows.GUID{
		Data1: 0x2acad808, Data2: 0xb2d4, Data3: 0x452d,
		Data4: [8]byte{0xa4, 0x07, 0x91, 0xff, 0x1a, 0xd1, 0x67, 0xb2},
	}
	iidUIAExpandCollapseProvider = windows.GUID{
		Data1: 0xd847d3a5, Data2: 0xcab0, Data3: 0x4a98,
		Data4: [8]byte{0x8c, 0x32, 0xec, 0xb4, 0x5c, 0x59, 0xad, 0x24},
	}
	iidUIAValueProvider = windows.GUID{
		Data1: 0xc7935180, Data2: 0x6fb3, Data3: 0x4201,
		Data4: [8]byte{0xb1, 0x74, 0x7d, 0xf7, 0x3a, 0xdb, 0xf6, 0x4a},
	}
	iidUIARangeValueProvider = windows.GUID{
		Data1: 0x36dc7aef, Data2: 0x33e6, Data3: 0x4691,
		Data4: [8]byte{0xaf, 0xe1, 0x2b, 0xe7, 0x27, 0x4b, 0x3d, 0x33},
	}
	iidUIAScrollProvider = windows.GUID{
		Data1: 0xb38b8077, Data2: 0x1fc3, Data3: 0x42a5,
		Data4: [8]byte{0x8c, 0xae, 0xd4, 0x0c, 0x22, 0x15, 0x05, 0x5a},
	}
	iidUIAScrollItemProvider = windows.GUID{
		Data1: 0x2360c714, Data2: 0x4bf1, Data3: 0x4b26,
		Data4: [8]byte{0xba, 0x65, 0x9b, 0x21, 0x31, 0x61, 0x27, 0xeb},
	}
	iidUIAGridProvider = windows.GUID{
		Data1: 0xb17d6187, Data2: 0x0907, Data3: 0x464b,
		Data4: [8]byte{0xa1, 0x68, 0x0e, 0xf1, 0x7a, 0x15, 0x72, 0xb1},
	}
	iidUIAGridItemProvider = windows.GUID{
		Data1: 0xd02541f1, Data2: 0xfb81, Data3: 0x4d64,
		Data4: [8]byte{0xae, 0x32, 0xf5, 0x20, 0xf8, 0xa6, 0xdb, 0xd1},
	}
	iidUIATableProvider = windows.GUID{
		Data1: 0x9c860395, Data2: 0x97b3, Data3: 0x490a,
		Data4: [8]byte{0xb5, 0x2a, 0x85, 0x8c, 0xc2, 0x2a, 0xf1, 0x66},
	}
	iidUIATableItemProvider = windows.GUID{
		Data1: 0xb9734fa6, Data2: 0x771f, Data3: 0x4d78,
		Data4: [8]byte{0x9c, 0x90, 0x25, 0x17, 0x99, 0x93, 0x49, 0xcd},
	}
	iidUIAWindowProvider = windows.GUID{
		Data1: 0x987df77b, Data2: 0xdb06, Data3: 0x4d77,
		Data4: [8]byte{0x8f, 0x8a, 0x86, 0xa9, 0xc3, 0xbb, 0x90, 0xb9},
	}
	iidUIATextProvider = windows.GUID{
		Data1: 0x3589c92c, Data2: 0x63f3, Data3: 0x4367,
		Data4: [8]byte{0x99, 0xbb, 0xad, 0xa6, 0x53, 0xb7, 0x7c, 0xf2},
	}
	iidUIATextProvider2 = windows.GUID{
		Data1: 0x0dc5e6ed, Data2: 0x3e16, Data3: 0x4bf1,
		Data4: [8]byte{0x8f, 0x9a, 0xa9, 0x79, 0x87, 0x8b, 0xc1, 0x95},
	}
	iidUIATextRangeProvider = windows.GUID{
		Data1: 0x5347ad7b, Data2: 0xc355, Data3: 0x46f8,
		Data4: [8]byte{0xaf, 0xf5, 0x90, 0x90, 0x33, 0x58, 0x2f, 0x63},
	}
)

var (
	uiaABIOleAut32 = windows.NewLazySystemDLL("oleaut32.dll")

	procInSendMessageEx = user32.NewProc("InSendMessageEx")

	procUiaSysAllocStringLen     = uiaABIOleAut32.NewProc("SysAllocStringLen")
	procUiaSysFreeString         = uiaABIOleAut32.NewProc("SysFreeString")
	procUiaSysStringLen          = uiaABIOleAut32.NewProc("SysStringLen")
	procUiaSafeArrayCreateVector = uiaABIOleAut32.NewProc("SafeArrayCreateVector")
	procUiaSafeArrayAccessData   = uiaABIOleAut32.NewProc("SafeArrayAccessData")
	procUiaSafeArrayUnaccessData = uiaABIOleAut32.NewProc("SafeArrayUnaccessData")
	procUiaSafeArrayDestroy      = uiaABIOleAut32.NewProc("SafeArrayDestroy")
	procUiaVariantClear          = uiaABIOleAut32.NewProc("VariantClear")

	procUiaDisconnectProvider                  = uiautomationcore.NewProc("UiaDisconnectProvider")
	procUiaDisconnectAllProviders              = uiautomationcore.NewProc("UiaDisconnectAllProviders")
	procUiaHostProviderFromHwnd                = uiautomationcore.NewProc("UiaHostProviderFromHwnd")
	procUiaRaiseStructureChangedEvent          = uiautomationcore.NewProc("UiaRaiseStructureChangedEvent")
	procUiaRaiseAutomationEvent                = uiautomationcore.NewProc("UiaRaiseAutomationEvent")
	procUiaRaiseAutomationPropertyChangedEvent = uiautomationcore.NewProc("UiaRaiseAutomationPropertyChangedEvent")
	procUiaGetReservedNotSupportedValue        = uiautomationcore.NewProc("UiaGetReservedNotSupportedValue")
)

// uiaNodeCOM is the fixed 160-byte off-heap COM shell shared by all UIA node
// providers. It holds zero Go pointers; slots 10 and 11 stay zero in v1.
type uiaNodeCOM struct {
	vtables  [uiaNodeSlotCount]uintptr
	refs     comRefCount
	slot     int32
	gen      uint32
	reserved uint32
}

// uiaTextRangeCOM is the fixed 24-byte off-heap COM shell for ITextRangeProvider.
type uiaTextRangeCOM struct {
	vtable uintptr
	refs   comRefCount
	pad    uint32
	slot   int32
	gen    uint32
}

// uiaVariant matches the 64-bit Windows VARIANT layout (24 bytes, 8-byte aligned).
type uiaVariant struct {
	vt         uint16
	wReserved1 uint16
	wReserved2 uint16
	wReserved3 uint16
	data       [2]uint64
}

// uiaPoint matches UIAutomationCore's UiaPoint (16 bytes).
type uiaPoint struct {
	x float64
	y float64
}

// uiaRect matches UIAutomationCore's UiaRect (32 bytes: left, top, width, height).
type uiaRect struct {
	left   float64
	top    float64
	width  float64
	height float64
}

// Bidirectional compile-time layout and alignment assertions (exact equality).
var (
	_ = [1]struct{}{}[unsafe.Offsetof(uiaNodeCOM{}.vtables)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaNodeCOM{}.refs)-144]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaNodeCOM{}.slot)-148]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaNodeCOM{}.gen)-152]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaNodeCOM{}.reserved)-156]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaNodeCOM{})-160]
	_ = [1]struct{}{}[unsafe.Alignof(uiaNodeCOM{})-8]

	_ = [1]struct{}{}[unsafe.Offsetof(uiaTextRangeCOM{}.vtable)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaTextRangeCOM{}.refs)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaTextRangeCOM{}.pad)-12]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaTextRangeCOM{}.slot)-16]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaTextRangeCOM{}.gen)-20]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaTextRangeCOM{})-24]
	_ = [1]struct{}{}[unsafe.Alignof(uiaTextRangeCOM{})-8]

	_ = [1]struct{}{}[unsafe.Offsetof(uiaVariant{}.vt)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaVariant{}.wReserved1)-2]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaVariant{}.wReserved2)-4]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaVariant{}.wReserved3)-6]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaVariant{}.data)-8]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaVariant{})-24]
	_ = [1]struct{}{}[unsafe.Alignof(uiaVariant{})-8]

	_ = [1]struct{}{}[unsafe.Offsetof(uiaPoint{}.x)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaPoint{}.y)-8]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaPoint{})-16]
	_ = [1]struct{}{}[unsafe.Alignof(uiaPoint{})-8]

	_ = [1]struct{}{}[unsafe.Offsetof(uiaRect{}.left)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaRect{}.top)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaRect{}.width)-16]
	_ = [1]struct{}{}[unsafe.Offsetof(uiaRect{}.height)-24]
	_ = [1]struct{}{}[unsafe.Sizeof(uiaRect{})-32]
	_ = [1]struct{}{}[unsafe.Alignof(uiaRect{})-8]
)

// uiaNodeHandler defines the COM method dispatch surface used by the fixed
// offset node shell in stage 0 and future uiaBridge implementations.
type uiaNodeHandler interface {
	providerOptions() int32
	propertyValue(propID int32, out *uiaVariant) uint32
	hostRawElementProvider(out *uintptr) uint32
	navigate(direction int32, out *uintptr) uint32
	getRuntimeID(out *uintptr) uint32
	boundingRect(out *uiaRect) uint32
	fragmentRoot(base uintptr, out *uintptr) uint32
	fragmentSetFocus() uint32
	elementProviderFromPoint(base uintptr, x, y float64, out *uintptr) uint32
	getFocus(out *uintptr) uint32
	invoke() uint32
	toggle() uint32
	toggleGetState(out *int32) uint32
	selectionGetSelection(out *uintptr) uint32
	selectionCanSelectMultiple(out *int32) uint32
	selectionIsSelectionRequired(out *int32) uint32
	selectionItemSelect() uint32
	selectionItemAddToSelection() uint32
	selectionItemRemoveFromSelection() uint32
	selectionItemGetIsSelected(out *int32) uint32
	selectionItemGetContainer(out *uintptr) uint32
	expandCollapseExpand() uint32
	expandCollapseCollapse() uint32
	expandCollapseGetState(out *int32) uint32
	rangeValueSetValue(val float64) uint32
	rangeValueGetValue(out *float64) uint32
	rangeValueIsReadOnly(out *int32) uint32
	rangeValueGetMaximum(out *float64) uint32
	rangeValueGetMinimum(out *float64) uint32
	rangeValueGetLargeChange(out *float64) uint32
	rangeValueGetSmallChange(out *float64) uint32
	valueSetValue(val string, valid bool) uint32
	valueGetValue(out *uintptr) uint32
	valueIsReadOnly(out *int32) uint32
	gridGetItem(row, col int32, out *uintptr) uint32
	gridGetRowCount(out *int32) uint32
	gridGetColumnCount(out *int32) uint32
	gridItemGetRow(out *int32) uint32
	gridItemGetColumn(out *int32) uint32
	gridItemGetRowSpan(out *int32) uint32
	gridItemGetColumnSpan(out *int32) uint32
	gridItemGetContainingGrid(out *uintptr) uint32
	tableGetRowHeaders(out *uintptr) uint32
	tableGetColumnHeaders(out *uintptr) uint32
	tableGetRowOrColumnMajor(out *int32) uint32
	tableItemGetRowHeaderItems(out *uintptr) uint32
	tableItemGetColumnHeaderItems(out *uintptr) uint32
	windowSetVisualState(state int32) uint32
	windowClose() uint32
	windowWaitForInputIdle(milliseconds int32, out *int32) uint32
	windowCanMaximize(out *int32) uint32
	windowCanMinimize(out *int32) uint32
	windowIsModal(out *int32) uint32
	windowGetVisualState(out *int32) uint32
	windowGetInteractionState(out *int32) uint32
	windowIsTopmost(out *int32) uint32
	textRangeFromPoint(x, y float64, out *uintptr) uint32
	textGetDocumentRange(out *uintptr) uint32
	textGetCaretRange(isActive *int32, out *uintptr) uint32
}

// uiaTextProviderExtHandler optionally extends uiaNodeHandler with Stage 3B
// ITextProvider2 methods so Stage 0 spikes and retired tombstones stay untouched.
type uiaTextProviderExtHandler interface {
	textGetSelection(out *uintptr) uint32
	textGetVisibleRanges(out *uintptr) uint32
	textRangeFromChild(child uintptr, out *uintptr) uint32
	textSupportedTextSelection(out *int32) uint32
	textRangeFromAnnotation(annotation uintptr, out *uintptr) uint32
}

// uiaTextRangeHandler defines the ITextRangeProvider dispatch surface.
type uiaTextRangeHandler interface {
	findAttribute(attrID int32, val uiaVariant, backward bool, out *uintptr) uint32
	findText(text string, backward, ignoreCase bool, out *uintptr) uint32
	getBoundingRectangles(out *uintptr) uint32
	getEnclosingElement(out *uintptr) uint32
	getText(maxLength int32, out *uintptr) uint32
	move(unit, count int32, moved *int32) uint32
	getChildren(out *uintptr) uint32
}

// uiaTextRangeExtHandler optionally extends uiaTextRangeHandler with Stage 3B
// ITextRangeProvider methods so Stage 0 spikes stay untouched.
type uiaTextRangeExtHandler interface {
	isLive() bool
	cloneRange(out *uintptr) uint32
	compare(targetRange uintptr, out *int32) uint32
	compareEndpoints(endpoint int32, targetRange uintptr, targetEndpoint int32, out *int32) uint32
	expandToEnclosingUnit(unit int32) uint32
	getAttributeValue(attrID int32, out *uiaVariant) uint32
	moveEndpointByUnit(endpoint, unit, count int32, moved *int32) uint32
	moveEndpointByRange(endpoint int32, targetRange uintptr, targetEndpoint int32) uint32
	selectRange() uint32
	addToSelection() uint32
	removeFromSelection() uint32
	scrollIntoView(alignToTop bool) uint32
}

var (
	uiaNodePool      comSlotPool[uiaNodeHandler]
	uiaTextRangePool comSlotPool[uiaTextRangeHandler]

	uiaNoteExternalEvent       = platform.NoteExternalEvent
	uiaSafeArrayCreateVectorFn func(vt uint16, lower int32, count uint32) uintptr // optional test seam
	uiaGetNotSupportedValueFn  func(out *uintptr) uint32                          // optional test seam
)

func uiaEnter() {
	uiaNoteExternalEvent(platform.ExternalEventAccessibility)
}

func uiaClearPtr(out uintptr) {
	if out != 0 {
		*(*uintptr)(addrPointer(out)) = 0
	}
}

func uiaClearI32(out uintptr) {
	if out != 0 {
		*(*int32)(addrPointer(out)) = 0
	}
}

func uiaClearF64(out uintptr) {
	if out != 0 {
		*(*float64)(addrPointer(out)) = 0
	}
}

func uiaClearRect(out uintptr) {
	if out != 0 {
		*(*uiaRect)(addrPointer(out)) = uiaRect{}
	}
}

func uiaClearVariant(out uintptr) {
	if out != 0 {
		*(*uiaVariant)(addrPointer(out)) = uiaVariant{}
	}
}

func uiaGuardedHRESULT(clearOut func(), fn func() uintptr) (ret uintptr) {
	if clearOut != nil {
		clearOut()
	}
	if platform.ActiveFFITripped() {
		return uintptr(uiaEUnexpected)
	}
	defer func() {
		if r := recover(); r != nil {
			if clearOut != nil {
				clearOut()
			}
			platform.CatchActiveFFIPanic(r)
			ret = uintptr(uiaEUnexpected)
		}
	}()
	uiaEnter()
	hr := fn()
	if failed(uint32(hr)) && clearOut != nil {
		clearOut()
	}
	return hr
}

func uiaGuardedQI(out uintptr, fn func() uintptr) (ret uintptr) {
	uiaClearPtr(out)
	if platform.ActiveFFITripped() {
		return uintptr(uiaEUnexpected)
	}
	defer func() {
		if r := recover(); r != nil {
			uiaClearPtr(out)
			platform.CatchActiveFFIPanic(r)
			ret = uintptr(uiaEUnexpected)
		}
	}()
	uiaEnter()
	hr := fn()
	if failed(uint32(hr)) {
		uiaClearPtr(out)
	}
	return hr
}

func uiaGuardedCount(fn func() uintptr) (ret uintptr) {
	if platform.ActiveFFITripped() {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
			ret = 0
		}
	}()
	uiaEnter()
	return fn()
}

func uiaAllocZeroed(size uintptr) uintptr {
	if err := procCoTaskMemAlloc.Find(); err != nil {
		return 0
	}
	ptr := call(procCoTaskMemAlloc, size)
	if ptr == 0 {
		return 0
	}
	clear(unsafe.Slice((*byte)(addrPointer(ptr)), size))
	return ptr
}

func uiaSlotForIID(iid windows.GUID) (slot int, ok bool) {
	switch iid {
	case iidIUnknown, iidUIARawElementProviderSimple:
		return uiaSlotSimple, true
	case iidUIARawElementProviderFragment:
		return uiaSlotFragment, true
	case iidUIARawElementProviderFragmentRoot:
		return uiaSlotFragmentRoot, true
	case iidUIAInvokeProvider:
		return uiaSlotInvoke, true
	case iidUIAToggleProvider:
		return uiaSlotToggle, true
	case iidUIASelectionProvider:
		return uiaSlotSelection, true
	case iidUIASelectionItemProvider:
		return uiaSlotSelectionItem, true
	case iidUIAExpandCollapseProvider:
		return uiaSlotExpandCollapse, true
	case iidUIAValueProvider:
		return uiaSlotValue, true
	case iidUIARangeValueProvider:
		return uiaSlotRangeValue, true
	case iidUIAGridProvider:
		return uiaSlotGrid, true
	case iidUIAGridItemProvider:
		return uiaSlotGridItem, true
	case iidUIATableProvider:
		return uiaSlotTable, true
	case iidUIATableItemProvider:
		return uiaSlotTableItem, true
	case iidUIAWindowProvider:
		return uiaSlotWindow, true
	case iidUIATextProvider, iidUIATextProvider2:
		return uiaSlotTextProvider2, true
	default:
		// Slots 10/11 (IScrollProvider/IScrollItemProvider) are reserved zero placeholders.
		return -1, false
	}
}

func uiaSlotForPatternID(patternID int32) (slot int, ok bool) {
	switch patternID {
	case uiaInvokePatternID:
		return uiaSlotInvoke, true
	case uiaTogglePatternID:
		return uiaSlotToggle, true
	case uiaSelectionPatternID:
		return uiaSlotSelection, true
	case uiaSelectionItemPatternID:
		return uiaSlotSelectionItem, true
	case uiaExpandCollapsePatternID:
		return uiaSlotExpandCollapse, true
	case uiaValuePatternID:
		return uiaSlotValue, true
	case uiaRangeValuePatternID:
		return uiaSlotRangeValue, true
	case uiaGridPatternID:
		return uiaSlotGrid, true
	case uiaGridItemPatternID:
		return uiaSlotGridItem, true
	case uiaTablePatternID:
		return uiaSlotTable, true
	case uiaTableItemPatternID:
		return uiaSlotTableItem, true
	case uiaWindowPatternID:
		return uiaSlotWindow, true
	case uiaTextPatternID, uiaTextPattern2ID:
		return uiaSlotTextProvider2, true
	default:
		// UIA_ScrollPatternId / UIA_ScrollItemPatternId return S_OK with *out == 0.
		return -1, false
	}
}

func uiaNodeBase(this uintptr, slot int) uintptr {
	if this == 0 {
		return 0
	}
	return this - uintptr(slot)*unsafe.Sizeof(uintptr(0))
}

func uiaNodeAddRefBase(base uintptr) uint32 {
	if base == 0 {
		return 0
	}
	return (*uiaNodeCOM)(addrPointer(base)).refs.addRef()
}

// uiaNodeFinishRelease frees the off-heap COM shell outside uiaNodePool.mu
// and releases a retired child tombstone's single strong reference to its root.
// The child -> root dependency is a 1-level DAG (root tombstones keep rootBase 0).
func uiaNodeFinishRelease(base uintptr, own *uiaNodeCOM) {
	h, ok := uiaNodePool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, base)
	if ok {
		if rn, isRetired := h.(*uiaRetiredNode); isRetired && rn.rootBase != 0 {
			uiaNodeReleaseBase(rn.rootBase)
		}
	}
}

func uiaNodeReleaseBase(base uintptr) {
	if base == 0 {
		return
	}
	own := (*uiaNodeCOM)(addrPointer(base))
	_, freed := own.refs.release()
	if !freed {
		return
	}
	uiaNodeFinishRelease(base, own)
}

func uiaRangeReleaseBase(base uintptr) {
	if base == 0 {
		return
	}
	own := (*uiaTextRangeCOM)(addrPointer(base))
	_, freed := own.refs.release()
	if !freed {
		return
	}
	_, _ = uiaTextRangePool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, base)
}

const uiaPropNativeWindowHandle int32 = 30020

// uiaRetiredNode replaces *uiaBridgeNode inside uiaNodePool the moment a node
// is retired. It holds zero pointers to uiaBridge, window, or plat so Go GC
// can reclaim them immediately while Windows 11 UiaDisconnectProvider can still
// query the 6 scalar/structural callbacks it requires to release the provider.
type uiaRetiredNode struct {
	providerOpts int32
	runtimeID    int32 // 0 for root
	hwnd         uintptr
	rootBase     uintptr
	hwndDead     atomic.Bool
}

func (r *uiaRetiredNode) isHWNDDead() bool {
	if r.hwndDead.Load() {
		return true
	}
	if r.hwnd != 0 && call(procIsWindow, r.hwnd) == 0 {
		r.hwndDead.Store(true)
		return true
	}
	return false
}

func (r *uiaRetiredNode) providerOptions() int32 {
	return r.providerOpts
}

func (r *uiaRetiredNode) propertyValue(propID int32, out *uiaVariant) uint32 {
	if propID == uiaPropNativeWindowHandle {
		*out = uiaVariant{}
		return 0
	}
	return hrUIAElementNotAvailable
}

func (r *uiaRetiredNode) hostRawElementProvider(out *uintptr) uint32 {
	if r.runtimeID != 0 {
		*out = 0
		return 0
	}
	if r.hwnd == 0 || r.isHWNDDead() {
		*out = 0
		return hrUIAElementNotAvailable
	}
	if procUiaHostProviderFromHwnd.Find() != nil {
		*out = 0
		return 0
	}
	return uint32(call(procUiaHostProviderFromHwnd, r.hwnd, uintptr(unsafe.Pointer(out))))
}

func (*uiaRetiredNode) navigate(_ int32, out *uintptr) uint32 {
	*out = 0
	return 0
}

func (r *uiaRetiredNode) getRuntimeID(out *uintptr) uint32 {
	if r.runtimeID == 0 {
		*out = 0
		return 0
	}
	sa, hr := uiaAllocI4PairSafeArray(uiaAppendRuntimeID, r.runtimeID)
	if failed(hr) {
		return hr
	}
	*out = sa
	return 0
}

func (r *uiaRetiredNode) fragmentRoot(base uintptr, out *uintptr) uint32 {
	target := r.rootBase
	if r.runtimeID == 0 {
		target = base
	}
	if target == 0 {
		*out = 0
		return 0
	}
	if uiaNodeAddRefBase(target) == 0 {
		*out = 0
		return hrUIAElementNotAvailable
	}
	*out = target + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0))
	return 0
}

func (*uiaRetiredNode) boundingRect(*uiaRect) uint32 { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) fragmentSetFocus() uint32     { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) elementProviderFromPoint(uintptr, float64, float64, *uintptr) uint32 {
	return hrUIAElementNotAvailable
}
func (*uiaRetiredNode) getFocus(*uintptr) uint32                   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) invoke() uint32                             { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) toggle() uint32                             { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) toggleGetState(*int32) uint32               { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionGetSelection(*uintptr) uint32      { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionCanSelectMultiple(*int32) uint32   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionIsSelectionRequired(*int32) uint32 { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionItemSelect() uint32                { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionItemAddToSelection() uint32        { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionItemRemoveFromSelection() uint32   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionItemGetIsSelected(*int32) uint32   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) selectionItemGetContainer(*uintptr) uint32  { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) expandCollapseExpand() uint32               { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) expandCollapseCollapse() uint32             { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) expandCollapseGetState(*int32) uint32       { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueSetValue(float64) uint32          { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueGetValue(*float64) uint32         { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueIsReadOnly(*int32) uint32         { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueGetMaximum(*float64) uint32       { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueGetMinimum(*float64) uint32       { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueGetLargeChange(*float64) uint32   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) rangeValueGetSmallChange(*float64) uint32   { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) valueSetValue(string, bool) uint32          { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) valueGetValue(*uintptr) uint32              { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) valueIsReadOnly(*int32) uint32              { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridGetItem(int32, int32, *uintptr) uint32  { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridGetRowCount(*int32) uint32              { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridGetColumnCount(*int32) uint32           { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridItemGetRow(*int32) uint32               { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridItemGetColumn(*int32) uint32            { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridItemGetRowSpan(*int32) uint32           { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridItemGetColumnSpan(*int32) uint32        { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) gridItemGetContainingGrid(*uintptr) uint32  { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) tableGetRowHeaders(*uintptr) uint32         { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) tableGetColumnHeaders(*uintptr) uint32      { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) tableGetRowOrColumnMajor(*int32) uint32     { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) tableItemGetRowHeaderItems(*uintptr) uint32 { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) tableItemGetColumnHeaderItems(*uintptr) uint32 {
	return hrUIAElementNotAvailable
}
func (*uiaRetiredNode) windowSetVisualState(int32) uint32           { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowClose() uint32                         { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowWaitForInputIdle(int32, *int32) uint32 { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowCanMaximize(*int32) uint32             { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowCanMinimize(*int32) uint32             { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowIsModal(*int32) uint32                 { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowGetVisualState(*int32) uint32          { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowGetInteractionState(*int32) uint32     { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) windowIsTopmost(*int32) uint32               { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) textRangeFromPoint(float64, float64, *uintptr) uint32 {
	return hrUIAElementNotAvailable
}
func (*uiaRetiredNode) textGetDocumentRange(*uintptr) uint32      { return hrUIAElementNotAvailable }
func (*uiaRetiredNode) textGetCaretRange(*int32, *uintptr) uint32 { return hrUIAElementNotAvailable }

// uiaLookupNode resolves both live handlers and *uiaRetiredNode tombstones.
// Only the 6 callbacks queried by UiaDisconnectProvider may use it; all other
// entry points must call uiaLookupLiveNode.
func uiaLookupNode(base uintptr) (*uiaNodeCOM, uiaNodeHandler, bool) {
	if base == 0 {
		return nil, nil, false
	}
	own := (*uiaNodeCOM)(addrPointer(base))
	h, ok := uiaNodePool.getWithGen(int(own.slot), own.gen)
	if !ok || h == nil {
		return nil, nil, false
	}
	return own, h, true
}

// uiaLookupLiveNode resolves only active, non-retired node handlers so
// tombstones fail uniformly with UIA_E_ELEMENTNOTAVAILABLE outside disconnect.
func uiaLookupLiveNode(base uintptr) (*uiaNodeCOM, uiaNodeHandler, bool) {
	own, h, ok := uiaLookupNode(base)
	if !ok {
		return nil, nil, false
	}
	if _, isRetired := h.(*uiaRetiredNode); isRetired {
		return nil, nil, false
	}
	return own, h, true
}

func uiaLookupRange(base uintptr) (uiaTextRangeHandler, bool) {
	if base == 0 {
		return nil, false
	}
	own := (*uiaTextRangeCOM)(addrPointer(base))
	return uiaTextRangePool.getWithGen(int(own.slot), own.gen)
}

func uiaNodeQI(this uintptr, slot int, riid, out uintptr) uintptr {
	return uiaGuardedQI(out, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if riid == 0 || this == 0 {
			return uintptr(uiaEPointer)
		}
		base := uiaNodeBase(this, slot)
		own := (*uiaNodeCOM)(addrPointer(base))
		iid := *(*windows.GUID)(addrPointer(riid))
		targetSlot, ok := uiaSlotForIID(iid)
		if !ok || own.vtables[targetSlot] == 0 {
			return uintptr(uiaENoInterface)
		}
		if own.refs.addRef() == 0 {
			return uintptr(uiaENoInterface)
		}
		*(*uintptr)(addrPointer(out)) = base + uintptr(targetSlot)*unsafe.Sizeof(uintptr(0))
		return 0
	})
}

func uiaNodeAddRef(this uintptr, slot int) uintptr {
	return uiaGuardedCount(func() uintptr {
		if this == 0 {
			return 0
		}
		return uintptr(uiaNodeAddRefBase(uiaNodeBase(this, slot)))
	})
}

func uiaNodeRelease(this uintptr, slot int) uintptr {
	return uiaGuardedCount(func() uintptr {
		if this == 0 {
			return 0
		}
		base := uiaNodeBase(this, slot)
		own := (*uiaNodeCOM)(addrPointer(base))
		rem, freed := own.refs.release()
		if !freed {
			return uintptr(rem)
		}
		uiaNodeFinishRelease(base, own)
		return 0
	})
}

func uiaRangeQI(this, riid, out uintptr) uintptr {
	return uiaGuardedQI(out, func() uintptr {
		if out == 0 || riid == 0 || this == 0 {
			return uintptr(uiaEPointer)
		}
		iid := *(*windows.GUID)(addrPointer(riid))
		if iid != iidIUnknown && iid != iidUIATextRangeProvider {
			return uintptr(uiaENoInterface)
		}
		own := (*uiaTextRangeCOM)(addrPointer(this))
		if own.refs.addRef() == 0 {
			return uintptr(uiaENoInterface)
		}
		*(*uintptr)(addrPointer(out)) = this
		return 0
	})
}

func uiaRangeAddRef(this uintptr) uintptr {
	return uiaGuardedCount(func() uintptr {
		if this == 0 {
			return 0
		}
		return uintptr((*uiaTextRangeCOM)(addrPointer(this)).refs.addRef())
	})
}

func uiaRangeRelease(this uintptr) uintptr {
	return uiaGuardedCount(func() uintptr {
		if this == 0 {
			return 0
		}
		own := (*uiaTextRangeCOM)(addrPointer(this))
		rem, freed := own.refs.release()
		if !freed {
			return uintptr(rem)
		}
		_, _ = uiaTextRangePool.takeAndFreeWithGen(int(own.slot), own.gen)
		call(procCoTaskMemFree, this)
		return 0
	})
}

func uiaHandleGetProviderOptions(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotSimple))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		*(*int32)(addrPointer(out)) = h.providerOptions()
		return 0
	})
}

func uiaHandleGetPatternProvider(this, patternIDRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		base := uiaNodeBase(this, uiaSlotSimple)
		own, _, ok := uiaLookupLiveNode(base)
		if !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		patternID := int32(uint32(patternIDRaw))
		slot, supported := uiaSlotForPatternID(patternID)
		if !supported || own.vtables[slot] == 0 {
			// Unsupported patterns return S_OK with *out == 0 (never E_NOINTERFACE).
			*(*uintptr)(addrPointer(out)) = 0
			return 0
		}
		if own.refs.addRef() == 0 {
			return uintptr(hrUIAElementNotAvailable)
		}
		*(*uintptr)(addrPointer(out)) = base + uintptr(slot)*unsafe.Sizeof(uintptr(0))
		return 0
	})
}

func uiaHandleGetPropertyValue(this, propIDRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearVariant(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotSimple))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.propertyValue(int32(uint32(propIDRaw)), (*uiaVariant)(addrPointer(out))))
	})
}

func uiaHandleGetHostRawElementProvider(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotSimple))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.hostRawElementProvider((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleNavigate(this, dirRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotFragment))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		dir := int32(uint32(dirRaw))
		if dir < uiaNavParent || dir > uiaNavLastChild {
			return uintptr(uiaEInvalidArg)
		}
		return uintptr(h.navigate(dir, (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleGetRuntimeID(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotFragment))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getRuntimeID((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleGetFocus(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotFragmentRoot))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getFocus((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleGetBoundingRectangle(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearRect(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotFragment))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.boundingRect((*uiaRect)(addrPointer(out))))
	})
}

func uiaHandleGetFragmentRoot(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		base := uiaNodeBase(this, uiaSlotFragment)
		_, h, ok := uiaLookupNode(base)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.fragmentRoot(base, (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleElemFromPointBits(this, xBits, yBits, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		base := uiaNodeBase(this, uiaSlotFragmentRoot)
		_, h, ok := uiaLookupLiveNode(base)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		x := math.Float64frombits(uint64(xBits))
		y := math.Float64frombits(uint64(yBits))
		return uintptr(h.elementProviderFromPoint(base, x, y, (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleFragmentSetFocus(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotFragment))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.fragmentSetFocus())
	})
}

func uiaHandleInvoke(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotInvoke))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.invoke())
	})
}

func uiaHandleToggle(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotToggle))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.toggle())
	})
}

func uiaHandleGetToggleState(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotToggle))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.toggleGetState((*int32)(addrPointer(out))))
	})
}

func uiaHandleSelectionItemSelect(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelectionItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionItemSelect())
	})
}

func uiaHandleSelectionItemAddToSelection(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelectionItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionItemAddToSelection())
	})
}

func uiaHandleSelectionItemRemoveFromSelection(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelectionItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionItemRemoveFromSelection())
	})
}

func uiaHandleSelectionItemGetIsSelected(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelectionItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionItemGetIsSelected((*int32)(addrPointer(out))))
	})
}

func uiaHandleSelectionItemGetContainer(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelectionItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionItemGetContainer((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleExpand(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotExpandCollapse))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.expandCollapseExpand())
	})
}

func uiaHandleCollapse(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotExpandCollapse))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.expandCollapseCollapse())
	})
}

func uiaHandleGetExpandCollapseState(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotExpandCollapse))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.expandCollapseGetState((*int32)(addrPointer(out))))
	})
}

func uiaHandleRangeSetValBits(this, valBits uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueSetValue(math.Float64frombits(uint64(valBits))))
	})
}

func uiaHandleRangeGetValue(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearF64(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueGetValue((*float64)(addrPointer(out))))
	})
}

func uiaHandleRangeIsReadOnly(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueIsReadOnly((*int32)(addrPointer(out))))
	})
}

func uiaHandleRangeGetMaximum(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearF64(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueGetMaximum((*float64)(addrPointer(out))))
	})
}

func uiaHandleRangeGetMinimum(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearF64(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueGetMinimum((*float64)(addrPointer(out))))
	})
}

func uiaHandleRangeGetLargeChange(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearF64(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueGetLargeChange((*float64)(addrPointer(out))))
	})
}

func uiaHandleRangeGetSmallChange(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearF64(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotRangeValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.rangeValueGetSmallChange((*float64)(addrPointer(out))))
	})
}

func uiaHandleValueSetValue(this, lpcwstr uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		s, valid := readLPCWSTR(lpcwstr, uiaDefaultMaxLPCWSTRUnits)
		return uintptr(h.valueSetValue(s, valid))
	})
}

func uiaHandleValueGetValue(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.valueGetValue((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleValueIsReadOnly(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotValue))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.valueIsReadOnly((*int32)(addrPointer(out))))
	})
}

func uiaHandleTextGetDocumentRange(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.textGetDocumentRange((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTextGetCaretRange(this, isActivePtr, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() {
		uiaClearI32(isActivePtr)
		uiaClearPtr(out)
	}, func() uintptr {
		if isActivePtr == 0 || out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.textGetCaretRange((*int32)(addrPointer(isActivePtr)), (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTextGetSelection(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextProviderExtHandler); ok {
			return uintptr(ext.textGetSelection((*uintptr)(addrPointer(out))))
		}
		sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
		if failed(hr) {
			return uintptr(hr)
		}
		*(*uintptr)(addrPointer(out)) = sa
		return 0
	})
}

func uiaHandleTextGetVisibleRanges(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextProviderExtHandler); ok {
			return uintptr(ext.textGetVisibleRanges((*uintptr)(addrPointer(out))))
		}
		sa, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
		if failed(hr) {
			return uintptr(hr)
		}
		*(*uintptr)(addrPointer(out)) = sa
		return 0
	})
}

func uiaHandleTextRangeFromChild(this, child, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextProviderExtHandler); ok {
			return uintptr(ext.textRangeFromChild(child, (*uintptr)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleTextRangeFromAnnotation(this, annotation, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextProviderExtHandler); ok {
			return uintptr(ext.textRangeFromAnnotation(annotation, (*uintptr)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleTextSupportedSelection(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextProviderExtHandler); ok {
			return uintptr(ext.textSupportedTextSelection((*int32)(addrPointer(out))))
		}
		*(*int32)(addrPointer(out)) = uiaSupportedTextSelectionSingle
		return 0
	})
}

func uiaHandleSelectionGetSelection(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelection))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionGetSelection((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleSelectionCanSelectMultiple(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelection))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionCanSelectMultiple((*int32)(addrPointer(out))))
	})
}

func uiaHandleSelectionIsSelectionRequired(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotSelection))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.selectionIsSelectionRequired((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridGetItem(this, rowRaw, colRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGrid))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridGetItem(int32(uint32(rowRaw)), int32(uint32(colRaw)), (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleGridGetRowCount(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGrid))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridGetRowCount((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridGetColumnCount(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGrid))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridGetColumnCount((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridItemGetRow(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGridItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridItemGetRow((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridItemGetColumn(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGridItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridItemGetColumn((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridItemGetRowSpan(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGridItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridItemGetRowSpan((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridItemGetColumnSpan(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGridItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridItemGetColumnSpan((*int32)(addrPointer(out))))
	})
}

func uiaHandleGridItemGetContainingGrid(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotGridItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.gridItemGetContainingGrid((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTableGetRowHeaders(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTable))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.tableGetRowHeaders((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTableGetColumnHeaders(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTable))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.tableGetColumnHeaders((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTableGetRowOrColumnMajor(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTable))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.tableGetRowOrColumnMajor((*int32)(addrPointer(out))))
	})
}

func uiaHandleTableItemGetRowHeaderItems(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTableItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.tableItemGetRowHeaderItems((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleTableItemGetColumnHeaderItems(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotTableItem))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.tableItemGetColumnHeaderItems((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleWindowSetVisualState(this, stateRaw uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowSetVisualState(int32(uint32(stateRaw))))
	})
}

func uiaHandleWindowClose(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowClose())
	})
}

func uiaHandleWindowWaitForInputIdle(this, msRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowWaitForInputIdle(int32(uint32(msRaw)), (*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowCanMaximize(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowCanMaximize((*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowCanMinimize(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowCanMinimize((*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowIsModal(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowIsModal((*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowGetVisualState(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowGetVisualState((*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowGetInteractionState(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowGetInteractionState((*int32)(addrPointer(out))))
	})
}

func uiaHandleWindowIsTopmost(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		_, h, ok := uiaLookupLiveNode(uiaNodeBase(this, uiaSlotWindow))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.windowIsTopmost((*int32)(addrPointer(out))))
	})
}

func uiaHandleNodeStubOutPtr(this uintptr, slot int, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if _, _, ok := uiaLookupLiveNode(uiaNodeBase(this, slot)); !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		return 0
	})
}

func uiaHandleRangeFindAttribute(this, attrIDRaw, varPtr, backwardRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, hasExt := h.(uiaTextRangeExtHandler); hasExt && !ext.isLive() {
			return uintptr(hrUIAElementNotAvailable)
		}
		if varPtr == 0 {
			return uintptr(uiaEInvalidArg)
		}
		val := *(*uiaVariant)(addrPointer(varPtr))
		return uintptr(h.findAttribute(int32(uint32(attrIDRaw)), val, int32(uint32(backwardRaw)) != 0, (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeClone(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.cloneRange((*uintptr)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleRangeCompare(this, targetRange, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.compare(targetRange, (*int32)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleRangeCompareEndpoints(this, epRaw, targetRange, targetEPRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.compareEndpoints(int32(uint32(epRaw)), targetRange, int32(uint32(targetEPRaw)), (*int32)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleRangeExpandToEnclosingUnit(this, unitRaw uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.expandToEnclosingUnit(int32(uint32(unitRaw))))
		}
		return 0
	})
}

func uiaHandleRangeGetAttributeValue(this, attrIDRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearVariant(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.getAttributeValue(int32(uint32(attrIDRaw)), (*uiaVariant)(addrPointer(out))))
		}
		return 0
	})
}

func uiaHandleRangeMoveEndpointByUnit(this, epRaw, unitRaw, countRaw, movedOut uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(movedOut) }, func() uintptr {
		if movedOut == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.moveEndpointByUnit(int32(uint32(epRaw)), int32(uint32(unitRaw)), int32(uint32(countRaw)), (*int32)(addrPointer(movedOut))))
		}
		return 0
	})
}

func uiaHandleRangeMoveEndpointByRange(this, epRaw, targetRange, targetEPRaw uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.moveEndpointByRange(int32(uint32(epRaw)), targetRange, int32(uint32(targetEPRaw))))
		}
		return 0
	})
}

func uiaHandleRangeSelect(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.selectRange())
		}
		return 0
	})
}

func uiaHandleRangeAddToSelection(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.addToSelection())
		}
		return 0
	})
}

func uiaHandleRangeRemoveFromSelection(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.removeFromSelection())
		}
		return 0
	})
}

func uiaHandleRangeScrollIntoView(this, alignToTopRaw uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		if ext, ok := h.(uiaTextRangeExtHandler); ok {
			return uintptr(ext.scrollIntoView(int32(uint32(alignToTopRaw)) != 0))
		}
		return 0
	})
}

func uiaHandleRangeFindText(this, bstr, backwardRaw, ignoreCaseRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		text := readBSTR(bstr)
		return uintptr(h.findText(text, int32(uint32(backwardRaw)) != 0, int32(uint32(ignoreCaseRaw)) != 0, (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeGetBoundingRectangles(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getBoundingRectangles((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeGetEnclosingElement(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getEnclosingElement((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeGetText(this, maxLenRaw, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getText(int32(uint32(maxLenRaw)), (*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeMove(this, unitRaw, countRaw, movedOut uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(movedOut) }, func() uintptr {
		if movedOut == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.move(int32(uint32(unitRaw)), int32(uint32(countRaw)), (*int32)(addrPointer(movedOut))))
	})
}

func uiaHandleRangeGetChildren(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		h, ok := uiaLookupRange(this)
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		return uintptr(h.getChildren((*uintptr)(addrPointer(out))))
	})
}

func uiaHandleRangeStubOutPtr(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if _, ok := uiaLookupRange(this); !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		return 0
	})
}

func uiaHandleRangeStubOutI32(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearI32(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if _, ok := uiaLookupRange(this); !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		return 0
	})
}

func uiaHandleRangeStubVariant(this, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearVariant(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if _, ok := uiaLookupRange(this); !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		return 0
	})
}

func uiaHandleRangeStubNoOut(this uintptr) uintptr {
	return uiaGuardedHRESULT(nil, func() uintptr {
		if _, ok := uiaLookupRange(this); !ok {
			return uintptr(hrUIAElementNotAvailable)
		}
		return 0
	})
}

// readLPCWSTR scans a NUL-terminated UTF-16 string without calling SysStringLen
// and without constructing a slice past the terminating NUL unit.
func readLPCWSTR(ptr uintptr, maxUnits int) (string, bool) {
	if ptr == 0 {
		return "", true
	}
	if maxUnits <= 0 {
		return "", false
	}
	var units []uint16
	for i := range maxUnits {
		u := *(*uint16)(addrPointer(ptr + uintptr(i)*2))
		if u == 0 {
			if len(units) == 0 {
				return "", true
			}
			return string(utf16.Decode(units)), true
		}
		units = append(units, u)
	}
	return "", false
}

// readBSTR copies a length-prefixed BSTR preserving embedded NUL characters.
func readBSTR(ptr uintptr) string {
	if ptr == 0 || procUiaSysStringLen.Find() != nil {
		return ""
	}
	n := uint32(call(procUiaSysStringLen, ptr))
	if n == 0 {
		return ""
	}
	src := unsafe.Slice((*uint16)(addrPointer(ptr)), n)
	copied := make([]uint16, n)
	copy(copied, src)
	return string(utf16.Decode(copied))
}

func uiaAllocBSTR(s string) uintptr {
	if procUiaSysAllocStringLen.Find() != nil {
		return 0
	}
	if s == "" {
		return call(procUiaSysAllocStringLen, 0, 0)
	}
	units := utf16.Encode([]rune(s))
	if len(units) == 0 {
		return call(procUiaSysAllocStringLen, 0, 0)
	}
	ret := call(procUiaSysAllocStringLen, uintptr(unsafe.Pointer(&units[0])), uintptr(len(units)))
	runtime.KeepAlive(units)
	return ret
}

func uiaFillVariant(val uiaPropValue, out *uiaVariant) uint32 {
	if out == nil {
		return uiaEPointer
	}
	switch val.kind {
	case uiaPropI4:
		out.vt = uiaVariantTypeI4
		out.data[0] = uint64(uint32(val.i4))
		out.data[1] = 0
	case uiaPropBool:
		out.vt = uiaVariantTypeBool
		if val.b {
			out.data[0] = 0xFFFF
		} else {
			out.data[0] = 0
		}
		out.data[1] = 0
	case uiaPropR8:
		out.vt = uiaVariantTypeR8
		out.data[0] = math.Float64bits(val.r8)
		out.data[1] = 0
	case uiaPropBSTR:
		bstr := uiaAllocBSTR(val.str)
		if bstr == 0 {
			return uiaEOutOfMemory
		}
		out.vt = uiaVariantTypeBSTR
		out.data[0] = uint64(bstr)
		out.data[1] = 0
	default:
		*out = uiaVariant{}
	}
	return 0
}

func uiaFreeVariant(v *uiaVariant) {
	if v == nil || v.vt == uiaVariantTypeEmpty {
		return
	}
	if procUiaVariantClear.Find() == nil {
		call(procUiaVariantClear, uintptr(unsafe.Pointer(v)))
		runtime.KeepAlive(v)
		return
	}
	if v.vt == uiaVariantTypeBSTR && v.data[0] != 0 && procUiaSysFreeString.Find() == nil {
		call(procUiaSysFreeString, uintptr(v.data[0]))
	}
	*v = uiaVariant{}
}

func uiaAllocVectorSafeArray(vt uint16, count int, fill func(dataPtr uintptr) uint32) (uintptr, uint32) {
	if count == 0 {
		return uiaAllocEmptySafeArray(vt)
	}
	if count < 0 || uint64(count) > math.MaxUint32 {
		return 0, uiaEInvalidArg
	}
	if err := findProcs([]*windows.LazyProc{
		procUiaSafeArrayCreateVector,
		procUiaSafeArrayAccessData,
		procUiaSafeArrayUnaccessData,
		procUiaSafeArrayDestroy,
	}); err != nil {
		return 0, uiaEFail
	}
	var sa uintptr
	if uiaSafeArrayCreateVectorFn != nil {
		sa = uiaSafeArrayCreateVectorFn(vt, 0, uint32(count))
	} else {
		sa = call(procUiaSafeArrayCreateVector, uintptr(vt), 0, uintptr(uint32(count)))
	}
	if sa == 0 {
		return 0, uiaEOutOfMemory
	}
	var dataPtr uintptr
	accessed := false
	published := false
	defer func() {
		if accessed {
			call(procUiaSafeArrayUnaccessData, sa)
		}
		if !published {
			call(procUiaSafeArrayDestroy, sa)
		}
	}()
	hr := uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))
	if failed(hr) {
		return 0, hr
	}
	accessed = true
	if dataPtr == 0 {
		return 0, uiaEFail
	}
	if fillHR := fill(dataPtr); failed(fillHR) {
		return 0, fillHR
	}
	call(procUiaSafeArrayUnaccessData, sa)
	accessed = false
	published = true
	return sa, 0
}

// uiaAllocR8SafeArray builds a zero-based SAFEARRAY(VT_R8). Empty input
// returns a non-nil 0-element SAFEARRAY(VT_R8).
func uiaAllocR8SafeArray(vals []float64) (uintptr, uint32) {
	return uiaAllocVectorSafeArray(uiaVariantTypeR8, len(vals), func(dataPtr uintptr) uint32 {
		dst := unsafe.Slice((*float64)(addrPointer(dataPtr)), len(vals))
		copy(dst, vals)
		return 0
	})
}

// uiaFillNotSupportedVariant retrieves UIA's reserved NotSupported sentinel
// IUnknown without caching it globally. Per COM [out] rules, the returned
// pointer already carries one owned reference that transfers into out.
func uiaFillNotSupportedVariant(out *uiaVariant) uint32 {
	if out == nil {
		return uiaEPointer
	}
	var unk uintptr
	var hr uint32
	if uiaGetNotSupportedValueFn != nil {
		hr = uiaGetNotSupportedValueFn(&unk)
	} else {
		if err := procUiaGetReservedNotSupportedValue.Find(); err != nil {
			return uiaEFail
		}
		hr = uint32(call(procUiaGetReservedNotSupportedValue, uintptr(unsafe.Pointer(&unk))))
	}
	if failed(hr) {
		if unk != 0 {
			comObject(unk).release()
		}
		return hr
	}
	if unk == 0 {
		return uiaEFail
	}
	*out = uiaVariant{vt: uiaVariantTypeUnknown}
	out.data[0] = uint64(unk)
	return 0
}

func uiaAllocEmptySafeArray(vt uint16) (uintptr, uint32) {
	if uiaSafeArrayCreateVectorFn != nil {
		sa := uiaSafeArrayCreateVectorFn(vt, 0, 0)
		if sa == 0 {
			return 0, uiaEOutOfMemory
		}
		return sa, 0
	}
	if err := procUiaSafeArrayCreateVector.Find(); err != nil {
		return 0, uiaEFail
	}
	sa := call(procUiaSafeArrayCreateVector, uintptr(vt), 0, 0)
	if sa == 0 {
		return 0, uiaEOutOfMemory
	}
	return sa, 0
}

// uiaAllocI4PairSafeArray builds a zero-based 2-element SAFEARRAY(VT_I4) while
// guaranteeing paired SafeArrayUnaccessData and SafeArrayDestroy on any error
// or panic before publication.
func uiaAllocI4PairSafeArray(a, b int32) (uintptr, uint32) {
	if err := findProcs([]*windows.LazyProc{
		procUiaSafeArrayCreateVector,
		procUiaSafeArrayAccessData,
		procUiaSafeArrayUnaccessData,
		procUiaSafeArrayDestroy,
	}); err != nil {
		return 0, uiaEFail
	}
	sa := call(procUiaSafeArrayCreateVector, uintptr(uiaVariantTypeI4), 0, 2)
	if sa == 0 {
		return 0, uiaEOutOfMemory
	}
	var dataPtr uintptr
	accessed := false
	published := false
	defer func() {
		if accessed {
			call(procUiaSafeArrayUnaccessData, sa)
		}
		if !published {
			call(procUiaSafeArrayDestroy, sa)
		}
	}()
	hr := uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))
	if failed(hr) {
		return 0, hr
	}
	accessed = true
	if dataPtr == 0 {
		return 0, uiaEFail
	}
	dst := unsafe.Slice((*int32)(addrPointer(dataPtr)), 2)
	dst[0] = a
	dst[1] = b
	call(procUiaSafeArrayUnaccessData, sa)
	accessed = false
	published = true
	return sa, 0
}

// uiaAllocNodeSimpleSafeArray builds a SAFEARRAY(VT_UNKNOWN) containing
// IRawElementProviderSimple pointers (canonical node bases, slot 0).
// Empty input short-circuits to uiaAllocEmptySafeArray because Windows
// SafeArrayCreateVector(VT_UNKNOWN, 0, 0) may return pvData == NULL.
// On any error or panic before publication, SafeArrayDestroy releases every
// already-stored interface pointer automatically.
func uiaAllocNodeSimpleSafeArray(bases []uintptr, addRef func(uintptr) uint32) (uintptr, uint32) {
	if len(bases) == 0 {
		return uiaAllocEmptySafeArray(uiaVariantTypeUnknown)
	}
	if err := findProcs([]*windows.LazyProc{
		procUiaSafeArrayCreateVector,
		procUiaSafeArrayAccessData,
		procUiaSafeArrayUnaccessData,
		procUiaSafeArrayDestroy,
	}); err != nil {
		return 0, uiaEFail
	}
	sa := call(procUiaSafeArrayCreateVector, uintptr(uiaVariantTypeUnknown), 0, uintptr(len(bases)))
	if sa == 0 {
		return 0, uiaEOutOfMemory
	}
	var dataPtr uintptr
	accessed := false
	published := false
	defer func() {
		if accessed {
			call(procUiaSafeArrayUnaccessData, sa)
		}
		if !published {
			call(procUiaSafeArrayDestroy, sa)
		}
	}()
	hr := uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))
	if failed(hr) {
		return 0, hr
	}
	accessed = true
	if dataPtr == 0 {
		return 0, uiaEFail
	}
	dst := unsafe.Slice((*uintptr)(addrPointer(dataPtr)), len(bases))
	for i, base := range bases {
		if base == 0 || addRef(base) == 0 {
			return 0, hrUIAElementNotAvailable
		}
		dst[i] = base
	}
	call(procUiaSafeArrayUnaccessData, sa)
	accessed = false
	published = true
	return sa, 0
}

type uiaVtableBundle struct {
	nodes     [uiaNodeSlotCount]uintptr
	textRange uintptr
	slotsUsed int
}

var nativeUIAVtables = sync.OnceValue(initUIAVtables)

func nativeTextRangeVtable() uintptr {
	return nativeUIAVtables().textRange
}

func uiaCallbackSlotCount() int {
	return nativeUIAVtables().slotsUsed
}

func allocOffHeapVtable(methods []uintptr) uintptr {
	if len(methods) == 0 {
		return 0
	}
	size := uintptr(len(methods)) * unsafe.Sizeof(uintptr(0))
	ptr := uiaAllocZeroed(size)
	if ptr == 0 {
		return 0
	}
	dst := unsafe.Slice((*uintptr)(addrPointer(ptr)), len(methods))
	copy(dst, methods)
	return ptr
}

func newUIANodeCOM(enabledMask uint32, handler uiaNodeHandler) (uintptr, error) {
	bundle := nativeUIAVtables()
	enabledMask |= 1 << uiaSlotSimple
	for i := range uiaNodeSlotCount {
		// Slots 10 and 11 remain zero placeholders in v1.
		if i == uiaSlotScrollPlaceholder || i == uiaSlotScrollItemPlaceholder {
			continue
		}
		if (enabledMask&(1<<i)) != 0 && bundle.nodes[i] == 0 {
			return 0, hresultError("allocate UIA node vtables", uiaEOutOfMemory)
		}
	}
	base := uiaAllocZeroed(unsafe.Sizeof(uiaNodeCOM{}))
	if base == 0 {
		return 0, hresultError("allocate UIA node COM shell", uiaEOutOfMemory)
	}
	slot, gen := uiaNodePool.allocWithGen(handler)
	own := (*uiaNodeCOM)(addrPointer(base))
	for i := range uiaNodeSlotCount {
		if i == uiaSlotScrollPlaceholder || i == uiaSlotScrollItemPlaceholder {
			continue
		}
		if (enabledMask & (1 << i)) != 0 {
			own.vtables[i] = bundle.nodes[i]
		}
	}
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return base, nil
}

func newUIATextRangeCOM(handler uiaTextRangeHandler) (uintptr, error) {
	bundle := nativeUIAVtables()
	if bundle.textRange == 0 {
		return 0, hresultError("allocate UIA text range vtable", uiaEOutOfMemory)
	}
	base := uiaAllocZeroed(unsafe.Sizeof(uiaTextRangeCOM{}))
	if base == 0 {
		return 0, hresultError("allocate UIA text range COM shell", uiaEOutOfMemory)
	}
	slot, gen := uiaTextRangePool.allocWithGen(handler)
	own := (*uiaTextRangeCOM)(addrPointer(base))
	own.vtable = bundle.textRange
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return base, nil
}
