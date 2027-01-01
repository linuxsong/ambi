package widgets

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/core"
)

func TestIsTabCloseKeyForOS(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		ev   core.KeyEvent
		goos string
		want bool
	}{
		{name: "delete_darwin", ev: core.KeyEvent{Key: core.KeyDelete}, goos: "darwin", want: true},
		{name: "delete_linux", ev: core.KeyEvent{Key: core.KeyDelete}, goos: "linux", want: true},
		{name: "delete_windows", ev: core.KeyEvent{Key: core.KeyDelete}, goos: "windows", want: true},
		{name: "delete_repeat_still_close_key", ev: core.KeyEvent{Key: core.KeyDelete, Repeat: true}, goos: "linux", want: true},
		{name: "backspace_darwin", ev: core.KeyEvent{Key: core.KeyBackspace}, goos: "darwin", want: true},
		{name: "backspace_linux", ev: core.KeyEvent{Key: core.KeyBackspace}, goos: "linux"},
		{name: "backspace_windows", ev: core.KeyEvent{Key: core.KeyBackspace}, goos: "windows"},
		{name: "delete_modified", ev: core.KeyEvent{Key: core.KeyDelete, Modifiers: core.ModifierShift}, goos: "darwin"},
		{name: "backspace_modified", ev: core.KeyEvent{Key: core.KeyBackspace, Modifiers: core.ModifierControl}, goos: "darwin"},
		{name: "other_key", ev: core.KeyEvent{Key: core.KeyEnter}, goos: "darwin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isTabCloseKeyForOS(tc.ev, tc.goos); got != tc.want {
				t.Fatalf("isTabCloseKeyForOS(%+v, %q) = %v, want %v", tc.ev, tc.goos, got, tc.want)
			}
		})
	}
}

func TestSplitR8CollapseCommitStateMachine(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		current splitCollapseCommit
		closed  bool
		want    splitCollapseCommit
	}{
		{name: "open_closing", current: splitCollapseOpen, closed: true, want: splitCollapseClosing},
		{name: "closing_closing", current: splitCollapseClosing, closed: true, want: splitCollapseClosing},
		{name: "closed_closed", current: splitCollapseClosed, closed: true, want: splitCollapseClosed},
		{name: "opening_closed", current: splitCollapseOpening, closed: true, want: splitCollapseClosed},
		{name: "open_open", current: splitCollapseOpen, want: splitCollapseOpen},
		{name: "closing_open", current: splitCollapseClosing, want: splitCollapseOpen},
		{name: "closed_opening", current: splitCollapseClosed, want: splitCollapseOpening},
		{name: "opening_opening", current: splitCollapseOpening, want: splitCollapseOpening},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := nextSplitCollapseCommit(tc.current, tc.closed); got != tc.want {
				t.Fatalf("nextSplitCollapseCommit(%v,%v)=%v, want %v", tc.current, tc.closed, got, tc.want)
			}
		})
	}
	for _, state := range []splitCollapseCommit{splitCollapseOpen, splitCollapseClosing, splitCollapseClosed, splitCollapseOpening} {
		wantGestureClosed := state == splitCollapseClosing || state == splitCollapseClosed
		wantCommittedClosed := state == splitCollapseClosed || state == splitCollapseOpening
		if state.gestureClosed() != wantGestureClosed || state.committedClosed() != wantCommittedClosed {
			t.Fatalf("state %v gesture/committed = %v/%v, want %v/%v", state, state.gestureClosed(), state.committedClosed(), wantGestureClosed, wantCommittedClosed)
		}
	}
}

