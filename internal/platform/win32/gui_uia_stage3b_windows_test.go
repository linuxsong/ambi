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
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	win32UIANativeStage3BClientEnv = "AMBI_WIN32_UIA_STAGE3B_CLIENT_FIXTURE"

	uiaPatternText2Client uintptr = 10024

	uiaVtblAutoCompareElems = 3

	uiaVtblTPFromPt     = 3
	uiaVtblTPFromChild  = 4
	uiaVtblTPSelection  = 5
	uiaVtblTPVisible    = 6
	uiaVtblTPDocRange   = 7
	uiaVtblTPSupSel     = 8
	uiaVtblTP2FromAnnot = 9
	uiaVtblTP2Caret     = 10
)

var (
	iidUIATextPattern2Client = windows.GUID{
		Data1: 0x506a921a, Data2: 0xfcc9, Data3: 0x409f,
		Data4: [8]byte{0xb2, 0x3b, 0x37, 0xeb, 0x74, 0x10, 0x68, 0x72},
	}
	iidUIATextRangeClient = windows.GUID{
		Data1: 0x5347ad7b, Data2: 0xc355, Data3: 0x46f8,
		Data4: [8]byte{0xaf, 0xf5, 0x90, 0x90, 0x33, 0x58, 0x2f, 0x63},
	}
)

type stage3BForwardRangeCOM struct {
	vtable uintptr
	refs   comRefCount
	inner  uintptr
}

var stage3BForwardRangeVtbl = sync.OnceValue(func() uintptr {
	notImpl := syscall.NewCallback(func() uintptr { return uintptr(uiaENotImpl) })
	qi := syscall.NewCallback(func(this, riid, out uintptr) uintptr {
		uiaClearPtr(out)
		if this == 0 || riid == 0 || out == 0 {
			return uintptr(uiaEPointer)
		}
		iid := *(*windows.GUID)(addrPointer(riid))
		if iid != iidIUnknown && iid != iidUIATextRangeClient {
			return uintptr(uiaENoInterface)
		}
		own := (*stage3BForwardRangeCOM)(addrPointer(this))
		if own.refs.addRef() == 0 {
			return uintptr(uiaENoInterface)
		}
		*(*uintptr)(addrPointer(out)) = this
		return 0
	})
	addRef := syscall.NewCallback(func(this uintptr) uintptr {
		if this == 0 {
			return 0
		}
		return uintptr((*stage3BForwardRangeCOM)(addrPointer(this)).refs.addRef())
	})
	release := syscall.NewCallback(func(this uintptr) uintptr {
		if this == 0 {
			return 0
		}
		own := (*stage3BForwardRangeCOM)(addrPointer(this))
		rem, freed := own.refs.release()
		if !freed {
			return uintptr(rem)
		}
		if own.inner != 0 {
			comObject(own.inner).release()
		}
		call(procCoTaskMemFree, this)
		return 0
	})
	var cbs [21]uintptr
	cbs[0], cbs[1], cbs[2] = qi, addRef, release
	for i := 3; i < len(cbs); i++ {
		cbs[i] = notImpl
	}
	ptr := uiaAllocZeroed(unsafe.Sizeof(cbs))
	if ptr != 0 {
		*(*[21]uintptr)(addrPointer(ptr)) = cbs
	}
	return ptr
})

func newStage3BForwardRangeCOM(inner comObject) comObject {
	vtbl := stage3BForwardRangeVtbl()
	ptr := uiaAllocZeroed(unsafe.Sizeof(stage3BForwardRangeCOM{}))
	if vtbl == 0 || ptr == 0 {
		return 0
	}
	if inner != 0 {
		inner.call(unknownAddRef)
	}
	own := (*stage3BForwardRangeCOM)(addrPointer(ptr))
	own.vtable = vtbl
	own.refs.init()
	own.inner = uintptr(inner)
	return comObject(ptr)
}

type stage3BFixture struct {
	HWND  uintptr `json:"hwnd"`
	HWND2 uintptr `json:"hwnd2"`
}

