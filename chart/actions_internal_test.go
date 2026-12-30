package chart

import (
	"encoding/json"
	"errors"
	"slices"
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
	})

	t.Run("pie_point_handler", func(t *testing.T) {
		pieModel, err := Pie(Slice("200", 90), Slice("500", 10)).ID("pie").freeze().resolve(core.LightTheme(), defaultStringSetData)
		if err != nil {
			t.Fatal(err)
		}
		pieComp := newPieComponentForTest()
		if err := pieComp.handlePointAction(nil, pieModel, 1); err != nil {
			t.Fatalf("valid pie point action failed: %v", err)
		}
		if st := pieComp.interact.Peek(); !st.keyed || st.keyIdx != 1 || st.hovering {
			t.Fatalf("pie point action state = %+v", st)
		}
		if err := pieComp.handlePointAction(nil, pieModel, -1); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("negative pie point action err = %v, want ErrInvalidInput", err)
		}
		if err := pieComp.handlePointAction(nil, pieModel, 2); !errors.Is(err, core.ErrInvalidInput) {
			t.Fatalf("overflow pie point action err = %v, want ErrInvalidInput", err)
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
		pc.interact.Set(pieInteractState{pressing: true})
		if !pc.cancelPress() || pc.interact.Peek().pressing {
			t.Fatal("active pie cancelPress failed")
		}
	})
}

func newXYComponentForTest() *xyComponent {
	return &xyComponent{
		interact:   core.NewState(xyInteractState{}),
		hidden:     core.NewCustomState(hiddenState{}, hiddenStateEqual),
		plotBox:    core.NewState(plotBoxState{}),
		padMetrics: core.NewState(padMetricsState{}),
		rootRef:    core.NewRef(),
		plotRef:    core.NewRef(),
		pressedLeg: -1,
	}
}

func newPieComponentForTest() *pieComponent {
	return &pieComponent{
		interact: core.NewState(pieInteractState{}),
		plotBox:  core.NewState(plotBoxState{}),
		rootRef:  core.NewRef(),
		plotRef:  core.NewRef(),
	}
}

func jsonNumber(v float64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
