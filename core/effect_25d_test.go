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
		if !sceneRectFinite(q.Bounds) || !isFinite(q.BorderWidth) ||
			!isFinite(q.Radii[0]) || !isFinite(q.Radii[1]) || !isFinite(q.Radii[2]) || !isFinite(q.Radii[3]) {
			t.Fatalf("quad[%d] has non-finite fields: %+v", i, q)
		}
	}
	for i, cm := range sc.ClipMasks {
		if !sceneRectFinite(cm.Rect) ||
			!isFinite(cm.Radii[0]) || !isFinite(cm.Radii[1]) || !isFinite(cm.Radii[2]) || !isFinite(cm.Radii[3]) ||
			!isFinite(cm.Insets[0]) || !isFinite(cm.Insets[1]) || !isFinite(cm.Insets[2]) || !isFinite(cm.Insets[3]) {
			t.Fatalf("clipMask[%d] has non-finite fields: %+v", i, cm)
		}
	}
	for i, sh := range sc.Shadows {
		if !sceneRectFinite(sh.Bounds) || !isFinite(sh.Blur) || !isFinite(sh.Spread) ||
			!isFinite(sh.Radii[0]) || !isFinite(sh.Radii[1]) || !isFinite(sh.Radii[2]) || !isFinite(sh.Radii[3]) {
			t.Fatalf("shadow[%d] has non-finite fields: %+v", i, sh)
		}
	}
	for i, l := range sc.Layers {
		if !isFinite(l.Scale) || !isFinite(l.Rotation) || !isFinite(l.Origin.X) || !isFinite(l.Origin.Y) || !sceneRectFinite(l.Bounds) {
			t.Fatalf("layer[%d] has non-finite fields: %+v", i, l)
		}
	}
	for i, g := range sc.Glyphs {
		if !isFinite(g.X) || !isFinite(g.Y) || !isFinite(g.Key.Size) {
			t.Fatalf("glyph[%d] has non-finite fields: %+v", i, g)
		}
	}
	if xf := sc.Transform(); !isFinite(xf.Scale) || !isFinite(xf.X) || !isFinite(xf.Y) {
		t.Fatalf("scene transform has non-finite fields: %+v", xf)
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

func TestEffect25DScrollbarClippedByAncestorNoPadOverflow(t *testing.T) {
	t.Parallel()
	outerCtrl := NewScrollController()
	innerVRef := NewRef()
	innerHRef := NewRef()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(*Cx) Element {
			return Div(
				Div(
					Column(
						// Right-clipped vertical scrollbar: local [60,100]x[20,60] (center 80,40) ->
						// mapped [40,120]x[0,80], right edge clipped at 100.
						Div(
							Div().Style(NewStyle().Width(40).Height(300).Shrink(0).Build()),
						).Ref(innerVRef).Style(
							NewStyle().MarginLeft(60).MarginTop(20).Width(40).Height(40).Shrink(0).
								OverflowYScroll().
								ScrollbarVisibilityY(ScrollbarVisibilityVisible).
								ScaleEffect(2.0).Build(),
						),
						// Bottom-clipped horizontal scrollbar: local [20,60]x[60,100] (center 40,80) ->
						// mapped [0,80]x[40,120], bottom edge clipped at 100.
						Row(
							Div().Style(NewStyle().Width(300).Height(40).Shrink(0).Build()),
						).Ref(innerHRef).Style(
							NewStyle().MarginLeft(20).Width(40).Height(40).Shrink(0).
								OverflowXScroll().
								ScrollbarVisibilityX(ScrollbarVisibilityVisible).
								ScaleEffect(2.0).Build(),
						),
					).Style(NewStyle().Width(100).Height(400).Build()),
				).ScrollController(outerCtrl).Style(
					NewStyle().Width(100).Height(100).
						OverflowYScroll().
						ScrollbarVisibilityY(ScrollbarVisibilityHidden).Build(),
				),
			).Style(NewStyle().Width(100).Height(100).OverflowHidden().Build())
		}),
		Width:                200,
		Height:               200,
		Scale:                2,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	hc.Settle()
	assertVerifyClean(t, hc)

	innerV := resolveNodeByRef(hc, innerVRef)
	innerH := resolveNodeByRef(hc, innerHRef)
	snap := hc.pipeline().render.presentedScrollbars()
	if len(snap.axes) != 2 {
		t.Fatalf("expected 2 clipped scrollbar axes (V and H), got %d (%+v)", len(snap.axes), snap.axes)
	}
	const eps = 1e-3
	for _, ax := range snap.axes {
		target := innerV
		if ax.nodeID == innerH.id {
			target = innerH
		}
		mapped, ok := mapRectByEffect(target, 2.0, 0, ax.winHitRect)
		if !ok {
			t.Fatalf("mapRectByEffect failed for axis %v rect=%+v", ax.axis, ax.winHitRect)
		}
		right := mapped.X + mapped.Width
		bottom := mapped.Y + mapped.Height
		if right > 100+eps || bottom > 100+eps {
			t.Fatalf("axis %v mapped winHitRect %+v overflows 100x100 clip (right=%v bottom=%v)",
				ax.axis, mapped, right, bottom)
		}
	}

	// Scroll innerH 0.5px outside the 100x100 clip (mapped bottom is 120.0 -> scroll 120.5px at Scale=2):
	// unmapRectByEffectExact (pad=0) yields local clip top 100.25 > 100 -> zero scrollbar geometry emitted.
	hc.Run(func(any) {
		outerCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 120.5, ScrollOptions{})
	})
	hc.Settle()
	assertVerifyClean(t, hc)
	snapAfter := hc.pipeline().render.presentedScrollbars()
	if len(snapAfter.axes) != 0 {
		t.Fatalf("expected zero scrollbar geometry when scrolled 0.5px outside clip, got %+v", snapAfter.axes)
	}
}

