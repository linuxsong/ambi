package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func sceneRectFinite(r scene.Rect) bool {
	return isFinite(r.X) && isFinite(r.Y) && isFinite(r.W) && isFinite(r.H) &&
		isFinite(r.X+r.W) && isFinite(r.Y+r.H)
}

func validSceneRadius(r float32) bool {
	return isFinite(r) || math.IsInf(float64(r), 1)
}

func assertSceneFinite(t *testing.T, sc *scene.Scene) {
	t.Helper()
	if sc == nil {
		return
	}
	for i, q := range sc.Quads {
		if !sceneRectFinite(q.Bounds) || !isFinite(q.BorderWidth) ||
			!validSceneRadius(q.Radii[0]) || !validSceneRadius(q.Radii[1]) || !validSceneRadius(q.Radii[2]) || !validSceneRadius(q.Radii[3]) {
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

// #20: TestEffect25DStaticScaleScrollViewAndUnboundedClip verifies static vs moving ScaleEffect
// single-layer PushLayer, HiDPI 0-ULP ScrollView under no-ancestor-scale & ancestor ScaleEffect(2),
// overflow child summary without flagClips, ScrollView scroll-cache applyNodeSummaryEffect,
// unmapRectByEffect edge cases, and Private() redaction under 2.5D transform.
func TestEffect25DStaticScaleScrollViewAndUnboundedClip(t *testing.T) {
	t.Parallel()

	t.Run("static_scale_zero_layers_moving_single_layer_and_private_mask", func(t *testing.T) {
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

		// Immediately on settle (t=201ms, past float32(0.2s)=200,000,002ns): no 160ms cooldown; reverts directly to static SetTransform.
		hc.Advance(101 * time.Millisecond)
		assertVerifyClean(t, hc)
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || sc.Layers[0].Scale != 1 {
			t.Fatalf("settled layers = %+v, want static SetTransform (layer Scale==1)", sc.Layers)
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
				if got := unmapRectByEffect(scaledSV, 0.99e-5, 0, Rect{Width: 10, Height: 10}); !got.Empty() {
					t.Fatalf("unmapRectByEffect(scale=0.99e-5) = %+v, want empty", got)
				}
				if got := unmapRectByEffect(scaledSV, 1e-5, 0, Rect{X: 1e35, Y: 0, Width: 1e35, Height: 10}); got != unboundedClipRect {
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

		hc := newTestCore(t, Column(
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
		), withSize(320, 200), withVerifyIncremental(true))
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
				hc := newTestCore(t, Overlay(OverlaySpec{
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
				}), withSize(320, 200), withVerifyIncremental(true))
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

	t.Run("static_scale_and_moving_layer_paint_hit_hover_page_drag_and_private", func(t *testing.T) {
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

		// Transition scale 1.5 -> 1.7 and interact while actively moving inside PushLayer(Scale: 1.6).
		scaleState.Set(1.7)
		hc.Frame()
		hc.Advance(50 * time.Millisecond) // mid-transition -> PushLayer(Scale: 1.6)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)
		if !nodeHasLiveMovingScale(box) {
			t.Fatal("expected box to hold active moving scale layer mid-transition")
		}
		verifyScaleInteraction("moving_layer_1.6", 1.6)

		// Settle transition: moving scale layer demotes immediately without cooldown.
		hc.Advance(60 * time.Millisecond)
		assertVerifyClean(t, hc)
		if nodeHasLiveMovingScale(box) {
			t.Fatal("expected moving scale layer cleared immediately upon settle")
		}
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

		hc := newTestCore(t, Func(func(cx *Cx) Element {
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
					NewStyle().MarginLeft(40).MarginTop(55).Width(110).Height(90).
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
		}), withSize(320, 200), withVerifyIncremental(true))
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

// #22: TestEffect25DSafeDomainBoundariesAnd6WayFailClosed verifies D4667 [1e-5, 1e5]
// boundaries pass across Paint/HitTest/Unmap, while out-of-domain single/cumulative
// scales, huge viewports, and 2.5D scroll translation > 1e15 synchronously fail closed
// across all 6 consumers (Paint, CanvasCheck, HitTest, Unmap, Scrollbar, Editable).
func TestEffect25DSafeDomainBoundariesAnd6WayFailClosed(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)

	t.Run("inclusive_boundaries_1e-5_and_1e5_paint_hit_unmap", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			scale  float32
			origin bool
		}{
			{name: "min_1e-5_origin0", scale: 1e-5, origin: true},
			{name: "min_1e-5_center", scale: 1e-5, origin: false},
			{name: "max_1e5_origin0", scale: 1e5, origin: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ref := NewRef()
				draws := 0
				sb := NewStyle().Width(40).Height(40).Background(red).ScaleEffect(tc.scale)
				if tc.origin {
					sb.EffectOrigin(0, 0)
				}
				hc := newTestCore(t, Canvas(func(p *Painter) {
					draws++
					p.FillRect(0, 0, 40, 40, red)
				}).Ref(ref).Style(sb.Build()), withSize(320, 200), withVerifyIncremental(true))
				hc.Settle()
				assertVerifyClean(t, hc)

				sc := hc.pipeline().render.presentedScene()
				assertSceneFinite(t, sc)
				if draws == 0 || len(sc.Quads) == 0 {
					t.Fatalf("%s: expected in-domain boundary node to paint, draws=%d quads=%d", tc.name, draws, len(sc.Quads))
				}
				n := resolveNodeByRef(hc, ref)
				pt := effectOriginPoint(n)
				if hit := hitTestTree(hc.liveTree(), pt); hit != n {
					t.Fatalf("%s: expected HitTest at fixed origin %+v to hit node, got %v", tc.name, pt, hit)
				}
				if got, ok := windowToNodeHitPoint(hc.liveTree(), n, pt); !ok || !approxFloat32(got.X, pt.X, 1e-2) || !approxFloat32(got.Y, pt.Y, 1e-2) {
					t.Fatalf("%s: windowToNodeHitPoint(%+v) = (%+v, %v)", tc.name, pt, got, ok)
				}
			})
		}
	})

	t.Run("out_of_domain_and_cumulative_6way_fail_closed", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			dpi      float32
			viewport Size
			outerS   float32
			innerS   float32
		}{
			{name: "below_min_0.99e-5", dpi: 1, viewport: Size{Width: 200, Height: 200}, outerS: 0.99e-5, innerS: 1},
			{name: "above_max_1.01e5", dpi: 1, viewport: Size{Width: 200, Height: 200}, outerS: 1.01e5, innerS: 1},
			{name: "cumulative_high_1e3_x_1e3", dpi: 1, viewport: Size{Width: 200, Height: 200}, outerS: 1e3, innerS: 1e3},
			{name: "cumulative_low_1e-3_x_1e-3", dpi: 1, viewport: Size{Width: 200, Height: 200}, outerS: 1e-3, innerS: 1e-3},
			{name: "hidpi_2_x_1e5_exceeds_accPhys", dpi: 2, viewport: Size{Width: 200, Height: 200}, outerS: 1e5, innerS: 1},
			{name: "huge_viewport_1e20_rejects_25d_and_clamps_physW", dpi: 1, viewport: Size{Width: 1e20, Height: 100}, outerS: 2, innerS: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cvsRef := NewRef()
				svRef := NewRef()
				edRef := NewRef()
				draws := 0
				edState := NewTextFieldState("line1\nline2\nline3")

				innerSB := NewStyle().Width(60).Height(60).EffectOrigin(0, 0)
				if tc.innerS != 1 {
					innerSB.ScaleEffect(tc.innerS)
				}
				root := Div(
					Div(
						Canvas(func(p *Painter) {
							draws++
							p.FillRect(0, 0, 20, 20, red)
						}).Ref(cvsRef).Style(NewStyle().Width(20).Height(20).Background(red).Build()),
						ScrollView(ScrollViewSpec{
							Axis:  ScrollAxisVertical,
							Child: Div().Style(NewStyle().Width(40).Height(120).Build()),
						}).Ref(svRef).Style(NewStyle().Width(40).Height(20).ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build()),
						EditableText(EditableTextSpec{
							State:      edState,
							LineLimits: MultiLine(2, 2),
						}).Ref(edRef).Style(NewStyle().Width(40).Height(20).Build()),
					).Style(innerSB.Build()),
				).Style(NewStyle().Width(60).Height(60).ScaleEffect(tc.outerS).EffectOrigin(0, 0).Build())

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root:                 root,
					Width:                tc.viewport.Width,
					Height:               tc.viewport.Height,
					Scale:                tc.dpi,
					ManualClock:          true,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				hc.Settle()
				assertVerifyClean(t, hc)

				sc := hc.pipeline().render.presentedScene()
				assertSceneFinite(t, sc)
				if sc.Width < 0 || sc.Height < 0 {
					t.Fatalf("%s: scene dimensions overflowed int: %dx%d", tc.name, sc.Width, sc.Height)
				}
				if draws != 0 {
					t.Fatalf("%s: Paint must reject out-of-domain 2.5D node, draws=%d", tc.name, draws)
				}
				cvs := resolveNodeByRef(hc, cvsRef)
				paintsBefore := hc.Counters().Paints
				hc.liveTree().markDirty(cvs, subDirtyCanvasCheck)
				hc.Frame()
				assertVerifyClean(t, hc)
				if hc.Counters().Paints != paintsBefore || draws != 0 {
					t.Fatalf("%s: Canvas check-only must reject out-of-domain node without repaint", tc.name)
				}
				pt := Point{X: 5, Y: 5}
				if hit := hitTestTree(hc.liveTree(), pt); hit == cvs {
					t.Fatalf("%s: HitTest must reject out-of-domain node", tc.name)
				}
				if _, ok := windowToNodeHitPoint(hc.liveTree(), cvs, pt); ok {
					t.Fatalf("%s: windowToNodeHitPoint must fail closed", tc.name)
				}
				sv := resolveNodeByRef(hc, svRef)
				if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), sv, pt); ok {
					t.Fatalf("%s: mapWindowPointToNodeChecked must fail closed", tc.name)
				}
				svRS, _ := sv.effectiveResolvedStyle()
				if g := computeScrollbarGeometry(hc.liveTree(), sv, svRS, tc.dpi, [2]bool{}); g[scrollbarVertical].ok || g[scrollbarHorizontal].ok {
					t.Fatalf("%s: computeScrollbarGeometry must fail closed, got %+v", tc.name, g)
				}
				ed := resolveNodeByRef(hc, edRef)
				if _, _, _, ok := editableVisiblePadBox(hc.liveTree(), ed); ok {
					t.Fatalf("%s: editableVisiblePadBox must fail closed", tc.name)
				}
			})
		}
	})

	t.Run("stepScroll_25d_phys_coord_cap_and_misc_stepper_guards", func(t *testing.T) {
		t.Parallel()
		// Parent ScaleEffect(1e5) + ScrollView scrolled by 1.2e10 => physical shift 1.2e15 > effectPhysCoordMax (1e15).
		svRef := NewRef()
		childRef := NewRef()
		ctrl := NewScrollController()
		occCtrl := NewScrollController()
		draws := 0

		hc := newTestCore(t, Div(
			// Anchor visible ScrollView so presentedScrollbarSnapshot records zero-opacity occluder traversal.
			ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisVertical,
				Child: Div().Style(NewStyle().Width(40).Height(120).Build()),
			}).Style(NewStyle().Width(40).Height(40).ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build()),
			Div(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: occCtrl,
					Child:      Div().Style(NewStyle().Width(10).Height(10).MarginBottom(1.5e10).Build()),
				}).Style(NewStyle().Absolute().Top(0).Left(0).Width(10).Height(10).Opacity(0).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					Child: Canvas(func(p *Painter) {
						draws++
						p.FillRect(0, 0, 10, 10, red)
					}).Ref(childRef).Style(NewStyle().Width(10).Height(10).MarginBottom(1.5e10).Background(red).Build()),
				}).Ref(svRef).Style(NewStyle().Absolute().Top(0).Left(0).Width(10).Height(10).Build()),
			).Style(NewStyle().Absolute().Top(0).Left(0).Width(10).Height(10).ScaleEffect(1e5).EffectOrigin(0, 0).Build()),
		), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)
		if draws == 0 {
			t.Fatal("precondition failed: child must draw at offset.Y == 0")
		}

		drawsBefore := draws
		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 1.2e10, ScrollOptions{})
			occCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 1.2e10, ScrollOptions{})
		})
		hc.Settle()
		assertVerifyClean(t, hc)
		assertSceneFinite(t, hc.pipeline().render.presentedScene())
		if draws != drawsBefore {
			t.Fatalf("2.5D ScrollView shift > 1e15 must skip child Paint, draws %d -> %d", drawsBefore, draws)
		}

		child := resolveNodeByRef(hc, childRef)
		paintsBefore := hc.Counters().Paints
		hc.liveTree().markDirty(child, subDirtyCanvasCheck)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore || draws != drawsBefore {
			t.Fatalf("Canvas check-only must also reject child under > 1e15 scroll shift")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), child, Point{X: 5, Y: 5}); ok {
			t.Fatal("windowToNodeHitPoint must reject child under > 1e15 scroll shift")
		}
		if _, ok := mapWindowPointToNodeChecked(hc.liveTree(), child, Point{X: 5, Y: 5}); ok {
			t.Fatal("mapWindowPointToNodeChecked must reject child under > 1e15 scroll shift")
		}
		if hit := hitTestTree(hc.liveTree(), Point{X: 5, Y: 5}); hit == child {
			t.Fatal("HitTest must reject child under > 1e15 scroll shift")
		}

		// Unit guards: layerRootViewport(nil), transparent host passthrough, viewportPhysPixels edge values,
		// and scrollbarAffine2D.invert overflow rejection.
		if got := layerRootViewport(nil); !got.Empty() {
			t.Fatalf("layerRootViewport(nil) = %+v, want empty", got)
		}
		if got := viewportPhysPixels(0, 1); got != 0 {
			t.Fatalf("viewportPhysPixels(0, 1) = %d, want 0", got)
		}
		if got := viewportPhysPixels(1e20, 1); got != math.MaxInt32 {
			t.Fatalf("viewportPhysPixels(1e20, 1) = %d, want MaxInt32", got)
		}
		phys := newPhysEffectState(Rect{Width: 100, Height: 100}, 1)
		if _, _, ok := phys.stepNode(&RenderNode{kind: kindFunc}, false); !ok {
			t.Fatal("transparent host must pass stepNode unchanged")
		}
		if _, ok := (scrollbarAffine2D{a: 1e-150, d: 1e-150, tx: 1e200}).invert(); ok {
			t.Fatal("expected float64 scrollbarAffine2D.invert to reject tx overflow")
		}
	})
}

