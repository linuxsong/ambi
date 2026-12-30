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
	win32UIARelationsClientEnv   = "AMBI_WIN32_UIA_RELATIONS_CLIENT_FIXTURE"
	uiaVtblAutoCheckNotSupported = 53
	uiaVtblAutoGetNotSupported   = 54
)

var (
	iidUIAElementClient = windows.GUID{
		Data1: 0xd22108aa, Data2: 0x8ac5, Data3: 0x49a5,
		Data4: [8]byte{0x83, 0x7b, 0x37, 0xbb, 0xb3, 0xd7, 0x59, 0x1e},
	}
	iidUIAElementArrayClient = windows.GUID{
		Data1: 0x14314595, Data2: 0xb4bc, Data3: 0x4055,
		Data4: [8]byte{0x95, 0xf2, 0x58, 0xf2, 0xe4, 0x2c, 0x98, 0x55},
	}
	procTestSafeArrayGetElement = uiaABIOleAut32.NewProc("SafeArrayGetElement")
)

type relElemInfo struct {
	AutoID    string
	Name      string
	RuntimeID []int32
}

type relPropEvent struct {
	PropID  int32
	AutoID  string
	VT      uint16
	BSTR    string
	Decoded bool
	Elem    *relElemInfo
	Elems   []relElemInfo
}

type relPropLog struct {
	mu     sync.Mutex
	events []relPropEvent
}

type relPropCOM struct {
	vtable uintptr
	refs   comRefCount
	slot   int32
	gen    uint32
}

var (
	relPropPool comSlotPool[*relPropLog]
	relPropVtbl = sync.OnceValue(func() uintptr {
		cbs := [...]uintptr{
			syscall.NewCallback(relPropQI),
			syscall.NewCallback(relPropAddRef),
			syscall.NewCallback(relPropRelease),
			syscall.NewCallback(relPropHandle),
		}
		ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
		if ptr != 0 {
			*(*[len(cbs)]uintptr)(addrPointer(ptr)) = cbs
		}
		return ptr
	})
)

func newRelPropHandler(st *relPropLog) (comObject, error) {
	vtbl := relPropVtbl()
	if vtbl == 0 {
		return 0, hresultError("allocate rel prop handler vtable", uiaEOutOfMemory)
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(relPropCOM{}))
	if ptr == 0 {
		return 0, hresultError("allocate rel prop handler", uiaEOutOfMemory)
	}
	slot, gen := relPropPool.allocWithGen(st)
	own := (*relPropCOM)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.slot = int32(slot)
	own.gen = gen
	return comObject(ptr), nil
}

func relPropQI(this, riid, out uintptr) uintptr {
	uiaClearPtr(out)
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(uiaEPointer)
	}
	iid := *(*windows.GUID)(addrPointer(riid))
	if iid != iidIUnknown && iid != iidUIAPropertyChangedEventHandler {
		return uintptr(uiaENoInterface)
	}
	own := (*relPropCOM)(addrPointer(this))
	if own.refs.addRef() == 0 {
		return uintptr(uiaENoInterface)
	}
	*(*uintptr)(addrPointer(out)) = this
	return 0
}

func relPropAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return uintptr((*relPropCOM)(addrPointer(this)).refs.addRef())
}

func relPropRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	own := (*relPropCOM)(addrPointer(this))
	rem, freed := own.refs.release()
	if !freed {
		return uintptr(rem)
	}
	_, _ = relPropPool.takeAndFreeWithGen(int(own.slot), own.gen)
	call(procCoTaskMemFree, this)
	return 0
}

func describeUIAElement(el comObject) relElemInfo {
	return relElemInfo{
		AutoID:    getElemPropString(el, uiaPropAutomationID),
		Name:      getElemPropString(el, uiaPropName),
		RuntimeID: getElemRuntimeID(el),
	}
}

