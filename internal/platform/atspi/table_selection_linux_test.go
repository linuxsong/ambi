//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

type tableSelFixture struct {
	addr      string
	client    *dbus.Conn
	mgr       *busManager
	adapter   *WindowAdapter
	rec       *actionValueRecorder
	busName   string
	posted    chan func()
	winEpoch  uint64
	stopPump  func()
	statusBus *fakeStatusBus
}

func newTableSelFixture(t *testing.T, root *platform.AXNode, rec *actionValueRecorder) *tableSelFixture {
	t.Helper()
	addr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, addr)
	client := dialPrivateBus(t, addr)
	regSrv := &fakeSocketRegistry{}
	if err := regConn.Export(regSrv, appRootPath, socketIface); err != nil {
		t.Fatal(err)
	}
	regOwner := regConn.Names()[0]
	if rec == nil {
		rec = &actionValueRecorder{}
	}
	statusBus := &fakeStatusBus{}
	var busNamePtr atomic.Pointer[string]
	mgr := newBusManager(busManagerConfig{
		observeStatus: statusBus.observe,
		backoffFn:     func(int) time.Duration { return 20 * time.Millisecond },
		callTimeout:   200 * time.Millisecond,
		onExternal:    func() {},
		dialFn: func(ctx context.Context, rawAddr string, opts DialOptions) (*ManagedConn, error) {
			mc, err := DialManagedUnix(ctx, rawAddr, opts)
			if err == nil {
				if names := mc.Conn().Names(); len(names) > 0 {
					n := names[0]
					busNamePtr.Store(&n)
				}
			}
			return mc, err
		},
	})
	posted := make(chan func(), 128)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case fn := <-posted:
				fn()
			case <-done:
				return
			}
		}
	})
	var stopOnce sync.Once
	stopPump := func() {
		stopOnce.Do(func() {
			close(done)
		})
		wg.Wait()
	}
	adapter := newWindowAdapter(mgr, rec, 1, func(fn func()) {
		posted <- fn
	}, func() {})
	adapter.SetRoot(root)
	statusBus.push(linuxdesktop.ATSPIStatus{
		SessionReady: true, IsEnabled: true, BusAddress: addr, RegistryReady: true, RegistryOwner: regOwner, ListenerCount: 1,
	})
	waitUntil(t, "fixture active", func() bool {
		active, _, _ := mgr.windowTarget(adapter.winID)
		return active && busNamePtr.Load() != nil
	})
	// Run Update on the UI pump goroutine to avoid data races with drainWriteQueue.
	var winEpoch uint64
	updDone := make(chan struct{})
	posted <- func() {
		adapter.Update()
		winEpoch = adapter.winEpoch
		close(updDone)
	}
	<-updDone
	t.Cleanup(func() {
		closeDone := make(chan struct{})
		posted <- func() {
			adapter.Close()
			close(closeDone)
		}
		<-closeDone
		waitUntil(t, "fixture manager idle", func() bool {
			mgr.mu.Lock()
			defer mgr.mu.Unlock()
			return mgr.state == mgrIdle
		})
		stopPump()
	})
	return &tableSelFixture{
		addr:      addr,
		client:    client,
		mgr:       mgr,
		adapter:   adapter,
		rec:       rec,
		busName:   *busNamePtr.Load(),
		posted:    posted,
		winEpoch:  winEpoch,
		stopPump:  stopPump,
		statusBus: statusBus,
	}
}

func (f *tableSelFixture) runUI(fn func()) {
	ch := make(chan struct{})
	f.posted <- func() {
		fn()
		close(ch)
	}
	<-ch
}

func (f *tableSelFixture) nodePath(rawID string) dbus.ObjectPath {
	ws := f.mgr.snapshot.Load().windows[f.winEpoch]
	return formatNodePath(f.winEpoch, findPubByID(ws, rawID).id)
}

func (f *tableSelFixture) recordedActions() []string {
	f.rec.mu.Lock()
	defer f.rec.mu.Unlock()
	return slices.Clone(f.rec.actions)
}

func (f *tableSelFixture) clearActions() {
	f.rec.mu.Lock()
	f.rec.actions = nil
	f.rec.mu.Unlock()
}

func (f *tableSelFixture) callObj(rawID string) dbus.BusObject {
	return f.client.Object(f.busName, f.nodePath(rawID))
}

func mustStore(t *testing.T, call *dbus.Call, dest ...any) {
	t.Helper()
	if err := call.Store(dest...); err != nil {
		t.Fatalf("dbus call %s failed: %v", call.Method, err)
	}
}