// #23: TestEffect25DAlternatingScaleRotationFailClosed verifies alternating rotated layers
// and static scale transforms cannot bypass the domain via cancelling accLogical: both
// accLayerScale and xf.Scale are independently bounded in [1e-5, 1e5].
func TestEffect25DAlternatingScaleRotationFailClosed(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)

	for _, tc := range []struct {
		name     string
		pairs    int
		rotFirst bool
		rotScale float32
		stScale  float32
	}{
		{name: "3layer_extreme_1e-5_rot_1e5_static_accLayerScale", pairs: 2, rotFirst: true, rotScale: 1e-5, stScale: 1e5},
		{name: "3layer_extreme_1e5_static_1e-5_rot_xfScale", pairs: 2, rotFirst: false, rotScale: 1e-5, stScale: 1e5},
		{name: "15pair_alternating_0.4_rot_2.5_static_accLayerScale", pairs: 15, rotFirst: true, rotScale: 0.4, stScale: 2.5},
		{name: "15pair_alternating_2.5_static_0.4_rot_xfScale", pairs: 15, rotFirst: false, rotScale: 0.4, stScale: 2.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			leafRef := NewRef()
			draws := 0
			el := Element(Canvas(func(p *Painter) {
				draws++
				p.FillRect(0, 0, 20, 20, red)
			}).Ref(leafRef).Style(NewStyle().Width(20).Height(20).Background(red).Build()))

			for range tc.pairs {
				if tc.rotFirst {
					el = Div(el).Style(NewStyle().Width(20).Height(20).ScaleEffect(tc.stScale).EffectOrigin(0, 0).Build())
					el = Div(el).Style(NewStyle().Width(20).Height(20).ScaleEffect(tc.rotScale).RotationEffect(0.01).EffectOrigin(0, 0).Build())
				} else {
					el = Div(el).Style(NewStyle().Width(20).Height(20).ScaleEffect(tc.rotScale).RotationEffect(0.01).EffectOrigin(0, 0).Build())
					el = Div(el).Style(NewStyle().Width(20).Height(20).ScaleEffect(tc.stScale).EffectOrigin(0, 0).Build())
				}
			}
			hc := newAnimManualHeadless(t, el, true)
			hc.Settle()
			assertVerifyClean(t, hc)

			sc := hc.pipeline().render.presentedScene()
			assertSceneFinite(t, sc)
			if draws != 0 {
				t.Fatalf("%s: alternating chain exceeding xf.Scale/accLayerScale must fail closed in Paint, draws=%d", tc.name, draws)
			}
			leaf := resolveNodeByRef(hc, leafRef)
			pt := Point{X: 2, Y: 2}
			if hit := hitTestTree(hc.liveTree(), pt); hit == leaf {
				t.Fatalf("%s: HitTest must reject leaf", tc.name)
			}
			if _, ok := windowToNodeHitPoint(hc.liveTree(), leaf, pt); ok {
				t.Fatalf("%s: windowToNodeHitPoint must reject leaf", tc.name)
			}
		})
	}
}

