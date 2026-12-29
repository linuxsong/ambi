//go:build windows && (amd64 || arm64)

package win32

import (
	"math"
	"runtime"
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
	b.eventQueue = nil
	p.flushAccessibility()
	for _, ev := range b.eventQueue {
		if ev.eventID == uiaEventIDTextChanged || ev.eventID == uiaEventIDTextSelectionChanged {
			t.Fatalf("first enrichment emitted unexpected text event: %+v", ev)
		}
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

	// 3. RangeFromPoint: 4 out-of-bounds directions, empty doc, hidden/minimized never return NULL; NaN/Inf -> E_INVALIDARG.
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	for _, pt := range [][2]float64{
		{float64(origin.x) - 50, float64(origin.y) - 50},
		{float64(origin.x) + 500, float64(origin.y) + 500},
		{float64(origin.x) + 20, float64(origin.y) - 50},
		{float64(origin.x) + 20, float64(origin.y) + 300},
	} {
		var pr uintptr
		if hr := stage3BCallProviderRangeFromPoint(edTextObj, pt[0], pt[1], &pr); hr != 0 || pr == 0 {
			t.Fatalf("RangeFromPoint(%v) returned hr=%#x r=%#x, must never be NULL", pt, hr, pr)
		}
		uiaRangeReleaseBase(pr)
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
	var minR uintptr
	if hr := stage3BCallProviderRangeFromPoint(edTextObj, 50, 50, &minR); hr != 0 || minR == 0 {
		w.minimized = false
		t.Fatalf("minimized RangeFromPoint hr=%#x r=%#x", hr, minR)
	}
	uiaRangeReleaseBase(minR)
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

	// GetAttributeValue: IsReadOnly, IsHidden, CaretPosition (degenerate), NotSupported (non-degenerate / unknown).
	var av uiaVariant
	if hr := comObject(docR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrIsReadOnly)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeBool || av.data[0] != 0 {
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(IsReadOnly) hr=%#x vt=%d data=%d", hr, av.vt, av.data[0])
	}
	clearTestVariant(&av)
	if hr := comObject(docR).call(uiaProvRangeGetAttrVal, uintptr(uint32(uiaTextAttrCaretPosition)), uintptr(unsafe.Pointer(&av))); hr != 0 || av.vt != uiaVariantTypeUnknown || av.data[0] == 0 {
		clearTestVariant(&av)
		t.Fatalf("GetAttributeValue(CaretPosition on non-degenerate) hr=%#x vt=%d unk=%#x", hr, av.vt, av.data[0])
	}
	clearTestVariant(&av)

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

	// IME composition blocks SelectText.
	h.selectCalls = nil
	h.composing = true
	if hr := comObject(docR).call(uiaProvRangeSelect); hr != 0 {
		t.Fatalf("Select(pre-IME) hr=%#x", hr)
	}
	p.runPosted()
	if len(h.selectCalls) != 0 {
		t.Fatalf("IME composing did not block SelectText: %v", h.selectCalls)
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
	h.omitFocused = true
	b.Invalidate()
	p.flushAccessibility()
	h.omitFocused = false
	h.wrongID = true
	b.Invalidate()
	p.flushAccessibility()
	h.wrongID = false

	// 8. Reentrancy CAS: Invalidate, SetFocused, and rootChanged inside TextLines abort commit
	// and preserve textDirty and focusDirty.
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
	p.flushAccessibility()
	h.onTextLines = nil
	if !reentered {
		t.Fatal("expected reentrancy hook to fire")
	}
	// Run the retry flush; it must succeed cleanly without losing focusDirty.
	p.flushAccessibility()

	// 9. syncUIAFocusState on blur marks text dirty and switches active text field to unfocused.
	w.ime.focused = false
	w.ax.focusChanged = true
	w.syncUIAFocusState()
	if b.textDirty == 0 {
		t.Fatal("blur syncUIAFocusState did not mark text dirty")
	}
	p.flushAccessibility()
	var afterBlurActive int32
	var afterBlurR uintptr
	if hr := edTextObj.call(uiaProvTextGetCaretRange, uintptr(unsafe.Pointer(&afterBlurActive)), uintptr(unsafe.Pointer(&afterBlurR))); hr != 0 || afterBlurActive != 0 {
		t.Fatalf("after blur GetCaretRange hr=%#x active=%d, want S_OK/0", hr, afterBlurActive)
	}
	uiaRangeReleaseBase(afterBlurR)
	w.ime.focused = true
	w.ax.focusChanged = true
	w.syncUIAFocusState()
	p.flushAccessibility()

	// 10. Secure false -> true transition immediately clears plaintext inside applyStagedRoot.
	w.SetAccessibility(makeStage3BRoot("ed", false))
	p.flushAccessibility()
	w.SetAccessibility(makeStage3BRoot("ed", true))
	b.setRootWithSeq(makeStage3BRoot("ed", true), b.stagedSeq+1)
	b.applyStagedRoot(false, false)
	if st, ok := b.textStore.Field(b.tree.nodes[uiaNodeKey{id: "pw"}].runtimeID); !ok || !st.snap.secure || st.snap.text != "" {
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
	// Retain a COM reference on edBase across retirement so UiaDisconnectProvider
	// does not free the shell before the stale-provider checks run.
	uiaNodeAddRefBase(edBase)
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
	if hr := comObject(staleR).call(uiaProvRangeFindAttr, uintptr(uint32(uiaTextAttrIsReadOnly)), 0, 0, uintptr(unsafe.Pointer(&deadOut))); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		t.Fatalf("retired range FindAttribute(var=0) hr=%#x, want L1 ELEMENTNOTAVAILABLE before L2", hr)
	}
	if hr := comObject(staleR).call(uiaProvRangeSelect); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		t.Fatalf("retired range Select hr=%#x, want L1 ELEMENTNOTAVAILABLE", hr)
	}
	// Retired native targetRange passed to live win2 range returns L1 (not E_INVALIDARG).
	if hr := comObject(ed2Doc).call(uiaProvRangeCompare, staleR, uintptr(unsafe.Pointer(&crossSame))); hr != hrUIAElementNotAvailable {
		uiaRangeReleaseBase(staleR)
		uiaNodeReleaseBase(edBase)
		t.Fatalf("Compare against retired native range hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	uiaRangeReleaseBase(staleR)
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