func TestTableTableCellAndSelectionWireContracts(t *testing.T) {
	dupRow0 := 2
	dupRow1 := 2
	hugeCol := math.MaxInt32
	hugeCol2 := math.MaxInt32 + 5
	colCount := 2
	rowCount := 4

	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "W", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "tbl", Role: "table", Label: "Data", Multiselectable: true,
				RowCount: &rowCount, ColumnCount: &colCount, Checked: -1,
				Children: []*platform.AXNode{
					{
						// Malformed Selected:true on header row must stay excluded from selectedRows/IsSelected.
						ID: "hdrRow", Role: "row", Selected: true, Checked: -1, Actions: []string{"select"},
						Children: []*platform.AXNode{
							{ID: "ch0", Role: "columnheader", Label: "Name", Checked: -1},
							{ID: "ch1", Role: "columnheader", Label: "Age", Checked: -1},
							// Duplicate col 1 header must lose to first-wins "ch1".
							{ID: "ch1Dup", Role: "columnheader", Label: "DupAge", ColumnIndex: new(1), Checked: -1},
							// Huge ColumnIndex must clamp Position without colliding in colHeaders/indexToCell.
							{ID: "chHuge", Role: "columnheader", Label: "Huge", ColumnIndex: &hugeCol, Checked: -1},
						},
					},
					{
						ID: "r1", Role: "row", Selected: true, Checked: -1, Actions: []string{"deselect"},
						Children: []*platform.AXNode{
							{ID: "c10", Role: "cell", Label: "Alice", Checked: -1},
							{ID: "c11", Role: "cell", Label: "30", Checked: -1},
							// Duplicate explicit (1,0) must lose to first-wins "c10".
							{ID: "c10Dup", Role: "cell", Label: "DupAlice", RowIndex: new(1), ColumnIndex: new(0), Checked: -1},
							{ID: "cHuge", Role: "cell", Label: "Far", RowIndex: new(1), ColumnIndex: &hugeCol2, Checked: -1},
						},
					},
					{
						// Duplicate explicit RowIndex 2: first-wins selects r2a, ignoring r2b.
						ID: "r2a", Role: "row", RowIndex: &dupRow0, Selected: true, Checked: -1, Actions: []string{"deselect"},
						Children: []*platform.AXNode{
							{ID: "c20", Role: "cell", Label: "Bob", Checked: -1},
							{ID: "c21", Role: "cell", Label: "40", Checked: -1},
						},
					},
					{
						ID: "r2b", Role: "row", RowIndex: &dupRow1, Selected: false, Checked: -1, Actions: []string{"select"},
						Children: []*platform.AXNode{
							{ID: "c2b0", Role: "cell", Label: "BobDup", Checked: -1},
						},
					},
					{
						// Retained wrapper (labeled group) keeps row inside TablePlan yet excluded from Table's direct Selection children.
						ID: "wrap", Role: "group", Label: "GroupWrap", Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "r3", Role: "row", RowIndex: new(3), Selected: false, Checked: -1, Actions: []string{"select"},
								Children: []*platform.AXNode{
									{ID: "c30", Role: "cell", Label: "Carol", Checked: -1},
								},
							},
						},
					},
				},
			},
			{
				// Root-sibling plain node verifies no Table/TableCell/Selection leakage.
				ID: "plain", Role: "button", Label: "Plain", Checked: -1,
			},
		},
	}

	f := newTableSelFixture(t, root, nil)
	tblObj := f.callObj("tbl")
	cellObj := f.callObj("c10")
	hdrCellObj := f.callObj("ch0")
	hugeCellObj := f.callObj("cHuge")
	plainObj := f.callObj("plain")

	// Introspect lists Table, TableCell, Selection XML where applicable.
	var tblXML, cellXML string
	if err := tblObj.Call(introspectIface+".Introspect", 0).Store(&tblXML); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tblXML, `name="org.a11y.atspi.Table"`) || !strings.Contains(tblXML, `name="org.a11y.atspi.Selection"`) {
		t.Fatalf("table Introspect missing interfaces: %s", tblXML)
	}
	if err := cellObj.Call(introspectIface+".Introspect", 0).Store(&cellXML); err != nil || !strings.Contains(cellXML, `name="org.a11y.atspi.TableCell"`) {
		t.Fatalf("cell Introspect = (%v, %s)", err, cellXML)
	}

	// GetInterfaces includes new names cleanly.
	var tblIfaces []string
	if err := tblObj.Call(accessibleIface+".GetInterfaces", 0).Store(&tblIfaces); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tblIfaces, tableIface) || !slices.Contains(tblIfaces, selectionIface) {
		t.Fatalf("table GetInterfaces = %v", tblIfaces)
	}
	var cellIfaces []string
	if err := cellObj.Call(accessibleIface+".GetInterfaces", 0).Store(&cellIfaces); err != nil || !slices.Contains(cellIfaces, tableCellIface) {
		t.Fatalf("cell GetInterfaces = (%v, %v)", cellIfaces, err)
	}

	// Anchor 9: Properties.Set rejects all 14 read-only properties with errPropertyReadOnly.
	for _, tc := range []struct {
		obj   dbus.BusObject
		iface string
		props []string
	}{
		{tblObj, tableIface, []string{"version", "NRows", "NColumns", "Caption", "Summary", "NSelectedRows", "NSelectedColumns"}},
		{cellObj, tableCellIface, []string{"version", "ColumnSpan", "RowSpan", "Position", "Table"}},
		{tblObj, selectionIface, []string{"version", "NSelectedChildren"}},
	} {
		for _, prop := range tc.props {
			err := tc.obj.Call(propsIface+".Set", 0, tc.iface, prop, dbus.MakeVariant(uint32(9))).Err
			if got := dbusErrName(err); got != errPropertyReadOnly {
				t.Fatalf("Properties.Set(%s.%s) = %s, want PropertyReadOnly", tc.iface, prop, got)
			}
		}
		var unknown dbus.Variant
		if got := dbusErrName(tc.obj.Call(propsIface+".Get", 0, tc.iface, "NoSuchProp").Store(&unknown)); got != errUnknownProperty {
			t.Fatalf("Properties.Get(%s.NoSuchProp) = %s, want UnknownProperty", tc.iface, got)
		}
		allProps := map[string]dbus.Variant{}
		if err := tc.obj.Call(propsIface+".GetAll", 0, tc.iface).Store(&allProps); err != nil || len(allProps) != len(tc.props) {
			t.Fatalf("GetAll(%s) = (%v, %v), want %d props", tc.iface, allProps, err, len(tc.props))
		}
		for _, prop := range tc.props {
			var v dbus.Variant
			if err := tc.obj.Call(propsIface+".Get", 0, tc.iface, prop).Store(&v); err != nil {
				t.Fatalf("Get(%s.%s) err = %v", tc.iface, prop, err)
			}
			if prop == "version" {
				if u, ok := v.Value().(uint32); !ok || u != 1 {
					t.Fatalf("%s.version = %#v (%T), want uint32(1)", tc.iface, v.Value(), v.Value())
				}
			}
		}
	}

	// Verify UnknownInterface on plain node for all 3 new interfaces.
	for _, iface := range []string{tableIface, tableCellIface, selectionIface} {
		var dummy dbus.Variant
		if got := dbusErrName(plainObj.Call(propsIface+".Get", 0, iface, "version").Store(&dummy)); got != errUnknownInterface {
			t.Fatalf("plain Get(%s) = %s, want UnknownInterface", iface, got)
		}
	}

	// Table read methods & Anchor 5/8 assertions.
	var selRows []int32
	if err := tblObj.Call(tableIface+".GetSelectedRows", 0).Store(&selRows); err != nil || !reflect.DeepEqual(selRows, []int32{1, 2}) {
		t.Fatalf("GetSelectedRows = (%v, %v), want [1 2] (header excluded, first-wins row 2)", selRows, err)
	}
	var selCols []int32
	if err := tblObj.Call(tableIface+".GetSelectedColumns", 0).Store(&selCols); err != nil || len(selCols) != 0 {
		t.Fatalf("GetSelectedColumns = (%v, %v)", selCols, err)
	}
	var isHdrSel, isRow1Sel, isColSel, isCell10Sel, isCell00Sel bool
	mustStore(t, tblObj.Call(tableIface+".IsRowSelected", 0, int32(0)), &isHdrSel)
	mustStore(t, tblObj.Call(tableIface+".IsRowSelected", 0, int32(1)), &isRow1Sel)
	mustStore(t, tblObj.Call(tableIface+".IsColumnSelected", 0, int32(0)), &isColSel)
	mustStore(t, tblObj.Call(tableIface+".IsSelected", 0, int32(1), int32(0)), &isCell10Sel)
	mustStore(t, tblObj.Call(tableIface+".IsSelected", 0, int32(0), int32(0)), &isCell00Sel)
	if isHdrSel || !isRow1Sel || isColSel || !isCell10Sel || isCell00Sel {
		t.Fatalf("flags hdr=%v r1=%v col=%v c10=%v c00=%v", isHdrSel, isRow1Sel, isColSel, isCell10Sel, isCell00Sel)
	}
	// Header row (even with malformed Selected:true) must never expose SELECTABLE or SELECTED.
	var hdrStates []uint32
	mustStore(t, f.callObj("hdrRow").Call(accessibleIface+".GetState", 0), &hdrStates)
	hdrMask := [2]uint32{hdrStates[0], hdrStates[1]}
	if hasStateBit(hdrMask, StateSelectable) || hasStateBit(hdrMask, StateSelected) {
		t.Fatalf("header row states leaked SELECTABLE/SELECTED: %#v", hdrMask)
	}
	var dataRowStates []uint32
	mustStore(t, f.callObj("r1").Call(accessibleIface+".GetState", 0), &dataRowStates)
	dataMask := [2]uint32{dataRowStates[0], dataRowStates[1]}
	if !hasStateBit(dataMask, StateSelectable) || !hasStateBit(dataMask, StateSelected) {
		t.Fatalf("selected data row missing SELECTABLE/SELECTED: %#v", dataMask)
	}

	// Column headers (first-wins "Age" at col 1; col 99 empty).
	var ch1Ref, rowHdrRef, missingHdrRef objectRef
	if err := tblObj.Call(tableIface+".GetColumnHeader", 0, int32(1)).Store(&ch1Ref); err != nil || ch1Ref.Path != f.nodePath("ch1") {
		t.Fatalf("GetColumnHeader(1) = (%+v, %v), want %s", ch1Ref, err, f.nodePath("ch1"))
	}
	if err := tblObj.Call(tableIface+".GetColumnHeader", 0, int32(99)).Store(&missingHdrRef); err != nil || missingHdrRef != nullRef {
		t.Fatalf("GetColumnHeader(99) = (%+v, %v), want nullRef", missingHdrRef, err)
	}
	if err := tblObj.Call(tableIface+".GetRowHeader", 0, int32(1)).Store(&rowHdrRef); err != nil || rowHdrRef != nullRef {
		t.Fatalf("GetRowHeader(1) = (%+v, %v), want nullRef", rowHdrRef, err)
	}
	var colDesc, missColDesc, rowDesc string
	mustStore(t, tblObj.Call(tableIface+".GetColumnDescription", 0, int32(1)), &colDesc)
	mustStore(t, tblObj.Call(tableIface+".GetColumnDescription", 0, int32(99)), &missColDesc)
	mustStore(t, tblObj.Call(tableIface+".GetRowDescription", 0, int32(1)), &rowDesc)
	if colDesc != "Age" || missColDesc != "" || rowDesc != "" {
		t.Fatalf("descriptions col=%q miss=%q row=%q", colDesc, missColDesc, rowDesc)
	}

	// Materialized cell lookup, flat index, extents, and huge ColumnIndex clamp.
	var accRef, missAccRef objectRef
	if err := tblObj.Call(tableIface+".GetAccessibleAt", 0, int32(1), int32(0)).Store(&accRef); err != nil || accRef.Path != f.nodePath("c10") {
		t.Fatalf("GetAccessibleAt(1,0) = (%+v, %v), want c10", accRef, err)
	}
	if err := tblObj.Call(tableIface+".GetAccessibleAt", 0, int32(9), int32(9)).Store(&missAccRef); err != nil || missAccRef != nullRef {
		t.Fatalf("GetAccessibleAt(9,9) = (%+v, %v)", missAccRef, err)
	}
	var idx10, idxMiss, idxHuge, rAt, cAt, rMiss, cMiss, rExt, cExt, rExtMiss, cExtMiss int32
	mustStore(t, tblObj.Call(tableIface+".GetIndexAt", 0, int32(1), int32(0)), &idx10)
	mustStore(t, tblObj.Call(tableIface+".GetIndexAt", 0, int32(3), int32(1)), &idxMiss)
	mustStore(t, tblObj.Call(tableIface+".GetIndexAt", 0, int32(1), int32(math.MaxInt32)), &idxHuge)
	mustStore(t, tblObj.Call(tableIface+".GetRowAtIndex", 0, idx10), &rAt)
	mustStore(t, tblObj.Call(tableIface+".GetColumnAtIndex", 0, idx10), &cAt)
	mustStore(t, tblObj.Call(tableIface+".GetRowAtIndex", 0, int32(999)), &rMiss)
	mustStore(t, tblObj.Call(tableIface+".GetColumnAtIndex", 0, int32(999)), &cMiss)
	mustStore(t, tblObj.Call(tableIface+".GetRowExtentAt", 0, int32(1), int32(0)), &rExt)
	mustStore(t, tblObj.Call(tableIface+".GetColumnExtentAt", 0, int32(1), int32(0)), &cExt)
	mustStore(t, tblObj.Call(tableIface+".GetRowExtentAt", 0, int32(9), int32(9)), &rExtMiss)
	mustStore(t, tblObj.Call(tableIface+".GetColumnExtentAt", 0, int32(9), int32(9)), &cExtMiss)
	// Row 0 (hdrRow) and row 1 (r1) each have 4 cells, so PlanTable reports NColumns=4
	// and flat index for (1,0) is 1*4+0 = 4.
	if idx10 != 4 || idxMiss != -1 || idxHuge != -1 || rAt != 1 || cAt != 0 || rMiss != -1 || cMiss != -1 || rExt != 1 || cExt != 1 || rExtMiss != 0 || cExtMiss != 0 {
		t.Fatalf("index/extents idx=(%d,%d,%d) rc=(%d,%d,%d,%d) ext=(%d,%d,%d,%d)",
			idx10, idxMiss, idxHuge, rAt, cAt, rMiss, cMiss, rExt, cExt, rExtMiss, cExtMiss)
	}
	var okExt, selExt bool
	var er, ec, ers, ecs int32
	if err := tblObj.Call(tableIface+".GetRowColumnExtentsAtIndex", 0, idx10).Store(&okExt, &er, &ec, &ers, &ecs, &selExt); err != nil || !okExt || er != 1 || ec != 0 || ers != 1 || ecs != 1 || !selExt {
		t.Fatalf("GetRowColumnExtentsAtIndex(%d) = (%v,%d,%d,%d,%d,%v, err=%v)", idx10, okExt, er, ec, ers, ecs, selExt, err)
	}
	if err := tblObj.Call(tableIface+".GetRowColumnExtentsAtIndex", 0, int32(999)).Store(&okExt, &er, &ec, &ers, &ecs, &selExt); err != nil || okExt || er != -1 || ec != -1 || ers != 0 || ecs != 0 || selExt {
		t.Fatalf("GetRowColumnExtentsAtIndex(999) = (%v,%d,%d,%d,%d,%v, err=%v)", okExt, er, ec, ers, ecs, selExt, err)
	}

	// AddColumnSelection / RemoveColumnSelection always validate (i) and return false.
	var addCol, remCol bool
	mustStore(t, tblObj.Call(tableIface+".AddColumnSelection", 0, int32(0)), &addCol)
	mustStore(t, tblObj.Call(tableIface+".RemoveColumnSelection", 0, int32(0)), &remCol)
	if addCol || remCol {
		t.Fatalf("column selection unexpectedly succeeded: add=%v rem=%v", addCol, remCol)
	}

	// TableCell methods & clamped Position.
	var sr, sc, srs, scs int32
	if err := cellObj.Call(tableCellIface+".GetRowColumnSpan", 0).Store(&sr, &sc, &srs, &scs); err != nil || sr != 1 || sc != 0 || srs != 1 || scs != 1 {
		t.Fatalf("GetRowColumnSpan = (%d,%d,%d,%d, err=%v)", sr, sc, srs, scs, err)
	}
	var posVar dbus.Variant
	if err := hugeCellObj.Call(propsIface+".Get", 0, tableCellIface, "Position").Store(&posVar); err != nil {
		t.Fatal(err)
	}
	fields, ok := posVar.Value().([]any)
	if !ok || len(fields) != 2 || fields[0] != int32(1) || fields[1] != int32(math.MaxInt32) {
		t.Fatalf("hugeCell Position = %#v, want (1, MaxInt32)", posVar.Value())
	}
	var chCells, rhCells, hdrOwnCells []objectRef
	if err := cellObj.Call(tableCellIface+".GetColumnHeaderCells", 0).Store(&chCells); err != nil || len(chCells) != 1 || chCells[0].Path != f.nodePath("ch0") {
		t.Fatalf("cell GetColumnHeaderCells = (%+v, %v), want [ch0]", chCells, err)
	}
	if err := cellObj.Call(tableCellIface+".GetRowHeaderCells", 0).Store(&rhCells); err != nil || len(rhCells) != 0 {
		t.Fatalf("cell GetRowHeaderCells = (%+v, %v)", rhCells, err)
	}
	if err := hdrCellObj.Call(tableCellIface+".GetColumnHeaderCells", 0).Store(&hdrOwnCells); err != nil || len(hdrOwnCells) != 0 {
		t.Fatalf("header GetColumnHeaderCells = (%+v, %v)", hdrOwnCells, err)
	}

	// Selection read methods exclude header row and retained wrapper.
	var selChild0, selChildOOB objectRef
	var isChild0Sel, isChild1Sel, isChildOOB bool
	mustStore(t, tblObj.Call(selectionIface+".GetSelectedChild", 0, int32(0)), &selChild0)
	mustStore(t, tblObj.Call(selectionIface+".GetSelectedChild", 0, int32(9)), &selChildOOB)
	mustStore(t, tblObj.Call(selectionIface+".IsChildSelected", 0, int32(0)), &isChild0Sel)
	mustStore(t, tblObj.Call(selectionIface+".IsChildSelected", 0, int32(1)), &isChild1Sel)
	mustStore(t, tblObj.Call(selectionIface+".IsChildSelected", 0, int32(99)), &isChildOOB)
	if selChild0.Path != f.nodePath("r1") || selChildOOB != nullRef || isChild0Sel || !isChild1Sel || isChildOOB {
		t.Fatalf("selection read mismatch c0=%+v oob=%+v flags=(%v,%v,%v)", selChild0, selChildOOB, isChild0Sel, isChild1Sel, isChildOOB)
	}

	// Anchor 5: retained wrapper row AddRowSelection passes axplan.PlanTable check on UI thread.
	var wrote bool
	if err := tblObj.Call(tableIface+".AddRowSelection", 0, int32(3)).Store(&wrote); err != nil || !wrote {
		t.Fatalf("AddRowSelection(3 via retained wrapper) = (%v, %v), want true", wrote, err)
	}
	if err := tblObj.Call(tableIface+".RemoveRowSelection", 0, int32(1)).Store(&wrote); err != nil || !wrote {
		t.Fatalf("RemoveRowSelection(1) = (%v, %v), want true", wrote, err)
	}
	if err := tblObj.Call(tableIface+".AddRowSelection", 0, int32(0)).Store(&wrote); err != nil || wrote {
		t.Fatalf("AddRowSelection(header 0) = (%v, %v), want false", wrote, err)
	}
	// Already-selected row 1 AddRowSelection is idempotent true with zero extra AXAction.
	f.clearActions()
	if err := tblObj.Call(tableIface+".AddRowSelection", 0, int32(1)).Store(&wrote); err != nil || !wrote {
		t.Fatalf("idempotent AddRowSelection(1) = (%v, %v)", wrote, err)
	}
	if got := f.recordedActions(); len(got) != 0 {
		t.Fatalf("idempotent AddRowSelection dispatched %v", got)
	}
	// Unqualified interface (iface=="") routed write works cleanly.
	if err := tblObj.Call(".AddRowSelection", 0, int32(3)).Store(&wrote); err != nil || !wrote {
		t.Fatalf("unqualified AddRowSelection(3) = (%v, %v)", wrote, err)
	}
}

