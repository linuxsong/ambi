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
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	win32UIANativeStage2B1ClientEnv = "AMBI_WIN32_UIA_STAGE2B1_CLIENT_FIXTURE"

	uiaPatternSelection uintptr = 10001
	uiaPatternGrid      uintptr = 10006
	uiaPatternGridItem  uintptr = 10007
	uiaPatternWindow    uintptr = 10009
	uiaPatternTable     uintptr = 10012
	uiaPatternTableItem uintptr = 10013

	uiaElemArrGetLen  = 3
	uiaElemArrGetElem = 4

	uiaClientSelGetSel       = 3
	uiaClientSelCanMulti     = 4
	uiaClientSelIsRequired   = 5
	uiaClientGridGetItem     = 3
	uiaClientGridRowCount    = 4
	uiaClientGridColCount    = 5
	uiaClientGridItemGrid    = 3
	uiaClientGridItemRow     = 4
	uiaClientGridItemCol     = 5
	uiaClientGridItemRowSpan = 6
	uiaClientGridItemColSpan = 7
	uiaClientTableRowHdrs    = 3
	uiaClientTableColHdrs    = 4
	uiaClientTableMajor      = 5
	uiaClientTItemRowHdrs    = 3
	uiaClientTItemColHdrs    = 4
	uiaClientWinClose        = 3
	uiaClientWinWaitIdle     = 4
	uiaClientWinSetVis       = 5
	uiaClientWinCanMax       = 6
	uiaClientWinCanMin       = 7
	uiaClientWinIsModal      = 8
	uiaClientWinIsTopmost    = 9
	uiaClientWinVisState     = 10
	uiaClientWinInterState   = 11
)

var (
	iidUIASelectionPatternClient = windows.GUID{
		Data1: 0x5ed5202e, Data2: 0xb2ac, Data3: 0x47a6,
		Data4: [8]byte{0xb6, 0x38, 0x4b, 0x0b, 0xf1, 0x40, 0xd7, 0x8e},
	}
	iidUIAGridPatternClient = windows.GUID{
		Data1: 0x414c3cdc, Data2: 0x856b, Data3: 0x4f5b,
		Data4: [8]byte{0x85, 0x38, 0x31, 0x31, 0xc6, 0x30, 0x25, 0x50},
	}
	iidUIAGridItemPatternClient = windows.GUID{
		Data1: 0x78f8ef57, Data2: 0x66c3, Data3: 0x4e09,
		Data4: [8]byte{0xbd, 0x7c, 0xe7, 0x9b, 0x20, 0x04, 0x89, 0x4d},
	}
	iidUIATablePatternClient = windows.GUID{
		Data1: 0x620e691c, Data2: 0xea96, Data3: 0x4710,
		Data4: [8]byte{0xa8, 0x50, 0x75, 0x4b, 0x24, 0xce, 0x24, 0x17},
	}
	iidUIATableItemPatternClient = windows.GUID{
		Data1: 0x0b964eb3, Data2: 0xef2e, Data3: 0x4464,
		Data4: [8]byte{0x9c, 0x79, 0x61, 0xd6, 0x17, 0x37, 0xa2, 0x7e},
	}
	iidUIAWindowPatternClient = windows.GUID{
		Data1: 0x0faef453, Data2: 0x9208, Data3: 0x43ef,
		Data4: [8]byte{0xbb, 0xb2, 0x3b, 0x48, 0x51, 0x77, 0x86, 0x4f},
	}
)

type stage2B1Fixture struct {
	HWND uintptr `json:"hwnd"`
}

func buildStage2B1Tree() *platform.AXNode {
	rowCnt := 5
	colCnt := 2
	r0 := 0
	r1 := 1
	return &platform.AXNode{
		ID: "win", Role: "window", Label: "Stage2B1", X: 0, Y: 0, W: 640, H: 480, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Label: "Users", RowCount: &rowCnt, ColumnCount: &colCnt,
				X: 10, Y: 10, W: 300, H: 160, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "hdr-row", Role: "row", RowIndex: &r0, X: 10, Y: 10, W: 300, H: 24, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ch0", Role: "columnheader", Label: "Name", X: 10, Y: 10, W: 150, H: 24, Checked: -1},
							{ID: "ch1", Role: "columnheader", Label: "Role", X: 160, Y: 10, W: 150, H: 24, Checked: -1},
						},
					},
					{
						ID: "tlist", Role: "list", Multiselectable: true, X: 10, Y: 34, W: 300, H: 136, Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "r1", Role: "row", RowIndex: &r1, Selected: true, X: 10, Y: 34, W: 300, H: 24, Checked: -1,
								Children: []*platform.AXNode{
									{ID: "c10", Role: "cell", Label: "Alice", X: 10, Y: 34, W: 150, H: 24, Checked: -1},
									{
										ID: "c11", Role: "gridcell", Label: "Admin", GridView: true, X: 160, Y: 34, W: 150, H: 24, Checked: -1,
										Children: []*platform.AXNode{
											{
												ID: "sub-tbl", Role: "table", Label: "Nested", X: 160, Y: 34, W: 120, H: 20, Checked: -1,
												Children: []*platform.AXNode{
													{
														ID: "sub-r0", Role: "row", RowIndex: &r0, X: 160, Y: 34, W: 120, H: 20, Checked: -1,
														Children: []*platform.AXNode{
															{ID: "sub-c0", Role: "cell", Label: "Inner", X: 160, Y: 34, W: 60, H: 20, Checked: -1},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
					{
						ID: "tlist2", Role: "list", Label: "Side", X: 10, Y: 180, W: 100, H: 40, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "tlist2-row", Role: "row", Label: "SideRow", Actions: []string{"select"}, X: 10, Y: 180, W: 100, H: 20, Checked: -1},
						},
					},
				},
			},
			{ID: "empty-grid", Role: "grid", Label: "Empty", X: 320, Y: 10, W: 120, H: 80, Checked: -1},
			{
				ID: "lb", Role: "listbox", Label: "Items", X: 10, Y: 230, W: 150, H: 80, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "lb-opt1", Role: "option", Label: "One", Selected: true, X: 10, Y: 230, W: 150, H: 24, Checked: -1},
					{ID: "lb-opt2", Role: "option", Label: "Two", X: 10, Y: 254, W: 150, H: 24, Checked: -1},
				},
			},
			{
				ID: "tr", Role: "tree", Label: "Tree", X: 180, Y: 230, W: 150, H: 80, Checked: -1,
				Children: []*platform.AXNode{{ID: "ti", Role: "treeitem", Label: "Node", X: 180, Y: 230, W: 150, H: 24, Checked: -1}},
			},
			{
				ID: "tl", Role: "tablist", Label: "Tabs", X: 340, Y: 230, W: 150, H: 32, Checked: -1,
				Children: []*platform.AXNode{{ID: "tab", Role: "tab", Label: "Tab1", X: 340, Y: 230, W: 60, H: 32, Checked: -1}},
			},
			{
				ID: "rg", Role: "radiogroup", Label: "Choices", X: 10, Y: 320, W: 150, H: 40, Checked: -1,
				Children: []*platform.AXNode{{ID: "rad", Role: "radio", Label: "R1", Checked: 1, X: 10, Y: 320, W: 80, H: 24}},
			},
			{
				ID: "mn", Role: "menu", Label: "Menu", X: 180, Y: 320, W: 120, H: 40, Checked: -1,
				Children: []*platform.AXNode{{ID: "mr", Role: "menuitemradio", Label: "M1", Checked: 0, X: 180, Y: 320, W: 120, H: 24}},
			},
			{ID: "dlg", Role: "alertdialog", Label: "Popup", Modal: true, X: 200, Y: 100, W: 200, H: 100, Checked: -1},
		},
	}
}