func TestSplitR8PairAvailableBudget(t *testing.T) {
	t.Parallel()

	primary := paneProps{key: "p", kind: paneKindFixed, value: 50, minSize: 10, maxSize: 100, hasMaxSize: true}
	neighbor := paneProps{key: "n", kind: paneKindFlex, value: 1, minSize: 20}
	external := paneProps{key: "external", kind: paneKindFixed, value: 500, minSize: 40, maxSize: 80, hasMaxSize: true}
	collapsed := paneProps{key: "collapsed", kind: paneKindFixed, value: 70, minSize: 30, collapsible: true}
	externalFlex := paneProps{key: "external-flex", kind: paneKindFlex, value: 1, minSize: 25}
	props := splitViewProps{panes: []paneProps{primary, neighbor, external, collapsed, externalFlex}}
	comp := &splitComp{
		panes: map[string]splitPaneMemory{
			"collapsed": {savedCollapse: true, hasSavedCollapse: true},
		},
	}
	if budget, known := comp.pairAvailableBudget(&props, 0, 1); known || budget != 0 {
		t.Fatalf("unknown budget=(%v,%v), want (0,false)", budget, known)
	}
	comp.containerSize = core.Size{Width: 400, Height: 200}
	comp.hasContainerSize = true
	if budget, known := comp.pairAvailableBudget(&props, 0, 1); !known || budget != 271 {
		t.Fatalf("budget=(%v,%v), want (271,true)", budget, known)
	}
	comp.containerSize.Width = 100
	if budget, known := comp.pairAvailableBudget(&props, 0, 1); !known || budget != -29 {
		t.Fatalf("negative budget=(%v,%v), want (-29,true)", budget, known)
	}
	props.vertical = true
	comp.containerSize = core.Size{Width: 100, Height: 400}
	if budget, known := comp.pairAvailableBudget(&props, 0, 1); !known || budget != 271 {
		t.Fatalf("vertical budget=(%v,%v), want (271,true)", budget, known)
	}
}

func TestSplitR8SolveExchange(t *testing.T) {
	t.Parallel()

	fixedFixed := splitPairSnapshot{
		panes: [2]paneProps{
			{kind: paneKindFixed, minSize: 50, maxSize: 120, hasMaxSize: true},
			{kind: paneKindFixed, minSize: 50, maxSize: 100, hasMaxSize: true},
		},
		startPx:  [2]float32{100, 100},
		startVal: [2]float32{100, 100},
	}
	if next, result := solveExchange(fixedFixed, 110); result != splitChanged || next != [2]float32{110, 90} {
		t.Fatalf("finite Max exchange=(%v,%v), want ([110 90],Changed)", next, result)
	}
	if next, result := solveExchange(fixedFixed, 100); result != splitUnchanged || next != fixedFixed.startVal {
		t.Fatalf("unmoved exchange=(%v,%v)", next, result)
	}
	infeasible := fixedFixed
	infeasible.panes[0].minSize = 180
	if next, result := solveExchange(infeasible, 100); result != splitRejected || next != infeasible.startVal {
		t.Fatalf("infeasible exchange=(%v,%v)", next, result)
	}

	singleFlex := splitPairSnapshot{
		panes:   [2]paneProps{{kind: paneKindFixed, minSize: 60}, {kind: paneKindFlex, minSize: 40}},
		startPx: [2]float32{120, 180}, startVal: [2]float32{120, 7},
		weightPerPx: 0.05, flexCount: 1,
	}
	if next, result := solveExchange(singleFlex, 130); result != splitChanged || next != [2]float32{130, 7} {
		t.Fatalf("single-Flex exchange=(%v,%v), want weight preserved", next, result)
	}
	multiFlex := splitPairSnapshot{
		panes:   [2]paneProps{{kind: paneKindFlex}, {kind: paneKindFlex}},
		startPx: [2]float32{100, 200}, startVal: [2]float32{1, 2},
		weightPerPx: 0.01, flexCount: 2,
	}
	if next, result := solveExchange(multiFlex, 150); result != splitChanged || next != [2]float32{1.5, 1.5} {
		t.Fatalf("multi-Flex exchange=(%v,%v)", next, result)
	}
	unchangedFlex := multiFlex
	unchangedFlex.weightPerPx = 0
	if next, result := solveExchange(unchangedFlex, 150); result != splitUnchanged || next != unchangedFlex.startVal {
		t.Fatalf("weight-free exchange=(%v,%v), want native values unchanged", next, result)
	}
	protected := multiFlex
	protected.startVal = [2]float32{1, 0}
	if next, result := solveExchange(protected, 0); result != splitChanged || next != [2]float32{0, 3} {
		t.Fatalf("controlled last-positive exchange=(%v,%v), want ([0 3],Changed)", next, result)
	}
	protected.otherPositive = true
	if next, result := solveExchange(protected, 0); result != splitChanged || next != [2]float32{0, 3} {
		t.Fatalf("other-positive exchange=(%v,%v), want ([0 3],Changed)", next, result)
	}
}

