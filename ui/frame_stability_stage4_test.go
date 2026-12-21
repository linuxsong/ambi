package ui

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestStage4SplitThreeTerminalStatesAndReentryIsolation(t *testing.T) {
	t.Run("NormalUp_samples_final_jump_and_orders_OnResize_before_OnResizeEnd", func(t *testing.T) {
		var w0, w1 float32 = 120, 1
		var log []string
		h := headless(t, newView(func(*Cx) Element {
			return Split("sp",
				Pane("a", nil).Size(w0).MinSize(40).
					OnResize(func(_ *Cx, v float32) {
						w0 = v
						log = append(log, "a:change")
					}).
					OnResizeEnd(func(_ *Cx, v float32) {
						w0 = v
						log = append(log, "a:end")
					}),
				Pane("b", nil).Flex(w1).MinSize(40).
					OnResize(func(_ *Cx, v float32) {
						w1 = v
						log = append(log, "b:change")
					}).
					OnResizeEnd(func(_ *Cx, v float32) {
						w1 = v
						log = append(log, "b:end")
					}),
			).Width(306).Height(100)
		}))

		p := mustBounds(t, h, "sp/a-divider").Center()
		h.PressAt(p.X, p.Y)
		// Jump directly on release without intermediate PointerMove.
		h.ReleaseAt(p.X+30, p.Y)

		want := []string{"a:change", "a:end"}
		if !slices.Equal(log, want) || !near(w0, 150) {
			t.Fatalf("log=%v width=%v, want %v width=150", log, w0, want)
		}
		h.do(func() {
			if ss, ok := h.w.state("sp").comp.(*splitState); !ok || ss.drag.dividerID != "" || ss.drag.token != 0 {
				t.Fatalf("split drag left locked after normal up: %+v", ss.drag)
			}
		})
		noErrors(t, h)
	})

	t.Run("Hide_inside_OnResize_aborts_second_pane_OnResize_and_all_OnResizeEnd", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var log []string
		hideInResize := true
		var v View
		v = newView(func(*Cx) Element {
			return Split("sp",
				Pane("a", nil).Size(120).MinSize(40).
					OnResize(func(*Cx, float32) {
						log = append(log, "a:change")
						if hideInResize {
							hideInResize = false
							win.Hide()
						}
					}).
					OnResizeEnd(func(*Cx, float32) { log = append(log, "a:end") }),
				Pane("b", nil).MinSize(40).
					OnResize(func(*Cx, float32) { log = append(log, "b:change") }).
					OnResizeEnd(func(*Cx, float32) { log = append(log, "b:end") }),
			).Width(306).Height(100)
		})
		win = app.OpenWindow(WindowOptions{Title: "SplitHide", Width: 306, Height: 100}, v)
		rt := win.rt
		rt.produceFrame(true)

		divPt := stage1ElementCenter(t, rt, "sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 20, Y: divPt.Y, Clicks: 1})

		if !slices.Equal(log, []string{"a:change"}) {
			t.Fatalf("log = %v, want only [a:change]", log)
		}
		if ss := rt.state("sp").comp.(*splitState); ss.drag.dividerID != "" || ss.drag.token != 0 {
			t.Fatalf("split drag leaked lock after Hide in OnResize: %+v", ss.drag)
		}

		// Restoring the window must permit a fresh drag session cleanly.
		log = nil
		win.Activate()
		rt.produceFrame(true)
		divPt = stage1ElementCenter(t, rt, "sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X + 10, Y: divPt.Y})
		if ss := rt.state("sp").comp.(*splitState); ss.drag.dividerID != "sp/a-divider" || ss.drag.token == 0 {
			hit := rt.presented.hitTest(divPt)
			t.Fatalf("fresh split drag did not acquire lock after Hide/Show: drag=%+v hidden=%v mask=%#x cap=%q hit=%v divPt=%v",
				ss.drag, rt.hidden, rt.activeCancelMask, rt.captureID(), hit, divPt)
		}
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 10, Y: divPt.Y, Clicks: 1})
		if !slices.Equal(log, []string{"a:change", "a:end"}) {
			t.Fatalf("fresh drag after Show failed: log=%v", log)
		}
	})

	t.Run("Hide_inside_OnCollapse_prevents_stale_collapsed_writeback_and_unlocks", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var collapsedCalls []bool
		var ends int
		v := newView(func(*Cx) Element {
			return Split("sp",
				Pane("a", nil).Size(100).MinSize(80).Collapsible().
					OnCollapse(func(_ *Cx, closed bool) {
						collapsedCalls = append(collapsedCalls, closed)
						win.Hide()
					}).
					OnResizeEnd(func(*Cx, float32) { ends++ }),
				Pane("b", nil).MinSize(40),
			).Width(306).Height(100)
		})
		win = app.OpenWindow(WindowOptions{Title: "SplitCollapse", Width: 306, Height: 100}, v)
		rt := win.rt
		rt.produceFrame(true)

		divPt := stage1ElementCenter(t, rt, "sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		// Drag left past min/2 threshold (40px) to trigger snapCollapse on release.
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: 10, Y: divPt.Y, Clicks: 1})

		if !slices.Equal(collapsedCalls, []bool{true}) || ends != 0 {
			t.Fatalf("collapsed=%v ends=%d, want [true] and 0", collapsedCalls, ends)
		}
		if ss := rt.state("sp").comp.(*splitState); ss.drag.dividerID != "" || ss.drag.collapsed {
			t.Fatalf("split drag state corrupted after OnCollapse Hide: %+v", ss.drag)
		}
	})

	t.Run("OnResizeEnd_aborts_second_pane_on_Hide_and_never_clobbers_replacement_gesture", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var ends []string
		injectNewSession := false
		v := newView(func(*Cx) Element {
			return Split("sp",
				Pane("a", nil).Flex(1).MinSize(40).
					OnResizeEnd(func(_ *Cx, val float32) {
						ends = append(ends, "a")
						if injectNewSession {
							injectNewSession = false
							ss := win.rt.state("sp").comp.(*splitState)
							ss.drag = splitAdjustment{dividerID: "sp/a-divider", token: 999}
							return
						}
						win.Hide()
					}),
				Pane("b", nil).Flex(1).MinSize(40).
					OnResizeEnd(func(*Cx, float32) { ends = append(ends, "b") }),
			).Width(306).Height(100)
		})
		win = app.OpenWindow(WindowOptions{Title: "SplitEndGuard", Width: 306, Height: 100}, v)
		rt := win.rt
		rt.produceFrame(true)

		// Case 1: Hide during pane a OnResizeEnd stops pane b OnResizeEnd.
		divPt := stage1ElementCenter(t, rt, "sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 10, Y: divPt.Y, Clicks: 1})
		if !slices.Equal(ends, []string{"a"}) {
			t.Fatalf("pane b OnResizeEnd ran after Hide in pane a OnResizeEnd: %v", ends)
		}

		// Case 2: Replacement gesture state created during callback is preserved.
		win.Activate()
		rt.produceFrame(true)
		ends = nil
		injectNewSession = true
		divPt = stage1ElementCenter(t, rt, "sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 10, Y: divPt.Y, Clicks: 1})
		if ss := rt.state("sp").comp.(*splitState); ss.drag.token != 999 || ss.drag.dividerID != "sp/a-divider" {
			t.Fatalf("DragEnd completion clobbered replacement split drag session: %+v", ss.drag)
		}
	})

	t.Run("Silent_hide_and_modal_cancellation_preserve_frozen_original_values", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var ends []float32
		showModal := false
		var win *Window
		v := newView(func(*Cx) Element {
			d := Div().ID("root").Width(306).Height(100).Child(
				Split("sp",
					Pane("a", nil).Size(120).MinSize(40).OnResizeEnd(func(_ *Cx, val float32) { ends = append(ends, val) }),
					Pane("b", nil).MinSize(40),
				).Width(306).Height(100),
			)
			if showModal {
				d.Child(Anchored(Div().ID("dlg").Modal().Size(100)).Position(0, 0))
			}
			return d
		})
		win = app.OpenWindow(WindowOptions{Title: "SplitCancel", Width: 306, Height: 100}, v)
		rt := win.rt
		rt.produceFrame(true)

		divPt := stage1ElementCenter(t, rt, "root/sp/a-divider")
		// Silent release via Hide() delivers zero OnResizeEnd.
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X + 25, Y: divPt.Y})
		win.Hide()
		if len(ends) != 0 {
			t.Fatalf("silent Hide unexpectedly delivered OnResizeEnd: %v", ends)
		}
		if ss := rt.state("root/sp").comp.(*splitState); ss.drag.dividerID != "" || ss.drag.token != 0 {
			t.Fatalf("silent Hide left split locked: %+v", ss.drag)
		}

		// Modal block delivers last valid Move value (145 + 25 = 170), ignoring release jump.
		win.Activate()
		rt.produceFrame(true)
		divPt = stage1ElementCenter(t, rt, "root/sp/a-divider")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: divPt.X, Y: divPt.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: divPt.X + 25, Y: divPt.Y})
		showModal = true
		rt.invalidate(v)
		rt.produceFrame(true)
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: divPt.X + 80, Y: divPt.Y, Clicks: 1})

		if !slices.Equal(ends, []float32{170}) {
			t.Fatalf("modal cancellation OnResizeEnd = %v, want [170] (hidden=%v modal=%v drag=%+v)",
				ends, rt.hidden, rt.isModalBlocked(), rt.state("root/sp").comp.(*splitState).drag)
		}
	})
}

