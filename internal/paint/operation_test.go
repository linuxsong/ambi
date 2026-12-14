package paint

import (
	"math"
	"testing"
)

func TestUserStrokeHighMagnification(t *testing.T) {
	var p Path
	p.MoveTo(0, 0)
	p.QuadTo(0.0005, 0.000125, 0.001, 0)
	op := Operation{
		Path: &p, Stroke: &StrokeStyle{Width: 1e-6}, StrokeInUserSpace: true,
		Transform: AffineTransform(1e5, 0, 0, 8e4, 0, 0), Tolerance: 0.25,
	}
	s, ok := op.Shape()
	if !ok || len(s.Pts) == 0 {
		t.Fatal("missing magnified curve")
	}
	// The quadratic peaks at y=5 px. A 1e-4 user-space floor flattens it to a line.
	var peak float64
	for _, pt := range s.Pts {
		peak = max(peak, pt.Y)
	}
	if math.Abs(peak-5) > op.Tolerance {
		t.Fatalf("stroke peak = %g, want 5 within %g px", peak, op.Tolerance)
	}
	// Subdivision remains bounded even when the tolerance underflows.
	op.Transform = AffineTransform(1e300, 0, 0, 8e299, 0, 0)
	op.Tolerance = 1e-30
	if s, ok := op.Shape(); !ok || len(s.Pts) < maxCurveSegments || len(s.Pts) > 6*maxCurveSegments {
		t.Fatalf("unexpected outline at extreme zoom: ok=%t, shape=%v", ok, s != nil)
	}
}
