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
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	win32UIANativeStage2AClientEnv = "AMBI_WIN32_UIA_STAGE2A_CLIENT_FIXTURE"

	uiaPatternSelectionItem uintptr = 10010
	uiaPatternExpandColl    uintptr = 10005

	uiaVtblElemSetFocus = 3

	uiaVtblAutoAddEvent   = 32
	uiaVtblAutoRemEvent   = 33
	uiaVtblAutoAddPropNat = 34
	uiaVtblAutoRemProp    = 36
	uiaVtblAutoAddFocus   = 39
	uiaVtblAutoRemFocus   = 40
	uiaSelItemSelect      = 3
	uiaSelItemAddToSel    = 4
	uiaSelItemRemoveSel   = 5
	uiaSelItemIsSelected  = 6
	uiaSelItemContainer   = 7
	uiaExpColExpand       = 3
	uiaExpColCollapse     = 4
	uiaExpColCurrentState = 5
	uiaRangeCurrentIsRO   = 5
	uiaRangeCurrentLarge  = 8
	uiaRangeCurrentSmall  = 9
)

var (
	iidUIASelectionItemPatternClient = windows.GUID{
		Data1: 0xa8efa66a, Data2: 0x0fda, Data3: 0x421a,
		Data4: [8]byte{0x91, 0x94, 0x38, 0x02, 0x1f, 0x35, 0x78, 0xea},
	}
	iidUIAExpandCollapsePatternClient = windows.GUID{
		Data1: 0x619be086, Data2: 0x1f4e, Data3: 0x4ee4,
		Data4: [8]byte{0xba, 0xfa, 0x21, 0x01, 0x28, 0x73, 0x87, 0x30},
	}
	iidUIAEventHandler = windows.GUID{
		Data1: 0x146c3c17, Data2: 0xf12e, Data3: 0x4e22,
		Data4: [8]byte{0x8c, 0x27, 0xf8, 0x94, 0xb9, 0xb7, 0x9c, 0x69},
	}
	iidUIAPropertyChangedEventHandler = windows.GUID{
		Data1: 0x40cd37d4, Data2: 0xc756, Data3: 0x4b0c,
		Data4: [8]byte{0x8c, 0x6f, 0xbd, 0xdf, 0xee, 0xb1, 0x3b, 0x50},
	}
	iidUIAFocusChangedEventHandler = windows.GUID{
		Data1: 0xc270f6b5, Data2: 0x5c69, Data3: 0x4290,
		Data4: [8]byte{0x97, 0x45, 0x7a, 0x7f, 0x97, 0x16, 0x94, 0x68},
	}
)

type stage2AFixture struct {
	HWND uintptr `json:"hwnd"`
}

type stage2AEventLog struct {
	mu          sync.Mutex
	autoEvents  []stage2AAutoEv
	propEvents  []stage2APropEv
	focusEvents []string
}

type stage2AAutoEv struct {
	eventID int32
	autoID  string
}

type stage2APropEv struct {
	propID int32
	autoID string
	vt     uint16
	bstr   string
	boolV  bool
	i4V    int32
	r8V    float64
}

type stage2AComHandler struct {
	vtable uintptr
	refs   comRefCount
	slot   int32
	gen    uint32
}

var (
	stage2AHandlerPool comSlotPool[*stage2AEventLog]
	stage2AAutoVtbl    = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(stage2AAutoQI),
			syscall.NewCallback(stage2AHandlerAddRef),
			syscall.NewCallback(stage2AHandlerRelease),
			syscall.NewCallback(stage2AAutoHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
	stage2APropVtbl = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(stage2APropQI),
			syscall.NewCallback(stage2AHandlerAddRef),
			syscall.NewCallback(stage2AHandlerRelease),
			syscall.NewCallback(stage2APropHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
	stage2AFocusVtbl = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(stage2AFocusQI),
			syscall.NewCallback(stage2AHandlerAddRef),
			syscall.NewCallback(stage2AHandlerRelease),
			syscall.NewCallback(stage2AFocusHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
)

func newStage2AHandler(vtbl uintptr, log *stage2AEventLog) (comObject, error) {
	if vtbl == 0 {
		return 0, hresultError("allocate stage2A handler vtable", uiaEOutOfMemory)
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(stage2AComHandler{}))
	if ptr == 0 {
		return 0, hresultError("allocate stage2A handler", uiaEOutOfMemory)
	}
	slot, gen := stage2AHandlerPool.allocWithGen(log)
	own := (*stage2AComHandler)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return comObject(ptr), nil
}

func stage2ACheckQI(this, riid, out uintptr, targetIID windows.GUID) uintptr {
	uiaClearPtr(out)
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(uiaEPointer)
	}
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != targetIID {
		return uintptr(uiaENoInterface)
	}
	own := (*stage2AComHandler)(addrPointer(this))
	if own.refs.addRef() == 0 {
		return uintptr(uiaENoInterface)
	}
	*(*uintptr)(addrPointer(out)) = this
	return 0
}

func stage2AAutoQI(this, riid, out uintptr) uintptr {
	return stage2ACheckQI(this, riid, out, iidUIAEventHandler)
}
func stage2APropQI(this, riid, out uintptr) uintptr {
	return stage2ACheckQI(this, riid, out, iidUIAPropertyChangedEventHandler)
}
func stage2AFocusQI(this, riid, out uintptr) uintptr {
	return stage2ACheckQI(this, riid, out, iidUIAFocusChangedEventHandler)
}
func stage2AHandlerAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr((*stage2AComHandler)(addrPointer(this)).refs.addRef())
}
func stage2AHandlerRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*stage2AComHandler)(addrPointer(this))
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = stage2AHandlerPool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, this)
	return 0
}

func stage2AAutoHandle(this, sender, eventIDRaw uintptr) uintptr {
	own := (*stage2AComHandler)(addrPointer(this))
	st, ok := stage2AHandlerPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	var id string
	if sender != 0 {
		id = getElemPropString(comObject(sender), uiaPropAutomationID)
	}
	st.mu.Lock()
	st.autoEvents = append(st.autoEvents, stage2AAutoEv{eventID: int32(uint32(eventIDRaw)), autoID: id})
	st.mu.Unlock()
	return 0
}

