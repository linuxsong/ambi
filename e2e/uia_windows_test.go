//go:build windows

package e2e

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/e2e/uiafixture"
	"golang.org/x/sys/windows"
)

// ---- Zero-new-dependency pure-Go COM UIA3 out-of-process client ----

var (
	uiaOle32             = windows.NewLazySystemDLL("ole32.dll")
	uiaOleAut32          = windows.NewLazySystemDLL("oleaut32.dll")
	uiaUser32            = windows.NewLazySystemDLL("user32.dll")
	procUIACoInitEx      = uiaOle32.NewProc("CoInitializeEx")
	procUIACoUninit      = uiaOle32.NewProc("CoUninitialize")
	procUIACoCreate      = uiaOle32.NewProc("CoCreateInstance")
	procUIASysAllocStr   = uiaOleAut32.NewProc("SysAllocString")
	procUIASysFreeStr    = uiaOleAut32.NewProc("SysFreeString")
	procUIASysStrLen     = uiaOleAut32.NewProc("SysStringLen")
	procUIAFindWindowW   = uiaUser32.NewProc("FindWindowW")
	procUIAPostMessageW  = uiaUser32.NewProc("PostMessageW")
	procUIAGetForeground = uiaUser32.NewProc("GetForegroundWindow")

	clsidE2ECUIAutomation8  = windows.GUID{Data1: 0xe22ad333, Data2: 0xb25f, Data3: 0x460c, Data4: [8]byte{0x83, 0xd0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xc9}}
	clsidE2ECUIAutomation   = windows.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidE2EIUIAutomation     = windows.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	iidE2EInvokePattern     = windows.GUID{Data1: 0xfb377fbe, Data2: 0x8ea6, Data3: 0x46d5, Data4: [8]byte{0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59}}
	iidE2EValuePattern      = windows.GUID{Data1: 0xa94cd8b1, Data2: 0x0844, Data3: 0x4cd6, Data4: [8]byte{0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9}}
	iidE2ETogglePattern     = windows.GUID{Data1: 0x94cf8058, Data2: 0x9b8d, Data3: 0x4ab9, Data4: [8]byte{0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70}}
	iidE2ERangeValuePattern = windows.GUID{Data1: 0x59213f4f, Data2: 0x7346, Data3: 0x49e5, Data4: [8]byte{0xb1, 0x20, 0x80, 0x55, 0x59, 0x87, 0xa1, 0x48}}
)

const (
	uiaE2EButton   int32 = 50000
	uiaE2ECheckBox int32 = 50002
	uiaE2EEdit     int32 = 50004
	uiaE2ESlider   int32 = 50015
	uiaE2EText     int32 = 50020

	uiaE2EPatternInvoke     uintptr = 10000
	uiaE2EPatternValue      uintptr = 10002
	uiaE2EPatternRangeValue uintptr = 10003
	uiaE2EPatternToggle     uintptr = 10015

	uiaE2EToggleOff int32 = 0
	uiaE2EToggleOn  int32 = 1

	e2eHRPointer uint32 = 0x80004003

	e2eCOMRelease         = 2
	e2eUIAElemFromHandle  = 6
	e2eUIAControlWalker   = 14
	e2eWalkerFirstChild   = 4
	e2eWalkerNextSibling  = 6
	e2eElemSetFocus       = 3
	e2eElemGetPatternAs   = 14
	e2eElemControlType    = 21
	e2eElemName           = 23
	e2eElemHasFocus       = 26
	e2eElemIsEnabled      = 28
	e2eElemIsPassword     = 35
	e2eElemBoundingRect   = 43
	e2eInvokeMethod       = 3
	e2eValueSetValue      = 3
	e2eValueCurrentValue  = 4
	e2eValueIsReadOnly    = 5
	e2eToggleMethod       = 3
	e2eToggleCurrentState = 4
	e2eRangeSetValue      = 3
	e2eRangeCurrentValue  = 4
	e2eRangeCurrentMax    = 6
	e2eRangeCurrentMin    = 7
)

type uiaCOMObj uintptr

type uiaWinRect struct {
	left, top, right, bottom int32
}

