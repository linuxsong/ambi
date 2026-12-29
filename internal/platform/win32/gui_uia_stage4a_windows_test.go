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
	win32UIAStage4AABHostEnv      = "AMBI_WIN32_UIA_STAGE4A_AB_HOST"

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
	HWND uintptr `json:"hwnd"`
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

func stage4AFindByName(walker, root comObject, wantName string, wantCT int32) comObject {
	var found comObject
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || found != 0 || depth > 24 {
			return
		}
		ct, _ := getElemPropI4(el, uiaPropControlType)
		if getElemPropString(el, uiaPropName) == wantName && (wantCT == 0 || ct == wantCT) {
			el.call(unknownAddRef)
			found = el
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
			if failed(errNext) || found != 0 {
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

func stage4AReadElemI4Prop(elem comObject, propID int32) (int32, bool) {
	return getElemPropI4(elem, propID)
}

func stage4AReadElemPattern(elem comObject, patternID uintptr, iid *windows.GUID) comObject {
	return uiaPattern(elem, patternID, iid)
}

func stage4ASendLine(t *testing.T, w io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(w, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
	}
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
	if evs[0].Kind != uiaNotificationKindActionCompleted ||
		evs[0].Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		evs[0].ActivityID != uiaAnnounceActivityID ||
		evs[0].Message != "Saved polite 你好" {
		t.Fatalf("polite event mismatch: %+v", evs[0])
	}

	if r := syncHost("ASSERTIVE"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ASSERTIVE reply = %q", r)
	}
	evs = waitCount(2, "assertive notification")
	if evs[1].Kind != uiaNotificationKindActionCompleted ||
		evs[1].Processing != uiaNotificationProcessingImportantMostRecent ||
		evs[1].ActivityID != uiaAnnounceActivityID ||
		evs[1].Message != "Alert urgent" {
		t.Fatalf("assertive event mismatch: %+v", evs[1])
	}

	if r := syncHost("EMPTY"); r != "OK:0x0" {
		t.Fatalf("EMPTY reply = %q", r)
	}
	evs = waitCount(3, "empty string notification")
	if evs[2].Kind != uiaNotificationKindActionCompleted ||
		evs[2].Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		evs[2].ActivityID != uiaAnnounceActivityID ||
		evs[2].Message != "" {
		t.Fatalf("empty event mismatch: %+v", evs[2])
	}

	if r := syncHost("TRAY"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("TRAY reply = %q", r)
	}
	deadline := time.Now().Add(3 * time.Second)
	var traySaw bool
	for time.Now().Before(deadline) {
		evLog.mu.Lock()
		for _, ev := range evLog.events {
			if ev.Message == "Tray notice" {
				traySaw = true
			}
		}
		evLog.mu.Unlock()
		if traySaw {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !traySaw {
		evLog.mu.Lock()
		t.Fatalf("WS_POPUP tray panel notification not observed; events=%+v", evLog.events)
	}
	t.Logf("WS_POPUP tray panel notification verified (%d total events)", len(evs)+1)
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
			ready <- stage4A1703Fixture{HWND: mainWin.hwnd}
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

	winLog := &stage2AEventLog{}
	deskLog := &stage2AEventLog{}
	winH, err := newStage2AHandler(stage2AAutoVtbl(), winLog)
	if err != nil {
		t.Fatal(err)
	}
	defer winH.release()
	deskH, err := newStage2AHandler(stage2AAutoVtbl(), deskLog)
	if err != nil {
		t.Fatal(err)
	}
	defer deskH.release()

	if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(winH)); failed(hr) {
		t.Fatalf("AddAutomationEventHandler(win, LiveRegionChanged) hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uintptr(winH))
	if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(desktop), uiaTreeScopeSubtree, 0, uintptr(deskH)); failed(hr) {
		t.Fatalf("AddAutomationEventHandler(desktop, LiveRegionChanged) hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(desktop), uintptr(deskH))

	sc := bufio.NewReader(os.Stdin)
	syncHost := func(cmd string) string {
		fmt.Println("CMD:" + cmd)
		return stage4AReadCmd(t, sc, cmd)
	}
	waitLiveCount := func(l *stage2AEventLog, want int, label string) {
		deadline := time.Now().Add(5 * time.Second)
		for {
			l.mu.Lock()
			n := 0
			for _, ev := range l.autoEvents {
				if ev.eventID == uiaEventIDLiveRegionChanged {
					n++
				}
			}
			l.mu.Unlock()
			if n >= want {
				return
			}
			if time.Now().After(deadline) {
				l.mu.Lock()
				t.Fatalf("timed out waiting for %s (%d/%d): %+v", label, n, want, l.autoEvents)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	if r := syncHost("ANNOUNCE_1"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_1 reply = %q", r)
	}
	waitLiveCount(winLog, 1, "window LiveRegionChanged #1")
	waitLiveCount(deskLog, 1, "desktop LiveRegionChanged #1")

	// Default ControlView FindFirst must ignore the RawView-only fallback slot,
	// while FindFirstBuildCache with RawViewCondition must discover it.
	if ctrlFound := stage4AFindByAriaRole(t, client, root, "status"); ctrlFound != 0 {
		ctrlFound.release()
		t.Fatal("ControlView FindFirst unexpectedly matched RawView-only fallback slot")
	}
	foundSlot := stage4AFindFirstRawByAriaRole(t, client, root, "status")
	if foundSlot == 0 {
		t.Fatal("FindFirstBuildCache(RawView, AriaRole=status) returned nil")
	}
	defer foundSlot.release()
	rid1 := stage4AQueryRuntimeIDInts(foundSlot)
	if len(rid1) < 2 {
		t.Fatalf("unexpected fallback runtimeID: %v", rid1)
	}
	if name := getElemPropString(foundSlot, uiaPropName); name != "Saved" {
		t.Fatalf("fallback Name #1 = %q, want %q", name, "Saved")
	}
	if live, ok := stage4AReadElemI4Prop(foundSlot, uiaPropLiveSetting); !ok || live != uiaLiveSettingPolite {
		t.Fatalf("fallback LiveSetting #1 = (%d, %v), want Polite", live, ok)
	}
	if isCtrl, ok := stage4AReadElemBoolProp(foundSlot, uiaPropIsControlElement); !ok || isCtrl {
		t.Fatalf("fallback IsControlElement = (%v, %v), want false", isCtrl, ok)
	}
	if isCont, ok := stage4AReadElemBoolProp(foundSlot, uiaPropIsContentElement); !ok || isCont {
		t.Fatalf("fallback IsContentElement = (%v, %v), want false", isCont, ok)
	}

	// Symmetric RawView navigation checks (Standard windows may prepend OS TitleBar chrome).
	lastChild := stage4AWalkNav(rawWalker, 5, root) // LastChild = 5
	btnElem := stage3BFindByAutoID(rawWalker, root, "btn1")
	if lastChild == 0 || btnElem == 0 {
		t.Fatalf("RawView elements missing: btn1=%#x last=%#x", btnElem, lastChild)
	}
	defer lastChild.release()
	defer btnElem.release()
	if !stage4ASameElementRID(client, lastChild, foundSlot) {
		t.Fatal("RawView root.LastChild does not match FindFirstBuildCache fallback slot")
	}
	nextOfBtn := stage4AWalkNav(rawWalker, uiaWalkerNextSibling, btnElem)
	prevOfSlot := stage4AWalkNav(rawWalker, 7, lastChild)   // PreviousSibling = 7
	parentOfSlot := stage4AWalkNav(rawWalker, 3, lastChild) // Parent = 3
	firstOfSlot := stage4AWalkNav(rawWalker, uiaWalkerFirstChild, lastChild)
	lastOfSlot := stage4AWalkNav(rawWalker, 5, lastChild)
	nextOfSlot := stage4AWalkNav(rawWalker, uiaWalkerNextSibling, lastChild)
	defer nextOfBtn.release()
	defer prevOfSlot.release()
	defer parentOfSlot.release()
	if firstOfSlot != 0 {
		firstOfSlot.release()
		t.Fatal("RawView slot.FirstChild must be nil")
	}
	if lastOfSlot != 0 {
		lastOfSlot.release()
		t.Fatal("RawView slot.LastChild must be nil")
	}
	if nextOfSlot != 0 {
		nextOfSlot.release()
		t.Fatal("RawView slot.NextSibling must be nil")
	}
	if !stage4ASameElementRID(client, nextOfBtn, foundSlot) {
		t.Fatal("RawView btn1.NextSibling does not match fallback slot")
	}
	if !stage4ASameElementRID(client, prevOfSlot, btnElem) {
		t.Fatal("RawView slot.PreviousSibling does not match btn1")
	}
	if !stage4ASameElementRID(client, parentOfSlot, root) {
		t.Fatal("RawView slot.Parent does not match root")
	}

	// ControlViewWalker and ContentViewWalker must never see the fallback slot.
	if stage4AHasRIDInWalk(client, client.walker, root, foundSlot) {
		t.Fatal("fallback slot leaked into ControlViewWalker")
	}
	if stage4AHasRIDInWalk(client, contentWalker, root, foundSlot) {
		t.Fatal("fallback slot leaked into ContentViewWalker")
	}

	// Duplicate message triggers clear -> set and emits round #2 LiveRegionChanged.
	if r := syncHost("ANNOUNCE_2"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_2 reply = %q", r)
	}
	waitLiveCount(winLog, 2, "window LiveRegionChanged #2")
	waitLiveCount(deskLog, 2, "desktop LiveRegionChanged #2")
	if live, ok := stage4AReadElemI4Prop(foundSlot, uiaPropLiveSetting); !ok || live != uiaLiveSettingAssertive {
		t.Fatalf("fallback LiveSetting #2 = (%d, %v), want Assertive", live, ok)
	}

	// ClearAnnouncements removes the slot from RawView and FindFirstBuildCache.
	if r := syncHost("CLEAR"); r != "OK" {
		t.Fatalf("CLEAR reply = %q", r)
	}
	clearDeadline := time.Now().Add(3 * time.Second)
	for {
		afterClear := stage4AFindFirstRawByAriaRole(t, client, root, "status")
		if afterClear == 0 {
			break
		}
		afterClear.release()
		if time.Now().After(clearDeadline) {
			t.Fatal("fallback slot remained discoverable after ClearAnnouncements")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Re-announce creates a fresh slot with a strictly new runtimeID.
	if r := syncHost("ANNOUNCE_3"); r != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("ANNOUNCE_3 reply = %q", r)
	}
	waitLiveCount(winLog, 3, "window LiveRegionChanged #3")
	reSlot := stage4AFindFirstRawByAriaRole(t, client, root, "status")
	if reSlot == 0 {
		t.Fatal("re-announced fallback slot not discoverable")
	}
	defer reSlot.release()
	rid2 := stage4AQueryRuntimeIDInts(reSlot)
	if len(rid2) < 2 || (len(rid1) == len(rid2) && rid1[len(rid1)-1] == rid2[len(rid2)-1]) {
		t.Fatalf("expected strictly monotonic new runtimeID: old=%v new=%v", rid1, rid2)
	}
}

// ---- Test 3: Dual-Backend UIA3 A/B Diff Matrix ----

type stage4AABHandler struct {
	recorder
	mu        sync.Mutex
	w         *window
	clicks    int
	checked   bool
	expanded  bool
	selected  string
	notes     string
	selStart  int
	selEnd    int
	sliderVal float64
	focusID   string
}

func (h *stage4AABHandler) AccessibilityPublicationChanged() {
	h.mu.Lock()
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) Frame(platform.FrameInfo) {
	h.mu.Lock()
	w := h.w
	if w == nil || !w.PublishesAccessibility() {
		h.mu.Unlock()
		return
	}
	root := h.buildTreeLocked()
	h.mu.Unlock()
	w.SetAccessibility(root)
}

func (h *stage4AABHandler) buildTreeLocked() *platform.AXNode {
	var chk int8
	if h.checked {
		chk = 1
	}
	exp := h.expanded
	minV, maxV := 0.0, 100.0
	rc, cc := 2, 2
	r0, r1 := 0, 1
	return &platform.AXNode{
		ID: "ab-win", Role: "window", Label: "Ambi AB Matrix", W: 640, H: 520, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "nav", Role: "navigation", Label: "Nav", X: 10, Y: 10, W: 620, H: 32, Checked: -1},
			{ID: "h1", Role: "heading", Label: "Heading One", Level: 1, X: 10, Y: 48, W: 300, H: 28, Checked: -1},
			{ID: "apply", Role: "button", Label: "Apply", X: 10, Y: 82, W: 100, H: 32, Checked: -1, Focused: h.focusID == "apply", Actions: []string{"press", "focus"}},
			{ID: "blocked", Role: "button", Label: "Blocked", X: 120, Y: 82, W: 100, H: 32, Checked: -1, Disabled: true},
			{ID: "sync", Role: "checkbox", Label: "Enable sync", Checked: chk, X: 230, Y: 82, W: 140, H: 32, Actions: []string{"toggle", "focus"}},
			{ID: "notes", Role: "textfield", Label: "Notes", Value: h.notes, X: 10, Y: 124, W: 280, H: 32, Checked: -1, Focused: h.focusID == "notes", Actions: []string{"focus", "set_value"}},
			{ID: "secret", Role: "textfield", Label: "Secret", Value: "top-secret-pw", Secure: true, X: 300, Y: 124, W: 180, H: 32, Checked: -1, Actions: []string{"focus"}},
			{ID: "slider", Role: "slider", Label: "Volume", Value: fmt.Sprintf("%.0f", h.sliderVal), Min: &minV, Max: &maxV, X: 10, Y: 166, W: 240, H: 28, Checked: -1, Actions: []string{"focus", "set_value"}},
			{
				ID: "exp", Role: "button", Label: "Details", Expanded: &exp, X: 260, Y: 166, W: 120, H: 28, Checked: -1,
				Actions: []string{"expand", "collapse", "focus"},
			},
			{
				ID: "lb", Role: "listbox", Label: "Choices", X: 10, Y: 206, W: 180, H: 72, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "opt1", Role: "option", Label: "Alpha", Selected: h.selected == "opt1", X: 10, Y: 206, W: 180, H: 28, Checked: -1, Actions: []string{"select"}},
					{ID: "opt2", Role: "option", Label: "Beta", Selected: h.selected == "opt2", X: 10, Y: 238, W: 180, H: 28, Checked: -1, Actions: []string{"select"}},
				},
			},
			{
				ID: "tbl", Role: "table", Label: "Summary", RowCount: &rc, ColumnCount: &cc, X: 210, Y: 206, W: 320, H: 96, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "hr", Role: "row", RowIndex: &r0, X: 210, Y: 206, W: 320, H: 28, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ch0", Role: "columnheader", Label: "Key", X: 210, Y: 206, W: 160, H: 28, Checked: -1},
							{ID: "ch1", Role: "columnheader", Label: "Val", X: 370, Y: 206, W: 160, H: 28, Checked: -1},
						},
					},
					{
						ID: "dr", Role: "row", RowIndex: &r1, X: 210, Y: 234, W: 320, H: 28, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "c0", Role: "cell", Label: "Status", X: 210, Y: 234, W: 160, H: 28, Checked: -1},
							{ID: "c1", Role: "cell", Label: "OK", X: 370, Y: 234, W: 160, H: 28, Checked: -1},
						},
					},
				},
			},
			{ID: "clicks", Role: "statictext", Label: fmt.Sprintf("clicks=%d", h.clicks), X: 10, Y: 316, W: 160, H: 24, Checked: -1},
		},
	}
}

func (h *stage4AABHandler) AXAction(id, action string) {
	h.mu.Lock()
	switch {
	case id == "apply" && action == "press":
		h.clicks++
	case id == "sync" && action == "toggle":
		h.checked = !h.checked
	case id == "exp" && action == "expand":
		h.expanded = true
	case id == "exp" && action == "collapse":
		h.expanded = false
	case (id == "opt1" || id == "opt2") && action == "select":
		h.selected = id
	case action == "focus":
		h.focusID = id
	}
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) AXSetValue(id, value string) {
	h.mu.Lock()
	switch id {
	case "notes":
		h.notes = value
	case "slider":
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

func (h *stage4AABHandler) AXTextTarget(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return id == "notes" && h.focusID == "notes"
}

func (h *stage4AABHandler) SelectText(start, end int) {
	h.mu.Lock()
	h.selStart = max(0, min(start, len(h.notes)))
	h.selEnd = max(0, min(end, len(h.notes)))
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) TextState() (platform.TextState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.focusID != "notes" {
		return platform.TextState{}, false
	}
	return platform.TextState{
		Text:      h.notes,
		SelStart:  min(h.selStart, len(h.notes)),
		SelEnd:    min(h.selEnd, len(h.notes)),
		MarkStart: -1,
		MarkEnd:   -1,
	}, true
}

func (h *stage4AABHandler) TextLines(id string) (platform.AccessibleText, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id != "notes" || h.focusID != "notes" {
		return platform.AccessibleText{}, false
	}
	return platform.AccessibleText{
		ID:     "notes",
		Text:   h.notes,
		Caret:  min(h.selEnd, len(h.notes)),
		Anchor: min(h.selStart, len(h.notes)),
		Lines:  []platform.TextLine{makeStage3BPlainLine(h.notes, 10, 124, 260, 28)},
	}, true
}

// stage4AABAllowlist enumerates every exact (Key, Field) difference verified
// against real AccessKit 0.23.2 baseline captures in Win11 VM (task-194).
// Global field-only ignores are forbidden.
var stage4AABAllowlist = buildStage4AABAllowlist()

func buildStage4AABAllowlist() []uiaABAllowlistEntry {
	var out []uiaABAllowlistEntry
	add := func(key, field, reason string) {
		out = append(out, uiaABAllowlistEntry{Key: key, Field: field, Reason: reason})
	}
	const (
		rAutoID   = "AccessKit wrapper does not populate author_id/UIA_AutomationIdPropertyId; native exposes semantic ID (ADR-136 §4.4)"
		rAriaRole = "AccessKit 0.23.2 always sets AriaRole string; native sets AriaRole only where ControlType is ambiguous (ADR-136 §4.4)"
		rAriaProp = "Native exposes explicit ARIA state properties per ADR-136 §4.4 not emitted by AccessKit 0.23.2"
		rGrid     = "AccessKit #871 lacks Grid/Table/Selection patterns and maps columnheader to DataItem (ADR-136 §2, §4.4)"
	)
	for _, id := range []string{
		"id:ab-win", "id:nav", "id:h1", "id:apply", "id:blocked", "id:sync",
		"id:notes", "id:secret", "id:slider", "id:exp", "id:lb", "id:opt1",
		"id:opt2", "id:tbl", "id:hr", "id:ch0", "id:ch1", "id:dr", "id:c0",
		"id:c1", "id:clicks",
	} {
		add(id, "automation_id", rAutoID)
	}
	for _, id := range []string{
		"id:ab-win", "id:nav", "id:apply", "id:blocked", "id:sync",
		"id:notes", "id:secret", "id:slider", "id:exp", "id:opt1",
		"id:opt2", "id:hr", "id:ch0", "id:ch1", "id:dr", "id:c0", "id:c1",
	} {
		add(id, "aria_role", rAriaRole)
	}
	for _, id := range []string{"id:sync", "id:exp", "id:opt1", "id:opt2", "id:hr", "id:dr"} {
		add(id, "aria_properties", rAriaProp)
	}
	add("id:nav", "landmark_type", "AccessKit 0.23.2 omits UIA_NavigationLandmarkTypeId (80003); native exposes it (ADR-136 §4.4)")
	add("id:h1", "aria_properties", "AccessKit 0.23.2 writes level=0 on heading; native exposes Level=1 and HeadingLevel=80051 (ADR-136 §4.4)")
	add("id:h1", "heading_level", "AccessKit #840 lacks HeadingLevel (returns 80050 None); native exposes 80051 (ADR-136 §2, §4.4)")
	add("id:secret", "has_value", "AccessKit 0.23.2 omits ValuePattern on Secure field; native exposes read-only empty ValuePattern (ADR-136 §4.4)")
	add("id:secret", "text", "AccessKit 0.23.2 omits TextPattern on Secure field; native keeps masked zero-plaintext TextPattern2 (ADR-136 §4.7)")
	add("id:tbl", "selection", rGrid)
	add("id:tbl", "grid", rGrid)
	add("id:tbl", "table_col_headers", rGrid)
	add("id:ch0", "control_type", rGrid)
	add("id:ch1", "control_type", rGrid)
	add("id:dr", "selection_item", rGrid)
	add("actions", "password_set_value_blocked", "AccessKit 0.23.2 lacks ValuePattern on Secure field; native rejects SetValue with UIA_E_INVALIDOPERATION (ADR-136 §4.5)")
	add("actions", "text_word", "AccessKit 0.23.2 does not narrow Word unit beyond line; native expands to first word 'Hello ' (ADR-136 §4.7)")
	add("actions", "text_find_hit", "AccessKit 0.23.2 FindText returns null for 'Brave'; native matches 'Brave' (ADR-136 §4.7)")
	add("actions", "text_caret_active", "AccessKit 0.23.2 exposes ITextProvider (10014) without ITextProvider2::GetCaretRange; native implements ITextProvider2 (ADR-136 §4.7)")
	add("actions", "text_after_select", "AccessKit 0.23.2 FindText returned null so Select was skipped; native selects 'Brave' (ADR-136 §4.7)")
	add("actions", "announcements", "AccessKit 0.23.2 lacks UiaRaiseNotificationEvent C export (ADR-136 §2) and falls back to LiveRegionChanged; native raises ActionCompleted/CurrentThenMostRecent/'ambi.announce' (ADR-136 §4.5, 4A-D1)")
	return out
}

func TestWin32UIAStage4AABDiff(t *testing.T) {
	if backend := os.Getenv(win32UIAStage4AABHostEnv); backend != "" {
		runStage4AABHost(t, backend)
		return
	}
	baseSnap := collectStage4ABackendSnapshot(t, "accesskit")
	nativeSnap := collectStage4ABackendSnapshot(t, "native")

	if raw, err := json.MarshalIndent(baseSnap, "", "  "); err == nil {
		writeUIAArtifact("stage4a-ab-accesskit.json", string(raw))
		t.Logf("AB accesskit snapshot bytes=%d", len(raw))
	}
	if raw, err := json.MarshalIndent(nativeSnap, "", "  "); err == nil {
		writeUIAArtifact("stage4a-ab-native.json", string(raw))
		t.Logf("AB native snapshot bytes=%d", len(raw))
	}

	rep := uiaDiffABSnapshots(baseSnap, nativeSnap, stage4AABAllowlist)
	writeUIAArtifact("stage4a-ab-diff.txt", rep.format())
	t.Logf("AB diff summary: mismatches=%d allowlisted=%d unused=%d\n%s",
		len(rep.Mismatches), len(rep.Allowlisted), len(rep.UnusedAllowlist), rep.format())
	if !rep.ok() || len(rep.UnusedAllowlist) > 0 {
		t.Fatalf("AB diff failed:\n%s", rep.format())
	}
}

func runStage4AABHost(t *testing.T, backend string) {
	t.Helper()
	switch backend {
	case "native":
		t.Setenv("AMBI_WIN32_UIA", "1")
		t.Setenv("AMBI_ACCESSKIT", "")
	case "accesskit":
		t.Setenv("AMBI_WIN32_UIA", "0")
		t.Setenv("AMBI_ACCESSKIT", "")
	default:
		t.Fatalf("unknown AB backend %q", backend)
	}

	h := &stage4AABHandler{
		notes:     "Hello Brave World",
		selStart:  0,
		selEnd:    5,
		sliderVal: 40,
		selected:  "opt1",
		focusID:   "notes",
	}
	pRaw, err := New()
	if err != nil {
		t.Fatalf("New(%s): %v", backend, err)
	}
	p := pRaw.(*plat)
	if backend == "native" {
		installSkipDisconnectAllGuard(t, p)
	}

	var mainWin *window
	ready := make(chan uintptr, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "Ambi AB Matrix", Width: 640, Height: 520, Hidden: true}, h)
			if err != nil {
				errCh <- fmt.Errorf("NewWindow(%s): %w", backend, err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			h.mu.Lock()
			h.w = mainWin
			h.mu.Unlock()
			if mainWin.ax == nil {
				errCh <- fmt.Errorf("backend %s failed to initialize accessibility adapter", backend)
				p.Quit()
				return
			}
			_, isUIA := mainWin.ax.adapter.(*uiaBridge)
			if backend == "native" && !isUIA {
				errCh <- fmt.Errorf("native backend got %T, want *uiaBridge", mainWin.ax.adapter)
				p.Quit()
				return
			}
			if backend == "accesskit" && isUIA {
				errCh <- fmt.Errorf("accesskit backend unexpectedly got *uiaBridge")
				p.Quit()
				return
			}
			mainWin.Activate()
			ready <- mainWin.hwnd
		})
	}()

	var hwnd uintptr
	select {
	case hwnd = <-ready:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatalf("timed out waiting for %s AB host window", backend)
	}

	fmt.Printf("READY:%d\n", hwnd)
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		cmd := strings.TrimSpace(sc.Text())
		switch cmd {
		case "QUIT":
			stage4ADrainAndQuit(t, p, func() {
				mainWin.Close()
			})
			if runErr := <-errCh; runErr != nil {
				t.Fatalf("plat.Run(%s): %v", backend, runErr)
			}
			if backend == "native" {
				uiaAssertPoolsEmpty(t)
			}
			fmt.Println("BYE")
			return
		case "ANNOUNCE":
			done := make(chan platform.AnnounceResult, 1)
			p.Post(func() {
				done <- mainWin.Announce("Saved AB", false)
			})
			fmt.Printf("OK:%d\n", <-done)
		case "STATE":
			h.mu.Lock()
			st := fmt.Sprintf("OK:%d:%v:%v:%s:%s:%.0f", h.clicks, h.checked, h.expanded, h.selected, h.notes, h.sliderVal)
			h.mu.Unlock()
			fmt.Println(st)
		default:
			fmt.Println("ERR:unknown")
		}
	}
	p.Quit()
	<-errCh
}

func collectStage4ABackendSnapshot(t *testing.T, backend string) uiaABSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIAStage4AABDiff$")
	cmd.WaitDelay = 5 * time.Second
	env := append(os.Environ(), "AMBI_GUI_TESTS=0", win32UIAStage4AABHostEnv+"="+backend)
	if backend == "native" {
		env = append(env, "AMBI_WIN32_UIA=1", "AMBI_ACCESSKIT=")
	} else {
		env = append(env, "AMBI_WIN32_UIA=0", "AMBI_ACCESSKIT=")
	}
	cmd.Env = env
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
	r := bufio.NewReader(stdout)
	var hostLog strings.Builder
	var hwnd uintptr
	for {
		line, rerr := r.ReadString('\n')
		if rerr != nil {
			_ = cmd.Wait()
			t.Fatalf("AB host %s failed before READY: %v\n%s", backend, rerr, hostLog.String())
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "READY:") {
			if _, err := fmt.Sscanf(line, "READY:%d", &hwnd); err != nil || hwnd == 0 {
				t.Fatalf("bad READY line %q", line)
			}
			break
		}
		hostLog.WriteString(line)
		hostLog.WriteByte('\n')
	}

	snap := captureStage4AABOnMTA(t, backend, hwnd, stdin, r)
	stage4ASendLine(t, stdin, "QUIT")
	for {
		line, rerr := r.ReadString('\n')
		if rerr != nil {
			break
		}
		hostLog.WriteString(line)
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("AB host %s exited with error: %v\n%s", backend, err, hostLog.String())
	}
	return snap
}