func qiUnknown(unk uintptr, iid *windows.GUID) comObject {
	if unk == 0 {
		return 0
	}
	var out comObject
	if failed(comObject(unk).call(unknownQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) {
		return 0
	}
	return out
}

func isUIANotSupportedUnknown(client *uiaClient, v uiaVariant) bool {
	if v.vt != uiaVariantTypeUnknown || v.data[0] == 0 {
		return false
	}
	unk := uintptr(v.data[0])
	if client != nil && client.auto != 0 {
		var autoNS uintptr
		if hr := client.auto.call(uiaVtblAutoGetNotSupported, uintptr(unsafe.Pointer(&autoNS))); !failed(hr) && autoNS != 0 {
			defer comObject(autoNS).release()
			idGot := qiUnknown(unk, &iidIUnknown)
			if idGot != 0 {
				defer idGot.release()
			}
			idAutoNS := qiUnknown(autoNS, &iidIUnknown)
			if idAutoNS != 0 {
				defer idAutoNS.release()
			}
			if idGot != 0 && idGot == idAutoNS {
				return true
			}
		}
		var isNS int32
		if hr := client.auto.call(uiaVtblAutoCheckNotSupported, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&isNS))); !failed(hr) && isNS != 0 {
			runtime.KeepAlive(&v)
			return true
		}
		runtime.KeepAlive(&v)
	}
	if procUiaGetReservedNotSupportedValue.Find() != nil {
		return false
	}
	var ns uintptr
	if failed(uint32(call(procUiaGetReservedNotSupportedValue, uintptr(unsafe.Pointer(&ns))))) || ns == 0 {
		return false
	}
	defer comObject(ns).release()
	idGot := qiUnknown(unk, &iidIUnknown)
	if idGot == 0 {
		return false
	}
	defer idGot.release()
	idNS := qiUnknown(ns, &iidIUnknown)
	if idNS == 0 {
		return false
	}
	defer idNS.release()
	return idGot == idNS
}

func decodeVariantElement(client *uiaClient, v uiaVariant) (*relElemInfo, bool) {
	if v.vt == uiaVariantTypeEmpty {
		return nil, true
	}
	if v.vt != uiaVariantTypeUnknown {
		return nil, false
	}
	if v.data[0] == 0 || isUIANotSupportedUnknown(client, v) {
		return nil, true
	}
	el := qiUnknown(uintptr(v.data[0]), &iidUIAElementClient)
	if el == 0 {
		return nil, false
	}
	defer el.release()
	info := describeUIAElement(el)
	return &info, true
}

func decodeVariantElementArray(client *uiaClient, v uiaVariant) ([]relElemInfo, bool) {
	if v.vt == uiaVariantTypeEmpty {
		return nil, true
	}
	if v.vt == uiaVariantTypeUnknown {
		if v.data[0] == 0 || isUIANotSupportedUnknown(client, v) {
			return nil, true
		}
		arr := qiUnknown(uintptr(v.data[0]), &iidUIAElementArrayClient)
		if arr == 0 {
			return nil, false
		}
		defer arr.release()
		var n int32
		if failed(arr.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&n)))) || n < 0 {
			return nil, false
		}
		out := make([]relElemInfo, 0, n)
		for i := range n {
			var elPtr uintptr
			if failed(arr.call(uiaElemArrGetElem, uintptr(uint32(i)), uintptr(unsafe.Pointer(&elPtr)))) || elPtr == 0 {
				return nil, false
			}
			el := comObject(elPtr)
			out = append(out, describeUIAElement(el))
			el.release()
		}
		return out, true
	}
	if v.vt != (uiaVariantTypeArray|uiaVariantTypeUnknown) || v.data[0] == 0 {
		return nil, false
	}
	sa := uintptr(v.data[0])
	if findProcs([]*windows.LazyProc{procTestSafeArrayGetLBound, procTestSafeArrayGetUBound, procTestSafeArrayGetElement}) != nil {
		return nil, false
	}
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) {
		return nil, false
	}
	if hi < lo {
		return nil, true
	}
	out := make([]relElemInfo, 0, hi-lo+1)
	for i := lo; i <= hi; i++ {
		var unk uintptr
		if failed(uint32(call(procTestSafeArrayGetElement, sa, uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&unk))))) || unk == 0 {
			return nil, false
		}
		el := qiUnknown(unk, &iidUIAElementClient)
		comObject(unk).release()
		if el == 0 {
			return nil, false
		}
		out = append(out, describeUIAElement(el))
		el.release()
	}
	return out, true
}

