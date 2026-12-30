package chart

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

// TestActionHandlersInternal exercises the unexported chart.brush, chart.point,
// and chart.legend handler logic without importing ambi/dev (per D2-Q5).
// End-to-end action registration, semantic activate, and unmount-during-drag
// coverage live in interactive_test.go (package chart_test). Full ac.Invoke
// protocol tests wait for dev.Headless.Agent() (M1.8b-2).
func TestActionHandlersInternal(t *testing.T) {
	t.Run("action_descriptors", func(t *testing.T) {
		if brushAction.Name() != "chart.brush" || pointAction.Name() != "chart.point" || legendAction.Name() != "chart.legend" {
			t.Fatalf("unexpected action names: %q %q %q", brushAction.Name(), pointAction.Name(), legendAction.Name())
		}
	})

	t.Run("xy_brush_point_legend_handlers", func(t *testing.T) {
		ts := times(t0, time.Minute, 10)
		var brushed []Range
		xyComp := newXYComponentForTest()
		xyModel := resolveChart(t, Area(S("p50", wave(10, 0)), S("p99", wave(10, 1))).
			ID("chart").
			XTime(ts).
			Legend(Bottom).
			OnBrush(func(_ *core.Cx, r Range) { brushed = append(brushed, r) }))

		// Valid reversed RFC3339 + UnixMilli brush argument.
		if err := xyModel.agentBrush(nil, brushArg{
			From: json.RawMessage(`"` + ts[6].Format(time.RFC3339) + `"`),
			To:   json.RawMessage(jsonNumber(float64(ts[2].UnixMilli()))),
		}); err != nil {
			t.Fatalf("valid brush failed: %v", err)
		}
		if len(brushed) != 1 || !brushed[0].FromTime().Equal(ts[2]) || !brushed[0].ToTime().Equal(ts[6]) {
			t.Fatalf("brushed = %+v, want [%v, %v]", brushed, ts[2], ts[6])
		}
		if err := xyModel.agentBrush(nil, brushArg{
			From: json.RawMessage(`"yesterday"`),
			To:   json.RawMessage(`1`),
		}); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("invalid brush err = %v, want ErrInvalidInput", err)
		}

		// Point action handler valid + out of range.
		if err := xyComp.handlePointAction(nil, xyModel, 3); err != nil {
			t.Fatalf("valid point action failed: %v", err)
		}
		if st := xyComp.interact.Peek(); !st.keyed || st.keyIdx != 3 || st.hovering {
			t.Fatalf("point action state = %+v", st)
		}
		if err := xyComp.handlePointAction(nil, xyModel, 99); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("out-of-range point action err = %v, want ErrInvalidInput", err)
		}

		// Legend action handler valid + out of range.
		if err := xyComp.handleLegendAction(xyModel, 1); err != nil {
			t.Fatalf("valid legend action failed: %v", err)
		}
		if got := xyComp.hidden.Peek(); !got.hasHidden() || !got.hidden[0] || got.hidden[1] {
			t.Fatalf("legend action(1) should solo series 1, got %+v", got)
		}
		if err := xyComp.handleLegendAction(xyModel, 5); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("out-of-range legend action err = %v, want ErrInvalidInput", err)
		}

		// Empty XY chart error messages.
		emptyXY := &model{id: "empty"}
		if err := xyComp.handlePointAction(nil, emptyXY, 0); !errors.Is(err, core.ErrInvalidInput) || !strings.Contains(err.Error(), "has no points") {
			t.Fatalf("empty xy point action err = %v", err)
		}
		if err := xyComp.handleLegendAction(emptyXY, 0); !errors.Is(err, core.ErrInvalidInput) || !strings.Contains(err.Error(), "has no legend entries") {
			t.Fatalf("empty xy legend action err = %v", err)
		}
	})

	t.Run("category_brush_validation", func(t *testing.T) {
		var brushed []Range
		catModel := resolveChart(t, Bar(S("v", []float64{10, 20, 30})).
			ID("cats").
			XCategories([]string{"a", "b", "c"}).
			OnBrush(func(_ *core.Cx, r Range) { brushed = append(brushed, r) }))

		// Valid category name and integer index.
		if err := catModel.agentBrush(nil, brushArg{
			From: json.RawMessage(`"b"`),
			To:   json.RawMessage(`2`),
		}); err != nil {
			t.Fatalf("valid category brush failed: %v", err)
		}
		if !slices.Equal(brushed, []Range{{From: 1, To: 2}}) {
			t.Fatalf("brushed = %v, want [{1 2}]", brushed)
		}
		for _, bad := range []string{`0.5`, `"0.5"`, `-1`, `3`, `99`} {
			if err := catModel.agentBrush(nil, brushArg{
				From: json.RawMessage(bad),
				To:   json.RawMessage(`0`),
			}); !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("category brush %s err = %v, want ErrInvalidInput", bad, err)
			}
		}
		emptyCats := &model{id: "ec", kind: xCategory, onBrush: func(*core.Cx, Range) {}}
		if err := emptyCats.agentBrush(nil, brushArg{
			From: json.RawMessage(`0`),
			To:   json.RawMessage(`0`),
		}); !errors.Is(err, core.ErrInvalidInput) || !strings.Contains(err.Error(), "has no categories") {
			t.Fatalf("empty category brush err = %v", err)
		}
	})

	t.Run("pie_point_handler", func(t *testing.T) {
		pm, err := Pie(Slice("200", 90), Slice("500", 10)).ID("pie").freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		pieComp := newPieComponentForTest()
		if err := pieComp.handlePointAction(nil, pm, 1); err != nil {
			t.Fatalf("valid pie point action failed: %v", err)
		}
		if st := pieComp.interact.Peek(); !st.keyed || st.keyIdx != 1 || st.hovering {
			t.Fatalf("pie point action state = %+v", st)
		}
		if err := pieComp.handlePointAction(nil, pm, -1); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("negative pie point action err = %v, want ErrInvalidInput", err)
		}
		if err := pieComp.handlePointAction(nil, pm, 2); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("overflow pie point action err = %v, want ErrInvalidInput", err)
		}
		emptyPie := &pieModel{id: "empty-pie"}
		if err := pieComp.handlePointAction(nil, emptyPie, 0); !errors.Is(err, core.ErrInvalidInput) || !strings.Contains(err.Error(), "has no slices") {
			t.Fatalf("empty pie point action err = %v", err)
		}
	})
}

