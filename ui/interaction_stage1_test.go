package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func isZeroTrayClosePayload(p trayClosePayload) bool {
	pl := p.plan
	return pl.pressPaintID == "" && !pl.needDirty && !pl.hasDragEnd &&
		pl.dragLeave == nil && pl.hostRelease == (hostReleasePlan{}) &&
		pl.hostLeaveID == "" && pl.hostLeaveSt == nil &&
		pl.hostCompositionID == "" && pl.hostCompositionSt == nil &&
		!pl.clearTextInput && len(pl.hoverLeft) == 0 &&
		!pl.hoverInvalidated && len(pl.frozenHoverLeaves) == 0
}

func testSliderDragOf(st *elemState) *sliderDragState {
	if st == nil {
		return nil
	}
	d, _ := st.comp.(*sliderDragState)
	return d
}

func testSplitStateOf(st *elemState) *splitState {
	if st == nil {
		return nil
	}
	sp, _ := st.comp.(*splitState)
	return sp
}

func TestInteractionStage1StructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("struct size guard targets 64-bit platforms")
	}
	wantNode := uintptr(232)
	if frameMetricsEnabled {
		wantNode = 248
	}
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"node", unsafe.Sizeof(node{}), wantNode},
		{"elemState", unsafe.Sizeof(elemState{}), 160},
		{"nodeBuild", unsafe.Sizeof(nodeBuild{}), 872},
		{"DivElement", unsafe.Sizeof(DivElement{}), 992},
		{"Style", unsafe.Sizeof(Style{}), 312},
		{"postCommitEvent", unsafe.Sizeof(postCommitEvent{}), 360},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("sizeof(%s) = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestInteractionStage1SinglePointerControlTokens(t *testing.T) {
	t.Run("Split_reentrant_teardown_in_change_and_snapCollapse", func(t *testing.T) {
		size, weight := float32(100), float32(1)
		collapsed := false
		modalOpened := false
		var modalWin *Window
		var paneAEnds, paneBEnds []float32
		var paneBChanges []float32

		var h *Headless
		v := newView(func(cx *Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(60).Collapsible().Collapsed(collapsed).
					OnCollapse(func(cx *Cx, closed bool) {
						collapsed = closed
						cx.Window().Hide()
					}).
					OnResize(func(cx *Cx, px float32) {
						size = px
						if !modalOpened && px <= 85 {
							modalOpened = true
							modalWin = h.app.OpenWindow(WindowOptions{
								Title:  "Modal",
								Parent: h.Window(),
								Kind:   WindowKindDialog,
								Modal:  WindowModalityWindow,
							}, emptyView())
						}
					}).
					OnResizeEnd(func(cx *Cx, px float32) {
						paneAEnds = append(paneAEnds, px)
					}),
				Pane("b", nil).Flex(weight).
					OnResize(func(cx *Cx, w float32) {
						paneBChanges = append(paneBChanges, w)
						weight = w
					}).
					OnResizeEnd(func(cx *Cx, w float32) {
						paneBEnds = append(paneBEnds, w)
					}),
				Pane("c", nil),
			)
		})
		h = headless(t, v)

		// Opening a modal inside Pane("a") OnResize stops h.change before Pane("b") OnResize runs.
		h.PressAt(103, 50)
		h.MoveAt(83, 50)
		if !modalOpened || len(paneBChanges) != 0 {
			t.Fatalf("expected modal interrupt before peer report: modalOpened=%v paneBChanges=%v", modalOpened, paneBChanges)
		}
		if len(paneAEnds) != 1 || paneAEnds[0] != 80 || len(paneBEnds) != 1 || paneBEnds[0] != 1 {
			t.Fatalf("frozen split end mismatch after modal interrupt: paneAEnds=%v paneBEnds=%v", paneAEnds, paneBEnds)
		}
		h.do(func() {
			if got := h.w.interact.captureID(); got != "" {
				t.Fatalf("capture leaked after modal interrupt: %q", got)
			}
			st := h.w.states["w"].comp.(*splitState)
			if st.drag.dividerID != "" || st.drag.token != 0 {
				t.Fatalf("split drag lock not cleared on modal interrupt: %+v", st.drag)
			}
		})
		h.MoveAt(70, 50)
		h.ReleaseAt(70, 50)
		if len(paneAEnds) != 1 || len(paneBEnds) != 1 {
			t.Fatalf("extra split end events after modal interrupt: a=%v b=%v", paneAEnds, paneBEnds)
		}

		// Closing modal and starting a snap-close that calls Window.Hide in OnCollapse stops cleanly.
		h.do(func() { modalWin.Close() })
		h.Settle()
		paneAEnds, paneBEnds, paneBChanges = nil, nil, nil
		size = 100
		weight = 1
		h.do(func() {
			st := h.w.states["w"].comp.(*splitState)
			st.panes = make(map[string]splitPaneMemory)
			h.w.invalidate(v)
		})
		p := mustBounds(t, h, "w/a-divider").Center()
		h.PressAt(p.X, p.Y)
		h.MoveAt(20, p.Y) // below min/2 (30): triggers snapCollapse -> OnCollapse -> Hide()
		if !collapsed || h.Window().Visible() {
			t.Fatalf("snapCollapse OnCollapse did not hide window: collapsed=%v visible=%v", collapsed, h.Window().Visible())
		}
		h.do(func() {
			if got := h.w.interact.captureID(); got != "" {
				t.Fatalf("capture leaked after Hide in OnCollapse: %q", got)
			}
			st := h.w.states["w"].comp.(*splitState)
			if st.drag.dividerID != "" {
				t.Fatalf("split drag lock survived Hide in OnCollapse: %+v", st.drag)
			}
		})
		if len(paneAEnds) != 0 || len(paneBEnds) != 0 {
			t.Fatalf("unexpected OnResizeEnd on hidden window: a=%v b=%v", paneAEnds, paneBEnds)
		}

		// Normal PointerUp where endPanes[0].onResizeEnd opens a modal stops before endPanes[1].onResizeEnd.
		h.do(func() { h.Window().Activate() })
		h.Settle()
		collapsed = false
		size = 100
		weight = 1
		paneAEnds, paneBEnds = nil, nil
		h.do(func() {
			st := h.w.states["w"].comp.(*splitState)
			st.panes = make(map[string]splitPaneMemory)
			h.w.invalidate(v)
		})
		h2EndModal := false
		var h2 *Headless
		v2 := newView(func(cx *Cx) Element {
			return Split("w2",
				Pane("a", nil).Size(100).MinSize(60).
					OnResizeEnd(func(cx *Cx, px float32) {
						paneAEnds = append(paneAEnds, px)
						if !h2EndModal {
							h2EndModal = true
							h2.app.OpenWindow(WindowOptions{
								Title:  "EndModal",
								Parent: h2.Window(),
								Kind:   WindowKindDialog,
								Modal:  WindowModalityWindow,
							}, emptyView()).Close()
						}
					}),
				Pane("b", nil).Flex(1).
					OnResizeEnd(func(cx *Cx, w float32) {
						paneBEnds = append(paneBEnds, w)
					}),
				Pane("c", nil),
			)
		})
		h2 = headless(t, v2)
		p2 := mustBounds(t, h2, "w2/a-divider").Center()
		h2.PressAt(p2.X, p2.Y)
		h2.MoveAt(p2.X+12, p2.Y)
		h2.ReleaseAt(p2.X+12, p2.Y)
		if !h2EndModal || len(paneAEnds) != 1 {
			t.Fatalf("expected pane A end to run and trigger modal: modal=%v a=%v", h2EndModal, paneAEnds)
		}
		if len(paneBEnds) != 0 {
			t.Fatalf("pane B OnResizeEnd ran despite modal interrupt in pane A OnResizeEnd: %v", paneBEnds)
		}
		noErrors(t, h)
		noErrors(t, h2)
	})

	t.Run("Split_uncontrolled_pane_RequestFrame_reentrant_teardown_no_stale_writeback", func(t *testing.T) {
		armReq := false
		var sawWidthAtReq float32
		var win *Window
		plat := &pcTestPlatform{
			onRequestFrame: func() {
				if armReq {
					armReq = false
					sp := testSplitStateOf(win.rt.states["w"])
					if sp != nil {
						sawWidthAtReq = sp.panes["a"].size.Width
						win.Hide()
						m := sp.panes["a"]
						m.size.Width = 77
						sp.panes["a"] = m
					}
				}
			},
		}
		app := newApp(plat, pcTestFonts(t))
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()

		win = app.OpenWindow(WindowOptions{Width: 300, Height: 140}, newView(func(*Cx) Element {
			return Split("w",
				Pane("a", nil).Size(100).MinSize(40).MaxSize(220),
				Pane("b", nil),
			)
		}))
		win.rt.produceFrame(true)

		dp := win.rt.presentedNode("w/a-divider").bounds.Center()
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X, Y: dp.Y})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dp.X, Y: dp.Y, Clicks: 1})
		win.rt.produceFrame(true)
		if win.rt.needsFrame {
			t.Fatal("expected steady needsFrame=false before Split Move")
		}

		armReq = true
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X + 20, Y: dp.Y})

		sp := testSplitStateOf(win.rt.states["w"])
		if !near(sawWidthAtReq, 120) {
			t.Fatalf("Split uncontrolled pane width before RequestFrame = %v, want 120", sawWidthAtReq)
		}
		if !win.rt.hidden || sp == nil || sp.drag != (splitAdjustment{}) || win.rt.interact.captureID() != "" {
			t.Fatalf("expected retired hidden split state: hidden=%v drag=%+v capture=%q",
				win.rt.hidden, sp.drag, win.rt.interact.captureID())
		}
		if !near(sp.panes["a"].size.Width, 77) {
			t.Fatalf("Split report overwrote reentrant pane writeback: width=%v, want 77", sp.panes["a"].size.Width)
		}
	})

	t.Run("Table_resize_normal_up_and_cancel", func(t *testing.T) {
		var resizes []float32
		var dragUnlockedInCallback bool
		var captureEmptyInCallback bool
		var h *Headless
		v := newView(func(cx *Cx) Element {
			return Table("t", Slice(tableRows(2), tableKey),
				TextCol("a", "A", tableKey).Width(100),
				TextCol("b", "B", tableKey).Width(100),
			).OnColumnResize(func(cx *Cx, col int, width float32) {
				resizes = append(resizes, width)
				captureEmptyInCallback = h.w.interact.captureID() == ""
				dragUnlockedInCallback = h.w.states["t"].table.drag == (tableResize{})
			}).Grow(1)
		})
		h = headless(t, v)
		p := mustBounds(t, h, "t/header/a/resize").Center()
		h.PressAt(p.X, p.Y)
		h.MoveAt(p.X+20, p.Y)
		// Final coordinate sample at PointerUp adds another +10 -> 130.
		h.ReleaseAt(p.X+30, p.Y)
		if len(resizes) == 0 || !near(resizes[len(resizes)-1], 130) {
			t.Fatalf("table normal Up did not sample final coordinate: resizes=%v", resizes)
		}
		if !captureEmptyInCallback || !dragUnlockedInCallback {
			t.Fatalf("table OnResize saw locked state: captureEmpty=%v dragUnlocked=%v",
				captureEmptyInCallback, dragUnlockedInCallback)
		}

		// Uncontrolled table cancelled via PointerCancel preserves prior width with zero recalculation.
		hu := headless(t, newView(func(cx *Cx) Element {
			return Table("tu", Slice(tableRows(2), tableKey),
				TextCol("a", "A", tableKey).Width(100),
				TextCol("b", "B", tableKey).Width(100),
			).Grow(1)
		}))
		pu := mustBounds(t, hu, "tu/header/a/resize").Center()
		hu.Drag(pu.X, pu.Y, pu.X+15, pu.Y)
		pu = mustBounds(t, hu, "tu/header/a/resize").Center()
		hu.PressAt(pu.X, pu.Y)
		hu.MoveAt(pu.X+25, pu.Y)
		hu.do(func() {
			hu.w.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
			if hu.w.interact.captureID() != "" {
				t.Fatalf("PointerCancel retained table capture %q", hu.w.interact.captureID())
			}
			if d := hu.w.states["tu"].table.drag; d != (tableResize{}) {
				t.Fatalf("PointerCancel retained table drag %+v", d)
			}
		})
		hu.Settle()
		if w := mustBounds(t, hu, "tu/header/a").Width; !near(w, 115) {
			t.Fatalf("cancelled uncontrolled table width = %v, want 115", w)
		}
		noErrors(t, h)
		noErrors(t, hu)
	})

	t.Run("Slider_and_RangeSlider_reentrant_normalUp_and_frozen_cancel", func(t *testing.T) {
		val := float32(10)
		var ends []float32
		var clearedBeforeEnd bool
		var h *Headless
		v := newView(func(cx *Cx) Element {
			return Slider("s", val, 0, 100).Step(10).Width(216).
				OnChange(func(_ *Cx, v float32) { val = v }).
				OnChangeEnd(func(_ *Cx, v float32) {
					ends = append(ends, v)
					clearedBeforeEnd = h.w.interact.captureID() == "" && testSliderDragOf(h.w.states["s"]) == nil
				})
		})
		h = headless(t, v)
		b := mustBounds(t, h, "s")
		xFor := func(v float32) float32 { return b.X + sliderKnob/2 + v/100*200 }
		y := b.Y + b.Height/2
		h.PressAt(xFor(50), y)
		h.MoveAt(xFor(70), y)
		// Final sample at PointerUp jumps to 90 before OnChangeEnd.
		h.ReleaseAt(xFor(90), y)
		if !slices.Equal(ends, []float32{90}) || !clearedBeforeEnd {
			t.Fatalf("slider normal Up ends=%v want [90], clearedBeforeEnd=%v", ends, clearedBeforeEnd)
		}

		// Modal opened inside RangeSlider OnChange during PointerMove stops and delivers frozen range without recalculation.
		rsStart, rsEnd := float32(20), float32(80)
		var rsEnds [][2]float32
		var rsModal *Window
		var hrs *Headless
		vrs := newView(func(cx *Cx) Element {
			return RangeSlider("rs", rsStart, rsEnd, 0, 100).Step(10).Width(216).
				OnChange(func(_ *Cx, a, b float32) {
					rsStart, rsEnd = a, b
					if a == 40 && rsModal == nil {
						rsModal = hrs.app.OpenWindow(WindowOptions{
							Title:  "RSModal",
							Parent: hrs.Window(),
							Kind:   WindowKindDialog,
							Modal:  WindowModalityWindow,
						}, emptyView())
					}
				}).
				OnChangeEnd(func(_ *Cx, a, b float32) {
					rsEnds = append(rsEnds, [2]float32{a, b})
				})
		})
		hrs = headless(t, vrs)
		br := mustBounds(t, hrs, "rs")
		y = br.Y + br.Height/2
		xForR := func(v float32) float32 { return br.X + sliderKnob/2 + v/100*200 }
		hrs.PressAt(xForR(20), y)
		hrs.MoveAt(xForR(40), y)
		// Mutate props after freeze; modal block must have frozen [40 80].
		rsStart, rsEnd = 5, 95
		hrs.MoveAt(xForR(60), y)
		hrs.ReleaseAt(xForR(60), y)
		if !slices.Equal(rsEnds, [][2]float32{{40, 80}}) {
			t.Fatalf("RangeSlider frozen end = %v, want [[40 80]]", rsEnds)
		}
		hrs.do(func() {
			if hrs.w.interact.captureID() != "" || testSliderDragOf(hrs.w.states["rs"]) != nil {
				t.Fatalf("RangeSlider left capture=%q drag=%+v", hrs.w.interact.captureID(), testSliderDragOf(hrs.w.states["rs"]))
			}
			rsModal.Close()
		})
		noErrors(t, h)
		noErrors(t, hrs)
	})
}

