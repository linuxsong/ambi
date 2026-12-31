//go:build windows

package win32

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const win32UIAClientFixtureEnv = "AMBI_WIN32_UIA_CLIENT_FIXTURE"

type win32UIAClientFixture struct {
	HWND uintptr `json:"hwnd"`
}

// ---- Minimal zero-new-dependency pure-Go COM UIA3 client ----

var (
	uiaOleAut32         = windows.NewLazySystemDLL("oleaut32.dll")
	procSysAllocString  = uiaOleAut32.NewProc("SysAllocString")
	procSysFreeString   = uiaOleAut32.NewProc("SysFreeString")
	procSysStringLen    = uiaOleAut32.NewProc("SysStringLen")
	clsidCUIAutomation8 = windows.GUID{Data1: 0xe22ad333, Data2: 0xb25f, Data3: 0x460c, Data4: [8]byte{0x83, 0xd0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xc9}}
	clsidCUIAutomation  = windows.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidIUIAutomation    = windows.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	iidUIAInvokePattern = windows.GUID{Data1: 0xfb377fbe, Data2: 0x8ea6, Data3: 0x46d5, Data4: [8]byte{0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59}}
	iidUIAValuePattern  = windows.GUID{Data1: 0xa94cd8b1, Data2: 0x0844, Data3: 0x4cd6, Data4: [8]byte{0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9}}
	iidUIATogglePattern = windows.GUID{Data1: 0x94cf8058, Data2: 0x9b8d, Data3: 0x4ab9, Data4: [8]byte{0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70}}
	iidUIARangePattern  = windows.GUID{Data1: 0x59213f4f, Data2: 0x7346, Data3: 0x49e5, Data4: [8]byte{0xb1, 0x20, 0x80, 0x55, 0x59, 0x87, 0xa1, 0x48}}
)

const (
	uiaControlButton   int32 = 50000
	uiaControlCheckBox int32 = 50002
	uiaControlEdit     int32 = 50004
	uiaControlSlider   int32 = 50015
	uiaControlText     int32 = 50020
	uiaControlWindow   int32 = 50032

	uiaPatternInvoke     uintptr = 10000
	uiaPatternValue      uintptr = 10002
	uiaPatternRangeValue uintptr = 10003
	uiaPatternToggle     uintptr = 10015

	uiaToggleOff int32 = 0
	uiaToggleOn  int32 = 1

	// IUIAutomation vtable indices
	uiaVtblElementFromHandle = 6
	uiaVtblControlViewWalker = 14

	// IUIAutomationTreeWalker vtable indices
	uiaWalkerFirstChild  = 4
	uiaWalkerNextSibling = 6

	// IUIAutomationElement vtable indices
	uiaElemSetFocus          = 3
	uiaElemGetPatternAs      = 14
	uiaElemControlType       = 21
	uiaElemName              = 23
	uiaElemHasKeyboardFocus  = 26
	uiaElemIsFocusable       = 27
	uiaElemIsEnabled         = 28
	uiaElemIsPassword        = 35
	uiaElemBoundingRectangle = 43

	// Pattern vtable indices
	uiaInvokeMethod           = 3
	uiaValueSetValue          = 3
	uiaValueCurrentValue      = 4
	uiaValueCurrentIsReadOnly = 5
	uiaToggleMethod           = 3
	uiaToggleCurrentState     = 4
	uiaRangeSetValue          = 3
	uiaRangeCurrentValue      = 4
	uiaRangeCurrentMaximum    = 6
	uiaRangeCurrentMinimum    = 7
)

type uiaClient struct {
	auto   comObject
	walker comObject
	uninit bool
}

