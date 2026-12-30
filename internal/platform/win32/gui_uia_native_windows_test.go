//go:build windows && (amd64 || arm64)

package win32

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	win32UIANativeStage1ClientEnv   = "AMBI_WIN32_UIA_STAGE1_CLIENT_FIXTURE"
	win32UIANativeStage1ShutdownEnv = "AMBI_WIN32_UIA_STAGE1_SHUTDOWN_FIXTURE"
)

const (
	uiaVtblElemRuntimeID   = 4
	uiaVtblElemCurrentProp = 10
	uiaVtblAutoAddStruct   = 37
	uiaVtblAutoRemStruct   = 38
	uiaTreeScopeSubtree    = 7
)

var (
	iidUIAStructChangedEventHandler = windows.GUID{
		Data1: 0xe81d1b4e, Data2: 0x11c5, Data3: 0x42f8,
		Data4: [8]byte{0x97, 0x54, 0xe7, 0x03, 0x6c, 0x79, 0xf0, 0x54},
	}
	procTestVariantClear       = uiaABIOleAut32.NewProc("VariantClear")
	procTestSafeArrayGetLBound = uiaABIOleAut32.NewProc("SafeArrayGetLBound")
	procTestSafeArrayGetUBound = uiaABIOleAut32.NewProc("SafeArrayGetUBound")
)

type win32UIANativeStage1Fixture struct {
	HWND        uintptr `json:"hwnd"`
	OverlayHWND uintptr `json:"overlay_hwnd"`
}

type recordedStructEvent struct {
	changeType int32
	name       string
	autoID     string
	runtimeID  []int32
}

type structHandlerState struct {
	mu     sync.Mutex
	events []recordedStructEvent
}

var (
	testStructHandlerPool comSlotPool[*structHandlerState]
	testStructHandlerCBs  = [...]uintptr{
		syscall.NewCallback(testStructHandlerQI),
		syscall.NewCallback(testStructHandlerAddRef),
		syscall.NewCallback(testStructHandlerRelease),
		syscall.NewCallback(testStructHandlerHandle),
	}
	testStructHandlerVtable = sync.OnceValue(func() uintptr {
		ptr := uiaAllocZeroed(unsafe.Sizeof(testStructHandlerCBs))
		if ptr != 0 {
			*(*[len(testStructHandlerCBs)]uintptr)(addrPointer(ptr)) = testStructHandlerCBs
		}
		return ptr
	})
)

type testStructHandlerCOM struct {
	vtable uintptr
	refs   comRefCount
	slot   int32
	gen    uint32
}

func newTestStructHandlerCOM(st *structHandlerState) (comObject, error) {
	vtbl := testStructHandlerVtable()
	if vtbl == 0 {
		return 0, hresultError("allocate struct handler vtable", uiaEOutOfMemory)
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(testStructHandlerCOM{}))
	if ptr == 0 {
		return 0, hresultError("allocate struct handler", uiaEOutOfMemory)
	}
	slot, gen := testStructHandlerPool.allocWithGen(st)
	own := (*testStructHandlerCOM)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return comObject(ptr), nil
}

func testStructHandlerQI(this, riid, out uintptr) uintptr {
	uiaClearPtr(out)
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(uiaEPointer)
	}
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != iidUIAStructChangedEventHandler {
		return uintptr(uiaENoInterface)
	}
	own := (*testStructHandlerCOM)(addrPointer(this))
	if own.refs.addRef() == 0 {
		return uintptr(uiaENoInterface)
	}
	*(*uintptr)(addrPointer(out)) = this
	return 0
}

func testStructHandlerAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr((*testStructHandlerCOM)(addrPointer(this)).refs.addRef())
}

func testStructHandlerRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*testStructHandlerCOM)(addrPointer(this))
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = testStructHandlerPool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, this)
	return 0
}

func readI4SafeArray(sa uintptr, destroy bool) []int32 {
	if sa == 0 {
		return nil
	}
	if destroy {
		defer call(procUiaSafeArrayDestroy, sa)
	}
	if findProcs([]*windows.LazyProc{procTestSafeArrayGetLBound, procTestSafeArrayGetUBound, procUiaSafeArrayAccessData, procUiaSafeArrayUnaccessData}) != nil {
		return nil
	}
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) ||
		hi < lo {
		return nil
	}
	n := int(hi - lo + 1)
	var dataPtr uintptr
	if failed(uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&dataPtr))))) || dataPtr == 0 {
		return nil
	}
	defer call(procUiaSafeArrayUnaccessData, sa)
	out := make([]int32, n)
	copy(out, unsafe.Slice((*int32)(addrPointer(dataPtr)), n))
	return out
}

func testStructHandlerHandle(this, sender, changeTypeRaw, runtimeIDSA uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*testStructHandlerCOM)(addrPointer(this))
	st, ok := testStructHandlerPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	ev := recordedStructEvent{
		changeType: int32(uint32(changeTypeRaw)),
		runtimeID:  readI4SafeArray(runtimeIDSA, false),
	}
	if sender != 0 {
		el := comObject(sender)
		ev.name = getElemPropString(el, uiaPropName)
		ev.autoID = getElemPropString(el, uiaPropAutomationID)
	}
	st.mu.Lock()
	st.events = append(st.events, ev)
	st.mu.Unlock()
	return 0
}

func getElemPropVariant(el comObject, propID int32) (uiaVariant, bool) {
	var v uiaVariant
	if el == 0 {
		return v, false
	}
	hr := el.call(uiaVtblElemCurrentProp, uintptr(uint32(propID)), uintptr(unsafe.Pointer(&v)))
	if failed(hr) {
		return uiaVariant{}, false
	}
	return v, true
}

func clearTestVariant(v *uiaVariant) {
	if v != nil && v.vt != uiaVariantTypeEmpty && procTestVariantClear.Find() == nil {
		call(procTestVariantClear, uintptr(unsafe.Pointer(v)))
	}
}

func getElemPropString(el comObject, propID int32) string {
	v, ok := getElemPropVariant(el, propID)
	if !ok {
		return ""
	}
	defer clearTestVariant(&v)
	if v.vt != uiaVariantTypeBSTR || v.data[0] == 0 {
		return ""
	}
	return readBSTR(uintptr(v.data[0]))
}

func getElemPropI4(el comObject, propID int32) (int32, bool) {
	v, ok := getElemPropVariant(el, propID)
	if !ok {
		return 0, false
	}
	defer clearTestVariant(&v)
	if v.vt != uiaVariantTypeI4 {
		return 0, false
	}
	return int32(uint32(v.data[0])), true
}

func getElemPropBool(el comObject, propID int32) (bool, bool) {
	v, ok := getElemPropVariant(el, propID)
	if !ok {
		return false, false
	}
	defer clearTestVariant(&v)
	if v.vt != uiaVariantTypeBool {
		return false, false
	}
	return int16(uint16(v.data[0])) != 0, true
}

func getElemRuntimeID(el comObject) []int32 {
	var sa uintptr
	if failed(el.call(uiaVtblElemRuntimeID, uintptr(unsafe.Pointer(&sa)))) || sa == 0 {
		return nil
	}
	return readI4SafeArray(sa, true)
}

type uiaStage1ParentHandler struct {
	recorder
	mu    sync.Mutex
	w     *window
	phase int
}

func (h *uiaStage1ParentHandler) AccessibilityPublicationChanged() {
	h.mu.Lock()
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *uiaStage1ParentHandler) Frame(platform.FrameInfo) {
	h.mu.Lock()
	w := h.w
	phase := h.phase
	h.mu.Unlock()
	if w == nil || !w.PublishesAccessibility() {
		return
	}
	w.SetAccessibility(buildStage1TestTree(phase))
}