func TestInteractionStage1SameIDHotReplacement(t *testing.T) {
	// 1. Slider -> Tabs, Slider -> NumberField, RangeSlider -> Split with identical IDs.
	t.Run("Slider_to_Tabs_and_NumberField_and_RangeSlider_to_Split", func(t *testing.T) {
		mode := 0 // 0=Slider, 1=Tabs, 2=NumberField, 3=RangeSlider, 4=Split
		var slEnds []float32
		var rsEnds [][2]float32
		var numVal float64 = 42
		v := newView(func(cx *Cx) Element {
			switch mode {
			case 0:
				return Slider("ctrl", 20, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, val float32) { slEnds = append(slEnds, val) })
			case 1:
				return Tabs("ctrl", "a").Tab("a", "A").Tab("b", "B")
			case 2:
				return NumberField("ctrl", numVal).OnChange(func(_ *Cx, n float64) { numVal = n })
			case 3:
				return RangeSlider("ctrl", 20, 80, 0, 100).Step(10).Width(216).
					OnChangeEnd(func(_ *Cx, a, b float32) { rsEnds = append(rsEnds, [2]float32{a, b}) })
			default:
				return Split("ctrl", Pane("a", nil).Size(100), Pane("b", nil))
			}
		})
		h := headless(t, v)
		b := mustBounds(t, h, "ctrl")
		xFor := func(val float32) float32 { return b.X + sliderKnob/2 + val/100*200 }
		y := b.Y + b.Height/2

		// Slider -> Tabs preserves *tabsState in w.states["ctrl"].comp.
		h.PressAt(xFor(50), y)
		h.MoveAt(xFor(70), y)
		update(h, v, func() { mode = 1 })
		if !slices.Equal(slEnds, []float32{70}) {
			t.Fatalf("Slider -> Tabs ends = %v, want [70]", slEnds)
		}
		h.do(func() {
			if h.w.interact.captureID() != "" {
				t.Fatalf("Slider -> Tabs kept capture %q", h.w.interact.captureID())
			}
			if _, ok := h.w.states["ctrl"].comp.(*tabsState); !ok {
				t.Fatalf("Slider -> Tabs clobbered tabsState: %T", h.w.states["ctrl"].comp)
			}
		})

		// Reset to Slider -> NumberField.
		slEnds = nil
		update(h, v, func() { mode = 0 })
		b = mustBounds(t, h, "ctrl")
		y = b.Y + b.Height/2
		h.PressAt(xFor(30), y)
		h.MoveAt(xFor(60), y)
		update(h, v, func() { mode = 2 })
		if !slices.Equal(slEnds, []float32{60}) {
			t.Fatalf("Slider -> NumberField ends = %v, want [60]", slEnds)
		}
		h.do(func() {
			if testSliderDragOf(h.w.states["ctrl"]) != nil {
				t.Fatalf("Slider -> NumberField leaked sliderDragState")
			}
		})

		// RangeSlider -> Split preserves *splitState while retiring RangeSlider.
		update(h, v, func() { mode = 3 })
		b = mustBounds(t, h, "ctrl")
		y = b.Y + b.Height/2
		h.PressAt(xFor(20), y)
		h.MoveAt(xFor(30), y)
		update(h, v, func() { mode = 4 })
		if !slices.Equal(rsEnds, [][2]float32{{30, 80}}) {
			t.Fatalf("RangeSlider -> Split ends = %v, want [[30 80]]", rsEnds)
		}
		h.do(func() {
			if _, ok := h.w.states["ctrl"].comp.(*splitState); !ok {
				t.Fatalf("RangeSlider -> Split clobbered splitState: %T", h.w.states["ctrl"].comp)
			}
		})
		noErrors(t, h)
	})

	// 2. Editor completion list replacement retires pressed row capture without losing editor state.
	t.Run("Editor_completion_replacement_retires_row_capture", func(t *testing.T) {
		release := make(chan struct{})
		value := "init"
		h := headless(t, newView(func(*Cx) Element {
			return Div().Padding(10).Child(Editor("q", value).Width(300).
				OnChange(func(_ *Cx, s string) { value = s }).
				Complete(func(_ *Cx, r *CompletionRequest) {
					r.Show([]Completion{{Label: "first"}})
					r.Go(func(ctx context.Context) []Completion {
						select {
						case <-release:
							return []Completion{{Label: "second"}}
						case <-ctx.Done():
							return nil
						}
					})
				}))
		}))
		h.Focus("q")
		const row = "q/completions/0"
		p, err := h.center(row)
		must(t, err)
		var oldClick func(*Cx)
		h.do(func() {
			oldClick = h.w.presentedNode(row).onClick
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
			if h.w.interact.captureID() != row {
				t.Fatalf("capture = %q, want %q", h.w.interact.captureID(), row)
			}
		})
		close(release)
		h.Settle()
		if rows := rowsOf(h, "q"); !slices.Equal(rows, []string{"second"}) {
			t.Fatalf("completion rows = %v, want [second]", rows)
		}
		h.do(func() {
			if h.w.interact.captureID() != "" {
				t.Fatalf("replacement did not retire completion row capture: %q", h.w.interact.captureID())
			}
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
			oldClick(nil)
		})
		if value != "init" || h.Focused() != "q" {
			t.Fatalf("stale completion accepted or focus lost: value=%q focus=%q", value, h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("Slider_and_RangeSlider_disabled_or_replaced_OnChangeEnd_keeps_frozen_recipient", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			clearEnd bool
		}{
			{name: "DisabledWithReplacedCallback", clearEnd: false},
			{name: "DisabledWithClearedCallback", clearEnd: true},
		} {
			t.Run("Slider_"+tc.name, func(t *testing.T) {
				disabled := false
				val := float32(20)
				var oldEnds, newEnds []float32
				v := newView(func(cx *Cx) Element {
					s := Slider("s", val, 0, 100).Step(10).Width(216).Disabled(disabled).
						OnChange(func(_ *Cx, nv float32) { val = nv })
					if !disabled {
						s.OnChangeEnd(func(_ *Cx, nv float32) { oldEnds = append(oldEnds, nv) })
					} else if !tc.clearEnd {
						s.OnChangeEnd(func(_ *Cx, nv float32) { newEnds = append(newEnds, nv) })
					}
					return s
				})
				h := headless(t, v)
				b := mustBounds(t, h, "s")
				xFor := func(nv float32) float32 { return b.X + sliderKnob/2 + nv/100*200 }
				y := b.Y + b.Height/2
				h.PressAt(xFor(20), y)
				h.MoveAt(xFor(60), y)
				update(h, v, func() { disabled = true; val = 30 })
				h.ReleaseAt(xFor(90), y)
				if !slices.Equal(oldEnds, []float32{60}) || len(newEnds) != 0 {
					t.Fatalf("Slider rebuild delivered oldEnds=%v newEnds=%v, want old=[60] new=[]", oldEnds, newEnds)
				}
				noErrors(t, h)
			})

			t.Run("RangeSlider_"+tc.name, func(t *testing.T) {
				disabled := false
				start, end := float32(20), float32(80)
				var oldEnds, newEnds [][2]float32
				v := newView(func(cx *Cx) Element {
					rs := RangeSlider("rs", start, end, 0, 100).Step(10).Width(216).Disabled(disabled).
						OnChange(func(_ *Cx, a, b float32) { start, end = a, b })
					if !disabled {
						rs.OnChangeEnd(func(_ *Cx, a, b float32) { oldEnds = append(oldEnds, [2]float32{a, b}) })
					} else if !tc.clearEnd {
						rs.OnChangeEnd(func(_ *Cx, a, b float32) { newEnds = append(newEnds, [2]float32{a, b}) })
					}
					return rs
				})
				h := headless(t, v)
				b := mustBounds(t, h, "rs")
				xFor := func(nv float32) float32 { return b.X + sliderKnob/2 + nv/100*200 }
				y := b.Y + b.Height/2
				h.PressAt(xFor(20), y)
				h.MoveAt(xFor(40), y)
				update(h, v, func() { disabled = true; start, end = 10, 90 })
				h.ReleaseAt(xFor(70), y)
				if !slices.Equal(oldEnds, [][2]float32{{40, 80}}) || len(newEnds) != 0 {
					t.Fatalf("RangeSlider rebuild delivered oldEnds=%v newEnds=%v, want old=[[40 80]] new=[]", oldEnds, newEnds)
				}
				noErrors(t, h)
			})
		}
	})
}

func TestInteractionStage1ModalCascadeAndIMEFlushBaseline(t *testing.T) {
	// Verify flush-abort Hide preserves parent-child cascade hiding, modal clearing,
	// and IME preedit settlement with zero leaked capture.
	value := ""
	needHideOnFlush := false
	var h *Headless
	var child *Window
	v := newView(func(cx *Cx) Element {
		b := Div().ID("b").Focusable().Width(100).Height(32).
			FocusStyle(func(s *Style) { s.Height(40) }).
			OnSizeChange(func(cx *Cx, _ Size) {
				if needHideOnFlush {
					needHideOnFlush = false
					h.Window().Hide()
				}
			})
		return Div().ID("root").Column().Child(
			TextField("tf", value).Width(200).OnChange(func(_ *Cx, s string) { value = s }),
			b,
		)
	})
	h = headless(t, v)
	h.do(func() {
		child = h.app.OpenWindow(WindowOptions{
			Title:  "Child",
			Parent: h.Window(),
			Kind:   WindowKindUtility,
		}, emptyView())
	})
	h.Focus("root/tf")
	var preeditActive bool
	h.do(func() {
		h.w.preeditInput("测试", 6)
		preeditActive = h.w.composing
	})
	if !preeditActive {
		t.Fatal("expected composing=true before discrete click away")
	}
	bPt := mustBounds(t, h, "root/b").Center()
	h.do(func() {
		// PointerDown settles preedit and dirties focus layout (discreteInputPending).
		// PointerUp flushes that pending state and triggers Hide inside flushDiscreteInput.
		needHideOnFlush = true
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bPt.X, Y: bPt.Y, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: bPt.X, Y: bPt.Y, Clicks: 1})
	})
	if h.Window().Visible() {
		t.Fatal("parent window stayed visible after flush-abort Hide")
	}
	var childHidden, childCascade, composing bool
	var capID string
	h.do(func() {
		childHidden = child.rt.hidden
		childCascade = child.rt.hiddenByParent
		composing = h.w.composing
		capID = h.w.interact.captureID()
	})
	if !childHidden || !childCascade {
		t.Fatalf("child cascade hide lost under flush-abort Hide: hidden=%v hiddenByParent=%v",
			childHidden, childCascade)
	}
	if composing || capID != "" {
		t.Fatalf("IME/capture leaked after flush-abort Hide: composing=%v capture=%q", composing, capID)
	}
	h.do(func() {
		h.Window().Activate()
	})
	if !child.Visible() {
		t.Fatal("child window did not restore after parent Activate")
	}
	noErrors(t, h)
}