func newUIAClient() (*uiaClient, error) {
	runtime.LockOSThread()
	if err := findProcs(comProcs); err != nil {
		runtime.UnlockOSThread()
		return nil, err
	}
	const coinitMultithreaded = 0
	hr := uint32(call(procCoInitializeEx, 0, coinitMultithreaded))
	uninit := false
	if hr != rpcEChangedMode {
		if failed(hr) {
			runtime.UnlockOSThread()
			return nil, hresultError("CoInitializeEx(MTA)", hr)
		}
		uninit = true
	}
	var auto comObject
	hr = uint32(call(procCoCreateInstance,
		uintptr(unsafe.Pointer(&clsidCUIAutomation8)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&auto))))
	if failed(hr) {
		hr = uint32(call(procCoCreateInstance,
			uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, clsctxInprocServer,
			uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&auto))))
	}
	if failed(hr) || auto == 0 {
		if uninit {
			call(procCoUninitialize)
		}
		runtime.UnlockOSThread()
		return nil, hresultError("CoCreateInstance(CUIAutomation)", hr)
	}
	var walker comObject
	hr = auto.call(uiaVtblControlViewWalker, uintptr(unsafe.Pointer(&walker)))
	if failed(hr) || walker == 0 {
		auto.release()
		if uninit {
			call(procCoUninitialize)
		}
		runtime.UnlockOSThread()
		return nil, hresultError("ControlViewWalker", hr)
	}
	return &uiaClient{auto: auto, walker: walker, uninit: uninit}, nil
}

func (c *uiaClient) close() {
	if c == nil {
		return
	}
	c.walker.release()
	c.auto.release()
	if c.uninit {
		call(procCoUninitialize)
	}
	runtime.UnlockOSThread()
}

func (c *uiaClient) elementFromHandle(hwnd uintptr) (comObject, error) {
	var elem comObject
	hr := c.auto.call(uiaVtblElementFromHandle, hwnd, uintptr(unsafe.Pointer(&elem)))
	if failed(hr) || elem == 0 {
		return 0, hresultError("ElementFromHandle", hr)
	}
	return elem, nil
}

func decodeBSTR(bstr uintptr) string {
	if bstr == 0 {
		return ""
	}
	defer call(procSysFreeString, bstr)
	n := uint32(call(procSysStringLen, bstr))
	if n == 0 {
		return ""
	}
	return string(utf16.Decode(unsafe.Slice((*uint16)(addrPointer(bstr)), n)))
}

func allocBSTR(s string) (uintptr, error) {
	u, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return 0, err
	}
	b := call(procSysAllocString, uintptr(unsafe.Pointer(u)))
	if b == 0 {
		return 0, fmt.Errorf("SysAllocString failed for %q", s)
	}
	return b, nil
}

type uiaNodeSnapshot struct {
	Elem        comObject
	ControlType int32
	Name        string
	Enabled     bool
	Focused     bool
	Focusable   bool
	Password    bool
	Bounds      rect
	HasValue    bool
	Value       string
	ReadOnly    bool
	HasToggle   bool
	ToggleState int32
	HasRange    bool
	RangeValue  float64
	RangeMin    float64
	RangeMax    float64
}

