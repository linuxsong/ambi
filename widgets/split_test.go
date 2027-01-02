package widgets_test

import (
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/agent"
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
		divider, _ := h.Find("pa-divider")
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Clicks: 2, Position: divider.Bounds().Center(),
		})
		h.Settle()
		if wA.Peek() != 1 || wB.Peek() != 1 || len(endsA) != 3 || len(endsB) != 3 {
			t.Fatalf("flex double-click reset wA=%v wB=%v endsA=%v endsB=%v", wA.Peek(), wB.Peek(), endsA, endsB)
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

	t.Run("r2_observed_px_value_and_valid_range_semantics", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.SplitView(
						widgets.Pane(core.Text("L")).ID("ol").Size(120).MinSize(60).MaxSize(240).
							Collapsible().Collapsed(closed.Get(cx)).
							OnCollapse(func(_ *core.Cx, value bool) { closed.Set(value) }),
						widgets.Pane(core.Text("R")).ID("or").Flex(1).MinSize(80),
					).Style(core.NewStyle().Width(306).Height(80).Build()).Element(),
					widgets.SplitView(
						widgets.Pane(core.Text("A")).ID("oa").Size(80).MinSize(80),
						widgets.Pane(core.Text("B")).ID("ob").Size(80).MinSize(80),
					).Style(core.NewStyle().Width(100).Height(80).Build()).Element(),
				)
			}),
			dev.WithSize(360, 220),
		)
		defer h.Close()

		// Before Settle (initial commit before OnSizeChange fires), expanded divider omits Value and Range.
		div1, ok := h.Find("ol-divider")
		if !ok {
			t.Fatal("ol-divider not found")
		}
		if div1.Value() != "" {
			t.Fatalf("first-frame unobserved expanded divider leaked Value=%q", div1.Value())
		}
		if _, _, hasRange := div1.Range(); hasRange {
			t.Fatal("first-frame unobserved divider leaked Range")
		}

		// After Settle, observed pixels and valid range [0, min(240, 300-80)=220] are published.
		h.Settle()
		div1, _ = h.Find("ol-divider")
		if div1.Value() != "120" {
			t.Fatalf("settled divider Value=%q, want '120'", div1.Value())
		}
		lo, hi, hasRange := div1.Range()
		if !hasRange || lo != 0 || math.Abs(hi-220) > 1 {
			t.Fatalf("settled collapsible Range=(%v, %v, %v), want (0, 220, true)", lo, hi, hasRange)
		}

		// Over-constrained non-collapsible split (lo > hi) omits Range completely.
		div2, _ := h.Find("oa-divider")
		if _, _, hasRange := div2.Range(); hasRange {
			t.Fatal("over-constrained non-collapsible split must omit Range")
		}

		// Collapsed state exports Value="0" and Range(0, hi).
		closed.Set(true)
		h.Settle()
		div1, _ = h.Find("ol-divider")
		if div1.Value() != "0" {
			t.Fatalf("collapsed divider Value=%q, want '0'", div1.Value())
		}
		lo, hi, hasRange = div1.Range()
		if !hasRange || lo != 0 || math.Abs(hi-220) > 1 {
			t.Fatalf("collapsed Range=(%v, %v, %v), want (0, 220, true)", lo, hi, hasRange)
		}
	})

	t.Run("r2_atomic_set_value_bidirectional_collapse", func(t *testing.T) {
		t.Parallel()
		size := core.NewState(float32(120))
		closed := core.NewState(false)
		var events []string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("al").Size(size.Get(cx)).MinSize(60).MaxSize(240).
						Collapsible().Collapsed(closed.Get(cx)).
						OnCollapse(func(_ *core.Cx, c bool) {
							if c {
								events = append(events, "collapse:true")
							} else {
								events = append(events, "collapse:false")
							}
							closed.Set(c)
						}).
						OnResize(func(_ *core.Cx, v float32) {
							events = append(events, "resize")
							size.Set(v)
						}).
						OnResizeEnd(func(_ *core.Cx, v float32) {
							events = append(events, "end")
						}),
					widgets.Pane(core.Text("R")).ID("ar").Flex(1),
				).Style(core.NewStyle().Width(306).Height(100).Build()).Element()
			}),
			dev.WithSize(360, 140),
		)
		defer h.Close()
		h.Settle()

		// Expanded -> below minSize/2 (30) collapses atomically and keeps remembered size 120.
		if !h.PerformAction("al-divider", "set_value", "10") {
			t.Fatal("set_value 10 failed")
		}
		h.Settle()
		if !closed.Peek() || size.Peek() != 120 {
			t.Fatalf("after set_value(10): closed=%v size=%v events=%v", closed.Peek(), size.Peek(), events)
		}

		// Collapsed -> above minSize/2 atomically opens AND applies target 150 in one call.
		events = nil
		if !h.PerformAction("al-divider", "set_value", "150") {
			t.Fatal("set_value 150 failed")
		}
		h.Settle()
		if closed.Peek() || size.Peek() != 150 {
			t.Fatalf("after set_value(150): closed=%v size=%v events=%v, want (false, 150)", closed.Peek(), size.Peek(), events)
		}
		if !slices.Equal(events, []string{"collapse:false", "resize", "end"}) {
			t.Fatalf("atomic reopen events = %v, want [collapse:false resize end]", events)
		}
	})

	t.Run("r2_drag_disable_snapshot_and_same_gesture_collapse", func(t *testing.T) {
		t.Parallel()
		disabled := core.NewState(false)
		var ends []float32
		var collapses []bool
		// Intentionally do NOT commit OnCollapse back to props to prove drag tracks local c.drag.collapsed.
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("gl").Size(100).MinSize(60).MaxSize(240).
						Collapsible().Collapsed(false).
						OnCollapse(func(_ *core.Cx, c bool) { collapses = append(collapses, c) }).
						OnResizeEnd(func(_ *core.Cx, v float32) { ends = append(ends, v) }),
					widgets.Pane(core.Text("R")).ID("gr").Flex(1),
				).Disabled(disabled.Get(cx)).Style(core.NewStyle().Width(306).Height(100).Build()).Element()
			}),
			dev.WithSize(360, 140),
		)
		defer h.Close()
		h.Settle()

		div, _ := h.Find("gl-divider")
		pt := div.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		// Drag below threshold twice: OnCollapse(true) emitted only once.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X - 85, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X - 95, Y: pt.Y},
		})
		// Drag back above threshold in same gesture: OnCollapse(false).
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 20, Y: pt.Y},
		})
		// Disable mid-drag, then send move/cancel -> snapshot OnResizeEnd emitted exactly once.
		disabled.Set(true)
		h.Frame()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		h.Frame()
		if len(collapses) != 2 || !collapses[0] || collapses[1] {
			t.Fatalf("same-gesture collapses = %v, want [true false]", collapses)
		}
		if len(ends) != 1 {
			t.Fatalf("mid-drag disable snapshot OnResizeEnd count = %d, want 1", len(ends))
		}
	})

	t.Run("r2_all_fixed_collapsible_double_click_ids_scope_and_enter_repeat", func(t *testing.T) {
		t.Parallel()
		var parentEnter int
		h := dev.NewHeadless(
			core.Div(
				widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("fl").Size(100).Collapsible().Collapsed(true),
					widgets.Pane(core.Text("R")).ID("fr").Size(100).Collapsible().Collapsed(true),
				).Style(core.NewStyle().Width(206).Height(60).Build()).Element(),
				widgets.SplitView(
					widgets.Pane(core.Text("A")).ID("a").Size(100),
					widgets.Pane(core.Text("B")).ID("a-divider").Size(100),
				).Style(core.NewStyle().Width(206).Height(60).Build()).Element(),
				widgets.SplitView(
					widgets.Pane(widgets.Button("Inner").ID("left-divider").Element()).ID("left").Size(100),
					widgets.Pane(core.Text("Right")).ID("right").Flex(1),
				).Style(core.NewStyle().Width(240).Height(60).Build()).Element(),
				widgets.SplitView(
					widgets.Pane(core.Text("K1")).Key("a").Size(80),
					widgets.Pane(core.Text("K2")).Key("b").Size(80),
					widgets.Pane(core.Text("K3")).Key("a\x00b").Size(80),
				).Style(core.NewStyle().Width(252).Height(60).Build()).Element(),
			).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
				if ev.Key == core.KeyEnter {
					parentEnter++
					return true
				}
				return false
			}),
			dev.WithSize(300, 300),
		)
		defer h.Close()
		h.Settle()

		// Double-clicking divider between two collapsed collapsible panes expands both.
		flDiv, _ := h.Find("fl-divider")
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Clicks: 2, Position: flDiv.Bounds().Center(),
		})
		h.Settle()
		fl, _ := h.Find("fl")
		fr, _ := h.Find("fr")
		if fl.Bounds().Width < 50 || fr.Bounds().Width < 50 {
			t.Fatalf("double-click failed to expand both collapsed panes: fl=%v fr=%v", fl.Bounds().Width, fr.Bounds().Width)
		}

		// Repeat Enter on collapsible divider must be swallowed (no double toggle).
		h.Focus(flDiv.NodeID())
		h.Frame()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		fl, _ = h.Find("fl")
		if fl.Bounds().Width < 50 {
			t.Fatalf("repeat Enter unexpectedly collapsed fl: width=%v", fl.Bounds().Width)
		}

		// Pane content ID("left-divider") is scoped under "left/left-divider" and does not clash with sibling divider.
		if _, ok := h.Find("left/left-divider"); !ok {
			t.Fatal("expected scoped inner button at path left/left-divider")
		}
		leftDiv, ok := h.Find("left-divider")
		if !ok || leftDiv.Role() != core.RoleSeparator {
			t.Fatalf("expected separator at left-divider, got ok=%v role=%v", ok, leftDiv.Role())
		}

		// Non-collapsible divider must NOT swallow Enter (normal or repeat).
		h.Focus(leftDiv.NodeID())
		h.Frame()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: false})
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Frame()
		if parentEnter != 2 {
			t.Fatalf("non-collapsible divider swallowed Enter: parentEnter=%d, want 2", parentEnter)
		}

		// Pane ID("a-divider") remains intact as a group/div, while conflicting divider omitted its external ID.
		if bPane, ok := h.Find("a-divider"); !ok || bPane.Role() == core.RoleSeparator {
			t.Fatalf("sibling pane a-divider clobbered by divider: ok=%v role=%v", ok, bPane.Role())
		}

		// All fixed symmetric collapsible check: right pane is collapsible while left is not -> Enter toggles right.
		hSym := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("sl").Size(100),
				widgets.Pane(core.Text("R")).ID("sr").Size(100).Collapsible(),
			).Style(core.NewStyle().Width(206).Height(60).Build()).Element(),
			dev.WithSize(240, 100),
		)
		defer hSym.Close()
		hSym.Settle()
		symDiv, _ := hSym.Find("sl-divider")
		hSym.Focus(symDiv.NodeID())
		hSym.Press(core.KeyEnter)
		hSym.Settle()
		sr, _ := hSym.Find("sr")
		if sr.Bounds().Width > 1 {
			t.Fatalf("all-fixed split did not prefer collapsible right pane: sr width=%v", sr.Bounds().Width)
		}
	})

	t.Run("r3_2d_observed_reinsert_collapsible_overconstraint_and_drag_drift", func(t *testing.T) {
		t.Parallel()
		// 1. Collapsible over-constrained pane (MinSize 80 > MaxSize 60) must omit Range.
		hOver := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("ov-l").Size(80).MinSize(80).MaxSize(60).Collapsible(),
				widgets.Pane(core.Text("R")).ID("ov-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element(),
			dev.WithSize(340, 120),
		)
		defer hOver.Close()
		hOver.Settle()
		ovDiv, _ := hOver.Find("ov-l-divider")
		if _, _, hasRange := ovDiv.Range(); hasRange {
			t.Fatal("over-constrained collapsible pane must omit Range")
		}

		// 2. 2D observedSize switches axis cleanly when vertical toggles with distinct width/height.
		vertical := core.NewState(false)
		hAxis := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				sv := widgets.SplitView(
					widgets.Pane(core.Text("A")).ID("ax-a").Flex(1),
					widgets.Pane(core.Text("B")).ID("ax-b").Flex(1),
				)
				if vertical.Get(cx) {
					sv.Vertical()
				}
				return sv.Style(core.NewStyle().Width(306).Height(206).Build()).Element()
			}),
			dev.WithSize(360, 260),
		)
		defer hAxis.Close()
		hAxis.Settle()
		axDiv, _ := hAxis.Find("ax-a-divider")
		if axDiv.Value() != "150" {
			t.Fatalf("horizontal divider Value=%q, want '150'", axDiv.Value())
		}
		if lo, hi, ok := axDiv.Range(); !ok || lo != 0 || math.Abs(hi-300) > 1 {
			t.Fatalf("horizontal Range=(%v, %v, %v), want (0, 300, true)", lo, hi, ok)
		}
		vertical.Set(true)
		hAxis.Settle()
		axDiv, _ = hAxis.Find("ax-a-divider")
		if axDiv.Value() != "100" {
			t.Fatalf("vertical divider Value=%q, want '100'", axDiv.Value())
		}
		if lo, hi, ok := axDiv.Range(); !ok || lo != 0 || math.Abs(hi-200) > 1 {
			t.Fatalf("vertical Range=(%v, %v, %v), want (0, 200, true)", lo, hi, ok)
		}

		// 3. Temporarily absent pane clears stale hasObserved so re-insert omits Value until new size arrives.
		showA := core.NewState(true)
		hAbs := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var panes []*widgets.PaneElement
				if showA.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("A")).ID("re-a").Key("re-a").Size(100))
				}
				panes = append(panes,
					widgets.Pane(core.Text("B")).ID("re-b").Key("re-b").Flex(1),
					widgets.Pane(core.Text("C")).ID("re-c").Key("re-c").Flex(1),
				)
				return widgets.SplitView(panes...).Style(core.NewStyle().Width(312).Height(100).Build()).Element()
			}),
			dev.WithSize(360, 140),
		)
		defer hAbs.Close()
		hAbs.Settle()
		if d, _ := hAbs.Find("re-a-divider"); d.Value() != "100" {
			t.Fatalf("initial re-a-divider Value=%q, want '100'", d.Value())
		}
		showA.Set(false)
		hAbs.Settle()
		showA.Set(true)
		hAbs.Frame()
		if d, _ := hAbs.Find("re-a-divider"); d.Value() != "" {
			t.Fatalf("re-inserted pane leaked stale Value=%q before new OnSizeChange", d.Value())
		}
		hAbs.Settle()
		if d, _ := hAbs.Find("re-a-divider"); d.Value() != "100" {
			t.Fatalf("re-inserted settled Value=%q, want '100'", d.Value())
		}

		// 4. Mid-drag kind drift (Fixed -> Flex) aborts drag cleanly and emits snapshot OnResizeEnd once.
		isFlex := core.NewState(false)
		var driftEnds []float32
		hDrift := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				left := widgets.Pane(core.Text("L")).ID("dr-l").Key("dr-l").
					OnResizeEnd(func(_ *core.Cx, v float32) { driftEnds = append(driftEnds, v) })
				if isFlex.Get(cx) {
					left.Flex(1)
				} else {
					left.Size(120)
				}
				return widgets.SplitView(
					left,
					widgets.Pane(core.Text("R")).ID("dr-r").Key("dr-r").Flex(1),
				).Style(core.NewStyle().Width(306).Height(100).Build()).Element()
			}),
			dev.WithSize(340, 140),
		)
		defer hDrift.Close()
		hDrift.Settle()
		drDiv, _ := hDrift.Find("dr-l-divider")
		pt := drDiv.Bounds().Center()
		hDrift.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		isFlex.Set(true)
		hDrift.Frame()
		if len(driftEnds) != 1 || driftEnds[0] != 120 {
			t.Fatalf("drift frame OnResizeEnd = %v, want [120]", driftEnds)
		}
		drLAfterDrift, _ := hDrift.Find("dr-l")
		widthAfterDrift := drLAfterDrift.Bounds().Width
		hDrift.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		hDrift.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: pt.X + 40, Y: pt.Y},
		})
		hDrift.Frame()
		drLAfterUp, _ := hDrift.Find("dr-l")
		if len(driftEnds) != 1 || drLAfterUp.Bounds().Width != widthAfterDrift {
			t.Fatalf("post-drift move/up mutated state: ends=%v width=%v->%v", driftEnds, widthAfterDrift, drLAfterUp.Bounds().Width)
		}
	})

	t.Run("r4_fixed_fixed_flex_collapsed_budget_nil_panes_and_flexcount_drift", func(t *testing.T) {
		t.Parallel()
		// 1. [Fixed L Collapsible, Fixed M, Flex R]: collapsed budget lets L reopen cleanly while M stays 100.
		lSize := core.NewState(float32(100))
		lClosed := core.NewState(true)
		mSize := core.NewState(float32(100))
		hBud := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("bl").Key("bl").Size(lSize.Get(cx)).MinSize(60).Collapsible().
						Collapsed(lClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, c bool) { lClosed.Set(c) }).
						OnResize(func(_ *core.Cx, v float32) { lSize.Set(v) }),
					widgets.Pane(core.Text("M")).ID("bm").Key("bm").Size(mSize.Get(cx)).MinSize(40).
						OnResize(func(_ *core.Cx, v float32) { mSize.Set(v) }),
					widgets.Pane(core.Text("R")).ID("br").Key("br").Flex(1).MinSize(0),
				).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
			}),
			dev.WithSize(460, 140),
		)
		defer hBud.Close()
		hBud.Settle()

		blDiv, _ := hBud.Find("bl-divider")
		if lo, hi, ok := blDiv.Range(); !ok || lo != 0 || math.Abs(hi-354) > 1 {
			t.Fatalf("collapsed [Fixed, Fixed, Flex] Range=(%v, %v, %v), want (0, 354, true)", lo, hi, ok)
		}
		// Continuous drag from collapsed 0 -> 80 reopens L and leaves M at 100 (Flex R absorbs 80).
		pt := blDiv.Bounds().Center()
		hBud.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		hBud.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 80, Y: pt.Y},
		})
		if lClosed.Peek() || math.Abs(float64(lSize.Peek()-80)) > 1 || math.Abs(float64(mSize.Peek()-100)) > 1 {
			t.Fatalf("continuous reopen to 80 failed: closed=%v L=%v M=%v, want (false, 80, 100)", lClosed.Peek(), lSize.Peek(), mSize.Peek())
		}
		// Continue same gesture to 320 -> M yields only the overflow (394 - 320 = 74).
		hBud.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons:  core.PointerButtonsPrimary,
			Position: core.Point{X: pt.X + 320, Y: pt.Y},
		})
		hBud.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone,
			Position: core.Point{X: pt.X + 320, Y: pt.Y},
		})
		hBud.Settle()
		if math.Abs(float64(lSize.Peek()-320)) > 1 || math.Abs(float64(mSize.Peek()-74)) > 1 {
			t.Fatalf("continued drag to 320 failed: L=%v M=%v, want (320, 74)", lSize.Peek(), mSize.Peek())
		}
		// Collapse again and reopen via set_value("120") -> M stays 100.
		lClosed.Set(true)
		mSize.Set(100)
		hBud.Settle()
		if !hBud.PerformAction("bl-divider", "set_value", "120") {
			t.Fatal("set_value(120) failed")
		}
		hBud.Settle()
		if lClosed.Peek() || math.Abs(float64(lSize.Peek()-120)) > 1 || math.Abs(float64(mSize.Peek()-100)) > 1 {
			t.Fatalf("set_value(120) reopen failed: closed=%v L=%v M=%v, want (false, 120, 100)", lClosed.Peek(), lSize.Peek(), mSize.Peek())
		}

		// 2. Inserting/removing nil panes must not shift auto-key split-idx:* memory.
		withNil := core.NewState(false)
		var nilEnds []float32
		hNil := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				p0 := widgets.Pane(core.Text("L")).ID("np-l").Size(100).OnResizeEnd(func(_ *core.Cx, v float32) {
					nilEnds = append(nilEnds, v)
				})
				p1 := widgets.Pane(core.Text("R")).ID("np-r").Flex(1)
				if withNil.Get(cx) {
					return widgets.SplitView(nil, p0, nil, p1).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
				}
				return widgets.SplitView(p0, p1).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
			}),
			dev.WithSize(340, 120),
		)
		defer hNil.Close()
		hNil.Settle()
		hNil.Press(core.KeyTab)
		hNil.Press(core.KeyRight)
		hNil.Settle()
		if len(nilEnds) != 1 || math.Abs(float64(nilEnds[0]-110)) > 1 {
			t.Fatalf("nil-pane initial resize ends=%v, want ~[110]", nilEnds)
		}
		withNil.Set(true)
		hNil.Settle()
		npL, _ := hNil.Find("np-l")
		if math.Abs(float64(npL.Bounds().Width-110)) > 1 {
			t.Fatalf("nil insertion drifted auto-key memory: width=%v, want ~110", npL.Bounds().Width)
		}

		// 3. Adding a second Flex pane mid-drag changes flexCount and cleanly aborts the active drag.
		addFlex := core.NewState(false)
		var fcEnds []float32
		hFC := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				panes := []*widgets.PaneElement{
					widgets.Pane(core.Text("L")).ID("fc-l").Key("fc-l").Size(120).OnResizeEnd(func(_ *core.Cx, v float32) {
						fcEnds = append(fcEnds, v)
					}),
					widgets.Pane(core.Text("F1")).ID("fc-f1").Key("fc-f1").Flex(1),
				}
				if addFlex.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("F2")).ID("fc-f2").Key("fc-f2").Flex(1))
				}
				return widgets.SplitView(panes...).Style(core.NewStyle().Width(312).Height(80).Build()).Element()
			}),
			dev.WithSize(360, 120),
		)
		defer hFC.Close()
		hFC.Settle()
		fcDiv, _ := hFC.Find("fc-l-divider")
		fpt := fcDiv.Bounds().Center()
		hFC.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: fpt,
		})
		addFlex.Set(true)
		hFC.Frame()
		// Note: L is Fixed and F1 is Flex; adding F2 changes flexCount (1->2) so dragPairShapeMatches aborts!
		if len(fcEnds) != 1 || fcEnds[0] != 120 {
			t.Fatalf("flexCount drift did not abort drag cleanly: fcEnds=%v, want [120]", fcEnds)
		}

		// 4. Square panes (106x106) switching horizontal <-> vertical keep accurate Value/Range and flip divider orientation.
		sqVert := core.NewState(false)
		hSq := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				sv := widgets.SplitView(
					widgets.Pane(core.Text("A")).ID("sq-a").Flex(1),
					widgets.Pane(core.Text("B")).ID("sq-b").Flex(1),
				)
				if sqVert.Get(cx) {
					sv.Vertical()
				}
				return sv.Style(core.NewStyle().Width(106).Height(106).Build()).Element()
			}),
			dev.WithSize(160, 160),
		)
		defer hSq.Close()
		hSq.Settle()
		sqDiv, _ := hSq.Find("sq-a-divider")
		if sqDiv.Value() != "50" || sqDiv.Bounds().Height <= sqDiv.Bounds().Width {
			t.Fatalf("horizontal square divider Value=%q bounds=%+v, want Value=50 tall divider", sqDiv.Value(), sqDiv.Bounds())
		}
		sqVert.Set(true)
		hSq.Settle()
		sqDiv, _ = hSq.Find("sq-a-divider")
		if sqDiv.Value() != "50" || sqDiv.Bounds().Width <= sqDiv.Bounds().Height {
			t.Fatalf("vertical square divider Value=%q bounds=%+v, want Value=50 wide divider", sqDiv.Value(), sqDiv.Bounds())
		}
		if lo, hi, ok := sqDiv.Range(); !ok || lo != 0 || math.Abs(hi-100) > 1 {
			t.Fatalf("vertical square Range=(%v, %v, %v), want (0, 100, true)", lo, hi, ok)
		}
	})
}

