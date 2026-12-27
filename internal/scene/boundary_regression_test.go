package scene

import (
	"image"
	"math"
	"testing"
)

func TestSceneNonFiniteRectImageAndLayerBoundaries(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	if !(Rect{W: nan, H: 10}).Empty() || !(Rect{W: 10, H: nan}).Empty() || !(Rect{W: 0, H: 10}).Empty() {
		t.Fatal("Rect.Empty must report true for NaN or non-positive sizes")
	}
	if (Rect{W: 10, H: 10}).Empty() {
		t.Fatal("Rect.Empty falsely reported non-empty rect as empty")
	}

	if inter := (Rect{X: nan, Y: 0, W: 10, H: 10}).Intersect(Rect{X: 0, Y: 0, W: 10, H: 10}); inter != (Rect{}) || !inter.Empty() {
		t.Fatalf("NaN Intersect = %+v, want zero Rect", inter)
	}
	if inter := (Rect{X: 20, Y: 5, W: 10, H: 10}).Intersect(Rect{X: 0, Y: 0, W: 10, H: 10}); !inter.Empty() || inter.X != 20 || inter.Y != 5 {
		t.Fatalf("disjoint finite Intersect = %+v, want {20 5 0 0}", inter)
	}

	if rectFinite(Rect{X: inf, Y: 0, W: 10, H: 10}) || rectFinite(Rect{X: 0, Y: 0, W: -inf, H: 10}) || rectFinite(Rect{X: 0, Y: nan, W: 10, H: 10}) {
		t.Fatal("rectFinite must reject Inf and NaN")
	}

	var sc Scene
	sc.Reset(64, 64, Color{})
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	sc.AddImage(Image{Bounds: Rect{X: 0, Y: 0, W: 10, H: 10}, Src: img, Key: 1, Opacity: nan})
	sc.AddImage(Image{Bounds: Rect{X: nan, Y: 0, W: 10, H: 10}, Src: img, Key: 2, Opacity: 1})
	if len(sc.Images) != 0 {
		t.Fatalf("expected NaN image/opacity dropped, got %d images", len(sc.Images))
	}

	// Transformed and untransformed Layer.composited and Layer.visible drop empty or overflowing bounds.
	if got := (Layer{Opacity: 1, Scale: 1, Bounds: Rect{X: inf, Y: 0, W: 10, H: 10}}).composited(nil); got != (Rect{}) {
		t.Fatalf("untransformed Inf bounds Layer.composited = %+v, want zero Rect", got)
	}
	if got := (Layer{Opacity: 1, Scale: 1, Rotation: 0.5, Bounds: Rect{W: nan, H: 10}}).composited(nil); got != (Rect{}) {
		t.Fatalf("NaN bounds Layer.composited = %+v, want zero Rect", got)
	}
	if got := (Layer{Opacity: 1, Scale: 1e35, Bounds: Rect{X: 0, Y: 0, W: 1e10, H: 1e10}}).composited(nil); got != (Rect{}) {
		t.Fatalf("overflowed Layer.composited = %+v, want zero Rect", got)
	}
	if got := (Layer{Opacity: 1, Scale: 1e-35, Bounds: Rect{X: 0, Y: 0, W: 10, H: 10}}).visible(nil, Rect{X: 0, Y: 0, W: 1e10, H: 1e10}); got != (Rect{}) {
		t.Fatalf("overflowed Layer.visible = %+v, want zero Rect", got)
	}

	// collectElidePrimitives merges guards cleanly and rejects Inf boxes.
	sc.Reset(100, 100, Color{})
	sc.PushLayer(Layer{Bounds: Rect{X: 0, Y: 0, W: 100, H: 100}, Opacity: 0.5, Scale: 1})
	sc.Clips[sc.layerStack[0].mark.pos.clips].Rect = Rect{X: 0, Y: 0, W: inf, H: inf}
	sc.Quads = append(sc.Quads, Quad{Bounds: Rect{X: 0, Y: 0, W: inf, H: 10}, Fill: Color{A: 1}})
	sc.extendRangeWithPrivacy(CmdQuads, len(sc.Quads)-1, len(sc.Quads), cmdPublic)
	var prims [maxElidePrimitives]elidePrim
	if _, ok := sc.collectElidePrimitives(sc.layerStack[0], Rect{X: 0, Y: 0, W: inf, H: inf}, &prims); ok {
		t.Fatal("collectElidePrimitives accepted Inf box")
	}
	sc.PopLayer()
}

func TestLayerTransformNonFiniteBoundaries(t *testing.T) {
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))

	ltNaN := LayerTransform{H: [9]float32{nan32, 0, 0, 0, 1, 0, 0, 0, 1}}
	if got := ltNaN.ProjectRect(Point{}, Rect{X: 0, Y: 0, W: 10, H: 10}); got != (Rect{}) {
		t.Fatalf("NaN LayerTransform.ProjectRect = %+v, want zero Rect", got)
	}
	if _, ok := ltNaN.Map(Point{}, Point{X: 5, Y: 5}); ok {
		t.Fatal("expected NaN LayerTransform.Map ok=false")
	}

	ltOverflow := LayerTransform{H: [9]float32{1e38, 0, 0, 0, 1e38, 0, 0, 0, 1}}
	if _, ok := ltOverflow.Map(Point{}, Point{X: 100, Y: 100}); ok {
		t.Fatal("expected overflowed LayerTransform.Map ok=false")
	}
	if got := ltOverflow.ProjectRect(Point{}, Rect{X: 0, Y: 0, W: 100, H: 100}); !rectFinite(got) || got.W != maxProjected || got.H != maxProjected {
		t.Fatalf("expected clamped finite LayerTransform.ProjectRect, got %+v", got)
	}
	if got := ltOverflow.ProjectRect(Point{}, Rect{X: 0, Y: 0, W: inf32, H: 10}); got != (Rect{}) {
		t.Fatalf("expected Inf rect LayerTransform.ProjectRect zero Rect, got %+v", got)
	}

	ltInf := LayerTransform{H: [9]float32{inf32, 0, 0, 0, 1, 0, 0, 0, 1}}
	if got := ltInf.ProjectRect(Point{}, Rect{X: 0, Y: 0, W: 10, H: 10}); got != (Rect{}) {
		t.Fatalf("Inf LayerTransform.ProjectRect = %+v, want zero Rect", got)
	}
	if _, ok := ltInf.Map(Point{}, Point{X: 5, Y: 5}); ok {
		t.Fatal("expected Inf LayerTransform.Map ok=false")
	}

	if _, ok := invert3([9]float64{1e-308, 0, 0, 0, 1e-308, 0, 0, 0, 1e-308}); ok {
		t.Fatal("expected invert3 underflowed det/overflowed inverse ok=false")
	}

	// polygon.clip handles extreme fp-fq overflow without producing NaN/Inf vertices.
	var pg polygon
	pg.rect(Point{}, Rect{X: -10, Y: -10, W: 20, H: 20})
	pg.clip(1e308, 0, 0)
	for i := range pg.n {
		if !finite64(pg.p[i][0]) || !finite64(pg.p[i][1]) {
			t.Fatalf("polygon.clip produced non-finite vertex %v", pg.p[i])
		}
	}
}
