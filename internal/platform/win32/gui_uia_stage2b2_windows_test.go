//go:build windows && (amd64 || arm64)

package win32

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	win32UIANativeStage2B2MatrixClientEnv = "AMBI_WIN32_UIA_STAGE2B2_MATRIX_CLIENT"
	win32UIANativeStage2B2ChildClientEnv  = "AMBI_WIN32_UIA_STAGE2B2_CHILD_CLIENT"

	uiaVtblRawViewWalker = 16
)

type stage2B2MatrixFixture struct {
	HWND uintptr `json:"hwnd"`
}

type stage2B2ChildFixture struct {
	HWND   uintptr `json:"hwnd"`
	Child1 uintptr `json:"child1"`
	Child2 uintptr `json:"child2"`
}

type stage2B2WalkNode struct {
	AutoID      string
	Name        string
	ControlType int32
	NativeHWND  int32
}

func uiaSlotCOM(base uintptr, slot int) comObject {
	return comObject(base + uintptr(slot)*unsafe.Sizeof(uintptr(0)))
}

func uiaCallElemFromPtDirect(rootBase uintptr, x, y float64, out *uintptr) uint32 {
	obj := uiaSlotCOM(rootBase, uiaSlotFragmentRoot)
	vtable := *(*uintptr)(addrPointer(uintptr(obj)))
	fnAddr := *(*uintptr)(addrPointer(vtable + 3*unsafe.Sizeof(uintptr(0))))
	var fn func(uintptr, float64, float64, *uintptr) uint32
	purego.RegisterFunc(&fn, fnAddr)
	return fn(uintptr(obj), x, y, out)
}

func uiaCallRangeSetFloatDirect(nodeBase uintptr, val float64) uint32 {
	obj := uiaSlotCOM(nodeBase, uiaSlotRangeValue)
	vtable := *(*uintptr)(addrPointer(uintptr(obj)))
	fnAddr := *(*uintptr)(addrPointer(vtable + 3*unsafe.Sizeof(uintptr(0))))
	var fn func(uintptr, float64) uint32
	purego.RegisterFunc(&fn, fnAddr)
	return fn(uintptr(obj), val)
}

func stage2B2WalkWithWalker(walker comObject, root comObject) []stage2B2WalkNode {
	const maxDepth = 24
	var owned []comObject
	defer func() {
		for _, o := range owned {
			o.release()
		}
	}()
	var out []stage2B2WalkNode
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || depth > maxDepth {
			return
		}
		hwnd, _ := getElemPropI4(el, uiaPropNativeWindowHandle)
		ct, _ := getElemPropI4(el, uiaPropControlType)
		out = append(out, stage2B2WalkNode{
			AutoID:      getElemPropString(el, uiaPropAutomationID),
			Name:        getElemPropString(el, uiaPropName),
			ControlType: ct,
			NativeHWND:  hwnd,
		})
		var child comObject
		if failed(walker.call(uiaWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			owned = append(owned, child)
			visit(child, depth+1)
			var next comObject
			if failed(walker.call(uiaWalkerNextSibling, uintptr(child), uintptr(unsafe.Pointer(&next)))) {
				break
			}
			child = next
		}
	}
	visit(root, 0)
	return out
}

func stage2B2GetRawWalker(t *testing.T, client *uiaClient) comObject {
	t.Helper()
	var rawWalker comObject
	if hr := client.auto.call(uiaVtblRawViewWalker, uintptr(unsafe.Pointer(&rawWalker))); failed(hr) || rawWalker == 0 {
		t.Fatalf("get_RawViewWalker hr=%#x", hr)
	}
	return rawWalker
}

func stage2B2CountHWND(nodes []stage2B2WalkNode, target uintptr) int {
	want := int32(target)
	n := 0
	for _, node := range nodes {
		if node.NativeHWND == want {
			n++
		}
	}
	return n
}

func stage2B2HasAutoID(nodes []stage2B2WalkNode, id string) bool {
	for _, node := range nodes {
		if node.AutoID == id {
			return true
		}
	}
	return false
}

type stage2B2ValueHandler struct {
	recorder
	composing  bool
	onTextRead func()
	setCalls   []string
}

func (h *stage2B2ValueHandler) TextState() (platform.TextState, bool) {
	if h.onTextRead != nil {
		h.onTextRead()
	}
	if h.composing {
		return platform.TextState{MarkStart: 0, MarkEnd: 2}, true
	}
	return platform.TextState{MarkStart: -1, MarkEnd: -1}, true
}

func (h *stage2B2ValueHandler) AXSetValue(id, value string) {
	h.setCalls = append(h.setCalls, id+"="+value)
}

func buildStage2B2MatrixTree() *platform.AXNode {
	expFalse, expTrue := false, true
	minV, maxV := 0.0, 100.0
	rc, cc := 3, 2
	r0, r1 := 0, 1
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage2B2Matrix", W: 640, H: 480, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "inv-ok", Role: "button", Label: "OkBtn", Actions: []string{"press", "focus"}, X: 280, Y: 10, W: 80, H: 24, Checked: -1},
			{ID: "tog-ok", Role: "checkbox", Label: "OkCB", Checked: 0, Actions: []string{"toggle"}, X: 280, Y: 40, W: 80, H: 24},
			{ID: "ec-ok", Role: "treeitem", Label: "OkTI", Expanded: &expFalse, Actions: []string{"expand", "collapse"}, X: 280, Y: 170, W: 80, H: 22, Checked: -1},
			{ID: "inv-dis", Role: "button", Label: "DisBtn", Disabled: true, Actions: []string{"press"}, X: 10, Y: 10, W: 80, H: 24, Checked: -1},
			{ID: "inv-busy", Role: "button", Label: "BusyBtn", Busy: true, Actions: []string{"press"}, X: 100, Y: 10, W: 80, H: 24, Checked: -1},
			{ID: "inv-noact", Role: "button", Label: "NoActBtn", X: 190, Y: 10, W: 80, H: 24, Checked: -1},
			{ID: "tog-dis", Role: "checkbox", Label: "DisCB", Disabled: true, Checked: 0, Actions: []string{"toggle"}, X: 10, Y: 40, W: 80, H: 24},
			{ID: "tog-ro", Role: "checkbox", Label: "ROCB", ReadOnly: true, Checked: 0, Actions: []string{"toggle"}, X: 100, Y: 40, W: 80, H: 24},
			{ID: "tog-noact", Role: "checkbox", Label: "NoActCB", Checked: 0, X: 190, Y: 40, W: 80, H: 24},
			{ID: "lb-single", Role: "listbox", Label: "Single", X: 10, Y: 70, W: 160, H: 80, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "opt-sel", Role: "option", Label: "Sel", Selected: true, X: 10, Y: 70, W: 140, H: 22, Checked: -1},
					{ID: "opt-unsel", Role: "option", Label: "Unsel", Actions: []string{"select"}, X: 10, Y: 94, W: 140, H: 22, Checked: -1},
					{ID: "opt-dis", Role: "option", Label: "DisOpt", Disabled: true, Selected: true, Actions: []string{"select", "deselect"}, X: 10, Y: 118, W: 140, H: 22, Checked: -1},
					{ID: "opt-noact", Role: "option", Label: "NoActOpt", X: 10, Y: 140, W: 140, H: 22, Checked: -1},
				},
			},
			{
				ID: "lb-multi", Role: "listbox", Label: "Multi", Multiselectable: true, X: 300, Y: 70, W: 140, H: 60, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "mopt-unsel", Role: "option", Label: "MU", Actions: []string{"select"}, X: 300, Y: 70, W: 120, H: 22, Checked: -1},
					{ID: "mopt-sel", Role: "option", Label: "MS", Selected: true, Actions: []string{"deselect"}, X: 300, Y: 94, W: 120, H: 22, Checked: -1},
				},
			},
			{
				ID: "rg", Role: "radiogroup", X: 180, Y: 70, W: 100, H: 50, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "rad-unsel", Role: "radio", Label: "R", Checked: 0, Actions: []string{"select", "deselect"}, X: 180, Y: 70, W: 80, H: 22},
				},
			},
			{ID: "ec-dis", Role: "treeitem", Label: "DisTI", Disabled: true, Expanded: &expTrue, Actions: []string{"expand", "collapse"}, X: 10, Y: 170, W: 80, H: 22, Checked: -1},
			{ID: "ec-noact", Role: "treeitem", Label: "NoActTI", Expanded: &expFalse, X: 100, Y: 170, W: 80, H: 22, Checked: -1},
			{ID: "ec-busy", Role: "treeitem", Label: "BusyTI", Busy: true, Expanded: &expFalse, Actions: []string{"expand", "collapse"}, X: 190, Y: 170, W: 80, H: 22, Checked: -1},
			{ID: "val-ok", Role: "textfield", Label: "Edit", Value: "hi", Actions: []string{"set_value", "focus"}, X: 10, Y: 200, W: 120, H: 24, Checked: -1},
			{ID: "val-dis", Role: "textfield", Label: "DisEdit", Disabled: true, Actions: []string{"set_value"}, X: 140, Y: 200, W: 120, H: 24, Checked: -1},
			{ID: "val-dis-ro", Role: "textfield", Label: "DisROEdit", Disabled: true, ReadOnly: true, Secure: true, Actions: []string{"set_value"}, X: 530, Y: 200, W: 90, H: 24, Checked: -1},
			{ID: "val-ro", Role: "textfield", Label: "ROEdit", ReadOnly: true, Actions: []string{"set_value"}, X: 270, Y: 200, W: 120, H: 24, Checked: -1},
			{ID: "val-sec", Role: "textfield", Label: "SecEdit", Secure: true, Value: "topsecret", Actions: []string{"set_value"}, X: 400, Y: 200, W: 120, H: 24, Checked: -1},
			{ID: "val-cb-ro", Role: "combobox", Label: "StaticCB", Value: "A", X: 10, Y: 230, W: 120, H: 24, Checked: -1},
			{ID: "rng-ok", Role: "slider", Label: "Slider", Value: "50", Min: &minV, Max: &maxV, Actions: []string{"set_value"}, X: 10, Y: 260, W: 120, H: 24, Checked: -1},
			{ID: "rng-dis", Role: "slider", Label: "DisSlider", Disabled: true, Value: "50", Min: &minV, Max: &maxV, Actions: []string{"set_value"}, X: 140, Y: 260, W: 120, H: 24, Checked: -1},
			{ID: "rng-pb", Role: "progressbar", Label: "PB", Value: "50", Min: &minV, Max: &maxV, X: 270, Y: 260, W: 120, H: 24, Checked: -1},
			{ID: "foc-dis", Role: "button", Label: "FocDis", Disabled: true, Actions: []string{"focus"}, X: 10, Y: 290, W: 80, H: 24, Checked: -1},
			{ID: "foc-noact", Role: "button", Label: "FocNoAct", X: 100, Y: 290, W: 80, H: 24, Checked: -1},
			{
				ID: "tbl", Role: "table", Label: "Tbl", RowCount: &rc, ColumnCount: &cc, X: 10, Y: 320, W: 240, H: 90, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "r0", Role: "row", RowIndex: &r0, X: 10, Y: 320, W: 240, H: 24, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "c00", Role: "cell", Label: "A", X: 10, Y: 320, W: 120, H: 24, Checked: -1},
						},
					},
					{
						ID: "r1", Role: "row", RowIndex: &r1, X: 10, Y: 344, W: 240, H: 24, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "c10", Role: "cell", Label: "B", X: 10, Y: 344, W: 120, H: 24, Checked: -1},
						},
					},
				},
			},
			{ID: "dlg", Role: "dialog", Label: "Dlg", X: 300, Y: 320, W: 120, H: 80, Checked: -1},
		},
	}
}