func buildStage1TestTree(phase int) *platform.AXNode {
	idx0 := 0
	cnt2 := 2
	expTrue := true
	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "", W: 480, H: 360, Checked: -1, // empty Label tests HostRawElementProvider title merge
	}
	switch phase {
	case 0:
		root.Children = []*platform.AXNode{
			{ID: "h1", Role: "heading", Label: "Title", Level: 2, X: 10, Y: 10, W: 200, H: 30, Checked: -1},
			{ID: "dlg", Role: "alertdialog", Label: "Confirm", Modal: true, X: 10, Y: 50, W: 200, H: 120, Checked: -1, Children: []*platform.AXNode{
				{ID: "a", Role: "button", Label: "Alpha", Placeholder: "Press A", Description: "First button", Required: true, Invalid: true, X: 20, Y: 60, W: 80, H: 28, Checked: -1, Actions: []string{"press", "focus"}},
				{ID: "b", Role: "button", Label: "Beta", X: 110, Y: 60, W: 80, H: 28, Checked: -1, Expanded: &expTrue, HasPopup: "menu"},
			}},
			{ID: "live", Role: "status", Label: "Ready", Live: "off", X: 10, Y: 180, W: 160, H: 24, Checked: -1},
			{ID: "nav", Role: "navigation", Label: "Nav", X: 10, Y: 210, W: 160, H: 24, Checked: -1},
			{ID: "ban", Role: "banner", Label: "Top", X: 10, Y: 240, W: 160, H: 24, Checked: -1},
			{ID: "lst", Role: "listbox", Label: "Choices", Count: &cnt2, X: 10, Y: 270, W: 160, H: 60, Checked: -1, Children: []*platform.AXNode{
				{ID: "o1", Role: "option", Label: "One", Index: &idx0, X: 10, Y: 270, W: 160, H: 24, Checked: -1},
			}},
			{ID: "wv", Role: "webview", Label: "Web", X: 220, Y: 10, W: 200, H: 160, Checked: -1},
		}
	case 1: // ChildAdded("added")
		root = buildStage1TestTree(0)
		root.Children = append(root.Children, &platform.AXNode{
			ID: "added", Role: "button", Label: "Added", X: 220, Y: 200, W: 90, H: 28, Checked: -1,
		})
	case 2: // ChildrenReordered(dlg): swap a and b
		root = buildStage1TestTree(1)
		dlg := root.Children[1]
		dlg.Children[0], dlg.Children[1] = dlg.Children[1], dlg.Children[0]
	case 3: // ChildRemoved("added")
		root = buildStage1TestTree(2)
		root.Children = root.Children[:len(root.Children)-1]
	case 4: // ChildrenInvalidated(root): flip IsControlElement on "nav" -> unnamed region? use unnamed group
		root = buildStage1TestTree(3)
		root.Children = append(root.Children, &platform.AXNode{
			Role: "statictext", Label: "Anon1", X: 220, Y: 240, W: 60, H: 20, Checked: -1,
		})
	case 5: // Anon shape change triggers ChildrenInvalidated(root)
		root = buildStage1TestTree(4)
		root.Children = append(root.Children, &platform.AXNode{
			Role: "statictext", Label: "Anon2", X: 220, Y: 270, W: 60, H: 20, Checked: -1,
		})
	case 6: // Active SetRoot(nil)
		return nil
	}
	return root
}