func splitDragEvent(phase core.PointerPhase, position core.Point) core.PointerEvent {
	ev := core.PointerEvent{
		Phase: phase, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
		Position: position,
	}
	if phase != core.PointerMove {
		ev.Button = core.PointerButtonPrimary
	}
	if phase != core.PointerUp {
		ev.Buttons = core.PointerButtonsPrimary
	}
	return ev
}

func TestSplitViewR5ContentBoxAndCollapsedPairReopen(t *testing.T) {
	t.Parallel()

	t.Run("content_box_excludes_padding_and_border", func(t *testing.T) {
		t.Parallel()
		leftSize := core.NewState(float32(100))
		leftClosed := core.NewState(true)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("cb-l").Key("cb-l").Size(leftSize.Get(cx)).Collapsible().
						Collapsed(leftClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }),
					widgets.Pane(core.Text("M")).ID("cb-m").Key("cb-m").Size(100).MinSize(40),
					widgets.Pane(core.Text("R")).ID("cb-r").Key("cb-r").Flex(1).MinSize(0),
				).ID("cb-root").Style(core.NewStyle().Width(406).Height(100).
					Padding(16).Border(2, core.ColorBorder).Build()).Element()
			}),
			dev.WithSize(460, 140),
		)
		defer h.Close()
		h.Settle()

		root, _ := h.Find("cb-root")
		divider, _ := h.Find("cb-l-divider")
		_, hi, ok := divider.Range()
		wantHi := root.Bounds().Width - 2*16 - 2*2 - 2*6 - 40
		if !ok || math.Abs(hi-float64(wantHi)) > 1 {
			t.Fatalf("content-box Range hi=%v ok=%v, want %v", hi, ok, wantHi)
		}
		if !h.PerformAction("cb-l-divider", "set_value", "10000") {
			t.Fatal("content-box set_value reopen failed")
		}
		h.Settle()
		if leftClosed.Peek() || math.Abs(float64(leftSize.Peek()-wantHi)) > 1 {
			t.Fatalf("content-box reopen closed=%v size=%v, want false, %v", leftClosed.Peek(), leftSize.Peek(), wantHi)
		}
	})

	t.Run("both_fixed_collapsed_preserve_neighbor_memory", func(t *testing.T) {
		t.Parallel()
		leftSize := core.NewState(float32(100))
		middleSize := core.NewState(float32(100))
		leftClosed := core.NewState(true)
		middleClosed := core.NewState(true)
		var middleResizes []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("dc-l").Key("dc-l").Size(leftSize.Get(cx)).Collapsible().
						Collapsed(leftClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }),
					widgets.Pane(core.Text("M")).ID("dc-m").Key("dc-m").Size(middleSize.Get(cx)).Collapsible().
						Collapsed(middleClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { middleClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) {
							middleResizes = append(middleResizes, value)
							middleSize.Set(value)
						}),
					widgets.Pane(core.Text("R")).ID("dc-r").Key("dc-r").Flex(1).MinSize(0),
				).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
			}),
			dev.WithSize(460, 140),
		)
		defer h.Close()
		h.Settle()

		divider, _ := h.Find("dc-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 80, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 80, Y: point.Y}))
		h.Settle()
		if leftClosed.Peek() || leftSize.Peek() != 80 || len(middleResizes) != 0 {
			t.Fatalf("drag reopen L: closed=%v size=%v middle events=%v", leftClosed.Peek(), leftSize.Peek(), middleResizes)
		}

		leftClosed.Set(true)
		h.Settle()
		if !h.PerformAction("dc-l-divider", "set_value", "80") {
			t.Fatal("semantic set_value reopen failed")
		}
		h.Settle()
		if leftClosed.Peek() || leftSize.Peek() != 80 || len(middleResizes) != 0 {
			t.Fatalf("semantic reopen L: closed=%v size=%v middle events=%v", leftClosed.Peek(), leftSize.Peek(), middleResizes)
		}
		if !h.PerformAction("dc-m-divider", "increment", "") {
			t.Fatal("middle semantic reopen failed")
		}
		h.Settle()
		middle, _ := h.Find("dc-m")
		if middleClosed.Peek() || middleSize.Peek() != 100 || math.Abs(float64(middle.Bounds().Width-100)) > 1 || len(middleResizes) != 0 {
			t.Fatalf("middle memory: closed=%v size=%v width=%v events=%v", middleClosed.Peek(), middleSize.Peek(), middle.Bounds().Width, middleResizes)
		}
	})
}