func TestWin32UIANativeStage2B2FullFailureHRESULTMatrixDirectCOM(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	vh := &stage2B2ValueHandler{}
	p, w, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage2B2 DirectCOM", Width: 640, Height: 480, Resizable: true,
	}, vh)
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	w.SetAccessibility(buildStage2B2MatrixTree())
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("triggerRealWMGetObject: %v", err)
	}
	b := w.ax.adapter.(*uiaBridge)
	ensure := func(id string) uintptr {
		t.Helper()
		rec := b.tree.nodes[uiaNodeKey{id: id}]
		if rec == nil {
			t.Fatalf("missing node %q", id)
		}
		base, err := b.ensureCOM(rec)
		if err != nil {
			t.Fatalf("ensureCOM(%q): %v", id, err)
		}
		return base
	}
	rootBase := b.tree.root.comBase

	assertHR := func(name string, got, want uint32) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got hr=%#x, want %#x", name, got, want)
		}
	}

	// L0: E_POINTER on QueryInterface and slot methods with null out pointers.
	var dummyPtr uintptr
	var dummyI32 int32
	assertHR("QI(this=0)", uint32(uiaNodeQI(0, 0, uintptr(unsafe.Pointer(&iidIUnknown)), uintptr(unsafe.Pointer(&dummyPtr)))), uiaEPointer)
	assertHR("QI(nil,out)", uiaSlotCOM(rootBase, uiaSlotSimple).call(0, 0, uintptr(unsafe.Pointer(&dummyPtr))), uiaEPointer)
	assertHR("QI(iid,nil)", uiaSlotCOM(rootBase, uiaSlotSimple).call(0, uintptr(unsafe.Pointer(&iidIUnknown)), 0), uiaEPointer)
	assertHR("QI(placeholder10)", uiaSlotCOM(rootBase, uiaSlotSimple).call(0, uintptr(unsafe.Pointer(&iidUIAScrollProvider)), uintptr(unsafe.Pointer(&dummyPtr))), uiaENoInterface)
	assertHR("QI(placeholder11)", uiaSlotCOM(rootBase, uiaSlotSimple).call(0, uintptr(unsafe.Pointer(&iidUIAScrollItemProvider)), uintptr(unsafe.Pointer(&dummyPtr))), uiaENoInterface)
	assertHR("Simple.ProviderOpts(nil)", uiaSlotCOM(rootBase, uiaSlotSimple).call(3, 0), uiaEPointer)
	assertHR("Simple.GetPattern(nil)", uiaSlotCOM(rootBase, uiaSlotSimple).call(4, uintptr(uiaInvokePatternID), 0), uiaEPointer)
	assertHR("Simple.GetProp(nil)", uiaSlotCOM(rootBase, uiaSlotSimple).call(5, uintptr(uiaPropName), 0), uiaEPointer)
	assertHR("Simple.Host(nil)", uiaSlotCOM(rootBase, uiaSlotSimple).call(6, 0), uiaEPointer)
	assertHR("Frag.Navigate(nil)", uiaSlotCOM(rootBase, uiaSlotFragment).call(3, 0, 0), uiaEPointer)
	assertHR("Frag.GetRuntimeId(nil)", uiaSlotCOM(rootBase, uiaSlotFragment).call(4, 0), uiaEPointer)
	assertHR("Frag.BoundingRect(nil)", uiaSlotCOM(rootBase, uiaSlotFragment).call(5, 0), uiaEPointer)
	assertHR("Frag.EmbeddedRoots(nil)", uiaSlotCOM(rootBase, uiaSlotFragment).call(6, 0), uiaEPointer)
	assertHR("Frag.FragmentRoot(nil)", uiaSlotCOM(rootBase, uiaSlotFragment).call(8, 0), uiaEPointer)
	assertHR("FragRoot.ElemFromPt(nil)", uiaCallElemFromPtDirect(rootBase, 10, 10, nil), uiaEPointer)
	assertHR("FragRoot.GetFocus(nil)", uiaSlotCOM(rootBase, uiaSlotFragmentRoot).call(4, 0), uiaEPointer)
	assertHR("Win.WaitIdle(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(5, 10, 0), uiaEPointer)
	assertHR("Win.CanMax(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(6, 0), uiaEPointer)
	assertHR("Win.CanMin(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(7, 0), uiaEPointer)
	assertHR("Win.IsModal(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(8, 0), uiaEPointer)
	assertHR("Win.VisState(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(9, 0), uiaEPointer)
	assertHR("Win.InterState(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(10, 0), uiaEPointer)
	assertHR("Win.IsTopmost(nil)", uiaSlotCOM(rootBase, uiaSlotWindow).call(11, 0), uiaEPointer)

	// Unsupported pattern returns S_OK + NULL (never E_NOINTERFACE).
	dummyPtr = 0xdeadbeef
	assertHR("Simple.GetPattern(unsupported)", uiaSlotCOM(rootBase, uiaSlotSimple).call(4, uintptr(uiaScrollPatternID), uintptr(unsafe.Pointer(&dummyPtr))), 0)
	if dummyPtr != 0 {
		t.Fatalf("unsupported GetPatternProvider left *out=%#x", dummyPtr)
	}

	// L2: Navigate bad direction, LPCWSTR overflow, RangeValue NaN/Inf/OOB, Grid OOB.
	assertHR("Frag.Navigate(-1)", uiaSlotCOM(rootBase, uiaSlotFragment).call(3, ^uintptr(0), uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)
	assertHR("Frag.Navigate(5)", uiaSlotCOM(rootBase, uiaSlotFragment).call(3, 5, uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)

	valOK := ensure("val-ok")
	valDis := ensure("val-dis")
	valDisRO := ensure("val-dis-ro")
	valRO := ensure("val-ro")
	valSec := ensure("val-sec")
	valCBRO := ensure("val-cb-ro")
	huge := make([]uint16, uiaDefaultMaxLPCWSTRUnits)
	for i := range huge {
		huge[i] = 'a'
	}
	assertHR("Value.SetValue(overMax)", uiaSlotCOM(valDisRO, uiaSlotValue).call(3, uintptr(unsafe.Pointer(&huge[0]))), uiaEInvalidArg)
	// Exactly maxUnits with NUL at the last unit succeeds with full payload.
	huge[uiaDefaultMaxLPCWSTRUnits-1] = 0
	assertHR("Value.SetValue(exactMax)", uiaSlotCOM(valOK, uiaSlotValue).call(3, uintptr(unsafe.Pointer(&huge[0]))), 0)
	p.runPosted()
	if got := len(vh.setCalls); got != 1 || len(vh.setCalls[0]) != len("val-ok=")+uiaDefaultMaxLPCWSTRUnits-1 {
		t.Fatalf("exactMax SetValue call len mismatch: calls=%d payloadLen=%d", got, len(vh.setCalls[0]))
	}
	vh.setCalls = nil
	runtime.KeepAlive(huge)

	// F4: NULL LPCWSTR normalizes to "" and succeeds on writable field.
	assertHR("Value.SetValue(NULL)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), 0)
	p.runPosted()
	if len(vh.setCalls) != 1 || vh.setCalls[0] != "val-ok=" {
		t.Fatalf("NULL SetValue calls = %v, want [val-ok=]", vh.setCalls)
	}

	// L3 & L4 across Value, RangeValue, Invoke, Toggle, SelectionItem, ExpandCollapse, SetFocus.
	assertHR("Value.SetValue(dis)", uiaSlotCOM(valDis, uiaSlotValue).call(3, 0), hrUIAElementNotEnabled)
	assertHR("Value.SetValue(dis+ro+sec)", uiaSlotCOM(valDisRO, uiaSlotValue).call(3, 0), hrUIAElementNotEnabled)
	assertHR("Value.SetValue(ro)", uiaSlotCOM(valRO, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	assertHR("Value.SetValue(sec)", uiaSlotCOM(valSec, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	assertHR("Value.SetValue(cb-ro)", uiaSlotCOM(valCBRO, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	assertHR("Value.GetValue(nil)", uiaSlotCOM(valOK, uiaSlotValue).call(4, 0), uiaEPointer)
	assertHR("Value.IsRO(nil)", uiaSlotCOM(valOK, uiaSlotValue).call(5, 0), uiaEPointer)

	// IME composing rejects Value.SetValue with INVALIDOPERATION.
	vh.composing = true
	w.ime.field = true
	w.ime.id = "val-ok"
	w.ime.preedit = "x"
	assertHR("Value.SetValue(ime-composing)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	w.ime.preedit = ""
	w.ime.field = false
	w.ime.id = ""
	// Also test handler-reported composing via TextState() while val-ok is focused outside frame.
	savedFocusKey := b.tree.focusKey
	savedFocused := b.focused
	b.tree.focusKey = uiaNodeKey{id: "val-ok"}
	b.focused = true
	assertHR("Value.SetValue(handler-composing)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	// Reentrant close inside TextState() returns UIA_E_ELEMENTNOTAVAILABLE (L1).
	savedWin := b.w
	vh.onTextRead = func() { w.closed = true }
	assertHR("Value.SetValue(reentrant-close)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), hrUIAElementNotAvailable)
	vh.onTextRead = nil
	savedWin.closed = false
	b.tree.focusKey = savedFocusKey
	b.focused = savedFocused
	vh.composing = false

	rngOK := ensure("rng-ok")
	rngDis := ensure("rng-dis")
	rngPB := ensure("rng-pb")
	assertHR("Range.SetValue(NaN)", uiaCallRangeSetFloatDirect(rngDis, math.NaN()), uiaEInvalidArg)
	assertHR("Range.SetValue(+Inf)", uiaCallRangeSetFloatDirect(rngDis, math.Inf(1)), uiaEInvalidArg)
	assertHR("Range.SetValue(-Inf)", uiaCallRangeSetFloatDirect(rngDis, math.Inf(-1)), uiaEInvalidArg)
	assertHR("Range.SetValue(OOB high)", uiaCallRangeSetFloatDirect(rngDis, 101), uiaEInvalidArg)
	assertHR("Range.SetValue(OOB low)", uiaCallRangeSetFloatDirect(rngDis, -1), uiaEInvalidArg)
	assertHR("Range.SetValue(dis)", uiaCallRangeSetFloatDirect(rngDis, 50), hrUIAElementNotEnabled)
	assertHR("Range.SetValue(progressbar)", uiaCallRangeSetFloatDirect(rngPB, 50), uiaEInvalidOperation)
	assertHR("Range.GetVal(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(4, 0), uiaEPointer)
	assertHR("Range.IsRO(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(5, 0), uiaEPointer)
	assertHR("Range.Max(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(6, 0), uiaEPointer)
	assertHR("Range.Min(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(7, 0), uiaEPointer)
	assertHR("Range.Large(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(8, 0), uiaEPointer)
	assertHR("Range.Small(nil)", uiaSlotCOM(rngOK, uiaSlotRangeValue).call(9, 0), uiaEPointer)

	assertHR("Invoke(dis)", uiaSlotCOM(ensure("inv-dis"), uiaSlotInvoke).call(3), hrUIAElementNotEnabled)
	assertHR("Invoke(busy)", uiaSlotCOM(ensure("inv-busy"), uiaSlotInvoke).call(3), uiaEInvalidOperation)
	assertHR("Invoke(noact)", uiaSlotCOM(ensure("inv-noact"), uiaSlotInvoke).call(3), uiaEInvalidOperation)

	assertHR("Toggle(dis)", uiaSlotCOM(ensure("tog-dis"), uiaSlotToggle).call(3), hrUIAElementNotEnabled)
	assertHR("Toggle(ro)", uiaSlotCOM(ensure("tog-ro"), uiaSlotToggle).call(3), uiaEInvalidOperation)
	assertHR("Toggle(noact)", uiaSlotCOM(ensure("tog-noact"), uiaSlotToggle).call(3), uiaEInvalidOperation)
	assertHR("Toggle.State(nil)", uiaSlotCOM(ensure("tog-dis"), uiaSlotToggle).call(4, 0), uiaEPointer)

	optDis := ensure("opt-dis")
	optUnsel := ensure("opt-unsel")
	optSel := ensure("opt-sel")
	optNoAct := ensure("opt-noact")
	radUnsel := ensure("rad-unsel")
	assertHR("SelItem.Select(dis+selected)", uiaSlotCOM(optDis, uiaSlotSelectionItem).call(3), hrUIAElementNotEnabled)
	assertHR("SelItem.Add(dis)", uiaSlotCOM(optDis, uiaSlotSelectionItem).call(4), hrUIAElementNotEnabled)
	assertHR("SelItem.Remove(dis)", uiaSlotCOM(optDis, uiaSlotSelectionItem).call(5), hrUIAElementNotEnabled)
	assertHR("SelItem.Add(single-conflict)", uiaSlotCOM(optUnsel, uiaSlotSelectionItem).call(4), uiaEInvalidOperation)
	assertHR("SelItem.Remove(noact)", uiaSlotCOM(optSel, uiaSlotSelectionItem).call(5), uiaEInvalidOperation)
	assertHR("SelItem.Remove(unselected-radio)", uiaSlotCOM(radUnsel, uiaSlotSelectionItem).call(5), uiaEInvalidOperation)
	assertHR("SelItem.Select(noact)", uiaSlotCOM(optNoAct, uiaSlotSelectionItem).call(3), uiaEInvalidOperation)
	assertHR("SelItem.IsSelected(nil)", uiaSlotCOM(optSel, uiaSlotSelectionItem).call(6, 0), uiaEPointer)
	assertHR("SelItem.Container(nil)", uiaSlotCOM(optSel, uiaSlotSelectionItem).call(7, 0), uiaEPointer)

	ecDis := ensure("ec-dis")
	ecNoAct := ensure("ec-noact")
	ecBusy := ensure("ec-busy")
	assertHR("EC.Expand(dis+expanded)", uiaSlotCOM(ecDis, uiaSlotExpandCollapse).call(3), hrUIAElementNotEnabled)
	assertHR("EC.Collapse(dis)", uiaSlotCOM(ecDis, uiaSlotExpandCollapse).call(4), hrUIAElementNotEnabled)
	assertHR("EC.Expand(noact)", uiaSlotCOM(ecNoAct, uiaSlotExpandCollapse).call(3), uiaEInvalidOperation)
	assertHR("EC.Expand(busy)", uiaSlotCOM(ecBusy, uiaSlotExpandCollapse).call(3), uiaEInvalidOperation)
	assertHR("EC.State(nil)", uiaSlotCOM(ecDis, uiaSlotExpandCollapse).call(5, 0), uiaEPointer)

	assertHR("SetFocus(dis)", uiaSlotCOM(ensure("foc-dis"), uiaSlotFragment).call(7), hrUIAElementNotEnabled)
	assertHR("SetFocus(noact)", uiaSlotCOM(ensure("foc-noact"), uiaSlotFragment).call(7), uiaEInvalidOperation)

	// Grid / GridItem failures (OOB, unrealized, nil gridItem, retired table).
	tblBase := ensure("tbl")
	c00Base := ensure("c00")
	assertHR("Grid.GetItem(-1,0)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, ^uintptr(0), 0, uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)
	assertHR("Grid.GetItem(3,0)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, 3, 0, uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)
	assertHR("Grid.GetItem(0,-1)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, 0, ^uintptr(0), uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)
	assertHR("Grid.GetItem(0,2)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, 0, 2, uintptr(unsafe.Pointer(&dummyPtr))), uiaEInvalidArg)
	assertHR("Grid.GetItem(2,1 unrealized)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, 2, 1, uintptr(unsafe.Pointer(&dummyPtr))), hrUIAElementNotAvailable)
	assertHR("Grid.GetItem(nil)", uiaSlotCOM(tblBase, uiaSlotGrid).call(3, 0, 0, 0), uiaEPointer)
	assertHR("Grid.RowCount(nil)", uiaSlotCOM(tblBase, uiaSlotGrid).call(4, 0), uiaEPointer)
	assertHR("Grid.ColCount(nil)", uiaSlotCOM(tblBase, uiaSlotGrid).call(5, 0), uiaEPointer)
	// Selection, Table, and TableItem L0 E_POINTER checks.
	lbBase := ensure("lb-single")
	assertHR("Sel.GetSelection(nil)", uiaSlotCOM(lbBase, uiaSlotSelection).call(3, 0), uiaEPointer)
	assertHR("Sel.CanMulti(nil)", uiaSlotCOM(lbBase, uiaSlotSelection).call(4, 0), uiaEPointer)
	assertHR("Sel.IsRequired(nil)", uiaSlotCOM(lbBase, uiaSlotSelection).call(5, 0), uiaEPointer)
	assertHR("Table.RowHeaders(nil)", uiaSlotCOM(tblBase, uiaSlotTable).call(3, 0), uiaEPointer)
	assertHR("Table.ColHeaders(nil)", uiaSlotCOM(tblBase, uiaSlotTable).call(4, 0), uiaEPointer)
	assertHR("Table.Major(nil)", uiaSlotCOM(tblBase, uiaSlotTable).call(5, 0), uiaEPointer)
	assertHR("TableItem.RowHdrItems(nil)", uiaSlotCOM(c00Base, uiaSlotTableItem).call(3, 0), uiaEPointer)
	assertHR("TableItem.ColHdrItems(nil)", uiaSlotCOM(c00Base, uiaSlotTableItem).call(4, 0), uiaEPointer)
	assertHR("GridItem.Row(nil)", uiaSlotCOM(c00Base, uiaSlotGridItem).call(3, 0), uiaEPointer)
	assertHR("GridItem.Col(nil)", uiaSlotCOM(c00Base, uiaSlotGridItem).call(4, 0), uiaEPointer)
	assertHR("GridItem.RowSpan(nil)", uiaSlotCOM(c00Base, uiaSlotGridItem).call(5, 0), uiaEPointer)
	assertHR("GridItem.ColSpan(nil)", uiaSlotCOM(c00Base, uiaSlotGridItem).call(6, 0), uiaEPointer)
	assertHR("GridItem.Grid(nil)", uiaSlotCOM(c00Base, uiaSlotGridItem).call(7, 0), uiaEPointer)

	// ContainingGrid rejects retired owning table; gridItem==nil returns ELEMENTNOTAVAILABLE.
	c00Rec := b.tree.nodes[uiaNodeKey{id: "c00"}]
	savedGI := c00Rec.gridItem
	c00Rec.gridItem = nil
	c00BN := &uiaBridgeNode{bridge: b, rec: c00Rec}
	assertHR("GI.Row(nil gridItem)", c00BN.gridItemGetRow(&dummyI32), hrUIAElementNotAvailable)
	assertHR("GI.Col(nil gridItem)", c00BN.gridItemGetColumn(&dummyI32), hrUIAElementNotAvailable)
	assertHR("GI.RowSpan(nil gridItem)", c00BN.gridItemGetRowSpan(&dummyI32), hrUIAElementNotAvailable)
	assertHR("GI.ColSpan(nil gridItem)", c00BN.gridItemGetColumnSpan(&dummyI32), hrUIAElementNotAvailable)
	assertHR("GI.Grid(nil gridItem)", c00BN.gridItemGetContainingGrid(&dummyPtr), hrUIAElementNotAvailable)
	c00Rec.gridItem = savedGI
	tblRec := b.tree.nodes[uiaNodeKey{id: "tbl"}]
	tblRec.retired = true
	assertHR("GI.Grid(retired table)", c00BN.gridItemGetContainingGrid(&dummyPtr), hrUIAElementNotAvailable)
	tblRec.retired = false

	// F2: Window L2 (E_INVALIDARG) strictly precedes L4 (INVALIDOPERATION) even on non-root/panel!
	dlgBN := &uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "dlg"}]}
	assertHR("Win.SetVis(99 on non-root)", dlgBN.windowSetVisualState(99), uiaEInvalidArg)
	assertHR("Win.SetVis(1 on non-root)", dlgBN.windowSetVisualState(1), uiaEInvalidOperation)
	assertHR("Win.WaitIdle(-1 on non-root)", dlgBN.windowWaitForInputIdle(-1, &dummyI32), uiaEInvalidArg)
	assertHR("Win.WaitIdle(0 on non-root)", dlgBN.windowWaitForInputIdle(0, &dummyI32), uiaEInvalidOperation)
	assertHR("Win.Close(on non-root)", dlgBN.windowClose(), uiaEInvalidOperation)

	// Window L4 when hidden, modal-blocked, and lacking maximize/minimize box.
	rootBN := &uiaBridgeNode{bridge: b, rec: b.tree.root}
	assertHR("Win.SetVis(1 hidden)", rootBN.windowSetVisualState(uiaWindowVisualMaximized), uiaEInvalidOperation)
	w.hidden = false
	w.modalBlocked = true
	assertHR("Win.SetVis(1 modal)", rootBN.windowSetVisualState(uiaWindowVisualMaximized), uiaEInvalidOperation)
	assertHR("Win.Close(modal)", rootBN.windowClose(), uiaEInvalidOperation)
	w.modalBlocked = false
	savedStyle := w.style
	w.style &^= wsMaximizeBox | wsMinimizeBox
	assertHR("Win.SetVis(Max no-box)", rootBN.windowSetVisualState(uiaWindowVisualMaximized), uiaEInvalidOperation)
	assertHR("Win.SetVis(Min no-box)", rootBN.windowSetVisualState(uiaWindowVisualMinimized), uiaEInvalidOperation)
	w.style = savedStyle
	w.hidden = true

	// F2: panel L2 > L4 on root.
	w.panel = &trayPanel{}
	assertHR("Win.SetVis(99 panel)", uiaSlotCOM(rootBase, uiaSlotWindow).call(3, 99), uiaEInvalidArg)
	assertHR("Win.SetVis(1 panel)", uiaSlotCOM(rootBase, uiaSlotWindow).call(3, 1), uiaEInvalidOperation)
	assertHR("Win.WaitIdle(-1 panel)", uiaSlotCOM(rootBase, uiaSlotWindow).call(5, ^uintptr(0), uintptr(unsafe.Pointer(&dummyI32))), uiaEInvalidArg)
	assertHR("Win.WaitIdle(0 panel)", uiaSlotCOM(rootBase, uiaSlotWindow).call(5, 0, uintptr(unsafe.Pointer(&dummyI32))), uiaEInvalidOperation)
	assertHR("Win.Close(panel)", uiaSlotCOM(rootBase, uiaSlotWindow).call(4), uiaEInvalidOperation)
	w.panel = nil

	// w.h == nil rejects action patterns and SetFocus with INVALIDOPERATION (L4)
	// using actionable nodes so every w.h==nil guard block is genuinely hit.
	savedH := w.h
	w.h = nil
	invOK := ensure("inv-ok")
	togOK := ensure("tog-ok")
	ecOK := ensure("ec-ok")
	moptUnsel := ensure("mopt-unsel")
	moptSel := ensure("mopt-sel")
	assertHR("Invoke(nil h)", uiaSlotCOM(invOK, uiaSlotInvoke).call(3), uiaEInvalidOperation)
	assertHR("Toggle(nil h)", uiaSlotCOM(togOK, uiaSlotToggle).call(3), uiaEInvalidOperation)
	assertHR("Sel.Select(nil h)", uiaSlotCOM(moptUnsel, uiaSlotSelectionItem).call(3), uiaEInvalidOperation)
	assertHR("Sel.Add(nil h)", uiaSlotCOM(moptUnsel, uiaSlotSelectionItem).call(4), uiaEInvalidOperation)
	assertHR("Sel.Remove(nil h)", uiaSlotCOM(moptSel, uiaSlotSelectionItem).call(5), uiaEInvalidOperation)
	assertHR("EC.Expand(nil h)", uiaSlotCOM(ecOK, uiaSlotExpandCollapse).call(3), uiaEInvalidOperation)
	assertHR("SetFocus(nil h)", uiaSlotCOM(invOK, uiaSlotFragment).call(7), uiaEInvalidOperation)
	assertHR("SetValue(nil h)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	assertHR("Range.SetValue(nil h)", uiaCallRangeSetFloatDirect(rngOK, 20), uiaEInvalidOperation)
	w.h = savedH

	// Handler without AXValueHandler rejects Value/RangeValue SetValue.
	w.h = &recorder{}
	assertHR("Value.SetValue(recorder)", uiaSlotCOM(valOK, uiaSlotValue).call(3, 0), uiaEInvalidOperation)
	assertHR("Range.SetValue(recorder)", uiaCallRangeSetFloatDirect(rngOK, 20), uiaEInvalidOperation)
	w.h = savedH

	// F2: boundingRect and getFocus enforce liveReady() on retired node / closed window.
	var rc uiaRect
	optRec := b.tree.nodes[uiaNodeKey{id: "opt-unsel"}]
	optRec.retired = true
	optBN := &uiaBridgeNode{bridge: b, rec: optRec}
	assertHR("Frag.BoundingRect(retired)", optBN.boundingRect(&rc), hrUIAElementNotAvailable)
	assertHR("FragRoot.GetFocus(retired)", optBN.getFocus(&dummyPtr), hrUIAElementNotAvailable)
	optRec.retired = false

	w.closed = true
	assertHR("Frag.BoundingRect(closed)", rootBN.boundingRect(&rc), hrUIAElementNotAvailable)
	assertHR("FragRoot.GetFocus(closed)", rootBN.getFocus(&dummyPtr), hrUIAElementNotAvailable)
	w.closed = false

	stop()
	uiaDrainPools(t)
	if active, qLen, qQuar := uiaNodePool.activeCount(), p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); active != 0 || qLen != 0 || qQuar != 0 {
		t.Fatalf("leak after DirectCOM matrix: active=%d queue=%d quarantine=%d", active, qLen, qQuar)
	}
}

func TestWin32UIANativeStage2B2FullFailureHRESULTMatrixE2E(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage2B2MatrixClientEnv); raw != "" {
		runStage2B2MatrixClient(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	var mainWin *window
	ready := make(chan uintptr, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{
				Title: "Stage2B2 Matrix Host", Width: 640, Height: 480, Resizable: true, Hidden: true,
			}, &stage2B2ValueHandler{})
			if err != nil {
				errCh <- err
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(buildStage2B2MatrixTree())
			ready <- mainWin.hwnd
		})
	}()

	var hwnd uintptr
	select {
	case hwnd = <-ready:
	case err := <-errCh:
		t.Fatalf("host startup failed: %v", err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("host startup timed out")
	}

	rawFix, err := json.Marshal(stage2B2MatrixFixture{HWND: hwnd})
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32UIANativeStage2B2FullFailureHRESULTMatrixE2E$", "-test.v")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage2B2MatrixClientEnv+"="+string(rawFix))
	out, clientErr := cmd.CombinedOutput()

	done := make(chan struct{})
	p.Post(func() {
		if mainWin != nil {
			mainWin.Close()
		}
		p.Quit()
		close(done)
	})
	<-done
	if err := <-errCh; err != nil {
		t.Fatalf("plat.Run error: %v", err)
	}
	if clientErr != nil {
		t.Fatalf("Matrix E2E subprocess failed: %v\n%s", clientErr, string(out))
	}
	uiaDrainPools(t)
	if active, qLen, qQuar := uiaNodePool.activeCount(), p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); active != 0 || qLen != 0 || qQuar != 0 {
		t.Fatalf("leak after Matrix E2E: active=%d queue=%d quarantine=%d", active, qLen, qQuar)
	}
}

func runStage2B2MatrixClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage2B2MatrixFixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("ElementFromHandle: %v", err)
	}
	defer root.release()

	nodes, free := client.walkAll(root)
	defer free()
	byID := make(map[string]comObject, len(nodes))
	for _, n := range nodes {
		if id := getElemPropString(n.Elem, uiaPropAutomationID); id != "" {
			byID[id] = n.Elem
		}
	}
	must := func(id string) comObject {
		t.Helper()
		el := byID[id]
		if el == 0 {
			t.Fatalf("missing element %q", id)
		}
		return el
	}
	assertHR := func(name string, got, want uint32) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: got hr=%#x, want %#x", name, got, want)
		}
	}

	// Invoke
	for _, tc := range []struct {
		id   string
		want uint32
	}{
		{"inv-dis", hrUIAElementNotEnabled},
		{"inv-busy", uiaEInvalidOperation},
		{"inv-noact", uiaEInvalidOperation},
	} {
		pat := uiaPattern(must(tc.id), uiaPatternInvoke, &iidUIAInvokePattern)
		if pat == 0 {
			t.Fatalf("missing Invoke on %q", tc.id)
		}
		assertHR("Invoke("+tc.id+")", pat.call(3), tc.want)
		pat.release()
	}

	// Toggle
	for _, tc := range []struct {
		id   string
		want uint32
	}{
		{"tog-dis", hrUIAElementNotEnabled},
		{"tog-ro", uiaEInvalidOperation},
		{"tog-noact", uiaEInvalidOperation},
	} {
		pat := uiaPattern(must(tc.id), uiaPatternToggle, &iidUIATogglePattern)
		if pat == 0 {
			t.Fatalf("missing Toggle on %q", tc.id)
		}
		assertHR("Toggle("+tc.id+")", pat.call(3), tc.want)
		pat.release()
	}

	// SelectionItem
	selDis := uiaPattern(must("opt-dis"), uiaPatternSelectionItem, &iidUIASelectionItemPatternClient)
	if selDis == 0 {
		t.Fatal("missing SelectionItem on opt-dis")
	}
	assertHR("Sel.Select(dis)", selDis.call(uiaSelItemSelect), hrUIAElementNotEnabled)
	assertHR("Sel.Add(dis)", selDis.call(uiaSelItemAddToSel), hrUIAElementNotEnabled)
	assertHR("Sel.Remove(dis)", selDis.call(uiaSelItemRemoveSel), hrUIAElementNotEnabled)
	selDis.release()

	selUnsel := uiaPattern(must("opt-unsel"), uiaPatternSelectionItem, &iidUIASelectionItemPatternClient)
	if selUnsel == 0 {
		t.Fatal("missing SelectionItem on opt-unsel")
	}
	assertHR("Sel.Add(conflict)", selUnsel.call(uiaSelItemAddToSel), uiaEInvalidOperation)
	selUnsel.release()

	radPat := uiaPattern(must("rad-unsel"), uiaPatternSelectionItem, &iidUIASelectionItemPatternClient)
	if radPat == 0 {
		t.Fatal("missing SelectionItem on rad-unsel")
	}
	assertHR("Sel.Remove(radio)", radPat.call(uiaSelItemRemoveSel), uiaEInvalidOperation)
	radPat.release()

	// ExpandCollapse
	ecDis := uiaPattern(must("ec-dis"), uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient)
	if ecDis == 0 {
		t.Fatal("missing ExpandCollapse on ec-dis")
	}
	assertHR("EC.Expand(dis)", ecDis.call(uiaExpColExpand), hrUIAElementNotEnabled)
	assertHR("EC.Collapse(dis)", ecDis.call(uiaExpColCollapse), hrUIAElementNotEnabled)
	ecDis.release()

	ecNoAct := uiaPattern(must("ec-noact"), uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient)
	if ecNoAct == 0 {
		t.Fatal("missing ExpandCollapse on ec-noact")
	}
	assertHR("EC.Expand(noact)", ecNoAct.call(uiaExpColExpand), uiaEInvalidOperation)
	ecNoAct.release()

	// Value.SetValue
	bstr := uiaAllocBSTR("x")
	if bstr == 0 {
		t.Fatal("SysAllocStringLen failed")
	}
	defer call(procSysFreeString, bstr)
	for _, tc := range []struct {
		id   string
		want uint32
	}{
		{"val-dis", hrUIAElementNotEnabled},
		{"val-ro", uiaEInvalidOperation},
		{"val-sec", uiaEInvalidOperation},
		{"val-cb-ro", uiaEInvalidOperation},
	} {
		pat := uiaPattern(must(tc.id), uiaPatternValue, &iidUIAValuePattern)
		if pat == 0 {
			t.Fatalf("missing Value on %q", tc.id)
		}
		assertHR("Value.SetValue("+tc.id+")", pat.call(3, bstr), tc.want)
		pat.release()
	}
	// On disabled+read-only+secure, CUIAutomation8 checks get_IsReadOnly client-side
	// before calling the provider; DirectCOM covers server L3 (0x80040200).
	disROPat := uiaPattern(must("val-dis-ro"), uiaPatternValue, &iidUIAValuePattern)
	if disROPat == 0 {
		t.Fatal("missing Value on val-dis-ro")
	}
	assertHR("Value.SetValue(val-dis-ro client IsReadOnly)", disROPat.call(3, bstr), uiaEInvalidOperation)
	disROPat.release()

	// RangeValue.SetValue
	rngDis := uiaPattern(must("rng-dis"), uiaPatternRangeValue, &iidUIARangePattern)
	if rngDis == 0 {
		t.Fatal("missing RangeValue on rng-dis")
	}
	assertHR("Range.SetValue(dis)", uiaRangeSetFloat(rngDis, 50), hrUIAElementNotEnabled)
	assertHR("Range.SetValue(150)", uiaRangeSetFloat(rngDis, 150), uiaEInvalidArg)
	rngDis.release()

	rngPB := uiaPattern(must("rng-pb"), uiaPatternRangeValue, &iidUIARangePattern)
	if rngPB == 0 {
		t.Fatal("missing RangeValue on rng-pb")
	}
	assertHR("Range.SetValue(progressbar)", uiaRangeSetFloat(rngPB, 50), uiaEInvalidOperation)
	rngPB.release()

	// Fragment.SetFocus
	assertHR("SetFocus(dis)", must("foc-dis").call(uiaVtblElemSetFocus), hrUIAElementNotEnabled)
	assertHR("SetFocus(noact)", must("foc-noact").call(uiaVtblElemSetFocus), uiaEInvalidOperation)

	// Grid.GetItem
	grid := uiaPattern(must("tbl"), uiaPatternGrid, &iidUIAGridPatternClient)
	if grid == 0 {
		t.Fatal("missing Grid on tbl")
	}
	var item uintptr
	assertHR("Grid.GetItem(3,0)", grid.call(uiaClientGridGetItem, 3, 0, uintptr(unsafe.Pointer(&item))), uiaEInvalidArg)
	assertHR("Grid.GetItem(2,1 unrealized)", grid.call(uiaClientGridGetItem, 2, 1, uintptr(unsafe.Pointer(&item))), hrUIAElementNotAvailable)
	grid.release()

	// Window
	winPat := uiaPattern(root, uiaPatternWindow, &iidUIAWindowPatternClient)
	if winPat == 0 {
		t.Fatal("missing Window on root")
	}
	var idle int32
	assertHR("Win.WaitIdle(-1)", winPat.call(uiaClientWinWaitIdle, ^uintptr(0), uintptr(unsafe.Pointer(&idle))), uiaEInvalidArg)
	assertHR("Win.SetVis(1 hidden)", winPat.call(uiaClientWinSetVis, 1), uiaEInvalidOperation)
	// CUIAutomation8 client proxy rejects invalid WindowVisualState enum values
	// with E_UNEXPECTED (0x8000ffff); DirectCOM asserts server E_INVALIDARG (0x80070057).
	assertHR("Win.SetVis(99)", winPat.call(uiaClientWinSetVis, 99), uiaEUnexpected)
	winPat.release()
}

func TestWin32UIANativeStage2B2ChildHWNDSiblingDedup(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage2B2ChildClientEnv); raw != "" {
		runStage2B2ChildHWNDClient(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	var mainWin *window
	var child1, child2 uintptr
	var h1, h2 *webHost
	wvTree := &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage2B2 ChildHWND", W: 500, H: 360, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OverlayBtn", Actions: []string{"press", "focus"}, Focused: true, X: 60, Y: 60, W: 80, H: 40, Checked: -1},
			{
				ID: "wv1", Role: "webview", Label: "Web1", X: 20, Y: 20, W: 200, H: 160, Checked: -1,
				Children: []*platform.AXNode{{ID: "wv-fake", Role: "button", Label: "Fake", Checked: -1}},
			},
			{ID: "wv2", Role: "webview", Label: "Web2", X: 240, Y: 20, W: 160, H: 160, Checked: -1},
			{ID: "after", Role: "button", Label: "After", X: 20, Y: 220, W: 80, H: 30, Checked: -1},
		},
	}

	ready := make(chan stage2B2ChildFixture, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{
				Title: "Stage2B2 ChildHWND Host", Width: 500, Height: 360, Hidden: false,
			}, &recorder{})
			if err != nil {
				errCh <- err
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			// Exercise notifyUIAWebHostsChanged early returns before UIA activation.
			mainWin.notifyUIAWebHostsChanged()
			var cErr error
			child1, cErr = newWebContainer(p, mainWin.hwnd)
			if cErr != nil {
				errCh <- cErr
				p.Quit()
				return
			}
			child2, cErr = newWebContainer(p, mainWin.hwnd)
			if cErr != nil {
				errCh <- cErr
				p.Quit()
				return
			}
			mainWin.SetAccessibility(wvTree)
			mainWin.Activate()
			ready <- stage2B2ChildFixture{HWND: mainWin.hwnd, Child1: child1, Child2: child2}
		})
	}()

	var fix stage2B2ChildFixture
	select {
	case fix = <-ready:
	case err := <-errCh:
		t.Fatalf("host startup failed: %v", err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("host startup timed out")
	}

	rawFix, err := json.Marshal(fix)
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32UIANativeStage2B2ChildHWNDSiblingDedup$", "-test.v")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage2B2ChildClientEnv+"="+string(rawFix))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		p.Quit()
		t.Fatal(err)
	}

	placeChild := func(hwnd uintptr, bounds rect, hole rect, radius int32, show bool) {
		if !webSetHole(hwnd, bounds, hole, radius) {
			t.Errorf("webSetHole failed for %#x", hwnd)
		}
		flags := uintptr(swpNoActivate | swpHideWindow)
		if show {
			flags = swpNoActivate | swpShowWindow
		}
		call(procSetWindowPos, hwnd, 0, uintptr(bounds.left), uintptr(bounds.top),
			uintptr(bounds.width()), uintptr(bounds.height()), flags)
	}

	waitFlushed := func() string {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			flushed := false
			done := make(chan struct{})
			p.Post(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				flushed = !b.Pending() && !mainWin.ax.rootChanged && !mainWin.ax.updateNeeded && !p.axFlushPosted
				close(done)
			})
			<-done
			if flushed {
				return ""
			}
			time.Sleep(5 * time.Millisecond)
		}
		return "ERR:timed out waiting for wmAmbiAX flush\n"
	}
	postSync := func(fn func()) {
		done := make(chan struct{})
		p.Post(func() {
			defer close(done)
			fn()
		})
		<-done
	}

	var childLog strings.Builder
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		childLog.WriteString(line)
		childLog.WriteByte('\n')
		tag, ok := strings.CutPrefix(line, "SYNC:")
		if !ok {
			continue
		}
		reply := "OK\n"
		switch tag {
		case "SHOW_CHILD1":
			postSync(func() {
				s := float64(mainWin.scale())
				bounds1 := rect{left: int32(20 * s), top: int32(20 * s), right: int32(220 * s), bottom: int32(180 * s)}
				hole1 := rect{left: int32(40 * s), top: int32(40 * s), right: int32(120 * s), bottom: int32(80 * s)} // client (60,60)-(140,100) logical
				rad1 := int32(8 * s)
				placeChild(child1, bounds1, hole1, rad1, true)
				h1 = &webHost{
					w:         mainWin,
					spec:      platform.HostSpec{ID: "wv1", Kind: platform.HostWebView, Mode: platform.HostLive},
					container: child1,
					session:   webSession{phase: webPhaseReady},
					placement: webPlacement{container: bounds1, bounds: bounds1, hole: hole1, radius: rad1, visible: true},
				}
				mainWin.webHosts = map[string]*webHost{"wv1": h1}
				mainWin.webOrder = []uintptr{child1}
				mainWin.notifyUIAWebHostsChanged()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil {
					reply = "ERR:wv1 lingered after SHOW_CHILD1\n"
					return
				}
				// Paint-only unchanged notification must not re-dirty the tree.
				mainWin.notifyUIAWebHostsChanged()
				if b.rootDirty {
					reply = "ERR:unchanged notifyUIAWebHostsChanged marked rootDirty\n"
					return
				}
				// Direct ElementProviderFromPoint: solid area yields (*out=0, S_OK);
				// rounded cutout corner stays covered; interior hits overlay "btn".
				s := float64(mainWin.scale())
				var origin point
				call(procClientToScreen, mainWin.hwnd, uintptr(unsafe.Pointer(&origin)))
				var hit uintptr
				if hr := uiaCallElemFromPtDirect(b.tree.root.comBase, float64(origin.x)+30*s, float64(origin.y)+30*s, &hit); hr != 0 || hit != 0 {
					reply = fmt.Sprintf("ERR:solid area hit=(%#x,%#x)\n", hr, hit)
					return
				}
				if hr := uiaCallElemFromPtDirect(b.tree.root.comBase, float64(origin.x)+60*s, float64(origin.y)+60*s, &hit); hr != 0 || hit != 0 {
					reply = fmt.Sprintf("ERR:rounded corner hit=(%#x,%#x)\n", hr, hit)
					return
				}
				if hr := uiaCallElemFromPtDirect(b.tree.root.comBase, float64(origin.x)+95*s, float64(origin.y)+80*s, &hit); hr != 0 || hit == 0 {
					reply = fmt.Sprintf("ERR:hole interior hit=(%#x,%#x)\n", hr, hit)
					return
				}
				hitBase := uiaNodeBase(hit, uiaSlotFragment)
				_, hitH, hitOK := uiaLookupLiveNode(hitBase)
				var hitID string
				if hitOK && hitH != nil {
					hitID = hitH.(*uiaBridgeNode).rec.key.id
				}
				uiaSlotCOM(hitBase, uiaSlotFragment).release()
				if hitID != "btn" {
					reply = fmt.Sprintf("ERR:hole hit id=%q, want btn\n", hitID)
					return
				}
			})
		case "SHOW_BOTH_ZORDER":
			postSync(func() {
				s := float64(mainWin.scale())
				bounds2 := rect{left: int32(240 * s), top: int32(20 * s), right: int32(400 * s), bottom: int32(180 * s)}
				placeChild(child2, bounds2, rect{}, 0, true)
				h2 = &webHost{
					w:         mainWin,
					spec:      platform.HostSpec{ID: "wv2", Kind: platform.HostWebView, Mode: platform.HostLive},
					container: child2,
					session:   webSession{phase: webPhaseReady},
					placement: webPlacement{container: bounds2, bounds: bounds2, visible: true},
				}
				mainWin.webHosts["wv2"] = h2
				mainWin.webOrder = []uintptr{child1, child2}
				mainWin.notifyUIAWebHostsChanged()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
			}
		case "CHECK_FOCUS_MUTEX":
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				btnRec := b.tree.nodes[uiaNodeKey{id: "btn"}]
				btnBN := &uiaBridgeNode{bridge: b, rec: btnRec}
				rootBN := &uiaBridgeNode{bridge: b, rec: b.tree.root}

				// P1-2 (1): WM_SETFOCUS + Update while webFocused != nil suppresses
				// FocusChanged and resets lastNotifiedFocusRID = -1; clearWebFocus(0)
				// re-emits FocusChanged without manual field resets.
				b.SetFocused(true)
				b.lastNotifiedFocusRID = btnRec.runtimeID
				mainWin.webFocused = h1
				if b.effectiveFocused() {
					reply = "ERR:effectiveFocused true while webFocused != nil\n"
					return
				}
				var foc uintptr
				if hr := rootBN.getFocus(&foc); hr != 0 || foc != 0 {
					reply = fmt.Sprintf("ERR:getFocus webFocused=(%#x,%#x)\n", hr, foc)
					return
				}
				b.Update()
				if b.lastNotifiedFocusRID != -1 {
					reply = fmt.Sprintf("ERR:Update(!effectiveFocused) kept lastNotifiedFocusRID=%d\n", b.lastNotifiedFocusRID)
					return
				}
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
						reply = "ERR:FocusChanged queued while webFocused != nil\n"
						return
					}
				}
				// Fragment::SetFocus must NOT short-circuit as idempotent while webFocused != nil.
				savedH := mainWin.h
				mainWin.h = nil
				if hr := btnBN.fragmentSetFocus(); hr != uiaEInvalidOperation {
					mainWin.h = savedH
					reply = fmt.Sprintf("ERR:SetFocus while webFocused hr=%#x, want INVALIDOPERATION\n", hr)
					return
				}
				mainWin.h = savedH

				// clearWebFocus triggers syncUIAFocusState -> Update re-emits FocusChanged(btn).
				h1.clearWebFocus(0)
				b.Update()
				sawFocus := false
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged && ev.sender == btnRec {
						sawFocus = true
					}
				}
				if !sawFocus {
					reply = "ERR:clearWebFocus did not re-emit FocusChanged(btn)\n"
					return
				}

				// P1-2 (2): flushUIAEvents suppresses queued FocusChanged under webFocused
				// and resets lastNotifiedFocusRID = -1 so recovery re-emits.
				// Temporarily drop uiBusy inside this test hook because flushUIAEvents
				// enforces uiBusy == 0 at the top-level wmAmbiAX safe point.
				mainWin.webFocused = h1
				savedBusy := p.uiBusy
				p.uiBusy = 0
				blocked := mainWin.flushUIAEvents(b)
				p.uiBusy = savedBusy
				if blocked {
					reply = "ERR:flushUIAEvents unexpectedly blocked\n"
					return
				}
				if b.lastNotifiedFocusRID != -1 {
					reply = fmt.Sprintf("ERR:flushUIAEvents suppression kept lastNotifiedFocusRID=%d\n", b.lastNotifiedFocusRID)
					return
				}
				mainWin.webFocused = nil
				mainWin.webMenuFocus = menuWebFocusBorrowed
				if b.effectiveFocused() {
					reply = "ERR:effectiveFocused true while menuWebFocusBorrowed\n"
					return
				}
				mainWin.webMenuFocus = menuWebFocusRestoring
				if b.effectiveFocused() {
					reply = "ERR:effectiveFocused true while menuWebFocusRestoring\n"
					return
				}
				mainWin.webMenuFocus = menuWebFocusIdle
				if !b.effectiveFocused() {
					reply = "ERR:effectiveFocused false after focus return\n"
					return
				}
				b.SetFocused(true)
				b.Update()
				sawFocus = false
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged && ev.sender == btnRec {
						sawFocus = true
					}
				}
				if !sawFocus {
					reply = "ERR:recovery after flushUIAEvents suppression did not re-emit FocusChanged\n"
					return
				}
				// R2 P1-3: enter+leave WebView within one UI turn (no intervening Update)
				// must synchronously reset lastNotifiedFocusRID and re-emit FocusChanged.
				b.dropQueuedFocusEvents()
				b.SetFocused(true)
				b.Update()
				if b.lastNotifiedFocusRID != btnRec.runtimeID {
					reply = fmt.Sprintf("ERR:baseline lastNotifiedFocusRID=%d, want %d\n", b.lastNotifiedFocusRID, btnRec.runtimeID)
					return
				}
				b.dropQueuedFocusEvents()
				mainWin.webFocused = h1
				mainWin.syncUIAFocusState()
				if b.lastNotifiedFocusRID != -1 || b.focusDirty {
					reply = fmt.Sprintf("ERR:syncUIAFocusState(!effectiveFocused) rid=%d dirty=%v\n", b.lastNotifiedFocusRID, b.focusDirty)
					return
				}
				h1.clearWebFocus(0)
				if !b.focusDirty {
					reply = "ERR:clearWebFocus did not set focusDirty\n"
					return
				}
				b.Update()
				focusEvents := 0
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged && ev.sender == btnRec {
						focusEvents++
					}
				}
				if focusEvents != 1 || b.lastNotifiedFocusRID != btnRec.runtimeID {
					reply = fmt.Sprintf("ERR:same-turn focus round-trip events=%d rid=%d\n", focusEvents, b.lastNotifiedFocusRID)
					return
				}
				// Stable focused state must not emit duplicate FocusChanged.
				b.dropQueuedFocusEvents()
				mainWin.syncUIAFocusState()
				b.Update()
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
						reply = "ERR:stable syncUIAFocusState emitted duplicate FocusChanged\n"
						return
					}
				}

				// R2 P2-1: webActivation(false) clearing webMenuFocus calls syncUIAFocusState.
				mainWin.webMenuFocus = menuWebFocusBorrowed
				mainWin.syncUIAFocusState()
				if b.lastNotifiedFocusRID != -1 {
					reply = fmt.Sprintf("ERR:borrowed menu focus did not reset rid=%d\n", b.lastNotifiedFocusRID)
					return
				}
				mainWin.webActivation(false)
				if mainWin.webMenuFocus != menuWebFocusIdle || !b.focusDirty {
					reply = fmt.Sprintf("ERR:webActivation(false) menu=%v dirty=%v\n", mainWin.webMenuFocus, b.focusDirty)
					return
				}
				b.Update()
				sawFocus = false
				for _, ev := range b.eventQueue {
					if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged && ev.sender == btnRec {
						sawFocus = true
					}
				}
				if !sawFocus {
					reply = "ERR:webActivation(false) did not re-emit FocusChanged(btn)\n"
					return
				}

				// Exercise HasKeyboardFocus via propertyValue when webFocused is active vs idle.
				var v uiaVariant
				if hr := btnBN.propertyValue(uiaPropHasKeyboardFocus, &v); hr != 0 || int16(uint16(v.data[0])) == 0 {
					reply = fmt.Sprintf("ERR:expected HasKeyboardFocus=true when idle, hr=%#x val=%d\n", hr, v.data[0])
					return
				}
				mainWin.webFocused = h1
				if hr := btnBN.propertyValue(uiaPropHasKeyboardFocus, &v); hr != 0 || int16(uint16(v.data[0])) != 0 {
					reply = fmt.Sprintf("ERR:expected HasKeyboardFocus=false when webFocused, hr=%#x val=%d\n", hr, v.data[0])
					return
				}
				mainWin.webFocused = nil
			})
		case "EXT_SHOWWINDOW_HIDE":
			postSync(func() {
				mainWin.notifyUIAWindowPosChanged(0)
				call(procShowWindow, mainWin.hwnd, swHide)
				extTree := *wvTree
				extTree.Label = "Stage2B2 ChildHWND ExtHide"
				mainWin.SetAccessibility(&extTree)
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] == nil || b.tree.nodes[uiaNodeKey{id: "wv2"}] == nil {
					reply = "ERR:external SW_HIDE did not materialize fallback wv1/wv2 Panes\n"
				}
			})
		case "EXT_SHOWWINDOW_SHOW":
			postSync(func() {
				call(procShowWindow, mainWin.hwnd, swShow)
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil || b.tree.nodes[uiaNodeKey{id: "wv2"}] != nil {
					reply = "ERR:external SW_SHOW did not omit live wv1/wv2\n"
				}
			})
		case "TERM_RECOVERY_P12":
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				scale := mainWin.scale()
				spec1 := platform.HostSpec{
					ID: "wv1", Kind: platform.HostWebView, Mode: platform.HostLive, Order: 0,
					Rect: platform.Rect{X: 20, Y: 20, W: 200, H: 160},
					Clip: platform.Rect{X: 20, Y: 20, W: 200, H: 160},
				}
				spec2 := platform.HostSpec{
					ID: "wv2", Kind: platform.HostWebView, Mode: platform.HostLive, Order: 1,
					Rect: platform.Rect{X: 240, Y: 20, W: 160, H: 160},
					Clip: platform.Rect{X: 240, Y: 20, W: 160, H: 160},
				}
				c1, b1 := webViewPlacement(spec1.Rect, spec1.Clip, scale)
				c2, b2 := webViewPlacement(spec2.Rect, spec2.Clip, scale)
				placeChild(child1, c1, rect{}, 0, true)
				placeChild(child2, c2, rect{}, 0, true)
				h1.spec, h1.applied = spec1, spec1
				h1.placement = webPlacement{container: c1, bounds: b1, visible: true}
				h2.spec, h2.applied = spec2, spec2
				h2.placement = webPlacement{container: c2, bounds: b2, visible: true}
				mainWin.webSpecs = []platform.HostSpec{spec1, spec2}
				mainWin.webOrder = []uintptr{child1, child2}
				h1.session = webSession{phase: webPhaseReady}

				// Before postTerminationWork hides the container, markTerminated(false)
				// must not prematurely materialize fallback Pane or duplicate after recovery.
				h1.markTerminated(false)
				if h1.session.isReady() {
					reply = "ERR:markTerminated(false) left session ready\n"
					return
				}
				if !webHostLiveVisibleForUIA(h1) {
					reply = "ERR:webHostLiveVisibleForUIA returned false while container still visible\n"
					return
				}
				termTree := *wvTree
				termTree.Label = "Stage2B2 ChildHWND PreHideTerm"
				b.setRootWithSeq(&termTree, b.stagedSeq+1)
				b.Update()
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil {
					reply = "ERR:SetAccessibility before postTerminationWork hide materialized wv1 Pane\n"
					return
				}
				recEpoch, ok := h1.session.beginRecovery()
				if !ok || !h1.session.commitRecovery(recEpoch) {
					reply = "ERR:beginRecovery/commitRecovery failed\n"
					return
				}
				mainWin.layoutWebHosts(mainWin.webSpecs)
				b.Update()
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil {
					reply = "ERR:commitRecovery left duplicate wv1 Pane\n"
					return
				}
				// Now let postTerminationWork run and hide child1.
				h1.markTerminated(false)
			})
			deadline := time.Now().Add(5 * time.Second)
			hiddenDone := false
			for time.Now().Before(deadline) {
				postSync(func() {
					b := mainWin.ax.adapter.(*uiaBridge)
					if call(procIsWindowVisible, child1) == 0 && !h1.placement.visible &&
						!b.Pending() && !mainWin.ax.rootChanged && !mainWin.ax.updateNeeded && !p.axFlushPosted {
						hiddenDone = true
					}
				})
				if hiddenDone {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if !hiddenDone {
					reply = "ERR:timed out waiting for postTerminationWork to hide child1\n"
					return
				}
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] == nil {
					reply = "ERR:wv1 did not fall back to Pane after postTerminationWork hid container\n"
					return
				}
				mainWin.webSpecs = nil
			})
		case "HIDE_WIN_P13":
			postSync(func() {
				mainWin.Hide()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] == nil || b.tree.nodes[uiaNodeKey{id: "wv2"}] == nil {
					reply = "ERR:hidden mainWin did not fall back wv1/wv2 to Pane\n"
				}
			})
		case "ACTIVATE_WIN_P13":
			postSync(func() {
				mainWin.Activate()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil || b.tree.nodes[uiaNodeKey{id: "wv2"}] != nil {
					reply = "ERR:Activate did not omit live wv1/wv2\n"
				}
			})
		case "HIDE_CHILD1":
			postSync(func() {
				call(procShowWindow, child1, swHide)
				h1.placement.visible = false
				mainWin.notifyUIAWebHostsChanged()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] == nil {
					reply = "ERR:wv1 did not fall back to Pane when hidden\n"
				}
			})
		case "DESTROY_AND_RECREATE":
			postSync(func() {
				oldC1 := child1
				delete(mainWin.webHosts, "wv1")
				mainWin.webOrder = []uintptr{child2}
				call(procDestroyWindow, oldC1)
				// Verify IsWindow guard rejects a stale non-zero container with visible=true.
				if webHostLiveVisibleForUIA(&webHost{container: oldC1, session: webSession{phase: webPhaseReady}, placement: webPlacement{container: rect{0, 0, 10, 10}, visible: true}}) {
					reply = "ERR:webHostLiveVisibleForUIA accepted destroyed HWND\n"
					return
				}
				child1 = 0
				mainWin.notifyUIAWebHostsChanged()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] == nil {
					reply = "ERR:wv1 did not stay Pane after DestroyWindow\n"
					return
				}
				newC1, cErr := newWebContainer(p, mainWin.hwnd)
				if cErr != nil {
					reply = "ERR:" + cErr.Error() + "\n"
					return
				}
				child1 = newC1
				s := float64(mainWin.scale())
				bounds1 := rect{left: int32(20 * s), top: int32(20 * s), right: int32(220 * s), bottom: int32(180 * s)}
				placeChild(child1, bounds1, rect{}, 0, true)
				h1 = &webHost{
					w:         mainWin,
					spec:      platform.HostSpec{ID: "wv1", Kind: platform.HostWebView, Mode: platform.HostLive},
					container: child1,
					session:   webSession{phase: webPhaseReady},
					placement: webPlacement{container: bounds1, bounds: bounds1, visible: true},
				}
				mainWin.webHosts["wv1"] = h1
				mainWin.webOrder = []uintptr{child1, child2}
				mainWin.notifyUIAWebHostsChanged()
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				if b.tree.nodes[uiaNodeKey{id: "wv1"}] != nil {
					reply = "ERR:wv1 not omitted after recreate\n"
					return
				}
				reply = fmt.Sprintf("OK:%d\n", child1)
			})
		case "NOTIFY_BRANCHES":
			postSync(func() {
				b := mainWin.ax.adapter.(*uiaBridge)
				// Cover rootChanged, rootDirty, and no-webview early returns.
				mainWin.ax.rootChanged = true
				mainWin.notifyUIAWebHostsChanged()
				mainWin.ax.rootChanged = false
				b.rootDirty = true
				mainWin.notifyUIAWebHostsChanged()
				b.rootDirty = false
				noWV := &platform.AXNode{ID: "win", Role: "window", W: 500, H: 360, Checked: -1}
				mainWin.SetAccessibility(noWV)
			})
			if errMsg := waitFlushed(); errMsg != "" {
				reply = errMsg
				break
			}
			postSync(func() {
				mainWin.notifyUIAWebHostsChanged()
			})
		}
		_, _ = io.WriteString(stdin, reply)
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()

	closed := make(chan struct{})
	p.Post(func() {
		if child1 != 0 {
			call(procDestroyWindow, child1)
		}
		if child2 != 0 {
			call(procDestroyWindow, child2)
		}
		if mainWin != nil {
			mainWin.webHosts = nil
			mainWin.webOrder = nil
			mainWin.Close()
		}
		p.Quit()
		close(closed)
	})
	<-closed
	if err := <-errCh; err != nil {
		t.Fatalf("plat.Run error: %v", err)
	}
	if clientErr != nil {
		t.Fatalf("ChildHWND subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	uiaDrainPools(t)
	if active, qLen, qQuar := uiaNodePool.activeCount(), p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); active != 0 || qLen != 0 || qQuar != 0 {
		t.Fatalf("leak after ChildHWND dedup: active=%d queue=%d quarantine=%d", active, qLen, qQuar)
	}
}

