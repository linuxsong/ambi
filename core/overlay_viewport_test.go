package core

import (
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestStyleBuilderMinMaxPercent(t *testing.T) {
	t.Parallel()
	st := NewStyle().
		MinWidthPercent(25).
		MinHeightPercent(-10).
		MaxWidthPercent(float32(math.NaN())).
		MaxHeightPercent(80).
		Build()
	if st.IsZero() {
		t.Fatal("expected non-zero style")
	}
	rs := st.spec.core
	ls := toLayoutStyle(&rs, LayoutDirectionLeftToRight, false)
	if ls.MinSize.Width != layout.Percent(0.25) {
		t.Fatalf("MinWidthPercent = %+v, want 25%%", ls.MinSize.Width)
	}
	if ls.MinSize.Height != layout.Percent(0) {
		t.Fatalf("MinHeightPercent(-10) = %+v, want 0%%", ls.MinSize.Height)
	}
	if ls.MaxSize.Width != layout.Percent(0) {
		t.Fatalf("MaxWidthPercent(NaN) = %+v, want 0%%", ls.MaxSize.Width)
	}
	if ls.MaxSize.Height != layout.Percent(0.8) {
		t.Fatalf("MaxHeightPercent(80) = %+v, want 80%%", ls.MaxSize.Height)
	}

	// Non-finite infinities sanitize to 0%; values >100 are preserved as ratio >1.
	stExt := NewStyle().
		MinWidthPercent(float32(math.Inf(1))).
		MinHeightPercent(float32(math.Inf(-1))).
		MaxWidthPercent(150).
		Build()
	rsExt := stExt.spec.core
	lsExt := toLayoutStyle(&rsExt, LayoutDirectionLeftToRight, false)
	if lsExt.MinSize.Width != layout.Percent(0) || lsExt.MinSize.Height != layout.Percent(0) {
		t.Fatalf("Inf percents = (%+v, %+v), want 0%%", lsExt.MinSize.Width, lsExt.MinSize.Height)
	}
	if lsExt.MaxSize.Width != layout.Percent(1.5) {
		t.Fatalf("MaxWidthPercent(150) = %+v, want 150%%", lsExt.MaxSize.Width)
	}

	// MaxWidthNone and MaxWidth reset a prior MaxWidthPercent.
	stNone := NewStyle().MaxWidthPercent(80).MaxWidthNone().Build()
	rsNone := stNone.spec.core
	if lsNone := toLayoutStyle(&rsNone, LayoutDirectionLeftToRight, false); lsNone.MaxSize.Width.Kind != layout.DimAuto {
		t.Fatalf("MaxWidthPercent->MaxWidthNone = %+v, want Auto", lsNone.MaxSize.Width)
	}
	stLen := NewStyle().MaxWidthPercent(80).MaxWidth(120).Build()
	rsLen := stLen.spec.core
	if lsLen := toLayoutStyle(&rsLen, LayoutDirectionLeftToRight, false); lsLen.MaxSize.Width != layout.Length(120) {
		t.Fatalf("MaxWidthPercent->MaxWidth(120) = %+v, want Length(120)", lsLen.MaxSize.Width)
	}
}

func TestOverlayViewportAlignNineGridAndModal(t *testing.T) {
	t.Parallel()
	inset := EdgeInsets{Top: 10, Right: 20, Bottom: 30, Left: 40}
	// View: 400x300 @ 1x -> safe X [40, 380] (340), safe Y [10, 270] (260).
	// Panel: 100x60.
	cases := []struct {
		name  string
		align OverlayViewportAlign
		dir   LayoutDirection
		wantX float32
		wantY float32
	}{
		{"center_ltr", OverlayViewportCenter, LayoutDirectionLeftToRight, 160, 110},
		{"top_start_ltr", OverlayViewportTopStart, LayoutDirectionLeftToRight, 40, 10},
		{"top_center_ltr", OverlayViewportTopCenter, LayoutDirectionLeftToRight, 160, 10},
		{"top_end_ltr", OverlayViewportTopEnd, LayoutDirectionLeftToRight, 280, 10},
		{"center_start_ltr", OverlayViewportCenterStart, LayoutDirectionLeftToRight, 40, 110},
		{"center_end_ltr", OverlayViewportCenterEnd, LayoutDirectionLeftToRight, 280, 110},
		{"bottom_start_ltr", OverlayViewportBottomStart, LayoutDirectionLeftToRight, 40, 210},
		{"bottom_center_ltr", OverlayViewportBottomCenter, LayoutDirectionLeftToRight, 160, 210},
		{"bottom_end_ltr", OverlayViewportBottomEnd, LayoutDirectionLeftToRight, 280, 210},
		{"top_start_rtl", OverlayViewportTopStart, LayoutDirectionRightToLeft, 280, 10},
		{"top_end_rtl", OverlayViewportTopEnd, LayoutDirectionRightToLeft, 40, 10},
		{"center_start_rtl", OverlayViewportCenterStart, LayoutDirectionRightToLeft, 280, 110},
		{"center_end_rtl", OverlayViewportCenterEnd, LayoutDirectionRightToLeft, 40, 110},
		{"bottom_start_rtl", OverlayViewportBottomStart, LayoutDirectionRightToLeft, 280, 210},
		{"bottom_end_rtl", OverlayViewportBottomEnd, LayoutDirectionRightToLeft, 40, 210},
		{"center_rtl", OverlayViewportCenter, LayoutDirectionRightToLeft, 160, 110},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := corebridge.LayoutDirectionLeftToRight
			if tc.dir == LayoutDirectionRightToLeft {
				dir = corebridge.LayoutDirectionRightToLeft
			}
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:     400,
				Height:    300,
				Scale:     1,
				Direction: dir,
				Root: Overlay(OverlaySpec{
					ViewportAlign: tc.align,
					ViewportInset: inset,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("vp-panel")
					},
				}),
			})
			assertNoVerifyErr(t, hc)
			info, err := hc.Inspect("vp-panel")
			if err != nil {
				t.Fatal(err)
			}
			if info.Bounds.X != tc.wantX || info.Bounds.Y != tc.wantY {
				t.Fatalf("bounds = %+v, want (%v, %v)", info.Bounds, tc.wantX, tc.wantY)
			}
		})
	}

	t.Run("viewport_align_overrides_modal_center_and_implicit_anchor", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		var gotPlaced PlacedOverlay
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Column(
				Div().Ref(trigRef).Style(NewStyle().Width(80).Height(30).Build()),
				Overlay(OverlaySpec{
					Modal:         true,
					Scrim:         true,
					TriggerRef:    trigRef,
					ViewportAlign: OverlayViewportBottomEnd,
					ViewportInset: inset,
					OnPlaced: func(_ *Cx, pl PlacedOverlay) {
						gotPlaced = pl
					},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("modal-vp-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", hc.Errors())
		}
		info, err := hc.Inspect("modal-vp-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 280 || info.Bounds.Y != 210 {
			t.Fatalf("modal viewport-aligned bounds = %+v, want (280, 210)", info.Bounds)
		}
		if gotPlaced.TriggerRect != (Rect{}) || gotPlaced.Flipped {
			t.Fatalf("placed = %+v, want zero TriggerRect and Flipped=false", gotPlaced)
		}
	})

	t.Run("modal_default_center_consumes_viewport_inset", func(t *testing.T) {
		t.Parallel()
		dynInset := NewState(EdgeInsets{Top: 10, Right: 20, Bottom: 30, Left: 40})
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				return Overlay(OverlaySpec{
					Modal:         true,
					ViewportInset: dynInset.Get(cx),
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("modal-inset-panel")
					},
				})
			}),
		})
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("modal-inset-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 160 || info.Bounds.Y != 110 {
			t.Fatalf("modal inset bounds = %+v, want (160, 110)", info.Bounds)
		}
		// Zero inset falls back to full viewport center.
		dynInset.Set(EdgeInsets{})
		hc.Frame()
		assertNoVerifyErr(t, hc)
		info2, err := hc.Inspect("modal-inset-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info2.Bounds.X != 150 || info2.Bounds.Y != 120 {
			t.Fatalf("modal zero-inset bounds = %+v, want (150, 120)", info2.Bounds)
		}
	})

	t.Run("viewport_inset_and_align_spec_change_relayouts", func(t *testing.T) {
		t.Parallel()
		align := NewState(OverlayViewportTopStart)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				return Overlay(OverlaySpec{
					ViewportAlign: align.Get(cx),
					ViewportInset: EdgeInsets{Top: 12, Left: 16, Bottom: 8, Right: 8},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(40).Build()).ID("dyn-align")
					},
				})
			}),
		})
		assertNoVerifyErr(t, hc)
		align.Set(OverlayViewportBottomEnd)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("dyn-align")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 312 || info.Bounds.Y != 252 {
			t.Fatalf("re-aligned bounds = %+v, want (312, 252)", info.Bounds)
		}
	})

	t.Run("viewport_align_trigger_ref_restore_focus_and_reclick_suppress", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		open := NewState(true)
		dismissHits := 0
		trigClicks := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Func(func(cx *Cx) Element {
				children := []Element{
					Div().Ref(trigRef).Focusable(true).ID("vp-trig").
						Style(NewStyle().Width(80).Height(30).Build()).
						OnClick(func(*Cx) { trigClicks++ }),
				}
				if open.Get(cx) {
					children = append(children, Overlay(OverlaySpec{
						ViewportAlign:         OverlayViewportBottomEnd,
						TriggerRef:            trigRef,
						FocusOnOpen:           true,
						RestoreFocus:          true,
						DismissOnOutsideClick: true,
						DismissOnEscape:       true,
						OnDismiss: func(*Cx) {
							dismissHits++
							open.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Focusable(true).ID("vp-focus-item").
								Style(NewStyle().Width(100).Height(50).Build())
						},
					}))
				}
				return Column(children...)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		itemID, err := hc.win.pipeline.tree.lookupByID("vp-focus-item")
		if err != nil {
			t.Fatal(err)
		}
		if hc.win.focus.nodeID != itemID {
			t.Fatalf("FocusOnOpen nodeID = %d, want panel item %d", hc.win.focus.nodeID, itemID)
		}
		// Clicking trigger dismisses overlay and suppresses re-click.
		trigInfo, err := hc.Inspect("vp-trig")
		if err != nil {
			t.Fatal(err)
		}
		ptTrig := Point{
			X: trigInfo.Bounds.X + trigInfo.Bounds.Width/2,
			Y: trigInfo.Bounds.Y + trigInfo.Bounds.Height/2,
		}
		sendMouseDown(hc.win, PointerButtonPrimary, ptTrig)
		sendMouseUp(hc.win, PointerButtonPrimary, ptTrig)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if dismissHits != 1 || trigClicks != 0 {
			t.Fatalf("trigger reclick: dismissHits=%d trigClicks=%d, want 1/0", dismissHits, trigClicks)
		}
		trigID, err := hc.win.pipeline.tree.lookupByID("vp-trig")
		if err != nil {
			t.Fatal(err)
		}
		if hc.win.focus.nodeID != trigID {
			t.Fatalf("RestoreFocus after trigger click = %d, want trigger %d", hc.win.focus.nodeID, trigID)
		}
		// Re-open and close via Escape -> focus restores back to TriggerRef.
		open.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		sendKey(hc.win, KeyEscape, ModifierNone, false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if dismissHits != 2 || hc.win.focus.nodeID != trigID {
			t.Fatalf("Escape restore: dismissHits=%d focus=%d, want 2/%d", dismissHits, hc.win.focus.nodeID, trigID)
		}
	})
}

func TestOverlayViewportValidationMatrix(t *testing.T) {
	t.Parallel()
	pos := Point{X: 1, Y: 2}
	rect := Rect{X: 1, Y: 2, Width: 30, Height: 20}
	ref := NewRef()
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	cases := []struct {
		name       string
		spec       OverlaySpec
		wantCode   overlayRejectCode
		wantDetail uint64
		wantErr    error
	}{
		{
			name:       "invalid_viewport_align_beats_invalid_inset",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportAlign(99), ViewportInset: EdgeInsets{Top: -1}},
			wantCode:   ovRejectInvalidViewportAlign,
			wantDetail: 99,
			wantErr:    errOverlayInvalidViewportAlign,
		},
		{
			name:     "negative_inset_top",
			spec:     OverlaySpec{ViewportInset: EdgeInsets{Top: -1}},
			wantCode: ovRejectInvalidViewportInset,
			wantErr:  errOverlayInvalidViewportInset,
		},
		{
			name:     "nan_inset_right",
			spec:     OverlaySpec{ViewportInset: EdgeInsets{Right: nan}},
			wantCode: ovRejectInvalidViewportInset,
			wantErr:  errOverlayInvalidViewportInset,
		},
		{
			name:     "inf_inset_bottom",
			spec:     OverlaySpec{ViewportInset: EdgeInsets{Bottom: inf}},
			wantCode: ovRejectInvalidViewportInset,
			wantErr:  errOverlayInvalidViewportInset,
		},
		{
			name:     "negative_inset_left_beats_deferred_surface",
			spec:     OverlaySpec{ViewportInset: EdgeInsets{Left: -0.5}, SurfacePolicy: OverlayNativeIfAvailable},
			wantCode: ovRejectInvalidViewportInset,
			wantErr:  errOverlayInvalidViewportInset,
		},
		{
			name:       "anchor_conflict_all_bits_beats_placement_conflict",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportCenter, AnchorNode: 1, AnchorRef: ref, AnchorRect: &rect, Position: &pos, MatchWidth: true},
			wantCode:   ovRejectViewportAnchorConflict,
			wantDetail: 0x0f,
			wantErr:    errOverlayViewportAnchorConflict,
		},
		{
			name:       "anchor_conflict_position_only",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportCenter, Position: &pos},
			wantCode:   ovRejectViewportAnchorConflict,
			wantDetail: 1 << 3,
			wantErr:    errOverlayViewportAnchorConflict,
		},
		{
			name:       "placement_conflict_match_width",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportCenter, MatchWidth: true},
			wantCode:   ovRejectViewportPlacementConflict,
			wantDetail: 1 << 0,
			wantErr:    errOverlayViewportPlacementConflict,
		},
		{
			name:       "placement_conflict_all_bits",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportCenter, MatchWidth: true, Placement: OverlayAbove, Gap: 4},
			wantCode:   ovRejectViewportPlacementConflict,
			wantDetail: 0x07,
			wantErr:    errOverlayViewportPlacementConflict,
		},
		{
			name:       "placement_conflict_nan_gap",
			spec:       OverlaySpec{ViewportAlign: OverlayViewportCenter, Gap: nan},
			wantCode:   ovRejectViewportPlacementConflict,
			wantDetail: 1 << 2,
			wantErr:    errOverlayViewportPlacementConflict,
		},
		{
			name:     "conflicting_trigger_beats_viewport_anchor_conflict",
			spec:     OverlaySpec{ViewportAlign: OverlayViewportCenter, TriggerRef: ref, TriggerNode: 7, Position: &pos},
			wantCode: ovRejectConflictingTrigger,
			wantErr:  errOverlayConflictingTrigger,
		},
		{
			name:     "viewport_align_with_trigger_ref_and_default_below_is_valid",
			spec:     OverlaySpec{ViewportAlign: OverlayViewportCenter, TriggerRef: ref, Placement: OverlayBelow, Gap: float32(math.Copysign(0, -1))},
			wantCode: ovRejectNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sig, err := validateOverlaySpec(snapshotOverlaySpec(tc.spec))
			if tc.wantCode == ovRejectNone {
				if err != nil || sig.code != ovRejectNone {
					t.Fatalf("unexpected reject: sig=%+v err=%v", sig, err)
				}
				return
			}
			if sig.code != tc.wantCode || sig.detail != tc.wantDetail {
				t.Fatalf("sig = %+v, want code=%d detail=0x%x", sig, tc.wantCode, tc.wantDetail)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func assertSnapInBounds(t *testing.T, label string, pos, size float32, axis overlaySafeAxis, scale float32, bias snapBias) float32 {
	t.Helper()
	got := snapAxisInBounds(pos, size, axis, scale, bias)
	lo, hi := axis.safeMin, axis.safeMax
	if _, _, ok := resolveBoundSpan(axis.safeMin, axis.safeMax, size); !ok {
		lo, hi = 0, axis.viewLimit
		if _, _, okFull := resolveBoundSpan(0, axis.viewLimit, size); !okFull {
			if got != 0 {
				t.Fatalf("%s: oversize panel got %v, want 0", label, got)
			}
			return got
		}
	}
	if !isFinite(got) || got < lo || got+size > hi {
		t.Fatalf("%s: got=%v size=%v violates [%v, %v] (end=%v)", label, got, size, lo, hi, got+size)
	}
	return got
}

func TestOverlaySafeAxisAndMonotonicSnapEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("safe_axis_fallbacks", func(t *testing.T) {
		t.Parallel()
		if got := safeAxisRange(0, 10, 10, 100, 1); got != (overlaySafeAxis{}) {
			t.Fatalf("zero view got %+v", got)
		}
		full := overlaySafeAxis{safeMin: 0, safeMax: 200, layoutAvail: 200, viewLimit: 200}
		if got := safeAxisRange(200, -1, 0, 200, 1); got != full {
			t.Fatalf("zero/neg inset got %+v, want %+v", got, full)
		}
		if got := safeAxisRange(200, 10, 10, 0, 1); got != full {
			t.Fatalf("physDim=0 got %+v, want %+v", got, full)
		}
		if got := safeAxisRange(200, 120, 80, 200, 1); got != full {
			t.Fatalf("inset>=physDim got %+v, want %+v", got, full)
		}
		if got := safeAxisRange(200, float32(math.MaxFloat32), 0, 200, 2); got != full {
			t.Fatalf("overflow need got %+v, want %+v", got, full)
		}
		// Asymmetric physDim where loPx maps past logical view -> avail <= 0 falls back to full.
		smallFull := overlaySafeAxis{safeMin: 0, safeMax: 10, layoutAvail: 10, viewLimit: 10}
		if got := safeAxisRange(10, 15, 0, 20, 1); got != smallFull {
			t.Fatalf("avail<=0 got %+v, want %+v", got, smallFull)
		}
	})

	t.Run("large_coord_ulp_and_exact_bounds", func(t *testing.T) {
		t.Parallel()
		ax := safeAxisRange(64756124, 29872318, 0, 64756124, 1)
		if ax.safeMin+ax.layoutAvail > ax.safeMax {
			t.Fatalf("normalized safe axis overflowed: %+v", ax)
		}
		for _, bias := range []snapBias{snapStart, snapCenter, snapEnd} {
			assertSnapInBounds(t, "huge_start", ax.safeMin, 100, ax, 1, bias)
			assertSnapInBounds(t, "huge_end", ax.safeMax-100, 100, ax, 1, bias)
			assertSnapInBounds(t, "huge_avail", ax.safeMin, ax.layoutAvail, ax, 1, bias)
		}
	})

	t.Run("extreme_scale_max_float_and_1e7_binary_search", func(t *testing.T) {
		t.Parallel()
		const view float32 = 98.4472427
		const size float32 = 10.6555138
		ax := overlaySafeAxis{safeMin: 0, safeMax: view, layoutAvail: view, viewLimit: view}
		for _, bias := range []snapBias{snapStart, snapCenter, snapEnd} {
			assertSnapInBounds(t, "max_float32_scale", view, size, ax, math.MaxFloat32, bias)
			got := assertSnapInBounds(t, "scale_1e7", view-size, size, ax, 1e7, bias)
			if got == 0 {
				t.Fatalf("scale=1e7 bias=%d unexpectedly collapsed to 0", bias)
			}
		}
		// Tight interval narrower than 1px at scale=1 returns clamped coordinate.
		tight := overlaySafeAxis{safeMin: 10.3, safeMax: 10.7, layoutAvail: 0.4, viewLimit: 20}
		gotTight := snapAxisInBounds(10.5, 0.2, tight, 1, snapCenter)
		if gotTight != 10.5 || !(10.3 <= gotTight && gotTight+0.2 <= 10.7) {
			t.Fatalf("tight interval got=%v, want 10.5 within [10.3, 10.7]", gotTight)
		}
		// Negative zero input is normalized to +0.0.
		negZero := float32(math.Copysign(0, -1))
		gotZero := snapAxisInBounds(negZero, 10, overlaySafeAxis{safeMin: 0, safeMax: 100, layoutAvail: 100, viewLimit: 100}, math.MaxFloat32, snapStart)
		if gotZero != 0 || math.Signbit(float64(gotZero)) {
			t.Fatalf("negZero got %v (signbit=%v), want +0.0", gotZero, math.Signbit(float64(gotZero)))
		}
		// Rounding step-down: avail=0.5 converges in 1 Nextafter32 step;
		// avail=0.9 (0.5 <= avail < 1px) exhausts the 4-step bound and falls back to full.
		gotStep := safeAxisRange(10.5, 10, 0, 11, 1)
		if gotStep.safeMin != 10 || gotStep.safeMax != 10.5 || !(gotStep.safeMin+roundLayoutExtent(gotStep.layoutAvail, 1) <= gotStep.safeMax) {
			t.Fatalf("0.5px rounding step-down got %+v, want safe [10, 10.5] with rounded extent <= 10.5", gotStep)
		}
		exhaustFull := overlaySafeAxis{safeMin: 0, safeMax: 10.9, layoutAvail: 10, viewLimit: 10.9}
		if gotEx := safeAxisRange(10.9, 10, 0, 11, 1); gotEx != exhaustFull {
			t.Fatalf("exhausted rounding step-down got %+v, want full %+v", gotEx, exhaustFull)
		}
		// R2 P2-1/P2-3: px/s step preserves maximal fit and px==1 does not drop valid inset.
		if got800 := safeAxisRange(800, 10, 10, 1000, 1.25); got800.layoutAvail != float32(778.4) {
			t.Fatalf("800@1.25 (10,10) layoutAvail = %v, want 778.4", got800.layoutAvail)
		}
		if got116 := safeAxisRange(11.6, 10, 0, 12, 1); got116.safeMin != 10 || got116.layoutAvail != 1 {
			t.Fatalf("11.6@1 (10,0) got %+v, want safeMin=10 layoutAvail=1", got116)
		}
		if got200 := safeAxisRange(200, 198, 0, 260, 1.3); !(got200.safeMin > 198 && got200.safeMax == 200) {
			t.Fatalf("200@1.3 (198,0) dropped inset: got %+v", got200)
		}
		// Exact 2^23+1 hits fitLayoutAvail's px>=2 (px-1)/s branch because f32(8388609+0.5) rounds to even 8388610.
		if gotOdd := safeAxisRange(8388609, 0, 0, 8388609, 1); gotOdd.layoutAvail != 8388608 {
			t.Fatalf("8388609@1 layoutAvail = %v, want 8388608", gotOdd.layoutAvail)
		}
		// Sub-pixel full view (0.9@1) exhausts fitLayoutAvail and keeps fallback view.
		if gotSub := safeAxisRange(0.9, 0, 0, 1, 1); gotSub.layoutAvail != 0.9 {
			t.Fatalf("0.9@1 layoutAvail = %v, want 0.9", gotSub.layoutAvail)
		}
		// Non-finite and negative inputs on resolveBoundSpan / snapAxisInBounds.
		if _, _, ok := resolveBoundSpan(0, 10, -1); ok {
			t.Fatal("negative size must fail resolveBoundSpan")
		}
		if got := snapAxisInBounds(float32(math.NaN()), 5, ax, 1, snapStart); got != 0 {
			t.Fatalf("NaN pos got %v, want 0", got)
		}
		if got := snapAxisInBounds(50, 200, ax, 1, snapCenter); got != 0 {
			t.Fatalf("oversize panel got %v, want 0", got)
		}
		if got := clampAxisInBounds(50, 200, 0, 100); got != 0 {
			t.Fatalf("clampAxisInBounds oversize got %v, want 0", got)
		}
		if got := clampAxisInBounds(120, 20, 0, 100); got != 80 {
			t.Fatalf("clampAxisInBounds high got %v, want 80", got)
		}
		if _, ok := findMinValidGrid(10, 5, 0, 1); ok {
			t.Fatal("empty range must fail findMinValidGrid")
		}
		if _, ok := findMaxValidGrid(10, 5, 10, 1, 11, 1); ok {
			t.Fatal("empty range must fail findMaxValidGrid")
		}
		if _, ok := findMaxValidGrid(10, 12, 5, 1, 6, 1); ok {
			t.Fatal("unbounded low must fail findMaxValidGrid")
		}
	})

	t.Run("fractional_scales_1_3_and_2_625_and_half_pixel_round", func(t *testing.T) {
		t.Parallel()
		full := overlaySafeAxis{safeMin: 0, safeMax: 400, layoutAvail: 400, viewLimit: 400}
		if got := snapAxisInBounds(10.5, 20, full, 1, snapCenter); got != 11 {
			t.Fatalf("10.5@1x snapCenter = %v, want 11", got)
		}
		for _, scale := range []float32{1.3, 2.625} {
			phys := int(math.Ceil(float64(300) * float64(scale)))
			ax := safeAxisRange(300, 17.5, 23.25, phys, scale)
			for _, size := range []float32{0, 1, 13.7, 89.3, ax.layoutAvail} {
				for _, pos := range []float32{-50, ax.safeMin, ax.safeMin + 0.1, ax.safeMin + 42.37, ax.safeMax - size, 999} {
					for _, bias := range []snapBias{snapStart, snapCenter, snapEnd} {
						assertSnapInBounds(t, "frac_scale", pos, size, ax, scale, bias)
					}
				}
			}
		}
	})
}

func TestOverlayAnchorSelectionAndSafeBoxFallback(t *testing.T) {
	t.Parallel()
	box := overlaySafeBox{
		x: safeAxisRange(400, 20, 20, 400, 1), // safe [20, 380]
		y: safeAxisRange(300, 30, 30, 300, 1), // safe [30, 270]
	}

	t.Run("below_flips_inside_safe_box", func(t *testing.T) {
		t.Parallel()
		trig := Rect{X: 100, Y: 220, Width: 80, Height: 30}
		pr, flipH, flipV := computeOverlayPlacement(OverlayBelow, trig, Size{Width: 100, Height: 60}, 4, LayoutDirectionLeftToRight, box, false, 1)
		if flipH || !flipV {
			t.Fatalf("flips = (%v, %v), want (false, true)", flipH, flipV)
		}
		if pr.Y != 156 {
			t.Fatalf("flipped below Y = %v, want 156", pr.Y)
		}
	})

	t.Run("above_both_sides_no_fit_clamps_primary", func(t *testing.T) {
		t.Parallel()
		trig := Rect{X: 100, Y: 120, Width: 80, Height: 60}
		pr, _, flipV := computeOverlayPlacement(OverlayAbove, trig, Size{Width: 100, Height: 120}, 4, LayoutDirectionLeftToRight, box, false, 1)
		if flipV {
			t.Fatalf("expected primary clamped with flipV=false, got pr=%+v", pr)
		}
		if pr.Y != 30 {
			t.Fatalf("clamped above Y = %v, want safeMin 30", pr.Y)
		}
	})

	t.Run("panel_exceeds_safe_span_falls_back_to_full_viewport_with_flip", func(t *testing.T) {
		t.Parallel()
		// safe Y [30, 270] span=240 < panelH=250 <= viewH=300.
		trig := Rect{X: 100, Y: 260, Width: 80, Height: 20}
		pr, _, flipV := computeOverlayPlacement(OverlayBelow, trig, Size{Width: 100, Height: 250}, 4, LayoutDirectionLeftToRight, box, false, 1)
		if !flipV {
			t.Fatalf("expected full-viewport flipV=true, got pr=%+v", pr)
		}
		if pr.Y != 6 || pr.Y+pr.Height > 300 {
			t.Fatalf("full-viewport flipped pr=%+v, want Y=6", pr)
		}
	})

	t.Run("beside_flip_inherit_and_rtl_and_default_branch", func(t *testing.T) {
		t.Parallel()
		trig := Rect{X: 160, Y: 100, Width: 60, Height: 30}
		// Inherited flip takes left side even when right side fits.
		pr, flipH, _ := computeOverlayPlacement(OverlayBeside, trig, Size{Width: 80, Height: 40}, 4, LayoutDirectionLeftToRight, box, true, 1)
		if !flipH || pr.X != 76 {
			t.Fatalf("inheritBesideFlip got pr=%+v flipH=%v, want X=76 flipH=true", pr, flipH)
		}
		// When flipped side does not fit, falls back to normal side.
		trigLeft := Rect{X: 30, Y: 100, Width: 60, Height: 30}
		pr2, flipH2, _ := computeOverlayPlacement(OverlayBeside, trigLeft, Size{Width: 80, Height: 40}, 4, LayoutDirectionLeftToRight, box, true, 1)
		if flipH2 || pr2.X != 94 {
			t.Fatalf("inheritBesideFlip blocked got pr=%+v flipH=%v, want X=94 flipH=false", pr2, flipH2)
		}
		// RTL below aligns trailing edge and beside flips normally when trailing doesn't fit.
		prRTL, _, _ := computeOverlayPlacement(OverlayBelow, Rect{X: 50, Y: 50, Width: 100, Height: 30}, Size{Width: 60, Height: 40}, 4, LayoutDirectionRightToLeft, box, false, 1)
		if prRTL.X != 90 {
			t.Fatalf("RTL below X = %v, want 90", prRTL.X)
		}
		prRTLBeside, flipRTL, _ := computeOverlayPlacement(OverlayBeside, Rect{X: 30, Y: 50, Width: 60, Height: 30}, Size{Width: 80, Height: 40}, 4, LayoutDirectionRightToLeft, box, false, 1)
		if !flipRTL || prRTLBeside.X != 94 {
			t.Fatalf("RTL beside flip got pr=%+v flip=%v, want X=94 flip=true", prRTLBeside, flipRTL)
		}
		// Beside where neither side fits clamps primary side into safe box.
		prClamp, flipClamp, _ := computeOverlayPlacement(OverlayBeside, Rect{X: 160, Y: 50, Width: 80, Height: 30}, Size{Width: 200, Height: 40}, 4, LayoutDirectionLeftToRight, box, false, 1)
		if flipClamp || prClamp.X != 180 {
			t.Fatalf("beside both no-fit got pr=%+v flip=%v, want X=180 flip=false", prClamp, flipClamp)
		}
		prDef, _, _ := computeOverlayPlacement(OverlayPlacement(9), trig, Size{Width: 60, Height: 40}, 4, LayoutDirectionLeftToRight, box, false, 1)
		if prDef.Y != 134 {
			t.Fatalf("default placement Y = %v, want 134", prDef.Y)
		}
	})
}

func TestOverlayAsymmetricBufferSizerMatchWidthAndOracle(t *testing.T) {
	var order []string
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{order: &order}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{
			plat:   plat,
			opts:   opts,
			h:      h,
			width:  opts.Width,
			height: opts.Height,
			scale:  1,
			bufW:   301,
			bufH:   200,
			order:  &order,
		}
		return fakeRealWindowExtended{fw}, nil
	}

	app := NewApp()
	trigRef := NewRef()
	inset := NewState(EdgeInsets{Left: 1})
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, err := a.OpenWindow(WindowOptions{Width: 300, Height: 200}, Func(func(cx *Cx) Element {
			return Column(
				Div().Ref(trigRef).Style(NewStyle().Width(100).Height(30).Build()),
				Overlay(OverlaySpec{
					AnchorRef:     trigRef,
					MatchWidth:    true,
					ViewportInset: inset.Get(cx),
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().MinWidthPercent(100).Height(40).Build()).ID("asym-mw")
					},
				}),
			)
		}))
		if err != nil {
			return err
		}
		w.pipeline.verifyIncremental = true
		fw.h.Frame(platform.FrameInfo{})
		if w.pipeline.lastVerifyErr != nil {
			t.Fatalf("Oracle verify error: %v", w.pipeline.lastVerifyErr)
		}
		if w.host.physWidth != 301 {
			t.Fatalf("physWidth = %d, want 301", w.host.physWidth)
		}
		nid, err := w.pipeline.tree.lookupByID("asym-mw")
		if err != nil {
			t.Fatal(err)
		}
		n := w.pipeline.tree.arena.resolve(nid)
		if n.bounds.X != 1 || n.bounds.Width != 299 || n.bounds.X+n.bounds.Width > 300 {
			t.Fatalf("asym MatchWidth bounds = %+v, want X=1 Width=299 (right<=300)", n.bounds)
		}
		if len(w.pipeline.tree.overlays) != 1 {
			t.Fatalf("overlays len = %d, want 1", len(w.pipeline.tree.overlays))
		}
		ov := w.pipeline.tree.arena.resolve(w.pipeline.tree.overlays[0]).overlayCold()
		if ov.lastMatchSig.safeWidth != 299 {
			t.Fatalf("lastMatchSig.safeWidth = %v, want 299", ov.lastMatchSig.safeWidth)
		}
		// Add Right=1: physW=301 -> safeMax=min(300, 300)=300, safeWidth=299;
		// then shrink physW=300 keeping logical width=300 -> safeMax=299, safeWidth=298.
		inset.Set(EdgeInsets{Left: 1, Right: 1})
		fw.h.Frame(platform.FrameInfo{})
		if w.pipeline.lastVerifyErr != nil {
			t.Fatalf("Oracle verify error after Right=1: %v", w.pipeline.lastVerifyErr)
		}
		if ov.lastMatchSig.safeWidth != 299 {
			t.Fatalf("Left=1,Right=1 @ physW=301 safeWidth = %v, want 299", ov.lastMatchSig.safeWidth)
		}
		fw.bufW = 300
		fw.h.Resized(300, 200, 1)
		fw.h.Frame(platform.FrameInfo{})
		if w.pipeline.lastVerifyErr != nil {
			t.Fatalf("Oracle verify error after resize: %v", w.pipeline.lastVerifyErr)
		}
		if ov.lastMatchSig.safeWidth != 298 {
			t.Fatalf("post-resize safeWidth = %v, want 298", ov.lastMatchSig.safeWidth)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOverlayFaultCloseFourLevelFallback(t *testing.T) {
	t.Parallel()

	t.Run("unit_all_four_levels", func(t *testing.T) {
		t.Parallel()
		// Level 1: below inside safe box (snapStart).
		safe := safeAxisRange(200, 20, 20, 200, 1) // [20, 180]
		if y := placeFaultCloseY(Rect{Y: 40, Height: 50}, 28, safe, 1); y != 98 {
			t.Fatalf("level 1 Y = %v, want 98", y)
		}
		// Level 2: above inside safe box (snapEnd).
		if y := placeFaultCloseY(Rect{Y: 120, Height: 50}, 28, safe, 1); y != 84 {
			t.Fatalf("level 2 Y = %v, want 84", y)
		}
		// Level 3: inside panel ∩ safe bottom (snapEnd).
		if y := placeFaultCloseY(Rect{Y: 10, Height: 170}, 28, safe, 1); y != 152 {
			t.Fatalf("level 3 Y = %v, want 152", y)
		}
		// Level 4 (below, !flipped -> snapStart): viewH=100, scale=0.1, safe=[70,80], panel=[0,61].
		// Use Top=69, Bottom=19 so conservative Ceil(inset*float32(0.1)) produces exact [70, 80] @ physH=10.
		safeSmall := safeAxisRange(100, 69, 19, 10, 0.1)
		if safeSmall.safeMin != 70 || safeSmall.safeMax != 80 {
			t.Fatalf("safeSmall = %+v, want [70, 80]", safeSmall)
		}
		if y := placeFaultCloseY(Rect{Y: 0, Height: 61}, 30, safeSmall, 0.1); y != 70 {
			t.Fatalf("level 4 below snapStart Y = %v, want 70 (must not enter panel [0,61])", y)
		}
		// Level 4 (above, flipped -> snapEnd): panel=[39,100], below overflows, above=1 -> Floor(0.1)/0.1=0.
		if y := placeFaultCloseY(Rect{Y: 39, Height: 61}, 30, safeSmall, 0.1); y != 0 {
			t.Fatalf("level 4 above snapEnd Y = %v, want 0 (must not enter panel [39,100])", y)
		}
		// Also verify exact float32(0.1) Ceil rounding on Top=70, Bottom=20 @ physH=10 degenerates to full [0, 100].
		safeDeg := safeAxisRange(100, 70, 20, 10, 0.1)
		if safeDeg.safeMin != 0 || safeDeg.safeMax != 100 {
			t.Fatalf("safeDeg = %+v, want [0, 100] (Ceil(70*f32(0.1))+Ceil(20*f32(0.1))=11>=10)", safeDeg)
		}
		// P1-1 regression: float32 subtraction/addition round-trip must not reject valid Level 2 / Level 3 slots.
		safeP1 := overlaySafeAxis{safeMin: 10, safeMax: 180, layoutAvail: 170, viewLimit: 300}
		yP1 := placeFaultCloseY(Rect{Y: 10, Height: 150.3}, 32.1, safeP1, 1.0)
		if !(yP1 >= 10 && yP1+32.1 <= 160.3) {
			t.Fatalf("P1-1 scale=1.0 Level 3 got %v (end=%v), want inside [10, 160.3]", yP1, yP1+32.1)
		}
		safe2625 := safeAxisRange(300, 10, 10, 788, 2.625)
		btn2625 := float32(74.0 / 2.625)
		y2625L3 := placeFaultCloseY(Rect{Y: 20, Height: 270}, btn2625, safe2625, 2.625)
		if !(y2625L3 >= safe2625.safeMin && y2625L3+btn2625 <= safe2625.safeMax) {
			t.Fatalf("P1-1 scale=2.625 Level 3 got %v (end=%v), want inside [%v, %v]", y2625L3, y2625L3+btn2625, safe2625.safeMin, safe2625.safeMax)
		}
		y2625L2 := placeFaultCloseY(Rect{Y: 298, Height: 20}, btn2625, safe2625, 2.625)
		if !(y2625L2 >= safe2625.safeMin && y2625L2+btn2625 <= safe2625.safeMax && y2625L2+btn2625 <= 298-faultCloseGap) {
			t.Fatalf("P1-1 scale=2.625 Level 2 got %v (end=%v), want inside [%v, %v]", y2625L2, y2625L2+btn2625, safe2625.safeMin, safe2625.safeMax)
		}
		safe15 := overlaySafeAxis{safeMin: 0, safeMax: 200, layoutAvail: 200, viewLimit: 200}
		panelY15 := float32(160.0 / 1.5)
		btn15 := float32(49.0 / 1.5)
		y15 := placeFaultCloseY(Rect{Y: panelY15, Height: 60}, btn15, safe15, 1.5)
		if !(y15 >= 0 && y15+btn15 <= panelY15-faultCloseGap) {
			t.Fatalf("P1-1 scale=1.5 Level 2 got %v (end=%v), want <= %v", y15, y15+btn15, panelY15-faultCloseGap)
		}
		safeHuge := overlaySafeAxis{safeMin: 0, safeMax: 64756124, layoutAvail: 64756124, viewLimit: 100000000}
		if yHuge := placeFaultCloseY(Rect{Y: 64756200, Height: 50}, 30, safeHuge, 1); yHuge != 64756092 {
			t.Fatalf("P1-1 huge Level 2 got %v, want 64756092", yHuge)
		}
	})

	t.Run("pipeline_fault_close_with_inset_and_empty_content", func(t *testing.T) {
		t.Parallel()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Scale:  1,
			Root: Overlay(OverlaySpec{
				ViewportAlign: OverlayViewportCenter,
				ViewportInset: EdgeInsets{Top: 40, Right: 20, Bottom: 10, Left: 60},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(100).Height(50).Build())
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		p := hc.win.pipeline
		ovNode := p.tree.arena.resolve(p.tree.overlays[0])
		ov := ovNode.overlayCold()
		ov.faultActive = true
		ctx := &overlayRunCtx{
			baseTheme: hc.app.Theme(),
			baseDir:   LayoutDirectionLeftToRight,
			width:     300,
			height:    200,
			scale:     1,
			physW:     300,
			physH:     200,
			viewport:  Rect{Width: 300, Height: 200},
		}
		p.syncOverlayFaultCloseSlots(ctx)
		closeBtn := overlayFaultCloseChild(ovNode)
		if closeBtn == nil {
			t.Fatal("expected fault close slot button")
		}
		if closeBtn.bounds.Y < ov.placed.PanelRect.Y+ov.placed.PanelRect.Height+faultCloseGap {
			t.Fatalf("fault close btn = %+v did not sit below panel %+v", closeBtn.bounds, ov.placed.PanelRect)
		}
		// Empty/unusable content centers close button in safe box [60..280, 40..190].
		ov.placed.PanelRect = Rect{}
		p.placeOverlayFaultClose(ovNode, ov, closeBtn, ctx)
		wantCenterX := float32(60) + (220-closeBtn.bounds.Width)/2
		wantCenterY := float32(40) + (150-closeBtn.bounds.Height)/2
		if math.Abs(float64(closeBtn.bounds.X-wantCenterX)) > 1 || math.Abs(float64(closeBtn.bounds.Y-wantCenterY)) > 1 {
			t.Fatalf("empty-content fault btn = %+v, want near (%v, %v)", closeBtn.bounds, wantCenterX, wantCenterY)
		}
	})
}

func TestOverlayMultiLayerFastPathSafeWidthResync(t *testing.T) {
	t.Parallel()
	trigA := NewRef()
	trigB := NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  320,
		Height: 240,
		Scale:  1,
		Root: Column(
			Div().Ref(trigA).Style(NewStyle().Width(80).Height(24).Build()),
			Div().Ref(trigB).Style(NewStyle().Width(80).Height(24).Build()),
			Overlay(OverlaySpec{
				AnchorRef:     trigA,
				MatchWidth:    true,
				ViewportInset: EdgeInsets{Left: 20},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().MinWidthPercent(100).Height(30).Build()).ID("multi-ov-a")
				},
			}),
			Overlay(OverlaySpec{
				AnchorRef: trigB,
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("multi-ov-b")
				},
			}),
		),
	})
	assertNoVerifyErr(t, hc)
	p := hc.win.pipeline
	ctx := &overlayRunCtx{
		baseTheme: hc.app.Theme(),
		baseDir:   LayoutDirectionLeftToRight,
		width:     320,
		height:    240,
		scale:     1,
		physW:     310, // Simulated asymmetric physW change shrinks safeWidth.
		physH:     240,
		viewport:  Rect{Width: 320, Height: 240},
	}
	if p.canRunOverlayFastPath(p.tree.rootNode(), ctx, nil) {
		t.Fatal("expected multi-overlay fast path rejected when safeWidth changed")
	}
	if ok, _, _ := p.runOverlayFastPath(p.tree.rootNode(), ctx, nil); ok {
		t.Fatal("expected runOverlayFastPath to bail out when safeWidth changed")
	}
}