func uiaAddrPointer(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

//go:uintptrescapes
func (o uiaCOMObj) call(method int, args ...uintptr) uint32 {
	if o == 0 {
		return e2eHRPointer
	}
	vtable := *(*uintptr)(uiaAddrPointer(uintptr(o)))
	fn := *(*uintptr)(uiaAddrPointer(vtable + uintptr(method)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(o)}, args...)...)
	return uint32(r)
}

func (o uiaCOMObj) release() {
	if o != 0 {
		o.call(e2eCOMRelease)
	}
}

func uiaHRFailed(hr uint32) bool { return int32(hr) < 0 }

type uiaE2EClient struct {
	auto   uiaCOMObj
	walker uiaCOMObj
	uninit bool
}

func newUIAE2EClient(t *testing.T) *uiaE2EClient {
	t.Helper()
	runtime.LockOSThread()
	const (
		coinitMultithreaded = 0
		clsctxInprocServer  = 1
		rpcEChangedMode     = 0x80010106
	)
	r, _, _ := procUIACoInitEx.Call(0, coinitMultithreaded)
	hr := uint32(r)
	uninit := false
	if hr != rpcEChangedMode {
		if uiaHRFailed(hr) {
			runtime.UnlockOSThread()
			t.Fatalf("CoInitializeEx(MTA): %#x", hr)
		}
		uninit = true
	}
	var auto uiaCOMObj
	r, _, _ = procUIACoCreate.Call(
		uintptr(unsafe.Pointer(&clsidE2ECUIAutomation8)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidE2EIUIAutomation)), uintptr(unsafe.Pointer(&auto)))
	hr = uint32(r)
	if uiaHRFailed(hr) {
		r, _, _ = procUIACoCreate.Call(
			uintptr(unsafe.Pointer(&clsidE2ECUIAutomation)), 0, clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidE2EIUIAutomation)), uintptr(unsafe.Pointer(&auto)))
		hr = uint32(r)
	}
	if uiaHRFailed(hr) || auto == 0 {
		if uninit {
			procUIACoUninit.Call()
		}
		runtime.UnlockOSThread()
		t.Fatalf("CoCreateInstance(CUIAutomation): %#x", hr)
	}
	var walker uiaCOMObj
	if hr := auto.call(e2eUIAControlWalker, uintptr(unsafe.Pointer(&walker))); uiaHRFailed(hr) || walker == 0 {
		auto.release()
		if uninit {
			procUIACoUninit.Call()
		}
		runtime.UnlockOSThread()
		t.Fatalf("ControlViewWalker: %#x", hr)
	}
	return &uiaE2EClient{auto: auto, walker: walker, uninit: uninit}
}

func (c *uiaE2EClient) close() {
	if c == nil {
		return
	}
	c.walker.release()
	c.auto.release()
	if c.uninit {
		procUIACoUninit.Call()
	}
	runtime.UnlockOSThread()
}

func (c *uiaE2EClient) elementFromHandle(hwnd uintptr) (uiaCOMObj, error) {
	var elem uiaCOMObj
	hr := c.auto.call(e2eUIAElemFromHandle, hwnd, uintptr(unsafe.Pointer(&elem)))
	if uiaHRFailed(hr) || elem == 0 {
		return 0, fmt.Errorf("ElementFromHandle(%#x): %#x", hwnd, hr)
	}
	return elem, nil
}

func e2eDecodeBSTR(bstr uintptr) string {
	if bstr == 0 {
		return ""
	}
	defer procUIASysFreeStr.Call(bstr)
	n, _, _ := procUIASysStrLen.Call(bstr)
	if n == 0 {
		return ""
	}
	return string(utf16.Decode(unsafe.Slice((*uint16)(uiaAddrPointer(bstr)), n)))
}

func e2eAllocBSTR(s string) (uintptr, error) {
	u, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return 0, err
	}
	b, _, _ := procUIASysAllocStr.Call(uintptr(unsafe.Pointer(u)))
	if b == 0 {
		return 0, fmt.Errorf("SysAllocString(%q) failed", s)
	}
	return b, nil
}

func e2eGetPattern(elem uiaCOMObj, patternID uintptr, iid *windows.GUID) uiaCOMObj {
	if elem == 0 {
		return 0
	}
	var pat uiaCOMObj
	if uiaHRFailed(elem.call(e2eElemGetPatternAs, patternID, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&pat)))) {
		return 0
	}
	return pat
}