func TestSplitViewR6CollapsedReopenBudget(t *testing.T) {
	t.Parallel()

	actions := []struct {
		name string
		run  func(*testing.T, *dev.Headless)
	}{
		{name: "increment", run: func(t *testing.T, h *dev.Headless) {
			t.Helper()
			if !h.PerformAction("rb-l-divider", "increment", "") {
				t.Fatal("semantic increment failed")
			}
		}},
		{name: "right", run: func(_ *testing.T, h *dev.Headless) { h.Press(core.KeyRight) }},
		{name: "end", run: func(_ *testing.T, h *dev.Headless) { h.Press(core.KeyEnd) }},
		{name: "enter", run: func(_ *testing.T, h *dev.Headless) { h.Press(core.KeyEnter) }},
	}
	for _, action := range actions {
		for _, feasible := range []bool{false, true} {
			name := action.name + "/infeasible"
			if feasible {
				name = action.name + "/feasible"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				minSize := float32(380)
				if feasible {
					minSize = 60
				}
				leftClosed := core.NewState(true)
				leftSize := core.NewState(float32(400))
				middleSize := core.NewState(float32(100))
				var leftResizes []float32
				var middleResizes []float32
				var leftEnds []float32
				h := dev.NewHeadless(
					core.Func(func(cx *core.Cx) core.Element {
						return widgets.SplitView(
							widgets.Pane(core.Text("L")).ID("rb-l").Key("rb-l").Size(leftSize.Get(cx)).MinSize(minSize).Collapsible().
								Collapsed(leftClosed.Get(cx)).
								OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
								OnResize(func(_ *core.Cx, value float32) {
									leftResizes = append(leftResizes, value)
									leftSize.Set(value)
								}).
								OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
							widgets.Pane(core.Text("M")).ID("rb-m").Key("rb-m").Size(middleSize.Get(cx)).MinSize(40).
								OnResize(func(_ *core.Cx, value float32) {
									middleResizes = append(middleResizes, value)
									middleSize.Set(value)
								}),
							widgets.Pane(core.Text("R")).ID("rb-r").Key("rb-r").Flex(1).MinSize(0),
						).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
					}),
					dev.WithSize(460, 140),
				)
				defer h.Close()
				h.Settle()

				divider, _ := h.Find("rb-l-divider")
				h.Focus(divider.NodeID())
				action.run(t, h)
				h.Settle()
				if !feasible {
					if !leftClosed.Peek() || len(leftResizes) != 0 || len(middleResizes) != 0 || len(leftEnds) != 0 {
						t.Fatalf("infeasible reopen mutated state: closed=%v left=%v middle=%v ends=%v", leftClosed.Peek(), leftResizes, middleResizes, leftEnds)
					}
					return
				}
				left, _ := h.Find("rb-l")
				middle, _ := h.Find("rb-m")
				if leftClosed.Peek() || leftSize.Peek() != 354 || middleSize.Peek() != 40 ||
					math.Abs(float64(left.Bounds().Width-leftSize.Peek())) > 1 ||
					math.Abs(float64(middle.Bounds().Width-middleSize.Peek())) > 1 {
					t.Fatalf("clamped reopen: closed=%v left=%v/%v middle=%v/%v", leftClosed.Peek(), leftSize.Peek(), left.Bounds().Width, middleSize.Peek(), middle.Bounds().Width)
				}
				if len(leftResizes) != 1 || len(middleResizes) != 1 || len(leftEnds) != 1 || leftEnds[0] != 354 {
					t.Fatalf("clamped reopen events: left=%v middle=%v ends=%v", leftResizes, middleResizes, leftEnds)
				}
			})
		}
	}

	for _, test := range []struct {
		name         string
		rightMinSize float32
		feasible     bool
	}{
		{name: "double_click_over_budget", rightMinSize: 280, feasible: true},
		{name: "double_click_infeasible", rightMinSize: 380},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			leftClosed := core.NewState(true)
			leftSize := core.NewState(float32(400))
			middleSize := core.NewState(float32(100))
			var leftResizes []float32
			var middleResizes []float32
			var leftEnds []float32
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return widgets.SplitView(
						widgets.Pane(core.Text("L")).ID("db-l").Key("db-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
							Collapsed(leftClosed.Get(cx)).
							OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
							OnResize(func(_ *core.Cx, value float32) {
								leftResizes = append(leftResizes, value)
								leftSize.Set(value)
							}).
							OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
						widgets.Pane(core.Text("M")).ID("db-m").Key("db-m").Size(middleSize.Get(cx)).MinSize(40).
							OnResize(func(_ *core.Cx, value float32) {
								middleResizes = append(middleResizes, value)
								middleSize.Set(value)
							}),
						widgets.Pane(core.Text("R")).ID("db-r").Key("db-r").Flex(1).MinSize(test.rightMinSize),
					).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
				}),
				dev.WithSize(460, 140),
			)
			defer h.Close()
			h.Settle()

			divider, _ := h.Find("db-l-divider")
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
				Clicks: 2, Position: divider.Bounds().Center(),
			})
			h.Settle()
			if !test.feasible {
				if !leftClosed.Peek() || leftSize.Peek() != 400 || middleSize.Peek() != 100 ||
					len(leftResizes) != 0 || len(middleResizes) != 0 || len(leftEnds) != 0 {
					t.Fatalf("infeasible double-click mutated state: closed=%v sizes=%v/%v left=%v middle=%v ends=%v",
						leftClosed.Peek(), leftSize.Peek(), middleSize.Peek(), leftResizes, middleResizes, leftEnds)
				}
				return
			}
			if leftClosed.Peek() || leftSize.Peek() != 74 || middleSize.Peek() != 40 ||
				!slices.Equal(leftResizes, []float32{74}) || !slices.Equal(middleResizes, []float32{40}) ||
				!slices.Equal(leftEnds, []float32{74}) {
				t.Fatalf("clamped double-click: closed=%v sizes=%v/%v left=%v middle=%v ends=%v",
					leftClosed.Peek(), leftSize.Peek(), middleSize.Peek(), leftResizes, middleResizes, leftEnds)
			}
		})
	}

	for _, action := range actions {
		t.Run("pure_reopen/"+action.name, func(t *testing.T) {
			t.Parallel()
			leftClosed := core.NewState(true)
			leftSize := core.NewState(float32(100))
			middleSize := core.NewState(float32(100))
			var leftResizes []float32
			var middleResizes []float32
			var leftEnds []float32
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return widgets.SplitView(
						widgets.Pane(core.Text("L")).ID("pure-l").Key("pure-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
							Collapsed(leftClosed.Get(cx)).
							OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
							OnResize(func(_ *core.Cx, value float32) {
								leftResizes = append(leftResizes, value)
								leftSize.Set(value)
							}).
							OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
						widgets.Pane(core.Text("M")).ID("pure-m").Key("pure-m").Size(middleSize.Get(cx)).MinSize(40).
							OnResize(func(_ *core.Cx, value float32) {
								middleResizes = append(middleResizes, value)
								middleSize.Set(value)
							}),
						widgets.Pane(core.Text("R")).ID("pure-r").Key("pure-r").Flex(1).MinSize(0),
					).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
				}),
				dev.WithSize(460, 140),
			)
			defer h.Close()
			h.Settle()

			divider, _ := h.Find("pure-l-divider")
			h.Focus(divider.NodeID())
			h.Settle()
			if action.name == "increment" {
				h.PerformAction("pure-l-divider", "increment", "")
			} else {
				action.run(t, h)
			}
			h.Settle()
			if leftClosed.Peek() || leftSize.Peek() != 100 || middleSize.Peek() != 100 ||
				len(leftResizes) != 0 || len(middleResizes) != 0 || len(leftEnds) != 0 {
				t.Fatalf("pure reopen emitted resize events: closed=%v sizes=%v/%v left=%v middle=%v ends=%v",
					leftClosed.Peek(), leftSize.Peek(), middleSize.Peek(), leftResizes, middleResizes, leftEnds)
			}
		})
	}
}

