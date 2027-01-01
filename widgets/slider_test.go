package widgets_test

import (
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func assertWidgetAgentBadRequest(t *testing.T, err error) {
	t.Helper()
	agentErr, ok := errors.AsType[*agent.Error](err)
	if !ok || agentErr == nil || agentErr.Code != agent.ErrBadRequest {
		t.Fatalf("Agent Act error = %v, want bad_request", err)
	}
}

func TestSliderSetValueReceipt(t *testing.T) {
	t.Parallel()
	value := core.NewState(float32(20))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Slider(value.Get(cx), 0, 100).
			ID("slider-receipt").
			OnChange(func(_ *core.Cx, next float32) {
				changes++
				value.Set(next)
			}).
			OnChangeEnd(func(_ *core.Cx, _ float32) { ends++ }).
			Element()
	}))
	defer h.Close()

	if !h.PerformAction("slider-receipt", "set_value", "42") || value.Peek() != 42 || changes != 1 || ends != 1 {
		t.Fatalf("valid set_value value=%v changes=%d ends=%d", value.Peek(), changes, ends)
	}
	for _, raw := range []string{"not-a-number", "NaN", "Inf"} {
		if h.PerformAction("slider-receipt", "set_value", raw) {
			t.Fatalf("set_value(%q) succeeded", raw)
		}
	}
	if value.Peek() != 42 || changes != 1 || ends != 1 {
		t.Fatalf("invalid set_value value=%v changes=%d ends=%d", value.Peek(), changes, ends)
	}

	h.App().SetAgentCapability(core.Mutate)
	client := h.Agent()
	defer client.Close()
	if _, err := client.Hello(agent.HelloParams{Client: "slider-receipt", Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate}}); err != nil {
		t.Fatalf("Agent Hello: %v", err)
	}
	observed, err := client.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Agent Observe: %v", err)
	}
	_, err = client.Act(agent.ActParams{Rev: observed.Rev, Target: "slider-receipt", Op: agent.OpSetValue, Value: []byte(`"not-a-number"`)})
	assertWidgetAgentBadRequest(t, err)
	if value.Peek() != 42 || changes != 1 || ends != 1 {
		t.Fatalf("Agent invalid set_value value=%v changes=%d ends=%d", value.Peek(), changes, ends)
	}
}