func captureStage4AABOnMTA(t *testing.T, backend string, hwnd uintptr, stdin io.Writer, r *bufio.Reader) uiaABSnapshot {
	t.Helper()
	client, err := newUIAClient()
	if err != nil {
		t.Fatalf("newUIAClient(%s): %v", backend, err)
	}
	defer client.close()

	root, err := client.elementFromHandle(hwnd)
	if err != nil {
		t.Fatalf("elementFromHandle(%s): %v", backend, err)
	}
	defer root.release()

	// Wait until initial matrix is published (match by Name so AccessKit 0.23.2 works too).
	deadline := time.Now().Add(10 * time.Second)
	var rootBounds rect
	for {
		if !failed(root.call(uiaElemBoundingRectangle, uintptr(unsafe.Pointer(&rootBounds)))) {
			if n := stage4AFindByName(client.walker, root, "clicks=0", uiaControlTypeText); n != 0 {
				n.release()
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s AB matrix", backend)
		}
		time.Sleep(40 * time.Millisecond)
	}

	snap := uiaABSnapshot{
		Backend: backend,
		Root:    captureABNode(client, root, rootBounds.left, rootBounds.top, "0", 0),
	}
	snap.Actions = exerciseStage4AABActions(t, client, root, stdin, r)
	return snap
}

func captureABNode(client *uiaClient, elem comObject, originX, originY int32, path string, depth int) uiaABNode {
	n := uiaABNode{
		Path:           path,
		Name:           getElemPropString(elem, uiaPropName),
		AutomationID:   getElemPropString(elem, uiaPropAutomationID),
		AriaRole:       getElemPropString(elem, uiaPropAriaRole),
		AriaProperties: getElemPropString(elem, uiaPropAriaProperties),
	}
	if v, ok := getElemPropI4(elem, uiaPropControlType); ok {
		n.ControlType = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsEnabled); ok {
		n.Enabled = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsKeyboardFocusable); ok {
		n.Focusable = v
	}
	if v, ok := getElemPropBool(elem, uiaPropHasKeyboardFocus); ok {
		n.Focused = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsOffscreen); ok {
		n.Offscreen = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsPassword); ok {
		n.Password = v
	}
	var rc rect
	if !failed(elem.call(uiaElemBoundingRectangle, uintptr(unsafe.Pointer(&rc)))) {
		n.RelBounds = [4]int32{rc.left - originX, rc.top - originY, rc.right - originX, rc.bottom - originY}
	}
	if v, ok := getElemPropI4(elem, uiaPropLiveSetting); ok {
		n.HasLiveSetting, n.LiveSetting = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropHeadingLevel); ok {
		n.HasHeadingLevel, n.HeadingLevel = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropLevel); ok {
		n.HasLevel, n.Level = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropPositionInSet); ok {
		n.HasPosInSet, n.PosInSet = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropSizeOfSet); ok {
		n.HasSizeOfSet, n.SizeOfSet = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropLandmarkType); ok {
		n.HasLandmarkType, n.LandmarkType = true, v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsDialog); ok {
		n.HasIsDialog, n.IsDialog = true, v
	}
	captureABNodePatterns(elem, &n)
	if depth >= 16 {
		return n
	}
	var child comObject
	if failed(client.walker.call(uiaWalkerFirstChild, uintptr(elem), uintptr(unsafe.Pointer(&child)))) || child == 0 {
		return n
	}
	idx := 0
	for child != 0 {
		cur := child
		n.Children = append(n.Children, captureABNode(client, cur, originX, originY, fmt.Sprintf("%s/%d", path, idx), depth+1))
		idx++
		var next comObject
		errNext := client.walker.call(uiaWalkerNextSibling, uintptr(cur), uintptr(unsafe.Pointer(&next)))
		cur.release()
		if failed(errNext) {
			if next != 0 {
				next.release()
			}
			break
		}
		child = next
	}
	return n
}

func captureABNodePatterns(elem comObject, n *uiaABNode) {
	if pat := stage4AReadElemPattern(elem, uiaPatternValue, &iidUIAValuePattern); pat != 0 {
		n.HasValue = true
		var val uintptr
		if !failed(pat.call(uiaValueCurrentValue, uintptr(unsafe.Pointer(&val)))) {
			n.Value = decodeBSTR(val)
		}
		var ro int32
		if !failed(pat.call(uiaValueCurrentIsReadOnly, uintptr(unsafe.Pointer(&ro)))) {
			n.ReadOnly = ro != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternToggle, &iidUIATogglePattern); pat != 0 {
		n.HasToggle = true
		var st int32
		if !failed(pat.call(uiaToggleCurrentState, uintptr(unsafe.Pointer(&st)))) {
			n.ToggleState = st
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternSelection, &iidUIASelectionPatternClient); pat != 0 {
		n.HasSelection = true
		var multi int32
		if !failed(pat.call(uiaClientSelCanMulti, uintptr(unsafe.Pointer(&multi)))) {
			n.CanSelectMultiple = multi != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternSelectionItem, &iidUIASelectionItemPatternClient); pat != 0 {
		n.HasSelectionItem = true
		var sel int32
		if !failed(pat.call(uiaSelItemIsSelected, uintptr(unsafe.Pointer(&sel)))) {
			n.IsSelected = sel != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient); pat != 0 {
		n.HasExpandCollapse = true
		var st int32
		if !failed(pat.call(uiaExpColCurrentState, uintptr(unsafe.Pointer(&st)))) {
			n.ExpandCollapseState = st
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternRangeValue, &iidUIARangePattern); pat != 0 {
		n.HasRange = true
		var v, mn, mx float64
		if !failed(pat.call(uiaRangeCurrentValue, uintptr(unsafe.Pointer(&v)))) {
			n.RangeValue = v
		}
		if !failed(pat.call(uiaRangeCurrentMinimum, uintptr(unsafe.Pointer(&mn)))) {
			n.RangeMin = mn
		}
		if !failed(pat.call(uiaRangeCurrentMaximum, uintptr(unsafe.Pointer(&mx)))) {
			n.RangeMax = mx
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternGrid, &iidUIAGridPatternClient); pat != 0 {
		n.HasGrid = true
		var rows, cols int32
		if !failed(pat.call(uiaClientGridRowCount, uintptr(unsafe.Pointer(&rows)))) {
			n.RowCount = rows
		}
		if !failed(pat.call(uiaClientGridColCount, uintptr(unsafe.Pointer(&cols)))) {
			n.ColCount = cols
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternTable, &iidUIATablePatternClient); pat != 0 {
		n.HasTable = true
		var hdrs uintptr
		if !failed(pat.call(uiaClientTableColHdrs, uintptr(unsafe.Pointer(&hdrs)))) && hdrs != 0 {
			arr := comObject(hdrs)
			var cnt int32
			if !failed(arr.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&cnt)))) {
				n.ColumnHeaderCount = int(cnt)
			}
			arr.release()
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternWindow, &iidUIAWindowPatternClient); pat != 0 {
		n.HasWindow = true
		var vis int32
		if !failed(pat.call(uiaClientWinVisState, uintptr(unsafe.Pointer(&vis)))) {
			n.WindowVisualState = vis
		}
		pat.release()
	}
	if pat := stage4AOpenTextPattern(elem); pat.obj != 0 {
		var docR uintptr
		if !failed(pat.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR)))) && docR != 0 {
			n.HasText = true
			n.Text = stage4AReadRangeText(comObject(docR))
			comObject(docR).release()
		}
		pat.obj.release()
	}
}

type stage4ATextPat struct {
	obj comObject
	is2 bool
}

func stage4AOpenTextPattern(elem comObject) stage4ATextPat {
	if tp2 := stage4AReadElemPattern(elem, uiaPatternText2Client, &iidUIATextPattern2Client); tp2 != 0 {
		return stage4ATextPat{obj: tp2, is2: true}
	}
	if tp1 := stage4AReadElemPattern(elem, uiaPatternText, &iidUIATextPatternClient); tp1 != 0 {
		return stage4ATextPat{obj: tp1, is2: false}
	}
	return stage4ATextPat{}
}

func stage4AReadRangeText(r comObject) string {
	var bstr uintptr
	if failed(r.call(uiaProvRangeGetText, uintptr(^uint32(0)), uintptr(unsafe.Pointer(&bstr)))) || bstr == 0 {
		return ""
	}
	return decodeBSTR(bstr)
}

func stage4AFindRangeText(docR uintptr, needle string, backward, ignoreCase uintptr) uintptr {
	b, err := allocBSTR(needle)
	if err != nil {
		return 0
	}
	defer call(procUiaSysFreeString, b)
	var match uintptr
	if failed(comObject(docR).call(uiaProvRangeFindText, b, backward, ignoreCase, uintptr(unsafe.Pointer(&match)))) {
		return 0
	}
	return match
}

func stage4AHasF64SafeArrayRects(sa uintptr) bool {
	if sa == 0 {
		return false
	}
	defer call(procUiaSafeArrayDestroy, sa)
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) || hi < lo {
		return false
	}
	return int(hi-lo+1) >= 4
}

func readFirstTextSelection(t *testing.T, tp comObject) string {
	t.Helper()
	var selArr uintptr
	if failed(tp.call(uiaVtblTPSelection, uintptr(unsafe.Pointer(&selArr)))) || selArr == 0 {
		return ""
	}
	arr := comObject(selArr)
	defer arr.release()
	var cnt int32
	if failed(arr.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&cnt)))) || cnt <= 0 {
		return ""
	}
	var first uintptr
	if failed(arr.call(uiaElemArrGetElem, 0, uintptr(unsafe.Pointer(&first)))) || first == 0 {
		return ""
	}
	defer comObject(first).release()
	return stage3BClientRangeText(t, comObject(first))
}