// #24: TestEffect25DEffectOriginOutOfBoxClearsSummaryPaintHitTest verifies EffectOrigin(1e20, 0)
// is rejected uniformly by validNodeEffectGeometry across Summary, Paint, HitTest, and Unmap.
func TestEffect25DEffectOriginOutOfBoxClearsSummaryPaintHitTest(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)
	green := testRGB(0.2, 0.8, 0.2)
	badRef := NewRef()
	sibRef := NewRef()
	badDraws := 0

	hc := newAnimManualHeadless(t, Column(
		Div().Ref(sibRef).Style(NewStyle().Width(40).Height(40).Background(green).Build()),
		Canvas(func(p *Painter) {
			badDraws++
			p.FillRect(0, 0, 40, 40, red)
		}).Ref(badRef).Style(
			NewStyle().Width(40).Height(40).Background(red).
				ScaleEffect(2).EffectOrigin(1e20, 0).Build(),
		),
	), true)
	hc.Settle()
	assertVerifyClean(t, hc)
	assertSceneFinite(t, hc.pipeline().render.presentedScene())

	bad := resolveNodeByRef(hc, badRef)
	if !bad.inkBounds.Empty() || !bad.hitExtent.Empty() {
		t.Fatalf("EffectOrigin(1e20,0) must clear Summary ink/hit, got ink=%+v hit=%+v", bad.inkBounds, bad.hitExtent)
	}
	if badDraws != 0 {
		t.Fatalf("EffectOrigin(1e20,0) must skip Paint, draws=%d", badDraws)
	}
	if got := unmapRectByEffect(bad, 2, 0, Rect{Width: 100, Height: 100}); !got.Empty() {
		t.Fatalf("unmapRectByEffect with EffectOrigin(1e20,0) = %+v, want empty", got)
	}
	pt := Point{X: bad.bounds.X + 10, Y: bad.bounds.Y + 10}
	if hit := hitTestTree(hc.liveTree(), pt); hit == bad {
		t.Fatal("HitTest must reject EffectOrigin(1e20,0) node")
	}
	if _, ok := windowToNodeHitPoint(hc.liveTree(), bad, pt); ok {
		t.Fatal("windowToNodeHitPoint must reject EffectOrigin(1e20,0) node")
	}
	// Sibling remains unaffected.
	sib := resolveNodeByRef(hc, sibRef)
	if hit := hitTestTree(hc.liveTree(), Point{X: 20, Y: 20}); hit != sib {
		t.Fatalf("sibling hit = %v, want %d", hit, sib.id)
	}
}

