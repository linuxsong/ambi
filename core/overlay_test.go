package core

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func newOverlayOracleHeadless(t *testing.T, cfg corebridge.HeadlessConfig) *headlessCore {
	t.Helper()
	if cfg.Width == 0 {
		cfg.Width = 400
	}
	if cfg.Height == 0 {
		cfg.Height = 300
	}
	if cfg.Scale == 0 {
		cfg.Scale = 1
	}
	cfg.ManualClock = true
	cfg.VerifyIncremental = true
	cfg.VerifyIncrementalSet = true
	hc := newHeadlessCore(cfg)
	t.Cleanup(hc.Close)
	return hc
}

func assertNoVerifyErr(t *testing.T, hc *headlessCore) {
	t.Helper()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func findOverlayHost(n *RenderNode) *RenderNode {
	if n == nil {
		return nil
	}
	if n.isOverlayHost() {
		return n
	}
	for _, ch := range n.children {
		if got := findOverlayHost(ch); got != nil {
			return got
		}
	}
	return nil
}

func TestOverlayGeometryFlipRTLBesideAndMatchWidth(t *testing.T) {
	t.Parallel()

	t.Run("value_snapshot_prevents_same_frame_alias", func(t *testing.T) {
		t.Parallel()
		pos := Point{X: 20, Y: 30}
		rect := Rect{X: 40, Y: 50, Width: 80, Height: 24}
		ovPos := Overlay(OverlaySpec{
			Position: &pos,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("pos-panel")
			},
		})
		ovRect := Overlay(OverlaySpec{
			AnchorRect: &rect,
			Placement:  OverlayBelow,
			Gap:        4,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("rect-panel")
			},
		})
		// Mutate caller-owned values after Overlay(...) returned.
		pos = Point{X: 300, Y: 250}
		rect = Rect{X: 250, Y: 200, Width: 10, Height: 10}

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(ovPos, ovRect),
		})
		assertNoVerifyErr(t, hc)
		p1, err := hc.Inspect("pos-panel")
		if err != nil {
			t.Fatal(err)
		}
		if p1.Bounds.X != 20 || p1.Bounds.Y != 30 {
			t.Fatalf("pos-panel bounds = %+v, want (20,30)", p1.Bounds)
		}
		p2, err := hc.Inspect("rect-panel")
		if err != nil {
			t.Fatal(err)
		}
		if p2.Bounds.X != 40 || p2.Bounds.Y != 78 {
			t.Fatalf("rect-panel bounds = %+v, want (40,78)", p2.Bounds)
		}
	})

	t.Run("gap_and_anchor_rect_clamping", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			gap  float32
			rect Rect
		}{
			{"negative_gap_and_size", -10, Rect{X: 20, Y: 30, Width: -50, Height: -12}},
			{"nan_gap", float32(math.NaN()), Rect{X: 20, Y: 30, Width: 0, Height: 0}},
			{"inf_gap", float32(math.Inf(1)), Rect{X: 20, Y: 30, Width: 0, Height: 0}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r := tc.rect
				var got PlacedOverlay
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Overlay(OverlaySpec{
						AnchorRect: &r,
						Placement:  OverlayBelow,
						Gap:        tc.gap,
						OnPlaced:   func(_ *Cx, p PlacedOverlay) { got = p },
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(50).Height(20).Build()).ID("clamped")
						},
					}),
				})
				assertNoVerifyErr(t, hc)
				if got.TriggerRect != (Rect{X: 20, Y: 30, Width: 0, Height: 0}) {
					t.Fatalf("TriggerRect = %+v, want (20,30,0,0)", got.TriggerRect)
				}
				if got.PanelRect.X != 20 || got.PanelRect.Y != 30 {
					t.Fatalf("PanelRect = %+v, want (20,30)", got.PanelRect)
				}
			})
		}
	})

	t.Run("flip_below_above_beside_and_rtl", func(t *testing.T) {
		t.Parallel()
		// OverlayBelow flips above when bottom overflows.
		bottom := Rect{X: 100, Y: 280, Width: 80, Height: 20}
		var pBelow PlacedOverlay
		// OverlayAbove flips below when top overflows.
		top := Rect{X: 100, Y: 5, Width: 80, Height: 20}
		var pAbove PlacedOverlay
		// OverlayBeside LTR flips left when right overflows.
		right := Rect{X: 330, Y: 100, Width: 50, Height: 20}
		var pBesideLTR PlacedOverlay
		// Both sides fail to fit -> stays on normal side clamped.
		tight := Rect{X: 50, Y: 100, Width: 40, Height: 20}
		var pTight PlacedOverlay

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRect: &bottom,
					Placement:  OverlayBelow,
					Gap:        4,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pBelow = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(40).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &top,
					Placement:  OverlayAbove,
					Gap:        4,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pAbove = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(40).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &right,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pBesideLTR = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &tight,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pTight = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(360).Height(20).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if !pBelow.Flipped || pBelow.PanelRect.Y != 236 {
			t.Fatalf("below flip = %+v, want Flipped=true Y=236", pBelow)
		}
		if !pAbove.Flipped || pAbove.PanelRect.Y != 29 {
			t.Fatalf("above flip = %+v, want Flipped=true Y=29", pAbove)
		}
		if !pBesideLTR.Flipped || pBesideLTR.PanelRect.X != 266 {
			t.Fatalf("beside LTR flip = %+v, want Flipped=true X=266", pBesideLTR)
		}
		if pTight.Flipped || pTight.PanelRect.X != 40 {
			t.Fatalf("beside both-no-fit = %+v, want Flipped=false X=40", pTight)
		}

		// RTL alignment and Beside flip.
		rtlAnchor := Rect{X: 120, Y: 40, Width: 60, Height: 20}
		rtlLeft := Rect{X: 20, Y: 100, Width: 50, Height: 20}
		var pRTLBelow, pRTLBeside PlacedOverlay
		hcRTL := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:     400,
			Height:    300,
			Direction: corebridge.LayoutDirectionRightToLeft,
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRect: &rtlAnchor,
					Placement:  OverlayBelow,
					Gap:        2,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pRTLBelow = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(100).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &rtlLeft,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(_ *Cx, p PlacedOverlay) { pRTLBeside = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(20).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hcRTL)
		if pRTLBelow.PanelRect.X != 80 {
			t.Fatalf("RTL below X = %v, want 80 (right-aligned to 120+60-100)", pRTLBelow.PanelRect.X)
		}
		if !pRTLBeside.Flipped || pRTLBeside.PanelRect.X != 74 {
			t.Fatalf("RTL beside flip = %+v, want Flipped=true X=74", pRTLBeside)
		}
	})

	t.Run("beside_inherits_only_ancestor_beside_horizontal_flip", func(t *testing.T) {
		t.Parallel()
		parentRef := NewRef()
		childAnchor := NewRef()
		belowParentRef := NewRef()
		var subBeside, subFromBelow PlacedOverlay

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				// Beside parent flips left (X=266). Child Beside has room on both sides and inherits left flip.
				Div().Ref(parentRef).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRect: &Rect{X: 340, Y: 40, Width: 40, Height: 20},
					Placement:  OverlayBeside,
					Gap:        4,
					Content: func(*Cx) Element {
						return Div().Ref(childAnchor).Style(NewStyle().Width(80).Height(24).Build()).Child(
							Overlay(OverlaySpec{
								AnchorRef: childAnchor,
								Placement: OverlayBeside,
								Gap:       2,
								OnPlaced:  func(_ *Cx, p PlacedOverlay) { subBeside = p },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(50).Height(20).Build())
								},
							}),
						)
					},
				}),
				// Below parent flips vertically; child Beside must NOT inherit vertical flip.
				Overlay(OverlaySpec{
					AnchorRect: &Rect{X: 120, Y: 280, Width: 40, Height: 20},
					Placement:  OverlayBelow,
					Gap:        2,
					Content: func(*Cx) Element {
						return Div().Ref(belowParentRef).Style(NewStyle().Width(60).Height(40).Build()).Child(
							Overlay(OverlaySpec{
								AnchorRef: belowParentRef,
								Placement: OverlayBeside,
								Gap:       2,
								OnPlaced:  func(_ *Cx, p PlacedOverlay) { subFromBelow = p },
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(50).Height(20).Build())
								},
							}),
						)
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if !subBeside.Flipped || subBeside.PanelRect.X >= subBeside.TriggerRect.X {
			t.Fatalf("expected child Beside to inherit horizontal flip, got %+v", subBeside)
		}
		if subFromBelow.Flipped || subFromBelow.PanelRect.X <= subFromBelow.TriggerRect.X {
			t.Fatalf("child Beside must not inherit Below vertical flip, got %+v", subFromBelow)
		}
	})

	t.Run("match_width_percent_shrinks_without_mutating_declared_style", func(t *testing.T) {
		t.Parallel()
		panelStyle := Style{spec: &styleSpec{
			core: resolvedStyle{
				set:    [2]uint64{sMinW | sHeight},
				minW:   length{kind: lenPercent, v: 50},
				height: px(24),
			},
		}}
		triggerRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  600,
			Height: 300,
			Root: Column(
				Div().Ref(triggerRef).Style(NewStyle().Width(120).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef:  triggerRef,
					Placement:  OverlayBelow,
					MatchWidth: true,
					Content: func(*Cx) Element {
						return Div().Style(panelStyle).ID("mw-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		info1, err := hc.Inspect("mw-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info1.Bounds.Width != 300 {
			t.Fatalf("width at 600px viewport = %v, want 300 (50%%)", info1.Bounds.Width)
		}
		hc.Resize(200, 300, 1)
		assertNoVerifyErr(t, hc)
		info2, err := hc.Inspect("mw-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info2.Bounds.Width != 120 {
			t.Fatalf("width at 200px viewport = %v, want 120 (trigger width)", info2.Bounds.Width)
		}
		nid, err := hc.win.pipeline.tree.lookupByID("mw-panel")
		if err != nil {
			t.Fatal(err)
		}
		if node := hc.win.pipeline.tree.arena.resolve(nid); node.declaredStyle != panelStyle {
			t.Fatal("MatchWidth mutated declaredStyle on overlay visual root")
		}
	})

	t.Run("match_width_keeps_larger_fixed_minimum", func(t *testing.T) {
		t.Parallel()
		for _, inBuilder := range []bool{false, true} {
			triggerRef := NewRef()
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Root: Column(
					Div().Ref(triggerRef).Style(NewStyle().Width(120).Height(20).Build()),
					Overlay(OverlaySpec{
						AnchorRef:  triggerRef,
						Placement:  OverlayBelow,
						MatchWidth: true,
						Content: func(*Cx) Element {
							style := NewStyle().MinWidth(150).Height(20).Build()
							if inBuilder {
								return LayoutBuilder(func(*Cx, BoxConstraints) Element { return nil }).Style(style).ID("mw-fixed-panel")
							}
							return Div().Style(style).ID("mw-fixed-panel")
						},
					}),
				),
			})
			assertNoVerifyErr(t, hc)
			if info, err := hc.Inspect("mw-fixed-panel"); err != nil || info.Bounds.Width != 150 {
				t.Fatalf("in builder %v: bounds = %+v, err=%v, want width 150", inBuilder, info.Bounds, err)
			}
		}
	})

	t.Run("scale_snapping_and_physical_pixel_alignment", func(t *testing.T) {
		t.Parallel()
		pos := Point{X: 10.3, Y: 20.7}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Scale:  2,
			Root: Overlay(OverlaySpec{
				Position: &pos,
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(50).Height(20).Build()).ID("snap-panel")
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("snap-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 10.5 || info.Bounds.Y != 20.5 {
			t.Fatalf("scaled bounds = %+v, want (10.5, 20.5)", info.Bounds)
		}
	})

	t.Run("match_width_extreme_percent_no_inf_error", func(t *testing.T) {
		t.Parallel()
		triggerRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Div().Ref(triggerRef).Style(NewStyle().Width(120).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef:  triggerRef,
					Placement:  OverlayBelow,
					MatchWidth: true,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().MinWidthPercent(1e38).Height(20).Build()).ID("mw-extreme-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("mw-extreme-panel")
		if err != nil {
			t.Fatal(err)
		}
		if !isFinite(info.Bounds.Width) || info.Bounds.Width <= 0 {
			t.Fatalf("extreme match_width bounds.Width = %v, want finite positive width", info.Bounds.Width)
		}
	})
}

func TestOverlayFailClosedLimitsAndVerifyGuard(t *testing.T) {
	t.Parallel()

	t.Run("deferred_fields_combination_rules_and_nonfinite_dedup", func(t *testing.T) {
		t.Parallel()
		nanPt := Point{X: float32(math.NaN()), Y: 0}
		infRect := Rect{X: 0, Y: float32(math.Inf(1)), Width: 10, Height: 10}
		trigRef := NewRef()
		noopDismiss := func(*Cx) {}
		cases := []struct {
			name    string
			spec    OverlaySpec
			wantErr error
		}{
			{"scrim_without_modal", OverlaySpec{Scrim: true}, errOverlayScrimRequiresModal},
			{"surface_policy", OverlaySpec{SurfacePolicy: OverlayNativeIfAvailable}, errOverlayDeferredField},
			{"invalid_placement", OverlaySpec{Placement: OverlayPlacement(99)}, errOverlayInvalidPlacement},
			{"invalid_surface_policy", OverlaySpec{SurfacePolicy: OverlaySurfacePolicy(99)}, errOverlayInvalidSurfacePolicy},
			{"nan_position", OverlaySpec{Position: &nanPt}, errOverlayInvalidPosition},
			{"inf_anchor_rect", OverlaySpec{AnchorRect: &infRect}, errOverlayInvalidAnchorRect},
			{"conflicting_trigger", OverlaySpec{TriggerRef: trigRef, TriggerNode: 1}, errOverlayConflictingTrigger},
			{"missing_on_dismiss_outside", OverlaySpec{DismissOnOutsideClick: true}, errOverlayMissingOnDismiss},
			{"missing_on_dismiss_escape", OverlaySpec{DismissOnEscape: true}, errOverlayMissingOnDismiss},
			{"missing_on_dismiss_consume", OverlaySpec{ConsumeOutsideClick: true}, errOverlayMissingOnDismiss},
			{"passthrough_modal", OverlaySpec{PassThrough: true, Modal: true}, errOverlayPassThroughConflict},
			{"passthrough_focus_on_open", OverlaySpec{PassThrough: true, FocusOnOpen: true}, errOverlayPassThroughConflict},
			{"passthrough_restore_focus", OverlaySpec{PassThrough: true, RestoreFocus: true}, errOverlayPassThroughConflict},
			{"passthrough_consume_outside", OverlaySpec{PassThrough: true, DismissOnOutsideClick: true, ConsumeOutsideClick: true, OnDismiss: noopDismiss}, errOverlayPassThroughConflict},
			{"consume_without_dismiss_or_modal", OverlaySpec{ConsumeOutsideClick: true, OnDismiss: noopDismiss}, errOverlayInvalidConsumeOutsideClick},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				built := 0
				tick := NewState(0)
				spec := tc.spec
				spec.Content = func(*Cx) Element {
					built++
					return Div().Style(NewStyle().Width(40).Height(20).Build())
				}
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Func(func(cx *Cx) Element {
						_ = tick.Get(cx)
						return Overlay(spec)
					}),
				})
				assertNoVerifyErr(t, hc)
				if built != 0 {
					t.Fatalf("rejected overlay invoked Content %d times", built)
				}
				if got := len(hc.Errors()); got != 1 {
					t.Fatalf("Errors len = %d (%v), want 1", got, hc.Errors())
				}
				if !errors.Is(hc.Errors()[0], tc.wantErr) {
					t.Fatalf("Errors[0] = %v, want %v", hc.Errors()[0], tc.wantErr)
				}
				if len(hc.win.pipeline.tree.overlays) != 0 {
					t.Fatalf("rejected overlay published to tree.overlays")
				}
				// Rebuilding with the same rejected signature must not duplicate diagnostic error.
				tick.Set(1)
				hc.Frame()
				assertNoVerifyErr(t, hc)
				if got := len(hc.Errors()); got != 1 {
					t.Fatalf("Errors duplicated on repeat spec: len=%d (%v)", got, hc.Errors())
				}
			})
		}
	})

	t.Run("self_and_descendant_anchor_rejected", func(t *testing.T) {
		t.Parallel()
		// 1. Descendant AnchorRef bound on frame 1, then targeted by ancestor overlay on frame 2.
		descRef := NewRef()
		pointToDesc := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				spec := OverlaySpec{
					Content: func(*Cx) Element {
						return Div().Ref(descRef).Style(NewStyle().Width(50).Height(30).Build())
					},
				}
				if pointToDesc.Get(cx) {
					spec.AnchorRef = descRef
				} else {
					spec.Position = &Point{X: 10, Y: 10}
				}
				return Overlay(spec)
			}),
		})
		assertNoVerifyErr(t, hc)
		pointToDesc.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatal("descendant-anchored overlay should be rejected")
		}
		if !slices.ContainsFunc(hc.Errors(), func(e error) bool { return errors.Is(e, errOverlaySelfAnchor) }) {
			t.Fatalf("expected errOverlaySelfAnchor for descendant anchor, got %v", hc.Errors())
		}

		// 2. Direct self AnchorNode pointing to the overlay host node itself.
		selfID := NewState(NodeID(0))
		hcSelf := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				spec := OverlaySpec{
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build())
					},
				}
				if id := selfID.Get(cx); id != 0 {
					spec.AnchorNode = id
				} else {
					spec.Position = &Point{X: 10, Y: 10}
				}
				return Overlay(spec)
			}),
		})
		assertNoVerifyErr(t, hcSelf)
		ovHost := findOverlayHost(hcSelf.win.pipeline.tree.rootNode())
		selfID.Set(ovHost.id)
		hcSelf.Frame()
		assertNoVerifyErr(t, hcSelf)
		if len(hcSelf.win.pipeline.tree.overlays) != 0 {
			t.Fatal("self-anchored overlay should be rejected")
		}
		if !slices.ContainsFunc(hcSelf.Errors(), func(e error) bool { return errors.Is(e, errOverlaySelfAnchor) }) {
			t.Fatalf("expected errOverlaySelfAnchor for self AnchorNode, got %v", hcSelf.Errors())
		}
	})

	t.Run("empty_content_and_hidden_host_silent_inactive", func(t *testing.T) {
		t.Parallel()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{}),
				Overlay(OverlaySpec{Content: func(*Cx) Element { return nil }}),
				Overlay(OverlaySpec{Content: func(*Cx) Element { return emptySlotSingleton }}),
				Div().Style(NewStyle().Hidden(true).Build()).Child(
					Overlay(OverlaySpec{
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						},
					}),
				),
			),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.Errors()) != 0 {
			t.Fatalf("silent inactive overlays emitted errors: %v", hc.Errors())
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected 0 active overlays, got %d", len(hc.win.pipeline.tree.overlays))
		}
	})

	t.Run("verify_tree_invalid_anchor_node_does_not_fallback_to_ancestor", func(t *testing.T) {
		t.Parallel()
		// Probe a real node ID that exists inside refTree's arena but is absent from verifyMainToRef.
		baseHC := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root:                 Div().Style(NewStyle().Width(100).Height(100).Build()),
		})
		t.Cleanup(baseHC.Close)
		refTree := clonePreFrameTree(baseHC.win.pipeline.tree)
		extraNode := refTree.arena.alloc()
		extraNode.kind = kindDiv
		extraID := extraNode.id
		if _, mapped := refTree.verifyMainToRef[extraID]; mapped {
			t.Fatalf("extra verify node %v unexpectedly present in verifyMainToRef", extraID)
		}
		pipe := newVerifyFramePipeline(refTree, baseHC.win.pipeline.fonts)
		ovNode := refTree.arena.alloc()
		ovNode.kind = kindOverlay
		ovNode.cold = &nodeCold{overlay: &overlayCold{spec: snapshotOverlaySpec(OverlaySpec{AnchorNode: extraID})}}
		got := pipe.resolveVisibleAnchorGeometry(ovNode, ovNode.overlayCold(), nil, false, false)
		if got.kind != anchorInvalid {
			t.Fatalf("verify tree unmapped AnchorNode %v resolved to %v, want anchorInvalid", extraID, got.kind)
		}

		invalidID := packNodeID(999, 42)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Width(100).Height(100).Build()).Child(
				Overlay(OverlaySpec{
					AnchorNode: invalidID,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("should-stay-inactive")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatal("overlay with invalid AnchorNode must remain inactive instead of falling back to ancestor")
		}
	})

	t.Run("rounds_cap_8_pass_9_reject_and_cycle_reject", func(t *testing.T) {
		t.Parallel()
		makeChain := func(n int) Element {
			refs := make([]*Ref, n)
			for i := range n {
				refs[i] = NewRef()
			}
			children := make([]Element, n)
			// Reverse declaration order so each round resolves exactly one layer.
			for i := range n {
				idx := n - 1 - i
				spec := OverlaySpec{
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Ref(refs[idx]).Style(NewStyle().Width(20).Height(10).Build())
					},
				}
				if idx == 0 {
					r := Rect{X: 0, Y: 0, Width: 20, Height: 10}
					spec.AnchorRect = &r
				} else {
					spec.AnchorRef = refs[idx-1]
				}
				children[i] = Overlay(spec)
			}
			return Column(children...)
		}
		hc8 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: makeChain(8)})
		assertNoVerifyErr(t, hc8)
		if got := len(hc8.win.pipeline.tree.overlays); got != 8 {
			t.Fatalf("8-round chain active overlays = %d, want 8", got)
		}
		if len(hc8.Errors()) != 0 {
			t.Fatalf("8-round chain errors = %v, want none", hc8.Errors())
		}

		hc9 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: makeChain(9)})
		assertNoVerifyErr(t, hc9)
		if got := len(hc9.win.pipeline.tree.overlays); got != 8 {
			t.Fatalf("9-round chain active overlays = %d, want 8", got)
		}
		if !slices.ContainsFunc(hc9.Errors(), func(e error) bool { return errors.Is(e, errOverlayMaxRoundsExceeded) }) {
			t.Fatalf("9-round chain missing max-rounds error: %v", hc9.Errors())
		}

		// Two overlays waiting purely on unbound Refs stay silently inactive with 0 errors (2a-R0-DE-1 = A).
		unboundA, unboundB := NewRef(), NewRef()
		hcUnbound := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRef: unboundB,
					Content: func(*Cx) Element {
						return Div().Ref(unboundA).Style(NewStyle().Width(20).Height(10).Build())
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: unboundA,
					Content: func(*Cx) Element {
						return Div().Ref(unboundB).Style(NewStyle().Width(20).Height(10).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcUnbound)
		if len(hcUnbound.win.pipeline.tree.overlays) != 0 {
			t.Fatal("unbound ref overlays must not activate")
		}
		if len(hcUnbound.Errors()) != 0 {
			t.Fatalf("unbound ref overlays must stay silent, got errors: %v", hcUnbound.Errors())
		}

		// Deterministic cycle: mount both overlays first so refs bind, then switch to mutual AnchorRef.
		refA, refB := NewRef(), NewRef()
		linkCycle := NewState(false)
		hcCycle := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				linked := linkCycle.Get(cx)
				specA := OverlaySpec{
					Content: func(*Cx) Element {
						return Div().Ref(refA).Style(NewStyle().Width(20).Height(10).Build())
					},
				}
				specB := OverlaySpec{
					Content: func(*Cx) Element {
						return Div().Ref(refB).Style(NewStyle().Width(20).Height(10).Build())
					},
				}
				if linked {
					specA.AnchorRef = refB
					specB.AnchorRef = refA
				} else {
					specA.Position = &Point{X: 10, Y: 10}
					specB.Position = &Point{X: 50, Y: 10}
				}
				return Column(Overlay(specA), Overlay(specB))
			}),
		})
		assertNoVerifyErr(t, hcCycle)
		if len(hcCycle.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("expected 2 overlays before cycle switch, got %d", len(hcCycle.win.pipeline.tree.overlays))
		}
		linkCycle.Set(true)
		hcCycle.Frame()
		assertNoVerifyErr(t, hcCycle)
		if len(hcCycle.win.pipeline.tree.overlays) != 0 {
			t.Fatal("cycled overlays must not activate")
		}
		if !slices.ContainsFunc(hcCycle.Errors(), func(e error) bool { return errors.Is(e, errOverlayAnchorCycle) }) {
			t.Fatalf("expected errOverlayAnchorCycle, got %v", hcCycle.Errors())
		}
	})

	t.Run("layers_cap_64_pass_65_reject", func(t *testing.T) {
		t.Parallel()
		makeLayers := func(n int) Element {
			children := make([]Element, n)
			for i := range n {
				pt := Point{X: float32(i % 10), Y: float32(i / 10)}
				children[i] = Overlay(OverlaySpec{
					Position: &pt,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(10).Height(10).Build())
					},
				})
			}
			return Column(children...)
		}
		hc64 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: makeLayers(64)})
		assertNoVerifyErr(t, hc64)
		if got := len(hc64.win.pipeline.tree.overlays); got != 64 {
			t.Fatalf("64 layers active = %d, want 64", got)
		}
		if len(hc64.Errors()) != 0 {
			t.Fatalf("64 layers errors = %v, want none", hc64.Errors())
		}

		hc65 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: makeLayers(65)})
		assertNoVerifyErr(t, hc65)
		if got := len(hc65.win.pipeline.tree.overlays); got != 64 {
			t.Fatalf("65 layers active = %d, want 64", got)
		}
		if !slices.ContainsFunc(hc65.Errors(), func(e error) bool { return errors.Is(e, errOverlayMaxLayersExceeded) }) {
			t.Fatalf("65 layers missing max-layers error: %v", hc65.Errors())
		}
	})

	t.Run("interaction_wrappers_ignored_on_overlay_slot", func(t *testing.T) {
		t.Parallel()
		act := NewAction("ov.slot.ignored", Interact)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: OnPointer(
				func(*Cx, PointerEvent) bool { return true },
				OnContextMenu(
					func(*Cx, ContextMenuEvent) bool { return true },
					OnKeyDown(
						func(*Cx, KeyEvent) bool { return true },
						OnAction(
							act.Handle(func(*Cx) error { return nil }),
							Overlay(OverlaySpec{
								Position: &Point{X: 10, Y: 10},
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(20).Height(20).Build())
								},
							}),
						),
					),
				),
			),
		})
		assertNoVerifyErr(t, hc)
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovNode == nil {
			t.Fatal("overlay host missing")
		}
		if ovNode.cold != nil && ovNode.cold.interact != nil {
			t.Fatal("overlay host slot must ignore direct interaction wrappers (2a-Q6=A)")
		}
	})
}