func TestRootTableZeroContextLeakage(t *testing.T) {
	// Root table must never compute PlanTable, passthrough DataList/scrollarea,
	// leak DataList focus/multiselectable onto RoleFrame, or break duplicate-ID checks.
	root := &platform.AXNode{
		ID: "rootTbl", Role: "table", Label: "RootTable", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "saWrap", Role: "scrollarea", Scroller: true, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "dataList", Role: "list", Multiselectable: true, Focused: true,
						ActiveDescendantID: "row0", Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "row0", Role: "row", Selected: true, Checked: -1, Actions: []string{"select"},
								Children: []*platform.AXNode{
									{ID: "cell0", Role: "cell", Label: "C0", Checked: -1},
								},
							},
						},
					},
				},
			},
			// Duplicate ID matching dataList verifies walkUniqueIDs did not elide dataList.
			{ID: "dataList", Role: "button", Label: "DupSibling", Checked: -1},
			// Unique ID list under root table verifies live Selection write succeeds.
			{
				ID: "liveList", Role: "list", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "lrow0", Role: "row", Checked: -1, Actions: []string{"select"}},
				},
			},
		},
	}
	var nextID, nextInc atomic.Uint64
	ws, _, _ := buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	rootN := findPubByID(ws, "rootTbl")
	if rootN.ifaces.has(ifaceTable) || rootN.ifaces.has(ifaceSelection) || rootN.table != nil {
		t.Fatalf("root table unexpectedly exposed table/selection: ifaces=%b table=%v", rootN.ifaces, rootN.table)
	}
	if hasStateBit(rootN.states, StateMultiselectable) || hasStateBit(rootN.states, StateFocused) || hasStateBit(rootN.states, StateManagesDescendants) {
		t.Fatalf("root table leaked DataList focus/multiselectable: %#v", rootN.states)
	}
	if findPubByID(ws, "saWrap") == nil {
		t.Fatal("scrollarea under root table was unexpectedly elided")
	}
	dupCount := 0
	for _, pn := range ws.nodes {
		if pn.accessibleID == "dataList" {
			dupCount++
			if pn.actionNodeID != "" {
				t.Fatalf("duplicate dataList node kept unique actionNodeID %q", pn.actionNodeID)
			}
		}
	}
	if dupCount != 2 {
		t.Fatalf("expected 2 materialized nodes with accessibleID=dataList, got %d", dupCount)
	}
	rowN := findPubByID(ws, "row0")
	cellN := findPubByID(ws, "cell0")
	if rowN == nil || rowN.role != RoleListItem || cellN == nil || cellN.ifaces.has(ifaceTableCell) || cellN.tableCell != nil {
		t.Fatalf("root table leaked table context: row=%v cell=%v", rowN, cellN)
	}
	// UI-thread findUniqueAXNodeByID must also find unique nodes under a root table.
	if found := findUniqueAXNodeByID(root, "liveList"); found == nil || found.ID != "liveList" {
		t.Fatalf("findUniqueAXNodeByID(liveList) = %v, want liveList", found)
	}
	if dup := findUniqueAXNodeByID(root, "dataList"); dup != nil {
		t.Fatalf("findUniqueAXNodeByID(dataList) = %v, want nil (duplicate)", dup)
	}
	// Selection write on child list under root table works end-to-end.
	f := newTableSelFixture(t, root, nil)
	var selected bool
	mustStore(t, f.callObj("liveList").Call(selectionIface+".SelectChild", 0, int32(0)), &selected)
	if !selected {
		t.Fatal("expected SelectChild on liveList under root table to return true")
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"lrow0:select"}) {
		t.Fatalf("liveList actions = %v, want [lrow0:select]", got)
	}
}