func TestSplitR8SolveReopen(t *testing.T) {
	t.Parallel()

	snap := splitPairSnapshot{
		panes:     [2]paneProps{{kind: paneKindFixed, minSize: 60}, {kind: paneKindFixed, minSize: 40}},
		collapsed: [2]bool{true, false}, startPx: [2]float32{0, 100},
		startVal: [2]float32{100, 100}, budget: 394, budgetKnown: true,
	}
	if next, result := solveReopen(snap, 320); result != splitChanged || next != [2]float32{320, 74} {
		t.Fatalf("large reopen=(%v,%v), want ([320 74],Changed)", next, result)
	}
	if next, result := solveReopen(snap, 80); result != splitChanged || next != [2]float32{80, 100} {
		t.Fatalf("small reopen=(%v,%v), want ([80 100],Changed)", next, result)
	}
	if next, result := solveReopen(snap, 100); result != splitUnchanged || next != snap.startVal {
		t.Fatalf("unchanged reopen=(%v,%v)", next, result)
	}
	unknown := snap
	unknown.budgetKnown = false
	if next, result := solveReopen(unknown, 100); result != splitRejected || next != unknown.startVal {
		t.Fatalf("unknown-budget reopen=(%v,%v)", next, result)
	}
	infeasible := snap
	infeasible.budget = 90
	if next, result := solveReopen(infeasible, 100); result != splitRejected || next != infeasible.startVal {
		t.Fatalf("infeasible reopen=(%v,%v)", next, result)
	}
	collapsedNeighbor := snap
	collapsedNeighbor.collapsed[1] = true
	collapsedNeighbor.startVal[1] = 120
	if next, result := solveReopen(collapsedNeighbor, 80); result != splitChanged || next != [2]float32{80, 120} {
		t.Fatalf("collapsed-neighbor reopen=(%v,%v), want native memory preserved", next, result)
	}
	flexNeighbor := snap
	flexNeighbor.panes[1].kind = paneKindFlex
	flexNeighbor.startVal[1] = 5
	flexNeighbor.flexCount = 2
	if next, result := solveReopen(flexNeighbor, 80); result != splitChanged || next != [2]float32{80, 5} {
		t.Fatalf("Flex-neighbor reopen=(%v,%v), want weight preserved", next, result)
	}
	flexPrimary := snap
	flexPrimary.panes[0].kind = paneKindFlex
	if next, result := solveReopen(flexPrimary, 80); result != splitRejected || next != flexPrimary.startVal {
		t.Fatalf("Flex-primary reopen=(%v,%v), want Rejected", next, result)
	}
}