// TestWin32UIANativeStage1E2E spawns itself with an MTA CUIAutomation8 client
// to verify the native UIA stage 1 tree, 27 properties, HostRawElementProvider,
// Overlay RefuseNonClientSupport, trayPanel, AMBI_ACCESSKIT=0 precedence, and
// real OS delivery of all four StructureChanged event kinds.
func TestWin32UIANativeStage1E2E(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage1ClientEnv); raw != "" {
		runWin32UIANativeStage1Client(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	// 1. AMBI_ACCESSKIT=0 must override AMBI_WIN32_UIA=1 and return ax == nil.
	t.Run("AccessKit0OverridesUIA1", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		t.Setenv("AMBI_ACCESSKIT", "0")
		pOff, wOff, stopOff := newUIATestWindow(t, platform.WindowOptions{Title: "Disabled", Width: 200, Height: 120}, &recorder{})
		installSkipDisconnectAllGuard(t, pOff)
		defer stopOff()
		if wOff.ax != nil || wOff.PublishesAccessibility() {
			t.Fatalf("AMBI_ACCESSKIT=0 did not override AMBI_WIN32_UIA=1: ax=%v", wOff.ax)
		}
	})

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	h := &uiaStage1ParentHandler{}
	var mainWin, overlayWin *window
	var panel *trayPanel
	var tr *tray
	readyCh := make(chan win32UIANativeStage1Fixture, 1)
	errCh := make(chan error, 4)

	go func() {
		errCh <- p.Run(func() {
			// 2. Overlay window must use ProviderOptions_RefuseNonClientSupport (0x62).
			wOver, err := p.NewWindow(platform.WindowOptions{
				Title: "Overlay UIA", Width: 320, Height: 200, TitleBar: platform.TitleBarOverlay, Hidden: true,
			}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("overlay window: %w", err)
				p.Quit()
				return
			}
			overlayWin = wOver.(*window)
			ob, ok := overlayWin.ax.adapter.(*uiaBridge)
			if !ok {
				errCh <- fmt.Errorf("overlay adapter = %T, want *uiaBridge", overlayWin.ax.adapter)
				p.Quit()
				return
			}
			if got := ob.nodeProviderOptions(ob.tree.root); got != uiaProviderOptionsOverlay {
				errCh <- fmt.Errorf("overlay providerOptions = %#x, want %#x", got, uiaProviderOptionsOverlay)
				p.Quit()
				return
			}
			overlayWin.SetAccessibility(&platform.AXNode{
				ID: "ow", Role: "window", W: 320, H: 200, Checked: -1,
				Children: []*platform.AXNode{{ID: "obtn", Role: "button", Label: "OverlayBtn", X: 10, Y: 10, W: 80, H: 24, Checked: -1}},
			})
			overlayWin.Activate()

			// 3. Native trayPanel uses *uiaBridge cleanly.
			trRaw, err := p.NewTray(platform.TraySpec{Tooltip: "UIA Tray"}, &trayRecorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewTray: %w", err)
				p.Quit()
				return
			}
			tr = trRaw.(*tray)
			tpRaw, err := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 200, Height: 150}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewTrayPanel: %w", err)
				p.Quit()
				return
			}
			panel = tpRaw.(*trayPanel)
			if panel.ax == nil {
				errCh <- fmt.Errorf("trayPanel missing native uiaBridge")
				p.Quit()
				return
			}
			if _, ok := panel.ax.adapter.(*uiaBridge); !ok {
				errCh <- fmt.Errorf("trayPanel adapter = %T, want *uiaBridge", panel.ax.adapter)
				p.Quit()
				return
			}

			// 4. Primary test window starts inactive until MTA client sends WM_GETOBJECT(-25).
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "Ambi Stage1 Host", Width: 480, Height: 360, Hidden: true}, h)
			if err != nil {
				errCh <- fmt.Errorf("main window: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			h.mu.Lock()
			h.w = mainWin
			h.mu.Unlock()
			mb, ok := mainWin.ax.adapter.(*uiaBridge)
			if !ok {
				errCh <- fmt.Errorf("main adapter = %T, want *uiaBridge", mainWin.ax.adapter)
				p.Quit()
				return
			}
			if got := mb.nodeProviderOptions(mb.tree.root); got != uiaProviderOptionsStandard {
				errCh <- fmt.Errorf("standard providerOptions = %#x, want %#x", got, uiaProviderOptionsStandard)
				p.Quit()
				return
			}
			mainWin.deliverFrame(platform.FrameInfo{})
			if mainWin.PublishesAccessibility() || uiaNodePool.activeCount() != 0 {
				errCh <- fmt.Errorf("unactivated window allocated COM state: pub=%v nodes=%d",
					mainWin.PublishesAccessibility(), uiaNodePool.activeCount())
				p.Quit()
				return
			}
			mainWin.Activate()
			readyCh <- win32UIANativeStage1Fixture{HWND: mainWin.hwnd, OverlayHWND: overlayWin.hwnd}
		})
	}()

	var fix win32UIANativeStage1Fixture
	select {
	case fix = <-readyCh:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("timed out waiting for stage 1 test windows")
	}

	payload, err := json.Marshal(fix)
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIANativeStage1E2E$")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage1ClientEnv+"="+string(payload))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		p.Quit()
		t.Fatal(err)
	}

	var childLog strings.Builder
	applyPhase := func(phase int) {
		done := make(chan struct{})
		p.Post(func() {
			h.mu.Lock()
			h.phase = phase
			h.mu.Unlock()
			mainWin.SetAccessibility(buildStage1TestTree(phase))
			close(done)
		})
		<-done
	}

	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		childLog.WriteString(line)
		childLog.WriteByte('\n')
		if !strings.HasPrefix(line, "SYNC:") {
			continue
		}
		switch strings.TrimPrefix(line, "SYNC:") {
		case "PHASE1":
			applyPhase(1)
			_, _ = io.WriteString(stdin, "OK\n")
		case "PHASE2":
			applyPhase(2)
			_, _ = io.WriteString(stdin, "OK\n")
		case "PHASE3":
			applyPhase(3)
			_, _ = io.WriteString(stdin, "OK\n")
		case "PHASE4":
			applyPhase(4)
			_, _ = io.WriteString(stdin, "OK\n")
		case "PHASE5":
			applyPhase(5)
			_, _ = io.WriteString(stdin, "OK\n")
		case "PHASE6":
			applyPhase(6)
			_, _ = io.WriteString(stdin, "OK\n")
		}
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		if clientErr != nil {
			clientErr = fmt.Errorf("subprocess timed out (%w): %w", ctxErr, clientErr)
		} else {
			clientErr = fmt.Errorf("subprocess timed out: %w", ctxErr)
		}
	}

	closed := make(chan struct{})
	p.Post(func() {
		if panel != nil {
			panel.Close()
		}
		if tr != nil {
			tr.Close()
		}
		if overlayWin != nil {
			overlayWin.Close()
		}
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
		t.Fatalf("stage 1 MTA subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	uiaDrainPools(t)
}

func runWin32UIANativeStage1Client(t *testing.T, raw string) {
	t.Helper()
	var fix win32UIANativeStage1Fixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()

	// Verify Overlay window exposes our subtree without duplicate caption chrome.
	overlayRoot, err := client.elementFromHandle(fix.OverlayHWND)
	if err != nil {
		t.Fatalf("overlay ElementFromHandle: %v", err)
	}
	oNodes, oFree := client.walkAll(overlayRoot)
	var sawOverlayBtn, sawSysClose bool
	for _, n := range oNodes {
		if n.Name == "OverlayBtn" {
			sawOverlayBtn = true
		}
		if n.Name == "Close" && n.ControlType == uiaControlTypeButton {
			sawSysClose = true
		}
	}
	oFree()
	overlayRoot.release()
	if !sawOverlayBtn || sawSysClose {
		t.Fatalf("overlay tree unexpected: sawOverlayBtn=%v sawSysClose=%v", sawOverlayBtn, sawSysClose)
	}

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("ElementFromHandle(%#x): %v", fix.HWND, err)
	}
	defer root.release()

	// Register StructureChanged handler across Subtree.
	evState := &structHandlerState{}
	handlerObj, err := newTestStructHandlerCOM(evState)
	if err != nil {
		t.Fatal(err)
	}
	defer handlerObj.release()
	if hr := client.auto.call(uiaVtblAutoAddStruct, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(handlerObj)); failed(hr) {
		t.Fatalf("AddStructureChangedEventHandler: %#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemStruct, uintptr(root), uintptr(handlerObj))

	// Wait for initial tree and verify HostRawElementProvider title merge + key properties.
	deadline := time.Now().Add(8 * time.Second)
	var byID map[string]uiaNodeSnapshot
	var releaseNodes func()
	for {
		if releaseNodes != nil {
			releaseNodes()
		}
		nodes, free := client.walkAll(root)
		releaseNodes = free
		byID = make(map[string]uiaNodeSnapshot, len(nodes))
		for _, n := range nodes {
			if id := getElemPropString(n.Elem, uiaPropAutomationID); id != "" {
				byID[id] = n
			}
		}
		if _, ok := byID["h1"]; ok && len(byID) >= 8 {
			break
		}
		if time.Now().After(deadline) {
			free()
			t.Fatalf("timed out waiting for initial stage 1 tree; saw IDs=%v", byID)
		}
		time.Sleep(40 * time.Millisecond)
	}
	defer releaseNodes()

	// Root Name inherits HWND title via HostRawElementProvider when AXNode.Label is empty.
	if got := getElemPropString(root, uiaPropName); got != "Ambi Stage1 Host" {
		t.Fatalf("root Name = %q, want HWND title %q", got, "Ambi Stage1 Host")
	}
	if fw := getElemPropString(root, uiaPropFrameworkID); fw != "ambi" {
		t.Fatalf("root FrameworkId = %q, want ambi", fw)
	}
	// Non-root runtime IDs must start with UiaAppendRuntimeId(3) and be distinct.
	aRID := getElemRuntimeID(byID["a"].Elem)
	bRID := getElemRuntimeID(byID["b"].Elem)
	if len(aRID) < 2 || len(bRID) < 2 || slices.Equal(aRID, bRID) {
		t.Fatalf("unexpected non-root runtimeIDs: a=%v b=%v", aRID, bRID)
	}
	// Spot-check key Stage 1 properties via GetCurrentPropertyValue.
	if hl, ok := getElemPropI4(byID["h1"].Elem, uiaPropHeadingLevel); !ok || hl != 80052 {
		t.Fatalf("h1 HeadingLevel = (%d, %v), want (80052, true)", hl, ok)
	}
	if ar := getElemPropString(byID["h1"].Elem, uiaPropAriaRole); ar != "heading" {
		t.Fatalf("h1 AriaRole = %q, want heading", ar)
	}
	if isDlg, ok := getElemPropBool(byID["dlg"].Elem, uiaPropIsDialog); !ok || !isDlg {
		t.Fatalf("dlg IsDialog = (%v, %v), want (true, true)", isDlg, ok)
	}
	if ap := getElemPropString(byID["dlg"].Elem, uiaPropAriaProperties); !strings.Contains(ap, "modal=true") {
		t.Fatalf("dlg AriaProperties = %q, want modal=true", ap)
	}
	if live, ok := getElemPropI4(byID["live"].Elem, uiaPropLiveSetting); !ok || live != uiaLiveSettingOff {
		t.Fatalf("live LiveSetting = (%d, %v), want (0, true)", live, ok)
	}
	if lm, ok := getElemPropI4(byID["nav"].Elem, uiaPropLandmarkType); !ok || lm != uiaLandmarkNavigation {
		t.Fatalf("nav LandmarkType = (%d, %v), want (80003, true)", lm, ok)
	}
	if loc := getElemPropString(byID["ban"].Elem, uiaPropLocalizedLandmarkType); loc != "banner" {
		t.Fatalf("ban LocalizedLandmarkType = %q, want banner", loc)
	}
	if pos, ok := getElemPropI4(byID["o1"].Elem, uiaPropPositionInSet); !ok || pos != 1 {
		t.Fatalf("o1 PositionInSet = (%d, %v), want (1, true)", pos, ok)
	}
	if sz, ok := getElemPropI4(byID["o1"].Elem, uiaPropSizeOfSet); !ok || sz != 2 {
		t.Fatalf("o1 SizeOfSet = (%d, %v), want (2, true)", sz, ok)
	}
	if desc := getElemPropString(byID["a"].Elem, uiaPropFullDescription); desc != "First button" {
		t.Fatalf("a FullDescription = %q", desc)
	}
	if help := getElemPropString(byID["a"].Elem, uiaPropHelpText); help != "Press A" {
		t.Fatalf("a HelpText = %q", help)
	}
	if req, ok := getElemPropBool(byID["a"].Elem, uiaPropIsRequiredForForm); !ok || !req {
		t.Fatalf("a IsRequiredForForm = (%v, %v)", req, ok)
	}
	if valid, ok := getElemPropBool(byID["a"].Elem, uiaPropIsDataValidForForm); !ok || valid {
		t.Fatalf("a IsDataValidForForm = (%v, %v), want (false, true)", valid, ok)
	}
	if ct, ok := getElemPropI4(byID["wv"].Elem, uiaPropControlType); !ok || ct != uiaControlTypePane {
		t.Fatalf("wv ControlType = (%d, %v), want Pane(50033)", ct, ok)
	}
	if pid, ok := getElemPropI4(byID["a"].Elem, uiaPropProcessID); !ok || pid <= 0 {
		t.Fatalf("a ProcessId = (%d, %v)", pid, ok)
	}

	stdin := bufio.NewReader(os.Stdin)
	step := func(tag string) {
		fmt.Printf("SYNC:%s\n", tag)
		_, _ = stdin.ReadString('\n')
	}
	waitEvent := func(desc string, match func(recordedStructEvent) bool) {
		dl := time.Now().Add(6 * time.Second)
		for time.Now().Before(dl) {
			evState.mu.Lock()
			found := slices.ContainsFunc(evState.events, match)
			evState.mu.Unlock()
			if found {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		evState.mu.Lock()
		dump := fmt.Sprintf("%+v", evState.events)
		evState.mu.Unlock()
		t.Fatalf("timed out waiting for %s; events=%s", desc, dump)
	}

	// Phase 1: ChildAdded passes newly added child provider with empty runtimeID.
	step("PHASE1")
	waitEvent("ChildAdded(added)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildAdded && ev.autoID == "added" && len(ev.runtimeID) == 0
	})
	// Phase 2: ChildrenReordered on "dlg".
	step("PHASE2")
	waitEvent("ChildrenReordered(dlg)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildrenReordered && ev.autoID == "dlg" && len(ev.runtimeID) == 0
	})
	// Phase 3: ChildRemoved on root passes [3, removedRuntimeID].
	step("PHASE3")
	waitEvent("ChildRemoved(win)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildRemoved && ev.autoID == "win" && len(ev.runtimeID) >= 2
	})
	// Phase 4: Wait until Anon1 lands before mutating anon shape in Phase 5.
	step("PHASE4")
	waitEvent("ChildAdded(Anon1)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildAdded && ev.name == "Anon1" && len(ev.runtimeID) == 0
	})
	// Phase 5: Anon shape change triggers ChildrenInvalidated(win).
	step("PHASE5")
	waitEvent("ChildrenInvalidated(win, anon)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildrenInvalidated && ev.autoID == "win" && len(ev.runtimeID) == 0
	})
	// Phase 6: Active SetRoot(nil) clears subtree, resets root props (autoID=""),
	// keeps HostRawElementProvider title merge, and emits ChildrenInvalidated.
	evState.mu.Lock()
	evState.events = nil
	evState.mu.Unlock()
	step("PHASE6")
	waitEvent("ChildrenInvalidated(root, clear)", func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildrenInvalidated && ev.autoID == "" && ev.name == "Ambi Stage1 Host" && len(ev.runtimeID) == 0
	})
}

