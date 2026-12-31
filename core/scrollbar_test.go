package core

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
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

type sbRenderComp struct {
	render func(*Cx) Element
}

func (c *sbRenderComp) Build(cx *Cx) Element { return c.render(cx) }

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
		geoms := computeScrollbarGeometry(hc.win.pipeline.tree, n, rs, 1, [2]bool{})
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
			geoms := computeScrollbarGeometry(hc.win.pipeline.tree, n, rs, 1, [2]bool{})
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
		if g := computeScrollbarGeometry(nil, nil, nil, 1, [2]bool{}); g[0].ok || g[1].ok {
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
			geoms := computeScrollbarGeometry(hc.win.pipeline.tree, innerNode, rs, scale, [2]bool{})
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
		tg := computeScrollbarGeometry(hcTiny.win.pipeline.tree, tn, trs, 1, [2]bool{})
		if !tg[scrollbarVertical].ok || tg[scrollbarVertical].localPhysRect.Height != 20 {
			t.Fatalf("trackSpan==0 tiny scrollbar geom = %+v, want height 20", tg[scrollbarVertical])
		}

		// Codex P1-1: exact rounding identity + 0.5-ULP bound at s=1.25, pb.X=2032, pb.Width=25 (winPhysX0=2562) & s=1.75.
		for _, tc := range []struct {
			scale float32
			pbX   float32
			pbW   float32
		}{
			{1.25, 2032, 25},
			{1.75, 2032, 25},
		} {
			vTrack := Rect{X: tc.pbX + tc.pbW - scrollbarTrackWidth, Y: 0, Width: scrollbarTrackWidth, Height: 100}
			g := buildScrollbarAxisGeom(scrollbarVertical, vTrack, 100, 0, 300, 0, tc.scale, 0, 0, false)
			phys := [4]float32{g.localPhysRect.X, g.localPhysRect.Y, g.localPhysRect.Width, g.localPhysRect.Height}
			log := [4]float32{g.winThumbRect.X, g.winThumbRect.Y, g.winThumbRect.Width, g.winThumbRect.Height}
			for i := range 4 {
				if math.Round(float64(log[i])*float64(tc.scale)) != float64(phys[i]) {
					t.Fatalf("scale=%v comp %d: round(%v*%v) != %v", tc.scale, i, log[i], tc.scale, phys[i])
				}
				ulp := math.Abs(float64(math.Nextafter32(log[i], float32(math.Inf(1)))) - float64(log[i]))
				err := math.Abs(float64(log[i])*float64(tc.scale) - float64(phys[i]))
				if err > 0.5*ulp*float64(tc.scale)+1e-9 {
					t.Fatalf("scale=%v comp %d: err=%g exceeds 0.5-ULP bound %g", tc.scale, i, err, 0.5*ulp*float64(tc.scale))
				}
			}
		}

		// Codex P1-4: bit-exact isomorphism between shiftLocalRectByAncestors and shiftRectToWindowCoords
		// under two nested scrollable ancestors at s=1.25 with offset=0.5.
		a1Ctrl, a2Ctrl := NewScrollController(), NewScrollController()
		leafRef := NewRef()
		hcIso := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal, Controller: a1Ctrl,
			Child: Div().Style(NewStyle().Width(400).Height(120).Build()).Children(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal, Controller: a2Ctrl,
					Child: Div().Style(NewStyle().Width(400).Height(100).PaddingLeft(2).Build()).Children(
						Div().Ref(leafRef).Style(NewStyle().Width(40).Height(40).Build()),
					),
				}).Style(NewStyle().Width(100).Height(100).Build()),
			),
		}).Style(NewStyle().Width(120).Height(120).Build()), 200, 200, 1.25, nil)
		hcIso.Run(func(any) {
			cx := hcIso.win.pipeline.tree.baseCx()
			a1Ctrl.ScrollToX(cx, 0.5, ScrollOptions{})
			a2Ctrl.ScrollToX(cx, 0.5, ScrollOptions{})
		})
		nA1 := hcIso.win.pipeline.tree.arena.resolve(a1Ctrl.NodeID())
		nA2 := hcIso.win.pipeline.tree.arena.resolve(a2Ctrl.NodeID())
		nLeaf := hcIso.win.pipeline.tree.arena.resolve(leafRef.NodeID())
		shifts := []Point{nA1.scrollCold().presentedScrollShift(1.25), nA2.scrollCold().presentedScrollShift(1.25)}
		gotStack := shiftLocalRectByAncestors(nLeaf.bounds, shifts)
		wantShift := shiftRectToWindowCoords(hcIso.win.pipeline.tree, nLeaf, nLeaf.bounds)
		if gotStack != wantShift {
			t.Fatalf("scrollShiftStack bit mismatch: got %+v, want %+v", gotStack, wantShift)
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

	t.Run("hide_autohide_false_then_true_show_rebuilds_via_visualStale", func(t *testing.T) {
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
		if !hc.win.pipeline.render.visualStale {
			t.Fatal("expected render.visualStale=true while hidden")
		}
		// show() without painting, hide() again, then show() again -> must STILL wake and rebuild!
		wakes = 0
		hc.win.show()
		if wakes == 0 || !hc.win.pipeline.render.visualStale {
			t.Fatalf("first show() without frame must wake and retain visualStale: wakes=%d visualStale=%v", wakes, hc.win.pipeline.render.visualStale)
		}
		hc.win.hide()
		wakes = 0
		hc.win.show()
		if wakes == 0 {
			t.Fatal("second show() must still wake until render.swap() clears visualStale")
		}
		hc.Frame()
		if hc.win.pipeline.render.visualStale || len(hc.win.scroll.autoHideTracked) != 1 {
			t.Fatalf("after repaint: visualStale=%v tracked=%v", hc.win.pipeline.render.visualStale, hc.win.scroll.autoHideTracked)
		}
		if _, ok := hc.win.timers.hasScrollbarIdleTimerAt(); !ok {
			t.Fatal("expected idle timer re-armed after rebuild repaint")
		}
	})

	t.Run("hide_autohide_true_to_false_show_and_setActive_wake_and_repaint", func(t *testing.T) {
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
		// Fade fully to Hidden so turning autoHide off while hidden requires an actual repaint to show scrollbars.
		hc.Advance(scrollbarIdleDelay + LightTheme().DurationSlow + 50*time.Millisecond)
		sc := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID()).scrollCold()
		if sc.scrollbar[scrollbarVertical].phase != scrollbarPhaseHidden {
			t.Fatalf("expected Hidden before hide(), got %v", sc.scrollbar[scrollbarVertical].phase)
		}
		// Plain hide->show without policy change must NOT spuriously wake.
		hc.win.hide()
		wakes = 0
		hc.win.show()
		if wakes != 0 {
			t.Fatalf("plain hide->show without autoHide change should wake 0 times, got %d", wakes)
		}
		// Hide -> toggle autoHide true -> false while hidden.
		hc.win.hide()
		hc.win.app.setScrollbarAutoHide(false)
		if !hc.win.pipeline.render.visualStale {
			t.Fatal("expected render.visualStale=true on hidden true->false transition")
		}
		// First show() without repaint must wake and retain visualStale across another hide->show.
		wakes = 0
		hc.win.show()
		if wakes == 0 || !hc.win.pipeline.render.visualStale {
			t.Fatalf("first show() after hidden true->false must wake & retain visualStale: wakes=%d visualStale=%v", wakes, hc.win.pipeline.render.visualStale)
		}
		hc.win.hide()
		wakes = 0
		hc.win.show()
		if wakes == 0 {
			t.Fatal("second show() must still wake until render.swap() clears visualStale")
		}
		hc.Frame()
		if hc.win.pipeline.render.visualStale {
			t.Fatal("expected render.visualStale=false after repaint")
		}
		if sc.scrollbar[scrollbarVertical].phase != scrollbarPhaseVisible || sc.scrollbar[scrollbarVertical].lastOpacity != 1 {
			t.Fatalf("expected always-visible scrollbar after repaint, got phase=%v opacity=%v", sc.scrollbar[scrollbarVertical].phase, sc.scrollbar[scrollbarVertical].lastOpacity)
		}
		if len(hc.win.pipeline.render.presentedScrollbars().axes) != 1 {
			t.Fatalf("expected visible scrollbar axis in presented snapshot, got %+v", hc.win.pipeline.render.presentedScrollbars().axes)
		}
		// Subsequent plain hide->show with no policy change still wakes 0 times.
		hc.win.hide()
		wakes = 0
		hc.win.show()
		if wakes != 0 {
			t.Fatalf("post-repaint plain hide->show should wake 0 times, got %d", wakes)
		}
		// setActive(false) -> toggle autoHide while inactive without repainting -> setActive(true) wakes once.
		hc.win.setActive(false)
		hc.win.app.setScrollbarAutoHide(true)
		wakes = 0
		hc.win.setActive(true)
		if wakes != 1 {
			t.Fatalf("setActive(true) with stale visual state must wake once, got %d", wakes)
		}
		hc.Frame()
	})

	t.Run("setScrollbarAutoHide_two_pass_snapshot_close_sibling_safe", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		t.Cleanup(app.closeApp)
		makeWin := func() *headlessCore {
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App:                  app,
				Root:                 ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Child: Div().Style(NewStyle().Width(100).Height(300).Build())}).Style(NewStyle().Width(100).Height(100).Build()),
				Width:                120,
				Height:               120,
				Scale:                1,
				ManualClock:          true,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			t.Cleanup(hc.Close)
			hc.Frame()
			return hc
		}
		hc1 := makeWin()
		hc2 := makeWin()
		hc3 := makeWin()

		w2Wakes, w3Wakes := 0, 0
		w2StaleBeforeWake := false
		closedFirst := false
		hc1.win.setOnNeedsFrame(func() {
			if !closedFirst {
				closedFirst = true
				// Pass 1 must have completed pure visualStale updates across all siblings before Pass 2 wakes.
				w2StaleBeforeWake = hc2.win.pipeline.render.visualStale
				hc1.Close()
				hc3.Close()
			}
		})
		hc2.win.setOnNeedsFrame(func() { w2Wakes++ })
		hc3.win.setOnNeedsFrame(func() { w3Wakes++ })

		app.setScrollbarAutoHide(true)
		if !closedFirst || !hc1.win.closed || !hc3.win.closed {
			t.Fatal("expected hc1 and hc3 to close inside setScrollbarAutoHide Pass 2 callback")
		}
		if !w2StaleBeforeWake {
			t.Fatal("Pass 1 must mark all windows visualStale before any Pass 2 onNeedsFrame callback runs")
		}
		if w2Wakes == 0 {
			t.Fatal("closing first window inside setScrollbarAutoHide callback skipped waking live second window")
		}
		if w3Wakes != 0 {
			t.Fatalf("Pass 2 must re-check liveness and skip closed hc3: w3Wakes=%d", w3Wakes)
		}
		hc2.Frame()
	})

	t.Run("fadein_deadline_before_fadeend_and_late_flash_does_not_shorten_fadeout", func(t *testing.T) {
		t.Parallel()
		// 1. FadeIn with DurationFast (1200ms) > scrollbarIdleDelay (800ms):
		// hitting deadline < fadeEnd must transition smoothly to FadeOut from alphaAtDL (< 1).
		ctrl1 := NewScrollController()
		hc1 := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl1,
			Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, 1, nil)
		th1 := LightTheme()
		th1.DurationFast = 1200 * time.Millisecond
		th1.DurationSlow = 400 * time.Millisecond
		hc1.win.app.SetTheme(th1)
		hc1.win.app.setScrollbarAutoHide(true)
		hc1.Frame()
		// Let initial Visible fade completely to Hidden.
		hc1.Advance(scrollbarIdleDelay + th1.DurationSlow + 50*time.Millisecond)
		sc1 := hc1.win.pipeline.tree.arena.resolve(ctrl1.NodeID()).scrollCold()
		if sc1.scrollbar[scrollbarVertical].phase != scrollbarPhaseHidden {
			t.Fatalf("expected Hidden before slow FadeIn trigger, got %v", sc1.scrollbar[scrollbarVertical].phase)
		}
		// Trigger FadeIn via scroll displacement (fadeEnd = t0 + 1200ms, deadline = t0 + 800ms).
		hc1.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 40})
		hc1.Frame()
		if sc1.scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeIn {
			t.Fatalf("expected FadeIn after scroll from Hidden, got %v", sc1.scrollbar[scrollbarVertical].phase)
		}
		// Mid-FadeIn at +400ms.
		hc1.win.pipeline.now = hc1.win.pipeline.now.Add(400 * time.Millisecond)
		hc1.Frame()
		if sc1.scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeIn {
			t.Fatalf("expected still FadeIn at +400ms, got %v", sc1.scrollbar[scrollbarVertical].phase)
		}
		// Jump to +900ms (past deadline=800ms, before fadeEnd=1200ms): must hit FadeIn->FadeOut branch smoothly!
		hc1.win.pipeline.now = hc1.win.pipeline.now.Add(500 * time.Millisecond)
		hc1.Frame()
		st1 := sc1.scrollbar[scrollbarVertical]
		if st1.phase != scrollbarPhaseFadeOut || st1.fadeFrom <= 0 || st1.fadeFrom >= 1 || st1.lastOpacity >= st1.fadeFrom {
			t.Fatalf("expected smooth FadeIn->FadeOut transition from alphaAtDL<1, got %+v", st1)
		}

		// 2. Late FlashScrollbars during FadeOut with flashDL+durSlow <= st.fadeEnd must NOT shorten FadeOut.
		ctrl2 := NewScrollController()
		hc2 := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl2,
			Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, 1, nil)
		thLong := LightTheme()
		thLong.DurationSlow = 1000 * time.Millisecond
		hc2.win.app.SetTheme(thLong)
		hc2.win.app.setScrollbarAutoHide(true)
		hc2.Frame()
		t0 := hc2.win.pipeline.now
		// Enter FadeOut at t0+850ms -> fadeStart = t0+800ms, fadeEnd = t0+1800ms.
		hc2.win.pipeline.now = t0.Add(850 * time.Millisecond)
		hc2.Frame()
		sc2 := hc2.win.pipeline.tree.arena.resolve(ctrl2.NodeID()).scrollCold()
		origFadeEnd := sc2.scrollbar[scrollbarVertical].fadeEnd
		if sc2.scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut || !origFadeEnd.Equal(t0.Add(1800*time.Millisecond)) {
			t.Fatalf("expected FadeOut ending at t0+1800ms, got phase=%v fadeEnd=%v (t0=%v)", sc2.scrollbar[scrollbarVertical].phase, origFadeEnd, t0)
		}
		// Enqueue FlashScrollbars at t0+850ms (flashDL = t0+1650ms) without painting yet, then shorten DurationSlow to 100ms
		// (flashDL + durSlow = t0+1750ms <= origFadeEnd = t0+1800ms) and paint at t0+1700ms (late flash!).
		ctrl2.FlashScrollbars(hc2.win.pipeline.tree.baseCx())
		thShort := LightTheme()
		thShort.DurationSlow = 100 * time.Millisecond
		hc2.win.app.SetTheme(thShort)
		hc2.win.pipeline.now = t0.Add(1700 * time.Millisecond)
		hc2.Frame()
		st2 := sc2.scrollbar[scrollbarVertical]
		if st2.phase != scrollbarPhaseFadeOut || !st2.fadeEnd.Equal(origFadeEnd) {
			t.Fatalf("late flash with flashDL+durSlow<=fadeEnd shortened FadeOut: got phase=%v fadeEnd=%v want %v", st2.phase, st2.fadeEnd, origFadeEnd)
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
		hc5.win.pipeline.rollbackScrollFrameMutations(st, nil)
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

func TestScrollbarAutoHideHoldReleaseAndMultiContainerDeadlines(t *testing.T) {
	t.Parallel()

	t.Run("always_and_explicit_visible_hover_shrink_back_on_hide_show_and_setActive", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			autoHide bool
			vis      ScrollbarVisibility
		}{
			{"always_mode", false, ScrollbarVisibilityAutomatic},
			{"explicit_visible_under_autohide", true, ScrollbarVisibilityVisible},
		} {
			ctrl := NewScrollController()
			wakes := 0
			hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ScrollbarY: tc.vis,
				Child:      Div().Style(NewStyle().Width(100).Height(400).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build()), 150, 150, 1, &wakes)
			if tc.autoHide {
				hc.win.app.setScrollbarAutoHide(true)
				hc.Frame()
			}
			// Rest width = 5px.
			if w0 := sceneQuads(hc)[0].Bounds.W; w0 != scrollbarRestThumbWidth {
				t.Fatalf("%s rest width = %v, want %v", tc.name, w0, scrollbarRestThumbWidth)
			}
			// Hover track -> widens to 8px and sets wasHeld=true (Codex P1-1).
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 20))
			hc.Frame()
			if w1 := sceneQuads(hc)[0].Bounds.W; w1 != scrollbarActiveThumbWidth {
				t.Fatalf("%s hovered width = %v, want %v", tc.name, w1, scrollbarActiveThumbWidth)
			}
			// hide() must record releasedAt without extra wake (Codex P1-4); show() must shrink back to 5px (Neon P1-2).
			wakes = 0
			hc.win.hide()
			if wakes != 0 {
				t.Fatalf("%s hide() while hovered woke %d times, want 0", tc.name, wakes)
			}
			hc.win.show()
			hc.Frame()
			if w2 := sceneQuads(hc)[0].Bounds.W; w2 != scrollbarRestThumbWidth {
				t.Fatalf("%s after hide->show width = %v, want %v", tc.name, w2, scrollbarRestThumbWidth)
			}
			// Stationary 5px hide->show causes 0 wakes.
			wakes = 0
			hc.win.hide()
			hc.win.show()
			if wakes != 0 {
				t.Fatalf("%s stationary hide->show woke %d times, want 0", tc.name, wakes)
			}
			// Repeat for setActive(false)->setActive(true).
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 20))
			hc.Frame()
			if sceneQuads(hc)[0].Bounds.W != scrollbarActiveThumbWidth {
				t.Fatalf("%s expected 8px before deactivate", tc.name)
			}
			hc.win.setActive(false)
			hc.win.setActive(true)
			hc.Frame()
			if w3 := sceneQuads(hc)[0].Bounds.W; w3 != scrollbarRestThumbWidth {
				t.Fatalf("%s after setActive(false->true) width = %v, want %v", tc.name, w3, scrollbarRestThumbWidth)
			}
		}
	})

	t.Run("autohide_unexpired_hide_show_shrinks_and_real_releasedAt_multi_container_scan", func(t *testing.T) {
		t.Parallel()
		c1, c2 := NewScrollController(), NewScrollController()
		root := Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c1, Child: Div().Style(NewStyle().Width(80).Height(300).Build())}).Style(NewStyle().Width(80).Height(60).Build()),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c2, Child: Div().Style(NewStyle().Width(80).Height(300).Build())}).Style(NewStyle().Width(80).Height(60).Build()),
		)
		hc := newScrollbarTestHeadless(t, root, 150, 200, 1, nil)
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		// Hover c2 (bottom ScrollView at Y=[60..120]) so c2 is held (8px, no deadline while held).
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 75, 70))
		hc.Frame()
		// Advance 400ms (c1 deadline is t0+800ms), then move pointer off c2 so c2 records releasedAt = t0+400ms
		// WITHOUT painting yet (c2 is in pendingReleaseNodes with deadline t0+1200ms).
		hc.Advance(400 * time.Millisecond)
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 10, 10))
		// Advance 400ms to t0+800ms: c1 timer fires -> reconcileDueScrollbarTimers runs scanScrollbarAutoHideDeadlines,
		// which MUST dirty c1 AND preserve c2's future t0+1200ms deadline from pendingReleaseNodes (Neon P2-1)!
		hc.win.pipeline.now = hc.win.pipeline.now.Add(400 * time.Millisecond)
		hc.win.reconcileDueScrollbarTimers(hc.win.pipeline.now)
		n1 := hc.win.pipeline.tree.arena.resolve(c1.NodeID())
		if n1.dirty&dirtyPaint == 0 {
			t.Fatal("expected c1 marked dirtyPaint at t0+800ms")
		}
		nextAt, ok := hc.win.timers.hasScrollbarIdleTimerAt()
		wantC2DL := hc.win.pipeline.now.Add(400 * time.Millisecond)
		if !ok || !nextAt.Equal(wantC2DL) {
			t.Fatalf("c2 pendingRelease deadline lost: ok=%v nextAt=%v want=%v", ok, nextAt, wantC2DL)
		}
		// Now paint c2 at t0+800ms: c2 uses real releasedAt (t0+400ms), so its committed deadline is t0+1200ms!
		hc.Frame()
		n2 := hc.win.pipeline.tree.arena.resolve(c2.NodeID())
		if !n2.scrollCold().scrollbar[scrollbarVertical].deadline.Equal(wantC2DL) {
			t.Fatalf("c2 committed deadline = %v, want real releasedAt+800ms %v", n2.scrollCold().scrollbar[scrollbarVertical].deadline, wantC2DL)
		}
		// Hover c2 again, hide(), advance 300ms (< 800ms), show() -> shrinks to 5px & retains remaining 500ms timer.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 75, 70))
		hc.Frame()
		hc.win.hide()
		hc.win.pipeline.now = hc.win.pipeline.now.Add(300 * time.Millisecond)
		hc.win.show()
		hc.Frame()
		if !n2.scrollCold().scrollbar[scrollbarVertical].hasDeadline {
			t.Fatal("expected remaining 500ms deadline preserved after unexpired hide->show")
		}
		// DurationFast==0 during FadeOut + hover (held entry) immediately converges Visible (Codex P2-1).
		zeroFast := LightTheme()
		zeroFast.DurationFast = 0
		hc.win.app.SetTheme(zeroFast)
		hc.Advance(600 * time.Millisecond)
		hc.Frame()
		if n2.scrollCold().scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut {
			t.Fatalf("expected FadeOut before held convergence test, got %+v", n2.scrollCold().scrollbar[scrollbarVertical])
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 75, 70))
		hc.Frame()
		st2 := n2.scrollCold().scrollbar[scrollbarVertical]
		if st2.phase != scrollbarPhaseVisible || st2.lastOpacity != 1 || !st2.wasHeld {
			t.Fatalf("DurationFast==0 FadeOut hover did not converge Visible: %+v", st2)
		}
	})
}