func TestSplitViewR5ReopenDragInvalidation(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		mutate func(flex *core.State[bool], size, minSize *core.State[float32])
	}{
		{name: "remote_fixed_to_flex", mutate: func(flex *core.State[bool], _, _ *core.State[float32]) { flex.Set(true) }},
		{name: "remote_fixed_size", mutate: func(_ *core.State[bool], size, _ *core.State[float32]) { size.Set(160) }},
		{name: "remote_fixed_min_size", mutate: func(_ *core.State[bool], _, minSize *core.State[float32]) { minSize.Set(160) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			remoteFlex := core.NewState(false)
			remoteSize := core.NewState(float32(120))
			remoteMin := core.NewState(float32(20))
			leftClosed := core.NewState(true)
			leftSize := core.NewState(float32(100))
			var leftResizes []float32
			var leftEnds []float32
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					remote := widgets.Pane(core.Text("R")).ID("rd-r").Key("rd-r").MinSize(remoteMin.Get(cx))
					if remoteFlex.Get(cx) {
						remote.Flex(1)
					} else {
						remote.Size(remoteSize.Get(cx))
					}
					return widgets.SplitView(
						widgets.Pane(core.Text("L")).ID("rd-l").Key("rd-l").Size(leftSize.Get(cx)).Collapsible().
							Collapsed(leftClosed.Get(cx)).
							OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
							OnResize(func(_ *core.Cx, value float32) {
								leftResizes = append(leftResizes, value)
								leftSize.Set(value)
							}).
							OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
						widgets.Pane(core.Text("M")).ID("rd-m").Key("rd-m").Size(100),
						remote,
					).Style(core.NewStyle().Width(506).Height(100).Build()).Element()
				}),
				dev.WithSize(560, 140),
			)
			defer h.Close()
			h.Settle()

			divider, _ := h.Find("rd-l-divider")
			point := divider.Bounds().Center()
			h.SendPointer(splitDragEvent(core.PointerDown, point))
			test.mutate(remoteFlex, remoteSize, remoteMin)
			h.Settle()
			if len(leftEnds) != 1 || leftEnds[0] != 100 {
				t.Fatalf("drift OnResizeEnd=%v, want [100]", leftEnds)
			}
			h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 80, Y: point.Y}))
			h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 80, Y: point.Y}))
			h.Settle()
			if len(leftEnds) != 1 || len(leftResizes) != 0 || !leftClosed.Peek() || leftSize.Peek() != 100 {
				t.Fatalf("post-drift writes: ends=%v resizes=%v closed=%v size=%v", leftEnds, leftResizes, leftClosed.Peek(), leftSize.Peek())
			}
		})
	}

	t.Run("primary_neighbor_direction_reversal", func(t *testing.T) {
		t.Parallel()
		insertFlex := core.NewState(false)
		leftSize := core.NewState(float32(100))
		var leftResizes []float32
		var leftEnds []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				panes := []*widgets.PaneElement{}
				if insertFlex.Get(cx) {
					panes = append(panes, widgets.Pane(core.Text("P")).ID("rv-p").Key("rv-p").Flex(1))
				}
				panes = append(panes,
					widgets.Pane(core.Text("L")).ID("rv-l").Key("rv-l").Size(leftSize.Get(cx)).
						OnResize(func(_ *core.Cx, value float32) {
							leftResizes = append(leftResizes, value)
							leftSize.Set(value)
						}).
						OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
					widgets.Pane(core.Text("M")).ID("rv-m").Key("rv-m").Size(100).Collapsible(),
					widgets.Pane(core.Text("R")).ID("rv-r").Key("rv-r").Flex(1),
				)
				return widgets.SplitView(panes...).Style(core.NewStyle().Width(506).Height(100).Build()).Element()
			}),
			dev.WithSize(560, 140),
		)
		defer h.Close()
		h.Settle()

		divider, _ := h.Find("rv-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		insertFlex.Set(true)
		h.Settle()
		if len(leftEnds) != 1 || leftEnds[0] != 100 {
			t.Fatalf("direction reversal OnResizeEnd=%v, want [100]", leftEnds)
		}
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 40, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 40, Y: point.Y}))
		h.Settle()
		if len(leftEnds) != 1 || len(leftResizes) != 0 || leftSize.Peek() != 100 {
			t.Fatalf("direction reversal wrote values: ends=%v resizes=%v size=%v", leftEnds, leftResizes, leftSize.Peek())
		}
	})

	t.Run("neighbor_collapse_drift", func(t *testing.T) {
		t.Parallel()
		leftClosed := core.NewState(true)
		middleClosed := core.NewState(true)
		leftSize := core.NewState(float32(100))
		middleSize := core.NewState(float32(120))
		var leftResizes []float32
		var middleResizes []float32
		var leftEnds []float32
		var middleEnds []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("nc-l").Key("nc-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
						Collapsed(leftClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) {
							leftResizes = append(leftResizes, value)
							leftSize.Set(value)
						}).
						OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
					widgets.Pane(core.Text("M")).ID("nc-m").Key("nc-m").Size(middleSize.Get(cx)).MinSize(40).Collapsible().
						Collapsed(middleClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { middleClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) {
							middleResizes = append(middleResizes, value)
							middleSize.Set(value)
						}).
						OnResizeEnd(func(_ *core.Cx, value float32) { middleEnds = append(middleEnds, value) }),
					widgets.Pane(core.Text("R")).ID("nc-r").Key("nc-r").Flex(1).MinSize(0),
				).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
			}),
			dev.WithSize(460, 140),
		)
		defer h.Close()
		h.Settle()

		divider, _ := h.Find("nc-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		middleClosed.Set(false)
		h.Settle()
		if !slices.Equal(leftEnds, []float32{100}) || !slices.Equal(middleEnds, []float32{120}) {
			t.Fatalf("neighbor drift snapshot ends: left=%v middle=%v", leftEnds, middleEnds)
		}
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 80, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 80, Y: point.Y}))
		h.Settle()
		if len(leftResizes) != 0 || len(middleResizes) != 0 || len(leftEnds) != 1 || len(middleEnds) != 1 ||
			!leftClosed.Peek() || middleClosed.Peek() || leftSize.Peek() != 100 || middleSize.Peek() != 120 {
			t.Fatalf("neighbor drift wrote values: left=%v middle=%v ends=%v/%v closed=%v/%v sizes=%v/%v",
				leftResizes, middleResizes, leftEnds, middleEnds, leftClosed.Peek(), middleClosed.Peek(), leftSize.Peek(), middleSize.Peek())
		}
	})

	t.Run("primary_collapse_drift", func(t *testing.T) {
		t.Parallel()
		leftClosed := core.NewState(false)
		leftSize := core.NewState(float32(120))
		var leftResizes []float32
		var leftEnds []float32
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("pc-l").Key("pc-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
						Collapsed(leftClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) {
							leftResizes = append(leftResizes, value)
							leftSize.Set(value)
						}).
						OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
					widgets.Pane(core.Text("M")).ID("pc-m").Key("pc-m").Size(100).MinSize(40),
					widgets.Pane(core.Text("R")).ID("pc-r").Key("pc-r").Flex(1).MinSize(0),
				).Style(core.NewStyle().Width(406).Height(100).Build()).Element()
			}),
			dev.WithSize(460, 140),
		)
		defer h.Close()
		h.Settle()

		divider, _ := h.Find("pc-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		leftClosed.Set(true)
		h.Settle()
		if !slices.Equal(leftEnds, []float32{120}) {
			t.Fatalf("primary drift snapshot ends=%v, want [120]", leftEnds)
		}
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 80, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 80, Y: point.Y}))
		h.Settle()
		if len(leftResizes) != 0 || len(leftEnds) != 1 || !leftClosed.Peek() || leftSize.Peek() != 120 {
			t.Fatalf("primary drift wrote values: resizes=%v ends=%v closed=%v size=%v",
				leftResizes, leftEnds, leftClosed.Peek(), leftSize.Peek())
		}
	})
}

