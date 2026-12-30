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
	win32UIAStage4ANotifClientEnv = "AMBI_WIN32_UIA_STAGE4A_NOTIF_CLIENT"
	win32UIAStage4A1703ClientEnv  = "AMBI_WIN32_UIA_STAGE4A_1703_CLIENT"

	uiaVtblAutoCompareRIDs      = 4
	uiaVtblAutoGetRoot          = 5
	uiaVtblAutoContentWalker    = 15
	uiaVtblAutoRawViewCond      = 17
	uiaVtblAutoCreateCacheReq   = 20
	uiaVtblAutoCreatePropCond   = 23
	uiaVtblAuto5AddNotifHandler = 68
	uiaVtblAuto5RemNotifHandler = 69

	uiaVtblCachePutTreeFilter = 9

	uiaVtblElemFindFirst           = 5
	uiaVtblElemFindFirstBuildCache = 7

	uiaTreeScopeDescendants = 4
)

var (
	iidIUIAutomation5 = windows.GUID{
		Data1: 0x25f700c8, Data2: 0xd816, Data3: 0x4057,
		Data4: [8]byte{0xa9, 0xdc, 0x3c, 0xbd, 0xee, 0x77, 0xe2, 0x56},
	}
	iidUIANotificationEventHandler = windows.GUID{
		Data1: 0xc7cb2637, Data2: 0xe6c2, Data3: 0x4d0c,
		Data4: [8]byte{0x85, 0xde, 0x49, 0x48, 0xc0, 0x21, 0x75, 0xc7},
	}
)

type stage4ANotifFixture struct {
	HWND      uintptr `json:"hwnd"`
	PanelHWND uintptr `json:"panel_hwnd"`
}

type stage4A1703Fixture struct {
	HWND    uintptr `json:"hwnd"`
	HostPID int32   `json:"host_pid"`
}

type stage4ANotifRecord struct {
	AutoID     string `json:"auto_id"`
	Kind       int32  `json:"kind"`
	Processing int32  `json:"processing"`
	Message    string `json:"message"`
	ActivityID string `json:"activity_id"`
}

type stage4ANotifLog struct {
	mu     sync.Mutex
	events []stage4ANotifRecord
}

type stage4ANotifCOM struct {
	vtable uintptr
	refs   comRefCount
	slot   int32
	gen    uint32
}

var (
	stage4ANotifPool comSlotPool[*stage4ANotifLog]
	stage4ANotifVtbl = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(stage4ANotifQI),
			syscall.NewCallback(stage4ANotifAddRef),
			syscall.NewCallback(stage4ANotifRelease),
			syscall.NewCallback(stage4ANotifHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
)

func newStage4ANotifHandler(st *stage4ANotifLog) (comObject, error) {
	vtbl := stage4ANotifVtbl()
	if vtbl == 0 {
		return 0, hresultError("allocate notification handler vtable", uiaEOutOfMemory)
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(stage4ANotifCOM{}))
	if ptr == 0 {
		return 0, hresultError("allocate notification handler", uiaEOutOfMemory)
	}
	slot, gen := stage4ANotifPool.allocWithGen(st)
	own := (*stage4ANotifCOM)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return comObject(ptr), nil
}

func stage4ANotifQI(this, riid, out uintptr) uintptr {
	uiaClearPtr(out)
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(uiaEPointer)
	}
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != iidUIANotificationEventHandler {
		return uintptr(uiaENoInterface)
	}
	own := (*stage4ANotifCOM)(addrPointer(this))
	if own.refs.addRef() == 0 {
		return uintptr(uiaENoInterface)
	}
	*(*uintptr)(addrPointer(out)) = this
	return 0
}

func stage4ANotifAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr((*stage4ANotifCOM)(addrPointer(this)).refs.addRef())
}

func stage4ANotifRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*stage4ANotifCOM)(addrPointer(this))
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = stage4ANotifPool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, this)
	return 0
}

func stage4ANotifHandle(this, sender, kindRaw, procRaw, displayBSTR, activityBSTR uintptr) uintptr {
	if this == 0 {
		return uintptr(uiaEPointer)
	}
	own := (*stage4ANotifCOM)(addrPointer(this))
	st, ok := stage4ANotifPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	rec := stage4ANotifRecord{
		Kind:       int32(uint32(kindRaw)),
		Processing: int32(uint32(procRaw)),
		Message:    readBSTR(displayBSTR),
		ActivityID: readBSTR(activityBSTR),
	}
	if sender != 0 {
		rec.AutoID = getElemPropString(comObject(sender), uiaPropAutomationID)
	}
	st.mu.Lock()
	st.events = append(st.events, rec)
	st.mu.Unlock()
	return 0
}

type stage4ALiveRecord struct {
	EventID     int32
	PID         int32
	Name        string
	LiveSetting int32
	AriaRole    string
	AutoID      string
	IsControl   bool
	ControlOK   bool
	IsContent   bool
	ContentOK   bool
	RuntimeID   []int32
}

type stage4ALiveLog struct {
	mu      sync.Mutex
	hostPID int32
	events  []stage4ALiveRecord
}

type stage4ALiveCOM struct {
	vtable uintptr
	refs   comRefCount
	slot   int32
	gen    uint32
}