func TestOverlayScopedGlobalKeysRefsAndMigration(t *testing.T) {
	t.Parallel()

	t.Run("same_domain_migration_vs_cross_domain_remount", func(t *testing.T) {
		t.Parallel()
		shared := NewState(42)
		gk := NewGlobalKey()
		slot := NewState(0) // 0: main-left, 1: main-right, 2: ovA-left, 3: ovA-right, 4: ovB
		var events []string
		mk := func(label string) Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					mountFn:   func(*Cx) { events = append(events, "mount:"+label) },
					unmountFn: func() { events = append(events, "unmount:"+label) },
					buildFn: func(cx *Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(10).Build()).Child(Text(label))
					},
				}
			}).GlobalKey(gk)
		}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				s := slot.Get(cx)
				_ = shared.Get(cx)
				return Column(
					Div(When(s == 0, mk("mL"))),
					Div(When(s == 1, mk("mR"))),
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Column(
								Div(When(s == 2, mk("aL"))),
								Div(When(s == 3, mk("aR"))),
							)
						},
					}),
					Overlay(OverlaySpec{
						Position: &Point{X: 100, Y: 10},
						Content: func(*Cx) Element {
							return Div(When(s == 4, mk("b")))
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if !slices.Equal(events, []string{"mount:mL"}) {
			t.Fatalf("events=%v", events)
		}
		events = nil
		slot.Set(1)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if len(events) != 0 {
			t.Fatalf("main->main migration must not remount: %v", events)
		}

		// main -> overlay A: clean unmount + mount, shared State preserved.
		slot.Set(2)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !slices.Equal(events, []string{"unmount:mL", "mount:aL"}) {
			t.Fatalf("main->ovA events=%v", events)
		}
		if shared.Peek() != 42 {
			t.Fatalf("shared state lost: %d", shared.Peek())
		}

		// overlay A -> overlay A: lossless migration.
		events = nil
		slot.Set(3)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if len(events) != 0 {
			t.Fatalf("ovA->ovA migration must not remount: %v", events)
		}

		// overlay A -> overlay B: clean unmount + mount.
		slot.Set(4)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !slices.Equal(events, []string{"unmount:aL", "mount:b"}) {
			t.Fatalf("ovA->ovB events=%v", events)
		}
	})

	t.Run("main_adds_dup_ref_or_gk_without_layout_change_detected", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		dupRef := NewState(false)
		var caughtRef error
		hcRef := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					// Isolate dupRef inside a sibling Func so the parent closure returning Overlay does not re-run.
					return Column(
						Func(func(cx *Cx) Element {
							mainChild := Div().Style(NewStyle().Width(20).Height(20).Build())
							if dupRef.Get(cx) {
								mainChild = mainChild.Ref(ref)
							}
							return mainChild
						}),
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 40},
							Content: func(*Cx) Element {
								return Div().Ref(ref).Style(NewStyle().Width(20).Height(20).Build())
							},
						}),
					)
				},
				func(err error, _ func()) Element {
					caughtRef = err
					return Text("ref-caught")
				},
			),
		})
		assertNoVerifyErr(t, hcRef)
		dupRef.Set(true)
		hcRef.Frame()
		if !errors.Is(caughtRef, errDuplicateRef) {
			t.Fatalf("expected errDuplicateRef across main and clean overlay, got %v", caughtRef)
		}

		gk := NewGlobalKey()
		dupGK := NewState(false)
		var caughtGK error
		hcGK := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Func(func(cx *Cx) Element {
							mainChild := Div().Style(NewStyle().Width(20).Height(20).Build())
							if dupGK.Get(cx) {
								mainChild = mainChild.GlobalKey(gk)
							}
							return mainChild
						}),
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 40},
							Content: func(*Cx) Element {
								return Div().GlobalKey(gk).Style(NewStyle().Width(20).Height(20).Build())
							},
						}),
					)
				},
				func(err error, _ func()) Element {
					caughtGK = err
					return Text("gk-caught")
				},
			),
		})
		assertNoVerifyErr(t, hcGK)
		dupGK.Set(true)
		hcGK.Frame()
		if !errors.Is(caughtGK, errDuplicateGlobalKey) {
			t.Fatalf("expected errDuplicateGlobalKey across main and clean overlay, got %v", caughtGK)
		}
	})

	t.Run("boundary_rollback_isolates_domains_and_propagates_tombstone", func(t *testing.T) {
		t.Parallel()
		gkB := NewGlobalKey()
		gkT := NewGlobalKey()
		trip := NewState(false)
		var outerErr error
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					tr := trip.Get(cx)
					return Column(
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content: func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										if tr {
											return Div(Text("tmp").GlobalKey(gkT), Fail(errors.New("ovA-boom")))
										}
										return Text("ovA-ok")
									},
									func(error, func()) Element { return Text("ovA-fb") },
								)
							},
						}),
						Overlay(OverlaySpec{
							Position: &Point{X: 100, Y: 10},
							Content: func(*Cx) Element {
								if tr {
									return Div(Text("keep").GlobalKey(gkB), Text("steal").GlobalKey(gkT))
								}
								return Text("keep").GlobalKey(gkB)
							},
						}),
					)
				},
				func(err error, _ func()) Element {
					outerErr = err
					return Text("outer-fb")
				},
			),
		})
		assertNoVerifyErr(t, hc)
		trip.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("expected tombstone errDuplicateGlobalKey in sibling overlay, got %v", outerErr)
		}
	})

	t.Run("overlay_ancestor_migration_sets_pending_parent_migrated", func(t *testing.T) {
		t.Parallel()
		ovGK := NewGlobalKey()
		move := NewState(false)
		effectRuns := 0
		envKey := NewEnvironmentKey("a")
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				m := move.Get(cx)
				ov := GlobalKeyed(ovGK, Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 20},
					Content: func(*Cx) Element {
						return Mount(func(ic *InitContext) *probeComp {
							Effect(ic, func(cx *Cx) func() {
								_ = ReadEnvironment(cx, envKey)
								effectRuns++
								return nil
							})
							return &probeComp{buildFn: func(*Cx) Element {
								return Div().Style(NewStyle().Width(30).Height(20).Build())
							}}
						})
					},
				}))
				if !m {
					return Row(WithEnvironment(envKey, "left", Div(ov)), Div())
				}
				return Row(Div(), WithEnvironment(envKey, "right", Div(ov)))
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if effectRuns != 1 {
			t.Fatalf("initial effectRuns=%d, want 1", effectRuns)
		}
		move.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if effectRuns < 2 {
			t.Fatalf("expected migrated overlay to rerun scope effect, got effectRuns=%d", effectRuns)
		}
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovNode.overlayCold().pendingParentMigrated {
			t.Fatal("pendingParentMigrated must be cleared after Phase 3c")
		}
	})
}