func stage3BFindByAutoID(walker, root comObject, id string) comObject {
	const maxDepth = 16
	var found comObject
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || found != 0 || depth > maxDepth {
			return
		}
		if getElemPropString(el, uiaPropAutomationID) == id {
			el.call(unknownAddRef)
			found = el
			return
		}
		var child comObject
		if failed(walker.call(uiaWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			visit(child, depth+1)
			var next comObject
			if failed(walker.call(uiaWalkerNextSibling, uintptr(child), uintptr(unsafe.Pointer(&next)))) {
				child.release()
				break
			}
			child.release()
			child = next
		}
	}
	visit(root, 0)
	return found
}

func stage3BClientRangeText(t *testing.T, r comObject) string {
	t.Helper()
	var bstr uintptr
	if hr := r.call(uiaProvRangeGetText, uintptr(uint32(0xFFFFFFFF)), uintptr(unsafe.Pointer(&bstr))); hr != 0 || bstr == 0 {
		t.Fatalf("client GetText hr=%#x bstr=%#x", hr, bstr)
	}
	defer call(procUiaSysFreeString, bstr)
	return readBSTR(bstr)
}

func makeStage3BHostTree(focusID, text string) *platform.AXNode {
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage3BE2E", W: 640, H: 480, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "ed", Role: "textfield", Label: "Editor", Value: text,
				Actions: []string{"set_value", "focus"}, Focused: focusID == "ed",
				X: 20, Y: 20, W: 220, H: 36, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "ed-child", Role: "statictext", Label: "Sub", X: 20, Y: 20, W: 30, H: 20, Checked: -1},
				},
			},
			{
				ID: "srch", Role: "searchbox", Label: "Search", Value: "Query",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "srch",
				X: 20, Y: 70, W: 220, H: 30, Checked: -1,
			},
			{
				ID: "cb-ed", Role: "combobox", Label: "EditCombo", Editable: true, Value: "Alpha",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "cb-ed",
				X: 20, Y: 110, W: 220, H: 30, Checked: -1,
			},
			{
				ID: "cb-ro", Role: "combobox", Label: "ReadOnlyCombo", Value: "Beta",
				X: 20, Y: 150, W: 220, H: 30, Checked: -1,
			},
			{
				ID: "pw", Role: "textfield", Label: "Password", Secure: true, Value: "hunter2",
				Actions: []string{"set_value", "focus"}, Focused: focusID == "pw",
				X: 20, Y: 190, W: 220, H: 30, Checked: -1,
			},
			{
				ID: "empty", Role: "textfield", Label: "Empty", Value: "",
				Actions: []string{"set_value"}, X: 20, Y: 230, W: 220, H: 30, Checked: -1,
			},
		},
	}
}

func makeStage3BHostHandler(text string) *stage3BTextHandler {
	h := newStage3BTextHandler()
	h.focusID = "ed"
	h.docText = text
	h.textByID["ed"] = platform.AccessibleText{
		ID: "ed", Text: text, Anchor: 0, Caret: 5,
		Lines: []platform.TextLine{makeStage3BPlainLine(text, 20, 20, float32(len(text)*10), 24)},
	}
	h.unfocusedByID["ed"] = platform.UnfocusedText{Text: text}
	h.unfocusedByID["srch"] = platform.UnfocusedText{Text: "Query"}
	h.unfocusedByID["cb-ed"] = platform.UnfocusedText{Text: "Alpha"}
	h.unfocusedByID["pw"] = platform.UnfocusedText{MaskedLength: 7}
	h.textByID["pw"] = platform.AccessibleText{
		ID: "pw", Text: "hunter2", Anchor: 1, Caret: 4,
		Lines: []platform.TextLine{makeStage3BPlainLine("hunter2", 20, 190, 70, 24)},
	}
	h.unfocusedByID["empty"] = platform.UnfocusedText{Text: ""}
	return h
}