func TestXYAndPieDragCancelAndLegendToggleLogic(t *testing.T) {
	t.Run("xy_drag_cancel_and_clamp", func(t *testing.T) {
		comp := newXYComponentForTest()
		cur := xyInteractState{drag: dragActive, downX: 10, downY: 10, bx0: 10, bx1: 50, ax: 50, ay: 10}
		comp.interact.Set(cur)
		if !comp.interact.Peek().isBrushing() {
			t.Fatal("expected active drag >= clickSlop to report isBrushing()")
		}
		if !comp.handleEscapeKey(comp.interact.Peek()) {
			t.Fatal("Escape during active drag should be handled")
		}
		if got := comp.interact.Peek().drag; got != dragCancelled {
			t.Fatalf("drag = %v, want dragCancelled", got)
		}
		if comp.interact.Peek().isBrushing() {
			t.Fatal("cancelled drag must not report isBrushing()")
		}
		if !comp.cancelDrag() || comp.interact.Peek().drag != dragNone {
			t.Fatal("cancelDrag did not clear cancelled drag to dragNone")
		}
		if comp.cancelDrag() {
			t.Fatal("second cancelDrag should return false")
		}
		comp.interact.Set(xyInteractState{keyed: true, keyIdx: 1})
		if !comp.handleEscapeKey(comp.interact.Peek()) || comp.interact.Peek().keyed {
			t.Fatal("Escape did not clear keyed highlight")
		}
		if comp.handleEscapeKey(comp.interact.Peek()) {
			t.Fatal("Escape with idle state must return false")
		}
	})

	t.Run("legend_click_solo_unsolo_and_modifier_keep_one_visible", func(t *testing.T) {
		comp := newXYComponentForTest()
		m := resolveChart(t, Line(S("a", []float64{1}), S("b", []float64{2}), S("c", []float64{3})))

		comp.legendClick(m, 1, core.ModifierNone)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{true, false, true}) {
			t.Fatalf("solo 1 = %v, want [true false true]", got)
		}
		comp.legendClick(m, 1, core.ModifierNone)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{false, false, false}) {
			t.Fatalf("unsolo 1 = %v, want [false false false]", got)
		}
		comp.legendClick(m, 0, core.ModifierShift)
		comp.legendClick(m, 1, core.ModifierCommand)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{true, true, false}) {
			t.Fatalf("hide 0,1 = %v, want [true true false]", got)
		}
		comp.legendClick(m, 2, core.ModifierShift)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{true, true, false}) {
			t.Fatalf("must keep at least one visible: %v", got)
		}
		comp.legendClick(m, 0, core.ModifierCommand)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{false, true, false}) {
			t.Fatalf("show 0 = %v, want [false true false]", got)
		}
		comp.legendClick(m, 99, core.ModifierNone)
		if got := comp.hidden.Peek().hidden; !slices.Equal(got, []bool{false, true, false}) {
			t.Fatalf("out-of-range click mutated hidden state: %v", got)
		}
	})

	t.Run("xy_and_pie_state_clamp_and_cancel_press", func(t *testing.T) {
		st := (xyInteractState{hovering: true, hoverIdx: 5, hoverBucketLayer: 2, keyed: true, keyIdx: 4}).clampToCount(2)
		if st.hovering || st.keyed || st.hoverBucketLayer != 0 {
			t.Fatalf("xy clampToCount failed: %+v", st)
		}
		pst := (pieInteractState{hovering: true, hoverIdx: 5, keyed: true, keyIdx: 4}).clampToCount(2)
		if pst.hovering || pst.keyed {
			t.Fatalf("pie clampToCount failed: %+v", pst)
		}
		pc := newPieComponentForTest()
		if pc.cancelPress() {
			t.Fatal("idle pie cancelPress should return false")
		}
		pc.interact.Set(pieInteractState{press: pressActive})
		if !pc.cancelPress() || pc.interact.Peek().press != pressNone {
			t.Fatal("active pie cancelPress failed")
		}
		pc.interact.Set(pieInteractState{press: pressActive})
		if !pc.handleEscapeKey(pc.interact.Peek()) || pc.interact.Peek().press != pressCancelled {
			t.Fatal("Escape during active pie press should transition to pressCancelled")
		}
		if pc.handleEscapeKey(pc.interact.Peek()) {
			t.Fatal("second Escape on cancelled idle pie press should return false")
		}
		if !pc.cancelPress() || pc.interact.Peek().press != pressNone {
			t.Fatal("cancelPress should clear pressCancelled to pressNone")
		}
	})
}