func TestWin32UIANativeStage1LifecycleAndEdgeCases(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "Lifecycle", Width: 300, Height: 200}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	b := w.ax.adapter.(*uiaBridge)

	// 1. Trigger real WM_GETOBJECT(-25) while uiBusy == 1 -> stays Placeholder with exposedPlaceholder=true.
	p.enterUI()
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
	}
	if b.state != uiaBridgePlaceholder || !b.exposedPlaceholder || b.Pending() {
		t.Fatalf("expected Placeholder/exposed/!Pending, got state=%d exposed=%v pending=%v",
			b.state, b.exposedPlaceholder, b.Pending())
	}
	p.leaveUI()

	// 2. First tree promotes Placeholder -> Active and queues ChildrenInvalidated(root).
	rootBase := b.tree.root.comBase
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{{ID: "c1", Role: "button", Label: "One", X: 10, Y: 10, W: 60, H: 24, Checked: -1}},
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.state != uiaBridgeActive || b.exposedPlaceholder || b.Pending() || b.tree.root.comBase != rootBase {
		t.Fatalf("promotion unexpected: state=%d exposed=%v pending=%v sameRoot=%v",
			b.state, b.exposedPlaceholder, b.Pending(), b.tree.root.comBase == rootBase)
	}

	// 3. Announce returns AnnounceNoListener when hidden and AnnounceDelivered when visible.
	if res := w.Announce("msg", false); res != platform.AnnounceNoListener {
		t.Fatalf("hidden Announce = %v, want AnnounceNoListener", res)
	}
	w.hidden = false
	if res := w.Announce("msg", false); res != platform.AnnounceDelivered {
		t.Fatalf("Announce = %v, want AnnounceDelivered", res)
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	w.hidden = true

	// 4. Active SetRoot(nil) clears subtree, resets root props/bounds, keeps
	// root COM shell, and falls back to live GetClientRect for boundingRect.
	w.SetAccessibility(&platform.AXNode{
		ID: "old-root", Role: "alertdialog", Label: "Stale", Description: "Old", Modal: true, W: 120, H: 80, Checked: -1,
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	w.SetAccessibility(nil)
	p.axFlushPosted = false
	p.flushAccessibility()
	if len(b.tree.nodes) != 1 || b.tree.root.comBase != rootBase || b.Pending() {
		t.Fatalf("SetRoot(nil) unexpected: nodes=%d sameRoot=%v pending=%v",
			len(b.tree.nodes), b.tree.root.comBase == rootBase, b.Pending())
	}
	if !b.tree.root.clientBounds.empty() || b.tree.root.props != defaultUIARootProps() {
		t.Fatalf("SetRoot(nil) retained stale root metadata: bounds=%+v props=%+v", b.tree.root.clientBounds, b.tree.root.props)
	}
	w.hidden = false
	var clearedRC uiaRect
	if hr := (&uiaBridgeNode{bridge: b, rec: b.tree.root}).boundingRect(&clearedRC); hr != 0 || clearedRC.width <= 0 || clearedRC.height <= 0 {
		w.hidden = true
		t.Fatalf("SetRoot(nil) root boundingRect fallback failed: hr=%#x rc=%+v", hr, clearedRC)
	}
	w.hidden = true

	// 5. Queue -> retire-sender -> drain skips dead sender without allocating COM shell.
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 300, H: 200, Checked: -1,
		Children: []*platform.AXNode{{ID: "ephemeral", Role: "button", Label: "Tmp", W: 40, H: 20, Checked: -1}},
	})
	w.syncAccessKitStagedState()
	b.Update()
	deadRec := b.tree.nodes[uiaNodeKey{id: "ephemeral"}]
	if deadRec == nil {
		t.Fatal("expected ephemeral node in tree after Update")
	}
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{kind: uiaEventStruct, structKind: uiaStructChildrenInvalidated, sender: deadRec, senderRuntimeID: deadRec.runtimeID})
	deadRec.retired = true
	if blocked := w.flushUIAEvents(b); blocked || b.hasEvents() || deadRec.comBase != 0 {
		t.Fatalf("retired sender drain unexpected: blocked=%v pending=%v comBase=%#x",
			blocked, b.hasEvents(), deadRec.comBase)
	}

	// 6. Navigate(99) returns E_INVALIDARG; clearWithGen fails all methods
	// including get_ProviderOptions; *uiaRetiredNode answers only the 6
	// disconnect queries and rejects all other methods/stubs with
	// UIA_E_ELEMENTNOTAVAILABLE while releasing rootBase on child 1->0.
	frag := comObject(rootBase + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
	var navOut uintptr
	if hr := frag.call(3, 99, uintptr(unsafe.Pointer(&navOut))); hr != uiaEInvalidArg || navOut != 0 {
		t.Fatalf("Navigate(99) = (%#x, %#x), want E_INVALIDARG/0", hr, navOut)
	}
	clearedBase, err := newUIANodeCOM(uiaNodeRootMask, &uiaBridgeNode{bridge: b, rec: b.tree.root})
	if err != nil {
		t.Fatal(err)
	}
	clearedOwn := (*uiaNodeCOM)(addrPointer(clearedBase))
	uiaNodePool.clearWithGen(int(clearedOwn.slot), clearedOwn.gen)
	func() {
		defer uiaNodeReleaseBase(clearedBase)
		assertClearedFails(t, clearedBase)
	}()

	assertRetiredTombstones(t, w.hwnd)

	// 7. InSendMessageEx backoff aggregates both phases and suppresses spin until retry fires.
	inSend := true
	var armedTok uint64
	var retryCount int
	p.uia.inSendMessage = func() bool { return inSend }
	p.uia.scheduleRetry = func(tok uint64) {
		armedTok = tok
		retryCount++
	}
	p.postAX = func() bool {
		p.axFlushPosted = true
		return true
	}
	b.eventQueue = append(b.eventQueue, uiaQueuedEvent{kind: uiaEventStruct, structKind: uiaStructChildrenInvalidated, sender: b.tree.root, senderRuntimeID: 0})
	w.ax.updateNeeded = true
	p.axFlushPosted = false
	p.flushAccessibility()
	if !p.uia.retry.armed || retryCount != 1 || !b.hasEvents() {
		t.Fatalf("backoff did not arm: armed=%v retries=%d pendingEv=%v", p.uia.retry.armed, retryCount, b.hasEvents())
	}
	p.axFlushPosted = false
	p.maybeScheduleAccessibilityFlush()
	if p.axFlushPosted {
		t.Fatal("maybeScheduleAccessibilityFlush spun while retryArmed=true")
	}
	inSend = false
	p.onUIARetry(armedTok)
	p.axFlushPosted = false
	p.flushAccessibility()
	if p.uia.retry.armed || b.hasEvents() {
		t.Fatalf("retry did not clear and drain: armed=%v pendingEv=%v", p.uia.retry.armed, b.hasEvents())
	}
	p.uia.inSendMessage = nil
	p.uia.scheduleRetry = nil
	p.postAX = nil

	// 8. shutdownUIA skips UiaDisconnectAllProviders when ffiTripped() is true.
	if qBase, err := newUIANodeCOM(uiaNodeChildMask, &uiaBridgeNode{bridge: b, rec: b.tree.root}); err != nil {
		t.Fatal(err)
	} else {
		qOwn := (*uiaNodeCOM)(addrPointer(qBase))
		uiaNodePool.clearWithGen(int(qOwn.slot), qOwn.gen)
		p.uia.disconnectQueue.enqueue(qBase, uiaNodeAddRefBase)
		uiaNodeReleaseBase(qBase)
		g := platform.NewFFIGuard(nil)
		platform.BeginActiveFFIGuard(g)
		p.ffi.guard = g
		platform.CatchActiveFFIPanic("test-fatal")
		p.shutdownUIA()
		if p.uia.disconnectQueue.len() != 1 {
			t.Fatalf("shutdownUIA drained queue despite ffiTripped: len=%d", p.uia.disconnectQueue.len())
		}
		p.ffi.guard = nil
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		// Clean up the synthetic cleared entry before stop() asserts empty queues.
		p.uia.disconnectQueue.drainAfterDisconnectAll(uiaNodeReleaseBase)
	}

	stop()
	uiaDrainPools(t)
}