func TestInteractionStage1TrayClosePayloadReentrancy(t *testing.T) {
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("InFrameCloseDeliversSingleFrozenPayloadOnExit", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		armClose := false
		closedDuringFrame := false
		var dragEnds []DragEvent
		panelView := newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armClose && !closedDuringFrame {
					armClose = false
					closedDuringFrame = true
					tr.ClosePanel()
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			return Div().ID("root").Column().Child(
				Div().ID("dragger").Height(30).OnDrag(func(_ *Cx, e DragEvent) {
					if e.Phase == DragEnd {
						dragEnds = append(dragEnds, e)
					}
				}),
				list,
			)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		dn := rt.presentedNode("root/dragger")
		startPt := dn.bounds.Center()
		movePt := Point{startPt.X + 14, startPt.Y + 4}
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: startPt.X, Y: startPt.Y, Clicks: 1})
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: movePt.X, Y: movePt.Y})

		// Verify HidePanel fires BEFORE frozen DragEnd is delivered on produceFrame exit.
		hideSawZeroDragEnds := false
		fp.onHide = func() {
			hideSawZeroDragEnds = len(dragEnds) == 0
		}
		listNode := rt.presentedNode("root/list")
		armClose = true
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.X + 10, Y: listNode.bounds.Y + 10, DY: 60,
		})
		rt.produceFrame(true)

		if !closedDuringFrame || !hideSawZeroDragEnds {
			t.Fatalf("unexpected order: closedDuringFrame=%v hideSawZeroDragEnds=%v", closedDuringFrame, hideSawZeroDragEnds)
		}
		if len(dragEnds) != 1 || dragEnds[0].X != movePt.X || dragEnds[0].DX != 14 {
			t.Fatalf("in-frame frozen dragEnds = %+v, want 1 event at (%v, DX=14)", dragEnds, movePt)
		}
		if rt.pendingTrayClose || rt.pendingTrayCloseGen != 0 || !isZeroTrayClosePayload(rt.pendingTrayClosePayload) {
			t.Fatalf("pending tray close payload leaked after frame exit: pending=%v gen=%d payload=%+v",
				rt.pendingTrayClose, rt.pendingTrayCloseGen, rt.pendingTrayClosePayload)
		}
	})

	t.Run("InFrameReentrantOpenPanelTruncatesFrozenPayload", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		armClose := false
		reopened := false
		dragEndCount := 0
		panelView := newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armClose {
					armClose = false
					tr.ClosePanel()
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			return Div().ID("root").Column().Child(
				Div().ID("dragger").Height(30).OnDrag(func(_ *Cx, e DragEvent) {
					if e.Phase == DragEnd {
						dragEndCount++
					}
				}),
				list,
			)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon: trayIcon(),
			Panel: &TrayPanelOptions{
				Width: 300, Height: 240, Root: panelView,
				OnOpenChange: func(open bool) {
					if !open && !reopened && tr.panel.closeGen > 0 {
						// Re-open inside close OnOpenChange after HidePanel/closeGen advance.
						reopened = true
						tr.OpenPanel()
					}
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		dn := rt.presentedNode("root/dragger")
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dn.bounds.Center().X, Y: dn.bounds.Center().Y, Clicks: 1})
		listNode := rt.presentedNode("root/list")
		armClose = true
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.X + 10, Y: listNode.bounds.Y + 10, DY: 60,
		})
		rt.produceFrame(true)

		if !reopened || !tr.PanelOpen() || rt.hidden {
			t.Fatalf("reentrant OpenPanel failed: reopened=%v open=%v hidden=%v", reopened, tr.PanelOpen(), rt.hidden)
		}
		if rt.pendingTrayClose || rt.pendingTrayCloseGen != 0 || !isZeroTrayClosePayload(rt.pendingTrayClosePayload) {
			t.Fatalf("reopened tray panel retained stale pending payload: %+v", rt.pendingTrayClosePayload)
		}
		if dragEndCount != 0 {
			t.Fatalf("stale frozen DragEnd fired after reentrant reopen: count=%d", dragEndCount)
		}
	})

	t.Run("ProduceFramePanicClearsPendingTrayClosePayload", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		armPanic := false
		showPopup := false
		dragEndCount := 0
		dismissCount := 0
		panelView := newView(func(cx *Cx) Element {
			list := Div().ID("list").Column().OverflowYScroll().Height(80).OnScroll(func(cx *Cx, _ ScrollInfo) {
				if armPanic {
					armPanic = false
					tr.ClosePanel()
					panic("synthetic produceFrame panic")
				}
			})
			for i := range 10 {
				list.Child(Div().ID(fmt.Sprintf("r-%d", i)).Height(30).Shrink(0))
			}
			root := Div().ID("root").Column().Child(
				Div().ID("dragger").Height(30).OnDrag(func(_ *Cx, e DragEvent) {
					if e.Phase == DragEnd {
						dragEndCount++
					}
				}),
				list,
			)
			if showPopup {
				root.Child(Anchored(Div().ID("pop").Size(40)).Position(20, 120).OnDismiss(func(*Cx) {
					dismissCount++
				}))
			}
			return root
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)
		dn := rt.presentedNode("root/dragger")
		startPt := dn.bounds.Center()
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: startPt.X, Y: startPt.Y, Clicks: 1})
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: startPt.X + 12, Y: startPt.Y})
		showPopup = true
		rt.invalidate(panelView)
		rt.produceFrame(true)
		listNode := rt.presentedNode("root/list")
		armPanic = true
		(*platformHandler)(rt).Scroll(platform.ScrollEvent{
			X: listNode.bounds.X + 10, Y: listNode.bounds.Y + 10, DY: 60,
		})
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			rt.produceFrame(true)
		}()
		if recovered != "synthetic produceFrame panic" {
			t.Fatalf("recovered panic = %v, want synthetic produceFrame panic", recovered)
		}
		if dragEndCount != 0 || dismissCount != 0 {
			t.Fatalf("panic unwind executed callbacks: dragEndCount=%d dismissCount=%d", dragEndCount, dismissCount)
		}
		if rt.producingFrame || rt.pendingTrayClose || rt.pendingTrayCloseGen != 0 || !isZeroTrayClosePayload(rt.pendingTrayClosePayload) {
			t.Fatalf("panic unwind leaked frame/tray close state: producing=%v pending=%v gen=%d payload=%+v",
				rt.producingFrame, rt.pendingTrayClose, rt.pendingTrayCloseGen, rt.pendingTrayClosePayload)
		}
	})

	t.Run("InFrameCloseFreezesDnDLeaveRecipientAndOldFrameGeometry", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			nextMode string
		}{
			{name: "SameIDReplacedWithNewTargetB", nextMode: "B"},
			{name: "TargetDeletedAfterClose", nextMode: "deleted"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := &fakeTrayPanelPlatform{}
				app := newApp(p, fonts)
				var tr *Tray
				boxH := float32(60)
				mode := "A"
				armSizeClose := false
				var leavesA, leavesB []DropEvent

				panelView := newView(func(cx *Cx) Element {
					col := Div().ID("root").Column().Size(300).Child(
						Div().ID("sizer").Width(200).Height(boxH).OnSizeChange(func(cx *Cx, _ Size) {
							if armSizeClose {
								armSizeClose = false
								tr.ClosePanel()
								mode = tc.nextMode
								cx.Notify()
							}
						}),
						Div().ID("src").Width(100).Height(40).Draggable("payload"),
					)
					switch mode {
					case "A":
						col.Child(Div().ID("target").Width(180).Height(80).
							OnDragOver(func(_ *Cx, e DropEvent) {
								if e.Leave {
									leavesA = append(leavesA, e)
								}
							}).
							OnDrop(func(*Cx, DropEvent) {}))
					case "B":
						col.Child(Div().ID("target").Width(140).Height(110).
							OnDragOver(func(_ *Cx, e DropEvent) {
								if e.Leave {
									leavesB = append(leavesB, e)
								}
							}).
							OnDrop(func(*Cx, DropEvent) {}))
					}
					return col
				})
				tr, err := app.NewTray(TrayOptions{
					Icon:  trayIcon(),
					Panel: &TrayPanelOptions{Width: 300, Height: 260, Root: panelView},
				})
				if err != nil {
					t.Fatal(err)
				}
				defer tr.Close()
				tr.OpenPanel()
				rt := tr.panel.rt
				rt.produceFrame(true)

				srcPt := rt.presentedNode("root/src").bounds.Center()
				tBounds := rt.presentedNode("root/target").bounds
				overPt := Point{X: tBounds.X + 20, Y: tBounds.Y + 15}
				(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: srcPt.X, Y: srcPt.Y, Clicks: 1})
				(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: overPt.X, Y: overPt.Y})
				if rt.interact.dnd == nil || !rt.interact.dnd.active || rt.interact.dnd.over != "root/target" {
					t.Fatalf("drag did not settle over root/target: %+v", rt.interact.dnd)
				}

				boxH = 100
				armSizeClose = true
				rt.invalidate(panelView)
				rt.produceFrame(true)

				if len(leavesA) != 1 || len(leavesB) != 0 {
					t.Fatalf("frozen Leave mismatch: leavesA=%+v leavesB=%+v", leavesA, leavesB)
				}
				got := leavesA[0]
				if !got.Leave || !near(got.X, 20) || !near(got.Y, 15) || !near(got.Width, tBounds.Width) || !near(got.Height, tBounds.Height) {
					t.Fatalf("frozen Leave geometry = %+v, want X=20 Y=15 W=%v H=%v", got, tBounds.Width, tBounds.Height)
				}
			})
		}
	})

	t.Run("TrayPanelCloseHidePanelReentrantOpenPreservesTableUnlockRelayout", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		var leaveCount int
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(300).Height(240).
				OnPointerLeave(func(*Cx) { leaveCount++ }).
				Child(
					Table("t", Slice(tableRows(2), tableKey),
						TextCol("a", "A", tableKey).Width(100),
						TextCol("b", "B", tableKey).Width(100),
					).Grow(1),
				)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		resizePt := rt.presentedNode("root/t/header/a/resize").bounds.Center()
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: resizePt.X, Y: resizePt.Y})
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: resizePt.X, Y: resizePt.Y, Clicks: 1})
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: resizePt.X + 25, Y: resizePt.Y})
		rt.produceFrame(true)
		if w := rt.presentedNode("root/t/header/a").bounds.Width; !near(w, 125) {
			t.Fatalf("table resize preview width = %v, want 125", w)
		}
		if rt.needsFrame {
			t.Fatal("expected steady needsFrame=false after preview frame commit")
		}

		reqsBeforeClose := fp.requests
		reqsBeforeOpen := -1
		reopened := false
		fp.onHide = func() {
			reqsBeforeOpen = fp.requests
			if !reopened {
				reopened = true
				tr.OpenPanel()
			}
		}
		tr.ClosePanel()

		if !reopened || !tr.PanelOpen() || rt.hidden {
			t.Fatalf("HidePanel reentrant OpenPanel failed: reopened=%v open=%v hidden=%v", reopened, tr.PanelOpen(), rt.hidden)
		}
		if reqsBeforeOpen != reqsBeforeClose {
			t.Fatalf("RequestFrame fired before HidePanel while frozen: before=%d atHide=%d", reqsBeforeClose, reqsBeforeOpen)
		}
		if leaveCount != 0 {
			t.Fatalf("truncated close delivered old OnPointerLeave callbacks: count=%d", leaveCount)
		}
		if st := rt.states["root/t"]; st == nil || st.table == nil || st.table.drag != (tableResize{}) || rt.interact.captureID() != "" {
			t.Fatalf("table drag lock or capture survived close: st=%+v capture=%q", st, rt.interact.captureID())
		}
		if !rt.needsFrame {
			t.Fatal("reopened tray panel dropped relayout invalidation from unlocked table")
		}
		rt.produceFrame(true)
		if w := rt.presentedNode("root/t/header/a").bounds.Width; !near(w, 100) {
			t.Fatalf("reopened table column width = %v, want restored 100", w)
		}
	})

	t.Run("TrayHoverLeaveParentChildChildReopenSkipsParent", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		var parentLeaves, childLeaves int
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(300).Height(240).
				OnPointerLeave(func(*Cx) { parentLeaves++ }).
				Child(
					Div().ID("child").Width(160).Height(120).
						OnPointerLeave(func(*Cx) {
							childLeaves++
							if childLeaves == 1 {
								tr.OpenPanel()
							}
						}),
				)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		childPt := rt.presentedNode("root/child").bounds.Center()
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: childPt.X, Y: childPt.Y})
		tr.ClosePanel()

		if childLeaves != 1 || parentLeaves != 0 {
			t.Fatalf("expected child reopen to truncate parent OnPointerLeave: child=%d parent=%d", childLeaves, parentLeaves)
		}
		if !tr.PanelOpen() || rt.hidden {
			t.Fatalf("tray panel did not remain reopened: open=%v hidden=%v", tr.PanelOpen(), rt.hidden)
		}
	})

	t.Run("TrayHoverLeaveSameIDReplacedAcrossCloseClosesOldTargetOnly", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		var tr *Tray
		boxH := float32(60)
		mode := "A"
		armSizeClose := false
		var leavesA, leavesB int

		panelView := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Size(300).Child(
				Div().ID("sizer").Width(200).Height(boxH).OnSizeChange(func(cx *Cx, _ Size) {
					if armSizeClose {
						armSizeClose = false
						tr.ClosePanel()
						mode = "B"
						cx.Notify()
					}
				}),
			)
			if mode == "A" {
				col.Child(Div().ID("target").Width(160).Height(80).OnPointerLeave(func(*Cx) { leavesA++ }))
			} else {
				col.Child(Div().ID("target").Width(160).Height(80).OnPointerLeave(func(*Cx) { leavesB++ }))
			}
			return col
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 240, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		rt.produceFrame(true)

		tp := rt.presentedNode("root/target").bounds.Center()
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: tp.X, Y: tp.Y})

		boxH = 90
		armSizeClose = true
		rt.invalidate(panelView)
		rt.produceFrame(true)

		if leavesA != 1 || leavesB != 0 {
			t.Fatalf("frozen hover leave recipient mismatch: leavesA=%d leavesB=%d", leavesA, leavesB)
		}
	})

	t.Run("TrayHoverFullFrameInvalidatesDirtyOnceAcrossClose", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, fonts)
		panelView := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(300).Height(200).Child(
				Rich(Span("Read "), Span("guide").Link(func(*Cx) {})).ID("live"),
			)
		})
		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 300, Height: 200, Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		tr.OpenPanel()
		rt := tr.panel.rt
		fp := p.panels[0]
		rt.produceFrame(true)

		linkPt := rt.presentedNode("root/live/link0").bounds.Center()
		(*platformHandler)(rt).Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: linkPt.X, Y: linkPt.Y})
		rt.produceFrame(true)

		seqBeforeClose := rt.fullDirtySeq
		seqAtHide := ^uint64(0)
		fp.onHide = func() {
			seqAtHide = rt.fullDirtySeq
		}
		tr.ClosePanel()
		seqAfterClose := rt.fullDirtySeq

		if seqAtHide != seqBeforeClose+1 || seqAfterClose != seqAtHide {
			t.Fatalf("hoverFullFrame fullDirtySeq incremented more than once: before=%d atHide=%d after=%d",
				seqBeforeClose, seqAtHide, seqAfterClose)
		}
	})
}

type axHookCompositedWindow struct {
	*headlessCompositedWindow
	onAX func()
}

func (w *axHookCompositedWindow) PublishesAccessibility() bool { return true }
func (w *axHookCompositedWindow) SetAccessibility(n *platform.AXNode) {
	if w.onAX != nil {
		w.onAX()
	}
	w.headlessCompositedWindow.SetAccessibility(n)
}