func (c *uiaClient) inspect(elem comObject) uiaNodeSnapshot {
	snap := uiaNodeSnapshot{Elem: elem}
	var ct int32
	if !failed(elem.call(uiaElemControlType, uintptr(unsafe.Pointer(&ct)))) {
		snap.ControlType = ct
	}
	var name uintptr
	if !failed(elem.call(uiaElemName, uintptr(unsafe.Pointer(&name)))) {
		snap.Name = decodeBSTR(name)
	}
	var b int32
	if !failed(elem.call(uiaElemIsEnabled, uintptr(unsafe.Pointer(&b)))) {
		snap.Enabled = b != 0
	}
	if !failed(elem.call(uiaElemHasKeyboardFocus, uintptr(unsafe.Pointer(&b)))) {
		snap.Focused = b != 0
	}
	if !failed(elem.call(uiaElemIsFocusable, uintptr(unsafe.Pointer(&b)))) {
		snap.Focusable = b != 0
	}
	if !failed(elem.call(uiaElemIsPassword, uintptr(unsafe.Pointer(&b)))) {
		snap.Password = b != 0
	}
	var r rect
	if !failed(elem.call(uiaElemBoundingRectangle, uintptr(unsafe.Pointer(&r)))) {
		snap.Bounds = r
	}
	if pat := uiaPattern(elem, uiaPatternValue, &iidUIAValuePattern); pat != 0 {
		snap.HasValue = true
		var val uintptr
		if !failed(pat.call(uiaValueCurrentValue, uintptr(unsafe.Pointer(&val)))) {
			snap.Value = decodeBSTR(val)
		}
		var ro int32
		if !failed(pat.call(uiaValueCurrentIsReadOnly, uintptr(unsafe.Pointer(&ro)))) {
			snap.ReadOnly = ro != 0
		}
		pat.release()
	}
	if pat := uiaPattern(elem, uiaPatternToggle, &iidUIATogglePattern); pat != 0 {
		snap.HasToggle = true
		var st int32
		if !failed(pat.call(uiaToggleCurrentState, uintptr(unsafe.Pointer(&st)))) {
			snap.ToggleState = st
		}
		pat.release()
	}
	if pat := uiaPattern(elem, uiaPatternRangeValue, &iidUIARangePattern); pat != 0 {
		snap.HasRange = true
		var v, mn, mx float64
		if !failed(pat.call(uiaRangeCurrentValue, uintptr(unsafe.Pointer(&v)))) {
			snap.RangeValue = v
		}
		if !failed(pat.call(uiaRangeCurrentMinimum, uintptr(unsafe.Pointer(&mn)))) {
			snap.RangeMin = mn
		}
		if !failed(pat.call(uiaRangeCurrentMaximum, uintptr(unsafe.Pointer(&mx)))) {
			snap.RangeMax = mx
		}
		pat.release()
	}
	return snap
}

func uiaPattern(elem comObject, patternID uintptr, iid *windows.GUID) comObject {
	if elem == 0 {
		return 0
	}
	var pat comObject
	hr := elem.call(uiaElemGetPatternAs, patternID, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&pat)))
	if failed(hr) {
		return 0
	}
	return pat
}

func uiaRangeSetFloat(pat comObject, val float64) uint32 {
	if pat == 0 {
		return hrPointer
	}
	vtable := *(*uintptr)(addrPointer(uintptr(pat)))
	fnAddr := *(*uintptr)(addrPointer(vtable + uintptr(uiaRangeSetValue)*unsafe.Sizeof(uintptr(0))))
	var fn func(uintptr, float64) uint32
	purego.RegisterFunc(&fn, fnAddr)
	return fn(uintptr(pat), val)
}