func TestSparseRowIndexNestedTableMalformedRowAndDataListMulti(t *testing.T) {
	sparseIdx := 10
	maxIdx := math.MaxInt32
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{
				// Sparse RowIndex=10 with no explicit RowCount must expand NRows to 11
				// and keep GetSelectedRows, GetAccessibleAt, GetIndexAt, extents, and AddRowSelection coherent.
				ID: "sparseTbl", Role: "table", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "sr10", Role: "row", RowIndex: &sparseIdx, Selected: true, Checked: -1, Actions: []string{"select", "deselect"},
						Children: []*platform.AXNode{
							{ID: "sc10", Role: "cell", Label: "Row10", Checked: -1},
						},
					},
					{
						ID: "srMax", Role: "row", RowIndex: &maxIdx, Selected: true, Checked: -1, Actions: []string{"select"},
						Children: []*platform.AXNode{
							{ID: "scMax", Role: "cell", Label: "RowMax", Checked: -1},
						},
					},
				},
			},
			{
				// Huge sparse coordinates (50000, 0) and (0, 50000) force flat index overflow skip in finalizeTable.
				ID: "ovTbl", Role: "table", Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "or0", Role: "row", RowIndex: new(0), Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ocFar", Role: "cell", Label: "FarCol", ColumnIndex: new(50000), Checked: -1},
						},
					},
					{
						ID: "orFar", Role: "row", RowIndex: new(50000), Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ocRowFar", Role: "cell", Label: "FarRow", ColumnIndex: new(0), Checked: -1},
						},
					},
				},
			},
			{
				// Outer table with nested table inside a cell and malformed row -> row -> cell.
				ID: "outerTbl", Role: "table", Multiselectable: false, Checked: -1,
				Children: []*platform.AXNode{
					{
						// Table itself is not multiselectable, but DataList is -> SelectAll must succeed.
						ID: "outerDL", Role: "list", Multiselectable: true, Checked: -1,
						Children: []*platform.AXNode{
							{
								ID: "orow0", Role: "row", Checked: -1, Actions: []string{"select"},
								Children: []*platform.AXNode{
									{
										ID: "ocell0", Role: "cell", Label: "Outer0", Checked: -1,
										Children: []*platform.AXNode{
											{
												ID: "innerTbl", Role: "table", Checked: -1,
												Children: []*platform.AXNode{
													{
														ID: "irow0", Role: "row", Checked: -1,
														Children: []*platform.AXNode{
															{ID: "icell0", Role: "cell", Label: "Inner0", Checked: -1},
														},
													},
												},
											},
										},
									},
									{
										// Malformed row -> row -> cell must be isolated from outerTbl before mapRole/states/fp.
										ID: "badRow", Role: "row", Checked: -1,
										Children: []*platform.AXNode{
											{ID: "badCell", Role: "cell", Label: "Isolated", Checked: -1},
										},
									},
								},
							},
							{
								ID: "orow1", Role: "row", Checked: -1, Actions: []string{"select"},
								Children: []*platform.AXNode{
									{ID: "ocell1", Role: "cell", Label: "Outer1", Checked: -1},
								},
							},
						},
					},
				},
			},
		},
	}

	f := newTableSelFixture(t, root, nil)
	sparseObj := f.callObj("sparseTbl")

	var nRowsV dbus.Variant
	mustStore(t, sparseObj.Call(propsIface+".Get", 0, tableIface, "NRows"), &nRowsV)
	if nRowsV.Value() != int32(11) {
		t.Fatalf("sparseTbl.NRows = %#v, want int32(11)", nRowsV.Value())
	}
	var selRows []int32
	mustStore(t, sparseObj.Call(tableIface+".GetSelectedRows", 0), &selRows)
	if !reflect.DeepEqual(selRows, []int32{10}) {
		t.Fatalf("sparseTbl.GetSelectedRows = %v, want [10] (MaxInt32 row excluded)", selRows)
	}
	var accRef objectRef
	mustStore(t, sparseObj.Call(tableIface+".GetAccessibleAt", 0, int32(10), int32(0)), &accRef)
	if accRef.Path != f.nodePath("sc10") {
		t.Fatalf("sparseTbl.GetAccessibleAt(10,0) = %+v, want sc10", accRef)
	}
	var flatIdx int32
	mustStore(t, sparseObj.Call(tableIface+".GetIndexAt", 0, int32(10), int32(0)), &flatIdx)
	if flatIdx != 10 {
		t.Fatalf("sparseTbl.GetIndexAt(10,0) = %d, want 10", flatIdx)
	}
	var okExt, selExt bool
	var er, ec, ers, ecs int32
	mustStore(t, sparseObj.Call(tableIface+".GetRowColumnExtentsAtIndex", 0, flatIdx), &okExt, &er, &ec, &ers, &ecs, &selExt)
	if !okExt || er != 10 || ec != 0 || ers != 1 || ecs != 1 || !selExt {
		t.Fatalf("sparseTbl extents = (%v,%d,%d,%d,%d,%v)", okExt, er, ec, ers, ecs, selExt)
	}
	var added bool
	mustStore(t, sparseObj.Call(tableIface+".AddRowSelection", 0, int32(10)), &added)
	if !added {
		t.Fatal("sparseTbl.AddRowSelection(10) returned false")
	}
	mustStore(t, sparseObj.Call(tableIface+".AddRowSelection", 0, int32(math.MaxInt32)), &added)
	if added {
		t.Fatal("sparseTbl.AddRowSelection(MaxInt32) unexpectedly returned true")
	}

	// Overflowing sparse table keeps GetAccessibleAt working while skipping indexToCell.
	ovObj := f.callObj("ovTbl")
	var farRef objectRef
	var farIdx int32
	mustStore(t, ovObj.Call(tableIface+".GetAccessibleAt", 0, int32(50000), int32(0)), &farRef)
	mustStore(t, ovObj.Call(tableIface+".GetIndexAt", 0, int32(50000), int32(0)), &farIdx)
	if farRef.Path != f.nodePath("ocRowFar") || farIdx != -1 {
		t.Fatalf("ovTbl(50000,0) = (%+v, %d), want (ocRowFar, -1)", farRef, farIdx)
	}

	// Nested table isolation and malformed row -> row -> cell isolation.
	ws := f.mgr.snapshot.Load().windows[f.winEpoch]
	outerCell := findPubByID(ws, "ocell0")
	innerCell := findPubByID(ws, "icell0")
	outerTbl := findPubByID(ws, "outerTbl")
	innerTbl := findPubByID(ws, "innerTbl")
	if outerCell.tableCell == nil || outerCell.tableCell.tableNodeID != outerTbl.id ||
		innerCell.tableCell == nil || innerCell.tableCell.tableNodeID != innerTbl.id {
		t.Fatalf("nested table ownership broken: outer=%+v inner=%+v", outerCell.tableCell, innerCell.tableCell)
	}
	badRow := findPubByID(ws, "badRow")
	badCell := findPubByID(ws, "badCell")
	if badRow.role != RoleListItem || hasStateBit(badRow.states, StateSelectable) || badCell.ifaces.has(ifaceTableCell) || badCell.tableCell != nil {
		t.Fatalf("malformed row->row->cell not isolated: badRow.role=%d badRow.states=%#v badCell.ifaces=%b",
			badRow.role, badRow.states, badCell.ifaces)
	}
	// outerTbl inherits multiselectable from outerDL so SelectAll selects both rows.
	var selAll bool
	mustStore(t, f.callObj("outerTbl").Call(selectionIface+".SelectAll", 0), &selAll)
	if !selAll {
		t.Fatal("outerTbl.SelectAll via DataList multiselectable returned false")
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"orow0:select", "orow1:select"}) {
		t.Fatalf("outerTbl.SelectAll actions = %v, want [orow0:select orow1:select]", got)
	}
}