var (
	stage4ALivePool comSlotPool[*stage4ALiveLog]
	stage4ALiveVtbl = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(stage4ALiveQI),
			syscall.NewCallback(stage4ALiveAddRef),
			syscall.NewCallback(stage4ALiveRelease),
			syscall.NewCallback(stage4ALiveHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
)

func newStage4ALiveHandler(st *stage4ALiveLog) (comObject, error) {
	vtbl := stage4ALiveVtbl()
	if vtbl == 0 {
		return 0, hresultError("allocate live handler vtable", uiaEOutOfMemory)
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(stage4ALiveCOM{}))
	if ptr == 0 {
		return 0, hresultError("allocate live handler", uiaEOutOfMemory)
	}
	slot, gen := stage4ALivePool.allocWithGen(st)
	own := (*stage4ALiveCOM)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return comObject(ptr), nil
}

func stage4ALiveQI(this, riid, out uintptr) uintptr {
	uiaClearPtr(out)
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(uiaEPointer)
	}
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != iidUIAEventHandler {
		return uintptr(uiaENoInterface)
	}
	own := (*stage4ALiveCOM)(addrPointer(this))
	if own.refs.addRef() == 0 {
		return uintptr(uiaENoInterface)
	}
	*(*uintptr)(addrPointer(out)) = this
	return 0
}

func stage4ALiveAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr((*stage4ALiveCOM)(addrPointer(this)).refs.addRef())
}

func stage4ALiveRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*stage4ALiveCOM)(addrPointer(this))
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = stage4ALivePool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, this)
	return 0
}

func stage4ALiveHandle(this, sender, eventIDRaw uintptr) uintptr {
	if this == 0 {
		return uintptr(uiaEPointer)
	}
	own := (*stage4ALiveCOM)(addrPointer(this))
	st, ok := stage4ALivePool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	rec := stage4ALiveRecord{EventID: int32(uint32(eventIDRaw))}
	if sender != 0 {
		el := comObject(sender)
		rec.PID, _ = getElemPropI4(el, uiaPropProcessID)
		if st.hostPID != 0 && rec.PID != st.hostPID {
			return 0
		}
		rec.Name = getElemPropString(el, uiaPropName)
		rec.LiveSetting, _ = getElemPropI4(el, uiaPropLiveSetting)
		rec.AriaRole = getElemPropString(el, uiaPropAriaRole)
		rec.AutoID = getElemPropString(el, uiaPropAutomationID)
		rec.IsControl, rec.ControlOK = stage4AReadElemBoolProp(el, uiaPropIsControlElement)
		rec.IsContent, rec.ContentOK = stage4AReadElemBoolProp(el, uiaPropIsContentElement)
		rec.RuntimeID = stage4AQueryRuntimeIDInts(el)
	} else if st.hostPID != 0 {
		return 0
	}
	st.mu.Lock()
	st.events = append(st.events, rec)
	st.mu.Unlock()
	return 0
}

func stage4AGetAuto5(t *testing.T, client *uiaClient) comObject {
	t.Helper()
	var auto5 comObject
	if hr := client.auto.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidIUIAutomation5)), uintptr(unsafe.Pointer(&auto5))); failed(hr) || auto5 == 0 {
		t.Fatalf("QueryInterface(IUIAutomation5) hr=%#x", hr)
	}
	return auto5
}

func stage4AGetWalker(t *testing.T, client *uiaClient, vtblIdx int, name string) comObject {
	t.Helper()
	var walker comObject
	if hr := client.auto.call(vtblIdx, uintptr(unsafe.Pointer(&walker))); failed(hr) || walker == 0 {
		t.Fatalf("%s hr=%#x", name, hr)
	}
	return walker
}

func stage4AGetElemRuntimeID(elem comObject) (uintptr, bool) {
	if elem == 0 {
		return 0, false
	}
	var sa uintptr
	if hr := elem.call(uiaVtblElemRuntimeID, uintptr(unsafe.Pointer(&sa))); failed(hr) || sa == 0 {
		return 0, false
	}
	return sa, true
}

func stage4ASameElementRID(client *uiaClient, a, b comObject) bool {
	sa, okA := stage4AGetElemRuntimeID(a)
	sb, okB := stage4AGetElemRuntimeID(b)
	if okA {
		defer call(procUiaSafeArrayDestroy, sa)
	}
	if okB {
		defer call(procUiaSafeArrayDestroy, sb)
	}
	if !okA || !okB {
		return false
	}
	var same int32
	if hr := client.auto.call(uiaVtblAutoCompareRIDs, sa, sb, uintptr(unsafe.Pointer(&same))); failed(hr) {
		return false
	}
	return same != 0
}

func stage4AQueryRuntimeIDInts(elem comObject) []int32 {
	sa, ok := stage4AGetElemRuntimeID(elem)
	if !ok {
		return nil
	}
	defer call(procUiaSafeArrayDestroy, sa)
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) || hi < lo {
		return nil
	}
	var ptr uintptr
	if failed(uint32(call(procUiaSafeArrayAccessData, sa, uintptr(unsafe.Pointer(&ptr))))) || ptr == 0 {
		return nil
	}
	defer call(procUiaSafeArrayUnaccessData, sa)
	n := int(hi - lo + 1)
	out := make([]int32, n)
	copy(out, unsafe.Slice((*int32)(addrPointer(ptr)), n))
	return out
}