func assertClearedFails(t *testing.T, base uintptr) {
	t.Helper()
	var i32 int32
	var ptr uintptr
	var v uiaVariant
	var rc uiaRect
	simple := comObject(base)
	frag := comObject(base + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
	froot := comObject(base + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0)))
	checks := []struct {
		name string
		hr   uint32
	}{
		{"get_ProviderOptions", simple.call(3, uintptr(unsafe.Pointer(&i32)))},
		{"GetPatternProvider", simple.call(4, uintptr(uiaValuePatternID), uintptr(unsafe.Pointer(&ptr)))},
		{"GetPropertyValue(30020)", simple.call(5, uintptr(uint32(uiaPropNativeWindowHandle)), uintptr(unsafe.Pointer(&v)))},
		{"get_HostRawElementProvider", simple.call(6, uintptr(unsafe.Pointer(&ptr)))},
		{"Navigate", frag.call(3, uintptr(uiaNavParent), uintptr(unsafe.Pointer(&ptr)))},
		{"GetRuntimeId", frag.call(4, uintptr(unsafe.Pointer(&ptr)))},
		{"get_BoundingRectangle", frag.call(5, uintptr(unsafe.Pointer(&rc)))},
		{"GetEmbeddedFragmentRoots", frag.call(6, uintptr(unsafe.Pointer(&ptr)))},
		{"SetFocus", frag.call(7)},
		{"get_FragmentRoot", frag.call(8, uintptr(unsafe.Pointer(&ptr)))},
		{"ElementProviderFromPoint", uint32(uiaHandleElemFromPointBits(uintptr(froot), 0, 0, uintptr(unsafe.Pointer(&ptr))))},
		{"GetFocus", froot.call(4, uintptr(unsafe.Pointer(&ptr)))},
	}
	for _, c := range checks {
		if c.hr != hrUIAElementNotAvailable {
			t.Fatalf("cleared %s = %#x, want ELEMENTNOTAVAILABLE", c.name, c.hr)
		}
	}
}