func TestScrollbarPresentedSnapshotIsomorphismOrderingD4260AndCursor(t *testing.T) {
	t.Parallel()

	t.Run("pre_interrupt_bound_effect_abort_modal_and_unbound_bidirectional", func(t *testing.T) {
		t.Parallel()
		// (a) Bound ScrollTo queued -> PointerDown on scrollbar thumb tombstones it, settles false once, keeps startOffset=0.
		ctrl := NewScrollController()
		hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 150, 150, 1, nil)
		settled := []bool{}
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 250, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
		})
		// Thumb is at X=[90..100], Y=[0..24] (ratio=0, height=24). Press inside 10px band.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 91, 10))
		if ctrl.Offset().Y != 0 || !hc.win.scroll.drag.active() || hc.win.scroll.drag.startOffset != 0 {
			t.Fatalf("bound pre-interrupt leaked offset: offset=%v drag=%+v", ctrl.Offset(), hc.win.scroll.drag)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 91, 10))
		hc.Settle()
		if !slices.Equal(settled, []bool{false}) || ctrl.Offset().Y != 0 {
			t.Fatalf("bound pre-interrupt settlement=%v offset=%v, want [false] / 0", settled, ctrl.Offset().Y)
		}

		// (b) Effect-queued ScrollTo intercepted at prepareDiscreteInput:488 after drainAppWork.
		trigEff := NewState(false)
		ctrlEff := NewScrollController()
		effSettled := []bool{}
		rootEff := Mount(func(ic *InitContext) *sbRenderComp {
			Effect(ic, func(ecx *Cx) func() {
				if trigEff.Get(ecx) {
					ctrlEff.ScrollToY(ecx, 200, ScrollOptions{
						OnSettled: func(_ *Cx, ok bool) { effSettled = append(effSettled, ok) },
					})
				}
				return nil
			})
			return &sbRenderComp{render: func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrlEff,
					Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build())
			}}
		})
		hcEff := newScrollbarTestHeadless(t, rootEff, 150, 150, 1, nil)
		trigEff.Set(true)
		// Immediately click thumb before Frame(): prepareDiscreteInput drains Effect -> preInterrupt intercepts!
		hcEff.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		hcEff.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
		hcEff.Settle()
		if ctrlEff.Offset().Y != 0 || !slices.Equal(effSettled, []bool{false}) {
			t.Fatalf("Effect-queued ScrollTo not intercepted: offset=%v settled=%v", ctrlEff.Offset().Y, effSettled)
		}

		// (c) Effect calling win.hide() aborts PointerDown at L485 BEFORE L488 -> pre-existing ScrollTo MUST NOT be killed!
		hideTrig := NewState(false)
		ctrlHide := NewScrollController()
		hideSettled := []bool{}
		var hcHide *headlessCore
		rootHide := Mount(func(ic *InitContext) *sbRenderComp {
			Effect(ic, func(ecx *Cx) func() {
				if hideTrig.Get(ecx) {
					hcHide.win.hide()
				}
				return nil
			})
			return &sbRenderComp{render: func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrlHide,
					Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build())
			}}
		})
		hcHide = newScrollbarTestHeadless(t, rootHide, 150, 150, 1, nil)
		ctrlHide.ScrollToY(hcHide.win.pipeline.tree.baseCx(), 180, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { hideSettled = append(hideSettled, ok) },
		})
		hideTrig.Set(true)
		hcHide.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		hcHide.win.show()
		hcHide.Settle()
		if ctrlHide.Offset().Y != 180 || !slices.Equal(hideSettled, []bool{true}) {
			t.Fatalf("aborted Down via Effect hide() wrongly killed ScrollTo: offset=%v settled=%v", ctrlHide.Offset().Y, hideSettled)
		}

		// (d) Unbound Ref.ScrollIntoView + ScrollController.ScrollTo bidirectional order + FlashScrollbars exemption (Codex P0-2).
		showLate := NewState(false)
		lateCtrl := NewScrollController()
		lateRef := NewRef()
		rootUnbound := Func(func(cx *Cx) Element {
			var extra Element
			if showLate.Get(cx) {
				extra = Div().Ref(lateRef).Style(NewStyle().Width(50).Height(20).MarginTop(300).Build())
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: lateCtrl,
				Child:      Column(Div().Style(NewStyle().Width(100).Height(500).Build()), extra),
			}).Style(NewStyle().Width(100).Height(100).Build())
		})
		hcUnb := newScrollbarTestHeadless(t, rootUnbound, 150, 150, 1, nil)
		hcUnb.win.app.setScrollbarAutoHide(true)
		hcUnb.Frame()
		// Order 1: unbound Ref.ScrollIntoView queued BEFORE PointerDown on thumb -> preInterruptTarget blocks it, FlashScrollbars exempted!
		unbSettled := []bool{}
		showLate.Set(true)
		lateRef.ScrollIntoView(hcUnb.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { unbSettled = append(unbSettled, ok) },
		})
		lateCtrl.FlashScrollbars(hcUnb.win.pipeline.tree.baseCx())
		hcUnb.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		// Order 2: while drag is active, queue another ScrollTo -> activeScrollbarDrag blocks it too.
		lateCtrl.ScrollToY(hcUnb.win.pipeline.tree.baseCx(), 220, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { unbSettled = append(unbSettled, ok) },
		})
		hcUnb.Frame()
		hcUnb.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
		hcUnb.Settle()
		if lateCtrl.Offset().Y != 0 || !slices.Equal(unbSettled, []bool{false, false}) {
			t.Fatalf("unbound bidirectional blocking failed: offset=%v settled=%v", lateCtrl.Offset().Y, unbSettled)
		}

		// (e) Modal overlay consuming outside click must NOT pre-interrupt background ScrollTo.
		showModal := NewState(true)
		modalCtrl := NewScrollController()
		modalSettled := []bool{}
		hcMod := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
			var ov Element
			if showModal.Get(cx) {
				ov = Overlay(OverlaySpec{
					Modal: true,
					OnDismiss: func(*Cx) {
						showModal.Set(false)
					},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(40).Build())
					},
				})
			}
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: modalCtrl,
					Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build()),
				ov,
			)
		}), 150, 150, 1, nil)
		modalCtrl.ScrollToY(hcMod.win.pipeline.tree.baseCx(), 150, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { modalSettled = append(modalSettled, ok) },
		})
		hcMod.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		hcMod.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
		hcMod.Settle()
		if modalCtrl.Offset().Y != 150 || !slices.Equal(modalSettled, []bool{true}) {
			t.Fatalf("modal outside-click wrongly interrupted background ScrollTo: offset=%v settled=%v", modalCtrl.Offset().Y, modalSettled)
		}
	})

	t.Run("thumb_band_10px_trackspan0_disabled_occluder_opacity0_and_cursor", func(t *testing.T) {
		t.Parallel()
		// 1. 10px thumb-band side margin (2.5px beside 5px rest thumb) starts thumb drag, NOT track paging (Neon P1-1).
		ctrl := NewScrollController()
		childClicks := 0
		childDrags := 0
		childRef := NewRef()
		hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Div().Ref(childRef).Focusable(true).Style(NewStyle().Width(100).Height(500).Cursor(CursorPointer).Build()).
				OnClick(func(*Cx) { childClicks++ }).
				OnDrag(func(*Cx, DragEvent) { childDrags++ }),
		}).Style(NewStyle().Width(100).Height(100).Build()), 150, 150, 1, nil)

		// Cursor over presented scrollbar overrides child CursorPointer with CursorDefault.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 91, 10))
		if cur, ready := resolveWindowCursor(hc.win); !ready || cur != CursorDefault {
			t.Fatalf("cursor over scrollbar = (%v, %v), want (CursorDefault, true)", cur, ready)
		}
		// Click at X=91 (left 1px inside 10px track [90..100], outside 5px capsule [92.5..97.5]) -> Thumb drag, 0 page jump, 0 child penetration (Codex P1-7).
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 91, 10))
		if hc.win.scroll.drag.mode != scrollbarDragThumb || ctrl.Offset().Y != 0 {
			t.Fatalf("10px band side click must start Thumb drag without paging: mode=%v off=%v", hc.win.scroll.drag.mode, ctrl.Offset().Y)
		}
		// Drag thumb down by 38px: trackSpan = 100 - 24 = 76, max = 400 -> delta = 38 * 400 / 76 = 200!
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 91, 48))
		if math.Abs(float64(ctrl.Offset().Y-200)) > 0.5 {
			t.Fatalf("thumb drag Y offset = %v, want 200", ctrl.Offset().Y)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 91, 48))
		if childClicks != 0 || childDrags != 0 || hc.win.focus.nodeID == childRef.NodeID() {
			t.Fatalf("scrollbar Down penetrated child: clicks=%d drags=%d focus=%v", childClicks, childDrags, hc.win.focus.nodeID)
		}
		// Track blank area click above thumb (Y=5 when thumb is around Y=38..62) pages up by 0.875*100 = 87.5 -> 200 - 87.5 = 112.5!
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 5))
		if hc.win.scroll.drag.mode != scrollbarDragTrackPage || math.Abs(float64(ctrl.Offset().Y-112.5)) > 0.5 {
			t.Fatalf("track page up = (mode=%v, off=%v), want (TrackPage, 112.5)", hc.win.scroll.drag.mode, ctrl.Offset().Y)
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 80)) // TrackPage Move is no-op
		if math.Abs(float64(ctrl.Offset().Y-112.5)) > 0.5 {
			t.Fatalf("TrackPage Move mutated offset: %v", ctrl.Offset().Y)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))

		// 2. trackSpan==0 tiny container (20px height) must NOT enter presented snapshot, must NOT steal CursorPointer,
		// and must NOT swallow outer 200x200 track paging (Neon P1-4 = Codex P1-5).
		outerCtrl := NewScrollController()
		hcTiny := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: outerCtrl,
			Child: Column(
				Div().Style(NewStyle().Width(200).Height(180).Build()),
				ScrollView(ScrollViewSpec{
					Axis:  ScrollAxisVertical,
					Child: Div().Style(NewStyle().Width(200).Height(100).Cursor(CursorPointer).Build()),
				}).Style(NewStyle().Width(200).Height(20).Build()),
				Div().Style(NewStyle().Width(200).Height(420).Build()),
			),
		}).Style(NewStyle().Width(200).Height(200).Build()), 250, 250, 1, nil)
		snap := hcTiny.win.pipeline.render.presentedScrollbars()
		if len(snap.axes) != 1 || snap.axes[0].nodeID != outerCtrl.NodeID() {
			t.Fatalf("trackSpan==0 inner scrollbar leaked into presented axes: %+v", snap.axes)
		}
		// Click overlapping area (195,190): inner trackSpan==0 scrollbar must not swallow outer downward track paging.
		hcTiny.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 195, 190))
		hcTiny.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 195, 190))
		if math.Abs(float64(outerCtrl.Offset().Y-175)) > 0.5 {
			t.Fatalf("trackSpan==0 inner scrollbar swallowed outer track paging: outer off=%v, want 175", outerCtrl.Offset().Y)
		}
		// Also test standalone 20px tiny scrollbar does not steal CursorPointer.
		hcTinyOnly := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: Div().Style(NewStyle().Width(80).Height(200).Cursor(CursorPointer).Build()),
		}).Style(NewStyle().Width(80).Height(20).Build()), 100, 100, 1, nil)
		hcTinyOnly.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 75, 10))
		if cur, _ := resolveWindowCursor(hcTinyOnly.win); cur != CursorPointer {
			t.Fatalf("trackSpan==0 capsule stole CursorPointer: got %v", cur)
		}

		// 3. Disabled sibling painted AFTER ScrollView occludes scrollbar clicks/hover/cursor (Codex P1-3),
		// AND Opacity(0) sibling also occludes scrollbar (matching hitTestNode).
		for _, tc := range []struct {
			name    string
			sibling Element
		}{
			{"disabled_sibling", Div().Disabled(true).Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Background(RGB(0x334455)).Build())},
			{"opacity0_sibling", Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Opacity(0).Build())},
		} {
			occCtrl := NewScrollController()
			hcOcc := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: occCtrl,
					Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build()),
				tc.sibling,
			), 150, 150, 1, nil)
			if _, hit := hitTestPresentedScrollbar(hcOcc.win.pipeline.render.presentedScrollbars(), Point{X: 95, Y: 50}); hit {
				t.Fatalf("%s failed to occlude scrollbar below", tc.name)
			}
			hcOcc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 50))
			if hcOcc.win.scroll.drag.active() || occCtrl.Offset().Y != 0 {
				t.Fatalf("%s leaked click to occluded scrollbar", tc.name)
			}
			hcOcc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 50))
		}
	})

	t.Run("double_buffer_reset_single_owner_touch_cancel_retire_and_capture", func(t *testing.T) {
		t.Parallel()
		// 1. 3 consecutive frames produce no duplicate axes; root==nil resets presented snapshot (Neon P1-2 = Codex P1-2).
		show := NewState(true)
		vis := NewState(ScrollbarVisibilityVisible)
		ctrl := NewScrollController()
		hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return nil
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ScrollbarY: vis.Get(cx),
				Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build())
		}), 150, 150, 1, nil)
		for range 3 {
			hc.win.pipeline.render.visualStale = true
			hc.Frame()
			if nAxes := len(hc.win.pipeline.render.presentedScrollbars().axes); nAxes != 1 {
				t.Fatalf("repeated frame accumulated duplicate axes: got %d", nAxes)
			}
		}

		// 2. Single drag owner: Touch A owns drag, Touch B Down does NOT steal drag, Touch A finishes drag (Codex P1-6).
		touchA := PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 10}}
		touchB := PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 2, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 60}}
		hc.win.sendPointer(touchA)
		hc.win.sendPointer(touchB)
		if hc.win.scroll.drag.pointerID != 1 || hc.win.scroll.drag.mode != scrollbarDragThumb {
			t.Fatalf("Touch B stole Touch A drag owner: %+v", hc.win.scroll.drag)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 1, Position: Point{X: 95, Y: 29}})
		if ctrl.Offset().Y <= 0 {
			t.Fatalf("Touch A drag failed after Touch B press: offset=%v", ctrl.Offset().Y)
		}
		// Touch A single-button cancel ends drag cleanly (Neon P1-3).
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerTouch, PointerID: 1, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 29}})
		if hc.win.scroll.drag.active() {
			t.Fatal("Touch single-button cancel left drag stuck")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 2, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 60}})

		// 3. Mouse single-button cancel on-track (retains 8px hover seamlessly) & off-track (shrinks to 5px, subsequent Move doesn't scroll).
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 29))
		if !hc.win.scroll.drag.active() {
			t.Fatal("expected mouse drag active")
		}
		hc.win.sendPointer(mouseEv(PointerCancel, PointerButtonPrimary, 95, 29))
		if hc.win.scroll.drag.active() || hc.win.scroll.hover.target.nodeID != ctrl.NodeID() {
			t.Fatalf("on-track single-button cancel should seamlessly keep hover: drag=%+v hover=%+v", hc.win.scroll.drag, hc.win.scroll.hover)
		}
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 29))
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 50))
		offBeforeCancel := ctrl.Offset().Y
		hc.win.sendPointer(mouseEv(PointerCancel, PointerButtonPrimary, 20, 50))
		if hc.win.scroll.drag.active() || hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("off-track single-button cancel must clear drag & hover: drag=%+v hover=%+v", hc.win.scroll.drag, hc.win.scroll.hover)
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 80))
		if ctrl.Offset().Y != offBeforeCancel {
			t.Fatalf("Move after single-button cancel kept scrolling: %v -> %v", offBeforeCancel, ctrl.Offset().Y)
		}

		// 4. handleLeave independently clears hover even when hoverChain is empty; retireScrollbarTargets retires drag when switching to Hidden (Codex P1-3).
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 29))
		hc.win.input.hoverChain = hc.win.input.hoverChain[:0]
		hc.win.sendPointer(mouseEv(PointerLeave, PointerButtonNone, 95, 29))
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatal("handleLeave failed to clear scrollbar hover when hoverChain was empty")
		}
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 29))
		if !hc.win.scroll.drag.active() {
			t.Fatal("expected drag active before switching to Hidden")
		}
		vis.Set(ScrollbarVisibilityHidden)
		hc.Frame()
		if hc.win.scroll.drag.active() {
			t.Fatal("retireScrollbarTargets must retire scrollbar-only drag when switching to Hidden")
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 29))

		// 5. root == nil clears presented snapshot completely.
		vis.Set(ScrollbarVisibilityVisible)
		hc.Frame()
		show.Set(false)
		hc.Frame()
		if len(hc.win.pipeline.render.presentedScrollbars().axes) != 0 {
			t.Fatalf("root==nil leaked presented axes: %+v", hc.win.pipeline.render.presentedScrollbars().axes)
		}
		if _, hit := hitTestPresentedScrollbar(hc.win.pipeline.render.presentedScrollbars(), Point{X: 95, Y: 50}); hit {
			t.Fatal("root==nil still hit presented scrollbar")
		}
	})

	t.Run("rtl_horizontal_drag_and_page_and_capture_hover_suppression", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		capRef := NewRef()
		var savedCap CaptureHandle
		hc := newScrollbarTestHeadless(t, Column(
			Div().Ref(capRef).Style(NewStyle().Width(50).Height(30).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					savedCap = cx.CapturePointer(capRef.NodeID(), ev.PointerID, nil)
				}
				return true
			}),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: ctrl,
				Child:      Div().Style(NewStyle().Width(500).Height(60).Build()),
			}).Style(NewStyle().Width(100).Height(60).LayoutDirection(LayoutDirectionRightToLeft).Build()),
		), 120, 120, 1, nil)

		// RTL horizontal: offset starts at 0 (max.X = 0, min.X = -400), thumb is on the RIGHT end of [20..120], Y=[80..90].
		ax := hc.win.pipeline.render.presentedScrollbars().axes[0]
		// Page left (click left of thumb): offset becomes -87.5.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, ax.winHitRect.X+5, ax.winHitRect.Y+5))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, ax.winHitRect.X+5, ax.winHitRect.Y+5))
		if math.Abs(float64(ctrl.Offset().X+87.5)) > 0.5 {
			t.Fatalf("RTL horizontal page-left offset = %v, want -87.5", ctrl.Offset().X)
		}
		hc.Frame()
		// Capture clears hover, releasePointer re-evaluates hover when pointer rests over scrollbar.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !savedCap.Valid() {
			t.Fatal("expected valid capture handle")
		}
		ax2 := hc.win.pipeline.render.presentedScrollbars().axes[0]
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, ax2.winHitRect.X+5, ax2.winHitRect.Y+5))
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatal("active capture must suppress scrollbar hover")
		}
		hc.win.releasePointer(savedCap)
		if hc.win.scroll.hover.target.nodeID != ctrl.NodeID() {
			t.Fatalf("releasePointer failed to re-evaluate scrollbar hover: %+v", hc.win.scroll.hover)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, ax2.winHitRect.X+5, ax2.winHitRect.Y+5))

		// LTR horizontal thumb drag + positive right track paging + vertical positive downward track paging.
		hCtrl := NewScrollController()
		hcH := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: hCtrl,
			Child:      Div().Style(NewStyle().Width(500).Height(100).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, 1, nil)
		// Positive right track paging (thumb is at X=0..24, click X=80, Y=95): offset.X -> 87.5.
		hcH.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 80, 95))
		hcH.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 80, 95))
		if math.Abs(float64(hCtrl.Offset().X-87.5)) > 0.5 {
			t.Fatalf("LTR horizontal page-right offset = %v, want 87.5", hCtrl.Offset().X)
		}
		hcH.Frame()
		// Horizontal thumb drag: thumb starts near X=16.6..40.6, drag by +38px (half of trackSpan=76 -> +200).
		hAx := hcH.win.pipeline.render.presentedScrollbars().axes[0]
		startX := hAx.winThumbRect.X + hAx.winThumbRect.Width/2
		startY := hAx.winHitRect.Y + hAx.winHitRect.Height/2
		beforeX := hCtrl.Offset().X
		hcH.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, startX, startY))
		if hcH.win.scroll.drag.mode != scrollbarDragThumb || hcH.win.scroll.drag.target.axis != scrollbarHorizontal {
			t.Fatalf("expected horizontal thumb drag, got %+v", hcH.win.scroll.drag)
		}
		hcH.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, startX+38, startY))
		if math.Abs(float64(hCtrl.Offset().X-(beforeX+200))) > 1.0 {
			t.Fatalf("horizontal thumb drag offset = %v, want ~%v", hCtrl.Offset().X, beforeX+200)
		}
		hcH.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, startX+38, startY))
		hcH.Frame()

		// Vertical positive downward track paging (thumb at Y=0..24, click X=95, Y=80): offset.Y -> 87.5.
		vCtrl := NewScrollController()
		hcV := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: vCtrl,
			Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, 1, nil)
		hcV.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
		hcV.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
		if math.Abs(float64(vCtrl.Offset().Y-87.5)) > 0.5 {
			t.Fatalf("vertical page-down offset = %v, want 87.5", vCtrl.Offset().Y)
		}
		hcV.Frame()
	})
	t.Run("nested_ordering_candidate_better_inset_clip_textlink_opacity0_and_fallback", func(t *testing.T) {
		t.Parallel()
		// 1. Direct candidate priority rules (1: visible thumb > blank/hidden; 2: outer thumb > inner thumb;
		// 3: inner blank > outer blank; 4: same-node vertical > horizontal).
		innerThumb := scrollbarHitCandidate{nodeID: 1, axis: scrollbarVertical, paintOrder: 1, visible: true, inThumb: true}
		outerThumb := scrollbarHitCandidate{nodeID: 2, axis: scrollbarVertical, paintOrder: 2, visible: true, inThumb: true}
		innerBlank := scrollbarHitCandidate{nodeID: 1, axis: scrollbarVertical, paintOrder: 1, visible: true, inThumb: false}
		outerBlank := scrollbarHitCandidate{nodeID: 2, axis: scrollbarVertical, paintOrder: 2, visible: true, inThumb: false}
		sameHoriz := scrollbarHitCandidate{nodeID: 1, axis: scrollbarHorizontal, paintOrder: 1, visible: true, inThumb: true}
		if !scrollbarCandidateBetter(innerThumb, outerBlank) || scrollbarCandidateBetter(outerBlank, innerThumb) {
			t.Fatal("rule 1 failed: visible thumb must beat blank track")
		}
		if !scrollbarCandidateBetter(outerThumb, innerThumb) || scrollbarCandidateBetter(innerThumb, outerThumb) {
			t.Fatal("rule 2 failed: later-painted outer thumb must beat inner thumb")
		}
		if !scrollbarCandidateBetter(innerBlank, outerBlank) || scrollbarCandidateBetter(outerBlank, innerBlank) {
			t.Fatal("rule 3 failed: earlier-painted inner blank must beat outer blank")
		}
		if !scrollbarCandidateBetter(innerThumb, sameHoriz) || scrollbarCandidateBetter(sameHoriz, innerThumb) {
			t.Fatal("rule 4 failed: same-node vertical must beat horizontal")
		}
		if scrollbarCandidateBetter(innerThumb, innerThumb) {
			t.Fatal("identical candidates must return false")
		}

		// 2. Overlapping nested ScrollViews (inner & outer right edge aligned at X=[90..100]):
		// hits both axes in hitTestPresentedScrollbar and resolveScrollbarHoverTarget.
		outerCtrl, innerCtrl := NewScrollController(), NewScrollController()
		hcNest := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis: ScrollAxisVertical, Controller: outerCtrl,
			Child: Column(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical, Controller: innerCtrl,
					Child: Div().Style(NewStyle().Width(100).Height(300).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build()),
				Div().Style(NewStyle().Width(100).Height(400).Build()),
			),
		}).Style(NewStyle().Width(100).Height(100).Border(4, RGB(0x223344)).Radius(12).Build()), 150, 150, 1, nil)
		// Inset rounded clip corner test via pointInPresentedClip + resolveScrollbarHoverTarget.
		hcNest.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 92, 50))
		if !hcNest.win.scroll.hover.target.nodeID.Valid() {
			t.Fatal("expected hover hit on nested rounded-inset ScrollView")
		}
		// Full cancel clears active drag & hover without re-evaluating hover.
		hcNest.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 92, 10))
		hcNest.win.sendPointer(mouseEv(PointerCancel, PointerButtonNone, 92, 10))
		if hcNest.win.scroll.drag.active() || hcNest.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("full cancel left scrollbar state: drag=%+v hover=%+v", hcNest.win.scroll.drag, hcNest.win.scroll.hover)
		}

		// 3. Nested Opacity(0) clipped scrollable subtree + TextLink occluders over scrollbar.
		occCtrl := NewScrollController()
		hcOcc := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical, Controller: occCtrl,
				Child: Div().Style(NewStyle().Width(100).Height(500).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build()),
			// Opacity(0) scrollable clipped wrapper containing a child + TextLink covering top half.
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: Div().Style(NewStyle().Width(40).Height(120).Build()).Children(
					Rich(Span("click").Link(func(*Cx) {})),
				),
			}).Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(50).Opacity(0).Build()),
			// Visible TextLink covering bottom half of scrollbar.
			Div().Style(NewStyle().Absolute().Left(80).Top(50).Width(40).Height(50).Build()).Children(
				Rich(Span("visible-link-cover").Link(func(*Cx) {})),
			),
		), 150, 150, 1, nil)
		if _, hit := hitTestPresentedScrollbar(hcOcc.win.pipeline.render.presentedScrollbars(), Point{X: 95, Y: 20}); hit {
			t.Fatal("Opacity(0) clipped scrollable occluder failed to occlude scrollbar")
		}
		if _, hit := hitTestPresentedScrollbar(hcOcc.win.pipeline.render.presentedScrollbars(), Point{X: 95, Y: 55}); hit {
			t.Fatal("visible TextLink occluder failed to occlude scrollbar at (95,55)")
		}

		// 4. Paint-phase ErrorBoundary fallback subtree triggers paintFallbackSubtreeTx + pushPresentedRectClip cleanly.
		fbCtrl := NewScrollController()
		hcFB := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(100).Height(100).Build()).Children(
			ErrorBoundary(
				func(*Cx) Element {
					return Canvas(func(*Painter) { panic("boom-paint-scrollbar-fallback") }).
						Style(NewStyle().Width(80).Height(80).Build())
				},
				func(error, func()) Element {
					return ScrollView(ScrollViewSpec{
						Axis: ScrollAxisVertical, Controller: fbCtrl,
						Child: Div().Style(NewStyle().Width(80).Height(300).Build()),
					}).Style(NewStyle().Width(80).Height(80).Build())
				},
			),
		), 120, 120, 1, nil)
		if len(hcFB.win.pipeline.render.presentedScrollbars().axes) != 1 {
			t.Fatalf("ErrorBoundary fallback scrollbar axes = %d, want 1", len(hcFB.win.pipeline.render.presentedScrollbars().axes))
		}
	})

	t.Run("drag_release_enter_closes_window_no_wake_degraded_move_cancel_and_chord_absorb", func(t *testing.T) {
		t.Parallel()
		// 1. Neon P1-3 counterexample: releasing a scrollbar drag over a sibling Div whose PointerEnter
		// synchronously calls hc.Close() must NOT wake the closed window or record hold release.
		var hcClose *headlessCore
		closeWakes := 0
		enterFired := false
		closeCtrl := NewScrollController()
		hcClose = newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(200).Height(120).Build()).Children(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: closeCtrl,
				Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
			}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
			Div().Style(NewStyle().Absolute().Left(100).Top(0).Width(100).Height(100).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerEnter {
						enterFired = true
						hcClose.Close()
					}
					return false
				}),
		), 220, 140, 1, &closeWakes)
		hcClose.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		hcClose.Frame()
		hcClose.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 150, 30))
		hcClose.Frame()
		closeWakes = 0
		hcClose.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 150, 30))
		if !enterFired || !hcClose.win.closed {
			t.Fatalf("expected sibling PointerEnter to close window: enterFired=%v closed=%v", enterFired, hcClose.win.closed)
		}
		if closeWakes != 0 {
			t.Fatalf("closed window received %d wake(s) during deferred finishEndedScrollbarDrag, want 0", closeWakes)
		}
		// Direct guard verification: recordScrollbarHoldRelease on closed window is a no-op.
		beforePending := len(hcClose.win.scroll.pendingReleaseNodes)
		hcClose.win.input.recordScrollbarHoldRelease(hcClose.win.pipeline.tree, scrollbarTarget{nodeID: closeCtrl.NodeID(), axis: scrollbarVertical})
		if len(hcClose.win.scroll.pendingReleaseNodes) != beforePending {
			t.Fatal("recordScrollbarHoldRelease mutated pendingReleaseNodes on closed window")
		}

		// 2. Active thumb drag degraded mid-gesture (before Frame runs retireScrollbarTargets) cancels on PointerMove,
		// AND chord button presses on the drag-owning pointer are absorbed without leaking to children.
		ctrl := NewScrollController()
		childDowns := 0
		childCtxMenus := 0
		wakes := 0
		hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Div().Style(NewStyle().Width(100).Height(500).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						childDowns++
					}
					return false
				}).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					childCtxMenus++
					return true
				}),
		}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, 1, &wakes)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		if hc.win.scroll.drag.mode != scrollbarDragThumb {
			t.Fatalf("expected active thumb drag, got %+v", hc.win.scroll.drag)
		}
		// Chord Secondary Down on the same pointer must be absorbed by handleDown while scrollbar drag is active.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 95, 10))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonSecondary, 95, 10))
		if childDowns != 0 || childCtxMenus != 0 || !hc.win.scroll.drag.active() {
			t.Fatalf("chord press during scrollbar drag leaked or broke drag: downs=%d ctx=%d active=%v", childDowns, childCtxMenus, hc.win.scroll.drag.active())
		}
		// Degrade container scroll range directly before Frame so PointerMove hits handleScrollbarDragMove -> cancelActiveScrollbarDrag.
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		n.scrollCold().max = n.scrollCold().min
		wakes = 0
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 50))
		if hc.win.scroll.drag.active() || wakes == 0 {
			t.Fatalf("expected PointerMove on degraded axis to cancelActiveScrollbarDrag and wake: active=%v wakes=%d", hc.win.scroll.drag.active(), wakes)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 50))
	})
}