func relPropHandle(this, sender, propIDRaw, newValPtr uintptr) uintptr {
	own := (*relPropCOM)(addrPointer(this))
	st, ok := relPropPool.getWithGen(int(own.slot), own.gen)
	if !ok || st == nil {
		return 0
	}
	ev := relPropEvent{PropID: int32(uint32(propIDRaw))}
	if sender != 0 {
		ev.AutoID = getElemPropString(comObject(sender), uiaPropAutomationID)
	}
	if newValPtr != 0 {
		v := *(*uiaVariant)(addrPointer(newValPtr))
		ev.VT = v.vt
		switch ev.PropID {
		case uiaPropFullDescription:
			if v.vt == uiaVariantTypeEmpty {
				ev.Decoded = true
			} else if v.vt == uiaVariantTypeBSTR && v.data[0] != 0 {
				ev.Decoded = true
				ev.BSTR = readBSTR(uintptr(v.data[0]))
			}
		case uiaPropLabeledBy:
			if info, ok := decodeVariantElement(nil, v); ok {
				ev.Decoded = true
				ev.Elem = info
			}
		case uiaPropDescribedBy:
			if items, ok := decodeVariantElementArray(nil, v); ok {
				ev.Decoded = true
				ev.Elems = items
			}
		}
	}
	st.mu.Lock()
	st.events = append(st.events, ev)
	st.mu.Unlock()
	return 0
}

func buildRelE2ETree(phase int) *platform.AXNode {
	base := []*platform.AXNode{
		{ID: "l1", Role: "statictext", Label: "Label One", X: 10, Y: 10, W: 100, H: 24, Checked: -1},
		{ID: "l2", Role: "statictext", Label: "Label Two", X: 120, Y: 10, W: 100, H: 24, Checked: -1},
		{ID: "d1", Role: "statictext", Label: "Desc One", X: 10, Y: 40, W: 100, H: 24, Checked: -1},
		{ID: "d2", Role: "statictext", Label: "Desc Two", X: 120, Y: 40, W: 100, H: 24, Checked: -1},
	}
	var nodes []*platform.AXNode
	switch phase {
	case 0:
		nodes = []*platform.AXNode{
			{
				ID: "single", Role: "textfield",
				Label: "Label One", LabelledByIDs: []string{"l1"}, LabelFromRelation: true,
				Description: "Desc One Desc Two", DescribedByIDs: []string{"d1", "d2"}, DescFromRelation: true,
				X: 10, Y: 80, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "multi", Role: "textfield",
				Label: "Label One Label Two", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				X: 10, Y: 120, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "rejected", Role: "textfield",
				Label: "Label One", LabelledByIDs: []string{"l1"}, LabelFromRelation: false,
				Description: "Keep Me", DescribedByIDs: []string{"d1"}, DescFromRelation: false,
				X: 10, Y: 160, W: 200, H: 28, Checked: -1,
			},
		}
	case 1: // FullDescription change only
		nodes = []*platform.AXNode{
			{
				ID: "single", Role: "textfield",
				Label: "Label One", LabelledByIDs: []string{"l1"}, LabelFromRelation: true,
				Description: "Desc One Desc Two", DescribedByIDs: []string{"d1", "d2"}, DescFromRelation: true,
				X: 10, Y: 80, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "multi", Role: "textfield",
				Label: "Label One Label Two", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				X: 10, Y: 120, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "rejected", Role: "textfield",
				Label: "Label One", LabelledByIDs: []string{"l1"}, LabelFromRelation: false,
				Description: "Updated desc", DescribedByIDs: []string{"d1"}, DescFromRelation: false,
				X: 10, Y: 160, W: 200, H: 28, Checked: -1,
			},
		}
	case 2: // Replace LabeledBy (l1 -> l2) and reorder DescribedBy ([d1,d2] -> [d2,d1])
		nodes = []*platform.AXNode{
			{
				ID: "single", Role: "textfield",
				Label: "Label Two", LabelledByIDs: []string{"l2"}, LabelFromRelation: true,
				Description: "Desc Two Desc One", DescribedByIDs: []string{"d2", "d1"}, DescFromRelation: true,
				X: 10, Y: 80, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "multi", Role: "textfield",
				Label: "Label One Label Two", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				X: 10, Y: 120, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "rejected", Role: "textfield",
				Label: "Label One", LabelledByIDs: []string{"l1"}, LabelFromRelation: false,
				Description: "Updated desc", DescribedByIDs: []string{"d1"}, DescFromRelation: false,
				X: 10, Y: 160, W: 200, H: 28, Checked: -1,
			},
		}
	case 3: // Clear LabeledBy, DescribedBy, and FullDescription
		nodes = []*platform.AXNode{
			{
				ID: "single", Role: "textfield",
				Label: "Label Two", Description: "",
				X: 10, Y: 80, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "multi", Role: "textfield",
				Label: "Label One Label Two", LabelledByIDs: []string{"l1", "l2"}, LabelFromRelation: true,
				X: 10, Y: 120, W: 200, H: 28, Checked: -1,
			},
			{
				ID: "rejected", Role: "textfield",
				Label: "Label One", Description: "",
				X: 10, Y: 160, W: 200, H: 28, Checked: -1,
			},
		}
	}
	return &platform.AXNode{
		ID: "rel-win", Role: "window", Label: "UIA Relations E2E", W: 400, H: 300, Checked: -1,
		Children: append(base, nodes...),
	}
}