// #25: TestEffect25DGeometryGatePillBorderAndZeroContainer verifies the has25D geometry gate:
// Radius(+Inf) pill and 0x0 containers with overflowing children pass, while BorderWidth(1e11),
// finite Radius(1e11), and >1e10 descendant bounds fail closed.
func TestEffect25DGeometryGatePillBorderAndZeroContainer(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)
	green := testRGB(0.2, 0.8, 0.2)
	posInf := float32(math.Inf(1))

	t.Run("pill_radius_posInf_passes_under_25d", func(t *testing.T) {
		t.Parallel()
		pillRef := NewRef()
		hc := newAnimManualHeadless(t, Div(
			Div().Ref(pillRef).Style(
				NewStyle().MarginLeft(20).MarginTop(20).Width(60).Height(30).
					Background(green).Radius(posInf).Build(),
			),
		).Style(NewStyle().Width(100).Height(80).ScaleEffect(1.5).RotationEffect(0.2).Build()), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Quads) == 0 {
			t.Fatal("Radius(+Inf) pill under 2.5D must paint")
		}
		pill := resolveNodeByRef(hc, pillRef)
		parent := pill.parentPtr
		centerLocal := Point{X: pill.bounds.X + 30, Y: pill.bounds.Y + 15}
		winPt, ok := mapPointByEffect(parent, 1.5, 0.2, centerLocal)
		if !ok {
			t.Fatal("mapPointByEffect failed for pill center")
		}
		if hit := hitTestTree(hc.liveTree(), winPt); hit != pill {
			t.Fatalf("Radius(+Inf) pill HitTest at %+v = %v, want pill %d", winPt, hit, pill.id)
		}
	})

	t.Run("huge_border_radius_and_bounds_descendants_fail_closed", func(t *testing.T) {
		t.Parallel()
		borderRef := NewRef()
		radiusRef := NewRef()
		boundsRef := NewRef()
		borderDraws, radiusDraws, boundsDraws := 0, 0, 0

		hc := newAnimManualHeadless(t, Div(
			Div(), // nil-style descendant exercises rs == nil fast path in nodeEffectGeometryOK
			Canvas(func(p *Painter) {
				borderDraws++
				p.FillRect(0, 0, 20, 20, red)
			}).Ref(borderRef).Style(
				NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).
					Background(red).BorderWidth(1e11).Build(),
			),
			Canvas(func(p *Painter) {
				radiusDraws++
				p.FillRect(0, 0, 20, 20, red)
			}).Ref(radiusRef).Style(
				NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).
					Background(red).Radius(1e11).Build(),
			),
			Canvas(func(p *Painter) {
				boundsDraws++
				p.FillRect(0, 0, 20, 20, red)
			}).Ref(boundsRef).Style(
				NewStyle().Absolute().Top(0).Left(0).Width(1e11).Height(20).
					Background(red).Build(),
			),
		).Style(NewStyle().Width(100).Height(100).ScaleEffect(1.5).EffectOrigin(0, 0).Build()), true)
		hc.Settle()
		assertVerifyClean(t, hc)
		assertSceneFinite(t, hc.pipeline().render.presentedScene())

		if borderDraws != 0 || radiusDraws != 0 || boundsDraws != 0 {
			t.Fatalf("out-of-box geometry descendants must fail closed: border=%d radius=%d bounds=%d",
				borderDraws, radiusDraws, boundsDraws)
		}
		for name, ref := range map[string]*Ref{
			"border_1e11": borderRef,
			"radius_1e11": radiusRef,
			"bounds_1e11": boundsRef,
		} {
			n := resolveNodeByRef(hc, ref)
			if hit := hitTestTree(hc.liveTree(), Point{X: 5, Y: 5}); hit == n {
				t.Fatalf("%s: HitTest must reject descendant", name)
			}
			if _, ok := windowToNodeHitPoint(hc.liveTree(), n, Point{X: 5, Y: 5}); ok {
				t.Fatalf("%s: windowToNodeHitPoint must reject descendant", name)
			}
		}
		// Also directly verify borderW > effectCoordMax guard when bounds themselves fit inside [-1e10, 1e10].
		phys25D := newPhysEffectState(Rect{Width: 200, Height: 200}, 1)
		phys25D.has25D = true
		borderOnly := &RenderNode{
			kind:          kindDiv,
			bounds:        Rect{Width: 20, Height: 20},
			declaredStyle: NewStyle().BorderWidth(1e11).Build(),
		}
		if _, _, ok := phys25D.stepNode(borderOnly, false); ok {
			t.Fatal("expected stepNode to reject 20x20 2.5D descendant with BorderWidth(1e11)")
		}
	})

	t.Run("zero_size_container_with_overflow_child_passes_under_25d", func(t *testing.T) {
		t.Parallel()
		containerRef := NewRef()
		childRef := NewRef()
		hc := newAnimManualHeadless(t, Div(
			Div(
				Div().Ref(childRef).Style(
					NewStyle().MarginLeft(10).MarginTop(10).Width(20).Height(20).
						MinWidth(20).MinHeight(20).Background(green).Build(),
				),
			).Ref(containerRef).Style(NewStyle().Width(0).Height(0).ScaleEffect(2).Build()),
		).Style(NewStyle().Width(200).Height(200).Build()), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		container := resolveNodeByRef(hc, containerRef)
		if container.bounds.Width != 0 || container.bounds.Height != 0 {
			t.Fatalf("precondition failed: expected 0x0 container bounds, got %+v", container.bounds)
		}
		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if len(sc.Quads) == 0 {
			t.Fatal("0x0 2.5D container wrapping overflowing child must paint child")
		}
		// Origin of 0x0 container is (0,0); child [10,30]x[10,30] scales 2x to [20,60]x[20,60].
		child := resolveNodeByRef(hc, childRef)
		if hit := hitTestTree(hc.liveTree(), Point{X: 40, Y: 40}); hit != child {
			t.Fatalf("HitTest(40,40) = %v, want overflowing child %d", hit, child.id)
		}
		if local, ok := windowToNodeLocal(hc.liveTree(), child, Point{X: 40, Y: 40}); !ok || !approxFloat32(local.X, 10, 1e-2) || !approxFloat32(local.Y, 10, 1e-2) {
			t.Fatalf("windowToNodeLocal(40,40) = (%+v, %v), want ((10,10), true)", local, ok)
		}
	})
}

