package widgets_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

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

		// NaN / inverted range clamps cleanly to lo=10, hi=10.
		bad, ok := h.Find("sl-bad")
		if !ok || bad.Value() != "10" || !bad.Invalid() {
			t.Fatalf("bad slider = (%v, val=%q, invalid=%v)", ok, bad.Value(), bad.Invalid())
		}
		if len(ends) == 0 {
			t.Fatal("expected OnChangeEnd calls")
		}

		var nilSlider *widgets.SliderElement
		if nilSlider.Step(1).Vertical().OnChange(nil).OnChangeEnd(nil).Disabled(true).
			ReadOnly(true).Invalid(true).Label("x").Style().Paint(core.PaintBindings{}).Ref(nil).
			Private().ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil SliderElement must stay nil")
		}
	})
}