func TestScrollbarAutoHideWallClock(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	wakeCh := make(chan struct{}, 64)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(100).Height(400).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
		Width:       150,
		Height:      150,
		Scale:       1,
		ManualClock: false,
	})
	t.Cleanup(hc.Close)
	hc.win.setOnNeedsFrame(func() {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	})
	fastFade := LightTheme()
	fastFade.DurationSlow = 40 * time.Millisecond
	hc.win.app.SetTheme(fastFade)
	hc.win.app.setScrollbarAutoHide(true)
	hc.Frame()

	// Wait on real wall clock for 800ms idle timer + 40ms fade-out to converge to Hidden.
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
		if n != nil && n.scrollCold().scrollbar[scrollbarVertical].phase == scrollbarPhaseHidden && !hc.Animating() {
			break
		}
		select {
		case <-wakeCh:
			hc.Frame()
		case <-ticker.C:
			hc.Frame()
		case <-deadline.C:
			n := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
			t.Fatalf("wall-clock auto-hide did not converge within 3s: st=%+v anim=%v", n.scrollCold().scrollbar[scrollbarVertical], hc.Animating())
		}
	}
}

func TestScrollbarLayeredIncrementalOracleAndNonPaintNow(t *testing.T) {
	t.Parallel()

	t.Run("dual_axis_fade_overlay_skipPaint_empty_root_and_non_paint_lastPaintNow", func(t *testing.T) {
		t.Parallel()
		showRoot := NewState(true)
		axisState := NewState(ScrollAxisBoth)
		showOv := NewState(true)
		noopCount := NewState(0)
		mainCtrl := NewScrollController()
		ovCtrl := NewScrollController()
		root := Func(func(cx *Cx) Element {
			_ = noopCount.Get(cx)
			if !showRoot.Get(cx) {
				return nil
			}
			var ov Element
			if showOv.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 110, Y: 10},
					Content: func(*Cx) Element {
						return ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: ovCtrl,
							Child:      Div().Style(NewStyle().Width(60).Height(250).Build()),
						}).Style(NewStyle().Width(60).Height(60).Build())
					},
				})
			}
			return Column(
				ScrollView(ScrollViewSpec{
					Axis:       axisState.Get(cx),
					Controller: mainCtrl,
					Child:      Div().Style(NewStyle().Width(400).Height(400).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build()),
				ov,
			)
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 root,
			Width:                200,
			Height:               200,
			Scale:                1.5,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)

		// Advance into active FadeOut on dual-axis main + overlay ScrollViews so animIDs & presentedScrollbars are non-empty.
		hc.Advance(scrollbarIdleDelay)
		hc.win.pipeline.now = hc.win.pipeline.now.Add(80 * time.Millisecond)
		hc.Frame()
		assertNoVerifyErr(t, hc)

		// Idle Oracle check after clock advances +50ms without a new Paint pass:
		// runIdleOracleCheck & VerifyIncremental sample against lastPaintNow so Oracle stays consistent.
		hc.win.pipeline.now = hc.win.pipeline.now.Add(50 * time.Millisecond)
		hc.win.pipeline.runIdleOracleCheck()
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("runIdleOracleCheck failed with advanced clock & lastPaintNow: %v", hc.win.pipeline.lastVerifyErr)
		}
		assertNoVerifyErr(t, hc)

		// skipPaint discrete flush + releasedAt hover transition + 0b11 -> 0b10 transition.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 20))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 5, 5))
		// Unpainted pendingReleaseNodes survives skipPaint flush cleanly.
		noopCount.Set(1)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 5, 5))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 5, 5))
		hc.Frame()
		assertNoVerifyErr(t, hc)

		axisState.Set(ScrollAxisVertical)
		hc.Frame()
		assertNoVerifyErr(t, hc)

		// 2 painted frames (front: 0->1->0) followed by root==nil (front->1): presentedScrollbars must be empty & Oracle clean (Neon P1-2 = Codex P1-2).
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		showRoot.Set(false)
		hc.Frame()
		if len(hc.win.pipeline.render.presentedScrollbars().axes) != 0 {
			t.Fatalf("root==nil retained stale presentedScrollbars axes: %+v", hc.win.pipeline.render.presentedScrollbars().axes)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("zero_time_oracle_4_sites_unbound_preInterruptTarget_activeDrag_monotonic_equal_and_negative_oracle", func(t *testing.T) {
		t.Parallel()
		showRef := NewState(false)
		ctrl := NewScrollController()
		ref := NewRef()
		root := Func(func(cx *Cx) Element {
			var target Element
			if showRef.Get(cx) {
				target = Div().Ref(ref).Style(NewStyle().Width(50).Height(20).MarginTop(300).Build())
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child:      Column(Div().Style(NewStyle().Width(100).Height(500).Build()), target),
			}).Style(NewStyle().Width(100).Height(100).Build())
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 root,
			Width:                150,
			Height:               150,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		// Zero time.Time{} across all four Oracle entry points (executeFramePipeline, runIdleOracleCheck, VerifyIncremental, and runSyncFrameBody below).
		hc.win.pipeline.now = time.Time{}
		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		hc.win.pipeline.runIdleOracleCheck()
		assertNoVerifyErr(t, hc)

		// Same-frame unbound Ref.ScrollIntoView + PointerDown -> verifyPreInterruptTarget Oracle parity (Codex P0-2).
		showRef.Set(true)
		ref.ScrollIntoView(hc.win.pipeline.tree.baseCx(), ScrollOptions{})
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		// Active drag + queued ScrollTo -> verifyScrollbarDrag Oracle parity!
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 200, ScrollOptions{})
		hc.Frame()
		assertNoVerifyErr(t, hc)
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// Monotonic-clock-stripped equivalent time.Time must compare equal with zero false mismatch (Neon P2-2).
		tMono := time.Now()
		tWall := tMono.Round(0)
		a := scrollbarAxisState{phase: scrollbarPhaseVisible, fadeStart: tMono, fadeEnd: tMono, deadline: tMono, hasDeadline: true, lastOpacity: 1, wasDrawable: true}
		b := scrollbarAxisState{phase: scrollbarPhaseVisible, fadeStart: tWall, fadeEnd: tWall, deadline: tWall, hasDeadline: true, lastOpacity: 1, wasDrawable: true}
		if !scrollbarAxisStateEqual(a, b) {
			t.Fatal("scrollbarAxisStateEqual failed monotonic-vs-wall time.Equal check")
		}
		if !scrollbarReleaseEqual(scrollbarReleasePending{at: tMono, hasReleasedAt: true}, scrollbarReleasePending{at: tWall, hasReleasedAt: true}) {
			t.Fatal("scrollbarReleaseEqual failed monotonic-vs-wall time.Equal check")
		}

		// Bare &framePipeline{verifyOnly: true} nil-map lazy fallback coverage for verifyAnimIDs/verifyAutoHideTracked/drawableAxes.
		bareVerify := &framePipeline{verifyOnly: true, tree: hc.win.pipeline.tree}
		seedVerifyScrollbarState(bareVerify, time.Time{})
		bareVerify.scrollbar.animLog = []NodeID{ctrl.NodeID()}
		bareVerify.scrollbar.trackedLog = []NodeID{ctrl.NodeID()}
		bareVerify.syncScrollbarPostCommitState()
		if len(bareVerify.scrollbar.verifyAnimIDs) != 1 || len(bareVerify.scrollbar.verifyAutoHideTracked) != 1 {
			t.Fatalf("bare verifyOnly nil-map fallback failed: anim=%v tracked=%v", bareVerify.scrollbar.verifyAnimIDs, bareVerify.scrollbar.verifyAutoHideTracked)
		}

		// Negative Oracle checks: tampering with axes[0].nodeID, anim.scrollbarIDs, autoHideTracked, or timer deadline MUST fail.
		nID := ctrl.NodeID()
		mainToRef := map[NodeID]NodeID{nID: nID + 100}
		if err := compareScrollbarAnimIDs(map[NodeID]struct{}{nID: {}}, map[NodeID]struct{}{nID + 999: {}}, mainToRef); err == nil {
			t.Fatal("tampered scrollbar anim IDs must fail Oracle")
		}
		if err := compareScrollbarAnimIDs(map[NodeID]struct{}{nID: {}}, map[NodeID]struct{}{}, mainToRef); err == nil {
			t.Fatal("mismatched scrollbar anim IDs len must fail Oracle")
		}
		var rb1, rb2 renderBridge
		rb1.presentedScrollbars().axes = []presentedScrollbarAxis{{nodeID: nID, axis: scrollbarVertical, paintOrder: 1}}
		rb2.presentedScrollbars().axes = []presentedScrollbarAxis{{nodeID: nID + 999, axis: scrollbarVertical, paintOrder: 1}}
		if err := comparePresentedScrollbars(&rb1, &rb2, mainToRef); err == nil {
			t.Fatal("tampered presentedScrollbarAxis.nodeID must fail Oracle")
		}
		refPipe := newVerifyFramePipeline(clonePreFrameTree(hc.win.pipeline.tree), hc.win.pipeline.fonts)
		refPipe.scrollbar.verifyAutoHideTracked[nID+999] = struct{}{}
		hc.win.scroll.autoHideTracked = []NodeID{nID}
		if err := compareScrollbarAutoHideTimer(hc.win.pipeline, refPipe, mainToRef); err == nil {
			t.Fatal("tampered autoHideTracked must fail Oracle")
		}
		refPipe.scrollbar.verifyAutoHideTracked = map[NodeID]struct{}{nID + 100: {}}
		refPipe.scrollbar.verifyHasEarliestDL = true
		refPipe.scrollbar.verifyEarliestDL = time.Now().Add(time.Hour)
		if err := compareScrollbarAutoHideTimer(hc.win.pipeline, refPipe, mainToRef); err == nil {
			t.Fatal("tampered scrollbar timer deadline must fail Oracle")
		}
	})
}

