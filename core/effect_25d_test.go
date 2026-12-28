package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func assertSceneFinite(t *testing.T, sc *scene.Scene) {
	t.Helper()
	if sc == nil {
		return
	}
	for i, q := range sc.Quads {
		if !isFinite(q.Bounds.X) || !isFinite(q.Bounds.Y) || !isFinite(q.Bounds.W) || !isFinite(q.Bounds.H) {
			t.Fatalf("quad[%d] has non-finite bounds: %+v", i, q.Bounds)
		}
	}
	for i, l := range sc.Layers {
		if !isFinite(l.Scale) || !isFinite(l.Rotation) || !isFinite(l.Origin.X) || !isFinite(l.Origin.Y) {
			t.Fatalf("layer[%d] has non-finite fields: %+v", i, l)
		}
	}
}

// #19: TestEffect25DHitTestAndAll6LiveLocalPositions covers default center EffectOrigin (incl. PaintBindings),
// ADR-023:141 union hitExtent with scale<1 miss outside shrunk shape, scale/rotation overhang hit-test and
// all 6 live LocalPosition sites, Overlay cutoff isolation, empty clip unmap, degenerate/overflow/dual-domain
// synchronized rejections across HitTest & windowToNodeLocal, and nodeChainStackCap / +1 heap fallback.
func TestEffect25DHitTestAndAll6LiveLocalPositions(t *testing.T) {
	t.Parallel()

	t.Run("default_origin_scale_half_union_overhang_all_6_localPositions_and_overlay_cutoff", func(t *testing.T) {
		t.Parallel()
		scaleSrc := NewState[float32](2)
		smallRef := NewRef()
		bigRef := NewRef()
		rotRef := NewRef()
		ovChildRef := NewRef()

		var gotPtrLocal Point
		var gotDragStartLocal Point
		var gotDragMoveLocal Point
		var gotDragCancelLocal Point
		var gotCtxLocal Point
		var gotWheelLocal Point
		var gotOvPtrLocal Point
		dragCanceled := false

		hc := newAnimManualHeadless(t, Column(
			Div().Ref(smallRef).Style(
				NewStyle().MarginLeft(100).MarginTop(20).Width(40).Height(40).
					Background(testRGB(0.2, 0.4, 0.8)).
					ScaleEffect(0.5).Build(),
			),
			Div(
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Div().Ref(ovChildRef).Style(
							NewStyle().MarginLeft(10).MarginTop(10).Width(40).Height(30).
								Background(testRGB(0.8, 0.2, 0.2)).Build(),
						).OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown {
								gotOvPtrLocal = ev.LocalPosition
							}
							return true
						})
					},
				}),
			).Ref(bigRef).Style(
				NewStyle().MarginLeft(100).MarginTop(25).Width(40).Height(40).
					Background(testRGB(0.2, 0.8, 0.4)).Build(),
			).Paint(PaintBindings{
				ScaleEffect: scaleSrc,
			}).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					gotPtrLocal = ev.LocalPosition
				}
				return false
			}).OnDrag(func(_ *Cx, ev DragEvent) {
				switch ev.Phase {
				case DragStart:
					gotDragStartLocal = ev.LocalStart
				case DragMove:
					gotDragMoveLocal = ev.LocalPosition
				case DragCancel:
					dragCanceled = true
					gotDragCancelLocal = ev.LocalPosition
				default:
				}
			}).OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
				gotCtxLocal = ev.LocalPosition
				return true
			}).OnWheel(func(_ *Cx, ev WheelEvent) bool {
				gotWheelLocal = ev.LocalPosition
				return true
			}),
			Div().Ref(rotRef).Style(
				NewStyle().MarginLeft(100).MarginTop(25).Width(60).Height(20).
					Background(testRGB(0.7, 0.5, 0.1)).
					RotationEffect(float32(math.Pi/2)).Build(),
			),
		), true)
		hc.SetWindowActive(true)
		hc.Settle()
		assertVerifyClean(t, hc)

		small := resolveNodeByRef(hc, smallRef)
		big := resolveNodeByRef(hc, bigRef)
		rot := resolveNodeByRef(hc, rotRef)
		ovChild := resolveNodeByRef(hc, ovChildRef)

		bigCenter := Point{X: big.bounds.X + big.bounds.Width/2, Y: big.bounds.Y + big.bounds.Height/2}
		if got := effectOriginPoint(big); !approxFloat32(got.X, bigCenter.X, 1e-4) || !approxFloat32(got.Y, bigCenter.Y, 1e-4) {
			t.Fatalf("default effectOriginPoint(big) = %+v, want %+v", got, bigCenter)
		}

		// ADR-023:141 union: small (ScaleEffect 0.5) has hitExtent == orig.Union(mapped) == orig,
		// yet clicking outside shrunk visual box MUST NOT hit small.
		if small.hitExtent != small.bounds {
			t.Fatalf("small hitExtent = %+v, want union == orig bounds %+v", small.hitExtent, small.bounds)
		}
		if hitID, ok := hc.HitTest(small.bounds.X+2, small.bounds.Y+2); ok && NodeID(hitID) == small.id {
			t.Fatalf("click outside shrunk 0.5x visual shape unexpectedly hit small node")
		}
		if hitID, ok := hc.HitTest(small.bounds.X+20, small.bounds.Y+20); !ok || NodeID(hitID) != small.id {
			t.Fatalf("click at center of 0.5x node missed: ok=%v id=%d want=%d", ok, hitID, small.id)
		}

		// Overhang hit-test on rotated 90deg box.
		rotOverhang := Point{X: rot.bounds.X + 30, Y: rot.bounds.Y - 10}
		if hitID, ok := hc.HitTest(rotOverhang.X, rotOverhang.Y); !ok || NodeID(hitID) != rot.id {
			t.Fatalf("rotated overhang hit-test at %+v failed: ok=%v id=%d want=%d", rotOverhang, ok, hitID, rot.id)
		}

		// Overhang hit-test & all 6 live LocalPosition sites on big (2x scaled).
		overhangPt := Point{X: bigCenter.X - 30, Y: bigCenter.Y}
		if hitID, ok := hc.HitTest(overhangPt.X, overhangPt.Y); !ok || NodeID(hitID) != big.id {
			t.Fatalf("2x overhang hit-test at %+v failed: ok=%v id=%d want=%d", overhangPt, ok, hitID, big.id)
		}
		// Site 1: PointerDown
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: overhangPt.X,
			PositionY: overhangPt.Y,
		})
		if !approxFloat32(gotPtrLocal.X, 5, 1e-2) || !approxFloat32(gotPtrLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 1 Pointer LocalPosition = %+v, want (5, 20)", gotPtrLocal)
		}
		// Site 2: DragStart LocalStart
		movePt := Point{X: bigCenter.X - 10, Y: bigCenter.Y}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: movePt.X,
			PositionY: movePt.Y,
		})
		if !approxFloat32(gotDragStartLocal.X, 5, 1e-2) || !approxFloat32(gotDragStartLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 2 Drag LocalStart = %+v, want (5, 20)", gotDragStartLocal)
		}
		// Site 3: DragMove LocalPosition
		movePt2 := Point{X: bigCenter.X, Y: bigCenter.Y}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: movePt2.X,
			PositionY: movePt2.Y,
		})
		if !approxFloat32(gotDragMoveLocal.X, 20, 1e-2) || !approxFloat32(gotDragMoveLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 3 DragMove LocalPosition = %+v, want (20, 20)", gotDragMoveLocal)
		}
		// Site 4: Live DragCancel
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseCancel,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: movePt2.X,
			PositionY: movePt2.Y,
		})
		if !dragCanceled || !approxFloat32(gotDragCancelLocal.X, 20, 1e-2) || !approxFloat32(gotDragCancelLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 4 Live DragCancel = (canceled=%v, local=%+v), want (true, (20,20))", dragCanceled, gotDragCancelLocal)
		}

		// Site 5: ContextMenuPointer
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonSecondary,
			Buttons:   corebridge.PointerButtonsSecondary,
			PointerID: int(MousePointerID),
			PositionX: overhangPt.X,
			PositionY: overhangPt.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonSecondary,
			PointerID: int(MousePointerID),
			PositionX: overhangPt.X,
			PositionY: overhangPt.Y,
		})
		if !approxFloat32(gotCtxLocal.X, 5, 1e-2) || !approxFloat32(gotCtxLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 5 ContextMenuPointer LocalPosition = %+v, want (5, 20)", gotCtxLocal)
		}

		// Site 6: Wheel
		hc.SendWheel(corebridge.WheelInput{
			PositionX: overhangPt.X,
			PositionY: overhangPt.Y,
			DeltaY:    12,
		})
		if !approxFloat32(gotWheelLocal.X, 5, 1e-2) || !approxFloat32(gotWheelLocal.Y, 20, 1e-2) {
			t.Fatalf("Site 6 Wheel LocalPosition = %+v, want (5, 20)", gotWheelLocal)
		}

		// Overlay cutoff: overlay hosted inside 2x-scaled big MUST receive unscaled 1:1 LocalPosition.
		ovPt := Point{X: ovChild.bounds.X + 12, Y: ovChild.bounds.Y + 8}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: ovPt.X,
			PositionY: ovPt.Y,
		})
		if !approxFloat32(gotOvPtrLocal.X, 12, 1e-2) || !approxFloat32(gotOvPtrLocal.Y, 8, 1e-2) {
			t.Fatalf("Overlay inside 2x host got scaled LocalPosition = %+v, want (12, 8)", gotOvPtrLocal)
		}

		if got := unmapRectByEffect(big, 2, 0.3, Rect{}); !got.Empty() {
			t.Fatalf("unmapRectByEffect(Rect{}) = %+v, want empty", got)
		}
	})

	t.Run("degenerate_overflow_and_dual_domain_rejections_and_deep_chain_heap_fallback", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			scale float32
			build func(ref *Ref) Element
			hitPt Point
		}{
			{
				name:  "scale_zero",
				scale: 1,
				build: func(r *Ref) Element {
					return Div().Ref(r).Style(NewStyle().Width(40).Height(40).Background(testRGB(1, 0, 0)).ScaleEffect(0).Build())
				},
				hitPt: Point{X: 20, Y: 20},
			},
			{
				name:  "smallest_nonzero_non_invertible",
				scale: 1,
				build: func(r *Ref) Element {
					return Div().Ref(r).Style(NewStyle().Width(40).Height(40).Background(testRGB(1, 0, 0)).ScaleEffect(math.SmallestNonzeroFloat32).Build())
				},
				hitPt: Point{X: 20, Y: 20},
			},
			{
				name:  "max_float32_bounds_overflow",
				scale: 1,
				build: func(r *Ref) Element {
					return Div().Ref(r).Style(NewStyle().Width(10).Height(10).Background(testRGB(1, 0, 0)).ScaleEffect(math.MaxFloat32).Build())
				},
				hitPt: Point{X: 5, Y: 5},
			},
			{
				name:  "empty_bounds_container_1e38_overflowing_child",
				scale: 1,
				build: func(r *Ref) Element {
					return Div(
						Div().Ref(r).Style(NewStyle().MarginLeft(100).Width(10).Height(10).Background(testRGB(1, 0, 0)).Build()),
					).Style(NewStyle().Width(0).Height(0).ScaleEffect(1e38).Build())
				},
				hitPt: Point{X: 105, Y: 5},
			},
			{
				name:  "dual_domain_parent_rot_1e-20_child_1e-20",
				scale: 1,
				build: func(r *Ref) Element {
					return Div(
						Div().Ref(r).Style(NewStyle().Width(40).Height(40).Background(testRGB(1, 0, 0)).ScaleEffect(1e-20).Build()),
					).Style(NewStyle().Width(40).Height(40).ScaleEffect(1e-20).RotationEffect(0.1).Build())
				},
				hitPt: Point{X: 20, Y: 20},
			},
			{
				name:  "dual_domain_double_rot_1e-20",
				scale: 1,
				build: func(r *Ref) Element {
					return Div(
						Div().Ref(r).Style(NewStyle().Width(40).Height(40).Background(testRGB(1, 0, 0)).ScaleEffect(1e-20).RotationEffect(0.2).Build()),
					).Style(NewStyle().Width(40).Height(40).ScaleEffect(1e-20).RotationEffect(0.1).Build())
				},
				hitPt: Point{X: 20, Y: 20},
			},
			{
				name:  "dual_domain_phys_0.25_scale_1e-38",
				scale: 0.25,
				build: func(r *Ref) Element {
					return Div().Ref(r).Style(NewStyle().Width(40).Height(40).Background(testRGB(1, 0, 0)).ScaleEffect(1e-38).Build())
				},
				hitPt: Point{X: 20, Y: 20},
			},
		}

		for _, tc := range cases {
			c := tc
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				ref := NewRef()
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root:                 c.build(ref),
					Width:                200,
					Height:               200,
					Scale:                c.scale,
					ManualClock:          true,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				hc.Settle()
				assertVerifyClean(t, hc)

				n := resolveNodeByRef(hc, ref)
				if hitID, ok := hc.HitTest(c.hitPt.X, c.hitPt.Y); ok && NodeID(hitID) == n.id {
					t.Fatalf("%s: degenerate node must not be hit-testable at %+v", c.name, c.hitPt)
				}
				if _, ok := windowToNodeLocal(hc.liveTree(), n, c.hitPt); ok {
					t.Fatalf("%s: windowToNodeLocal must return false", c.name)
				}
				sc := hc.pipeline().render.presentedScene()
				assertSceneFinite(t, sc)
				if len(sc.Quads) != 0 {
					t.Fatalf("%s: degenerate node must emit 0 Quads, got %d", c.name, len(sc.Quads))
				}
			})
		}

		// Deep chain boundary: nodeChainStackCap (16) and nodeChainStackCap+1 (17, heap fallback).
		for _, depth := range []int{nodeChainStackCap, nodeChainStackCap + 1} {
			d := depth
			t.Run("chain_depth_"+string(rune('0'+d/10))+string(rune('0'+d%10)), func(t *testing.T) {
				t.Parallel()
				leafRef := NewRef()
				el := Element(Div().Ref(leafRef).Style(NewStyle().Width(40).Height(40).Background(testRGB(0.2, 0.6, 0.2)).Build()))
				for i := 1; i < d; i++ {
					if i == d/2 {
						el = Div(el).Style(NewStyle().ScaleEffect(2).Build())
					} else {
						el = Div(el)
					}
				}
				hc := newAnimManualHeadless(t, el, true)
				hc.Settle()
				assertVerifyClean(t, hc)
				leaf := resolveNodeByRef(hc, leafRef)
				center := Point{X: leaf.bounds.X + 20, Y: leaf.bounds.Y + 20}
				pt := Point{X: center.X + 10, Y: center.Y}
				local, ok := windowToNodeLocal(hc.liveTree(), leaf, pt)
				if !ok || !approxFloat32(local.X, 25, 1e-2) || !approxFloat32(local.Y, 20, 1e-2) {
					t.Fatalf("depth %d: windowToNodeLocal = (%+v, %v), want ((25,20), true)", d, local, ok)
				}
			})
		}
	})
}