func exerciseStage4AABActions(t *testing.T, client *uiaClient, root comObject, stdin io.Writer, r *bufio.Reader) uiaABActionResult {
	t.Helper()
	var res uiaABActionResult

	// Collect text details before mutating Notes (locate controls by Name/ControlType).
	if notes := stage4AFindByName(client.walker, root, "Notes", uiaControlTypeEdit); notes != 0 {
		if tp := stage4AOpenTextPattern(notes); tp.obj != 0 {
			res.TextSelection = readFirstTextSelection(t, tp.obj)
			var docR uintptr
			if !failed(tp.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR)))) && docR != 0 {
				res.TextDocument = stage3BClientRangeText(t, comObject(docR))
				var rects uintptr
				if !failed(comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&rects)))) && rects != 0 {
					res.TextRectNonEmpty = stage4AHasF64SafeArrayRects(rects)
				}
				// Word and line units via Clone + collapse to start + ExpandToEnclosingUnit(unit).
				var cloned uintptr
				if !failed(comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloned)))) && cloned != 0 {
					_ = comObject(cloned).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointEnd), docR, uintptr(uiaTextEndpointStart))
					_ = comObject(cloned).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitWord))
					res.TextWord = stage3BClientRangeText(t, comObject(cloned))
					comObject(cloned).release()
				}
				if !failed(comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloned)))) && cloned != 0 {
					_ = comObject(cloned).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointEnd), docR, uintptr(uiaTextEndpointStart))
					_ = comObject(cloned).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitLine))
					res.TextLine = stage3BClientRangeText(t, comObject(cloned))
					comObject(cloned).release()
				}
				if hit := stage4AFindRangeText(docR, "Brave", 0, 0); hit != 0 {
					res.TextFindHit = stage3BClientRangeText(t, comObject(hit))
					_ = comObject(hit).call(uiaProvRangeSelect)
					comObject(hit).release()
				}
				comObject(docR).release()
			}
			selDeadline := time.Now().Add(3 * time.Second)
			for {
				res.TextAfterSelect = readFirstTextSelection(t, tp.obj)
				if res.TextAfterSelect == "Brave" || time.Now().After(selDeadline) {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if tp.is2 {
				var active int32
				var caretR uintptr
				if !failed(tp.obj.call(uiaVtblTP2Caret, uintptr(unsafe.Pointer(&active)), uintptr(unsafe.Pointer(&caretR)))) {
					res.TextCaretActive = active != 0
					if caretR != 0 {
						comObject(caretR).release()
					}
				}
			}
			tp.obj.release()
		}
		notes.release()
	}

	// Password masking & SetValue blocking.
	if pw := stage4AFindByName(client.walker, root, "Secret", uiaControlTypeEdit); pw != 0 {
		if vp := stage4AReadElemPattern(pw, uiaPatternValue, &iidUIAValuePattern); vp != 0 {
			if b, err := allocBSTR("hack"); err == nil {
				res.PasswordSetValueBlocked = failed(vp.call(uiaValueSetValue, b))
				call(procUiaSysFreeString, b)
			}
			vp.release()
		}
		if tp := stage4AOpenTextPattern(pw); tp.obj != 0 {
			var docR uintptr
			if !failed(tp.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR)))) && docR != 0 {
				if hit := stage4AFindRangeText(docR, "top-secret-pw", 0, 0); hit != 0 {
					res.PasswordFindPlainFound = true
					comObject(hit).release()
				}
				comObject(docR).release()
			}
			tp.obj.release()
		}
		pw.release()
	}

	// Drive Invoke / Toggle / Expand / Select / Value / Range.
	if btn := stage4AFindByName(client.walker, root, "Apply", uiaControlTypeButton); btn != 0 {
		if inv := stage4AReadElemPattern(btn, uiaPatternInvoke, &iidUIAInvokePattern); inv != 0 {
			_ = inv.call(uiaInvokeMethod)
			inv.release()
		}
		btn.release()
	}
	if chk := stage4AFindByName(client.walker, root, "Enable sync", uiaControlTypeCheckBox); chk != 0 {
		if tog := stage4AReadElemPattern(chk, uiaPatternToggle, &iidUIATogglePattern); tog != 0 {
			_ = tog.call(uiaToggleMethod)
			tog.release()
		}
		chk.release()
	}
	if exp := stage4AFindByName(client.walker, root, "Details", uiaControlTypeButton); exp != 0 {
		if ep := stage4AReadElemPattern(exp, uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient); ep != 0 {
			_ = ep.call(uiaExpColExpand)
			ep.release()
		}
		exp.release()
	}
	if opt2 := stage4AFindByName(client.walker, root, "Beta", uiaControlTypeListItem); opt2 != 0 {
		if sp := stage4AReadElemPattern(opt2, uiaPatternSelectionItem, &iidUIASelectionItemPatternClient); sp != 0 {
			_ = sp.call(uiaSelItemSelect)
			sp.release()
		}
		opt2.release()
	}
	// SetFocus on Notes and wait for focus before Value.SetValue so AccessKit 0.23.2
	// accepts the text-field set_value action deterministically (matching gui_accesskit_windows_test.go).
	if notes := stage4AFindByName(client.walker, root, "Notes", uiaControlTypeEdit); notes != 0 {
		_ = notes.call(uiaElemSetFocus)
		focDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(focDeadline) {
			if foc, ok := getElemPropBool(notes, uiaPropHasKeyboardFocus); ok && foc {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if vp := stage4AReadElemPattern(notes, uiaPatternValue, &iidUIAValuePattern); vp != 0 {
			if b, err := allocBSTR("updated via AB"); err == nil {
				_ = vp.call(uiaValueSetValue, b)
				call(procUiaSysFreeString, b)
			}
			vp.release()
		}
		notes.release()
	}
	if sl := stage4AFindByName(client.walker, root, "Volume", uiaControlTypeSlider); sl != 0 {
		if rp := stage4AReadElemPattern(sl, uiaPatternRangeValue, &iidUIARangePattern); rp != 0 {
			_ = uiaRangeSetFloat(rp, 75.0)
			rp.release()
		}
		sl.release()
	}

	// Poll host state until all async actions settle.
	deadline := time.Now().Add(5 * time.Second)
	for {
		stage4ASendLine(t, stdin, "STATE")
		st := stage4AReadCmd(t, r, "STATE")
		if st == "OK:1:true:true:opt2:updated via AB:75" || time.Now().After(deadline) {
			var checked, expanded bool
			_, _ = fmt.Sscanf(st, "OK:%d:%t:%t:", &res.InvokeClicks, &checked, &expanded)
			if checked {
				res.ToggleAfter = 1
			}
			res.ExpandedAfter = expanded
			parts := strings.SplitN(st, ":", 7)
			if len(parts) == 7 {
				res.SelectedOption = parts[4]
				res.NotesAfterSetValue = parts[5]
				_, _ = fmt.Sscanf(parts[6], "%f", &res.SliderAfterSetValue)
			}
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Subscribe to NotificationEvent and LiveRegionChanged, then trigger Announce.
	notifLog := &stage4ANotifLog{}
	liveLog := &stage2AEventLog{}
	auto5 := stage4AGetAuto5(t, client)
	defer auto5.release()
	nH, err := newStage4ANotifHandler(notifLog)
	if err == nil {
		defer nH.release()
		if !failed(auto5.call(uiaVtblAuto5AddNotifHandler, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(nH))) {
			defer auto5.call(uiaVtblAuto5RemNotifHandler, uintptr(root), uintptr(nH))
		}
	}
	lH, err := newStage2AHandler(stage2AAutoVtbl(), liveLog)
	if err == nil {
		defer lH.release()
		if !failed(client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(lH))) {
			defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uintptr(lH))
		}
	}
	stage4ASendLine(t, stdin, "ANNOUNCE")
	_ = stage4AReadCmd(t, r, "ANNOUNCE")
	annDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(annDeadline) {
		notifLog.mu.Lock()
		nLen := len(notifLog.events)
		notifLog.mu.Unlock()
		liveLog.mu.Lock()
		lLen := len(liveLog.autoEvents)
		liveLog.mu.Unlock()
		if nLen > 0 || lLen > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	notifLog.mu.Lock()
	for _, ev := range notifLog.events {
		res.Announcements = append(res.Announcements, uiaABAnnounceObs{
			Channel:    "notification",
			Kind:       ev.Kind,
			Processing: ev.Processing,
			ActivityID: ev.ActivityID,
			Message:    ev.Message,
		})
	}
	notifLog.mu.Unlock()
	liveLog.mu.Lock()
	for _, ev := range liveLog.autoEvents {
		if ev.eventID == uiaEventIDLiveRegionChanged {
			res.Announcements = append(res.Announcements, uiaABAnnounceObs{
				Channel: "live",
				Message: ev.autoID,
			})
		}
	}
	liveLog.mu.Unlock()
	return res
}