func stage4AFindByAriaRole(t *testing.T, client *uiaClient, root comObject, role string) comObject {
	t.Helper()
	var val uiaVariant
	if hr := uiaFillVariant(uiaBSTRProp(role), &val); failed(hr) {
		t.Fatalf("uiaFillVariant(%q) hr=%#x", role, hr)
	}
	defer uiaFreeVariant(&val)
	var cond comObject
	if hr := client.auto.call(uiaVtblAutoCreatePropCond, uintptr(uint32(uiaPropAriaRole)), uintptr(unsafe.Pointer(&val)), uintptr(unsafe.Pointer(&cond))); failed(hr) || cond == 0 {
		t.Fatalf("CreatePropertyCondition(AriaRole=%q) hr=%#x", role, hr)
	}
	defer cond.release()
	var found comObject
	if hr := root.call(uiaVtblElemFindFirst, uiaTreeScopeDescendants, uintptr(cond), uintptr(unsafe.Pointer(&found))); failed(hr) {
		t.Fatalf("FindFirst(AriaRole=%q) hr=%#x", role, hr)
	}
	return found
}

func stage4AFindFirstRawByAriaRole(t *testing.T, client *uiaClient, root comObject, role string) comObject {
	t.Helper()
	var val uiaVariant
	if hr := uiaFillVariant(uiaBSTRProp(role), &val); failed(hr) {
		t.Fatalf("uiaFillVariant(%q) hr=%#x", role, hr)
	}
	defer uiaFreeVariant(&val)
	var cond comObject
	if hr := client.auto.call(uiaVtblAutoCreatePropCond, uintptr(uint32(uiaPropAriaRole)), uintptr(unsafe.Pointer(&val)), uintptr(unsafe.Pointer(&cond))); failed(hr) || cond == 0 {
		t.Fatalf("CreatePropertyCondition(AriaRole=%q) hr=%#x", role, hr)
	}
	defer cond.release()
	var rawCond comObject
	if hr := client.auto.call(uiaVtblAutoRawViewCond, uintptr(unsafe.Pointer(&rawCond))); failed(hr) || rawCond == 0 {
		t.Fatalf("get_RawViewCondition hr=%#x", hr)
	}
	defer rawCond.release()
	var cacheReq comObject
	if hr := client.auto.call(uiaVtblAutoCreateCacheReq, uintptr(unsafe.Pointer(&cacheReq))); failed(hr) || cacheReq == 0 {
		t.Fatalf("CreateCacheRequest hr=%#x", hr)
	}
	defer cacheReq.release()
	if hr := cacheReq.call(uiaVtblCachePutTreeFilter, uintptr(rawCond)); failed(hr) {
		t.Fatalf("put_TreeFilter(RawViewCondition) hr=%#x", hr)
	}
	var found comObject
	if hr := root.call(uiaVtblElemFindFirstBuildCache, uiaTreeScopeDescendants, uintptr(cond), uintptr(cacheReq), uintptr(unsafe.Pointer(&found))); failed(hr) {
		t.Fatalf("FindFirstBuildCache(AriaRole=%q) hr=%#x", role, hr)
	}
	return found
}

func stage4ADrainAndQuit(t *testing.T, p *plat, closeFn func()) {
	t.Helper()
	closed := make(chan struct{})
	p.Post(func() {
		closeFn()
		close(closed)
	})
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		p.Quit()
		t.Fatal("timed out closing test windows")
	}
	// Wait outside p.Post so p.uiBusy returns to 0 and p.Run drains
	// disconnectQueue while HWNDs are still alive before DestroyWindow runs.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		qEmpty := make(chan bool, 1)
		p.Post(func() {
			qEmpty <- p.uia.disconnectQueue.len() == 0 &&
				p.uia.disconnectQueue.quarantinedLen() == 0 &&
				uiaNodePool.activeCount() == 0 &&
				uiaTextRangePool.activeCount() == 0
		})
		if <-qEmpty {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	quitDone := make(chan struct{})
	p.Post(func() {
		p.Quit()
		close(quitDone)
	})
	select {
	case <-quitDone:
	case <-time.After(5 * time.Second):
		p.Quit()
	}
}

func stage4AHasRIDInWalk(client *uiaClient, walker, root, target comObject) bool {
	var found bool
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || found || depth > 24 {
			return
		}
		if stage4ASameElementRID(client, el, target) {
			found = true
			return
		}
		var child comObject
		if failed(walker.call(uiaWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			cur := child
			visit(cur, depth+1)
			var next comObject
			errNext := walker.call(uiaWalkerNextSibling, uintptr(cur), uintptr(unsafe.Pointer(&next)))
			cur.release()
			if failed(errNext) || found {
				if next != 0 {
					next.release()
				}
				break
			}
			child = next
		}
	}
	visit(root, 0)
	return found
}

func stage4AWalkNav(walker comObject, vtblIdx int, el comObject) comObject {
	if el == 0 {
		return 0
	}
	var out comObject
	if failed(walker.call(vtblIdx, uintptr(el), uintptr(unsafe.Pointer(&out)))) {
		return 0
	}
	return out
}

func stage4AReadElemBoolProp(elem comObject, propID int32) (bool, bool) {
	return getElemPropBool(elem, propID)
}

func stage4AReadCmd(t *testing.T, r *bufio.Reader, label string) string {
	t.Helper()
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("read %s: %v", label, err)
	}
	return strings.TrimSpace(line)
}