func TestActivePointerGuardsAndRejection(t *testing.T) {
	t.Run("xy_plot_rejection_ownership_cancel_and_stale_gen", func(t *testing.T) {
		comp := newXYComponentForTest()
		m := resolveChart(t, Line(S("a", []float64{10, 20, 30})).OnBrush(func(*core.Cx, Range) {}))
		p := m.layoutAnchor(300, 200, padMetricsState{})
		down := core.PointerEvent{
			Phase:         core.PointerDown,
			Type:          core.PointerMouse,
			PointerID:     core.MousePointerID,
			Button:        core.PointerButtonPrimary,
			LocalPosition: core.Point{X: p.left + 10, Y: p.top + 10},
			TargetSize:    core.Size{Width: 300, Height: 200},
		}
		// nil Cx simulates CapturePointer returning an invalid handle.
		if comp.handlePointerDown(nil, m, p, down) {
			t.Fatal("rejected XY capture must return false")
		}
		if comp.dragPtr.active || comp.interact.Peek().drag != dragNone {
			t.Fatalf("rejected XY capture left stale state: ptr=%+v st=%+v", comp.dragPtr, comp.interact.Peek())
		}

		// Seed active primary drag (pointer 1, mouse, gen 7).
		comp.dragPtr = activePointer{active: true, id: 1, typ: core.PointerMouse, gen: 7}
		comp.interact.Set(xyInteractState{drag: dragActive, downX: p.left + 10, downY: p.top + 10, bx0: p.left + 10, bx1: p.left + 20})

		otherID := core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: 2, LocalPosition: core.Point{X: p.right, Y: p.top + 10}}
		otherType := core.PointerEvent{Phase: core.PointerMove, Type: core.PointerTouch, PointerID: 1, LocalPosition: core.Point{X: p.right, Y: p.top + 10}}
		if comp.handlePointerMove(m, p, otherID) || comp.handlePointerMove(m, p, otherType) {
			t.Fatal("foreign pointer move should be ignored")
		}
		if comp.interact.Peek().bx1 != p.left+20 {
			t.Fatalf("foreign pointer mutated bx1: %v", comp.interact.Peek().bx1)
		}
		otherUp := otherID
		otherUp.Phase, otherUp.Button = core.PointerUp, core.PointerButtonPrimary
		if comp.handlePointerUp(nil, m, p, otherUp) || !comp.dragPtr.active {
			t.Fatal("foreign PointerUp interfered with active drag")
		}
		secCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: 1, Button: core.PointerButtonSecondary}
		if comp.handlePointerCancel(secCancel) || comp.interact.Peek().drag != dragActive {
			t.Fatal("secondary button PointerCancel cancelled primary drag")
		}
		if comp.loseDrag(6) || !comp.dragPtr.active {
			t.Fatal("stale loseDrag generation cleared active drag")
		}
		primCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: 1, Button: core.PointerButtonNone}
		if !comp.handlePointerCancel(primCancel) || comp.dragPtr.active || comp.interact.Peek().drag != dragNone {
			t.Fatal("matching primary PointerCancel did not clear drag")
		}
		comp.dragPtr = activePointer{active: true, id: 1, typ: core.PointerMouse, gen: 9}
		comp.interact.Set(xyInteractState{drag: dragActive})
		if !comp.loseDrag(9) || comp.dragPtr.active || comp.interact.Peek().drag != dragNone {
			t.Fatal("matching loseDrag did not clear drag")
		}
	})

	t.Run("legend_rejection_ownership_cancel_and_stale_gen", func(t *testing.T) {
		comp := newXYComponentForTest()
		m := resolveChart(t, Line(S("a", []float64{1}), S("b", []float64{2})))
		down := core.PointerEvent{
			Phase:         core.PointerDown,
			Type:          core.PointerMouse,
			PointerID:     1,
			Button:        core.PointerButtonPrimary,
			LocalPosition: core.Point{X: 4, Y: 4},
			TargetSize:    core.Size{Width: 40, Height: 20},
		}
		if comp.handleLegendPointer(nil, m, 0, down) || comp.pressedLeg != -1 || comp.legendPtr.active {
			t.Fatal("rejected legend capture left stale state")
		}
		// Unrelated PointerUp with no press must return false and not toggle.
		up := down
		up.Phase = core.PointerUp
		if comp.handleLegendPointer(nil, m, 0, up) {
			t.Fatal("unrelated legend PointerUp should return false")
		}

		comp.pressedLeg = 0
		comp.legendPtr = activePointer{active: true, id: 1, typ: core.PointerMouse, gen: 5}
		if comp.handleLegendPointer(nil, m, 1, down) {
			t.Fatal("second legend pointer down should be ignored while pressed")
		}
		foreignUp := up
		foreignUp.PointerID = 2
		if comp.handleLegendPointer(nil, m, 0, foreignUp) || comp.pressedLeg != 0 {
			t.Fatal("foreign legend PointerUp cleared press")
		}
		if comp.handleLegendPointer(nil, m, 1, up) || comp.pressedLeg != 0 {
			t.Fatal("wrong-index legend PointerUp cleared press")
		}
		secCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: 1, Button: core.PointerButtonSecondary}
		if comp.handleLegendPointer(nil, m, 0, secCancel) || comp.pressedLeg != 0 {
			t.Fatal("secondary legend PointerCancel cleared press")
		}
		if comp.loseLegend(0, 4) || comp.loseLegend(1, 5) || comp.pressedLeg != 0 {
			t.Fatal("stale or mismatched loseLegend cleared press")
		}
		primCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: 1, Button: core.PointerButtonNone}
		if !comp.handleLegendPointer(nil, m, 0, primCancel) || comp.pressedLeg != -1 || comp.legendPtr.active {
			t.Fatal("matching legend PointerCancel did not clear press")
		}
		comp.pressedLeg = 1
		comp.legendPtr = activePointer{active: true, id: 1, typ: core.PointerMouse, gen: 6}
		if !comp.loseLegend(1, 6) || comp.pressedLeg != -1 || comp.legendPtr.active {
			t.Fatal("matching loseLegend did not clear press")
		}
	})

	t.Run("pie_rejection_ownership_cancel_and_stale_gen", func(t *testing.T) {
		pc := newPieComponentForTest()
		clicked := 0
		pm, err := Pie(Slice("a", 50), Slice("b", 50)).OnClick(func(*core.Cx, Hover) { clicked++ }).freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		down := core.PointerEvent{
			Phase:         core.PointerDown,
			Type:          core.PointerTouch,
			PointerID:     3,
			Button:        core.PointerButtonPrimary,
			LocalPosition: core.Point{X: 120, Y: 100},
			TargetSize:    core.Size{Width: 200, Height: 200},
		}
		if pc.handlePointerDown(nil, pm, down) || pc.pressPtr.active || pc.interact.Peek().press != pressNone {
			t.Fatal("rejected pie capture left stale state")
		}
		pc.pressPtr = activePointer{active: true, id: 3, typ: core.PointerTouch, gen: 11}
		pc.interact.Set(pieInteractState{press: pressActive, downX: 120, downY: 100})

		foreign := down
		foreign.PointerID = 4
		foreign.Phase = core.PointerMove
		if pc.handlePointerMove(pm, foreign) {
			t.Fatal("foreign pie pointer move should be ignored")
		}
		foreign.Phase = core.PointerUp
		if pc.handlePointerUp(nil, pm, foreign) || !pc.pressPtr.active {
			t.Fatal("foreign pie PointerUp interfered with active press")
		}
		secCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerTouch, PointerID: 3, Button: core.PointerButtonSecondary}
		if pc.handlePointerCancel(secCancel) || pc.interact.Peek().press != pressActive {
			t.Fatal("secondary pie PointerCancel cancelled active press")
		}
		if pc.losePress(10) || !pc.pressPtr.active {
			t.Fatal("stale pie losePress cleared active press")
		}
		primCancel := core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerTouch, PointerID: 3, Button: core.PointerButtonNone}
		if !pc.handlePointerCancel(primCancel) || pc.pressPtr.active || pc.interact.Peek().press != pressNone {
			t.Fatal("matching pie PointerCancel did not clear press")
		}
		pc.pressPtr = activePointer{active: true, id: 3, typ: core.PointerTouch, gen: 12}
		pc.interact.Set(pieInteractState{press: pressCancelled, downX: 120, downY: 100})
		up := down
		up.Phase = core.PointerUp
		if !pc.handlePointerUp(nil, pm, up) || clicked != 0 || pc.interact.Peek().press != pressNone {
			t.Fatalf("cancelled pie PointerUp triggered click=%d press=%v", clicked, pc.interact.Peek().press)
		}
		pc.pressPtr = activePointer{active: true, id: 3, typ: core.PointerTouch, gen: 13}
		pc.interact.Set(pieInteractState{press: pressActive})
		if !pc.losePress(13) || pc.pressPtr.active || pc.interact.Peek().press != pressNone {
			t.Fatal("matching pie losePress did not clear press")
		}
	})
}

