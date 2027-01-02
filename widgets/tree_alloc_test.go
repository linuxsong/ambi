//go:build !ambi_dev && !race

package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestTreeSteadyScrollZeroAllocs(t *testing.T) {
	m := makeBenchmarkTreeModel()
	ctrl := core.NewScrollController()
	rowCalls := 0
	h := dev.NewHeadless(widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
		rowCalls++
		return core.Text(it.label)
	}).ID("tree").RowHeight(40).Controller(ctrl).
		Expanded(func(string) bool { return true }).Element(),
		dev.WithSize(240, 240), dev.WithManualClock(), dev.WithVerifyIncremental(false))
	defer h.Close()

	// Prime off exact row boundary and warm double-buffered scenes.
	h.SendWheel(core.WheelEvent{Position: core.Point{X: 100, Y: 100}, Delta: core.Point{Y: 6}})
	h.Frame()
	for range 3 {
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 100, Y: 100}, Delta: core.Point{Y: 4}})
		h.Frame()
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 100, Y: 100}, Delta: core.Point{Y: -4}})
		h.Frame()
	}

	before := h.Counters()
	rootsBefore := m.rootsCalls
	childrenBefore := m.childrenCalls
	rowsBefore := rowCalls
	minY := ctrl.Info().Offset.Y
	maxY := minY
	var step float32 = 4

	allocs := testing.AllocsPerRun(50, func() {
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 100, Y: 100}, Delta: core.Point{Y: step}})
		h.Frame()
		y := ctrl.Info().Offset.Y
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
		step = -step
	})
	after := h.Counters()

	if maxY <= minY {
		t.Fatalf("steady scroll did not move offset: minY=%v maxY=%v", minY, maxY)
	}
	if after.Paints <= before.Paints {
		t.Fatalf("steady scroll did not repaint: paints %d -> %d", before.Paints, after.Paints)
	}
	if after.Renders != before.Renders {
		t.Fatalf("steady scroll triggered Renders: %d -> %d", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("steady scroll triggered Layouts: %d -> %d", before.Layouts, after.Layouts)
	}
	if m.rootsCalls != rootsBefore || m.childrenCalls != childrenBefore {
		t.Fatalf("steady scroll triggered flatten: roots %d->%d children %d->%d",
			rootsBefore, m.rootsCalls, childrenBefore, m.childrenCalls)
	}
	if rowCalls != rowsBefore {
		t.Fatalf("steady scroll triggered row callback: %d -> %d", rowsBefore, rowCalls)
	}
	if allocs != 0 {
		t.Fatalf("steady sub-row scroll allocs/op = %v, want 0", allocs)
	}
}

func TestTreeLocalInteractionSkipsFlatten(t *testing.T) {
	m := makeBenchmarkTreeModel()
	expanded := make([]string, len(m.roots))
	for i, r := range m.roots {
		expanded[i] = r.key
	}
	heightCalls := 0
	h := dev.NewHeadless(widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
		return core.Text(it.label).ID("cell-" + it.key)
	}).ID("tree").
		RowHeightAt(func(*treeItem) float32 {
			heightCalls++
			return 28
		}).
		DataVersion(1).
		DefaultExpanded(expanded...).
		SelectionMode(widgets.SelectionModeMultiple).
		Typeahead(func(it *treeItem) string { return it.label }).
		Element(),
		dev.WithSize(240, 240), dev.WithManualClock(), dev.WithVerifyIncremental(false))
	defer h.Close()

	focusTree(t, h)
	rootsBefore := m.rootsCalls
	childrenBefore := m.childrenCalls
	heightsBefore := heightCalls

	treeClickID(t, h, "cell-r0-c0", 0)
	h.Press(core.KeyDown)
	h.Press(core.KeyDown, core.ModifierShift)
	h.Press("r")

	if m.rootsCalls != rootsBefore || m.childrenCalls != childrenBefore {
		t.Fatalf("local interaction triggered flatten: roots %d->%d children %d->%d",
			rootsBefore, m.rootsCalls, childrenBefore, m.childrenCalls)
	}
	if heightCalls != heightsBefore {
		t.Fatalf("local interaction triggered RowHeightAt: %d -> %d", heightsBefore, heightCalls)
	}
}