func e2eRangeSetFloat(pat uiaCOMObj, value float64) uint32 {
	if pat == 0 {
		return e2eHRPointer
	}
	vtable := *(*uintptr)(uiaAddrPointer(uintptr(pat)))
	fnAddr := *(*uintptr)(uiaAddrPointer(vtable + uintptr(e2eRangeSetValue)*unsafe.Sizeof(uintptr(0))))
	var fn func(uintptr, float64) uint32
	purego.RegisterFunc(&fn, fnAddr)
	return fn(uintptr(pat), value)
}

type e2eUIANode struct {
	elem        uiaCOMObj
	controlType int32
	name        string
	enabled     bool
	focused     bool
	password    bool
	bounds      uiaWinRect
	hasValue    bool
	value       string
	hasToggle   bool
	toggleState int32
	hasRange    bool
	rangeValue  float64
	rangeMin    float64
	rangeMax    float64
}

func (c *uiaE2EClient) inspect(el uiaCOMObj) e2eUIANode {
	n := e2eUIANode{elem: el}
	var ct int32
	if !uiaHRFailed(el.call(e2eElemControlType, uintptr(unsafe.Pointer(&ct)))) {
		n.controlType = ct
	}
	var name uintptr
	if !uiaHRFailed(el.call(e2eElemName, uintptr(unsafe.Pointer(&name)))) {
		n.name = e2eDecodeBSTR(name)
	}
	var b int32
	if !uiaHRFailed(el.call(e2eElemIsEnabled, uintptr(unsafe.Pointer(&b)))) {
		n.enabled = b != 0
	}
	if !uiaHRFailed(el.call(e2eElemHasFocus, uintptr(unsafe.Pointer(&b)))) {
		n.focused = b != 0
	}
	if !uiaHRFailed(el.call(e2eElemIsPassword, uintptr(unsafe.Pointer(&b)))) {
		n.password = b != 0
	}
	var r uiaWinRect
	if !uiaHRFailed(el.call(e2eElemBoundingRect, uintptr(unsafe.Pointer(&r)))) {
		n.bounds = r
	}
	if pat := e2eGetPattern(el, uiaE2EPatternValue, &iidE2EValuePattern); pat != 0 {
		n.hasValue = true
		var val uintptr
		if !uiaHRFailed(pat.call(e2eValueCurrentValue, uintptr(unsafe.Pointer(&val)))) {
			n.value = e2eDecodeBSTR(val)
		}
		pat.release()
	}
	if pat := e2eGetPattern(el, uiaE2EPatternToggle, &iidE2ETogglePattern); pat != 0 {
		n.hasToggle = true
		var st int32
		if !uiaHRFailed(pat.call(e2eToggleCurrentState, uintptr(unsafe.Pointer(&st)))) {
			n.toggleState = st
		}
		pat.release()
	}
	if pat := e2eGetPattern(el, uiaE2EPatternRangeValue, &iidE2ERangeValuePattern); pat != 0 {
		n.hasRange = true
		var v, mn, mx float64
		if !uiaHRFailed(pat.call(e2eRangeCurrentValue, uintptr(unsafe.Pointer(&v)))) {
			n.rangeValue = v
		}
		if !uiaHRFailed(pat.call(e2eRangeCurrentMin, uintptr(unsafe.Pointer(&mn)))) {
			n.rangeMin = mn
		}
		if !uiaHRFailed(pat.call(e2eRangeCurrentMax, uintptr(unsafe.Pointer(&mx)))) {
			n.rangeMax = mx
		}
		pat.release()
	}
	return n
}