func TestStalePlotCachePieRadiiAndNonFiniteAnchors(t *testing.T) {
	t.Run("xy_plot_cache_requires_matching_model", func(t *testing.T) {
		ends1 := times(t0.Add(time.Minute), time.Minute, 2)
		ends2 := times(t0.Add(5*time.Minute), time.Minute, 2)
		m1 := resolveChart(t, XY().XTime(times(t0, time.Minute, 2)).Layers(Bars(S("a", []float64{1, 2})).Until(ends1)))
		m2 := resolveChart(t, XY().XTime(times(t0, time.Minute, 2)).Layers(Bars(S("a", []float64{1, 2})).Until(ends2)))
		comp := newXYComponentForTest()
		p1 := m1.layoutAnchor(300, 200, padMetricsState{})
		comp.lastPlot = p1
		comp.lastPlotModel = m1

		if got := comp.plotForEvent(m1, core.Size{Width: 300, Height: 200}); got != p1 {
			t.Fatal("expected matching model to reuse cached plot")
		}
		if got := comp.plotForEvent(m2, core.Size{Width: 300, Height: 200}); got == p1 {
			t.Fatal("stale cached plot reused for a different model")
		}
		// bucketEnds uses the committed hoverBucketLayer directly (single source of truth),
		// independent of whether lastPlotModel matches m.
		st := xyInteractState{hovering: true, hoverIdx: 0, hoverBucketLayer: 1, ax: p1.px[0] + 1}
		if ends := st.bucketEnds(m2); !slices.Equal(ends, ends2) {
			t.Fatalf("bucketEnds mismatch on model swap: %v, want %v", ends, ends2)
		}
		if ends := st.bucketEnds(m1); !slices.Equal(ends, ends1) {
			t.Fatalf("bucketEnds mismatch on matching model: %v, want %v", ends, ends1)
		}
	})

	t.Run("pie_indexAt_recomputes_radii_and_rejects_zero_radius", func(t *testing.T) {
		solid, err := Pie(Slice("a", 100)).freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		donut, err := Pie(Slice("a", 100)).Donut(0.5).freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		if idx, ok := solid.indexAt(200, 200, 100, 100); !ok || idx != 0 {
			t.Fatalf("solid center hit = (%d, %v), want (0, true)", idx, ok)
		}
		if idx, ok := donut.indexAt(200, 200, 100, 100); ok || idx != -1 {
			t.Fatalf("donut hole hit = (%d, %v), want (-1, false)", idx, ok)
		}
		if idx, ok := donut.indexAt(200, 200, 170, 100); !ok || idx != 0 {
			t.Fatalf("donut ring hit = (%d, %v), want (0, true)", idx, ok)
		}
		for _, sz := range [][2]float32{{0, 100}, {100, 0}, {4, 4}} {
			if idx, ok := solid.indexAt(sz[0], sz[1], sz[0]/2, sz[1]/2); ok || idx != -1 {
				t.Fatalf("zero-radius pie (%v) hit = (%d, %v)", sz, idx, ok)
			}
		}
	})

	t.Run("non_finite_tooltip_anchors_rejected", func(t *testing.T) {
		xy := resolveChart(t, Line(S("a", []float64{10, 20})))
		box := plotBoxState{rect: core.Rect{Width: 300, Height: 200}, valid: true}
		if _, _, ok := xy.tooltipAnchor(xyInteractState{hovering: true, ax: float32(math.NaN()), ay: 10}, 0, box, padMetricsState{}); ok {
			t.Fatal("XY accepted NaN hover anchor")
		}
		if _, _, ok := xy.tooltipAnchor(xyInteractState{hovering: true, ax: 10, ay: float32(math.Inf(1))}, 0, box, padMetricsState{}); ok {
			t.Fatal("XY accepted +Inf hover anchor")
		}
		nanBox := plotBoxState{rect: core.Rect{Width: float32(math.NaN()), Height: 200}, valid: true}
		if _, _, ok := xy.tooltipAnchor(xyInteractState{keyed: true, keyIdx: 0}, 0, nanBox, padMetricsState{}); ok {
			t.Fatal("XY accepted NaN keyed anchor")
		}

		pm, err := Pie(Slice("a", 10)).freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := pm.tooltipAnchor(pieInteractState{hovering: true, ax: float32(math.NaN()), ay: 10}, 0, box); ok {
			t.Fatal("Pie accepted NaN hover anchor")
		}
		if _, _, ok := pm.tooltipAnchor(pieInteractState{hovering: true, ax: 10, ay: float32(math.Inf(-1))}, 0, box); ok {
			t.Fatal("Pie accepted -Inf hover anchor")
		}
		if _, _, ok := pm.tooltipAnchor(pieInteractState{keyed: true, keyIdx: 0}, 0, nanBox); ok {
			t.Fatal("Pie accepted NaN keyed anchor")
		}
	})
}

func newXYComponentForTest() *xyComponent {
	return &xyComponent{
		interact:     core.NewState(xyInteractState{}),
		hidden:       core.NewCustomState(hiddenState{}, hiddenStateEqual),
		plotBox:      core.NewState(plotBoxState{}),
		padMetrics:   core.NewState(padMetricsState{}),
		rootRef:      core.NewRef(),
		plotRef:      core.NewRef(),
		tipAnchorRef: core.NewRef(),
		pressedLeg:   -1,
	}
}

func newPieComponentForTest() *pieComponent {
	return &pieComponent{
		interact:     core.NewState(pieInteractState{}),
		plotBox:      core.NewState(plotBoxState{}),
		rootRef:      core.NewRef(),
		plotRef:      core.NewRef(),
		tipAnchorRef: core.NewRef(),
	}
}

func jsonNumber(v float64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