func TestStage4TableResizeTokenIsolationAndTerminalStates(t *testing.T) {
	t.Run("SameID_token_mismatch_never_reads_stale_preview_or_clears_new_session", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var resized []float32
		replaceDuringOnResize := false
		var v View
		v = newView(func(*Cx) Element {
			cols := []*TableColumn[tableRow]{
				TextCol("a", "A", tableKey).Width(100),
				TextCol("b", "B", tableKey).Width(100),
			}
			return Table("t", Slice(tableRows(1), tableKey), cols...).Width(260).Height(120).
				OnColumnResize(func(_ *Cx, _ string, w float32) {
					resized = append(resized, w)
					if replaceDuringOnResize {
						replaceDuringOnResize = false
						ts := win.rt.state("t").table
						ts.drag = tableResize{token: 777, column: "a", handle: "t/header/a/resize", start: 100, preview: 155}
						win.Hide()
					}
				})
		})
		win = app.OpenWindow(WindowOptions{Title: "TableToken", Width: 260, Height: 120}, v)
		rt := win.rt
		rt.produceFrame(true)

		hp := stage1ElementCenter(t, rt, "t/header/a/resize")
		replaceDuringOnResize = true
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: hp.X, Y: hp.Y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: hp.X + 20, Y: hp.Y, Clicks: 1})

		if len(resized) != 1 || !near(resized[0], 120) {
			t.Fatalf("normal Up OnResize = %v, want [120]", resized)
		}
		if ts := rt.state("t").table; ts.drag.token != 777 || ts.drag.handle != "t/header/a/resize" || ts.drag.preview != 155 {
			t.Fatalf("old DragEnd Hide clobbered replacement table drag session: %+v", ts.drag)
		}

		// Real Hide without replacing token unlocks table drag.
		win.Activate()
		rt.produceFrame(true)
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: hp.X, Y: hp.Y, Clicks: 1})
		if ts := rt.state("t").table; ts.drag.handle != "t/header/a/resize" || ts.drag.token == 0 {
			t.Fatalf("fresh table drag failed to bind token: %+v", ts.drag)
		}
		win.Hide()
		if ts := rt.state("t").table; ts.drag.handle != "" || ts.drag.token != 0 {
			t.Fatalf("Hide failed to unlock active table drag: %+v", ts.drag)
		}

		// Inject mismatched stale ts.drag when another handle token is active: lowerTable must ignore stale preview.
		win.Activate()
		rt.produceFrame(true)
		h := NewHeadless(newView(func(*Cx) Element {
			return Table("tu", Slice(tableRows(1), tableKey),
				TextCol("a", "A", tableKey).Width(100),
				TextCol("b", "B", tableKey).Width(100),
			).Width(260).Height(120)
		}), HeadlessOptions{Width: 260, Height: 120})
		defer h.Close()

		h.do(func() {
			ts := h.w.state("tu").table
			ts.drag = tableResize{token: 500, column: "a", handle: "tu/header/a/resize", start: 100, preview: 180}
			h.w.interact.armCapture("tu/header/a/resize", Point{}, true)
			h.w.invalidate(h.w.root)
		})
		h.nextFrame()
		if got := mustBounds(t, h, "tu/header/a").Width; !near(got, 100) {
			t.Fatalf("mismatched token leaked stale preview width %v, want 100", got)
		}
	})

	t.Run("PointerCancel_and_normal_Up_uncontrolled_widths", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return Table("t", Slice(tableRows(1), tableKey),
				TextCol("a", "A", tableKey).Width(100),
				TextCol("b", "B", tableKey).Width(100),
			).Width(260).Height(120)
		}))

		p := mustBounds(t, h, "t/header/a/resize").Center()
		// Cancelled press via PointerCancel preserves original width.
		h.PressAt(p.X, p.Y)
		h.MoveAt(p.X+30, p.Y)
		h.do(func() {
			(*platformHandler)(h.w).Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonPrimary})
		})
		h.nextFrame()
		if w := mustBounds(t, h, "t/header/a").Width; !near(w, 100) {
			t.Fatalf("PointerCancel wrote table width %v, want 100", w)
		}

		// Normal Up jumps directly to final sample and commits uncontrolled width.
		p = mustBounds(t, h, "t/header/a/resize").Center()
		h.PressAt(p.X, p.Y)
		h.ReleaseAt(p.X+25, p.Y)
		h.nextFrame()
		if w := mustBounds(t, h, "t/header/a").Width; !near(w, 125) {
			t.Fatalf("normal Up uncontrolled width = %v, want 125", w)
		}
		noErrors(t, h)
	})
}