func splitR8Settle(t *testing.T, h *dev.Headless) {
	t.Helper()
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func splitR8DoubleClick(t *testing.T, h *dev.Headless, id string) {
	t.Helper()
	divider, ok := h.Find(id)
	if !ok {
		t.Fatalf("divider %q not found", id)
	}
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
		Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
		Clicks: 2, Position: divider.Bounds().Center(),
	})
	splitR8Settle(t, h)
}

func TestSplitViewR8ConsecutiveDragSessions(t *testing.T) {
	t.Parallel()

	leftSize, rightSize := core.NewState(float32(100)), core.NewState(float32(100))
	var leftEnds, rightEnds []float32
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.SplitView(
			widgets.Pane(core.Text("L")).ID("seq-l").Size(leftSize.Get(cx)).MinSize(40).
				OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }).
				OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
			widgets.Pane(core.Text("R")).ID("seq-r").Size(rightSize.Get(cx)).MinSize(40).
				OnResize(func(_ *core.Cx, value float32) { rightSize.Set(value) }).
				OnResizeEnd(func(_ *core.Cx, value float32) { rightEnds = append(rightEnds, value) }),
		).Style(core.NewStyle().Width(206).Height(80).Build()).Element()
	}), dev.WithSize(250, 120), dev.WithVerifyIncremental(true))
	defer h.Close()
	splitR8Settle(t, h)

	wantLeft := []float32{120, 85, 90}
	wantRight := []float32{80, 115, 110}
	for i, delta := range []float32{20, -35, 5} {
		divider, _ := h.Find("seq-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + delta, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + delta, Y: point.Y}))
		splitR8Settle(t, h)
		if leftSize.Peek() != wantLeft[i] || rightSize.Peek() != wantRight[i] ||
			!slices.Equal(leftEnds, wantLeft[:i+1]) || !slices.Equal(rightEnds, wantRight[:i+1]) {
			t.Fatalf("drag %d sizes=%v/%v ends=%v/%v", i+1, leftSize.Peek(), rightSize.Peek(), leftEnds, rightEnds)
		}
	}
	divider, _ := h.Find("seq-l-divider")
	strayMove := splitDragEvent(core.PointerMove, core.Point{X: divider.Bounds().Center().X + 30, Y: divider.Bounds().Center().Y})
	strayMove.Buttons = core.PointerButtonsNone
	h.SendPointer(strayMove)
	splitR8Settle(t, h)
	if leftSize.Peek() != 90 || rightSize.Peek() != 110 || len(leftEnds) != 3 || len(rightEnds) != 3 {
		t.Fatalf("post-drag move leaked state: sizes=%v/%v ends=%v/%v", leftSize.Peek(), rightSize.Peek(), leftEnds, rightEnds)
	}
}

func TestSplitViewR8ZeroBudgetResetAndReopen(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name           string
		neighborClosed bool
		reset          bool
	}{
		{name: "reset", neighborClosed: true, reset: true},
		{name: "reopen"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			leftClosed, rightClosed := core.NewState(true), core.NewState(test.neighborClosed)
			var collapses []bool
			var resizes, ends []float32
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return widgets.SplitView(
					widgets.Pane(core.Text("L")).ID("zb-l").Size(100).MinSize(60).Collapsible().
						Collapsed(leftClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { collapses = append(collapses, closed); leftClosed.Set(closed) }).
						OnResize(func(_ *core.Cx, value float32) { resizes = append(resizes, value) }).
						OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
					widgets.Pane(core.Text("R")).ID("zb-r").Size(100).MinSize(40).Collapsible().
						Collapsed(rightClosed.Get(cx)).
						OnCollapse(func(_ *core.Cx, closed bool) { collapses = append(collapses, closed); rightClosed.Set(closed) }),
				).Style(core.NewStyle().Width(6).Height(80).Build()).Element()
			}), dev.WithSize(100, 120), dev.WithVerifyIncremental(true))
			defer h.Close()
			splitR8Settle(t, h)
			if test.reset {
				splitR8DoubleClick(t, h, "zb-l-divider")
			} else if !h.PerformAction("zb-l-divider", "increment", "") {
				t.Fatal("zero-budget reopen action was not handled")
			}
			splitR8Settle(t, h)
			if !leftClosed.Peek() || rightClosed.Peek() != test.neighborClosed ||
				len(collapses) != 0 || len(resizes) != 0 || len(ends) != 0 {
				t.Fatalf("zero-budget mutation: closed=%v/%v collapses=%v resizes=%v ends=%v",
					leftClosed.Peek(), rightClosed.Peek(), collapses, resizes, ends)
			}
		})
	}
}