func TestEffect25DScrollbarPaintHitDragAndOcclusion(t *testing.T) {
	t.Parallel()

	t.Run("static_scale_and_cooldown_layer_paint_hit_hover_page_drag_and_private", func(t *testing.T) {
		t.Parallel()
		scaleState := NewState(float32(1.5))
		boxRef := NewRef()
		ctrl := NewScrollController()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div(
					Div().Style(NewStyle().Width(100).Height(400).Build()),
				).Ref(boxRef).ScrollController(ctrl).Private().Style(
					NewStyle().MarginLeft(80).MarginTop(40).Width(100).Height(100).
						Border(4, testRGB(0.2, 0.2, 0.2)).Radius(8).
						OverflowYScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).
						ScaleEffect(scaleState.Get(cx)).
						Transition(100 * time.Millisecond).Ease(Linear).Build(),
				),
			).Style(NewStyle().Width(320).Height(200).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		verifyScaleInteraction := func(tag string, expectedScale float32) {
			t.Helper()
			box := resolveNodeByRef(hc, boxRef)
			snap := hc.pipeline().render.presentedScrollbars()
			if len(snap.axes) != 1 || !snap.axes[0].hasXF {
				t.Fatalf("%s: expected 1 transformed scrollbar axis, got %+v", tag, snap.axes)
			}
			ax := snap.axes[0]
			if _, ok := ax.invXF.apply(Point{X: 100, Y: 100}); !ok {
				t.Fatalf("%s: invXF failed to apply", tag)
			}
			// Compute transformed window coordinates of thumb center and below-thumb track point.
			localThumbCenter := Point{
				X: ax.winThumbRect.X + ax.winThumbRect.Width*0.5,
				Y: ax.winThumbRect.Y + ax.winThumbRect.Height*0.5,
			}
			winThumbCenter, ok := mapPointByEffect(box, expectedScale, 0, localThumbCenter)
			if !ok {
				t.Fatalf("%s: mapPointByEffect failed", tag)
			}
			if hit, hitOK := hitTestPresentedScrollbar(snap, winThumbCenter); !hitOK || hit.nodeID != box.id {
				t.Fatalf("%s: hitTestPresentedScrollbar(%+v) = (%+v, %v), want node %d", tag, winThumbCenter, hit, hitOK, box.id)
			}
			// Hover on transformed thumb must resolve scrollbar hover target; untransformed far point must miss.
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID),
				PositionX: winThumbCenter.X, PositionY: winThumbCenter.Y,
			})
			if hc.win.scroll.hover.target.nodeID != box.id || hc.win.scroll.hover.target.axis != scrollbarVertical {
				t.Fatalf("%s: hover target = %+v, want (%d, vertical)", tag, hc.win.scroll.hover.target, box.id)
			}
			hc.Frame()
			assertVerifyClean(t, hc)

			// Click track below thumb to page down.
			localTrackBelow := Point{
				X: ax.winHitRect.X + ax.winHitRect.Width*0.5,
				Y: ax.winHitRect.Y + ax.winHitRect.Height - 4,
			}
			winTrackBelow, _ := mapPointByEffect(box, expectedScale, 0, localTrackBelow)
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
				PositionX: winTrackBelow.X, PositionY: winTrackBelow.Y,
			})
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
				PositionX: winTrackBelow.X, PositionY: winTrackBelow.Y,
			})
			hc.Frame()
			assertVerifyClean(t, hc)
			if ctrl.Offset().Y <= 0 {
				t.Fatalf("%s: expected track page click to scroll down, offset=%+v", tag, ctrl.Offset())
			}

			// Reset scroll to 0, then drag thumb by 30 screen px => 30/expectedScale local px.
			hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{}) })
			hc.Settle()
			assertVerifyClean(t, hc)
			snap = hc.pipeline().render.presentedScrollbars()
			ax = snap.axes[0]
			localThumbCenter = Point{
				X: ax.winThumbRect.X + ax.winThumbRect.Width*0.5,
				Y: ax.winThumbRect.Y + ax.winThumbRect.Height*0.5,
			}
			winThumbCenter, _ = mapPointByEffect(box, expectedScale, 0, localThumbCenter)
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
				PositionX: winThumbCenter.X, PositionY: winThumbCenter.Y,
			})
			if hc.win.scroll.drag.mode != scrollbarDragThumb {
				t.Fatalf("%s: expected scrollbarDragThumb on scaled thumb down, got mode=%v", tag, hc.win.scroll.drag.mode)
			}
			screenDeltaY := float32(30)
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID),
				PositionX: winThumbCenter.X, PositionY: winThumbCenter.Y + screenDeltaY,
			})
			hc.SendPointer(corebridge.PointerInput{
				Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
				Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
				PositionX: winThumbCenter.X, PositionY: winThumbCenter.Y + screenDeltaY,
			})
			hc.Frame()
			assertVerifyClean(t, hc)
			_, liveGeom, okLive := liveScrollbarAxisGeom(hc.liveTree(), box.id, scrollbarVertical, true)
			if !okLive {
				t.Fatalf("%s: liveScrollbarAxisGeom failed", tag)
			}
			sc := box.scrollCold()
			wantOff := clampScrollAxis((screenDeltaY/expectedScale)*(sc.max.Y-sc.min.Y)/liveGeom.trackSpan, sc.min.Y, sc.max.Y)
			if !approxFloat32(ctrl.Offset().Y, wantOff, 1.0) {
				t.Fatalf("%s: scaled drag offset.Y = %v, want ~%v", tag, ctrl.Offset().Y, wantOff)
			}
		}

		verifyScaleInteraction("static_scale_1.5", 1.5)

		// Transition scale 1.5 -> 1.6 and stop inside 160ms PushLayer cooldown window.
		scaleState.Set(1.6)
		hc.Frame()
		hc.Advance(100 * time.Millisecond) // transition settles; scaleCooldownEnd = now+160ms
		hc.Advance(50 * time.Millisecond)  // inside cooldown -> PushLayer(Scale: 1.6)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)
		if !hc.pipeline().paintScaleCooldownEnd(box).After(hc.pipeline().now) {
			t.Fatal("expected box to be inside 160ms scale layer cooldown window")
		}
		verifyScaleInteraction("cooldown_layer_1.6", 1.6)
	})

	t.Run("rotation_90deg_vertical_and_horizontal_drag_maps_orthogonal_screen_motion", func(t *testing.T) {
		t.Parallel()
		boxRef := NewRef()
		ctrl := NewScrollController()
		rot90 := float32(math.Pi / 2)

		hc := newAnimManualHeadless(t, Div(
			Div(
				Div().Style(NewStyle().Width(300).Height(300).MinWidth(300).MinHeight(300).Build()),
			).Ref(boxRef).ScrollController(ctrl).Style(
				NewStyle().MarginLeft(110).MarginTop(60).Width(100).Height(80).
					OverflowScroll().
					ScrollbarVisibilityX(ScrollbarVisibilityVisible).
					ScrollbarVisibilityY(ScrollbarVisibilityVisible).
					RotationEffect(rot90).Build(),
			),
		).Style(NewStyle().Width(320).Height(200).Build()), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		snap := hc.pipeline().render.presentedScrollbars()
		if len(snap.axes) != 2 {
			t.Fatalf("expected 2 axes (vertical + horizontal), got %d", len(snap.axes))
		}
		var vAx, hAx presentedScrollbarAxis
		for _, ax := range snap.axes {
			if ax.axis == scrollbarVertical {
				vAx = ax
			} else {
				hAx = ax
			}
		}

		// Vertical thumb: under +90deg CW rotation, local +Y maps to screen -X.
		vLocalCenter := Point{X: vAx.winThumbRect.X + vAx.winThumbRect.Width*0.5, Y: vAx.winThumbRect.Y + vAx.winThumbRect.Height*0.5}
		vWinCenter, _ := mapPointByEffect(box, 1, rot90, vLocalCenter)
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: vWinCenter.X, PositionY: vWinCenter.Y,
		})
		if hc.win.scroll.drag.mode != scrollbarDragThumb || hc.win.scroll.drag.target.axis != scrollbarVertical {
			t.Fatalf("expected vertical thumb drag under 90deg rotation, got %+v", hc.win.scroll.drag)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID),
			PositionX: vWinCenter.X - 25, PositionY: vWinCenter.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: vWinCenter.X - 25, PositionY: vWinCenter.Y,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if ctrl.Offset().Y <= 20 {
			t.Fatalf("90deg rotated vertical drag along screen -X failed: offset.Y=%v", ctrl.Offset().Y)
		}

		// Horizontal track page + thumb drag: under +90deg CW rotation, local +X maps to screen +Y.
		hLocalTrackRight := Point{X: hAx.winHitRect.X + hAx.winHitRect.Width - 4, Y: hAx.winHitRect.Y + hAx.winHitRect.Height*0.5}
		hWinTrackRight, _ := mapPointByEffect(box, 1, rot90, hLocalTrackRight)
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: hWinTrackRight.X, PositionY: hWinTrackRight.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: hWinTrackRight.X, PositionY: hWinTrackRight.Y,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if ctrl.Offset().X <= 0 {
			t.Fatalf("90deg rotated horizontal track page failed: offset.X=%v", ctrl.Offset().X)
		}

		// Reset X to 0 and drag horizontal thumb along screen +Y.
		hc.Run(func(any) { ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{}) })
		hc.Settle()
		snap = hc.pipeline().render.presentedScrollbars()
		for _, ax := range snap.axes {
			if ax.axis == scrollbarHorizontal {
				hAx = ax
			}
		}
		hLocalCenter := Point{X: hAx.winThumbRect.X + hAx.winThumbRect.Width*0.5, Y: hAx.winThumbRect.Y + hAx.winThumbRect.Height*0.5}
		hWinCenter, _ := mapPointByEffect(box, 1, rot90, hLocalCenter)
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: hWinCenter.X, PositionY: hWinCenter.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID),
			PositionX: hWinCenter.X, PositionY: hWinCenter.Y + 20,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: hWinCenter.X, PositionY: hWinCenter.Y + 20,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if ctrl.Offset().X <= 20 {
			t.Fatalf("90deg rotated horizontal thumb drag along screen +Y failed: offset.X=%v", ctrl.Offset().X)
		}
	})

	t.Run("transformed_occluder_zero_opacity_25d_and_degenerate_scale0", func(t *testing.T) {
		t.Parallel()
		boxRef := NewRef()
		mode := NewState(0) // 0: opaque 2.5D occluder, 1: opacity-0 2.5D occluder w/ clipped scrollable child, 2: opacity-0 ScaleEffect(0)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			var overlayBox Element
			switch mode.Get(cx) {
			case 0:
				overlayBox = Div().Style(
					NewStyle().Absolute().Left(85).Top(10).Width(30).Height(30).
						Background(testRGB(0.8, 0.2, 0.2)).
						ScaleEffect(1.5).RotationEffect(0.25).Build(),
				)
			case 1:
				overlayBox = Div(
					Div(
						Div().Style(NewStyle().Width(40).Height(80).Build()),
					).Style(NewStyle().Width(30).Height(30).OverflowYScroll().Radius(4).Build()),
				).Style(
					NewStyle().Absolute().Left(85).Top(10).Width(30).Height(30).
						Opacity(0).ScaleEffect(1.5).Build(),
				)
			default:
				overlayBox = Div().Style(
					NewStyle().Absolute().Left(85).Top(10).Width(30).Height(30).
						Opacity(0).ScaleEffect(0).Build(),
				)
			}
			return Div(
				Div(
					Div().Style(NewStyle().Width(100).Height(400).Build()),
				).Ref(boxRef).Style(
					NewStyle().Width(100).Height(100).OverflowYScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build(),
				),
				overlayBox,
			).Style(NewStyle().Width(200).Height(150).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Scrollbar vertical track is at x=[90,100], y=[0,100].
		coveredPt := Point{X: 95, Y: 25}
		uncoveredPt := Point{X: 95, Y: 85}

		// Mode 0: opaque transformed occluder covers (95,25) but leaves (95,85) open.
		snap := hc.pipeline().render.presentedScrollbars()
		if _, ok := hitTestPresentedScrollbar(snap, coveredPt); ok {
			t.Fatal("opaque 2.5D occluder must block scrollbar hit at covered point")
		}
		if _, ok := hitTestPresentedScrollbar(snap, uncoveredPt); !ok {
			t.Fatal("scrollbar must remain hittable outside 2.5D occluder")
		}

		// Mode 1: opacity-0 2.5D occluder still blocks (95,25) via recordZeroOpacityOccluders.
		mode.Set(1)
		hc.Frame()
		assertVerifyClean(t, hc)
		snap = hc.pipeline().render.presentedScrollbars()
		if _, ok := hitTestPresentedScrollbar(snap, coveredPt); ok {
			t.Fatal("opacity-0 2.5D occluder must block scrollbar hit at covered point")
		}
		if _, ok := hitTestPresentedScrollbar(snap, uncoveredPt); !ok {
			t.Fatal("scrollbar must remain hittable outside opacity-0 2.5D occluder")
		}

		// Mode 2: opacity-0 ScaleEffect(0) degenerate node must NOT occlude scrollbar.
		mode.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)
		snap = hc.pipeline().render.presentedScrollbars()
		if _, ok := hitTestPresentedScrollbar(snap, coveredPt); !ok {
			t.Fatal("degenerate opacity-0 ScaleEffect(0) node must NOT block scrollbar hit")
		}
	})

	t.Run("nested_scroll_cancelled_scale_overlay_fallback_and_midflight_scale0_cancel", func(t *testing.T) {
		t.Parallel()
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		ovCtrl := NewScrollController()
		innerRef := NewRef()
		ovBoxRef := NewRef()
		innerScale := NewState(float32(0.5)) // 2.0 * 0.5 == 1.0 linear product with non-zero origin offset
		failFallback := NewState(false)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div(
					Div().Style(NewStyle().Width(100).Height(30).Build()),
					Div(
						Div().Style(NewStyle().Width(80).Height(260).Build()),
					).Ref(innerRef).ScrollController(innerCtrl).Style(
						NewStyle().Width(80).Height(70).OverflowYScroll().
							ScrollbarVisibilityY(ScrollbarVisibilityVisible).
							ScaleEffect(innerScale.Get(cx)).Build(),
					),
					Div().Style(NewStyle().Width(100).Height(120).Build()),
					ErrorBoundary(
						func(*Cx) Element {
							return Canvas(func(p *Painter) {
								if failFallback.Get(p) {
									panic(errors.New("scaled fallback paint panic"))
								}
								p.FillRect(0, 0, 10, 10, testRGB(0.2, 0.6, 0.2))
							}).Style(NewStyle().Width(20).Height(20).Build())
						},
						func(_ error, _ func()) Element {
							return Div(Text("fb")).Style(NewStyle().Width(20).Height(20).Build())
						},
					),
				).ScrollController(outerCtrl).Style(
					NewStyle().MarginLeft(40).MarginTop(20).Width(110).Height(90).
						OverflowYScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).
						ScaleEffect(2.0).Build(),
				),
				Overlay(OverlaySpec{
					Content: func(*Cx) Element {
						return Div(
							Div().Style(NewStyle().Width(70).Height(240).Build()),
						).Ref(ovBoxRef).ScrollController(ovCtrl).Style(
							NewStyle().MarginLeft(200).MarginTop(30).Width(70).Height(70).
								OverflowYScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).
								ScaleEffect(1.3).Build(),
						)
					},
				}),
			).Style(NewStyle().Width(320).Height(200).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Scroll outer container so ancestor scroll shift + clip interact with inner 2.5D scrollbar.
		hc.Run(func(any) {
			outerCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 20, ScrollOptions{})
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		// Trigger ErrorBoundary fallback inside scaled ancestor to exercise pushPresentedRectClip under effectDepth > 0.
		failFallback.Set(true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Verify overlay 2.5D scrollbar is recorded with hasXF and draggable.
		ovBox := resolveNodeByRef(hc, ovBoxRef)
		snap := hc.pipeline().render.presentedScrollbars()
		var ovAx presentedScrollbarAxis
		foundOv := false
		for _, ax := range snap.axes {
			if ax.nodeID == ovBox.id && ax.axis == scrollbarVertical {
				ovAx = ax
				foundOv = true
				break
			}
		}
		if !foundOv || !ovAx.hasXF {
			t.Fatalf("expected transformed overlay scrollbar axis, got found=%v ax=%+v", foundOv, ovAx)
		}

		// Start dragging inner 2.5D scrollbar thumb, then degrade inner scale to 0 mid-flight -> PointerMove cancels drag.
		inner := resolveNodeByRef(hc, innerRef)
		var innerAx presentedScrollbarAxis
		foundInner := false
		for _, ax := range snap.axes {
			if ax.nodeID == inner.id && ax.axis == scrollbarVertical {
				innerAx = ax
				foundInner = true
				break
			}
		}
		if !foundInner || !innerAx.hasXF {
			t.Fatalf("expected inner 2.0*0.5 scrollbar axis with hasXF=true, got found=%v ax=%+v", foundInner, innerAx)
		}
		invOfInv, okInv := innerAx.invXF.invert()
		if !okInv {
			t.Fatal("innerAx.invXF must be invertible")
		}
		winPt, okPt := invOfInv.apply(Point{
			X: innerAx.winThumbRect.X + innerAx.winThumbRect.Width*0.5,
			Y: innerAx.winThumbRect.Y + innerAx.winThumbRect.Height*0.5,
		})
		if !okPt {
			t.Fatal("failed to map inner thumb center to window coordinates")
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: winPt.X, PositionY: winPt.Y,
		})
		if hc.win.scroll.drag.mode != scrollbarDragThumb || hc.win.scroll.drag.target.nodeID != inner.id {
			t.Fatalf("expected inner thumb drag active, got %+v", hc.win.scroll.drag)
		}
		// Degrade inner scale to 0 while dragging, commit frame (frame oracle clean),
		// then move pointer so handleScrollbarDragMove cancels the drag cleanly.
		innerScale.Set(0)
		hc.Frame()
		if err := hc.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("mid-flight scale=0 frame oracle failed: %v", err)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID),
			PositionX: winPt.X, PositionY: winPt.Y + 15,
		})
		if hc.win.scroll.drag.active() {
			t.Fatalf("expected mid-flight ScaleEffect(0) to cancel active scrollbar drag, still %+v", hc.win.scroll.drag)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse,
			Primary: true, PointerID: int(MousePointerID), Button: corebridge.PointerButtonPrimary,
			PositionX: winPt.X, PositionY: winPt.Y + 15,
		})
		hc.Settle()
		assertVerifyClean(t, hc)
	})

	t.Run("affine2d_singular_guards_and_oracle_xf_mismatch", func(t *testing.T) {
		t.Parallel()
		// Singular / NaN / Inf guards on scrollbarAffine2D.
		if _, ok := (scrollbarAffine2D{}).invert(); ok {
			t.Fatal("zero affine must fail invert")
		}
		if _, ok := (scrollbarAffine2D{a: math.NaN(), d: 1}).invert(); ok {
			t.Fatal("NaN affine must fail invert")
		}
		if _, ok := identityScrollbarAffine2D().apply(Point{X: float32(math.Inf(1)), Y: 0}); ok {
			t.Fatal("Inf point must fail apply")
		}
		if _, ok := identityScrollbarAffine2D().mapRectAABB(Rect{}); ok {
			t.Fatal("empty rect must fail mapRectAABB")
		}
		if pointInPresentedClip(presentedScrollbarClip{winBounds: Rect{Width: 10, Height: 10}, hasXF: true, invXF: scrollbarAffine2D{a: math.Inf(1), d: 1}}, Point{X: 1, Y: 1}) {
			t.Fatal("non-finite invXF clip must fail closed")
		}

		// pushPresentedClipForNode / pushPresentedRectClip under effectDepth > 0:
		// valid 2.5D records hasXF=true; singular curXF still pushes empty clip to preserve push/pop pairing.
		_, _, pipe := newTestPipeline()
		pipe.scrollbar.recordSnap = true
		pipe.scrollbar.effectDepth = 1
		pipe.scrollbar.curXF = identityScrollbarAffine2D().concatEffect(Point{X: 10, Y: 10}, 2, 0)
		pipe.pushPresentedRectClip(Rect{X: 0, Y: 0, Width: 20, Height: 20})
		if len(pipe.scrollbar.clipStack) != 1 || !pipe.scrollbar.clipStack[0].hasXF {
			t.Fatalf("valid 2.5D pushPresentedRectClip = %+v, want 1 hasXF clip", pipe.scrollbar.clipStack)
		}
		pipe.popPresentedClip()
		pipe.scrollbar.curXF = scrollbarAffine2D{} // singular
		pipe.pushPresentedRectClip(Rect{X: 0, Y: 0, Width: 20, Height: 20})
		pipe.pushPresentedClipForNode(&RenderNode{bounds: Rect{Width: 20, Height: 20}}, [4]float32{}, [4]float32{})
		if len(pipe.scrollbar.clipStack) != 2 || pipe.scrollbar.clipStack[0].hasXF || pipe.scrollbar.clipStack[1].hasXF {
			t.Fatalf("singular 2.5D clips must preserve push/pop pairing with empty fail-closed entries, got %+v", pipe.scrollbar.clipStack)
		}
		if pointInPresentedClip(pipe.scrollbar.clipStack[0], Point{X: 5, Y: 5}) {
			t.Fatal("empty singular clip entry must fail closed")
		}
		pipe.popPresentedClip()
		pipe.popPresentedClip()

		// Verify comparePresentedScrollbars detects hasXF / invXF mismatches across axes, occluders, and clips.
		rbA := newRenderBridge()
		rbB := newRenderBridge()
		idMap := map[NodeID]NodeID{1: 1}
		aSnap := rbA.presentedScrollbars()
		bSnap := rbB.presentedScrollbars()
		aSnap.axes = []presentedScrollbarAxis{{nodeID: 1, hasXF: true, invXF: identityScrollbarAffine2D()}}
		bSnap.axes = []presentedScrollbarAxis{{nodeID: 1, hasXF: false}}
		if err := comparePresentedScrollbars(&rbA, &rbB, idMap); err == nil {
			t.Fatal("expected axis hasXF mismatch")
		}
		bSnap.axes[0] = presentedScrollbarAxis{nodeID: 1, hasXF: true, invXF: scrollbarAffine2D{a: 2, d: 2}}
		if err := comparePresentedScrollbars(&rbA, &rbB, idMap); err == nil {
			t.Fatal("expected axis invXF mismatch")
		}
		bSnap.axes[0] = aSnap.axes[0]
		aSnap.occluders = []presentedScrollbarOccluder{{hasXF: true, invXF: identityScrollbarAffine2D()}}
		bSnap.occluders = []presentedScrollbarOccluder{{hasXF: true, invXF: scrollbarAffine2D{a: 2, d: 2}}}
		if err := comparePresentedScrollbars(&rbA, &rbB, idMap); err == nil {
			t.Fatal("expected occluder invXF mismatch")
		}
		bSnap.occluders[0] = aSnap.occluders[0]
		aSnap.clips = []presentedScrollbarClip{{hasXF: true, invXF: identityScrollbarAffine2D()}}
		bSnap.clips = []presentedScrollbarClip{{hasXF: true, invXF: scrollbarAffine2D{a: 2, d: 2}}}
		if err := comparePresentedScrollbars(&rbA, &rbB, idMap); err == nil {
			t.Fatal("expected clip invXF mismatch")
		}
	})
}