type relE2EFixture struct {
	HWND uintptr `json:"hwnd"`
}

func TestWin32UIARelationsE2E(t *testing.T) {
	if raw := os.Getenv(win32UIARelationsClientEnv); raw != "" {
		runWin32UIARelationsClient(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	pRaw, err := New()
	if err != nil {
		t.Fatal(err)
	}
	p := pRaw.(*plat)
	installSkipDisconnectAllGuard(t, p)

	var mainWin *window
	readyCh := make(chan relE2EFixture, 1)
	errCh := make(chan error, 2)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "UIA Relations E2E", Width: 400, Height: 300, Hidden: true}, &recorder{})
			if err != nil {
				errCh <- err
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(buildRelE2ETree(0))
			mainWin.Activate()
			readyCh <- relE2EFixture{HWND: mainWin.hwnd}
		})
	}()

	var fix relE2EFixture
	select {
	case fix = <-readyCh:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatal("timed out waiting for relations E2E window")
	}

	payload, err := json.Marshal(fix)
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIARelationsE2E$")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIARelationsClientEnv+"="+string(payload))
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
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		childLog.WriteString(line)
		childLog.WriteByte('\n')
		if !strings.HasPrefix(line, "SYNC:") {
			continue
		}
		var phase int
		switch strings.TrimPrefix(line, "SYNC:") {
		case "PHASE1":
			phase = 1
		case "PHASE2":
			phase = 2
		case "PHASE3":
			phase = 3
		default:
			_, _ = io.WriteString(stdin, "ERR\n")
			continue
		}
		done := make(chan struct{})
		p.Post(func() {
			mainWin.SetAccessibility(buildRelE2ETree(phase))
			close(done)
		})
		<-done
		_, _ = io.WriteString(stdin, "OK\n")
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()
	stage4ADrainAndQuit(t, p, func() {
		if mainWin != nil {
			mainWin.Close()
		}
	})
	if err := <-errCh; err != nil {
		t.Fatalf("plat.Run error: %v", err)
	}
	if clientErr != nil {
		t.Fatalf("relations E2E subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	t.Log(childLog.String())
	uiaDrainPools(t)
	uiaAssertPoolsEmpty(t)
}

func runWin32UIARelationsClient(t *testing.T, raw string) {
	t.Helper()
	var fix relE2EFixture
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

	evLog := &relPropLog{}
	propH, err := newRelPropHandler(evLog)
	if err != nil {
		t.Fatal(err)
	}
	defer propH.release()
	propIDs := [...]int32{uiaPropLabeledBy, uiaPropDescribedBy, uiaPropFullDescription}
	if hr := client.auto.call(uiaVtblAutoAddPropNat, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(propH), uintptr(unsafe.Pointer(&propIDs[0])), uintptr(len(propIDs))); failed(hr) {
		t.Fatalf("AddPropertyChangedEventHandlerNativeArray hr=%#x", hr)
	}
	defer client.auto.call(uiaVtblAutoRemProp, uintptr(root), uintptr(propH))

	walkByID := func() (map[string]uiaNodeSnapshot, func()) {
		nodes, free := client.walkAll(root)
		byID := make(map[string]uiaNodeSnapshot, len(nodes))
		for _, n := range nodes {
			if id := getElemPropString(n.Elem, uiaPropAutomationID); id != "" {
				byID[id] = n
			}
		}
		return byID, free
	}

	dl := time.Now().Add(8 * time.Second)
	var byID map[string]uiaNodeSnapshot
	var release func()
	for {
		if release != nil {
			release()
		}
		byID, release = walkByID()
		if _, ok := byID["single"]; ok && byID["d2"].Elem != 0 {
			break
		}
		if time.Now().After(dl) {
			release()
			t.Fatalf("timed out waiting for initial relations tree")
		}
		time.Sleep(40 * time.Millisecond)
	}
	defer release()

	l1Info := describeUIAElement(byID["l1"].Elem)
	l2Info := describeUIAElement(byID["l2"].Elem)
	d1Info := describeUIAElement(byID["d1"].Elem)
	d2Info := describeUIAElement(byID["d2"].Elem)

	assertLabeledBy := func(el comObject, want *relElemInfo, label string) {
		t.Helper()
		v, ok := getElemPropVariant(el, uiaPropLabeledBy)
		if !ok {
			t.Fatalf("%s GetCurrentPropertyValue(30018) failed", label)
		}
		defer clearTestVariant(&v)
		t.Logf("%s prop 30018 vt=%#x", label, v.vt)
		got, decOK := decodeVariantElement(client, v)
		if !decOK {
			var isNS int32
			hrNS := client.auto.call(uiaVtblAutoCheckNotSupported, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&isNS)))
			runtime.KeepAlive(&v)
			t.Fatalf("%s prop 30018 decode failed (vt=%#x data=%#x hrCheckNS=%#x isNS=%d)", label, v.vt, v.data[0], hrNS, isNS)
		}
		if want == nil {
			if got != nil {
				t.Fatalf("%s prop 30018 = %+v, want VT_EMPTY", label, *got)
			}
			return
		}
		if got == nil || got.AutoID != want.AutoID || got.Name != want.Name || !slices.Equal(got.RuntimeID, want.RuntimeID) {
			t.Fatalf("%s prop 30018 = %+v, want %+v", label, got, *want)
		}
	}
	assertDescribedBy := func(el comObject, want []relElemInfo, label string) {
		t.Helper()
		v, ok := getElemPropVariant(el, uiaPropDescribedBy)
		if !ok {
			t.Fatalf("%s GetCurrentPropertyValue(30105) failed", label)
		}
		defer clearTestVariant(&v)
		t.Logf("%s prop 30105 vt=%#x", label, v.vt)
		got, decOK := decodeVariantElementArray(client, v)
		if !decOK {
			var isNS int32
			hrNS := client.auto.call(uiaVtblAutoCheckNotSupported, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&isNS)))
			runtime.KeepAlive(&v)
			t.Fatalf("%s prop 30105 decode failed (vt=%#x data=%#x hrCheckNS=%#x isNS=%d)", label, v.vt, v.data[0], hrNS, isNS)
		}
		if len(got) != len(want) {
			t.Fatalf("%s prop 30105 len=%d (%+v), want %d (%+v)", label, len(got), got, len(want), want)
		}
		for i := range want {
			if got[i].AutoID != want[i].AutoID || got[i].Name != want[i].Name || !slices.Equal(got[i].RuntimeID, want[i].RuntimeID) {
				t.Fatalf("%s prop 30105[%d] = %+v, want %+v", label, i, got[i], want[i])
			}
		}
	}

	// Phase 0 assertions.
	assertLabeledBy(byID["single"].Elem, &l1Info, "single[0]")
	assertDescribedBy(byID["single"].Elem, []relElemInfo{d1Info, d2Info}, "single[0]")
	assertLabeledBy(byID["multi"].Elem, &l1Info, "multi[0]")
	assertLabeledBy(byID["rejected"].Elem, nil, "rejected[0]")
	assertDescribedBy(byID["rejected"].Elem, nil, "rejected[0]")
	if got := getElemPropString(byID["rejected"].Elem, uiaPropName); got != "Label One" {
		t.Fatalf("rejected Name = %q, want Label One", got)
	}
	if got := getElemPropString(byID["rejected"].Elem, uiaPropFullDescription); got != "Keep Me" {
		t.Fatalf("rejected FullDescription = %q, want Keep Me", got)
	}

	stdin := bufio.NewReader(os.Stdin)
	step := func(tag string) {
		fmt.Printf("SYNC:%s\n", tag)
		if line, err := stdin.ReadString('\n'); err != nil || strings.TrimSpace(line) != "OK" {
			t.Fatalf("sync %s failed: line=%q err=%v", tag, line, err)
		}
	}
	waitProp := func(desc string, match func(relPropEvent) bool) {
		waitDL := time.Now().Add(6 * time.Second)
		for time.Now().Before(waitDL) {
			evLog.mu.Lock()
			ok := slices.ContainsFunc(evLog.events, match)
			evLog.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		evLog.mu.Lock()
		dump := fmt.Sprintf("%+v", evLog.events)
		evLog.mu.Unlock()
		t.Fatalf("timed out waiting for %s; events=%s", desc, dump)
	}

	// Phase 1: FullDescription (30159) event.
	step("PHASE1")
	waitProp("FullDescription(rejected)=Updated desc", func(ev relPropEvent) bool {
		return ev.AutoID == "rejected" && ev.PropID == uiaPropFullDescription && ev.BSTR == "Updated desc"
	})

	// Phase 2: LabeledBy (30018) replace and DescribedBy (30105) reorder events.
	evLog.mu.Lock()
	evLog.events = nil
	evLog.mu.Unlock()
	step("PHASE2")
	waitProp("LabeledBy(single)=l2", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropLabeledBy
	})
	waitProp("DescribedBy(single)=[d2,d1]", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropDescribedBy
	})
	waitProp("FullDescription(single)=Desc Two Desc One", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropFullDescription && ev.BSTR == "Desc Two Desc One"
	})
	assertLabeledBy(byID["single"].Elem, &l2Info, "single[2]")
	assertDescribedBy(byID["single"].Elem, []relElemInfo{d2Info, d1Info}, "single[2]")
	evLog.mu.Lock()
	sawPhase2L := false
	sawPhase2D := false
	for _, ev := range evLog.events {
		if ev.AutoID == "single" && (ev.PropID == uiaPropLabeledBy || ev.PropID == uiaPropDescribedBy) {
			t.Logf("phase2 event prop=%d vt=%#x decoded=%v elem=%+v elems=%+v", ev.PropID, ev.VT, ev.Decoded, ev.Elem, ev.Elems)
			if ev.VT != uiaVariantTypeUnknown || !ev.Decoded {
				t.Errorf("phase2 event prop=%d unexpected vt=%#x decoded=%v", ev.PropID, ev.VT, ev.Decoded)
				continue
			}
			if ev.PropID == uiaPropLabeledBy {
				if ev.Elem == nil || ev.Elem.AutoID != l2Info.AutoID || ev.Elem.Name != l2Info.Name || !slices.Equal(ev.Elem.RuntimeID, l2Info.RuntimeID) {
					t.Errorf("phase2 event 30018 elem=%+v, want %+v", ev.Elem, l2Info)
				} else {
					sawPhase2L = true
				}
			}
			if ev.PropID == uiaPropDescribedBy {
				want := []relElemInfo{d2Info, d1Info}
				if len(ev.Elems) != len(want) {
					t.Errorf("phase2 event 30105 elems=%+v, want %+v", ev.Elems, want)
				} else {
					match := true
					for i := range want {
						if ev.Elems[i].AutoID != want[i].AutoID || ev.Elems[i].Name != want[i].Name || !slices.Equal(ev.Elems[i].RuntimeID, want[i].RuntimeID) {
							t.Errorf("phase2 event 30105[%d]=%+v, want %+v", i, ev.Elems[i], want[i])
							match = false
						}
					}
					if match {
						sawPhase2D = true
					}
				}
			}
		}
	}
	evLog.mu.Unlock()
	if !sawPhase2L || !sawPhase2D {
		t.Fatalf("missing exact phase2 relation payloads: saw30018=%v saw30105=%v", sawPhase2L, sawPhase2D)
	}

	// Phase 3: clear LabeledBy, DescribedBy, and FullDescription.
	evLog.mu.Lock()
	evLog.events = nil
	evLog.mu.Unlock()
	step("PHASE3")
	waitProp("LabeledBy(single) clear", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropLabeledBy
	})
	waitProp("DescribedBy(single) clear", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropDescribedBy
	})
	waitProp("FullDescription(single) clear", func(ev relPropEvent) bool {
		return ev.AutoID == "single" && ev.PropID == uiaPropFullDescription && (ev.VT == uiaVariantTypeEmpty || (ev.VT == uiaVariantTypeBSTR && ev.BSTR == ""))
	})
	evLog.mu.Lock()
	for _, ev := range evLog.events {
		if ev.AutoID == "single" {
			t.Logf("phase3 event prop=%d vt=%#x decoded=%v bstr=%q elem=%+v elems=%+v", ev.PropID, ev.VT, ev.Decoded, ev.BSTR, ev.Elem, ev.Elems)
			if (ev.PropID == uiaPropLabeledBy || ev.PropID == uiaPropDescribedBy) && (!ev.Decoded || ev.Elem != nil || len(ev.Elems) != 0) {
				t.Errorf("phase3 clear event prop=%d unexpected payload: decoded=%v elem=%+v elems=%+v", ev.PropID, ev.Decoded, ev.Elem, ev.Elems)
			}
		}
	}
	evLog.mu.Unlock()
	assertLabeledBy(byID["single"].Elem, nil, "single[3]")
	assertDescribedBy(byID["single"].Elem, nil, "single[3]")
}