func assertRetiredTombstones(t *testing.T, hwnd uintptr) {
	t.Helper()
	before := uiaNodePool.activeCount()
	rBase, err := newUIANodeCOM(uiaNodeRootMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsOverlay,
		runtimeID:    0,
		hwnd:         hwnd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if uiaNodeAddRefBase(rBase) == 0 {
		t.Fatal("root tombstone AddRef failed")
	}
	cBase, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard,
		runtimeID:    7,
		rootBase:     rBase,
	})
	if err != nil {
		uiaNodeReleaseBase(rBase)
		uiaNodeReleaseBase(rBase)
		t.Fatal(err)
	}
	// Drop creator's extra root ref; child tombstone owns the remaining ref.
	uiaNodeReleaseBase(rBase)

	var opt int32
	var ptr uintptr
	var v uiaVariant
	var rc uiaRect
	rSimple := comObject(rBase)
	rFrag := comObject(rBase + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
	rFRoot := comObject(rBase + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0)))
	if hr := rSimple.call(3, uintptr(unsafe.Pointer(&opt))); hr != 0 || opt != uiaProviderOptionsOverlay {
		t.Fatalf("retired root get_ProviderOptions = (%#x, %#x)", hr, opt)
	}
	if hr := rSimple.call(5, uintptr(uint32(uiaPropNativeWindowHandle)), uintptr(unsafe.Pointer(&v))); hr != 0 || v.vt != 0 {
		t.Fatalf("retired root GetPropertyValue(30020) = (%#x, vt=%d)", hr, v.vt)
	}
	if hr := rSimple.call(5, uintptr(uint32(uiaPropControlType)), uintptr(unsafe.Pointer(&v))); hr != hrUIAElementNotAvailable {
		t.Fatalf("retired root GetPropertyValue(ControlType) = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if hr := rSimple.call(6, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr == 0 {
		t.Fatalf("retired root HostRawElementProvider(live hwnd) = (%#x, %#x)", hr, ptr)
	}
	comObject(ptr).release()
	if hr := rFrag.call(3, uintptr(uiaNavParent), uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr != 0 {
		t.Fatalf("retired root Navigate = (%#x, %#x)", hr, ptr)
	}
	if hr := rFrag.call(4, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr != 0 {
		t.Fatalf("retired root GetRuntimeId = (%#x, %#x)", hr, ptr)
	}
	wantRFRoot := rBase + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0))
	if hr := rFrag.call(8, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr != wantRFRoot {
		t.Fatalf("retired root get_FragmentRoot = (%#x, %#x), want (0, %#x)", hr, ptr, wantRFRoot)
	}
	comObject(ptr).release()
	for _, tc := range []struct {
		name string
		hr   uint32
	}{
		{"GetPatternProvider", rSimple.call(4, uintptr(uiaValuePatternID), uintptr(unsafe.Pointer(&ptr)))},
		{"get_BoundingRectangle", rFrag.call(5, uintptr(unsafe.Pointer(&rc)))},
		{"GetEmbeddedFragmentRoots", rFrag.call(6, uintptr(unsafe.Pointer(&ptr)))},
		{"SetFocus", rFrag.call(7)},
		{"ElementProviderFromPoint", uint32(uiaHandleElemFromPointBits(uintptr(rFRoot), 0, 0, uintptr(unsafe.Pointer(&ptr))))},
		{"GetFocus", rFRoot.call(4, uintptr(unsafe.Pointer(&ptr)))},
	} {
		if tc.hr != hrUIAElementNotAvailable {
			t.Fatalf("retired root %s = %#x, want ELEMENTNOTAVAILABLE", tc.name, tc.hr)
		}
	}

	cSimple := comObject(cBase)
	cFrag := comObject(cBase + uintptr(uiaSlotFragment)*unsafe.Sizeof(uintptr(0)))
	if hr := cSimple.call(6, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr != 0 {
		t.Fatalf("retired child HostRawElementProvider = (%#x, %#x)", hr, ptr)
	}
	if hr := cFrag.call(4, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr == 0 {
		t.Fatalf("retired child GetRuntimeId = (%#x, %#x)", hr, ptr)
	}
	gotRID := readI4SafeArray(ptr, true)
	if !slices.Equal(gotRID, []int32{uiaAppendRuntimeID, 7}) {
		t.Fatalf("retired child runtimeID = %v, want [3 7]", gotRID)
	}
	if hr := cFrag.call(8, uintptr(unsafe.Pointer(&ptr))); hr != 0 || ptr != wantRFRoot {
		t.Fatalf("retired child get_FragmentRoot = (%#x, %#x), want (0, %#x)", hr, ptr, wantRFRoot)
	}
	comObject(ptr).release()

	// Verify dead-HWND retired root rejects HostRawElementProvider without touching UIA.
	rOwn := (*uiaNodeCOM)(addrPointer(rBase))
	if rh, ok := uiaNodePool.getWithGen(int(rOwn.slot), rOwn.gen); ok {
		rh.(*uiaRetiredNode).hwndDead.Store(true)
	}
	if hr := rSimple.call(6, uintptr(unsafe.Pointer(&ptr))); hr != hrUIAElementNotAvailable {
		t.Fatalf("dead-HWND retired root HostRawElementProvider = %#x, want ELEMENTNOTAVAILABLE", hr)
	}

	// Releasing child 1->0 automatically releases rootBase via uiaNodeFinishRelease.
	uiaNodeReleaseBase(cBase)
	if got := uiaNodePool.activeCount(); got != before {
		t.Fatalf("pool activeCount after retired child 1->0 = %d, want %d", got, before)
	}
}

func TestWin32UIANativeStage1HoldDestroyInterceptsWMGetObject(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "HoldDestroy", Width: 240, Height: 160}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	hwnd := w.hwnd
	if err := triggerRealWMGetObject(hwnd); err != nil {
		t.Fatalf("initial real WM_GETOBJECT(-25) failed: %v", err)
	}
	var hits int
	var lastHWND uintptr
	prevHook := onClosedWMGetObject
	onClosedWMGetObject = func(h uintptr) {
		hits++
		lastHWND = h
	}
	t.Cleanup(func() { onClosedWMGetObject = prevHook })

	release := w.HoldDestroy()
	if release == nil {
		t.Fatal("HoldDestroy returned nil")
	}
	w.Close()
	if p.windows[hwnd] != nil || p.pendingDestroyWindow(hwnd) != w || w.destroyed {
		t.Fatalf("unexpected HoldDestroy state: map=%v pending=%v destroyed=%v",
			p.windows[hwnd], p.pendingDestroyWindow(hwnd), w.destroyed)
	}

	// Real SendMessageW hits wndProc -> pendingDestroyWindow -> interceptClosedWMGetObject.
	if lres := call(procSendMessageW, hwnd, wmGetObject, 0, ^uintptr(24)); lres != 0 || hits != 1 || lastHWND != hwnd {
		t.Fatalf("SendMessageW(pendingDestroy) = %#x hits=%d hwnd=%#x, want 0/1/%#x", lres, hits, lastHWND, hwnd)
	}
	// Direct w.handle(w.closed) hits the second interception site.
	if lres := w.handle(wmGetObject, 0, ^uintptr(24)); lres != 0 || hits != 2 {
		t.Fatalf("w.handle(closed) = %#x hits=%d, want 0/2", lres, hits)
	}

	release()
	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}

func TestWin32UIANativeStage1DeadHWNDQuarantinesWithoutDisconnect(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "DeadHWND", Width: 240, Height: 160}, &recorder{})
	hwnd := w.hwnd
	defer func() {
		// Drain quarantined entries and destroy the live OS HWND before shutdown.
		p.uia.disconnectQueue.drainAfterDisconnectAll(uiaNodeReleaseBase)
		if hwnd != 0 && call(procIsWindow, hwnd) != 0 {
			call(procDestroyWindow, hwnd)
		}
		stop()
	}()
	installSkipDisconnectAllGuard(t, p)

	rBase, err := newUIANodeCOM(uiaNodeRootMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard,
		runtimeID:    0,
		hwnd:         hwnd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if uiaNodeAddRefBase(rBase) == 0 {
		t.Fatal("root tombstone AddRef failed")
	}
	cBase, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard,
		runtimeID:    11,
		hwnd:         hwnd,
		rootBase:     rBase,
	})
	if err != nil {
		uiaNodeReleaseBase(rBase)
		uiaNodeReleaseBase(rBase)
		t.Fatal(err)
	}
	uiaNodeReleaseBase(rBase)

	p.uia.disconnectQueue.enqueue(cBase, uiaNodeAddRefBase)
	uiaNodeReleaseBase(cBase)
	p.uia.disconnectQueue.enqueue(rBase, uiaNodeAddRefBase)
	uiaNodeReleaseBase(rBase)

	var disconnectCalls int
	prevDisc := uiaDisconnectProviderFn
	uiaDisconnectProviderFn = func(uintptr) uint32 {
		disconnectCalls++
		return 0
	}
	t.Cleanup(func() { uiaDisconnectProviderFn = prevDisc })

	// completeNCDestroy must mark the matching root tombstone hwndDead so draining
	// quarantines both child and root with zero UiaDisconnectProvider calls.
	w.completeNCDestroy(hwnd)
	if blocked := p.drainUIADisconnectQueueForDestroy(); blocked {
		t.Fatal("dead-HWND drain unexpectedly reported blocked")
	}
	if disconnectCalls != 0 {
		t.Fatalf("UiaDisconnectProvider called %d times on dead HWND, want 0", disconnectCalls)
	}
	if gotLen, gotQuar := p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); gotLen != 0 || gotQuar != 2 {
		t.Fatalf("dead-HWND queue = (len=%d, quar=%d), want (0, 2)", gotLen, gotQuar)
	}
	if drained := p.uia.disconnectQueue.drainAfterDisconnectAll(uiaNodeReleaseBase); drained != 2 {
		t.Fatalf("drainAfterDisconnectAll = %d, want 2", drained)
	}

	// Subcase: quarantined child still anchors a root tombstone already popped
	// from disconnectQueue; completeNCDestroy must mark that root dead via rootBase.
	r2Base, err := newUIANodeCOM(uiaNodeRootMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard,
		runtimeID:    0,
		hwnd:         hwnd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if uiaNodeAddRefBase(r2Base) == 0 {
		t.Fatal("r2 AddRef failed")
	}
	c2Base, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{
		providerOpts: uiaProviderOptionsStandard,
		runtimeID:    12,
		hwnd:         hwnd,
		rootBase:     r2Base,
	})
	if err != nil {
		uiaNodeReleaseBase(r2Base)
		uiaNodeReleaseBase(r2Base)
		t.Fatal(err)
	}
	uiaNodeReleaseBase(r2Base)
	p.uia.disconnectQueue.quarantine = append(p.uia.disconnectQueue.quarantine, c2Base)
	w.completeNCDestroy(hwnd)
	r2Own := (*uiaNodeCOM)(addrPointer(r2Base))
	r2Handler, ok := uiaNodePool.getWithGen(int(r2Own.slot), r2Own.gen)
	if !ok {
		t.Fatal("anchored root tombstone missing from pool")
	}
	if !r2Handler.(*uiaRetiredNode).hwndDead.Load() {
		t.Fatal("completeNCDestroy did not mark root tombstone anchored by quarantined child dead")
	}
	var hostOut uintptr
	if hr := comObject(r2Base).call(6, uintptr(unsafe.Pointer(&hostOut))); hr != hrUIAElementNotAvailable {
		t.Fatalf("anchored dead root HostRawElementProvider = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if drained := p.uia.disconnectQueue.drainAfterDisconnectAll(uiaNodeReleaseBase); drained != 1 {
		t.Fatalf("anchored drainAfterDisconnectAll = %d, want 1", drained)
	}
	uiaAssertPoolsEmpty(t)
}