func TestEffect25DNestedLargeScaleOriginOverflowRejectsPaintAndHitTest(t *testing.T) {
	t.Parallel()
	innerRef := NewRef()
	innerHit := false
	innerCanvasDraws := 0

	hc := newAnimManualHeadless(t, Column(
		Div().Style(NewStyle().Width(40).Height(40).Build()),
		Div(
			OnPointer(
				func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						innerHit = true
					}
					return true
				},
				Canvas(func(p *Painter) {
					innerCanvasDraws++
					p.FillRect(0, 0, 40, 40, testRGB(0.9, 0.2, 0.2))
				}).Ref(innerRef).Style(NewStyle().Width(40).Height(40).ScaleEffect(1e18).Build()),
			),
		).Style(NewStyle().MarginLeft(20).Width(40).Height(40).ScaleEffect(1e19).Build()),
	), true)
	hc.Settle()
	assertVerifyClean(t, hc)
	assertSceneFinite(t, hc.pipeline().render.presentedScene())

	inner := resolveNodeByRef(hc, innerRef)
	if innerCanvasDraws != 0 {
		t.Fatalf("nested 1e19*1e18 non-zero origin node must be rejected by Paint, got draws=%d", innerCanvasDraws)
	}
	origin := effectOriginPoint(inner)
	if _, ok := windowToNodeHitPoint(hc.liveTree(), inner, origin); ok {
		t.Fatal("windowToNodeHitPoint must reject nested 1e19*1e18 overflow")
	}
	if hit := hitTestTree(hc.liveTree(), origin); hit == inner {
		t.Fatalf("HitTest must reject nested 1e19*1e18 non-zero origin node synchronously with Paint")
	}
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(PointerButtonPrimary),
		PointerID: int(MousePointerID),
		PositionX: origin.X,
		PositionY: origin.Y,
	})
	if innerHit {
		t.Fatal("pointer dispatch must not hit rejected nested 1e19*1e18 node")
	}
}

