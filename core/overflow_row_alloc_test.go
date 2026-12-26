//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
)

func TestOverflowRowSteadyFrameZeroAllocs(t *testing.T) {
	// Not parallel: testing.AllocsPerRun measures heap allocations globally.
	const (
		stateCount    = 10
		collapsedGoal = 20
		itemCount     = 22
	)
	states := make([]*OverflowState, stateCount)
	for i := range states {
		states[i] = NewOverflowState()
	}
	sibPaint := NewState(float32(0.5))
	itemStyle := NewStyle().Width(40).Height(20).Build()
	trigStyle := NewStyle().Width(20).Height(20).Build()
	row0Items := make([]OverflowItemSpec, itemCount)
	for i := range itemCount {
		row0Items[i] = OverflowItemSpec{
			Kind:     OverflowItemNormal,
			Priority: itemCount - i,
			Child:    Div().Style(itemStyle),
		}
	}

	children := make([]Element, 0, stateCount+1)
	// Row 0: 22 items of 40px in 105px row -> 2 items fit + 20px trigger = 100px -> 20 items collapsed.
	children = append(children, OverflowRow(OverflowRowSpec{
		Items:           row0Items,
		OverflowTrigger: Div().Style(trigStyle),
		State:           states[0],
	}).Style(NewStyle().WidthPercent(100).Height(24).Build()))
	// Rows 1..9: 9 more independent OverflowStates, each with 1 collapsed item (40 + 20 trigger <= 65).
	for i := 1; i < stateCount; i++ {
		children = append(children, OverflowRow(OverflowRowSpec{
			Items: []OverflowItemSpec{
				{Priority: 2, Child: Div().Style(itemStyle)},
				{Priority: 1, Child: Div().Style(itemStyle)},
			},
			OverflowTrigger: Div().Style(trigStyle),
			State:           states[i],
		}).Style(NewStyle().Width(65).Height(24).Build()))
	}
	// Paint-only sibling for steady-state sibling repaint frame.
	children = append(children, Div().
		Style(NewStyle().Width(40).Height(20).Background(ColorSurface).Build()).
		Paint(PaintBindings{Opacity: sibPaint}))

	rootEl := Column(children...).Style(NewStyle().WidthPercent(100).HeightPercent(100).Build())
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 rootEl,
		Width:                105,
		Height:               400,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	if got := states[0].PeekOverflowCount(); got != collapsedGoal {
		t.Fatalf("states[0] collapsed = %d, want %d", got, collapsedGoal)
	}
	for i := 1; i < stateCount; i++ {
		if got := states[i].PeekOverflowCount(); got != 1 {
			t.Fatalf("states[%d] collapsed = %d, want 1", i, got)
		}
	}

	pipe := hc.win.pipeline
	opToggle := false
	widthToggle := false
	for range 5 {
		opToggle = !opToggle
		if opToggle {
			sibPaint.Set(0.6)
		} else {
			sibPaint.Set(0.4)
		}
		pipe.runSyncFrame(rootEl, 105, 400, 1)
	}

	// 1. Steady sibling repaint with 10 states + 20 collapsed items -> 0 allocs/op, 0 extra layouts, 0 layout cache bust.
	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	genBefore := pipe.tree.layout.Generation()
	allocsRepaint := testing.AllocsPerRun(50, func() {
		opToggle = !opToggle
		if opToggle {
			sibPaint.Set(0.6)
		} else {
			sibPaint.Set(0.4)
		}
		pipe.runSyncFrame(rootEl, 105, 400, 1)
	})
	if allocsRepaint != 0 {
		t.Fatalf("steady sibling repaint allocs = %.2f, want 0", allocsRepaint)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore || pipe.tree.layout.Generation() != genBefore {
		t.Fatalf("steady repaint caused extra renders/layouts/gen: renders %d->%d layouts %d->%d gen %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts, genBefore, pipe.tree.layout.Generation())
	}

	// 2. Same-partition viewport width tweak (105 <-> 108, still 2 items fit + 20 collapsed):
	//    (a) Full runSyncFrame net allocation delta vs an identical-topology plain Div baseline
	//        must be 0 allocs/op (any fixed allocations belong exclusively to M1.5-a11y's
	//        immutable SemanticTree snapshot rebuild on viewport/bounds change).
	//    (b) Direct OverflowRow Phase 3a + 3d hot path (runLayoutPhase + commitOverflowStates)
	//        must itself be strictly 0 allocs/op.
	baseItemStyle := NewStyle().Width(40).Height(20).Shrink(0).Build()
	baseTrigStyle := NewStyle().Width(20).Height(20).Shrink(0).Build()
	baseHiddenItemStyle := NewStyle().Width(40).Height(20).Hidden(true).Build()
	baseDivChildren := make([]Element, 0, itemCount+1)
	for i := range itemCount {
		if i < itemCount-collapsedGoal {
			baseDivChildren = append(baseDivChildren, Div().Style(baseItemStyle))
		} else {
			baseDivChildren = append(baseDivChildren, Div().Style(baseHiddenItemStyle))
		}
	}
	baseDivChildren = append(baseDivChildren, Div().Style(baseTrigStyle))
	baseRows := make([]Element, 0, stateCount+1)
	baseRows = append(baseRows, Div(baseDivChildren...).Style(NewStyle().Row().WidthPercent(100).Height(24).Build()))
	for i := 1; i < stateCount; i++ {
		baseRows = append(baseRows, Div(
			Div().Style(baseItemStyle),
			Div().Style(baseHiddenItemStyle),
			Div().Style(baseTrigStyle),
		).Style(NewStyle().Row().Width(65).Height(24).Build()))
	}
	baseSibPaint := NewState(float32(0.5))
	baseRows = append(baseRows, Div().
		Style(NewStyle().Width(40).Height(20).Background(ColorSurface).Build()).
		Paint(PaintBindings{Opacity: baseSibPaint}))
	baseRootEl := Column(baseRows...).Style(NewStyle().WidthPercent(100).HeightPercent(100).Build())
	hcBase := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 baseRootEl,
		Width:                105,
		Height:               400,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcBase.Close()
	basePipe := hcBase.win.pipeline

	for range 5 {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		basePipe.runSyncFrame(baseRootEl, w, 400, 1)
		pipe.runSyncFrame(rootEl, w, 400, 1)
	}
	baseWidthToggle := widthToggle
	allocsBaseResize := testing.AllocsPerRun(50, func() {
		baseWidthToggle = !baseWidthToggle
		w := float32(105)
		if baseWidthToggle {
			w = 108
		}
		basePipe.runSyncFrame(baseRootEl, w, 400, 1)
	})
	allocsResize := testing.AllocsPerRun(50, func() {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		pipe.runSyncFrame(rootEl, w, 400, 1)
	})
	if delta := allocsResize - allocsBaseResize; delta != 0 {
		t.Fatalf("same-partition width tweak net OverflowRow allocs = %.2f (overflow=%.2f baseline=%.2f), want 0",
			delta, allocsResize, allocsBaseResize)
	}

	rootNode := pipe.tree.rootNode()
	for range 2 {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		pipe.runLayoutPhase(rootNode, w, 400, 1, false)
		pipe.commitOverflowStates(rootNode)
	}
	hotLayoutsBefore := pipe.counters.Layouts
	allocsHotPath := testing.AllocsPerRun(50, func() {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		pipe.runLayoutPhase(rootNode, w, 400, 1, false)
		pipe.commitOverflowStates(rootNode)
	})
	if allocsHotPath != 0 {
		t.Fatalf("OverflowRow Phase 3a+3d hot path allocs = %.2f, want 0", allocsHotPath)
	}
	if pipe.counters.Layouts <= hotLayoutsBefore {
		t.Fatalf("expected Phase 3a layouts to run during hot-path alloc check: %d -> %d",
			hotLayoutsBefore, pipe.counters.Layouts)
	}
	if got := states[0].PeekOverflowCount(); got != collapsedGoal {
		t.Fatalf("states[0] collapsed drifted to %d, want %d", got, collapsedGoal)
	}

	// 3. P2-4: Explicit layout.Tree cache preservation proof under fixed viewport
	// (layout.Tree.Compute reuses caches when viewport availableSpace is unchanged).
	// Mutating only rowA's width runs full syncLayoutTreeWithToolbar + layout.Tree.Compute;
	// unchanged fixed-width rowB (with unsized Text leaf) must incur 0 leaf measurements and
	// ChangedSince == false.
	rowAW := NewState(float32(105))
	stA := NewOverflowState()
	stB := NewOverflowState()
	cacheLeafRef := NewRef()
	cacheRoot := Column(
		Func(func(cx *Cx) Element {
			return OverflowRow(OverflowRowSpec{
				Items:           row0Items,
				OverflowTrigger: Div().Style(trigStyle),
				State:           stA,
			}).Style(NewStyle().Width(rowAW.Get(cx)).Height(24).Build())
		}),
		OverflowRow(OverflowRowSpec{
			Items: []OverflowItemSpec{
				{Priority: 2, Child: Text("keep").Ref(cacheLeafRef).Style(NewStyle().Height(20).Build())},
				{Priority: 1, Child: Div().Style(itemStyle)},
			},
			OverflowTrigger: Div().Style(trigStyle),
			State:           stB,
		}).Style(NewStyle().Width(65).Height(24).Build()),
	).Style(NewStyle().WidthPercent(100).HeightPercent(100).Build())
	hcCache := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 cacheRoot,
		Width:                120,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcCache.Close()

	cachePipe := hcCache.win.pipeline
	cacheLeafID := cacheLeafRef.NodeID()
	rowBNode := cachePipe.tree.arena.resolve(stB.NodeID())
	if stA.PeekOverflowCount() != collapsedGoal || stB.PeekOverflowCount() != 1 {
		t.Fatalf("cache test initial counts = (%d, %d), want (%d, 1)",
			stA.PeekOverflowCount(), stB.PeekOverflowCount(), collapsedGoal)
	}
	// Warm up both widths under fixed viewport 120x120.
	rowAW.Set(108)
	hcCache.Frame()
	rowAW.Set(105)
	hcCache.Frame()

	leafMeasures := 0
	cachePipe.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		if id == cacheLeafID {
			leafMeasures++
		}
		return layout.Size[float32]{}, false
	}
	layoutsBeforeLocal := cachePipe.counters.Layouts
	genLocalBefore := cachePipe.tree.layout.Generation()
	for i := range 10 {
		if i%2 == 0 {
			rowAW.Set(108)
		} else {
			rowAW.Set(105)
		}
		hcCache.Frame()
	}
	cachePipe.tree.leafMeasureHook = nil
	if got := cachePipe.counters.Layouts - layoutsBeforeLocal; got != 10 {
		t.Fatalf("expected 10 incremental layout passes, got %d", got)
	}
	if leafMeasures != 0 {
		t.Fatalf("syncLayoutTreeWithToolbar busted layout.Tree cache on unchanged rowB leaf: measures = %d, want 0", leafMeasures)
	}
	if cachePipe.tree.layout.ChangedSince(rowBNode.layoutID, genLocalBefore) {
		t.Fatal("unchanged fixed-width rowB layout should not be marked changed during sibling rowA width tweak")
	}
	if stA.PeekOverflowCount() != collapsedGoal || stB.PeekOverflowCount() != 1 {
		t.Fatalf("cache test post counts = (%d, %d), want (%d, 1)",
			stA.PeekOverflowCount(), stB.PeekOverflowCount(), collapsedGoal)
	}
}
