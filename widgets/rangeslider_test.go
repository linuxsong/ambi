package widgets_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestRangeSliderSetValueReceipt(t *testing.T) {
	t.Parallel()
	low := core.NewState(float32(20))
	high := core.NewState(float32(80))
	changes, ends := 0, 0
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).
			ID("range-receipt").
			OnChange(func(_ *core.Cx, start, end float32) {
				changes++
				low.Set(start)
				high.Set(end)
			}).
			OnChangeEnd(func(_ *core.Cx, _, _ float32) { ends++ }).
			Element()
	}))
	defer h.Close()

	if !h.PerformAction("range-receipt-start", "set_value", "30") || low.Peek() != 30 || high.Peek() != 80 || changes != 1 || ends != 1 {
		t.Fatalf("valid set_value range=[%v,%v] changes=%d ends=%d", low.Peek(), high.Peek(), changes, ends)
	}
	for _, raw := range []string{"not-a-number", "NaN", "Inf"} {
		if h.PerformAction("range-receipt-start", "set_value", raw) {
			t.Fatalf("set_value(%q) succeeded", raw)
		}
	}
	if low.Peek() != 30 || high.Peek() != 80 || changes != 1 || ends != 1 {
		t.Fatalf("invalid set_value range=[%v,%v] changes=%d ends=%d", low.Peek(), high.Peek(), changes, ends)
	}

	h.App().SetAgentCapability(core.Mutate)
	client := h.Agent()
	defer client.Close()
	if _, err := client.Hello(agent.HelloParams{Client: "range-receipt", Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate}}); err != nil {
		t.Fatalf("Agent Hello: %v", err)
	}
	observed, err := client.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Agent Observe: %v", err)
	}
	_, err = client.Act(agent.ActParams{Rev: observed.Rev, Target: "range-receipt-start", Op: agent.OpSetValue, Value: []byte(`"not-a-number"`)})
	assertWidgetAgentBadRequest(t, err)
	if low.Peek() != 30 || high.Peek() != 80 || changes != 1 || ends != 1 {
		t.Fatalf("Agent invalid set_value range=[%v,%v] changes=%d ends=%d", low.Peek(), high.Peek(), changes, ends)
	}
}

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

	t.Run("r2_mingap_maxfloat32_hard_endpoints_readonly_focus_and_coincident", func(t *testing.T) {
		t.Parallel()
		// 1. MaxFloat32 MinGap & range must not overflow intermediate float32 arithmetic.
		bigLo := core.NewState(float32(0))
		bigHi := core.NewState(float32(0))
		// 2. Non-divisible step hard endpoints: Step(3) on [0, 10] allows reaching 10.
		epLo := core.NewState(float32(3))
		epHi := core.NewState(float32(6))
		// 3. Read-only passive OnPointer focuses thumb and returns false so parent OnClick fires.
		parentClicks := 0
		// 4. Coincident edge/zero-span pickup priorities.
		zeroLo := core.NewState(float32(5))
		zeroHi := core.NewState(float32(5))
		edgeLo := core.NewState(float32(0))
		edgeHi := core.NewState(float32(0))
		hiEdgeLo := core.NewState(float32(100))
		hiEdgeHi := core.NewState(float32(100))

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.RangeSlider(bigLo.Get(cx), bigHi.Get(cx), -math.MaxFloat32, math.MaxFloat32).
						ID("rs-big").
						MinGap(math.MaxFloat32).
						OnChange(func(_ *core.Cx, s, e float32) { bigLo.Set(s); bigHi.Set(e) }).
						Element(),
					widgets.RangeSlider(epLo.Get(cx), epHi.Get(cx), 0, 10).
						ID("rs-ep").
						Step(3).
						MinGap(20).MinGap(float32(math.NaN())). // NaN overrides prior MinGap to 0.
						ThumbLabels("ep-start", "ep-end").
						OnChange(func(_ *core.Cx, s, e float32) { epLo.Set(s); epHi.Set(e) }).
						Element(),
					core.Div(
						widgets.RangeSlider(20, 80, 0, 100).
							ID("rs-ro-click").
							ReadOnly(true).
							ThumbLabels("ro-start", "ro-end").
							Style(core.NewStyle().Width(216).Build()).
							Element(),
					).ID("ro-parent").OnClick(func(*core.Cx) { parentClicks++ }),
					widgets.RangeSlider(zeroLo.Get(cx), zeroHi.Get(cx), 5, 5).
						ID("rs-zero").
						ThumbLabels("z-start", "z-end").
						Style(core.NewStyle().Width(216).Build()).
						Element(),
					widgets.RangeSlider(edgeLo.Get(cx), edgeHi.Get(cx), 0, 100).
						ID("rs-lo").
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) { edgeLo.Set(s); edgeHi.Set(e) }).
						Element(),
					widgets.RangeSlider(hiEdgeLo.Get(cx), hiEdgeHi.Get(cx), 0, 100).
						ID("rs-hi").
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) { hiEdgeLo.Set(s); hiEdgeHi.Set(e) }).
						Element(),
				)
			}),
			dev.WithSize(300, 320),
		)
		defer h.Close()

		findSliderByLabel := func(label string) core.SemNode {
			var found core.SemNode
			var walk func(n core.SemNode)
			walk = func(n core.SemNode) {
				if n.Role() == core.RoleSlider && n.Label() == label {
					found = n
				}
				for i := range n.ChildCount() {
					walk(n.Child(i))
				}
			}
			walk(h.SemanticTree().Root())
			return found
		}

		// MaxFloat32 range normalizes with exact values, ordering, and bounds.
		bigS, okS := h.Find("rs-big-start")
		bigE, okE := h.Find("rs-big-end")
		if !okS || !okE {
			t.Fatal("rs-big derived thumb IDs missing")
		}
		var bsVal, beVal float64
		if _, err := fmt.Sscanf(bigS.Value(), "%f", &bsVal); err != nil {
			t.Fatalf("parse rs-big-start %q: %v", bigS.Value(), err)
		}
		if _, err := fmt.Sscanf(bigE.Value(), "%f", &beVal); err != nil {
			t.Fatalf("parse rs-big-end %q: %v", bigE.Value(), err)
		}
		if bsVal != 0 || float32(beVal) != math.MaxFloat32 {
			t.Fatalf("MaxFloat32 RangeSlider got [%v, %v], want [0, MaxFloat32]", bsVal, beVal)
		}
		if loR, hiR, ok := bigE.Range(); !ok || float32(loR) != math.MaxFloat32 || float32(hiR) != math.MaxFloat32 {
			t.Fatalf("rs-big-end Range=(%v, %v, %v), want (MaxFloat32, MaxFloat32, true)", loR, hiR, ok)
		}

		// Non-divisible step hard endpoint: assert derived IDs directly without silent fallback.
		if !h.PerformAction("rs-ep-end", "set_value", "10") || epHi.Peek() != 10 {
			t.Fatalf("rs-ep-end set_value(10) got %v, want 10", epHi.Peek())
		}
		if !h.PerformAction("rs-ep-start", "increment", "") || epLo.Peek() != 6 {
			t.Fatalf("rs-ep-start increment got %v, want 6", epLo.Peek())
		}
		if !h.PerformAction("rs-ep-end", "decrement", "") || epHi.Peek() != 9 {
			t.Fatalf("rs-ep-end decrement got %v, want 9", epHi.Peek())
		}

		// Read-only RangeSlider focuses end thumb on PointerDown without swallowing parent OnClick.
		roRS, ok := h.Find("rs-ro-click")
		if !ok {
			t.Fatal("rs-ro-click not found")
		}
		rr := roRS.Bounds()
		h.ClickAt(core.Point{X: rr.X + 8 + 160, Y: rr.Y + rr.Height/2})
		h.Frame()
		roEnd := findSliderByLabel("ro-end")
		if parentClicks != 1 {
			t.Fatalf("read-only RangeSlider swallowed parent click: parentClicks=%d, want 1", parentClicks)
		}
		if !roEnd.Valid() || h.FocusedNode() != roEnd.NodeID() {
			t.Fatalf("read-only RangeSlider did not focus end thumb: focused=%v want=%v", h.FocusedNode(), roEnd.NodeID())
		}

		// Zero-span lo==hi picks start by default, or preserves end if end is already focused.
		zRS, _ := h.Find("rs-zero")
		zr := zRS.Bounds()
		zStart := findSliderByLabel("z-start")
		zEnd := findSliderByLabel("z-end")
		h.ClickAt(zr.Center())
		h.Frame()
		if h.FocusedNode() != zStart.NodeID() {
			t.Fatalf("zero-span default pick focused %v, want z-start %v", h.FocusedNode(), zStart.NodeID())
		}
		h.Focus(zEnd.NodeID())
		h.Frame()
		h.ClickAt(zr.Center())
		h.Frame()
		if h.FocusedNode() != zEnd.NodeID() {
			t.Fatalf("zero-span with end focused changed focus to %v, want z-end %v", h.FocusedNode(), zEnd.NodeID())
		}

		// Coincident at lo picks end even when dragging left; coincident at hi picks start even when dragging right.
		loRS, _ := h.Find("rs-lo")
		lr := loRS.Bounds()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: lr.X + 8, Y: lr.Y + lr.Height/2},
		})
		// Different pointer type sharing the same PointerID must not interfere.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerTouch, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: lr.X + 8 + 100, Y: lr.Y + lr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: lr.X + 8 + 60, Y: lr.Y + lr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: lr.X + 8 + 60, Y: lr.Y + lr.Height/2},
		})
		h.Frame()
		if edgeLo.Peek() != 0 || edgeHi.Peek() != 30 {
			t.Fatalf("coincident at lo drag got [%v, %v], want [0, 30]", edgeLo.Peek(), edgeHi.Peek())
		}

		hiRS, _ := h.Find("rs-hi")
		hr := hiRS.Bounds()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: hr.X + 8 + 200, Y: hr.Y + hr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: hr.X + 8 + 140, Y: hr.Y + hr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: hr.X + 8 + 140, Y: hr.Y + hr.Height/2},
		})
		h.Frame()
		if hiEdgeLo.Peek() != 70 || hiEdgeHi.Peek() != 100 {
			t.Fatalf("coincident at hi drag got [%v, %v], want [70, 100]", hiEdgeLo.Peek(), hiEdgeHi.Peek())
		}
	})

	t.Run("r5_modified_keys_and_disabled_instance", func(t *testing.T) {
		t.Parallel()
		modifiedChanges := 0
		disabledLo := core.NewState(float32(20))
		disabledHi := core.NewState(float32(80))
		disabledChanges := 0
		disabledEnds := 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.RangeSlider(20, 80, 0, 100).
						ID("rs-modified").
						OnChange(func(_ *core.Cx, _, _ float32) { modifiedChanges++ }).
						Element(),
					widgets.RangeSlider(disabledLo.Get(cx), disabledHi.Get(cx), 0, 100).
						ID("rs-disabled").
						Disabled(true).
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, lo, hi float32) {
							disabledChanges++
							disabledLo.Set(lo)
							disabledHi.Set(hi)
						}).
						OnChangeEnd(func(_ *core.Cx, _, _ float32) { disabledEnds++ }).
						Element(),
				)
			}),
			dev.WithSize(300, 140),
		)
		defer h.Close()

		modifiedStart, ok := h.Find("rs-modified-start")
		if !ok {
			t.Fatal("rs-modified-start not found")
		}
		h.Focus(modifiedStart.NodeID())
		h.Frame()
		h.Press(core.KeyRight, core.ModifierShift)
		h.Frame()
		if modifiedStart.Value() != "20" || modifiedChanges != 0 {
			t.Fatalf("Shift+Right changed start to %q and triggered %d OnChange calls, want value 20 and zero calls", modifiedStart.Value(), modifiedChanges)
		}

		disabledStart, startErr := dev.Inspect(h, "rs-disabled-start")
		disabledEnd, endErr := dev.Inspect(h, "rs-disabled-end")
		if startErr != nil || endErr != nil {
			t.Fatal("disabled RangeSlider thumbs not found")
		}
		if disabledStart.Focusable || disabledEnd.Focusable {
			t.Fatalf("disabled thumb focusability = [%v, %v], want [false, false]", disabledStart.Focusable, disabledEnd.Focusable)
		}
		h.Focus(disabledStart.NodeID)
		h.Frame()
		if h.FocusedNode() == disabledStart.NodeID {
			t.Fatal("disabled start thumb accepted focus")
		}
		h.Focus(disabledEnd.NodeID)
		h.Frame()
		if h.FocusedNode() == disabledEnd.NodeID {
			t.Fatal("disabled end thumb accepted focus")
		}
		h.Blur()
		h.Frame()
		h.Press(core.KeyRight)
		h.Press(core.KeyEnd)
		h.Frame()

		disabled, ok := h.Find("rs-disabled")
		if !ok {
			t.Fatal("rs-disabled not found")
		}
		rect := disabled.Bounds()
		cy := rect.Y + rect.Height/2
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8 + 40, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: rect.X + 8 + 120, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: rect.X + 8 + 120, Y: cy},
		})
		h.Frame()
		if disabledLo.Peek() != 20 || disabledHi.Peek() != 80 {
			t.Fatalf("disabled RangeSlider values = [%v, %v], want [20, 80]", disabledLo.Peek(), disabledHi.Peek())
		}
		if disabledChanges != 0 || disabledEnds != 0 {
			t.Fatalf("disabled RangeSlider callbacks = {change:%d end:%d}, want zero", disabledChanges, disabledEnds)
		}
	})

	t.Run("r3_directed_rounding_hard_right_bound_undecided_focus_and_layers", func(t *testing.T) {
		t.Parallel()
		hrLo := core.NewState(float32(0))
		hrHi := core.NewState(float32(11))
		roConsumed := 0
		dragRO := core.NewState(false)
		dragLo := core.NewState(float32(20))
		dragHi := core.NewState(float32(80))
		var dragEnds [][2]float32
		step7Lo := core.NewState(float32(0))
		step7Hi := core.NewState(float32(10))

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					// 1. Large-magnitude MinGap must hold float64(end)-float64(start) >= float64(gap) via directed rounding.
					widgets.RangeSlider(1e34, 1e34, 0, 1e35).
						ID("rs-prec").
						MinGap(4e24).
						Element(),
					// 2. Non-divisible step hard right bound: dragging start near 10.5 reaches 11 (not 8).
					widgets.RangeSlider(hrLo.Get(cx), hrHi.Get(cx), 0, 11).
						ID("rs-hard").
						Step(4).
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) { hrLo.Set(s); hrHi.Set(e) }).
						Element(),
					// 3. Coincident mid-range tap focuses start (or keeps end if already focused).
					widgets.RangeSlider(50, 50, 0, 100).
						ID("rs-mid").
						Style(core.NewStyle().Width(216).Build()).
						Element(),
					// 4. Read-only padded RangeSlider inside a PointerDown-consuming parent still focuses end thumb.
					core.Div(
						widgets.RangeSlider(20, 80, 0, 100).
							ID("rs-ro-pad").
							ReadOnly(true).
							Style(core.NewStyle().Width(240).Padding(10).Border(2, core.ColorBorder).Build()).
							Element(),
					).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
						if ev.Phase == core.PointerDown {
							roConsumed++
							return true
						}
						return false
					}),
					// 5. Switching to ReadOnly mid-drag releases capture and emits OnChangeEnd once.
					widgets.RangeSlider(dragLo.Get(cx), dragHi.Get(cx), 0, 100).
						ID("rs-drag-ro").
						ReadOnly(dragRO.Get(cx)).
						Style(core.NewStyle().Width(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) { dragLo.Set(s); dragHi.Set(e) }).
						OnChangeEnd(func(_ *core.Cx, s, e float32) { dragEnds = append(dragEnds, [2]float32{s, e}) }).
						Element(),
					// 6. Step(7) decrement from 10 lands on highest grid point 7.
					widgets.RangeSlider(step7Lo.Get(cx), step7Hi.Get(cx), 0, 10).
						ID("rs-step7").
						Step(7).
						OnChange(func(_ *core.Cx, s, e float32) { step7Lo.Set(s); step7Hi.Set(e) }).
						Element(),
					// 7. Exact +Inf / -Inf clamping on RangeSlider.
					widgets.RangeSlider(float32(math.Inf(-1)), float32(math.Inf(1)), -10, 10).
						ID("rs-inf").
						Element(),
				)
			}),
			dev.WithSize(320, 360),
		)
		defer h.Close()
		h.Settle()

		// 1. Check directed rounding preserves MinGap.
		ps, ok := h.Find("rs-prec-start")
		pe, ok2 := h.Find("rs-prec-end")
		if !ok || !ok2 {
			t.Fatal("derived rs-prec-start/end IDs missing")
		}
		var startF, endF float64
		if _, err := fmt.Sscanf(ps.Value(), "%f", &startF); err != nil {
			t.Fatalf("parse ps %q: %v", ps.Value(), err)
		}
		if _, err := fmt.Sscanf(pe.Value(), "%f", &endF); err != nil {
			t.Fatalf("parse pe %q: %v", pe.Value(), err)
		}
		if endF-startF < float64(float32(4e24)) {
			t.Fatalf("directed rounding lost MinGap: start=%g end=%g diff=%g", startF, endF, endF-startF)
		}

		// 2. Drag start to ~10.5 on [0, 11] with Step(4) -> lands at hard bound 11 (not 8).
		hr, _ := h.Find("rs-hard")
		hrr := hr.Bounds()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: hrr.X + 8, Y: hrr.Y + hrr.Height/2},
		})
		targetX := hrr.X + 8 + 200*(10.5/11.0)
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: targetX, Y: hrr.Y + hrr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: targetX, Y: hrr.Y + hrr.Height/2},
		})
		h.Frame()
		if hrLo.Peek() != 11 {
			t.Fatalf("start dragged to 10.5 on [0,11] Step(4) got %v, want 11", hrLo.Peek())
		}

		// 3. Coincident tap at 50 immediately focuses start, or preserves end if end is focused.
		mid, _ := h.Find("rs-mid")
		midStart, _ := h.Find("rs-mid-start")
		midEnd, _ := h.Find("rs-mid-end")
		h.ClickAt(mid.Bounds().Center())
		h.Frame()
		if h.FocusedNode() != midStart.NodeID() {
			t.Fatalf("coincident mid tap focused %v, want rs-mid-start %v", h.FocusedNode(), midStart.NodeID())
		}
		h.Focus(midEnd.NodeID())
		h.Frame()
		h.ClickAt(mid.Bounds().Center())
		h.Frame()
		if h.FocusedNode() != midEnd.NodeID() {
			t.Fatalf("coincident mid tap with end focused shifted focus to %v, want rs-mid-end %v", h.FocusedNode(), midEnd.NodeID())
		}

		// 4. Read-only padded RangeSlider inside PointerDown-consuming parent focuses end thumb.
		roPad, _ := h.Find("rs-ro-pad")
		roPadEnd, _ := h.Find("rs-ro-pad-end")
		rr := roPad.Bounds()
		h.ClickAt(core.Point{X: rr.X + 12 + 8 + 160, Y: rr.Y + rr.Height/2})
		h.Frame()
		if roConsumed != 1 || h.FocusedNode() != roPadEnd.NodeID() {
			t.Fatalf("readonly padded RangeSlider focus failed: consumed=%d focused=%v want=%v", roConsumed, h.FocusedNode(), roPadEnd.NodeID())
		}

		// 5. Switching to ReadOnly mid-drag releases capture, freezes value, emits OnChangeEnd once,
		// and allows a fresh drag with a new pointer after returning to editable mode.
		dr, _ := h.Find("rs-drag-ro")
		drr := dr.Bounds()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: drr.X + 8 + 40, Y: drr.Y + drr.Height/2},
		})
		dragRO.Set(true)
		h.Frame()
		frozenLo, frozenHi := dragLo.Peek(), dragHi.Peek()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: drr.X + 8 + 100, Y: drr.Y + drr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: drr.X + 8 + 100, Y: drr.Y + drr.Height/2},
		})
		h.Frame()
		if len(dragEnds) != 1 || dragLo.Peek() != frozenLo || dragHi.Peek() != frozenHi {
			t.Fatalf("mid-drag ReadOnly leak: ends=%v got=[%v,%v] frozen=[%v,%v]", dragEnds, dragLo.Peek(), dragHi.Peek(), frozenLo, frozenHi)
		}
		dragRO.Set(false)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, Primary: true, PointerID: 8,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: drr.X + 8 + 80, Y: drr.Y + drr.Height/2},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, Primary: true, PointerID: 8,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: drr.X + 8 + 80, Y: drr.Y + drr.Height/2},
		})
		h.Frame()
		if len(dragEnds) != 2 || math.Abs(float64(dragLo.Peek()-40)) > 0.5 {
			t.Fatalf("re-drag after ReadOnly release failed: ends=%v lo=%v, want len=2 lo=40", dragEnds, dragLo.Peek())
		}

		// 6. Step(7) decrement from 10 lands on 7.
		if !h.PerformAction("rs-step7-end", "decrement", "") || step7Hi.Peek() != 7 {
			t.Fatalf("rs-step7-end decrement = %v, want 7", step7Hi.Peek())
		}

		// 7. Exact -Inf / +Inf clamping.
		infS, _ := h.Find("rs-inf-start")
		infE, _ := h.Find("rs-inf-end")
		if infS.Value() != "-10" || infE.Value() != "10" {
			t.Fatalf("RangeSlider(-Inf, +Inf, -10, 10) got [%q, %q], want ['-10', '10']", infS.Value(), infE.Value())
		}
	})

	t.Run("r4_decimal_step_monotonic_vertical_and_dynamic_grid_snap", func(t *testing.T) {
		t.Parallel()
		lo := core.NewState(float32(0))
		hi := core.NewState(float32(1))
		vLo := core.NewState(float32(20))
		vHi := core.NewState(float32(80))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Row(
					widgets.RangeSlider(lo.Get(cx), hi.Get(cx), 0, 1).
						ID("rs-dec").
						Step(0.1).
						MinGap(0.25).
						OnChange(func(_ *core.Cx, s, e float32) { lo.Set(s); hi.Set(e) }).
						Element(),
					widgets.RangeSlider(vLo.Get(cx), vHi.Get(cx), 0, 100).
						ID("rs-v").
						Vertical().
						Step(10).
						MinGap(20).
						Style(core.NewStyle().Height(216).Build()).
						OnChange(func(_ *core.Cx, s, e float32) { vLo.Set(s); vHi.Set(e) }).
						Element(),
				)
			}),
			dev.WithSize(320, 260),
		)
		defer h.Close()

		// Start thumb increments monotonically to grid point 0.7 (clamped <= 1.0 - 0.25 = 0.75).
		prev := lo.Peek()
		for i := 1; i <= 7; i++ {
			if !h.PerformAction("rs-dec-start", "increment", "") {
				t.Fatalf("rs-dec-start increment %d failed", i)
			}
			h.Frame()
			cur := lo.Peek()
			if cur <= prev {
				t.Fatalf("rs-dec-start step %d stalled/rebounded: prev=%v cur=%v", i, prev, cur)
			}
			prev = cur
		}
		if math.Abs(float64(lo.Peek()-0.7)) > 1e-6 {
			t.Fatalf("rs-dec-start at 0.75 dynamic bound got %v, want 0.7", lo.Peek())
		}
		// One more increment must stay at 0.7 (gridPointLE32 prevents jumping to 0.75 or bouncing).
		h.PerformAction("rs-dec-start", "increment", "")
		h.Frame()
		if math.Abs(float64(lo.Peek()-0.7)) > 1e-6 {
			t.Fatalf("rs-dec-start beyond dynamic bound got %v, want 0.7", lo.Peek())
		}
		// Off-grid dynamic snap for end thumb with MinGap(0.25): set start=0, end=0.5, PageDown decrements monotonically.
		lo.Set(0)
		hi.Set(0.25)
		h.Frame()
		h.PerformAction("rs-dec-end", "set_value", "0.2")
		h.Frame()
		if math.Abs(float64(hi.Peek()-0.3)) > 1e-6 {
			t.Fatalf("rs-dec-end dynamic lower bound 0.25 snap got %v, want 0.3", hi.Peek())
		}
		// Hard-boundary early exit when start is already at 0.
		h.PerformAction("rs-dec-start", "decrement", "")
		h.Frame()
		if lo.Peek() != 0 {
			t.Fatalf("rs-dec-start at min changed to %v", lo.Peek())
		}

		// Vertical orientation and Up/Down/PageUp/PageDown keys.
		vs, ok := h.Find("rs-v-start")
		if !ok || vs.Orientation() != core.OrientationVertical {
			t.Fatalf("rs-v-start orientation = (%v, %v), want OrientationVertical", ok, vs.Orientation())
		}
		h.Focus(vs.NodeID())
		h.Frame()
		h.Press(core.KeyUp)
		h.Frame()
		if vLo.Peek() != 30 {
			t.Fatalf("vertical KeyUp got vLo=%v, want 30", vLo.Peek())
		}
		h.Press(core.KeyPageUp)
		h.Frame()
		if vLo.Peek() != 40 {
			t.Fatalf("vertical KeyPageUp got vLo=%v, want 40", vLo.Peek())
		}
		h.Press(core.KeyDown)
		h.Frame()
		if vLo.Peek() != 30 {
			t.Fatalf("vertical KeyDown got vLo=%v, want 30", vLo.Peek())
		}
		h.Press(core.KeyPageDown)
		h.Frame()
		if vLo.Peek() != 20 {
			t.Fatalf("vertical KeyPageDown got vLo=%v, want 20", vLo.Peek())
		}
	})
}