func runStage2B2ChildHWNDClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage2B2ChildFixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()

	rawWalker := stage2B2GetRawWalker(t, client)
	defer rawWalker.release()

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("ElementFromHandle: %v", err)
	}
	defer root.release()

	stdinReader := bufio.NewReader(os.Stdin)
	syncHost := func(tag string) string {
		t.Helper()
		fmt.Printf("SYNC:%s\n", tag)
		line, err := stdinReader.ReadString('\n')
		if err != nil {
			t.Fatalf("sync %s: %v (got %q)", tag, err, line)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ERR:") {
			t.Fatalf("host %s failed: %s", tag, line)
		}
		return line
	}

	// Initially hidden child HWNDs: wv1/wv2 degrade to leaf Panes without fake children.
	rawNodes := stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(rawNodes, "wv1") || !stage2B2HasAutoID(rawNodes, "wv2") || stage2B2HasAutoID(rawNodes, "wv-fake") {
		t.Fatalf("initial fallback mismatch: %+v", rawNodes)
	}
	if cnt := stage2B2CountHWND(rawNodes, fix.Child1); cnt != 0 {
		t.Fatalf("hidden child1 appeared %d times", cnt)
	}

	// Show child1: omitted from our tree and exposed exactly once as sibling HWND.
	syncHost("SHOW_CHILD1")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2HasAutoID(rawNodes, "wv1") {
		t.Fatalf("live wv1 still exposed as fallback Pane: %+v", rawNodes)
	}
	if cnt := stage2B2CountHWND(rawNodes, fix.Child1); cnt != 1 {
		t.Fatalf("live child1 hwnd count = %d, want 1 (nodes=%+v)", cnt, rawNodes)
	}

	syncHost("SHOW_BOTH_ZORDER")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2HasAutoID(rawNodes, "wv2") || stage2B2CountHWND(rawNodes, fix.Child2) != 1 || stage2B2CountHWND(rawNodes, fix.Child1) != 1 {
		t.Fatalf("dual live children mismatch: c1=%d c2=%d nodes=%+v",
			stage2B2CountHWND(rawNodes, fix.Child1), stage2B2CountHWND(rawNodes, fix.Child2), rawNodes)
	}
	idx1, idx2 := -1, -1
	for i, n := range rawNodes {
		if n.NativeHWND == int32(fix.Child1) {
			idx1 = i
		}
		if n.NativeHWND == int32(fix.Child2) {
			idx2 = i
		}
	}
	if idx1 < 0 || idx2 < 0 || idx2 >= idx1 {
		t.Fatalf("dual child HWND Z-order mismatch: child2 idx=%d, child1 idx=%d (child2 placed on top)", idx2, idx1)
	}

	syncHost("CHECK_FOCUS_MUTEX")

	// P1-3: Hide() falls back to Pane while placement.visible stays true; Activate() re-omits.
	syncHost("HIDE_WIN_P13")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(rawNodes, "wv1") || !stage2B2HasAutoID(rawNodes, "wv2") {
		t.Fatalf("Hide() did not restore fallback Panes: %+v", rawNodes)
	}
	syncHost("ACTIVATE_WIN_P13")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2HasAutoID(rawNodes, "wv1") || stage2B2HasAutoID(rawNodes, "wv2") ||
		stage2B2CountHWND(rawNodes, fix.Child1) != 1 || stage2B2CountHWND(rawNodes, fix.Child2) != 1 {
		t.Fatalf("Activate() left duplicate fallback Panes: c1=%d c2=%d nodes=%+v",
			stage2B2CountHWND(rawNodes, fix.Child1), stage2B2CountHWND(rawNodes, fix.Child2), rawNodes)
	}

	// R2 P1-1: external ShowWindow(SW_HIDE/SW_SHOW) driven by WM_WINDOWPOSCHANGED.
	syncHost("EXT_SHOWWINDOW_HIDE")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(rawNodes, "wv1") || !stage2B2HasAutoID(rawNodes, "wv2") {
		t.Fatalf("external SW_HIDE did not restore fallback Panes: %+v", rawNodes)
	}
	syncHost("EXT_SHOWWINDOW_SHOW")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2HasAutoID(rawNodes, "wv1") || stage2B2HasAutoID(rawNodes, "wv2") ||
		stage2B2CountHWND(rawNodes, fix.Child1) != 1 || stage2B2CountHWND(rawNodes, fix.Child2) != 1 {
		t.Fatalf("external SW_SHOW left duplicate fallback Panes: c1=%d c2=%d nodes=%+v",
			stage2B2CountHWND(rawNodes, fix.Child1), stage2B2CountHWND(rawNodes, fix.Child2), rawNodes)
	}

	syncHost("HIDE_CHILD1")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(rawNodes, "wv1") || stage2B2CountHWND(rawNodes, fix.Child1) != 0 {
		t.Fatalf("hidden child1 did not revert to Pane: c1=%d nodes=%+v", stage2B2CountHWND(rawNodes, fix.Child1), rawNodes)
	}

	reply := syncHost("DESTROY_AND_RECREATE")
	var newC1 uintptr
	if _, err := fmt.Sscanf(reply, "OK:%d", &newC1); err != nil || newC1 == 0 {
		t.Fatalf("bad recreate reply %q: %v", reply, err)
	}
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if stage2B2HasAutoID(rawNodes, "wv1") || stage2B2CountHWND(rawNodes, newC1) != 1 {
		t.Fatalf("recreated child1 mismatch: newC1=%#x count=%d nodes=%+v", newC1, stage2B2CountHWND(rawNodes, newC1), rawNodes)
	}
	if newC1 != fix.Child1 && stage2B2CountHWND(rawNodes, fix.Child1) != 0 {
		t.Fatalf("destroyed old child1 %#x lingered in UIA tree", fix.Child1)
	}

	// R2 P1-2: markTerminated(false) keeps wv1 omitted until postTerminationWork hides child1.
	syncHost("TERM_RECOVERY_P12")
	rawNodes = stage2B2WalkWithWalker(rawWalker, root)
	if !stage2B2HasAutoID(rawNodes, "wv1") || stage2B2CountHWND(rawNodes, newC1) != 0 {
		t.Fatalf("postTerminationWork did not revert wv1 to Pane: c1=%d nodes=%+v",
			stage2B2CountHWND(rawNodes, newC1), rawNodes)
	}

	syncHost("NOTIFY_BRANCHES")
}