func TestInteractionStage1HostDeliveryMatrix(t *testing.T) {
	t.Run("ModalBlockDeliversPointerUpBeforePointerLeave", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).Child(WebView("wv").Width(200).Height(140))
		})
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
		defer h.Close()

		p := mustBounds(t, h, "root/wv").Center()
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
			cw.resetForwarded()
			h.app.OpenWindow(WindowOptions{
				Title:  "Modal",
				Parent: h.Window(),
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
			}, emptyView()).Close()
		})
		if len(cw.pointers) != 2 ||
			cw.pointers[0].ev.Kind != platform.PointerUp || cw.pointers[0].ev.Button != platform.ButtonLeft ||
			cw.pointers[1].ev.Kind != platform.PointerLeave {
			t.Fatalf("modal block host order = %+v, want [PointerUp(Left), PointerLeave]", cw.pointers)
		}
		h.do(func() {
			if h.w.interact.hostHoverID() != "" || h.w.interact.hostMatchedCaptureID() != "" || h.w.interact.hasActiveHostCapture() {
				t.Fatalf("host session leaked after modal block: hover=%q matched=%q active=%v",
					h.w.interact.hostHoverID(), h.w.interact.hostMatchedCaptureID(), h.w.interact.hasActiveHostCapture())
			}
		})
		noErrors(t, h)
	})

	t.Run("SameIDConfigReplacementZeroForwarding", func(t *testing.T) {
		ephemeral := false
		v := newView(func(cx *Cx) Element {
			wv := WebView("wv").Width(200).Height(140)
			if ephemeral {
				wv.Ephemeral()
			}
			return Div().ID("root").Size(300).Child(wv)
		})
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
		defer h.Close()

		p := mustBounds(t, h, "root/wv").Center()
		var oldHost *hostState
		h.do(func() {
			oldHost = h.w.hosts["root/wv"]
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
		})
		update(h, v, func() { ephemeral = true })
		h.do(func() {
			newHost := h.w.hosts["root/wv"]
			if newHost == nil || newHost == oldHost {
				t.Fatalf("expected config change to allocate fresh hostState")
			}
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X + 10, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: p.X + 10, Y: p.Y})
			// Hover move after capture clearance can update hover, so release move/up must not target stale capture.
			for _, ev := range cw.pointers {
				if ev.ev.Kind == platform.PointerUp {
					t.Fatalf("stale PointerUp forwarded to replaced host instance: %+v", cw.pointers)
				}
			}
			if h.w.interact.hasActiveHostCapture() || h.w.interact.hostMatchedCaptureID() != "" {
				t.Fatalf("stale capture survived config replacement: matched=%q active=%v",
					h.w.interact.hostMatchedCaptureID(), h.w.interact.hasActiveHostCapture())
			}
		})
		noErrors(t, h)
	})

	t.Run("RightHostFlushAbortRetainsMinimalMatchUntilSilentUpOrActivate", func(t *testing.T) {
		hideOnFlush := false
		var h *Headless
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				WebView("wv").Width(200).Height(120).
					FocusStyle(func(s *Style) { s.Height(110) }),
				Div().ID("btn").Focusable().Width(100).Grow(1).OnSizeChange(func(cx *Cx, _ Size) {
					if hideOnFlush {
						hideOnFlush = false
						h.Window().Hide()
					}
				}),
			)
		})
		cw := newHeadlessCompositedWindow()
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
		defer h.Close()

		wp := mustBounds(t, h, "root/wv").Center()
		bp := mustBounds(t, h, "root/btn").Center()
		// 1. Right press focuses and captures WebView host (FocusStyle invalidates layout ->
		// discreteInputPending = true); Left PointerDown enters flushDiscreteInput -> Hide().
		var activeAfterHide, movePointerIn bool
		var matchedAfterHide string
		var movePointers, silentPointers []headlessHostPointer
		var moveHostHover string
		var moveHoverChain []string
		var matchedAfterUp string
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wp.X, Y: wp.Y})
			hideOnFlush = true
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: wp.X, Y: wp.Y, Clicks: 1})
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y, Clicks: 1})

			activeAfterHide = h.w.interact.hasActiveHostCapture()
			matchedAfterHide = h.w.interact.hostMatchedCaptureID()

			// PointerMove while hidden with retained Right host capture must neither recover hover nor forward HostPointer(Move).
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wp.X + 5, Y: wp.Y})
			movePointers = slices.Clone(cw.pointers)
			moveHostHover = h.w.interact.hostHoverID()
			moveHoverChain = slices.Clone(h.w.interact.hover.chain)
			movePointerIn = h.w.interact.pointerIn

			// Right PointerUp matches retained entry silently without forwarding to platform host.
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonRight, X: wp.X, Y: wp.Y})
			silentPointers = slices.Clone(cw.pointers)
			matchedAfterUp = h.w.interact.hostMatchedCaptureID()
		})
		if len(movePointers) != 0 || moveHostHover != "" || len(moveHoverChain) != 0 || movePointerIn {
			t.Fatalf("PointerMove during retained/hidden leaked hover/pointerIn/HostPointer: pointers=%+v hostHover=%q hoverChain=%v pointerIn=%v",
				movePointers, moveHostHover, moveHoverChain, movePointerIn)
		}
		if activeAfterHide {
			t.Fatal("flush-abort Hide did not clear active host capture")
		}
		if matchedAfterHide != "root/wv" {
			t.Fatalf("hostMatchedCaptureID = %q, want root/wv", matchedAfterHide)
		}
		if len(silentPointers) != 0 {
			t.Fatalf("silent flush-abort release forwarded events: %+v", silentPointers)
		}
		if matchedAfterUp != "" {
			t.Fatalf("hostMatchedCaptureID leaked after silent Right Up: %q", matchedAfterUp)
		}

		// 2. Activate clears retained host match even before Right PointerUp arrives.
		h.do(func() { h.Window().Activate() })
		h.Settle()
		h.do(func() { h.w.setFocus("", false) })
		h.Settle()
		wp = mustBounds(t, h, "root/wv").Center()
		bp = mustBounds(t, h, "root/btn").Center()
		var retainedBeforeActivate, matchedAfterActivate string
		var activeAfterActivate bool
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wp.X, Y: wp.Y})
			hideOnFlush = true
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: wp.X, Y: wp.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y, Clicks: 1})
			retainedBeforeActivate = h.w.interact.hostMatchedCaptureID()
			h.Window().Activate()
			matchedAfterActivate = h.w.interact.hostMatchedCaptureID()
			activeAfterActivate = h.w.interact.hasActiveHostCapture()
		})
		if retainedBeforeActivate != "root/wv" {
			t.Fatalf("expected retained host capture before Activate, got %q", retainedBeforeActivate)
		}
		if matchedAfterActivate != "" || activeAfterActivate {
			t.Fatalf("Activate did not clear retained host match: matched=%q active=%v",
				matchedAfterActivate, activeAfterActivate)
		}
		noErrors(t, h)
	})

	t.Run("SetAccessibilityReentrancyWebViewCloseGuardsStaleLeave", func(t *testing.T) {
		showWV := true
		baseCW := newHeadlessCompositedWindow()
		cw := &axHookCompositedWindow{headlessCompositedWindow: baseCW}
		var h *Headless
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Size(300)
			if showWV {
				root.Child(WebView("wv").KeepAlive().Width(200).Height(120))
			} else {
				root.Child(Text("gone"))
			}
			return root
		})
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: baseCW})
		defer h.Close()

		wp := mustBounds(t, h, "root/wv").Center()
		h.do(func() {
			h.w.plat = cw
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wp.X, Y: wp.Y})
			if h.w.interact.hostHoverID() != "root/wv" {
				t.Fatalf("expected host hover root/wv, got %q", h.w.interact.hostHoverID())
			}
		})
		closedInAX := false
		cw.onAX = func() {
			if !closedInAX && showWV == false {
				closedInAX = true
				(&Cx{w: h.w, view: v}).WebView("wv").Close()
			}
		}
		cw.resetForwarded()
		update(h, v, func() { showWV = false })
		if !closedInAX {
			t.Fatal("SetAccessibility hook did not trigger")
		}
		h.do(func() {
			for _, ev := range cw.pointers {
				if ev.id == "root/wv" {
					t.Fatalf("forwarded %+v to closed WebView host after SetAccessibility Close()", ev)
				}
			}
			if h.w.interact.hostHoverID() != "" || h.w.interact.hostMatchedCaptureID() != "" {
				t.Fatalf("closed host left interaction state: hover=%q matched=%q",
					h.w.interact.hostHoverID(), h.w.interact.hostMatchedCaptureID())
			}
		})
		noErrors(t, h)
	})

	t.Run("ModalAndTrayStage1ZeroPlatformQueriesAndModalIME", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).Child(WebView("wv").Width(200).Height(140))
		})
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
		defer h.Close()

		h.Focus("root/wv")
		p := mustBounds(t, h, "root/wv").Center()
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:      platform.WebViewEventTextInput,
			TextInput: platform.WebViewTextInput{Active: true, Caret: platform.Rect{X: 10, Y: 10, W: 2, H: 16}},
		})
		h.nextFrame()

		// Stage 1 internal retirement directly with composing + active textInput + host capture/hover:
		h.do(func() {
			h.w.preeditInput("测试", 3)
			h.w.syncTextInput(h.w.presented)
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})

			cw.supportQueries = 0
			cw.compositedQueries = 0
			plan := h.w.retireAllInternal(retireModalBlock)
			if cw.supportQueries != 0 || cw.compositedQueries != 0 {
				t.Fatalf("retireModalBlock queried platform: support=%d composited=%d", cw.supportQueries, cw.compositedQueries)
			}
			if plan.hostCompositionID != "root/wv" || plan.hostCompositionSt == nil || !plan.clearTextInput || plan.hostRelease.buttons != buttonLeftMask || plan.hostLeaveID != "root/wv" {
				t.Fatalf("retireModalBlock froze incomplete plan: %+v", plan)
			}

			// Same zero-query check for retireTrayFreeze.
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.preeditInput("托盘", 3)
			cw.supportQueries = 0
			cw.compositedQueries = 0
			trayPlan := h.w.retireAllInternal(retireTrayFreeze)
			if cw.supportQueries != 0 || cw.compositedQueries != 0 {
				t.Fatalf("retireTrayFreeze queried platform: support=%d composited=%d", cw.supportQueries, cw.compositedQueries)
			}
			if trayPlan.hostCompositionID != "root/wv" || trayPlan.hostCompositionSt == nil || !trayPlan.clearTextInput || trayPlan.hostLeaveID != "root/wv" {
				t.Fatalf("retireTrayFreeze froze incomplete plan: %+v", trayPlan)
			}
		})

		// End-to-end modal block: WebView composing + active TextInput must deliver HostIME(Preedit, "") and SetTextInput(nil).
		h.Focus("root/wv")
		var textInputsLenAtBlock int
		var lastTextInputAtBlock *platform.TextInput
		h.do(func() {
			h.w.preeditInput("实时", 3)
			cw.resetForwarded()
			cw.textInputs = nil
			modal := h.app.OpenWindow(WindowOptions{
				Title:  "RealModal",
				Parent: h.Window(),
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
			}, emptyView())
			textInputsLenAtBlock = len(cw.textInputs)
			lastTextInputAtBlock = cw.lastTextInput()
			modal.Close()
		})
		var gotIME bool
		for _, ev := range cw.imes {
			if ev.id == "root/wv" && ev.ev == (platform.HostIMEEvent{Kind: platform.HostIMEPreedit}) {
				gotIME = true
				break
			}
		}
		if !gotIME {
			t.Fatalf("modal block did not deliver HostIME(Preedit, empty) to composited host: %+v", cw.imes)
		}
		if textInputsLenAtBlock == 0 || lastTextInputAtBlock != nil {
			t.Fatalf("modal block did not immediately call SetTextInput(nil): len=%d last=%+v all=%+v",
				textInputsLenAtBlock, lastTextInputAtBlock, cw.textInputs)
		}
		noErrors(t, h)
	})

	t.Run("FocusWebPopupsSetAccessibilityCloseSuppressesHostIME", func(t *testing.T) {
		baseCW := newHeadlessCompositedWindow()
		cw := &axHookCompositedWindow{headlessCompositedWindow: baseCW}
		var h *Headless
		var closedInAX bool
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).Child(WebView("wv").Width(240).Height(160))
		})
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: baseCW})
		defer h.Close()

		h.Focus("root/wv")
		h.do(func() {
			h.w.plat = cw
			h.w.preeditInput("输入", 3)
			cw.resetForwarded()
		})
		cw.onAX = func() {
			if !closedInAX {
				closedInAX = true
				(&Cx{w: h.w, view: v}).WebView("wv").Close()
			}
		}
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:  platform.WebViewEventOptionMenu,
			ReqID: 77,
			OptionMenu: &platform.WebViewOptionMenu{
				Anchor: platform.Rect{X: 10, Y: 10, W: 80, H: 24},
				Items:  []platform.WebViewOptionItem{{Label: "One", Selected: true}, {Label: "Two"}},
			},
		})
		if !closedInAX {
			t.Fatal("SetAccessibility hook did not trigger during focusWebPopups commit")
		}
		h.do(func() {
			if len(cw.imes) != 0 {
				t.Fatalf("stale HostIME delivered to closed WebView after SetAccessibility Close(): %+v", cw.imes)
			}
		})
		noErrors(t, h)
	})

	t.Run("SinglePointerMultiButtonHostCaptureCrossReleaseModalBlockAndCrossHostGuard", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Size(320).Child(
				WebView("wv1").Width(150).Height(140),
				WebView("wv2").Width(150).Height(140),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, compositedHost: cw})
		defer h.Close()

		p1 := mustBounds(t, h, "root/wv1").Center()
		p2 := mustBounds(t, h, "root/wv2").Center()

		// 1. Cross-release on the same live WebView: Right Down -> Middle Down -> Right Up -> Middle Up.
		h.do(func() {
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p1.X, Y: p1.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: p1.X, Y: p1.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonMiddle, X: p1.X, Y: p1.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonRight, X: p1.X, Y: p1.Y})
			if !h.w.interact.hasActiveHostCapture() || h.w.interact.hostMatchedCaptureBtn() != platform.ButtonMiddle {
				t.Fatalf("expected Middle host capture retained after Right Up: active=%v btn=%v",
					h.w.interact.hasActiveHostCapture(), h.w.interact.hostMatchedCaptureBtn())
			}
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonMiddle, X: p1.X, Y: p1.Y})
			if h.w.interact.hasActiveHostCapture() || h.w.interact.hostMatchedCaptureID() != "" {
				t.Fatalf("host capture leaked after Middle Up: active=%v id=%q",
					h.w.interact.hasActiveHostCapture(), h.w.interact.hostMatchedCaptureID())
			}
			var gotKinds []string
			for _, ev := range cw.pointers {
				if ev.id == "root/wv1" && (ev.ev.Kind == platform.PointerDown || ev.ev.Kind == platform.PointerUp) {
					gotKinds = append(gotKinds, fmt.Sprintf("%d:%d", ev.ev.Kind, ev.ev.Button))
				}
			}
			wantKinds := []string{
				fmt.Sprintf("%d:%d", platform.PointerDown, platform.ButtonRight),
				fmt.Sprintf("%d:%d", platform.PointerDown, platform.ButtonMiddle),
				fmt.Sprintf("%d:%d", platform.PointerUp, platform.ButtonRight),
				fmt.Sprintf("%d:%d", platform.PointerUp, platform.ButtonMiddle),
			}
			if !slices.Equal(gotKinds, wantKinds) {
				t.Fatalf("cross-release host pointer sequence = %v, want %v", gotKinds, wantKinds)
			}
		})

		// 2. Right + Middle held while modal opens: both synthetic PointerUp precede PointerLeave.
		h.do(func() {
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p1.X, Y: p1.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: p1.X, Y: p1.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonMiddle, X: p1.X, Y: p1.Y, Clicks: 1})
			cw.resetForwarded()

			dlg := h.app.OpenWindow(WindowOptions{
				Title: "HostModalMultiButton",
				Kind:  WindowKindDialog,
				Modal: WindowModalityApplication,
			}, emptyView())
			dlg.Close()

			var seq []string
			for _, ev := range cw.pointers {
				if ev.id == "root/wv1" {
					seq = append(seq, fmt.Sprintf("%d:%d", ev.ev.Kind, ev.ev.Button))
				}
			}
			wantModal := []string{
				fmt.Sprintf("%d:%d", platform.PointerUp, platform.ButtonRight),
				fmt.Sprintf("%d:%d", platform.PointerUp, platform.ButtonMiddle),
				fmt.Sprintf("%d:%d", platform.PointerLeave, 0),
			}
			if !slices.Equal(seq, wantModal) {
				t.Fatalf("modal block host release sequence = %v, want %v", seq, wantModal)
			}
		})

		// 3. Cross-host guard: pressing Right over live wv2 while Left is held on live wv1 does not overwrite wv1.
		h.do(func() {
			cw.resetForwarded()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p1.X, Y: p1.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p1.X, Y: p1.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: p2.X, Y: p2.Y, Clicks: 1})
			for _, ev := range cw.pointers {
				if ev.id == "root/wv2" && ev.ev.Kind == platform.PointerDown {
					t.Fatalf("cross-host Right Down overwrote live capture on wv1: %+v", cw.pointers)
				}
			}
			if h.w.interact.hostMatchedCaptureID() != "root/wv1" || h.w.interact.hostMatchedCaptureBtn() != platform.ButtonLeft {
				t.Fatalf("wv1 capture corrupted after cross-host press: id=%q btn=%v",
					h.w.interact.hostMatchedCaptureID(), h.w.interact.hostMatchedCaptureBtn())
			}
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: p1.X, Y: p1.Y})
			if h.w.interact.hasActiveHostCapture() || h.w.interact.hostMatchedCaptureID() != "" {
				t.Fatalf("wv1 host capture remained after Left Up: id=%q", h.w.interact.hostMatchedCaptureID())
			}
		})
		noErrors(t, h)
	})
}