func stage4ARunHostPipe(t *testing.T, p *plat, cmd *exec.Cmd, handleCmd func(line string) string) (string, error) {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var logBuf strings.Builder
	lines := make(chan string, 64)
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for line := range lines {
		if strings.HasPrefix(line, "CMD:") {
			var reply string
			done := make(chan struct{})
			p.Post(func() {
				reply = handleCmd(line)
				close(done)
			})
			<-done
			_, _ = io.WriteString(stdin, reply+"\n")
			continue
		}
		logBuf.WriteString(line)
		logBuf.WriteByte('\n')
	}
	_ = stdin.Close()
	<-scanDone
	return logBuf.String(), cmd.Wait()
}

// ---- Test 1: Win10 1709+ UiaRaiseNotificationEvent MTA E2E ----

func TestWin32UIAStage4ANotificationMTAE2E(t *testing.T) {
	if raw := os.Getenv(win32UIAStage4ANotifClientEnv); raw != "" {
		runStage4ANotificationClient(t, raw)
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
	var panel *trayPanel
	var tr *tray
	ready := make(chan stage4ANotifFixture, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "Stage4A Notify", Width: 360, Height: 240, Hidden: true}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewWindow: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(&platform.AXNode{
				ID: "win-notif", Role: "window", Label: "NotifyHost", W: 360, H: 240, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "btn-n", Role: "button", Label: "Trigger", X: 10, Y: 10, W: 80, H: 28, Checked: -1},
				},
			})
			mainWin.Activate()

			trRaw, err := p.NewTray(platform.TraySpec{Tooltip: "Stage4A Tray"}, &trayRecorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewTray: %w", err)
				p.Quit()
				return
			}
			tr = trRaw.(*tray)
			tpRaw, err := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 200, Height: 140}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewTrayPanel: %w", err)
				p.Quit()
				return
			}
			panel = tpRaw.(*trayPanel)
			panel.SetAccessibility(&platform.AXNode{
				ID: "tray-win", Role: "window", Label: "TrayHost", W: 200, H: 140, Checked: -1,
			})
			panel.ShowAtTray(nil)
			ready <- stage4ANotifFixture{HWND: mainWin.hwnd, PanelHWND: panel.hwnd}
		})
	}()

	var fix stage4ANotifFixture
	select {
	case fix = <-ready:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("timed out waiting for notification test windows")
	}

	payload, _ := json.Marshal(fix)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIAStage4ANotificationMTAE2E$")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", win32UIAStage4ANotifClientEnv+"="+string(payload))

	out, clientErr := stage4ARunHostPipe(t, p, cmd, func(line string) string {
		switch line {
		case "CMD:POLITE":
			return fmt.Sprintf("OK:%d", mainWin.Announce("Saved polite 你好", false))
		case "CMD:ASSERTIVE":
			return fmt.Sprintf("OK:%d", mainWin.Announce("Alert urgent", true))
		case "CMD:EMPTY":
			b := mainWin.ax.adapter.(*uiaBridge)
			if b.tree.root == nil || b.tree.root.comBase == 0 {
				return "ERR:no_root"
			}
			hr := uiaRaiseNotificationEvent(b.tree.root.comBase, "", false)
			return fmt.Sprintf("OK:%#x", hr)
		case "CMD:TRAY":
			return fmt.Sprintf("OK:%d", panel.Announce("Tray notice", false))
		default:
			return "ERR:unknown"
		}
	})

	stage4ADrainAndQuit(t, p, func() {
		if panel != nil {
			panel.Close()
		}
		if tr != nil {
			tr.Close()
		}
		if mainWin != nil {
			mainWin.Close()
		}
	})
	if runErr := <-errCh; runErr != nil {
		t.Fatalf("plat.Run error: %v", runErr)
	}
	if clientErr != nil {
		t.Fatalf("notification MTA client failed: %v\n%s", clientErr, out)
	}
	t.Logf("notification MTA output:\n%s", out)
	uiaAssertPoolsEmpty(t)
}