// #26: TestEffect25DLayerDepth32Pass33FailClosedAndMovingScaleFallback verifies the
// maxEffectLayerDepth=32 cap: 32 nested rotations pass, 33rd rotation fails closed,
// while a 33rd er==0 moving-scale transition falls back cleanly to static SetTransform.
func TestEffect25DLayerDepth32Pass33FailClosedAndMovingScaleFallback(t *testing.T) {
	t.Parallel()
	green := testRGB(0.2, 0.7, 0.3)

	wrapRotations := func(leaf Element, depth int) Element {
		el := leaf
		for range depth {
			el = Div(el).Style(NewStyle().Width(40).Height(40).RotationEffect(0.005).EffectOrigin(0, 0).Build())
		}
		return el
	}

	t.Run("32_rotations_pass", func(t *testing.T) {
		t.Parallel()
		leafRef := NewRef()
		draws := 0
		leaf := Canvas(func(p *Painter) {
			draws++
			p.FillRect(0, 0, 40, 40, green)
		}).Ref(leafRef).Style(NewStyle().Width(40).Height(40).Background(green).Build())
		hc := newTestCore(t, wrapRotations(leaf, int(maxEffectLayerDepth)), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws == 0 || len(sc.Layers) != int(maxEffectLayerDepth) {
			t.Fatalf("32 nested rotations must paint with 32 layers: draws=%d layers=%d", draws, len(sc.Layers))
		}
		leafNode := resolveNodeByRef(hc, leafRef)
		if hit := hitTestTree(hc.liveTree(), Point{X: 1, Y: 1}); hit != leafNode {
			t.Fatalf("32 nested rotations HitTest(1,1) = %v, want leaf %d", hit, leafNode.id)
		}
	})

	t.Run("33_rotations_fail_closed", func(t *testing.T) {
		t.Parallel()
		leafRef := NewRef()
		draws := 0
		leaf := Canvas(func(p *Painter) {
			draws++
			p.FillRect(0, 0, 40, 40, green)
		}).Ref(leafRef).Style(NewStyle().Width(40).Height(40).Background(green).Build())
		hc := newAnimManualHeadless(t, wrapRotations(leaf, int(maxEffectLayerDepth)+1), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws != 0 || len(sc.Layers) > int(maxEffectLayerDepth) {
			t.Fatalf("33rd rotation must fail closed: draws=%d layers=%d", draws, len(sc.Layers))
		}
		leafNode := resolveNodeByRef(hc, leafRef)
		if hit := hitTestTree(hc.liveTree(), Point{X: 1, Y: 1}); hit == leafNode {
			t.Fatal("33rd rotation leaf must not be hit-testable")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), leafNode, Point{X: 1, Y: 1}); ok {
			t.Fatal("33rd rotation leaf must fail closed in Unmap")
		}
	})

	t.Run("32_rotations_plus_33rd_moving_scale_falls_back_to_setTransform", func(t *testing.T) {
		t.Parallel()
		scaled := NewState(false)
		leafRef := NewRef()
		draws := 0

		hc := newTestCore(t, Func(func(cx *Cx) Element {
			scVal := float32(1.0)
			if scaled.Get(cx) {
				scVal = 1.5
			}
			leaf := Canvas(func(p *Painter) {
				draws++
				p.FillRect(0, 0, 40, 40, green)
			}).Ref(leafRef).Style(
				NewStyle().Width(40).Height(40).Background(green).
					ScaleEffect(scVal).EffectOrigin(0, 0).
					Transition(100 * time.Millisecond).Ease(Linear).Build(),
			)
			return wrapRotations(leaf, int(maxEffectLayerDepth))
		}), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		drawsBefore := draws
		scaled.Set(true)
		hc.Frame()
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)

		leafNode := resolveNodeByRef(hc, leafRef)
		if !nodeHasLiveMovingScale(leafNode) {
			t.Fatal("expected 33rd leaf scale channel to be actively moving")
		}
		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if draws <= drawsBefore {
			t.Fatalf("33rd er==0 moving scale must fall back to SetTransform and remain painted: draws %d -> %d", drawsBefore, draws)
		}
		if len(sc.Layers) != int(maxEffectLayerDepth) {
			t.Fatalf("33rd er==0 moving scale fallback must keep exactly 32 layers, got %d", len(sc.Layers))
		}
		if hit := hitTestTree(hc.liveTree(), Point{X: 1, Y: 1}); hit != leafNode {
			t.Fatalf("33rd moving-scale fallback leaf must remain hit-testable, got %v", hit)
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), leafNode, Point{X: 1, Y: 1}); !ok {
			t.Fatal("33rd moving-scale fallback leaf must remain unmappable")
		}
	})
}