func TestStage4SliderAndRangeSliderThreeTerminalStates(t *testing.T) {
	t.Run("Slider_normalUp_ordering_reentry_Hide_and_token_isolation", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		var val float32 = 10
		var log []string
		hideInChange := false
		injectReplacement := false
		v := newView(func(*Cx) Element {
			return Div().Width(240).Height(60).Child(
				Slider("s", val, 0, 100).Width(216).Step(10).
					OnChange(func(_ *Cx, v float32) {
						val = v
						log = append(log, "change")
						if hideInChange {
							hideInChange = false
							win.Hide()
						} else if injectReplacement {
							injectReplacement = false
							win.rt.state("s").comp = &sliderDragState{token: 888, values: [2]float32{90}}
						}
					}).
					OnChangeEnd(func(_ *Cx, v float32) {
						val = v
						log = append(log, "end")
					}),
			)
		})
		win = app.OpenWindow(WindowOptions{Title: "SliderStage4", Width: 240, Height: 60}, v)
		rt := win.rt
		rt.produceFrame(true)

		// 1. Hide inside OnChange suppresses OnChangeEnd on normal Up.
		b := rt.presented.byID.get("s").bounds
		hideInChange = true
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 20, Y: b.Y + b.Height/2, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 120, Y: b.Y + b.Height/2, Clicks: 1})
		if !slices.Equal(log, []string{"change"}) {
			t.Fatalf("OnChange Hide log = %v, want [change]", log)
		}

		// 2. Replacement session state created inside callback is not wiped on DragEnd unwind.
		win.Activate()
		log = nil
		val = 10
		rt.invalidate(v)
		rt.produceFrame(true)
		injectReplacement = true
		b = rt.presented.byID.get("s").bounds
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 20, Y: b.Y + b.Height/2, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 100, Y: b.Y + b.Height/2, Clicks: 1})
		if got, ok := rt.state("s").comp.(*sliderDragState); !ok || got.token != 888 || got.values[0] != 90 {
			t.Fatalf("DragEnd clobbered replacement sliderDragState: %#v", rt.state("s").comp)
		}
		if !slices.Equal(log, []string{"change", "end"}) || val != 50 {
			t.Fatalf("normal Up ordering log=%v val=%v, want [change end] val=50", log, val)
		}
	})

	t.Run("RangeSlider_normalUp_clamps_to_latest_peer_value_and_DragStart_blur_stops", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var loV, hiV float32 = 20, 80
		var log [][2]float32
		var ends [][2]float32
		hideOnBlur := false
		var win *Window
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("root").Width(260).Height(100).Column().Child(
				TextField("other", "").Width(100),
				RangeSlider("rs", loV, hiV, 0, 100).Width(216).Step(10).
					OnChange(func(_ *Cx, a, b float32) {
						loV, hiV = a, b
						log = append(log, [2]float32{a, b})
					}).
					OnChangeEnd(func(_ *Cx, a, b float32) {
						ends = append(ends, [2]float32{a, b})
					}),
			)
		})
		win = app.OpenWindow(WindowOptions{Title: "RangeStage4", Width: 260, Height: 100}, v)
		rt := win.rt
		rt.produceFrame(true)

		// 1. Start dragging start thumb at 20, move to 30; peer moves externally from 80 to 40;
		// normal Up at 60 must clamp against latest controlled peer cur[1]=40 -> OnChange(40,40) then OnChangeEnd(40,40).
		b := rt.presented.byID.get("root/rs").bounds
		y := b.Y + b.Height/2
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 2*20, Y: y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: b.X + sliderKnob/2 + 2*30, Y: y})
		hiV = 40
		rt.invalidate(v)
		rt.produceFrame(true)
		log, ends = nil, nil
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 2*60, Y: y, Clicks: 1})

		if len(log) != 1 || log[0] != ([2]float32{40, 40}) || len(ends) != 1 || ends[0] != ([2]float32{40, 40}) {
			t.Fatalf("RangeSlider normal Up peer clamp failed: log=%v ends=%v, want [40 40]", log, ends)
		}

		// 2. Blur Hide inside DragStart setFocus stops cleanly without emitting changes.
		loV, hiV = 20, 80
		rt.invalidate(v)
		rt.produceFrame(true)
		rt.setFocus("root/other", false)
		var blurDone bool
		rt.presentedNode("root/other").tf.onBlur = func(*Cx) bool {
			if hideOnBlur {
				hideOnBlur = false
				blurDone = true
				win.Hide()
			}
			return false
		}
		log, ends = nil, nil
		hideOnBlur = true
		rsNode := rt.presentedNode("root/rs")
		b = rsNode.bounds
		startX := b.X + sliderKnob/2 + 2*20
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: startX, Y: y})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: startX, Y: y, Clicks: 1})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: b.X + sliderKnob/2 + 2*35, Y: y, Button: platform.PointerButtonPrimary})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: b.X + sliderKnob/2 + 2*40, Y: y, Clicks: 1})
		if !blurDone || !rt.hidden {
			t.Fatalf("expected blur inside DragStart setFocus to hide window: blur=%v hidden=%v", blurDone, rt.hidden)
		}
		if len(log) != 0 || len(ends) != 0 {
			t.Fatalf("RangeSlider leaked change/end after DragStart blur Hide: log=%v ends=%v", log, ends)
		}
		if st := rt.state("root/rs"); st.comp != nil || st.thumb != rangeThumbNone {
			t.Fatalf("RangeSlider DragStart Hide left dirty state: comp=%T thumb=%d", st.comp, st.thumb)
		}

		// 3. Bound-token DragStart local path: setFocus inside DragStart triggers blur Hide
		// after token binding and slider drag state creation; deleting the guard leaks onChange.
		win.Activate()
		loV, hiV = 20, 80
		rt.invalidate(v)
		rt.produceFrame(true)
		rt.setFocus("root/other", false)
		blurDone = false
		var blurSawDragToken bool
		var expectedTok gestureToken
		rt.presentedNode("root/other").tf.onBlur = func(*Cx) bool {
			if hideOnBlur {
				hideOnBlur = false
				blurDone = true
				blurSawDragToken = expectedTok != 0 &&
					rt.captureID() == "root/rs" &&
					rt.interact.activeTokenFor("root/rs") == expectedTok &&
					rt.state("root/rs").comp != nil
				win.Hide()
			}
			return false
		}
		log, ends = nil, nil
		hideOnBlur = true
		rsNode = rt.presentedNode("root/rs")
		b = rsNode.bounds
		trackX := b.X + sliderKnob/2 + 2*30
		rt.interact.primary.gesture.dragStart = Point{X: trackX, Y: y}
		expectedTok = rt.capturePress(rsNode)
		rt.drag(rsNode, DragStart, Point{X: trackX, Y: y})
		rt.drag(rsNode, DragMove, Point{X: b.X + sliderKnob/2 + 2*35, Y: y})
		rt.drag(rsNode, DragEnd, Point{X: b.X + sliderKnob/2 + 2*40, Y: y})
		if !blurDone || !blurSawDragToken || !rt.hidden {
			t.Fatalf("bound DragStart blur guard check failed: blur=%v sawTok=%v hidden=%v",
				blurDone, blurSawDragToken, rt.hidden)
		}
		if len(log) != 0 || len(ends) != 0 {
			t.Fatalf("RangeSlider leaked change/end after bound DragStart blur Hide: log=%v ends=%v", log, ends)
		}
		if st := rt.state("root/rs"); st.comp != nil || st.thumb != rangeThumbNone {
			t.Fatalf("RangeSlider bound DragStart Hide left dirty state: comp=%T thumb=%d", st.comp, st.thumb)
		}
	})
}