func readElementArrayIDs(t *testing.T, arr uintptr) []string {
	t.Helper()
	if arr == 0 {
		t.Fatal("nil IUIAutomationElementArray")
	}
	obj := comObject(arr)
	defer obj.release()
	var n int32
	if hr := obj.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&n))); failed(hr) {
		t.Fatalf("get_Length hr=%#x", hr)
	}
	ids := make([]string, 0, n)
	for i := range n {
		var el uintptr
		if hr := obj.call(uiaElemArrGetElem, uintptr(uint32(i)), uintptr(unsafe.Pointer(&el))); failed(hr) || el == 0 {
			t.Fatalf("GetElement(%d) = (%#x, %#x)", i, hr, el)
		}
		ids = append(ids, getElemPropString(comObject(el), uiaPropAutomationID))
		comObject(el).release()
	}
	return ids
}

func TestWin32UIANativeStage2B1EndToEnd(t *testing.T) {
	if raw := os.Getenv(win32UIANativeStage2B1ClientEnv); raw != "" {
		runWin32UIANativeStage2B1Client(t, raw)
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
				Title: "Ambi Stage2B1 Host", Width: 640, Height: 480, Resizable: true, Hidden: true,
			}, &recorder{})
			if err != nil {
				errCh <- fmt.Errorf("NewWindow: %w", err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			mainWin.SetAccessibility(buildStage2B1Tree())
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

	rawFix, err := json.Marshal(stage2B1Fixture{HWND: hwnd})
	if err != nil {
		p.Quit()
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32UIANativeStage2B1EndToEnd$", "-test.v")
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), win32UIANativeStage2B1ClientEnv+"="+string(rawFix))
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
			done := make(chan struct{})
			p.Post(func() {
				switch tag {
				case "BLOCK_MODAL":
					mainWin.SetModalBlocked(true)
				case "UNBLOCK_MODAL":
					mainWin.SetModalBlocked(false)
				}
				close(done)
			})
			<-done
			_, _ = io.WriteString(stdin, "OK\n")
		}
	}
	_ = stdin.Close()
	clientErr := cmd.Wait()

	closed := make(chan struct{})
	p.Post(func() {
		if mainWin != nil && !mainWin.closed {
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
		t.Fatalf("stage 2B-1 MTA subprocess failed: %v\n%s", clientErr, childLog.String())
	}
	uiaDrainPools(t)
}

func runWin32UIANativeStage2B1Client(t *testing.T, raw string) {
	t.Helper()
	var fix stage2B1Fixture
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

	byID, freeByID := collectElementsByID(t, client, root)
	defer freeByID()
	mustElem := func(id string) comObject {
		el, ok := byID[id]
		if !ok {
			t.Fatalf("missing UIA element %q (found=%v)", id, slices.Collect(keysOfMap(byID)))
		}
		return el
	}

	syncHost := func(tag string) {
		fmt.Printf("SYNC:%s\n", tag)
		br := bufio.NewReader(os.Stdin)
		if _, err := br.ReadString('\n'); err != nil {
			t.Fatalf("sync %s failed: %v", tag, err)
		}
	}

	// 1. ISelectionProvider whitelist and empty/single/multi selections.
	for _, id := range []string{"tbl", "empty-grid", "lb", "tr", "tl", "sub-tbl", "tlist2"} {
		sel := uiaPattern(mustElem(id), uiaPatternSelection, &iidUIASelectionPatternClient)
		if sel == 0 {
			t.Fatalf("expected SelectionPattern on %q", id)
		}
		var req int32
		if hr := sel.call(uiaClientSelIsRequired, uintptr(unsafe.Pointer(&req))); failed(hr) || req != 0 {
			sel.release()
			t.Fatalf("%s IsSelectionRequired = (%#x, %d), want (0, 0)", id, hr, req)
		}
		var multi int32
		if hr := sel.call(uiaClientSelCanMulti, uintptr(unsafe.Pointer(&multi))); failed(hr) {
			sel.release()
			t.Fatalf("%s CanSelectMultiple hr=%#x", id, hr)
		}
		if wantMulti := int32(0); id == "tbl" {
			wantMulti = 1
			if multi != wantMulti {
				sel.release()
				t.Fatalf("tbl CanSelectMultiple = %d, want 1", multi)
			}
		} else if multi != wantMulti {
			sel.release()
			t.Fatalf("%s CanSelectMultiple = %d, want 0", id, multi)
		}
		var arr uintptr
		if hr := sel.call(uiaClientSelGetSel, uintptr(unsafe.Pointer(&arr))); failed(hr) {
			sel.release()
			t.Fatalf("%s GetCurrentSelection hr=%#x", id, hr)
		}
		ids := readElementArrayIDs(t, arr)
		sel.release()
		switch id {
		case "tbl":
			if !slices.Equal(ids, []string{"r1"}) {
				t.Fatalf("tbl selection = %v, want [r1]", ids)
			}
		case "lb":
			if !slices.Equal(ids, []string{"lb-opt1"}) {
				t.Fatalf("lb selection = %v, want [lb-opt1]", ids)
			}
		case "empty-grid":
			if len(ids) != 0 {
				t.Fatalf("empty-grid selection = %v, want []", ids)
			}
		}
	}
	for _, id := range []string{"rg", "mn", "dlg"} {
		if sel := uiaPattern(mustElem(id), uiaPatternSelection, &iidUIASelectionPatternClient); sel != 0 {
			sel.release()
			t.Fatalf("forbidden SelectionPattern exposed on %q", id)
		}
	}

	// 2. IGridProvider / ITableProvider / IGridItemProvider / ITableItemProvider.
	grid := uiaPattern(mustElem("tbl"), uiaPatternGrid, &iidUIAGridPatternClient)
	if grid == 0 {
		t.Fatal("missing GridPattern on tbl")
	}
	defer grid.release()
	var rc, cc int32
	if hr := grid.call(uiaClientGridRowCount, uintptr(unsafe.Pointer(&rc))); failed(hr) || rc != 5 {
		t.Fatalf("tbl RowCount = (%#x, %d), want (0, 5)", hr, rc)
	}
	if hr := grid.call(uiaClientGridColCount, uintptr(unsafe.Pointer(&cc))); failed(hr) || cc != 2 {
		t.Fatalf("tbl ColumnCount = (%#x, %d), want (0, 2)", hr, cc)
	}
	var itemPtr uintptr
	if hr := grid.call(uiaClientGridGetItem, 1, 0, uintptr(unsafe.Pointer(&itemPtr))); failed(hr) || itemPtr == 0 {
		t.Fatalf("GetItem(1,0) = (%#x, %#x)", hr, itemPtr)
	}
	itemID := getElemPropString(comObject(itemPtr), uiaPropAutomationID)
	comObject(itemPtr).release()
	if itemID != "c10" {
		t.Fatalf("GetItem(1,0) ID = %q, want c10", itemID)
	}
	if hr := grid.call(uiaClientGridGetItem, 99, 0, uintptr(unsafe.Pointer(&itemPtr))); hr != uiaEInvalidArg {
		t.Fatalf("GetItem(99,0) hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := grid.call(uiaClientGridGetItem, ^uintptr(0), 0, uintptr(unsafe.Pointer(&itemPtr))); hr != uiaEInvalidArg {
		t.Fatalf("GetItem(-1,0) hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := grid.call(uiaClientGridGetItem, 3, 0, uintptr(unsafe.Pointer(&itemPtr))); hr != hrUIAElementNotAvailable {
		t.Fatalf("GetItem(3,0) unrealized hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}

	tblPat := uiaPattern(mustElem("tbl"), uiaPatternTable, &iidUIATablePatternClient)
	if tblPat == 0 {
		t.Fatal("missing TablePattern on tbl")
	}
	defer tblPat.release()
	var major int32
	if hr := tblPat.call(uiaClientTableMajor, uintptr(unsafe.Pointer(&major))); failed(hr) || major != 0 {
		t.Fatalf("RowOrColumnMajor = (%#x, %d), want (0, 0)", hr, major)
	}
	var arr uintptr
	if hr := tblPat.call(uiaClientTableRowHdrs, uintptr(unsafe.Pointer(&arr))); failed(hr) {
		t.Fatalf("GetCurrentRowHeaders hr=%#x", hr)
	}
	if rids := readElementArrayIDs(t, arr); len(rids) != 0 {
		t.Fatalf("RowHeaders = %v, want []", rids)
	}
	if hr := tblPat.call(uiaClientTableColHdrs, uintptr(unsafe.Pointer(&arr))); failed(hr) {
		t.Fatalf("GetCurrentColumnHeaders hr=%#x", hr)
	}
	if cids := readElementArrayIDs(t, arr); !slices.Equal(cids, []string{"ch0", "ch1"}) {
		t.Fatalf("ColumnHeaders = %v, want [ch0 ch1]", cids)
	}

	assertGridItem := func(id, wantGrid string, wantR, wantC int32) {
		t.Helper()
		gi := uiaPattern(mustElem(id), uiaPatternGridItem, &iidUIAGridItemPatternClient)
		if gi == 0 {
			t.Fatalf("missing GridItemPattern on %q", id)
		}
		defer gi.release()
		var r, c, rs, cs int32
		var cg uintptr
		if hr := gi.call(uiaClientGridItemRow, uintptr(unsafe.Pointer(&r))); failed(hr) || r != wantR {
			t.Fatalf("%s Row = (%#x, %d), want %d", id, hr, r, wantR)
		}
		if hr := gi.call(uiaClientGridItemCol, uintptr(unsafe.Pointer(&c))); failed(hr) || c != wantC {
			t.Fatalf("%s Col = (%#x, %d), want %d", id, hr, c, wantC)
		}
		if hr := gi.call(uiaClientGridItemRowSpan, uintptr(unsafe.Pointer(&rs))); failed(hr) || rs != 1 {
			t.Fatalf("%s RowSpan = (%#x, %d), want 1", id, hr, rs)
		}
		if hr := gi.call(uiaClientGridItemColSpan, uintptr(unsafe.Pointer(&cs))); failed(hr) || cs != 1 {
			t.Fatalf("%s ColSpan = (%#x, %d), want 1", id, hr, cs)
		}
		if hr := gi.call(uiaClientGridItemGrid, uintptr(unsafe.Pointer(&cg))); failed(hr) || cg == 0 {
			t.Fatalf("%s ContainingGrid = (%#x, %#x)", id, hr, cg)
		}
		cgID := getElemPropString(comObject(cg), uiaPropAutomationID)
		comObject(cg).release()
		if cgID != wantGrid {
			t.Fatalf("%s ContainingGrid = %q, want %q", id, cgID, wantGrid)
		}
	}
	assertGridItem("c10", "tbl", 1, 0)
	assertGridItem("c11", "tbl", 1, 1)
	assertGridItem("sub-c0", "sub-tbl", 0, 0)

	ti := uiaPattern(mustElem("c10"), uiaPatternTableItem, &iidUIATableItemPatternClient)
	if ti == 0 {
		t.Fatal("missing TableItemPattern on c10")
	}
	defer ti.release()
	if hr := ti.call(uiaClientTItemRowHdrs, uintptr(unsafe.Pointer(&arr))); failed(hr) {
		t.Fatalf("c10 RowHeaderItems hr=%#x", hr)
	}
	if ids := readElementArrayIDs(t, arr); len(ids) != 0 {
		t.Fatalf("c10 RowHeaderItems = %v, want []", ids)
	}
	if hr := ti.call(uiaClientTItemColHdrs, uintptr(unsafe.Pointer(&arr))); failed(hr) {
		t.Fatalf("c10 ColumnHeaderItems hr=%#x", hr)
	}
	if ids := readElementArrayIDs(t, arr); !slices.Equal(ids, []string{"ch0"}) {
		t.Fatalf("c10 ColumnHeaderItems = %v, want [ch0]", ids)
	}
	hdrTI := uiaPattern(mustElem("ch0"), uiaPatternTableItem, &iidUIATableItemPatternClient)
	if hdrTI == 0 {
		t.Fatal("missing TableItemPattern on ch0")
	}
	defer hdrTI.release()
	if hr := hdrTI.call(uiaClientTItemColHdrs, uintptr(unsafe.Pointer(&arr))); failed(hr) {
		t.Fatalf("ch0 ColumnHeaderItems hr=%#x", hr)
	}
	if ids := readElementArrayIDs(t, arr); len(ids) != 0 {
		t.Fatalf("header cell ColumnHeaderItems = %v, want []", ids)
	}

	// 3. IWindowProvider: root only (dialog excluded), getters, WaitForInputIdle, modal gating.
	if wp := uiaPattern(mustElem("dlg"), uiaPatternWindow, &iidUIAWindowPatternClient); wp != 0 {
		wp.release()
		t.Fatal("non-root dialog unexpectedly exposed WindowPattern")
	}
	winPat := uiaPattern(root, uiaPatternWindow, &iidUIAWindowPatternClient)
	if winPat == 0 {
		t.Fatal("missing WindowPattern on root")
	}
	defer winPat.release()
	var bVal, vState, iState int32
	if hr := winPat.call(uiaClientWinCanMax, uintptr(unsafe.Pointer(&bVal))); failed(hr) || bVal == 0 {
		t.Fatalf("CanMaximize = (%#x, %d), want (0, 1)", hr, bVal)
	}
	if hr := winPat.call(uiaClientWinCanMin, uintptr(unsafe.Pointer(&bVal))); failed(hr) || bVal == 0 {
		t.Fatalf("CanMinimize = (%#x, %d), want (0, 1)", hr, bVal)
	}
	if hr := winPat.call(uiaClientWinIsModal, uintptr(unsafe.Pointer(&bVal))); failed(hr) || bVal != 0 {
		t.Fatalf("IsModal = (%#x, %d), want (0, 0)", hr, bVal)
	}
	if hr := winPat.call(uiaClientWinIsTopmost, uintptr(unsafe.Pointer(&bVal))); failed(hr) || bVal != 0 {
		t.Fatalf("IsTopmost = (%#x, %d), want (0, 0)", hr, bVal)
	}
	if hr := winPat.call(uiaClientWinVisState, uintptr(unsafe.Pointer(&vState))); failed(hr) || vState != 0 {
		t.Fatalf("VisualState = (%#x, %d), want (0, 0)", hr, vState)
	}
	if hr := winPat.call(uiaClientWinInterState, uintptr(unsafe.Pointer(&iState))); failed(hr) || iState != 2 {
		t.Fatalf("InteractionState = (%#x, %d), want (0, 2)", hr, iState)
	}
	if hr := winPat.call(uiaClientWinWaitIdle, ^uintptr(0), uintptr(unsafe.Pointer(&bVal))); hr != uiaEInvalidArg {
		t.Fatalf("WaitForInputIdle(-1) hr=%#x, want E_INVALIDARG", hr)
	}
	if hr := winPat.call(uiaClientWinWaitIdle, 50, uintptr(unsafe.Pointer(&bVal))); failed(hr) || bVal == 0 {
		t.Fatalf("WaitForInputIdle(50) = (%#x, %d), want (0, 1)", hr, bVal)
	}
	if hr := winPat.call(uiaClientWinSetVis, 99); hr != uiaEInvalidArg {
		t.Logf("Client SetWindowVisualState(99) returned hr=%#x (UIAutomationCore proxy behavior; provider checked directly)", hr)
		if hr == 0 {
			t.Fatalf("SetWindowVisualState(99) unexpectedly succeeded")
		}
	}
	if hr := winPat.call(uiaClientWinSetVis, 0); hr != 0 {
		t.Fatalf("SetWindowVisualState(0) idempotent hr=%#x, want 0", hr)
	}
	syncHost("BLOCK_MODAL")
	if hr := winPat.call(uiaClientWinInterState, uintptr(unsafe.Pointer(&iState))); failed(hr) || iState != 3 {
		t.Fatalf("blocked InteractionState = (%#x, %d), want (0, 3)", hr, iState)
	}
	if hr := winPat.call(uiaClientWinSetVis, 1); hr != uiaEInvalidOperation {
		t.Fatalf("blocked SetWindowVisualState hr=%#x, want INVALIDOPERATION", hr)
	}
	if hr := winPat.call(uiaClientWinClose); hr != uiaEInvalidOperation {
		t.Fatalf("blocked Close hr=%#x, want INVALIDOPERATION", hr)
	}
	syncHost("UNBLOCK_MODAL")
	if hr := winPat.call(uiaClientWinInterState, uintptr(unsafe.Pointer(&iState))); failed(hr) || iState != 2 {
		t.Fatalf("unblocked InteractionState = (%#x, %d), want (0, 2)", hr, iState)
	}
	if hr := winPat.call(uiaClientWinClose); hr != 0 {
		t.Fatalf("Close hr=%#x, want 0", hr)
	}
}

func collectElementsByID(t *testing.T, client *uiaClient, root comObject) (map[string]comObject, func()) {
	t.Helper()
	wantIDs := []string{
		"tbl", "ch0", "ch1", "r1", "c10", "c11", "sub-tbl", "sub-c0",
		"tlist2", "empty-grid", "lb", "lb-opt1", "tr", "tl", "rg", "mn", "dlg",
	}
	dl := time.Now().Add(8 * time.Second)
	for {
		nodes, free := client.walkAll(root)
		out := make(map[string]comObject, len(nodes))
		for _, n := range nodes {
			if id := getElemPropString(n.Elem, uiaPropAutomationID); id != "" {
				if _, exists := out[id]; !exists {
					out[id] = n.Elem
				}
			}
		}
		allPresent := true
		for _, id := range wantIDs {
			if _, ok := out[id]; !ok {
				allPresent = false
				break
			}
		}
		if allPresent {
			return out, free
		}
		free()
		if time.Now().After(dl) {
			t.Fatalf("timed out waiting for stage2B-1 nodes; saw=%v", slices.Collect(keysOfMap(out)))
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func keysOfMap[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func TestWin32UIANativeStage2B1EdgesAndRegressions(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	p, anc, stop := newUIATestWindow(t, platform.WindowOptions{
		Title: "Stage2B1 Ancestor", Width: 400, Height: 300, Resizable: true, Hidden: true,
	}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	// Activate ancestor UIA bridge via WM_GETOBJECT(-25).
	anc.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "above", Role: "button", X: 20, Y: -20, W: 60, H: 15, Checked: -1},
			{ID: "straddle", Role: "button", X: 100, Y: -20, W: 40, H: 40, Checked: -1},
			{
				ID: "wrap", Role: "group", Label: "Wrap", X: 0, Y: 0, W: 0, H: 0, Checked: -1,
				Children: []*platform.AXNode{{ID: "pop", Role: "button", X: 50, Y: 60, W: 80, H: 40, Checked: -1}},
			},
			{
				ID: "sc", Role: "scrollarea", X: 200, Y: 20, W: 100, H: 80, ShiftY: -100, Scroller: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "sc-vis", Role: "button", X: 210, Y: 130, W: 60, H: 30, Checked: -1},
					{ID: "sc-hid", Role: "button", X: 210, Y: 20, W: 60, H: 30, Checked: -1},
				},
			},
		},
	})
	if err := triggerRealWMGetObject(anc.hwnd); err != nil {
		t.Fatalf("triggerRealWMGetObject: %v", err)
	}
	b := anc.ax.adapter.(*uiaBridge)
	if b.state != uiaBridgeActive || !b.winState.synced || b.winState.dirty {
		t.Fatalf("WM_GETOBJECT promotion did not lock winState baseline: state=%v ws=%+v", b.state, b.winState)
	}
	if b.tree.rootPatternMask != uiaNodeRootMask|(1<<uiaSlotWindow) {
		t.Fatalf("regular window missing uiaSlotWindow: %#x", b.tree.rootPatternMask)
	}

	// Regression #3 + P2-1/P2-2 + DPI round-trip (100% / 150% / 200%).
	var origin point
	if call(procClientToScreen, anc.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
		t.Fatal("ClientToScreen failed")
	}
	rootBase, err := b.ensureCOM(b.tree.root)
	if err != nil {
		t.Fatal(err)
	}
	anc.hidden = false
	froot := comObject(rootBase + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0)))
	for _, scale := range []float64{1.0, 1.5, 2.0} {
		// Set scale after flush because flush syncs scale back to w.scale().
		// Client bounds are in logical space so moving/scaling does not rebuild.
		b.SetScale(scale)
		popNode := &uiaBridgeNode{bridge: b, rec: b.tree.nodes[uiaNodeKey{id: "pop"}]}
		var br uiaRect
		if hr := popNode.boundingRect(&br); hr != 0 {
			t.Fatalf("boundingRect(scale=%v) hr=%#x", scale, hr)
		}
		var hitPtr uintptr
		sx := br.left + br.width/2
		sy := br.top + br.height/2
		if hr := uiaHandleElemFromPointBits(uintptr(froot), uintptr(math.Float64bits(sx)), uintptr(math.Float64bits(sy)), uintptr(unsafe.Pointer(&hitPtr))); hr != 0 || hitPtr == 0 {
			t.Fatalf("ElemFromPoint(scale=%v) = (%#x, %#x)", scale, hr, hitPtr)
		}
		_, h, _ := uiaLookupLiveNode(uiaNodeBase(hitPtr, uiaSlotFragment))
		hitRec := h.(*uiaBridgeNode)
		comObject(hitPtr).release()
		if hitRec.rec.key.id != "pop" {
			t.Fatalf("ElemFromPoint(scale=%v) hit %q, want pop", scale, hitRec.rec.key.id)
		}
		// Offscreen node (y=-20,h=15) and straddling node above client (y=-10) must miss.
		for _, ly := range []float64{-12, -10} {
			var missPtr uintptr
			tx := float64(origin.x) + 115*scale
			ty := float64(origin.y) + ly*scale
			if hr := uiaHandleElemFromPointBits(uintptr(froot), uintptr(math.Float64bits(tx)), uintptr(math.Float64bits(ty)), uintptr(unsafe.Pointer(&missPtr))); hr != 0 || missPtr != 0 {
				t.Fatalf("outside-client ElemFromPoint(scale=%v, ly=%v) = (%#x, %#x), want (0, 0)", scale, ly, hr, missPtr)
			}
		}
	}
	b.SetScale(1.0)
	// P2-1: hidden / minimized / hwnd==0 fail closed on elementProviderFromPoint & boundingRect.
	rootBN := &uiaBridgeNode{bridge: b, rec: b.tree.root}
	var outPtr uintptr
	var br uiaRect
	anc.hidden = true
	if hr := rootBN.elementProviderFromPoint(rootBase, float64(origin.x)+50, float64(origin.y)+50, &outPtr); hr != 0 || outPtr != 0 {
		t.Fatalf("hidden elementProviderFromPoint = (%#x, %#x)", hr, outPtr)
	}
	if hr := rootBN.boundingRect(&br); hr != 0 || br != (uiaRect{}) {
		t.Fatalf("hidden boundingRect = (%#x, %+v)", hr, br)
	}
	anc.hidden = false
	anc.minimized = true
	if hr := rootBN.elementProviderFromPoint(rootBase, float64(origin.x)+50, float64(origin.y)+50, &outPtr); hr != 0 || outPtr != 0 {
		t.Fatalf("minimized elementProviderFromPoint = (%#x, %#x)", hr, outPtr)
	}
	if hr := rootBN.boundingRect(&br); hr != 0 || br != (uiaRect{}) {
		t.Fatalf("minimized boundingRect = (%#x, %+v)", hr, br)
	}
	anc.minimized = false
	savedHWND := anc.hwnd
	anc.hwnd = 0
	if hr := rootBN.elementProviderFromPoint(rootBase, 50, 50, &outPtr); hr != 0 || outPtr != 0 {
		t.Fatalf("hwnd=0 elementProviderFromPoint = (%#x, %#x)", hr, outPtr)
	}
	if hr := rootBN.boundingRect(&br); hr != 0 || br != (uiaRect{}) {
		t.Fatalf("hwnd=0 boundingRect = (%#x, %+v)", hr, br)
	}
	anc.hwnd = savedHWND

	// Regression #2: math.MaxInt RowCount/ColumnCount/ColumnIndex saturate cleanly without OOM.
	maxInt := math.MaxInt
	r0 := 0
	anc.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", W: 400, H: 300, Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "huge-tbl", Role: "table", RowCount: &maxInt, ColumnCount: &maxInt, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "hr", Role: "row", RowIndex: &r0, Checked: -1, Children: []*platform.AXNode{
						{ID: "hc", Role: "cell", ColumnIndex: &maxInt, Checked: -1},
					}},
				},
			},
		},
	})
	p.axFlushPosted = false
	p.flushAccessibility()
	hugeRec := b.tree.nodes[uiaNodeKey{id: "huge-tbl"}]
	if hugeRec == nil || hugeRec.table == nil || hugeRec.table.rowCount != math.MaxInt32 || hugeRec.table.colCount != math.MaxInt32 {
		t.Fatalf("huge table counts not clamped: %+v", hugeRec)
	}
	if b.tree.nodes[uiaNodeKey{id: "hc"}].gridItem != nil {
		t.Fatal("math.MaxInt column cell unexpectedly gained gridItem")
	}

	// Regression #1: closing child window that owned a native file dialog restores ancestor from 3 to 2.
	childRaw, err := p.NewWindow(platform.WindowOptions{
		Title: "Stage2B1 Child", Width: 200, Height: 120, Parent: anc, Hidden: true,
	}, &recorder{})
	if err != nil {
		t.Fatal(err)
	}
	child := childRaw.(*window)
	var fakeDlgVtbl [24]uintptr
	fakeDlgVtbl[unknownQueryInterface] = syscall.NewCallback(func(_, _, out uintptr) uintptr {
		uiaClearPtr(out)
		return uintptr(uiaENoInterface)
	})
	fakeDlgVtbl[fileDialogClose] = syscall.NewCallback(func(_, _ uintptr) uintptr {
		return 0
	})
	fakeDlgObj := &fakeDlgVtbl[0]
	defer runtime.KeepAlive(&fakeDlgVtbl)
	p.dialog = comObject(uintptr(unsafe.Pointer(&fakeDlgObj)))
	p.dialogOwner = child.hwnd
	p.syncAccessibilityWindowStates()
	var inter int32
	if hr := rootBN.windowGetInteractionState(&inter); hr != 0 || inter != uiaWindowInteractionBlockedByModal {
		t.Fatalf("ancestor interaction while child owns dialog = (%#x, %d), want (0, 3)", hr, inter)
	}
	p.axFlushPosted = false
	p.flushAccessibility()
	// Simulate child closing during nested modal loop (detaches parent link).
	child.Close()
	p.dialog = 0
	p.dialogOwner = 0
	p.syncAccessibilityWindowStates()
	if hr := rootBN.windowGetInteractionState(&inter); hr != 0 || inter != uiaWindowInteractionReady {
		t.Fatalf("ancestor interaction after dialog cleared = (%#x, %d), want (0, 2)", hr, inter)
	}
	if !b.winState.dirty {
		t.Fatal("expected winState.dirty after dialog cleared on ancestor")
	}
	p.axFlushPosted = false
	p.flushAccessibility()

	// SAFEARRAY(VT_UNKNOWN) empty short-circuit and element-2 failure/panic rollback.
	emptySA, hr := uiaAllocNodeSimpleSafeArray(nil, uiaNodeAddRefBase)
	if failed(hr) || emptySA == 0 {
		t.Fatalf("empty SAFEARRAY = (%#x, %#x)", hr, emptySA)
	}
	call(procUiaSafeArrayDestroy, emptySA)

	baseBefore := uiaNodePool.activeCount()
	n0, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{runtimeID: 101})
	if err != nil {
		t.Fatal(err)
	}
	n1, err := newUIANodeCOM(uiaNodeChildMask, &uiaRetiredNode{runtimeID: 102})
	if err != nil {
		uiaNodeReleaseBase(n0)
		t.Fatal(err)
	}
	calls := 0
	if _, hr := uiaAllocNodeSimpleSafeArray([]uintptr{n0, n1}, func(base uintptr) uint32 {
		calls++
		if calls == 2 {
			return 0
		}
		return uiaNodeAddRefBase(base)
	}); hr != hrUIAElementNotAvailable {
		t.Fatalf("2nd-item addRef fail hr=%#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if r0 := (*uiaNodeCOM)(addrPointer(n0)).refs.load(); r0 != 1 {
		t.Fatalf("n0 refs after rollback = %d, want 1", r0)
	}
	calls = 0
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_, _ = uiaAllocNodeSimpleSafeArray([]uintptr{n0, n1}, func(base uintptr) uint32 {
			calls++
			if calls == 2 {
				panic("injected safearray fault")
			}
			return uiaNodeAddRefBase(base)
		})
	}()
	if !panicked {
		t.Fatal("expected injected panic")
	}
	if r0 := (*uiaNodeCOM)(addrPointer(n0)).refs.load(); r0 != 1 {
		t.Fatalf("n0 refs after panic rollback = %d, want 1", r0)
	}
	uiaNodeReleaseBase(n0)
	uiaNodeReleaseBase(n1)
	if got := uiaNodePool.activeCount(); got != baseBefore {
		t.Fatalf("activeCount leaked after SAFEARRAY rollback: got %d, want %d", got, baseBefore)
	}

	// Tray panel window must never expose uiaSlotWindow.
	panelWin := &window{panel: &trayPanel{}, p: p}
	pb := newUIABridge(panelWin)
	if pb.tree.rootPatternMask != uiaNodeRootMask {
		t.Fatalf("tray panel rootPatternMask = %#x, want %#x", pb.tree.rootPatternMask, uiaNodeRootMask)
	}

	// Verify accessibilityScaleChanged immediately syncs uiaBridge.scale.
	b.SetScale(1.75)
	anc.accessibilityScaleChanged()
	if b.scale != float64(anc.scale()) {
		t.Fatalf("accessibilityScaleChanged did not sync scale: got %v, want %v", b.scale, float64(anc.scale()))
	}

	// Direct provider slot check: invalid WindowVisualState returns E_INVALIDARG.
	if hr := comObject(rootBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(3, 99); hr != uiaEInvalidArg {
		t.Fatalf("provider Window.SetVisualState(99) hr=%#x, want E_INVALIDARG", hr)
	}
	// Verify SetVisualState hidden rejection and queued cancel on modalBlocked.
	anc.hidden = true
	if hr := rootBN.windowSetVisualState(uiaWindowVisualMaximized); hr != uiaEInvalidOperation {
		t.Fatalf("hidden SetVisualState hr=%#x, want INVALIDOPERATION", hr)
	}
	anc.hidden = false
	if hr := rootBN.windowSetVisualState(uiaWindowVisualMaximized); hr != 0 {
		t.Fatalf("valid SetVisualState hr=%#x, want 0", hr)
	}
	anc.SetModalBlocked(true)
	p.runPosted()
	if call(procIsZoomed, anc.hwnd) != 0 {
		t.Fatal("applyWindowVisualState ignored modalBlocked set before dequeue")
	}
	anc.SetModalBlocked(false)

	// Verify SetRoot(nil) preserves rootPatternMask on regular windows.
	anc.SetAccessibility(nil)
	p.axFlushPosted = false
	p.flushAccessibility()
	if b.tree.root.patternMask != uiaNodeRootMask|(1<<uiaSlotWindow) {
		t.Fatalf("SetRoot(nil) lost rootPatternMask: %#x", b.tree.root.patternMask)
	}

	// Verify Placeholder -> Active promotion via Update() locks winState baseline.
	pbTmp := newUIABridge(anc)
	pbTmp.state = uiaBridgePlaceholder
	pbTmp.SetRoot(&platform.AXNode{ID: "win", Role: "window", W: 400, H: 300, Checked: -1})
	pbTmp.Update()
	if pbTmp.state != uiaBridgeActive || !pbTmp.winState.synced || pbTmp.winState.dirty || pbTmp.hasEvents() {
		t.Fatalf("Update promotion did not lock baseline cleanly: state=%v ws=%+v evs=%d", pbTmp.state, pbTmp.winState, len(pbTmp.eventQueue))
	}
	pbTmp.Close()

	// WaitForInputIdle respects inFrame flag.
	anc.inFrame = true
	var idle int32
	if hr := rootBN.windowWaitForInputIdle(10, &idle); hr != 0 || idle != 0 {
		t.Fatalf("WaitForInputIdle(inFrame=true) = (%#x, %d), want (0, 0)", hr, idle)
	}
	anc.inFrame = false
	if hr := rootBN.windowWaitForInputIdle(10, &idle); hr != 0 || idle != 1 {
		t.Fatalf("WaitForInputIdle(inFrame=false) = (%#x, %d), want (0, 1)", hr, idle)
	}
	anc.hidden = true

	// Retired node rejects all 25 new methods with UIA_E_ELEMENTNOTAVAILABLE,
	// and null out pointers return E_POINTER.
	rtMask := uiaNodeChildMask | (1 << uiaSlotSelection) | (1 << uiaSlotGrid) |
		(1 << uiaSlotGridItem) | (1 << uiaSlotTable) | (1 << uiaSlotTableItem) | (1 << uiaSlotWindow)
	rtBase, err := newUIANodeCOM(rtMask, &uiaRetiredNode{providerOpts: uiaProviderOptionsStandard, runtimeID: 200})
	if err != nil {
		t.Fatal(err)
	}
	var i32 int32
	var ptr uintptr
	for _, tc := range []struct {
		name string
		hr   uint32
	}{
		{"Sel.GetSelection", comObject(rtBase+uintptr(uiaSlotSelection)*unsafe.Sizeof(uintptr(0))).call(3, uintptr(unsafe.Pointer(&ptr)))},
		{"Sel.CanMulti", comObject(rtBase+uintptr(uiaSlotSelection)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&i32)))},
		{"Sel.IsReq", comObject(rtBase+uintptr(uiaSlotSelection)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"Grid.GetItem", comObject(rtBase+uintptr(uiaSlotGrid)*unsafe.Sizeof(uintptr(0))).call(3, 0, 0, uintptr(unsafe.Pointer(&ptr)))},
		{"Grid.RowCount", comObject(rtBase+uintptr(uiaSlotGrid)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&i32)))},
		{"Grid.ColCount", comObject(rtBase+uintptr(uiaSlotGrid)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"GI.Row", comObject(rtBase+uintptr(uiaSlotGridItem)*unsafe.Sizeof(uintptr(0))).call(3, uintptr(unsafe.Pointer(&i32)))},
		{"GI.Col", comObject(rtBase+uintptr(uiaSlotGridItem)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&i32)))},
		{"GI.RowSpan", comObject(rtBase+uintptr(uiaSlotGridItem)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"GI.ColSpan", comObject(rtBase+uintptr(uiaSlotGridItem)*unsafe.Sizeof(uintptr(0))).call(6, uintptr(unsafe.Pointer(&i32)))},
		{"GI.Grid", comObject(rtBase+uintptr(uiaSlotGridItem)*unsafe.Sizeof(uintptr(0))).call(7, uintptr(unsafe.Pointer(&ptr)))},
		{"Tbl.RowHdrs", comObject(rtBase+uintptr(uiaSlotTable)*unsafe.Sizeof(uintptr(0))).call(3, uintptr(unsafe.Pointer(&ptr)))},
		{"Tbl.ColHdrs", comObject(rtBase+uintptr(uiaSlotTable)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&ptr)))},
		{"Tbl.Major", comObject(rtBase+uintptr(uiaSlotTable)*unsafe.Sizeof(uintptr(0))).call(5, uintptr(unsafe.Pointer(&i32)))},
		{"TI.RowHdrs", comObject(rtBase+uintptr(uiaSlotTableItem)*unsafe.Sizeof(uintptr(0))).call(3, uintptr(unsafe.Pointer(&ptr)))},
		{"TI.ColHdrs", comObject(rtBase+uintptr(uiaSlotTableItem)*unsafe.Sizeof(uintptr(0))).call(4, uintptr(unsafe.Pointer(&ptr)))},
		{"Win.SetVis", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(3, 0)},
		{"Win.Close", comObject(rtBase + uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(4)},
		{"Win.WaitIdle", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(5, 0, uintptr(unsafe.Pointer(&i32)))},
		{"Win.CanMax", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(6, uintptr(unsafe.Pointer(&i32)))},
		{"Win.CanMin", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(7, uintptr(unsafe.Pointer(&i32)))},
		{"Win.IsModal", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(8, uintptr(unsafe.Pointer(&i32)))},
		{"Win.VisState", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(9, uintptr(unsafe.Pointer(&i32)))},
		{"Win.InterState", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(10, uintptr(unsafe.Pointer(&i32)))},
		{"Win.IsTopmost", comObject(rtBase+uintptr(uiaSlotWindow)*unsafe.Sizeof(uintptr(0))).call(11, uintptr(unsafe.Pointer(&i32)))},
	} {
		if tc.hr != hrUIAElementNotAvailable {
			uiaNodeReleaseBase(rtBase)
			t.Fatalf("retired %s hr=%#x, want ELEMENTNOTAVAILABLE", tc.name, tc.hr)
		}
	}
	if hr := comObject(rtBase+uintptr(uiaSlotSelection)*unsafe.Sizeof(uintptr(0))).call(3, 0); hr != uiaEPointer {
		uiaNodeReleaseBase(rtBase)
		t.Fatalf("null out GetSelection hr=%#x, want E_POINTER", hr)
	}
	uiaNodeReleaseBase(rtBase)

	stop()
	uiaDrainPools(t)
}
