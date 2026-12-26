//go:build windows && amd64

package win32

import "syscall"

// Tail-jump targets written before vtables are published to callers.
var (
	uiaCB_ElemFromPt  uintptr //nolint:unused // Referenced by uia_trampoline_windows_amd64.s.
	uiaCB_RangeSetVal uintptr //nolint:unused // Referenced by uia_trampoline_windows_amd64.s.
)

func uiaHandleTextRangeFromPointPtr(this, ptPtr, out uintptr) uintptr {
	return uiaGuardedHRESULT(func() { uiaClearPtr(out) }, func() uintptr {
		if out == 0 {
			return uintptr(uiaEPointer)
		}
		if ptPtr == 0 {
			return uintptr(uiaEInvalidArg)
		}
		_, h, ok := uiaLookupNode(uiaNodeBase(this, uiaSlotTextProvider2))
		if !ok || h == nil {
			return uintptr(hrUIAElementNotAvailable)
		}
		pt := *(*uiaPoint)(addrPointer(ptPtr))
		return uintptr(h.textRangeFromPoint(pt.x, pt.y, (*uintptr)(addrPointer(out))))
	})
}

func uiaAMD64ElemFromPtAddr() uintptr
func uiaAMD64RangeSetValAddr() uintptr

type uiaAMD64Reg struct {
	seen map[uintptr]struct{}
}

func (r *uiaAMD64Reg) add(fn any) uintptr {
	cb := syscall.NewCallback(fn)
	r.seen[cb] = struct{}{}
	return cb
}

// Each vtable slot registers a distinct Go function so Go's callback cache
// (runtime/syscall_windows.go) never collapses separate funcvals into one slot.

// Slot 0: IRawElementProviderSimple (7)
func uiaS00QI(this, riid, out uintptr) uintptr         { return uiaNodeQI(this, 0, riid, out) }
func uiaS00AddRef(this uintptr) uintptr                 { return uiaNodeAddRef(this, 0) }
func uiaS00Release(this uintptr) uintptr                { return uiaNodeRelease(this, 0) }
func uiaS00ProviderOptions(this, out uintptr) uintptr   { return uiaHandleGetProviderOptions(this, out) }
func uiaS00PatternProvider(t, id, out uintptr) uintptr  { return uiaHandleGetPatternProvider(t, id, out) }
func uiaS00PropertyValue(t, id, out uintptr) uintptr    { return uiaHandleGetPropertyValue(t, id, out) }
func uiaS00HostProvider(this, out uintptr) uintptr      { return uiaHandleGetHostRawElementProvider(this, out) }

// Slot 1: IRawElementProviderFragment (9)
func uiaS01QI(this, riid, out uintptr) uintptr       { return uiaNodeQI(this, 1, riid, out) }
func uiaS01AddRef(this uintptr) uintptr               { return uiaNodeAddRef(this, 1) }
func uiaS01Release(this uintptr) uintptr              { return uiaNodeRelease(this, 1) }
func uiaS01Navigate(t, _, out uintptr) uintptr        { return uiaHandleNodeStubOutPtr(t, 1, out) }
func uiaS01GetRuntimeID(this, out uintptr) uintptr    { return uiaHandleNodeStubOutPtr(this, 1, out) }
func uiaS01BoundingRect(this, out uintptr) uintptr    { return uiaHandleGetBoundingRectangle(this, out) }
func uiaS01EmbeddedRoots(this, out uintptr) uintptr   { return uiaHandleNodeStubOutPtr(this, 1, out) }
func uiaS01SetFocus(this uintptr) uintptr             { return uiaHandleNodeStubNoOut(this, 1) }
func uiaS01FragmentRoot(this, out uintptr) uintptr    { return uiaHandleGetFragmentRoot(this, out) }

// Slot 2: IRawElementProviderFragmentRoot (5)
func uiaS02QI(this, riid, out uintptr) uintptr            { return uiaNodeQI(this, 2, riid, out) }
func uiaS02AddRef(this uintptr) uintptr                    { return uiaNodeAddRef(this, 2) }
func uiaS02Release(this uintptr) uintptr                   { return uiaNodeRelease(this, 2) }
func uiaS02ElemFromPt(t, xBits, yBits, out uintptr) uintptr { return uiaHandleElemFromPointBits(t, xBits, yBits, out) }
func uiaS02GetFocus(this, out uintptr) uintptr             { return uiaHandleNodeStubOutPtr(this, 2, out) }