// #20: TestEffect25DStaticScaleScrollViewAndUnboundedClip verifies static vs dynamic/cooldown ScaleEffect
// single-layer PushLayer, HiDPI 0-ULP ScrollView under no-ancestor-scale & ancestor ScaleEffect(2),
// overflow child summary without flagClips, ScrollView scroll-cache applyNodeSummaryEffect,
// unmapRectByEffect edge cases, and Private() redaction under 2.5D transform.
func TestEffect25DStaticScaleScrollViewAndUnboundedClip(t *testing.T) {
	t.Parallel()

	t.Run("static_scale_zero_layers_dynamic_cooldown_single_layer_and_private_mask", func(t *testing.T) {
		t.Parallel()
		scaleVal := NewState[float32](1.5)
		rotVal := NewState[float32](0)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div().Ref(boxRef).Private().Style(
				NewStyle().Width(50).Height(50).
					Background(testRGB(0.3, 0.6, 0.9)).
					Opacity(0.8).
					ScaleEffect(scaleVal.Get(cx)).
					RotationEffect(rotVal.Get(cx)).
					Transition(200 * time.Millisecond).Ease(Linear).
					Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		assertRedactedPrivateScene := func(label string, s *scene.Scene, wantScale, wantRot float32) {
			t.Helper()
			if !s.HasRedaction() {
				t.Fatalf("%s: Private() 2.5D scene must report HasRedaction()==true", label)
			}
			red := s.Redacted()
			if red == nil || red == s {
				t.Fatalf("%s: Redacted() must return a distinct redacted scene copy", label)
			}
			assertSceneFinite(t, red)
			if len(red.Layers) != 1 || !approxFloat32(red.Layers[0].Scale, wantScale, 0.06) || !approxFloat32(red.Layers[0].Rotation, wantRot, 1e-4) {
				t.Fatalf("%s: redacted layers = %+v, want 1 layer (scale~%v rot~%v)", label, red.Layers, wantScale, wantRot)
			}
			maskQuads := 0
			for _, q := range red.Quads {
				if q.Fill.A == 1 && !q.Bounds.Empty() {
					maskQuads++
				}
				if approxFloat32(q.Fill.R, 0.3, 1e-3) && approxFloat32(q.Fill.G, 0.6, 1e-3) && approxFloat32(q.Fill.B, 0.9, 1e-3) {
					t.Fatalf("%s: redacted scene leaked private background fill quad: %+v", label, q)
				}
			}
			if maskQuads == 0 {
				t.Fatalf("%s: redacted scene missing materialized opaque private mask quad (quads=%+v)", label, red.Quads)
			}
		}

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Layers) != 1 || sc.Layers[0].Scale != 1 || sc.Layers[0].Rotation != 0 {
			t.Fatalf("settled static scale+opacity layers = %+v, want 1 opacity-only layer", sc.Layers)
		}
		assertRedactedPrivateScene("settled_static_scale", sc, 1, 0)

		// Trigger scale transition -> single combined PushLayer with Scale != 1 and Opacity == 0.8.
		scaleVal.Set(2.0)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || !approxFloat32(sc.Layers[0].Scale, 1.75, 0.06) || !approxFloat32(sc.Layers[0].Opacity, 0.8, 1e-4) {
			t.Fatalf("mid-transition scale+opacity layers = %+v, want 1 combined layer (scale~1.75, op=0.8)", sc.Layers)
		}
		assertRedactedPrivateScene("mid_scale_layer", sc, 1.75, 0)

		// Immediately after settle (t=200ms): 160ms cooldown still active => still 1 combined scale layer.
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || !approxFloat32(sc.Layers[0].Scale, 2.0, 1e-4) {
			t.Fatalf("cooldown layers = %+v, want 1 scale layer (scale=2.0)", sc.Layers)
		}

		// After cooldown expires (t=400ms): reverts to static SetTransform.
		hc.Advance(200 * time.Millisecond)
		assertVerifyClean(t, hc)
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || sc.Layers[0].Scale != 1 {
			t.Fatalf("post-cooldown layers = %+v, want static SetTransform (layer Scale==1)", sc.Layers)
		}

		// Rotation + Opacity also uses a SINGLE combined PushLayer.
		rotVal.Set(0.5)
		hc.Frame()
		hc.Advance(220 * time.Millisecond)
		assertVerifyClean(t, hc)
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || !approxFloat32(sc.Layers[0].Rotation, 0.5, 1e-4) || !approxFloat32(sc.Layers[0].Opacity, 0.8, 1e-4) {
			t.Fatalf("rotation+opacity layers = %+v, want 1 combined layer", sc.Layers)
		}
		assertRedactedPrivateScene("rotation_opacity_layer", sc, 2.0, 0.5)
	})

	t.Run("hidpi_scrollView_zero_ULP_ancestor_scale2_scroll_cache_and_unclipped_overflow", func(t *testing.T) {
		t.Parallel()
		for _, dpi := range []float32{1.25, 1.5, 2.0} {
			s := dpi
			t.Run("dpi", func(t *testing.T) {
				t.Parallel()
				ctrlNoScale := NewScrollController()
				ctrlScaled := NewScrollController()
				childRef := NewRef()
				scaledScrollRef := NewRef()
				overflowParentRef := NewRef()
				overflowChildRef := NewRef()
				var gotChildLocal Point
				gotChildDown := false

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Width:                320,
					Height:               240,
					Scale:                s,
					ManualClock:          true,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
					Root: Column(
						ScrollView(ScrollViewSpec{
							Controller: ctrlNoScale,
							Child:      Div().Style(NewStyle().Width(100).Height(300).Background(testRGB(0.2, 0.3, 0.7)).Build()),
						}).Style(NewStyle().Width(100).Height(50).Build()),
						Div(
							ScrollView(ScrollViewSpec{
								Controller: ctrlScaled,
								Child: Div().Ref(childRef).Style(NewStyle().Width(80).Height(200).Background(testRGB(0.8, 0.3, 0.2)).Build()).
									OnPointer(func(_ *Cx, ev PointerEvent) bool {
										if ev.Phase == PointerDown {
											gotChildDown = true
											gotChildLocal = ev.LocalPosition
										}
										return true
									}),
							}).Ref(scaledScrollRef).Style(NewStyle().Width(80).Height(40).ScaleEffect(1.2).Build()),
						).Style(NewStyle().Width(80).Height(40).ScaleEffect(2).Build()),
						Div(
							Div().Ref(overflowChildRef).Style(NewStyle().Shrink(0).MinWidth(30).MarginLeft(50).Width(30).Height(20).Background(testRGB(0.2, 0.8, 0.2)).Build()),
						).Ref(overflowParentRef).Style(NewStyle().Width(20).Height(20).ScaleEffect(1.5).Build()),
					),
				})
				defer hc.Close()
				hc.Settle()
				assertVerifyClean(t, hc)

				cx := hc.liveTree().baseCx()
				ctrlNoScale.ScrollTo(cx, Point{X: 0, Y: 37}, ScrollOptions{})
				ctrlScaled.ScrollTo(cx, Point{X: 0, Y: 25}, ScrollOptions{})
				hc.Frame()
				assertVerifyClean(t, hc)
				assertSceneFinite(t, hc.pipeline().render.presentedScene())

				ovParent := resolveNodeByRef(hc, overflowParentRef)
				if ovParent.inkBounds.Width < 70 {
					t.Fatalf("unclipped transformed parent inkBounds = %+v, expected overflowing child retained", ovParent.inkBounds)
				}

				scaledSV := resolveNodeByRef(hc, scaledScrollRef)
				childNode := resolveNodeByRef(hc, childRef)
				// Exact analytic forward mapping through ancestor ScaleEffect(2), scaledSV ScaleEffect(1.2),
				// and HiDPI-snapped presentedScrollShift(s): verify both windowToNodeHitPoint and live LocalPosition.
				shift := scaledSV.scrollCold().presentedScrollShift(s)
				wantLocal := Point{X: 50, Y: 50}
				wantHitPt := Point{X: childNode.bounds.X + wantLocal.X, Y: childNode.bounds.Y + wantLocal.Y}
				svSpacePt := wantHitPt.Sub(shift)
				svCenter := effectOriginPoint(scaledSV)
				parentCenter := effectOriginPoint(scaledSV.parentPtr)
				afterSV := Point{X: svCenter.X + 1.2*(svSpacePt.X-svCenter.X), Y: svCenter.Y + 1.2*(svSpacePt.Y-svCenter.Y)}
				winPt := Point{X: parentCenter.X + 2.0*(afterSV.X-parentCenter.X), Y: parentCenter.Y + 2.0*(afterSV.Y-parentCenter.Y)}
				if gotHit, ok := windowToNodeHitPoint(hc.liveTree(), childNode, winPt); !ok ||
					!approxFloat32(gotHit.X, wantHitPt.X, 1e-2) || !approxFloat32(gotHit.Y, wantHitPt.Y, 1e-2) {
					t.Fatalf("dpi=%v windowToNodeHitPoint(%+v) = (%+v, %v), want (%+v, true)", s, winPt, gotHit, ok, wantHitPt)
				}
				hc.SendPointer(corebridge.PointerInput{
					Phase:     corebridge.PointerPhaseDown,
					Type:      corebridge.PointerTypeMouse,
					Primary:   true,
					Button:    corebridge.PointerButtonPrimary,
					Buttons:   corebridge.PointerButtonsPrimary,
					PointerID: int(MousePointerID),
					PositionX: winPt.X,
					PositionY: winPt.Y,
				})
				hc.SendPointer(corebridge.PointerInput{
					Phase:     corebridge.PointerPhaseUp,
					Type:      corebridge.PointerTypeMouse,
					Primary:   true,
					Button:    corebridge.PointerButtonPrimary,
					PointerID: int(MousePointerID),
					PositionX: winPt.X,
					PositionY: winPt.Y,
				})
				if !gotChildDown || !approxFloat32(gotChildLocal.X, wantLocal.X, 1e-2) || !approxFloat32(gotChildLocal.Y, wantLocal.Y, 1e-2) {
					t.Fatalf("dpi=%v live PointerDown LocalPosition = (%+v, down=%v), want (%+v, true)", s, gotChildLocal, gotChildDown, wantLocal)
				}
				if got := unmapRectByEffect(scaledSV, 2, 0, unboundedClipRect); got != unboundedClipRect {
					t.Fatalf("unmapRectByEffect(unboundedClipRect) = %+v, want unbounded", got)
				}
				if got := unmapRectByEffect(scaledSV, 0, 0, Rect{Width: 10, Height: 10}); !got.Empty() {
					t.Fatalf("unmapRectByEffect(scale=0) = %+v, want empty", got)
				}
				if got := unmapRectByEffect(scaledSV, 1e-30, 0, Rect{X: 1e20, Y: 0, Width: 1e20, Height: 10}); got != unboundedClipRect {
					t.Fatalf("unmapRectByEffect(overflow) = %+v, want unbounded fallback", got)
				}
			})
		}
	})
}