func TestSelectionBatchHighlightToggleAndTOCTOU(t *testing.T) {
	// Anchor 1, 3, 7: HighlightableSuggestion without "highlight_suggestion" in Actions,
	// menuitem* toggle/press, non-member separator/statictext skipped, async AXAction returns true.
	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "lb", Role: "listbox", Label: "Suggestions", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "sep", Role: "separator", Checked: -1},
					{ID: "txt", Role: "statictext", Label: "Hint", Checked: -1},
					{ID: "optH", Role: "option", Label: "Suggest", HighlightableSuggestion: true, Checked: -1, Actions: []string{"press"}},
					{ID: "optS", Role: "option", Label: "Pick", Checked: -1, Actions: []string{"select"}},
					{ID: "optDone", Role: "option", Label: "Already", Selected: true, Checked: -1, Actions: []string{"deselect"}},
				},
			},
			{
				ID: "menu", Role: "menu", Label: "Actions", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "mSep", Role: "separator", Checked: -1},
					{ID: "mi", Role: "menuitem", Label: "Open", Checked: -1, Actions: []string{"press"}},
					{ID: "mic", Role: "menuitemcheckbox", Label: "Bold", Selected: true, Checked: 1, Actions: []string{"toggle"}},
					{ID: "mir", Role: "menuitemradio", Label: "Small", Checked: 0, Actions: []string{"toggle"}},
				},
			},
			{
				ID: "tabs", Role: "tablist", Label: "Tabs", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "tab0", Role: "tab", Label: "T0", Checked: -1, Actions: []string{"press"}},
				},
			},
			{
				ID: "tree", Role: "tree", Label: "Tree", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "ti0", Role: "treeitem", Label: "Node", Checked: -1, Actions: []string{"press"}},
				},
			},
			{
				ID: "ilist", Role: "list", Label: "IList", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "lrow0", Role: "row", Label: "R0", Checked: -1, Actions: []string{"press"}},
				},
			},
		},
	}
	f := newTableSelFixture(t, root, nil)
	lbObj := f.callObj("lb")
	menuObj := f.callObj("menu")
	ilistObj := f.callObj("ilist")

	var ok bool
	// Anchor 1: SelectChild on HighlightableSuggestion dispatches "highlight_suggestion".
	if err := lbObj.Call(selectionIface+".SelectChild", 0, int32(2)).Store(&ok); err != nil || !ok {
		t.Fatalf("SelectChild(optH) = (%v, %v)", ok, err)
	}
	// SelectChild on separator returns false with zero extra side effects.
	if err := lbObj.Call(selectionIface+".SelectChild", 0, int32(0)).Store(&ok); err != nil || ok {
		t.Fatalf("SelectChild(separator) = (%v, %v), want false", ok, err)
	}
	// Anchor 3: async SelectAll (no synchronous SetRoot) dispatches highlight_suggestion + select.
	f.clearActions()
	if err := lbObj.Call(selectionIface+".SelectAll", 0).Store(&ok); err != nil || !ok {
		t.Fatalf("lb.SelectAll = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"optH:highlight_suggestion", "optS:select"}) {
		t.Fatalf("lb.SelectAll actions = %v", got)
	}
	// DeselectSelectedChild on optDone (selected index 0) dispatches deselect.
	f.clearActions()
	if err := lbObj.Call(selectionIface+".DeselectSelectedChild", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("lb.DeselectSelectedChild(0) = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"optDone:deselect"}) {
		t.Fatalf("DeselectSelectedChild actions = %v", got)
	}
	// DeselectChild on already-unselected optS (child index 3) is idempotent true with zero AXAction.
	f.clearActions()
	if err := lbObj.Call(selectionIface+".DeselectChild", 0, int32(3)).Store(&ok); err != nil || !ok {
		t.Fatalf("idempotent lb.DeselectChild(3) = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); len(got) != 0 {
		t.Fatalf("idempotent DeselectChild dispatched %v", got)
	}
	// Menu SelectAll/ClearSelection dispatches press/toggle cleanly without touching separator.
	f.clearActions()
	if err := menuObj.Call(selectionIface+".SelectAll", 0).Store(&ok); err != nil || !ok {
		t.Fatalf("menu.SelectAll = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"mi:press", "mir:toggle"}) {
		t.Fatalf("menu.SelectAll actions = %v", got)
	}
	f.clearActions()
	if err := menuObj.Call(selectionIface+".ClearSelection", 0).Store(&ok); err != nil || !ok {
		t.Fatalf("menu.ClearSelection = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"mic:toggle"}) {
		t.Fatalf("menu.ClearSelection actions = %v", got)
	}
	// Non-multiselectable tablist/tree reject SelectAll, allow SelectChild via press.
	if err := f.callObj("tabs").Call(selectionIface+".SelectAll", 0).Store(&ok); err != nil || ok {
		t.Fatalf("tabs.SelectAll = (%v, %v), want false", ok, err)
	}
	f.clearActions()
	if err := f.callObj("tabs").Call(selectionIface+".SelectChild", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("tabs.SelectChild = (%v, %v)", ok, err)
	}
	if err := f.callObj("tree").Call(selectionIface+".SelectChild", 0, int32(0)).Store(&ok); err != nil || !ok {
		t.Fatalf("tree.SelectChild = (%v, %v)", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"tab0:press", "ti0:press"}) {
		t.Fatalf("tab/tree actions = %v", got)
	}

	// Anchor 7: interactive "list" losing interactive traits before UI runs rejects write cleanly.
	f.runUI(func() {
		f.adapter.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{
					ID: "ilist", Role: "list", Label: "IList", Multiselectable: false, Checked: -1,
					Children: []*platform.AXNode{
						{ID: "lrow0", Role: "row", Label: "R0", Checked: -1},
					},
				},
			},
		})
	})
	if err := ilistObj.Call(selectionIface+".SelectAll", 0).Store(&ok); err != nil || ok {
		t.Fatalf("degraded ilist.SelectAll = (%v, %v), want false", ok, err)
	}
}

func TestSelectionBatchSyncSetRootAndErrFailedPropagation(t *testing.T) {
	makeTree := func(selA, selB bool, includeB bool, actB []string, extraC bool) *platform.AXNode {
		kids := []*platform.AXNode{
			{ID: "a", Role: "option", Selected: selA, Checked: -1, Actions: []string{condStr(selA, "deselect", "select")}},
		}
		if includeB {
			kids = append(kids, &platform.AXNode{ID: "b", Role: "option", Selected: selB, Checked: -1, Actions: actB})
		}
		if extraC {
			kids = append(kids, &platform.AXNode{ID: "c", Role: "option", Selected: false, Checked: -1, Actions: []string{"select"}})
		}
		return &platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "lb", Role: "listbox", Multiselectable: true, Checked: -1, Children: kids},
			},
		}
	}

	// Anchor 2: callback calls SetRoot marking BOTH a and b Selected and flipping
	// b.Actions select->deselect; SelectAll skips b and returns true (no false errFailed).
	var f *tableSelFixture
	rec := &actionValueRecorder{}
	rec.onAction = func(id, action string) {
		if id == "a" && action == "select" {
			f.adapter.SetRoot(makeTree(true, true, true, []string{"deselect"}, false))
		}
	}
	f = newTableSelFixture(t, makeTree(false, false, true, []string{"select"}, false), rec)
	var ok bool
	if err := f.callObj("lb").Call(selectionIface+".SelectAll", 0).Store(&ok); err != nil || !ok {
		t.Fatalf("SelectAll with sync select->deselect toggle = (%v, %v), want true", ok, err)
	}
	if got := f.recordedActions(); !reflect.DeepEqual(got, []string{"a:select"}) {
		t.Fatalf("expected b skipped, got actions %v", got)
	}

	// Anchor 4a: callback adds uncovered item C -> post-loop check surfaces errFailed.
	f.runUI(func() {
		rec.onAction = func(id, _ string) {
			if id == "a" {
				f.adapter.SetRoot(makeTree(true, true, true, []string{"deselect"}, true))
			}
		}
		f.adapter.SetRoot(makeTree(false, false, true, []string{"select"}, false))
		f.adapter.Update()
	})
	if got := dbusErrName(f.callObj("lb").Call(selectionIface+".SelectAll", 0).Store(&ok)); got != errFailed {
		t.Fatalf("SelectAll with uncovered new item err = %s, want Failed", got)
	}

	// Anchor 4b: callback deletes item b -> mid-loop check surfaces errFailed.
	f.runUI(func() {
		rec.onAction = func(id, _ string) {
			if id == "a" {
				f.adapter.SetRoot(makeTree(true, false, false, nil, false))
			}
		}
		f.adapter.SetRoot(makeTree(false, false, true, []string{"select"}, false))
		f.adapter.Update()
	})
	if got := dbusErrName(f.callObj("lb").Call(selectionIface+".SelectAll", 0).Store(&ok)); got != errFailed {
		t.Fatalf("SelectAll with deleted item err = %s, want Failed", got)
	}

	// Anchor 4c: callback closes the target window while a sibling window keeps
	// the shared D-Bus connection alive -> surfaces org.freedesktop.DBus.Error.Failed.
	var keepAlive *WindowAdapter
	f.runUI(func() {
		keepAlive = newWindowAdapter(f.mgr, rec, 1, func(fn func()) { f.posted <- fn }, func() {})
		keepAlive.SetRoot(&platform.AXNode{ID: "keepWin", Role: "window", Checked: -1})
		rec.onAction = func(id, _ string) {
			if id == "a" {
				f.adapter.Close()
			}
		}
		f.adapter.SetRoot(makeTree(false, false, true, []string{"select"}, false))
		f.adapter.Update()
	})
	defer func() {
		f.runUI(func() {
			keepAlive.Close()
		})
	}()
	if got := dbusErrName(f.callObj("lb").Call(selectionIface+".SelectAll", 0).Store(&ok)); got != errFailed {
		t.Fatalf("SelectAll with closed window err = %s, want Failed", got)
	}

	// Anchor 4d: finishCanceledOrClaimed preserves already-settled error names (never degrades to false).
	for _, wantErr := range []string{errFailed, errTimeout} {
		q := newEpochWriteQueue(1, 77)
		seq, slot, reserved := q.reserve()
		if !reserved || !q.submit(seq, writeRequest{kind: writeSelectAll}) || q.drainReady() != slot {
			t.Fatal("failed to prepare claimed slot")
		}
		q.settleErr(seq, wantErr, "mid-batch failure")
		var snapPtr atomic.Pointer[busSnapshot]
		r := newConnRouter(1, &snapPtr, nil, 50*time.Millisecond, func() {})
		if _, err := r.finishCanceledOrClaimed(pendingWrite{queue: q, seq: seq, slot: slot}, "fallback"); dbusErrName(err) != wantErr {
			t.Fatalf("finishCanceledOrClaimed lost %s: got %v", wantErr, err)
		}
	}
}