func TestOverlayLayoutErrorsDirtyIsolationAndRecovery(t *testing.T) {
	t.Parallel()

	t.Run("overlay_invalid_layout_isolated_heals_and_preserved_on_close", func(t *testing.T) {
		t.Parallel()
		bad := NewState(true)
		badStyle := NewStyle().Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				b := bad.Get(cx)
				return Column(
					Div().Style(NewStyle().Width(100).Height(30).Build()).ID("main-ok"),
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 50},
						Content: func(*Cx) Element {
							if b {
								return Div().Style(badStyle)
							}
							return Div().Style(NewStyle().Width(50).Height(20).Build()).ID("ov-healed")
						},
					}),
					Overlay(OverlaySpec{
						Position: &Point{X: 120, Y: 50},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("ov-sibling-ok")
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("main-ok"); err != nil {
			t.Fatalf("main tree paralyzed: %v", err)
		}
		if _, err := hc.Inspect("ov-sibling-ok"); err != nil {
			t.Fatalf("sibling overlay paralyzed: %v", err)
		}
		if len(hc.Errors()) == 0 {
			t.Fatal("expected overlay layoutErr reported in Errors()")
		}
		// Closing while overlay still has layoutErr must preserve it in closedErrors.
		hcClose := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Div().Style(badStyle)
				},
			}),
		})
		hcClose.Close()
		if len(hcClose.Errors()) == 0 {
			t.Fatal("Close() must preserve overlay layoutErr in closedErrors")
		}
		// Fixing the overlay heals layoutErr cleanly.
		bad.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if len(hc.Errors()) != 0 {
			t.Fatalf("expected layoutErr healed, got %v", hc.Errors())
		}
	})

	t.Run("phase3c_leaf_measure_panic_resets_and_restarts_main_layout", func(t *testing.T) {
		t.Parallel()
		arm := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Div().Style(NewStyle().Width(80).Height(20).Build()).ID("main-box"),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 30},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(cx *Cx) Element {
								if arm.Get(cx) {
									return Text("boom-meas").ID("boom-meas")
								}
								return Text("safe-meas")
							},
							func(error, func()) Element { return Text("meas-recovered").ID("meas-recovered") },
						)
					},
				}),
			),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc.win.pipeline.tree.arena.resolve(id)
			if n != nil && n.cold != nil && n.cold.explicitID == "boom-meas" {
				panic("ov-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		arm.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("meas-recovered"); err != nil {
			t.Fatalf("expected recovered fallback text: %v", err)
		}
		mainID, err := hc.win.pipeline.tree.lookupByID("main-box")
		if err != nil {
			t.Fatal(err)
		}
		if hc.win.pipeline.tree.arena.resolve(mainID).layoutID == invalidLayoutID {
			t.Fatal("main-box layoutID left invalid after Phase 3c reset escalation")
		}
	})

	t.Run("phase4a_overlay_root_and_nested_boundary_restart", func(t *testing.T) {
		t.Parallel()
		tripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("ov-paint-boom")
								},
								func(error, func()) Element {
									return Div().Style(NewStyle().Width(80).Height(40).Build()).ID("ov-paint-fb")
								},
							)
						},
						func(error, func()) Element { return Text("outer-should-not-destroy") },
					)
				},
			}),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped && n.cold != nil && n.cold.explicitID == "ov-paint-boom" {
				tripped = true
				panic("ov-p4-boom")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("ov-paint-fb"); err != nil {
			t.Fatalf("expected inner overlay root fallback preserved across restart: %v", err)
		}
	})

	t.Run("main_theme_change_propagates_via_pending_inh_mask_and_with_theme_paints", func(t *testing.T) {
		t.Parallel()
		dark := DarkTheme()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				WithTheme(dark, Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Background(ColorSurface).Build()).ID("themed-ov")
					},
				})),
			),
		})
		assertNoVerifyErr(t, hc)
		wantDark := toSceneColor(dark.Surface.Resolve(dark))
		info, err := hc.Inspect("themed-ov")
		if err != nil {
			t.Fatal(err)
		}
		gotDark := ResolvedColor{R: info.Style.Background.R, G: info.Style.Background.G, B: info.Style.Background.B, A: info.Style.Background.A}
		if toSceneColor(gotDark) != wantDark {
			t.Fatalf("WithTheme overlay bg = %+v, want %+v", gotDark, wantDark)
		}

		// App.SetTheme propagates into static overlay descendants.
		hcApp := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Text("follow-theme").ID("theme-txt")
				},
			}),
		})
		assertNoVerifyErr(t, hcApp)
		hcApp.app.SetTheme(dark)
		hcApp.Frame()
		assertNoVerifyErr(t, hcApp)
		ovNode := findOverlayHost(hcApp.win.pipeline.tree.rootNode())
		if ovNode.overlayCold().pendingInhMask != 0 {
			t.Fatalf("pendingInhMask not drained: 0x%x", ovNode.overlayCold().pendingInhMask)
		}
	})

	t.Run("root_overlay_does_not_retrigger_main_phase1_and_func_overlay_frame2_oracle", func(t *testing.T) {
		t.Parallel()
		label := NewState("v1")
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(cx *Cx) Element {
					return Text(label.Get(cx))
				},
			}),
		})
		rendersBefore := hc.Counters().Renders
		label.Set("v2")
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.Counters().Renders != rendersBefore {
			t.Fatalf("Root: Overlay(...) state update triggered main Phase 1: %d -> %d", rendersBefore, hc.Counters().Renders)
		}

		tick := NewState(0)
		hcFunc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(50).Height(30).Build())
					},
				})
			}),
		})
		assertNoVerifyErr(t, hcFunc)
		tick.Set(1)
		hcFunc.Frame()
		assertNoVerifyErr(t, hcFunc)
	})

	t.Run("on_placed_fn1_nil_fn2_and_prev_bounds_cleared_on_deactivate", func(t *testing.T) {
		t.Parallel()
		mode := NewState(0) // 0: fn1, 1: nil, 2: fn2, 3: empty (deactivate)
		var calls []string
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				m := mode.Get(cx)
				spec := OverlaySpec{
					Position: &Point{X: 12, Y: 24},
					Content: func(*Cx) Element {
						if m == 3 {
							return nil
						}
						return Div().Style(NewStyle().Width(40).Height(20).Build())
					},
				}
				switch m {
				case 0:
					spec.OnPlaced = func(*Cx, PlacedOverlay) { calls = append(calls, "fn1") }
				case 2:
					spec.OnPlaced = func(*Cx, PlacedOverlay) { calls = append(calls, "fn2") }
				}
				return Overlay(spec)
			}),
		})
		assertNoVerifyErr(t, hc)
		if !slices.Equal(calls, []string{"fn1"}) {
			t.Fatalf("calls=%v, want [fn1]", calls)
		}
		// Repeat frame without geometry change -> no duplicate call.
		hc.Frame()
		if !slices.Equal(calls, []string{"fn1"}) {
			t.Fatalf("duplicate OnPlaced call: %v", calls)
		}
		mode.Set(1)
		hc.Frame()
		mode.Set(2)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !slices.Equal(calls, []string{"fn1", "fn2"}) {
			t.Fatalf("fn1->nil->fn2 calls=%v, want [fn1 fn2]", calls)
		}
		mode.Set(3)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovNode.prevBounds != (Rect{}) {
			t.Fatalf("deactivated ovNode.prevBounds = %+v, want zero", ovNode.prevBounds)
		}
	})
}

func TestOverlaySpatialCutoffRetirementFocusAndActions(t *testing.T) {
	t.Parallel()

	t.Run("click_isolation_and_passthrough_nesting", func(t *testing.T) {
		t.Parallel()
		open := NewState(false)
		menuClicks := 0
		panelClicks := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				isOpen := open.Get(cx)
				return Div().Style(NewStyle().Width(200).Height(200).Build()).OnClick(func(*Cx) {
					menuClicks++
					open.Set(!open.Peek())
				}).Children(
					Text("Menu"),
					When(isOpen, Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 40},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(100).Height(60).Build()).OnClick(func(*Cx) {
								panelClicks++
							}).Child(
								Overlay(OverlaySpec{
									Position:    &Point{X: 10, Y: 40},
									PassThrough: true,
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("pt-child")
									},
								}),
							)
						},
					})),
				)
			}),
		})
		// Press on main menu, open overlay before release -> release inside overlay must NOT fire main menu OnClick.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
		open.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
		hc.Settle()
		if menuClicks != 0 {
			t.Fatalf("main menu OnClick fired through overlay on Up: menuClicks=%d", menuClicks)
		}
		// Clicking inside nested PassThrough must hit the underlying overlay panel (not become a black hole).
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
		hc.Settle()
		if menuClicks != 0 || panelClicks != 1 {
			t.Fatalf("expected panelClicks=1 menuClicks=0, got panel=%d menu=%d", panelClicks, menuClicks)
		}
	})

	t.Run("deactivate_cancels_pointer_recovers_focus_and_syncs_actions", func(t *testing.T) {
		t.Parallel()
		show := NewState(true)
		ovAct := NewAction("ov.menu.confirm", Interact)
		ovFocusRef := NewRef()
		mainFocusRef := NewRef()
		canceled := false
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Div().Ref(mainFocusRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).ID("main-btn"),
				Func(func(cx *Cx) Element {
					if !show.Get(cx) {
						return nil
					}
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 30},
						Content: func(*Cx) Element {
							return Div().Ref(ovFocusRef).Focusable(true).Action(ovAct).
								Style(NewStyle().Width(60).Height(24).Build()).
								OnPointer(func(_ *Cx, ev PointerEvent) bool {
									if ev.Phase == PointerCancel {
										canceled = true
									}
									return false
								}).
								ID("ov-btn")
						},
					})
				}),
			),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.app.lookupAction(ovAct.Name()) == nil {
			t.Fatal("active overlay action missing from catalog")
		}
		ovID := ovFocusRef.NodeID()
		hc.win.requestFocusNode(ovID)
		hc.Settle()
		if hc.win.focus.nodeID != ovID {
			t.Fatalf("focused = %d, want %d", hc.win.focus.nodeID, ovID)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 40}})
		show.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if !canceled {
			t.Fatal("expected PointerCancel when active overlay unmounted")
		}
		if hc.win.focus.nodeID != mainFocusRef.NodeID() {
			t.Fatalf("focus not recovered to main button: got %d want %d", hc.win.focus.nodeID, mainFocusRef.NodeID())
		}
		if hc.app.lookupAction(ovAct.Name()) != nil {
			t.Fatal("unmounted overlay action leaked in catalog")
		}
		if bounds, ok := hc.win.pipeline.tree.baseCx().NodeBounds(ovID); ok || bounds != (Rect{}) {
			t.Fatalf("NodeBounds for dead overlay node = (%+v,%v), want (zero,false)", bounds, ok)
		}
	})

	t.Run("effective_opacity_breaks_at_overlay_host_and_node_bounds_inactive", func(t *testing.T) {
		t.Parallel()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Opacity(0.5).Width(100).Height(100).Build()).Child(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("opaque-ov")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("opaque-ov")
		if err != nil {
			t.Fatal(err)
		}
		if info.Style.EffectiveOpacity != 1 {
			t.Fatalf("EffectiveOpacity inside overlay = %v, want 1", info.Style.EffectiveOpacity)
		}
	})

	t.Run("clean_error_boundary_in_overlay_does_not_force_discrete_flush", func(t *testing.T) {
		t.Parallel()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { return Text("clean-eb") },
						func(error, func()) Element { return Text("fb") },
					)
				},
			}),
		})
		hc.Settle()
		if hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("clean overlay ErrorBoundary triggered discrete flush work")
		}
	})

	t.Run("nested_overlay_deferred_parent_skips_child_eval_and_cascades_deactivate", func(t *testing.T) {
		t.Parallel()
		childBuilt := 0
		showParent := NewState(true)
		unmounts := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !showParent.Get(cx) {
					return nil
				}
				return Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).Child(
							Overlay(OverlaySpec{
								Position: &Point{X: 60, Y: 10},
								Content: func(cx *Cx) Element {
									if !IsVerifyReadOnly(cx) {
										childBuilt++
									}
									return Mount(func(*InitContext) *probeComp {
										return &probeComp{
											unmountFn: func() { unmounts++ },
											buildFn:   func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
										}
									})
								},
							}),
						)
					},
				})
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if childBuilt != 1 || len(hc.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("childBuilt=%d overlays=%d", childBuilt, len(hc.win.pipeline.tree.overlays))
		}
		showParent.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if unmounts != 1 || len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected cascade unmount: unmounts=%d overlays=%d", unmounts, len(hc.win.pipeline.tree.overlays))
		}
		if !strings.Contains(kindTagName(kindOverlay), "overlay") {
			t.Fatal("kindTagName(kindOverlay) mismatch")
		}
	})
}

func TestOverlayHardBoundaryRecoveryAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("phase4a_main_boundary_adds_and_removes_overlay_restart", func(t *testing.T) {
		t.Parallel()
		// Add overlay from main 4a fallback.
		trippedAdd := false
		hcAdd := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("main-add-boom")
				},
				func(error, func()) Element {
					return Column(
						Text("add-fb").ID("add-fb"),
						Overlay(OverlaySpec{
							Position: &Point{X: 20, Y: 40},
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(50).Height(25).Build()).ID("fb-ov-panel")
							},
						}),
					)
				},
			),
		})
		t.Cleanup(hcAdd.Close)
		hcAdd.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !trippedAdd && n.cold != nil && n.cold.explicitID == "main-add-boom" {
				trippedAdd = true
				panic("main-add-ov-p4")
			}
		}
		hcAdd.win.pipeline.render.visualStale = true
		hcAdd.Frame()
		assertNoVerifyErr(t, hcAdd)
		if _, err := hcAdd.Inspect("fb-ov-panel"); err != nil {
			t.Fatalf("fallback overlay not activated after restart: %v", err)
		}

		// Remove overlay from main 4a fallback.
		trippedRem := false
		hcRem := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Div().Style(NewStyle().Width(80).Height(30).Build()).ID("main-rem-boom"),
						Overlay(OverlaySpec{
							Position: &Point{X: 20, Y: 40},
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(50).Height(25).Build()).ID("old-ov-panel")
							},
						}),
					)
				},
				func(error, func()) Element {
					return Text("rem-fb").ID("rem-fb")
				},
			),
		})
		t.Cleanup(hcRem.Close)
		hcRem.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !trippedRem && n.cold != nil && n.cold.explicitID == "main-rem-boom" {
				trippedRem = true
				panic("main-rem-ov-p4")
			}
		}
		hcRem.win.pipeline.render.visualStale = true
		hcRem.Frame()
		assertNoVerifyErr(t, hcRem)
		if len(hcRem.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected old overlay removed after restart, got %v", hcRem.win.pipeline.tree.overlays)
		}
	})

	t.Run("phase4a_overlay_nested_boundary_reaggregates_hit_extent_and_uncatchable_passthrough", func(t *testing.T) {
		t.Parallel()
		// Non-root boundary inside overlay recovers in place and reaggregates ovNode.hitExtent.
		tripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 20},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(100).Height(60).Build()).Child(
						ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("ov-inner-p4")
							},
							func(error, func()) Element {
								return Div().Style(NewStyle().Width(150).Height(80).Build()).ID("ov-inner-fb")
							},
						),
					)
				},
			}),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped && n.cold != nil && n.cold.explicitID == "ov-inner-p4" {
				tripped = true
				panic("ov-inner-boom")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		if _, err := hc.Inspect("ov-inner-fb"); err != nil {
			t.Fatalf("expected ov-inner-fb mounted: %v", err)
		}
		ovHost := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovHost.hitExtent.Width < 150 || ovHost.hitExtent.Height < 80 {
			t.Fatalf("ovNode.hitExtent not reaggregated beyond parent bounds: %+v", ovHost.hitExtent)
		}
		// Settle the follow-up layout/paint pass left dirty by local Phase 4a fallback.
		hc.Frame()
		assertNoVerifyErr(t, hc)

		// Uncatchable panic inside paintOverlayLayer propagates unswallowed.
		hcUnc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                200,
			Height:               120,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("ov-uncatch")
						},
					})
				},
				func(error, func()) Element { return Text("must-not-catch") },
			),
		})
		t.Cleanup(hcUnc.Close)
		hcUnc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "ov-uncatch" {
				panic(oracleMismatchError{msg: "injected-uncatchable"})
			}
		}
		hcUnc.win.pipeline.render.visualStale = true
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			hcUnc.Frame()
		}()
		if !isUncatchablePanic(gotPanic) {
			t.Fatalf("expected uncatchable panic to pass through paintOverlayLayer, got %v", gotPanic)
		}
	})

	t.Run("phase4a_overlay_max_recovery_rounds_cap", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("ov-cap")
						},
					})
				},
				func(error, func()) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("ov-cap")
						},
					})
				},
			),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "ov-cap" {
				panic("looping-ov-p4")
			}
		}
		hc.win.pipeline.render.visualStale = true
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			hc.Frame()
		}()
		if gotPanic == nil {
			t.Fatal("expected maxErrorRecoveryRounds panic")
		}
	})

	t.Run("phase3c_nested_overlay_boundary_recovery_in_overlay_phase", func(t *testing.T) {
		t.Parallel()
		boom := NewState(false)
		fbRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(cx *Cx) Element {
							b := boom.Get(cx)
							return Div().Style(NewStyle().Width(60).Height(30).Build()).Child(
								Overlay(OverlaySpec{
									Position: &Point{X: 20, Y: 50},
									Content: func(*Cx) Element {
										if b {
											return Fail(errors.New("nested-ov-boom"))
										}
										return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("nested-ok")
									},
								}),
							)
						},
						func(error, func()) Element {
							return Div().Ref(fbRef).Style(NewStyle().Width(80).Height(24).Build()).ID("nested-ov-fb")
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		boom.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("nested-ov-fb"); err != nil {
			t.Fatalf("expected nested overlay boundary fallback: %v", err)
		}
		if !fbRef.NodeID().Valid() {
			t.Fatal("fallback Ref was not committed after convergence")
		}
	})

	t.Run("drag_cancel_and_passthrough_switch_retires_pointer_and_focus", func(t *testing.T) {
		t.Parallel()
		pt := NewState(false)
		mainRef := NewRef()
		ovRef := NewRef()
		dragCanceled := false
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Div().Ref(mainRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
				Func(func(cx *Cx) Element {
					return Overlay(OverlaySpec{
						Position:    &Point{X: 10, Y: 30},
						PassThrough: pt.Get(cx),
						Content: func(*Cx) Element {
							return Div().Ref(ovRef).Focusable(true).
								Style(NewStyle().Width(100).Height(60).Build()).
								OnDrag(func(_ *Cx, ev DragEvent) {
									if ev.Phase == DragCancel {
										dragCanceled = true
									}
								})
						},
					})
				}),
			),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		hc.win.requestFocusNode(ovRef.NodeID())
		hc.Settle()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 40}})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 40, Y: 40}})
		pt.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if !dragCanceled {
			t.Fatal("expected DragCancel when overlay switched to PassThrough")
		}
		if hc.win.focus.nodeID != mainRef.NodeID() {
			t.Fatalf("focus not recovered after PassThrough switch: got %d want %d", hc.win.focus.nodeID, mainRef.NodeID())
		}
		if stops := hc.FocusOrder(); len(stops) != 1 || stops[0] != uint64(mainRef.NodeID()) {
			t.Fatalf("Tab order must skip PassThrough overlay, got %v", stops)
		}
	})

	t.Run("right_click_isolation_and_hover_cutoff", func(t *testing.T) {
		t.Parallel()
		bgMenus := 0
		bgHovers := 0
		ovMenus := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Width(200).Height(200).Build()).
				OnContextMenu(func(*Cx, ContextMenuEvent) bool {
					bgMenus++
					return true
				}).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerEnter {
						bgHovers++
					}
					return false
				}).
				Children(
					Text("Menu"),
					Overlay(OverlaySpec{
						Position: &Point{X: 20, Y: 20},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(100).Height(80).Build()).
								OnContextMenu(func(*Cx, ContextMenuEvent) bool {
									ovMenus++
									return false // let it try bubbling; must stop at kindOverlay
								})
						},
					}),
				),
		})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 50, Y: 50}})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 50, Y: 50}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 50, Y: 50}})
		hc.Settle()
		if ovMenus != 1 || bgMenus != 0 || bgHovers != 0 {
			t.Fatalf("spatial cutoff failed: ovMenus=%d bgMenus=%d bgHovers=%d", ovMenus, bgMenus, bgHovers)
		}
	})

	t.Run("fast_path_falls_back_on_hidden_host", func(t *testing.T) {
		t.Parallel()
		renders := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !IsVerifyReadOnly(cx) {
					renders++
				}
				return Div().Style(NewStyle().Width(100).Height(100).Hover(NewStyle().Hidden(true).Build()).Build()).Child(
					Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 200},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build())
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected 1 active overlay, got %d", len(hc.win.pipeline.tree.overlays))
		}
		beforeRenders := renders
		// Trigger flagHidden via :hover style without running Phase 1.
		// Check Frame() immediately (before Settle() processes hover-exit from hiding the hovered host).
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 40, Y: 40}})
		hc.Frame()
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("VerifyIncremental failed on hidden-host frame: %v", hc.win.pipeline.lastVerifyErr)
		}
		if renders != beforeRenders {
			t.Fatalf("expected Phase 1 skipped (renders %d -> %d)", beforeRenders, renders)
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected overlay deactivated when ancestor hidden via style, got %d", len(hc.win.pipeline.tree.overlays))
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if renders != beforeRenders {
			t.Fatalf("expected Phase 1 skipped across settle (renders %d -> %d)", beforeRenders, renders)
		}
	})

	t.Run("deferred_parent_skips_nested_child_until_ready", func(t *testing.T) {
		t.Parallel()
		anchorRef := NewRef()
		var order []string
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				// Parent overlay declared BEFORE its anchor overlay so parent defers on round 0.
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content: func(cx *Cx) Element {
						if !IsVerifyReadOnly(cx) {
							order = append(order, "parent")
						}
						return Div().Style(NewStyle().Width(40).Height(20).Build()).Child(
							Overlay(OverlaySpec{
								Position: &Point{X: 80, Y: 80},
								Content: func(cx *Cx) Element {
									if !IsVerifyReadOnly(cx) {
										order = append(order, "child")
									}
									return Div().Style(NewStyle().Width(30).Height(20).Build())
								},
							}),
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						if !IsVerifyReadOnly(cx) {
							order = append(order, "anchor")
						}
						return Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if !slices.Equal(order, []string{"anchor", "parent", "child"}) {
			t.Fatalf("layered eval order = %v, want [anchor parent child]", order)
		}
	})

	t.Run("oracle_restart_does_not_replay_component_tape", func(t *testing.T) {
		t.Parallel()
		show := NewState(false)
		compBuilds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().Style(NewStyle().Width(100).Height(100).Build())
				}
				return Column(
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Mount(func(*InitContext) *probeComp {
								return &probeComp{buildFn: func(cx *Cx) Element {
									if !IsVerifyReadOnly(cx) {
										compBuilds++
									}
									return Div().Style(NewStyle().Width(40).Height(20).Build())
								}}
							})
						},
					}),
					Overlay(OverlaySpec{
						Position: &Point{X: 80, Y: 10},
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { return Text("restart-leaf").ID("restart-leaf") },
								func(error, func()) Element { return Text("restart-fb").ID("restart-fb") },
							)
						},
					}),
				)
			}),
		})
		t.Cleanup(hc.Close)
		pipe := hc.win.pipeline
		preTree := clonePreFrameTree(pipe.tree)
		tape := newVerifyBuildTape()
		// Step 2: advance main tree so frame 2 newly mounts both overlays while recording the oracle tape.
		show.Set(true)
		mainBaseCx := pipe.tree.baseCx()
		mainBaseCx.now = pipe.now
		pipe.oracle = &frameOracleRun{tape: tape}
		stMain := pipe.tree.runRootPhase1WithOracle(pipe.rootEl, mainBaseCx, false, pipe.enqueueBoundaryError, pipe.oracle, false)
		if len(stMain.pendingUnmount) > 0 {
			pipe.stageUnmountNodes(stMain.pendingUnmount)
			stMain.pendingUnmount = stMain.pendingUnmount[:0]
		}
		pipe.handleIndex.openFrame()
		mainPresentSt := presentRestartState{
			forceOverlays: true,
			phase1Ran:     true,
			width:         400,
			height:        300,
			scale:         1,
			baseTheme:     mainBaseCx.theme,
			baseDir:       mainBaseCx.layoutDir,
			trackOracle:   true,
		}
		mainPresentSt.importPhase1Tombstones(stMain.seenGlobalKeys)
		pipe.runPresentStagesWithRestart(&mainPresentSt)
		pipe.oracle = nil
		if compBuilds != 1 {
			t.Fatalf("main compBuilds = %d, want 1", compBuilds)
		}

		// Replay the recorded tape in refTree while injecting a measure panic inside overlay 2.
		app := pipe.tree.app
		refPipe := newVerifyFramePipeline(preTree, pipe.fonts)
		refPipe.now = pipe.now
		refPipe.viewWidth = 400
		refPipe.viewHeight = 300
		refPipe.viewScale = 1
		refPipe.rootEl = pipe.rootEl
		replayTape := tape.cloneForReplay()
		refPipe.oracle = &frameOracleRun{tape: replayTape}
		tripped := false
		preTree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := preTree.arena.resolve(id)
			if !tripped && n != nil && n.cold != nil && n.cold.explicitID == "restart-leaf" {
				tripped = true
				panic("oracle-restart-boom")
			}
			return layout.Size[float32]{}, false
		}
		app.withVerifyReadOnly(&verifyReadContext{app: app, now: pipe.now}, func() {
			refBaseCx := preTree.baseCx()
			refBaseCx.now = pipe.now
			stRef := preTree.runRootPhase1WithOracle(pipe.rootEl, refBaseCx, true, refPipe.enqueueBoundaryError, refPipe.oracle, false)
			refPipe.handleIndex.openFrame()
			st := presentRestartState{
				forceStyleAndLayout: true,
				forceSummary:        true,
				forceOverlays:       true,
				phase1Ran:           true,
				width:               400,
				height:              300,
				scale:               1,
				baseTheme:           refBaseCx.theme,
				baseDir:             refBaseCx.layoutDir,
				trackOracle:         true,
			}
			st.importPhase1Tombstones(stRef.seenGlobalKeys)
			refPipe.runPresentStagesWithRestart(&st)
		})
		if !tripped {
			t.Fatal("expected restart-leaf measure panic to fire")
		}
		if len(preTree.overlays) != 2 {
			t.Fatalf("expected 2 active overlays after Oracle restart, got %d", len(preTree.overlays))
		}
		if rem := replayTape.unconsumedSummary(); rem != "" {
			t.Fatalf("oracle tape not fully consumed after restart: %s", rem)
		}
	})

	t.Run("overlay_style_phase_paint_bindings_panic_recovers_in_overlay_phase", func(t *testing.T) {
		t.Parallel()
		boom := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if boom.Get(rc) {
										panic("ov-p2-style-boom")
									}
									return RGB(0x112233)
								}),
							})
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(50).Height(25).Build()).ID("ov-p2-fb")
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		boom.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("ov-p2-fb"); err != nil {
			t.Fatalf("expected overlay Phase 2 fallback: %v", err)
		}
	})

	t.Run("implicit_ancestor_and_nested_overlay_root_fallback", func(t *testing.T) {
		t.Parallel()
		var pFromDiv, pFromOverlay PlacedOverlay
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Width(120).Height(30).Build()).Children(
				Overlay(OverlaySpec{
					Placement: OverlayBelow,
					Gap:       4,
					OnPlaced:  func(_ *Cx, p PlacedOverlay) { pFromDiv = p },
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(20).Build()).ID("implicit-div-panel")
					},
				}),
				Overlay(OverlaySpec{
					Placement: OverlayBelow,
					Gap:       2,
					Content: func(*Cx) Element {
						return Overlay(OverlaySpec{
							Placement: OverlayBelow,
							Gap:       6,
							OnPlaced:  func(_ *Cx, p PlacedOverlay) { pFromOverlay = p },
							Content: func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("nested-fallback-panel")
							},
						})
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if pFromDiv.TriggerRect != (Rect{X: 0, Y: 0, Width: 120, Height: 30}) {
			t.Fatalf("pFromDiv.TriggerRect = %+v, want (0,0,120,30)", pFromDiv.TriggerRect)
		}
		if pFromDiv.PanelRect.Y != 34 {
			t.Fatalf("pFromDiv.PanelRect.Y = %v, want 34", pFromDiv.PanelRect.Y)
		}
		if pFromOverlay.TriggerRect != (Rect{}) || pFromOverlay.PanelRect.Y != 6 {
			t.Fatalf("pFromOverlay = %+v, want root fallback at (0,6)", pFromOverlay)
		}
	})

	t.Run("match_width_fast_path_resync_on_viewport_change", func(t *testing.T) {
		t.Parallel()
		panelStyle := Style{spec: &styleSpec{
			core: resolvedStyle{
				set:    [2]uint64{sMinW | sHeight},
				minW:   length{kind: lenPercent, v: 50},
				height: px(20),
			},
		}}
		trigRef := NewRef()
		contentBuilds := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  500,
			Height: 300,
			Root: Column(
				Div().Ref(trigRef).Style(NewStyle().Width(100).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef:  trigRef,
					MatchWidth: true,
					Content: func(cx *Cx) Element {
						if !IsVerifyReadOnly(cx) {
							contentBuilds++
						}
						return Div().Style(panelStyle).ID("mw-fast-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		beforeRenders := hc.win.pipeline.counters.Renders
		// Pure resize skips Phase 1 and exercises runOverlayFastPath + overlayNeedsMatchResync.
		hc.Resize(300, 300, 1)
		assertNoVerifyErr(t, hc)
		if contentBuilds != 1 {
			t.Fatalf("contentBuilds after resize = %d, want 1", contentBuilds)
		}
		if got := hc.win.pipeline.counters.Renders; got != beforeRenders {
			t.Fatalf("expected Phase 1 skipped on resize: renders %d -> %d", beforeRenders, got)
		}
		info, err := hc.Inspect("mw-fast-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.Width != 150 {
			t.Fatalf("width after resize = %v, want 150", info.Bounds.Width)
		}
	})
}

func TestOverlayR1Regressions(t *testing.T) {
	t.Parallel()

	t.Run("hidden_buttons_declarative_anchor_ref_silent_inactive", func(t *testing.T) {
		t.Parallel()
		r1, r2 := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(NewStyle().Hidden(true).Build()).Child(Div().Ref(r1).Style(NewStyle().Width(40).Height(20).Build())),
				Div().Style(NewStyle().Hidden(true).Build()).Child(Div().Ref(r2).Style(NewStyle().Width(40).Height(20).Build())),
				Overlay(OverlaySpec{
					AnchorRef: r1,
					Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRef: r2,
					Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.Errors()) != 0 {
			t.Fatalf("expected 0 errors for hidden AnchorRef overlays, got %v", hc.Errors())
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected 0 active overlays, got %d", len(hc.win.pipeline.tree.overlays))
		}
	})

	t.Run("valid_anchor_node_positive_and_transparent_host", func(t *testing.T) {
		t.Parallel()
		trigRef := NewRef()
		anchorID := NewState(NodeID(0))
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Func(func(*Cx) Element {
					return Div().Ref(trigRef).Style(NewStyle().Width(120).Height(32).Build())
				}),
				Func(func(cx *Cx) Element {
					id := anchorID.Get(cx)
					if !id.Valid() {
						return nil
					}
					return Overlay(OverlaySpec{
						AnchorNode: id,
						Placement:  OverlayBelow,
						Gap:        6,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(50).Height(24).Build()).ID("anchor-node-panel")
						},
					})
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		trigNode := hc.win.pipeline.tree.arena.resolve(trigRef.NodeID())
		if trigNode == nil || trigNode.parentPtr == nil || !trigNode.parentPtr.isTransparentHost() {
			t.Fatalf("expected transparent host parent above trigger node")
		}
		// Anchor to the transparent host so explicit projection + Oracle verifyMainToRef both run.
		anchorID.Set(trigNode.parentPtr.id)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("anchor-node-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 0 || info.Bounds.Y != 38 {
			t.Fatalf("anchor-node-panel bounds = %+v, want (0,38)", info.Bounds)
		}
	})

	t.Run("p0_1_rollback_unmounts_deep_reused_children_without_leaks", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		var unmounts []string
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(cx *Cx) Element {
							tVal := tick.Get(cx)
							c1 := Mount(func(*InitContext) *probeComp {
								return &probeComp{
									unmountFn: func() { unmounts = append(unmounts, "C1") },
									buildFn:   func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(10).Build()) },
								}
							})
							c2 := Mount(func(*InitContext) *probeComp {
								return &probeComp{
									unmountFn: func() { unmounts = append(unmounts, "C2") },
									buildFn:   func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(10).Build()) },
								}
							})
							if tVal > 0 {
								return Column(
									Div().Children(c1, c2),
									Func(func(*Cx) Element { panic("deep-rollback-boom") }),
								)
							}
							return Column(Div().Children(c1, c2))
						},
					})
				},
				func(error, func()) Element { return Text("rb-fb").ID("rb-fb") },
			),
		})
		assertNoVerifyErr(t, hc)
		tick.Set(1)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("rb-fb"); err != nil {
			t.Fatalf("expected rollback fallback: %v", err)
		}
		if !slices.Contains(unmounts, "C1") || !slices.Contains(unmounts, "C2") {
			t.Fatalf("expected deep reused children C1 and C2 unmounted on rollback, got %v", unmounts)
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected 0 active overlays after rollback, got %d", len(hc.win.pipeline.tree.overlays))
		}
	})

	t.Run("p0_2_discrete_flush_preserves_overlay_hover_dirty", func(t *testing.T) {
		t.Parallel()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Div().Focusable(true).Style(NewStyle().Width(80).Height(24).Build()).ID("main-btn"),
				Overlay(OverlaySpec{
					Position: &Point{X: 100, Y: 20},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(24).Hover(NewStyle().Background(RGB(0x224466)).Build()).Build()).ID("ov-hover-btn")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		// Mark overlay child dirty via :hover without running a frame yet.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 120, Y: 30}})
		root := hc.win.pipeline.tree.rootNode()
		if root.dirty&subDirtyOverlay == 0 {
			t.Fatal("expected root.dirty&subDirtyOverlay set after overlay hover")
		}
		if hasWork := hc.win.hasLogicalWorkForDiscreteFlush(); hasWork {
			t.Fatal("pure hover paint/style dirtiness must not force discrete logical flush")
		}
		if root.dirty&subDirtyOverlay == 0 {
			t.Fatal("hasLogicalWorkForDiscreteFlush cleared root.dirty&subDirtyOverlay before frame ran")
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
	})

	t.Run("p0_3_nested_boundary_4a_restart_preserves_outer_fallback", func(t *testing.T) {
		t.Parallel()
		outerTripped := false
		innerTripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("outer-ok")
				},
				func(error, func()) Element {
					return Column(
						Text("outer-fb-kept").ID("outer-fb-kept"),
						ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("inner-p4-src")
							},
							func(error, func()) Element {
								return Overlay(OverlaySpec{
									Position: &Point{X: 20, Y: 20},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("inner-fb-ov")
									},
								})
							},
						),
					)
				},
			),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold == nil {
				return
			}
			if !outerTripped && n.cold.explicitID == "outer-ok" {
				outerTripped = true
				panic("outer-boom")
			}
			if !innerTripped && n.cold.explicitID == "inner-p4-src" {
				innerTripped = true
				panic("inner-boom")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		if !outerTripped || !innerTripped {
			t.Fatalf("expected both boundaries tripped, got outer=%v inner=%v", outerTripped, innerTripped)
		}
		if _, err := hc.Inspect("outer-fb-kept"); err != nil {
			t.Fatalf("outer fallback was destroyed by inner topology restart: %v", err)
		}
		if _, err := hc.Inspect("inner-fb-ov"); err != nil {
			t.Fatalf("expected inner fallback overlay mounted after restart: %v", err)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected 1 active overlay, got %d", len(hc.win.pipeline.tree.overlays))
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("p1_1_nested_passthrough_false_inside_passthrough_true", func(t *testing.T) {
		t.Parallel()
		mainRef := NewRef()
		mainClicks := 0
		ovClicks := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Div().Style(NewStyle().Width(200).Height(200).Build()).Children(
				Div().Ref(mainRef).Focusable(true).Style(NewStyle().Width(80).Height(40).Build()).
					OnClick(func(*Cx) { mainClicks++ }),
				Overlay(OverlaySpec{
					Position:    &Point{X: 0, Y: 0},
					PassThrough: true,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(80).Height(40).Build()).Child(
							Overlay(OverlaySpec{
								Position:    &Point{X: 0, Y: 0},
								PassThrough: false,
								Content: func(*Cx) Element {
									return Div().Focusable(true).Style(NewStyle().Width(80).Height(40).Build()).
										OnClick(func(*Cx) { ovClicks++ })
								},
							}),
						)
					},
				}),
			),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.Settle()
		if mainClicks != 1 || ovClicks != 0 {
			t.Fatalf("expected click to pass through nested PassThrough ancestor: mainClicks=%d ovClicks=%d", mainClicks, ovClicks)
		}
		if stops := hc.FocusOrder(); len(stops) != 1 || stops[0] != uint64(mainRef.NodeID()) {
			t.Fatalf("Tab order must exclude overlay under PassThrough ancestor, got %v", stops)
		}
	})

	t.Run("p1_2_parent_overlay_boundary_catches_child_overlay_style_panic", func(t *testing.T) {
		t.Parallel()
		boom := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(50).Build()).Child(
								Overlay(OverlaySpec{
									Position: &Point{X: 100, Y: 10},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if boom.Get(rc) {
													panic("child-ov-style-boom")
												}
												return RGB(0x334455)
											}),
										})
									},
								}),
							)
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(90).Height(30).Build()).ID("parent-ov-fb")
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		if len(hc.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("expected 2 overlays before style panic, got %d", len(hc.win.pipeline.tree.overlays))
		}
		boom.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if _, err := hc.Inspect("parent-ov-fb"); err != nil {
			t.Fatalf("expected parent overlay fallback mounted: %v", err)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected child overlay unmounted, got %d active overlays", len(hc.win.pipeline.tree.overlays))
		}
	})

	t.Run("p1_3_multi_overlay_dependency_reconverges_on_anchor_change", func(t *testing.T) {
		t.Parallel()
		anchorRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				// Dependent overlay B declared BEFORE anchor overlay A.
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBeside,
					Gap:       4,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("dep-b")
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Ref(anchorRef).Style(
							NewStyle().Width(50).Height(20).Hover(NewStyle().Width(110).Build()).Build(),
						)
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("dep-b")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.X != 124 {
			t.Fatalf("dep-b X = %v, want 124 after anchor A expanded to width 110", info.Bounds.X)
		}
	})

	t.Run("p1_4_rollback_tombstone_blocks_sibling_and_64_cap_after_boundary_prune", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		trip := NewState(false)
		var outerErr error
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Position: &Point{X: 10, Y: 10},
									Content: func(cx *Cx) Element {
										if !trip.Get(cx) {
											return Div().Style(NewStyle().Width(20).Height(20).Build())
										}
										return Column(
											Div().GlobalKey(gk).Style(NewStyle().Width(20).Height(20).Build()),
											Func(func(*Cx) Element { panic("claim-then-panic") }),
										)
									},
								})
							},
							func(error, func()) Element {
								return Div().GlobalKey(gk).Style(NewStyle().Width(20).Height(20).Build())
							},
						),
					)
				},
				func(err error, _ func()) Element {
					outerErr = err
					return Text("outer-dup-caught")
				},
			),
		})
		assertNoVerifyErr(t, hc)
		trip.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("expected rollback tombstone to trigger errDuplicateGlobalKey in fallback, got %v", outerErr)
		}

		// After an inner boundary prunes 10 already-counted overlays, 10 fallback + 54 sibling overlays still reach 64.
		makeOverlays := func(count int, startX float32) []Element {
			out := make([]Element, count)
			for i := range count {
				pt := Point{X: startX + float32(i%10), Y: float32(i / 10)}
				out[i] = Overlay(OverlaySpec{
					Position: &pt,
					Content:  func(*Cx) Element { return Div().Style(NewStyle().Width(8).Height(8).Build()) },
				})
			}
			return out
		}
		children := make([]Element, 0, 55)
		children = append(children, ErrorBoundary(
			func(*Cx) Element {
				in := makeOverlays(11, 0)
				in[10] = Overlay(OverlaySpec{
					Position: &Point{X: 50, Y: 50},
					Content:  func(*Cx) Element { panic("prune-10-overlays") },
				})
				return Column(in...)
			},
			func(error, func()) Element {
				return Column(makeOverlays(10, 100)...)
			},
		))
		children = append(children, makeOverlays(54, 200)...)
		hc64 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(children...),
		})
		assertNoVerifyErr(t, hc64)
		if got := len(hc64.win.pipeline.tree.overlays); got != 64 {
			t.Fatalf("expected 64 active overlays after boundary prune, got %d", got)
		}
		if len(hc64.Errors()) != 0 {
			t.Fatalf("unexpected overlay errors after prune: %v", hc64.Errors())
		}
	})

	t.Run("p1_6_phase4a_grid_style_error_and_measure_panic_bubble_reset", func(t *testing.T) {
		t.Parallel()
		badGrid := NewStyle().Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()

		// 1. Plain layout error inside Phase 4a fallback must not reset healthy sibling layoutIDs.
		tripped1 := false
		var outerErr1 error
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Div().Style(NewStyle().Width(40).Height(20).Build()).ID("healthy-sib"),
				ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("grid-p4-src") },
							func(error, func()) Element { return Div().Style(badGrid).Child(Text("bad-grid")) },
						)
					},
					func(err error, _ func()) Element {
						outerErr1 = err
						return Text("grid-bubbled-ok").ID("grid-bubbled-ok")
					},
				),
			),
		})
		t.Cleanup(hc1.Close)
		sibID := hc1.win.pipeline.tree.ids.explicitByBareID["healthy-sib"][0]
		sibLIDBefore := hc1.win.pipeline.tree.arena.resolve(sibID).layoutID
		hc1.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped1 && n.cold != nil && n.cold.explicitID == "grid-p4-src" {
				tripped1 = true
				panic("grid-p4-boom")
			}
		}
		hc1.win.pipeline.render.visualStale = true
		hc1.Frame()
		if outerErr1 == nil {
			t.Fatal("expected plain grid layout error to bubble to outer boundary")
		}
		if sibLIDAfter := hc1.win.pipeline.tree.arena.resolve(sibID).layoutID; sibLIDAfter != sibLIDBefore || sibLIDAfter == invalidLayoutID {
			t.Fatalf("healthy sibling layoutID reset on plain grid error: %v -> %v", sibLIDBefore, sibLIDAfter)
		}

		// 2. Measure panic inside inner Phase 4a sets layoutResetInPaint; even when a follow-up error
		// bubbles to outer boundary, outer still restarts and leaves all live layoutIDs valid.
		paintTripped := false
		measTripped := false
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("reset-p4-src") },
						func(error, func()) Element { return Text("meas-panic-leaf").ID("meas-panic-leaf") },
					)
				},
				func(error, func()) Element { return Text("reset-outer-fb").ID("reset-outer-fb") },
			),
		})
		t.Cleanup(hc2.Close)
		hc2.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !paintTripped && n.cold != nil && n.cold.explicitID == "reset-p4-src" {
				paintTripped = true
				panic("reset-p4-boom")
			}
		}
		hc2.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc2.win.pipeline.tree.arena.resolve(id)
			if !measTripped && n != nil && n.cold != nil && n.cold.explicitID == "meas-panic-leaf" {
				measTripped = true
				panic("inner-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		hc2.win.pipeline.render.visualStale = true
		hc2.Frame()
		if !measTripped {
			t.Fatal("expected inner measure panic to fire")
		}
		fbID := hc2.win.pipeline.tree.ids.explicitByBareID["reset-outer-fb"][0]
		fbNode := hc2.win.pipeline.tree.arena.resolve(fbID)
		if fbNode == nil || fbNode.layoutID == invalidLayoutID {
			t.Fatalf("expected valid layoutID after layoutResetInPaint restart, got %+v", fbNode)
		}
	})

	t.Run("p1_7_hidden_overlay_content_clears_bounds_and_repaints", func(t *testing.T) {
		t.Parallel()
		hide := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 20},
				Content: func(cx *Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(40).Hidden(hide.Get(cx)).Build())
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		ovHost := findOverlayHost(hc.win.pipeline.tree.rootNode())
		if ovHost.bounds.Width != 80 || ovHost.bounds.Height != 40 {
			t.Fatalf("expected initial overlay bounds 80x40, got %+v", ovHost.bounds)
		}
		paintsBefore := hc.win.pipeline.counters.Paints
		hide.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if ovHost.bounds != (Rect{}) || ovHost.inkBounds != (Rect{}) || ovHost.hitExtent != (Rect{}) {
			t.Fatalf("expected hidden overlay content bounds cleared: bounds=%+v ink=%+v hit=%+v", ovHost.bounds, ovHost.inkBounds, ovHost.hitExtent)
		}
		if hc.win.pipeline.counters.Paints <= paintsBefore {
			t.Fatalf("expected repaint after overlay content became hidden: paints %d -> %d", paintsBefore, hc.win.pipeline.counters.Paints)
		}
		if ovHost.overlayCold().ovDirty != 0 {
			t.Fatalf("expected no residual ovDirty flags, got %v", ovHost.overlayCold().ovDirty)
		}
	})
}