func stage2APropHandle(this, sender, propIDRaw, newValPtr uintptr) uintptr {
	own := (*stage2AComHandler)(addrPointer(this))
	st, ok := stage2AHandlerPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	ev := stage2APropEv{propID: int32(uint32(propIDRaw))}
	if sender != 0 {
		ev.autoID = getElemPropString(comObject(sender), uiaPropAutomationID)
	}
	// Copy VARIANT payload without calling VariantClear (owned by caller).
	if newValPtr != 0 {
		v := *(*uiaVariant)(addrPointer(newValPtr))
		ev.vt = v.vt
		switch v.vt {
		case uiaVariantTypeBSTR:
			ev.bstr = readBSTR(uintptr(v.data[0]))
		case uiaVariantTypeBool:
			ev.boolV = int16(uint16(v.data[0])) != 0
		case uiaVariantTypeI4:
			ev.i4V = int32(uint32(v.data[0]))
		case uiaVariantTypeR8:
			ev.r8V = math.Float64frombits(v.data[0])
		}
	}
	st.mu.Lock()
	st.propEvents = append(st.propEvents, ev)
	st.mu.Unlock()
	return 0
}

func stage2AFocusHandle(this, sender uintptr) uintptr {
	own := (*stage2AComHandler)(addrPointer(this))
	st, ok := stage2AHandlerPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	var id string
	if sender != 0 {
		id = getElemPropString(comObject(sender), uiaPropAutomationID)
	}
	st.mu.Lock()
	st.focusEvents = append(st.focusEvents, id)
	st.mu.Unlock()
	return 0
}

type stage2AHostHandler struct {
	recorder
	mu        sync.Mutex
	win       *window
	checked   int8
	expanded  bool
	sel       string
	val       string
	rangeMin  float64
	rangeMax  float64
	rangeVal  float64
	focused   string
	composing bool
	actions   []string
	values    []string
	onReadTS  func()
}

func (h *stage2AHostHandler) TextState() (platform.TextState, bool) {
	if h.onReadTS != nil {
		h.onReadTS()
	}
	h.mu.Lock()
	comp := h.composing
	h.mu.Unlock()
	if comp {
		return platform.TextState{MarkStart: 0, MarkEnd: 2}, true
	}
	return platform.TextState{MarkStart: -1, MarkEnd: -1}, true
}

func (h *stage2AHostHandler) AXAction(id, action string) {
	h.mu.Lock()
	h.actions = append(h.actions, id+":"+action)
	switch {
	case id == "cb" && action == "toggle":
		if h.checked == 0 {
			h.checked = 1
		} else {
			h.checked = 0
		}
	case id == "ti" && action == "expand":
		h.expanded = true
	case id == "ti" && action == "collapse":
		h.expanded = false
	case (id == "opt1" || id == "opt2") && (action == "select" || action == "press"):
		h.sel = id
	case id == "opt1" && action == "deselect":
		h.sel = ""
	case action == "focus":
		h.focused = id
	}
	w := h.win
	h.mu.Unlock()
	if w != nil && id != "btn" {
		w.SetAccessibility(h.buildTree())
	}
}

func (h *stage2AHostHandler) AXSetValue(id, value string) {
	h.mu.Lock()
	h.values = append(h.values, id+"="+value)
	switch id {
	case "ed":
		h.val = value
	case "sl":
		var v float64
		_, _ = fmt.Sscanf(value, "%f", &v)
		h.rangeVal = v
	}
	w := h.win
	h.mu.Unlock()
	if w != nil {
		w.SetAccessibility(h.buildTree())
	}
}

func (h *stage2AHostHandler) buildTree() *platform.AXNode {
	h.mu.Lock()
	checked := h.checked
	exp := h.expanded
	sel := h.sel
	val := h.val
	minV := h.rangeMin
	maxV := h.rangeMax
	if maxV == 0 && minV == 0 {
		minV, maxV = 5.0, 100.0
	}
	rv := h.rangeVal
	foc := h.focused
	h.mu.Unlock()
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Ambi Stage2A", W: 480, H: 360, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "Go", Actions: []string{"press", "focus"}, Focused: foc == "btn", X: 10, Y: 10, W: 80, H: 28, Checked: -1},
			{ID: "cb", Role: "checkbox", Label: "Flag", Checked: checked, Actions: []string{"toggle"}, X: 10, Y: 48, W: 100, H: 24},
			{
				ID: "lb", Role: "listbox", X: 10, Y: 80, W: 200, H: 60, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "opt1", Role: "option", Label: "One", Selected: sel == "opt1", Actions: []string{"select", "deselect"}, X: 10, Y: 80, W: 180, H: 24, Checked: -1},
					{ID: "opt2", Role: "option", Label: "Two", Selected: sel == "opt2", Actions: []string{"select"}, X: 10, Y: 108, W: 180, H: 24, Checked: -1},
				},
			},
			{ID: "ti", Role: "treeitem", Label: "Node", Expanded: &exp, Actions: []string{"expand", "collapse"}, X: 10, Y: 150, W: 120, H: 24, Checked: -1},
			{ID: "ed", Role: "textfield", Label: "Name", Value: val, Actions: []string{"set_value", "focus"}, Focused: foc == "ed", X: 10, Y: 185, W: 180, H: 28, Checked: -1},
			{ID: "pw", Role: "textfield", Label: "Pass", Value: "secret", Secure: true, Actions: []string{"set_value"}, X: 10, Y: 220, W: 180, H: 28, Checked: -1},
			{ID: "sl", Role: "slider", Label: "Vol", Value: fmt.Sprintf("%g", rv), Min: &minV, Max: &maxV, Actions: []string{"set_value"}, X: 10, Y: 260, W: 180, H: 24, Checked: -1},
			{ID: "dis", Role: "button", Label: "Disabled", Disabled: true, Actions: []string{"press"}, X: 220, Y: 10, W: 90, H: 28, Checked: -1},
		},
	}
}

