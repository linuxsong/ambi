package platform

import "testing"

func TestSurfaceCanvasAndTargetComparable(t *testing.T) {
	if SurfaceCanvas != SurfaceWayland+1 {
		t.Fatalf("SurfaceCanvas = %d, want %d (SurfaceWayland+1)", SurfaceCanvas, SurfaceWayland+1)
	}
	a := SurfaceTarget{Kind: SurfaceCanvas, CanvasID: 1}
	b := SurfaceTarget{Kind: SurfaceCanvas, CanvasID: 1}
	c := SurfaceTarget{Kind: SurfaceCanvas, CanvasID: 2}
	zero := SurfaceTarget{Kind: SurfaceCanvas}

	if a != b {
		t.Fatalf("identical SurfaceCanvas targets compared unequal: %+v != %+v", a, b)
	}
	if a == c {
		t.Fatalf("distinct CanvasID targets compared equal: %+v == %+v", a, c)
	}
	if a == zero || zero.CanvasID != 0 {
		t.Fatalf("zero CanvasID target mismatch: %+v", zero)
	}
}