func TestOverlayR2Regressions(t *testing.T) {
	t.Parallel()

	t.Run("r1_p0_1_dynamic_anchor_hide_restore_and_nested_revive", func(t *testing.T) {
		t.Parallel()
		hideMain := NewState(false)
		mainAnchor := NewRef()
		hcMain := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					return Div().Ref(mainAnchor).Style(NewStyle().Width(80).Height(24).Hidden(hideMain.Get(cx)).Build())
				}),
				Overlay(OverlaySpec{
					AnchorRef: mainAnchor,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("main-revive-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcMain)
		if len(hcMain.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("initial active overlays = %d, want 1", len(hcMain.win.pipeline.tree.overlays))
		}
		hideMain.Set(true)
		hcMain.Frame()
		assertNoVerifyErr(t, hcMain)
		if len(hcMain.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected overlay deactivated when main anchor hidden, got %d", len(hcMain.win.pipeline.tree.overlays))
		}
		hideMain.Set(false)
		hcMain.Frame()
		assertNoVerifyErr(t, hcMain)
		if len(hcMain.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected overlay revived when main anchor restored, got %d", len(hcMain.win.pipeline.tree.overlays))
		}

		// Active O1 hides its internal anchor for O2, then restores it -> O2 deactivates then revives.
		hideNested := NewState(false)
		o1Anchor := NewRef()
		hcNested := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						return Div().Ref(o1Anchor).Style(NewStyle().Width(60).Height(24).Hidden(hideNested.Get(cx)).Build())
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: o1Anchor,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("o2-revive-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcNested)
		if len(hcNested.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("initial nested active overlays = %d, want 2", len(hcNested.win.pipeline.tree.overlays))
		}
		hideNested.Set(true)
		hcNested.Frame()
		assertNoVerifyErr(t, hcNested)
		if len(hcNested.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected O2 deactivated when O1 anchor hidden, got %d", len(hcNested.win.pipeline.tree.overlays))
		}
		hideNested.Set(false)
		hcNested.Frame()
		assertNoVerifyErr(t, hcNested)
		if len(hcNested.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("expected O2 revived when O1 anchor restored, got %d", len(hcNested.win.pipeline.tree.overlays))
		}
	})

	t.Run("r1_p1_5_fast_path_preflight_and_handoff", func(t *testing.T) {
		t.Parallel()
		// 1. Main anchor hidden + overlay style panic on same frame: preflight rejects fast path,
		// slow path deactivates overlay cleanly without swallowing panic or diverging from Oracle.
		hideAnc := NewState(false)
		boom := NewState(false)
		ancRef := NewRef()
		hcPre := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					return Div().Ref(ancRef).Style(NewStyle().Width(60).Height(20).Hidden(hideAnc.Get(cx)).Build())
				}),
				Overlay(OverlaySpec{
					AnchorRef: ancRef,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if boom.Get(rc) {
									panic("must-not-run-on-hidden-anchor")
								}
								return RGB(0x112233)
							}),
						})
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcPre)
		hideAnc.Set(true)
		boom.Set(true)
		hcPre.Frame()
		assertNoVerifyErr(t, hcPre)
		if len(hcPre.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected overlay deactivated, got %d", len(hcPre.win.pipeline.tree.overlays))
		}

		// 1b. Pure-style hidden anchor (phase1Ran==false) + overlay style panic hits canRunOverlayFastPath anchor preflight.
		pureBoom := NewState(false)
		pureAncRef := NewRef()
		pureRenders := 0
		hcPurePre := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !IsVerifyReadOnly(cx) {
					pureRenders++
				}
				return Column(
					Div().Ref(pureAncRef).Style(NewStyle().Width(60).Height(20).Hover(NewStyle().Hidden(true).Build()).Build()),
					Overlay(OverlaySpec{
						AnchorRef: pureAncRef,
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if pureBoom.Get(rc) {
										panic("must-not-run-on-style-hidden-anchor")
									}
									return RGB(0x112233)
								}),
							})
						},
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hcPurePre)
		rendersBefore := pureRenders
		hcPurePre.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 10}})
		pureBoom.Set(true)
		hcPurePre.Frame()
		if hcPurePre.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("VerifyIncremental failed on pure-style anchor preflight frame: %v", hcPurePre.win.pipeline.lastVerifyErr)
		}
		if pureRenders != rendersBefore {
			t.Fatalf("expected phase1Ran==false on pure-style anchor preflight: renders %d -> %d", rendersBefore, pureRenders)
		}
		if len(hcPurePre.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected overlay deactivated by preflight slow path, got %d", len(hcPurePre.win.pipeline.tree.overlays))
		}

		// 2. Multi-overlay reverse dependency [O0(AnchorRef->O1), O1] both style-dirty:
		// O1 hides its anchor via :hover style while O0's style panics; preflight sees
		// dirtyStyleCount >= 2 && hasCrossLayerDep -> routes to slow path where O0 deactivates cleanly without o0-fb.
		o1Ref := NewRef()
		b0 := NewState(false)
		hcMulti := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRef: o1Ref,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if b0.Get(rc) {
											panic("o0-style-boom")
										}
										return RGB(0x445566)
									}),
								})
							},
							func(error, func()) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("o0-fb")
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Ref(o1Ref).Style(
							NewStyle().Width(60).Height(20).Hover(NewStyle().Hidden(true).Build()).Build(),
						)
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcMulti)
		hcMulti.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 15}})
		b0.Set(true)
		hcMulti.Frame()
		if hcMulti.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("VerifyIncremental failed on multi-overlay preflight frame: %v", hcMulti.win.pipeline.lastVerifyErr)
		}
		if _, err := hcMulti.Inspect("o0-fb"); err == nil {
			t.Fatal("O0 must deactivate silently instead of running fallback when O1 hides its anchor")
		}
		if len(hcMulti.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected only O1 active after hiding anchor for O0, got %d", len(hcMulti.win.pipeline.tree.overlays))
		}

		// 3a. Fast-path style panic handoff with failing boundary B and sibling S holding GlobalKey.
		sibGK := NewGlobalKey()
		oBoom := NewState(false)
		var caughtDup error
		hcHandoff := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Column(
								Div().GlobalKey(sibGK).Style(NewStyle().Width(20).Height(20).Build()),
								ErrorBoundary(
									func(*Cx) Element {
										return Div().Style(NewStyle().Width(30).Height(20).Build()).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if oBoom.Get(rc) {
													panic("fp-style-handoff")
												}
												return RGB(0x112233)
											}),
										})
									},
									func(error, func()) Element {
										return Div().GlobalKey(sibGK).Style(NewStyle().Width(30).Height(20).Build())
									},
								),
							)
						},
					})
				},
				func(err error, _ func()) Element {
					caughtDup = err
					return Text("dup-after-handoff")
				},
			),
		})
		assertNoVerifyErr(t, hcHandoff)
		oBoom.Set(true)
		hcHandoff.Frame()
		assertNoVerifyErr(t, hcHandoff)
		if !errors.Is(caughtDup, errDuplicateGlobalKey) {
			t.Fatalf("expected sibling GlobalKey collision after fast-path handoff, got %v", caughtDup)
		}

		// 3b. Fast-path style panic handoff with failing boundary B and sibling S holding Ref.
		sibRef := NewRef()
		refBoom := NewState(false)
		var caughtRefDup error
		hcRefHandoff := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return Column(
								Div().Ref(sibRef).Style(NewStyle().Width(20).Height(20).Build()),
								ErrorBoundary(
									func(*Cx) Element {
										return Div().Style(NewStyle().Width(30).Height(20).Build()).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if refBoom.Get(rc) {
													panic("fp-ref-handoff")
												}
												return RGB(0x112233)
											}),
										})
									},
									func(error, func()) Element {
										return Div().Ref(sibRef).Style(NewStyle().Width(30).Height(20).Build())
									},
								),
							)
						},
					})
				},
				func(err error, _ func()) Element {
					caughtRefDup = err
					return Text("ref-dup-after-handoff")
				},
			),
		})
		assertNoVerifyErr(t, hcRefHandoff)
		refBoom.Set(true)
		hcRefHandoff.Frame()
		assertNoVerifyErr(t, hcRefHandoff)
		if !errors.Is(caughtRefDup, errDuplicateRef) {
			t.Fatalf("expected sibling Ref collision after fast-path handoff, got %v", caughtRefDup)
		}

		// 3c. Slow-path deferred commit: sibling O2.Content reads newRefBoom so ovHostSubNeedsRun stays true
		// and runs in slow path; O2 must not observe the new fallback Ref before terminal frame convergence.
		newFbRef := NewRef()
		newRefBoom := NewState(false)
		var seenBeforeConverge NodeID
		o2Checked := 0
		hcNoEarlyRef := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(30).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if newRefBoom.Get(rc) {
											panic("fp-new-ref-boom")
										}
										return RGB(0x112233)
									}),
								})
							},
							func(error, func()) Element {
								return Div().Ref(newFbRef).Style(NewStyle().Width(30).Height(20).Build()).ID("fp-new-ref-fb")
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 80, Y: 10},
					Content: func(cx *Cx) Element {
						if newRefBoom.Get(cx) && !IsVerifyReadOnly(cx) {
							o2Checked++
							seenBeforeConverge = newFbRef.NodeID()
						}
						return Div().Style(NewStyle().Width(20).Height(20).Build())
					},
				}),
			),
		})
		assertNoVerifyErr(t, hcNoEarlyRef)
		newRefBoom.Set(true)
		hcNoEarlyRef.Frame()
		assertNoVerifyErr(t, hcNoEarlyRef)
		if o2Checked != 1 {
			t.Fatalf("expected sibling O2 read branch executed once, got %d", o2Checked)
		}
		if seenBeforeConverge.Valid() {
			t.Fatalf("sibling overlay saw uncommitted fallback Ref before terminal commit: %d", seenBeforeConverge)
		}
		if !newFbRef.NodeID().Valid() {
			t.Fatal("expected fallback Ref committed after frame convergence")
		}

		// 4a. One-shot (!tripped) style panic in fast path (non-Oracle) must never be swallowed.
		styleTick := NewState(false)
		styleTripped := false
		hcOneStyle := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if styleTick.Get(rc) && !styleTripped {
										styleTripped = true
										panic("oneshot-style-panic")
									}
									return RGB(0x112233)
								}),
							})
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("oneshot-style-fb")
						},
					)
				},
			}),
		})
		t.Cleanup(hcOneStyle.Close)
		styleTick.Set(true)
		hcOneStyle.Frame()
		if !styleTripped {
			t.Fatal("expected one-shot style panic to fire")
		}
		if _, err := hcOneStyle.Inspect("oneshot-style-fb"); err != nil {
			t.Fatalf("one-shot style panic was swallowed instead of recovering fallback: %v", err)
		}

		// 4b. One-shot (!tripped) layout panic in fast path (non-Oracle) must hand off before re-measuring.
		layoutTripped := false
		hcOneLayout := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { return Text("oneshot-lay-leaf").ID("oneshot-lay-leaf") },
						func(error, func()) Element { return Text("oneshot-lay-fb").ID("oneshot-lay-fb") },
					)
				},
			}),
		})
		t.Cleanup(hcOneLayout.Close)
		hcOneLayout.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hcOneLayout.win.pipeline.tree.arena.resolve(id)
			if !layoutTripped && n != nil && n.cold != nil && n.cold.explicitID == "oneshot-lay-leaf" {
				layoutTripped = true
				panic("oneshot-layout-panic")
			}
			return layout.Size[float32]{}, false
		}
		hcOneLayout.Resize(320, 240, 1)
		if !layoutTripped {
			t.Fatal("expected one-shot layout panic to fire")
		}
		if _, err := hcOneLayout.Inspect("oneshot-lay-fb"); err != nil {
			t.Fatalf("one-shot layout panic was swallowed instead of recovering fallback: %v", err)
		}
	})

	t.Run("r1_p1_2_single_tx_refs_seed_modes_and_tombstones", func(t *testing.T) {
		t.Parallel()
		// 1. Removing all Refs in Phase 1 (and becoming root==nil) without overlays unbinds them at terminal commit.
		r := NewRef()
		phase := NewState(0)
		hcUnbind := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				switch phase.Get(cx) {
				case 0:
					return Div().Ref(r).Style(NewStyle().Width(20).Height(20).Build())
				case 1:
					return Div().Style(NewStyle().Width(20).Height(20).Build())
				default:
					return nil
				}
			}),
		})
		assertNoVerifyErr(t, hcUnbind)
		if !r.NodeID().Valid() {
			t.Fatal("expected Ref bound on frame 1")
		}
		phase.Set(1)
		hcUnbind.Frame()
		assertNoVerifyErr(t, hcUnbind)
		if r.NodeID().Valid() || r.ownerTree != nil {
			t.Fatalf("expected Ref unbound after Phase 1 removal, got (%d, %p)", r.NodeID(), r.ownerTree)
		}
		phase.Set(0)
		hcUnbind.Frame()
		assertNoVerifyErr(t, hcUnbind)
		phase.Set(2)
		hcUnbind.Frame()
		assertNoVerifyErr(t, hcUnbind)
		if r.NodeID().Valid() || r.ownerTree != nil {
			t.Fatalf("expected Ref unbound on root==nil, got (%d, %p)", r.NodeID(), r.ownerTree)
		}

		// 2. A main fallback mounted by Phase 4a collides with an active overlay GlobalKey.
		ovGK := NewGlobalKey()
		var p4Err error
		tripped := false
		hcP4Seed := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content: func(*Cx) Element {
								return Div().GlobalKey(ovGK).Style(NewStyle().Width(30).Height(20).Build())
							},
						}),
						ErrorBoundary(
							func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("p4-seed-src") },
							func(error, func()) Element {
								return Div().GlobalKey(ovGK).Style(NewStyle().Width(30).Height(20).Build())
							},
						),
					)
				},
				func(err error, _ func()) Element {
					p4Err = err
					return Text("p4-seed-caught")
				},
			),
		})
		t.Cleanup(hcP4Seed.Close)
		hcP4Seed.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped && n.cold != nil && n.cold.explicitID == "p4-seed-src" {
				tripped = true
				panic("p4-seed-boom")
			}
		}
		hcP4Seed.win.pipeline.render.visualStale = true
		hcP4Seed.Frame()
		if !errors.Is(p4Err, errDuplicateGlobalKey) {
			t.Fatalf("expected Phase 4a recovery to catch overlay GlobalKey collision, got %v", p4Err)
		}

		// 3. GlobalKeyed(gk, Overlay(spec)) seeds the overlay host's own key in main domain.
		hostGK := NewGlobalKey()
		hostBoom := NewState(false)
		var hostDupErr error
		hcHostGK := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						GlobalKeyed(hostGK, Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content:  func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) },
						})),
						ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if hostBoom.Get(rc) {
											panic("host-gk-style-boom")
										}
										return RGB(0x112233)
									}),
								})
							},
							func(error, func()) Element {
								return Div().GlobalKey(hostGK).Style(NewStyle().Width(20).Height(20).Build())
							},
						),
					)
				},
				func(err error, _ func()) Element {
					hostDupErr = err
					return Text("host-gk-caught")
				},
			),
		})
		assertNoVerifyErr(t, hcHostGK)
		hostBoom.Set(true)
		hcHostGK.Frame()
		assertNoVerifyErr(t, hcHostGK)
		if !errors.Is(hostDupErr, errDuplicateGlobalKey) {
			t.Fatalf("expected GlobalKeyed(Overlay) host key visible to main fallback, got %v", hostDupErr)
		}

		// 4. Phase 2 main recovery ignores a pending-rebuild overlay's old GlobalKey.
		oldOvGK := NewGlobalKey()
		p2Boom := NewState(false)
		hcP2Seed := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						if p2Boom.Get(cx) {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						}
						return Div().GlobalKey(oldOvGK).Style(NewStyle().Width(20).Height(20).Build())
					},
				}),
				ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if p2Boom.Get(rc) {
									panic("p2-main-boom")
								}
								return RGB(0x223344)
							}),
						})
					},
					func(error, func()) Element {
						return Div().GlobalKey(oldOvGK).Style(NewStyle().Width(20).Height(20).Build()).ID("p2-same-gk-ok")
					},
				),
			),
		})
		assertNoVerifyErr(t, hcP2Seed)
		p2Boom.Set(true)
		hcP2Seed.Frame()
		assertNoVerifyErr(t, hcP2Seed)
		if _, err := hcP2Seed.Inspect("p2-same-gk-ok"); err != nil {
			t.Fatalf("expected main Phase 2 fallback allowed to use pending-rebuild overlay GlobalKey: %v", err)
		}

		// 5. Pure layout-dirty frame recovery preserves pre-frame focus snapshot (focus recovers to sibling).
		sibFocusRef := NewRef()
		layoutTrip := false
		hcLayFocus := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Div().Ref(sibFocusRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						return Div().Focusable(true).Style(NewStyle().Width(40).Height(20).Build()).Child(Text("lf-src").ID("lf-src"))
					},
					func(error, func()) Element { return Text("lf-fb").ID("lf-fb") },
				),
			),
		})
		t.Cleanup(hcLayFocus.Close)
		lfNode := hcLayFocus.win.pipeline.tree.arena.resolve(hcLayFocus.win.pipeline.tree.ids.explicitByBareID["lf-src"][0])
		hcLayFocus.win.requestFocusNode(lfNode.parentPtr.id)
		hcLayFocus.Settle()
		hcLayFocus.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hcLayFocus.win.pipeline.tree.arena.resolve(id)
			if !layoutTrip && n != nil && n.cold != nil && n.cold.explicitID == "lf-src" {
				layoutTrip = true
				panic("pure-layout-focus-boom")
			}
			return layout.Size[float32]{}, false
		}
		hcLayFocus.Resize(320, 240, 1)
		if !layoutTrip {
			t.Fatal("expected pure layout measure panic to fire")
		}
		if hcLayFocus.win.focus.nodeID != sibFocusRef.NodeID() {
			t.Fatalf("expected focus recovered to sibling %d after pure-layout recovery, got %d", sibFocusRef.NodeID(), hcLayFocus.win.focus.nodeID)
		}
	})

	t.Run("r1_p1_3_built_overlays_no_replay_and_reopen", func(t *testing.T) {
		t.Parallel()
		show := NewState(false)
		o1Builds := 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().Style(NewStyle().Width(100).Height(100).Build())
				}
				return Column(
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(cx *Cx) Element {
							if !IsVerifyReadOnly(cx) {
								o1Builds++
							}
							return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("o1-reopen")
						},
					}),
					ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Position: &Point{X: 80, Y: 10},
								Content:  func(*Cx) Element { panic("o2-restart-boom") },
							})
						},
						func(error, func()) Element { return Text("o2-fb") },
					),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		show.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if o1Builds != 1 {
			t.Fatalf("expected O1.Content built exactly once across restart, got %d", o1Builds)
		}
		// Deactivate and reopen -> builtOverlays was cleared so O1 rebuilds cleanly.
		show.Set(false)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		show.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if o1Builds != 2 {
			t.Fatalf("expected O1.Content rebuilt on reopen, got %d", o1Builds)
		}
	})

	t.Run("r1_p1_1_pruning_and_reverse_reachability", func(t *testing.T) {
		t.Parallel()
		// 1. U(unbound) <- V stays silent with 0 errors.
		uUnbound := NewRef()
		uOut := NewRef()
		hcUV := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRef: uUnbound,
					Content: func(*Cx) Element {
						return Div().Ref(uOut).Style(NewStyle().Width(20).Height(10).Build())
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: uOut,
					Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(10).Build()) },
				}),
			),
		})
		assertNoVerifyErr(t, hcUV)
		if len(hcUV.Errors()) != 0 || len(hcUV.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected U<-V silent inactive, errors=%v active=%d", hcUV.Errors(), len(hcUV.win.pipeline.tree.overlays))
		}

		// 2. Round-8 newly discovered hidden/nil-content/invalid-spec nested overlays must not report max-rounds.
		makeDeepNested := func(depth int, leaf OverlaySpec) Element {
			refs := make([]*Ref, depth)
			for i := range depth {
				refs[i] = NewRef()
			}
			children := make([]Element, depth)
			for i := range depth {
				idx := depth - 1 - i
				var child OverlaySpec
				if idx == depth-1 {
					child = leaf
				}
				spec := OverlaySpec{
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						el := Div().Ref(refs[idx]).Style(NewStyle().Width(20).Height(10).Build())
						if idx == depth-1 {
							if leaf.SurfacePolicy != OverlayInWindow {
								el = el.Child(Overlay(child))
							} else if leaf.Content == nil {
								el = el.Child(Overlay(child))
							} else {
								el = el.Style(NewStyle().Width(20).Height(10).Hidden(true).Build()).Child(Overlay(child))
							}
						}
						return el
					},
				}
				if idx == 0 {
					r := Rect{X: 0, Y: 0, Width: 20, Height: 10}
					spec.AnchorRect = &r
				} else {
					spec.AnchorRef = refs[idx-1]
				}
				children[i] = Overlay(spec)
			}
			return Column(children...)
		}
		hcInvSpec := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: makeDeepNested(8, OverlaySpec{SurfacePolicy: OverlayNativeIfAvailable, Content: func(*Cx) Element { return Div() }}),
		})
		assertNoVerifyErr(t, hcInvSpec)
		if !slices.ContainsFunc(hcInvSpec.Errors(), func(e error) bool { return errors.Is(e, errOverlayDeferredField) }) {
			t.Fatalf("expected round-8 invalid spec error, got %v", hcInvSpec.Errors())
		}
		if slices.ContainsFunc(hcInvSpec.Errors(), func(e error) bool { return errors.Is(e, errOverlayMaxRoundsExceeded) }) {
			t.Fatalf("round-8 invalid spec misclassified as max-rounds: %v", hcInvSpec.Errors())
		}

		hcNilLeaf := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: makeDeepNested(8, OverlaySpec{Content: nil}),
		})
		assertNoVerifyErr(t, hcNilLeaf)
		if len(hcNilLeaf.Errors()) != 0 {
			t.Fatalf("round-8 nil-content nested overlay must be silent, got %v", hcNilLeaf.Errors())
		}

		// Round-8 newly discovered hidden nested overlay must deactivate silently without max-rounds error.
		hcHiddenLeaf := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: makeDeepNested(8, OverlaySpec{Content: func(*Cx) Element { return Div().Style(NewStyle().Width(10).Height(10).Build()) }}),
		})
		assertNoVerifyErr(t, hcHiddenLeaf)
		if len(hcHiddenLeaf.Errors()) != 0 {
			t.Fatalf("round-8 hidden nested overlay must be silent, got %v", hcHiddenLeaf.Errors())
		}

		// 3. Mixed 9-layer chain + independent true cycle C <-> D: exact error counts and active layer count.
		chainRefs := make([]*Ref, 9)
		for i := range 9 {
			chainRefs[i] = NewRef()
		}
		cycleA, cycleB := NewRef(), NewRef()
		linked := NewState(false)
		hcMix := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				isLinked := linked.Get(cx)
				els := make([]Element, 0, 12)
				for i := range 9 {
					idx := 8 - i
					spec := OverlaySpec{
						Content: func(*Cx) Element {
							return Div().Ref(chainRefs[idx]).Style(NewStyle().Width(20).Height(10).Build())
						},
					}
					if idx == 0 {
						r := Rect{X: 0, Y: 0, Width: 20, Height: 10}
						spec.AnchorRect = &r
					} else {
						spec.AnchorRef = chainRefs[idx-1]
					}
					els = append(els, Overlay(spec))
				}
				sA := OverlaySpec{Content: func(*Cx) Element { return Div().Ref(cycleA).Style(NewStyle().Width(20).Height(10).Build()) }}
				sB := OverlaySpec{Content: func(*Cx) Element { return Div().Ref(cycleB).Style(NewStyle().Width(20).Height(10).Build()) }}
				if isLinked {
					sA.AnchorRef = cycleB
					sB.AnchorRef = cycleA
				} else {
					sA.Position = &Point{X: 200, Y: 10}
					sB.Position = &Point{X: 240, Y: 10}
				}
				els = append(els, Overlay(sA), Overlay(sB))
				return Column(els...)
			}),
		})
		assertNoVerifyErr(t, hcMix)
		linked.Set(true)
		hcMix.Frame()
		assertNoVerifyErr(t, hcMix)
		if got := len(hcMix.win.pipeline.tree.overlays); got != 8 {
			t.Fatalf("mixed scene active overlays = %d, want 8", got)
		}
		maxRoundsErrs, cycleErrs := 0, 0
		for _, e := range hcMix.Errors() {
			switch {
			case errors.Is(e, errOverlayMaxRoundsExceeded):
				maxRoundsErrs++
			case errors.Is(e, errOverlayAnchorCycle):
				cycleErrs++
			}
		}
		if maxRoundsErrs != 1 || cycleErrs != 2 || len(hcMix.Errors()) != 3 {
			t.Fatalf("mixed scene errors=%v, want 1 max-rounds + 2 cycle (total 3)", hcMix.Errors())
		}

		// 4a. Overlay anchored via AnchorRef to an unexpanded deep nested overlay inside round-9 chain node
		// forces cur = enclosingOverlay(cur.parentPtr) step and classifies as max-rounds, not cycle.
		dRefs := make([]*Ref, 9)
		for i := range 9 {
			dRefs[i] = NewRef()
		}
		nestedLeafRef := NewRef()
		chainMode := NewState(false)
		hcDeepNested := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				chained := chainMode.Get(cx)
				els := make([]Element, 0, 10)
				for i := range 9 {
					idx := 8 - i
					spec := OverlaySpec{
						Content: func(*Cx) Element {
							el := Div().Ref(dRefs[idx]).Style(NewStyle().Width(20).Height(10).Build())
							if idx == 8 {
								el = el.Child(Overlay(OverlaySpec{
									Position: &Point{X: 120, Y: 120},
									Content: func(*Cx) Element {
										return Div().Ref(nestedLeafRef).Style(NewStyle().Width(16).Height(10).Build())
									},
								}))
							}
							return el
						},
					}
					if !chained || idx == 0 {
						pt := Point{X: float32(idx * 10), Y: 0}
						spec.Position = &pt
					} else {
						spec.AnchorRef = dRefs[idx-1]
					}
					els = append(els, Overlay(spec))
				}
				tailSpec := OverlaySpec{
					Content: func(*Cx) Element { return Div().Style(NewStyle().Width(16).Height(10).Build()) },
				}
				if chained {
					tailSpec.AnchorRef = nestedLeafRef
				} else {
					tailSpec.Position = &Point{X: 200, Y: 120}
				}
				els = append(els, Overlay(tailSpec))
				return Column(els...)
			}),
		})
		assertNoVerifyErr(t, hcDeepNested)
		chainMode.Set(true)
		hcDeepNested.Frame()
		assertNoVerifyErr(t, hcDeepNested)
		if !slices.ContainsFunc(hcDeepNested.Errors(), func(e error) bool { return errors.Is(e, errOverlayMaxRoundsExceeded) }) {
			t.Fatalf("expected errOverlayMaxRoundsExceeded for AnchorRef targeting unexpanded nested host, got %v", hcDeepNested.Errors())
		}
		if slices.ContainsFunc(hcDeepNested.Errors(), func(e error) bool { return errors.Is(e, errOverlayAnchorCycle) }) {
			t.Fatalf("misclassified unexpanded nested host AnchorRef dependency as cycle: %v", hcDeepNested.Errors())
		}

		// 4b. AnchorNode variant hitting resolveOverlayDepHost spec.anchorNode != 0 + verifyMainToRef mapping.
		anRefs := make([]*Ref, 9)
		for i := range 9 {
			anRefs[i] = NewRef()
		}
		anNestedRef := NewRef()
		anTargetID := NewState(NodeID(0))
		hcDeepNode := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				target := anTargetID.Get(cx)
				els := make([]Element, 0, 10)
				for i := range 9 {
					idx := 8 - i
					spec := OverlaySpec{
						Content: func(*Cx) Element {
							el := Div().Ref(anRefs[idx]).Style(NewStyle().Width(20).Height(10).Build())
							if idx == 8 {
								el = el.Child(Overlay(OverlaySpec{
									Position: &Point{X: 120, Y: 120},
									Content: func(*Cx) Element {
										return Div().Ref(anNestedRef).Style(NewStyle().Width(16).Height(10).Build())
									},
								}))
							}
							return el
						},
					}
					if !target.Valid() || idx == 0 {
						pt := Point{X: float32(idx * 10), Y: 0}
						spec.Position = &pt
					} else {
						spec.AnchorRef = anRefs[idx-1]
					}
					els = append(els, Overlay(spec))
				}
				tailSpec := OverlaySpec{
					Content: func(*Cx) Element { return Div().Style(NewStyle().Width(16).Height(10).Build()) },
				}
				if target.Valid() {
					tailSpec.AnchorNode = target
				} else {
					tailSpec.Position = &Point{X: 200, Y: 120}
				}
				els = append(els, Overlay(tailSpec))
				return Column(els...)
			}),
		})
		assertNoVerifyErr(t, hcDeepNode)
		anTargetID.Set(anNestedRef.NodeID())
		hcDeepNode.Frame()
		assertNoVerifyErr(t, hcDeepNode)
		if !slices.ContainsFunc(hcDeepNode.Errors(), func(e error) bool { return errors.Is(e, errOverlayMaxRoundsExceeded) }) {
			t.Fatalf("expected errOverlayMaxRoundsExceeded for AnchorNode targeting unexpanded nested host, got %v", hcDeepNode.Errors())
		}
		if slices.ContainsFunc(hcDeepNode.Errors(), func(e error) bool { return errors.Is(e, errOverlayAnchorCycle) }) {
			t.Fatalf("misclassified unexpanded nested host AnchorNode dependency as cycle: %v", hcDeepNode.Errors())
		}
	})

	t.Run("r1_p1_4_fits_axis_clip_reagg_and_on_placed_cx", func(t *testing.T) {
		t.Parallel()
		// 1. Off-viewport anchors on all 4 sides clamp without bogus flipping.
		cases := []struct {
			name      string
			anchor    Rect
			placement OverlayPlacement
			wantX     float32
			wantY     float32
		}{
			{"below_off_bottom", Rect{X: 100, Y: 320, Width: 60, Height: 20}, OverlayBelow, 100, 280},
			{"above_off_top", Rect{X: 100, Y: -60, Width: 60, Height: 20}, OverlayAbove, 100, 0},
			{"beside_off_right", Rect{X: 440, Y: 100, Width: 60, Height: 20}, OverlayBeside, 340, 100},
			{"beside_off_left", Rect{X: -120, Y: 100, Width: 60, Height: 20}, OverlayBeside, 0, 100},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r := tc.anchor
				var got PlacedOverlay
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  400,
					Height: 300,
					Root: Overlay(OverlaySpec{
						AnchorRect: &r,
						Placement:  tc.placement,
						OnPlaced:   func(_ *Cx, p PlacedOverlay) { got = p },
						Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(20).Build()) },
					}),
				})
				assertNoVerifyErr(t, hc)
				if got.Flipped {
					t.Fatalf("off-viewport %s must not report Flipped=true: %+v", tc.name, got)
				}
				if got.PanelRect.X != tc.wantX || got.PanelRect.Y != tc.wantY {
					t.Fatalf("off-viewport %s panel=%+v want (%v,%v)", tc.name, got.PanelRect, tc.wantX, tc.wantY)
				}
			})
		}

		// 2. Overlay Phase 4a with OverflowHidden parent, overflowing sibling, and empty fallback reaggregates cleanly.
		trippedClip := false
		hcClip := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 20},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(40).OverflowHidden().Build()).Children(
						Div().Style(NewStyle().Width(140).Height(70).Build()).ID("clip-overflow-sib"),
						ErrorBoundary(
							func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("clip-p4-src") },
							func(error, func()) Element { return nil },
						),
					)
				},
			}),
		})
		t.Cleanup(hcClip.Close)
		ovClipHost := findOverlayHost(hcClip.win.pipeline.tree.rootNode())
		hcClip.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !trippedClip && n.cold != nil && n.cold.explicitID == "clip-p4-src" {
				trippedClip = true
				panic("clip-p4-boom")
			}
		}
		hcClip.win.pipeline.render.visualStale = true
		hcClip.Frame()
		if !trippedClip {
			t.Fatal("expected clip-p4-src paint panic to fire")
		}
		if ovClipHost.inkBounds != (Rect{X: 10, Y: 20, Width: 80, Height: 40}) || ovClipHost.hitExtent != (Rect{X: 10, Y: 20, Width: 80, Height: 40}) {
			t.Fatalf("OverflowHidden overlay clip mismatch after empty fallback: ink=%+v hit=%+v", ovClipHost.inkBounds, ovClipHost.hitExtent)
		}
		hcClip.Frame()
		assertNoVerifyErr(t, hcClip)

		// 3. OnPlaced(cx, placed) observes local RTL + WithTheme + WithEnvironment with cx.scope == nil.
		envKey := NewEnvironmentKey("default")
		dark := DarkTheme()
		var gotDir LayoutDirection
		var gotTheme *Theme
		var gotEnv string
		var gotScope Scope
		var compScope Scope
		hcCx := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Mount(func(ic *InitContext) *probeComp {
				compScope = ic
				return &probeComp{
					buildFn: func(*Cx) Element {
						return WithTheme(dark, WithEnvironment(envKey, "local-env",
							Div().Style(NewStyle().Width(100).Height(100).LayoutDirection(LayoutDirectionRightToLeft).Build()).Child(
								Overlay(OverlaySpec{
									Position: &Point{X: 10, Y: 10},
									OnPlaced: func(cx *Cx, _ PlacedOverlay) {
										gotDir = cx.layoutDir
										gotTheme = cx.theme
										gotEnv = ReadEnvironment(cx, envKey)
										gotScope = cx.scope
									},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(30).Height(20).Build())
									},
								}),
							),
						))
					},
				}
			}),
		})
		assertNoVerifyErr(t, hcCx)
		if gotDir != LayoutDirectionRightToLeft {
			t.Fatalf("OnPlaced cx.layoutDir = %v, want RTL", gotDir)
		}
		wantDark := normalizeTheme(dark)
		if gotTheme == nil || *gotTheme != *wantDark {
			t.Fatalf("OnPlaced cx.theme mismatch: got %+v want %+v", gotTheme, wantDark)
		}
		if gotEnv != "local-env" {
			t.Fatalf("OnPlaced env = %q, want %q", gotEnv, "local-env")
		}
		if gotScope != nil || compScope == nil {
			t.Fatalf("expected OnPlaced cx.scope == nil while live component scope stays intact: gotScope=%v compScope=%v", gotScope, compScope)
		}
	})
}