func TestSliderControlledBindPointerDragAndLost(t *testing.T) {
	t.Parallel()

	t.Run("controlled_drag_click_cancel_and_onlost", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(float32(20))
		hide := core.NewState(false)
		var changes []float32
		var ends []float32
		ref := core.NewRef()
		gk := core.NewGlobalKey()

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				if hide.Get(cx) {
					return core.Div()
				}
				return core.Row(
					widgets.Slider(val.Get(cx), 0, 100).
						ID("sl").
						ScopeID("slscope").
						Key("slk").
						GlobalKey(gk).
						Ref(ref).
						Private().
						Label("Volume").
						Step(10).
						Paint(core.PaintBindings{}).
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, v float32) {
							changes = append(changes, v)
							val.Set(v)
						}).
						OnChangeEnd(func(_ *core.Cx, v float32) {
							ends = append(ends, v)
						}).
						Element(),
				)
			}),
			dev.WithSize(300, 120),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		sem, ok := h.Find("slscope/sl")
		if !ok || sem.Role() != core.RoleSlider || sem.Label() != "Volume" || sem.Value() != "20" {
			t.Fatalf("sem = (%v, role=%v, label=%q, val=%q)", ok, sem.Role(), sem.Label(), sem.Value())
		}
		rect := sem.Bounds()
		cy := rect.Y + rect.Height/2
		// Track span = 216 - 16 = 200, knob center ranges [rect.X+8, rect.X+208].
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8 + 100, Y: cy},
		})
		h.Frame()
		if val.Peek() != 50 {
			t.Fatalf("click track midpoint val = %v, want 50", val.Peek())
		}
		// Drag beyond the right edge; capture keeps tracking to max 100.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 400, Y: cy},
		})
		h.Frame()
		if val.Peek() != 100 {
			t.Fatalf("drag beyond max val = %v, want 100", val.Peek())
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: rect.X + 400, Y: cy},
		})
		h.Frame()
		// PointerUp emits OnChangeEnd once; queued onLost must not double-emit.
		if len(ends) != 1 || ends[0] != 100 {
			t.Fatalf("ends after PointerUp = %v, want [100]", ends)
		}

		// Secondary button press must be ignored.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonSecondary, Buttons: core.PointerButtonsSecondary,
			Position: core.Point{X: rect.X + 8, Y: cy},
		})
		h.Frame()
		if val.Peek() != 100 {
			t.Fatalf("secondary click changed slider to %v", val.Peek())
		}

		// Start drag and cancel.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8 + 40, Y: cy},
		})
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Position: core.Point{X: rect.X + 8 + 40, Y: cy},
		})
		h.Frame()
		if len(ends) != 2 || ends[1] != 20 {
			t.Fatalf("ends after PointerCancel = %v, want [100 20]", ends)
		}

		// Start drag and unmount slider mid-drag -> onLost must clean up and fire OnChangeEnd once.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8 + 80, Y: cy},
		})
		h.Frame()
		hide.Set(true)
		h.Frame()
		if len(ends) != 3 || ends[2] != 40 {
			t.Fatalf("ends after unmount onLost = %v, want [100 20 40]", ends)
		}
		if len(changes) == 0 {
			t.Fatal("expected OnChange events")
		}
	})

	t.Run("controlled_keyboard_rtl_vertical_semantics_and_sanitize", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(float32(50))
		disabled := core.NewState(false)
		var ends []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.Slider(val.Get(cx), 0, 100).
						ID("sl-ctrl").
						Disabled(disabled.Get(cx)).
						Style(core.NewStyle().Width(200).Build()).
						OnChange(func(_ *core.Cx, v float32) { val.Set(v) }).
						OnChangeEnd(func(_ *core.Cx, v float32) { ends = append(ends, v) }).
						Element(),
					widgets.Slider(float32(math.NaN()), 10, 5).
						ID("sl-bad").
						Step(-3).
						Vertical().
						Invalid(true).
						Element(),
					widgets.Slider(25, 0, 100).
						ID("sl-ro").
						ReadOnly(true).
						Element(),
					widgets.Slider(25, 0, 100).
						ID("sl-dis").
						Disabled(true).
						Element(),
				)
			}),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithSize(300, 220),
		)
		defer h.Close()

		// Focus controlled slider.
		h.Press(core.KeyTab)
		// Continuous mode arrow moves 1%; in RTL Left increments to 51.
		h.Press(core.KeyLeft)
		h.Frame()
		if val.Peek() != 51 {
			t.Fatalf("RTL Left val = %v, want 51", val.Peek())
		}
		// PageUp adds 10% -> 61.
		h.Press(core.KeyPageUp)
		h.Frame()
		if val.Peek() != 61 {
			t.Fatalf("PageUp val = %v, want 61", val.Peek())
		}
		// Modified key is ignored.
		h.Press(core.KeyRight, core.ModifierShift)
		h.Frame()
		if val.Peek() != 61 {
			t.Fatalf("Shift+Right mutated slider to %v", val.Peek())
		}
		// Home / End.
		h.Press(core.KeyEnd)
		h.Frame()
		if val.Peek() != 100 {
			t.Fatalf("End val = %v, want 100", val.Peek())
		}
		h.Press(core.KeyHome)
		h.Frame()
		if val.Peek() != 0 {
			t.Fatalf("Home val = %v, want 0", val.Peek())
		}

		// Semantic actions.
		if !h.PerformAction("sl-ctrl", "increment", "") || val.Peek() != 1 {
			t.Fatalf("semantic increment val = %v", val.Peek())
		}
		if !h.PerformAction("sl-ctrl", "decrement", "") || val.Peek() != 0 {
			t.Fatalf("semantic decrement val = %v", val.Peek())
		}
		if !h.PerformAction("sl-ctrl", "set_value", "42") || val.Peek() != 42 {
			t.Fatalf("semantic set_value val = %v, want 42", val.Peek())
		}
		// Non-numeric set_value is ignored.
		_ = h.PerformAction("sl-ctrl", "set_value", "not-a-number")
		if val.Peek() != 42 {
			t.Fatalf("invalid set_value changed val to %v", val.Peek())
		}

		// Reject second primary pointer during active drag and finish once when disabled mid-drag.
		sl, ok := h.Find("sl-ctrl")
		if !ok {
			t.Fatal("sl-ctrl not found")
		}
		r := sl.Bounds()
		cy := r.Y + r.Height/2
		endsBefore := len(ends)
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, Primary: true, PointerID: 1,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 40, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, Primary: true, PointerID: 2,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 160, Y: cy},
		})
		disabled.Set(true)
		h.Frame()
		if len(ends) != endsBefore+1 {
			t.Fatalf("mid-drag disable ends = %d, want %d", len(ends), endsBefore+1)
		}

		// NaN / inverted range clamps cleanly to lo=10, hi=10: increment emits OnChangeEnd(10) per contract but zero OnChange.
		bad, ok := h.Find("sl-bad")
		if !ok || bad.Value() != "10" || !bad.Invalid() {
			t.Fatalf("bad slider = (%v, val=%q, invalid=%v)", ok, bad.Value(), bad.Invalid())
		}
		if len(ends) == 0 {
			t.Fatal("expected OnChangeEnd calls on sl-ctrl")
		}
		var badChanges, badEnds []float32
		hBad := dev.NewHeadless(
			widgets.Slider(float32(math.NaN()), 10, 5).
				ID("sl-bad-iso").
				Step(-3).
				Invalid(true).
				OnChange(func(_ *core.Cx, v float32) { badChanges = append(badChanges, v) }).
				OnChangeEnd(func(_ *core.Cx, v float32) { badEnds = append(badEnds, v) }).
				Element(),
			dev.WithSize(200, 80),
		)
		defer hBad.Close()
		_ = hBad.PerformAction("sl-bad-iso", "increment", "")
		hBad.Frame()
		if len(badChanges) != 0 || len(badEnds) != 1 || badEnds[0] != 10 {
			t.Fatalf("isolated sl-bad got changes=%v ends=%v, want changes=[] ends=[10]", badChanges, badEnds)
		}

		var nilSlider *widgets.SliderElement
		if nilSlider.Step(1).Vertical().OnChange(nil).OnChangeEnd(nil).Disabled(true).
			ReadOnly(true).Invalid(true).Label("x").Style().Paint(core.PaintBindings{}).Ref(nil).
			Private().ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil SliderElement must stay nil")
		}
	})

	t.Run("r2_pointer_down_focus_pointer_type_and_extreme_bounds", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(float32(50))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Slider(val.Get(cx), 0, 100).
					ID("sl-focus").
					Step(10).
					Style(core.NewStyle().Width(216).Build()).
					OnChange(func(_ *core.Cx, v float32) { val.Set(v) }).
					Element()
			}),
			dev.WithSize(300, 160),
		)
		defer h.Close()

		sl, ok := h.Find("sl-focus")
		if !ok {
			t.Fatal("sl-focus not found")
		}
		r := sl.Bounds()
		cy := r.Y + r.Height/2
		// Clicking track at 40% focuses the slider immediately so ArrowRight advances it to 50.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 80, Y: cy},
		})
		// A different pointer type sharing the same PointerID must not hijack the drag.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerTouch, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 200, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: r.X + 8 + 80, Y: cy},
		})
		h.Frame()
		if val.Peek() != 40 {
			t.Fatalf("different PointerType hijacked drag: val=%v, want 40", val.Peek())
		}
		if h.FocusedNode() != sl.NodeID() {
			t.Fatalf("slider not focused on PointerDown: focused=%v want=%v", h.FocusedNode(), sl.NodeID())
		}
		h.Press(core.KeyRight)
		h.Frame()
		if val.Peek() != 50 {
			t.Fatalf("ArrowRight after PointerDown got %v, want 50", val.Peek())
		}

		bigVal := core.NewState(float32(math.MaxFloat32))
		var bigChanges, bigEnds []float32
		hBig := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Slider(bigVal.Get(cx), -math.MaxFloat32, math.MaxFloat32).
					ID("sl-big-iso").
					OnChange(func(_ *core.Cx, v float32) { bigChanges = append(bigChanges, v); bigVal.Set(v) }).
					OnChangeEnd(func(_ *core.Cx, v float32) { bigEnds = append(bigEnds, v) }).
					Element()
			}),
			dev.WithSize(200, 80),
		)
		defer hBig.Close()
		if !hBig.PerformAction("sl-big-iso", "increment", "") {
			t.Fatal("sl-big-iso increment failed")
		}
		hBig.Frame()
		if bigVal.Peek() != math.MaxFloat32 {
			t.Fatalf("sl-big-iso increment overflowed to %v, want MaxFloat32", bigVal.Peek())
		}
		endsBeforeInvalid := len(bigEnds)
		changesBeforeInvalid := len(bigChanges)
		// Invalid non-finite set_value("-Inf") must be rejected with no new OnChange/OnChangeEnd.
		hBig.PerformAction("sl-big-iso", "set_value", "-Inf")
		hBig.Frame()
		if bigVal.Peek() != math.MaxFloat32 || len(bigChanges) != changesBeforeInvalid || len(bigEnds) != endsBeforeInvalid {
			t.Fatalf("invalid set_value(-Inf) mutated sl-big-iso: val=%v changes=%d->%d ends=%d->%d",
				bigVal.Peek(), changesBeforeInvalid, len(bigChanges), endsBeforeInvalid, len(bigEnds))
		}
	})

	t.Run("r3_padding_border_readonly_parent_step_adjust_and_exact_inf", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(float32(0))
		stepVal := core.NewState(float32(10))
		stepSize := core.NewState(float32(7))
		readOnly := core.NewState(false)
		ulpLo := float32(1.0)
		ulpHi := math.Nextafter32(ulpLo, 2.0)
		ulpVal := core.NewState(ulpLo)
		var ends []float32
		parentConsumed := 0

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.Slider(val.Get(cx), 0, 100).
						ID("sl-pad").
						Step(10).
						Step(float32(math.NaN())). // NaN overrides prior step to 0.
						ReadOnly(readOnly.Get(cx)).
						Style(core.NewStyle().Width(240).Padding(10).Border(2, core.ColorBorder).Build()).
						OnChange(func(_ *core.Cx, v float32) { val.Set(v) }).
						OnChangeEnd(func(_ *core.Cx, v float32) { ends = append(ends, v) }).
						Element(),
					core.Div(
						widgets.Slider(25, 0, 100).
							ID("sl-ro-in-consumer").
							ReadOnly(true).
							Style(core.NewStyle().Width(200).Build()).
							Element(),
					).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
						if ev.Phase == core.PointerDown {
							parentConsumed++
							return true
						}
						return false
					}),
					widgets.Slider(stepVal.Get(cx), 0, 10).
						ID("sl-step7").
						Step(stepSize.Get(cx)).
						OnChange(func(_ *core.Cx, v float32) { stepVal.Set(v) }).
						Element(),
					widgets.Slider(ulpVal.Get(cx), ulpLo, ulpHi).
						ID("sl-ulp").
						OnChange(func(_ *core.Cx, v float32) { ulpVal.Set(v) }).
						Element(),
					widgets.Slider(float32(math.Inf(1)), -10, 10).ID("sl-pinf").Element(),
					widgets.Slider(float32(math.Inf(-1)), -10, 10).ID("sl-ninf").Element(),
					widgets.Slider(float32(math.NaN()), -10, 10).ID("sl-nan").Element(),
				)
			}),
			dev.WithSize(320, 320),
		)
		defer h.Close()
		h.Settle()

		// 1. Padding + border keeps cross-axis content box uncrushed and aligns track coordinates.
		padInfo, err := dev.Inspect(h, "sl-pad")
		if err != nil {
			t.Fatalf("Inspect sl-pad: %v", err)
		}
		if padInfo.Bounds.Height < 44 {
			t.Fatalf("padded bordered slider crushed cross axis: height=%v", padInfo.Bounds.Height)
		}
		// Content box width = 240 - 24 = 216; track span = 216 - 16 = 200; sample off-grid 56% X = rect.X + 12 + 8 + 112.
		// Because Step(NaN) overwrote Step(10) back to continuous mode (0), val must be 56 (not snapped to 60).
		r := padInfo.Bounds
		cy := r.Y + r.Height/2
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 12 + 8 + 112, Y: cy},
		})
		h.Frame()
		if math.Abs(float64(val.Peek()-56)) > 0.5 {
			t.Fatalf("padded bordered slider off-grid val=%v, want 56 (Step(NaN) must clear prior Step(10))", val.Peek())
		}

		// 2. Switching to ReadOnly mid-drag releases capture and emits OnChangeEnd once.
		readOnly.Set(true)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 12 + 8 + 180, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: r.X + 12 + 8 + 180, Y: cy},
		})
		h.Frame()
		if len(ends) != 1 || math.Abs(float64(val.Peek()-56)) > 0.5 {
			t.Fatalf("mid-drag ReadOnly leak: ends=%v val=%v, want len=1 val=56", ends, val.Peek())
		}
		// Restore editable and start a new drag with a new pointer to prove prior capture was truly released.
		readOnly.Set(false)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, Primary: true, PointerID: 9,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 12 + 8 + 160, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, Primary: true, PointerID: 9,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: r.X + 12 + 8 + 160, Y: cy},
		})
		h.Frame()
		if len(ends) != 2 || math.Abs(float64(val.Peek()-80)) > 0.5 {
			t.Fatalf("re-drag after ReadOnly release failed: ends=%v val=%v, want len=2 val=80", ends, val.Peek())
		}

		// 3. Read-only slider inside a parent consuming PointerDown still focuses on click.
		roInfo, _ := h.Find("sl-ro-in-consumer")
		h.ClickAt(roInfo.Bounds().Center())
		h.Frame()
		if parentConsumed != 1 {
			t.Fatalf("readonly slider swallowed parent PointerDown: parentConsumed=%d", parentConsumed)
		}
		if h.FocusedNode() != roInfo.NodeID() {
			t.Fatalf("readonly slider failed to focus inside PointerDown-consuming parent: focused=%v want=%v", h.FocusedNode(), roInfo.NodeID())
		}

		// 4. Non-divisible Step(7) decrement from 10 lands on highest grid point 7, and updates dynamically.
		if !h.PerformAction("sl-step7", "decrement", "") || stepVal.Peek() != 7 {
			t.Fatalf("Slider(10,0,10).Step(7) decrement = %v, want 7", stepVal.Peek())
		}
		stepSize.Set(2)
		h.Frame()
		if !h.PerformAction("sl-step7", "decrement", "") || stepVal.Peek() != 6 {
			t.Fatalf("dynamic Step(2) decrement from 7 = %v, want 6", stepVal.Peek())
		}

		// 5. Single-ULP range makes progress on increment and decrement.
		if !h.PerformAction("sl-ulp", "increment", "") || ulpVal.Peek() != ulpHi {
			t.Fatalf("single-ULP increment = %v, want %v", ulpVal.Peek(), ulpHi)
		}
		if !h.PerformAction("sl-ulp", "decrement", "") || ulpVal.Peek() != ulpLo {
			t.Fatalf("single-ULP decrement = %v, want %v", ulpVal.Peek(), ulpLo)
		}

		// 6. Exact +Inf / -Inf / NaN clamping.
		if n, _ := h.Find("sl-pinf"); n.Value() != "10" {
			t.Fatalf("+Inf value = %q, want '10'", n.Value())
		}
		if n, _ := h.Find("sl-ninf"); n.Value() != "-10" {
			t.Fatalf("-Inf value = %q, want '-10'", n.Value())
		}
		if n, _ := h.Find("sl-nan"); n.Value() != "-10" {
			t.Fatalf("NaN value = %q, want '-10'", n.Value())
		}
	})

	t.Run("r4_decimal_step_grid_monotonic_and_page_steps", func(t *testing.T) {
		t.Parallel()
		val := core.NewState(float32(0))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Slider(val.Get(cx), 0, 1).
					ID("sl-dec").
					Step(0.1).
					OnChange(func(_ *core.Cx, v float32) { val.Set(v) }).
					Element()
			}),
			dev.WithSize(200, 80),
		)
		defer h.Close()

		// 10 increments from 0 with Step(0.1) must strictly advance every step to 1.0 (no 1-ULP stall or bounce).
		prev := val.Peek()
		for i := 1; i <= 10; i++ {
			if !h.PerformAction("sl-dec", "increment", "") {
				t.Fatalf("increment %d failed", i)
			}
			h.Frame()
			cur := val.Peek()
			if cur <= prev {
				t.Fatalf("step %d stalled/rebounded: prev=%v cur=%v", i, prev, cur)
			}
			prev = cur
		}
		if math.Abs(float64(val.Peek()-1.0)) > 1e-6 {
			t.Fatalf("after 10 increments got %v, want 1.0", val.Peek())
		}
		for i := 1; i <= 10; i++ {
			if !h.PerformAction("sl-dec", "decrement", "") {
				t.Fatalf("decrement %d failed", i)
			}
			h.Frame()
			cur := val.Peek()
			if cur >= prev {
				t.Fatalf("dec step %d stalled/rebounded: prev=%v cur=%v", i, prev, cur)
			}
			prev = cur
		}
		if val.Peek() != 0 {
			t.Fatalf("after 10 decrements got %v, want 0", val.Peek())
		}

		// PageUp/PageDown on off-grid value (0.05) snap onto integer grid multiples of Step(0.1).
		val.Set(0.05)
		h.Frame()
		sl, _ := h.Find("sl-dec")
		h.Focus(sl.NodeID())
		h.Frame()
		h.Press(core.KeyPageUp)
		h.Frame()
		if math.Abs(float64(val.Peek()-0.1)) > 1e-6 {
			t.Fatalf("PageUp from 0.05 got %v, want grid 0.1", val.Peek())
		}
		h.Press(core.KeyPageUp)
		h.Frame()
		if math.Abs(float64(val.Peek()-0.2)) > 1e-6 {
			t.Fatalf("PageUp from 0.1 got %v, want grid 0.2", val.Peek())
		}
		h.Press(core.KeyPageDown)
		h.Frame()
		if math.Abs(float64(val.Peek()-0.1)) > 1e-6 {
			t.Fatalf("PageDown from 0.2 got %v, want grid 0.1", val.Peek())
		}
	})
}