func TestStage4ScrollbarTargetAndAxisInvalidationIsolation(t *testing.T) {
	t.Run("Disabled_multiline_and_vanished_axis_clear_scrollbar_drag_without_writeback", func(t *testing.T) {
		disableField := false
		wideContent := true
		h := headless(t, newView(func(*Cx) Element {
			contentW := float32(400)
			if !wideContent {
				contentW = 100
			}
			return Div().ID("root").Column().Gap(8).Width(200).Height(260).
				Child(
					Div().ID("scroller").Row().AlignItems(Start).Width(160).Height(100).OverflowScroll().
						Child(Div().Width(contentW).Height(300).Shrink(0)),
					TextArea("ta", "a\nb\nc\nd\ne\nf\ng\nh\ni\nj").Width(160).Height(70).Disabled(disableField),
				)
		}))

		// 1. Grab horizontal scrollbar track on scroller, then drop horizontal overflow -> axis invalidation clears scroll drag.
		h.do(func() {
			n := h.w.presented.byID.get("root/scroller")
			track, ok := n.hScrollbar(h.w.presented.window(n).visible())
			if !ok {
				t.Fatal("missing horizontal scrollbar track")
			}
			pt := h.w.presented.window(n).point(track.Center())
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			if h.w.interact.scroll.id != "root/scroller" || !h.w.interact.scroll.horizontal || h.w.interact.scroll.token == 0 {
				t.Fatalf("unexpected scrollbar drag state: %+v", h.w.interact.scroll)
			}
		})
		wideContent = false
		h.nextFrame()
		h.do(func() {
			if h.w.interact.scroll.id != "" {
				t.Fatalf("vanished horizontal axis did not clear interact.scroll: %+v", h.w.interact.scroll)
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 140, Y: 95})
		})

		// 2. Drag multiline TextArea vertical scrollbar, then disable it -> commit invalidation clears scroll drag cleanly.
		h.do(func() {
			n := h.w.presented.byID.get("root/ta")
			track, ok := n.scrollbar(h.w.presented.window(n).visible())
			if !ok {
				t.Fatal("missing textarea vertical scrollbar")
			}
			pt := h.w.presented.window(n).point(track.Center())
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
			if h.w.interact.scroll.id != "root/ta" || h.w.interact.scroll.token == 0 {
				t.Fatalf("textarea scrollbar drag did not start: %+v", h.w.interact.scroll)
			}
		})
		disableField = true
		h.nextFrame()
		var before float32
		h.do(func() {
			if h.w.interact.scroll.id != "" {
				t.Fatalf("disabling multiline TextArea did not clear scrollbar drag: %+v", h.w.interact.scroll)
			}
			before = h.w.state("root/ta").scroll.Y
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 155, Y: 180})
			if h.w.state("root/ta").scroll.Y != before {
				t.Fatalf("disabled TextArea scroll moved after clear: %v -> %v", before, h.w.state("root/ta").scroll.Y)
			}
		})
		noErrors(t, h)
	})
}