func TestOverlayR3Regressions(t *testing.T) {
	t.Parallel()

	t.Run("migrated_container_preserves_sub_dirty_overlay", func(t *testing.T) {
		t.Parallel()
		gkDiv := NewGlobalKey()
		moveToNewParent := NewState(false)
		ovColor := NewState(RGB(0x112233))
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				box := GlobalKeyed(gkDiv, Div().Style(NewStyle().Width(60).Height(40).Build()).Child(
					Overlay(OverlaySpec{
						Position: &Point{X: 20, Y: 20},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(24).Hover(NewStyle().Width(72).Build()).Build()).
								ID("migrated-ov-panel").
								Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color { return ovColor.Get(rc) }),
								})
						},
					}),
				))
				if moveToNewParent.Get(cx) {
					return Column(Div().Style(NewStyle().Width(80).Height(60).Build()).Child(box))
				}
				return Column(box)
			}),
		})
		assertNoVerifyErr(t, hc)
		// Frame 2: dirty subDirtyOverlay via hover BEFORE Phase 1 migrates gkDiv in the same frame.
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 30}})
		moveToNewParent.Set(true)
		ovColor.Set(RGB(0xaa5522))
		hc.Frame()
		assertNoVerifyErr(t, hc)
		// Frame 3: verify hover style inside migrated overlay resolved and resized cleanly.
		hc.Settle()
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("migrated-ov-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.Width != 72 {
			t.Fatalf("migrated overlay hover width = %v, want 72", info.Bounds.Width)
		}
	})

	t.Run("phase4a_nested_style_recovery_spawns_overlay_restart", func(t *testing.T) {
		t.Parallel()
		tripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(40).Build()).ID("p4-nest-src")
				},
				func(error, func()) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(ReadContext) Color { panic("eb2-style-boom") }),
							})
						},
						func(error, func()) Element {
							return Overlay(OverlaySpec{
								Position: &Point{X: 25, Y: 35},
								Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("eb2-style-ov")
								},
							})
						},
					)
				},
			),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped && n.cold != nil && n.cold.explicitID == "p4-nest-src" {
				tripped = true
				panic("eb1-paint-boom")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		if !tripped {
			t.Fatal("expected EB1 paint panic to fire")
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected EB2 style-recovery overlay active after restart, got %d", len(hc.win.pipeline.tree.overlays))
		}
		info, err := hc.Inspect("eb2-style-ov")
		if err != nil {
			t.Fatalf("expected eb2-style-ov mounted: %v", err)
		}
		if info.Bounds.X != 25 || info.Bounds.Y != 35 {
			t.Fatalf("eb2-style-ov bounds = %+v, want (25,35)", info.Bounds)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("fast_path_panic_survives_need_main_restart", func(t *testing.T) {
		t.Parallel()
		tBoom := NewState(false)
		tTripped := false
		eTripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				// E sits ahead of P(T) in slow-path queue so E's one-shot measure panic restarts before T is visited.
				Overlay(OverlaySpec{
					Position: &Point{X: 120, Y: 10},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { return Text("e-leaf").ID("e-leaf") },
							func(error, func()) Element { return Text("e-fb").ID("e-fb") },
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(30).Build()).Child(
							Overlay(OverlaySpec{
								Position: &Point{X: 20, Y: 50},
								Content: func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
												Background: NewComputed(func(rc ReadContext) Color {
													if tBoom.Get(rc) && !tTripped {
														tTripped = true
														panic("t-oneshot-style-boom")
													}
													return RGB(0x223344)
												}),
											})
										},
										func(error, func()) Element {
											return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("t-fb")
										},
									)
								},
							}),
						)
					},
				}),
			),
		})
		t.Cleanup(hc.Close)
		eLeafID := hc.win.pipeline.tree.ids.explicitByBareID["e-leaf"][0]
		eLeafNode := hc.win.pipeline.tree.arena.resolve(eLeafID)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc.win.pipeline.tree.arena.resolve(id)
			if !eTripped && n != nil && n.cold != nil && n.cold.explicitID == "e-leaf" {
				eTripped = true
				panic("e-measure-restart-boom")
			}
			return layout.Size[float32]{}, false
		}
		// Mark only e-leaf dirty in the layout tree so E stays eligible for fast path (skipping straight to T),
		// then slow path re-measures E first and triggers needMainRestart while T's tx.fastPathPanic is pending.
		hc.win.pipeline.tree.layout.MarkDirty(eLeafNode.layoutID)
		tBoom.Set(true)
		hc.Frame()
		if !tTripped || !eTripped {
			t.Fatalf("expected both panics fired, got tTripped=%v eTripped=%v", tTripped, eTripped)
		}
		if _, err := hc.Inspect("e-fb"); err != nil {
			t.Fatalf("expected E fallback mounted: %v", err)
		}
		if _, err := hc.Inspect("t-fb"); err != nil {
			t.Fatalf("tx.fastPathPanic for T was lost across E's needMainRestart: %v", err)
		}
	})

	t.Run("prune_dead_refs_unbinds_stripped_ref_on_escape", func(t *testing.T) {
		t.Parallel()
		stripped := NewRef()
		kept := NewRef()
		strip := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				d := Div().Style(NewStyle().Width(40).Height(20).Build())
				if !strip.Get(cx) {
					d = d.Ref(stripped)
				}
				return Column(
					d,
					Div().Ref(kept).Style(NewStyle().Width(40).Height(20).Build()),
				)
			}),
		})
		t.Cleanup(hc.Close)
		if !stripped.NodeID().Valid() || !kept.NodeID().Valid() {
			t.Fatal("expected both Refs bound on frame 1")
		}
		// Strip Ref from reused node while forcing an escaping panic before terminal commit so defer pruneDeadRefs runs.
		strip.Set(true)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, _ *RenderNode) {
			panic("escape-before-commit")
		}
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()
		if stripped.NodeID().Valid() || stripped.ownerTree != nil {
			t.Fatalf("expected stripped Ref unbound by pruneDeadRefs nodeRef(n)!=r guard, got (%d, %p)", stripped.NodeID(), stripped.ownerTree)
		}
		if !kept.NodeID().Valid() || kept.ownerTree != hc.win.pipeline.tree {
			t.Fatalf("expected live sibling Ref preserved, got (%d, %p)", kept.NodeID(), kept.ownerTree)
		}
	})

	t.Run("paint_overlay_layer_tx_passes_seed_all_active_overlays", func(t *testing.T) {
		t.Parallel()
		ov2GK := NewGlobalKey()
		tripped := false
		var caughtErr error
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content: func(*Cx) Element {
								return Div().GlobalKey(ov2GK).Style(NewStyle().Width(30).Height(20).Build())
							},
						}),
						ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Position: &Point{X: 80, Y: 10},
									Content: func(*Cx) Element {
										return Div().Style(NewStyle().Width(30).Height(20).Build()).ID("ov-paint-src")
									},
								})
							},
							func(error, func()) Element {
								return Div().GlobalKey(ov2GK).Style(NewStyle().Width(30).Height(20).Build())
							},
						),
					)
				},
				func(err error, _ func()) Element {
					caughtErr = err
					return Text("ov-paint-dup-caught")
				},
			),
		})
		t.Cleanup(hc.Close)
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if !tripped && n.cold != nil && n.cold.explicitID == "ov-paint-src" {
				tripped = true
				panic("ov-paint-layer-boom")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()
		if !tripped {
			t.Fatal("expected ov-paint-src panic to fire")
		}
		if !errors.Is(caughtErr, errDuplicateGlobalKey) {
			t.Fatalf("expected paintOverlayLayerTx recovery to detect active overlay GlobalKey, got %v", caughtErr)
		}
	})
}