func TestWin32UIANativeStage1RejectsMTAFirstActivation(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	var axEvents int64
	prevNote := uiaNoteExternalEvent
	uiaNoteExternalEvent = func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axEvents++
		}
	}
	t.Cleanup(func() { uiaNoteExternalEvent = prevNote })

	errCh := make(chan error, 1)
	go func() {
		// Intentionally do NOT call runtime.UnlockOSThread so Go discards this
		// MTA-initialized OS thread instead of polluting STA tests.
		runtime.LockOSThread()
		const coinitMultithreaded = 0
		hr := uint32(call(procCoInitializeEx, 0, coinitMultithreaded))
		if failed(hr) {
			errCh <- hresultError("CoInitializeEx(MTA)", hr)
			return
		}
		defer call(procCoUninitialize)

		p := &plat{windows: make(map[uintptr]*window)}
		if err := p.initCOM(); err != nil {
			errCh <- fmt.Errorf("initCOM on MTA: %w", err)
			return
		}
		if p.staReady() {
			errCh <- fmt.Errorf("staReady() returned true on MTA thread")
			return
		}
		w := &window{p: p, ready: true}
		b := newUIABridge(w)
		w.ax = &accessKitWindow{adapter: b}
		if lres, ok := b.HandleWMGetObject(0, ^uintptr(24)); lres != 0 || ok {
			errCh <- fmt.Errorf("HandleWMGetObject on MTA = (%#x, %v), want (0, false)", lres, ok)
			return
		}
		if p.uia.state != uiaPlatformSTARejected || b.Publishes() || uiaNodePool.activeCount() != 0 {
			errCh <- fmt.Errorf("unexpected state after MTA reject: plat=%v publishes=%v active=%d",
				p.uia.state, b.Publishes(), uiaNodePool.activeCount())
			return
		}
		errCh <- nil
	}()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	if axEvents == 0 {
		t.Fatal("MTA first WM_GETOBJECT(-25) did not attribute ExternalEventAccessibility")
	}
}

func TestWin32UIANativeStage1ShutdownDisconnectAllSubprocess(t *testing.T) {
	if os.Getenv(win32UIANativeStage1ShutdownEnv) == "1" {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		t.Setenv("AMBI_WIN32_UIA", "1")
		t.Setenv("AMBI_ACCESSKIT", "")

		p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "ShutdownAll", Width: 240, Height: 160}, &recorder{})
		if err := triggerRealWMGetObject(w.hwnd); err != nil {
			stop()
			t.Fatalf("triggerRealWMGetObject: %v", err)
		}
		// Seed a quarantined retired node so real production shutdown() must call
		// UiaDisconnectAllProviders and drain quarantine to activeCount() == 0.
		qBase, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{
			providerOpts: uiaProviderOptionsStandard,
			runtimeID:    42,
		})
		if err != nil {
			stop()
			t.Fatal(err)
		}
		p.uia.disconnectQueue.quarantine = append(p.uia.disconnectQueue.quarantine, qBase)
		if p.uia.disconnectQueue.quarantinedLen() != 1 {
			stop()
			t.Fatalf("expected 1 quarantined entry before shutdown")
		}
		stop()
		if p.uia.disconnectQueue.len() != 0 || p.uia.disconnectQueue.quarantinedLen() != 0 {
			t.Fatalf("production shutdown left queue entries: len=%d quar=%d",
				p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen())
		}
		uiaAssertPoolsEmpty(t)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIANativeStage1ShutdownDisconnectAllSubprocess$")
	cmd.Env = append(os.Environ(), win32UIANativeStage1ShutdownEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shutdown subprocess failed: %v\n%s", err, out)
	}
}