func TestEffect25DScrollbarSingularOrOverflowCurXFSkipsThumbAndRecord(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		curXF scrollbarAffine2D
	}{
		{name: "singular_curXF", curXF: scrollbarAffine2D{}},
		{name: "overflow_curXF", curXF: scrollbarAffine2D{a: 1e38, d: 1e38}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svRef := NewRef()
			hc := newAnimManualHeadless(t, Div(
				Div(
					Div().Style(NewStyle().Width(80).Height(300).Build()),
				).Ref(svRef).Style(
					NewStyle().Width(80).Height(80).OverflowYScroll().
						ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build(),
				),
			).Style(NewStyle().Width(100).Height(100).ScaleEffect(1.25).Build()), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			sv := resolveNodeByRef(hc, svRef)
			rs, _ := sv.effectiveResolvedStyle()
			pipe := hc.pipeline()
			sc := &scene.Scene{}
			prevXF := pipe.scrollbar.curXF
			prevRec := pipe.scrollbar.recordSnap
			pipe.scrollbar.commitLog = pipe.scrollbar.commitLog[:0]
			pipe.scrollbar.animLog = pipe.scrollbar.animLog[:0]
			pipe.scrollbar.trackedLog = pipe.scrollbar.trackedLog[:0]
			pipe.scrollbar.curXF = tc.curXF
			pipe.scrollbar.recordSnap = true
			workSnap := pipe.render.workScrollbarSnap()
			workSnap.axes = workSnap.axes[:0]
			pipe.paintNodeScrollbars(sc, sv, rs, LightTheme(), 1, false)
			pipe.scrollbar.curXF = prevXF
			pipe.scrollbar.recordSnap = prevRec

			if len(sc.Quads) != 0 {
				t.Fatalf("%s: expected 0 thumb quads emitted, got %d", tc.name, len(sc.Quads))
			}
			if len(workSnap.axes) != 0 {
				t.Fatalf("%s: expected 0 recorded scrollbar axes, got %d", tc.name, len(workSnap.axes))
			}
			if len(pipe.scrollbar.commitLog) != 0 || len(pipe.scrollbar.animLog) != 0 || len(pipe.scrollbar.trackedLog) != 0 {
				t.Fatalf("%s: non-emittable scrollbar axis must leave commit/anim/tracked logs empty, got (%d,%d,%d)",
					tc.name, len(pipe.scrollbar.commitLog), len(pipe.scrollbar.animLog), len(pipe.scrollbar.trackedLog))
			}
		})
	}
}