func TestOverlayRoundingScaleSafeBoxEndToEnd(t *testing.T) {
	t.Parallel()

	t.Run("standard_125_percent_width_constraints", func(t *testing.T) {
		t.Parallel()
		inset := EdgeInsets{Left: 10, Right: 10}
		physW := viewportPhysPixels(800, 1.25)
		safeX := safeAxisRange(800, 10, 10, physW, 1.25)
		for _, align := range []OverlayViewportAlign{OverlayViewportTopStart, OverlayViewportTopEnd} {
			for _, tc := range []struct {
				name  string
				style Style
			}{
				{"width_100pct", NewStyle().WidthPercent(100).Height(40).Build()},
				{"max_width_100pct", NewStyle().Width(900).MaxWidthPercent(100).Height(40).Build()},
				{"min_width_100pct", NewStyle().MinWidthPercent(100).Height(40).Build()},
			} {
				var placed PlacedOverlay
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  800,
					Height: 600,
					Scale:  1.25,
					Root: Overlay(OverlaySpec{
						ViewportAlign: align,
						ViewportInset: inset,
						OnPlaced:      func(_ *Cx, pl PlacedOverlay) { placed = pl },
						Content: func(*Cx) Element {
							return Div().Style(tc.style)
						},
					}),
				})
				assertNoVerifyErr(t, hc)
				pr := placed.PanelRect
				if pr.X < safeX.safeMin || pr.X+pr.Width > safeX.safeMax || pr.X == 0 {
					t.Fatalf("align=%d %s: PanelRect=%+v escaped safeX=[%v, %v]", align, tc.name, pr, safeX.safeMin, safeX.safeMax)
				}
			}
		}
	})

	t.Run("scale_1_3_asymmetric_center_and_modal_and_200_6_at_1x", func(t *testing.T) {
		t.Parallel()
		inset13 := EdgeInsets{Left: 16, Right: 40}
		safe13 := safeAxisRange(800, 16, 40, viewportPhysPixels(800, 1.3), 1.3)
		for _, modal := range []bool{false, true} {
			spec := OverlaySpec{
				Modal:         modal,
				ViewportInset: inset13,
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().WidthPercent(100).Height(40).Build())
				},
			}
			if !modal {
				spec.ViewportAlign = OverlayViewportCenter
			}
			var placed PlacedOverlay
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  800,
				Height: 600,
				Scale:  1.3,
				Root:   Overlay(specWithOnPlaced(spec, func(_ *Cx, pl PlacedOverlay) { placed = pl })),
			})
			assertNoVerifyErr(t, hc)
			pr := placed.PanelRect
			if pr.X < safe13.safeMin || pr.X+pr.Width > safe13.safeMax {
				t.Fatalf("modal=%v 1.3x PanelRect=%+v escaped safeX=[%v, %v]", modal, pr, safe13.safeMin, safe13.safeMax)
			}
		}
		inset1 := EdgeInsets{Left: 10}
		safe1 := safeAxisRange(200.6, 10, 0, viewportPhysPixels(200.6, 1), 1)
		var placed1 PlacedOverlay
		hc1 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  200.6,
			Height: 200,
			Scale:  1,
			Root: Overlay(OverlaySpec{
				ViewportAlign: OverlayViewportTopStart,
				ViewportInset: inset1,
				OnPlaced:      func(_ *Cx, pl PlacedOverlay) { placed1 = pl },
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().WidthPercent(100).Height(40).Build())
				},
			}),
		})
		assertNoVerifyErr(t, hc1)
		if placed1.PanelRect.X < safe1.safeMin || placed1.PanelRect.X+placed1.PanelRect.Width > safe1.safeMax {
			t.Fatalf("200.6@1x PanelRect=%+v escaped safeX=[%v, %v]", placed1.PanelRect, safe1.safeMin, safe1.safeMax)
		}
	})

	t.Run("zero_inset_rounding_bounds_and_exact_800", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			width     float32
			scale     float32
			modal     bool
			align     OverlayViewportAlign
			wantExact float32
		}{
			{"802_at_1_25_align", 802, 1.25, false, OverlayViewportTopStart, 801.6},
			{"802_at_1_25_modal", 802, 1.25, true, OverlayViewportUnset, 801.6},
			{"200_5_at_1_0_align", 200.5, 1, false, OverlayViewportTopEnd, 200},
			{"200_5_at_1_0_modal", 200.5, 1, true, OverlayViewportUnset, 200},
			{"800_at_1_25_exact", 800, 1.25, false, OverlayViewportTopStart, 800},
		} {
			var placed PlacedOverlay
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  tc.width,
				Height: 300,
				Scale:  tc.scale,
				Root: Overlay(OverlaySpec{
					Modal:         tc.modal,
					ViewportAlign: tc.align,
					OnPlaced:      func(_ *Cx, pl PlacedOverlay) { placed = pl },
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().WidthPercent(100).Height(40).Build())
					},
				}),
			})
			assertNoVerifyErr(t, hc)
			pr := placed.PanelRect
			if pr.X < 0 || pr.X+pr.Width > tc.width {
				t.Fatalf("%s: PanelRect=%+v escaped [0, %v]", tc.name, pr, tc.width)
			}
			if pr.Width != tc.wantExact {
				t.Fatalf("%s: PanelRect.Width=%v, want %v", tc.name, pr.Width, tc.wantExact)
			}
		}
	})

	t.Run("fractional_dpi_matrix", func(t *testing.T) {
		t.Parallel()
		scales := []float32{1.25, 1.3, 1.5, 1.75, 2.25, 2.625}
		widths := []float32{320, 480, 640, 800, 1024}
		insets := []EdgeInsets{
			{},
			{Left: 10, Right: 10},
			{Left: 16, Right: 40},
			{Left: 1, Right: 0},
			{Left: 0, Right: 13.5},
		}
		for _, scale := range scales {
			for _, w := range widths {
				physW := viewportPhysPixels(w, scale)
				for _, inset := range insets {
					safeX := safeAxisRange(w, inset.Left, inset.Right, physW, scale)
					var placed PlacedOverlay
					hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
						Width:  w,
						Height: 400,
						Scale:  scale,
						Root: Overlay(OverlaySpec{
							ViewportAlign: OverlayViewportTopEnd,
							ViewportInset: inset,
							OnPlaced:      func(_ *Cx, pl PlacedOverlay) { placed = pl },
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().WidthPercent(100).Height(32).Build())
							},
						}),
					})
					assertNoVerifyErr(t, hc)
					pr := placed.PanelRect
					if !(inset.Left == 0 && inset.Right == 0) && safeX.safeMin == 0 && safeX.safeMax == w {
						t.Fatalf("scale=%v w=%v inset=%+v unexpectedly dropped inset to full", scale, w, inset)
					}
					if pr.Width <= 0 || pr.X < safeX.safeMin || pr.X+pr.Width > safeX.safeMax {
						t.Fatalf("scale=%v w=%v inset=%+v PanelRect=%+v escaped safeX=[%v, %v]", scale, w, inset, pr, safeX.safeMin, safeX.safeMax)
					}
					if gap := (safeX.safeMax - safeX.safeMin) - pr.Width; gap > 1/scale+1e-4 {
						t.Fatalf("scale=%v w=%v inset=%+v lost too much width: gap=%v > %v", scale, w, inset, gap, 1/scale+1e-4)
					}
				}
			}
		}
	})
}

