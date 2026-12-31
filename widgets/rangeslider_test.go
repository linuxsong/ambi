package widgets_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestRangeSliderOverlapPickupMinGapKeyboardAndSemantics(t *testing.T) {
	t.Parallel()

	t.Run("coincident_thumbs_direction_pickup_and_labels", func(t *testing.T) {
		t.Parallel()
		low := core.NewState(float32(50))
		high := core.NewState(float32(50))
		var ends [][2]float32

		strs := widgets.NewStrings(widgets.Strings{
			RangeSliderStart: func(label string) string { return label + " low" },
			RangeSliderEnd:   func(label string) string { return label + " high" },
		})

		rsRef := core.NewRef()
		rsGK := core.NewGlobalKey()
		h := dev.NewHeadless(
			widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				return widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).
					ID("rs").
					ScopeID("rsscope").
					Key("rsk").
					GlobalKey(rsGK).
					Ref(rsRef).
					Private().
					Label("Price").
					Step(5).
					Paint(core.PaintBindings{}).
					Style(core.NewStyle().Width(216).Build()).
					OnChange(func(_ *core.Cx, s, e float32) {
						low.Set(s)
						high.Set(e)
					}).
					OnChangeEnd(func(_ *core.Cx, s, e float32) {
						ends = append(ends, [2]float32{s, e})
					}).
					Element()
			})),
			dev.WithSize(300, 120),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		// Verify localized dual thumb labels.
		semTree := h.SemanticTree()
		var labels []string
		var walk func(n core.SemNode)
		walk = func(n core.SemNode) {
			if n.Role() == core.RoleSlider {
				labels = append(labels, n.Label())
			}
			for i := range n.ChildCount() {
				walk(n.Child(i))
			}
		}
		walk(semTree.Root())
		if len(labels) != 2 || labels[0] != "Price low" || labels[1] != "Price high" {
			t.Fatalf("thumb labels = %v, want [Price low, Price high]", labels)
		}

		info, ok := h.Find("rsscope/rs")
		if !ok {
			t.Fatal("range slider not found")
		}
		rect := info.Bounds()
		midX := rect.X + 8 + 100
		cy := rect.Y + rect.Height/2

		// Press at coincident thumb center, then drag left -> picks start thumb.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: midX, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: midX - 40, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: midX - 40, Y: cy},
		})
		h.Frame()
		if low.Peek() != 30 || high.Peek() != 50 {
			t.Fatalf("drag left from overlap got [%v, %v], want [30, 50]", low.Peek(), high.Peek())
		}

		// Reset to overlap and drag right -> picks end thumb.
		low.Set(50)
		high.Set(50)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: midX, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: midX + 40, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: midX + 40, Y: cy},
		})
		h.Frame()
		if low.Peek() != 50 || high.Peek() != 70 {
			t.Fatalf("drag right from overlap got [%v, %v], want [50, 70]", low.Peek(), high.Peek())
		}
		if len(ends) != 2 {
			t.Fatalf("ends count = %d, want 2", len(ends))
		}
	})

	t.Run("r1_p1_6_pointer_down_focuses_thumb_for_keyboard", func(t *testing.T) {
		t.Parallel()
		low := core.NewState(float32(20))
		high := core.NewState(float32(80))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).
					ID("rs-focus").
					Step(10).
					Style(core.NewStyle().Width(216).Build()).
					OnChange(func(_ *core.Cx, s, e float32) {
						low.Set(s)
						high.Set(e)
					}).
					Element()
			}),
			dev.WithSize(300, 120),
		)
		defer h.Close()
		rs, ok := h.Find("rs-focus")
		if !ok {
			t.Fatal("rs-focus not found")
		}
		r := rs.Bounds()
		// Click near end thumb (80% of 200 = 160).
		h.ClickAt(core.Point{X: r.X + 8 + 160, Y: r.Y + r.Height/2})
		h.Press(core.KeyRight)
		h.Frame()
		if high.Peek() != 90 {
			t.Fatalf("after clicking end thumb and pressing Right, high=%v want 90", high.Peek())
		}
	})

	t.Run("r1_p2_external_opposite_sync_and_mingap_grid_snap", func(t *testing.T) {
		t.Parallel()
		low := core.NewState(float32(20))
		high := core.NewState(float32(80))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).
					ID("rs-sync").
					Step(10).
					MinGap(15).
					Style(core.NewStyle().Width(216).Build()).
					OnChange(func(_ *core.Cx, s, e float32) {
						low.Set(s)
						high.Set(e)
					}).
					Element()
			}),
			dev.WithSize(300, 120),
		)
		defer h.Close()
		rs, ok := h.Find("rs-sync")
		if !ok {
			t.Fatal("rs-sync not found")
		}
		r := rs.Bounds()
		cy := r.Y + r.Height/2
		// Begin dragging start thumb (at 20).
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 40, Y: cy},
		})
		// Externally lower high from 80 to 50 mid-drag.
		high.Set(50)
		h.Frame()
		// Drag start far right: limit = 50 - 15 = 35, nearest feasible grid point <= 35 is 30.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + 8 + 180, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: r.X + 8 + 180, Y: cy},
		})
		h.Frame()
		if low.Peek() != 30 || high.Peek() != 50 {
			t.Fatalf("after external high update + grid snap got [%v, %v], want [30, 50]", low.Peek(), high.Peek())
		}
	})

	t.Run("min_gap_keyboard_rtl_vertical_cancel_and_sanitize", func(t *testing.T) {
		t.Parallel()
		low := core.NewState(float32(80)) // deliberately swapped with high=30
		high := core.NewState(float32(30))
		hide := core.NewState(false)
		var ends [][2]float32

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				if hide.Get(cx) {
					return core.Div()
				}
				return core.Column(
					widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).
						ID("rs-gap").
						Step(10).
						MinGap(20).
						ThumbLabels("Min", "Max").
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) {
							low.Set(s)
							high.Set(e)
						}).
						OnChangeEnd(func(_ *core.Cx, s, e float32) {
							ends = append(ends, [2]float32{s, e})
						}).
						Element(),
					widgets.RangeSlider(float32(math.NaN()), 90, 0, 100).
						ID("rs-vert").
						Vertical().
						MinGap(150).
						Invalid(true).
						ReadOnly(true).
						Element(),
				)
			}),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithSize(300, 220),
		)
		defer h.Close()

		// Tab focuses start thumb; End clamps at high - minGap = 60.
		h.Press(core.KeyTab)
		h.Press(core.KeyEnd)
		h.Frame()
		if low.Peek() != 60 || high.Peek() != 80 {
			t.Fatalf("after start End got [%v, %v], want [60, 80]", low.Peek(), high.Peek())
		}
		// In RTL, Right decrements start by step 10 -> 50.
		h.Press(core.KeyRight)
		h.Frame()
		if low.Peek() != 50 {
			t.Fatalf("after RTL Right got low=%v, want 50", low.Peek())
		}

		// Tab focuses end thumb; Home clamps at low + minGap = 70.
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		h.Frame()
		if high.Peek() != 70 {
			t.Fatalf("after end Home got high=%v, want 70", high.Peek())
		}

		// Verify pointer cancel cleanly ends drag and fires OnChangeEnd once.
		info, ok := h.Find("rs-gap")
		if !ok {
			t.Fatal("rs-gap not found")
		}
		rect := info.Bounds()
		beforeCancel := len(ends)
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8, Y: rect.Y + rect.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Position: core.Point{X: rect.X + 8, Y: rect.Y + rect.Height/2},
		})
		h.Frame()
		if len(ends) != beforeCancel+1 {
			t.Fatalf("cancel ends = %d, want %d", len(ends), beforeCancel+1)
		}

		// Drag and unmount triggers onLost once.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8, Y: rect.Y + rect.Height/2},
		})
		h.Frame()
		beforeEnds := len(ends)
		hide.Set(true)
		h.Frame()
		if len(ends) != beforeEnds+1 {
			t.Fatalf("unmount onLost ends = %d, want %d", len(ends), beforeEnds+1)
		}

		var nilRS *widgets.RangeSliderElement
		if nilRS.Step(1).MinGap(1).Vertical().OnChange(nil).OnChangeEnd(nil).Disabled(true).
			ReadOnly(true).Invalid(true).Label("x").ThumbLabels("a", "b").Style().
			Paint(core.PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").Key("k").
			GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil RangeSliderElement must stay nil")
		}
	})
}