func TestInteractionStage1TeardownDnDAndOrder(t *testing.T) {
	t.Run("NormalCloseDeliversDnDLeaveOnce_AndAppTeardownRemainsSilent", func(t *testing.T) {
		base := headless(t, emptyView())

		// 1. Normal Window.Close() delivers Leave=true once for internal DnD.
		var internalLeaves int
		vInt := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Size(240).Child(
				Div().ID("src").Width(80).Height(80).Draggable("payload"),
				Div().ID("dst").Width(80).Height(80).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							internalLeaves++
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
			)
		})
		var winInt *Window
		base.do(func() {
			winInt = base.app.OpenWindow(WindowOptions{Title: "IntClose", Width: 240, Height: 240}, vInt)
			winInt.rt.produceFrame(true)
			src := winInt.rt.presentedNode("root/src").bounds.Center()
			dst := winInt.rt.presentedNode("root/dst").bounds.Center()
			winInt.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: src.X, Y: src.Y, Clicks: 1})
			winInt.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dst.X, Y: dst.Y})
			if winInt.rt.interact.dnd == nil || !winInt.rt.interact.dnd.active || winInt.rt.interact.dnd.over != "root/dst" {
				t.Fatalf("internal drag did not activate over dst: %+v", winInt.rt.interact.dnd)
			}
			winInt.Close()
		})
		if internalLeaves != 1 {
			t.Fatalf("Window.Close() internal DnD Leave count = %d, want 1", internalLeaves)
		}

		// 2. Normal Window.Close() delivers Leave=true once for external DnD.
		var externalLeaves int
		vExt := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("ext").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							externalLeaves++
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		})
		base.do(func() {
			winExt := base.app.OpenWindow(WindowOptions{Title: "ExtClose", Width: 240, Height: 240}, vExt)
			winExt.rt.produceFrame(true)
			ep := winExt.rt.presentedNode("root/ext").bounds.Center()
			winExt.rt.externalDragMove(ep, DataFormatFiles, DropCopy)
			if winExt.rt.interact.dnd == nil || !winExt.rt.interact.dnd.external || winExt.rt.interact.dnd.over != "root/ext" {
				t.Fatalf("external drag did not activate over ext: %+v", winExt.rt.interact.dnd)
			}
			winExt.Close()
		})
		if externalLeaves != 1 {
			t.Fatalf("Window.Close() external DnD Leave count = %d, want 1", externalLeaves)
		}

		// 3. Headless.Close() and App.shutdown() leftover fallback remain silent (0 Leave).
		var hlIntLeaves, hlExtLeaves int
		hlInt := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Row().Size(240).Child(
				Div().ID("src").Width(80).Height(80).Draggable("payload"),
				Div().ID("dst").Width(80).Height(80).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							hlIntLeaves++
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
			)
		}), HeadlessOptions{Width: 240, Height: 240})
		hlInt.StartDrag("root/src")
		hlInt.DragOver("root/dst")
		hlInt.Close()
		if hlIntLeaves != 0 {
			t.Fatalf("Headless.Close() emitted %d internal DnD Leaves, want 0", hlIntLeaves)
		}

		hlExt := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("ext").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							hlExtLeaves++
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}), HeadlessOptions{Width: 240, Height: 240})
		hlExt.do(func() {
			ep := hlExt.w.presentedNode("root/ext").bounds.Center()
			hlExt.w.externalDragMove(ep, DataFormatFiles, DropCopy)
		})
		hlExt.Close()
		if hlExtLeaves != 0 {
			t.Fatalf("Headless.Close() emitted %d external DnD Leaves, want 0", hlExtLeaves)
		}

		var shutdownLeaves int
		shutdownApp := newApp(nil, base.app.fonts)
		shutdownWin := shutdownApp.OpenWindow(WindowOptions{Title: "Leftover", Width: 240, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("ext").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							shutdownLeaves++
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		shutdownWin.rt.produceFrame(true)
		shutdownWin.rt.externalDragMove(shutdownWin.rt.presentedNode("root/ext").bounds.Center(), DataFormatFiles, DropCopy)
		shutdownApp.shutdown()
		if shutdownLeaves != 0 {
			t.Fatalf("App.shutdown() leftover fallback emitted %d DnD Leaves, want 0", shutdownLeaves)
		}

		// Sync-Closed pcTestPlatform windows with active internal or external DnD must also emit 0 Leaves on App.shutdown().
		var platIntLeaves, platExtLeaves int
		syncPlat := &pcTestPlatform{}
		syncApp := newApp(syncPlat, pcTestFonts(t))
		syncApp.SetQuitOnLastWindowClosed(false)
		wInt := syncApp.OpenWindow(WindowOptions{Title: "SyncInt", Width: 240, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Row().Size(240).Child(
				Div().ID("src").Width(80).Height(80).Draggable("payload"),
				Div().ID("dst").Width(80).Height(80).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							platIntLeaves++
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
			)
		}))
		wExt := syncApp.OpenWindow(WindowOptions{Title: "SyncExt", Width: 240, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("ext").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							platExtLeaves++
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		wInt.rt.produceFrame(true)
		wExt.rt.produceFrame(true)
		src := wInt.rt.presentedNode("root/src").bounds.Center()
		dst := wInt.rt.presentedNode("root/dst").bounds.Center()
		wInt.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: src.X, Y: src.Y, Clicks: 1})
		wInt.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dst.X, Y: dst.Y})
		wExt.rt.externalDragMove(wExt.rt.presentedNode("root/ext").bounds.Center(), DataFormatFiles, DropCopy)
		syncApp.shutdown()
		if platIntLeaves != 0 || platExtLeaves != 0 {
			t.Fatalf("sync-Closed App.shutdown() emitted DnD Leaves: int=%d ext=%d, want 0/0", platIntLeaves, platExtLeaves)
		}

		// Darwin/X11-ordered Close() (ExternalDragLeave -> Closed):
		// 1) App.shutdown emits 0 Leaves; 2) Ordinary Window.Close emits 1 Leave after controls unlock and before OnClosed.
		platOrderShutdownLeaves := 0
		platOrderCloseLeaves := 0
		var seqClose []string
		tableUnlockedInExtLeave := false
		extPlat := &pcTestPlatform{
			onBeforeWindowClose: func(pw *pcTestWindow) {
				if pw.handler != nil {
					pw.handler.(*platformHandler).ExternalDrag(pw, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
				}
			},
		}
		extShutdownApp := newApp(extPlat, pcTestFonts(t))
		extShutdownApp.SetQuitOnLastWindowClosed(false)
		wExtS := extShutdownApp.OpenWindow(WindowOptions{Title: "PlatOrderShutdown", Width: 240, Height: 240}, newView(func(*Cx) Element {
			return Div().ID("root").Size(240).Child(
				Div().ID("ext").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							platOrderShutdownLeaves++
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		wExtS.rt.produceFrame(true)
		wExtS.rt.externalDragMove(wExtS.rt.presentedNode("root/ext").bounds.Center(), DataFormatFiles, DropCopy)
		extShutdownApp.shutdown()
		if platOrderShutdownLeaves != 0 {
			t.Fatalf("ExternalDragLeave->Closed during App.shutdown emitted %d Leaves, want 0", platOrderShutdownLeaves)
		}

		extCloseApp := newApp(extPlat, pcTestFonts(t))
		extCloseApp.SetQuitOnLastWindowClosed(false)
		defer extCloseApp.shutdown()
		var wExtN *Window
		wExtN = extCloseApp.OpenWindow(WindowOptions{
			Title:    "PlatOrderNormalClose",
			Width:    300,
			Height:   240,
			OnClosed: func() { seqClose = append(seqClose, "onClosed") },
		}, newView(func(*Cx) Element {
			return Div().ID("root").Column().Size(300).Child(
				Table("t", Slice(tableRows(2), tableKey),
					TextCol("a", "A", tableKey).Width(100),
					TextCol("b", "B", tableKey).Width(100),
				).Height(90),
				Div().ID("ext").Width(200).Height(100).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							platOrderCloseLeaves++
							ts := wExtN.rt.states["root/t"].table
							tableUnlockedInExtLeave = ts != nil && ts.drag == (tableResize{}) && wExtN.rt.interact.captureID() == ""
							seqClose = append(seqClose, "extLeave")
							return DropNone
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
			)
		}))
		wExtN.rt.produceFrame(true)
		tResPt := wExtN.rt.presentedNode("root/t/header/a/resize").bounds.Center()
		extPt := wExtN.rt.presentedNode("root/ext").bounds.Center()
		wExtN.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: tResPt.X, Y: tResPt.Y, Clicks: 1})
		wExtN.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: tResPt.X + 12, Y: tResPt.Y})
		wExtN.rt.externalDragMove(extPt, DataFormatFiles, DropCopy)
		seqClose = nil
		wExtN.Close()
		wantSeq := []string{"extLeave", "onClosed"}
		if platOrderCloseLeaves != 1 || !tableUnlockedInExtLeave || !slices.Equal(seqClose, wantSeq) {
			t.Fatalf("ExternalDragLeave->Closed ordinary close: leaves=%d tableUnlocked=%v seq=%v, want 1/true/%v",
				platOrderCloseLeaves, tableUnlockedInExtLeave, seqClose, wantSeq)
		}
		noErrors(t, base)
	})

	t.Run("HideUnlocksSplitBeforeExternalDnDLeaveEvenOnPanic", func(t *testing.T) {
		var h *Headless
		splitUnlockedInLeave := false
		dndClearedInLeave := false
		captureClearedInLeave := false
		v := newView(func(cx *Cx) Element {
			return Split("sp",
				Pane("a", nil).Size(100).MinSize(40).MaxSize(180),
				Pane("b", Div().ID("drop").Size(120).
					OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
						if e.Leave {
							sp := testSplitStateOf(h.w.states["sp"])
							splitUnlockedInLeave = sp != nil && sp.drag == (splitAdjustment{})
							dndClearedInLeave = h.w.interact.dnd == nil
							captureClearedInLeave = h.w.interact.captureID() == ""
							panic("external leave panic")
						}
						return DropCopy
					}).
					OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
				),
			)
		})
		h = headless(t, v)
		divPt := mustBounds(t, h, "sp/a-divider").Center()
		dropPt := mustBounds(t, h, "sp/b/drop").Center()
		var recovered any
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: divPt.X, Y: divPt.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: divPt.X + 8, Y: divPt.Y})
			h.w.externalDragMove(dropPt, DataFormatFiles, DropCopy)

			func() {
				defer func() { recovered = recover() }()
				h.Window().Hide()
			}()
		})
		if recovered != "external leave panic" {
			t.Fatalf("recovered panic = %v, want external leave panic", recovered)
		}
		if !splitUnlockedInLeave || !dndClearedInLeave || !captureClearedInLeave {
			t.Fatalf("Stage 1 was not retired before external Leave: split=%v dnd=%v capture=%v",
				splitUnlockedInLeave, dndClearedInLeave, captureClearedInLeave)
		}
		h.do(func() {
			sp := testSplitStateOf(h.w.states["sp"])
			if sp == nil || sp.drag != (splitAdjustment{}) || h.w.interact.dnd != nil || h.w.interact.captureID() != "" {
				t.Fatalf("leaked state after panic recover: sp=%+v dnd=%+v capture=%q",
					sp, h.w.interact.dnd, h.w.interact.captureID())
			}
		})
		noErrors(t, h)
	})

	t.Run("OrdinaryHideDeliversInternalDnDLeaveBeforeCloseAndActivate", func(t *testing.T) {
		base := headless(t, emptyView())

		// 1. Internal DnD -> ordinary Hide() -> Close() delivers Leave once with 0 drops.
		var leavesClose, dropsClose int
		v1 := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Size(240).Child(
				Div().ID("src").Width(80).Height(80).Draggable("payload"),
				Div().ID("dst").Width(80).Height(80).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							leavesClose++
						}
					}).
					OnDrop(func(*Cx, DropEvent) { dropsClose++ }),
			)
		})
		base.do(func() {
			w := base.app.OpenWindow(WindowOptions{Title: "HideThenClose", Width: 240, Height: 240}, v1)
			w.rt.produceFrame(true)
			src := w.rt.presentedNode("root/src").bounds.Center()
			dst := w.rt.presentedNode("root/dst").bounds.Center()
			w.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: src.X, Y: src.Y, Clicks: 1})
			w.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dst.X, Y: dst.Y})
			if w.rt.interact.dnd == nil || w.rt.interact.dnd.over != "root/dst" {
				t.Fatalf("drag did not hover root/dst: %+v", w.rt.interact.dnd)
			}
			w.Hide()
			if leavesClose != 1 || dropsClose != 0 || w.rt.interact.dnd != nil || w.rt.states["root/dst"].dragOver {
				t.Fatalf("ordinary Hide() after internal drag: leaves=%d drops=%d dnd=%+v dragOver=%v",
					leavesClose, dropsClose, w.rt.interact.dnd, w.rt.states["root/dst"].dragOver)
			}
			w.Close()
		})
		if leavesClose != 1 || dropsClose != 0 {
			t.Fatalf("Hide()+Close() total internal DnD Leave=%d Drop=%d, want 1/0", leavesClose, dropsClose)
		}

		// 2. Internal DnD -> ordinary Hide() -> Activate() clears drop indicator cleanly.
		var leavesShow int
		v2 := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Size(240).Child(
				Div().ID("src").Width(80).Height(80).Draggable("payload"),
				Div().ID("dst").Width(80).Height(80).
					DragOverStyle(func(s *Style) { s.Background(RGB(0xff0000)) }).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							leavesShow++
						}
					}).
					OnDrop(func(*Cx, DropEvent) {}),
			)
		})
		base.do(func() {
			w := base.app.OpenWindow(WindowOptions{Title: "HideThenActivate", Width: 240, Height: 240}, v2)
			defer w.Close()
			w.rt.produceFrame(true)
			src := w.rt.presentedNode("root/src").bounds.Center()
			dst := w.rt.presentedNode("root/dst").bounds.Center()
			w.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: src.X, Y: src.Y, Clicks: 1})
			w.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dst.X, Y: dst.Y})
			w.Hide()
			if leavesShow != 1 || w.rt.states["root/dst"].dragOver {
				t.Fatalf("Hide() did not clear dragOver indicator: leaves=%d dragOver=%v",
					leavesShow, w.rt.states["root/dst"].dragOver)
			}
			w.Activate()
			w.rt.produceFrame(true)
			if leavesShow != 1 || w.rt.states["root/dst"].dragOver || w.rt.presentedNode("root/dst").style.bg == RGB(0xff0000) {
				t.Fatalf("Activate() left stale drop indicator: leaves=%d dragOver=%v bg=%v",
					leavesShow, w.rt.states["root/dst"].dragOver, w.rt.presentedNode("root/dst").style.bg)
			}
		})
		noErrors(t, base)
	})
}

type hideCountingWindow struct {
	*scriptedWindow
	hides *atomic.Int32
}

func (w *hideCountingWindow) Hide() {
	w.hides.Add(1)
	w.scriptedWindow.Hide()
}

type hideCountingPlatform struct {
	*scriptedPlatform
	hides atomic.Int32
}

func (p *hideCountingPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	win, err := p.scriptedPlatform.NewWindow(opts, h)
	if err != nil {
		return nil, err
	}
	return &hideCountingWindow{scriptedWindow: win.(*scriptedWindow), hides: &p.hides}, nil
}