func TestStage4TextSelectUnitAreaDragCompletionAndTextClick(t *testing.T) {
	t.Run("Mismatched_selectUnit_and_areaDrag_tokens_do_not_bleed_into_new_capture", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element {
			return TextArea("area", "alpha beta\ngamma delta\nepsilon zeta\neta theta").Width(160).Height(40)
		}))

		b := mustBounds(t, h, "area")
		// Double click starts selectUnit bound to token 1.
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + 10, Y: b.Y + 10, Clicks: 2})
			if !h.w.interact.matchesSelectUnit("area") || h.w.selectingCharacters("area") {
				t.Fatalf("expected active word selectUnit during double-press: unit=%+v", h.w.interact.selectUnit)
			}
			oldTok := h.w.interact.activeTokenFor("area")
			// Simulate a new press capture on the same ID with an un-cleared old selectUnit/areaDrag carrying oldTok.
			newTok := h.w.capturePress(h.w.presented.byID.get("area"))
			if newTok == oldTok {
				t.Fatalf("new capture reused token %d", oldTok)
			}
			h.w.interact.areaDrag = areaSelectionDrag{token: oldTok, pointer: Point{X: b.X + 10, Y: b.Y + 200}, lastStep: h.w.now()}
			if h.w.interact.matchesSelectUnit("area") {
				t.Fatalf("old selectUnit token=%d matched new capture token=%d", oldTok, newTok)
			}
			if !h.w.selectingCharacters("area") {
				t.Fatal("selectingCharacters must report true for character press when old selectUnit token mismatches")
			}
			if target, _, _ := h.w.areaSelectionTarget(); target != nil {
				t.Fatalf("stale areaDrag token=%d returned target=%q for new capture token=%d", oldTok, target.id, newTok)
			}
		})
		noErrors(t, h)
	})

	t.Run("TextClick_delayed_callback_aborts_on_Hide_Show_or_Modal_revocation", func(t *testing.T) {
		for _, cause := range []string{"hide-show", "modal"} {
			t.Run(cause, func(t *testing.T) {
				clicks := 0
				showModal := false
				var win *Window
				v := newView(func(*Cx) Element {
					d := Div().ID("root").Width(240).Height(120).Child(
						Text("link item").ID("txt").Selectable().
							OnClick(func(*Cx, TextClickEvent) { clicks++ }),
					)
					if showModal {
						d.Child(Div().ID("dlg").Modal().Size(80))
					}
					return d
				})
				h := textClickHeadless(t, v)
				win = h.Window()

				p := mustBounds(t, h, "root/txt").Center()
				h.PressAt(p.X, p.Y)
				h.Advance(10 * time.Millisecond)
				h.ReleaseAt(p.X, p.Y)

				// Revoke via Hide+Activate or Modal+Dismiss before doubleClickInterval elapses.
				h.do(func() {
					if cause == "hide-show" {
						win.Hide()
						win.Activate()
					} else {
						showModal = true
						h.w.invalidate(h.w.root)
					}
				})
				if cause == "modal" {
					h.nextFrame()
					showModal = false
					h.nextFrame()
				}
				h.Advance(textClickTestInterval + 50*time.Millisecond)
				if clicks != 0 {
					t.Fatalf("%s: delayed TextClick fired despite revocation: clicks=%d", cause, clicks)
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("Completion_same_ID_replacement_retires_press_with_token_gate", func(t *testing.T) {
		release := make(chan struct{})
		val := ""
		h := headless(t, newView(func(*Cx) Element {
			return Div().Padding(8).Child(Editor("q", val).Width(240).
				OnChange(func(_ *Cx, s string) { val = s }).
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
		rowPt := mustBounds(t, h, "q/completions/0").Center()
		h.PressAt(rowPt.X, rowPt.Y)
		close(release)
		h.Settle()
		h.do(func() {
			if h.w.captureID() != "" {
				t.Fatalf("completion replacement left capture %q alive", h.w.captureID())
			}
		})
		h.ReleaseAt(rowPt.X, rowPt.Y)
		if val != "" {
			t.Fatalf("released press on replaced completion accepted %q", val)
		}
		noErrors(t, h)
	})
}

func TestStage4DnDThresholdTakeoverReentryAndVirtualization(t *testing.T) {
	t.Run("Threshold_takeover_retires_inner_slider_lock_and_OnDragOver_Hide_stops_OnDrop", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		drops := 0
		clicks := 0
		hideInDragOver := false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Width(300).Height(120).
				Child(
					Div().ID("card").Draggable("item").Width(120).Height(100).
						Child(Button("btn", "Act").Width(80).Height(30).OnClick(func(*Cx) { clicks++ })),
					Div().ID("drop").Width(120).Height(100).
						OnDragOver(func(_ *Cx, e DropEvent) {
							if !e.Leave && hideInDragOver {
								hideInDragOver = false
								win.Hide()
							}
						}).
						OnDrop(func(*Cx, DropEvent) { drops++ }),
				)
		})
		win = app.OpenWindow(WindowOptions{Title: "DnDStage4", Width: 300, Height: 120}, v)
		rt := win.rt
		rt.produceFrame(true)

		btnPt := stage1ElementCenter(t, rt, "card/btn")
		dropPt := stage1ElementCenter(t, rt, "drop")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: btnPt.X, Y: btnPt.Y, Clicks: 1})
		if rt.captureID() != "root/card/btn" || !rt.state("root/card/btn").pressed {
			t.Fatalf("precondition failed: cap=%q", rt.captureID())
		}
		// Move across drag threshold: inner button press must cleanly retire.
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dropPt.X, Y: dropPt.Y})
		if rt.captureID() != "" || rt.state("root/card/btn").pressed || rt.interact.dnd == nil || !rt.interact.dnd.active {
			t.Fatalf("threshold takeover left inner capture or inactive dnd: cap=%q dnd=%+v", rt.captureID(), rt.interact.dnd)
		}
		hideInDragOver = true
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: dropPt.X + 1, Y: dropPt.Y, Clicks: 1})
		if drops != 0 || clicks != 0 || rt.interact.dnd != nil {
			t.Fatalf("OnDrop/OnClick fired or dnd leaked after OnDragOver Hide: drops=%d clicks=%d dnd=%v", drops, clicks, rt.interact.dnd)
		}

		// Also verify Hide inside cancelDrag's OnDragOver(Leave: true) stops OnDrop on release.
		win.Activate()
		rt.produceFrame(true)
		hideOnLeave := false
		var hideOnLeaveV View
		hideOnLeaveV = newView(func(*Cx) Element {
			return Div().ID("root").Row().Width(300).Height(120).
				Child(
					Div().ID("card").Draggable("item").Width(120).Height(100),
					Div().ID("drop").Width(120).Height(100).
						OnDragOver(func(_ *Cx, e DropEvent) {
							if e.Leave && hideOnLeave {
								hideOnLeave = false
								win.Hide()
							}
						}).
						OnDrop(func(*Cx, DropEvent) { drops++ }),
				)
		})
		win2 := app.OpenWindow(WindowOptions{Title: "DnDLeaveHide", Width: 300, Height: 120}, hideOnLeaveV)
		win = win2
		rt2 := win2.rt
		rt2.produceFrame(true)
		cardPt := stage1ElementCenter(t, rt2, "root/card")
		dropPt = stage1ElementCenter(t, rt2, "root/drop")
		rt2.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: cardPt.X, Y: cardPt.Y, Clicks: 1})
		rt2.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: dropPt.X, Y: dropPt.Y})
		hideOnLeave = true
		rt2.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: dropPt.X, Y: dropPt.Y, Clicks: 1})
		if drops != 0 || rt2.interact.dnd != nil {
			t.Fatalf("OnDrop fired or dnd leaked after Leave Hide: drops=%d dnd=%v", drops, rt2.interact.dnd)
		}
	})
}