func runStage4ANotificationClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage4ANotifFixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatal(err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	auto5 := stage4AGetAuto5(t, client)
	defer auto5.release()

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("elementFromHandle(main): %v", err)
	}
	defer root.release()
	panelRoot, err := client.elementFromHandle(fix.PanelHWND)
	if err != nil {
		t.Fatalf("elementFromHandle(panel): %v", err)
	}
	defer panelRoot.release()

	evLog := &stage4ANotifLog{}
	handler, err := newStage4ANotifHandler(evLog)
	if err != nil {
		t.Fatal(err)
	}
	defer handler.release()
	if hr := auto5.call(uiaVtblAuto5AddNotifHandler, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(handler)); failed(hr) {
		t.Fatalf("AddNotificationEventHandler(main) hr=%#x", hr)
	}
	defer auto5.call(uiaVtblAuto5RemNotifHandler, uintptr(root), uintptr(handler))
	if hr := auto5.call(uiaVtblAuto5AddNotifHandler, uintptr(panelRoot), uiaTreeScopeSubtree, 0, uintptr(handler)); failed(hr) {
		t.Fatalf("AddNotificationEventHandler(panel) hr=%#x", hr)
	}
	defer auto5.call(uiaVtblAuto5RemNotifHandler, uintptr(panelRoot), uintptr(handler))

	sc := bufio.NewReader(os.Stdin)
	syncHost := func(cmd string) string {
		fmt.Println("CMD:" + cmd)
		return stage4AReadCmd(t, sc, cmd)
	}
	waitCount := func(want int, label string) []stage4ANotifRecord {
		deadline := time.Now().Add(5 * time.Second)
		for {
			evLog.mu.Lock()
			got := append([]stage4ANotifRecord(nil), evLog.events...)
			evLog.mu.Unlock()
			if len(got) >= want {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s (got %d/%d): %+v", label, len(got), want, got)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	if r := syncHost("POLITE"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("POLITE reply = %q", r)
	}
	evs := waitCount(1, "polite notification")
	if evs[0].AutoID != "win-notif" ||
		evs[0].Kind != uiaNotificationKindActionCompleted ||
		evs[0].Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		evs[0].ActivityID != uiaAnnounceActivityID ||
		evs[0].Message != "Saved polite 你好" {
		t.Fatalf("polite event mismatch: %+v", evs[0])
	}

	if r := syncHost("ASSERTIVE"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ASSERTIVE reply = %q", r)
	}
	evs = waitCount(2, "assertive notification")
	if evs[1].AutoID != "win-notif" ||
		evs[1].Kind != uiaNotificationKindActionCompleted ||
		evs[1].Processing != uiaNotificationProcessingImportantMostRecent ||
		evs[1].ActivityID != uiaAnnounceActivityID ||
		evs[1].Message != "Alert urgent" {
		t.Fatalf("assertive event mismatch: %+v", evs[1])
	}

	if r := syncHost("EMPTY"); r != "OK:0x0" {
		t.Fatalf("EMPTY reply = %q", r)
	}
	evs = waitCount(3, "empty string notification")
	if evs[2].AutoID != "win-notif" ||
		evs[2].Kind != uiaNotificationKindActionCompleted ||
		evs[2].Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		evs[2].ActivityID != uiaAnnounceActivityID ||
		evs[2].Message != "" {
		t.Fatalf("empty event mismatch: %+v", evs[2])
	}

	if r := syncHost("TRAY"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("TRAY reply = %q", r)
	}
	evs = waitCount(4, "WS_POPUP tray panel notification")
	trayEv := evs[3]
	if trayEv.AutoID != "tray-win" ||
		trayEv.Kind != uiaNotificationKindActionCompleted ||
		trayEv.Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		trayEv.ActivityID != uiaAnnounceActivityID ||
		trayEv.Message != "Tray notice" {
		t.Fatalf("WS_POPUP tray panel event mismatch: %+v", trayEv)
	}
	t.Logf("WS_POPUP tray panel notification verified (%d total events)", len(evs))
}

// ---- Test 2: Win10 1703 RawView Trailing Slot Fallback MTA E2E ----

func TestWin32UIAStage4AFallback1703MTAE2E(t *testing.T) {
	if raw := os.Getenv(win32UIAStage4A1703ClientEnv); raw != "" {
		runStage4A1703Client(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	prevAvail := uiaNotificationEventAvailableFn
	uiaNotificationEventAvailableFn = func() bool { return false }
	t.Cleanup(func() { uiaNotificationEventAvailableFn = prevAvail })

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	var mainWin *window
	ready := make(chan stage4A1703Fixture, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "Stage4A 1703 Host", Width: 360, Height: 240, Hidden: true}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewWindow: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(&platform.AXNode{
				ID: "win-1703", Role: "window", Label: "FallbackHost", W: 360, H: 240, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "btn1", Role: "button", Label: "Primary", X: 10, Y: 10, W: 80, H: 28, Checked: -1},
				},
			})
			mainWin.Activate()
			ready <- stage4A1703Fixture{HWND: mainWin.hwnd, HostPID: uiaProcessID}
		})
	}()

	var fix stage4A1703Fixture
	select {
	case fix = <-ready:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("timed out waiting for 1703 fallback window")
	}

	payload, _ := json.Marshal(fix)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIAStage4AFallback1703MTAE2E$")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "AMBI_GUI_TESTS=0", win32UIAStage4A1703ClientEnv+"="+string(payload))

	out, clientErr := stage4ARunHostPipe(t, p, cmd, func(line string) string {
		switch line {
		case "CMD:ANNOUNCE_1":
			return fmt.Sprintf("OK:%d", mainWin.Announce("Saved", false))
		case "CMD:ANNOUNCE_2":
			return fmt.Sprintf("OK:%d", mainWin.Announce("Saved", true))
		case "CMD:CLEAR":
			mainWin.clearAccessibilityAnnouncements()
			return "OK"
		case "CMD:ANNOUNCE_3":
			return fmt.Sprintf("OK:%d", mainWin.Announce("AfterClear", false))
		default:
			return "ERR:unknown"
		}
	})

	stage4ADrainAndQuit(t, p, func() {
		if mainWin != nil {
			mainWin.Close()
		}
	})
	if runErr := <-errCh; runErr != nil {
		t.Fatalf("plat.Run error: %v", runErr)
	}
	if clientErr != nil {
		t.Fatalf("1703 fallback MTA client failed: %v\n%s", clientErr, out)
	}
	uiaAssertPoolsEmpty(t)
}