func TestWin32UIANativeStage3BMTAE2E(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage3BClientEnv); raw != "" {
		runWin32UIANativeStage3BClient(t, raw)
		return
	}
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h := makeStage3BHostHandler("Hello World")
	p, w, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage3B MTA Host", Width: 640, Height: 480,
	}, h)
	installSkipDisconnectAllGuard(t, p)
	defer stop()
	w.hidden = false

	w2Raw, err := p.NewWindow(platform.WindowOptions{
		Title: "Stage3B MTA Host2", Width: 320, Height: 200, Hidden: true,
	}, makeStage3BHostHandler("Other"))
	if err != nil {
		t.Fatalf("NewWindow2: %v", err)
	}
	w2 := w2Raw.(*window)
	defer func() {
		if !w2.closed {
			w2.Close()
		}
		p.flushPendingDestroys()
	}()

	w.SetAccessibility(makeStage3BHostTree("ed", "Hello World"))
	w2.SetAccessibility(&platform.AXNode{
		ID: "win2", Role: "window", W: 320, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "ed2", Role: "textfield", Value: "Other", Actions: []string{"set_value"}, X: 10, Y: 10, W: 100, H: 24, Checked: -1},
		},
	})
	w.ime.focused = true
	w.syncAccessibilityFocus()
	w2.ime.focused = false

	fix, err := json.Marshal(stage3BFixture{HWND: w.hwnd, HWND2: w2.hwnd})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIANativeStage3BMTAE2E$")
	cmd.Env = append(os.Environ(), win32UIANativeStage3BClientEnv+"="+string(fix))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	waited := false
	defer func() {
		_ = stdin.Close()
		if !waited {
			_ = cmd.Wait()
		}
	}()

	lineCh := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lineCh <- sc.Text()
		}
		close(lineCh)
	}()

	var m msg
	for {
		for peekMessage(&m, 0, 0, 0, pmRemove) {
			call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
			call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
		}
		p.runPosted()
		p.flushAccessibility()
		select {
		case line, ok := <-lineCh:
			if !ok {
				waited = true
				if err := cmd.Wait(); err != nil {
					t.Fatalf("child exited with error: %v", err)
				}
				if !w2.closed {
					w2.Close()
				}
				if !w.closed {
					w.Close()
				}
				p.flushPendingDestroys()
				p.flushAccessibility()
				uiaDrainPools(t)
				stop()
				uiaAssertPoolsEmpty(t)
				return
			}
			switch {
			case line == "CMD:SWITCH_FOCUS_SRCH":
				h.focusID = "srch"
				w.SetAccessibility(makeStage3BHostTree("srch", "Hello World"))
				p.flushAccessibility()
				_, _ = io.WriteString(stdin, "OK\n")
			case line == "CMD:EDIT_TEXT":
				h.docText = "Hello Brave World"
				h.textByID["ed"] = platform.AccessibleText{
					ID: "ed", Text: "Hello Brave World", Anchor: 0, Caret: 11,
					Lines: []platform.TextLine{makeStage3BPlainLine("Hello Brave World", 20, 20, 170, 24)},
				}
				h.focusID = "ed"
				w.SetAccessibility(makeStage3BHostTree("ed", "Hello Brave World"))
				p.flushAccessibility()
				_, _ = io.WriteString(stdin, "OK\n")
			case line == "CMD:SEL_ONLY":
				h.textByID["ed"] = platform.AccessibleText{
					ID: "ed", Text: "Hello Brave World", Anchor: 6, Caret: 11,
					Lines: []platform.TextLine{makeStage3BPlainLine("Hello Brave World", 20, 20, 170, 24)},
				}
				if b, ok := w.ax.adapter.(*uiaBridge); ok {
					b.Invalidate()
				}
				p.flushAccessibility()
				_, _ = io.WriteString(stdin, "OK\n")
			case line == "CMD:CHECK_SELECT_CALL":
				if len(h.selectCalls) > 0 {
					_, _ = fmt.Fprintf(stdin, "OK:%d:%d\n", h.selectCalls[len(h.selectCalls)-1][0], h.selectCalls[len(h.selectCalls)-1][1])
				} else {
					_, _ = io.WriteString(stdin, "ERR:no_select\n")
				}
			case line == "CMD:GET_ORIGIN":
				var pt point
				call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&pt)))
				_, _ = fmt.Fprintf(stdin, "OK:%d:%d\n", pt.x, pt.y)
			case line == "CMD:SET_DPI_150":
				if b, ok := w.ax.adapter.(*uiaBridge); ok {
					b.SetScale(1.5)
				}
				_, _ = io.WriteString(stdin, "OK\n")
			case strings.HasPrefix(line, "CMD:"):
				_, _ = io.WriteString(stdin, "ERR:unknown_cmd\n")
			default:
				t.Logf("[child] %s", line)
			}
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func runWin32UIANativeStage3BClient(t *testing.T, raw string) {
	t.Helper()
	var fix stage3BFixture
	if err := json.Unmarshal([]byte(raw), &fix); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	client, err := newUIAClient()
	if err != nil {
		t.Fatalf("newUIAClient: %v", err)
	}
	defer client.close()

	root, err := client.elementFromHandle(fix.HWND)
	if err != nil {
		t.Fatalf("elementFromHandle(1): %v", err)
	}
	defer root.release()
	root2, err := client.elementFromHandle(fix.HWND2)
	if err != nil {
		t.Fatalf("elementFromHandle(2): %v", err)
	}
	defer root2.release()

	walker := stage2B2GetRawWalker(t, client)
	defer walker.release()

	sc := bufio.NewReader(os.Stdin)
	syncHost := func(cmd string) string {
		fmt.Println("CMD:" + cmd)
		reply, rerr := sc.ReadString('\n')
		if rerr != nil {
			t.Fatalf("syncHost(%s): %v", cmd, rerr)
		}
		return strings.TrimSpace(reply)
	}

	// Listen to TextChanged (20015) and TextSelectionChanged (20014).
	evLog := &stage2AEventLog{}
	autoH, err := newStage2AHandler(stage2AAutoVtbl(), evLog)
	if err != nil {
		t.Fatalf("newStage2AHandler: %v", err)
	}
	defer autoH.release()
	var registeredEvents []int32
	defer func() {
		for _, eid := range registeredEvents {
			client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(eid)), uintptr(root), uintptr(autoH))
		}
	}()
	for _, eid := range []int32{uiaEventIDTextChanged, uiaEventIDTextSelectionChanged} {
		if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(eid)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(autoH)); failed(hr) {
			t.Fatalf("AddAutomationEventHandler(%d) hr=%#x", eid, hr)
		}
		registeredEvents = append(registeredEvents, eid)
	}

	ed := stage3BFindByAutoID(walker, root, "ed")
	edChild := stage3BFindByAutoID(walker, root, "ed-child")
	srch := stage3BFindByAutoID(walker, root, "srch")
	cbEd := stage3BFindByAutoID(walker, root, "cb-ed")
	cbRO := stage3BFindByAutoID(walker, root, "cb-ro")
	pw := stage3BFindByAutoID(walker, root, "pw")
	emp := stage3BFindByAutoID(walker, root, "empty")
	ed2 := stage3BFindByAutoID(walker, root2, "ed2")
	foundElems := []struct {
		name string
		el   comObject
	}{
		{"ed", ed}, {"ed-child", edChild}, {"srch", srch}, {"cb-ed", cbEd},
		{"cb-ro", cbRO}, {"pw", pw}, {"empty", emp}, {"ed2", ed2},
	}
	defer func() {
		for _, item := range foundElems {
			if item.el != 0 {
				item.el.release()
			}
		}
	}()
	for _, item := range foundElems {
		if item.el == 0 {
			t.Fatalf("missing element %s", item.name)
		}
	}

	tpEd := uiaPattern(ed, uiaPatternText2Client, &iidUIATextPattern2Client)
	tpSrch := uiaPattern(srch, uiaPatternText2Client, &iidUIATextPattern2Client)
	tpCbEd := uiaPattern(cbEd, uiaPatternText2Client, &iidUIATextPattern2Client)
	tpPw := uiaPattern(pw, uiaPatternText2Client, &iidUIATextPattern2Client)
	tpEmp := uiaPattern(emp, uiaPatternText2Client, &iidUIATextPattern2Client)
	tpEd2 := uiaPattern(ed2, uiaPatternText2Client, &iidUIATextPattern2Client)
	if tpEd == 0 || tpSrch == 0 || tpCbEd == 0 || tpPw == 0 || tpEmp == 0 || tpEd2 == 0 {
		t.Fatal("expected IUIAutomationTextPattern2 on all text field elements")
	}
	defer tpEd.release()
	defer tpSrch.release()
	defer tpCbEd.release()
	defer tpPw.release()
	defer tpEmp.release()
	defer tpEd2.release()

	if uiaPattern(cbRO, uiaPatternText2Client, &iidUIATextPattern2Client) != 0 {
		t.Fatal("readonly combobox must not expose TextPattern2")
	}

	// Switch focus and verify same provider identity via CompareElements.
	syncHost("SWITCH_FOCUS_SRCH")
	edAfter := stage3BFindByAutoID(walker, root, "ed")
	if edAfter == 0 {
		t.Fatal("ed disappeared after focus switch")
	}
	defer edAfter.release()
	var sameElem int32
	if hr := client.auto.call(uiaVtblAutoCompareElems, uintptr(ed), uintptr(edAfter), uintptr(unsafe.Pointer(&sameElem))); failed(hr) || sameElem == 0 {
		t.Fatalf("CompareElements across focus switch hr=%#x same=%d", hr, sameElem)
	}

	// DocumentRange, GetText, SupportedTextSelection, RangeFromChild, RangeFromAnnotation.
	var docR, docR2, pwDoc uintptr
	if hr := tpEd.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR))); failed(hr) || docR == 0 {
		t.Fatalf("ed DocumentRange hr=%#x", hr)
	}
	defer comObject(docR).release()
	if hr := tpEd2.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR2))); failed(hr) || docR2 == 0 {
		t.Fatalf("ed2 DocumentRange hr=%#x", hr)
	}
	defer comObject(docR2).release()
	if hr := tpPw.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&pwDoc))); failed(hr) || pwDoc == 0 {
		t.Fatalf("pw DocumentRange hr=%#x", hr)
	}
	defer comObject(pwDoc).release()

	if got := stage3BClientRangeText(t, comObject(docR)); got != "Hello World" {
		t.Fatalf("ed DocumentRange = %q, want Hello World", got)
	}
	if got := stage3BClientRangeText(t, comObject(pwDoc)); got != strings.Repeat(uiaPasswordBullet, 7) {
		t.Fatalf("pw DocumentRange = %q, want 7 bullets", got)
	}

	// Password FindText: plaintext NULL, bullets match.
	bSecret := uiaAllocBSTR("hunter2")
	var pwMatch uintptr
	if hr := comObject(pwDoc).call(uiaProvRangeFindText, bSecret, 0, 0, uintptr(unsafe.Pointer(&pwMatch))); failed(hr) || pwMatch != 0 {
		call(procUiaSysFreeString, bSecret)
		t.Fatalf("pw FindText(plaintext) hr=%#x match=%#x", hr, pwMatch)
	}
	call(procUiaSysFreeString, bSecret)
	bBul := uiaAllocBSTR(uiaPasswordBullet + uiaPasswordBullet)
	if hr := comObject(pwDoc).call(uiaProvRangeFindText, bBul, 0, 0, uintptr(unsafe.Pointer(&pwMatch))); failed(hr) || pwMatch == 0 {
		call(procUiaSysFreeString, bBul)
		t.Fatalf("pw FindText(bullets) hr=%#x match=%#x", hr, pwMatch)
	}
	call(procUiaSysFreeString, bBul)
	comObject(pwMatch).release()

	var supSel int32
	if hr := tpEd.call(uiaVtblTPSupSel, uintptr(unsafe.Pointer(&supSel))); failed(hr) || supSel != uiaSupportedTextSelectionSingle {
		t.Fatalf("SupportedTextSelection hr=%#x val=%d", hr, supSel)
	}
	var annotR uintptr
	if hr := tpEd.call(uiaVtblTP2FromAnnot, uintptr(edChild), uintptr(unsafe.Pointer(&annotR))); hr != uiaENotImpl {
		t.Fatalf("RangeFromAnnotation hr=%#x, want E_NOTIMPL", hr)
	}
	var childR uintptr
	if hr := tpEd.call(uiaVtblTPFromChild, uintptr(edChild), uintptr(unsafe.Pointer(&childR))); failed(hr) || childR == 0 {
		t.Fatalf("RangeFromChild(ed-child) hr=%#x r=%#x", hr, childR)
	}
	comObject(childR).release()

	// MTA standard proxy Compare works cross-window (FALSE, S_OK).
	var sameCross int32 = 9
	if hr := comObject(docR).call(uiaProvRangeCompare, docR2, uintptr(unsafe.Pointer(&sameCross))); failed(hr) || sameCross != 0 {
		t.Fatalf("cross-window MTA Compare hr=%#x same=%d", hr, sameCross)
	}
	// Forwarding wrapper range (valid COM object with foreign vtable) must be rejected
	// rather than crashing or dereferencing a foreign layout. UIAutomationCore's client
	// wrapper returns E_FAIL when given a non-UIA IUIAutomationTextRange, while our
	// server's accept-only vtable guard returns E_INVALIDARG on direct COM calls.
	wrapR := newStage3BForwardRangeCOM(comObject(docR2))
	if wrapR == 0 {
		t.Fatal("newStage3BForwardRangeCOM failed")
	}
	defer wrapR.release()
	if hr := comObject(docR).call(uiaProvRangeCompare, uintptr(wrapR), uintptr(unsafe.Pointer(&sameCross))); hr != uiaEInvalidArg && hr != uiaEFail {
		t.Fatalf("foreign wrapper Compare hr=%#x, want E_INVALIDARG or E_FAIL", hr)
	} else {
		t.Logf("CUIAutomation8 Compare(foreign wrapper) hr=%#x", hr)
	}

	// RangeFromPoint (4 OOB directions + empty) never returns NULL.
	var ox, oy int32
	if _, err := fmt.Sscanf(syncHost("GET_ORIGIN"), "OK:%d:%d", &ox, &oy); err != nil {
		t.Fatalf("GET_ORIGIN: %v", err)
	}
	for _, pt := range [][2]int32{{ox - 50, oy - 50}, {ox + 500, oy + 500}, {ox + 20, oy - 50}, {ox + 20, oy + 400}} {
		var pr uintptr
		if hr := tpEd.call(uiaVtblTPFromPt, packScreenPoint(pt[0], pt[1]), uintptr(unsafe.Pointer(&pr))); failed(hr) || pr == 0 {
			t.Fatalf("RangeFromPoint(%v) hr=%#x r=%#x", pt, hr, pr)
		}
		comObject(pr).release()
	}
	var empR uintptr
	if hr := tpEmp.call(uiaVtblTPFromPt, packScreenPoint(ox+30, oy+240), uintptr(unsafe.Pointer(&empR))); failed(hr) || empR == 0 {
		t.Fatalf("empty RangeFromPoint hr=%#x r=%#x", hr, empR)
	}
	comObject(empR).release()

	// Edit text -> verify TextChanged(20015) arrives, snapshot baseline, then
	// paint-only selection change -> assert ONLY TextSelectionChanged(20014) is added.
	waitEvSince := func(startIdx int, want int32) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			evLog.mu.Lock()
			for _, ev := range evLog.autoEvents[startIdx:] {
				if ev.eventID == want && ev.autoID == "ed" {
					evLog.mu.Unlock()
					return
				}
			}
			evLog.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		evLog.mu.Lock()
		got := append([]stage2AAutoEv(nil), evLog.autoEvents[startIdx:]...)
		evLog.mu.Unlock()
		t.Fatalf("timed out waiting for event %d on ed; saw=%+v", want, got)
	}
	evLog.mu.Lock()
	beforeEdit := len(evLog.autoEvents)
	evLog.mu.Unlock()
	syncHost("EDIT_TEXT")
	if got := stage3BClientRangeText(t, comObject(docR)); got != "Hello Brave World" {
		t.Fatalf("remapped client docR GetText = %q, want Hello Brave World", got)
	}
	waitEvSince(beforeEdit, uiaEventIDTextChanged)
	waitEvSince(beforeEdit, uiaEventIDTextSelectionChanged)

	evLog.mu.Lock()
	selBaseline := len(evLog.autoEvents)
	evLog.mu.Unlock()
	syncHost("SEL_ONLY")
	waitEvSince(selBaseline, uiaEventIDTextSelectionChanged)
	time.Sleep(50 * time.Millisecond)
	evLog.mu.Lock()
	afterSel := append([]stage2AAutoEv(nil), evLog.autoEvents[selBaseline:]...)
	evLog.mu.Unlock()
	for _, ev := range afterSel {
		if ev.eventID == uiaEventIDTextChanged && ev.autoID == "ed" {
			t.Fatalf("paint-only SEL_ONLY emitted unexpected TextChanged(20015): %+v", afterSel)
		}
	}

	// DPI 150% bounding rect alignment (<= 1 px).
	syncHost("SET_DPI_150")
	var rectsSA uintptr
	if hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&rectsSA))); failed(hr) || rectsSA == 0 {
		t.Fatalf("GetBoundingRectangles(150%%) hr=%#x", hr)
	}
	rVals, ok := readR8SafeArray(rectsSA)
	if !ok || len(rVals) != 4 ||
		math.Abs(rVals[0]-(float64(ox)+30)) > 1 || math.Abs(rVals[1]-(float64(oy)+30)) > 1 ||
		math.Abs(rVals[2]-255) > 1 || math.Abs(rVals[3]-36) > 1 {
		t.Fatalf("150%% bounding rect = %v (ok=%v), want ~(%d,%d,255,36)", rVals, ok, ox+30, oy+30)
	}

	// Select via UIA3 proxy and verify SelectText fired on host.
	if hr := comObject(docR).call(uiaProvRangeSelect); failed(hr) {
		t.Fatalf("client Select hr=%#x", hr)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		reply := syncHost("CHECK_SELECT_CALL")
		if strings.HasPrefix(reply, "OK:") {
			if reply != "OK:0:17" {
				t.Fatalf("SelectText byte span = %q, want OK:0:17", reply)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for async SelectText on host")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Unsupported ops return UIA_E_INVALIDOPERATION.
	if hr := comObject(docR).call(uiaProvRangeAddToSel); hr != uiaEInvalidOperation {
		t.Fatalf("client AddToSelection hr=%#x, want 0x80131509", hr)
	}
	if hr := comObject(docR).call(uiaProvRangeRemoveFromSel); hr != uiaEInvalidOperation {
		t.Fatalf("client RemoveFromSelection hr=%#x, want 0x80131509", hr)
	}
	if hr := comObject(docR).call(uiaProvRangeScrollIntoView, 1); hr != uiaEInvalidOperation {
		t.Fatalf("client ScrollIntoView hr=%#x, want 0x80131509", hr)
	}
}

func TestWin32UIANativeStage3BLeakStress(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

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
	installSkipDisconnectAllGuard(t, p)

	runCycle := func(syncDestroy bool, i int) {
		h := makeStage3BHostHandler("Hello")
		wRaw, err := p.NewWindow(platform.WindowOptions{
			Title: fmt.Sprintf("Leak-%d", i), Width: 300, Height: 200, Hidden: true,
		}, h)
		if err != nil {
			t.Fatalf("NewWindow(%d): %v", i, err)
		}
		w := wRaw.(*window)
		w.SetAccessibility(makeStage3BHostTree("ed", "Hello"))
		if err := triggerRealWMGetObject(w.hwnd); err != nil {
			t.Fatalf("WM_GETOBJECT(%d): %v", i, err)
		}
		p.flushAccessibility()
		b := w.ax.adapter.(*uiaBridge)
		edBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "ed"}])
		if err != nil {
			t.Fatalf("ensureCOM(%d): %v", i, err)
		}
		uiaNodeAddRefBase(edBase)
		var docR, cloneR uintptr
		if hr := uiaSlotCOM(edBase, uiaSlotTextProvider2).call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&docR))); hr != 0 || docR == 0 {
			uiaNodeReleaseBase(edBase)
			t.Fatalf("DocumentRange(%d): hr=%#x", i, hr)
		}
		if hr := comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloneR))); hr != 0 || cloneR == 0 {
			uiaRangeReleaseBase(docR)
			uiaNodeReleaseBase(edBase)
			t.Fatalf("Clone(%d): hr=%#x", i, hr)
		}
		if syncDestroy {
			call(procDestroyWindow, w.hwnd)
		} else {
			w.Close()
			p.flushPendingDestroys()
		}
		p.flushAccessibility()
		// Stale range must immediately return ELEMENTNOTAVAILABLE.
		var out uintptr
		if hr := comObject(docR).call(uiaProvRangeGetText, uintptr(uint32(0xFFFFFFFF)), uintptr(unsafe.Pointer(&out))); hr != hrUIAElementNotAvailable {
			t.Fatalf("stale range after close(%d) hr=%#x, want ELEMENTNOTAVAILABLE", i, hr)
		}
		uiaRangeReleaseBase(cloneR)
		uiaRangeReleaseBase(docR)
		uiaNodeReleaseBase(edBase)
	}
	for i := range 100 {
		runCycle(true, i)
	}
	for i := range 100 {
		runCycle(false, 100+i)
	}
	uiaDrainPools(t)
	if q, quar := p.uia.disconnectQueue.len(), p.uia.disconnectQueue.quarantinedLen(); q != 0 || quar != 0 {
		t.Fatalf("disconnect queue not empty: q=%d quar=%d", q, quar)
	}
	p.shutdown()
	uiaAssertPoolsEmpty(t)
}