func TestStage4TitleBarTakeoverReentryAndBlurCleanup(t *testing.T) {
	t.Run("Hide_Show_in_OnPointerLeave_stops_BeginMove_even_when_visible_again", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var win *Window
		reopenOnLeave := false
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(300).Height(200).
				Child(
					Div().ID("hov").Width(100).Height(30).
						OnPointerLeave(func(*Cx) {
							if reopenOnLeave {
								reopenOnLeave = false
								win.Hide()
								win.Activate()
							}
						}),
				)
		})
		win = app.OpenWindow(WindowOptions{Title: "TitleBarReopen", Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarCustomHeight: 40}, v)
		rt := win.rt
		rt.produceFrame(true)

		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 10})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 260, Y: 10, Clicks: 1})
		reopenOnLeave = true
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 280, Y: 10})

		if rt.headlessTitleBar().moves != 0 || rt.titleBar.moveArmed {
			t.Fatalf("BeginMove fired after Hide+Activate inside OnPointerLeave: moves=%d armed=%v",
				rt.headlessTitleBar().moves, rt.titleBar.moveArmed)
		}
	})

	t.Run("Blur_clears_moveArmed_and_doubleClick_firstPress_via_retireDeactivate", func(t *testing.T) {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 300, Height: 200, TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 40}})
		defer h.Close()

		h.do(func() {
			rt := h.w
			rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 260, Y: 10, Clicks: 1, Time: rt.now()})
			if !rt.titleBar.moveArmed || rt.titleBar.firstPress.IsZero() {
				t.Fatalf("precondition failed: armed=%v first=%v", rt.titleBar.moveArmed, rt.titleBar.firstPress)
			}
			(*platformHandler)(rt).FocusChanged(false)
			if rt.titleBar.moveArmed || !rt.titleBar.firstPress.IsZero() {
				t.Fatalf("FocusChanged(false) leaked titleBar gesture: armed=%v first=%v", rt.titleBar.moveArmed, rt.titleBar.firstPress)
			}
		})
		noErrors(t, h)
	})
}

