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

	t.Run("ratio_bounds_vertical_rtl_and_multi_pane", func(t *testing.T) {
		t.Parallel()
		var ratioVal float32 = 0.5
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.SplitView(
						widgets.Pane(core.Text("A")).ID("pa").Ratio(0.5).MinRatio(0.25).MaxRatio(0.75).
							OnResize(func(_ *core.Cx, v float32) { ratioVal = v }),
						widgets.Pane(core.Text("B")).ID("pb").Ratio(0.5),
					).
						ID("sv-ratio").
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

		// Focus first divider in RTL ratio split; KeyHome clamps to MinRatio=0.25.
		h.Press(core.KeyTab)
		h.Press(core.KeyHome)
		h.Frame()
		if math.Abs(float64(ratioVal-0.25)) > 0.02 {
			t.Fatalf("ratio Home = %v, want ~0.25", ratioVal)
		}
		h.Press(core.KeyEnd)
		h.Frame()
		if math.Abs(float64(ratioVal-0.75)) > 0.02 {
			t.Fatalf("ratio End = %v, want ~0.75", ratioVal)
		}

		var nilPane *widgets.PaneElement
		var nilSV *widgets.SplitViewElement
		if nilPane.ID("x").Key("k").Size(1).Flex(1).Ratio(0.5).MinSize(1).MaxSize(2).MinRatio(0.1).
			MaxRatio(0.9).OnResize(nil).OnResizeEnd(nil).Collapsible().Collapsed(true).OnCollapse(nil).Label("l") != nil {
			t.Fatal("nil PaneElement must stay nil")
		}
		if nilSV.Vertical().Disabled(true).Style().Paint(core.PaintBindings{}).Ref(nil).Private().
			ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil SplitViewElement must stay nil")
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
