//go:build windows && (amd64 || arm64)

package win32

import (
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	uiaProvTextGetSelection      = 3
	uiaProvTextGetVisibleRanges  = 4
	uiaProvTextRangeFromChild    = 5
	uiaProvTextRangeFromPoint    = 6
	uiaProvTextDocumentRange     = 7
	uiaProvTextSupportedSel      = 8
	uiaProvTextRangeFromAnnot    = 9
	uiaProvTextGetCaretRange     = 10
	uiaProvRangeClone            = 3
	uiaProvRangeCompare          = 4
	uiaProvRangeCompareEndpoints = 5
	uiaProvRangeExpandUnit       = 6
	uiaProvRangeFindAttr         = 7
	uiaProvRangeFindText         = 8
	uiaProvRangeGetAttrVal       = 9
	uiaProvRangeGetRects         = 10
	uiaProvRangeGetEnclosing     = 11
	uiaProvRangeGetText          = 12
	uiaProvRangeMove             = 13
	uiaProvRangeMoveEndUnit      = 14
	uiaProvRangeMoveEndRange     = 15
	uiaProvRangeSelect           = 16
	uiaProvRangeAddToSel         = 17
	uiaProvRangeRemoveFromSel    = 18
	uiaProvRangeScrollIntoView   = 19
	uiaProvRangeGetChildren      = 20
)

func stage3BCallProviderRangeFromPoint(textObj comObject, x, y float64, out *uintptr) uint32 {
	if runtime.GOARCH == "arm64" {
		vtable := *(*uintptr)(addrPointer(uintptr(textObj)))
		fnAddr := *(*uintptr)(addrPointer(vtable + uintptr(uiaProvTextRangeFromPoint)*unsafe.Sizeof(uintptr(0))))
		var fn func(uintptr, float64, float64, *uintptr) uint32
		purego.RegisterFunc(&fn, fnAddr)
		return fn(uintptr(textObj), x, y, out)
	}
	pt := uiaPoint{x: x, y: y}
	hr := textObj.call(uiaProvTextRangeFromPoint, uintptr(unsafe.Pointer(&pt)), uintptr(unsafe.Pointer(out)))
	runtime.KeepAlive(&pt)
	return hr
}

func readR8SafeArray(sa uintptr, destroy bool) ([]float64, bool) {
	if sa == 0 {
		return nil, false
	}
	if destroy {
		defer call(procUiaSafeArrayDestroy, sa)
	}
	if findProcs([]*windows.LazyProc{procTestSafeArrayGetLBound, procTestSafeArrayGetUBound, procUiaSafeArrayAccessData, procUiaSafeArrayUnaccessData}) != nil {
		return nil, false
	}
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) {
		return nil, false
	}
	if hi < lo {
		return []float64{}, true
	}
	n := int(hi - lo + 1)
	var dataPtr uintptr
	if failed(uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))) || dataPtr == 0 {
		return nil, false
	}
	defer call(procUiaSafeArrayUnaccessData, sa)
	out := make([]float64, n)
	copy(out, unsafe.Slice((*float64)(addrPointer(dataPtr)), n))
	return out, true
}

func readUnknownSafeArray(sa uintptr, destroy bool) ([]uintptr, bool) {
	if sa == 0 {
		return nil, false
	}
	if destroy {
		defer call(procUiaSafeArrayDestroy, sa)
	}
	if findProcs([]*windows.LazyProc{procTestSafeArrayGetLBound, procTestSafeArrayGetUBound, procUiaSafeArrayAccessData, procUiaSafeArrayUnaccessData}) != nil {
		return nil, false
	}
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) {
		return nil, false
	}
	if hi < lo {
		return []uintptr{}, true
	}
	n := int(hi - lo + 1)
	var dataPtr uintptr
	if failed(uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))) || dataPtr == 0 {
		return nil, false
	}
	defer call(procUiaSafeArrayUnaccessData, sa)
	out := make([]uintptr, n)
	src := unsafe.Slice((*uintptr)(addrPointer(dataPtr)), n)
	for i, p := range src {
		if p != 0 {
			comObject(p).call(unknownAddRef)
		}
		out[i] = p
	}
	return out, true
}

func stage3BGetRangeText(t *testing.T, r uintptr, maxLen int32) string {
	t.Helper()
	var bstr uintptr
	hr := comObject(r).call(uiaProvRangeGetText, uintptr(uint32(maxLen)), uintptr(unsafe.Pointer(&bstr)))
	if hr != 0 || bstr == 0 {
		t.Fatalf("GetText(%d) failed: hr=%#x bstr=%#x", maxLen, hr, bstr)
	}
	defer call(procUiaSysFreeString, bstr)
	return readBSTR(bstr)
}

type stage3BTextHandler struct {
	recorder
	textByID      map[string]platform.AccessibleText
	unfocusedByID map[string]platform.UnfocusedText
	composing     bool
	targetID      string
	focusID       string
	markStart     int
	markEnd       int
	docText       string
	selectCalls   [][2]int
	textCalls     []string
	unfocCalls    []string
	onTextLines   func(id string)
	onUnfocLines  func(id string)
	onTextState   func()
	onSelectText  func(start, end int)
	omitFocused   bool
	wrongID       bool
	omitUnfocused bool
	useUncompLay  bool
}

func newStage3BTextHandler() *stage3BTextHandler {
	return &stage3BTextHandler{
		textByID:      make(map[string]platform.AccessibleText),
		unfocusedByID: make(map[string]platform.UnfocusedText),
		markStart:     -1,
		markEnd:       -1,
	}
}

func (h *stage3BTextHandler) TextLines(id string) (platform.AccessibleText, bool) {
	h.textCalls = append(h.textCalls, id)
	if h.onTextLines != nil {
		h.onTextLines(id)
	}
	if h.omitFocused {
		return platform.AccessibleText{}, false
	}
	at, ok := h.textByID[id]
	if !ok {
		return platform.AccessibleText{}, false
	}
	if h.wrongID {
		at.ID = "wrong-id"
	}
	return at, true
}

func (h *stage3BTextHandler) UnfocusedTextLines(id string, prev platform.UnfocusedText) (platform.UnfocusedText, bool) {
	h.unfocCalls = append(h.unfocCalls, id)
	if h.onUnfocLines != nil {
		h.onUnfocLines(id)
	}
	if h.omitUnfocused {
		return platform.UnfocusedText{}, false
	}
	ut, ok := h.unfocusedByID[id]
	if !ok {
		return platform.UnfocusedText{}, false
	}
	if h.useUncompLay {
		// Uncomparable Layout value (func) must never be compared with ==.
		ut.Layout = func() {}
	}
	_ = prev
	return ut, true
}

func (h *stage3BTextHandler) AXTextTarget(id string) bool {
	return h.targetID == "" || h.targetID == id
}

func (h *stage3BTextHandler) TextInputFocused(id string) bool {
	return h.focusID == id
}

func (h *stage3BTextHandler) TextState() (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	ms, me := h.markStart, h.markEnd
	if h.composing {
		ms, me = 0, 1
	}
	return platform.TextState{Text: h.docText, MarkStart: ms, MarkEnd: me}, true
}

func (h *stage3BTextHandler) SelectText(start, end int) {
	h.selectCalls = append(h.selectCalls, [2]int{start, end})
	if h.onSelectText != nil {
		h.onSelectText(start, end)
	}
}

func makeStage3BPlainLine(text string, x, y, w, h float32, rtl bool) platform.TextLine {
	clusters := make([]int, 0, len(text))
	cx := make([]float32, 0, len(text))
	cw := make([]float32, 0, len(text))
	pos := 0
	var curX float32 = x
	for _, r := range text {
		sz := len(string(r))
		clusters = append(clusters, sz)
		cx = append(cx, curX)
		cw = append(cw, 10)
		curX += 10
		pos += sz
	}
	_ = pos
	return platform.TextLine{
		Start:        0,
		End:          len(text),
		X:            x,
		Y:            y,
		Width:        w,
		Height:       h,
		RightToLeft:  rtl,
		Clusters:     clusters,
		ClusterX:     cx,
		ClusterWidth: cw,
	}
}

func makeStage3BRoot(focusID string, sec bool) *platform.AXNode {
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage3B", W: 640, H: 480, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "ed", Role: "textfield", Label: "Editor", Value: "Hello World",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "ed",
				X: 10, Y: 20, W: 200, H: 40, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "ed-child", Role: "statictext", Label: "Child", X: 10, Y: 20, W: 40, H: 20, Checked: -1},
				},
			},
			{
				ID: "srch", Role: "searchbox", Label: "Search", Value: "FindMe",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "srch",
				X: 10, Y: 70, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "cb-ed", Role: "combobox", Label: "EditCombo", Editable: true, Value: "Opt1",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "cb-ed",
				X: 10, Y: 110, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "cb-ro", Role: "combobox", Label: "ReadOnlyCombo", Value: "Static",
				X: 10, Y: 150, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "pw", Role: "textfield", Label: "Pass", Secure: sec, Value: "secret",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "pw",
				X: 10, Y: 190, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "dis-ed", Role: "textfield", Label: "DisabledEdit", Disabled: true, Value: "No",
				Actions: []string{"set_value"}, X: 10, Y: 230, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "empty", Role: "textfield", Label: "Empty", Value: "",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "empty",
				X: 10, Y: 270, W: 200, H: 30, Checked: -1,
			},
			{
				ID: "btn", Role: "button", Label: "Btn", Actions: []string{"press"},
				X: 250, Y: 20, W: 80, H: 30, Checked: -1,
			},
		},
	}
}