func TestScrollbarIgnorePointerPassThroughAndDynamicToggle(t *testing.T) {
	t.Parallel()

	t.Run("ignore_pointer_occluders_visible_transparent_and_zero_opacity", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			sibling Element
		}{
			{
				name:    "visible_ignore_pointer",
				sibling: IgnorePointer(Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Background(RGB(0x334455)).Build())),
			},
			{
				name: "transparent_host_ignore_pointer",
				sibling: IgnorePointer(Func(func(*Cx) Element {
					return Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Background(RGB(0x334455)).Build())
				})),
			},
			{
				name:    "outer_ignore_pointer_opacity0",
				sibling: IgnorePointer(Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Opacity(0).Build())),
			},
			{
				name: "outer_opacity0_inner_ignore_pointer",
				sibling: Div().Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Opacity(0).Cursor(CursorPointer).Build()).Children(
					IgnorePointer(Div().Style(NewStyle().Width(30).Height(100).Build())),
				),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctrl := NewScrollController()
				hc := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
					}).Style(NewStyle().Width(100).Height(100).Build()),
					tc.sibling,
				), 150, 150, 1, nil)

				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s initial VerifyIncremental failed: %v", tc.name, err)
				}
				// For outer_opacity0_inner_ignore_pointer, the outer non-IgnorePointer Opacity(0) node itself
				// intentionally occludes pointer/cursor/drag hits on the scrollbar behind it.
				if tc.name == "outer_opacity0_inner_ignore_pointer" {
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 50))
					if cur, _ := resolveWindowCursor(hc.win); cur != CursorPointer {
						t.Fatalf("%s cursor over outer Opacity(0) container = %v, want CursorPointer", tc.name, cur)
					}
					if hc.win.scroll.hover.target.nodeID.Valid() {
						t.Fatalf("%s scrollbar hover leaked through outer Opacity(0) container: %+v", tc.name, hc.win.scroll.hover)
					}
					hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
					hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
					if hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
						t.Fatalf("%s click leaked through outer Opacity(0) container: drag=%+v off=%v", tc.name, hc.win.scroll.drag, ctrl.Offset())
					}
					return
				}
				// Hover scrollbar track at (95, 10).
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
				hc.Frame()
				if hc.win.scroll.hover.target.nodeID != ctrl.NodeID() || hc.win.scroll.hover.target.axis != scrollbarVertical {
					t.Fatalf("%s hover missed scrollbar behind IgnorePointer: got %+v, want node=%d", tc.name, hc.win.scroll.hover.target, ctrl.NodeID())
				}
				// Click below thumb (95, 80) -> page down.
				hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
				hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
				hc.Settle()
				pagedY := ctrl.Offset().Y
				if pagedY <= 0 {
					t.Fatalf("%s track click behind IgnorePointer failed to scroll: offsetY=%v", tc.name, pagedY)
				}
				// Drag thumb further down.
				_, geom, ok := liveScrollbarAxisGeom(hc.win.pipeline.tree, ctrl.NodeID(), scrollbarVertical, false)
				if !ok {
					t.Fatalf("%s liveScrollbarAxisGeom returned !ok", tc.name)
				}
				thumb := geom.winThumbRect
				startY := thumb.Y + thumb.Height/2
				hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, startY))
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, startY+25))
				hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, startY+25))
				hc.Settle()
				if ctrl.Offset().Y <= pagedY {
					t.Fatalf("%s thumb drag behind IgnorePointer did not advance offset: before=%v after=%v", tc.name, pagedY, ctrl.Offset().Y)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s post-drag VerifyIncremental failed: %v", tc.name, err)
				}
			})
		}
	})

	t.Run("ignore_pointer_scrollview_pass_through_cursor_and_lower_scrollbar", func(t *testing.T) {
		t.Parallel()
		ctrlA := NewScrollController()
		ctrlB := NewScrollController()
		hc := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrlA,
				Child:      Div().Style(NewStyle().Width(100).Height(500).Cursor(CursorPointer).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build()),
			IgnorePointer(ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrlB,
				Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
			}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build())),
		), 150, 150, 1, nil)

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial VerifyIncremental failed: %v", err)
		}
		// Hovering (95, 10) must pass through IgnorePointer(ScrollView B) to lower ScrollView A's scrollbar.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
		if hc.win.scroll.hover.target.nodeID != ctrlA.NodeID() {
			t.Fatalf("IgnorePointer(ScrollView B) stole scrollbar hover: got %+v want A=%d", hc.win.scroll.hover.target, ctrlA.NodeID())
		}
		if cur, _ := resolveWindowCursor(hc.win); cur != CursorDefault {
			t.Fatalf("cursor over lower ScrollView A scrollbar = %v, want CursorDefault", cur)
		}
		// Cursor passes through IgnorePointer(ScrollView B) to CursorPointer content inside A.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 30))
		if cur, _ := resolveWindowCursor(hc.win); cur != CursorPointer {
			t.Fatalf("IgnorePointer(ScrollView B) stole cursor: got %v, want CursorPointer", cur)
		}
		// Clicking track at (95, 80) pages lower ScrollView A while B stays at 0.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
		hc.Settle()
		if ctrlA.Offset().Y <= 0 || ctrlB.Offset().Y != 0 {
			t.Fatalf("lower ScrollView A click failed or B scrolled: A=%v B=%v", ctrlA.Offset().Y, ctrlB.Offset().Y)
		}
		// Dragging thumb moves lower ScrollView A.
		beforeDrag := ctrlA.Offset().Y
		_, geomA, ok := liveScrollbarAxisGeom(hc.win.pipeline.tree, ctrlA.NodeID(), scrollbarVertical, false)
		if !ok {
			t.Fatal("lower ScrollView A liveScrollbarAxisGeom returned !ok")
		}
		thumb := geomA.winThumbRect
		startY := thumb.Y + thumb.Height/2
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, startY))
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, startY+25))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, startY+25))
		hc.Settle()
		if ctrlA.Offset().Y <= beforeDrag || ctrlB.Offset().Y != 0 {
			t.Fatalf("lower ScrollView A drag failed: before=%v after=%v B=%v", beforeDrag, ctrlA.Offset().Y, ctrlB.Offset().Y)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-drag VerifyIncremental failed: %v", err)
		}
	})

	t.Run("dynamic_toggle_ignore_pointer_zero_unnecessary_paint_and_live_hit", func(t *testing.T) {
		t.Parallel()
		ctrl := NewScrollController()
		ignoreScroll := NewState(false)
		ignoreMask := NewState(true)
		rootStyle := NewStyle().Width(120).Height(120).Cursor(CursorGrab).Build()
		svStyle := NewStyle().Width(100).Height(100).Build()
		childStyle := NewStyle().Width(100).Height(500).Cursor(CursorText).Build()
		maskStyle := NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Background(RGB(0x223344)).Cursor(CursorPointer).Build()
		hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
			var sv Element = ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child:      Div().Style(childStyle),
			}).Style(svStyle)
			if ignoreScroll.Get(cx) {
				sv = IgnorePointer(sv)
			}
			var mask Element = Div().Style(maskStyle)
			if ignoreMask.Get(cx) {
				mask = IgnorePointer(mask)
			}
			return Div().Style(rootStyle).Children(sv, mask)
		}), 150, 150, 1, nil)

		// 1. Without active scrollbar hover/drag, toggling IgnorePointer on sibling mask or ScrollView
		//    must NOT trigger unnecessary dirtyPaint (Paints == 0) while live pointer/cursor/click reflect the toggle.
		paintsBefore := hc.win.pipeline.counters.Paints
		ignoreMask.Set(false)
		hc.Frame()
		if hc.win.pipeline.counters.Paints != paintsBefore {
			t.Fatalf("toggling sibling mask IgnorePointer(false) caused unnecessary repaint: before=%d after=%d", paintsBefore, hc.win.pipeline.counters.Paints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ignoreMask=false failed: %v", err)
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 80))
		if cur, _ := resolveWindowCursor(hc.win); cur != CursorPointer {
			t.Fatalf("non-IgnorePointer mask cursor = %v, want CursorPointer", cur)
		}
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
		if ctrl.Offset().Y != 0 {
			t.Fatalf("non-IgnorePointer mask failed to block scrollbar click: offY=%v", ctrl.Offset().Y)
		}

		// 2. Toggle sibling back to IgnorePointer (still no scrollbar hover): Paints == 0 and track works again.
		paintsBefore = hc.win.pipeline.counters.Paints
		ignoreMask.Set(true)
		hc.Frame()
		if hc.win.pipeline.counters.Paints != paintsBefore {
			t.Fatalf("toggling sibling mask IgnorePointer(true) caused unnecessary repaint: before=%d after=%d", paintsBefore, hc.win.pipeline.counters.Paints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ignoreMask=true failed: %v", err)
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
		hc.Frame()
		if hc.win.scroll.hover.target.nodeID != ctrl.NodeID() {
			t.Fatalf("IgnorePointer mask failed to release scrollbar hover: got %+v", hc.win.scroll.hover)
		}
		if cur, _ := resolveWindowCursor(hc.win); cur != CursorDefault {
			t.Fatalf("released scrollbar cursor = %v, want CursorDefault", cur)
		}

		// 3. Toggle hovered ScrollView itself to IgnorePointer: retires hover, passes cursor to parent, Oracle clean.
		ignoreScroll.Set(true)
		hc.Frame()
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("IgnorePointer(ScrollView) failed to retire scrollbar hover: %+v", hc.win.scroll.hover)
		}
		if cur, _ := resolveWindowCursor(hc.win); cur != CursorGrab {
			t.Fatalf("cursor through IgnorePointer(ScrollView) = %v, want CursorGrab", cur)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after hovered ignoreScroll=true failed: %v", err)
		}

		// 4. Toggle ScrollView back to normal & back to IgnorePointer without hover: 0 unnecessary repaints!
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 115, 115))
		paintsBefore = hc.win.pipeline.counters.Paints
		ignoreScroll.Set(false)
		hc.Frame()
		if hc.win.pipeline.counters.Paints != paintsBefore {
			t.Fatalf("toggling unhovered ScrollView IgnorePointer(false) repainted: before=%d after=%d", paintsBefore, hc.win.pipeline.counters.Paints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ignoreScroll=false failed: %v", err)
		}
		paintsBefore = hc.win.pipeline.counters.Paints
		ignoreScroll.Set(true)
		hc.Frame()
		if hc.win.pipeline.counters.Paints != paintsBefore {
			t.Fatalf("toggling unhovered ScrollView IgnorePointer(true) repainted: before=%d after=%d", paintsBefore, hc.win.pipeline.counters.Paints)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after non-hovered ignoreScroll=true failed: %v", err)
		}

		// 5. Toggle IgnorePointer(true) while actively dragging thumb: retires drag cleanly and passes Oracle.
		ignoreScroll.Set(false)
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
			t.Fatalf("expected active thumb drag before IgnorePointer toggle, got %+v", hc.win.scroll.drag)
		}
		ignoreScroll.Set(true)
		hc.Frame()
		if hc.win.scroll.drag.active() {
			t.Fatalf("IgnorePointer(ScrollView) failed to retire active thumb drag: %+v", hc.win.scroll.drag)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after dragged ignoreScroll=true failed: %v", err)
		}
	})

	t.Run("ignore_pointer_without_frame_discrete_input_flushes_background_cursor", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			dispatch func(w *Window)
		}{
			{
				name: "KeyDown",
				dispatch: func(w *Window) {
					w.sendKey(KeyEvent{Key: "a"})
				},
			},
			{
				name: "PointerDown+Up",
				dispatch: func(w *Window) {
					w.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
					w.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctrl := NewScrollController()
				ignoreScroll := NewState(false)
				hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
					var sv Element = ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
					}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build())
					if ignoreScroll.Get(cx) {
						sv = IgnorePointer(sv)
					}
					return Div().Style(NewStyle().Width(120).Height(120).Cursor(CursorPointer).Build()).Children(sv)
				}), 150, 150, 1, nil)

				fp := newFakeCursorPlat()
				hc.win.plat = fp

				// Hover visible scrollbar track: scrollbar steals cursor to CursorDefault.
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
				hc.Frame()
				if hc.win.scroll.hover.target.nodeID != ctrl.NodeID() {
					t.Fatalf("expected scrollbar hover at (95,10), got %+v", hc.win.scroll.hover)
				}
				if hc.win.cursor.committed != CursorDefault {
					t.Fatalf("hovered scrollbar cursor = %v, want CursorDefault", hc.win.cursor.committed)
				}

				// Toggle IgnorePointer(true) WITHOUT calling Frame(), then dispatch discrete input.
				// prepareDiscreteInput commits the logical tree while presentedScrollbars remains stale;
				// resolveWindowCursor must check scrollbarAxisLiveForInteraction and flush CursorPointer.
				fp.cursors = nil
				ignoreScroll.Set(true)
				tc.dispatch(hc.win)
				if hc.win.cursor.committed != CursorPointer {
					t.Fatalf("%s committed cursor = %v, want CursorPointer", tc.name, hc.win.cursor.committed)
				}
				if len(fp.cursors) == 0 || fp.cursors[len(fp.cursors)-1] != platform.CursorPointer {
					t.Fatalf("%s platform SetCursor calls = %+v, want trailing CursorPointer", tc.name, fp.cursors)
				}
			})
		}
	})

	t.Run("skip_paint_live_scrollbar_mask_overlay_geom_clip_thumb_and_fallback", func(t *testing.T) {
		t.Parallel()

		// 1. Sibling mask toggles IgnorePointer(false) without Frame():
		//    blocks PointerDown, resolves mask cursor, and prevents preInterruptPresentedScrollbarScroll.
		t.Run("mask_ignore_pointer_false", func(t *testing.T) {
			t.Parallel()
			ctrl := NewScrollController()
			maskIgnore := NewState(true)
			maskDowns := 0
			hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
				var mask Element = Div().
					Style(NewStyle().Absolute().Left(80).Top(0).Width(30).Height(100).Cursor(CursorPointer).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							maskDowns++
						}
						return true
					})
				if maskIgnore.Get(cx) {
					mask = IgnorePointer(mask)
				}
				return Div().Style(NewStyle().Width(120).Height(120).Build()).Children(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
					}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
					mask,
				)
			}), 150, 150, 1, nil)

			// Hover visible scrollbar through IgnorePointer mask -> CursorDefault.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 80))
			hc.Frame()
			if hc.win.cursor.committed != CursorDefault {
				t.Fatalf("initial hovered scrollbar cursor = %v, want CursorDefault", hc.win.cursor.committed)
			}

			// Toggle mask IgnorePointer(false) without Frame(), commit logical tree via KeyDown (skipPaint).
			maskIgnore.Set(false)
			hc.win.sendKey(KeyEvent{Key: "a"})
			if hc.win.cursor.committed != CursorPointer {
				t.Fatalf("cursor after mask IgnorePointer(false) without Frame() = %v, want CursorPointer", hc.win.cursor.committed)
			}
			// Queue programmatic scroll; immediate PointerDown on occluded scrollbar must NOT pre-interrupt or drag.
			settled := false
			settledOK := false
			ctrl.ScrollToY(&Cx{app: hc.app, win: hc.win}, 200, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) {
					settled = true
					settledOK = ok
				},
			})
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
			if maskDowns != 1 {
				t.Fatalf("mask PointerDown count = %d, want 1", maskDowns)
			}
			if hc.win.scroll.drag.active() {
				t.Fatalf("occluded scrollbar started drag: %+v", hc.win.scroll.drag)
			}
			if ctrl.Offset().Y != 200 {
				t.Fatalf("pending ScrollToY was interrupted by occluded scrollbar click: offsetY=%v, want 200", ctrl.Offset().Y)
			}
			hc.Frame()
			if !settled || !settledOK {
				t.Fatalf("ScrollToY settlement = (%v, %v), want (true, true)", settled, settledOK)
			}
		})

		// 2. Non-modal overlay opens over scrollbar, ScrollView moves/shrinks, and inner rounded clip tightens without Frame().
		t.Run("non_modal_overlay_move_shrink_and_inner_clip", func(t *testing.T) {
			t.Parallel()
			ctrl := NewScrollController()
			showOv := NewState(false)
			svLeft := NewState(float32(0))
			svWidth := NewState(float32(100))
			svRadius := NewState(float32(0))
			ovDowns := 0
			hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
				var ov Element
				if showOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 80, Y: 0},
						Content: func(*Cx) Element {
							return Div().
								Style(NewStyle().Width(30).Height(100).Cursor(CursorPointer).Build()).
								OnPointer(func(_ *Cx, ev PointerEvent) bool {
									if ev.Phase == PointerDown {
										ovDowns++
									}
									return true
								})
						},
					})
				}
				return Div().Style(NewStyle().Width(140).Height(140).Cursor(CursorText).Build()).Children(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
					}).Style(NewStyle().
						Absolute().
						Left(svLeft.Get(cx)).
						Top(0).
						Width(svWidth.Get(cx)).
						Height(100).
						Border(6, RGB(0x222222)).
						Radius(svRadius.Get(cx)).
						Build()),
					ov,
				)
			}), 150, 150, 1, nil)

			// Hover visible scrollbar inside padding box (84..94, 6..94) -> CursorDefault.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 90, 50))
			hc.Frame()
			if hc.win.cursor.committed != CursorDefault {
				t.Fatalf("initial scrollbar cursor = %v, want CursorDefault", hc.win.cursor.committed)
			}

			// 2a. Open non-modal overlay covering scrollbar WITHOUT Frame(): click goes to overlay & cursor becomes CursorPointer.
			showOv.Set(true)
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 90, 50))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 90, 50))
			if ovDowns != 1 || hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
				t.Fatalf("non-modal overlay failed to block scrollbar without Frame(): ovDowns=%d drag=%+v off=%v",
					ovDowns, hc.win.scroll.drag, ctrl.Offset())
			}
			if hc.win.cursor.committed != CursorPointer {
				t.Fatalf("cursor over non-modal overlay = %v, want CursorPointer", hc.win.cursor.committed)
			}
			showOv.Set(false)
			hc.Frame()

			// 2b. Tighten inner rounded clip (Border=6, BorderRadius=10) WITHOUT Frame():
			//     point (93.5, 6.5) is inside outer rounded rect (rawHit == ScrollView) and rectangular winHitRect,
			//     but outside inner rounded clip -> hits !nodeAndAncestorsWindowInnerClipContains.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 93.5, 6.5))
			hc.Frame()
			if hc.win.cursor.committed != CursorDefault {
				t.Fatalf("unclipped corner cursor = %v, want CursorDefault", hc.win.cursor.committed)
			}
			svRadius.Set(10)
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 93.5, 6.5))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 93.5, 6.5))
			if hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
				t.Fatalf("inner-clipped corner hit scrollbar without Frame(): drag=%+v off=%v", hc.win.scroll.drag, ctrl.Offset())
			}
			svRadius.Set(0)
			hc.Frame()

			// 2c. Shrink ScrollView width from 100 to 60 WITHOUT Frame(): old track at (90, 50) no longer hits.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 90, 50))
			hc.Frame()
			svWidth.Set(60)
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 90, 50))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 90, 50))
			if hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
				t.Fatalf("shrunk ScrollView old track hit scrollbar without Frame(): drag=%+v off=%v", hc.win.scroll.drag, ctrl.Offset())
			}
			if hc.win.cursor.committed != CursorText {
				t.Fatalf("cursor after ScrollView shrink without Frame() = %v, want CursorText", hc.win.cursor.committed)
			}
			svWidth.Set(100)
			hc.Frame()

			// 2d. Move ScrollView right by 20px WITHOUT Frame(): old track at (90, 50) is now body, not live track.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 90, 50))
			hc.Frame()
			svLeft.Set(20)
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 90, 50))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 90, 50))
			if hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
				t.Fatalf("moved ScrollView old track hit scrollbar without Frame(): drag=%+v off=%v", hc.win.scroll.drag, ctrl.Offset())
			}
		})

		// 3. Programmatic ScrollController scroll without Frame(): clicking new live thumb starts drag,
		//    and clicking old thumb position pages in the live direction (both vertical and horizontal).
		t.Run("programmatic_scroll_live_thumb_and_page_direction", func(t *testing.T) {
			t.Parallel()
			vCtrl := NewScrollController()
			hCtrl := NewScrollController()
			hc := newScrollbarTestHeadless(t, Div().Style(NewStyle().Width(240).Height(120).Build()).Children(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: vCtrl,
					Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
				}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: hCtrl,
					Child:      Div().Style(NewStyle().Width(500).Height(100).Build()),
				}).Style(NewStyle().Absolute().Left(120).Top(0).Width(100).Height(100).Build()),
			), 240, 120, 1, nil)
			hc.Frame()

			// Scroll both to max (400) via skipPaint (KeyDown) WITHOUT calling Frame().
			liveCx := &Cx{app: hc.app, win: hc.win}
			vCtrl.ScrollToY(liveCx, 400, ScrollOptions{})
			hCtrl.ScrollToX(liveCx, 400, ScrollOptions{})
			hc.win.sendKey(KeyEvent{Key: "a"})
			if vCtrl.Offset().Y != 400 || hCtrl.Offset().X != 400 {
				t.Fatalf("skipPaint scroll did not commit: v=%v h=%v", vCtrl.Offset().Y, hCtrl.Offset().X)
			}

			// Vertical: click new live thumb at (95, 90) -> must start thumb drag, NOT page!
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 90))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
				t.Fatalf("vertical new-thumb click mode = %+v, want active scrollbarDragThumb", hc.win.scroll.drag)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 90))

			// Vertical: click old thumb position (95, 10), now above live thumb -> must page UP!
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragTrackPage || vCtrl.Offset().Y >= 400 {
				t.Fatalf("vertical old-thumb click did not page up: drag=%+v offY=%v", hc.win.scroll.drag, vCtrl.Offset().Y)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 10))

			// Horizontal: click new live thumb at (210, 95) -> must start thumb drag!
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 210, 95))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
				t.Fatalf("horizontal new-thumb click mode = %+v, want active scrollbarDragThumb", hc.win.scroll.drag)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 210, 95))

			// Horizontal: click old thumb position (130, 95), now left of live thumb -> must page LEFT!
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 130, 95))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragTrackPage || hCtrl.Offset().X >= 400 {
				t.Fatalf("horizontal old-thumb click did not page left: drag=%+v offX=%v", hc.win.scroll.drag, hCtrl.Offset().X)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 130, 95))
		})

		// 4. Overlapping inner/outer ScrollViews: inner toggles IgnorePointer(true) without Frame()
		//    -> immediate click & cursor fall back to outer live scrollbar.
		t.Run("overlapping_scrollviews_inner_ignore_pointer_falls_back_to_outer", func(t *testing.T) {
			t.Parallel()
			for _, nested := range []bool{true, false} {
				name := "sibling"
				if nested {
					name = "nested"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					outerCtrl := NewScrollController()
					innerCtrl := NewScrollController()
					innerIgnore := NewState(false)
					hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
						var inner Element = ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: innerCtrl,
							Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
						}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build())
						if innerIgnore.Get(cx) {
							inner = IgnorePointer(inner)
						}
						if nested {
							return ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: outerCtrl,
								Child:      Div().Style(NewStyle().Width(100).Height(500).Build()).Children(inner),
							}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build())
						}
						return Div().Style(NewStyle().Width(120).Height(120).Cursor(CursorPointer).Build()).Children(
							ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: outerCtrl,
								Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
							}).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()),
							inner,
						)
					}), 140, 140, 1, nil)

					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 80))
					hc.Frame()
					if len(hc.win.pipeline.render.presentedScrollbars().axes) != 2 {
						t.Fatalf("expected 2 overlapping scrollbar axes, got %d", len(hc.win.pipeline.render.presentedScrollbars().axes))
					}

					// Toggle inner IgnorePointer(true) WITHOUT Frame(): click at (95, 80) must fall back to outer.
					innerIgnore.Set(true)
					hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
					if !hc.win.scroll.drag.active() || hc.win.scroll.drag.target.nodeID != outerCtrl.NodeID() {
						t.Fatalf("%s fallback drag = %+v, want outer node %d", name, hc.win.scroll.drag, outerCtrl.NodeID())
					}
					if outerCtrl.Offset().Y <= 0 || innerCtrl.Offset().Y != 0 {
						t.Fatalf("%s offsets after fallback click: outer=%v inner=%v", name, outerCtrl.Offset().Y, innerCtrl.Offset().Y)
					}
					hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
					if hc.win.cursor.committed != CursorDefault {
						t.Fatalf("%s cursor over fallback outer scrollbar = %v, want CursorDefault", name, hc.win.cursor.committed)
					}
				})
			}
		})

		// 5. Moving ScrollView outside both old unionHit and old parent clip via skip-paint (without Frame()):
		//    cursor enters scrollbar state, pre-interrupt cancels programmatic scroll, and PointerDown starts drag/page.
		t.Run("move_outside_old_union_hit_and_parent_clip_via_skip_paint", func(t *testing.T) {
			t.Parallel()
			ctrl := NewScrollController()
			clipW := NewState[float32](110)
			svLeft := NewState[float32](0)
			hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
				return Div().Style(NewStyle().Width(280).Height(120).Build()).Children(
					Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(clipW.Get(cx)).Height(100).OverflowHidden().Build()).Children(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: ctrl,
							Child:      Div().Style(NewStyle().Width(100).Height(500).Cursor(CursorPointer).Build()),
						}).Style(NewStyle().Absolute().Left(svLeft.Get(cx)).Top(0).Width(100).Height(100).Build()),
					),
				)
			}), 280, 120, 1, nil)
			hc.Frame()

			// Expand clipping parent and move ScrollView right via skip-paint without calling Frame().
			clipW.Set(260)
			svLeft.Set(140)
			hc.win.sendKey(KeyEvent{Key: "a"})

			newThumbPt := Point{X: 235, Y: 10}
			newTrackPt := Point{X: 235, Y: 80}
			snap := hc.win.pipeline.render.presentedScrollbars()
			if len(snap.axes) != 1 {
				t.Fatalf("expected 1 presented scrollbar axis, got %d", len(snap.axes))
			}
			if snap.unionHit.Contains(newThumbPt) {
				t.Fatalf("precondition failed: stale unionHit %+v unexpectedly contains %+v", snap.unionHit, newThumbPt)
			}
			if pointMatchesPresentedClips(snap.clips, snap.axes[0].clipStart, snap.axes[0].clipCount, newThumbPt) {
				t.Fatalf("precondition failed: stale presented clips unexpectedly contain %+v", newThumbPt)
			}

			// Cursor: body uses child's CursorPointer, new live track enters scrollbar CursorDefault.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 180, 50))
			if hc.win.cursor.committed != CursorPointer {
				t.Fatalf("cursor over moved body = %v, want CursorPointer", hc.win.cursor.committed)
			}
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 235, 50))
			if hc.win.cursor.committed != CursorDefault {
				t.Fatalf("cursor over moved live scrollbar track = %v, want CursorDefault", hc.win.cursor.committed)
			}

			// Pre-interrupt + thumb drag on new live track (still without Frame()).
			var settled []bool
			liveCx := &Cx{app: hc.app, win: hc.win}
			ctrl.ScrollToY(liveCx, 250, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
			})
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, newThumbPt.X, newThumbPt.Y))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
				t.Fatalf("moved live thumb drag = %+v, want active scrollbarDragThumb", hc.win.scroll.drag)
			}
			if ctrl.Offset().Y != 0 {
				t.Fatalf("pre-interrupt failed at moved live track: offset=%v, want 0", ctrl.Offset().Y)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, newThumbPt.X, newThumbPt.Y))
			hc.Settle()
			if !slices.Equal(settled, []bool{false}) {
				t.Fatalf("pre-interrupt OnSettled = %v, want [false]", settled)
			}

			// Track page click on new live track below thumb (still without Frame()).
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, newTrackPt.X, newTrackPt.Y))
			if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragTrackPage || ctrl.Offset().Y <= 0 {
				t.Fatalf("moved live track page failed: drag=%+v offY=%v", hc.win.scroll.drag, ctrl.Offset().Y)
			}
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, newTrackPt.X, newTrackPt.Y))

			hc.Frame()
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental failed after moved live scrollbar interaction: %v", err)
			}
		})

		// 6. ScrollView starts with IgnorePointer(true), Disabled(true), or behind a modal overlay;
		//    toggling interactive without Frame() (skip-paint) must immediately get CursorDefault,
		//    pre-interrupt pending scroll, and start thumb drag on a single discrete input.
		for _, mode := range []string{"ignore_pointer_true_to_false", "disabled_true_to_false", "modal_dismiss"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				ctrl := NewScrollController()
				blocked := NewState(true)
				hc := newScrollbarTestHeadless(t, Func(func(cx *Cx) Element {
					isBlocked := blocked.Get(cx)
					var sv Element = ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(100).Height(500).Cursor(CursorPointer).Build()),
					}).Disabled(mode == "disabled_true_to_false" && isBlocked).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build())
					if mode == "ignore_pointer_true_to_false" && isBlocked {
						sv = IgnorePointer(sv)
					}
					var modal Element
					if mode == "modal_dismiss" && isBlocked {
						modal = Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(40).Build())
							},
						})
					}
					return Div().Style(NewStyle().Width(140).Height(140).Cursor(CursorText).Build()).Children(sv, modal)
				}), 150, 150, 1, nil)
				hc.Frame()

				// Precondition: while blocked, (95, 10) cannot start scrollbar drag.
				if mode == "disabled_true_to_false" && len(hc.win.pipeline.render.presentedScrollbars().axes) != 0 {
					t.Fatalf("precondition failed: disabled ScrollView unexpectedly recorded in presentedScrollbars")
				}
				if mode == "modal_dismiss" {
					if _, hit := hitTestPresentedScrollbar(hc.win.pipeline.render.presentedScrollbars(), Point{X: 95, Y: 10}); hit {
						t.Fatalf("precondition failed: modal scrim failed to occlude presentedScrollbars")
					}
				}
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
				if hc.win.scroll.hover.target.nodeID.Valid() {
					t.Fatalf("%s blocked scrollbar unexpectedly hovered: %+v", mode, hc.win.scroll.hover)
				}

				// Unblock WITHOUT calling Frame(); commit logical tree via KeyDown (skip-paint).
				blocked.Set(false)
				hc.win.sendKey(KeyEvent{Key: "a"})
				if hc.win.cursor.committed != CursorDefault {
					t.Fatalf("%s cursor at (95,10) after skip-paint unblock = %v, want CursorDefault", mode, hc.win.cursor.committed)
				}
				// Body resolves child's CursorPointer, returning to track restores CursorDefault.
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 30))
				if hc.win.cursor.committed != CursorPointer {
					t.Fatalf("%s body cursor after skip-paint unblock = %v, want CursorPointer", mode, hc.win.cursor.committed)
				}
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 10))
				if hc.win.cursor.committed != CursorDefault {
					t.Fatalf("%s track cursor after skip-paint unblock = %v, want CursorDefault", mode, hc.win.cursor.committed)
				}

				// Pre-interrupt pending ScrollToY + start thumb drag + advance offset, all WITHOUT Frame().
				var settled []bool
				liveCx := &Cx{app: hc.app, win: hc.win}
				ctrl.ScrollToY(liveCx, 240, ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
				})
				hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
				if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
					t.Fatalf("%s skip-paint thumb drag failed: %+v", mode, hc.win.scroll.drag)
				}
				if ctrl.Offset().Y != 0 {
					t.Fatalf("%s pre-interrupt failed to cancel pending ScrollToY: offY=%v, want 0", mode, ctrl.Offset().Y)
				}
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 45))
				hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 45))
				if ctrl.Offset().Y <= 0 {
					t.Fatalf("%s skip-paint thumb drag did not scroll: offY=%v", mode, ctrl.Offset().Y)
				}
				hc.Settle()
				if !slices.Equal(settled, []bool{false}) {
					t.Fatalf("%s pre-interrupt OnSettled = %v, want [false]", mode, settled)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s post-interaction VerifyIncremental failed: %v", mode, err)
				}
			})
		}

		// 7. Auto-hide scrollbar with lastOpacity == 0 does not steal cursor or clicks before fade-in paint.
		t.Run("auto_hide_faded_out_scrollbar_does_not_steal_cursor_or_click", func(t *testing.T) {
			t.Parallel()
			ctrl := NewScrollController()
			bodyDowns := 0
			hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Div().
					Style(NewStyle().Width(100).Height(500).Cursor(CursorPointer).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							bodyDowns++
						}
						return true
					}),
			}).Style(NewStyle().Width(100).Height(100).Build()), 140, 140, 1, nil)
			hc.win.app.setScrollbarAutoHide(true)
			hc.Frame()
			hc.Advance(scrollbarIdleDelay + 500*time.Millisecond)
			hc.Frame()

			svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
			if got := svNode.scrollCold().scrollbar[scrollbarVertical].lastOpacity; got != 0 {
				t.Fatalf("expected faded-out auto-hide scrollbar lastOpacity=0, got %v", got)
			}
			// Before fade-in paint, cursor stays CursorPointer and click hits child instead of invisible track.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 80))
			if cur, _ := resolveWindowCursor(hc.win); cur != CursorPointer {
				t.Fatalf("faded-out auto-hide scrollbar stole cursor: got %v, want CursorPointer", cur)
			}
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 80))
			hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 80))
			if bodyDowns != 1 || hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
				t.Fatalf("faded-out auto-hide scrollbar intercepted click: bodyDowns=%d drag=%+v off=%v", bodyDowns, hc.win.scroll.drag, ctrl.Offset())
			}
		})
	})
}