func TestWin32UIANativeStage2AEndToEnd(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage2AClientEnv); raw != "" {
		runWin32UIANativeStage2AClient(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	h := &stage2AHostHandler{
		checked:  0,
		expanded: false,
		sel:      "opt1",
		val:      "init",
		rangeMin: 5,
		rangeMax: 100,
		rangeVal: 20,
		focused:  "btn",
	}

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
				Title: "Ambi Stage2A Host", Width: 480, Height: 360, Hidden: true,
			}, h)
			if err != nil {
				errCh <- fmt.Errorf("NewWindow: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			h.mu.Lock()
			h.win = mainWin
			h.mu.Unlock()
			mainWin.ime.focused = true
			mainWin.SetAccessibility(h.buildTree())
			mainWin.Activate()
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

	rawFix, err := json.Marshal(stage2AFixture{HWND: hwnd})
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32UIANativeStage2AEndToEnd$", "-test.v")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage2AClientEnv+"="+string(rawFix))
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

	var childLog strings.Builder
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		childLog.WriteString(line)
		childLog.WriteByte('\n')
		if tag, ok := strings.CutPrefix(line, "SYNC:"); ok {
			if tag == "RANGE_BOUNDS" {
				done := make(chan struct{})
				p.Post(func() {
					h.mu.Lock()
					h.rangeMin = 7
					h.rangeMax = 80
					h.mu.Unlock()
					mainWin.SetAccessibility(h.buildTree())
					close(done)
				})
				<-done
			}
			_, _ = io.WriteString(stdin, "OK\n")
		}
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()

	closed := make(chan struct{})
	p.Post(func() {
		if mainWin != nil {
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
		t.Fatalf("stage 2A MTA subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	uiaDrainPools(t)
}

func runWin32UIANativeStage2AClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage2AFixture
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

	evLog := &stage2AEventLog{}
	autoH, err := newStage2AHandler(stage2AAutoVtbl(), evLog)
	if err != nil {
		t.Fatal(err)
	}
	defer autoH.release()
	propH, err := newStage2AHandler(stage2APropVtbl(), evLog)
	if err != nil {
		t.Fatal(err)
	}
	defer propH.release()
	focusH, err := newStage2AHandler(stage2AFocusVtbl(), evLog)
	if err != nil {
		t.Fatal(err)
	}
	defer focusH.release()

	eventIDs := []int32{
		uiaEventIDInvokeInvoked,
		uiaEventIDElementSelected,
		uiaEventIDElementRemovedFromSelected,
	}
	var registeredEIDs []int32
	defer func() {
		for _, eid := range slices.Backward(registeredEIDs) {
			client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(eid)), uintptr(root), uintptr(autoH))
		}
	}()
	for _, eid := range eventIDs {
		if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(eid)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(autoH)); failed(hr) {
			t.Fatalf("AddAutomationEventHandler(%d): %#x", eid, hr)
		}
		registeredEIDs = append(registeredEIDs, eid)
	}
	propIDs := [...]int32{
		uiaPropValueValue,
		uiaPropRangeValueValue,
		uiaPropRangeValueMinimum,
		uiaPropRangeValueMaximum,
		uiaPropToggleState,
		uiaPropExpandCollapseState,
		uiaPropSelectionItemIsSelect,
	}
	if hr := client.auto.call(uiaVtblAutoAddPropNat, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(propH), uintptr(unsafe.Pointer(&propIDs[0])), uintptr(len(propIDs))); failed(hr) {
		runtime.KeepAlive(&propIDs)
		t.Fatalf("AddPropertyChangedEventHandlerNativeArray: %#x", hr)
	}
	runtime.KeepAlive(&propIDs)
	defer client.auto.call(uiaVtblAutoRemProp, uintptr(root), uintptr(propH))
	if hr := client.auto.call(uiaVtblAutoAddFocus, 0, uintptr(focusH)); failed(hr) {
		t.Fatalf("AddFocusChangedEventHandler: %#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemFocus, uintptr(focusH))

	findAll := func() (map[string]uiaNodeSnapshot, func()) {
		dl := time.Now().Add(8 * time.Second)
		for {
			nodes, free := client.walkAll(root)
			m := make(map[string]uiaNodeSnapshot, len(nodes))
			for _, n := range nodes {
				if id := getElemPropString(n.Elem, uiaPropAutomationID); id != "" {
					m[id] = n
				}
			}
			if len(m) >= 8 {
				return m, free
			}
			free()
			if time.Now().After(dl) {
				t.Fatalf("timed out waiting for stage2A nodes; saw=%v", m)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	byID, free := findAll()
	defer free()

	waitLog := func(desc string, fn func() bool) {
		dl := time.Now().Add(6 * time.Second)
		for time.Now().Before(dl) {
			evLog.mu.Lock()
			ok := fn()
			evLog.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		evLog.mu.Lock()
		defer evLog.mu.Unlock()
		t.Fatalf("timed out waiting for %s; auto=%+v prop=%+v focus=%+v", desc, evLog.autoEvents, evLog.propEvents, evLog.focusEvents)
	}

	// 1. Invoke (does NOT mutate tree) still raises Invoke_Invoked via scheduleAccessibilityFlush.
	invPat := uiaPattern(byID["btn"].Elem, uiaPatternInvoke, &iidUIAInvokePattern)
	if invPat == 0 {
		t.Fatal("missing InvokePattern on btn")
	}
	if hr := invPat.call(uiaInvokeMethod); failed(hr) {
		invPat.release()
		t.Fatalf("Invoke failed: %#x", hr)
	}
	invPat.release()
	waitLog("Invoke_Invoked(btn)", func() bool {
		return slices.ContainsFunc(evLog.autoEvents, func(e stage2AAutoEv) bool {
			return e.eventID == uiaEventIDInvokeInvoked && e.autoID == "btn"
		})
	})

	// 2. Disabled button returns UIA_E_ELEMENTNOTENABLED.
	disPat := uiaPattern(byID["dis"].Elem, uiaPatternInvoke, &iidUIAInvokePattern)
	if disPat == 0 {
		t.Fatal("missing InvokePattern on disabled btn")
	}
	if hr := disPat.call(uiaInvokeMethod); hr != hrUIAElementNotEnabled {
		disPat.release()
		t.Fatalf("disabled Invoke hr=%#x, want ELEMENTNOTENABLED", hr)
	}
	disPat.release()

	// 3. Toggle flips 0 -> 1 and emits ToggleState PropertyChanged.
	togPat := uiaPattern(byID["cb"].Elem, uiaPatternToggle, &iidUIATogglePattern)
	if togPat == 0 {
		t.Fatal("missing TogglePattern on cb")
	}
	if hr := togPat.call(uiaToggleMethod); failed(hr) {
		togPat.release()
		t.Fatalf("Toggle failed: %#x", hr)
	}
	togPat.release()
	waitLog("ToggleState(cb=1)", func() bool {
		return slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == uiaPropToggleState && e.autoID == "cb" && e.i4V == 1
		})
	})

	// 4. SelectionItem: opt2.Select() raises ElementSelected; container resolves to listbox.
	selPat2 := uiaPattern(byID["opt2"].Elem, uiaPatternSelectionItem, &iidUIASelectionItemPatternClient)
	if selPat2 == 0 {
		t.Fatal("missing SelectionItem on opt2")
	}
	var container uintptr
	if hr := selPat2.call(uiaSelItemContainer, uintptr(unsafe.Pointer(&container))); failed(hr) || container == 0 {
		selPat2.release()
		t.Fatalf("SelectionContainer = (%#x, %#x), want non-nil listbox", hr, container)
	}
	containerID := getElemPropString(comObject(container), uiaPropAutomationID)
	comObject(container).release()
	if containerID != "lb" {
		selPat2.release()
		t.Fatalf("SelectionContainer AutomationID = %q, want lb", containerID)
	}
	if hr := selPat2.call(uiaSelItemSelect); failed(hr) {
		selPat2.release()
		t.Fatalf("opt2.Select failed: %#x", hr)
	}
	selPat2.release()
	waitLog("ElementSelected(opt2)", func() bool {
		return slices.ContainsFunc(evLog.autoEvents, func(e stage2AAutoEv) bool {
			return e.eventID == uiaEventIDElementSelected && e.autoID == "opt2"
		})
	})

	// 5. ExpandCollapse: ti.Expand() raises ExpandCollapseState=1.
	ecPat := uiaPattern(byID["ti"].Elem, uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient)
	if ecPat == 0 {
		t.Fatal("missing ExpandCollapse on ti")
	}
	if hr := ecPat.call(uiaExpColExpand); failed(hr) {
		ecPat.release()
		t.Fatalf("ti.Expand failed: %#x", hr)
	}
	ecPat.release()
	waitLog("ExpandCollapseState(ti=1)", func() bool {
		return slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == uiaPropExpandCollapseState && e.autoID == "ti" && e.i4V == 1
		})
	})

	// 6. Value: Secure field returns "" and rejects SetValue; normal field writes non-focused value.
	pwPat := uiaPattern(byID["pw"].Elem, uiaPatternValue, &iidUIAValuePattern)
	if pwPat == 0 {
		t.Fatal("missing ValuePattern on pw")
	}
	var pwBSTR uintptr
	if hr := pwPat.call(uiaValueCurrentValue, uintptr(unsafe.Pointer(&pwBSTR))); failed(hr) || readBSTR(pwBSTR) != "" {
		if pwBSTR != 0 {
			call(procUiaSysFreeString, pwBSTR)
		}
		pwPat.release()
		t.Fatalf("pw.get_Value hr=%#x, want empty", hr)
	}
	if pwBSTR != 0 {
		call(procUiaSysFreeString, pwBSTR)
	}
	bAttempt, _ := allocBSTR("x")
	if hr := pwPat.call(uiaValueSetValue, bAttempt); hr != uiaEInvalidOperation {
		call(procUiaSysFreeString, bAttempt)
		pwPat.release()
		t.Fatalf("pw.SetValue hr=%#x, want INVALIDOPERATION", hr)
	}
	call(procUiaSysFreeString, bAttempt)
	pwPat.release()

	edPat := uiaPattern(byID["ed"].Elem, uiaPatternValue, &iidUIAValuePattern)
	if edPat == 0 {
		t.Fatal("missing ValuePattern on ed")
	}
	bNew, _ := allocBSTR("updated-val")
	if hr := edPat.call(uiaValueSetValue, bNew); failed(hr) {
		call(procUiaSysFreeString, bNew)
		edPat.release()
		t.Fatalf("ed.SetValue failed: %#x", hr)
	}
	call(procUiaSysFreeString, bNew)
	edPat.release()
	waitLog("Value.Value(ed=updated-val)", func() bool {
		return slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == uiaPropValueValue && e.autoID == "ed" && e.bstr == "updated-val"
		})
	})

	// 7. RangeValue: 30049=Min/30050=Max property IDs, steps, out-of-range E_INVALIDARG, valid SetValue float64 ABI.
	if gotMin, ok := getElemPropR8(byID["sl"].Elem, 30049); !ok || gotMin != 5 {
		t.Fatalf("GetPropertyValue(30049 RangeValue.Minimum) = (%v, %v), want (5, true)", gotMin, ok)
	}
	if gotMax, ok := getElemPropR8(byID["sl"].Elem, 30050); !ok || gotMax != 100 {
		t.Fatalf("GetPropertyValue(30050 RangeValue.Maximum) = (%v, %v), want (100, true)", gotMax, ok)
	}
	rngPat := uiaPattern(byID["sl"].Elem, uiaPatternRangeValue, &iidUIARangePattern)
	if rngPat == 0 {
		t.Fatal("missing RangeValue on sl")
	}
	var small, large float64
	if hr := rngPat.call(uiaRangeCurrentSmall, uintptr(unsafe.Pointer(&small))); failed(hr) || small != 1 {
		rngPat.release()
		t.Fatalf("SmallChange = (%#x, %v), want (0, 1)", hr, small)
	}
	if hr := rngPat.call(uiaRangeCurrentLarge, uintptr(unsafe.Pointer(&large))); failed(hr) || large != 9.5 {
		rngPat.release()
		t.Fatalf("LargeChange = (%#x, %v), want (0, 9.5)", hr, large)
	}
	if hr := uiaRangeSetFloat(rngPat, 150); hr != uiaEInvalidArg {
		rngPat.release()
		t.Fatalf("Range.SetValue(150) hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := uiaRangeSetFloat(rngPat, 62.5); failed(hr) {
		rngPat.release()
		t.Fatalf("Range.SetValue(62.5) failed: %#x", hr)
	}
	rngPat.release()
	waitLog("RangeValue.Value(sl=62.5)", func() bool {
		return slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == uiaPropRangeValueValue && e.autoID == "sl" && e.r8V == 62.5
		})
	})
	stdin := bufio.NewReader(os.Stdin)
	fmt.Println("SYNC:RANGE_BOUNDS")
	_, _ = stdin.ReadString('\n')
	waitLog("RangeValue.Minimum(30049)=7 and Maximum(30050)=80", func() bool {
		sawMin := slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == 30049 && e.autoID == "sl" && e.r8V == 7
		})
		sawMax := slices.ContainsFunc(evLog.propEvents, func(e stage2APropEv) bool {
			return e.propID == 30050 && e.autoID == "sl" && e.r8V == 80
		})
		return sawMin && sawMax
	})

	// 8. Fragment::SetFocus moves focus to ed and emits FocusChanged.
	if hr := byID["ed"].Elem.call(uiaVtblElemSetFocus); failed(hr) {
		t.Fatalf("ed.SetFocus failed: %#x", hr)
	}
	waitLog("FocusChanged(ed)", func() bool {
		return slices.Contains(evLog.focusEvents, "ed")
	})
}