// #27: TestEffect25DDefaultOriginBoundaryScaleScrollbarHoverAndDrag verifies scrollbar
// hover and thumb drag under default center EffectOrigin(0.5, 0.5) at both 1e-5 and 1e5.
func TestEffect25DDefaultOriginBoundaryScaleScrollbarHoverAndDrag(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.2, 0.4, 0.8)
	green := testRGB(0.2, 0.7, 0.3)

	for _, tc := range []struct {
		name        string
		scale       float32
		viewport    float32
		margin      float32
		svHeight    float32
		dragScreenY float32
	}{
		{name: "min_scale_1e-5_center_origin", scale: 1e-5, viewport: 200, margin: 20, svHeight: 40, dragScreenY: 1e-4},
		{name: "max_scale_1e5_center_origin", scale: 1e5, viewport: 5e6, margin: 2.5e6, svHeight: 40, dragScreenY: 5e5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svRef := NewRef()
			ctrl := NewScrollController()

			// Width equals scrollbarTrackWidth (10) and thumb covers the vertical midpoint, so default center
			// origin sits inside the thumb and stays fixed in the viewport at both 1e-5 and 1e5.
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Div(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child:      Div().Style(NewStyle().Width(scrollbarTrackWidth).Height(tc.svHeight * 1.5).Background(green).Build()),
					}).Ref(svRef).Style(
						NewStyle().MarginLeft(tc.margin).MarginTop(tc.margin).Width(scrollbarTrackWidth).Height(tc.svHeight).
							Background(blue).ScrollbarVisibilityY(ScrollbarVisibilityVisible).
							ScaleEffect(tc.scale).Build(),
					),
				).Style(NewStyle().Width(tc.viewport).Height(tc.viewport).Build()),
				Width:                tc.viewport,
				Height:               tc.viewport,
				Scale:                1,
				ManualClock:          true,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			hc.Settle()
			assertVerifyClean(t, hc)

			sv := resolveNodeByRef(hc, svRef)
			snap := hc.pipeline().render.presentedScrollbars()
			if len(snap.axes) != 1 || snap.axes[0].nodeID != sv.id || !snap.axes[0].hasXF || !snap.axes[0].invXF.isFinite() {
				t.Fatalf("%s: expected finite presented 2.5D scrollbar axis, got %+v", tc.name, snap.axes)
			}
			origin := effectOriginPoint(sv)
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseMove,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				PointerID: int(MousePointerID),
				PositionX: origin.X,
				PositionY: origin.Y,
			})
			if hc.win.scroll.hover.target.nodeID != sv.id || hc.win.scroll.hover.target.axis != scrollbarVertical {
				t.Fatalf("%s: expected scrollbar hover at center origin %+v, got %+v", tc.name, origin, hc.win.scroll.hover.target)
			}
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseDown,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				Button:    uint8(PointerButtonPrimary),
				Buttons:   uint8(PointerButtonsPrimary),
				PointerID: int(MousePointerID),
				PositionX: origin.X,
				PositionY: origin.Y,
			})
			if hc.win.scroll.drag.mode != scrollbarDragThumb {
				t.Fatalf("%s: expected thumb drag mode, got %v", tc.name, hc.win.scroll.drag.mode)
			}
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseMove,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				Buttons:   uint8(PointerButtonsPrimary),
				PointerID: int(MousePointerID),
				PositionX: origin.X,
				PositionY: origin.Y + tc.dragScreenY,
			})
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseUp,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				Button:    uint8(PointerButtonPrimary),
				PointerID: int(MousePointerID),
				PositionX: origin.X,
				PositionY: origin.Y + tc.dragScreenY,
			})
			hc.Settle()
			assertVerifyClean(t, hc)
			if ctrl.Info().Offset.Y <= 0 {
				t.Fatalf("%s: expected thumb drag to scroll down, got offset=%+v", tc.name, ctrl.Info().Offset)
			}
		})
	}
}