func TestStage4WebViewHostIdentityAndClosedHostSafety(t *testing.T) {
	t.Run("WebViewHandle_Close_during_capture_drops_hostCapture_and_consumes_PointerUp", func(t *testing.T) {
		p := &stage3TestPlatform{}
		app := stage1NewApp(t, p)
		defer app.shutdown()

		var wv *WebViewHandle
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(WebView("wv").Width(160).Height(80))
		})
		win := app.OpenWindow(WindowOptions{Title: "WVStage4", Width: 320, Height: 240}, v)
		rt := win.rt
		sw := p.testWins[0]
		rt.produceFrame(true)
		wv = (&Cx{w: rt, view: rt.root}).WebView("root/wv")

		pt := stage1ElementCenter(t, rt, "root/wv")
		rt.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 1})
		if rt.interact.host.captureID != "root/wv" {
			t.Fatalf("expected host capture, got %+v", rt.interact.host)
		}
		sw.events = nil
		wv.Close()

		// Replacement/closed guard: compositedHostForwarder returns nil and move/up do not forward to closed host.
		if rt.compositedHostForwarder(rt.presented.byID.get("root/wv")) != nil {
			t.Fatal("compositedHostForwarder returned non-nil for closed WebViewHandle")
		}
		rt.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: pt.X + 5, Y: pt.Y + 5})
		rt.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X + 5, Y: pt.Y + 5, Clicks: 1})
		for _, ev := range sw.events {
			if ev.kind == "ptr" {
				t.Fatalf("closed WebView unexpectedly received forwarded pointer event: %+v", ev)
			}
		}
	})
}