func TestTableSelectionEdgeAndErrorPaths(t *testing.T) {
	// Direct unit coverage for pure helpers and defensive router/adapter branches.
	if exposesSelectionInterface(RoleButton) || isDirectSelectionMember("panel", "row", false) {
		t.Fatal("unexpected selection exposure")
	}
	if _, _, ok := selectActionForNode(nil, "listbox", false); ok {
		t.Fatal("nil selectActionForNode must fail")
	}
	if _, _, ok := selectActionForNode(&platform.AXNode{Role: "option", Disabled: true}, "listbox", false); ok {
		t.Fatal("disabled selectActionForNode must fail")
	}
	if _, _, ok := selectActionForNode(&platform.AXNode{Role: "option"}, "listbox", false); ok {
		t.Fatal("actionless selectActionForNode must fail")
	}
	if _, _, ok := selectActionForNode(&platform.AXNode{Role: "option", Actions: []string{"press"}}, "listbox", false); ok {
		t.Fatal("option must not treat press as selection")
	}
	if act, already, ok := selectActionForNode(&platform.AXNode{Role: "row", Actions: []string{"press"}}, "table", false); !ok || already || act != "press" {
		t.Fatalf("table row press selection = (%q, %v, %v), want press", act, already, ok)
	}
	if _, _, ok := deselectActionForNode(nil); ok {
		t.Fatal("nil deselectActionForNode must fail")
	}
	if _, _, ok := deselectActionForNode(&platform.AXNode{Role: "option", Selected: true, Disabled: true, Actions: []string{"deselect"}}); ok {
		t.Fatal("disabled deselectActionForNode must fail")
	}
	if _, _, ok := deselectActionForNode(&platform.AXNode{Role: "option", Selected: true}); ok {
		t.Fatal("actionless deselectActionForNode must fail")
	}
	if _, ok := tableFlatIndex(math.MaxInt32-1, 0, math.MaxInt32, 2); ok {
		t.Fatal("tableFlatIndex overflow must fail")
	}
	if got := collectDirectSelectableChildren(nil, nil); got != nil {
		t.Fatalf("collectDirectSelectableChildren(nil) = %v", got)
	}
	// Cycle, flattened group, retained wrapper, and depth-limit handling in collectDirectSelectableChildren.
	opt := &platform.AXNode{ID: "o1", Role: "option", Checked: -1}
	flat := &platform.AXNode{ID: "", Role: "group", Checked: -1, Children: []*platform.AXNode{opt, nil, {Role: "webview"}}}
	flat.Children = append(flat.Children, flat) // cycle
	lb := &platform.AXNode{ID: "lb", Role: "listbox", Checked: -1, Children: []*platform.AXNode{flat}}
	if got := collectDirectSelectableChildren(lb, nil); len(got) != 1 || got[0] != opt {
		t.Fatalf("collectDirectSelectableChildren(flat+cycle) = %v", got)
	}
	// Table passed with tp==nil auto-plans and skips retained wrappers (group/rowgroup/scrollarea)
	// plus header rows while passing through neutral wrappers and DataList.
	dataRow := &platform.AXNode{ID: "dr", Role: "row", Checked: -1}
	hdrRow := &platform.AXNode{ID: "hr", Role: "row", Checked: -1, Children: []*platform.AXNode{{Role: "columnheader", Checked: -1}}}
	retGrp := &platform.AXNode{ID: "rw", Role: "group", Label: "Wrap", Checked: -1, Children: []*platform.AXNode{{ID: "wr", Role: "row", Checked: -1}}}
	retRG := &platform.AXNode{ID: "rrg", Role: "rowgroup", Label: "Section", Checked: -1, Children: []*platform.AXNode{{ID: "wrg", Role: "row", Checked: -1}}}
	retSc := &platform.AXNode{ID: "rsc", Role: "scrollarea", Label: "Viewport", Scroller: true, Checked: -1, Children: []*platform.AXNode{{ID: "wsc", Role: "row", Checked: -1}}}
	dataList := &platform.AXNode{ID: "dl", Role: "list", Checked: -1, Children: []*platform.AXNode{dataRow}}
	neutralSc := &platform.AXNode{ID: "nsc", Role: "scrollarea", Scroller: true, Checked: -1, Children: []*platform.AXNode{dataList}}
	tbl := &platform.AXNode{ID: "t", Role: "table", Checked: -1, Children: []*platform.AXNode{hdrRow, neutralSc, retGrp, retRG, retSc}}
	if got := collectDirectSelectableChildren(tbl, nil); len(got) != 1 || got[0] != dataRow {
		t.Fatalf("collectDirectSelectableChildren(table) = %v, want [dataRow]", got)
	}
	// Depth overflow returns cleanly.
	var deep []*platform.AXNode
	walkDirectSelectable("listbox", []*platform.AXNode{opt}, nil, nil, maxTreeDepth+1, map[*platform.AXNode]struct{}{}, &deep)
	if len(deep) != 0 {
		t.Fatalf("expected depth cutoff, got %v", deep)
	}
	// registerTableRow/buildTableCell defensive guards.
	if registerTableRow(treeParentCtx{}, opt, 1) {
		t.Fatal("non-row registerTableRow must be false")
	}
	tb := newPubTableBuilder(planTablePtr(tbl), false)
	tp := planTablePtr(tbl)
	badRow := &platform.AXNode{ID: "br", Role: "row", Checked: -1}
	if registerTableRow(treeParentCtx{tableBuilder: tb, tablePlan: tp}, badRow, 2) {
		t.Fatal("unplanned row registerTableRow must be false")
	}
	if buildTableCell(treeParentCtx{}, opt, 3) != nil {
		t.Fatal("non-cell buildTableCell must be nil")
	}
	if got := tableOwnerRef(&winSnapshot{nodes: map[uint64]*pubNode{}}, ":1.1", 99); got != nullRef {
		t.Fatalf("tableOwnerRef missing = %+v, want nullRef", got)
	}

	// Synthetic router snapshot checks covering InvalidArgs, UnknownInterface, UnknownObject,
	// missing target nodes, terminated submit, submit failure, and batch failure branches.
	var snapPtr atomic.Pointer[busSnapshot]
	q := newEpochWriteQueue(1, 5)
	tblPub := &pubNode{
		id: 1, incarnation: 1, actionNodeID: "t", rawRole: "table", role: RoleTable,
		ifaces: ifaceAccessible | ifaceComponent | ifaceTable | ifaceSelection,
		table: &pubTable{
			nRows: 2, nCols: 2,
			cellsByPos:  map[cellCoord]uint64{{row: 0, col: 0}: 999}, // dangling node ID
			indexToCell: map[int32]cellCoord{0: {row: 0, col: 0}},
			rowsByIdx:   map[int32]pubTableRow{1: {nodeID: 999, rowIdx: 1}},
			colHeaders:  map[int32]uint64{0: 999},
		},
		selection: &pubSelection{selectedChildIndices: []int32{0}, multiselectable: true},
		children:  []uint64{999},
	}
	cellPub := &pubNode{
		id: 2, incarnation: 1, rawRole: "cell", role: RoleTableCell,
		ifaces:    ifaceAccessible | ifaceComponent | ifaceTableCell,
		tableCell: &pubTableCell{tableNodeID: 999, row: 0, col: 0, rowSpan: 1, colSpan: 1},
	}
	plainPub := &pubNode{id: 3, incarnation: 1, rawRole: "button", role: RoleButton, ifaces: ifaceAccessible | ifaceComponent}
	ws := &winSnapshot{winID: 1, winEpoch: 5, pubEpoch: 1, queue: q, nodes: map[uint64]*pubNode{1: tblPub, 2: cellPub, 3: plainPub}}
	snapPtr.Store(&busSnapshot{connGen: 1, windows: map[uint64]*winSnapshot{5: ws}})
	r := newConnRouter(1, &snapPtr, nil, 30*time.Millisecond, func() {})
	r.setBusName(":1.1")
	tblObj := routedObject{router: r, path: formatNodePath(5, 1), kind: pathWindowNode, winEpoch: 5, nodeID: 1, ifaces: tblPub.ifaces}
	cellObj := routedObject{router: r, path: formatNodePath(5, 2), kind: pathWindowNode, winEpoch: 5, nodeID: 2, ifaces: cellPub.ifaces}
	plainObj := routedObject{router: r, path: formatNodePath(5, 3), kind: pathWindowNode, winEpoch: 5, nodeID: 3, ifaces: plainPub.ifaces}
	missingObj := routedObject{router: r, path: formatNodePath(5, 404), kind: pathWindowNode, winEpoch: 5, nodeID: 404}

	assertFalse := func(label string, out []any, err error) {
		t.Helper()
		if err != nil || len(out) == 0 {
			t.Fatalf("%s = (%v, %v), want false", label, out, err)
		}
		v, ok := out[0].(bool)
		if !ok || v {
			t.Fatalf("%s = (%v, %v), want false", label, out, err)
		}
	}
	// Dangling node IDs and empty selection/header cases return safe fallbacks.
	out, err := r.handleTable(tblObj, "GetRowColumnExtentsAtIndex", []any{int32(0)})
	assertFalse("dangling extents", out, err)
	if out, err := r.handleTable(tblObj, "GetSelectedRows", nil); err != nil || len(out[0].([]int32)) != 0 {
		t.Fatalf("empty GetSelectedRows = (%v, %v)", out, err)
	}
	if out, err := r.handleTable(tblObj, "GetColumnHeader", []any{int32(1)}); err != nil || out[0] != nullRef {
		t.Fatalf("missing col header within bounds = (%v, %v)", out, err)
	}
	// cellsByPos hit whose tableFlatIndex fails returns -1.
	tblPub.table.cellsByPos[cellCoord{row: 2, col: 0}] = 999
	if out, err := r.handleTable(tblObj, "GetIndexAt", []any{int32(2), int32(0)}); err != nil || out[0] != int32(-1) {
		t.Fatalf("out-of-bounds materialized GetIndexAt = (%v, %v)", out, err)
	}
	// Live table with missing column header for cell.col returns empty slice.
	cellPub.tableCell.tableNodeID = 1
	cellPub.tableCell.col = 1
	if out, err := r.handleTableCell(cellObj, "GetColumnHeaderCells", nil); err != nil || len(out[0].([]objectRef)) != 0 {
		t.Fatalf("missing table cell header = (%v, %v)", out, err)
	}
	cellPub.tableCell.tableNodeID = 999
	cellPub.tableCell.col = 0
	if out, err := r.handleTableCell(cellObj, "GetColumnHeaderCells", nil); err != nil || len(out[0].([]objectRef)) != 0 {
		t.Fatalf("dangling table cell header = (%v, %v)", out, err)
	}
	if out, err := r.handleSelection(tblObj, "GetSelectedChild", []any{int32(0)}); err != nil || out[0] != nullRef {
		t.Fatalf("dangling child GetSelectedChild = (%v, %v), want nullRef", out, err)
	}
	// Live child node returns valid objectRef.
	tblPub.children = []uint64{3}
	if out, err := r.handleSelection(tblObj, "GetSelectedChild", []any{int32(0)}); err != nil || out[0] == nullRef {
		t.Fatalf("live child GetSelectedChild = (%v, %v), want objectRef", out, err)
	}
	tblPub.children = []uint64{999}
	// Out-of-bounds childIdx stored inside selectedChildIndices returns nullRef.
	tblPub.selection.selectedChildIndices = []int32{5}
	if out, err := r.handleSelection(tblObj, "GetSelectedChild", []any{int32(0)}); err != nil || out[0] != nullRef {
		t.Fatalf("OOB childIdx GetSelectedChild = (%v, %v)", out, err)
	}
	// Invalid args and unknown methods/interfaces/objects across all 3 handlers.
	for _, m := range []string{"GetAccessibleAt", "GetIndexAt", "GetRowAtIndex", "GetColumnAtIndex", "GetRowColumnExtentsAtIndex", "GetRowDescription", "GetColumnDescription", "GetRowExtentAt", "GetColumnExtentAt", "GetRowHeader", "GetColumnHeader", "GetSelectedRows", "GetSelectedColumns", "IsRowSelected", "IsColumnSelected", "IsSelected", "AddColumnSelection", "RemoveColumnSelection"} {
		if _, err := r.handleTable(tblObj, m, []any{"bad", "bad", "bad"}); dbusErrName(err) != errInvalidArgs {
			t.Fatalf("handleTable(%s) bad args = %v", m, err)
		}
	}
	if _, err := r.handleTable(tblObj, "NoSuch", nil); dbusErrName(err) != errUnknownMethod {
		t.Fatalf("handleTable unknown method err = %v", err)
	}
	if _, err := r.handleTable(missingObj, "GetSelectedRows", nil); dbusErrName(err) != errUnknownObject {
		t.Fatalf("handleTable missing obj err = %v", err)
	}
	if _, err := r.handleTable(plainObj, "GetSelectedRows", nil); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("handleTable plain obj err = %v", err)
	}
	if _, err := r.handleTableCell(cellObj, "GetRowColumnSpan", []any{int32(1)}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleTableCell bad args = %v", err)
	}
	if _, err := r.handleTableCell(cellObj, "NoSuch", nil); dbusErrName(err) != errUnknownMethod {
		t.Fatalf("handleTableCell unknown method = %v", err)
	}
	if _, err := r.handleTableCell(missingObj, "GetRowColumnSpan", nil); dbusErrName(err) != errUnknownObject {
		t.Fatalf("handleTableCell missing obj = %v", err)
	}
	if _, err := r.handleTableCell(plainObj, "GetRowColumnSpan", nil); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("handleTableCell plain obj = %v", err)
	}
	if _, err := r.handleSelection(tblObj, "GetSelectedChild", []any{"bad"}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleSelection bad args = %v", err)
	}
	if _, err := r.handleSelection(tblObj, "IsChildSelected", []any{"bad"}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleSelection IsChildSelected bad args = %v", err)
	}
	if _, err := r.handleSelection(tblObj, "NoSuch", nil); dbusErrName(err) != errUnknownMethod {
		t.Fatalf("handleSelection unknown method = %v", err)
	}
	if _, err := r.handleSelection(missingObj, "IsChildSelected", []any{int32(0)}); dbusErrName(err) != errUnknownObject {
		t.Fatalf("handleSelection missing obj = %v", err)
	}
	if _, err := r.handleSelection(plainObj, "IsChildSelected", []any{int32(0)}); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("handleSelection plain obj = %v", err)
	}
	// Invalid args / missing / plain / bad type on handleTableWrite & handleSelectionWrite.
	if _, err := r.handleTableWrite(tblObj, "AddRowSelection", callEnvelope{body: []any{"bad"}}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleTableWrite bad args = %v", err)
	}
	if _, err := r.handleSelectionWrite(tblObj, "SelectAll", callEnvelope{body: []any{int32(1)}}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleSelectionWrite SelectAll bad args = %v", err)
	}
	if _, err := r.handleSelectionWrite(tblObj, "SelectChild", callEnvelope{body: []any{"bad"}}); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("handleSelectionWrite SelectChild bad args = %v", err)
	}
	// Cover hasPending=false, unknown obj, unknown iface, and parseRowColArgs single-arg/non-int.
	if _, _, err := parseRowColArgs([]any{int32(1), "bad"}, "GetIndexAt"); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("parseRowColArgs bad type = %v", err)
	}
	if _, err := parseInt32Arg([]any{int32(1), int32(2)}, "GetRowAtIndex"); dbusErrName(err) != errInvalidArgs {
		t.Fatalf("parseInt32Arg bad len = %v", err)
	}
	out, err = r.handleTableWrite(tblObj, "AddRowSelection", callEnvelope{body: []any{int32(1)}})
	assertFalse("no pending table write", out, err)
	out, err = r.handleSelectionWrite(tblObj, "SelectAll", callEnvelope{})
	assertFalse("no pending selection write", out, err)
	if isSelectionWriteMethod("GetSelectedChild") {
		t.Fatal("GetSelectedChild must not be a write method")
	}
	reserveEnv := func(method string, body []any) callEnvelope {
		msg := &dbus.Message{
			Type: dbus.TypeMethodCall,
			Headers: map[dbus.HeaderField]dbus.Variant{
				dbus.FieldPath:      dbus.MakeVariant(tblObj.path),
				dbus.FieldInterface: dbus.MakeVariant(selectionIface),
				dbus.FieldMember:    dbus.MakeVariant(method),
			},
			Body: body,
		}
		seq, slot, ok := q.reserve()
		if !ok {
			t.Fatal("reserve failed")
		}
		r.pendingMu.Lock()
		r.pending[msg] = pendingWrite{queue: q, seq: seq, slot: slot}
		r.pendingMu.Unlock()
		return callEnvelope{msg: msg, body: body}
	}
	if _, err := r.handleTableWrite(missingObj, "AddRowSelection", reserveEnv("AddRowSelection", []any{int32(1)})); dbusErrName(err) != errUnknownObject {
		t.Fatalf("handleTableWrite missing obj = %v", err)
	}
	if _, err := r.handleTableWrite(plainObj, "AddRowSelection", reserveEnv("AddRowSelection", []any{int32(1)})); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("handleTableWrite plain obj = %v", err)
	}
	if _, err := r.handleSelectionWrite(missingObj, "SelectAll", reserveEnv("SelectAll", nil)); dbusErrName(err) != errUnknownObject {
		t.Fatalf("handleSelectionWrite missing obj = %v", err)
	}
	if _, err := r.handleSelectionWrite(plainObj, "SelectAll", reserveEnv("SelectAll", nil)); dbusErrName(err) != errUnknownInterface {
		t.Fatalf("handleSelectionWrite plain obj = %v", err)
	}
	out, err = r.handleSelectionWrite(tblObj, "SelectAll", reserveEnv("SelectAll", nil))
	assertFalse("postDrain nil handleSelectionWrite", out, err)
	r.postDrain = func(uint64, *epochWriteQueue) {}
	out, err = r.handleTableWrite(tblObj, "AddRowSelection", reserveEnv("AddRowSelection", []any{int32(1)}))
	assertFalse("dangling row write", out, err)
	out, err = r.handleSelectionWrite(tblObj, "DeselectSelectedChild", reserveEnv("DeselectSelectedChild", []any{int32(9)}))
	assertFalse("OOB DeselectSelectedChild", out, err)
	out, err = r.handleSelectionWrite(tblObj, "DeselectChild", reserveEnv("DeselectChild", []any{int32(9)}))
	assertFalse("OOB DeselectChild", out, err)
	// Cover submitBoolWrite failing submit (retired queue) and terminated after submit.
	seqFail, slotFail, _ := q.reserve()
	q.retire()
	submitted := false
	out, err = r.submitBoolWrite(pendingWrite{queue: q, seq: seqFail, slot: slotFail}, ws, writeRequest{}, &submitted, "SelectAll")
	assertFalse("retired submitBoolWrite", out, err)
	qLive := newEpochWriteQueue(1, 6)
	seqTerm, slotTerm, _ := qLive.reserve()
	r.terminated.Store(true)
	submitted = false
	out, err = r.submitBoolWrite(pendingWrite{queue: qLive, seq: seqTerm, slot: slotTerm}, ws, writeRequest{}, &submitted, "SelectAll")
	assertFalse("terminated submitBoolWrite", out, err)
	// Cover getTableProperty/getTableCellProperty/getSelectionProperty missing property errors.
	if _, err := getTableProperty(tblPub, "Nope"); dbusErrName(err) != errUnknownProperty {
		t.Fatalf("getTableProperty unknown = %v", err)
	}
	if _, err := getTableCellProperty(ws, ":1.1", cellPub, "Nope"); dbusErrName(err) != errUnknownProperty {
		t.Fatalf("getTableCellProperty unknown = %v", err)
	}
	if _, err := getSelectionProperty(tblPub, "Nope"); dbusErrName(err) != errUnknownProperty {
		t.Fatalf("getSelectionProperty unknown = %v", err)
	}
	// Cover valid table cell properties with a live table node and missing Table owner.
	tblPub.tableCell = &pubTableCell{tableNodeID: 1, row: 0, col: 0, rowSpan: 1, colSpan: 1}
	if ref := tableOwnerRef(ws, ":1.1", 1); ref.Path != formatNodePath(5, 1) {
		t.Fatalf("tableOwnerRef(1) = %+v", ref)
	}
	// Cover isTableCellSelected when cell itself is selected.
	if !isTableCellSelected(tblPub.table, &pubNode{selected: true}, 0) {
		t.Fatal("selected cell must report true")
	}
	// Cover tableColumnHeaderNode negative col.
	if tableColumnHeaderNode(ws, tblPub.table, -1) != nil {
		t.Fatal("negative col header must be nil")
	}
}