func TestSplitR8SolveReset(t *testing.T) {
	t.Parallel()

	fixedFixed := splitPairSnapshot{
		panes:     [2]paneProps{{kind: paneKindFixed, minSize: 60}, {kind: paneKindFixed, minSize: 40}},
		collapsed: [2]bool{true, true}, startVal: [2]float32{240, 180},
		initialVal: [2]float32{240, 180}, budget: 400, budgetKnown: true,
	}
	if next, result := solveReset(fixedFixed); result != splitChanged || next != [2]float32{240, 160} {
		t.Fatalf("Fixed+Fixed reset=(%v,%v), want ([240 160],Changed)", next, result)
	}
	infeasible := fixedFixed
	infeasible.budget = 99
	if next, result := solveReset(infeasible); result != splitRejected || next != infeasible.startVal {
		t.Fatalf("infeasible reset=(%v,%v)", next, result)
	}
	unknown := fixedFixed
	unknown.budgetKnown = false
	if next, result := solveReset(unknown); result != splitRejected || next != unknown.startVal {
		t.Fatalf("unknown-budget reset=(%v,%v)", next, result)
	}
	singleFlex := splitPairSnapshot{
		panes:    [2]paneProps{{kind: paneKindFixed, minSize: 60}, {kind: paneKindFlex, minSize: 40}},
		startVal: [2]float32{300, 7}, initialVal: [2]float32{120, 1},
		budget: 400, budgetKnown: true, flexCount: 1, weightPerPx: 0.05,
	}
	if next, result := solveReset(singleFlex); result != splitChanged || next != [2]float32{120, 7} {
		t.Fatalf("single-Flex reset=(%v,%v), weightPerPx must be ignored", next, result)
	}
	multiFlex := singleFlex
	multiFlex.startVal[1] = 5
	multiFlex.flexCount = 2
	if next, result := solveReset(multiFlex); result != splitChanged || next != [2]float32{120, 1} {
		t.Fatalf("multi-Flex reset=(%v,%v), want initial neighbor weight", next, result)
	}
	flexFlex := splitPairSnapshot{
		panes:    [2]paneProps{{kind: paneKindFlex}, {kind: paneKindFlex}},
		startVal: [2]float32{3, 5}, initialVal: [2]float32{1, 2}, flexCount: 2,
	}
	if next, result := solveReset(flexFlex); result != splitChanged || next != [2]float32{1, 2} {
		t.Fatalf("Flex+Flex reset=(%v,%v)", next, result)
	}
	protected := flexFlex
	protected.startVal = [2]float32{1, 0}
	protected.initialVal = [2]float32{}
	if next, result := solveReset(protected); result != splitUnchanged || next != [2]float32{1, 0} {
		t.Fatalf("protected Flex reset=(%v,%v)", next, result)
	}
	unchanged := flexFlex
	unchanged.startVal = unchanged.initialVal
	if next, result := solveReset(unchanged); result != splitUnchanged || next != unchanged.startVal {
		t.Fatalf("unchanged reset=(%v,%v)", next, result)
	}
	flexFixed := fixedFixed
	flexFixed.panes[0].kind = paneKindFlex
	if next, result := solveReset(flexFixed); result != splitRejected || next != flexFixed.startVal {
		t.Fatalf("Flex+Fixed reset=(%v,%v), want Rejected", next, result)
	}
}

func TestSplitR8DragStateShapeAndSequence(t *testing.T) {
	t.Parallel()

	dragType := reflect.ValueOf(splitDragState{}).Type()
	if fields := dragType.NumField(); fields != 5 {
		t.Fatalf("splitDragState fields=%d, want 5 responsibilities", fields)
	}
	if !reflect.ValueOf(splitDragShape{}).Type().Comparable() {
		t.Fatal("splitDragShape is not comparable")
	}
	comp := &splitComp{version: core.NewState(uint64(0))}
	for _, seq := range []uint64{41, 42} {
		comp.drag.session = pointerDragSession{active: true, seq: seq}
		comp.drag.progress.lastVal = [2]float32{10, 20}
		comp.finishDrag(nil)
		if comp.drag.session.active || comp.drag.session.seq != seq || comp.drag.progress.lastVal != [2]float32{} {
			t.Fatalf("finishDrag sequence/state = %+v/%v, want seq %d", comp.drag.session, comp.drag.progress, seq)
		}
	}
}

func TestTabMiddleDownRequiresMatchingPointer(t *testing.T) {
	t.Parallel()

	c := &tabsComp{}
	down := core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerPen, PointerID: 7,
		Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle,
	}
	if !c.handleTabMiddleClick(nil, down, "") || !c.middleDown.active {
		t.Fatal("empty refKey middle down was not recorded")
	}
	up := down
	up.Phase = core.PointerUp
	up.PointerID = 8
	if c.handleTabMiddleClick(nil, up, "") || !c.middleDown.active {
		t.Fatal("different pointer matched the pending empty refKey press")
	}
	cancel := down
	cancel.Phase = core.PointerCancel
	cancel.Button = core.PointerButtonNone
	if !c.handleTabMiddleClick(nil, cancel, "") || c.middleDown.active {
		t.Fatal("matching cancel did not clear the pending press")
	}
	c.middleDown.active = true
	c.OnUnmount()
	if c.middleDown.active {
		t.Fatal("unmount did not clear the pending press")
	}
}
