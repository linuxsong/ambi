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
						OnPlaced:   func(p PlacedOverlay) { got = p },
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
					OnPlaced:   func(p PlacedOverlay) { pBelow = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(40).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &top,
					Placement:  OverlayAbove,
					Gap:        4,
					OnPlaced:   func(p PlacedOverlay) { pAbove = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(40).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &right,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(p PlacedOverlay) { pBesideLTR = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &tight,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(p PlacedOverlay) { pTight = p },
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
					OnPlaced:   func(p PlacedOverlay) { pRTLBelow = p },
					Content:    func(*Cx) Element { return Div().Style(NewStyle().Width(100).Height(20).Build()) },
				}),
				Overlay(OverlaySpec{
					AnchorRect: &rtlLeft,
					Placement:  OverlayBeside,
					Gap:        4,
					OnPlaced:   func(p PlacedOverlay) { pRTLBeside = p },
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
								OnPlaced:  func(p PlacedOverlay) { subBeside = p },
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
								OnPlaced:  func(p PlacedOverlay) { subFromBelow = p },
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
				minW:   length{kind: lenPercent, v: 0.5},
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
}

func TestOverlayFailClosedLimitsAndVerifyGuard(t *testing.T) {
	t.Parallel()

	t.Run("nine_deferred_fields_and_invalid_enums_and_nonfinite_dedup", func(t *testing.T) {
		t.Parallel()
		nanPt := Point{X: float32(math.NaN()), Y: 0}
		infRect := Rect{X: 0, Y: float32(math.Inf(1)), Width: 10, Height: 10}
		cases := []struct {
			name string
			spec OverlaySpec
		}{
			{"modal", OverlaySpec{Modal: true}},
			{"scrim_without_modal", OverlaySpec{Scrim: true}},
			{"dismiss_outside", OverlaySpec{DismissOnOutsideClick: true}},
			{"dismiss_escape", OverlaySpec{DismissOnEscape: true}},
			{"trap_focus", OverlaySpec{TrapFocus: true}},
			{"focus_on_open", OverlaySpec{FocusOnOpen: true}},
			{"restore_focus", OverlaySpec{RestoreFocus: true}},
			{"surface_policy", OverlaySpec{SurfacePolicy: OverlayNativeIfAvailable}},
			{"on_dismiss", OverlaySpec{OnDismiss: func(*Cx) {}}},
			{"invalid_placement", OverlaySpec{Placement: OverlayPlacement(99)}},
			{"invalid_surface_policy", OverlaySpec{SurfacePolicy: OverlaySurfacePolicy(99)}},
			{"nan_position", OverlaySpec{Position: &nanPt}},
			{"inf_anchor_rect", OverlaySpec{AnchorRect: &infRect}},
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

		refA, refB := NewRef(), NewRef()
		hcCycle := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					AnchorRef: refB,
					Content: func(*Cx) Element {
						return Div().Ref(refA).Style(NewStyle().Width(20).Height(10).Build())
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef: refA,
					Content: func(*Cx) Element {
						return Div().Ref(refB).Style(NewStyle().Width(20).Height(10).Build())
					},
				}),
			),
		})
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
				func(cx *Cx) Element {
					d := dupRef.Get(cx)
					mainChild := Div().Style(NewStyle().Width(20).Height(20).Build())
					if d {
						mainChild = mainChild.Ref(ref)
					}
					return Column(
						mainChild,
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
				func(cx *Cx) Element {
					d := dupGK.Get(cx)
					mainChild := Div().Style(NewStyle().Width(20).Height(20).Build())
					if d {
						mainChild = mainChild.GlobalKey(gk)
					}
					return Column(
						mainChild,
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
					spec.OnPlaced = func(PlacedOverlay) { calls = append(calls, "fn1") }
				case 2:
					spec.OnPlaced = func(PlacedOverlay) { calls = append(calls, "fn2") }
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
								return Div().Style(NewStyle().Width(90).Height(30).Build()).ID("ov-inner-fb")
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
		if ovHost.hitExtent.Width < 90 {
			t.Fatalf("ovNode.hitExtent not reaggregated: %+v", ovHost.hitExtent)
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
		hide := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Div().Style(NewStyle().Width(100).Height(100).Hidden(hide.Get(cx)).Build()).Child(
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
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
		hide.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("expected overlay deactivated when ancestor hidden, got %d", len(hc.win.pipeline.tree.overlays))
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
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{buildFn: func(*Cx) Element {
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
			),
		})
		t.Cleanup(hc.Close)
		// Run an explicit verify pipeline where the second overlay triggers a layout reset on the first pass.
		pipe := hc.win.pipeline
		preTree := clonePreFrameTree(pipe.tree)
		app := pipe.tree.app
		refPipe := newVerifyFramePipeline(preTree, pipe.fonts)
		refPipe.now = pipe.now
		refPipe.viewWidth = 400
		refPipe.viewHeight = 300
		refPipe.viewScale = 1
		refPipe.rootEl = pipe.rootEl
		tape := newVerifyBuildTape()
		refPipe.oracle = &frameOracleRun{tape: tape}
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
			_ = preTree.runRootPhase1WithOracle(pipe.rootEl, refBaseCx, true, refPipe.enqueueBoundaryError, refPipe.oracle)
			st := presentRestartState{
				forceStyleAndLayout:    true,
				forceSummary:           true,
				forceOverlays:          true,
				phase1Ran:              true,
				width:                  400,
				height:                 300,
				scale:                  1,
				baseTheme:              refBaseCx.theme,
				baseDir:                refBaseCx.layoutDir,
				trackOracle:            true,
				oracleOverlayBuildDone: make(map[string]struct{}),
			}
			refPipe.runPresentStagesWithRestart(&st)
		})
		if !tripped {
			t.Fatal("expected restart-leaf measure panic to fire")
		}
		if len(preTree.overlays) != 2 {
			t.Fatalf("expected 2 active overlays after Oracle restart, got %d", len(preTree.overlays))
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
					OnPlaced:  func(p PlacedOverlay) { pFromDiv = p },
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
							OnPlaced:  func(p PlacedOverlay) { pFromOverlay = p },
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
				minW:   length{kind: lenPercent, v: 0.5},
				height: px(20),
			},
		}}
		trigRef := NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  500,
			Height: 300,
			Root: Column(
				Div().Ref(trigRef).Style(NewStyle().Width(100).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef:  trigRef,
					MatchWidth: true,
					Content: func(*Cx) Element {
						return Div().Style(panelStyle).ID("mw-fast-panel")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		// Pure resize skips Phase 1 and exercises runOverlayFastPath + overlayNeedsMatchResync.
		hc.Resize(300, 300, 1)
		assertNoVerifyErr(t, hc)
		info, err := hc.Inspect("mw-fast-panel")
		if err != nil {
			t.Fatal(err)
		}
		if info.Bounds.Width != 150 {
			t.Fatalf("width after resize = %v, want 150", info.Bounds.Width)
		}
	})
}