// Slot 3: IInvokeProvider (4)
func uiaS03QI(this, riid, out uintptr) uintptr { return uiaNodeQI(this, 3, riid, out) }
func uiaS03AddRef(this uintptr) uintptr         { return uiaNodeAddRef(this, 3) }
func uiaS03Release(this uintptr) uintptr        { return uiaNodeRelease(this, 3) }
func uiaS03Invoke(this uintptr) uintptr         { return uiaHandleNodeStubNoOut(this, 3) }

// Slot 4: IToggleProvider (5)
func uiaS04QI(this, riid, out uintptr) uintptr     { return uiaNodeQI(this, 4, riid, out) }
func uiaS04AddRef(this uintptr) uintptr             { return uiaNodeAddRef(this, 4) }
func uiaS04Release(this uintptr) uintptr            { return uiaNodeRelease(this, 4) }
func uiaS04Toggle(this uintptr) uintptr             { return uiaHandleNodeStubNoOut(this, 4) }
func uiaS04ToggleState(this, out uintptr) uintptr   { return uiaHandleNodeStubOutI32(this, 4, out) }

// Slot 5: ISelectionProvider (6)
func uiaS05QI(this, riid, out uintptr) uintptr          { return uiaNodeQI(this, 5, riid, out) }
func uiaS05AddRef(this uintptr) uintptr                  { return uiaNodeAddRef(this, 5) }
func uiaS05Release(this uintptr) uintptr                 { return uiaNodeRelease(this, 5) }
func uiaS05GetSelection(this, out uintptr) uintptr       { return uiaHandleNodeStubOutPtr(this, 5, out) }
func uiaS05CanSelectMulti(this, out uintptr) uintptr     { return uiaHandleNodeStubOutI32(this, 5, out) }
func uiaS05IsSelRequired(this, out uintptr) uintptr      { return uiaHandleNodeStubOutI32(this, 5, out) }

// Slot 6: ISelectionItemProvider (8)
func uiaS06QI(this, riid, out uintptr) uintptr         { return uiaNodeQI(this, 6, riid, out) }
func uiaS06AddRef(this uintptr) uintptr                 { return uiaNodeAddRef(this, 6) }
func uiaS06Release(this uintptr) uintptr                { return uiaNodeRelease(this, 6) }
func uiaS06Select(this uintptr) uintptr                 { return uiaHandleNodeStubNoOut(this, 6) }
func uiaS06AddToSel(this uintptr) uintptr               { return uiaHandleNodeStubNoOut(this, 6) }
func uiaS06RemoveFromSel(this uintptr) uintptr          { return uiaHandleNodeStubNoOut(this, 6) }
func uiaS06IsSelected(this, out uintptr) uintptr        { return uiaHandleNodeStubOutI32(this, 6, out) }
func uiaS06SelContainer(this, out uintptr) uintptr      { return uiaHandleNodeStubOutPtr(this, 6, out) }

// Slot 7: IExpandCollapseProvider (6)
func uiaS07QI(this, riid, out uintptr) uintptr      { return uiaNodeQI(this, 7, riid, out) }
func uiaS07AddRef(this uintptr) uintptr              { return uiaNodeAddRef(this, 7) }
func uiaS07Release(this uintptr) uintptr             { return uiaNodeRelease(this, 7) }
func uiaS07Expand(this uintptr) uintptr              { return uiaHandleNodeStubNoOut(this, 7) }
func uiaS07Collapse(this uintptr) uintptr            { return uiaHandleNodeStubNoOut(this, 7) }
func uiaS07ECState(this, out uintptr) uintptr        { return uiaHandleNodeStubOutI32(this, 7, out) }

// Slot 8: IValueProvider (6)
func uiaS08QI(this, riid, out uintptr) uintptr      { return uiaNodeQI(this, 8, riid, out) }
func uiaS08AddRef(this uintptr) uintptr              { return uiaNodeAddRef(this, 8) }
func uiaS08Release(this uintptr) uintptr             { return uiaNodeRelease(this, 8) }
func uiaS08SetValue(this, val uintptr) uintptr       { return uiaHandleValueSetValue(this, val) }
func uiaS08GetValue(this, out uintptr) uintptr       { return uiaHandleValueGetValue(this, out) }
func uiaS08IsReadOnly(this, out uintptr) uintptr     { return uiaHandleNodeStubOutI32(this, 8, out) }