func getElemPropR8(el comObject, propID int32) (float64, bool) {
	v, ok := getElemPropVariant(el, propID)
	if !ok {
		return 0, false
	}
	defer clearTestVariant(&v)
	if v.vt != uiaVariantTypeR8 {
		return 0, false
	}
	return math.Float64frombits(v.data[0]), true
}

func TestWin32UIANativeStage2AEdgeGuardsAndTOCTOU(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	h := &stage2AHostHandler{checked: 0, sel: "opt1", val: "init", rangeVal: 20, focused: "btn"}
	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Stage2A Guards", Width: 400, Height: 300}, h)
	installSkipDisconnectAllGuard(t, p)
	defer stop()
	h.win = w

	b := w.ax.adapter.(*uiaBridge)
	// 1. Placeholder focusDirty must NOT spin wmAmbiAX when stagedRoot == nil.
	p.enterUI()
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatal(err)
	}
	p.leaveUI()
	b.SetFocused(true)
	if w.needsAccessibilityFlush() || b.Pending() {
		t.Fatalf("Placeholder with nil stagedRoot spun: needs=%v pending=%v", w.needsAccessibilityFlush(), b.Pending())
	}

	// Promote to Active.
	w.SetAccessibility(h.buildTree())
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.state != uiaBridgeActive {
		t.Fatalf("expected Active state, got %d", b.state)
	}

	// 2. Blur & refocus re-emits FocusChanged (lastNotifiedFocusRID reset to -1).
	b.SetFocused(false)
	if b.lastNotifiedFocusRID != -1 || b.focusDirty {
		t.Fatalf("blur did not reset focus tracking: rid=%d dirty=%v", b.lastNotifiedFocusRID, b.focusDirty)
	}
	b.SetFocused(true)
	if !b.Pending() || !w.needsAccessibilityFlush() {
		t.Fatal("refocus did not trigger needsAccessibilityFlush")
	}
	// Blur drops stale queued FocusChanged (preserving other events) so
	// blur -> refocus -> Update emits exactly one FocusChanged, never duplicates.
	b.Update()
	if !b.hasEvents() {
		t.Fatal("expected queued FocusChanged after refocus Update")
	}
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{
		kind:            uiaEventAutomation,
		eventID:         uiaEventIDInvokeInvoked,
		sender:          b.tree.root,
		senderRuntimeID: b.tree.root.runtimeID,
	})
	b.SetFocused(false)
	if len(b.eventQueue) != 1 || b.eventQueue[0].eventID != uiaEventIDInvokeInvoked {
		t.Fatalf("blur did not strip queued FocusChanged cleanly: %+v", b.eventQueue)
	}
	b.SetFocused(true)
	b.Update()
	var focusCount int
	for _, ev := range b.eventQueue {
		if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
			focusCount++
		}
	}
	if focusCount != 1 {
		t.Fatalf("blur->refocus->Update queued %d FocusChanged events, want 1: %+v", focusCount, b.eventQueue)
	}
	if blocked := w.flushUIAEvents(b); blocked || b.hasEvents() {
		t.Fatalf("FocusChanged drain unexpected: blocked=%v hasEvents=%v", blocked, b.hasEvents())
	}

	// 3. L0 out==0 -> E_POINTER across new pattern getters, and retired node -> ELEMENTNOTAVAILABLE.
	edRec := b.tree.nodes[uiaNodeKey{id: "ed"}]
	edBase, err := b.ensureCOM(edRec)
	if err != nil {
		t.Fatal(err)
	}
	if hr := comObject(edBase+uintptr(uiaSlotValue)*unsafe.Sizeof(uintptr(0))).call(5, 0); hr != uiaEPointer {
		t.Fatalf("Value.IsReadOnly(nil) hr=%#x, want E_POINTER", hr)
	}
	cbRec := b.tree.nodes[uiaNodeKey{id: "cb"}]
	cbBase, err := b.ensureCOM(cbRec)
	if err != nil {
		t.Fatal(err)
	}
	if hr := comObject(cbBase+uintptr(uiaSlotToggle)*unsafe.Sizeof(uintptr(0))).call(4, 0); hr != uiaEPointer {
		t.Fatalf("Toggle.ToggleState(nil) hr=%#x, want E_POINTER", hr)
	}
	slRec := b.tree.nodes[uiaNodeKey{id: "sl"}]
	slBase, err := b.ensureCOM(slRec)
	if err != nil {
		t.Fatal(err)
	}
	if hr := comObject(slBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(6, 0); hr != uiaEPointer {
		t.Fatalf("RangeValue.Maximum(nil) hr=%#x, want E_POINTER", hr)
	}

	// 4. Inbound valueSetValue skips TargetIsComposing when axFlushing==true, then dequeue catches local IMM32.
	var tsReads int
	h.onReadTS = func() { tsReads++ }
	w.ime.field, w.ime.id, w.ime.started = true, "ed", true
	p.axFlushing = true
	valNode := &uiaBridgeNode{bridge: b, rec: edRec}
	if hr := valNode.valueSetValue("blocked-ime", true); hr != uiaEInvalidOperation {
		p.axFlushing = false
		t.Fatalf("local IMM32 did not reject inbound SetValue: hr=%#x", hr)
	}
	w.ime.started = false
	if hr := valNode.valueSetValue("queued-while-flushing", true); hr != 0 || tsReads != 0 {
		p.axFlushing = false
		t.Fatalf("axFlushing skip failed: hr=%#x tsReads=%d", hr, tsReads)
	}
	p.axFlushing = false
	// Flip local IMM32 composing before dequeue -> action dropped silently.
	w.ime.started = true
	p.runPosted()
	if len(h.values) != 0 {
		t.Fatalf("dequeue did not reject active local IMM32 composition: values=%v", h.values)
	}
	w.ime.started = false

	// 5. knownFocusedFieldID fallback uses tree.focusTarget().key.id when w.ime.field is false.
	w.ime.field, w.ime.id = false, ""
	h.focused = "ed"
	w.SetAccessibility(h.buildTree())
	p.axFlushPosted = false
	p.flushAccessibility()
	if got := b.knownFocusedFieldID(); got != "ed" {
		t.Fatalf("knownFocusedFieldID fallback = %q, want ed", got)
	}
	// Inbound enterUI safe point detects handler composing=true; closing window inside TextState returns ELEMENTNOTAVAILABLE.
	h.composing = true
	edRec = b.tree.nodes[uiaNodeKey{id: "ed"}]
	if hr := (&uiaBridgeNode{bridge: b, rec: edRec}).valueSetValue("blocked-handler", true); hr != uiaEInvalidOperation {
		t.Fatalf("inbound handler composing hr=%#x, want INVALIDOPERATION", hr)
	}
	h.composing = false

	// 6. RangeValue dequeue rechecks narrowed bounds.
	slRec = b.tree.nodes[uiaNodeKey{id: "sl"}]
	if hr := (&uiaBridgeNode{bridge: b, rec: slRec}).rangeValueSetValue(80); hr != 0 {
		t.Fatalf("rangeValueSetValue(80) hr=%#x", hr)
	}
	narrowMin, narrowMax := 0.0, 50.0
	narrowTree := h.buildTree()
	for _, c := range narrowTree.Children {
		if c.ID == "sl" {
			c.Min, c.Max = &narrowMin, &narrowMax
		}
	}
	w.SetAccessibility(narrowTree)
	h.values = nil
	p.runPosted()
	if len(h.values) != 0 {
		t.Fatalf("narrowed RangeValue was not dropped on dequeue: %v", h.values)
	}

	// 7. SetAccessibility(nil) dual-tree TOCTOU drops queued action.
	h.actions = nil
	btnRec := b.tree.nodes[uiaNodeKey{id: "btn"}]
	if hr := (&uiaBridgeNode{bridge: b, rec: btnRec}).invoke(); hr != 0 {
		t.Fatalf("btn.invoke hr=%#x", hr)
	}
	w.SetAccessibility(nil)
	p.runPosted()
	if len(h.actions) != 0 {
		t.Fatalf("SetAccessibility(nil) did not drop queued invoke: %v", h.actions)
	}

	// 7b. Double Select() on a toggle-backed option replans by intent on dequeue
	// and never dispatches a second "toggle" that would deselect the item.
	togOptHandler := &stage2AToggleSelectHandler{w: w}
	w.h = togOptHandler
	w.SetAccessibility(togOptHandler.tree())
	p.axFlushPosted = false
	p.flushAccessibility()
	tOptRec := b.tree.nodes[uiaNodeKey{id: "topt"}]
	tOptNode := &uiaBridgeNode{bridge: b, rec: tOptRec}
	if hr := tOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("first toggle-backed Select hr=%#x", hr)
	}
	if hr := tOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("second toggle-backed Select hr=%#x", hr)
	}
	p.runPosted()
	if len(togOptHandler.actions) != 1 || togOptHandler.actions[0] != "topt:toggle" || !togOptHandler.selected {
		t.Fatalf("double Select toggled back: actions=%v selected=%v", togOptHandler.actions, togOptHandler.selected)
	}
	// Target-state idempotency without matching actions returns S_OK with zero dispatch.
	p.axFlushPosted = false
	p.flushAccessibility()
	expTrue := true
	expFalse := false
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "sel-na", Role: "option", Selected: true, Checked: -1},
			{ID: "unsel-na", Role: "option", Selected: false, Checked: -1},
			{ID: "exp-na", Role: "treeitem", Expanded: &expTrue, Checked: -1},
			{ID: "col-na", Role: "treeitem", Expanded: &expFalse, Checked: -1},
		},
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	togOptHandler.actions = nil
	for _, tc := range []struct {
		name string
		hr   uint32
	}{
		{"Select(selected,no-action)", (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "sel-na"}]}).selectionItemSelect()},
		{"AddToSelection(selected,no-action)", (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "sel-na"}]}).selectionItemAddToSelection()},
		{"RemoveFromSelection(unselected,no-action)", (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "unsel-na"}]}).selectionItemRemoveFromSelection()},
		{"Expand(expanded,no-action)", (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "exp-na"}]}).expandCollapseExpand()},
		{"Collapse(collapsed,no-action)", (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "col-na"}]}).expandCollapseCollapse()},
	} {
		if tc.hr != 0 {
			t.Fatalf("idempotent %s hr=%#x, want 0", tc.name, tc.hr)
		}
	}
	p.runPosted()
	if len(togOptHandler.actions) != 0 {
		t.Fatalf("idempotent calls dispatched actions: %v", togOptHandler.actions)
	}

	// 7c. P1-2: Async RequestFrame double Select() on toggle-backed option suppresses
	// second dispatch within the same treeGen; explicit Toggle() is never coalesced;
	// new treeGen clears the inflight guard.
	asyncOptHandler := &stage2AAsyncToggleHandler{}
	w.h = asyncOptHandler
	asyncTree := func(selected bool) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "lb", Role: "listbox", W: 200, H: 60, Checked: -1, Children: []*platform.AXNode{
					{ID: "aopt", Role: "option", Selected: selected, Actions: []string{"toggle"}, Checked: -1},
				}},
			},
		}
	}
	w.SetAccessibility(asyncTree(false))
	p.axFlushPosted = false
	p.flushAccessibility()
	aOptNode := &uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "aopt"}]}
	if hr := aOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("async Select #1 hr=%#x", hr)
	}
	if hr := aOptNode.selectionItemAddToSelection(); hr != 0 {
		t.Fatalf("async AddToSelection #2 hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 1 || asyncOptHandler.actions[0] != "aopt:toggle" {
		t.Fatalf("async double Select/Add dispatched twice: %v", asyncOptHandler.actions)
	}
	// New treeGen (still unselected) clears inflight guard.
	w.SetAccessibility(asyncTree(false))
	p.axFlushPosted = false
	p.flushAccessibility()
	aOptNode = &uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "aopt"}]}
	if hr := aOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("async Select after new treeGen hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 2 {
		t.Fatalf("new treeGen did not clear inflight guard: %v", asyncOptHandler.actions)
	}
	// Explicit Toggle() is never coalesced within the same treeGen.
	asyncOptHandler.actions = nil
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{{ID: "chk", Role: "checkbox", Checked: 0, Actions: []string{"toggle"}}},
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	chkNode := &uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "chk"}]}
	if hr := chkNode.toggle(); hr != 0 {
		t.Fatalf("toggle #1 hr=%#x", hr)
	}
	if hr := chkNode.toggle(); hr != 0 {
		t.Fatalf("toggle #2 hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 2 {
		t.Fatalf("explicit Toggle() was unexpectedly coalesced: %v", asyncOptHandler.actions)
	}

	// 7d. P1-5 & P1-7: Dequeue revalidates live pattern slot and live focus target.
	minV, maxV := 0.0, 100.0
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tbtn", Role: "button", Checked: 0, Actions: []string{"toggle"}},
			{ID: "gc", Role: "gridcell", GridView: true, Actions: []string{"press"}, Checked: -1},
			{ID: "rsl", Role: "slider", Value: "10", Min: &minV, Max: &maxV, Actions: []string{"set_value"}, Checked: -1},
			{ID: "fbtn", Role: "button", Focused: false, Actions: []string{"focus"}, Checked: -1},
		},
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	asyncOptHandler.actions = nil
	asyncOptHandler.values = nil
	if hr := (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "tbtn"}]}).toggle(); hr != 0 {
		t.Fatalf("tbtn.toggle hr=%#x", hr)
	}
	if hr := (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "gc"}]}).selectionItemSelect(); hr != 0 {
		t.Fatalf("gc.select hr=%#x", hr)
	}
	if hr := (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "rsl"}]}).rangeValueSetValue(25); hr != 0 {
		t.Fatalf("rsl.setValue hr=%#x", hr)
	}
	if hr := (&uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "fbtn"}]}).fragmentSetFocus(); hr != 0 {
		t.Fatalf("fbtn.setFocus hr=%#x", hr)
	}
	// Mutate pending tree: drop Toggle (Checked:-1), drop SelectionItem (GridView:false),
	// drop RangeValue (Value:"NaN"), and make fbtn already focused.
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "tbtn", Role: "button", Checked: -1, Actions: []string{"toggle"}},
			{ID: "gc", Role: "gridcell", GridView: false, Actions: []string{"press"}, Checked: -1},
			{ID: "rsl", Role: "slider", Value: "NaN", Min: &minV, Max: &maxV, Actions: []string{"set_value"}, Checked: -1},
			{ID: "fbtn", Role: "button", Focused: true, Actions: []string{"focus"}, Checked: -1},
		},
	})
	b.focused = true
	p.runPosted()
	if len(asyncOptHandler.actions) != 0 || len(asyncOptHandler.values) != 0 {
		t.Fatalf("stale slot/focus actions dispatched: actions=%v values=%v", asyncOptHandler.actions, asyncOptHandler.values)
	}

	// 7e. R3/R4 P1-1: Pending unmaterialized tree (rootChanged==true) coalesces
	// consecutive Select()+AddToSelection() on the same rootSeq, keeps that guard
	// intact when the same rootSeq is materialized via claimChild, and unlocks on
	// the next SetAccessibility rootSeq bump.
	pendingToggleTree := func(label string) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "lb", Role: "listbox", W: 200, H: 60, Checked: -1, Children: []*platform.AXNode{
					{ID: "popt", Role: "option", Label: label, Selected: false, Actions: []string{"toggle"}, Checked: -1},
				}},
			},
		}
	}
	w.SetAccessibility(pendingToggleTree("v1"))
	p.axFlushPosted = false
	p.flushAccessibility()
	asyncOptHandler.actions = nil
	pOptRec := b.tree.nodes[uiaNodeKey{id: "popt"}]
	pOptNode := &uiaBridgeNode{bridge: b, rec: pOptRec}
	// Queue Select #1 against a new unmaterialized rootSeq (rootChanged==true),
	// materialize that exact same v2 tree, then queue AddToSelection #2.
	w.SetAccessibility(pendingToggleTree("v2"))
	if hr := pOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("pending Select #1 hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 1 || asyncOptHandler.actions[0] != "popt:toggle" {
		t.Fatalf("pending Select #1 unexpected dispatch: %v", asyncOptHandler.actions)
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	if gotRec := b.tree.nodes[uiaNodeKey{id: "popt"}]; gotRec != pOptRec {
		t.Fatalf("expected claimChild to reuse popt record across v2 materialization")
	}
	if hr := pOptNode.selectionItemAddToSelection(); hr != 0 {
		t.Fatalf("materialized AddToSelection #2 hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 1 || asyncOptHandler.actions[0] != "popt:toggle" {
		t.Fatalf("same-seq materialization bypassed fallback coalescing: %v", asyncOptHandler.actions)
	}
	// Bumping rootSeq via another SetAccessibility immediately unlocks the next Select.
	w.SetAccessibility(pendingToggleTree("v3"))
	if hr := pOptNode.selectionItemSelect(); hr != 0 {
		t.Fatalf("pending Select after rootSeq bump hr=%#x", hr)
	}
	p.runPosted()
	if len(asyncOptHandler.actions) != 2 {
		t.Fatalf("rootSeq bump did not unlock Select: %v", asyncOptHandler.actions)
	}

	// 7f. R4 P1-2 & P2-2: Compose checks use the latest pending tree focus target
	// (ctx.targetIsFocus) on dequeue and align inbound windowFocused with w.axFocused().
	pendingFocusTree := func(focusID string) *platform.AXNode {
		return &platform.AXNode{
			ID: "win", Role: "window", W: 480, H: 360, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "Go", Actions: []string{"press", "focus"}, Focused: focusID == "btn", X: 10, Y: 10, W: 80, H: 28, Checked: -1},
				{ID: "ed", Role: "textfield", Label: "Name", Value: "init", Actions: []string{"set_value", "focus"}, Focused: focusID == "ed", X: 10, Y: 48, W: 180, H: 28, Checked: -1},
				{ID: "ed2", Role: "textfield", Label: "Other", Value: "init2", Actions: []string{"set_value", "focus"}, Focused: focusID == "ed2", X: 10, Y: 88, W: 180, H: 28, Checked: -1},
			},
		}
	}
	prevIMEFocused := w.ime.focused
	w.h = h
	w.ime.field, w.ime.id = false, ""
	// Case 1: materialized focus is named "btn", pending tree switches focus to composing "ed" -> must block.
	w.SetAccessibility(pendingFocusTree("btn"))
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.tree.focusKey.id != "btn" {
		t.Fatalf("expected materialized focus btn, got %q", b.tree.focusKey.id)
	}
	edRecPending := b.tree.nodes[uiaNodeKey{id: "ed"}]
	b.postAction(edRecPending, uiaPendingAction{intent: uiaIntentSetValue, value: "blocked-btn-to-ed"})
	w.SetAccessibility(pendingFocusTree("ed"))
	h.values = nil
	h.composing = true
	b.focused = false
	w.ime.focused = true
	w.ax.focusChanged = true
	p.runPosted()
	if len(h.values) != 0 {
		t.Fatalf("pending focus switch btn->ed failed to guard composing SetValue: %v", h.values)
	}
	// Case 2: materialized focus is "ed" -> inbound valueSetValue honors pending focusChanged;
	// pending tree switching focus to "ed2" unblocks SetValue on unfocused "ed".
	w.ax.focusChanged = false
	h.composing = false
	w.SetAccessibility(pendingFocusTree("ed"))
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.tree.focusKey.id != "ed" {
		t.Fatalf("expected materialized focus ed, got %q", b.tree.focusKey.id)
	}
	edRecPending = b.tree.nodes[uiaNodeKey{id: "ed"}]
	h.composing = true
	b.focused = false
	w.ime.focused = true
	w.ax.focusChanged = true
	if hr := (&uiaBridgeNode{bridge: b, rec: edRecPending}).valueSetValue("blocked-inbound-pending-focus", true); hr != uiaEInvalidOperation {
		t.Fatalf("inbound valueSetValue under pending focusChanged hr=%#x, want INVALIDOPERATION", hr)
	}
	b.postAction(edRecPending, uiaPendingAction{intent: uiaIntentSetValue, value: "allowed-ed-to-ed2"})
	w.SetAccessibility(pendingFocusTree("ed2"))
	h.values = nil
	p.runPosted()
	if len(h.values) != 1 || h.values[0] != "ed=allowed-ed-to-ed2" {
		t.Fatalf("pending focus switch ed->ed2 wrongly blocked unfocused ed SetValue: %v", h.values)
	}
	h.composing = false
	w.ax.focusChanged = false
	w.ime.focused = prevIMEFocused
	b.focused = true
	w.h = h

	// 7g. R4 P2-1: Backoff-period A -> B -> A focus flips coalesce to one latest FocusChanged event.
	w.SetAccessibility(pendingFocusTree("ed"))
	p.axFlushPosted = false
	p.flushAccessibility()
	b.SetFocused(false)
	b.SetFocused(true)
	b.Update()
	b.SetRoot(pendingFocusTree("ed2"))
	b.Update()
	b.SetRoot(pendingFocusTree("ed"))
	b.Update()
	var queuedFocus []*uiaNodeRecord
	for _, ev := range b.eventQueue {
		if ev.kind == uiaEventAutomation && ev.eventID == uiaEventIDFocusChanged {
			queuedFocus = append(queuedFocus, ev.sender)
		}
	}
	if wantSender := b.tree.nodes[uiaNodeKey{id: "ed"}]; len(queuedFocus) != 1 || queuedFocus[0] != wantSender {
		t.Fatalf("A->B->A focus flips queued %d FocusChanged events (senders=%v, want [%v])", len(queuedFocus), queuedFocus, wantSender)
	}
	if blocked := w.flushUIAEvents(b); blocked || b.hasEvents() {
		t.Fatalf("A->B->A FocusChanged drain unexpected: blocked=%v hasEvents=%v", blocked, b.hasEvents())
	}

	// 8. Reentrant close inside enterUI TextState returns ELEMENTNOTAVAILABLE.
	w.SetAccessibility(h.buildTree())
	p.axFlushPosted = false
	p.flushAccessibility()
	edRec = b.tree.nodes[uiaNodeKey{id: "ed"}]
	h.onReadTS = func() {
		w.Close()
	}
	if hr := (&uiaBridgeNode{bridge: b, rec: edRec}).valueSetValue("after-close", true); hr != hrUIAElementNotAvailable {
		t.Fatalf("reentrant close during TextState hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	h.onReadTS = nil

	// 9. All 6 patterns and SetFocus reject retired nodes with ELEMENTNOTAVAILABLE.
	rtBase, err := newUIANodeCOM(uiaNodeChildMask|(1<<uiaSlotInvoke)|(1<<uiaSlotToggle)|(1<<uiaSlotSelectionItem)|(1<<uiaSlotExpandCollapse)|(1<<uiaSlotValue)|(1<<uiaSlotRangeValue), &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard, runtimeID: 99,
	})
	if err != nil {
		t.Fatal(err)
	}
	var i32 int32
	var ptr uintptr
	var f64 float64
	for _, tc := range []struct {
		name string
		hr   uint32
	}{
		{"SetFocus", comObject(rtBase + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0))).call(7)},
		{"Invoke", comObject(rtBase + uintptr(uiaSlotInvoke)*unsafe.Sizeof(uintptr(0))).call(3)},
		{"Toggle", comObject(rtBase + uintptr(uiaSlotToggle)*unsafe.Sizeof(uintptr(0))).call(3)},
		{"ToggleState", comObject(rtBase+uintptr(uiaSlotToggle)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&i32)))},
		{"Select", comObject(rtBase + uintptr(uiaSlotSelectionItem)*unsafe.Sizeof(uintptr(0))).call(3)},
		{"IsSelected", comObject(rtBase+uintptr(uiaSlotSelectionItem)*unsafe.Sizeof(uintptr(0))).call(6, uintptr(unsafe.Pointer(&i32)))},
		{"SelContainer", comObject(rtBase+uintptr(uiaSlotSelectionItem)*unsafe.Sizeof(uintptr(0))).call(7, uintptr(unsafe.Pointer(&ptr)))},
		{"Expand", comObject(rtBase + uintptr(uiaSlotExpandCollapse)*unsafe.Sizeof(uintptr(0))).call(3)},
		{"Collapse", comObject(rtBase + uintptr(uiaSlotExpandCollapse)*unsafe.Sizeof(uintptr(0))).call(4)},
		{"ECState", comObject(rtBase+uintptr(uiaSlotExpandCollapse)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"ValIsRO", comObject(rtBase+uintptr(uiaSlotValue)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"RangeIsRO", comObject(rtBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"RangeMax", comObject(rtBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(6, uintptr(unsafe.Pointer(&f64)))},
		{"RangeMin", comObject(rtBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(7, uintptr(unsafe.Pointer(&f64)))},
		{"RangeLarge", comObject(rtBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(8, uintptr(unsafe.Pointer(&f64)))},
		{"RangeSmall", comObject(rtBase+uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))).call(9, uintptr(unsafe.Pointer(&f64)))},
	} {
		if tc.hr != hrUIAElementNotAvailable {
			uiaNodeReleaseBase(rtBase)
			t.Fatalf("retired %s hr=%#x, want ELEMENTNOTAVAILABLE", tc.name, tc.hr)
		}
	}
	uiaNodeReleaseBase(rtBase)

	stop()
	uiaDrainPools(t)
}

type stage2AToggleSelectHandler struct {
	recorder
	w        *window
	selected bool
	actions  []string
}

func (h *stage2AToggleSelectHandler) tree() *platform.AXNode {
	return &platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "lb", Role: "listbox", W: 200, H: 60, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "topt", Role: "option", Selected: h.selected, Actions: []string{"toggle"}, Checked: -1},
				},
			},
		},
	}
}

func (h *stage2AToggleSelectHandler) AXAction(id, action string) {
	h.actions = append(h.actions, id+":"+action)
	if id == "topt" && action == "toggle" {
		h.selected = !h.selected
		h.w.SetAccessibility(h.tree())
	}
}

type stage2AAsyncToggleHandler struct {
	recorder
	actions []string
	values  []string
}

func (h *stage2AAsyncToggleHandler) AXAction(id, action string) {
	h.actions = append(h.actions, id+":"+action)
}

func (h *stage2AAsyncToggleHandler) AXSetValue(id, value string) {
	h.values = append(h.values, id+"="+value)
}