func TestSliderExtremeStepGridStaysMonotonic(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		value  float32
		lo     float32
		hi     float32
		action string
		atEnd  bool
	}{
		{name: "increment_at_upper_endpoint", value: 0, lo: -1e10, hi: 0, action: "increment", atEnd: true},
		{name: "increment_from_near_upper_endpoint", value: -1, lo: -1e10, hi: 0, action: "increment"},
		{name: "decrement_at_lower_endpoint", value: 0, lo: 0, hi: 1e10, action: "decrement", atEnd: true},
		{name: "decrement_from_near_lower_endpoint", value: 1, lo: 0, hi: 1e10, action: "decrement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			value := core.NewState(tc.value)
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return widgets.Slider(value.Get(cx), tc.lo, tc.hi).
						ID("slider").
						Step(1e-6).
						OnChange(func(_ *core.Cx, next float32) { value.Set(next) }).
						Element()
				}),
				dev.WithSize(200, 80),
			)
			defer h.Close()

			if !h.PerformAction("slider", tc.action, "") {
				t.Fatalf("PerformAction(%q) failed", tc.action)
			}
			h.Frame()
			got := value.Peek()
			if tc.atEnd && got != tc.value {
				t.Fatalf("%s at hard endpoint changed value from %v to %v", tc.action, tc.value, got)
			}
			if !tc.atEnd && tc.action == "increment" && got <= tc.value {
				t.Fatalf("increment reversed or stalled: before=%v after=%v", tc.value, got)
			}
			if !tc.atEnd && tc.action == "decrement" && got >= tc.value {
				t.Fatalf("decrement reversed or stalled: before=%v after=%v", tc.value, got)
			}
		})
	}
}