func (c *uiaClient) walkAll(root comObject) ([]uiaNodeSnapshot, func()) {
	var owned []comObject
	var out []uiaNodeSnapshot
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || depth > 32 {
			return
		}
		out = append(out, c.inspect(el))
		var child comObject
		if failed(c.walker.call(uiaWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			owned = append(owned, child)
			visit(child, depth+1)
			var next comObject
			if failed(c.walker.call(uiaWalkerNextSibling, uintptr(child), uintptr(unsafe.Pointer(&next)))) {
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

func formatUIATree(nodes []uiaNodeSnapshot) string {
	var b strings.Builder
	for i, n := range nodes {
		fmt.Fprintf(&b, "[%d] ct=%d name=%q enabled=%v focused=%v pwd=%v bounds=(%d,%d,%d,%d) val=(%v:%q ro=%v) toggle=(%v:%d) range=(%v:%.1f[%.1f..%.1f])\n",
			i, n.ControlType, n.Name, n.Enabled, n.Focused, n.Password,
			n.Bounds.left, n.Bounds.top, n.Bounds.right, n.Bounds.bottom,
			n.HasValue, n.Value, n.ReadOnly, n.HasToggle, n.ToggleState,
			n.HasRange, n.RangeValue, n.RangeMin, n.RangeMax)
	}
	return b.String()
}

func writeUIAArtifact(name, content string) {
	dir := os.Getenv("AMBI_VM_ARTIFACTS")
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}

// ---- Parent-side test handler ----

type win32AccessKitTestHandler struct {
	recorder
	mu           sync.Mutex
	w            *window
	pubChanges   int
	axBuilds     int
	clicks       int
	checked      bool
	text         string
	sliderVal    float64
	focusedID    string
	activeOnOpen bool
}

func (h *win32AccessKitTestHandler) AccessibilityPublicationChanged() {
	h.mu.Lock()
	h.pubChanges++
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *win32AccessKitTestHandler) Frame(platform.FrameInfo) {
	h.mu.Lock()
	w := h.w
	if w == nil || !w.PublishesAccessibility() {
		h.mu.Unlock()
		return
	}
	h.axBuilds++
	root := h.buildTreeLocked()
	h.mu.Unlock()
	w.SetAccessibility(root)
}

func (h *win32AccessKitTestHandler) buildTreeLocked() *platform.AXNode {
	var checkedVal int8
	if h.checked {
		checkedVal = 1
	}
	minV, maxV := 0.0, 100.0
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Ambi Win32 UIA Test", Checked: -1,
		X: 0, Y: 0, W: 480, H: 360,
		Children: []*platform.AXNode{
			{
				ID: "apply", Role: "button", Label: "Apply", Checked: -1,
				X: 20, Y: 20, W: 100, H: 32,
				Focused: h.focusedID == "apply",
				Actions: []string{"press", "focus"},
			},
			{
				ID: "blocked", Role: "button", Label: "Blocked", Checked: -1,
				X: 140, Y: 20, W: 100, H: 32,
				Disabled: true,
			},
			{
				ID: "sync", Role: "checkbox", Label: "Enable sync", Checked: checkedVal,
				X: 20, Y: 70, W: 140, H: 28,
				Focused: h.focusedID == "sync",
				Actions: []string{"toggle", "focus"},
			},
			{
				ID: "notes", Role: "textfield", Label: "Notes", Value: h.text, Checked: -1,
				X: 20, Y: 110, W: 240, H: 32,
				Focused: h.focusedID == "notes",
				Actions: []string{"focus", "set_value"},
			},
			{
				ID: "secret", Role: "textfield", Label: "Secret", Value: "top-secret-password", Secure: true, Checked: -1,
				X: 20, Y: 160, W: 240, H: 32,
				Focused: h.focusedID == "secret",
				Actions: []string{"focus"},
			},
			{
				ID: "volume", Role: "slider", Label: "Volume",
				Value: fmt.Sprintf("%.0f", h.sliderVal), Min: &minV, Max: &maxV, Checked: -1,
				X: 20, Y: 210, W: 240, H: 28,
				Focused: h.focusedID == "volume",
				Actions: []string{"focus", "set_value"},
			},
			{
				ID: "status", Role: "statictext", Label: fmt.Sprintf("clicks=%d", h.clicks), Checked: -1,
				X: 20, Y: 260, W: 240, H: 24,
			},
		},
	}
}

func (h *win32AccessKitTestHandler) AXAction(id, action string) {
	h.mu.Lock()
	switch {
	case id == "apply" && action == "press":
		h.clicks++
	case id == "sync" && action == "toggle":
		h.checked = !h.checked
	case action == "focus":
		h.focusedID = id
	}
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *win32AccessKitTestHandler) AXSetValue(id, value string) {
	h.mu.Lock()
	switch id {
	case "notes":
		h.text = value
	case "volume":
		var v float64
		if _, err := fmt.Sscanf(value, "%f", &v); err == nil {
			h.sliderVal = v
		}
	}
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *win32AccessKitTestHandler) AXTextTarget(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return id == "notes" && h.focusedID == "notes"
}

func (h *win32AccessKitTestHandler) TextState() (platform.TextState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.focusedID != "notes" {
		return platform.TextState{}, false
	}
	n := len(h.text)
	return platform.TextState{Text: h.text, SelStart: n, SelEnd: n, MarkStart: -1, MarkEnd: -1}, true
}

func (h *win32AccessKitTestHandler) TextLines(id string) (platform.AccessibleText, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id != "notes" || h.focusedID != "notes" {
		return platform.AccessibleText{}, false
	}
	text := h.text
	n := len(text)
	clusters := make([]int, 0, n)
	for range text {
		clusters = append(clusters, 1)
	}
	var wordStarts []int
	if n > 0 {
		wordStarts = []int{0}
	}
	return platform.AccessibleText{
		ID:    "notes",
		Text:  text,
		Caret: n, Anchor: n,
		Lines: []platform.TextLine{{
			ID: 1, Start: 0, End: n,
			X: 20, Y: 110, Width: 240, Height: 32,
			Clusters: clusters, WordStarts: wordStarts,
		}},
	}, true
}

// TestWin32AccessKitUIA3Subprocess verifies on-demand activation, full UIA3
// tree inspection, reverse pattern invocation, and safe window teardown via an
// independent child process running a pure-Go COM UIA3 client.
func TestWin32AccessKitUIA3Subprocess(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	t.Setenv("AMBI_WIN32_UIA", "")
	t.Setenv("AMBI_ACCESSKIT", "1")

	h := &win32AccessKitTestHandler{
		text:      "initial",
		sliderVal: 40,
		focusedID: "apply",
	}

	var p *plat
	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p = pRaw.(*plat)

	hwndCh := make(chan uintptr, 1)
	errCh := make(chan error, 4)
	var mainWin *window
	var overlayWin *window
	var disabledWin *window

	go func() {
		errCh <- p.Run(func() {
			// 1. Verify AMBI_ACCESSKIT=0 opt-out cleanly disables AccessKit.
			prev := os.Getenv("AMBI_ACCESSKIT")
			_ = os.Setenv("AMBI_ACCESSKIT", "0")
			wOff, err := p.NewWindow(platform.WindowOptions{Title: "Disabled AX", Width: 200, Height: 120, Hidden: true}, &recorder{})
			if prev == "" {
				_ = os.Unsetenv("AMBI_ACCESSKIT")
			} else {
				_ = os.Setenv("AMBI_ACCESSKIT", prev)
			}
			if err != nil {
				errCh <- fmt.Errorf("disabled window: %w", err)
				p.Quit()
				return
			}
			disabledWin = wOff.(*window)
			if disabledWin.ax != nil || disabledWin.PublishesAccessibility() {
				errCh <- fmt.Errorf("AMBI_ACCESSKIT=0 created adapter: ax=%v publishes=%v", disabledWin.ax, disabledWin.PublishesAccessibility())
				p.Quit()
				return
			}
			disabledWin.Close()

			// 2. Verify Overlay window initializes and closes cleanly (0.23.2 graceful degradation).
			wOver, err := p.NewWindow(platform.WindowOptions{
				Title:    "Overlay AX",
				Width:    320,
				Height:   200,
				TitleBar: platform.TitleBarOverlay,
				Hidden:   true,
			}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("overlay window: %w", err)
				p.Quit()
				return
			}
			overlayWin = wOver.(*window)
			if overlayWin.ax == nil {
				errCh <- fmt.Errorf("overlay window failed to load accesskit.dll")
				p.Quit()
				return
			}
			overlayWin.Close()

			// 3. Create primary test window hidden so h.w is bound before any ShowWindow
			// event, verify on-demand zero-cost state prior to UIA query, then Activate.
			wRaw, err := p.NewWindow(platform.WindowOptions{
				Title:  "Ambi Win32 UIA Test",
				Width:  480,
				Height: 360,
				Hidden: true,
			}, h)
			if err != nil {
				errCh <- fmt.Errorf("main window: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			h.mu.Lock()
			h.w = mainWin
			h.mu.Unlock()
			if mainWin.ax == nil {
				errCh <- fmt.Errorf("AccessKit library not available for main window")
				p.Quit()
				return
			}
			if _, isUIA := mainWin.ax.adapter.(*uiaBridge); isUIA {
				errCh <- fmt.Errorf("AMBI_ACCESSKIT=1 unexpectedly initialized native *uiaBridge")
				p.Quit()
				return
			}
			// Deliver an initial frame before any UIA client connects: must stay inactive.
			mainWin.deliverFrame(platform.FrameInfo{})
			if mainWin.PublishesAccessibility() {
				errCh <- fmt.Errorf("PublishesAccessibility() = true before first WM_GETOBJECT")
				p.Quit()
				return
			}
			h.mu.Lock()
			buildsBefore := h.axBuilds
			h.mu.Unlock()
			if buildsBefore != 0 {
				errCh <- fmt.Errorf("axBuilds = %d before first WM_GETOBJECT, want 0", buildsBefore)
				p.Quit()
				return
			}
			mainWin.Activate()
			hwndCh <- mainWin.hwnd
		})
	}()

	var hwnd uintptr
	select {
	case hwnd = <-hwndCh:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("timed out waiting for win32 test window")
	}

	// Launch independent child process with a hard timeout (D2089) running
	// pure-Go COM UIA3 client against hwnd.
	payload, err := json.Marshal(win32UIAClientFixture{HWND: hwnd})
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32AccessKitUIAClientHelper$")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", win32UIAClientFixtureEnv+"="+string(payload))
	out, clientErr := cmd.CombinedOutput()
	if ctx.Err() != nil {
		clientErr = fmt.Errorf("subprocess timed out (%v): %w", ctx.Err(), clientErr)
	}

	// Verify activation occurred and then close window cleanly on UI thread.
	closedCh := make(chan struct{})
	var publishesAfter bool
	var pubChanges, buildsAfter int
	p.Post(func() {
		publishesAfter = mainWin.PublishesAccessibility()
		h.mu.Lock()
		pubChanges, buildsAfter = h.pubChanges, h.axBuilds
		h.mu.Unlock()
		mainWin.Close()
		p.Quit()
		close(closedCh)
	})
	select {
	case <-closedCh:
	case <-time.After(10 * time.Second):
		p.Quit()
		t.Fatal("timed out closing win32 test window")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("plat.Run error: %v", err)
	}
	if clientErr != nil {
		t.Fatalf("UIA3 subprocess client failed: %v\n%s", clientErr, out)
	}
	if !publishesAfter || pubChanges == 0 || buildsAfter == 0 {
		t.Fatalf("on-demand activation did not trigger: publishes=%v pubChanges=%d builds=%d",
			publishesAfter, pubChanges, buildsAfter)
	}
}

// TestWin32AccessKitUIAClientHelper runs only in the child process spawned by
// TestWin32AccessKitUIA3Subprocess so COM UIA3 queries cross a real process boundary.
func TestWin32AccessKitUIAClientHelper(t *testing.T) {
	raw := os.Getenv(win32UIAClientFixtureEnv)
	if raw == "" {
		t.Skip("helper test invoked only by TestWin32AccessKitUIA3Subprocess")
	}
	var fixture win32UIAClientFixture
	if err := json.Unmarshal([]byte(raw), &fixture); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()

	root, err := client.elementFromHandle(fixture.HWND)
	if err != nil {
		t.Fatalf("ElementFromHandle(%#x): %v", fixture.HWND, err)
	}
	defer root.release()

	findNode := func(wantName string, wantType int32) (uiaNodeSnapshot, string) {
		nodes, free := client.walkAll(root)
		defer free()
		dump := formatUIATree(nodes)
		for _, n := range nodes {
			if n.Name == wantName && (wantType == 0 || n.ControlType == wantType) {
				return n, dump
			}
		}
		return uiaNodeSnapshot{}, dump
	}

	waitFor := func(desc string, check func([]uiaNodeSnapshot) bool) []uiaNodeSnapshot {
		deadline := time.Now().Add(8 * time.Second)
		var lastDump string
		for {
			nodes, free := client.walkAll(root)
			ok := check(nodes)
			if ok {
				// Return snapshot without live COM handles (caller inspects fields only).
				copied := append([]uiaNodeSnapshot(nil), nodes...)
				for i := range copied {
					copied[i].Elem = 0
				}
				free()
				return copied
			}
			lastDump = formatUIATree(nodes)
			free()
			if time.Now().After(deadline) {
				writeUIAArtifact("win32-uia-tree.log", lastDump)
				t.Fatalf("timed out waiting for %s; last UIA tree:\n%s", desc, lastDump)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 1. Verify initial tree roles, names, states, bounds, password masking, and values.
	initial := waitFor("initial controls", func(nodes []uiaNodeSnapshot) bool {
		var sawApply, sawBlocked, sawSync, sawNotes, sawSecret, sawSlider bool
		for _, n := range nodes {
			switch {
			case n.Name == "Apply" && n.ControlType == uiaControlButton:
				sawApply = true
			case n.Name == "Blocked" && n.ControlType == uiaControlButton:
				sawBlocked = true
			case n.Name == "Enable sync" && n.ControlType == uiaControlCheckBox:
				sawSync = true
			case n.Name == "Notes" && n.ControlType == uiaControlEdit:
				sawNotes = true
			case n.Name == "Secret" && n.ControlType == uiaControlEdit:
				sawSecret = true
			case n.Name == "Volume" && n.ControlType == uiaControlSlider:
				sawSlider = true
			}
		}
		return sawApply && sawBlocked && sawSync && sawNotes && sawSecret && sawSlider
	})
	var checkedApply, checkedBlocked, checkedSync, checkedNotes, checkedSecret, checkedSlider bool
	for _, n := range initial {
		switch n.Name {
		case "Apply":
			checkedApply = true
			if !n.Enabled || n.Bounds.right <= n.Bounds.left || n.Bounds.bottom <= n.Bounds.top {
				t.Errorf("Apply unexpected state: %+v", n)
			}
		case "Blocked":
			checkedBlocked = true
			if n.Enabled {
				t.Errorf("Blocked button expected disabled, got enabled")
			}
		case "Enable sync":
			checkedSync = true
			if !n.HasToggle || n.ToggleState != uiaToggleOff {
				t.Errorf("Enable sync expected ToggleOff, got has=%v state=%d", n.HasToggle, n.ToggleState)
			}
		case "Notes":
			checkedNotes = true
			if !n.HasValue || n.Value != "initial" {
				t.Errorf("Notes expected value %q, got has=%v val=%q", "initial", n.HasValue, n.Value)
			}
		case "Secret":
			checkedSecret = true
			if !n.Password || strings.Contains(n.Value, "top-secret-password") {
				t.Errorf("Secret password leaked or unmarked: pwd=%v val=%q", n.Password, n.Value)
			}
		case "Volume":
			checkedSlider = true
			if !n.HasRange || math.Abs(n.RangeValue-40) > 0.5 || n.RangeMin != 0 || n.RangeMax != 100 {
				t.Errorf("Volume unexpected range: %+v", n)
			}
		}
	}
	if !checkedApply || !checkedBlocked || !checkedSync || !checkedNotes || !checkedSecret || !checkedSlider {
		t.Fatalf("missing initial controls in UIA snapshot: apply=%v blocked=%v sync=%v notes=%v secret=%v slider=%v\n%s",
			checkedApply, checkedBlocked, checkedSync, checkedNotes, checkedSecret, checkedSlider, formatUIATree(initial))
	}

	// 2. Drive InvokePattern on "Apply" and verify status text updates.
	nodes, free := client.walkAll(root)
	var applyElem comObject
	for _, n := range nodes {
		if n.Name == "Apply" && n.ControlType == uiaControlButton {
			applyElem = n.Elem
			break
		}
	}
	if applyElem == 0 {
		free()
		t.Fatal("Apply button disappeared")
	}
	inv := uiaPattern(applyElem, uiaPatternInvoke, &iidUIAInvokePattern)
	if inv == 0 {
		free()
		t.Fatal("Apply button lacks InvokePattern")
	}
	hr := inv.call(uiaInvokeMethod)
	inv.release()
	free()
	if failed(hr) {
		t.Fatalf("Apply Invoke failed: %#x", hr)
	}
	waitFor("clicks=1 after Invoke", func(nodes []uiaNodeSnapshot) bool {
		for _, n := range nodes {
			if n.Name == "clicks=1" {
				return true
			}
		}
		return false
	})

	// 3. Drive TogglePattern on "Enable sync" and verify ToggleState flips to On.
	nodes, free = client.walkAll(root)
	var syncElem comObject
	for _, n := range nodes {
		if n.Name == "Enable sync" && n.ControlType == uiaControlCheckBox {
			syncElem = n.Elem
			break
		}
	}
	if syncElem == 0 {
		free()
		t.Fatal("Enable sync checkbox disappeared")
	}
	tog := uiaPattern(syncElem, uiaPatternToggle, &iidUIATogglePattern)
	if tog == 0 {
		free()
		t.Fatal("Enable sync lacks TogglePattern")
	}
	hr = tog.call(uiaToggleMethod)
	tog.release()
	free()
	if failed(hr) {
		t.Fatalf("Enable sync Toggle failed: %#x", hr)
	}
	waitFor("Enable sync ToggleOn", func(nodes []uiaNodeSnapshot) bool {
		for _, n := range nodes {
			if n.Name == "Enable sync" && n.HasToggle && n.ToggleState == uiaToggleOn {
				return true
			}
		}
		return false
	})

	// 4. Drive SetFocus + ValuePattern.SetValue on "Notes".
	nodes, free = client.walkAll(root)
	var notesElem comObject
	for _, n := range nodes {
		if n.Name == "Notes" && n.ControlType == uiaControlEdit {
			notesElem = n.Elem
			break
		}
	}
	if notesElem == 0 {
		free()
		t.Fatal("Notes edit disappeared")
	}
	_ = notesElem.call(uiaElemSetFocus)
	free()
	waitFor("Notes keyboard focus", func(nodes []uiaNodeSnapshot) bool {
		for _, n := range nodes {
			if n.Name == "Notes" && n.Focused {
				return true
			}
		}
		return false
	})
	nodes, free = client.walkAll(root)
	notesElem = 0
	for _, n := range nodes {
		if n.Name == "Notes" && n.ControlType == uiaControlEdit {
			notesElem = n.Elem
			break
		}
	}
	if notesElem == 0 {
		free()
		t.Fatal("Notes edit disappeared after SetFocus")
	}
	valPat := uiaPattern(notesElem, uiaPatternValue, &iidUIAValuePattern)
	if valPat == 0 {
		free()
		t.Fatal("Notes lacks ValuePattern")
	}
	bstr, err := allocBSTR("updated via UIA")
	if err != nil {
		valPat.release()
		free()
		t.Fatal(err)
	}
	hr = valPat.call(uiaValueSetValue, bstr)
	call(procSysFreeString, bstr)
	valPat.release()
	free()
	if failed(hr) {
		t.Fatalf("Notes SetValue failed: %#x", hr)
	}
	waitFor("Notes value updated", func(nodes []uiaNodeSnapshot) bool {
		for _, n := range nodes {
			if n.Name == "Notes" && n.HasValue && n.Value == "updated via UIA" {
				return true
			}
		}
		return false
	})

	// 5. Drive RangeValuePattern.SetValue on "Volume".
	nodes, free = client.walkAll(root)
	var sliderElem comObject
	for _, n := range nodes {
		if n.Name == "Volume" && n.ControlType == uiaControlSlider {
			sliderElem = n.Elem
			break
		}
	}
	if sliderElem == 0 {
		free()
		t.Fatal("Volume slider disappeared")
	}
	rangePat := uiaPattern(sliderElem, uiaPatternRangeValue, &iidUIARangePattern)
	if rangePat == 0 {
		free()
		t.Fatal("Volume lacks RangeValuePattern")
	}
	hr = uiaRangeSetFloat(rangePat, 75.0)
	rangePat.release()
	free()
	if failed(hr) {
		t.Fatalf("Volume RangeValue.SetValue failed: %#x", hr)
	}
	waitFor("Volume=75", func(nodes []uiaNodeSnapshot) bool {
		for _, n := range nodes {
			if n.Name == "Volume" && n.HasRange && math.Abs(n.RangeValue-75.0) < 0.5 {
				return true
			}
		}
		return false
	})

	// Keep helper reference used.
	_, _ = findNode("Apply", uiaControlButton)
}
