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
		if got := snapAxisInBounds(10.5, 0.2, tight, 1, snapCenter); got != 10.4 {
			if got < 10.3 || got+0.2 > 10.7 {
				t.Fatalf("tight interval escaped bounds: got=%v", got)
			}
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