func TestSplitViewR8ResetProjectionMatrix(t *testing.T) {
	t.Parallel()

	t.Run("a_fixed_fixed_capacity_projection", func(t *testing.T) {
		t.Parallel()
		leftSize, rightSize := core.NewState(float32(240)), core.NewState(float32(180))
		leftClosed, rightClosed := core.NewState(true), core.NewState(true)
		var leftEvents, rightEvents, ends []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8a-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
					Collapsed(leftClosed.Get(cx)).
					OnCollapse(func(_ *core.Cx, closed bool) { leftClosed.Set(closed) }).
					OnResize(func(_ *core.Cx, value float32) {
						leftEvents = append(leftEvents, value)
						leftSize.Set(value)
					}).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8a-r").Size(rightSize.Get(cx)).MinSize(40).Collapsible().
					Collapsed(rightClosed.Get(cx)).
					OnCollapse(func(_ *core.Cx, closed bool) { rightClosed.Set(closed) }).
					OnResize(func(_ *core.Cx, value float32) {
						rightEvents = append(rightEvents, value)
						rightSize.Set(value)
					}),
			).Style(core.NewStyle().Width(406).Height(80).Build()).Element()
		}), dev.WithSize(450, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8a-l-divider")
		if leftClosed.Peek() || rightClosed.Peek() || leftSize.Peek() != 240 || rightSize.Peek() != 160 {
			t.Fatalf("reset = closed %v/%v sizes %v/%v, want false/false 240/160", leftClosed.Peek(), rightClosed.Peek(), leftSize.Peek(), rightSize.Peek())
		}
		if len(leftEvents) != 0 || !slices.Equal(rightEvents, []float32{160}) || !slices.Equal(ends, []float32{240}) {
			t.Fatalf("reset callbacks left=%v right=%v ends=%v", leftEvents, rightEvents, ends)
		}
	})

	t.Run("b_fixed_fixed_infeasible_rejected", func(t *testing.T) {
		t.Parallel()
		leftClosed, rightClosed := core.NewState(true), core.NewState(true)
		var collapses []bool
		var ends []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8b-l").Size(100).MinSize(60).Collapsible().
					Collapsed(leftClosed.Get(cx)).
					OnCollapse(func(_ *core.Cx, closed bool) {
						collapses = append(collapses, closed)
						leftClosed.Set(closed)
					}).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8b-r").Size(100).MinSize(50).Collapsible().
					Collapsed(rightClosed.Get(cx)).
					OnCollapse(func(_ *core.Cx, closed bool) { rightClosed.Set(closed) }),
			).Style(core.NewStyle().Width(106).Height(80).Build()).Element()
		}), dev.WithSize(140, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8b-l-divider")
		if !leftClosed.Peek() || !rightClosed.Peek() || len(collapses) != 0 || len(ends) != 0 {
			t.Fatalf("infeasible reset committed: closed=%v/%v collapses=%v ends=%v", leftClosed.Peek(), rightClosed.Peek(), collapses, ends)
		}
	})

	t.Run("c1_fixed_flex_infeasible_rejected", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		var events []string
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8c1-l").Size(100).MinSize(60).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) {
						events = append(events, "collapse")
						closed.Set(value)
					}).
					OnResizeEnd(func(_ *core.Cx, value float32) { events = append(events, "end") }),
				widgets.Pane(core.Text("R")).ID("r8c1-r").Flex(1).MinSize(380),
			).Style(core.NewStyle().Width(406).Height(80).Build()).Element()
		}), dev.WithSize(450, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8c1-l-divider")
		if !closed.Peek() || len(events) != 0 {
			t.Fatalf("infeasible Fixed+Flex reset committed: closed=%v events=%v", closed.Peek(), events)
		}
	})

	t.Run("c2_single_flex_reset_preserves_weight", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		weight := core.NewState(float32(7))
		var resizes, ends []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8c2-l").Size(120).MinSize(60).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) { closed.Set(value) }).
					OnResize(func(_ *core.Cx, value float32) { resizes = append(resizes, value) }).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8c2-r").Flex(weight.Get(cx)).MinSize(40).
					OnResize(func(_ *core.Cx, value float32) { weight.Set(value) }),
			).Style(core.NewStyle().Width(406).Height(80).Build()).Element()
		}), dev.WithSize(450, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8c2-l-divider")
		if closed.Peek() || weight.Peek() != 7 || len(resizes) != 0 || len(ends) != 0 {
			t.Fatalf("single-Flex reset polluted callbacks: closed=%v weight=%v resizes=%v ends=%v", closed.Peek(), weight.Peek(), resizes, ends)
		}
	})

	t.Run("c3_range_and_positive_flex_weight", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		leftSize := core.NewState(float32(120))
		weight := core.NewState(float32(1))
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8c3-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) { closed.Set(value) }).
					OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }),
				widgets.Pane(core.Text("R")).ID("r8c3-r").Flex(weight.Get(cx)).MinSize(100).
					OnResize(func(_ *core.Cx, value float32) { weight.Set(value) }),
			).Style(core.NewStyle().Width(400).Height(80).Build()).Element()
		}), dev.WithSize(440, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		divider, _ := h.Find("r8c3-l-divider")
		if lo, hi, ok := divider.Range(); !ok || lo != 0 || math.Abs(hi-294) > 1 {
			t.Fatalf("collapsed Range=(%v,%v,%v), want (0,294,true)", lo, hi, ok)
		}
		splitR8DoubleClick(t, h, "r8c3-l-divider")
		if closed.Peek() || leftSize.Peek() != 120 || weight.Peek() != 1 {
			t.Fatalf("reset closed=%v size=%v weight=%v, want false/120/1", closed.Peek(), leftSize.Peek(), weight.Peek())
		}
		closed.Set(true)
		splitR8Settle(t, h)
		if !h.PerformAction("r8c3-l-divider", "set_value", "10000") {
			t.Fatal("collapsed set_value failed")
		}
		splitR8Settle(t, h)
		if closed.Peek() || leftSize.Peek() != 294 || weight.Peek() != 1 {
			t.Fatalf("Range/operation mismatch: closed=%v size=%v weight=%v, want false/294/1", closed.Peek(), leftSize.Peek(), weight.Peek())
		}
	})

	t.Run("d_finite_neighbor_max_does_not_reject", func(t *testing.T) {
		t.Parallel()
		leftSize := core.NewState(float32(100))
		var ends []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8d-l").Size(leftSize.Get(cx)).MinSize(50).MaxSize(120).
					OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8d-r").Size(100).MinSize(50).MaxSize(100),
				widgets.Pane(core.Text("F")).ID("r8d-f").Flex(1),
			).Style(core.NewStyle().Width(506).Height(80).Build()).Element()
		}), dev.WithSize(550, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		divider, _ := h.Find("r8d-l-divider")
		if lo, hi, ok := divider.Range(); !ok || lo != 100 || hi != 120 {
			t.Fatalf("finite-Max Range=(%v,%v,%v), want (100,120,true)", lo, hi, ok)
		}
		h.Focus(divider.NodeID())
		h.Press(core.KeyRight)
		splitR8Settle(t, h)
		if leftSize.Peek() != 110 || !slices.Equal(ends, []float32{110}) {
			t.Fatalf("finite-Max adjustment size=%v ends=%v, want 110/[110]", leftSize.Peek(), ends)
		}
	})

	t.Run("e_f_flex_flex_reset_restores_initial_weights", func(t *testing.T) {
		t.Parallel()
		for _, initial := range [][2]float32{{1, 3}, {2, 1}} {
			t.Run(strconv.FormatFloat(float64(initial[0]), 'g', -1, 32)+"_"+strconv.FormatFloat(float64(initial[1]), 'g', -1, 32), func(t *testing.T) {
				t.Parallel()
				leftWeight, rightWeight := core.NewState(initial[0]), core.NewState(initial[1])
				var ends []float32
				h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
					return widgets.SplitView(
						widgets.Pane(core.Text("L")).ID("r8ef-l").Flex(leftWeight.Get(cx)).
							OnResize(func(_ *core.Cx, value float32) { leftWeight.Set(value) }),
						widgets.Pane(core.Text("R")).ID("r8ef-r").Flex(rightWeight.Get(cx)).
							OnResize(func(_ *core.Cx, value float32) { rightWeight.Set(value) }).
							OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
					).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
				}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
				defer h.Close()
				splitR8Settle(t, h)
				h.Press(core.KeyTab)
				h.Press(core.KeyEnd)
				splitR8Settle(t, h)
				ends = nil
				splitR8DoubleClick(t, h, "r8ef-l-divider")
				if leftWeight.Peek() != initial[0] || rightWeight.Peek() != initial[1] || len(ends) != 1 {
					t.Fatalf("Flex reset weights=%v/%v ends=%v, want %v/%v and one End", leftWeight.Peek(), rightWeight.Peek(), ends, initial[0], initial[1])
				}
			})
		}
	})

	t.Run("g_multi_flex_reset_uses_initial_neighbor_weight", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		neighborWeight, otherWeight := core.NewState(float32(1)), core.NewState(float32(1))
		var neighborEvents []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8g-l").Size(120).MinSize(60).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) { closed.Set(value) }),
				widgets.Pane(core.Text("N")).ID("r8g-n").Flex(neighborWeight.Get(cx)).MinSize(40).
					OnResize(func(_ *core.Cx, value float32) {
						neighborEvents = append(neighborEvents, value)
						neighborWeight.Set(value)
					}),
				widgets.Pane(core.Text("O")).ID("r8g-o").Flex(otherWeight.Get(cx)),
			).Style(core.NewStyle().Width(412).Height(80).Build()).Element()
		}), dev.WithSize(450, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		neighborWeight.Set(5)
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8g-l-divider")
		if closed.Peek() || neighborWeight.Peek() != 1 || !slices.Equal(neighborEvents, []float32{1}) {
			t.Fatalf("multi-Flex reset closed=%v weight=%v events=%v, want false/1/[1]", closed.Peek(), neighborWeight.Peek(), neighborEvents)
		}
	})
}