// Slot 9: IRangeValueProvider (10)
func uiaS09QI(this, riid, out uintptr) uintptr       { return uiaNodeQI(this, 9, riid, out) }
func uiaS09AddRef(this uintptr) uintptr               { return uiaNodeAddRef(this, 9) }
func uiaS09Release(this uintptr) uintptr              { return uiaNodeRelease(this, 9) }
func uiaS09SetValue(this, valBits uintptr) uintptr    { return uiaHandleRangeSetValBits(this, valBits) }
func uiaS09GetValue(this, out uintptr) uintptr        { return uiaHandleRangeGetValue(this, out) }
func uiaS09IsReadOnly(this, out uintptr) uintptr      { return uiaHandleNodeStubOutI32(this, 9, out) }
func uiaS09Maximum(this, out uintptr) uintptr         { return uiaHandleRangeValueStubOutF64(this, out) }
func uiaS09Minimum(this, out uintptr) uintptr         { return uiaHandleRangeValueStubOutF64(this, out) }
func uiaS09LargeChange(this, out uintptr) uintptr     { return uiaHandleRangeValueStubOutF64(this, out) }
func uiaS09SmallChange(this, out uintptr) uintptr     { return uiaHandleRangeValueStubOutF64(this, out) }

// Slot 12: IGridProvider (6)
func uiaS12QI(this, riid, out uintptr) uintptr           { return uiaNodeQI(this, 12, riid, out) }
func uiaS12AddRef(this uintptr) uintptr                   { return uiaNodeAddRef(this, 12) }
func uiaS12Release(this uintptr) uintptr                  { return uiaNodeRelease(this, 12) }
func uiaS12GetItem(this, _, _, out uintptr) uintptr       { return uiaHandleNodeStubOutPtr(this, 12, out) }
func uiaS12RowCount(this, out uintptr) uintptr            { return uiaHandleNodeStubOutI32(this, 12, out) }
func uiaS12ColCount(this, out uintptr) uintptr            { return uiaHandleNodeStubOutI32(this, 12, out) }

// Slot 13: IGridItemProvider (8)
func uiaS13QI(this, riid, out uintptr) uintptr        { return uiaNodeQI(this, 13, riid, out) }
func uiaS13AddRef(this uintptr) uintptr                { return uiaNodeAddRef(this, 13) }
func uiaS13Release(this uintptr) uintptr               { return uiaNodeRelease(this, 13) }
func uiaS13Row(this, out uintptr) uintptr              { return uiaHandleNodeStubOutI32(this, 13, out) }
func uiaS13Col(this, out uintptr) uintptr              { return uiaHandleNodeStubOutI32(this, 13, out) }
func uiaS13RowSpan(this, out uintptr) uintptr          { return uiaHandleNodeStubOutI32(this, 13, out) }
func uiaS13ColSpan(this, out uintptr) uintptr          { return uiaHandleNodeStubOutI32(this, 13, out) }
func uiaS13ContainingGrid(this, out uintptr) uintptr   { return uiaHandleNodeStubOutPtr(this, 13, out) }

// Slot 14: ITableProvider (6)
func uiaS14QI(this, riid, out uintptr) uintptr         { return uiaNodeQI(this, 14, riid, out) }
func uiaS14AddRef(this uintptr) uintptr                 { return uiaNodeAddRef(this, 14) }
func uiaS14Release(this uintptr) uintptr                { return uiaNodeRelease(this, 14) }
func uiaS14RowHeaders(this, out uintptr) uintptr        { return uiaHandleNodeStubOutPtr(this, 14, out) }
func uiaS14ColHeaders(this, out uintptr) uintptr        { return uiaHandleNodeStubOutPtr(this, 14, out) }
func uiaS14RowOrColMajor(this, out uintptr) uintptr     { return uiaHandleNodeStubOutI32(this, 14, out) }