func TestWin32UIARelationsVariantAndLiveGuards(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	if unsafe.Sizeof(uiaNodeCOM{}) != 160 {
		t.Fatalf("uiaNodeCOM size = %d, want 160", unsafe.Sizeof(uiaNodeCOM{}))
	}

	p, w, stop := newUIATestWindow(t, platform.WindowOptions{Title: "RelGuards", Width: 300, Height: 200}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer func() {
		stop()
		uiaDrainPools(t)
	}()

	b := w.ax.adapter.(*uiaBridge)
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("triggerRealWMGetObject: %v", err)
	}
	b.SetRoot(buildRelE2ETree(0))
	b.Update()
	b.eventQueue = nil

	single := b.tree.nodes[uiaNodeKey{id: "single"}]
	l1 := b.tree.nodes[uiaNodeKey{id: "l1"}]
	d1 := b.tree.nodes[uiaNodeKey{id: "d1"}]
	d2 := b.tree.nodes[uiaNodeKey{id: "d2"}]
	if single == nil || l1 == nil || d1 == nil || d2 == nil {
		t.Fatal("missing expected relation nodes")
	}

	if hr := b.fillRelationPropertyVariant(single, uiaPropLabeledBy, nil); hr != uiaEPointer {
		t.Fatalf("nil out hr=%#x, want E_POINTER", hr)
	}

	var v uiaVariant
	if hr := b.fillRelationPropertyVariant(single, uiaPropLabeledBy, &v); failed(hr) || v.vt != uiaVariantTypeUnknown || v.data[0] == 0 {
		t.Fatalf("30018 fill = (hr=%#x, vt=%#x, data=%#x)", hr, v.vt, v.data[0])
	}
	uiaFreeVariant(&v)

	if hr := b.fillRelationPropertyVariant(single, uiaPropDescribedBy, &v); failed(hr) || v.vt != (uiaVariantTypeArray|uiaVariantTypeUnknown) || v.data[0] == 0 {
		t.Fatalf("30105 fill = (hr=%#x, vt=%#x, data=%#x)", hr, v.vt, v.data[0])
	}
	uiaFreeVariant(&v)

	// Simulate retired targets while leaving the caller record pointing at them:
	// fillRelationPropertyVariant must fail safe to VT_EMPTY with zero leak.
	l1.retired = true
	d1.retired = true
	d2.retired = true
	if hr := b.fillRelationPropertyVariant(single, uiaPropLabeledBy, &v); failed(hr) || v.vt != uiaVariantTypeEmpty {
		t.Fatalf("retired 30018 fill = (hr=%#x, vt=%#x), want S_OK/VT_EMPTY", hr, v.vt)
	}
	if hr := b.fillRelationPropertyVariant(single, uiaPropDescribedBy, &v); failed(hr) || v.vt != uiaVariantTypeEmpty {
		t.Fatalf("retired 30105 fill = (hr=%#x, vt=%#x), want S_OK/VT_EMPTY", hr, v.vt)
	}
	l1.retired = false
	d1.retired = false
	d2.retired = false

	// Closed bridge node handler returns UIA_E_ELEMENTNOTAVAILABLE.
	b.state = uiaBridgeClosed
	bn := &uiaBridgeNode{bridge: b, rec: single}
	if hr := bn.propertyValue(uiaPropLabeledBy, &v); hr != hrUIAElementNotAvailable {
		t.Fatalf("closed 30018 propertyValue hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	b.state = uiaBridgeActive

	// Close before HWND destruction and drain disconnects so real UiaDisconnectProvider
	// releases all COM shells cleanly with zero quarantine or pool leak.
	w.Close()
	if blocked := p.drainUIADisconnectQueue(); blocked {
		t.Fatal("drainUIADisconnectQueue unexpectedly blocked")
	}
	stop()
	uiaDrainPools(t)
}