func TestInteractionStage1PointerCancelAndDnDTakeoverOrder(t *testing.T) {
	t.Run("PointerCancelRequestFrameModalNoDragEnd", func(t *testing.T) {
		reqFired := false
		armModalOnReq := false
		dragEndCount := 0
		var app *App
		plat := &pcTestPlatform{
			onRequestFrame: func() {
				if armModalOnReq {
					armModalOnReq = false
					reqFired = true
					app.OpenWindow(WindowOptions{
						Title: "AppModal",
						Kind:  WindowKindDialog,
						Modal: WindowModalityApplication,
					}, emptyView()).Close()
				}
			},
		}
		app = newApp(plat, pcTestFonts(t))
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("dragger").Size(100).
					ActiveStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragEnd {
							dragEndCount++
						}
					}),
			)
		}))
		win.rt.produceFrame(true)

		dp := win.rt.presentedNode("root/dragger").bounds.Center()
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X, Y: dp.Y})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dp.X, Y: dp.Y, Clicks: 1})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X + 12, Y: dp.Y})
		win.rt.produceFrame(true)

		armModalOnReq = true
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})

		if !reqFired {
			t.Fatal("expected markPaintState on PointerCancel to fire RequestFrame")
		}
		if dragEndCount != 0 {
			t.Fatalf("PointerCancel with reentrant modal RequestFrame delivered DragEnd=%d, want 0", dragEndCount)
		}
		if win.rt.interact.captureID() != "" || win.rt.states["root/dragger"].pressed {
			t.Fatalf("PointerCancel left stale capture=%q pressed=%v",
				win.rt.interact.captureID(), win.rt.states["root/dragger"].pressed)
		}
	})

	t.Run("DnDThresholdTakeoverRequestFrameHideClearsDragging", func(t *testing.T) {
		reqHideFired := false
		armHideOnReq := false
		var win *Window
		plat := &pcTestPlatform{
			onRequestFrame: func() {
				if armHideOnReq {
					armHideOnReq = false
					reqHideFired = true
					win.Hide()
				}
			},
		}
		app := newApp(plat, pcTestFonts(t))
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()

		win = app.OpenWindow(WindowOptions{Width: 260, Height: 120}, newView(func(*Cx) Element {
			return Div().ID("root").Row().Width(260).Height(120).Child(
				Div().ID("src").Width(80).Height(40).
					Draggable("item").
					DraggingStyle(func(s *Style) { s.Opacity(0.4) }).
					Child(Div().ID("btn").Width(60).Height(32).
						ActiveStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
						OnClick(func(*Cx) {})),
				Div().ID("dst").Width(80).Height(40).
					DragOverStyle(func(s *Style) { s.Background(RGB(0xff0000)) }).
					OnDrop(func(*Cx, DropEvent) {}),
			)
		}))
		win.rt.produceFrame(true)

		btnPt := win.rt.presentedNode("root/src/btn").bounds.Center()
		dstPt := win.rt.presentedNode("root/dst").bounds.Center()
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: btnPt.X, Y: btnPt.Y})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
		win.rt.produceFrame(true)

		armHideOnReq = true
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dstPt.X, Y: dstPt.Y})

		if !reqHideFired || !win.rt.hidden {
			t.Fatalf("DnD takeover RequestFrame did not trigger Hide: req=%v hidden=%v", reqHideFired, win.rt.hidden)
		}
		if win.rt.interact.dnd != nil || win.rt.interact.captureID() != "" {
			t.Fatalf("DnD or capture survived takeover Hide: dnd=%+v capture=%q", win.rt.interact.dnd, win.rt.interact.captureID())
		}
		if st := win.rt.states["root/src"]; st != nil && st.dragging {
			t.Fatal("source element remained dragging=true after RequestFrame Hide")
		}
		if dstSt := win.rt.states["root/dst"]; dstSt != nil && dstSt.dragOver {
			t.Fatal("target element marked dragOver=true after RequestFrame Hide")
		}
	})

	t.Run("HideOnPointerLeaveReentrantActivatePreservesSurfaceRetry", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := &hideCountingPlatform{scriptedPlatform: newScriptedPlatform()}
		var createCalls atomic.Int32
		recoveredCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				n := createCalls.Add(1)
				if n == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("transient surface loss"))
						},
					}, nil
				}
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case recoveredCh <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		now := time.Unix(9000, 0)
		leaves := 0
		var stayedVisible, retryKept, zeroPlatHide bool
		err := runWithPlatform(AppOptions{}, plat, pcTestFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.clock = &now
			w := app.OpenWindow(WindowOptions{Title: "LeaveActivate", Width: 200, Height: 120}, newView(func(*Cx) Element {
				return Div().ID("pad").Size(120).OnPointerLeave(func(cx *Cx) {
					leaves++
					cx.Window().Activate()
				})
			}))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					ready := make(chan bool, 1)
					app.Post(func() {
						ready <- w.rt != nil && w.rt.surfaceState == surfaceRecovering && w.rt.presented != nil
					})
					if <-ready {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				done := make(chan struct{})
				app.Post(func() {
					plat.windows[0].h.Pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 20, Y: 20})
					hidesBefore := plat.hides.Load()
					w.Hide()
					stayedVisible = w.Visible() && !w.rt.hidden
					retryKept = w.rt.cancelSurfaceRetry != nil
					zeroPlatHide = plat.hides.Load() == hidesBefore
					now = now.Add(500 * time.Millisecond)
					app.runTimers()
					close(done)
				})
				<-done
				select {
				case <-recoveredCh:
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if leaves != 1 || !stayedVisible || !retryKept || !zeroPlatHide {
			t.Fatalf("OnPointerLeave Activate() interrupted: leaves=%d visible=%v retryKept=%v zeroPlatHide=%v creates=%d",
				leaves, stayedVisible, retryKept, zeroPlatHide, createCalls.Load())
		}
		if createCalls.Load() < 2 {
			t.Fatalf("surface did not recover after retry timer advance: createCalls=%d", createCalls.Load())
		}
	})

	t.Run("ExternalDragMoveHideTooltipReentrantHideAndCloseZeroPanic", func(t *testing.T) {
		for _, closeWin := range []bool{false, true} {
			name := "Hide"
			if closeWin {
				name = "Close"
			}
			t.Run(name, func(t *testing.T) {
				reqFired := false
				armReq := false
				extLeaves := 0
				var win *Window
				plat := &pcTestPlatform{
					onRequestFrame: func() {
						if armReq {
							armReq = false
							reqFired = true
							if closeWin {
								win.Close()
							} else {
								win.Hide()
							}
						}
					},
				}
				now := time.Unix(9000, 0)
				app := newApp(plat, pcTestFonts(t))
				app.clock = &now
				app.SetQuitOnLastWindowClosed(false)
				defer app.shutdown()

				win = app.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
					return Div().ID("root").Size(240).Child(
						Div().ID("ext").Size(120).Tooltip("Hint").
							OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
								if e.Leave {
									extLeaves++
									return DropNone
								}
								return DropCopy
							}).
							OnExternalDrop(DataFormatFiles, func(*Cx, ExternalDropEvent) bool { return true }),
					)
				}))
				win.rt.produceFrame(true)

				ep := win.rt.presentedNode("root/ext").bounds.Center()
				win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: ep.X, Y: ep.Y})
				now = now.Add(tooltipDelay)
				app.runTimers()
				for range 4 {
					win.rt.produceFrame(true)
					if !win.rt.needsFrame {
						break
					}
					now = now.Add(time.Second)
				}
				if win.rt.tooltip == "" || win.rt.needsFrame {
					t.Fatalf("tooltip setup failed: tooltip=%q needsFrame=%v", win.rt.tooltip, win.rt.needsFrame)
				}

				armReq = true
				op := win.rt.externalDragMove(ep, DataFormatFiles, DropCopy)
				if !reqFired {
					t.Fatal("hideTooltip RequestFrame did not fire")
				}
				if op != DropNone || win.rt.interact.dnd != nil || extLeaves != 0 {
					t.Fatalf("externalDragMove after %s: op=%v dnd=%+v leaves=%d", name, op, win.rt.interact.dnd, extLeaves)
				}
			})
		}
	})

	t.Run("PlatformPointerCancelWithVisualStaleZeroDragEnd", func(t *testing.T) {
		reqFired := false
		armModalOnReq := false
		dragEndCount := 0
		var app *App
		plat := &pcTestPlatform{
			onRequestFrame: func() {
				if armModalOnReq {
					armModalOnReq = false
					reqFired = true
					app.OpenWindow(WindowOptions{
						Title: "VisualStaleModal",
						Kind:  WindowKindDialog,
						Modal: WindowModalityApplication,
					}, emptyView()).Close()
				}
			},
		}
		app = newApp(plat, pcTestFonts(t))
		app.SetQuitOnLastWindowClosed(false)
		defer app.shutdown()

		win := app.OpenWindow(WindowOptions{Width: 240, Height: 160}, newView(func(*Cx) Element {
			return Div().ID("root").Width(240).Height(160).Child(
				Div().ID("dragger").Size(100).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragEnd {
							dragEndCount++
						}
					}),
			)
		}))
		win.rt.produceFrame(true)

		dp := win.rt.presentedNode("root/dragger").bounds.Center()
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X, Y: dp.Y})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dp.X, Y: dp.Y, Clicks: 1})
		win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X + 12, Y: dp.Y})
		win.rt.produceFrame(true)

		win.rt.visualStale = true
		win.rt.ownFrameAsked = false
		win.rt.needsFrame = false
		win.rt.platHidden = false
		armModalOnReq = true
		(*platformHandler)(win.rt).Pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})

		if !reqFired {
			t.Fatal("expected wakeVisual on visualStale PointerCancel to fire RequestFrame")
		}
		if dragEndCount != 0 {
			t.Fatalf("platform PointerCancel delivered DragEnd=%d, want 0", dragEndCount)
		}
		if win.rt.interact.captureID() != "" {
			t.Fatalf("platform PointerCancel left capture=%q", win.rt.interact.captureID())
		}
	})

	t.Run("PointerDownFocusChangeOrCapturePressHidePreventsControlLocks", func(t *testing.T) {
		t.Run("NumberFieldOnChangeHideStopsTableAndSliderCapture", func(t *testing.T) {
			app := newApp(&pcTestPlatform{}, pcTestFonts(t))
			app.SetQuitOnLastWindowClosed(false)
			defer app.shutdown()

			var win *Window
			slVal := float32(20.0)
			slChanges := 0
			nfVal := 10.0
			nfChanges := 0
			win = app.OpenWindow(WindowOptions{Width: 320, Height: 260}, newView(func(*Cx) Element {
				return Div().ID("root").Column().Size(320).Gap(8).Child(
					NumberField("nf", nfVal).Step(1).OnChange(func(_ *Cx, v float64) {
						nfChanges++
						nfVal = v
						win.Hide()
					}),
					Table("t", Slice(tableRows(2), tableKey),
						TextCol("a", "A", tableKey).Width(100),
						TextCol("b", "B", tableKey).Width(100),
					).Height(90),
					Slider("sl", slVal, 0, 100).Width(200).OnChange(func(_ *Cx, v float32) {
						slChanges++
						slVal = v
					}),
				)
			}))
			win.rt.produceFrame(true)

			// 1. Focus NumberField with uncommitted edit -> click Table resize handle.
			win.rt.setFocus("root/nf", false)
			win.rt.produceFrame(true)
			for range 4 {
				win.rt.key(platform.KeyEvent{Down: true, Key: "backspace"})
			}
			win.rt.textInput("42")
			resizePt := win.rt.presentedNode("root/t/header/a/resize").bounds.Center()
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: resizePt.X, Y: resizePt.Y, Clicks: 1})
			if nfChanges != 1 || !win.rt.hidden || win.rt.interact.captureID() != "" {
				t.Fatalf("Table resize click after focus-loss Hide: nfChanges=%d hidden=%v capture=%q",
					nfChanges, win.rt.hidden, win.rt.interact.captureID())
			}
			win.Activate()
			win.rt.produceFrame(true)
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: resizePt.X + 40, Y: resizePt.Y})
			if w := win.rt.presentedNode("root/t/header/a").bounds.Width; !near(w, 100) {
				t.Fatalf("table column resized after focus-loss Hide + Activate: width=%v, want 100", w)
			}

			// 2. Focus NumberField again -> edit -> click Slider.
			win.rt.setFocus("root/nf", false)
			win.rt.produceFrame(true)
			for range 4 {
				win.rt.key(platform.KeyEvent{Down: true, Key: "backspace"})
			}
			win.rt.textInput("77")
			slPt := win.rt.presentedNode("root/sl").bounds.Center()
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: slPt.X, Y: slPt.Y, Clicks: 1})
			if nfChanges != 2 || slChanges != 0 || !win.rt.hidden || win.rt.interact.captureID() != "" {
				t.Fatalf("Slider click after focus-loss Hide: nfChanges=%d slChanges=%d hidden=%v capture=%q",
					nfChanges, slChanges, win.rt.hidden, win.rt.interact.captureID())
			}
			win.Activate()
			win.rt.produceFrame(true)
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: slPt.X + 50, Y: slPt.Y})
			if slChanges != 0 || !near(float32(slVal), 20) {
				t.Fatalf("slider moved after focus-loss Hide + Activate: changes=%d val=%v", slChanges, slVal)
			}
		})

		t.Run("CapturePressRequestFrameHideSuppressesDragStart", func(t *testing.T) {
			reqFired := false
			armHide := false
			dragStarts, dragEnds := 0, 0
			var win *Window
			plat := &pcTestPlatform{
				onRequestFrame: func() {
					if armHide {
						armHide = false
						reqFired = true
						win.Hide()
					}
				},
			}
			app := newApp(plat, pcTestFonts(t))
			app.SetQuitOnLastWindowClosed(false)
			defer app.shutdown()

			win = app.OpenWindow(WindowOptions{Width: 220, Height: 140}, newView(func(*Cx) Element {
				return Div().ID("root").Size(220).Child(
					Div().ID("dragger").Size(100).
						ActiveStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
						OnDrag(func(_ *Cx, e DragEvent) {
							if e.Phase == DragStart {
								dragStarts++
							} else if e.Phase == DragEnd {
								dragEnds++
							}
						}),
				)
			}))
			win.rt.produceFrame(true)

			dp := win.rt.presentedNode("root/dragger").bounds.Center()
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp.X, Y: dp.Y})
			win.rt.produceFrame(true)
			armHide = true
			win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dp.X, Y: dp.Y, Clicks: 1})

			if !reqFired || !win.rt.hidden {
				t.Fatalf("expected capturePress markPaintState RequestFrame Hide: req=%v hidden=%v", reqFired, win.rt.hidden)
			}
			if dragStarts != 0 || dragEnds != 0 || win.rt.interact.captureID() != "" || win.rt.states["root/dragger"].pressed {
				t.Fatalf("capturePress Hide leaked drag or capture: starts=%d ends=%d capture=%q pressed=%v",
					dragStarts, dragEnds, win.rt.interact.captureID(), win.rt.states["root/dragger"].pressed)
			}
		})

		t.Run("DragStartObligationBeforeDragEndAndModalReentrancy", func(t *testing.T) {
			// 1. Modal during capturePress markPaintState before DragStart -> 0 callbacks.
			armModal := false
			var phases1 []DragPhase
			var app1 *App
			plat1 := &pcTestPlatform{
				onRequestFrame: func() {
					if armModal {
						armModal = false
						app1.OpenWindow(WindowOptions{
							Title: "PreStartModal",
							Kind:  WindowKindDialog,
							Modal: WindowModalityApplication,
						}, emptyView()).Close()
					}
				},
			}
			app1 = newApp(plat1, pcTestFonts(t))
			app1.SetQuitOnLastWindowClosed(false)
			defer app1.shutdown()
			win1 := app1.OpenWindow(WindowOptions{Width: 220, Height: 140}, newView(func(*Cx) Element {
				return Div().ID("root").Size(220).Child(
					Div().ID("dragger").Size(100).
						ActiveStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
						OnDrag(func(_ *Cx, e DragEvent) { phases1 = append(phases1, e.Phase) }),
				)
			}))
			win1.rt.produceFrame(true)
			dp1 := win1.rt.presentedNode("root/dragger").bounds.Center()
			win1.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: dp1.X, Y: dp1.Y})
			win1.rt.produceFrame(true)
			armModal = true
			win1.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: dp1.X, Y: dp1.Y, Clicks: 1})
			if len(phases1) != 0 || win1.rt.interact.captureID() != "" {
				t.Fatalf("modal before DragStart delivered orphan callbacks or kept capture: phases=%v capture=%q",
					phases1, win1.rt.interact.captureID())
			}

			// 2. Modal opened inside DragStart callback -> strictly [DragStart, DragEnd].
			var phases2 []DragPhase
			h2 := headless(t, newView(func(*Cx) Element {
				return Div().ID("root").Size(220).Child(
					Div().ID("dragger").Size(100).OnDrag(func(cx *Cx, e DragEvent) {
						phases2 = append(phases2, e.Phase)
						if e.Phase == DragStart {
							cx.App().OpenWindow(WindowOptions{
								Title:  "InStartModal",
								Parent: cx.Window(),
								Kind:   WindowKindDialog,
								Modal:  WindowModalityWindow,
							}, emptyView()).Close()
						}
					}),
				)
			}))
			defer h2.Close()
			dp2 := mustBounds(t, h2, "root/dragger").Center()
			h2.PressAt(dp2.X, dp2.Y)
			if !slices.Equal(phases2, []DragPhase{DragStart, DragEnd}) {
				t.Fatalf("modal inside DragStart phases = %v, want [DragStart DragEnd]", phases2)
			}

			// 3. Click target gains OnDrag between PointerDown and PointerUp -> 0 DragEnd on Up.
			withDrag := false
			var phases3 []DragPhase
			v3 := newView(func(*Cx) Element {
				d := Div().ID("btn").Size(100).OnClick(func(*Cx) {})
				if withDrag {
					d.OnDrag(func(_ *Cx, e DragEvent) { phases3 = append(phases3, e.Phase) })
				}
				return Div().ID("root").Size(220).Child(d)
			})
			h3 := headless(t, v3)
			defer h3.Close()
			bp3 := mustBounds(t, h3, "root/btn").Center()
			h3.PressAt(bp3.X, bp3.Y)
			update(h3, v3, func() { withDrag = true })
			h3.ReleaseAt(bp3.X, bp3.Y)
			if len(phases3) != 0 {
				t.Fatalf("gaining OnDrag mid-press emitted DragEnd without DragStart: %v", phases3)
			}
		})

		t.Run("HoverSwitchAndPointerLeaveRequestFrameHideDeliverSingleLeaveZeroHoverResurrection", func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				leaveToWin bool
			}{
				{name: "SwitchAtoB", leaveToWin: false},
				{name: "DirectPointerLeave", leaveToWin: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					armHide := false
					leavesA, leavesB, movesB := 0, 0, 0
					var win *Window
					plat := &pcTestPlatform{
						onRequestFrame: func() {
							if armHide {
								armHide = false
								win.Hide()
							}
						},
					}
					app := newApp(plat, pcTestFonts(t))
					app.SetQuitOnLastWindowClosed(false)
					defer app.shutdown()

					win = app.OpenWindow(WindowOptions{Width: 260, Height: 140}, newView(func(*Cx) Element {
						return Div().ID("root").Row().Size(260).Child(
							Div().ID("a").Width(100).Height(80).
								HoverStyle(func(s *Style) { s.Background(RGB(0x223344)) }).
								OnPointerLeave(func(*Cx) { leavesA++ }),
							Div().ID("b").Width(100).Height(80).
								HoverStyle(func(s *Style) { s.Background(RGB(0x556677)) }).
								OnPointerMove(func(*Cx, PointerEvent) { movesB++ }).
								OnPointerLeave(func(*Cx) { leavesB++ }),
						)
					}))
					win.rt.produceFrame(true)

					ap := win.rt.presentedNode("root/a").bounds.Center()
					bp := win.rt.presentedNode("root/b").bounds.Center()
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: ap.X, Y: ap.Y})
					win.rt.produceFrame(true)

					armHide = true
					if tc.leaveToWin {
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerLeave})
					} else {
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bp.X, Y: bp.Y})
					}

					if !win.rt.hidden || leavesA != 1 || movesB != 0 || len(win.rt.interact.hover.chain) != 0 {
						t.Fatalf("reentrant hover %s failed: hidden=%v leavesA=%d movesB=%d chain=%v",
							tc.name, win.rt.hidden, leavesA, movesB, win.rt.interact.hover.chain)
					}
					if stA := win.rt.states["root/a"]; stA != nil && stA.hovered {
						t.Fatal("element a remained hovered=true after reentrant Hide")
					}
					if stB := win.rt.states["root/b"]; stB != nil && stB.hovered {
						t.Fatal("element b resurrected hovered=true after reentrant Hide")
					}
				})
			}
		})

		t.Run("ArmDragAndWindowControlCancelDragHidePreventsRearmAndCapture", func(t *testing.T) {
			for _, clickControl := range []bool{false, true} {
				name := "ArmDragTarget"
				if clickControl {
					name = "WindowControlTarget"
				}
				t.Run(name, func(t *testing.T) {
					var h *Headless
					src2Drags, dstLeaves := 0, 0
					h = NewHeadless(newView(func(*Cx) Element {
						return Div().ID("root").Column().Size(280).Child(
							Div().ID("bar").Row().Height(40).Child(WindowControlsRight()),
							Div().ID("row").Row().Height(80).Child(
								Div().ID("src1").Width(80).Height(60).Draggable("d1"),
								Div().ID("dst").Width(80).Height(60).
									OnDragOver(func(cx *Cx, e DropEvent) {
										if e.Leave {
											dstLeaves++
											cx.Window().Hide()
										}
									}).
									OnDrop(func(*Cx, DropEvent) {}),
								Div().ID("src2").Width(80).Height(60).Draggable("d2").
									ActiveStyle(func(s *Style) { s.Background(RGB(0x123456)) }).
									OnDrag(func(*Cx, DragEvent) { src2Drags++ }),
							),
						)
					}), HeadlessOptions{Width: 280, Height: 160, TitleBar: TitleBarOverlay, PlaceWindowControls: true, TitleBarArea: TitleBarArea{Height: 40}})
					defer h.Close()
					if clickControl {
						h.do(func() {
							h.w.setTitleBar(&headlessTitleBar{
								area:         platform.TitleBarArea{Height: 40},
								controlStyle: platform.WindowControlStyleGNOME,
								right:        []platform.WindowControl{platform.WindowControlMinimize},
							})
							h.w.invalidate(h.w.root)
						})
						h.nextFrame()
					}

					src1 := mustBounds(t, h, "root/row/src1").Center()
					dst := mustBounds(t, h, "root/row/dst").Center()
					h.PressAt(src1.X, src1.Y)
					h.MoveAt(dst.X, dst.Y)

					h.do(func() {
						var targetPt Point
						if clickControl {
							var ctrl *node
							var walk func(*node)
							walk = func(cur *node) {
								if cur == nil || ctrl != nil {
									return
								}
								if cur.windowControl != 0 {
									ctrl = cur
									return
								}
								for _, c := range cur.children {
									walk(c)
								}
							}
							walk(h.w.presentedNode("root/bar"))
							if ctrl == nil {
								t.Fatal("missing window control button")
							}
							targetPt = h.w.presented.windowBounds(ctrl).Center()
						} else {
							targetPt = h.w.presentedNode("root/row/src2").bounds.Center()
						}
						h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: targetPt.X, Y: targetPt.Y, Clicks: 1})
						if !h.w.hidden || dstLeaves != 1 || h.w.interact.dnd != nil || h.w.interact.captureID() != "" || src2Drags != 0 {
							t.Fatalf("%s leaked drag or capture after cancelDrag Hide: hidden=%v leaves=%d dnd=%+v cap=%q drags=%d",
								name, h.w.hidden, dstLeaves, h.w.interact.dnd, h.w.interact.captureID(), src2Drags)
						}
					})
				})
			}
		})

		t.Run("ArmDragAndWindowControlCancelDragPointerCancelPreventsRearmCaptureAndDrag", func(t *testing.T) {
			for _, tc := range []struct {
				name         string
				clickControl bool
				rePress      bool
			}{
				{name: "ArmDragCancel", clickControl: false, rePress: false},
				{name: "ArmDragCancelRePress", clickControl: false, rePress: true},
				{name: "WindowControlCancel", clickControl: true, rePress: false},
				{name: "WindowControlCancelRePress", clickControl: true, rePress: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					var h *Headless
					src2Drags, dstLeaves := 0, 0
					armCancel := false
					var otherPt Point
					h = NewHeadless(newView(func(*Cx) Element {
						return Div().ID("root").Column().Size(280).Child(
							Div().ID("bar").Row().Height(40).Child(WindowControlsRight()),
							Div().ID("row").Row().Height(80).Child(
								Div().ID("src1").Width(80).Height(60).Draggable("d1"),
								Div().ID("dst").Width(80).Height(60).
									OnDragOver(func(_ *Cx, e DropEvent) {
										if e.Leave {
											dstLeaves++
											if armCancel {
												armCancel = false
												h.w.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
												if tc.rePress {
													h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: otherPt.X, Y: otherPt.Y, Clicks: 1})
												}
											}
										}
									}).
									OnDrop(func(*Cx, DropEvent) {}),
								Div().ID("src2").Width(80).Height(60).Draggable("d2").
									ActiveStyle(func(s *Style) { s.Background(RGB(0x123456)) }).
									OnDrag(func(*Cx, DragEvent) { src2Drags++ }),
								Div().ID("other").Width(20).Height(20).Draggable("d3").OnClick(func(*Cx) {}),
							),
						)
					}), HeadlessOptions{Width: 280, Height: 160, TitleBar: TitleBarOverlay, PlaceWindowControls: true, TitleBarArea: TitleBarArea{Height: 40}})
					defer h.Close()
					if tc.clickControl {
						h.do(func() {
							h.w.setTitleBar(&headlessTitleBar{
								area:         platform.TitleBarArea{Height: 40},
								controlStyle: platform.WindowControlStyleGNOME,
								right:        []platform.WindowControl{platform.WindowControlMinimize},
							})
							h.w.invalidate(h.w.root)
						})
						h.nextFrame()
					}

					src1 := mustBounds(t, h, "root/row/src1").Center()
					dst := mustBounds(t, h, "root/row/dst").Center()
					otherPt = mustBounds(t, h, "root/row/other").Center()
					h.PressAt(src1.X, src1.Y)
					h.MoveAt(dst.X, dst.Y)

					h.do(func() {
						var targetPt Point
						if tc.clickControl {
							var ctrl *node
							var walk func(*node)
							walk = func(cur *node) {
								if cur == nil || ctrl != nil {
									return
								}
								if cur.windowControl != 0 {
									ctrl = cur
									return
								}
								for _, c := range cur.children {
									walk(c)
								}
							}
							walk(h.w.presentedNode("root/bar"))
							if ctrl == nil {
								t.Fatal("missing window control button")
							}
							targetPt = h.w.presented.windowBounds(ctrl).Center()
						} else {
							targetPt = h.w.presentedNode("root/row/src2").bounds.Center()
						}
						armCancel = true
						h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: targetPt.X, Y: targetPt.Y, Clicks: 1})
						if !tc.rePress && (h.w.interact.dnd != nil || h.w.interact.captureID() != "") {
							t.Fatalf("%s retained stale dnd=%+v or cap=%q", tc.name, h.w.interact.dnd, h.w.interact.captureID())
						}
						if tc.rePress && (h.w.interact.dnd == nil || h.w.interact.dnd.src != "root/row/other" || h.w.interact.captureID() != "root/row/other") {
							t.Fatalf("%s clobbered replacement press before move: dnd=%+v cap=%q", tc.name, h.w.interact.dnd, h.w.interact.captureID())
						}
						h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: targetPt.X + 20, Y: targetPt.Y})
						if h.w.hidden || dstLeaves != 1 || src2Drags != 0 {
							t.Fatalf("%s leaked drag after cancelDrag PointerCancel: hidden=%v leaves=%d src2Drags=%d dnd=%+v cap=%q",
								tc.name, h.w.hidden, dstLeaves, src2Drags, h.w.interact.dnd, h.w.interact.captureID())
						}
						if !tc.rePress && (h.w.interact.dnd != nil || h.w.interact.captureID() != "") {
							t.Fatalf("%s retained stale dnd=%+v or cap=%q after move", tc.name, h.w.interact.dnd, h.w.interact.captureID())
						}
						if tc.rePress && (h.w.interact.dnd == nil || h.w.interact.dnd.src != "root/row/other" || !h.w.interact.dnd.active) {
							t.Fatalf("%s failed to keep replacement drag on other after move: dnd=%+v", tc.name, h.w.interact.dnd)
						}
					})
				})
			}
		})

		t.Run("PointerDownFieldPointerAndSelectionOwnerRequestFrameHideZeroSelectUnit", func(t *testing.T) {
			for _, kind := range []string{"TextAreaFieldPointer", "SelectableSetSelectionOwner"} {
				t.Run(kind, func(t *testing.T) {
					armHide := false
					var win *Window
					plat := &pcTestPlatform{
						onRequestFrame: func() {
							if armHide {
								armHide = false
								win.Hide()
							}
						},
					}
					app := newApp(plat, pcTestFonts(t))
					app.SetQuitOnLastWindowClosed(false)
					defer app.shutdown()

					win = app.OpenWindow(WindowOptions{Width: 260, Height: 160}, newView(func(*Cx) Element {
						if kind == "TextAreaFieldPointer" {
							return Div().ID("root").Size(260).Child(
								TextArea("area", "hello world\nsecond line").Width(200).Height(90),
							)
						}
						return Div().ID("root").Size(260).Child(
							Text("selectable text here").ID("txt").Selectable(),
						)
					}))
					win.rt.produceFrame(true)

					targetID := "root/area"
					if kind != "TextAreaFieldPointer" {
						targetID = "root/txt"
					}
					pt := win.rt.presentedNode(targetID).bounds.Center()
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pt.X, Y: pt.Y})
					win.rt.produceFrame(true)
					win.rt.scrollCommands = nil

					armHide = true
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: pt.X, Y: pt.Y, Clicks: 2})
					if !win.rt.hidden || win.rt.interact.selectUnit != (selectUnit{}) ||
						win.rt.interact.areaDrag != (areaSelectionDrag{}) || win.rt.interact.captureID() != "" || len(win.rt.scrollCommands) != 0 {
						t.Fatalf("%s leaked selectUnit or caret scroll after Hide: hidden=%v unit=%+v drag=%+v cap=%q scrolls=%d",
							kind, win.rt.hidden, win.rt.interact.selectUnit, win.rt.interact.areaDrag, win.rt.interact.captureID(), len(win.rt.scrollCommands))
					}
				})
			}
		})

		t.Run("PointerDownTextPointerAndFieldPointerCancelReclickKeepsReplacementSelectUnit", func(t *testing.T) {
			for _, kind := range []string{"TextAreaFieldPointer", "SelectableTextPointer"} {
				t.Run(kind, func(t *testing.T) {
					const sampleText = "alpha beta gamma"
					armReenter := false
					reentered := false
					var win *Window
					var betaPt, gammaPt Point
					plat := &pcTestPlatform{
						onRequestFrame: func() {
							if armReenter {
								armReenter = false
								reentered = true
								win.rt.pointer(platform.PointerEvent{Kind: platform.PointerCancel, Button: platform.ButtonLeft})
								win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: betaPt.X, Y: betaPt.Y, Clicks: 2})
							}
						},
					}
					app := newApp(plat, pcTestFonts(t))
					app.SetQuitOnLastWindowClosed(false)
					defer app.shutdown()

					win = app.OpenWindow(WindowOptions{Width: 300, Height: 160}, newView(func(*Cx) Element {
						if kind == "TextAreaFieldPointer" {
							return Div().ID("root").Size(300).Child(
								TextArea("area", sampleText).Width(260).Height(90),
							)
						}
						return Div().ID("root").Size(300).Child(
							Text(sampleText).ID("txt").Selectable().Width(260),
						)
					}))
					win.rt.produceFrame(true)

					targetID := "root/area"
					if kind != "TextAreaFieldPointer" {
						targetID = "root/txt"
					}
					n := win.rt.presentedNode(targetID)
					var alphaPt Point
					betaIdx := strings.Index(sampleText, "beta") + 1
					gammaIdx := strings.Index(sampleText, "gamma") + 1
					if kind == "TextAreaFieldPointer" {
						// Click once to initialize edit state so exact caret coordinates can be computed.
						initPt := Point{X: n.bounds.X + 12, Y: n.bounds.Y + 14}
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: initPt.X, Y: initPt.Y, Clicks: 1})
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: initPt.X, Y: initPt.Y})
						win.rt.produceFrame(true)
						n = win.rt.presentedNode(targetID)
						ed := win.rt.fieldEdit(n)
						blk := win.rt.editBlocks(n, ed)
						cb := n.fieldBox()
						s := win.rt.scale / n.zoom
						ax, ay := blk.Caret(1, text.AffinityStrong, nil)
						bx, _ := blk.Caret(betaIdx, text.AffinityStrong, nil)
						gx, _ := blk.Caret(gammaIdx, text.AffinityStrong, nil)
						alphaPt = Point{X: cb.X + ax/s, Y: cb.Y + ay/s + 4}
						betaPt = Point{X: cb.X + bx/s, Y: alphaPt.Y}
						gammaPt = Point{X: cb.X + gx/s, Y: alphaPt.Y}
					} else {
						cb := n.contentBox()
						s := win.rt.scale / n.zoom
						l := &n.para.Lines[0]
						y := cb.Y + (l.Top()+l.Height/2)/s
						alphaPt = Point{X: cb.X + l.CaretXAffinity(1, text.AffinityStrong)/s, Y: y}
						betaPt = Point{X: cb.X + l.CaretXAffinity(betaIdx, text.AffinityStrong)/s, Y: y}
						gammaPt = Point{X: cb.X + l.CaretXAffinity(gammaIdx, text.AffinityStrong)/s, Y: y}
						// Establish selectionOwner ahead of the tested PointerDown so RequestFrame
						// fires from textPointer itself rather than setSelectionOwner.
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: alphaPt.X, Y: alphaPt.Y, Clicks: 1})
						win.rt.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: alphaPt.X, Y: alphaPt.Y})
						win.rt.produceFrame(true)
					}

					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: alphaPt.X, Y: alphaPt.Y})
					win.rt.produceFrame(true)

					armReenter = true
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: alphaPt.X, Y: alphaPt.Y, Clicks: 1})

					if !reentered {
						t.Fatalf("%s did not trigger RequestFrame reentry", kind)
					}
					if win.rt.interact.captureID() != targetID || win.rt.interact.selectUnit.id != targetID || win.rt.interact.primary.gesture.token == 0 {
						t.Fatalf("%s outer return cleared replacement selectUnit or capture: unit=%+v cap=%q tok=%d",
							kind, win.rt.interact.selectUnit, win.rt.interact.captureID(), win.rt.interact.primary.gesture.token)
					}

					// Extending selection from replacement word "beta" into "gamma" must preserve word-unit expansion.
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: gammaPt.X, Y: gammaPt.Y})
					var selText string
					curNode := win.rt.presentedNode(targetID)
					var ed *editState
					if kind == "TextAreaFieldPointer" {
						ed = win.rt.fieldEdit(curNode)
					} else {
						ed = win.rt.textSelection(curNode)
					}
					if ed != nil {
						a, b := ed.selRange()
						selText = sampleText[a:b]
					}
					if selText != "beta gamma" {
						t.Fatalf("%s extended selection = %q, want %q (unit=%+v)", kind, selText, "beta gamma", win.rt.interact.selectUnit)
					}
				})
			}
		})
	})

	t.Run("NormalUpRequestFrameReentryGuardsCallbacksAndClearsNormalUp", func(t *testing.T) {
		for _, mode := range []string{"Hide", "Close", "Panic"} {
			t.Run(mode, func(t *testing.T) {
				reqFired := false
				armReq := false
				clicks, dragEnds := 0, 0
				var win *Window
				plat := &pcTestPlatform{
					onRequestFrame: func() {
						if armReq {
							armReq = false
							reqFired = true
							switch mode {
							case "Hide":
								win.Hide()
							case "Close":
								win.Close()
							case "Panic":
								panic("normal up RequestFrame panic")
							}
						}
					},
				}
				app := newApp(plat, pcTestFonts(t))
				app.SetQuitOnLastWindowClosed(false)
				defer app.shutdown()

				win = app.OpenWindow(WindowOptions{Width: 220, Height: 140}, newView(func(*Cx) Element {
					return Div().ID("root").Size(220).Child(
						Div().ID("btn").Size(100).
							ActiveStyle(func(s *Style) { s.Background(RGB(0x224466)) }).
							OnClick(func(*Cx) { clicks++ }).
							OnDrag(func(_ *Cx, e DragEvent) {
								if e.Phase == DragEnd {
									dragEnds++
								}
							}),
					)
				}))
				win.rt.produceFrame(true)

				bp := win.rt.presentedNode("root/btn").bounds.Center()
				win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bp.X, Y: bp.Y})
				win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y, Clicks: 1})
				win.rt.produceFrame(true)

				armReq = true
				var recovered any
				func() {
					defer func() { recovered = recover() }()
					win.rt.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y})
				}()
				if mode == "Panic" {
					if recovered != "normal up RequestFrame panic" {
						t.Fatalf("recovered panic = %v, want normal up RequestFrame panic", recovered)
					}
				} else if recovered != nil {
					t.Fatalf("unexpected panic = %v", recovered)
				}
				if !reqFired {
					t.Fatal("expected PointerUp markPaintState to fire RequestFrame")
				}
				if clicks != 0 || dragEnds != 0 || win.rt.interact.normalUp != (normalUpState{}) || win.rt.interact.captureID() != "" {
					t.Fatalf("normalUp reentrant %s leaked callbacks or state: clicks=%d dragEnds=%d normalUp=%+v capture=%q",
						mode, clicks, dragEnds, win.rt.interact.normalUp, win.rt.interact.captureID())
				}
			})
		}

		// Hide during DragEnd must suppress subsequent OnClick and clear normalUp.
		var h *Headless
		clicks, dragEnds := 0, 0
		h = NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Size(220).Child(
				Div().ID("btn").Size(100).
					OnClick(func(*Cx) { clicks++ }).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragEnd {
							dragEnds++
							h.Window().Hide()
						}
					}),
			)
		}), HeadlessOptions{Width: 220, Height: 140})
		defer h.Close()
		bp := mustBounds(t, h, "root/btn").Center()
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: bp.X, Y: bp.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: bp.X, Y: bp.Y})
			if dragEnds != 1 || clicks != 0 || h.w.interact.normalUp != (normalUpState{}) {
				t.Fatalf("DragEnd Hide leaked OnClick or normalUp: dragEnds=%d clicks=%d normalUp=%+v",
					dragEnds, clicks, h.w.interact.normalUp)
			}
		})
	})

	t.Run("CommitInvalidationClearsTextSelectUnitAndAreaDrag", func(t *testing.T) {
		for _, mode := range []string{"Unmount", "Disable", "SameIDTypeReplacement", "TextAreaToEditor", "EditorToTextArea"} {
			t.Run(mode, func(t *testing.T) {
				textVal := strings.Repeat("word one two\n", 40)
				vMode := "active"
				if mode == "EditorToTextArea" {
					vMode = "editor"
				}
				v := newView(func(*Cx) Element {
					root := Div().ID("root").Column().Width(220).Height(160)
					switch vMode {
					case "active":
						root.Child(TextArea("area", textVal).Width(180).Height(80))
					case "editor":
						root.Child(Editor("area", textVal).Width(180).Height(80))
					case "disabled":
						root.Child(TextArea("area", textVal).Width(180).Height(80).Disabled(true))
					case "replaced":
						root.Child(Div().ID("area").Width(180).Height(80))
					}
					return root
				})
				h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, ManualClock: true})
				defer h.Close()

				h.do(func() {
					box := h.w.presentedNode("root/area").bounds
					startPt := Point{X: box.X + 20, Y: box.Y + 12}
					outPt := Point{X: box.X + 20, Y: box.Y + box.Height + 24}
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: startPt.X, Y: startPt.Y})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: startPt.X, Y: startPt.Y, Clicks: 2})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: outPt.X, Y: outPt.Y})
					if h.w.interact.selectUnit.id != "root/area" || h.w.interact.areaDrag.lastStep.IsZero() || h.w.interact.captureID() != "root/area" {
						t.Fatalf("expected active selectUnit + areaDrag + capture: unit=%+v drag=%+v capture=%q",
							h.w.interact.selectUnit, h.w.interact.areaDrag, h.w.interact.captureID())
					}
				})

				update(h, v, func() {
					switch mode {
					case "Unmount":
						vMode = "unmounted"
					case "Disable":
						vMode = "disabled"
					case "SameIDTypeReplacement":
						vMode = "replaced"
					case "TextAreaToEditor":
						vMode = "editor"
					case "EditorToTextArea":
						vMode = "active"
					}
				})

				h.do(func() {
					if h.w.interact.selectUnit != (selectUnit{}) || h.w.interact.areaDrag != (areaSelectionDrag{}) || h.w.interact.captureID() != "" {
						t.Fatalf("commit %s did not clear text selection drag state: unit=%+v drag=%+v capture=%q",
							mode, h.w.interact.selectUnit, h.w.interact.areaDrag, h.w.interact.captureID())
					}
				})
				noErrors(t, h)
			})
		}
	})
}