// #28: TestEffect25DErrorBoundaryPaintFallbackConsistency verifies that an ErrorBoundary
// recovering during Paint under 2.5D ancestors preserves physEffectState consistently across
// valid 2.5D fallbacks and layer-depth-exceeding fallbacks, matching the incremental Oracle.
func TestEffect25DErrorBoundaryPaintFallbackConsistency(t *testing.T) {
	t.Parallel()
	green := testRGB(0.2, 0.8, 0.2)
	blue := testRGB(0.2, 0.4, 0.9)

	t.Run("valid_25d_fallback_under_25d_ancestor", func(t *testing.T) {
		t.Parallel()
		boom := NewState(false)
		fbRef := NewRef()
		fbDraws := 0

		hc := newTestCore(t, Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					shouldPanic := boom.Get(cx)
					return Canvas(func(p *Painter) {
						if shouldPanic {
							panic(errors.New("paint boom"))
						}
						p.FillRect(0, 0, 40, 40, blue)
					}).Style(NewStyle().Width(40).Height(40).Build())
				},
				func(error, func()) Element {
					return Canvas(func(p *Painter) {
						fbDraws++
						p.FillRect(0, 0, 40, 40, green)
					}).Ref(fbRef).Style(
						NewStyle().Width(40).Height(40).Background(green).
							ScaleEffect(1.25).RotationEffect(0.15).EffectOrigin(0, 0).Build(),
					)
				},
			),
		).Style(
			NewStyle().MarginLeft(20).MarginTop(20).Width(40).Height(40).
				ScaleEffect(1.5).RotationEffect(0.2).EffectOrigin(0, 0).Build(),
		), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		boom.Set(true)
		hc.Frame()
		// Paint-phase recovery paints fallback in-place immediately and schedules a follow-up settle frame.
		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if fbDraws == 0 {
			t.Fatal("expected Paint-phase 2.5D fallback Canvas to draw")
		}
		hc.Settle()
		assertVerifyClean(t, hc)

		fb := resolveNodeByRef(hc, fbRef)
		pt := Point{X: fb.bounds.X + 2, Y: fb.bounds.Y + 2}
		if hit := hitTestTree(hc.liveTree(), pt); hit != fb {
			t.Fatalf("HitTest on 2.5D fallback = %v, want %d", hit, fb.id)
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), fb, pt); !ok {
			t.Fatal("windowToNodeHitPoint failed on 2.5D fallback")
		}
	})

	t.Run("32_layer_ancestor_with_33rd_rotation_fallback_fails_closed", func(t *testing.T) {
		t.Parallel()
		boom := NewState(false)
		fbRef := NewRef()
		fbDraws := 0

		el := Element(ErrorBoundary(
			func(cx *Cx) Element {
				shouldPanic := boom.Get(cx)
				return Canvas(func(p *Painter) {
					if shouldPanic {
						panic(errors.New("deep paint boom"))
					}
					p.FillRect(0, 0, 40, 40, blue)
				}).Style(NewStyle().Width(40).Height(40).Build())
			},
			func(error, func()) Element {
				return Canvas(func(p *Painter) {
					fbDraws++
					p.FillRect(0, 0, 40, 40, green)
				}).Ref(fbRef).Style(
					NewStyle().Width(40).Height(40).Background(green).
						RotationEffect(0.05).EffectOrigin(0, 0).Build(),
				)
			},
		))
		for range int(maxEffectLayerDepth) {
			el = Div(el).Style(NewStyle().Width(40).Height(40).RotationEffect(0.005).EffectOrigin(0, 0).Build())
		}
		hc := newTestCore(t, el, withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		boom.Set(true)
		hc.Frame()
		sc := hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if fbDraws != 0 || len(sc.Layers) > int(maxEffectLayerDepth) {
			t.Fatalf("33rd rotation inside Paint-phase fallback must fail closed: draws=%d layers=%d", fbDraws, len(sc.Layers))
		}
		hc.Settle()
		assertVerifyClean(t, hc)

		sc = hc.pipeline().render.presentedScene()
		assertSceneFinite(t, sc)
		if fbDraws != 0 || len(sc.Layers) > int(maxEffectLayerDepth) {
			t.Fatalf("post-settle 33rd rotation fallback must remain fail closed: draws=%d layers=%d", fbDraws, len(sc.Layers))
		}
		fb := resolveNodeByRef(hc, fbRef)
		if hit := hitTestTree(hc.liveTree(), Point{X: 2, Y: 2}); hit == fb {
			t.Fatal("HitTest must reject 33rd rotation fallback")
		}
		if _, ok := windowToNodeHitPoint(hc.liveTree(), fb, Point{X: 2, Y: 2}); ok {
			t.Fatal("windowToNodeHitPoint must reject 33rd rotation fallback")
		}
	})
}

