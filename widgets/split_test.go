package widgets_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestSplitViewDragDoubleClickCollapseAndSemantics(t *testing.T) {
	t.Parallel()

	t.Run("horizontal_fixed_flex_drag_collapse_and_double_click_reset", func(t *testing.T) {
		t.Parallel()
		var resizes []float32
		var ends []float32
		var collapses []bool
		collapsed := core.NewState(false)
		leftSize := core.NewState(float32(120))

		strs := widgets.NewStrings(widgets.Strings{
			ResizePane: func(label string) string { return "Adjust " + label },
		})

		svRef := core.NewRef()
		svGK := core.NewGlobalKey()
		h := dev.NewHeadless(
			widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("Left")).
						ID("left").
						Key("left").
						Label("Sidebar").
						Size(leftSize.Get(cx)).
						MinSize(60).
						MaxSize(240).
						Collapsible().
						Collapsed(collapsed.Get(cx)).
						OnCollapse(func(_ *core.Cx, c bool) {
							collapses = append(collapses, c)
							collapsed.Set(c)
						}).
						OnResize(func(_ *core.Cx, v float32) {
							resizes = append(resizes, v)
							leftSize.Set(v)
						}).
						OnResizeEnd(func(_ *core.Cx, v float32) {
							ends = append(ends, v)
						}),
					widgets.Pane(core.Text("Main")).
						ID("main").
						Key("main").
						Label("Editor").
						Flex(1),
				).
					ID("sv").
					ScopeID("svs").
					Key("svk").
					GlobalKey(svGK).
					Ref(svRef).
					Private().
					Paint(core.PaintBindings{}).
					Style(core.NewStyle().Width(406).Height(200).Build()).
					Element()
			})),
			dev.WithSize(440, 240),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		divSem, ok := h.Find("svs/left-divider")
		if !ok || divSem.Role() != core.RoleSeparator || divSem.Label() != "Adjust Sidebar" {
			t.Fatalf("divider sem = (%v, role=%v, label=%q)", ok, divSem.Role(), divSem.Label())
		}
		divRect := divSem.Bounds()
		startX := divRect.X + divRect.Width/2
		cy := divRect.Y + divRect.Height/2

		// Drag right by +50 -> 170.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: startX, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: startX + 50, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: startX + 50, Y: cy},
		})
		h.Frame()
		if math.Abs(float64(leftSize.Peek()-170)) > 1 {
			t.Fatalf("after drag +50 leftSize = %v, want ~170", leftSize.Peek())
		}

		// Drag left past minSize/2 (30) -> snaps closed.
		divSem, _ = h.Find("svs/left-divider")
		divRect = divSem.Bounds()
		curX := divRect.X + divRect.Width/2
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: curX, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: curX - 160, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: curX - 160, Y: cy},
		})
		h.Frame()
		if !collapsed.Peek() {
			t.Fatal("expected drag below minSize/2 to collapse pane")
		}

		// Double-click resets collapsed state and restores initial size (120).
		divSem, _ = h.Find("svs/left-divider")
		divRect = divSem.Bounds()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Clicks:   2,
			Position: core.Point{X: divRect.X + divRect.Width/2, Y: cy},
		})
		h.Frame()
		if collapsed.Peek() || leftSize.Peek() != 120 {
			t.Fatalf("after double-click collapsed=%v leftSize=%v resizes=%v ends=%v collapses=%v, want (false, 120)", collapsed.Peek(), leftSize.Peek(), resizes, ends, collapses)
		}

		// Keyboard Right (+10 -> 130), Enter toggles collapse, increment reopens.
		h.Press(core.KeyTab)
		h.Press(core.KeyRight)
		h.Frame()
		if math.Abs(float64(leftSize.Peek()-130)) > 1 {
			t.Fatalf("after KeyRight leftSize = %v, want ~130", leftSize.Peek())
		}
		h.Press(core.KeyEnter)
		h.Frame()
		if !collapsed.Peek() {
			t.Fatal("expected Enter to collapse pane")
		}
		if !h.PerformAction("svs/left-divider", "increment", "") {
			t.Fatal("semantic increment failed")
		}
		h.Frame()
		if collapsed.Peek() {
			t.Fatal("expected semantic increment on collapsed pane to reopen it")
		}
		if !h.PerformAction("svs/left-divider", "set_value", "260") {
			t.Fatal("semantic set_value failed")
		}
		h.Frame()
		if leftSize.Peek() != 240 {
			t.Fatalf("set_value beyond max clamped to %v, want 240", leftSize.Peek())
		}

		// Start drag and cancel -> emits OnResizeEnd once without stalling.
		divSem, _ = h.Find("svs/left-divider")
		divRect = divSem.Bounds()
		endsBeforeCancel := len(ends)
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: divRect.X + divRect.Width/2, Y: cy},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Position: core.Point{X: divRect.X + divRect.Width/2, Y: cy},
		})
		h.Frame()
		if len(ends) != endsBeforeCancel+1 {
			t.Fatalf("after PointerCancel ends = %d, want %d", len(ends), endsBeforeCancel+1)
		}
		_ = resizes
		_ = collapses
	})

	t.Run("flex_weights_vertical_rtl_and_multi_pane", func(t *testing.T) {
		t.Parallel()
		wA := core.NewState(float32(1))
		wB := core.NewState(float32(1))
		var endsA, endsB []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.SplitView(
						widgets.Pane(core.Text("A")).ID("pa").Flex(wA.Get(cx)).MinSize(80).
							OnResize(func(_ *core.Cx, v float32) { wA.Set(v) }).
							OnResizeEnd(func(_ *core.Cx, v float32) { endsA = append(endsA, v) }),
						widgets.Pane(core.Text("B")).ID("pb").Flex(wB.Get(cx)).MinSize(80).
							OnResize(func(_ *core.Cx, v float32) { wB.Set(v) }).
							OnResizeEnd(func(_ *core.Cx, v float32) { endsB = append(endsB, v) }),
					).
						ID("sv-flex").
						Style(core.NewStyle().Width(406).Height(100).Build()).
						Element(),
					widgets.SplitView(
						widgets.Pane(core.Text("Top")).ID("pt").Size(80).MinSize(40),
						widgets.Pane(core.Text("Mid")).ID("pm").Flex(1),
						widgets.Pane(core.Text("Bot")).ID("pb2").Size(60).MinSize(30),
					).
						ID("sv-vert").
						Vertical().
						Style(core.NewStyle().Width(200).Height(300).Build()).
						Element(),
				)
			}),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithSize(420, 440),
		)
		defer h.Close()

		// Focus first divider in RTL flex split; KeyHome clamps primary to MinSize=80.
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		h.Frame()
		if wA.Peek() >= wB.Peek() || len(endsA) != 1 || len(endsB) != 1 {
			t.Fatalf("flex Home wA=%v wB=%v endsA=%v endsB=%v", wA.Peek(), wB.Peek(), endsA, endsB)
		}
		h.Press(core.KeyEnd)
		h.Frame()
		if wA.Peek() <= wB.Peek() || len(endsA) != 2 || len(endsB) != 2 {
			t.Fatalf("flex End wA=%v wB=%v endsA=%v endsB=%v", wA.Peek(), wB.Peek(), endsA, endsB)
		}

		var nilPane *widgets.PaneElement
		var nilSV *widgets.SplitViewElement
		if nilPane.ID("x").Key("k").Size(1).Flex(1).MinSize(1).MaxSize(2).
			OnResize(nil).OnResizeEnd(nil).Collapsible().Collapsed(true).OnCollapse(nil).Label("l") != nil {
			t.Fatal("nil PaneElement must stay nil")
		}
		if nilSV.Vertical().Disabled(true).Style().Paint(core.PaintBindings{}).Ref(nil).Private().
			ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil SplitViewElement must stay nil")
		}
	})

	t.Run("r1_p0_2_mid_fixed_divider_ids_and_auto_key_collision", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("left").Flex(1),
				widgets.Pane(core.Text("M")).ID("mid").Size(80),
				widgets.Pane(core.Text("R")).ID("right").Flex(1),
			).Style(core.NewStyle().Width(320).Height(120).Build()).Element(),
			dev.WithSize(360, 160),
		)
		defer h.Close()
		if _, ok := h.Find("left-divider"); !ok {
			t.Fatal("expected leading-pane divider left-divider")
		}
		if _, ok := h.Find("mid-divider"); !ok {
			t.Fatal("expected leading-pane divider mid-divider")
		}

		// User ID("0") alongside anonymous pane and duplicate keys must not collide or panic.
		h2 := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("A")).ID("0").Flex(1),
				widgets.Pane(core.Text("B")).Flex(1),
				widgets.Pane(core.Text("C")).Key("dup").Size(60),
				widgets.Pane(core.Text("D")).Key("dup").Flex(1),
			).Style(core.NewStyle().Width(320).Height(120).Build()).Element(),
			dev.WithSize(360, 160),
		)
		defer h2.Close()
	})

	t.Run("r1_p0_3_single_click_compressed_fixed_and_neighbor_report", func(t *testing.T) {
		t.Parallel()
		var leftResizes []float32
		leftSize := core.NewState(float32(300))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("cl").Size(leftSize.Get(cx)).MinSize(50).
						OnResize(func(_ *core.Cx, v float32) {
							leftResizes = append(leftResizes, v)
							leftSize.Set(v)
						}),
					widgets.Pane(core.Text("R")).ID("cr").Flex(1).MinSize(50),
				).Style(core.NewStyle().Width(206).Height(100).Build()).Element()
			}),
			dev.WithSize(240, 140),
		)
		defer h.Close()
		divSem, ok := h.Find("cl-divider")
		if !ok {
			t.Fatal("cl-divider not found")
		}
		pt := divSem.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone, Position: pt,
		})
		h.Frame()
		if len(leftResizes) != 0 {
			t.Fatalf("unmoved click overwrote compressed Size(300) with %v", leftResizes)
		}
	})

	t.Run("r1_p0_3_min_zero_collapsible_and_collapsed_home_noop", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		var resizes []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("zl").Size(100).MinSize(0).Collapsible().
						Collapsed(closed.Get(cx)).
						OnCollapse(func(_ *core.Cx, c bool) { closed.Set(c) }).
						OnResize(func(_ *core.Cx, v float32) { resizes = append(resizes, v) }),
					widgets.Pane(core.Text("R")).ID("zr").Flex(1),
				).Style(core.NewStyle().Width(306).Height(120).Build()).Element()
			}),
			dev.WithSize(340, 160),
		)
		defer h.Close()
		// Pressing Home or semantic decrement on collapsed pane must not rewrite size.
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		_ = h.PerformAction("zl-divider", "decrement", "")
		h.Frame()
		if len(resizes) != 0 || !closed.Peek() {
			t.Fatalf("collapsed pane Home/decrement mutated state: closed=%v resizes=%v", closed.Peek(), resizes)
		}
		// Dragging right past threshold 0 reopens a minSize=0 collapsible pane.
		divSem, ok := h.Find("zl-divider")
		if !ok {
			t.Fatal("zl-divider not found")
		}
		pt := divSem.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.Frame()
		if closed.Peek() {
			t.Fatal("expected dragging minSize=0 collapsed pane right to reopen it")
		}
	})

	t.Run("r1_p0_1_remove_trailing_and_prepend_pane_mid_drag", func(t *testing.T) {
		t.Parallel()
		showTail := core.NewState(true)
		showHead := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var panes []*widgets.PaneElement
				if showHead.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("H")).ID("dh").Key("dh").Size(40))
				}
				panes = append(panes,
					widgets.Pane(core.Text("L")).ID("dl").Key("dl").Flex(1),
					widgets.Pane(core.Text("M")).ID("dm").Key("dm").Flex(1),
				)
				if showTail.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("T")).ID("dt").Key("dt").Size(80))
				}
				return widgets.SplitView(panes...).Style(core.NewStyle().Width(320).Height(120).Build()).Element()
			}),
			dev.WithSize(360, 160),
		)
		defer h.Close()
		divSem, ok := h.Find("dm-divider")
		if !ok {
			t.Fatal("dm-divider not found")
		}
		pt := divSem.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		// Remove trailing pane and prepend head pane mid-drag; must not panic.
		showHead.Set(true)
		showTail.Set(false)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 20, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: pt.X + 20, Y: pt.Y},
		})
		h.Frame()
	})

	t.Run("r1_de3_temporarily_absent_pane_keeps_memory", func(t *testing.T) {
		t.Parallel()
		showSide := core.NewState(true)
		var ends []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var panes []*widgets.PaneElement
				if showSide.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("S")).ID("side").Key("side").Size(100).
						OnResizeEnd(func(_ *core.Cx, v float32) { ends = append(ends, v) }))
				}
				panes = append(panes,
					widgets.Pane(core.Text("M1")).ID("m1").Key("m1").Flex(1),
					widgets.Pane(core.Text("M2")).ID("m2").Key("m2").Flex(1),
				)
				return widgets.SplitView(panes...).Style(core.NewStyle().Width(360).Height(120).Build()).Element()
			}),
			dev.WithSize(400, 160),
		)
		defer h.Close()
		h.Press(core.KeyTab)
		h.Press(core.KeyRight)
		h.Frame()
		if len(ends) != 1 || math.Abs(float64(ends[0]-110)) > 1 {
			t.Fatalf("initial resize ends=%v, want ~[110]", ends)
		}
		// Temporarily remove "side", then re-mount it; memory (110) must persist.
		showSide.Set(false)
		h.Frame()
		showSide.Set(true)
		h.Frame()
		sideSem, ok := h.Find("side")
		if !ok || math.Abs(float64(sideSem.Bounds().Width-110)) > 1 {
			t.Fatalf("re-mounted side width=%v, want ~110", sideSem.Bounds().Width)
		}
	})

	t.Run("r1_p0_3_fixed_flex_flex_neighbor_report_and_keep_positive_weight", func(t *testing.T) {
		t.Parallel()
		f1 := core.NewState(float32(1))
		f2 := core.NewState(float32(1))
		var f1Ends, f2Ends []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("Fix")).ID("ff-fix").Size(100),
					widgets.Pane(core.Text("F1")).ID("ff-1").Flex(f1.Get(cx)).
						OnResize(func(_ *core.Cx, v float32) { f1.Set(v) }).
						OnResizeEnd(func(_ *core.Cx, v float32) { f1Ends = append(f1Ends, v) }),
					widgets.Pane(core.Text("F2")).ID("ff-2").Flex(f2.Get(cx)).
						OnResize(func(_ *core.Cx, v float32) { f2.Set(v) }).
						OnResizeEnd(func(_ *core.Cx, v float32) { f2Ends = append(f2Ends, v) }),
				).Style(core.NewStyle().Width(312).Height(120).Build()).Element()
			}),
			dev.WithSize(340, 160),
		)
		defer h.Close()
		divSem, ok := h.Find("ff-1-divider")
		if !ok {
			t.Fatal("ff-1-divider not found")
		}
		pt := divSem.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.Frame()
		if len(f1Ends) != 1 || len(f2Ends) != 1 {
			t.Fatalf("expected both flex panes to receive OnResizeEnd: f1Ends=%v f2Ends=%v", f1Ends, f2Ends)
		}
		if f1.Peek() <= f2.Peek() {
			t.Fatalf("expected f1 > f2 after dragging right: f1=%v f2=%v", f1.Peek(), f2.Peek())
		}
	})

	t.Run("uncontrolled_memory_prune_and_onlost", func(t *testing.T) {
		t.Parallel()
		thirdPane := core.NewState(true)
		hide := core.NewState(false)
		var ends []float32

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				if hide.Get(cx) {
					return core.Div()
				}
				panes := []*widgets.PaneElement{
					widgets.Pane(core.Text("L")).ID("ul").Key("ul").Size(100).MinSize(40).Collapsible().
						OnResizeEnd(func(_ *core.Cx, v float32) { ends = append(ends, v) }),
					widgets.Pane(core.Text("M")).ID("um").Key("um").Flex(1),
				}
				if thirdPane.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("R")).ID("ur").Key("ur").Size(60))
				}
				return widgets.SplitView(panes...).
					Style(core.NewStyle().Width(320).Height(120).Build()).
					Element()
			}),
			dev.WithSize(360, 160),
		)
		defer h.Close()

		// Adjust uncontrolled pane via keyboard and verify remembered collapse.
		h.Press(core.KeyTab)
		h.Press(core.KeyRight)
		h.Frame()
		if len(ends) != 1 || math.Abs(float64(ends[0]-110)) > 1 {
			t.Fatalf("uncontrolled KeyRight ends = %v, want ~[110]", ends)
		}
		h.Press(core.KeyEnter)
		h.Frame()
		h.Press(core.KeyEnter)
		h.Frame()

		// Remove third pane to trigger syncInitialPaneMemory pruning.
		thirdPane.Set(false)
		h.Frame()

		// Drag and unmount to trigger handleLost cleanup.
		divSem, ok := h.Find("ul-divider")
		if !ok {
			t.Fatal("ul-divider not found")
		}
		r := divSem.Bounds()
		endsBefore := len(ends)
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: core.Point{X: r.X + r.Width/2, Y: r.Y + r.Height/2},
		})
		h.Frame()
		hide.Set(true)
		h.Frame()
		if len(ends) != endsBefore+1 {
			t.Fatalf("unmount onLost ends = %d, want %d", len(ends), endsBefore+1)
		}
	})
}