func TestTableAndSelectionBatchErrorBranches(t *testing.T) {
	// Exercise adapter-level early false and errFailed branches on synthetic WindowAdapter.
	mgr := newBusManager(busManagerConfig{onExternal: func() {}})
	rec := &actionValueRecorder{}
	a := &WindowAdapter{
		mgr: mgr, winID: 1, order: 1, handler: rec,
		winEpoch: 1, pubEpoch: 1, active: true,
	}
	lb := &platform.AXNode{
		ID: "lb", Role: "listbox", Multiselectable: true, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "dis", Role: "option", Disabled: true, Checked: -1, Actions: []string{"select"}},
		},
	}
	root := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{lb}}
	a.root = root
	_, a.byKey, _ = buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, nil, &mgr.nextID, &mgr.nextIncarnation)
	lbEntry := a.byKey[nodeKey{hasRawID: true, rawID: "lb"}]
	q := newEpochWriteQueue(1, 1)
	run := func(req writeRequest) writeResult {
		seq, slot, _ := q.reserve()
		q.submit(seq, req)
		q.drainReady()
		a.executeWriteSlot(q, slot)
		return <-slot.resultCh
	}
	// Plan fails when a member is disabled -> outcomeFalse (zero side effects).
	res := run(writeRequest{kind: writeSelectAll, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)})
	if res.status != outcomeFalse {
		t.Fatalf("disabled member SelectAll = %+v, want outcomeFalse", res)
	}
	// Already-at-goal batch (empty planned list) -> outcomeTrue.
	lb.Children = []*platform.AXNode{{ID: "done", Role: "option", Selected: true, Checked: -1, Actions: []string{"deselect"}}}
	_, a.byKey, _ = buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, a.byKey, &mgr.nextID, &mgr.nextIncarnation)
	if res := run(writeRequest{kind: writeSelectAll, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)}); res.status != outcomeTrue {
		t.Fatalf("empty planned SelectAll = %+v, want outcomeTrue", res)
	}
	// Member identity/action drift before dispatch triggers errFailed.
	itemA := &platform.AXNode{ID: "a", Role: "option", Checked: -1, Actions: []string{"select"}}
	itemB := &platform.AXNode{ID: "b", Role: "option", Checked: -1, Actions: []string{"select"}}
	lb.Children = []*platform.AXNode{itemA, itemB}
	_, a.byKey, _ = buildWindowSnapshot(1, 1, 1, 1, root, true, 1, false, image.Rectangle{}, a.byKey, &mgr.nextID, &mgr.nextIncarnation)
	rec.onAction = func(id, _ string) {
		if id == "a" {
			itemB.Actions = []string{"press"} // action drifted while still unselected
		}
	}
	if res := run(writeRequest{kind: writeSelectAll, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)}); res.errName != errFailed {
		t.Fatalf("drifted actions SelectAll = %+v, want errFailed", res)
	}
	rec.onAction = func(id, _ string) {
		if id == "a" {
			itemB.Role = "button" // identity drifted
		}
	}
	itemB.Actions = []string{"select"}
	if res := run(writeRequest{kind: writeSelectAll, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)}); res.errName != errFailed {
		t.Fatalf("drifted identity SelectAll = %+v, want errFailed", res)
	}
	// Also test ClearSelection when already empty (idempotent true) and missing action (false).
	itemB.Role = "option"
	itemA.Selected = false
	itemB.Selected = false
	rec.onAction = nil
	if res := run(writeRequest{kind: writeClearSelection, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)}); res.status != outcomeTrue {
		t.Fatalf("empty ClearSelection = %+v, want outcomeTrue", res)
	}
	itemA.Selected = true
	itemA.Actions = nil
	if res := run(writeRequest{kind: writeClearSelection, pubEpoch: 1, winEpoch: 1, nodeID: lbEntry.id, incarnation: lbEntry.incarnation, actionNodeID: "lb", fp: captureFingerprint(lb)}); res.status != outcomeFalse {
		t.Fatalf("missing deselect ClearSelection = %+v, want outcomeFalse", res)
	}
	// Test non-zero index/row lookup on table flat index valid path for completeness.
	if idx, ok := tableFlatIndex(1, 2, 3, 4); !ok || idx != 6 {
		t.Fatalf("tableFlatIndex(1,2,3,4) = (%d,%v)", idx, ok)
	}

	// Neutral table wrapper with Multiselectable:true propagates StateMultiselectable
	// to the table container and unlocks SelectAll while eliding the neutral wrapper.
	mwTbl := &platform.AXNode{
		ID: "mw-tbl", Role: "table", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "mw-grp", Role: "group", Multiselectable: true, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "mw-r0", Role: "row", Checked: -1, Actions: []string{"select"}},
					{ID: "mw-r1", Role: "row", Checked: -1, Actions: []string{"select"}},
				},
			},
		},
	}
	mwRoot := &platform.AXNode{ID: "mw-win", Role: "window", Checked: -1, Children: []*platform.AXNode{mwTbl}}
	a.root = mwRoot
	rec.actions = nil
	mwSnap, mwKeys, _ := buildWindowSnapshot(1, 1, 2, 1, mwRoot, true, 1, false, image.Rectangle{}, nil, &mgr.nextID, &mgr.nextIncarnation)
	a.byKey = mwKeys
	a.pubEpoch = 2
	if findPubByID(mwSnap, "mw-grp") != nil {
		t.Fatal("neutral multiselectable table wrapper was not elided")
	}
	mwTblPub := findPubByID(mwSnap, "mw-tbl")
	if mwTblPub == nil || !hasStateBit(mwTblPub.states, StateMultiselectable) {
		t.Fatalf("table did not inherit StateMultiselectable from neutral wrapper: %+v", mwTblPub)
	}
	mwTblEntry := a.byKey[nodeKey{hasRawID: true, rawID: "mw-tbl"}]
	if res := run(writeRequest{kind: writeSelectAll, pubEpoch: 2, winEpoch: 1, nodeID: mwTblEntry.id, incarnation: mwTblEntry.incarnation, actionNodeID: "mw-tbl", fp: captureFingerprint(mwTbl)}); res.status != outcomeTrue {
		t.Fatalf("table SelectAll via neutral wrapper multiselectable = %+v, want outcomeTrue", res)
	}
	if !reflect.DeepEqual(rec.actions, []string{"mw-r0:select", "mw-r1:select"}) {
		t.Fatalf("table SelectAll actions = %v, want [mw-r0:select mw-r1:select]", rec.actions)
	}
}

func condStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}