func TestInteractionStage1IsolationAndReCaptureLeaks(t *testing.T) {
	t.Run("VerificationCloneIsolatesInteractAndTitleBar", func(t *testing.T) {
		stopCalls := 0
		w := &windowRuntime{
			app:      newApp(nil, nil),
			states:   map[string]*elemState{"a": {hovered: true, pressed: true}},
			hosts:    map[string]*hostState{"wv": {}},
			titleBar: &titleBarState{moveArmed: true, firstPress: time.Now()},
		}
		sp := &splitState{drag: splitAdjustment{dividerID: "a", token: 1}}
		w.interact = interactionLedger{
			nextToken: 2,
			primary: pointerSlot{
				active: true,
				id:     primaryPointerID,
				gesture: gestureState{
					token: 1,
					id:    "a",
					kind:  gestureSplit,
					unlock: gestureUnlock{
						kind:  unlockSplit,
						split: sp,
					},
				},
			},
			hover: hoverOwnership{chain: []string{"a", "root"}},
			host: hostSession{
				hoverID:    "wv",
				hoverSt:    w.hosts["wv"],
				captureID:  "wv",
				captureSt:  w.hosts["wv"],
				captureBtn: platform.ButtonLeft,
				buttons:    buttonLeftMask,
			},
			textClick: pendingTextClick{
				id:   "txt",
				stop: func() { stopCalls++ },
			},
		}

		cl := w.verificationClone()
		if cl.interact.textClick.stop != nil {
			t.Fatal("verificationClone copied production textClick.stop timer cancel hook")
		}
		if cl.interact.primary.gesture.unlock != (gestureUnlock{}) {
			t.Fatalf("verificationClone kept production unlock pointer: %+v", cl.interact.primary.gesture.unlock)
		}
		if cl.interact.host.captureSt == w.hosts["wv"] || cl.interact.host.captureSt != cl.hosts["wv"] {
			t.Fatal("verificationClone did not remap host session pointers to cloned hosts")
		}
		if cl.titleBar == w.titleBar || !cl.titleBar.moveArmed {
			t.Fatal("verificationClone shared titleBar pointer or lost moveArmed snapshot")
		}
		// Mutating clone interact and titleBar leaves original untouched.
		cl.cancelTextClickInternal()
		cl.interact.hover.chain[0] = "mutated"
		cl.titleBar.moveArmed = false
		cl.interact.clearAllHostSessions()
		if stopCalls != 0 || w.interact.textClick.stop == nil {
			t.Fatal("clone cancel invoked or cleared production textClick.stop")
		}
		if w.interact.hover.chain[0] != "a" || !w.titleBar.moveArmed || w.interact.host.captureID != "wv" {
			t.Fatal("clone mutation leaked into production interact or titleBar")
		}
	})

	t.Run("WithTempCancelStateNestedReadoptionAndPanic", func(t *testing.T) {
		w := &windowRuntime{
			states:    make(map[string]*elemState),
			presented: &frame{gen: 1, byID: nodeIndex{base: map[string]*node{}}},
		}
		st := &elemState{pressed: true, ver: 1}
		// 1. Standard cancellation removes temporary state on return and on panic.
		w.withTempCancelState("gone", st, func() {
			if w.states["gone"] != st || st.pressed {
				t.Fatal("withTempCancelState did not expose unpressed temp state")
			}
		})
		if w.states["gone"] != nil {
			t.Fatal("withTempCancelState did not delete uninstalled temp state")
		}
		func() {
			defer func() { _ = recover() }()
			w.withTempCancelState("gone", st, func() {
				if w.states["gone"] != st {
					t.Fatal("missing temp state before panic")
				}
				panic("boom")
			})
		}()
		if w.states["gone"] != nil {
			t.Fatal("withTempCancelState leaked temp state on panic")
		}

		// 2. Nested commit that re-adopts the same element state preserves w.states[id].
		w.withTempCancelState("reborn", st, func() {
			nextFrame := &frame{
				gen:  2,
				byID: nodeIndex{base: map[string]*node{"reborn": {nodeBuild: &nodeBuild{id: "reborn"}}}},
			}
			st.seen = 2
			w.presented = nextFrame
		})
		if w.states["reborn"] != st {
			t.Fatalf("withTempCancelState deleted nested re-adopted state: got %v", w.states["reborn"])
		}
	})

	t.Run("ReCapture_100_cycles_zero_leaks", func(t *testing.T) {
		show := true
		mode := 0
		v := newView(func(cx *Cx) Element {
			if !show {
				return Div().ID("empty").Size(200)
			}
			if mode%2 == 0 {
				return Slider("ctrl", 20, 0, 100).Width(216).OnChangeEnd(func(*Cx, float32) {})
			}
			return Split("split", Pane("a", nil).Size(100).OnResizeEnd(func(*Cx, float32) {}), Pane("b", nil))
		})
		h := headless(t, v)
		for i := range 100 {
			mode = i
			show = true
			h.do(func() { h.w.invalidate(v) })
			var id string
			if i%2 == 0 {
				id = "ctrl"
			} else {
				id = "split/a-divider"
			}
			p := mustBounds(t, h, id).Center()
			h.PressAt(p.X, p.Y)
			h.MoveAt(p.X+15, p.Y)
			update(h, v, func() { show = false })
			h.ReleaseAt(p.X+15, p.Y)
		}
		h.do(func() {
			if len(h.w.postCommit) != 0 {
				t.Fatalf("postCommit leaked entries: %d", len(h.w.postCommit))
			}
			if h.w.interact.captureID() != "" || h.w.interact.normalUp.active {
				t.Fatalf("interact leaked state after 100 cycles: capture=%q normalUp=%+v",
					h.w.interact.captureID(), h.w.interact.normalUp)
			}
			if len(h.w.interact.hover.chain) > 2 {
				t.Fatalf("hover chain grew unexpectedly: %v", h.w.interact.hover.chain)
			}
		})
		noErrors(t, h)
	})
}