func installSkipDisconnectAllGuard(t *testing.T, p *plat) {
	t.Helper()
	prev := uiaDisconnectAllProvidersFn
	uiaDisconnectAllProvidersFn = func() uint32 {
		if qLen, qQuar := p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); qLen != 0 || qQuar != 0 {
			t.Errorf("in-process test skipped UiaDisconnectAllProviders with non-empty queue: len=%d quar=%d", qLen, qQuar)
		}
		return 0
	}
	t.Cleanup(func() { uiaDisconnectAllProvidersFn = prev })
}

func TestWin32UIANativeStage1Stress100SyncAnd100Async(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	if err := findProcs(requiredProcs); err != nil {
		t.Fatal(err)
	}
	inst := call(procGetModuleHandleW, 0)
	if err := registerClasses(inst); err != nil {
		t.Fatal(err)
	}
	p := &plat{instance: inst, windows: make(map[uintptr]*window), running: true}
	installSkipDisconnectAllGuard(t, p)
	p.setThread(windows.GetCurrentThreadId())
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another win32 plat was active")
	}
	if err := p.initCOM(); err != nil {
		p.setThread(0)
		active.CompareAndSwap(p, nil)
		t.Fatal(err)
	}
	defer func() {
		if !p.dead {
			p.shutdown()
		}
	}()

	fetchElem, stopMTA := startUIAMTAFetcher(t)
	defer stopMTA()

	root := &platform.AXNode{
		ID: "win", Role: "window", W: 200, H: 120, Checked: -1,
		Children: []*platform.AXNode{{ID: "btn", Role: "button", Label: "Go", W: 60, H: 24, Checked: -1}},
	}
	for i := range 100 {
		wRaw, err := p.NewWindow(platform.WindowOptions{Title: fmt.Sprintf("Sync %d", i), Width: 200, Height: 120, Hidden: true}, &recorder{})
		if err != nil {
			t.Fatalf("sync #%d NewWindow: %v", i, err)
		}
		w := wRaw.(*window)
		w.SetAccessibility(root)
		if err := fetchElem(w.hwnd); err != nil {
			t.Fatalf("sync #%d ElementFromHandle: %v", i, err)
		}
		b := w.ax.adapter.(*uiaBridge)
		child := b.tree.nodes[uiaNodeKey{id: "btn"}]
		if child == nil {
			t.Fatalf("sync #%d missing child btn", i)
		}
		if _, err := b.ensureCOM(child); err != nil {
			t.Fatalf("sync #%d ensureCOM(btn): %v", i, err)
		}
		call(procDestroyWindow, w.hwnd)
		p.flushAccessibility()
	}
	for i := range 100 {
		wRaw, err := p.NewWindow(platform.WindowOptions{Title: fmt.Sprintf("Async %d", i), Width: 200, Height: 120, Hidden: true}, &recorder{})
		if err != nil {
			t.Fatalf("async #%d NewWindow: %v", i, err)
		}
		w := wRaw.(*window)
		w.SetAccessibility(root)
		if err := fetchElem(w.hwnd); err != nil {
			t.Fatalf("async #%d ElementFromHandle: %v", i, err)
		}
		b := w.ax.adapter.(*uiaBridge)
		child := b.tree.nodes[uiaNodeKey{id: "btn"}]
		if child == nil {
			t.Fatalf("async #%d missing child btn", i)
		}
		if _, err := b.ensureCOM(child); err != nil {
			t.Fatalf("async #%d ensureCOM(btn): %v", i, err)
		}
		w.Close()
		p.flushPendingDestroys()
		p.flushAccessibility()
	}
	stopMTA()
	uiaDrainPools(t)
	p.shutdown()
	uiaAssertPoolsEmpty(t)
}

func uiaDrainPools(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var m msg
	for (uiaNodePool.activeCount() != 0 || uiaTextRangePool.activeCount() != 0) && time.Now().Before(deadline) {
		for peekMessage(&m, 0, 0, 0, pmRemove) {
			call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
			call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
		}
		time.Sleep(5 * time.Millisecond)
	}
	uiaAssertPoolsEmpty(t)
}

func startUIAMTAFetcher(t *testing.T) (fetch func(uintptr) error, stop func()) {
	t.Helper()
	type req struct {
		hwnd uintptr
		done chan error
	}
	reqCh := make(chan req)
	doneCh := make(chan struct{})
	initErr := make(chan error, 1)
	go func() {
		defer close(doneCh)
		client, err := newUIAClient()
		if err != nil {
			initErr <- err
			return
		}
		defer client.close()
		initErr <- nil
		for r := range reqCh {
			el, ferr := client.elementFromHandle(r.hwnd)
			if ferr == nil {
				el.release()
			}
			r.done <- ferr
		}
	}()
	if err := <-initErr; err != nil {
		<-doneCh
		t.Fatalf("startUIAMTAFetcher: %v", err)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			close(reqCh)
			<-doneCh
		})
	}
	t.Cleanup(stop)
	fetch = func(hwnd uintptr) error {
		ch := make(chan error, 1)
		reqCh <- req{hwnd: hwnd, done: ch}
		deadline := time.Now().Add(5 * time.Second)
		var m msg
		for {
			for peekMessage(&m, 0, 0, 0, pmRemove) {
				call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
				call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
			}
			select {
			case err := <-ch:
				return err
			default:
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for ElementFromHandle(%#x)", hwnd)
			}
			time.Sleep(time.Millisecond)
		}
	}
	return fetch, stop
}

func triggerRealWMGetObject(hwnd uintptr) error {
	ch := make(chan error, 1)
	go func() {
		client, err := newUIAClient()
		if err != nil {
			ch <- err
			return
		}
		defer client.close()
		el, err := client.elementFromHandle(hwnd)
		if err == nil {
			el.release()
		}
		ch <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	var m msg
	for {
		for peekMessage(&m, 0, 0, 0, pmRemove) {
			call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
			call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
		}
		select {
		case err := <-ch:
			return err
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for ElementFromHandle(%#x)", hwnd)
		}
		time.Sleep(time.Millisecond)
	}
}

func newUIATestWindow(t *testing.T, opts platform.WindowOptions, h platform.Handler) (*plat, *window, func()) {
	t.Helper()
	if err := findProcs(requiredProcs); err != nil {
		t.Fatalf("findProcs: %v", err)
	}
	inst := call(procGetModuleHandleW, 0)
	if err := registerClasses(inst); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	p := &plat{
		instance: inst,
		windows:  make(map[uintptr]*window),
		running:  true,
	}
	p.setThread(windows.GetCurrentThreadId())
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another win32 plat was unexpectedly active")
	}
	if err := p.initCOM(); err != nil {
		p.setThread(0)
		active.CompareAndSwap(p, nil)
		t.Fatalf("initCOM: %v", err)
	}
	opts.Hidden = true
	wRaw, err := p.NewWindow(opts, h)
	if err != nil {
		p.shutdown()
		t.Fatalf("NewWindow: %v", err)
	}
	w := wRaw.(*window)
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if !w.closed {
			w.Close()
		}
		p.flushPendingDestroys()
		p.shutdown()
	}
	return p, w, stop
}