// Slot 15: ITableItemProvider (5)
func uiaS15QI(this, riid, out uintptr) uintptr          { return uiaNodeQI(this, 15, riid, out) }
func uiaS15AddRef(this uintptr) uintptr                  { return uiaNodeAddRef(this, 15) }
func uiaS15Release(this uintptr) uintptr                 { return uiaNodeRelease(this, 15) }
func uiaS15RowHeaderItems(this, out uintptr) uintptr     { return uiaHandleNodeStubOutPtr(this, 15, out) }
func uiaS15ColHeaderItems(this, out uintptr) uintptr     { return uiaHandleNodeStubOutPtr(this, 15, out) }

// Slot 16: IWindowProvider (12)
func uiaS16QI(this, riid, out uintptr) uintptr          { return uiaNodeQI(this, 16, riid, out) }
func uiaS16AddRef(this uintptr) uintptr                  { return uiaNodeAddRef(this, 16) }
func uiaS16Release(this uintptr) uintptr                 { return uiaNodeRelease(this, 16) }
func uiaS16SetVisualState(this, _ uintptr) uintptr       { return uiaHandleNodeStubNoOut(this, 16) }
func uiaS16Close(this uintptr) uintptr                   { return uiaHandleNodeStubNoOut(this, 16) }
func uiaS16WaitInputIdle(this, _, out uintptr) uintptr   { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16CanMax(this, out uintptr) uintptr             { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16CanMin(this, out uintptr) uintptr             { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16IsModal(this, out uintptr) uintptr            { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16VisualState(this, out uintptr) uintptr        { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16InteractState(this, out uintptr) uintptr      { return uiaHandleNodeStubOutI32(this, 16, out) }
func uiaS16IsTopmost(this, out uintptr) uintptr          { return uiaHandleNodeStubOutI32(this, 16, out) }

// Slot 17: ITextProvider2 (11)
func uiaS17QI(this, riid, out uintptr) uintptr                { return uiaNodeQI(this, 17, riid, out) }
func uiaS17AddRef(this uintptr) uintptr                        { return uiaNodeAddRef(this, 17) }
func uiaS17Release(this uintptr) uintptr                       { return uiaNodeRelease(this, 17) }
func uiaS17GetSelection(this, out uintptr) uintptr             { return uiaHandleTextEmptySafeArray(this, out) }
func uiaS17GetVisibleRanges(this, out uintptr) uintptr         { return uiaHandleTextEmptySafeArray(this, out) }
func uiaS17RangeFromChild(this, _, out uintptr) uintptr        { return uiaHandleNodeStubOutPtr(this, 17, out) }
func uiaS17RangeFromPoint(this, ptPtr, out uintptr) uintptr    { return uiaHandleTextRangeFromPointPtr(this, ptPtr, out) }
func uiaS17DocumentRange(this, out uintptr) uintptr            { return uiaHandleTextGetDocumentRange(this, out) }
func uiaS17SupportedSel(this, out uintptr) uintptr             { return uiaHandleTextSupportedSelection(this, out) }
func uiaS17RangeFromAnnot(this, _, out uintptr) uintptr        { return uiaHandleNodeStubOutPtr(this, 17, out) }
func uiaS17GetCaretRange(this, active, out uintptr) uintptr    { return uiaHandleTextGetCaretRange(this, active, out) }

// Standalone: ITextRangeProvider (21; index 20 is GetChildren per UIAutomationCore.idl).
func uiaRQI(this, riid, out uintptr) uintptr                      { return uiaRangeQI(this, riid, out) }
func uiaRAddRef(this uintptr) uintptr                              { return uiaRangeAddRef(this) }
func uiaRRelease(this uintptr) uintptr                             { return uiaRangeRelease(this) }
func uiaRClone(this, out uintptr) uintptr                          { return uiaHandleRangeStubOutPtr(this, out) }
func uiaRCompare(this, _, out uintptr) uintptr                     { return uiaHandleRangeStubOutI32(this, out) }
func uiaRCompareEndpoints(this, _, _, _, out uintptr) uintptr      { return uiaHandleRangeStubOutI32(this, out) }
func uiaRExpandToUnit(this, _ uintptr) uintptr                     { return uiaHandleRangeStubNoOut(this) }
func uiaRFindAttribute(t, id, vp, bw, out uintptr) uintptr         { return uiaHandleRangeFindAttribute(t, id, vp, bw, out) }
func uiaRFindText(t, bstr, bw, ic, out uintptr) uintptr            { return uiaHandleRangeFindText(t, bstr, bw, ic, out) }
func uiaRGetAttrValue(this, _, out uintptr) uintptr                { return uiaHandleRangeStubVariant(this, out) }
func uiaRGetBoundingRects(this, out uintptr) uintptr               { return uiaHandleRangeGetBoundingRectangles(this, out) }
func uiaRGetEnclosingElem(this, out uintptr) uintptr               { return uiaHandleRangeGetEnclosingElement(this, out) }
func uiaRGetText(this, maxLen, out uintptr) uintptr                { return uiaHandleRangeGetText(this, maxLen, out) }
func uiaRMove(this, unit, count, moved uintptr) uintptr            { return uiaHandleRangeMove(this, unit, count, moved) }
func uiaRMoveEndByUnit(this, _, _, _, moved uintptr) uintptr       { return uiaHandleRangeStubOutI32(this, moved) }
func uiaRMoveEndByRange(this, _, _, _ uintptr) uintptr             { return uiaHandleRangeStubNoOut(this) }
func uiaRSelect(this uintptr) uintptr                              { return uiaHandleRangeStubNoOut(this) }
func uiaRAddToSelection(this uintptr) uintptr                      { return uiaHandleRangeStubNoOut(this) }
func uiaRRemoveFromSelection(this uintptr) uintptr                 { return uiaHandleRangeStubNoOut(this) }
func uiaRScrollIntoView(this, _ uintptr) uintptr                   { return uiaHandleRangeStubNoOut(this) }
func uiaRGetChildren(this, out uintptr) uintptr                    { return uiaHandleRangeGetChildren(this, out) }

func initUIAVtables() uiaVtableBundle {
	reg := uiaAMD64Reg{seen: make(map[uintptr]struct{}, uiaTotalDispatchCount)}

	// Populate tail-jump callback globals before publishing any vtable pointers.
	uiaCB_ElemFromPt = reg.add(uiaS02ElemFromPt)
	uiaCB_RangeSetVal = reg.add(uiaS09SetValue)

	var b uiaVtableBundle
	b.nodes[uiaSlotSimple] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS00QI), reg.add(uiaS00AddRef), reg.add(uiaS00Release),
		reg.add(uiaS00ProviderOptions), reg.add(uiaS00PatternProvider), reg.add(uiaS00PropertyValue), reg.add(uiaS00HostProvider),
	})
	b.nodes[uiaSlotFragment] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS01QI), reg.add(uiaS01AddRef), reg.add(uiaS01Release),
		reg.add(uiaS01Navigate), reg.add(uiaS01GetRuntimeID), reg.add(uiaS01BoundingRect),
		reg.add(uiaS01EmbeddedRoots), reg.add(uiaS01SetFocus), reg.add(uiaS01FragmentRoot),
	})
	b.nodes[uiaSlotFragmentRoot] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS02QI), reg.add(uiaS02AddRef), reg.add(uiaS02Release),
		uiaAMD64ElemFromPtAddr(), reg.add(uiaS02GetFocus),
	})
	b.nodes[uiaSlotInvoke] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS03QI), reg.add(uiaS03AddRef), reg.add(uiaS03Release),
		reg.add(uiaS03Invoke),
	})
	b.nodes[uiaSlotToggle] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS04QI), reg.add(uiaS04AddRef), reg.add(uiaS04Release),
		reg.add(uiaS04Toggle), reg.add(uiaS04ToggleState),
	})
	b.nodes[uiaSlotSelection] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS05QI), reg.add(uiaS05AddRef), reg.add(uiaS05Release),
		reg.add(uiaS05GetSelection), reg.add(uiaS05CanSelectMulti), reg.add(uiaS05IsSelRequired),
	})
	b.nodes[uiaSlotSelectionItem] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS06QI), reg.add(uiaS06AddRef), reg.add(uiaS06Release),
		reg.add(uiaS06Select), reg.add(uiaS06AddToSel), reg.add(uiaS06RemoveFromSel),
		reg.add(uiaS06IsSelected), reg.add(uiaS06SelContainer),
	})
	b.nodes[uiaSlotExpandCollapse] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS07QI), reg.add(uiaS07AddRef), reg.add(uiaS07Release),
		reg.add(uiaS07Expand), reg.add(uiaS07Collapse), reg.add(uiaS07ECState),
	})
	b.nodes[uiaSlotValue] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS08QI), reg.add(uiaS08AddRef), reg.add(uiaS08Release),
		reg.add(uiaS08SetValue), reg.add(uiaS08GetValue), reg.add(uiaS08IsReadOnly),
	})
	b.nodes[uiaSlotRangeValue] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS09QI), reg.add(uiaS09AddRef), reg.add(uiaS09Release),
		uiaAMD64RangeSetValAddr(), reg.add(uiaS09GetValue), reg.add(uiaS09IsReadOnly),
		reg.add(uiaS09Maximum), reg.add(uiaS09Minimum), reg.add(uiaS09LargeChange), reg.add(uiaS09SmallChange),
	})
	b.nodes[uiaSlotGrid] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS12QI), reg.add(uiaS12AddRef), reg.add(uiaS12Release),
		reg.add(uiaS12GetItem), reg.add(uiaS12RowCount), reg.add(uiaS12ColCount),
	})
	b.nodes[uiaSlotGridItem] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS13QI), reg.add(uiaS13AddRef), reg.add(uiaS13Release),
		reg.add(uiaS13Row), reg.add(uiaS13Col), reg.add(uiaS13RowSpan), reg.add(uiaS13ColSpan), reg.add(uiaS13ContainingGrid),
	})
	b.nodes[uiaSlotTable] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS14QI), reg.add(uiaS14AddRef), reg.add(uiaS14Release),
		reg.add(uiaS14RowHeaders), reg.add(uiaS14ColHeaders), reg.add(uiaS14RowOrColMajor),
	})
	b.nodes[uiaSlotTableItem] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS15QI), reg.add(uiaS15AddRef), reg.add(uiaS15Release),
		reg.add(uiaS15RowHeaderItems), reg.add(uiaS15ColHeaderItems),
	})
	b.nodes[uiaSlotWindow] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS16QI), reg.add(uiaS16AddRef), reg.add(uiaS16Release),
		reg.add(uiaS16SetVisualState), reg.add(uiaS16Close), reg.add(uiaS16WaitInputIdle),
		reg.add(uiaS16CanMax), reg.add(uiaS16CanMin), reg.add(uiaS16IsModal),
		reg.add(uiaS16VisualState), reg.add(uiaS16InteractState), reg.add(uiaS16IsTopmost),
	})
	b.nodes[uiaSlotTextProvider2] = allocOffHeapVtable([]uintptr{
		reg.add(uiaS17QI), reg.add(uiaS17AddRef), reg.add(uiaS17Release),
		reg.add(uiaS17GetSelection), reg.add(uiaS17GetVisibleRanges), reg.add(uiaS17RangeFromChild),
		reg.add(uiaS17RangeFromPoint), reg.add(uiaS17DocumentRange), reg.add(uiaS17SupportedSel),
		reg.add(uiaS17RangeFromAnnot), reg.add(uiaS17GetCaretRange),
	})
	b.textRange = allocOffHeapVtable([]uintptr{
		reg.add(uiaRQI), reg.add(uiaRAddRef), reg.add(uiaRRelease),
		reg.add(uiaRClone), reg.add(uiaRCompare), reg.add(uiaRCompareEndpoints),
		reg.add(uiaRExpandToUnit), reg.add(uiaRFindAttribute), reg.add(uiaRFindText),
		reg.add(uiaRGetAttrValue), reg.add(uiaRGetBoundingRects), reg.add(uiaRGetEnclosingElem),
		reg.add(uiaRGetText), reg.add(uiaRMove), reg.add(uiaRMoveEndByUnit),
		reg.add(uiaRMoveEndByRange), reg.add(uiaRSelect), reg.add(uiaRAddToSelection),
		reg.add(uiaRRemoveFromSelection), reg.add(uiaRScrollIntoView), reg.add(uiaRGetChildren),
	})
	b.slotsUsed = len(reg.seen)
	return b
}