func TestSplitViewR8DragRecoveryAndCallbackContracts(t *testing.T) {
	t.Parallel()

	t.Run("d21_only_primary_changed_emits_pair_end", func(t *testing.T) {
		t.Parallel()
		leftSize := core.NewState(float32(100))
		var leftResizes, rightResizes, leftEnds, rightEnds []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8d21-l").Size(leftSize.Get(cx)).
					OnResize(func(_ *core.Cx, value float32) {
						leftResizes = append(leftResizes, value)
						leftSize.Set(value)
					}).
					OnResizeEnd(func(_ *core.Cx, value float32) { leftEnds = append(leftEnds, value) }),
				widgets.Pane(core.Text("R")).ID("r8d21-r").Size(100).
					OnResize(func(_ *core.Cx, value float32) { rightResizes = append(rightResizes, value) }).
					OnResizeEnd(func(_ *core.Cx, value float32) { rightEnds = append(rightEnds, value) }),
			).Style(core.NewStyle().Width(206).Height(80).Build()).Element()
		}), dev.WithSize(250, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		leftSize.Set(120)
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8d21-l-divider")
		if !slices.Equal(leftResizes, []float32{100}) || len(rightResizes) != 0 ||
			!slices.Equal(leftEnds, []float32{100}) || !slices.Equal(rightEnds, []float32{100}) {
			t.Fatalf("primary-only reset resize=%v/%v ends=%v/%v", leftResizes, rightResizes, leftEnds, rightEnds)
		}
	})

	t.Run("r4_reopen_drag_large_then_back_restores_neighbor", func(t *testing.T) {
		t.Parallel()
		leftClosed := core.NewState(true)
		leftSize, middleSize := core.NewState(float32(100)), core.NewState(float32(100))
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8r4-l").Key("r8r4-l").Size(leftSize.Get(cx)).MinSize(60).Collapsible().
					Collapsed(leftClosed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) { leftClosed.Set(value) }).
					OnResize(func(_ *core.Cx, value float32) { leftSize.Set(value) }),
				widgets.Pane(core.Text("M")).ID("r8r4-m").Key("r8r4-m").Size(middleSize.Get(cx)).MinSize(40).
					OnResize(func(_ *core.Cx, value float32) { middleSize.Set(value) }),
				widgets.Pane(core.Text("R")).ID("r8r4-r").Key("r8r4-r").Flex(1).MinSize(0),
			).Style(core.NewStyle().Width(406).Height(80).Build()).Element()
		}), dev.WithSize(450, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		divider, _ := h.Find("r8r4-l-divider")
		point := divider.Bounds().Center()
		h.SendPointer(splitDragEvent(core.PointerDown, point))
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 320, Y: point.Y}))
		splitR8Settle(t, h)
		if leftSize.Peek() != 320 || middleSize.Peek() != 74 {
			t.Fatalf("large reopen sizes=%v/%v, want 320/74", leftSize.Peek(), middleSize.Peek())
		}
		h.SendPointer(splitDragEvent(core.PointerMove, core.Point{X: point.X + 80, Y: point.Y}))
		h.SendPointer(splitDragEvent(core.PointerUp, core.Point{X: point.X + 80, Y: point.Y}))
		splitR8Settle(t, h)
		if leftClosed.Peek() || leftSize.Peek() != 80 || middleSize.Peek() != 100 {
			t.Fatalf("drag back closed=%v sizes=%v/%v, want false/80/100", leftClosed.Peek(), leftSize.Peek(), middleSize.Peek())
		}
	})

	t.Run("d22_expanded_native_noop_has_no_end", func(t *testing.T) {
		t.Parallel()
		var ends []float32
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8noop-l").Size(120).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8noop-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element(),
			dev.WithSize(350, 120), dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		splitR8Settle(t, h)
		splitR8DoubleClick(t, h, "r8noop-l-divider")
		if len(ends) != 0 {
			t.Fatalf("native no-op double-click Ends=%v, want none", ends)
		}
	})

	t.Run("d23_collapsed_home_and_shrink_have_no_end", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(true)
		var ends []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8d23-l").Size(100).MinSize(0).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) { closed.Set(value) }).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8d23-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
		}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		h.Press(core.KeyLeft)
		if !h.PerformAction("r8d23-l-divider", "decrement", "") {
			t.Fatal("collapsed decrement failed")
		}
		splitR8Settle(t, h)
		if !closed.Peek() || len(ends) != 0 {
			t.Fatalf("collapsed shrink closed=%v ends=%v, want true/none", closed.Peek(), ends)
		}
	})

	t.Run("p1_s3_infeasible_expanded_adjustment_rejected", func(t *testing.T) {
		t.Parallel()
		var resizes, ends []float32
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8s3-l").Size(80).MinSize(80).
					OnResize(func(_ *core.Cx, value float32) { resizes = append(resizes, value) }).
					OnResizeEnd(func(_ *core.Cx, value float32) { ends = append(ends, value) }),
				widgets.Pane(core.Text("R")).ID("r8s3-r").Size(80).MinSize(80),
			).Style(core.NewStyle().Width(100).Height(80).Build()).Element(),
			dev.WithSize(140, 120), dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		splitR8Settle(t, h)
		h.Press(core.KeyTab)
		h.Press(core.KeyRight)
		if h.PerformAction("r8s3-l-divider", "set_value", "90") {
			t.Fatal("infeasible set_value succeeded")
		}
		if len(resizes) != 0 || len(ends) != 0 {
			t.Fatalf("infeasible adjustment resizes=%v ends=%v, want none", resizes, ends)
		}
	})

	t.Run("min_zero_negative_target_zero_hold_positive_reopen", func(t *testing.T) {
		t.Parallel()
		closed := core.NewState(false)
		size := core.NewState(float32(100))
		var collapses []bool
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8zero-l").Size(size.Get(cx)).MinSize(0).Collapsible().
					Collapsed(closed.Get(cx)).
					OnCollapse(func(_ *core.Cx, value bool) {
						collapses = append(collapses, value)
						closed.Set(value)
					}).
					OnResize(func(_ *core.Cx, value float32) { size.Set(value) }),
				widgets.Pane(core.Text("R")).ID("r8zero-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
		}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		if !h.PerformAction("r8zero-l-divider", "set_value", "-1") {
			t.Fatal("negative set_value failed")
		}
		splitR8Settle(t, h)
		if !closed.Peek() || size.Peek() != 100 {
			t.Fatalf("negative target closed=%v size=%v, want true/100", closed.Peek(), size.Peek())
		}
		if !h.PerformAction("r8zero-l-divider", "set_value", "0") {
			t.Fatal("zero set_value failed")
		}
		splitR8Settle(t, h)
		if !closed.Peek() || !slices.Equal(collapses, []bool{true}) {
			t.Fatalf("zero target closed=%v collapses=%v, want true/[true]", closed.Peek(), collapses)
		}
		if !h.PerformAction("r8zero-l-divider", "set_value", "1") {
			t.Fatal("positive set_value failed")
		}
		splitR8Settle(t, h)
		if closed.Peek() || size.Peek() != 1 || !slices.Equal(collapses, []bool{true, false}) {
			t.Fatalf("positive target closed=%v size=%v collapses=%v", closed.Peek(), size.Peek(), collapses)
		}
	})
}