func TestEffect25DUnifiedPhysStepperCounterexampleMatrix(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)

	t.Run("1_hidpi_scale2_1e37_origin0", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		svRef := NewRef()
		draws := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				ScrollView(ScrollViewSpec{
					Axis:  ScrollAxisVertical,
					Child: Div().Style(NewStyle().Width(40).Height(120).Build()),
				}).Ref(svRef).Style(NewStyle().Width(40).Height(40).ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build()),
				Div().Style(
					NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).Opacity(0).
						ScaleEffect(1e37).EffectOrigin(0, 0).Build(),
				),
				Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 20, 20, red)
				}).Ref(ref).Style(
					NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).Background(red).
						ScaleEffect(1e37).EffectOrigin(0, 0).Build(),
				),
			),
			Width:                200,
			Height:               200,
			Scale:                2.0,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws != 0 {
			t.Fatalf("HiDPI scale=2 1e37 origin(0,0) must be rejected by Paint: draws=%d", draws)
		}
		n := resolveNodeByRef(hc, ref)
		paintsBefore := hc.Counters().Paints
		hc.liveTree().markDirty(n, subDirtyCanvasCheck)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore || draws != 0 {
			t.Fatalf("check-only pre-scan must reject HiDPI scale=2 1e37 node without repaint: paints %d->%d draws=%d",
				paintsBefore, hc.Counters().Paints, draws)
		}
		pt := Point{X: 5, Y: 5}
		if hit := hitTestTree(hc.liveTree(), pt); hit == n {
			t.Fatal("HitTest must reject HiDPI scale=2 1e37 origin(0,0)")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), n, pt); ok {
			t.Fatal("windowToNodeHitPoint must reject HiDPI scale=2 1e37 origin(0,0)")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), n, pt); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject HiDPI scale=2 1e37 origin(0,0)")
		}
		sv := resolveNodeByRef(hc, svRef)
		for _, ax := range hc.pipeline().render.presentedScrollbars().axes {
			if ax.nodeID != sv.id {
				t.Fatalf("unexpected presented scrollbar axis %+v", ax)
			}
		}
	})

	t.Run("2_overflow_hidden_nested_1e19_1e18_origin0", func(t *testing.T) {
		t.Parallel()
		innerRef := NewRef()
		draws := 0
		hc := newAnimManualHeadless(t, Div(
			Div(
				Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 40, 40, red)
				}).Style(NewStyle().Width(40).Height(40).Build()),
			).Ref(innerRef).Style(
				NewStyle().Width(40).Height(40).OverflowHidden().Radius(6).Background(red).
					ScaleEffect(1e18).EffectOrigin(0, 0).Build(),
			),
		).Style(
			NewStyle().Width(40).Height(40).OverflowHidden().Radius(8).
				ScaleEffect(1e19).EffectOrigin(0, 0).Build(),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws != 0 {
			t.Fatalf("nested OverflowHidden 1e19*1e18 origin(0,0) must reject inner Paint, got draws=%d", draws)
		}
		inner := resolveNodeByRef(hc, innerRef)
		pt := Point{X: 10, Y: 10}
		if hit := hitTestTree(hc.liveTree(), pt); hit == inner {
			t.Fatal("HitTest must reject nested OverflowHidden 1e19*1e18 origin(0,0)")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), inner, pt); ok {
			t.Fatal("windowToNodeHitPoint must reject nested OverflowHidden 1e19*1e18 origin(0,0)")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), inner, pt); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject nested OverflowHidden 1e19*1e18 origin(0,0)")
		}
	})

	t.Run("3a_cumulative_translation_1_18e36_x_1_35", func(t *testing.T) {
		t.Parallel()
		childRef := NewRef()
		draws := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 40, 40, red)
				}).Ref(childRef).Style(
					NewStyle().Width(40).Height(40).Background(red).
						ScaleEffect(1.35).EffectOrigin(212.0/40.0, 212.0/40.0).Build(),
				),
			).Style(
				NewStyle().Width(40).Height(40).
					ScaleEffect(1.18e36).EffectOrigin(220.0/40.0, 220.0/40.0).Build(),
			),
			Width:                300,
			Height:               300,
			Scale:                1.0,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws != 0 {
			t.Fatalf("cumulative translation overflow (1.18e36 * 1.35) must reject child Paint, got draws=%d", draws)
		}
		child := resolveNodeByRef(hc, childRef)
		pt := Point{X: 212, Y: 212}
		if hit := hitTestTree(hc.liveTree(), pt); hit == child {
			t.Fatal("HitTest must reject cumulative translation overflow (1.18e36 * 1.35)")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), child, pt); ok {
			t.Fatal("windowToNodeHitPoint must reject cumulative translation overflow (1.18e36 * 1.35)")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), child, pt); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject cumulative translation overflow (1.18e36 * 1.35)")
		}
	})

	t.Run("3b_redteam_2p100_O_2p28m64_C_0_25", func(t *testing.T) {
		t.Parallel()
		pScale := float32(math.Ldexp(1, 100))
		bigOrigin := float32((1 << 28) - 64)
		childRef := NewRef()
		draws := 0
		hc := newAnimManualHeadless(t, Div(
			Canvas(func(p *Painter) {
				draws++
				p.FillRect(0, 0, 1, 1, red)
			}).Ref(childRef).Style(
				NewStyle().Width(1).Height(1).Background(red).
					ScaleEffect(0.25).EffectOrigin(-bigOrigin, -bigOrigin).Build(),
			),
		).Style(
			NewStyle().Width(1).Height(1).
				ScaleEffect(pScale).EffectOrigin(bigOrigin, bigOrigin).Build(),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws != 0 {
			t.Fatalf("redteam 2^100 * 0.25 opposite-origin translation overflow must reject child Paint, got draws=%d", draws)
		}
		child := resolveNodeByRef(hc, childRef)
		pt := Point{X: 1, Y: 1}
		if hit := hitTestTree(hc.liveTree(), pt); hit == child {
			t.Fatal("HitTest must reject redteam 2^100 * 0.25 overflow")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), child, pt); ok {
			t.Fatal("windowToNodeHitPoint must reject redteam 2^100 * 0.25 overflow")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), child, pt); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject redteam 2^100 * 0.25 overflow")
		}
	})

	for _, tc := range []struct {
		name string
		rot  float32
	}{
		{name: "4a_shrinking_child_1e38_x_0_2_er0", rot: 0},
		{name: "4b_shrinking_child_1e38_x_0_2_er0_1", rot: 0.1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			childRef := NewRef()
			draws := 0
			childSB := NewStyle().MarginLeft(4).MarginTop(4).Width(2).Height(2).
				Background(red).ScaleEffect(0.2)
			if tc.rot != 0 {
				childSB.RotationEffect(tc.rot)
			}
			hc := newAnimManualHeadless(t, Div(
				Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 2, 2, red)
				}).Ref(childRef).Style(childSB.Build()),
			).Style(
				NewStyle().Width(2).Height(2).ScaleEffect(1e38).EffectOrigin(0, 0).Build(),
			), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			sc := hc.pipeline().render.presentedScene()
			assertSceneFinite(t, sc)
			if draws != 0 {
				t.Fatalf("%s: shrinking child must be rejected by Paint, got draws=%d", tc.name, draws)
			}
			child := resolveNodeByRef(hc, childRef)
			pt := Point{X: 5, Y: 5}
			if hit := hitTestTree(hc.liveTree(), pt); hit == child {
				t.Fatalf("%s: HitTest must reject shrinking child", tc.name)
			}
			if _, ok := windowToNodeHitPoint(hc.liveTree(), child, pt); ok {
				t.Fatalf("%s: windowToNodeHitPoint must reject shrinking child", tc.name)
			}
			if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), child, pt); ok {
				t.Fatalf("%s: mapWindowPointToNodeChecked must reject shrinking child", tc.name)
			}
		})
	}

	t.Run("5_magnified_scrollview_1e38_offset_y5", func(t *testing.T) {
		t.Parallel()
		svRef := NewRef()
		childRef := NewRef()
		innerSVRef := NewRef()
		ctrl := NewScrollController()
		occCtrl := NewScrollController()
		draws := 0

		hc := newAnimManualHeadless(t, Div(
			// Visible ScrollView enables presentedScrollbarSnapshot recording so the Opacity(0) ScrollView exercises zero-opacity child scroll rejection.
			ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisVertical,
				Child: Div().Style(NewStyle().Width(40).Height(120).Build()),
			}).Style(NewStyle().Width(40).Height(40).ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: occCtrl,
				Child:      Div().Style(NewStyle().Width(1).Height(2).MarginBottom(10).Build()),
			}).Style(NewStyle().Absolute().Top(0).Left(0).Width(2).Height(2).Opacity(0).ScaleEffect(1e38).EffectOrigin(0, 0).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Div(
					Canvas(func(p *Painter) {
						draws++
						p.FillRect(0, 0, 1, 2, red)
					}).Ref(childRef).Style(NewStyle().Width(1).Height(2).MarginBottom(10).Build()),
					Div(
						Div().Style(NewStyle().Width(1).Height(10).Build()),
					).Ref(innerSVRef).Style(
						NewStyle().Absolute().Inset(0).Width(1).Height(2).OverflowYScroll().
							ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build(),
					),
				).Style(NewStyle().Width(1).Height(2).MarginBottom(10).Build()),
			}).Ref(svRef).Style(
				NewStyle().Absolute().Top(0).Left(0).Width(2).Height(2).ScaleEffect(1e38).EffectOrigin(0, 0).Build(),
			),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)
		assertSceneFinite(t, hc.pipeline().render.presentedScene())
		if draws == 0 {
			t.Fatal("precondition failed: child must draw at offset.Y == 0")
		}

		drawsBeforeScroll := draws
		// Scroll by Y=5 -> 1e38 * (-5) = -Inf in child layer transform!
		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 5, ScrollOptions{})
			occCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 5, ScrollOptions{})
		})
		hc.Settle()
		assertVerifyClean(t, hc)
		assertSceneFinite(t, hc.pipeline().render.presentedScene())
		if draws != drawsBeforeScroll {
			t.Fatalf("magnified ScrollView 1e38 + offset.Y=5 must skip child Paint, draws %d -> %d", drawsBeforeScroll, draws)
		}

		// Trigger canvas check-only pre-scan while scrolled at offset.Y=5 so walkCanvasCheckSubtree exercises stepScroll rejection.
		child := resolveNodeByRef(hc, childRef)
		paintsBefore := hc.Counters().Paints
		hc.liveTree().markDirty(child, subDirtyCanvasCheck)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore || draws != drawsBeforeScroll {
			t.Fatalf("canvas check-only pre-scan must also skip rejected scrolled child, paints %d->%d draws %d -> %d",
				paintsBefore, hc.Counters().Paints, drawsBeforeScroll, draws)
		}

		innerSV := resolveNodeByRef(hc, innerSVRef)
		pt := Point{X: 1, Y: 1}
		if hit := hitTestTree(hc.liveTree(), pt); hit == child || hit == innerSV {
			t.Fatalf("HitTest must reject children of ScrollView 1e38 + offset.Y=5, got %v", hit.id)
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), child, pt); ok {
			t.Fatal("windowToNodeHitPoint must reject child of ScrollView 1e38 + offset.Y=5")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), child, pt); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject child of ScrollView 1e38 + offset.Y=5")
		}
		innerRS, _ := innerSV.effectiveResolvedStyle()
		innerGeoms := computeScrollbarGeometry(innerSV, innerRS, 1, [2]bool{})
		if innerGeoms[scrollbarVertical].ok || innerGeoms[scrollbarHorizontal].ok {
			t.Fatalf("computeScrollbarLocalVisPB25D must reject nested ScrollView under 1e38 + offset.Y=5, got %+v", innerGeoms)
		}
		sv := resolveNodeByRef(hc, svRef)
		for _, ax := range hc.pipeline().render.presentedScrollbars().axes {
			if ax.nodeID == innerSV.id || ax.nodeID == sv.id {
				t.Fatalf("expected rejected scrolled subtree to have no presented scrollbar axis, got %+v", ax)
			}
		}
	})

	t.Run("6_small_scale_rotation_layer_visible_overflow", func(t *testing.T) {
		t.Parallel()
		svRef := NewRef()
		draws := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 80, 300, red)
				}).Style(NewStyle().Width(80).Height(300).Build()),
			}).Ref(svRef).Style(
				NewStyle().Width(80).Height(80).Background(red).
					ScrollbarVisibilityY(ScrollbarVisibilityVisible).
					ScaleEffect(5e-38).RotationEffect(0.1).Build(),
			),
			Width:                300,
			Height:               300,
			Scale:                1.0,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Layers) != 0 || len(sc.Quads) != 0 || draws != 0 {
			t.Fatalf("small-scale rotation Layer.visible overflow must reject before PushLayer/Canvas: layers=%d quads=%d draws=%d",
				len(sc.Layers), len(sc.Quads), draws)
		}
		if axes := hc.pipeline().render.presentedScrollbars().axes; len(axes) != 0 {
			t.Fatalf("small-scale rotation Layer.visible overflow must record 0 ghost scrollbars, got %+v", axes)
		}
		sv := resolveNodeByRef(hc, svRef)
		origin := effectOriginPoint(sv)
		if hit := hitTestTree(hc.liveTree(), origin); hit != nil {
			t.Fatalf("HitTest must reject small-scale rotation Layer.visible overflow, got %v", hit.id)
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), sv, origin); ok {
			t.Fatal("windowToNodeHitPoint must reject small-scale rotation Layer.visible overflow")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), sv, origin); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject small-scale rotation Layer.visible overflow")
		}
		svRS, _ := sv.effectiveResolvedStyle()
		svGeoms := computeScrollbarGeometry(sv, svRS, 1, [2]bool{})
		if svGeoms[scrollbarVertical].ok || svGeoms[scrollbarHorizontal].ok {
			t.Fatalf("computeScrollbarGeometry must reject small-scale rotation Layer.visible overflow, got %+v", svGeoms)
		}
	})

	t.Run("stepper_edge_guards_radius_border_focus_and_layer_visible_span", func(t *testing.T) {
		t.Parallel()
		// Empty viewport clip & layerRootViewport(nil).
		if got := layerRootViewport(nil); !got.Empty() {
			t.Fatalf("layerRootViewport(nil) = %+v, want empty", got)
		}
		if _, ok := sceneLayerVisibleRect(1, 0.1, scene.Point{}, scene.Rect{}); ok {
			t.Fatal("empty clip must fail sceneLayerVisibleRect")
		}
		// Finite corners [-2e38, +2e38] whose span w=x1-x0 overflows float32.
		if _, ok := sceneLayerVisibleRect(8e-37, 0.1, scene.Point{X: 150, Y: 150}, scene.Rect{X: 0, Y: 0, W: 300, H: 300}); ok {
			t.Fatal("overflowing x1-x0 span must fail sceneLayerVisibleRect")
		}

		// nodePhysGeometryFinite: border radius, border width, and focus ring physical expansion overflow on 1x1 bounds.
		phys := newPhysEffectState(Rect{Width: 100, Height: 100}, 1)
		bigXF := scene.Transform{Scale: 1e38}
		radNode := &RenderNode{bounds: Rect{Width: 1, Height: 1}, declaredStyle: NewStyle().Radius(8).Build()}
		if nodePhysGeometryFinite(radNode, bigXF) {
			t.Fatal("expected radius physical overflow rejection")
		}
		borderNode := &RenderNode{bounds: Rect{Width: 1, Height: 1}, declaredStyle: NewStyle().BorderWidth(8).Build()}
		if nodePhysGeometryFinite(borderNode, bigXF) {
			t.Fatal("expected border width physical overflow rejection")
		}
		focusNode := &RenderNode{bounds: Rect{Width: 1, Height: 1}, flags: flagHasFocus}
		if nodePhysGeometryFinite(focusNode, bigXF) {
			t.Fatal("expected focus ring physical bounds overflow rejection")
		}
		okNode := &RenderNode{bounds: Rect{Width: 1, Height: 1}}
		if !nodePhysGeometryFinite(okNode, bigXF) {
			t.Fatal("expected plain 1x1 node at scale 1e38 to remain finite")
		}
		if _, _, ok := phys.stepNode(&RenderNode{kind: kindFunc}, false); !ok {
			t.Fatal("transparent host must pass stepNode unchanged")
		}
		if _, ok := (scrollbarAffine2D{a: 1e-150, d: 1e-150, tx: 1e200}).invert(); ok {
			t.Fatal("expected float64 scrollbarAffine2D.invert to reject tx overflow")
		}

		// mapWindowPointToNodeChecked on a child inside a valid scrolled ScrollView applies presentedScrollShift.
		childRef := NewRef()
		ctrl := NewScrollController()
		hc := newAnimManualHeadless(t, Div(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child:      Div().Ref(childRef).Style(NewStyle().Width(60).Height(200).Build()),
			}).Style(NewStyle().Width(60).Height(60).Build()),
		), true)
		hc.Settle()
		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 20, ScrollOptions{})
		})
		hc.Settle()
		if mapped, ok := mapWindowPointToNodeChecked(hc.liveTree(), resolveNodeByRef(hc, childRef), Point{X: 10, Y: 10}); !ok || !approxFloat32(mapped.Y, 30, 0.5) {
			t.Fatalf("mapWindowPointToNodeChecked scrolled child = (%+v, %v), want Y~=30", mapped, ok)
		}
	})
}