func TestInteractionStage1AllocBaselines(t *testing.T) {
	if frameMetricsEnabled || verifyBuildMode() {
		t.Skip("alloc guard targets standard non-metric non-verification builds")
	}

	// 1 & 2: Pointer move & hover transitions inside a warmed window.
	t.Run("PointerMoveAndHoverSwitch", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Gap(10).Padding(10).Child(
				Div().ID("a").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
				Div().ID("b").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xdddddd)) }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		pa := mustBounds(t, h, "root/a").Center()
		pb := mustBounds(t, h, "root/b").Center()

		var sameMoveAllocs, hoverSwitchAllocs float64
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			sameMoveAllocs = testing.AllocsPerRun(50, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X + 1, Y: pa.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			})
			hoverSwitchAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pb.X, Y: pb.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			})
		})
		if sameMoveAllocs != 0 {
			t.Fatalf("steady pointer move allocs = %v, want 0", sameMoveAllocs)
		}
		if hoverSwitchAllocs > 8 {
			t.Fatalf("hover switch allocs = %v, exceeds baseline cap", hoverSwitchAllocs)
		}
	})

	// 3: Scrollbar thumb continuous drag move must allocate 0 per event.
	t.Run("ScrollbarDragMove", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("scroll").Column().Width(140).Height(100).Shrink(0).OverflowYScroll().
				Child(Div().Width(120).Height(500).Shrink(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		var allocs float64
		var barFound bool
		h.do(func() {
			n := h.w.presentedNode("scroll")
			bar, ok := n.scrollbar(h.w.presented.window(n).visible())
			if !ok {
				return
			}
			barFound = true
			sx := bar.X + bar.Width/2
			sy := bar.Y + 12
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: sx, Y: sy, Clicks: 1})
			allocs = testing.AllocsPerRun(40, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy + 18})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy + 8})
			})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: sx, Y: sy + 8})
		})
		if !barFound {
			t.Fatal("missing scrollbar track")
		}
		if allocs > 1 {
			t.Fatalf("scrollbar drag move allocs = %v, want <= 1", allocs)
		}
	})

	// 4 & 5 & 6: Split continuous drag, steady commit, and cold unlock registration.
	t.Run("SplitDragSteadyCommitAndUnlock", func(t *testing.T) {
		size := float32(100)
		v := newView(func(cx *Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(180).
					OnResize(func(_ *Cx, val float32) { size = val }).
					OnResizeEnd(func(*Cx, float32) {}),
				Pane("b", nil),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		p := mustBounds(t, h, "w/a-divider").Center()
		var moveAllocs, unlockAllocs, commitAllocs float64
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
			moveAllocs = testing.AllocsPerRun(20, func() {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X + 10, Y: p.Y})
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X + 20, Y: p.Y})
			})
			// Cold unlock registration helper alone allocates 0 on value ledger.
			splitSt := h.w.states["w"].comp.(*splitState)
			tok := h.w.interact.activeTokenFor("w/a-divider")
			unlockAllocs = testing.AllocsPerRun(20, func() {
				h.w.interact.bindSplitUnlock(tok, splitSt)
			})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: p.X + 20, Y: p.Y})
		})
		h.Settle()
		h.do(func() {
			h.w.repaint = true
			h.w.needsFrame = true
			h.w.produceFrame(true)
			f := h.w.presented
			commitAllocs = testing.AllocsPerRun(20, func() {
				f.repainted = true
				h.w.commit(f)
			})
		})
		if moveAllocs > 8 {
			t.Fatalf("split continuous drag move allocs = %v, exceeds baseline cap", moveAllocs)
		}
		if unlockAllocs != 0 {
			t.Fatalf("bindSplitUnlock allocs = %v, want 0", unlockAllocs)
		}
		if commitAllocs != 0 {
			t.Fatalf("no-interrupt commit allocs = %v, want 0", commitAllocs)
		}
	})

	// 7: Repeated mount/drag/unmount settle reaches clean bounded state with 0 steady postCommit.
	t.Run("ColdInterruptAndDrainReuse", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			if !show {
				return Div().ID("empty").Size(200)
			}
			return Div().ID("dragger").Size(100).OnDrag(func(*Cx, DragEvent) {})
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		if h.w.verifyIncremental || h.w.verifyNotify {
			t.Skip("alloc guard targets non-verification runs")
		}
		for range 5 {
			show = true
			h.do(func() { h.w.invalidate(v) })
			p := mustBounds(t, h, "dragger").Center()
			h.PressAt(p.X, p.Y)
			update(h, v, func() { show = false })
			h.ReleaseAt(p.X, p.Y)
		}
		h.do(func() {
			if cap(h.w.postCommit) > postQueueShrinkCap || len(h.w.postCommit) != 0 {
				t.Fatalf("postCommit capacity/len abnormal after cancel drains: len=%d cap=%d",
					len(h.w.postCommit), cap(h.w.postCommit))
			}
		})
	})
}

func BenchmarkInteractionStage1MoveAndHover(b *testing.B) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Gap(10).Padding(10).Child(
			Div().ID("a").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
			Div().ID("b").Size(60).HoverStyle(func(s *Style) { s.Background(RGB(0xdddddd)) }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()
	pa := Point{40, 40}
	pb := Point{110, 40}
	b.Run("SteadyMove", func(b *testing.B) {
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: pa.X, Y: pa.Y})
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				x := pa.X
				if i&1 == 1 {
					x++
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: x, Y: pa.Y})
			}
		})
	})
	b.Run("HoverSwitch", func(b *testing.B) {
		h.do(func() {
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				p := pa
				if i&1 == 1 {
					p = pb
				}
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			}
		})
	})
}

func BenchmarkInteractionStage1DragAndCommit(b *testing.B) {
	b.Run("ScrollbarDragMove", func(b *testing.B) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("scroll").Column().Width(140).Height(100).Shrink(0).OverflowYScroll().
				Child(Div().Width(120).Height(500).Shrink(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140})
		defer h.Close()
		h.do(func() {
			n := h.w.presentedNode("scroll")
			bar, ok := n.scrollbar(h.w.presented.window(n).visible())
			if !ok {
				b.Fatal("missing scrollbar")
			}
			sx, sy := bar.X+bar.Width/2, bar.Y+12
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: sy})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: sx, Y: sy, Clicks: 1})
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				y := sy + float32((i%20)+2)
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: sx, Y: y})
			}
			b.StopTimer()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: sx, Y: sy})
		})
	})
	b.Run("SplitDragMove", func(b *testing.B) {
		size := float32(100)
		v := newView(func(cx *Cx) Element {
			return Split("w",
				Pane("a", nil).Size(size).MinSize(40).MaxSize(180).
					OnResize(func(_ *Cx, val float32) { size = val }),
				Pane("b", nil),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 120})
		defer h.Close()
		h.do(func() {
			p := h.w.presentedNode("w/a-divider").bounds.Center()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X + float32(i%15), Y: p.Y})
			}
			b.StopTimer()
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonLeft, X: p.X, Y: p.Y})
		})
	})
	b.Run("NoInterruptCommit", func(b *testing.B) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(200).Height(120).Child(Text("steady"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
		defer h.Close()
		h.do(func() {
			f := h.w.presented
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				f.repainted = true
				h.w.commit(f)
			}
		})
	})
	b.Run("ColdRetireModalUnlock", func(b *testing.B) {
		v := newView(func(cx *Cx) Element {
			return Slider("s", 10, 0, 100).Width(216)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 120})
		defer h.Close()
		h.do(func() {
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				tok := h.w.interact.armCapture("s", platform.ButtonLeft, true, Point{})
				h.w.interact.bindSliderUnlock(tok, &sliderDragState{token: tok}, false)
				_ = h.w.retireAllInternal(retireModalBlock)
			}
		})
	})
}