func TestOverlayR4FastPathPanicLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("p3_anchor_removed_deactivates_target_clearing_fast_path_panic", func(t *testing.T) {
		t.Parallel()
		eAncRef := NewRef()
		tBoom := NewState(false)
		tTripped := false
		eTripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Ref(eAncRef).Style(NewStyle().Width(60).Height(24).Build()).Child(
									Text("r4-p3-leaf").ID("r4-p3-leaf"),
								)
							},
							func(error, func()) Element { return Text("r4-p3-e-fb").ID("r4-p3-e-fb") },
						)
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: eAncRef,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if tBoom.Get(rc) && !tTripped {
											tTripped = true
											panic("r4-p3-t-style-boom")
										}
										return RGB(0x223344)
									}),
								})
							},
							func(error, func()) Element { return Text("r4-p3-t-fb").ID("r4-p3-t-fb") },
						)
					},
				}),
			),
		})
		t.Cleanup(hc.Close)
		eID := hc.win.pipeline.tree.overlays[0]
		tID := hc.win.pipeline.tree.overlays[1]
		tNode := hc.win.pipeline.tree.arena.resolve(tID)
		eLeafID := hc.win.pipeline.tree.ids.explicitByBareID["r4-p3-leaf"][0]
		eLeafNode := hc.win.pipeline.tree.arena.resolve(eLeafID)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc.win.pipeline.tree.arena.resolve(id)
			if !eTripped && n != nil && n.cold != nil && n.cold.explicitID == "r4-p3-leaf" {
				eTripped = true
				panic("r4-p3-e-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		hc.win.pipeline.tree.layout.MarkDirty(eLeafNode.layoutID)
		tBoom.Set(true)
		hc.Frame()
		if !tTripped || !eTripped {
			t.Fatalf("expected both panics fired, got tTripped=%v eTripped=%v", tTripped, eTripped)
		}
		if _, err := hc.Inspect("r4-p3-e-fb"); err != nil {
			t.Fatalf("expected E fallback mounted: %v", err)
		}
		if tNode.overlayCold().state != overlayInactive {
			t.Fatalf("expected T overlayInactive, got %v", tNode.overlayCold().state)
		}
		if !slices.Equal(hc.win.pipeline.tree.overlays, []NodeID{eID}) {
			t.Fatalf("overlays = %v, want [%d]", hc.win.pipeline.tree.overlays, eID)
		}
	})

	t.Run("p4_parent_deactivation_cascades_nested_fast_path_panic_clear", func(t *testing.T) {
		t.Parallel()
		eAncRef := NewRef()
		tBoom := NewState(false)
		tTripped := false
		eTripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Ref(eAncRef).Style(NewStyle().Width(60).Height(24).Build()).Child(
									Text("r4-p4-leaf").ID("r4-p4-leaf"),
								)
							},
							func(error, func()) Element { return Text("r4-p4-e-fb").ID("r4-p4-e-fb") },
						)
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: eAncRef,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(50).Height(24).Build()).Child(
							Overlay(OverlaySpec{
								Position: &Point{X: 120, Y: 120},
								Content: func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
												Background: NewComputed(func(rc ReadContext) Color {
													if tBoom.Get(rc) && !tTripped {
														tTripped = true
														panic("r4-p4-t-style-boom")
													}
													return RGB(0x223344)
												}),
											})
										},
										func(error, func()) Element { return Text("r4-p4-t-fb").ID("r4-p4-t-fb") },
									)
								},
							}),
						)
					},
				}),
			),
		})
		t.Cleanup(hc.Close)
		eID := hc.win.pipeline.tree.overlays[0]
		pID := hc.win.pipeline.tree.overlays[1]
		tID := hc.win.pipeline.tree.overlays[2]
		pNode := hc.win.pipeline.tree.arena.resolve(pID)
		tNode := hc.win.pipeline.tree.arena.resolve(tID)
		tOv := tNode.overlayCold()
		eLeafID := hc.win.pipeline.tree.ids.explicitByBareID["r4-p4-leaf"][0]
		eLeafNode := hc.win.pipeline.tree.arena.resolve(eLeafID)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc.win.pipeline.tree.arena.resolve(id)
			if !eTripped && n != nil && n.cold != nil && n.cold.explicitID == "r4-p4-leaf" {
				eTripped = true
				panic("r4-p4-e-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		hc.win.pipeline.tree.layout.MarkDirty(eLeafNode.layoutID)
		tBoom.Set(true)
		hc.Frame()
		if !tTripped || !eTripped {
			t.Fatalf("expected both panics fired, got tTripped=%v eTripped=%v", tTripped, eTripped)
		}
		if pNode.overlayCold().state != overlayInactive {
			t.Fatalf("expected P overlayInactive, got %v", pNode.overlayCold().state)
		}
		if hc.win.pipeline.tree.arena.resolve(tID) != nil || tOv.state != overlayInactive {
			t.Fatalf("expected nested T detached and inactive, resolved=%v state=%v", hc.win.pipeline.tree.arena.resolve(tID), tOv.state)
		}
		if !slices.Equal(hc.win.pipeline.tree.overlays, []NodeID{eID}) {
			t.Fatalf("overlays = %v, want [%d]", hc.win.pipeline.tree.overlays, eID)
		}
	})

	t.Run("p5_outer_unmount_and_same_gk_rebuild_clears_stale_fast_path_panic", func(t *testing.T) {
		t.Parallel()
		gkT := NewGlobalKey()
		tBoom := NewState(false)
		tTripped := false
		eTripped := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Overlay(OverlaySpec{
							Position: &Point{X: 10, Y: 10},
							Content: func(*Cx) Element {
								return Text("r4-p5-leaf").ID("r4-p5-leaf")
							},
						}),
						GlobalKeyed(gkT, Overlay(OverlaySpec{
							Position: &Point{X: 100, Y: 10},
							Content: func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if tBoom.Get(rc) && !tTripped {
													tTripped = true
													panic("r4-p5-t-style-boom")
												}
												return RGB(0x223344)
											}),
										})
									},
									func(error, func()) Element { return Text("r4-p5-t-fb").ID("r4-p5-t-fb") },
								)
							},
						})),
					)
				},
				func(error, func()) Element {
					return GlobalKeyed(gkT, Overlay(OverlaySpec{
						Position: &Point{X: 40, Y: 40},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(70).Height(30).Build()).ID("r4-p5-new-ov")
						},
					}))
				},
			),
		})
		t.Cleanup(hc.Close)
		eLeafID := hc.win.pipeline.tree.ids.explicitByBareID["r4-p5-leaf"][0]
		eLeafNode := hc.win.pipeline.tree.arena.resolve(eLeafID)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := hc.win.pipeline.tree.arena.resolve(id)
			if !eTripped && n != nil && n.cold != nil && n.cold.explicitID == "r4-p5-leaf" {
				eTripped = true
				panic("r4-p5-e-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		hc.win.pipeline.tree.layout.MarkDirty(eLeafNode.layoutID)
		tBoom.Set(true)
		hc.Frame()
		if !tTripped || !eTripped {
			t.Fatalf("expected both panics fired, got tTripped=%v eTripped=%v", tTripped, eTripped)
		}
		if _, err := hc.Inspect("r4-p5-new-ov"); err != nil {
			t.Fatalf("expected rebuilt overlay mounted: %v", err)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("expected 1 active rebuilt overlay, got %d", len(hc.win.pipeline.tree.overlays))
		}
	})

	t.Run("3a_source_clears_zero_overlay_shortcut_and_convergence_assert", func(t *testing.T) {
		t.Parallel()
		// 1. reconcileOverlayContent clears matching ovID and preserves unrelated ovID.
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Div().Style(NewStyle().Width(40).Height(20).Build()).ID("r4-plain"),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content:  func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
				}),
			),
		})
		t.Cleanup(hc.Close)
		p := hc.win.pipeline
		ovNode := findOverlayHost(p.tree.rootNode())
		otherID := packNodeID(888, 7)
		s := &p.ovScratch
		s.ensureMaps()
		defer s.clearAll()
		ctx := &overlayRunCtx{baseTheme: p.tree.app.Theme(), baseDir: p.tree.effectiveLayoutDir(), width: 400, height: 300, scale: 1, viewport: Rect{Width: 400, Height: 300}}
		txMatch := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: ovNode.id, pep: phaseErrorPanic{err: errors.New("match")}}}
		_, _ = p.reconcileOverlayContent(ovNode, ovNode.overlayCold(), s, ctx, txMatch)
		if txMatch.fastPathPanic != nil {
			t.Fatal("reconcileOverlayContent must clear matching fastPathPanic")
		}
		txOther := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: otherID, pep: phaseErrorPanic{err: errors.New("other")}}}
		_, _ = p.reconcileOverlayContent(ovNode, ovNode.overlayCold(), s, ctx, txOther)
		if txOther.fastPathPanic == nil || txOther.fastPathPanic.ovID != otherID {
			t.Fatal("reconcileOverlayContent must not clear unrelated fastPathPanic")
		}

		// 2. rollbackOverlayBuild clears matching ovID and preserves unrelated ovID.
		localSt := newPhase1State(p.tree)
		txRB := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: ovNode.id, pep: phaseErrorPanic{err: errors.New("rb")}}}
		p.rollbackOverlayBuild(localSt, ovNode, nil, s, txRB)
		if txRB.fastPathPanic != nil {
			t.Fatal("rollbackOverlayBuild must clear matching fastPathPanic")
		}
		txRBOther := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: otherID, pep: phaseErrorPanic{err: errors.New("rb-other")}}}
		p.rollbackOverlayBuild(localSt, ovNode, nil, s, txRBOther)
		if txRBOther.fastPathPanic == nil || txRBOther.fastPathPanic.ovID != otherID {
			t.Fatal("rollbackOverlayBuild must not clear unrelated fastPathPanic")
		}

		// 3. Zero-overlay shortcut in runPresentStagesWithRestart clears st.fastPathPanic.
		hcZero := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                200,
			Height:               120,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root:                 Div().Style(NewStyle().Width(20).Height(20).Build()),
		})
		t.Cleanup(hcZero.Close)
		stZero := presentRestartState{
			phase1Ran:     true,
			width:         200,
			height:        120,
			scale:         1,
			baseTheme:     hcZero.app.Theme(),
			baseDir:       hcZero.win.pipeline.tree.effectiveLayoutDir(),
			fastPathPanic: &fastPathPanic{ovID: otherID, pep: phaseErrorPanic{err: errors.New("zero-shortcut")}},
		}
		hcZero.win.pipeline.runPresentStagesWithRestart(&stZero)
		if stZero.fastPathPanic != nil {
			t.Fatal("zero-overlay shortcut must clear st.fastPathPanic")
		}

		// 4. runOverlaySlowPath convergence assert: inactive clears silently; active panics fail-loud.
		plainID := p.tree.ids.explicitByBareID["r4-plain"][0]
		plainNode := p.tree.arena.resolve(plainID)
		p.tree.overlays = nil
		sentinel := errors.New("r4-unconsumed-active")
		ovNode.overlayCold().state = overlayInactive
		txInactive := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: ovNode.id, pep: phaseErrorPanic{err: sentinel}}}
		_ = p.runOverlaySlowPath(plainNode, &overlayRunCtx{baseTheme: p.tree.app.Theme(), baseDir: p.tree.effectiveLayoutDir(), width: 400, height: 300, scale: 1}, txInactive)
		if txInactive.fastPathPanic != nil {
			t.Fatal("runOverlaySlowPath must silently clear fastPathPanic for inactive overlay")
		}
		ovNode.overlayCold().state = overlayActive
		txActive := &presentRestartState{fastPathPanic: &fastPathPanic{ovID: ovNode.id, pep: phaseErrorPanic{err: sentinel}}}
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			_ = p.runOverlaySlowPath(plainNode, &overlayRunCtx{baseTheme: p.tree.app.Theme(), baseDir: p.tree.effectiveLayoutDir(), width: 400, height: 300, scale: 1}, txActive)
		}()
		gotErr, ok := gotPanic.(error)
		if !ok || !errors.Is(gotErr, sentinel) {
			t.Fatalf("expected fail-loud sentinel panic %v, got %v", sentinel, gotPanic)
		}
	})

	t.Run("3b_consume_fast_path_panic_table_and_scoped_style_isolation", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Column(
				Div().Style(NewStyle().Width(20).Height(20).Build()).ID("r4-main-node"),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("r4-ov-child")
					},
				}),
			),
		})
		t.Cleanup(hc.Close)
		p := hc.win.pipeline
		ovNode := findOverlayHost(p.tree.rootNode())
		ovChild := p.tree.arena.resolve(p.tree.ids.explicitByBareID["r4-ov-child"][0])
		mainNode := p.tree.arena.resolve(p.tree.ids.explicitByBareID["r4-main-node"][0])
		deadNode := p.tree.arena.alloc()
		deadNode.flags |= flagDead
		hiddenChild := p.tree.arena.alloc()
		hiddenChild.parentPtr = ovNode
		hiddenChild.flags |= flagStyleHidden | flagHidden
		collapsedChild := p.tree.arena.alloc()
		collapsedChild.parentPtr = ovNode
		collapsedChild.flags |= flagCollapsed | flagHidden

		sentinel := errors.New("r4-consume")
		cases := []struct {
			name     string
			targetID NodeID
			isLayout bool
			wantOK   bool
		}{
			{"live_owned_layout", ovChild.id, true, true},
			{"dead_target", deadNode.id, false, false},
			{"wrong_owner_main_node", mainNode.id, false, false},
			{"hidden_target_layout_skipped", hiddenChild.id, true, false},
			{"hidden_target_style_allowed", hiddenChild.id, false, true},
			{"collapsed_target_layout_allowed", collapsedChild.id, true, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tx := &presentRestartState{
					fastPathPanic: &fastPathPanic{
						ovID:     ovNode.id,
						isLayout: tc.isLayout,
						pep:      phaseErrorPanic{nodeID: tc.targetID, err: sentinel},
					},
				}
				gotTarget, gotPep, gotOK := p.consumeFastPathPanic(tx, ovNode, tc.isLayout)
				if gotOK != tc.wantOK {
					t.Fatalf("ok = %v, want %v", gotOK, tc.wantOK)
				}
				if tx.fastPathPanic != nil {
					t.Fatal("consumeFastPathPanic must always clear tx.fastPathPanic on match attempt")
				}
				if tc.wantOK && (gotTarget == nil || !errors.Is(gotPep.err, sentinel)) {
					t.Fatalf("unexpected match payload: target=%v err=%v", gotTarget, gotPep.err)
				}
			})
		}

		// runOverlayStylePhaseScoped (stopAt != nil) must never consume top-level tx.fastPathPanic.
		txScoped := &presentRestartState{
			fastPathPanic: &fastPathPanic{
				ovID:     ovNode.id,
				isLayout: false,
				pep:      phaseErrorPanic{nodeID: ovChild.id, err: sentinel},
			},
		}
		if err := p.runOverlayStylePhaseScoped(ovNode, ovChild, overlayInheritedCtx(ovNode.overlayCold(), p.tree), txScoped, false); err != nil {
			t.Fatalf("unexpected scoped style error: %v", err)
		}
		if txScoped.fastPathPanic == nil {
			t.Fatal("runOverlayStylePhaseScoped with stopAt != nil must not consume top-level tx.fastPathPanic")
		}
	})
}