func TestEffect25DScale1eMinus37ScrollViewEndToEnd(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.2, 0.4, 0.8)
	green := testRGB(0.2, 0.7, 0.3)

	t.Run("default_center_origin_float64_invxf", func(t *testing.T) {
		t.Parallel()
		svRef := NewRef()
		occRef := NewRef()
		showOcc := NewState(false)
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			children := []Element{
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical,
					Child: Div().Style(
						NewStyle().Width(80).Height(300).Background(blue).Build(),
					),
				}).Ref(svRef).Style(
					NewStyle().Width(80).Height(80).Background(blue).
						ScrollbarVisibilityY(ScrollbarVisibilityVisible).
						ScaleEffect(1e-37).Build(),
				),
			}
			if showOcc.Get(cx) {
				children = append(children,
					Div().Ref(occRef).Style(
						NewStyle().Absolute().Inset(0).Width(80).Height(80).Background(green).
							ScaleEffect(1e-37).Build(),
					),
				)
			}
			return Div(Div(children...).Style(NewStyle().Width(80).Height(80).Build()))
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)
		assertSceneFinite(t, hc.pipeline().render.presentedScene())

		sv := resolveNodeByRef(hc, svRef)
		snap := hc.pipeline().render.presentedScrollbars()
		if len(snap.axes) != 1 || snap.axes[0].nodeID != sv.id || !snap.axes[0].hasXF || !snap.axes[0].invXF.isFinite() {
			t.Fatalf("float64 scrollbarAffine2D must preserve presentedScrollbarAxis for ScaleEffect(1e-37), got %+v", snap.axes)
		}
		if math.Abs(snap.axes[0].invXF.tx) <= math.MaxFloat32 {
			t.Fatalf("expected float64 invXF.tx to exceed float32 range (-o/s = -4e38), got %v", snap.axes[0].invXF.tx)
		}
		if len(snap.clips) == 0 || !snap.clips[0].hasXF || !snap.clips[0].invXF.isFinite() {
			t.Fatalf("expected finite hasXF presented clip for ScaleEffect(1e-37), got %+v", snap.clips)
		}

		// Hover at fixed origin (center, outside right-edge track) must stay clean without panic or spurious hover.
		origin := effectOriginPoint(sv)
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: origin.X,
			PositionY: origin.Y,
		})
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("expected no spurious scrollbar hover at center origin %+v, got %+v", origin, hc.win.scroll.hover.target)
		}

		// Enable occluder covering the same origin: occluder must record finite float64 invXF and keep hover suppressed.
		paintedSV := false
		hc.liveTree().beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.id == sv.id {
				paintedSV = true
			}
		}
		showOcc.Set(true)
		hc.Settle()
		assertVerifyClean(t, hc)
		if !paintedSV {
			t.Fatal("expected Paint to enter valid ScaleEffect(1e-37) ScrollView")
		}
		snap = hc.pipeline().render.presentedScrollbars()
		if len(snap.occluders) == 0 || !snap.occluders[0].hasXF || !snap.occluders[0].invXF.isFinite() {
			t.Fatalf("expected finite hasXF presented occluder for ScaleEffect(1e-37), got %+v", snap.occluders)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: origin.X,
			PositionY: origin.Y,
		})
		if hc.win.scroll.hover.target.nodeID.Valid() {
			t.Fatalf("expected no spurious scrollbar hover under occluder at %+v, got %+v", origin, hc.win.scroll.hover.target)
		}
		assertVerifyClean(t, hc)
	})

	t.Run("origin0_emits_quads", func(t *testing.T) {
		t.Parallel()
		svRef := NewRef()
		hc := newAnimManualHeadless(t, Div(
			Div(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical,
					Child: Div().Style(
						NewStyle().Width(80).Height(300).Background(blue).Build(),
					),
				}).Ref(svRef).Style(
					NewStyle().Width(80).Height(80).Background(blue).
						ScrollbarVisibilityY(ScrollbarVisibilityVisible).
						ScaleEffect(1e-37).EffectOrigin(0, 0).Build(),
				),
				Div().Style(
					NewStyle().Absolute().Inset(0).Width(80).Height(80).Background(green).
						ScaleEffect(1e-37).EffectOrigin(0, 0).Build(),
				),
			).Style(NewStyle().Width(80).Height(80).Build()),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Quads) < 2 {
			t.Fatalf("expected Paint to emit quads for ScaleEffect(1e-37) origin(0,0), got %d", len(sc.Quads))
		}
		sv := resolveNodeByRef(hc, svRef)
		snap := hc.pipeline().render.presentedScrollbars()
		if len(snap.axes) != 1 || snap.axes[0].nodeID != sv.id || !snap.axes[0].hasXF || !snap.axes[0].invXF.isFinite() {
			t.Fatalf("expected presentedScrollbarAxis for ScaleEffect(1e-37) origin(0,0), got %+v", snap.axes)
		}
		if len(snap.occluders) == 0 || !snap.occluders[0].hasXF || !snap.occluders[0].invXF.isFinite() {
			t.Fatalf("expected presented occluder for ScaleEffect(1e-37) origin(0,0), got %+v", snap.occluders)
		}
	})
}