func (c *uiaE2EClient) walk(root uiaCOMObj) ([]e2eUIANode, func()) {
	var owned []uiaCOMObj
	var out []e2eUIANode
	var visit func(el uiaCOMObj, depth int)
	visit = func(el uiaCOMObj, depth int) {
		if el == 0 || depth > 32 {
			return
		}
		out = append(out, c.inspect(el))
		var child uiaCOMObj
		if uiaHRFailed(c.walker.call(e2eWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			owned = append(owned, child)
			visit(child, depth+1)
			var next uiaCOMObj
			if uiaHRFailed(c.walker.call(e2eWalkerNextSibling, uintptr(child), uintptr(unsafe.Pointer(&next)))) {
				break
			}
			child = next
		}
	}
	visit(root, 0)
	return out, func() {
		for _, o := range owned {
			o.release()
		}
	}
}

func formatE2EUIATree(nodes []e2eUIANode) string {
	var b strings.Builder
	for i, n := range nodes {
		fmt.Fprintf(&b, "[%d] ct=%d name=%q enabled=%v focused=%v pwd=%v bounds=(%d,%d,%d,%d) val=(%v:%q) toggle=(%v:%d) range=(%v:%.1f[%.1f..%.1f])\n",
			i, n.controlType, n.name, n.enabled, n.focused, n.password,
			n.bounds.left, n.bounds.top, n.bounds.right, n.bounds.bottom,
			n.hasValue, n.value, n.hasToggle, n.toggleState,
			n.hasRange, n.rangeValue, n.rangeMin, n.rangeMax)
	}
	return b.String()
}

func dumpE2EUIAArtifact(name, content string) {
	dir := os.Getenv("AMBI_VM_ARTIFACTS")
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}

func findAmbiWindowHWND(t *testing.T, title string) uintptr {
	t.Helper()
	cls := windows.StringToUTF16Ptr("AmbiWindow")
	wTitle := windows.StringToUTF16Ptr(title)
	deadline := time.Now().Add(10 * time.Second)
	for {
		hwnd, _, _ := procUIAFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(wTitle)))
		if hwnd != 0 {
			return hwnd
		}
		if time.Now().After(deadline) {
			t.Fatalf("could not find AmbiWindow %q", title)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestWindowsUIA3OutOfProcessAcceptance starts a real ambi UI application in a
// separate process and validates full Windows UIA3 interoperability via COM
// IUIAutomation::ElementFromHandle (avoiding same-process STA deadlocks).
func TestWindowsUIA3OutOfProcessAcceptance(t *testing.T) {
	a := start(t, "e2e/testdata/uia")
	a.hello(t)
	obs := a.observe(t)
	if obs.Tree.Find("apply") == nil {
		t.Fatal("uia fixture did not render initial controls")
	}

	title := fmt.Sprintf("Ambi UIA fixture %d", a.cmd.Process.Pid)
	hwnd := findAmbiWindowHWND(t, title)
	// Ask the target process itself to activate its window rather than relying
	// on cross-process SetForegroundWindow (which can be blocked by Windows'
	// foreground lock timeout).
	if _, err := a.c.Invoke(agent.InvokeParams{Action: uiafixture.ActivateAction.Name()}); err != nil {
		t.Fatalf("invoke %s: %v", uiafixture.ActivateAction.Name(), err)
	}

	client := newUIAE2EClient(t)
	defer client.close()

	root, err := client.elementFromHandle(hwnd)
	if err != nil {
		t.Fatal(err)
	}
	defer root.release()

	waitFor := func(desc string, pred func([]e2eUIANode) bool) []e2eUIANode {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		var last string
		for {
			nodes, free := client.walk(root)
			if pred(nodes) {
				out := append([]e2eUIANode(nil), nodes...)
				for i := range out {
					out[i].elem = 0
				}
				free()
				return out
			}
			last = formatE2EUIATree(nodes)
			free()
			if time.Now().After(deadline) {
				fg, _, _ := procUIAGetForeground.Call()
				diag := fmt.Sprintf("hwnd=%#x foreground=%#x\n%s", hwnd, fg, last)
				dumpE2EUIAArtifact("e2e-uia-tree.log", diag)
				t.Fatalf("timed out waiting for %s (hwnd=%#x foreground=%#x); last UIA tree:\n%s", desc, hwnd, fg, last)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 1. Verify initial UIA3 tree (Role, Name, Value, State, Bounds, Password masking).
	initial := waitFor("initial e2e controls", func(nodes []e2eUIANode) bool {
		var apply, blocked, sync, notes, secret, volume bool
		for _, n := range nodes {
			switch {
			case n.name == "Apply" && n.controlType == uiaE2EButton:
				apply = true
			case n.name == "Blocked" && n.controlType == uiaE2EButton:
				blocked = true
			case n.name == "Enable sync" && n.controlType == uiaE2ECheckBox:
				sync = true
			case n.name == "Notes" && n.controlType == uiaE2EEdit:
				notes = true
			case n.name == "Secret" && n.controlType == uiaE2EEdit:
				secret = true
			case n.name == "Volume" && n.controlType == uiaE2ESlider:
				volume = true
			}
		}
		return apply && blocked && sync && notes && secret && volume
	})
	var sawApply, sawBlocked, sawSync, sawNotes, sawSecret, sawVolume bool
	for _, n := range initial {
		switch n.name {
		case "Apply":
			sawApply = true
			if !n.enabled || n.bounds.right <= n.bounds.left || n.bounds.bottom <= n.bounds.top {
				t.Errorf("Apply unexpected attributes: %+v", n)
			}
		case "Blocked":
			sawBlocked = true
			if n.enabled {
				t.Errorf("Blocked button expected disabled, got enabled")
			}
		case "Enable sync":
			sawSync = true
			if !n.hasToggle || n.toggleState != uiaE2EToggleOff {
				t.Errorf("Enable sync expected ToggleOff, got has=%v state=%d", n.hasToggle, n.toggleState)
			}
		case "Notes":
			sawNotes = true
			if !n.hasValue || n.value != "initial" {
				t.Errorf("Notes expected %q, got has=%v val=%q", "initial", n.hasValue, n.value)
			}
		case "Secret":
			sawSecret = true
			if !n.password || strings.Contains(n.value, uiafixture.SecretPlaintext) {
				t.Errorf("Secret password field unsafe: pwd=%v val=%q", n.password, n.value)
			}
		case "Volume":
			sawVolume = true
			if !n.hasRange || math.Abs(n.rangeValue-35) > 0.5 || n.rangeMin != 0 || n.rangeMax != 100 {
				t.Errorf("Volume unexpected range: %+v", n)
			}
		}
	}
	if !sawApply || !sawBlocked || !sawSync || !sawNotes || !sawSecret || !sawVolume {
		t.Fatalf("missing initial e2e controls in UIA snapshot: apply=%v blocked=%v sync=%v notes=%v secret=%v volume=%v\n%s",
			sawApply, sawBlocked, sawSync, sawNotes, sawSecret, sawVolume, formatE2EUIATree(initial))
	}

	// 2. InvokePattern on Apply button -> verify UIA and Agent state both advance.
	nodes, free := client.walk(root)
	var applyEl uiaCOMObj
	for _, n := range nodes {
		if n.name == "Apply" && n.controlType == uiaE2EButton {
			applyEl = n.elem
			break
		}
	}
	if applyEl == 0 {
		free()
		t.Fatal("Apply button missing in UIA tree")
	}
	inv := e2eGetPattern(applyEl, uiaE2EPatternInvoke, &iidE2EInvokePattern)
	if inv == 0 {
		free()
		t.Fatal("Apply lacks InvokePattern")
	}
	hr := inv.call(e2eInvokeMethod)
	inv.release()
	free()
	if uiaHRFailed(hr) {
		t.Fatalf("Apply Invoke: %#x", hr)
	}
	waitFor("Clicks: 1 in UIA", func(nodes []e2eUIANode) bool {
		for _, n := range nodes {
			if n.name == "Clicks: 1" {
				return true
			}
		}
		return false
	})
	if st := a.observe(t).Tree.Find("status"); st == nil || st.Label != "Clicks: 1" {
		t.Fatalf("Agent status after UIA Invoke = %+v, want Clicks: 1", st)
	}

	// 3. TogglePattern on Checkbox -> verify UIA ToggleOn and Agent Checked=1.
	nodes, free = client.walk(root)
	var syncEl uiaCOMObj
	for _, n := range nodes {
		if n.name == "Enable sync" && n.controlType == uiaE2ECheckBox {
			syncEl = n.elem
			break
		}
	}
	if syncEl == 0 {
		free()
		t.Fatal("Enable sync checkbox missing in UIA tree")
	}
	tog := e2eGetPattern(syncEl, uiaE2EPatternToggle, &iidE2ETogglePattern)
	if tog == 0 {
		free()
		t.Fatal("Enable sync lacks TogglePattern")
	}
	hr = tog.call(e2eToggleMethod)
	tog.release()
	free()
	if uiaHRFailed(hr) {
		t.Fatalf("Enable sync Toggle: %#x", hr)
	}
	waitFor("Enable sync ToggleOn", func(nodes []e2eUIANode) bool {
		for _, n := range nodes {
			if n.name == "Enable sync" && n.hasToggle && n.toggleState == uiaE2EToggleOn {
				return true
			}
		}
		return false
	})

	// 4. SetFocus + ValuePattern.SetValue on Notes TextField.
	nodes, free = client.walk(root)
	var notesEl uiaCOMObj
	for _, n := range nodes {
		if n.name == "Notes" && n.controlType == uiaE2EEdit {
			notesEl = n.elem
			break
		}
	}
	if notesEl == 0 {
		free()
		t.Fatal("Notes edit missing in UIA tree")
	}
	_ = notesEl.call(e2eElemSetFocus)
	free()
	waitFor("Notes focused", func(nodes []e2eUIANode) bool {
		for _, n := range nodes {
			if n.name == "Notes" && n.focused {
				return true
			}
		}
		return false
	})
	nodes, free = client.walk(root)
	notesEl = 0
	for _, n := range nodes {
		if n.name == "Notes" && n.controlType == uiaE2EEdit {
			notesEl = n.elem
			break
		}
	}
	if notesEl == 0 {
		free()
		t.Fatal("Notes edit missing in UIA tree after SetFocus")
	}
	valPat := e2eGetPattern(notesEl, uiaE2EPatternValue, &iidE2EValuePattern)
	if valPat == 0 {
		free()
		t.Fatal("Notes lacks ValuePattern")
	}
	bstr, err := e2eAllocBSTR("Hello UIA3")
	if err != nil {
		valPat.release()
		free()
		t.Fatal(err)
	}
	hr = valPat.call(e2eValueSetValue, bstr)
	procUIASysFreeStr.Call(bstr)
	valPat.release()
	free()
	if uiaHRFailed(hr) {
		t.Fatalf("Notes ValuePattern.SetValue: %#x", hr)
	}
	waitFor("Notes updated to Hello UIA3", func(nodes []e2eUIANode) bool {
		for _, n := range nodes {
			if n.name == "Notes" && n.hasValue && n.value == "Hello UIA3" {
				return true
			}
		}
		return false
	})
	if field := a.observe(t).Tree.Find("notes"); field == nil || field.Value != "Hello UIA3" {
		t.Fatalf("Agent notes after UIA SetValue = %+v, want Hello UIA3", field)
	}

	// 5. RangeValuePattern.SetValue on Volume Slider.
	nodes, free = client.walk(root)
	var volEl uiaCOMObj
	for _, n := range nodes {
		if n.name == "Volume" && n.controlType == uiaE2ESlider {
			volEl = n.elem
			break
		}
	}
	if volEl == 0 {
		free()
		t.Fatal("Volume slider missing in UIA tree")
	}
	rangePat := e2eGetPattern(volEl, uiaE2EPatternRangeValue, &iidE2ERangeValuePattern)
	if rangePat == 0 {
		free()
		t.Fatal("Volume lacks RangeValuePattern")
	}
	hr = e2eRangeSetFloat(rangePat, 80.0)
	rangePat.release()
	free()
	if uiaHRFailed(hr) {
		t.Fatalf("Volume RangeValue.SetValue: %#x", hr)
	}
	waitFor("Volume updated to 80", func(nodes []e2eUIANode) bool {
		for _, n := range nodes {
			if n.name == "Volume" && n.hasRange && math.Abs(n.rangeValue-80.0) < 0.5 {
				return true
			}
		}
		return false
	})

	// 6. Close the child window cleanly via WM_CLOSE and verify zero-crash exit
	// using app's single shared cmd.Wait goroutine.
	const wmClose = 0x0010
	procUIAPostMessageW.Call(hwnd, wmClose, 0, 0)
	err, exited := a.wait(10 * time.Second)
	if !exited {
		t.Fatal("uia fixture did not exit cleanly after WM_CLOSE")
	}
	if err != nil {
		t.Fatalf("uia fixture exited with error on WM_CLOSE: %v", err)
	}
}
