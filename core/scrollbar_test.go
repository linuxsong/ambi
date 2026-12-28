package core

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func newScrollbarTestHeadless(t *testing.T, root Element, w, h, scale float32, wakeCount *int) *headlessCore {
	t.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:        root,
		Width:       w,
		Height:      h,
		Scale:       scale,
		ManualClock: true,
	})
	if wakeCount != nil {
		hc.win.setOnNeedsFrame(func() { *wakeCount++ })
	}
	t.Cleanup(hc.Close)
	return hc
}

func sceneQuads(hc *headlessCore) []scene.Quad {
	return hc.win.pipeline.render.presentedScene().Quads
}

func TestScrollbarGeometryClippedEdgeDPINestedRTLAndThemeDirty(t *testing.T) {
	t.Parallel()

	t.Run("30k_min_24px_thumb_and_border6_padding_box", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(180).Height(600000).Build()),
		}).Style(NewStyle().Width(200).Height(200).Border(6, RGB(0x223344)).Build())
		hc := newScrollbarTestHeadless(t, root, 300, 300, 1, nil)
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		rs, _ := n.effectiveResolvedStyle()
		geoms := computeScrollbarGeometry(n, rs, 1)
		v := geoms[scrollbarVertical]
		if !v.ok {
			t.Fatal("expected valid vertical scrollbar geometry")
		}
		if v.localPhysRect.Height != scrollbarMinThumbLen {
			t.Fatalf("30k thumb height = %v, want min %v", v.localPhysRect.Height, scrollbarMinThumbLen)
		}
		// PaddingBox is [6..194] x [6..194]. Track X=[184..194], 5px thumb centered => [186.5..191.5] -> round [187..192].
		if v.localPhysRect.X < 6 || v.localPhysRect.X+v.localPhysRect.Width > 194 ||
			v.localPhysRect.Y < 6 || v.localPhysRect.Y+v.localPhysRect.Height > 194 {
			t.Fatalf("thumb %+v escaped Border(6) paddingBox [6..194]", v.localPhysRect)
		}
		if v.physRadius != min(v.localPhysRect.Width, v.localPhysRect.Height)*0.5 {
			t.Fatalf("physRadius = %v, want half of min side", v.physRadius)
		}
	})

	t.Run("dual_axis_ltr_rtl_no_corner_overlap", func(t *testing.T) {
		t.Parallel()
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			ctrl := NewScrollController()
			root := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisBoth,
				Controller: ctrl,
				Child:      Div().Style(NewStyle().Width(500).Height(500).Build()),
			}).Style(NewStyle().Width(200).Height(200).LayoutDirection(dir).Build())
			hc := newScrollbarTestHeadless(t, root, 300, 300, 1, nil)
			n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
			rs, _ := n.effectiveResolvedStyle()
			geoms := computeScrollbarGeometry(n, rs, 1)
			v, h := geoms[scrollbarVertical], geoms[scrollbarHorizontal]
			if !v.ok || !h.ok {
				t.Fatalf("dir=%v expected both axes ok: v=%v h=%v", dir, v.ok, h.ok)
			}
			if !v.localPhysRect.Intersect(h.localPhysRect).Empty() {
				t.Fatalf("dir=%v vertical %+v and horizontal %+v overlap", dir, v.localPhysRect, h.localPhysRect)
			}
			leftEdge := n.bounds.X
			rightEdge := n.bounds.X + n.bounds.Width
			if dir == LayoutDirectionRightToLeft {
				// RTL vertical on left [leftEdge..leftEdge+10], offset=0 horizontal thumb sits at rightEdge.
				if v.localPhysRect.X < leftEdge || v.localPhysRect.X >= leftEdge+scrollbarTrackWidth {
					t.Fatalf("RTL vertical thumb X=%v should be in left [%v..%v] track", v.localPhysRect.X, leftEdge, leftEdge+scrollbarTrackWidth)
				}
				if h.localPhysRect.X+h.localPhysRect.Width < rightEdge-1 {
					t.Fatalf("RTL offset=0 horizontal thumb %+v should sit at right edge %v", h.localPhysRect, rightEdge)
				}
			} else {
				if v.localPhysRect.X < rightEdge-scrollbarTrackWidth || v.localPhysRect.X >= rightEdge {
					t.Fatalf("LTR vertical thumb X=%v should be in right [%v..%v] track", v.localPhysRect.X, rightEdge-scrollbarTrackWidth, rightEdge)
				}
				if h.localPhysRect.X > leftEdge+1 {
					t.Fatalf("LTR offset=0 horizontal thumb %+v should sit at left edge %v", h.localPhysRect, leftEdge)
				}
			}
		}
	})

	t.Run("symmetric_10px_visibility_and_negative_boundary_guards", func(t *testing.T) {
		t.Parallel()
		// Direct unit checks for Step A vTrackOK negative bounds & cross-axis < 10px rejection.
		cases := []struct {
			name   string
			winPB  Rect
			visPB  Rect
			dir    LayoutDirection
			wantOK bool
		}{
			{"pb_width_lt_10_ltr", Rect{X: 0, Y: 0, Width: 6, Height: 100}, Rect{X: 0, Y: 0, Width: 6, Height: 100}, LayoutDirectionLeftToRight, false},
			{"pb_width_lt_10_rtl", Rect{X: 0, Y: 0, Width: 6, Height: 100}, Rect{X: 0, Y: 0, Width: 6, Height: 100}, LayoutDirectionRightToLeft, false},
			{"right_minus_10_lt_pbX_ltr", Rect{X: 20, Y: 0, Width: 50, Height: 100}, Rect{X: 20, Y: 0, Width: 8, Height: 100}, LayoutDirectionLeftToRight, false},
			{"left_plus_10_gt_pbRight_rtl", Rect{X: 20, Y: 0, Width: 50, Height: 100}, Rect{X: 62, Y: 0, Width: 8, Height: 100}, LayoutDirectionRightToLeft, false},
			{"cross_axis_8px_ltr", Rect{X: 0, Y: 0, Width: 100, Height: 100}, Rect{X: 92, Y: 0, Width: 8, Height: 100}, LayoutDirectionLeftToRight, false},
			{"cross_axis_8px_rtl", Rect{X: 0, Y: 0, Width: 100, Height: 100}, Rect{X: 0, Y: 0, Width: 8, Height: 100}, LayoutDirectionRightToLeft, false},
			{"short_height_8px", Rect{X: 0, Y: 0, Width: 100, Height: 8}, Rect{X: 0, Y: 0, Width: 100, Height: 8}, LayoutDirectionLeftToRight, false},
			{"exact_10x10_ok", Rect{X: 0, Y: 0, Width: 10, Height: 10}, Rect{X: 0, Y: 0, Width: 10, Height: 10}, LayoutDirectionLeftToRight, true},
		}
		for _, tc := range cases {
			_, got := verticalScrollbarTrack(tc.winPB, tc.visPB, tc.dir)
			if got != tc.wantOK {
				t.Fatalf("%s: verticalScrollbarTrack = %v, want %v", tc.name, got, tc.wantOK)
			}
		}

		// Horizontal track: single-axis 100x15 ok, 15x100 ok, dual-axis 15x100 rejects horizontal (only 5px left after corner).
		if _, ok := horizontalScrollbarTrack(Rect{Width: 100, Height: 15}, LayoutDirectionLeftToRight, false); !ok {
			t.Fatal("100x15 single horizontal must be ok")
		}
		if _, ok := horizontalScrollbarTrack(Rect{Width: 15, Height: 100}, LayoutDirectionLeftToRight, false); !ok {
			t.Fatal("15x100 single horizontal must be ok")
		}
		if _, ok := horizontalScrollbarTrack(Rect{Width: 15, Height: 100}, LayoutDirectionLeftToRight, true); ok {
			t.Fatal("15x100 dual-axis horizontal (5px after corner) must be rejected")
		}
		if _, ok := horizontalScrollbarTrack(Rect{Width: 15, Height: 100}, LayoutDirectionRightToLeft, true); ok {
			t.Fatal("15x100 RTL dual-axis horizontal must be rejected")
		}
		// Null / dead / empty / non-scrollable guards.
		if g := computeScrollbarGeometry(nil, nil, 1); g[0].ok || g[1].ok {
			t.Fatal("nil node must yield empty geoms")
		}
	})

	t.Run("dpi_integer_physical_grid_nested_scroll_and_trackspan_zero", func(t *testing.T) {
		t.Parallel()
		for _, scale := range []float32{1.25, 1.75} {
			outerCtrl := NewScrollController()
			innerCtrl := NewScrollController()
			root := ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisBoth,
				Controller: outerCtrl,
				Child: Div().Style(NewStyle().Width(400).Height(400).PaddingLeft(15).PaddingTop(10).Build()).Children(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerCtrl,
						Child:      Div().Style(NewStyle().Width(80).Height(300).Build()),
					}).Style(NewStyle().Width(25).Height(80).Build()),
				),
			}).Style(NewStyle().Width(100).Height(100).Build())
			hc := newScrollbarTestHeadless(t, root, 200, 200, scale, nil)
			hc.Run(func(any) {
				outerCtrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{X: 7.3, Y: 5.7}, ScrollOptions{})
			})
			hc.Frame()
			innerNode := hc.win.pipeline.tree.arena.resolve(innerCtrl.NodeID())
			outerNode := hc.win.pipeline.tree.arena.resolve(outerCtrl.NodeID())
			rs, _ := innerNode.effectiveResolvedStyle()
			geoms := computeScrollbarGeometry(innerNode, rs, scale)
			v := geoms[scrollbarVertical]
			if !v.ok {
				t.Fatalf("scale=%v expected inner vertical geom ok", scale)
			}
			sx, sy := outerNode.scrollCold().snappedPhysicalShift(scale)
			winPhysX := v.localPhysRect.X - sx
			winPhysY := v.localPhysRect.Y - sy
			for _, coord := range []float32{winPhysX, winPhysY, v.localPhysRect.Width, v.localPhysRect.Height} {
				if float64(coord) != math.Round(float64(coord)) {
					t.Fatalf("scale=%v non-integer physical coord %v in %+v (shift=%v,%v)", scale, coord, v.localPhysRect, sx, sy)
				}
			}
		}

		// trackSpan == 0 (trackLen <= 24px): still produces valid full-track thumb geometry without NaN.
		tinyCtrl := NewScrollController()
		hcTiny := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: tinyCtrl,
			Child:      Div().Style(NewStyle().Width(80).Height(200).Build()),
		}).Style(NewStyle().Width(80).Height(20).Build()), 120, 120, 1, nil)
		tn := hcTiny.win.pipeline.tree.arena.resolve(tinyCtrl.NodeID())
		trs, _ := tn.effectiveResolvedStyle()
		tg := computeScrollbarGeometry(tn, trs, 1)
		if !tg[scrollbarVertical].ok || tg[scrollbarVertical].localPhysRect.Height != 20 {
			t.Fatalf("trackSpan==0 tiny scrollbar geom = %+v, want height 20", tg[scrollbarVertical])
		}
	})

	t.Run("visibility_precedence_reconcile_dirty_paint_only_and_theme_switch", func(t *testing.T) {
		t.Parallel()
		specVis := NewState(ScrollbarVisibilityHidden)
		styleVis := NewState(0) // 0=unset, 1=Automatic, 2=Visible, 3=Hidden
		ctrl := NewScrollController()
		root := Func(func(cx *Cx) Element {
			sb := NewStyle().Width(120).Height(80)
			switch styleVis.Get(cx) {
			case 1:
				sb = sb.ScrollbarVisibilityY(ScrollbarVisibilityAutomatic)
			case 2:
				sb = sb.ScrollbarVisibilityY(ScrollbarVisibilityVisible)
			case 3:
				sb = sb.ScrollbarVisibilityY(ScrollbarVisibilityHidden)
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ScrollbarY: specVis.Get(cx),
				Child:      Div().Style(NewStyle().Width(100).Height(300).Build()),
			}).Key("sv").Style(sb.Build())
		})
		hc := newScrollbarTestHeadless(t, root, 200, 150, 1, nil)
		// Spec Hidden, style unset -> 0 quads.
		if q := sceneQuads(hc); len(q) != 0 {
			t.Fatalf("spec Hidden drew %d quads, want 0", len(q))
		}
		// Spec Hidden -> Visible: Layouts == 0, Paints == +1.
		c0 := hc.Counters()
		specVis.Set(ScrollbarVisibilityVisible)
		hc.Frame()
		c1 := hc.Counters()
		if c1.Layouts != c0.Layouts || c1.Paints != c0.Paints+1 {
			t.Fatalf("spec Hidden->Visible counters %+v -> %+v, want Layouts+0 Paints+1", c0, c1)
		}
		if len(sceneQuads(hc)) != 1 {
			t.Fatalf("spec Visible drew %d quads, want 1", len(sceneQuads(hc)))
		}
		// Out-of-range ScrollbarVisibility(99) normalizes to Automatic -> dirtyPaint, no layout.
		specVis.Set(ScrollbarVisibility(99))
		hc.Frame()
		c2 := hc.Counters()
		if c2.Layouts != c1.Layouts || c2.Paints != c1.Paints+1 {
			t.Fatalf("spec Visible->99 counters %+v -> %+v, want Layouts+0 Paints+1", c1, c2)
		}
		// Explicit Style overrides Spec (paint-only fast path, Layouts == 0).
		specVis.Set(ScrollbarVisibilityHidden)
		styleVis.Set(1) // explicit Style Automatic overrides Spec Hidden!
		hc.Frame()
		c3 := hc.Counters()
		if c3.Layouts != c2.Layouts || len(sceneQuads(hc)) != 1 {
			t.Fatalf("explicit Style Automatic must override Spec Hidden without relayout: c=%+v quads=%d", c3, len(sceneQuads(hc)))
		}
		styleVis.Set(3) // explicit Style Hidden overrides Spec Visible.
		specVis.Set(ScrollbarVisibilityVisible)
		hc.Frame()
		if len(sceneQuads(hc)) != 0 {
			t.Fatalf("explicit Style Hidden must override Spec Visible, got %d quads", len(sceneQuads(hc)))
		}

		// Static ScrollView with no background still repaints when WithTheme changes.
		dark := NewState(false)
		themeRoot := Func(func(cx *Cx) Element {
			th := LightTheme()
			if dark.Get(cx) {
				th = DarkTheme()
			}
			return WithTheme(th, ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisVertical,
				Child: Div().Style(NewStyle().Width(100).Height(300).Build()),
			}).Style(NewStyle().Width(100).Height(80).Build()))
		})
		hcTh := newScrollbarTestHeadless(t, themeRoot, 200, 150, 1, nil)
		qLight := sceneQuads(hcTh)
		ct0 := hcTh.Counters()
		dark.Set(true)
		hcTh.Frame()
		ct1 := hcTh.Counters()
		qDark := sceneQuads(hcTh)
		if ct1.Paints != ct0.Paints+1 || len(qLight) != 1 || len(qDark) != 1 || qLight[0].Fill == qDark[0].Fill {
			t.Fatalf("WithTheme switch did not repaint scrollbar: counters %+v->%+v fills %+v->%+v", ct0, ct1, qLight, qDark)
		}
	})
}