func TestEffect25DLayerPromotionSSOTAndCompositedSpanGuard(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	green := testRGB(0.1, 0.8, 0.2)
	blue := testRGB(0.1, 0.2, 0.9)

	t.Run("scale_1_to_1e37_cooldown_zero_flicker_and_ssot_agreement", func(t *testing.T) {
		t.Parallel()
		tiny := NewState(false)
		svRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			scVal := float32(1)
			if tiny.Get(cx) {
				scVal = 1e-37
			}
			return Div(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical,
					Child: Div().Style(
						NewStyle().Width(80).Height(300).Background(green).Build(),
					),
				}).Ref(svRef).Style(
					NewStyle().Width(80).Height(80).Background(blue).
						ScrollbarVisibilityY(ScrollbarVisibilityVisible).
						ScaleEffect(scVal).EffectOrigin(0, 0).
						Transition(100 * time.Millisecond).Ease(Linear).Build(),
				),
			).Style(NewStyle().Width(120).Height(120).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		checkAgreement := func(phase string, expectCooldown bool) {
			t.Helper()
			sc := hc.pipeline().render.presentedScene()
			assertSceneFinite(t, sc)
			if len(sc.Quads) < 2 {
				t.Fatalf("%s: expected non-empty painted quads (zero flicker), got %d", phase, len(sc.Quads))
			}
			sv := resolveNodeByRef(hc, svRef)
			if got := nodeHasPresentedScaleLayer(sv); got != expectCooldown {
				t.Fatalf("%s: nodeHasPresentedScaleLayer=%v want %v", phase, got, expectCooldown)
			}
			pt := Point{X: sv.bounds.X, Y: sv.bounds.Y}
			if _, hitOK := hc.win.hitTest(pt); !hitOK {
				t.Fatalf("%s: expected hitTest hit at origin %+v", phase, pt)
			}
			if _, ok := windowToNodeHitPoint(hc.liveTree(), sv, pt); !ok {
				t.Fatalf("%s: expected windowToNodeHitPoint ok at origin %+v", phase, pt)
			}
			snap := hc.pipeline().render.presentedScrollbars()
			if len(snap.axes) != 1 || snap.axes[0].nodeID != sv.id || !snap.axes[0].invXF.isFinite() {
				t.Fatalf("%s: expected presented scrollbar axis for sv, got %+v", phase, snap.axes)
			}
		}

		checkAgreement("before_transition", false)
		tiny.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)
		checkAgreement("mid_transition", true)

		// Settle at 100ms: scale is now 1e-37 while 160ms scale-layer cooldown is active!
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)
		checkAgreement("cooldown_start", true)

		// Mid-cooldown (80ms into 160ms): still active cooldown, still zero flicker.
		hc.Advance(80 * time.Millisecond)
		assertVerifyClean(t, hc)
		checkAgreement("cooldown_mid", true)

		// After cooldown expires: scaleCooldownEnd clears, still identical Paint/HitTest/Unmap/Scrollbar.
		hc.Advance(120 * time.Millisecond)
		assertVerifyClean(t, hc)
		checkAgreement("after_cooldown", false)

		// Also verify wantScaleLayer fallback when Layer.composited overflows (Scale 2e38 on 1x1 at origin 0).
		bigNode := &RenderNode{
			kind:          kindDiv,
			bounds:        Rect{X: 0, Y: 0, Width: 1, Height: 1},
			declaredStyle: NewStyle().ScaleEffect(2e38).EffectOrigin(0, 0).Build(),
		}
		phys := newPhysEffectState(Rect{Width: 100, Height: 100}, 1)
		nextPhys, usedLayer, ok := phys.stepNode(bigNode, true)
		if !ok || usedLayer || nextPhys.xf.Scale != 2e38 {
			t.Fatalf("Scale(2e38) wantScaleLayer must fall back to static SetTransform: usedLayer=%v ok=%v xf=%+v",
				usedLayer, ok, nextPhys.xf)
		}
	})

	t.Run("parent_scale_cooldown_with_child_extreme_static_scale_and_scroll", func(t *testing.T) {
		t.Parallel()
		shrink := NewState(false)
		parentRef := NewRef()
		overflowChildRef := NewRef()
		borderOverflowRef := NewRef()
		scrollChildRef := NewRef()
		ctrl := NewScrollController()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			pScale := float32(1)
			if shrink.Get(cx) {
				pScale = 0.05
			}
			return Div(
				Div(
					Text("X").Style(NewStyle().FontSize(12).TextColor(red).Build()),
				).Ref(overflowChildRef).Style(
					NewStyle().Absolute().Left(50).Top(50).Width(1).Height(1).Background(red).
						ScaleEffect(1e37).EffectOrigin(0, 0).Build(),
				),
				Div().Ref(borderOverflowRef).Style(
					NewStyle().Absolute().Left(0).Top(0).Width(1).Height(1).Background(green).
						Border(4, red).Radius(4).
						ScaleEffect(1e38).EffectOrigin(0, 0).Build(),
				),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					Child: Div(
						Div().Style(
							NewStyle().Width(1).Height(1).Background(blue).
								ScaleEffect(1e37).EffectOrigin(0, 0).Build(),
						),
					).Style(NewStyle().Width(80).Height(200).Build()),
				}).Ref(scrollChildRef).Style(
					NewStyle().Absolute().Left(0).Top(20).Width(80).Height(60).Background(green).
						ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build(),
				),
			).Ref(parentRef).Style(
				NewStyle().Width(120).Height(120).Background(blue).
					ScaleEffect(pScale).EffectOrigin(0, 0).
					Transition(100 * time.Millisecond).Ease(Linear).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 20, ScrollOptions{})
		})
		shrink.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		parent := resolveNodeByRef(hc, parentRef)
		if !nodeHasPresentedScaleLayer(parent) {
			t.Fatal("expected parent to hold active presented scale layer during 160ms cooldown")
		}
		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)

		overflowChild := resolveNodeByRef(hc, overflowChildRef)
		if _, ok := windowToNodeHitPoint(hc.liveTree(), overflowChild, Point{X: 2.5, Y: 2.5}); ok {
			t.Fatal("expected Scale(1e37) at (50,50) under Scale(0.05) cooldown layer to fail closed in Unmap")
		}
		if hitID, _ := hc.win.hitTest(Point{X: 2.5, Y: 2.5}); hitID == overflowChild.id {
			t.Fatal("expected Scale(1e37) at (50,50) under Scale(0.05) cooldown layer to fail closed in HitTest")
		}
		borderChild := resolveNodeByRef(hc, borderOverflowRef)
		if _, ok := windowToNodeHitPoint(hc.liveTree(), borderChild, Point{X: 0, Y: 0}); ok {
			t.Fatal("expected Border(4) Scale(1e38) child under cooldown layer to fail closed in Unmap")
		}

		// Defensive check for paint_phase.go stepSceneScrollTransform !ok guard in paintNodeChildrenTx.
		svNode := resolveNodeByRef(hc, scrollChildRef)
		hc.liveTree().beforePaintNode = func(s *scene.Scene, n *RenderNode) {
			if n == svNode {
				s.SetTransform(scene.Transform{Scale: 1e38, X: 0, Y: 0})
			}
		}
		hc.liveTree().markDirty(svNode, dirtyPaint)
		hc.pipeline().verifyOnly = true
		hc.Frame()
		hc.liveTree().beforePaintNode = nil
		hc.pipeline().verifyOnly = false
		hc.liveTree().markDirty(svNode, dirtyPaint)
		hc.Frame()
		assertVerifyClean(t, hc)
	})

	t.Run("opacity_parent_with_rotated_extreme_scale_child_no_collapse", func(t *testing.T) {
		t.Parallel()
		parentRef := NewRef()
		sibRef := NewRef()
		spanChildRef := NewRef()
		cornerChildRef := NewRef()

		hc := newAnimManualHeadless(t, Div(
			Div().Ref(sibRef).Style(
				NewStyle().Width(40).Height(40).Background(green).Build(),
			),
			Div().Ref(spanChildRef).Style(
				NewStyle().Absolute().Left(0).Top(0).Width(1).Height(1).Background(red).
					ScaleEffect(1e38).RotationEffect(math.Pi/4).Build(),
			),
			Div().Ref(cornerChildRef).Style(
				NewStyle().Absolute().Left(0).Top(0).Width(1).Height(1).Background(red).
					ScaleEffect(2e38).RotationEffect(math.Pi/4).Build(),
			),
		).Ref(parentRef).Style(
			NewStyle().Width(100).Height(100).Opacity(0.5).Background(blue).Build(),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Layers) == 0 {
			t.Fatal("expected parent Opacity(0.5) layer to remain painted (not collapsed)")
		}
		for i, l := range sc.Layers {
			if l.Bounds.Empty() {
				t.Fatalf("layer[%d] collapsed to empty bounds: %+v", i, l)
			}
		}
		if len(sc.Quads) < 2 {
			t.Fatalf("expected parent + green sibling quads painted, got %d", len(sc.Quads))
		}
		sib := resolveNodeByRef(hc, sibRef)
		if hitID, _ := hc.win.hitTest(Point{X: 20, Y: 20}); hitID != sib.id {
			t.Fatalf("expected sibling hit at (20,20), got %v want %v", hitID, sib.id)
		}
		for name, ref := range map[string]*Ref{"span_overflow": spanChildRef, "corner_overflow": cornerChildRef} {
			ch := resolveNodeByRef(hc, ref)
			if _, ok := windowToNodeHitPoint(hc.liveTree(), ch, Point{X: 0.5, Y: 0.5}); ok {
				t.Fatalf("%s: expected windowToNodeHitPoint fail-closed", name)
			}
			if hitID, _ := hc.win.hitTest(Point{X: 0.5, Y: 0.5}); hitID == ch.id {
				t.Fatalf("%s: expected HitTest fail-closed", name)
			}
		}
		badPhys := physEffectState{
			xf:       scene.Transform{Scale: 1e38, X: 1e38, Y: 0},
			physClip: scene.Rect{W: 100, H: 100},
		}
		if _, ok := badPhys.tryStepEffectLayer(2, math.Pi/4, Point{X: 10, Y: 0}); ok {
			t.Fatal("expected tryStepEffectLayer to reject non-finite layerOrigin")
		}
	})

	t.Run("positive_scrollbar_hover_and_drag_under_25d_float64_invxf", func(t *testing.T) {
		t.Parallel()
		svRef := NewRef()
		ctrl := NewScrollController()
		const tinyScale = float32(1e-20)

		hc := newAnimManualHeadless(t, Div(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Div().Style(
					NewStyle().Width(80).Height(300).Background(green).Build(),
				),
			}).Ref(svRef).Style(
				NewStyle().Width(80).Height(80).Background(blue).
					ScrollbarVisibilityY(ScrollbarVisibilityVisible).
					ScaleEffect(tinyScale).EffectOrigin(0, 0).Build(),
			),
		).Style(NewStyle().Width(100).Height(100).Build()), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sv := resolveNodeByRef(hc, svRef)
		snap := hc.pipeline().render.presentedScrollbars()
		if len(snap.axes) != 1 || snap.axes[0].nodeID != sv.id || !snap.axes[0].hasXF || !snap.axes[0].invXF.isFinite() {
			t.Fatalf("expected presented 2.5D scrollbar axis, got %+v", snap.axes)
		}
		thumb := snap.axes[0].winThumbRect
		localStart := Point{X: thumb.X + thumb.Width/2, Y: thumb.Y + thumb.Height/2}
		localEnd := Point{X: localStart.X, Y: localStart.Y + 35}
		winStart := Point{X: localStart.X * tinyScale, Y: localStart.Y * tinyScale}
		winEnd := Point{X: localEnd.X * tinyScale, Y: localEnd.Y * tinyScale}

		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: winStart.X,
			PositionY: winStart.Y,
		})
		if hc.win.scroll.hover.target.nodeID != sv.id || hc.win.scroll.hover.target.axis != scrollbarVertical {
			t.Fatalf("expected positive scrollbar hover under float64 invXF, got %+v", hc.win.scroll.hover.target)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			Buttons:   uint8(PointerButtonsPrimary),
			PointerID: int(MousePointerID),
			PositionX: winStart.X,
			PositionY: winStart.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Buttons:   uint8(PointerButtonsPrimary),
			PointerID: int(MousePointerID),
			PositionX: winEnd.X,
			PositionY: winEnd.Y,
		})
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: winEnd.X,
			PositionY: winEnd.Y,
		})
		hc.Settle()
		assertVerifyClean(t, hc)
		if ctrl.Info().Offset.Y <= 0 {
			t.Fatalf("expected positive scrollbar thumb drag under float64 invXF to scroll down, got offset=%+v", ctrl.Info().Offset)
		}
	})
}