func specWithOnPlaced(spec OverlaySpec, fn func(*Cx, PlacedOverlay)) OverlaySpec {
	spec.OnPlaced = fn
	return spec
}

func TestOverlayPassThroughChildDoesNotAbsorbModalOutsideDismiss(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		passThrough   bool
		pointerType   PointerType
		pointerID     PointerID
		wantModalHits int
		wantChildHits int
	}{
		{"passthrough_mouse_dismisses_both", true, PointerMouse, MousePointerID, 1, 1},
		{"passthrough_touch_dismisses_both", true, PointerTouch, 42, 1, 1},
		{"interactive_child_absorbs_modal_dismiss", false, PointerMouse, MousePointerID, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			modalHits := 0
			childHits := 0
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Scale:  1,
				Root: Overlay(OverlaySpec{
					Modal:                 true,
					Scrim:                 true,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss: func(*Cx) {
						modalHits++
					},
					Content: func(*Cx) Element {
						return Column(
							Div().Style(NewStyle().Width(120).Height(80).Build()).ID("pt-modal-body"),
							Overlay(OverlaySpec{
								PassThrough:           tc.passThrough,
								DismissOnOutsideClick: true,
								OnDismiss: func(*Cx) {
									childHits++
								},
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("pt-child-body")
								},
							}),
						)
					},
				}),
			})
			assertNoVerifyErr(t, hc)
			tree := hc.win.pipeline.tree
			if len(tree.overlays) != 2 {
				t.Fatalf("overlays len = %d, want 2", len(tree.overlays))
			}
			modalNode := activeModalNode(tree)
			if modalNode == nil {
				t.Fatal("expected active modal node")
			}
			foundAttached := false
			for _, id := range tree.overlays {
				if id == modalNode.id {
					continue
				}
				childOv := tree.arena.resolve(id).overlayCold()
				if childOv.isAttachedChild() && childOv.ownerModalID == modalNode.id {
					foundAttached = true
				}
			}
			if !foundAttached {
				t.Fatal("expected child overlay to be attached to top modal")
			}
			backdrop := Point{X: 5, Y: 5}
			hc.win.sendPointer(PointerEvent{
				Phase:     PointerDown,
				Type:      tc.pointerType,
				PointerID: tc.pointerID,
				Button:    PointerButtonPrimary,
				Position:  backdrop,
			})
			hc.win.sendPointer(PointerEvent{
				Phase:     PointerUp,
				Type:      tc.pointerType,
				PointerID: tc.pointerID,
				Button:    PointerButtonPrimary,
				Position:  backdrop,
			})
			if modalHits != tc.wantModalHits || childHits != tc.wantChildHits {
				t.Fatalf("dismiss hits: modal=%d child=%d, want %d/%d", modalHits, childHits, tc.wantModalHits, tc.wantChildHits)
			}
		})
	}

	t.Run("nested_under_passthrough_does_not_absorb_outer_modal_dismiss", func(t *testing.T) {
		t.Parallel()
		modalHits := 0
		ptHits := 0
		nestedHits := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Overlay(OverlaySpec{
				Modal:                 true,
				Scrim:                 true,
				DismissOnOutsideClick: true,
				ConsumeOutsideClick:   true,
				OnDismiss:             func(*Cx) { modalHits++ },
				Content: func(*Cx) Element {
					return Column(
						Div().Style(NewStyle().Width(120).Height(80).Build()),
						Overlay(OverlaySpec{
							PassThrough:           true,
							DismissOnOutsideClick: true,
							OnDismiss:             func(*Cx) { ptHits++ },
							Content: func(*Cx) Element {
								return Column(
									Div().Style(NewStyle().Width(80).Height(30).Build()),
									Overlay(OverlaySpec{
										PassThrough:           false,
										DismissOnOutsideClick: true,
										OnDismiss:             func(*Cx) { nestedHits++ },
										Content: func(*Cx) Element {
											return Div().Style(NewStyle().Width(40).Height(20).Build())
										},
									}),
								)
							},
						}),
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		tree := hc.win.pipeline.tree
		if len(tree.overlays) != 3 {
			t.Fatalf("overlays len = %d, want 3", len(tree.overlays))
		}
		backdrop := Point{X: 5, Y: 5}
		sendMouseDown(hc.win, PointerButtonPrimary, backdrop)
		sendMouseUp(hc.win, PointerButtonPrimary, backdrop)
		if modalHits != 1 || ptHits != 1 || nestedHits != 1 {
			t.Fatalf("dismiss hits: modal=%d pt=%d nested=%d, want 1/1/1", modalHits, ptHits, nestedHits)
		}
	})

	t.Run("independent_modal_under_passthrough_still_isolated", func(t *testing.T) {
		t.Parallel()
		outerHits := 0
		ptHits := 0
		innerModalHits := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  1,
			Root: Overlay(OverlaySpec{
				PassThrough:           true,
				DismissOnOutsideClick: true,
				OnDismiss:             func(*Cx) { outerHits++ },
				Content: func(*Cx) Element {
					return Column(
						Div().Style(NewStyle().Width(80).Height(30).Build()),
						Overlay(OverlaySpec{
							Modal:                 true,
							Scrim:                 true,
							DismissOnOutsideClick: true,
							ConsumeOutsideClick:   true,
							OnDismiss:             func(*Cx) { innerModalHits++ },
							Content: func(*Cx) Element {
								return Column(
									Div().Style(NewStyle().Width(100).Height(60).Build()),
									Overlay(OverlaySpec{
										PassThrough:           false,
										DismissOnOutsideClick: true,
										OnDismiss:             func(*Cx) { ptHits++ },
										Content: func(*Cx) Element {
											return Div().Style(NewStyle().Width(40).Height(20).Build())
										},
									}),
								)
							},
						}),
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		backdrop := Point{X: 5, Y: 5}
		sendMouseDown(hc.win, PointerButtonPrimary, backdrop)
		sendMouseUp(hc.win, PointerButtonPrimary, backdrop)
		if innerModalHits != 0 || ptHits != 1 {
			t.Fatalf("independent modal under PassThrough: innerModal=%d child=%d outer=%d, want innerModal=0 child=1", innerModalHits, ptHits, outerHits)
		}
	})
}
