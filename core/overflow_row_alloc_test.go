//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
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

	// 1. Steady sibling repaint with 10 states + 20 collapsed items -> 0 allocs/op and 0 extra layouts.
	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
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
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("steady repaint caused extra renders/layouts: renders %d->%d layouts %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}

	// 2. Same-partition width tweak (105 <-> 108, still 2 items fit + 20 collapsed) -> 0 allocs/op.
	for range 5 {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		pipe.runSyncFrame(rootEl, w, 400, 1)
	}
	allocsResize := testing.AllocsPerRun(50, func() {
		widthToggle = !widthToggle
		w := float32(105)
		if widthToggle {
			w = 108
		}
		pipe.runSyncFrame(rootEl, w, 400, 1)
	})
	if allocsResize != 0 {
		t.Fatalf("same-partition width tweak allocs = %.2f, want 0", allocsResize)
	}
	if got := states[0].PeekOverflowCount(); got != collapsedGoal {
		t.Fatalf("states[0] collapsed drifted to %d, want %d", got, collapsedGoal)
	}
}