// #21: TestEffect25DCanvasCheckOnlyAndOverlayFallbackClip verifies offscreen Canvas transformed
// into viewport is not falsely culled, CanvasCheck-only early exit hits clearAllCanvasCheckDirty/
// clearCanvasCheckDirty, ScaleEffect(0) early-exits, and Overlay ErrorBoundary fallback under
// clipped & unclipped transformed ancestors matches Oracle.
func TestEffect25DCanvasCheckOnlyAndOverlayFallbackClip(t *testing.T) {
	t.Parallel()

	t.Run("offscreen_canvas_scaled_into_viewport_and_checkOnly_early_exit", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		parity := NewComputed(func(rc ReadContext) int { return tick.Get(rc) % 2 })
		canvasDraws := 0
		zeroScaleDraws := 0

		hc := newAnimManualHeadless(t, Column(
			Canvas(func(p *Painter) {
				_ = parity.Get(p)
				canvasDraws++
				p.FillRect(0, 0, 40, 40, testRGB(0.2, 0.7, 0.3))
			}).Style(NewStyle().MarginLeft(295).Width(40).Height(40).ScaleEffect(3).Build()),
			Canvas(func(p *Painter) {
				_ = parity.Get(p)
				zeroScaleDraws++
				p.FillRect(0, 0, 20, 20, testRGB(0.9, 0.1, 0.1))
			}).Style(NewStyle().Width(20).Height(20).ScaleEffect(0).Build()),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		if canvasDraws != 1 {
			t.Fatalf("scaled canvas visible in viewport must draw once, got %d", canvasDraws)
		}
		if zeroScaleDraws != 0 {
			t.Fatalf("ScaleEffect(0) canvas must NOT draw, got %d", zeroScaleDraws)
		}

		paintsBefore := hc.Counters().Paints
		tick.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore || canvasDraws != 1 {
			t.Fatalf("unchanged parity check-only should skip paint: paints %d->%d draws=%d", paintsBefore, hc.Counters().Paints, canvasDraws)
		}

		tick.Set(3)
		hc.Frame()
		assertVerifyClean(t, hc)
		if canvasDraws != 2 {
			t.Fatalf("dirty check-only on scaled canvas must repaint: draws=%d want 2", canvasDraws)
		}
	})

	t.Run("overlay_errorBoundary_fallback_under_transformed_clipped_and_unclipped_ancestors", func(t *testing.T) {
		t.Parallel()
		for _, clip := range []bool{false, true} {
			withClip := clip
			name := "unclipped"
			if withClip {
				name = "clipped"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				failPaint := NewState(false)
				hc := newAnimManualHeadless(t, Overlay(OverlaySpec{
					Content: func(*Cx) Element {
						sb := NewStyle().Width(100).Height(60).ScaleEffect(1.4).RotationEffect(0.2)
						if withClip {
							sb.OverflowHidden()
						}
						return Div(
							ErrorBoundary(
								func(cx *Cx) Element {
									return Canvas(func(p *Painter) {
										if failPaint.Get(p) {
											panic(errors.New("paint fail inside transformed overlay"))
										}
										p.FillRect(0, 0, 40, 20, testRGB(0.3, 0.5, 0.8))
									}).Style(NewStyle().Width(40).Height(20).Build())
								},
								func(_ error, _ func()) Element {
									return Div(Text("fallback")).Style(NewStyle().Width(50).Height(20).Background(testRGB(0.9, 0.2, 0.2)).Build())
								},
							),
						).Style(sb.Build())
					},
				}), true)
				hc.Settle()
				assertVerifyClean(t, hc)

				failPaint.Set(true)
				hc.Settle()
				assertVerifyClean(t, hc)
				assertSceneFinite(t, hc.pipeline().render.presentedScene())
			})
		}
	})
}