func TestScrollbarAutoHideFixedPoint2BitMaskDisplacementFlashAndEmptyRoot(t *testing.T) {
	t.Parallel()

	t.Run("autohide_lifecycle_anim_clock_and_zero_frames_at_idle", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		wakes := 0
		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisBoth,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(400).Height(400).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build())
		hc := newScrollbarTestHeadless(t, root, 200, 200, 1, &wakes)
		// Default is Always visible (scrollbarAutoHide=false).
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame() // switches to autoHide, schedules 800ms deadline, deduplicates node in autoHideTracked.
		if len(hc.win.scroll.autoHideTracked) != 1 {
			t.Fatalf("ScrollAxisBoth must deduplicate autoHideTracked, got %v", hc.win.scroll.autoHideTracked)
		}
		if _, ok := hc.win.timers.hasScrollbarIdleTimerAt(); !ok {
			t.Fatal("expected internal scrollbar idle timer armed")
		}
		// Advance past 800ms idle delay -> timer fires, marks dirty, next frame starts FadeOut.
		hc.Advance(scrollbarIdleDelay)
		hc.Frame()
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		if n.scrollCold().scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut || !hc.Animating() {
			t.Fatalf("expected FadeOut & Animating after 800ms, got phase=%v anim=%v", n.scrollCold().scrollbar[scrollbarVertical].phase, hc.Animating())
		}
		// Mid-fade sample updates lastOpacity strictly inside (0,1).
		hc.Advance(150 * time.Millisecond)
		hc.Frame()
		midOp := n.scrollCold().scrollbar[scrollbarVertical].lastOpacity
		if !(midOp > 0 && midOp < 1) {
			t.Fatalf("mid-FadeOut lastOpacity = %v, want in (0,1)", midOp)
		}
		// Interrupt FadeOut with FlashScrollbars -> smooth FadeIn from fadeFrom == midOp!
		hc.Run(func(any) { ctrl.FlashScrollbars(hc.win.pipeline.tree.baseCx()) })
		hc.Frame()
		st := n.scrollCold().scrollbar[scrollbarVertical]
		if st.phase != scrollbarPhaseFadeIn || math.Abs(float64(st.fadeFrom-midOp)) > 1e-5 {
			t.Fatalf("interrupted FadeOut -> FadeIn mismatch: phase=%v fadeFrom=%v want=%v", st.phase, st.fadeFrom, midOp)
		}
		// Sample mid-FadeIn to verify intermediate lastOpacity interpolation via evalFadeInAlpha.
		hc.Advance(60 * time.Millisecond)
		hc.Frame()
		st = n.scrollCold().scrollbar[scrollbarVertical]
		if st.phase != scrollbarPhaseFadeIn || !(st.lastOpacity > midOp && st.lastOpacity < 1) {
			t.Fatalf("mid-FadeIn state = %+v, want FadeIn opacity in (%v, 1)", st, midOp)
		}
		// Dynamic DurationFast == 0 during in-flight FadeIn converges immediately to Visible (Neon P2-2).
		zeroFast := LightTheme()
		zeroFast.DurationFast = 0
		hc.win.app.SetTheme(zeroFast)
		hc.Frame()
		st = n.scrollCold().scrollbar[scrollbarVertical]
		if st.phase != scrollbarPhaseVisible || st.lastOpacity != 1 {
			t.Fatalf("dynamic DurationFast==0 during FadeIn did not converge: %+v", st)
		}
		// Advance to FadeOut, then verify DurationFast==0 + FlashScrollbars converges FadeOut->Visible (Codex P2-1).
		hc.Advance(scrollbarIdleDelay)
		hc.Frame()
		if n.scrollCold().scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut {
			t.Fatalf("expected FadeOut before Codex P2-1 check, got %+v", n.scrollCold().scrollbar[scrollbarVertical])
		}
		hc.Advance(100 * time.Millisecond)
		hc.Frame()
		hc.Run(func(any) { ctrl.FlashScrollbars(hc.win.pipeline.tree.baseCx()) })
		hc.Frame()
		st = n.scrollCold().scrollbar[scrollbarVertical]
		if st.phase != scrollbarPhaseVisible || st.lastOpacity != 1 {
			t.Fatalf("DurationFast==0 FadeOut FlashScrollbars did not converge Visible: %+v", st)
		}
		// Let it fade all the way to Hidden -> 0 animating, 0 timers, 0 quads.
		hc.Advance(scrollbarIdleDelay + 400*time.Millisecond)
		hc.Frame()
		if hc.Animating() || len(sceneQuads(hc)) != 0 {
			t.Fatalf("expected idle Hidden: anim=%v quads=%d", hc.Animating(), len(sceneQuads(hc)))
		}
		if _, ok := hc.win.timers.hasScrollbarIdleTimerAt(); ok {
			t.Fatal("idle Hidden must cancel internal scrollbar timer")
		}
	})

	t.Run("late_flash_from_hidden_zero_amplitude_fadeout_converges_immediately", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(100).Height(300).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 200, 200, 1, nil)
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		hc.Advance(scrollbarIdleDelay + 500*time.Millisecond)
		hc.Frame()
		if hc.Animating() {
			t.Fatal("expected Hidden before late FlashScrollbars")
		}
		// Queue FlashScrollbars at t0 without running a frame yet, then jump clock directly
		// into [flashDL, flashDL+durSlow) before painting so fadeFrom==0 FadeOut converges immediately.
		ctrl.FlashScrollbars(hc.win.pipeline.tree.baseCx())
		hc.win.pipeline.now = hc.win.pipeline.now.Add(scrollbarIdleDelay + 50*time.Millisecond)
		hc.Frame()
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		st := n.scrollCold().scrollbar[scrollbarVertical]
		if st.phase != scrollbarPhaseHidden || st.lastOpacity != 0 || hc.Animating() {
			t.Fatalf("late FlashScrollbars from Hidden must converge Hidden & !Animating: st=%+v anim=%v", st, hc.Animating())
		}
	})

	t.Run("hide_autohide_false_then_true_show_rebuilds_via_needAutoHideRebuild", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		wakes := 0
		hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(100).Height(300).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 200, 200, 1, &wakes)
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		// Hide window -> toggle autoHide false -> true while hidden.
		hc.win.hide()
		if _, ok := hc.win.timers.hasScrollbarIdleTimerAt(); ok {
			t.Fatal("hide() must cancel scrollbar idle timer")
		}
		hc.win.app.setScrollbarAutoHide(false)
		hc.win.app.setScrollbarAutoHide(true)
		if !hc.win.scroll.needAutoHideRebuild {
			t.Fatal("expected needAutoHideRebuild=true while hidden")
		}
		// show() without painting, hide() again, then show() again -> must STILL wake and rebuild!
		wakes = 0
		hc.win.show()
		if wakes == 0 || !hc.win.scroll.needAutoHideRebuild {
			t.Fatalf("first show() without frame must wake and retain needAutoHideRebuild: wakes=%d flag=%v", wakes, hc.win.scroll.needAutoHideRebuild)
		}
		hc.win.hide()
		wakes = 0
		hc.win.show()
		if wakes == 0 {
			t.Fatal("second show() must still wake until repaint consumes needAutoHideRebuild")
		}
		hc.Frame()
		if hc.win.scroll.needAutoHideRebuild || len(hc.win.scroll.autoHideTracked) != 1 {
			t.Fatalf("after repaint: needAutoHideRebuild=%v tracked=%v", hc.win.scroll.needAutoHideRebuild, hc.win.scroll.autoHideTracked)
		}
		if _, ok := hc.win.timers.hasScrollbarIdleTimerAt(); !ok {
			t.Fatal("expected idle timer re-armed after rebuild repaint")
		}
	})

	t.Run("internal_timer_512_budget_recovery_preserves_future_deadline", func(t *testing.T) {
		t.Parallel()
		ctrl1 := NewScrollController()
		ctrl2 := NewScrollController()
		root := Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl1, Child: Div().Style(NewStyle().Width(80).Height(300).Build())}).Style(NewStyle().Width(80).Height(60).Build()),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl2, Child: Div().Style(NewStyle().Width(80).Height(300).Build())}).Style(NewStyle().Width(80).Height(60).Build()),
		)
		hc := newScrollbarTestHeadless(t, root, 200, 200, 1, nil)
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		// Extend ctrl2 deadline by 200ms via FlashScrollbars at t+200ms.
		hc.Advance(200 * time.Millisecond)
		hc.Run(func(any) { ctrl2.FlashScrollbars(hc.win.pipeline.tree.baseCx()) })
		hc.Frame()
		// Flood 520 earlier internal timers due at t+800ms so single-turn internal budget (512) exhausts before scrollbar timer pops.
		dueAt := hc.win.pipeline.now.Add(scrollbarIdleDelay - 200*time.Millisecond)
		for i := range maxInternalTimersPerTurn + 8 {
			hc.win.timers.scheduleInternalTimer(hc.win, internalTimerMotion, uint64(1000+i), dueAt.Add(-time.Nanosecond), 0, func(*Window) {})
		}
		hc.win.pipeline.now = dueAt
		hitMask := hc.win.drainDueTimers(dueAt, nil)
		if hitMask&timerLimitInternal == 0 {
			t.Fatalf("expected timerLimitInternal hit, got mask=%v", hitMask)
		}
		// ctrl1 must be dirtied for fade-out AND ctrl2's future deadline (+200ms) must survive in internalEntries!
		n1 := hc.win.pipeline.tree.arena.resolve(ctrl1.NodeID())
		if n1.dirty&dirtyPaint == 0 {
			t.Fatal("expected ctrl1 marked dirtyPaint by recoverScrollbarIdleTimer")
		}
		nextAt, ok := hc.win.timers.hasScrollbarIdleTimerAt()
		if !ok || !nextAt.After(dueAt) {
			t.Fatalf("expected ctrl2 strictly future deadline preserved: ok=%v nextAt=%v dueAt=%v", ok, nextAt, dueAt)
		}
	})

	t.Run("flash_write_phase_same_frame_scrollto_undo_cap5_zero_time_displacement_2bit_empty_root_private", func(t *testing.T) {
		t.Parallel()
		// 1. FlashScrollbars forbidden during Build panics with lifecyclePhaseError.
		badCtrl := NewScrollController()
		var caught any
		func() {
			defer func() { caught = recover() }()
			_ = newHeadlessCore(corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					badCtrl.FlashScrollbars(cx)
					return Div()
				}),
				Width: 100, Height: 100, ManualClock: true,
			})
		}()
		if caught == nil {
			t.Fatal("FlashScrollbars during Build must panic")
		}

		// 2. Zero time.Time{}, same-frame ScrollTo + FlashScrollbars (both orders), presentedDisplacement at DPI 2,
		// 2-bit mask 0b11 -> 0b10 -> 0b00, Private() mask, and empty root reset.
		axisState := NewState(ScrollAxisBoth)
		showRoot := NewState(true)
		ctrl := NewScrollController()
		root := Func(func(cx *Cx) Element {
			if !showRoot.Get(cx) {
				return nil
			}
			return ScrollView(ScrollViewSpec{
				Axis:       axisState.Get(cx),
				Controller: ctrl,
				Child:      Div().Style(NewStyle().Width(300).Height(300).Build()),
			}).Private().Style(NewStyle().Width(100).Height(100).Build())
		})
		hc := newScrollbarTestHeadless(t, root, 200, 200, 2, nil)
		// Force zero time.Time{} clock to prove zero-time FlashScrollbars works without IsZero() overload.
		hc.win.pipeline.now = time.Time{}
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		hc.Advance(scrollbarIdleDelay + 400*time.Millisecond)
		hc.Frame()
		// Sub-physical-pixel displacement (< 0.25 logical px at scale=2) must NOT reveal hidden scrollbar.
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		n.scrollCold().offset.Y = 0.1
		hc.win.pipeline.tree.markDirty(n, dirtyPaint)
		hc.Frame()
		if n.scrollCold().scrollbar[scrollbarVertical].phase != scrollbarPhaseHidden {
			t.Fatalf("sub-physical displacement unexpectedly revealed scrollbar: %+v", n.scrollCold().scrollbar[scrollbarVertical])
		}
		// Same-frame ScrollTo + FlashScrollbars in both orders do not supersede each other.
		settled := 0
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.FlashScrollbars(cx)
			ctrl.ScrollToY(cx, 50, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
				if ok {
					settled++
				}
			}})
			ctrl.FlashScrollbars(cx)
		})
		hc.Settle()
		if settled != 1 || ctrl.Offset().Y != 50 {
			t.Fatalf("ScrollTo+FlashScrollbars interfered: settled=%d offset=%v", settled, ctrl.Offset())
		}
		// 2-bit mask transition: 0b11 -> 0b10 (Vertical only) clears horizontal state to zero value.
		axisState.Set(ScrollAxisVertical)
		hc.Frame()
		if n.scrollCold().scrollbar[scrollbarHorizontal] != (scrollbarAxisState{}) || !n.scrollCold().hasLastPaintedOffset {
			t.Fatalf("0b11->0b10 must zero horizontal axis and keep hasLastPaintedOffset: %+v", n.scrollCold().scrollbar)
		}
		// Empty root resets scrollbar state and drawableAxes.
		showRoot.Set(false)
		hc.Frame()
		if len(hc.win.pipeline.scrollbar.drawableAxes) != 0 || len(hc.win.scroll.autoHideTracked) != 0 {
			t.Fatalf("empty root leaked scrollbar state: drawable=%v tracked=%v", hc.win.pipeline.scrollbar.drawableAxes, hc.win.scroll.autoHideTracked)
		}

		// 3. scrollFrameUndo cap=4/5 slow path + rollbackScrollFrameMutations + bare &framePipeline{} nil-map fallback.
		var ctrls [5]*ScrollController
		var elems []Element
		for i := range 5 {
			ctrls[i] = NewScrollController()
			elems = append(elems, ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrls[i],
				Child:      Div().Style(NewStyle().Width(40).Height(200).Build()),
			}).Style(NewStyle().Width(40).Height(40).Build()))
		}
		hc5 := newScrollbarTestHeadless(t, Column(elems...), 200, 300, 1, nil)
		st := &presentRestartState{}
		for i := range 5 {
			node := hc5.win.pipeline.tree.arena.resolve(ctrls[i].NodeID())
			hc5.win.pipeline.executeFlashScrollbarsCommand(st, scrollCommand{kind: scrollCmdFlash, ctrl: ctrls[i], acceptedAt: time.Unix(int64(i+1), 0)}, node)
		}
		if st.scrollUndo.flashLen != 4 || len(st.scrollUndo.flashExt) != 1 {
			t.Fatalf("expected scrollFrameUndo cap=4 + 1 slow-path ext, got len=%d ext=%d", st.scrollUndo.flashLen, len(st.scrollUndo.flashExt))
		}
		hc5.win.pipeline.rollbackScrollFrameMutations(st)
		if len(hc5.win.pipeline.scrollbar.pendingFlashScrollIDs) != 0 {
			t.Fatalf("rollback failed to truncate pendingFlashScrollIDs: %v", hc5.win.pipeline.scrollbar.pendingFlashScrollIDs)
		}
		for i := range 5 {
			node := hc5.win.pipeline.tree.arena.resolve(ctrls[i].NodeID())
			if node.scrollCold().flashPending {
				t.Fatalf("rollback failed to restore flashPending for node %d", i)
			}
		}

		// Bare &framePipeline{} nil-map fallback in applyScrollbarCommitLog.
		bare := &framePipeline{tree: hc5.win.pipeline.tree}
		bareNode := hc5.win.pipeline.tree.arena.resolve(ctrls[0].NodeID())
		bare.scrollbar.commitLog = []scrollbarAxisCommit{{nodeID: bareNode.id, axisMask: 1 << uint8(scrollbarVertical)}}
		bare.commitScrollbarPaintTx()
		if bare.scrollbar.drawableAxes[bareNode.id] != 1<<uint8(scrollbarVertical) {
			t.Fatalf("bare pipeline nil-map fallback failed: %v", bare.scrollbar.drawableAxes)
		}
	})
}