func TestWin32UIAStage3BDirectCOMFullMatrix(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h := newStage3BTextHandler()
	h.focusID = "ed"
	h.docText = "Hello World"
	h.textByID["ed"] = platform.AccessibleText{
		ID:     "ed",
		Text:   "Hello World",
		Anchor: 0,
		Caret:  5,
		Lines:  []platform.TextLine{makeStage3BPlainLine("Hello World", 10, 20, 110, 20, false)},
	}
	h.unfocusedByID["ed"] = platform.UnfocusedText{
		Text: "Hello World",
		Source: &platform.TextLineSource{
			Count: 1,
			At:    func(int) platform.TextLine { return makeStage3BPlainLine("Hello World", 10, 20, 110, 20, false) },
		},
	}
	h.unfocusedByID["srch"] = platform.UnfocusedText{Text: "FindMe"}
	h.unfocusedByID["cb-ed"] = platform.UnfocusedText{Text: "Opt1"}
	h.unfocusedByID["pw"] = platform.UnfocusedText{MaskedLength: 6}
	h.textByID["pw"] = platform.AccessibleText{
		ID:     "pw",
		Text:   "secret",
		Anchor: 1,
		Caret:  4,
		Lines:  []platform.TextLine{makeStage3BPlainLine("secret", 10, 190, 60, 20, false)},
	}
	h.unfocusedByID["empty"] = platform.UnfocusedText{Text: ""}
	h.useUncompLay = true

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage3B DirectCOM", Width: 640, Height: 480,
	}, h)
	installSkipDisconnectAllGuard(t, p)
	defer func() {
		stop()
		uiaDrainPools(t)
		uiaAssertPoolsEmpty(t)
	}()

	// Unactivated Invalidate returns false.
	b := w.ax.adapter.(*uiaBridge)
	if b.Invalidate() {
		t.Fatal("unactivated Invalidate returned true")
	}

	// newUIATestWindow creates a hidden window; clear w.hidden so bounding-rect
	// assertions verify live geometry before the explicit minimized check.
	w.hidden = false
	// Activate via real WM_GETOBJECT with staged root (two-phase baseline).
	w.ime.focused = true
	w.syncAccessibilityFocus()
	w.SetAccessibility(makeStage3BRoot("ed", true))
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("triggerRealWMGetObject: %v", err)
	}
	// Baseline exists immediately after WM_GETOBJECT; TextLines has not run yet.
	if len(h.textCalls) != 0 || len(h.unfocCalls) != 0 {
		t.Fatalf("WM_GETOBJECT called text handlers synchronously: focused=%v unfocused=%v", h.textCalls, h.unfocCalls)
	}
	if !b.Pending() {
		t.Fatal("expected Pending() true after two-phase baseline install")
	}

	// First flush enriches snapshots while suppressing baseline->rich edit events.
	// Inspect b.eventQueue right after Update() and BEFORE flushUIAEvents() drains it.
	b.eventQueue = nil
	w.ax.updateNeeded = false
	w.syncAccessKitStagedState()
	b.Update()
	for _, ev := range b.eventQueue {
		if ev.eventID == uiaEventIDTextChanged || ev.eventID == uiaEventIDTextSelectionChanged {
			t.Fatalf("first enrichment emitted unexpected text event: %+v", ev)
		}
	}
	w.flushUIAEvents(b)
	p.axFlushPosted = false
	if b.Pending() {
		t.Fatal("expected Pending() false after first enrichment")
	}

	ensure := func(id string) uintptr {
		t.Helper()
		rec := b.tree.nodes[uiaNodeKey{id: id}]
		if rec == nil {
			t.Fatalf("missing node %q", id)
		}
		base, err := b.ensureCOM(rec)
		if err != nil {
			t.Fatalf("ensureCOM(%s): %v", id, err)
		}
		return base
	}

	// 1. Pattern stability across focus switches for all 3 text roles; negative checks.
	edBase := ensure("ed")
	srchBase := ensure("srch")
	cbEdBase := ensure("cb-ed")
	cbROBase := ensure("cb-ro")
	pwBase := ensure("pw")
	disBase := ensure("dis-ed")
	emptyBase := ensure("empty")
	btnBase := ensure("btn")
	childBase := ensure("ed-child")

	checkHasText2 := func(id string, base uintptr, want bool) {
		t.Helper()
		var pat uintptr
		if hr := uiaSlotCOM(base, uiaSlotSimple).call(4, uintptr(uiaTextPattern2ID), uintptr(unsafe.Pointer(&pat))); hr != 0 {
			t.Fatalf("%s GetPatternProvider(Text2) hr=%#x", id, hr)
		}
		if (pat != 0) != want {
			t.Fatalf("%s Text2 exposed=%v, want %v", id, pat != 0, want)
		}
		if pat != 0 {
			uiaNodeReleaseBase(uiaNodeBase(pat, uiaSlotTextProvider2))
		}
	}
	checkHasText2("ed", edBase, true)
	checkHasText2("srch", srchBase, true)
	checkHasText2("cb-ed", cbEdBase, true)
	checkHasText2("pw", pwBase, true)
	checkHasText2("cb-ro", cbROBase, false)
	checkHasText2("btn", btnBase, false)

	// SupportedTextSelection: Single for editable/secure even when unfocused; None for disabled.
	checkSupSel := func(name string, base uintptr, want int32) {
		t.Helper()
		var got int32
		if hr := uiaSlotCOM(base, uiaSlotTextProvider2).call(uiaProvTextSupportedSel, uintptr(unsafe.Pointer(&got))); hr != 0 || got != want {
			t.Fatalf("%s SupportedTextSelection got=(hr=%#x val=%d), want %d", name, hr, got, want)
		}
	}
	checkSupSel("ed", edBase, uiaSupportedTextSelectionSingle)
	checkSupSel("srch", srchBase, uiaSupportedTextSelectionSingle)
	checkSupSel("pw", pwBase, uiaSupportedTextSelectionSingle)
	checkSupSel("dis-ed", disBase, uiaSupportedTextSelectionNone)

	// 2. Provider methods: DocumentRange, CaretRange, GetSelection, GetVisibleRanges, RangeFromAnnotation, RangeFromChild.
	edTextObj := uiaSlotCOM(edBase, uiaSlotTextProvider2)
	var docR, caretR uintptr
	var isActive int32
	if hr := edTextObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&docR))); hr != 0 || docR == 0 {
		t.Fatalf("DocumentRange hr=%#x docR=%#x", hr, docR)
	}
	defer uiaRangeReleaseBase(docR)
	if got := stage3BGetRangeText(t, docR, -1); got != "Hello World" {
		t.Fatalf("DocumentRange.GetText = %q, want Hello World", got)
	}
	if hr := edTextObj.call(uiaProvTextGetCaretRange, uintptr(unsafe.Pointer(&isActive)), uintptr(unsafe.Pointer(&caretR))); hr != 0 || isActive == 0 || caretR == 0 {
		t.Fatalf("GetCaretRange hr=%#x active=%d r=%#x", hr, isActive, caretR)
	}
	defer uiaRangeReleaseBase(caretR)

	var selSA, visSA uintptr
	if hr := edTextObj.call(uiaProvTextGetSelection, uintptr(unsafe.Pointer(&selSA))); hr != 0 || selSA == 0 {
		t.Fatalf("GetSelection hr=%#x sa=%#x", hr, selSA)
	}
	selItems, ok := readUnknownSafeArray(selSA, true)
	if !ok || len(selItems) != 1 {
		t.Fatalf("GetSelection items = %d (ok=%v), want 1", len(selItems), ok)
	}
	if got := stage3BGetRangeText(t, selItems[0], -1); got != "Hello" {
		uiaRangeReleaseBase(selItems[0])
		t.Fatalf("GetSelection[0].GetText = %q, want Hello", got)
	}
	uiaRangeReleaseBase(selItems[0])

	if hr := edTextObj.call(uiaProvTextGetVisibleRanges, uintptr(unsafe.Pointer(&visSA))); hr != 0 || visSA == 0 {
		t.Fatalf("GetVisibleRanges hr=%#x sa=%#x", hr, visSA)
	}
	visItems, ok := readUnknownSafeArray(visSA, true)
	if !ok || len(visItems) != 1 {
		t.Fatalf("GetVisibleRanges items = %d (ok=%v), want 1", len(visItems), ok)
	}
	uiaRangeReleaseBase(visItems[0])

	// RangeFromAnnotation returns E_NOTIMPL.
	var annotR uintptr = 0xdeadbeef
	if hr := edTextObj.call(uiaProvTextRangeFromAnnot, 0, uintptr(unsafe.Pointer(&annotR))); hr != uiaENotImpl || annotR != 0 {
		t.Fatalf("RangeFromAnnotation got hr=%#x out=%#x, want E_NOTIMPL/0", hr, annotR)
	}

	// RangeFromChild accepts strict slot-0 descendant and rejects self/sibling/slot-1/forged/null.
	var fromChild uintptr
	if hr := edTextObj.call(uiaProvTextRangeFromChild, childBase, uintptr(unsafe.Pointer(&fromChild))); hr != 0 || fromChild == 0 {
		t.Fatalf("RangeFromChild(strict child) hr=%#x r=%#x", hr, fromChild)
	}
	uiaRangeReleaseBase(fromChild)
	fakeVtbl := uiaAllocZeroed(8)
	defer call(procCoTaskMemFree, fakeVtbl)
	fakeObj := uintptr(unsafe.Pointer(&fakeVtbl))
	for _, tc := range []struct {
		name string
		ptr  uintptr
	}{
		{"null", 0},
		{"self", edBase},
		{"sibling", btnBase},
		{"slot1", uintptr(uiaSlotCOM(childBase, uiaSlotFragment))},
		{"forged", fakeObj},
	} {
		var out uintptr = 0xdead
		if hr := edTextObj.call(uiaProvTextRangeFromChild, tc.ptr, uintptr(unsafe.Pointer(&out))); hr != uiaEInvalidArg || out != 0 {
			t.Fatalf("RangeFromChild(%s) hr=%#x out=%#x, want E_INVALIDARG/0", tc.name, hr, out)
		}
	}

	// 3. RangeFromPoint: 4 out-of-bounds directions, line-less fallback split, empty doc,
	// hidden/minimized never return NULL; NaN/Inf -> E_INVALIDARG.
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	assertPointEndpoint := func(name string, textObj comObject, sx, sy float64, refDoc uintptr, wantEnd bool) {
		t.Helper()
		var pr uintptr
		if hr := stage3BCallProviderRangeFromPoint(textObj, sx, sy, &pr); hr != 0 || pr == 0 {
			t.Fatalf("RangeFromPoint(%s) returned hr=%#x r=%#x, must never be NULL", name, hr, pr)
		}
		defer uiaRangeReleaseBase(pr)
		ep := uiaTextEndpointStart
		if wantEnd {
			ep = uiaTextEndpointEnd
		}
		var cmp int32 = 9
		if hr := comObject(pr).call(uiaProvRangeCompareEndpoints, uintptr(uiaTextEndpointStart), refDoc, uintptr(ep), uintptr(unsafe.Pointer(&cmp))); hr != 0 || cmp != 0 {
			t.Fatalf("RangeFromPoint(%s) cmp=%d (hr=%#x), want 0 (end=%v)", name, cmp, hr, wantEnd)
		}
	}
	for _, tc := range []struct {
		name    string
		dx, dy  float64
		wantEnd bool
	}{
		{"ed-top-left", -50, -50, false},
		{"ed-bottom-right", 500, 500, true},
		{"ed-left", -50, 30, false},
		{"ed-right", 500, 30, true},
	} {
		assertPointEndpoint(tc.name, edTextObj, float64(origin.x)+tc.dx, float64(origin.y)+tc.dy, docR, tc.wantEnd)
	}
	// With line geometry present, points strictly above/below project onto the
	// nearest visible line at the same horizontal column (cx=20 -> 'e').
	for _, tc := range []struct {
		name   string
		dx, dy float64
		wantCh string
	}{
		{"ed-above", 20, -50, "e"},
		{"ed-below", 20, 300, "e"},
	} {
		var pr uintptr
		if hr := stage3BCallProviderRangeFromPoint(edTextObj, float64(origin.x)+tc.dx, float64(origin.y)+tc.dy, &pr); hr != 0 || pr == 0 {
			t.Fatalf("RangeFromPoint(%s) returned hr=%#x r=%#x, must never be NULL", tc.name, hr, pr)
		}
		if hr := comObject(pr).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitCharacter)); hr != 0 {
			uiaRangeReleaseBase(pr)
			t.Fatalf("RangeFromPoint(%s) Expand(Char) hr=%#x", tc.name, hr)
		}
		if got := stage3BGetRangeText(t, pr, -1); got != tc.wantCh {
			uiaRangeReleaseBase(pr)
			t.Fatalf("RangeFromPoint(%s)->Char = %q, want %q", tc.name, got, tc.wantCh)
		}
		uiaRangeReleaseBase(pr)
	}
	// Non-empty field without line geometry (srch: x=10,y=70,w=200,h=30): inside splits
	// by horizontal midpoint; outside clamps four ways.
	srchTextObj := uiaSlotCOM(srchBase, uiaSlotTextProvider2)
	var srchDocRef uintptr
	if hr := srchTextObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&srchDocRef))); hr != 0 || srchDocRef == 0 {
		t.Fatalf("srch DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(srchDocRef)
	for _, tc := range []struct {
		name    string
		dx, dy  float64
		wantEnd bool
	}{
		{"srch-in-left", 50, 85, false},
		{"srch-in-right", 150, 85, true},
		{"srch-above", 50, 50, false},
		{"srch-left", -20, 85, false},
		{"srch-below", 50, 120, true},
		{"srch-right", 250, 85, true},
	} {
		assertPointEndpoint(tc.name, srchTextObj, float64(origin.x)+tc.dx, float64(origin.y)+tc.dy, srchDocRef, tc.wantEnd)
	}
	var nanR uintptr
	if hr := stage3BCallProviderRangeFromPoint(edTextObj, math.NaN(), 0, &nanR); hr != uiaEInvalidArg || nanR != 0 {
		t.Fatalf("RangeFromPoint(NaN) hr=%#x out=%#x, want E_INVALIDARG/0", hr, nanR)
	}
	var empR uintptr
	if hr := stage3BCallProviderRangeFromPoint(uiaSlotCOM(emptyBase, uiaSlotTextProvider2), float64(origin.x)+20, float64(origin.y)+280, &empR); hr != 0 || empR == 0 {
		t.Fatalf("empty RangeFromPoint hr=%#x r=%#x", hr, empR)
	}
	uiaRangeReleaseBase(empR)
	w.hidden = true
	var hidVis uintptr
	if hr := edTextObj.call(uiaProvTextGetVisibleRanges, uintptr(unsafe.Pointer(&hidVis))); hr != 0 || hidVis == 0 {
		w.hidden = false
		t.Fatalf("hidden GetVisibleRanges hr=%#x sa=%#x", hr, hidVis)
	}
	if items, ok := readUnknownSafeArray(hidVis, true); !ok || len(items) != 0 {
		w.hidden = false
		t.Fatalf("hidden GetVisibleRanges = %d (ok=%v), want empty SAFEARRAY", len(items), ok)
	}
	assertPointEndpoint("hidden", edTextObj, float64(origin.x)+500, float64(origin.y)+500, docR, false)
	var hidRects uintptr
	if hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&hidRects))); hr != 0 || hidRects == 0 {
		w.hidden = false
		t.Fatalf("hidden GetBoundingRectangles hr=%#x sa=%#x", hr, hidRects)
	}
	if vals, ok := readR8SafeArray(hidRects, true); !ok || len(vals) != 0 {
		w.hidden = false
		t.Fatalf("hidden GetBoundingRectangles = %v (ok=%v), want empty SAFEARRAY", vals, ok)
	}
	w.hidden = false
	w.minimized = true
	assertPointEndpoint("minimized", edTextObj, float64(origin.x)+50, float64(origin.y)+50, docR, false)
	var minRects uintptr
	if hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&minRects))); hr != 0 || minRects == 0 {
		w.minimized = false
		t.Fatalf("minimized GetBoundingRectangles hr=%#x sa=%#x", hr, minRects)
	}
	if vals, ok := readR8SafeArray(minRects, true); !ok || len(vals) != 0 {
		w.minimized = false
		t.Fatalf("minimized GetBoundingRectangles = %v (ok=%v), want empty SAFEARRAY", vals, ok)
	}
	w.minimized = false

	// 4. All 18 Range methods (Clone, Compare, CompareEndpoints, Expand, FindAttribute, FindText,
	// GetAttributeValue, GetBoundingRectangles, GetEnclosingElement, GetText, Move,
	// MoveEndpointByUnit, MoveEndpointByRange, Select, Add/Remove/Scroll, GetChildren).
	var cloned uintptr
	if hr := comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloned))); hr != 0 || cloned == 0 {
		t.Fatalf("Clone hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(cloned)
	var same int32
	if hr := comObject(docR).call(uiaProvRangeCompare, cloned, uintptr(unsafe.Pointer(&same))); hr != 0 || same == 0 {
		t.Fatalf("Compare(doc, clone) hr=%#x same=%d", hr, same)
	}
	var cmp int32
	if hr := comObject(caretR).call(uiaProvRangeCompareEndpoints, uintptr(uiaTextEndpointStart), docR, uintptr(uiaTextEndpointEnd), uintptr(unsafe.Pointer(&cmp))); hr != 0 || cmp != -1 {
		t.Fatalf("CompareEndpoints hr=%#x cmp=%d, want -1", hr, cmp)
	}
	if hr := comObject(caretR).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitWord)); hr != 0 {
		t.Fatalf("ExpandToEnclosingUnit(Word) hr=%#x", hr)
	}
	var moved int32
	if hr := comObject(cloned).call(uiaProvRangeMove, uintptr(uiaTextUnitWord), 1, uintptr(unsafe.Pointer(&moved))); hr != 0 {
		t.Fatalf("Move hr=%#x", hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointEnd), uintptr(uiaTextUnitCharacter), ^uintptr(0), uintptr(unsafe.Pointer(&moved))); hr != 0 {
		t.Fatalf("MoveEndpointByUnit hr=%#x", hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointStart), docR, uintptr(uiaTextEndpointStart)); hr != 0 {
		t.Fatalf("MoveEndpointByRange hr=%#x", hr)
	}

	// FindAttribute (supported + unsupported + L0/L1/L2)
	var attrV uiaVariant
	attrV.vt = uiaVariantTypeBool
	attrV.data[0] = 0
	var attrMatch uintptr
	if hr := comObject(docR).call(uiaProvRangeFindAttr, uintptr(uint32(uiaTextAttrIsReadOnly)), uintptr(unsafe.Pointer(&attrV)), 0, uintptr(unsafe.Pointer(&attrMatch))); hr != 0 || attrMatch == 0 {
		t.Fatalf("FindAttribute(IsReadOnly=false) hr=%#x match=%#x", hr, attrMatch)
	}
	uiaRangeReleaseBase(attrMatch)

	// FindText (plain + empty E_INVALIDARG + ignoreCase)
	bNeedle := uiaAllocBSTR("world")
	var foundR uintptr
	if hr := comObject(docR).call(uiaProvRangeFindText, bNeedle, 0, 1, uintptr(unsafe.Pointer(&foundR))); hr != 0 || foundR == 0 {
		call(procUiaSysFreeString, bNeedle)
		t.Fatalf("FindText(world, ic) hr=%#x r=%#x", hr, foundR)
	}
	call(procUiaSysFreeString, bNeedle)
	if got := stage3BGetRangeText(t, foundR, -1); got != "World" {
		uiaRangeReleaseBase(foundR)
		t.Fatalf("FindText match = %q, want World", got)
	}
	uiaRangeReleaseBase(foundR)
	bEmpty := uiaAllocBSTR("")
	if hr := comObject(docR).call(uiaProvRangeFindText, bEmpty, 0, 0, uintptr(unsafe.Pointer(&foundR))); hr != uiaEInvalidArg || foundR != 0 {
		call(procUiaSysFreeString, bEmpty)
		t.Fatalf("FindText(empty) hr=%#x out=%#x, want E_INVALIDARG/0", hr, foundR)
	}
	call(procUiaSysFreeString, bEmpty)

	// GetAttributeValue: IsReadOnly, IsHidden, CaretPosition (degenerate VT_I4 + non-degenerate NotSupported).
	var av uiaVariant
	if hr := comObject(docR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrIsReadOnly)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeBool || av.data[0] != 0 {
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(IsReadOnly) hr=%#x vt=%d data=%d", hr, av.vt, av.data[0])
	}
	clearTestVariant(&av)
	if hr := comObject(docR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrIsHidden)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeBool || av.data[0] != 0 {
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(IsHidden) hr=%#x vt=%d data=%d", hr, av.vt, av.data[0])
	}
	clearTestVariant(&av)
	if hr := comObject(docR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrCaretPosition)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeUnknown || av.data[0] == 0 {
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(CaretPosition on non-degenerate) hr=%#x vt=%d unk=%#x", hr, av.vt, av.data[0])
	}
	clearTestVariant(&av)
	var lineStartR uintptr
	if hr := comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&lineStartR))); hr != 0 || lineStartR == 0 {
		t.Fatalf("Clone for CaretPosition hr=%#x", hr)
	}
	if hr := comObject(lineStartR).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointEnd), docR, uintptr(uiaTextEndpointStart)); hr != 0 {
		uiaRangeReleaseBase(lineStartR)
		t.Fatalf("collapse CaretPosition range hr=%#x", hr)
	}
	if hr := comObject(lineStartR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrCaretPosition)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeI4 || int32(av.data[0]) != uiaCaretPositionBeginningOfLine {
		uiaRangeReleaseBase(lineStartR)
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(CaretPosition at BOL) hr=%#x vt=%d val=%d", hr, av.vt, int32(av.data[0]))
	}
	clearTestVariant(&av)
	uiaRangeReleaseBase(lineStartR)

	// GetBoundingRectangles returns screen coords matching clientBounds + origin.
	var rectsSA uintptr
	if hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&rectsSA))); hr != 0 || rectsSA == 0 {
		t.Fatalf("GetBoundingRectangles hr=%#x", hr)
	}
	rVals, ok := readR8SafeArray(rectsSA, true)
	if !ok || len(rVals) != 4 || rVals[0] != float64(origin.x)+10 || rVals[1] != float64(origin.y)+20 || rVals[2] != 110 || rVals[3] != 20 {
		t.Fatalf("GetBoundingRectangles = %v (ok=%v), origin=(%d,%d)", rVals, ok, origin.x, origin.y)
	}

	// GetEnclosingElement returns canonical slot-0 with a new ref.
	var enc uintptr
	if hr := comObject(docR).call(uiaProvRangeGetEnclosing, uintptr(unsafe.Pointer(&enc))); hr != 0 || enc != edBase {
		t.Fatalf("GetEnclosingElement hr=%#x enc=%#x want %#x", hr, enc, edBase)
	}
	uiaNodeReleaseBase(enc)

	// GetChildren returns non-nil 0-element SAFEARRAY(VT_UNKNOWN).
	var chSA uintptr
	if hr := comObject(docR).call(uiaProvRangeGetChildren, uintptr(unsafe.Pointer(&chSA))); hr != 0 || chSA == 0 {
		t.Fatalf("GetChildren hr=%#x sa=%#x", hr, chSA)
	}
	chItems, ok := readUnknownSafeArray(chSA, true)
	if !ok || len(chItems) != 0 {
		t.Fatalf("GetChildren len=%d ok=%v, want 0", len(chItems), ok)
	}

	// AddToSelection / RemoveFromSelection / ScrollIntoView return UIA_E_INVALIDOPERATION.
	for _, tc := range []struct {
		name string
		idx  int
		args []uintptr
	}{
		{"AddToSelection", uiaProvRangeAddToSel, nil},
		{"RemoveFromSelection", uiaProvRangeRemoveFromSel, nil},
		{"ScrollIntoView", uiaProvRangeScrollIntoView, []uintptr{1}},
	} {
		if hr := comObject(docR).call(tc.idx, tc.args...); hr != uiaEInvalidOperation {
			t.Fatalf("%s hr=%#x, want 0x80131509", tc.name, hr)
		}
	}

	// Select on focused field posts async SelectText and triggers Invalidate -> 20014.
	if hr := comObject(docR).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("Select(focused) hr=%#x", hr)
	}
	p.runPosted()
	if len(h.selectCalls) != 1 || h.selectCalls[0] != [2]int{0, 11} {
		t.Fatalf("SelectText calls = %v, want [[0 11]]", h.selectCalls)
	}
	// Select on unfocused field returns UIA_E_INVALIDOPERATION.
	var srchDoc uintptr
	if hr := uiaSlotCOM(srchBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&srchDoc))); hr != 0 {
		t.Fatalf("srch DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(srchDoc)
	if hr := comObject(srchDoc).call(uiaProvRangeSelect); hr != uiaEInvalidOperation {
		t.Fatalf("Select(unfocused) hr=%#x, want UIA_E_INVALIDOPERATION", hr)
	}

	// IME composition synchronously rejects Select() with UIA_E_INVALIDOPERATION.
	h.selectCalls = nil
	h.composing = true
	if hr := comObject(docR).call(uiaProvRangeSelect); hr != uiaEInvalidOperation {
		t.Fatalf("Select(composing) hr=%#x, want UIA_E_INVALIDOPERATION", hr)
	}
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("IME composing did not block SelectText: %v", h.selectCalls)
	}
	h.composing = false

	// True TOCTOU: composition starts after synchronous Select() returns S_OK -> silently dropped.
	h.selectCalls = nil
	if hr := comObject(docR).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("Select(pre-IME TOCTOU) hr=%#x", hr)
	}
	h.composing = true
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("TOCTOU IME composing did not drop SelectText: %v", h.selectCalls)
	}
	h.composing = false

	// TOCTOU: change text before posted SelectText runs -> silently dropped.
	h.selectCalls = nil
	if hr := comObject(docR).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("Select(TOCTOU) hr=%#x", hr)
	}
	h.docText = "Changed"
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("TOCTOU text mismatch did not drop SelectText: %v", h.selectCalls)
	}
	h.docText = "Hello World"

	// 5. Password field: masked bullets only, FindText plaintext -> NULL, bullets -> match.
	var pwDoc uintptr
	if hr := uiaSlotCOM(pwBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&pwDoc))); hr != 0 {
		t.Fatalf("pw DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(pwDoc)
	if got := stage3BGetRangeText(t, pwDoc, -1); got != strings.Repeat(uiaPasswordBullet, 6) {
		t.Fatalf("password GetText = %q, want 6 bullets", got)
	}
	bPlain := uiaAllocBSTR("secret")
	var pwFound uintptr
	if hr := comObject(pwDoc).call(uiaProvRangeFindText, bPlain, 0, 0, uintptr(unsafe.Pointer(&pwFound))); hr != 0 || pwFound != 0 {
		call(procUiaSysFreeString, bPlain)
		t.Fatalf("password FindText(plaintext) hr=%#x found=%#x, want S_OK/0", hr, pwFound)
	}
	call(procUiaSysFreeString, bPlain)
	bBul := uiaAllocBSTR(uiaPasswordBullet + uiaPasswordBullet)
	if hr := comObject(pwDoc).call(uiaProvRangeFindText, bBul, 0, 0, uintptr(unsafe.Pointer(&pwFound))); hr != 0 || pwFound == 0 {
		call(procUiaSysFreeString, bBul)
		t.Fatalf("password FindText(bullets) hr=%#x found=%#x", hr, pwFound)
	}
	call(procUiaSysFreeString, bBul)
	uiaRangeReleaseBase(pwFound)

	// 6. Range remap persistence across 65 edits (> 64-edit ring).
	var persistR uintptr
	if hr := edTextObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&persistR))); hr != 0 {
		t.Fatalf("persist DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(persistR)
	// Shrink to [1, 5] ("ello").
	if hr := comObject(persistR).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointStart), uintptr(uiaTextUnitCharacter), 1, uintptr(unsafe.Pointer(&moved))); hr != 0 {
		t.Fatalf("persist move start hr=%#x", hr)
	}
	if hr := comObject(persistR).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointEnd), uintptr(uiaTextUnitCharacter), ^uintptr(5), uintptr(unsafe.Pointer(&moved))); hr != 0 {
		t.Fatalf("persist move end hr=%#x", hr)
	}
	prefix := ""
	for i := range 65 {
		prefix += "x"
		cur := prefix + "Hello World"
		h.docText = cur
		h.textByID["ed"] = platform.AccessibleText{
			ID: "ed", Text: cur, Anchor: 0, Caret: 0,
			Lines: []platform.TextLine{makeStage3BPlainLine(cur, 10, 20, float32(len(cur)*10), 20, false)},
		}
		b.Invalidate()
		p.flushAccessibility()
		// Read-only GetText must persist remapped rev so the range never falls behind the ring.
		if got := stage3BGetRangeText(t, persistR, -1); got != "ello" {
			t.Fatalf("edit %d: remapped GetText = %q, want ello", i+1, got)
		}
	}

	// 7. Focused TextLines returning false / wrong ID falls back to UnfocusedTextLines.
	h.unfocusedByID["ed"] = platform.UnfocusedText{Text: "FallbackEdit"}
	checkFallback := func(label string) {
		t.Helper()
		b.Invalidate()
		p.flushAccessibility()
		var fbActive int32
		var fbR uintptr
		if hr := edTextObj.call(uiaProvTextGetCaretRange, uintptr(unsafe.Pointer(&fbActive)), uintptr(unsafe.Pointer(&fbR))); hr != 0 || fbActive != 0 || fbR == 0 {
			t.Fatalf("%s GetCaretRange hr=%#x active=%d r=%#x, want S_OK/0", label, hr, fbActive, fbR)
		}
		uiaRangeReleaseBase(fbR)
		var fbDoc uintptr
		if hr := edTextObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&fbDoc))); hr != 0 || fbDoc == 0 {
			t.Fatalf("%s DocumentRange hr=%#x", label, hr)
		}
		defer uiaRangeReleaseBase(fbDoc)
		if got := stage3BGetRangeText(t, fbDoc, -1); got != "FallbackEdit" {
			t.Fatalf("%s fallback GetText = %q, want FallbackEdit", label, got)
		}
	}
	h.omitFocused = true
	checkFallback("omitFocused")
	h.omitFocused = false
	h.wrongID = true
	checkFallback("wrongID")
	h.wrongID = false

	// 8. Reentrancy CAS: Invalidate, SetFocused, focusChanged, and rootChanged inside TextLines
	// abort commit, preserve dirty flags, emit no events, and commit cleanly on retry.
	getEdDocText := func() string {
		t.Helper()
		var r uintptr
		if hr := edTextObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&r))); hr != 0 || r == 0 {
			t.Fatalf("getEdDocText DocumentRange hr=%#x r=%#x", hr, r)
		}
		defer uiaRangeReleaseBase(r)
		return stage3BGetRangeText(t, r, -1)
	}
	oldText := getEdDocText()
	newText := "CAS-Committed"
	h.docText = newText
	h.textByID["ed"] = platform.AccessibleText{
		ID: "ed", Text: newText, Anchor: 0, Caret: 3,
		Lines: []platform.TextLine{makeStage3BPlainLine(newText, 10, 20, float32(len(newText)*10), 20, false)},
	}
	b.eventQueue = nil
	reentered := false
	h.onTextLines = func(string) {
		if !reentered {
			reentered = true
			b.Invalidate()
			b.SetFocused(true)
		}
	}
	b.Invalidate()
	w.syncAccessKitStagedState()
	b.Update()
	h.onTextLines = nil
	if !reentered {
		t.Fatal("expected reentrancy hook to fire")
	}
	if b.text.dirty == 0 || !b.focusDirty {
		t.Fatalf("CAS abort lost dirty flags: textDirty=%d focusDirty=%v", b.text.dirty, b.focusDirty)
	}
	for _, ev := range b.eventQueue {
		if ev.eventID == uiaEventIDTextChanged || ev.eventID == uiaEventIDTextSelectionChanged {
			t.Fatalf("CAS abort emitted unexpected text event: %+v", ev)
		}
	}
	if got := getEdDocText(); got != oldText {
		t.Fatalf("CAS abort partially committed GetText = %q, want %q", got, oldText)
	}
	p.flushAccessibility()
	if b.text.dirty != 0 || b.focusDirty {
		t.Fatalf("CAS retry did not clear dirty flags: textDirty=%d focusDirty=%v", b.text.dirty, b.focusDirty)
	}
	if got := getEdDocText(); got != newText {
		t.Fatalf("CAS retry GetText = %q, want %q", got, newText)
	}

	// rootChanged inside TextLines also aborts commit.
	rcText := "CAS-RootChanged"
	h.docText = rcText
	h.textByID["ed"] = platform.AccessibleText{
		ID: "ed", Text: rcText, Anchor: 0, Caret: 3,
		Lines: []platform.TextLine{makeStage3BPlainLine(rcText, 10, 20, float32(len(rcText)*10), 20, false)},
	}
	rcTriggered := false
	h.onTextLines = func(string) {
		if !rcTriggered {
			rcTriggered = true
			w.SetAccessibility(makeStage3BRoot("ed", true))
		}
	}
	b.eventQueue = nil
	b.Invalidate()
	w.syncAccessKitStagedState()
	b.Update()
	h.onTextLines = nil
	if !rcTriggered || b.text.dirty == 0 {
		t.Fatalf("rootChanged CAS abort failed: triggered=%v textDirty=%d", rcTriggered, b.text.dirty)
	}
	if got := getEdDocText(); got != newText {
		t.Fatalf("rootChanged CAS partially committed GetText = %q, want %q", got, newText)
	}
	p.flushAccessibility()
	if got := getEdDocText(); got != rcText {
		t.Fatalf("rootChanged CAS retry GetText = %q, want %q", got, rcText)
	}

	// kit.focusChanged inside TextLines also aborts commit.
	fcText := "CAS-FocusChanged"
	h.docText = fcText
	h.textByID["ed"] = platform.AccessibleText{
		ID: "ed", Text: fcText, Anchor: 0, Caret: 3,
		Lines: []platform.TextLine{makeStage3BPlainLine(fcText, 10, 20, float32(len(fcText)*10), 20, false)},
	}
	fcTriggered := false
	h.onTextLines = func(string) {
		if !fcTriggered {
			fcTriggered = true
			w.ax.focusChanged = true
		}
	}
	b.Invalidate()
	w.syncAccessKitStagedState()
	b.Update()
	h.onTextLines = nil
	if !fcTriggered || b.text.dirty == 0 {
		t.Fatalf("focusChanged CAS abort failed: triggered=%v textDirty=%d", fcTriggered, b.text.dirty)
	}
	if got := getEdDocText(); got != rcText {
		t.Fatalf("focusChanged CAS partially committed GetText = %q, want %q", got, rcText)
	}
	p.flushAccessibility()

	// 9. Local invalidation (Invalidate and window blur/focus) targets only the
	// affected text field without querying unrelated unfocused cb-ed, and blur
	// flips GetCaretRange().isActive to 0.
	h.unfocCalls = nil
	h.textCalls = nil
	b.Invalidate()
	p.flushAccessibility()
	if !slices.Contains(h.textCalls, "ed") {
		t.Fatalf("Invalidate did not query focused ed: textCalls=%v", h.textCalls)
	}
	if slices.Contains(h.unfocCalls, "cb-ed") {
		t.Fatalf("Invalidate unexpectedly queried unrelated cb-ed: unfocCalls=%v", h.unfocCalls)
	}

	h.unfocCalls = nil
	h.textCalls = nil
	w.ime.focused = false
	w.ax.focusChanged = true
	w.syncUIAFocusState()
	if b.text.dirty == 0 {
		t.Fatal("blur syncUIAFocusState did not mark text dirty")
	}
	p.flushAccessibility()
	if !slices.Contains(h.unfocCalls, "ed") {
		t.Fatalf("blur did not re-query ed via UnfocusedTextLines: unfocCalls=%v", h.unfocCalls)
	}
	if slices.Contains(h.unfocCalls, "cb-ed") {
		t.Fatalf("blur unexpectedly queried unrelated cb-ed: unfocCalls=%v", h.unfocCalls)
	}
	var afterBlurActive int32
	var afterBlurR uintptr
	if hr := edTextObj.call(uiaProvTextGetCaretRange, uintptr(unsafe.Pointer(&afterBlurActive)), uintptr(unsafe.Pointer(&afterBlurR))); hr != 0 || afterBlurActive != 0 {
		t.Fatalf("after blur GetCaretRange hr=%#x active=%d, want S_OK/0", hr, afterBlurActive)
	}
	uiaRangeReleaseBase(afterBlurR)

	h.unfocCalls = nil
	h.textCalls = nil
	w.ime.focused = true
	w.ax.focusChanged = true
	w.syncUIAFocusState()
	p.flushAccessibility()
	if !slices.Contains(h.textCalls, "ed") {
		t.Fatalf("refocus did not re-query ed via TextLines: textCalls=%v", h.textCalls)
	}
	if slices.Contains(h.unfocCalls, "cb-ed") {
		t.Fatalf("refocus unexpectedly queried unrelated cb-ed: unfocCalls=%v", h.unfocCalls)
	}
	var afterFocusActive int32
	var afterFocusR uintptr
	if hr := edTextObj.call(uiaProvTextGetCaretRange, uintptr(unsafe.Pointer(&afterFocusActive)), uintptr(unsafe.Pointer(&afterFocusR))); hr != 0 || afterFocusActive == 0 {
		t.Fatalf("after refocus GetCaretRange hr=%#x active=%d, want S_OK/1", hr, afterFocusActive)
	}
	uiaRangeReleaseBase(afterFocusR)

	// 10. Secure false -> true transition immediately clears plaintext inside applyStagedRoot.
	w.SetAccessibility(makeStage3BRoot("ed", false))
	p.flushAccessibility()
	w.SetAccessibility(makeStage3BRoot("ed", true))
	b.setRootWithSeq(makeStage3BRoot("ed", true), b.stagedSeq+1)
	b.applyStagedRoot(false, false)
	if st, ok := b.text.store.Field(b.tree.nodes[uiaNodeKey{id: "pw"}].runtimeID); !ok || !st.snap.secure || st.snap.text != "" {
		t.Fatalf("Secure transition leaked plaintext: ok=%v snap=%+v", ok, st.snap)
	}
	p.flushAccessibility()

	// 11. Cross-window same-RID isolation & foreign/forged/spike targetRange checks.
	w2Raw, err := p.NewWindow(platform.WindowOptions{Title: "Stage3B Win2", Width: 300, Height: 200, Hidden: true}, newStage3BTextHandler())
	if err != nil {
		t.Fatalf("NewWindow(win2): %v", err)
	}
	w2 := w2Raw.(*window)
	defer func() {
		if !w2.closed {
			w2.Close()
		}
		p.flushPendingDestroys()
	}()
	b2 := w2.ax.adapter.(*uiaBridge)
	w2.SetAccessibility(&platform.AXNode{
		ID: "win2", Role: "window", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{{ID: "ed2", Role: "textfield", Value: "Other", Actions: []string{"set_value"}, X: 10, Y: 10, W: 100, H: 24, Checked: -1}},
	})
	if err := triggerRealWMGetObject(w2.hwnd); err != nil {
		t.Fatalf("win2 WM_GETOBJECT: %v", err)
	}
	p.flushAccessibility()
	ed2Base, err := b2.ensureCOM(b2.tree.nodes[uiaNodeKey{id: "ed2"}])
	if err != nil {
		t.Fatalf("win2 ensureCOM: %v", err)
	}
	var ed2Doc uintptr
	if hr := uiaSlotCOM(ed2Base, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&ed2Doc))); hr != 0 {
		t.Fatalf("win2 DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(ed2Doc)
	// RangeFromChild rejects cross-window slot-0 node.
	var crossChildOut uintptr = 0xdead
	if hr := edTextObj.call(uiaProvTextRangeFromChild, ed2Base, uintptr(unsafe.Pointer(&crossChildOut))); hr != uiaEInvalidArg || crossChildOut != 0 {
		t.Fatalf("RangeFromChild(cross-window slot-0) hr=%#x out=%#x, want E_INVALIDARG/0", hr, crossChildOut)
	}
	// Cross-window same-RID / foreign / forged / spike targetRange checks.
	var crossSame int32 = 9
	if hr := comObject(docR).call(uiaProvRangeCompare, ed2Doc, uintptr(unsafe.Pointer(&crossSame))); hr != 0 || crossSame != 0 {
		t.Fatalf("cross-window Compare hr=%#x same=%d, want S_OK/0", hr, crossSame)
	}
	if hr := comObject(docR).call(uiaProvRangeCompareEndpoints, uintptr(uiaTextEndpointStart), ed2Doc, uintptr(uiaTextEndpointStart), uintptr(unsafe.Pointer(&cmp))); hr != uiaEInvalidArg {
		t.Fatalf("cross-window CompareEndpoints hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := comObject(docR).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointStart), ed2Doc, uintptr(uiaTextEndpointStart)); hr != uiaEInvalidArg {
		t.Fatalf("cross-window MoveEndpointByRange hr=%#x, want E_INVALIDARG", hr)
	}
	// Forged & Stage 0 spike targetRange rejected with E_INVALIDARG.
	if hr := comObject(docR).call(uiaProvRangeCompare, fakeObj, uintptr(unsafe.Pointer(&crossSame))); hr != uiaEInvalidArg {
		t.Fatalf("forged targetRange Compare hr=%#x, want E_INVALIDARG", hr)
	}
	spikeR, err := newUIATextRangeCOM(&uiaSpikeRange{})
	if err != nil {
		t.Fatalf("newUIATextRangeCOM spike: %v", err)
	}
	if hr := comObject(docR).call(uiaProvRangeCompare, spikeR, uintptr(unsafe.Pointer(&crossSame))); hr != uiaEInvalidArg {
		uiaRangeReleaseBase(spikeR)
		t.Fatalf("spike targetRange Compare hr=%#x, want E_INVALIDARG", hr)
	}
	// Spike ext fallback checks (zero breaking change to Stage 0 spike).
	var spikeOut uintptr
	var spikeSel int32
	spikeNodeBase, err := newUIANodeCOM(1<<uiaSlotTextProvider2, &uiaSpikeNode{})
	if err != nil {
		uiaRangeReleaseBase(spikeR)
		t.Fatalf("newUIANodeCOM spike: %v", err)
	}
	spikeTextObj := uiaSlotCOM(spikeNodeBase, uiaSlotTextProvider2)
	if hr := spikeTextObj.call(uiaProvTextGetSelection, uintptr(unsafe.Pointer(&spikeOut))); hr != 0 || spikeOut == 0 {
		t.Fatalf("spike GetSelection hr=%#x", hr)
	}
	call(procUiaSafeArrayDestroy, spikeOut)
	if hr := spikeTextObj.call(uiaProvTextGetVisibleRanges, uintptr(unsafe.Pointer(&spikeOut))); hr != 0 || spikeOut == 0 {
		t.Fatalf("spike GetVisibleRanges hr=%#x", hr)
	}
	call(procUiaSafeArrayDestroy, spikeOut)
	if hr := spikeTextObj.call(uiaProvTextSupportedSel, uintptr(unsafe.Pointer(&spikeSel))); hr != 0 || spikeSel != uiaSupportedTextSelectionSingle {
		t.Fatalf("spike SupportedSel hr=%#x val=%d", hr, spikeSel)
	}
	if hr := spikeTextObj.call(uiaProvTextRangeFromChild, 0, uintptr(unsafe.Pointer(&spikeOut))); hr != 0 || spikeOut != 0 {
		t.Fatalf("spike RangeFromChild hr=%#x", hr)
	}
	if hr := spikeTextObj.call(uiaProvTextRangeFromAnnot, 0, uintptr(unsafe.Pointer(&spikeOut))); hr != 0 || spikeOut != 0 {
		t.Fatalf("spike RangeFromAnnotation hr=%#x", hr)
	}
	var spikeVar uiaVariant
	var spikeMoved int32
	if hr := comObject(spikeR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&spikeOut))); hr != 0 {
		t.Fatalf("spike Clone hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeCompare, 0, uintptr(unsafe.Pointer(&spikeMoved))); hr != 0 {
		t.Fatalf("spike Compare hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeCompareEndpoints, 0, 0, 0, uintptr(unsafe.Pointer(&spikeMoved))); hr != 0 {
		t.Fatalf("spike CompareEndpoints hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeExpandUnit, 0); hr != 0 {
		t.Fatalf("spike Expand hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeGetAttrVal, 0, uintptr(unsafe.Pointer(&spikeVar))); hr != 0 {
		t.Fatalf("spike GetAttrVal hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeMoveEndUnit, 0, 0, 0, uintptr(unsafe.Pointer(&spikeMoved))); hr != 0 {
		t.Fatalf("spike MoveEndUnit hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeMoveEndRange, 0, 0, 0); hr != 0 {
		t.Fatalf("spike MoveEndRange hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("spike Select hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeAddToSel); hr != 0 {
		t.Fatalf("spike AddToSel hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeRemoveFromSel); hr != 0 {
		t.Fatalf("spike RemoveFromSel hr=%#x", hr)
	}
	if hr := comObject(spikeR).call(uiaProvRangeScrollIntoView, 0); hr != 0 {
		t.Fatalf("spike ScrollIntoView hr=%#x", hr)
	}
	uiaNodeReleaseBase(spikeNodeBase)
	uiaRangeReleaseBase(spikeR)

	// 12. L0 -> L1 -> L2 ordering and retired tombstone checks.
	// Retain a COM reference on edBase and childBase across retirement so UiaDisconnectProvider
	// does not free the shells before the stale-provider checks run.
	uiaNodeAddRefBase(edBase)
	uiaNodeAddRefBase(childBase)
	var staleR uintptr
	if hr := uiaSlotCOM(edBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&staleR))); hr != 0 {
		t.Fatalf("stale DocumentRange hr=%#x", hr)
	}
	// Retire node via SetRoot(nil) -> handle.bridge becomes nil, RangeFromPoint(nil) hits L1 before L2.
	w.SetAccessibility(nil)
	p.flushAccessibility()
	var deadOut uintptr
	if hr := stage3BCallProviderRangeFromPoint(edTextObj, 0, 0, &deadOut); hr != hrUIAElementNotAvailable {
		t.Fatalf("retired RangeFromPoint hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if runtime.GOARCH == "amd64" {
		if hr := edTextObj.call(uiaProvTextRangeFromPoint, 0, uintptr(unsafe.Pointer(&deadOut))); hr != hrUIAElementNotAvailable {
			t.Fatalf("retired RangeFromPoint(pt=0) hr=%#x, want L1 ELEMENTNOTAVAILABLE before L2", hr)
		}
	}
	if hr := edTextObj.call(uiaProvTextRangeFromAnnot, 0, uintptr(unsafe.Pointer(&deadOut))); hr != hrUIAElementNotAvailable {
		t.Fatalf("retired RangeFromAnnotation hr=%#x, want L1 ELEMENTNOTAVAILABLE", hr)
	}
	if hr := comObject(staleR).call(uiaProvRangeFindAttr, uintptr(uint32(uiaTextAttrIsReadOnly)), 0, 0, uintptr(unsafe.Pointer(&deadOut))); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		t.Fatalf("retired range FindAttribute(var=0) hr=%#x, want L1 ELEMENTNOTAVAILABLE before L2", hr)
	}
	if hr := comObject(staleR).call(uiaProvRangeFindText, 0, 0, 0, uintptr(unsafe.Pointer(&deadOut))); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		t.Fatalf("retired range FindText(bstr=0) hr=%#x, want L1 ELEMENTNOTAVAILABLE", hr)
	}
	if hr := comObject(staleR).call(uiaProvRangeSelect); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		t.Fatalf("retired range Select hr=%#x, want L1 ELEMENTNOTAVAILABLE", hr)
	}
	// Retired native childBase passed to live win2 RangeFromChild is rejected with E_INVALIDARG.
	if hr := uiaSlotCOM(ed2Base, uiaSlotTextProvider2).call(uiaProvTextRangeFromChild, childBase, uintptr(unsafe.Pointer(&deadOut))); hr != uiaEInvalidArg || deadOut != 0 {
		uiaRangeReleaseBase(staleR)
		uiaNodeReleaseBase(childBase)
		uiaNodeReleaseBase(edBase)
		t.Fatalf("win2 RangeFromChild(retired child) hr=%#x out=%#x, want E_INVALIDARG/0", hr, deadOut)
	}
	// Retired native targetRange passed to live win2 range returns L1 (not E_INVALIDARG).
	if hr := comObject(ed2Doc).call(uiaProvRangeCompare, staleR, uintptr(unsafe.Pointer(&crossSame))); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		uiaNodeReleaseBase(childBase)
		uiaNodeReleaseBase(edBase)
		t.Fatalf("Compare against retired native range hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	uiaRangeReleaseBase(staleR)
	uiaNodeReleaseBase(childBase)
	uiaNodeReleaseBase(edBase)

	// 13. SAFEARRAY and UiaGetReservedNotSupportedValue rollback branches (D3612).
	var vOut uiaVariant
	if hr := uiaFillNotSupportedVariant(nil); hr != uiaEPointer {
		t.Fatalf("uiaFillNotSupportedVariant(nil) hr=%#x", hr)
	}
	prevNS := uiaGetNotSupportedValueFn
	beforeDummy := uiaNodePool.activeCount()
	dummyBase, _ := newUIANodeCOM(1<<uiaSlotSimple, &uiaSpikeNode{})
	uiaGetNotSupportedValueFn = func(out *uintptr) uint32 {
		*out = dummyBase
		return uiaEFail
	}
	if hr := uiaFillNotSupportedVariant(&vOut); hr != uiaEFail {
		uiaGetNotSupportedValueFn = prevNS
		t.Fatalf("uiaFillNotSupportedVariant(fail+unk) hr=%#x", hr)
	}
	if got := uiaNodePool.activeCount(); got != beforeDummy {
		uiaGetNotSupportedValueFn = prevNS
		t.Fatalf("uiaFillNotSupportedVariant did not release unk on failure: got=%d want=%d", got, beforeDummy)
	}
	uiaGetNotSupportedValueFn = func(out *uintptr) uint32 {
		*out = 0
		return 0
	}
	if hr := uiaFillNotSupportedVariant(&vOut); hr != uiaEFail {
		uiaGetNotSupportedValueFn = prevNS
		t.Fatalf("uiaFillNotSupportedVariant(ok+nil) hr=%#x", hr)
	}
	uiaGetNotSupportedValueFn = prevNS

	if _, hr := uiaAllocVectorSafeArray(uiaVariantTypeR8, -1, nil); hr != uiaEInvalidArg {
		t.Fatalf("uiaAllocVectorSafeArray(-1) hr=%#x, want E_INVALIDARG", hr)
	}
	prevSA := uiaSafeArrayCreateVectorFn
	uiaSafeArrayCreateVectorFn = func(uint16, int32, uint32) uintptr { return 0 }
	if _, hr := uiaAllocR8SafeArray([]float64{1, 2}); hr != uiaEOutOfMemory {
		uiaSafeArrayCreateVectorFn = prevSA
		t.Fatalf("uiaAllocR8SafeArray(OOM) hr=%#x", hr)
	}
	if _, hr := uiaAllocEmptySafeArray(uiaVariantTypeUnknown); hr != uiaEOutOfMemory {
		uiaSafeArrayCreateVectorFn = prevSA
		t.Fatalf("uiaAllocEmptySafeArray(OOM) hr=%#x", hr)
	}
	uiaSafeArrayCreateVectorFn = prevSA

	// Partial SAFEARRAY(VT_UNKNOWN) rollback: first range succeeds, second fails -> SafeArrayDestroy frees first.
	beforeRanges := uiaTextRangePool.activeCount()
	prevNewR := uiaNewTextRangeCOMFn
	seq := 0
	uiaNewTextRangeCOMFn = func(handler uiaTextRangeHandler) (uintptr, error) {
		seq++
		if seq == 2 {
			return 0, hresultError("oom", uiaEOutOfMemory)
		}
		return newUIATextRangeCOM(handler)
	}
	if _, hr := uiaAllocRangeSafeArray(nil, []uiaTextRangeState{{fieldRID: 1}, {fieldRID: 1}}); hr != uiaEOutOfMemory {
		uiaNewTextRangeCOMFn = prevNewR
		t.Fatalf("uiaAllocRangeSafeArray partial fail hr=%#x", hr)
	}
	uiaNewTextRangeCOMFn = prevNewR
	if afterRanges := uiaTextRangePool.activeCount(); afterRanges != beforeRanges {
		t.Fatalf("partial SAFEARRAY rollback leaked ranges: before=%d after=%d", beforeRanges, afterRanges)
	}
}

type stage3BNoTargetHandler struct {
	recorder
	text platform.AccessibleText
}

func (h *stage3BNoTargetHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if id == h.text.ID {
		return h.text, true
	}
	return platform.AccessibleText{}, false
}

func TestWin32UIAStage3BEdgeRegressions(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h := newStage3BTextHandler()
	h.focusID = "pw"
	pwText := "aé中!"
	h.docText = pwText
	h.textByID["pw"] = platform.AccessibleText{
		ID: "pw", Text: pwText, Anchor: 0, Caret: 1,
		Lines: []platform.TextLine{makeStage3BPlainLine(pwText, 10, 20, 40, 20, false)},
	}
	h.textByID["sc-ed"] = platform.AccessibleText{
		ID: "sc-ed", Text: "ScrollMe0123", Anchor: 0, Caret: 0,
		Lines: []platform.TextLine{makeStage3BPlainLine("ScrollMe0123", 40, 55, 120, 20, false)},
	}

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage3B Edge", Width: 640, Height: 480,
	}, h)
	installSkipDisconnectAllGuard(t, p)
	defer func() {
		stop()
		uiaDrainPools(t)
		uiaAssertPoolsEmpty(t)
	}()

	// 1. P1-4: Activated window with NO text fields must never mark dirty or post wmAmbiAX.
	b := w.ax.adapter.(*uiaBridge)
	w.hidden = false
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OnlyBtn", Actions: []string{"press"}, X: 10, Y: 10, W: 80, H: 30, Checked: -1},
		},
	})
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("plain WM_GETOBJECT: %v", err)
	}
	p.flushAccessibility()
	axPosts := 0
	p.postAX = func() bool {
		axPosts++
		return true
	}
	for i := range 5 {
		if b.Invalidate() || w.ax.updateNeeded {
			w.scheduleAccessibilityFlush()
			t.Fatalf("iter %d: plain-window unexpectedly requested flush (updateNeeded=%v)", i, w.ax.updateNeeded)
		}
		p.maybeScheduleAccessibilityFlush()
		if b.Pending() {
			t.Fatalf("iter %d: plain-window Pending() returned true", i)
		}
	}
	p.postAX = nil
	if axPosts != 0 {
		t.Fatalf("plain-window posted wmAmbiAX %d times, want 0", axPosts)
	}

	// 2. Focused password multibyte UTF-8 Select() + docHash TOCTOU + Scroller geometry round-trip.
	w.ime.focused = true
	w.syncAccessibilityFocus()
	buildEdgeRoot := func(focusID string, shiftX, shiftY float32) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "pw", Role: "textfield", Label: "Pass", Secure: true, Value: pwText,
					Actions: []string{"set_value", "focus"}, Focused: focusID == "pw",
					X: 10, Y: 20, W: 200, H: 30, Checked: -1,
				},
				{
					ID: "sc", Role: "scrollarea", Scroller: true,
					X: 20, Y: 40, W: 100, H: 30, ShiftX: shiftX, ShiftY: shiftY, Checked: -1,
					Children: []*platform.AXNode{
						{
							ID: "sc-ed", Role: "textfield", Label: "ScrollEdit", Value: "ScrollMe0123",
							Actions: []string{"set_value", "focus"}, Focused: focusID == "sc-ed",
							X: 40, Y: 55, W: 160, H: 30, Checked: -1,
						},
					},
				},
			},
		}
	}
	w.SetAccessibility(buildEdgeRoot("pw", -20, -15))
	p.flushAccessibility()
	pwBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "pw"}])
	if err != nil {
		t.Fatalf("ensureCOM(pw): %v", err)
	}
	var pwDoc uintptr
	if hr := uiaSlotCOM(pwBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&pwDoc))); hr != 0 || pwDoc == 0 {
		t.Fatalf("pw DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(pwDoc)
	// Select UTF-16 [1, 3] ("é中") in "aé中!" -> UTF-8 bytes [1, 6].
	var moved int32
	if hr := comObject(pwDoc).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointStart), uintptr(uiaTextUnitCharacter), 1, uintptr(unsafe.Pointer(&moved))); hr != 0 || moved != 1 {
		t.Fatalf("pw move start hr=%#x moved=%d", hr, moved)
	}
	if hr := comObject(pwDoc).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointEnd), uintptr(uiaTextUnitCharacter), ^uintptr(0), uintptr(unsafe.Pointer(&moved))); hr != 0 || moved != -1 {
		t.Fatalf("pw move end hr=%#x moved=%d", hr, moved)
	}
	h.selectCalls = nil
	if hr := comObject(pwDoc).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("pw Select([1,3]) hr=%#x", hr)
	}
	p.runPosted()
	if len(h.selectCalls) != 1 || h.selectCalls[0] != [2]int{1, 6} {
		t.Fatalf("pw multibyte SelectText = %v, want [[1 6]]", h.selectCalls)
	}
	// Same UTF-8 byte length (7 bytes), different content -> docHash TOCTOU rejects.
	h.selectCalls = nil
	if hr := comObject(pwDoc).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("pw Select(hash TOCTOU) hr=%#x", hr)
	}
	h.docText = "bè华?"
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("pw docHash TOCTOU did not drop SelectText: %v", h.selectCalls)
	}
	h.docText = pwText

	// 3. P1-1: Select() TextState() reentrancy (epoch bump -> re-plan, blur -> reject, retire -> L1).
	h.selectCalls = nil
	replanFired := false
	h.onTextState = func() {
		if !replanFired {
			replanFired = true
			b.Invalidate()
		}
	}
	if hr := comObject(pwDoc).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("Select(TextState replan ok) hr=%#x", hr)
	}
	h.onTextState = nil
	p.runPosted()
	if !replanFired || len(h.selectCalls) != 1 || h.selectCalls[0] != [2]int{1, 6} {
		t.Fatalf("Select replan ok fired=%v calls=%v", replanFired, h.selectCalls)
	}

	h.selectCalls = nil
	blurFired := false
	h.onTextState = func() {
		if !blurFired {
			blurFired = true
			b.SetFocused(false)
		}
	}
	if hr := comObject(pwDoc).call(uiaProvRangeSelect); hr != uiaEInvalidOperation {
		t.Fatalf("Select(TextState reentrant blur) hr=%#x, want UIA_E_INVALIDOPERATION", hr)
	}
	h.onTextState = nil
	b.SetFocused(true)
	p.runPosted()
	if !blurFired || len(h.selectCalls) != 0 {
		t.Fatalf("Select reentrant blur fired=%v calls=%v", blurFired, h.selectCalls)
	}

	// 4. Ancestor Scroller non-zero (ShiftX, ShiftY) clipping & RangeFromPoint round-trip.
	h.focusID = "sc-ed"
	w.SetAccessibility(buildEdgeRoot("sc-ed", -20, -15))
	p.flushAccessibility()
	scEdBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "sc-ed"}])
	if err != nil {
		t.Fatalf("ensureCOM(sc-ed): %v", err)
	}
	scEdText := uiaSlotCOM(scEdBase, uiaSlotTextProvider2)
	var scDoc uintptr
	if hr := scEdText.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&scDoc))); hr != 0 || scDoc == 0 {
		t.Fatalf("sc-ed DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(scDoc)
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	var scRectsSA uintptr
	if hr := comObject(scDoc).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&scRectsSA))); hr != 0 || scRectsSA == 0 {
		t.Fatalf("sc-ed GetBoundingRectangles hr=%#x", hr)
	}
	scVals, ok := readR8SafeArray(scRectsSA, true)
	// Line starts at content (40,55) width 120, height 20; shift (-20,-15) -> client (20,40,120,20),
	// clipped to scrollarea client rect (20,40,100,30) -> (20,40,100,20).
	if !ok || len(scVals) != 4 || scVals[0] != float64(origin.x)+20 || scVals[1] != float64(origin.y)+40 || scVals[2] != 100 || scVals[3] != 20 {
		t.Fatalf("sc-ed clipped rects = %v (ok=%v), origin=(%d,%d)", scVals, ok, origin.x, origin.y)
	}
	var scPtR uintptr
	// Screen x = origin.x + 45 -> client x = 45 -> content x = 65 -> cluster 2 ('r').
	if hr := stage3BCallProviderRangeFromPoint(scEdText, float64(origin.x)+45, float64(origin.y)+50, &scPtR); hr != 0 || scPtR == 0 {
		t.Fatalf("sc-ed RangeFromPoint hr=%#x r=%#x", hr, scPtR)
	}
	if hr := comObject(scPtR).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitCharacter)); hr != 0 {
		uiaRangeReleaseBase(scPtR)
		t.Fatalf("sc-ed Expand(Char) hr=%#x", hr)
	}
	if got := stage3BGetRangeText(t, scPtR, -1); got != "r" {
		uiaRangeReleaseBase(scPtR)
		t.Fatalf("sc-ed RangeFromPoint->Char = %q, want r", got)
	}
	uiaRangeReleaseBase(scPtR)

	// Shift change triggers SyncGeom update inside applyStagedRoot.
	w.SetAccessibility(buildEdgeRoot("sc-ed", -10, -15))
	p.flushAccessibility()
	if hr := comObject(scDoc).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&scRectsSA))); hr != 0 || scRectsSA == 0 {
		t.Fatalf("sc-ed shifted GetBoundingRectangles hr=%#x", hr)
	}
	scVals, ok = readR8SafeArray(scRectsSA, true)
	// Scrollarea client rect stays (20,40,100,30); shift (-10,-15) -> line client x=30..150, clipped to 30..120 (w=90).
	if !ok || len(scVals) != 4 || scVals[0] != float64(origin.x)+30 || scVals[1] != float64(origin.y)+40 || scVals[2] != 90 || scVals[3] != 20 {
		t.Fatalf("sc-ed shifted clipped rects = %v (ok=%v), origin=(%d,%d)", scVals, ok, origin.x, origin.y)
	}

	// Reentrant retirement inside TextState() returns UIA_E_ELEMENTNOTAVAILABLE.
	pwRID := b.tree.nodes[uiaNodeKey{id: "pw"}].runtimeID
	retireFired := false
	h.focusID = "pw"
	h.onTextState = func() {
		if !retireFired {
			retireFired = true
			b.retireTextField(pwRID)
		}
	}
	w.SetAccessibility(buildEdgeRoot("pw", -10, -15))
	p.flushAccessibility()
	if hr := comObject(pwDoc).call(uiaProvRangeSelect); hr != hrUIAElementNotAvailable {
		h.onTextState = nil
		t.Fatalf("Select(TextState reentrant retire) hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	h.onTextState = nil
	if !retireFired {
		t.Fatal("expected reentrant retire hook to fire")
	}

	// 5. P1-1: Missing AXTextTargetHandler synchronously rejects Select() with UIA_E_INVALIDOPERATION.
	noTH := &stage3BNoTargetHandler{
		text: platform.AccessibleText{
			ID: "nt-ed", Text: "NoTarget", Anchor: 0, Caret: 2,
			Lines: []platform.TextLine{makeStage3BPlainLine("NoTarget", 10, 10, 80, 20, false)},
		},
	}
	wNTraw, err := p.NewWindow(platform.WindowOptions{Title: "Stage3B NoTarget", Width: 300, Height: 200, Hidden: true}, noTH)
	if err != nil {
		t.Fatalf("NewWindow(noTarget): %v", err)
	}
	wNT := wNTraw.(*window)
	defer func() {
		if !wNT.closed {
			wNT.Close()
		}
		p.flushPendingDestroys()
	}()
	wNT.ime.focused = true
	wNT.syncAccessibilityFocus()
	wNT.SetAccessibility(&platform.AXNode{
		ID: "nt-win", Role: "window", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "nt-ed", Role: "textfield", Value: "NoTarget", Actions: []string{"set_value", "focus"}, Focused: true, X: 10, Y: 10, W: 100, H: 24, Checked: -1},
		},
	})
	if err := triggerRealWMGetObject(wNT.hwnd); err != nil {
		t.Fatalf("wNT WM_GETOBJECT: %v", err)
	}
	p.flushAccessibility()
	bNT := wNT.ax.adapter.(*uiaBridge)
	ntBase, err := bNT.ensureCOM(bNT.tree.nodes[uiaNodeKey{id: "nt-ed"}])
	if err != nil {
		t.Fatalf("wNT ensureCOM: %v", err)
	}
	var ntDoc uintptr
	if hr := uiaSlotCOM(ntBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&ntDoc))); hr != 0 || ntDoc == 0 {
		t.Fatalf("nt-ed DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(ntDoc)
	if hr := comObject(ntDoc).call(uiaProvRangeSelect); hr != uiaEInvalidOperation {
		t.Fatalf("Select(no AXTextTargetHandler) hr=%#x, want UIA_E_INVALIDOPERATION", hr)
	}
}

type stage3BNoUnfocHandler struct {
	recorder
	textByID map[string]platform.AccessibleText
	focusID  string
	docText  string
}

func (h *stage3BNoUnfocHandler) TextLines(id string) (platform.AccessibleText, bool) {
	at, ok := h.textByID[id]
	return at, ok
}

func (h *stage3BNoUnfocHandler) AXTextTarget(id string) bool {
	return id == h.focusID
}

func (h *stage3BNoUnfocHandler) TextInputFocused(id string) bool {
	return id == h.focusID
}

func (h *stage3BNoUnfocHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{Text: h.docText, MarkStart: -1, MarkEnd: -1}, true
}

func (h *stage3BNoUnfocHandler) SelectText(int, int) {}

func TestWin32UIAStage3BR2Regressions(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h := newStage3BTextHandler()
	h.unfocusedByID["pw"] = platform.UnfocusedText{MaskedLength: 6}
	srcV1 := &platform.TextLineSource{
		Count: 1,
		At:    func(int) platform.TextLine { return makeStage3BPlainLine("Static", 10, 70, 60, 20, false) },
	}
	srcV2 := &platform.TextLineSource{
		Count: 1,
		At:    func(int) platform.TextLine { return makeStage3BPlainLine("Static", 10, 90, 60, 20, false) },
	}
	h.unfocusedByID["plain"] = platform.UnfocusedText{Text: "Static", Source: srcV1}
	h.textByID["foc-pw"] = platform.AccessibleText{
		ID: "foc-pw", Text: "secret", Anchor: 0, Caret: 2,
		Lines: []platform.TextLine{makeStage3BPlainLine("secret", 10, 110, 60, 20, false)},
	}
	h.textByID["replan-ed"] = platform.AccessibleText{
		ID: "replan-ed", Text: "aX中!", Anchor: 0, Caret: 1,
		Lines: []platform.TextLine{makeStage3BPlainLine("aX中!", 10, 150, 40, 20, false)},
	}
	h.docText = "aX中!"

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage3B R2", Width: 640, Height: 480,
	}, h)
	installSkipDisconnectAllGuard(t, p)
	defer func() {
		stop()
		uiaDrainPools(t)
		uiaAssertPoolsEmpty(t)
	}()

	w.hidden = false
	w.ime.focused = true
	w.syncAccessibilityFocus()

	buildRoot := func(focusID string, replanDisabled bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "Btn", Actions: []string{"press", "focus"}, Focused: focusID == "btn", X: 10, Y: 10, W: 80, H: 24, Checked: -1},
				{ID: "pw", Role: "textfield", Label: "UnfocPW", Secure: true, Value: "ignored", Actions: []string{"set_value", "focus"}, Focused: focusID == "pw", X: 10, Y: 40, W: 200, H: 24, Checked: -1},
				{ID: "plain", Role: "textfield", Label: "UnfocPlain", Value: "Static", Actions: []string{"set_value", "focus"}, Focused: focusID == "plain", X: 10, Y: 70, W: 200, H: 45, Checked: -1},
				{ID: "foc-pw", Role: "textfield", Label: "FocPW", Secure: true, Value: "ignored", Actions: []string{"set_value", "focus"}, Focused: focusID == "foc-pw", X: 10, Y: 110, W: 200, H: 24, Checked: -1},
				{ID: "replan-ed", Role: "textfield", Label: "Replan", Value: "aX中!", Disabled: replanDisabled, Actions: []string{"set_value", "focus"}, Focused: focusID == "replan-ed", X: 10, Y: 150, W: 200, H: 24, Checked: -1},
			},
		}
	}
	w.SetAccessibility(buildRoot("btn", false))
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("WM_GETOBJECT: %v", err)
	}
	p.flushAccessibility()
	b := w.ax.adapter.(*uiaBridge)

	docTextOf := func(br *uiaBridge, id string) string {
		t.Helper()
		base, err := br.ensureCOM(br.tree.nodes[uiaNodeKey{id: id}])
		if err != nil {
			t.Fatalf("ensureCOM(%s): %v", id, err)
		}
		var r uintptr
		if hr := uiaSlotCOM(base, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&r))); hr != 0 || r == 0 {
			t.Fatalf("%s DocumentRange hr=%#x", id, hr)
		}
		defer uiaRangeReleaseBase(r)
		return stage3BGetRangeText(t, r, -1)
	}
	hasEvent := func(br *uiaBridge, id string, evID int32) bool {
		for _, ev := range br.eventQueue {
			if ev.eventID == evID && ev.sender != nil && ev.sender.key.id == id {
				return true
			}
		}
		return false
	}

	// 1a. Unfocused Secure MaskedLength 6 -> 9 -> 0 on SetAccessibility must re-query and emit 20015.
	if got := docTextOf(b, "pw"); got != strings.Repeat(uiaPasswordBullet, 6) {
		t.Fatalf("initial unfocused pw = %q, want 6 bullets", got)
	}
	for _, wantLen := range []int{9, 0} {
		h.unfocusedByID["pw"] = platform.UnfocusedText{MaskedLength: wantLen}
		h.unfocCalls = nil
		b.eventQueue = nil
		w.SetAccessibility(buildRoot("btn", false))
		w.syncAccessKitStagedState()
		b.Update()
		if !slices.Contains(h.unfocCalls, "pw") {
			t.Fatalf("MaskedLength->%d did not query UnfocusedTextLines(pw): %v", wantLen, h.unfocCalls)
		}
		if !hasEvent(b, "pw", uiaEventIDTextChanged) {
			t.Fatalf("MaskedLength->%d did not emit TextChanged(20015): %+v", wantLen, b.eventQueue)
		}
		if got := docTextOf(b, "pw"); got != strings.Repeat(uiaPasswordBullet, wantLen) {
			t.Fatalf("MaskedLength->%d GetText = %q, want %d bullets", wantLen, got, wantLen)
		}
		w.flushUIAEvents(b)
	}

	// 1b. Unfocused plain field with unchanged AXNode.Value/bounds and changed line geometry Source.
	h.unfocusedByID["plain"] = platform.UnfocusedText{Text: "Static", Source: srcV2}
	h.unfocCalls = nil
	w.SetAccessibility(buildRoot("btn", false))
	p.flushAccessibility()
	if !slices.Contains(h.unfocCalls, "plain") {
		t.Fatalf("line-geom change did not query UnfocusedTextLines(plain): %v", h.unfocCalls)
	}
	plainBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "plain"}])
	if err != nil {
		t.Fatalf("ensureCOM(plain): %v", err)
	}
	var plainDoc, plainRectsSA uintptr
	if hr := uiaSlotCOM(plainBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&plainDoc))); hr != 0 || plainDoc == 0 {
		t.Fatalf("plain DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(plainDoc)
	if hr := comObject(plainDoc).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&plainRectsSA))); hr != 0 || plainRectsSA == 0 {
		t.Fatalf("plain GetBoundingRectangles hr=%#x", hr)
	}
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	if vals, ok := readR8SafeArray(plainRectsSA, true); !ok || len(vals) != 4 || vals[1] != float64(origin.y)+90 {
		t.Fatalf("plain updated rect = %v (ok=%v), want top=%d", vals, ok, origin.y+90)
	}

	// 1c. Focused Secure field updated via SetAccessibility without Invalidate().
	h.focusID = "foc-pw"
	w.SetAccessibility(buildRoot("foc-pw", false))
	p.flushAccessibility()
	if got := docTextOf(b, "foc-pw"); got != strings.Repeat(uiaPasswordBullet, 6) {
		t.Fatalf("initial focused pw = %q, want 6 bullets", got)
	}
	h.textCalls = nil
	h.textByID["foc-pw"] = platform.AccessibleText{
		ID: "foc-pw", Text: "longer-pw", Anchor: 0, Caret: 3,
		Lines: []platform.TextLine{makeStage3BPlainLine("longer-pw", 10, 110, 90, 20, false)},
	}
	w.SetAccessibility(buildRoot("foc-pw", false))
	p.flushAccessibility()
	if !slices.Contains(h.textCalls, "foc-pw") {
		t.Fatalf("SetAccessibility without Invalidate did not query focused foc-pw: %v", h.textCalls)
	}
	if got := docTextOf(b, "foc-pw"); got != strings.Repeat(uiaPasswordBullet, 9) {
		t.Fatalf("updated focused pw = %q, want 9 bullets", got)
	}

	// 2. selectRange() reentrancy: real PlanSelect replan with doc replacement + uiBusy check,
	// then L3 (ELEMENTNOTENABLED) beating composing (INVALIDOPERATION).
	h.focusID = "replan-ed"
	w.SetAccessibility(buildRoot("replan-ed", false))
	p.flushAccessibility()
	replanBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "replan-ed"}])
	if err != nil {
		t.Fatalf("ensureCOM(replan-ed): %v", err)
	}
	var replanR uintptr
	if hr := uiaSlotCOM(replanBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&replanR))); hr != 0 || replanR == 0 {
		t.Fatalf("replan-ed DocumentRange hr=%#x", hr)
	}
	defer uiaRangeReleaseBase(replanR)
	var moved int32
	if hr := comObject(replanR).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointStart), uintptr(uiaTextUnitCharacter), 1, uintptr(unsafe.Pointer(&moved))); hr != 0 || moved != 1 {
		t.Fatalf("replan move start hr=%#x moved=%d", hr, moved)
	}
	if hr := comObject(replanR).call(uiaProvRangeMoveEndUnit, uintptr(uiaTextEndpointEnd), uintptr(uiaTextUnitCharacter), ^uintptr(0), uintptr(unsafe.Pointer(&moved))); hr != 0 || moved != -1 {
		t.Fatalf("replan move end hr=%#x moved=%d", hr, moved)
	}

	replanRID := b.tree.nodes[uiaNodeKey{id: "replan-ed"}].runtimeID
	h.selectCalls = nil
	h.textCalls = nil
	replanFired := false
	busyInCallback := false
	h.onTextState = func() {
		if replanFired {
			return
		}
		replanFired = true
		busyInCallback = p.uiBusy > 0
		// Verify flushAccessibility cannot reenter while uiBusy > 0.
		b.markFocusedTextDirty()
		w.ax.updateNeeded = true
		p.flushAccessibility()
		if len(h.textCalls) != 0 {
			t.Errorf("flushAccessibility reentered during TextState callback: %v", h.textCalls)
		}
		// Replace "aX中!" (UTF-16 [1,3] = bytes [1,5]) with "aé中!" (UTF-16 [1,3] = bytes [1,6])
		// so the pre-callback plan's docHash and byte range are both stale.
		h.docText = "aé中!"
		newAt := platform.AccessibleText{
			ID: "replan-ed", Text: "aé中!", Anchor: 0, Caret: 1,
			Lines: []platform.TextLine{makeStage3BPlainLine("aé中!", 10, 150, 40, 20, false)},
		}
		h.textByID["replan-ed"] = newAt
		b.text.store.SyncFocused(replanRID, newAt, b.textFieldMeta(b.tree.nodes[uiaNodeKey{id: "replan-ed"}]))
		b.markFocusedTextDirty()
	}
	if hr := comObject(replanR).call(uiaProvRangeSelect); hr != 0 {
		h.onTextState = nil
		t.Fatalf("Select(replan doc replacement) hr=%#x", hr)
	}
	h.onTextState = nil
	if !replanFired || !busyInCallback || p.uiBusy != 0 {
		t.Fatalf("replan uiBusy invariant failed: fired=%v busyInCb=%v uiBusyAfter=%d", replanFired, busyInCallback, p.uiBusy)
	}
	p.runPosted()
	if len(h.selectCalls) != 1 || h.selectCalls[0] != [2]int{1, 6} {
		t.Fatalf("replan SelectText = %v, want [[1 6]] (new multibyte doc)", h.selectCalls)
	}

	// Reentrant disable + composing must return L3 UIA_E_ELEMENTNOTENABLED before L4 composing.
	h.selectCalls = nil
	disFired := false
	h.onTextState = func() {
		if disFired {
			return
		}
		disFired = true
		h.composing = true
		disRoot := buildRoot("replan-ed", true)
		b.setRootWithSeq(disRoot, b.stagedSeq+1)
		b.applyStagedRoot(false, false)
	}
	if hr := comObject(replanR).call(uiaProvRangeSelect); hr != hrUIAElementNotEnabled {
		h.onTextState = nil
		h.composing = false
		t.Fatalf("Select(reentrant disable+composing) hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	h.onTextState = nil
	h.composing = false
	if !disFired || p.uiBusy != 0 {
		t.Fatalf("disable+composing fired=%v uiBusyAfter=%d", disFired, p.uiBusy)
	}
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("disable+composing unexpectedly invoked SelectText: %v", h.selectCalls)
	}

	// 3. Secondary window without UnfocusedTextLinesHandler:
	//    - Secure transition preserves pendingDelta (20015 + 20014) without dropping events;
	//    - ValueText static fallback takes precedence over Value and emits 20015 on change;
	//    - SupportedTextSelection returns ELEMENTNOTAVAILABLE when handle is retired.
	secH := &stage3BNoUnfocHandler{
		textByID: map[string]platform.AccessibleText{
			"sec-ed": {
				ID: "sec-ed", Text: "secret", Anchor: 0, Caret: 5,
				Lines: []platform.TextLine{makeStage3BPlainLine("secret", 10, 10, 60, 20, false)},
			},
		},
		focusID: "sec-ed",
		docText: "secret",
	}
	wSecRaw, err := p.NewWindow(platform.WindowOptions{Title: "Stage3B SecR2", Width: 320, Height: 240, Hidden: true}, secH)
	if err != nil {
		t.Fatalf("NewWindow(wSec): %v", err)
	}
	wSec := wSecRaw.(*window)
	defer func() {
		if !wSec.closed {
			wSec.Close()
		}
		p.flushPendingDestroys()
	}()
	wSec.ime.focused = true
	wSec.syncAccessibilityFocus()
	buildSecRoot := func(sec bool, focusID, valueText string) *platform.AXNode {
		return &platform.AXNode{
			ID: "s-win", Role: "window", W: 320, H: 240, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "s-btn", Role: "button", Label: "Btn", Actions: []string{"press", "focus"}, Focused: focusID == "s-btn", X: 10, Y: 50, W: 80, H: 24, Checked: -1},
				{ID: "sec-ed", Role: "textfield", Label: "SecEd", Secure: sec, Value: "secret", Actions: []string{"set_value", "focus"}, Focused: focusID == "sec-ed", X: 10, Y: 10, W: 140, H: 24, Checked: -1},
				{ID: "cb-vt", Role: "combobox", Label: "Date", Editable: true, Value: "2026-12-29", ValueText: valueText, Actions: []string{"set_value", "focus"}, Focused: focusID == "cb-vt", X: 10, Y: 90, W: 160, H: 24, Checked: -1},
			},
		}
	}
	wSec.SetAccessibility(buildSecRoot(false, "sec-ed", "2026年12月29日"))
	if err := triggerRealWMGetObject(wSec.hwnd); err != nil {
		t.Fatalf("wSec WM_GETOBJECT: %v", err)
	}
	p.flushAccessibility()
	bSec := wSec.ax.adapter.(*uiaBridge)

	// 3a. ValueText static fallback precedence and update event.
	if got := docTextOf(bSec, "cb-vt"); got != "2026年12月29日" {
		t.Fatalf("cb-vt ValueText fallback = %q, want 2026年12月29日", got)
	}
	bSec.eventQueue = nil
	wSec.SetAccessibility(buildSecRoot(false, "sec-ed", "2026年12月30日"))
	wSec.syncAccessKitStagedState()
	bSec.Update()
	if got := docTextOf(bSec, "cb-vt"); got != "2026年12月30日" {
		t.Fatalf("cb-vt updated ValueText = %q, want 2026年12月30日", got)
	}
	if !hasEvent(bSec, "cb-vt", uiaEventIDTextChanged) {
		t.Fatalf("cb-vt ValueText change did not emit TextChanged(20015): %+v", bSec.eventQueue)
	}
	wSec.flushUIAEvents(bSec)

	// 3b. Enriched non-Secure field with selection -> Secure:true without UnfocusedTextLinesHandler.
	secH.focusID = "s-btn"
	bSec.eventQueue = nil
	wSec.SetAccessibility(buildSecRoot(true, "s-btn", "2026年12月30日"))
	wSec.syncAccessKitStagedState()
	bSec.Update()
	secRec := bSec.tree.nodes[uiaNodeKey{id: "sec-ed"}]
	if st, ok := bSec.text.store.Field(secRec.runtimeID); !ok || !st.snap.secure || st.snap.text != "" {
		t.Fatalf("sec-ed Secure transition leaked plaintext: ok=%v snap=%+v", ok, st.snap)
	}
	if !hasEvent(bSec, "sec-ed", uiaEventIDTextChanged) {
		t.Fatalf("Secure transition dropped TextChanged(20015): %+v", bSec.eventQueue)
	}
	if !hasEvent(bSec, "sec-ed", uiaEventIDTextSelectionChanged) {
		t.Fatalf("Secure transition dropped TextSelectionChanged(20014): %+v", bSec.eventQueue)
	}
	if pd := bSec.text.handles[secRec.runtimeID].pendingDelta; pd != (uiaTextSyncDelta{}) {
		t.Fatalf("Secure transition did not clear pendingDelta: %+v", pd)
	}
	wSec.flushUIAEvents(bSec)

	// 3c. SupportedTextSelection returns ELEMENTNOTAVAILABLE when handle is retired while rec is live.
	vtRec := bSec.tree.nodes[uiaNodeKey{id: "cb-vt"}]
	vtBase, err := bSec.ensureCOM(vtRec)
	if err != nil {
		t.Fatalf("ensureCOM(cb-vt): %v", err)
	}
	bSec.retireTextField(vtRec.runtimeID)
	var supSel int32 = 9
	if hr := uiaSlotCOM(vtBase, uiaSlotTextProvider2).call(uiaProvTextSupportedSel, uintptr(unsafe.Pointer(&supSel))); hr != hrUIAElementNotAvailable || supSel != 0 {
		t.Fatalf("SupportedTextSelection(retired handle) hr=%#x val=%d, want ELEMENTNOTAVAILABLE/0", hr, supSel)
	}
}