// #29: TestEffect25DSingleNodeHugeBorderAndRadiusSummaryUnmapConsistency verifies R-P1-1:
// validNodeEffectGeometry reuses nodeEffectGeometryOK so single 2.5D nodes with
// BorderWidth > 1e10 or finite Radius > 1e10 synchronously fail closed across Summary,
// rect-Unmap, Paint, HitTest, and Unmap (while preserving Radius(+Inf) pill sentinel).
func TestEffect25DSingleNodeHugeBorderAndRadiusSummaryUnmapConsistency(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.2, 0.2)
	green := testRGB(0.2, 0.8, 0.2)
	posInf := float32(math.Inf(1))

	for _, tc := range []struct {
		name  string
		style Style
	}{
		{
			name:  "self_25d_border_1e11",
			style: NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).Background(red).BorderWidth(1e11).ScaleEffect(1.5).Build(),
		},
		{
			name:  "self_25d_radius_1e11",
			style: NewStyle().Absolute().Top(0).Left(0).Width(20).Height(20).Background(red).Radius(1e11).ScaleEffect(1.5).Build(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			badRef := NewRef()
			sibRef := NewRef()
			badDraws := 0

			hc := newAnimManualHeadless(t, Div(
				Div().Ref(sibRef).Style(NewStyle().MarginLeft(80).Width(40).Height(40).Background(green).Build()),
				Canvas(func(p *Painter) {
					badDraws++
					p.FillRect(0, 0, 20, 20, red)
				}).Ref(badRef).Style(tc.style),
			).Style(NewStyle().Width(200).Height(100).Build()), true)
			hc.Settle()
			assertVerifyClean(t, hc)
			assertSceneFinite(t, hc.pipeline().render.presentedScene())

			bad := resolveNodeByRef(hc, badRef)
			if !bad.inkBounds.Empty() || !bad.hitExtent.Empty() {
				t.Fatalf("%s: Summary must clear ink/hit, got ink=%+v hit=%+v", tc.name, bad.inkBounds, bad.hitExtent)
			}
			if got := unmapRectByEffect(bad, 1.5, 0, Rect{Width: 100, Height: 100}); !got.Empty() {
				t.Fatalf("%s: unmapRectByEffect must return empty, got %+v", tc.name, got)
			}
			if badDraws != 0 {
				t.Fatalf("%s: Paint must skip out-of-domain node, draws=%d", tc.name, badDraws)
			}
			if hit := hitTestTree(hc.liveTree(), Point{X: 5, Y: 5}); hit == bad {
				t.Fatalf("%s: HitTest must reject node", tc.name)
			}
			if _, ok := windowToNodeHitPoint(hc.liveTree(), bad, Point{X: 5, Y: 5}); ok {
				t.Fatalf("%s: windowToNodeHitPoint must reject node", tc.name)
			}
			sib := resolveNodeByRef(hc, sibRef)
			if hit := hitTestTree(hc.liveTree(), Point{X: 100, Y: 20}); hit != sib {
				t.Fatalf("%s: sibling must remain unaffected, got %v want %d", tc.name, hit, sib.id)
			}
		})
	}

	// Direct 20x20-bounds unit check: BorderWidth(1e11) and finite Radius(1e11) fail closed in
	// validNodeEffectGeometry / Summary / rect-Unmap even when bounds themselves fit in [-1e10, 1e10],
	// while Radius(+Inf) pill sentinel passes.
	inBox := Rect{X: 0, Y: 0, Width: 20, Height: 20}
	for name, style := range map[string]Style{
		"border_1e11_in_box": NewStyle().BorderWidth(1e11).ScaleEffect(1.5).Build(),
		"radius_1e11_in_box": NewStyle().Radius(1e11).ScaleEffect(1.5).Build(),
	} {
		n := &RenderNode{kind: kindDiv, bounds: inBox, declaredStyle: style}
		if _, ok := validNodeEffectGeometry(n, 1.5, 0); ok {
			t.Fatalf("%s: validNodeEffectGeometry must fail closed", name)
		}
		if ink, hit, _ := applyNodeSummaryEffect(n, inBox, inBox, 0); !ink.Empty() || !hit.Empty() {
			t.Fatalf("%s: applyNodeSummaryEffect must clear ink/hit, got (%+v, %+v)", name, ink, hit)
		}
		if got := unmapRectByEffect(n, 1.5, 0, Rect{Width: 100, Height: 100}); !got.Empty() {
			t.Fatalf("%s: unmapRectByEffect must return empty, got %+v", name, got)
		}
	}
	pillNode := &RenderNode{kind: kindDiv, bounds: inBox, declaredStyle: NewStyle().Radius(posInf).ScaleEffect(1.5).Build()}
	if _, ok := validNodeEffectGeometry(pillNode, 1.5, 0); !ok {
		t.Fatal("Radius(+Inf) pill sentinel must pass validNodeEffectGeometry")
	}
}