func TestSplitViewR8MemoryAndAgentClosure(t *testing.T) {
	t.Parallel()

	t.Run("p1_s2_last_positive_weight_delayed_zero", func(t *testing.T) {
		t.Parallel()
		accept := core.NewState(false)
		rightWeight := core.NewState(float32(0))
		var rightEvents []float32
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8s2-l").Key("r8s2-l").Flex(1),
				widgets.Pane(core.Text("R")).ID("r8s2-r").Key("r8s2-r").Flex(rightWeight.Get(cx)).
					OnResize(func(_ *core.Cx, value float32) {
						rightEvents = append(rightEvents, value)
						if accept.Peek() {
							rightWeight.Set(value)
						}
					}),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
		}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		splitR8Settle(t, h)
		left, _ := h.Find("r8s2-l")
		if rightWeight.Peek() != 0 || len(rightEvents) != 1 || left.Bounds().Width <= 0 {
			t.Fatalf("rejected controlled reopen prematurely cleared weight: right=%v events=%v leftWidth=%v", rightWeight.Peek(), rightEvents, left.Bounds().Width)
		}
		accept.Set(true)
		h.Press(core.KeyHome)
		splitR8Settle(t, h)
		left, _ = h.Find("r8s2-l")
		if rightWeight.Peek() <= 0 || math.Abs(float64(left.Bounds().Width)) > 1 {
			t.Fatalf("accepted controlled positive weight did not release delayed zero: right=%v leftWidth=%v events=%v", rightWeight.Peek(), left.Bounds().Width, rightEvents)
		}
	})

	t.Run("p1_s5_uncontrolled_collapsed_initial_locked", func(t *testing.T) {
		t.Parallel()
		declaredClosed := core.NewState(true)
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8s5-l").Key("r8s5-l").Size(100).Collapsible().
					Collapsed(declaredClosed.Get(cx)),
				widgets.Pane(core.Text("R")).ID("r8s5-r").Key("r8s5-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
		}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		splitR8Settle(t, h)
		left, _ := h.Find("r8s5-l")
		if left.Bounds().Width != 0 {
			t.Fatalf("initial collapsed width=%v, want 0", left.Bounds().Width)
		}
		declaredClosed.Set(false)
		splitR8Settle(t, h)
		left, _ = h.Find("r8s5-l")
		if left.Bounds().Width != 0 {
			t.Fatalf("uncontrolled collapsed initial drifted after rebuild: width=%v", left.Bounds().Width)
		}
	})

	t.Run("agent_set_value_incremental_oracle", func(t *testing.T) {
		t.Parallel()
		size := core.NewState(float32(120))
		var events []string
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("r8agent-l").Size(size.Get(cx)).MinSize(60).
					OnResize(func(_ *core.Cx, value float32) {
						events = append(events, "resize")
						size.Set(value)
					}).
					OnResizeEnd(func(_ *core.Cx, value float32) { events = append(events, "end") }),
				widgets.Pane(core.Text("R")).ID("r8agent-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element()
		}), dev.WithSize(350, 120), dev.WithVerifyIncremental(true))
		defer h.Close()
		h.App().SetAgentCapability(core.Mutate)
		client := h.Agent()
		defer client.Close()
		if _, err := client.Hello(agent.HelloParams{Client: "split-r8", Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate}}); err != nil {
			t.Fatalf("Agent Hello: %v", err)
		}
		observed, err := client.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatalf("Agent Observe: %v", err)
		}
		result, err := client.Act(agent.ActParams{Rev: observed.Rev, Target: "r8agent-l-divider", Op: agent.OpSetValue, Value: []byte(`"140"`)})
		if err != nil || !result.OK {
			t.Fatalf("Agent Act=(%+v,%v)", result, err)
		}
		splitR8Settle(t, h)
		if size.Peek() != 140 || !slices.Equal(events, []string{"resize", "end"}) {
			t.Fatalf("Agent set_value size=%v events=%v", size.Peek(), events)
		}
		for _, raw := range []string{"not-a-number", "NaN", "Inf"} {
			if h.PerformAction("r8agent-l-divider", "set_value", raw) {
				t.Fatalf("set_value(%q) succeeded", raw)
			}
		}
		observed, err = client.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatalf("Agent Observe after valid set_value: %v", err)
		}
		_, err = client.Act(agent.ActParams{Rev: observed.Rev, Target: "r8agent-l-divider", Op: agent.OpSetValue, Value: []byte(`"not-a-number"`)})
		assertWidgetAgentBadRequest(t, err)
		if size.Peek() != 140 || !slices.Equal(events, []string{"resize", "end"}) {
			t.Fatalf("invalid set_value size=%v events=%v", size.Peek(), events)
		}
	})
}

func TestSplitViewContainerResizeAbortsActiveDrag(t *testing.T) {
	t.Parallel()
	var resizeEnds []float32
	h := dev.NewHeadless(
		widgets.SplitView(
			widgets.Pane(core.Text("L")).ID("cr-l").Key("cr-l").Size(120).
				OnResizeEnd(func(_ *core.Cx, v float32) { resizeEnds = append(resizeEnds, v) }),
			widgets.Pane(core.Text("R")).ID("cr-r").Key("cr-r").Flex(1),
		).Style(core.NewStyle().WidthFull().HeightFull().Build()).Element(),
		dev.WithSize(306, 80),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()
	h.Settle()

	div, ok := h.Find("cr-l-divider")
	if !ok {
		t.Fatal("cr-l-divider not found")
	}
	pt := div.Bounds().Center()
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
		Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
	})
	h.Resize(240, 80, 1)
	h.Frame()
	if len(resizeEnds) != 1 || resizeEnds[0] != 120 {
		t.Fatalf("container resize during active drag OnResizeEnd = %v, want [120]", resizeEnds)
	}

	// Subsequent pointer move/up after abort must not emit duplicate OnResizeEnd.
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
		Buttons: core.PointerButtonsPrimary, Position: core.Point{X: pt.X + 30, Y: pt.Y},
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
		Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone, Position: core.Point{X: pt.X + 30, Y: pt.Y},
	})
	h.Settle()
	if len(resizeEnds) != 1 {
		t.Fatalf("post-abort pointer events emitted extra OnResizeEnd = %v, want [120]", resizeEnds)
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected headless errors: %v", errs)
	}
}

func TestSplitViewUncontrolledDiscreteMutationAbortsActiveDrag(t *testing.T) {
	t.Parallel()
	t.Run("keyboard_collapse_aborts_active_drag", func(t *testing.T) {
		t.Parallel()
		var resizeEnds []float32
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("kd-l").Key("kd-l").Size(120).MinSize(40).Collapsible().
					OnResizeEnd(func(_ *core.Cx, v float32) { resizeEnds = append(resizeEnds, v) }),
				widgets.Pane(core.Text("R")).ID("kd-r").Key("kd-r").Flex(1),
			).Style(core.NewStyle().Width(306).Height(80).Build()).Element(),
			dev.WithSize(360, 120),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.Settle()

		div, ok := h.Find("kd-l-divider")
		if !ok {
			t.Fatal("kd-l-divider not found")
		}
		pt := div.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		// Collapse primary pane via keyboard Enter while pointer drag is active.
		h.SendKey(core.KeyEvent{Key: core.KeyEnter})
		h.Frame()
		if len(resizeEnds) != 1 || resizeEnds[0] != 120 {
			t.Fatalf("keyboard collapse during active drag OnResizeEnd = %v, want [120]", resizeEnds)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Buttons: core.PointerButtonsPrimary, Position: core.Point{X: pt.X + 20, Y: pt.Y},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone, Position: core.Point{X: pt.X + 20, Y: pt.Y},
		})
		h.Settle()
		if len(resizeEnds) != 1 {
			t.Fatalf("post-abort pointer events emitted extra OnResizeEnd = %v, want [120]", resizeEnds)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected headless errors: %v", errs)
		}
	})

	t.Run("sibling_semantic_resize_aborts_active_drag", func(t *testing.T) {
		t.Parallel()
		var leftEnds []float32
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("sd-l").Key("sd-l").Size(100).MinSize(40).
					OnResizeEnd(func(_ *core.Cx, v float32) { leftEnds = append(leftEnds, v) }),
				widgets.Pane(core.Text("M")).ID("sd-m").Key("sd-m").Flex(1),
				widgets.Pane(core.Text("R")).ID("sd-r").Key("sd-r").Size(100).MinSize(40),
			).Style(core.NewStyle().Width(360).Height(80).Build()).Element(),
			dev.WithSize(400, 120),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.Settle()

		divL, ok := h.Find("sd-l-divider")
		if !ok {
			t.Fatal("sd-l-divider not found")
		}
		pt := divL.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		// Adjust sibling divider via semantic action while left divider drag is active.
		if !h.PerformAction("sd-m-divider", "increment", "") {
			t.Fatal("expected sibling divider semantic increment to succeed")
		}
		h.Frame()
		if len(leftEnds) != 1 || leftEnds[0] != 100 {
			t.Fatalf("sibling semantic resize during active drag OnResizeEnd = %v, want [100]", leftEnds)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone, Position: pt,
		})
		h.Settle()
		if len(leftEnds) != 1 {
			t.Fatalf("post-abort pointer up emitted extra OnResizeEnd = %v, want [100]", leftEnds)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected headless errors: %v", errs)
		}
	})

	t.Run("sibling_semantic_reopen_aborts_active_drag", func(t *testing.T) {
		t.Parallel()
		var leftEnds []float32
		h := dev.NewHeadless(
			widgets.SplitView(
				widgets.Pane(core.Text("L")).ID("sr-l").Key("sr-l").Size(100).MinSize(40).
					OnResizeEnd(func(_ *core.Cx, v float32) { leftEnds = append(leftEnds, v) }),
				widgets.Pane(core.Text("M")).ID("sr-m").Key("sr-m").Flex(1),
				widgets.Pane(core.Text("R")).ID("sr-r").Key("sr-r").Size(100).MinSize(40).Collapsible().Collapsed(true),
			).Style(core.NewStyle().Width(360).Height(80).Build()).Element(),
			dev.WithSize(400, 120),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.Settle()

		divL, ok := h.Find("sr-l-divider")
		if !ok {
			t.Fatal("sr-l-divider not found")
		}
		pt := divL.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: pt,
		})
		// Reopen collapsed sibling pane via semantic increment while left divider drag is active.
		if !h.PerformAction("sr-m-divider", "increment", "") {
			t.Fatal("expected collapsed sibling divider semantic increment to succeed")
		}
		h.Frame()
		if len(leftEnds) != 1 || leftEnds[0] != 100 {
			t.Fatalf("sibling semantic reopen during active drag OnResizeEnd = %v, want [100]", leftEnds)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsNone, Position: pt,
		})
		h.Settle()
		if len(leftEnds) != 1 {
			t.Fatalf("post-abort pointer up emitted extra OnResizeEnd = %v, want [100]", leftEnds)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected headless errors: %v", errs)
		}
	})
}