func runStage4A1703Client(t *testing.T, raw string) {
	t.Helper()
	var fix stage4A1703Fixture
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
		t.Fatalf("elementFromHandle: %v", err)
	}
	defer root.release()

	var desktop comObject
	if hr := client.auto.call(uiaVtblAutoGetRoot, uintptr(unsafe.Pointer(&desktop))); failed(hr) || desktop == 0 {
		t.Fatalf("GetRootElement hr=%#x", hr)
	}
	defer desktop.release()

	rawWalker := stage4AGetWalker(t, client, uiaVtblRawViewWalker, "RawViewWalker")
	defer rawWalker.release()
	contentWalker := stage4AGetWalker(t, client, uiaVtblAutoContentWalker, "ContentViewWalker")
	defer contentWalker.release()

	winLog := &stage4ALiveLog{hostPID: fix.HostPID}
	deskLog := &stage4ALiveLog{hostPID: fix.HostPID}
	structLog := &structHandlerState{}
	propLog := &stage2AEventLog{}

	winH, err := newStage4ALiveHandler(winLog)
	if err != nil {
		t.Fatal(err)
	}
	defer winH.release()
	deskH, err := newStage4ALiveHandler(deskLog)
	if err != nil {
		t.Fatal(err)
	}
	defer deskH.release()
	structH, err := newTestStructHandlerCOM(structLog)
	if err != nil {
		t.Fatal(err)
	}
	defer structH.release()
	propH, err := newStage2AHandler(stage2APropVtbl(), propLog)
	if err != nil {
		t.Fatal(err)
	}
	defer propH.release()

	if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(winH)); failed(hr) {
		t.Fatalf("AddAutomationEventHandler(win, LiveRegionChanged) hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uintptr(winH))
	if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(desktop), uiaTreeScopeSubtree, 0, uintptr(deskH)); failed(hr) {
		t.Fatalf("AddAutomationEventHandler(desktop, LiveRegionChanged) hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(desktop), uintptr(deskH))
	if hr := client.auto.call(uiaVtblAutoAddStruct, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(structH)); failed(hr) {
		t.Fatalf("AddStructureChangedEventHandler(win) hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemStruct, uintptr(root), uintptr(structH))
	props := [2]int32{uiaPropName, uiaPropLiveSetting}
	if hr := client.auto.call(uiaVtblAutoAddPropNat, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(propH), uintptr(unsafe.Pointer(&props[0])), uintptr(len(props))); failed(hr) {
		t.Fatalf("AddPropertyChangedEventHandlerNativeArray hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemProp, uintptr(root), uintptr(propH))

	sc := bufio.NewReader(os.Stdin)
	syncHost := func(cmd string) string {
		fmt.Println("CMD:" + cmd)
		return stage4AReadCmd(t, sc, cmd)
	}
	snapLive := func(l *stage4ALiveLog) int {
		l.mu.Lock()
		n := len(l.events)
		l.mu.Unlock()
		return n
	}
	snapStruct := func() int {
		structLog.mu.Lock()
		n := len(structLog.events)
		structLog.mu.Unlock()
		return n
	}
	snapProp := func() int {
		propLog.mu.Lock()
		n := len(propLog.propEvents)
		propLog.mu.Unlock()
		return n
	}
	rootRID := stage4AQueryRuntimeIDInts(root)
	if len(rootRID) < 2 {
		t.Fatalf("unexpected root runtimeID: %v", rootRID)
	}
	waitLiveDeltaOne := func(l *stage4ALiveLog, base int, wantName string, wantLive int32, wantRID []int32, label string) []int32 {
		deadline := time.Now().Add(5 * time.Second)
		for {
			l.mu.Lock()
			got := append([]stage4ALiveRecord(nil), l.events[base:]...)
			l.mu.Unlock()
			if len(got) >= 1 {
				time.Sleep(100 * time.Millisecond)
				l.mu.Lock()
				final := append([]stage4ALiveRecord(nil), l.events[base:]...)
				l.mu.Unlock()
				if len(final) != 1 {
					t.Fatalf("%s expected delta exactly 1, got %d: %+v", label, len(final), final)
				}
				ev := final[0]
				if ev.Name != wantName || ev.LiveSetting != wantLive || ev.AriaRole != "status" ||
					!ev.ControlOK || !ev.IsControl || !ev.ContentOK || !ev.IsContent ||
					len(ev.RuntimeID) < 2 || slices.Equal(ev.RuntimeID, rootRID) ||
					(wantRID != nil && !slices.Equal(ev.RuntimeID, wantRID)) {
					t.Fatalf("%s mismatch: got %+v rootRID=%v want name=%q live=%d aria=status ctrl=true content=true rid=%v",
						label, ev, rootRID, wantName, wantLive, wantRID)
				}
				return ev.RuntimeID
			}
			if time.Now().After(deadline) {
				l.mu.Lock()
				snap := append([]stage4ALiveRecord(nil), l.events...)
				l.mu.Unlock()
				t.Fatalf("timed out waiting for %s (base=%d): %+v", label, base, snap)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	waitStruct := func(base int, match func(recordedStructEvent) bool, label string) {
		deadline := time.Now().Add(5 * time.Second)
		for {
			structLog.mu.Lock()
			got := append([]recordedStructEvent(nil), structLog.events[base:]...)
			structLog.mu.Unlock()
			if slices.ContainsFunc(got, match) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s: %+v", label, got)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	waitProp := func(base int, match func(stage2APropEv) bool, label string) {
		deadline := time.Now().Add(5 * time.Second)
		for {
			propLog.mu.Lock()
			got := append([]stage2APropEv(nil), propLog.propEvents[base:]...)
			propLog.mu.Unlock()
			if slices.ContainsFunc(got, match) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s: %+v", label, got)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	views := []struct {
		name   string
		walker comObject
	}{
		{"RawView", rawWalker},
		{"ControlView", client.walker},
		{"ContentView", contentWalker},
	}
	assertTailInView := func(label string, walker, wantSlot comObject) {
		btnElem := stage3BFindByAutoID(walker, root, "btn1")
		lastChild := stage4AWalkNav(walker, 5, root)
		if btnElem == 0 || lastChild == 0 {
			if btnElem != 0 {
				btnElem.release()
			}
			if lastChild != 0 {
				lastChild.release()
			}
			t.Fatalf("%s elements missing: btn1=%#x last=%#x", label, btnElem, lastChild)
		}
		defer btnElem.release()
		defer lastChild.release()
		if !stage4ASameElementRID(client, lastChild, wantSlot) {
			t.Fatalf("%s root.LastChild does not match fallback slot", label)
		}
		nextOfBtn := stage4AWalkNav(walker, uiaWalkerNextSibling, btnElem)
		prevOfSlot := stage4AWalkNav(walker, 7, lastChild)
		parentOfSlot := stage4AWalkNav(walker, 3, lastChild)
		firstOfSlot := stage4AWalkNav(walker, uiaWalkerFirstChild, lastChild)
		lastOfSlot := stage4AWalkNav(walker, 5, lastChild)
		nextOfSlot := stage4AWalkNav(walker, uiaWalkerNextSibling, lastChild)
		defer nextOfBtn.release()
		defer prevOfSlot.release()
		defer parentOfSlot.release()
		if firstOfSlot != 0 {
			firstOfSlot.release()
			t.Fatalf("%s slot.FirstChild must be nil", label)
		}
		if lastOfSlot != 0 {
			lastOfSlot.release()
			t.Fatalf("%s slot.LastChild must be nil", label)
		}
		if nextOfSlot != 0 {
			nextOfSlot.release()
			t.Fatalf("%s slot.NextSibling must be nil", label)
		}
		if !stage4ASameElementRID(client, nextOfBtn, wantSlot) {
			t.Fatalf("%s btn1.NextSibling does not match fallback slot", label)
		}
		if !stage4ASameElementRID(client, prevOfSlot, btnElem) {
			t.Fatalf("%s slot.PreviousSibling does not match btn1", label)
		}
		if !stage4ASameElementRID(client, parentOfSlot, root) {
			t.Fatalf("%s slot.Parent does not match root", label)
		}
	}
	assertTailClearedInView := func(label string, walker, oldSlot comObject) {
		if stage4AHasRIDInWalk(client, walker, root, oldSlot) {
			t.Fatalf("%s fallback slot remained in walk after CLEAR", label)
		}
		btnElem := stage3BFindByAutoID(walker, root, "btn1")
		lastChild := stage4AWalkNav(walker, 5, root)
		if btnElem == 0 || lastChild == 0 {
			if btnElem != 0 {
				btnElem.release()
			}
			if lastChild != 0 {
				lastChild.release()
			}
			t.Fatalf("%s elements missing after CLEAR: btn1=%#x last=%#x", label, btnElem, lastChild)
		}
		defer btnElem.release()
		defer lastChild.release()
		if !stage4ASameElementRID(client, lastChild, btnElem) {
			t.Fatalf("%s root.LastChild did not return to btn1 after CLEAR", label)
		}
		if nextAfter := stage4AWalkNav(walker, uiaWalkerNextSibling, btnElem); nextAfter != 0 {
			nextAfter.release()
			t.Fatalf("%s btn1.NextSibling was not nil after CLEAR", label)
		}
	}

	// Round 1: Attach + EmitName + EmitLive + EmitRegion.
	winBase, deskBase, structBase, propBase := snapLive(winLog), snapLive(deskLog), snapStruct(), snapProp()
	if r := syncHost("ANNOUNCE_1"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_1 reply = %q", r)
	}
	waitStruct(structBase, func(ev recordedStructEvent) bool { return ev.changeType == uiaStructChildAdded }, "ChildAdded #1")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropName && ev.bstr == "Saved" }, "PropertyChanged Name=Saved #1")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropLiveSetting && ev.i4V == uiaLiveSettingPolite }, "PropertyChanged LiveSetting=Polite #1")
	winRID1 := waitLiveDeltaOne(winLog, winBase, "Saved", uiaLiveSettingPolite, nil, "window LiveRegionChanged #1")
	waitLiveDeltaOne(deskLog, deskBase, "Saved", uiaLiveSettingPolite, winRID1, "desktop LiveRegionChanged #1")

	// ControlView FindFirst and RawView FindFirstBuildCache must discover the same fallback slot.
	ctrlFound := stage4AFindByAriaRole(t, client, root, "status")
	if ctrlFound == 0 {
		t.Fatal("ControlView FindFirst(AriaRole=status) returned nil")
	}
	defer ctrlFound.release()
	foundSlot := stage4AFindFirstRawByAriaRole(t, client, root, "status")
	if foundSlot == 0 {
		t.Fatal("FindFirstBuildCache(RawView, AriaRole=status) returned nil")
	}
	defer foundSlot.release()
	if !stage4ASameElementRID(client, ctrlFound, foundSlot) {
		t.Fatal("ControlView and RawView FindFirst returned different fallback slots")
	}
	rid1 := stage4AQueryRuntimeIDInts(foundSlot)
	if len(rid1) < 2 || !slices.Equal(rid1, winRID1) {
		t.Fatalf("fallback runtimeID = %v, want %v", rid1, winRID1)
	}
	if isCtrl, ok := stage4AReadElemBoolProp(foundSlot, uiaPropIsControlElement); !ok || !isCtrl {
		t.Fatalf("fallback IsControlElement = (%v, %v), want true", isCtrl, ok)
	}
	if isCont, ok := stage4AReadElemBoolProp(foundSlot, uiaPropIsContentElement); !ok || !isCont {
		t.Fatalf("fallback IsContentElement = (%v, %v), want true", isCont, ok)
	}
	if aria := getElemPropString(foundSlot, uiaPropAriaRole); aria != "status" {
		t.Fatalf("fallback AriaRole = %q, want status", aria)
	}

	// Symmetric navigation across RawView, ControlView, and ContentView
	// (Standard windows may prepend OS TitleBar chrome ahead of btn1).
	for _, v := range views {
		assertTailInView(v.name, v.walker, foundSlot)
	}

	// Round 2: Duplicate message triggers ClearName -> ClearLive -> EmitName -> EmitLive -> EmitRegion.
	winBase, deskBase, propBase = snapLive(winLog), snapLive(deskLog), snapProp()
	if r := syncHost("ANNOUNCE_2"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_2 reply = %q", r)
	}
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropName && ev.bstr == "" }, "PropertyChanged ClearName #2")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropLiveSetting && ev.i4V == uiaLiveSettingOff }, "PropertyChanged ClearLive #2")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropName && ev.bstr == "Saved" }, "PropertyChanged EmitName=Saved #2")
	waitProp(propBase, func(ev stage2APropEv) bool {
		return ev.propID == uiaPropLiveSetting && ev.i4V == uiaLiveSettingAssertive
	}, "PropertyChanged EmitLive=Assertive #2")
	waitLiveDeltaOne(winLog, winBase, "Saved", uiaLiveSettingAssertive, rid1, "window LiveRegionChanged #2")
	waitLiveDeltaOne(deskLog, deskBase, "Saved", uiaLiveSettingAssertive, rid1, "desktop LiveRegionChanged #2")

	// ClearAnnouncements fires ChildRemoved and removes the slot from all three views.
	structBase = snapStruct()
	if r := syncHost("CLEAR"); r != "OK" {
		t.Fatalf("CLEAR reply = %q", r)
	}
	waitStruct(structBase, func(ev recordedStructEvent) bool {
		return ev.changeType == uiaStructChildRemoved && len(ev.runtimeID) >= 2 && ev.runtimeID[len(ev.runtimeID)-1] == rid1[len(rid1)-1]
	}, "ChildRemoved #1")
	clearDeadline := time.Now().Add(3 * time.Second)
	for {
		afterRaw := stage4AFindFirstRawByAriaRole(t, client, root, "status")
		afterCtrl := stage4AFindByAriaRole(t, client, root, "status")
		if afterRaw == 0 && afterCtrl == 0 {
			break
		}
		if afterRaw != 0 {
			afterRaw.release()
		}
		if afterCtrl != 0 {
			afterCtrl.release()
		}
		if time.Now().After(clearDeadline) {
			t.Fatal("fallback slot remained discoverable after ClearAnnouncements")
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, v := range views {
		assertTailClearedInView(v.name, v.walker, foundSlot)
	}

	// Round 3: Re-announce creates a fresh slot with a strictly increasing runtimeID.
	winBase, deskBase, structBase, propBase = snapLive(winLog), snapLive(deskLog), snapStruct(), snapProp()
	if r := syncHost("ANNOUNCE_3"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_3 reply = %q", r)
	}
	waitStruct(structBase, func(ev recordedStructEvent) bool { return ev.changeType == uiaStructChildAdded }, "ChildAdded #3")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropName && ev.bstr == "AfterClear" }, "PropertyChanged EmitName=AfterClear #3")
	waitProp(propBase, func(ev stage2APropEv) bool { return ev.propID == uiaPropLiveSetting && ev.i4V == uiaLiveSettingPolite }, "PropertyChanged EmitLive=Polite #3")
	winRID2 := waitLiveDeltaOne(winLog, winBase, "AfterClear", uiaLiveSettingPolite, nil, "window LiveRegionChanged #3")
	waitLiveDeltaOne(deskLog, deskBase, "AfterClear", uiaLiveSettingPolite, winRID2, "desktop LiveRegionChanged #3")
	reSlot := stage4AFindFirstRawByAriaRole(t, client, root, "status")
	if reSlot == 0 {
		t.Fatal("re-announced fallback slot not discoverable")
	}
	defer reSlot.release()
	rid2 := stage4AQueryRuntimeIDInts(reSlot)
	if len(rid2) < 2 || !slices.Equal(rid2, winRID2) {
		t.Fatalf("re-announced runtimeID = %v, want %v", rid2, winRID2)
	}
	if len(rid1) == len(rid2) && rid2[len(rid2)-1] <= rid1[len(rid1)-1] {
		t.Fatalf("expected strictly increasing runtimeID: old=%v new=%v", rid1, rid2)
	}
	for _, v := range views {
		assertTailInView(v.name+" #3", v.walker, reSlot)
	}
}
